// 局部暂存适配器只读写已绑定工作树的索引。本机差异、临时索引、预览摘要和批准均不进入同步或整机备份。
package projects

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"dashbord/modules/projects/domain/repository"
)

// partialCommand 首次只指定路径和方向。选行时带回完整差异版本，批准时再携带由服务端生成的选择摘要。
type partialCommand struct {
	Path    string `json:"path"`
	Staged  bool   `json:"staged"`
	Version string `json:"version"`
	Lines   []int  `json:"lines"`
	Confirm string `json:"confirm"`
}

// partialSnapshot 的路径与索引原文仅供后端使用，不向浏览器披露仓库内其他文件的元数据。
type partialSnapshot struct {
	repository.FilePatch
	Version     string `json:"version"`
	root, index string
	raw         []byte
	mode        os.FileMode
}

var errPartialChanged = errors.New("项目、工作树或索引已变化，请刷新后重新选行")

// partialDigest 接收 values（内部版本字段），返回摘要或编码错误。使用数组编码保留分隔边界，避免文件名和内容串联歧义。
func partialDigest(values ...any) (string, error) {
	data, err := json.Marshal(values)
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256(data)
	return hex.EncodeToString(digest[:]), nil
}

// partialIndex 接收 path（工作树索引绝对路径），返回有上限的原始索引、文件权限或错误。
// 拒绝符号链接和非普通文件。超大索引不做内存副本，仍可走原来的整文件操作。
func partialIndex(path string) ([]byte, os.FileMode, error) {
	const limit = 128 << 20
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > limit {
		return nil, 0, errors.New("当前索引不可用或过大，请按文件操作")
	}
	raw, err := readHead(path, limit+1)
	if err != nil || int64(len(raw)) != info.Size() {
		return nil, 0, errPartialChanged
	}
	return raw, info.Mode().Perm(), nil
}

// checkGitSequence 接收 meta（当前工作树 Git 目录），返回是否有未完成的序列操作。
// 标记无法读取时也停止，避免在变基或合并中途替换索引或切走工作树。
func checkGitSequence(meta string) error {
	for _, name := range []string{"MERGE_HEAD", "REBASE_HEAD", "CHERRY_PICK_HEAD", "REVERT_HEAD", "rebase-apply", "rebase-merge", "sequencer", "BISECT_LOG"} {
		if _, err := os.Lstat(filepath.Join(meta, name)); !errors.Is(err, os.ErrNotExist) {
			return errors.New("仓库正在处理其他 Git 操作，请先完成或中止")
		}
	}
	return nil
}

// partialState 接收 ctx（限时上下文）、root（工作树）、meta（当前工作树的 Git 目录）与 path（规范相对路径）。
// 返回包含分支、提交、索引状态和目标文件内容的证据。进行中的 Git 操作和未解决冲突都需要先人工处理。
func partialState(ctx context.Context, root, meta, path string) (string, error) {
	if err := checkGitSequence(meta); err != nil {
		return "", err
	}
	status, err := runGit(ctx, root, "status", "--porcelain=v2", "--branch", "-z", "--untracked-files=no")
	if err != nil {
		return "", err
	}
	for _, entry := range bytes.Split(status, []byte{0}) {
		if bytes.HasPrefix(entry, []byte("u ")) {
			return "", errors.New("请先解决仓库中的合并冲突")
		}
	}
	// 已暂存差异也绑定当前磁盘文件，避免取消暂存时把随后编辑误认为本次选择。禁止沿目录链接读取仓库外文件。
	fs, err := os.OpenRoot(root)
	if err != nil {
		return "", errPartialChanged
	}
	defer fs.Close()
	info, err := fs.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 16<<20 {
		return "", errors.New("仅支持不超过 16 MiB 的普通工作树文件，请按文件操作")
	}
	file, err := fs.Open(path)
	if err != nil {
		return "", errPartialChanged
	}
	defer file.Close()
	hash := sha256.New()
	n, err := io.Copy(hash, io.LimitReader(file, (16<<20)+1))
	if err != nil || n != info.Size() {
		return "", errPartialChanged
	}
	return partialDigest(status, hash.Sum(nil), info.Mode())
}

// readPartial 接收 ctx（限时上下文）、p（本机项目）和 in（目标文件及方向），返回经完整性核对的差异或错误。
// 固定路径匹配和差异格式，不使用界面上可能截断的补丁，不允许通配符或自定义差异驱动扩展到其他文件。
func readPartial(ctx context.Context, p *Project, in partialCommand) (partialSnapshot, error) {
	var snap partialSnapshot
	dir := expandHome(p.LocalDir)
	clean, err := repoPath(dir, in.Path)
	if err != nil || clean != in.Path || strings.ContainsAny(clean, "\x00\r\n") || !standardGitWorkspace() || p.Archived {
		return snap, errors.New("不支持此路径或自定义索引，请使用标准仓库索引")
	}
	root, common, err := gitWriteScope(ctx, dir)
	if err != nil {
		return snap, err
	}
	meta, err := workspacePath(ctx, root, "--absolute-git-dir")
	if err != nil {
		return snap, err
	}
	snap.root, snap.index = root, filepath.Join(meta, "index")
	snap.raw, snap.mode, err = partialIndex(snap.index)
	if err != nil {
		return snap, err
	}
	state, err := partialState(ctx, root, meta, clean)
	if err != nil {
		return snap, err
	}
	args := []string{"--literal-pathspecs", "diff", "--no-ext-diff", "--no-textconv", "--no-renames", "--no-color", "--full-index", "--unified=3", "--src-prefix=a/", "--dst-prefix=b/"}
	if in.Staged {
		args = append(args, "--cached")
	}
	patch, err := runGit(ctx, root, append(args, "--", clean)...)
	if err != nil {
		return snap, err
	}
	if len(patch) > maxFileDiff {
		return snap, errors.New("完整差异超过 200 KiB，请按文件操作")
	}
	snap.FilePatch, err = repository.ParseFilePatch(string(patch))
	if err != nil {
		return snap, err
	}
	ids, err := gitDirectoryIDs(root, common, meta)
	if err != nil {
		return snap, err
	}
	snap.Version, err = partialDigest(p.ID, p.UpdatedAt, root, common, meta, ids, clean, in.Staged, state, sha256.Sum256(snap.raw), snap.mode, patch)
	return snap, err
}

// runPartialApply 接收 ctx（限时上下文）、root（工作树）、index（隔离索引文件）、patch（服务端补丁）和 check（是否只校验）。
// 返回可应用性或执行错误。只修改候选索引，禁止 Git 自动纠正空格、调用用户钩子或将差异正文带入错误日志。
func runPartialApply(ctx context.Context, root, index, patch string, check bool) error {
	args := []string{"-C", root, "-c", "apply.ignoreWhitespace=no", "-c", "core.splitIndex=false", "-c", "core.fsmonitor=false", "-c", "core.hooksPath=" + os.DevNull, "apply", "--cached", "--whitespace=nowarn"}
	if check {
		args = append(args, "--check")
	}
	cmd := exec.CommandContext(ctx, "git", append(args, "-")...)
	cmd.Env = append(gitEnv(), "GIT_INDEX_FILE="+index)
	cmd.Stdin = strings.NewReader(patch)
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return errors.New("选择的补丁不能完整应用，请重新选择相邻行或整个差异块")
	}
	return nil
}

// preparePartial 接收 ctx（请求上下文）、snap（已核验的索引）和 patch（精确选择），write 表示是否生成候选。
// 返回候选索引或错误。检查与实际应用都使用独立临时文件，失败与取消不触碰真实索引，退出仅移除本次生成的文件。
func preparePartial(ctx context.Context, snap partialSnapshot, patch string, write bool) ([]byte, error) {
	tmp, err := os.CreateTemp(filepath.Dir(snap.index), "dashbord-partial-*")
	if err != nil {
		return nil, errors.New("无法创建临时索引")
	}
	name := tmp.Name()
	defer os.Remove(name)
	defer os.Remove(name + ".lock")
	_, err = tmp.Write(snap.raw)
	closeErr := tmp.Close()
	if err != nil || closeErr != nil {
		return nil, errors.New("无法复制索引")
	}
	if err = runPartialApply(ctx, snap.root, name, patch, true); err != nil || !write {
		return nil, err
	}
	if err = runPartialApply(ctx, snap.root, name, patch, false); err != nil {
		return nil, err
	}
	raw, _, err := partialIndex(name)
	if err != nil {
		return nil, err
	}
	if bytes.Equal(raw, snap.raw) {
		return nil, errors.New("选择未产生索引变更")
	}
	return raw, nil
}

// installPartial 接收 ctx（请求）、project（稳定项目键）、in（已批准的命令）、snap（原版）和 raw（候选索引）。
// 返回并发冲突或落盘错误。使用 Git 约定的排他锁和同目录原子替换；不抢占、不删除外部程序已有的锁。
func (m *Module) installPartial(ctx context.Context, project string, in partialCommand, snap partialSnapshot, raw []byte) error {
	name := snap.index + ".lock"
	file, err := os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return errors.New("无法取得 Git 索引锁，请在其他 Git 操作结束后重新预览")
	}
	// 记录本次创建的锁文件身份。外部程序可能在执行途中移除并重建同名锁，此时不能覆盖或清理它。
	identity, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return errors.New("无法核对索引锁，请检查仓库状态")
	}
	// 无参数，返回锁名是否仍指向自身文件。读取失败时视为失去所有权。
	ownsLock := func() bool {
		current, err := os.Lstat(name)
		return err == nil && os.SameFile(identity, current)
	}
	installed := false
	// 无参数、无返回值。只有失败且锁仍归本次写入所有时才清理，释放失败留给用户核对。
	defer func() {
		if !installed {
			_ = file.Close()
			if ownsLock() {
				_ = os.Remove(name)
			}
		}
	}()
	if _, err = file.Write(raw); err != nil || file.Chmod(snap.mode) != nil || file.Sync() != nil || file.Close() != nil {
		return errors.New("写入候选索引失败，原索引保留")
	}
	// Git 读取禁用可选索引刷新。持有索引锁后重读最新目标和完整文件差异，拒绝漂移，避免以旧副本覆盖外部暂存。
	current, err := m.st.GetProject(project)
	if err != nil {
		return errPartialChanged
	}
	latest, err := readPartial(ctx, current, in)
	if err != nil || latest.Version != snap.Version || latest.index != snap.index || ctx.Err() != nil || !ownsLock() {
		return errPartialChanged
	}
	if err = os.Rename(name, snap.index); err != nil {
		return errors.New("未能替换索引，请刷新仓库状态")
	}
	installed = true
	return nil
}

// handleGitPartial 接收 w（响应流）、r（差异读取、选行预览或批准请求），无返回值。所有失败均要求明确核对，不自动重试。
// 同一批准绑定目标、方向、原始内容与筛选后补丁，浏览器不能提供任意补丁、路径头或 Git 参数。
func (m *Module) handleGitPartial(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	p, _, ok := m.project(w, r)
	if !ok {
		return
	}
	var in partialCommand
	if !decode(w, r, &in) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), readTimeout)
	defer cancel()
	if in.Confirm != "" {
		release, ok := m.acquireGitOperation(w, r.WithContext(ctx), p, "局部暂存")
		if !ok {
			return
		}
		defer release()
	}
	snap, err := readPartial(ctx, p, in)
	if err != nil {
		writeErr(w, 409, err)
		return
	}
	if in.Version == "" && len(in.Lines) == 0 && in.Confirm == "" {
		writeJSON(w, 200, snap)
		return
	}
	if snap.Version != in.Version {
		writeErr(w, 409, errPartialChanged)
		return
	}
	patch, err := snap.Select(in.Lines, in.Staged)
	if err != nil {
		writeErr(w, 400, err)
		return
	}
	token, err := partialDigest(snap.Version, patch)
	if err != nil || in.Confirm != "" && in.Confirm != token {
		writeErr(w, 409, errPartialChanged)
		return
	}
	raw, err := preparePartial(ctx, snap, patch, in.Confirm != "")
	if err != nil {
		writeErr(w, 409, err)
		return
	}
	if in.Confirm == "" {
		writeJSON(w, 200, map[string]string{"patch": patch, "token": token})
		return
	}
	if err = m.installPartial(ctx, p.ID, in, snap, raw); err != nil {
		writeErr(w, 409, err)
		return
	}
	m.changed("更新了暂存区 · " + p.Name)
	// 索引已替换后，状态读取失败不应误报写入失败。提示刷新，避免再次提交同一批准。
	status, err := m.refreshStatusResponse(ctx, p, snap.root)
	if err != nil {
		writeJSON(w, 200, map[string]bool{"applied": true})
		return
	}
	writeJSON(w, 200, map[string]any{"applied": true, "status": status, "project": p})
}
