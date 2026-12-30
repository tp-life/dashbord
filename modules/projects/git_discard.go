// 丢弃工作区变更前，先核对 Git 的真实分类并将现有原件移到该工作树的私有恢复目录。
// 恢复副本可能包含未提交的密钥或个人文件，只保留在本机 Git 元数据目录中，不放入项目库、同步、备份或活动正文。
package projects

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// discardCommand 中的未跟踪标志只用于核对用户预期，执行分支必须由 Git 状态决定。
type discardCommand struct {
	Path      string `json:"path"`
	Untracked bool   `json:"untracked"`
	Token     string `json:"token"`
}

// discardPlan 是本次丢弃的只读证据，完整本机路径只在服务端使用。已删除文件恢复索引内容时不另建空副本。
type discardPlan struct {
	Token                        string `json:"token"`
	Size                         int64  `json:"size"`
	Missing                      bool   `json:"missing"`
	Untracked                    bool   `json:"untracked"`
	root, meta, original, digest string
}

// recoveryFile 指明本机原件和原相对路径。恢复必须由用户手动核对目标，不能自动覆盖此后的工作。
type recoveryFile struct {
	Path     string    `json:"path"`
	Original string    `json:"original"`
	At       time.Time `json:"at"`
	Source   string    `json:"source,omitempty"`
}

const recoveryPrefix = "dashbord-recovery-"

// discardFingerprint 接收 ctx（限时请求）、path（已核对的普通文件），返回内容摘要、大小或并发修改错误。
// 流式读取限制内存使用，遇到取消立即停止。移动后再次核验原件，捕捉确认期间的保存操作。
func discardFingerprint(ctx context.Context, path string) (string, int64, error) {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return "", 0, errors.New("只支持普通文件，请在本机核对目录或符号链接")
	}
	file, err := os.Open(path)
	if err != nil {
		return "", 0, errPartialChanged
	}
	defer file.Close()
	actual, err := file.Stat()
	if err != nil || !os.SameFile(info, actual) {
		return "", 0, errPartialChanged
	}
	hash := sha256.New()
	buf := make([]byte, 64<<10)
	var size int64
	for {
		if ctx.Err() != nil {
			return "", 0, ctx.Err()
		}
		n, err := file.Read(buf)
		hash.Write(buf[:n])
		size += int64(n)
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", 0, errPartialChanged
		}
	}
	after, err := file.Stat()
	if err != nil || size != info.Size() || !after.ModTime().Equal(info.ModTime()) {
		return "", 0, errPartialChanged
	}
	return hex.EncodeToString(hash.Sum(nil)), size, nil
}

// inspectDiscard 接收 ctx（限时上下文）、p（绑定项目）、cmd（相对路径和预期分类），返回预览或失效原因。
// 不能对任意路径执行删除。索引记录、分支、工作区内容和项目版本共同绑定本次确认。
func inspectDiscard(ctx context.Context, p *Project, cmd discardCommand) (discardPlan, error) {
	var plan discardPlan
	root, common, err := gitWriteScope(ctx, expandHome(p.LocalDir))
	if err != nil {
		return plan, err
	}
	rel, err := repoPath(root, cmd.Path)
	if err != nil || rel != cmd.Path || strings.ContainsAny(rel, "\x00\n\r") || !standardGitWorkspace() || p.Archived {
		return plan, errors.New("无效的工作区文件")
	}
	meta, err := workspacePath(ctx, root, "--absolute-git-dir")
	if err != nil {
		return plan, err
	}
	plan.root, plan.meta, plan.original = root, meta, filepath.Join(root, filepath.FromSlash(rel))
	parent := filepath.Dir(plan.original)
	real, err := filepath.EvalSymlinks(parent)
	if err != nil || real != parent {
		return plan, errors.New("文件父目录不存在或经过符号链接，请在本机核对")
	}
	raw, err := runGit(ctx, root, "--literal-pathspecs", "status", "--porcelain=v2", "--branch", "-z", "--untracked-files=all", "--", rel)
	if err != nil {
		return plan, err
	}
	state := parseStatus(raw)
	if len(state.Files) != 1 || state.Files[0].Path != rel {
		return plan, errPartialChanged
	}
	entry := state.Files[0]
	plan.Untracked = entry.Kind == "untracked"
	plan.Missing = entry.Worktree == "D"
	if plan.Untracked != cmd.Untracked || entry.Kind == "conflict" || (!plan.Untracked && entry.Worktree != "M" && !plan.Missing) {
		return plan, errors.New("文件不再是指定的未跟踪文件或普通未暂存修改，请刷新变更")
	}
	// Git 状态已报告删除时，不能把随后写回的文件当成可覆盖的空位置。
	if plan.Missing {
		if _, err := os.Lstat(plan.original); !errors.Is(err, os.ErrNotExist) {
			return plan, errPartialChanged
		}
	} else {
		plan.digest, plan.Size, err = discardFingerprint(ctx, plan.original)
		if err != nil {
			return plan, err
		}
	}
	ids, err := gitDirectoryIDs(root, common, meta, parent)
	if err != nil {
		return plan, err
	}
	plan.Token, err = partialDigest(p.ID, p.UpdatedAt, root, common, meta, ids, rel, raw, plan.digest)
	return plan, err
}

// keepDiscarded 接收 ctx（请求）、plan（已匹配的预览）和 path（原相对路径），返回恢复指引或错误。
// 先生成仅本机用户可读的目录和来源记录，再原子移动文件。跨盘移动失败不退回复制后删除，避免丢失并发编辑。
func keepDiscarded(ctx context.Context, plan discardPlan, path string) (*recoveryFile, error) {
	if plan.Missing {
		return nil, nil
	}
	dir, err := os.MkdirTemp(plan.meta, recoveryPrefix)
	if err != nil {
		return nil, errors.New("无法创建本机恢复目录，已停止")
	}
	record := &recoveryFile{Path: path, Original: filepath.Join(dir, "original"), At: time.Now().UTC()}
	source := filepath.Join(dir, "path")
	if err = os.WriteFile(source, []byte(path), 0600); err != nil || ctx.Err() != nil || os.Rename(plan.original, record.Original) != nil {
		_ = os.Remove(source)
		_ = os.Remove(dir)
		return nil, errors.New("无法安全移动原件，请核对权限、磁盘和工作区状态")
	}
	actual, _, err := discardFingerprint(ctx, record.Original)
	if err != nil || actual != plan.digest {
		return record, errors.New("移动时检测到文件变化，原件已保留，请从本机恢复列表核对")
	}
	return record, nil
}

// handleDiscardPreview 接收 w（响应）、r（目标路径），返回核对摘要或当前状态冲突，不写工作区。
func (m *Module) handleDiscardPreview(w http.ResponseWriter, r *http.Request) {
	p, _, ok := m.project(w, r)
	if !ok {
		return
	}
	var cmd discardCommand
	if !decode(w, r, &cmd) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), readTimeout)
	defer cancel()
	view, err := inspectDiscard(ctx, p, cmd)
	if err != nil {
		writeErr(w, 409, err)
		return
	}
	w.Header().Set("Cache-Control", "private, no-store")
	writeJSON(w, 200, view)
}

// handleGitDiscard 接收 w（响应流）与 r（含预览摘要的确认），无返回值。仓库锁内重读真实分类，过期或未预览时拒绝。
// 恢复暂存区内容只使用不带强制覆盖的 checkout-index，外部工具在移动后新建的文件不能被覆盖。
func (m *Module) handleGitDiscard(w http.ResponseWriter, r *http.Request) {
	p, dir, ok := m.project(w, r)
	if !ok {
		return
	}
	var cmd discardCommand
	if !decode(w, r, &cmd) {
		return
	}
	if cmd.Token == "" {
		writeErr(w, 409, errors.New("请先核对丢弃范围和恢复方式"))
		return
	}
	release, ok := m.acquireGitOperation(w, r, p, "discard")
	if !ok {
		return
	}
	defer release()
	ctx, cancel := context.WithTimeout(r.Context(), readTimeout)
	defer cancel()
	plan, err := inspectDiscard(ctx, p, cmd)
	if err != nil || plan.Token != cmd.Token {
		writeErr(w, 409, errPartialChanged)
		return
	}
	receipt, err := keepDiscarded(ctx, plan, cmd.Path)
	if receipt != nil {
		defer m.changed("已保留本机恢复副本 · " + p.Name)
	}
	if err != nil {
		writeErr(w, 409, err)
		return
	}
	if !plan.Untracked {
		if _, err = runGit(ctx, plan.root, "--literal-pathspecs", "checkout-index", "--", cmd.Path); err != nil {
			message := "未能还原索引内容，请刷新后核对当前文件"
			if receipt != nil {
				message += "。请打开本机恢复列表核对原件"
			}
			writeErr(w, 409, errors.New(message))
			return
		}
	}
	if receipt == nil {
		m.changed("已还原工作区文件 · " + p.Name)
	}
	status, _ := m.refreshStatusResponse(ctx, p, dir)
	w.Header().Set("Cache-Control", "private, no-store")
	writeJSON(w, 200, map[string]any{"status": status, "project": p, "recovery": receipt})
}

// handleGitRecoveries 接收 w（本机响应）与 r（项目请求），无返回值。只列出当前工作树保留的原件及来源，不读取内容。
// 页面刷新或进程重启后可重新定位文件。目录失效或原件被人工移走时跳过该项，禁止跟随指向其他位置的链接。
func (m *Module) handleGitRecoveries(w http.ResponseWriter, r *http.Request) {
	_, dir, ok := m.project(w, r)
	if !ok {
		return
	}
	root, _, err := gitWriteScope(r.Context(), dir)
	if err != nil {
		writeErr(w, 409, err)
		return
	}
	meta, err := workspacePath(r.Context(), root, "--absolute-git-dir")
	if err != nil {
		gitHTTPErr(w, err)
		return
	}
	entries, err := os.ReadDir(meta)
	if err != nil {
		writeErr(w, 409, errors.New("无法读取本机恢复目录"))
		return
	}
	rows := []recoveryFile{}
	for _, entry := range entries {
		if !entry.IsDir() || !strings.HasPrefix(entry.Name(), recoveryPrefix) {
			continue
		}
		base := filepath.Join(meta, entry.Name())
		original, source := filepath.Join(base, "original"), filepath.Join(base, "path")
		info, err := os.Lstat(original)
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		ref, err := os.Lstat(source)
		if err != nil || !ref.Mode().IsRegular() || ref.Size() > 4096 {
			continue
		}
		name, err := readHead(source, 4096)
		if err != nil {
			continue
		}
		path, err := repoPath(root, string(name))
		if err != nil || path != string(name) {
			continue
		}
		// 序列中止可能同时保留工作区和索引版本。仅接受两个固定标签，不能把任意文件内容回传给浏览器。
		kind := ""
		label := filepath.Join(base, "source")
		if stat, e := os.Lstat(label); e == nil && stat.Mode().IsRegular() && stat.Size() <= 8 {
			if data, e := readHead(label, 9); e == nil && (string(data) == "index" || string(data) == "worktree") {
				kind = string(data)
			}
		}
		rows = append(rows, recoveryFile{Path: path, Original: original, At: ref.ModTime(), Source: kind})
	}
	// a、b（恢复记录）按生成时间倒序比较，返回顺序值，无错误。
	slices.SortFunc(rows, func(a, b recoveryFile) int { return b.At.Compare(a.At) })
	w.Header().Set("Cache-Control", "private, no-store")
	writeJSON(w, 200, map[string]any{"files": rows})
}
