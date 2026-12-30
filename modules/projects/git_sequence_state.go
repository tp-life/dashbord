// 序列进度始终由当前工作树的 Git 私有目录和索引重建。只读请求不触发重放，重启后也不依赖服务进程的记忆。
package projects

import (
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"dashbord/modules/projects/domain/repository"
)

// sequenceSnapshot 仅向页面公开进度及可用操作。标记、状态原文及设备目录仅用于本机再次核对。
type sequenceSnapshot struct {
	repository.SequenceState
	Controls                    []string `json:"controls"`
	Step                        string   `json:"step,omitempty"`
	Total                       string   `json:"total,omitempty"`
	Changed                     []string `json:"changed"`
	root, common, meta, version string
	files                       []FileChange
}

// sequenceMarkers 接收 meta（当前工作树 Git 元数据目录），返回固定白名单内的标记或错误。
// 禁止跟随符号链接。对超长待办、外部命令等不确定情况保守停止，不能把不可读的标记当成空闲。
func sequenceMarkers(meta string) (map[string]string, error) {
	found := map[string]string{}
	fs, err := os.OpenRoot(meta)
	if err != nil {
		return nil, errHistoryDrift
	}
	defer fs.Close()
	names := []string{"MERGE_HEAD", "MERGE_MSG", "MERGE_MODE", "MERGE_AUTOSTASH", "CHERRY_PICK_HEAD", "REVERT_HEAD", "REBASE_HEAD", "BISECT_LOG", "rebase-apply", "sequencer", "rebase-merge"}
	for _, part := range []string{"head-name", "orig-head", "onto", "stopped-sha", "msgnum", "end", "git-rebase-todo", "done", "message", "autostash", "update-refs", "strategy", "strategy_opts", "amend", "squash-onto", "rewritten-list"} {
		names = append(names, "rebase-merge/"+part)
	}
	for _, name := range names {
		info, e := fs.Lstat(name)
		if errors.Is(e, os.ErrNotExist) {
			continue
		}
		if e != nil {
			return nil, errors.New("无法读取 Git 操作标记，请在本机核对")
		}
		if info.IsDir() && (name == "rebase-merge" || name == "rebase-apply" || name == "sequencer") {
			found[name] = "."
			continue
		}
		if !info.Mode().IsRegular() || info.Size() > 1<<20 {
			return nil, errors.New("操作标记格式特殊或过大，请在本机核对")
		}
		file, e := fs.Open(name)
		if e != nil {
			return nil, errHistoryDrift
		}
		raw, e := io.ReadAll(io.LimitReader(file, (1<<20)+1))
		file.Close()
		if e != nil || int64(len(raw)) != info.Size() {
			return nil, errHistoryDrift
		}
		found[name] = string(raw)
	}
	return found, nil
}

// classifySequence 接收 view（待填充的工作树快照）、markers（本机标记），无返回值。
// 变基内部也可能保存当前摘取提交，优先使用变基目录。只接管普通线性步骤，不在后台执行外部交互式待办。
func classifySequence(view *sequenceSnapshot, markers map[string]string) {
	// has 接收 name（标记名称），返回文件是否存在，包括空标记，不产生错误。
	has := func(name string) bool { _, ok := markers[name]; return ok }
	// value 接收 name（标记名称），返回剔除外围换行的值，缺失时返回空字符串。
	value := func(name string) string { return strings.TrimSpace(markers[name]) }
	const unsupported = "检测到复杂或不完整的 Git 操作，请在本机核对并结束后刷新"
	if has("BISECT_LOG") || has("rebase-apply") || has("sequencer") || has("MERGE_AUTOSTASH") {
		view.Blocked = unsupported
	}
	switch {
	case has("rebase-merge"):
		view.Kind = "rebase"
		view.Original = value("rebase-merge/orig-head")
		view.Target = value("rebase-merge/onto")
		view.Step, view.Total = value("rebase-merge/msgnum"), value("rebase-merge/end")
		branch := value("rebase-merge/head-name")
		if !strings.HasPrefix(branch, "refs/heads/") || !has("rebase-merge/git-rebase-todo") || has("MERGE_HEAD") || has("REVERT_HEAD") {
			view.Blocked = unsupported
		}
		view.Branch = strings.TrimPrefix(branch, "refs/heads/")
		for _, name := range []string{"autostash", "update-refs", "amend", "squash-onto"} {
			if has("rebase-merge/" + name) {
				view.Blocked = unsupported
			}
		}
		if value("rebase-merge/strategy_opts") != "" {
			view.Blocked = unsupported
		}
		if strategy := value("rebase-merge/strategy"); strategy != "" && strategy != "ort" && strategy != "recursive" {
			view.Blocked = unsupported
		}
		for _, name := range []string{"done", "git-rebase-todo"} {
			for _, row := range strings.Split(value("rebase-merge/"+name), "\n") {
				fields := strings.Fields(row)
				if len(fields) == 0 || strings.HasPrefix(fields[0], "#") {
					continue
				}
				if len(fields) < 2 || fields[0] != "pick" || validSHA(fields[1]) != nil {
					view.Blocked = unsupported
				}
			}
		}
	case has("MERGE_HEAD"):
		view.Kind, view.Target = "merge", value("MERGE_HEAD")
		if has("CHERRY_PICK_HEAD") || has("REVERT_HEAD") {
			view.Blocked = unsupported
		}
	case has("CHERRY_PICK_HEAD"):
		view.Kind, view.Target = "cherry-pick", value("CHERRY_PICK_HEAD")
		if has("REVERT_HEAD") {
			view.Blocked = unsupported
		}
	case has("REVERT_HEAD"):
		view.Kind, view.Target = "revert", value("REVERT_HEAD")
	case has("REBASE_HEAD"):
		view.Blocked = unsupported
	}
	if view.Kind != "" {
		if view.Kind != "rebase" {
			view.Original = view.Head
		}
		for _, oid := range []string{view.Target, view.Original} {
			if validSHA(oid) != nil || len(oid) != len(view.Head) {
				view.Blocked = unsupported
			}
		}
	}
}

// readSequence 接收 ctx（限时请求）和 p（项目快照），返回当前操作、冲突文件清单及版本或 Git 错误。
// 版本含原始标记，下一步即便提交号不变，用户修改了待办、提交消息或冲突索引也需要重新批准。
func readSequence(ctx context.Context, p *Project) (sequenceSnapshot, error) {
	var view sequenceSnapshot
	root, common, err := gitWriteScope(ctx, expandHome(p.LocalDir))
	if err != nil {
		return view, err
	}
	meta, err := workspacePath(ctx, root, "--absolute-git-dir")
	if err != nil {
		return view, err
	}
	view.root, view.common, view.meta = root, common, meta
	ids, err := gitDirectoryIDs(root, common, meta)
	if err != nil {
		return view, err
	}
	markers, err := sequenceMarkers(meta)
	if err != nil {
		return view, err
	}
	raw, err := runGit(ctx, root, "status", "--porcelain=v2", "--branch", "-z", "--untracked-files=all")
	if err != nil {
		return view, err
	}
	st := parseStatus(raw)
	view.Head, view.Branch, view.files = st.HeadSHA, st.Branch, st.Files
	view.Changed, view.Conflicts = []string{}, []string{}
	for _, f := range st.Files {
		view.Changed = append(view.Changed, f.Path)
		switch f.Kind {
		case "conflict":
			view.Conflicts = append(view.Conflicts, f.Path)
		case "untracked":
			view.Untracked++
		default:
			if f.Staged {
				view.Staged++
			}
			if f.Worktree != "." {
				view.Unstaged++
			}
		}
	}
	classifySequence(&view, markers)
	if p.Archived || !standardGitWorkspace() {
		view.Blocked = "请确认项目未归档且使用当前工作树的标准仓库与索引"
	}
	if view.Kind == "rebase" && view.Blocked == "" {
		oid, e := runGit(ctx, root, "rev-parse", "--verify", "refs/heads/"+view.Branch)
		if e != nil || strings.TrimSpace(string(oid)) != view.Original || !st.Detached {
			view.Blocked = "变基的原始分支或提交已改变，请先在本机核对"
		}
	}
	view.Controls = view.SequenceState.Controls()
	view.version, err = partialDigest(p.ID, p.UpdatedAt, root, common, meta, ids, raw, markers)
	return view, err
}

// handleSequenceState 接收 w（响应）与 r（项目状态请求），无返回值。刷新页面只查询进度，读取失败不猜测仓库已恢复。
func (m *Module) handleSequenceState(w http.ResponseWriter, r *http.Request) {
	p, _, ok := m.project(w, r)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), readTimeout)
	defer cancel()
	state, err := readSequence(ctx, p)
	if err != nil {
		writeErr(w, 409, err)
		return
	}
	w.Header().Set("Cache-Control", "private, no-store")
	writeJSON(w, 200, state)
}

// sequenceCopy 是中止或跳过前的单个版本，正文只在当前请求内存中短暂保留，不通过 API 传输。
type sequenceCopy struct {
	path, source string
	data         []byte
}

// sequenceCopies 接收 ctx（请求）、s（真实状态），返回需要保护的普通文件和摘要或阻断错误。
// 冲突标记与用户刚编辑的内容都可能被中止丢弃。未暂存的文件可能同时有另一份仅存在于索引的人工解法，两者分别保留。
func sequenceCopies(ctx context.Context, s sequenceSnapshot) ([]sequenceCopy, string, error) {
	fs, err := os.OpenRoot(s.root)
	if err != nil {
		return nil, "", errHistoryDrift
	}
	defer fs.Close()
	var copies []sequenceCopy
	var keys []string
	remaining := int64(128 << 20)
	for _, f := range s.files {
		if ctx.Err() != nil {
			return nil, "", ctx.Err()
		}
		clean, e := repoPath(s.root, f.Path)
		if e != nil || clean != f.Path || len(clean) > 4096 {
			return nil, "", errors.New("存在无法安全保留的路径，请在本机核对")
		}
		info, e := fs.Lstat(clean)
		if e == nil {
			if !info.Mode().IsRegular() || info.Size() > remaining {
				return nil, "", errors.New("仅支持合计 128 MiB 以内的普通文件，请先手动保存冲突内容")
			}
			file, e := fs.Open(clean)
			if e != nil {
				return nil, "", errHistoryDrift
			}
			raw, e := io.ReadAll(io.LimitReader(file, info.Size()+1))
			file.Close()
			if e != nil || int64(len(raw)) != info.Size() {
				return nil, "", errHistoryDrift
			}
			copies = append(copies, sequenceCopy{clean, "worktree", raw})
			remaining -= info.Size()
		} else if !errors.Is(e, os.ErrNotExist) {
			return nil, "", errHistoryDrift
		}
		if f.Staged && f.Index != "D" {
			object := ":" + clean
			size, e := runGit(ctx, s.root, "cat-file", "-s", object)
			if e != nil {
				return nil, "", errHistoryDrift
			}
			n, e := strconv.ParseInt(strings.TrimSpace(string(size)), 10, 64)
			if e != nil || n < 0 || n > remaining {
				return nil, "", errors.New("暂存文件超过本机恢复副本容量，请先手动另存")
			}
			raw, e := runGit(ctx, s.root, "cat-file", "blob", object)
			if e != nil || int64(len(raw)) != n {
				return nil, "", errHistoryDrift
			}
			copies = append(copies, sequenceCopy{clean, "index", raw})
			remaining -= n
		}
	}
	for _, item := range copies {
		key, e := partialDigest(item.path, item.source, sha256.Sum256(item.data))
		if e != nil {
			return nil, "", e
		}
		keys = append(keys, key)
	}
	digest, err := partialDigest(keys)
	return copies, digest, err
}

// retainSequenceCopies 接收 meta（当前工作树私有目录）和 copies（已核对的版本），返回保存错误。
// 沿用丢弃功能的私有恢复目录。先写来源信息，再完整落盘后改名，失败时不执行中止，也不删除已经保留的版本。
func retainSequenceCopies(meta string, copies []sequenceCopy) error {
	for _, item := range copies {
		dir, err := os.MkdirTemp(meta, recoveryPrefix)
		if err != nil {
			return errors.New("无法创建本机恢复目录")
		}
		tmp := filepath.Join(dir, "pending")
		if os.WriteFile(filepath.Join(dir, "path"), []byte(item.path), 0600) != nil ||
			os.WriteFile(filepath.Join(dir, "source"), []byte(item.source), 0600) != nil ||
			os.WriteFile(tmp, item.data, 0600) != nil || os.Rename(tmp, filepath.Join(dir, "original")) != nil {
			return errors.New("保存本机恢复副本失败，已停止操作，请核对磁盘和目录权限")
		}
	}
	return nil
}
