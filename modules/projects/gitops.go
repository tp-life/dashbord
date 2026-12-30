// 项目 Git 写操作与回收确认共享启动锁，访问仓库前复核项目可见性。
package projects

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
)

// mountGitOps 接收 r（宿主项目路由器），注册仓库及任务工作区操作，无返回值。路由冲突由装配阶段报告。
func (m *Module) mountGitOps(r chi.Router) {
	r.Post("/projects-hub/{id}/tasks/{tid}/delivery", m.handleTaskDelivery)
	r.Get("/projects-hub/{id}/tasks/{tid}/workspace", m.handleTaskWorkspace)
	r.Post("/projects-hub/{id}/tasks/{tid}/workspace", m.handleTaskWorkspace)
	r.Post("/projects-hub/{id}/git/partial", m.handleGitPartial)
	r.Post("/projects-hub/{id}/git/stage", m.handleGitStage)
	r.Post("/projects-hub/{id}/git/unstage", m.handleGitUnstage)
	r.Post("/projects-hub/{id}/git/discard/preview", m.handleDiscardPreview)
	r.Post("/projects-hub/{id}/git/discard", m.handleGitDiscard)
	r.Get("/projects-hub/{id}/git/recoveries", m.handleGitRecoveries)
	r.Post("/projects-hub/{id}/git/commit", m.handleGitCommit)
	r.Get("/projects-hub/{id}/git/worktrees", m.handleWorktrees)
	r.Post("/projects-hub/{id}/git/worktrees/preview", m.handleTreePreview)
	r.Post("/projects-hub/{id}/git/worktrees", m.handleTreeWrite)
	r.Get("/projects-hub/{id}/git/history", m.handleHistoryList)
	r.Post("/projects-hub/{id}/git/history/preview", m.handleHistoryPreview)
	r.Post("/projects-hub/{id}/git/history", m.handleHistoryWrite)
	r.Get("/projects-hub/{id}/git/sequence", m.handleSequenceState)
	r.Post("/projects-hub/{id}/git/sequence/preview", m.handleSequencePreview)
	r.Post("/projects-hub/{id}/git/sequence", m.handleSequenceWrite)
	r.Get("/projects-hub/{id}/git/stashes", m.handleGitStashes)
	r.Post("/projects-hub/{id}/git/stash/preview", m.handleStashPreview)
	r.Post("/projects-hub/{id}/git/stash", m.handleGitStash)
	r.Post("/projects-hub/{id}/git/branch", m.handleGitBranch)
}

// acquireProjectOp 接收响应写入器、已读项目和操作名，返回释放函数与是否取得执行权。冲突直接写入 409。
// 取得启动锁后重新检查可见性，避免预览提交前读到的项目在回收后继续启动写操作。
func (m *Module) acquireProjectOp(w http.ResponseWriter, p *Project, op string) (func(), bool) {
	m.opMu.Lock()
	if cur := m.busy[p.ID]; cur != "" {
		m.opMu.Unlock()
		writeErr(w, http.StatusConflict, fmt.Errorf("%s 正在执行 %s", p.Name, cur))
		return nil, false
	}
	if !m.st.projectVisible(p.ID) {
		m.opMu.Unlock()
		writeErr(w, http.StatusConflict, errBatchChanged)
		return nil, false
	}
	m.busy[p.ID] = op
	m.opMu.Unlock()
	// 无参释放函数只在当前操作退出时执行一次，不返回值或错误。释放后下一次预检才能看到空闲状态。
	return func() {
		m.opMu.Lock()
		delete(m.busy, p.ID)
		m.opMu.Unlock()
	}, true
}

// refreshStatusResponse 接收 ctx（请求上下文）、p（项目）与 dir（工作树），返回 Git 状态或读取错误。
// 先完成 Git 查询，再刷新本机缓存，不在查询期间占用数据库事务。
func (m *Module) refreshStatusResponse(ctx context.Context, p *Project, dir string) (*Status, error) {
	st, err := gitStatus(ctx, dir)
	if err != nil {
		return nil, err
	}
	snap := st.GitSnapshot
	m.store(ctx, p, &snap, dir)
	st.GitSnapshot = snap
	return st, nil
}

// validateRepoPaths 接收 dir（本机根目录）与 paths（仓库相对路径），返回逐字匹配的路径或错误。
// 拒绝会被清理成另一实际文件的输入。调用 Git 时还要关闭路径表达式，避免同名通配符选择其他文件。
func validateRepoPaths(dir string, paths []string) ([]string, error) {
	clean := make([]string, 0, len(paths))
	for _, p := range paths {
		path, err := repoPath(dir, p)
		if err != nil || p != path {
			return nil, errors.New("请指定准确的仓库相对路径")
		}
		clean = append(clean, path)
	}
	return clean, nil
}

// handleGitStage 接收 w（响应流）与 r（整文件暂存请求），无返回值。锁冲突、路径无效或 Git 失败直接返回错误。
func (m *Module) handleGitStage(w http.ResponseWriter, r *http.Request) {
	p, dir, ok := m.project(w, r)
	if !ok {
		return
	}
	var in struct {
		Paths []string `json:"paths"`
		All   bool     `json:"all"`
	}
	if !decode(w, r, &in) {
		return
	}
	release, ok := m.acquireGitOperation(w, r, p, "stage")
	if !ok {
		return
	}
	defer release()

	var err error
	if in.All {
		_, err = runGit(r.Context(), dir, "add", "-A")
	} else {
		paths, perr := validateRepoPaths(dir, in.Paths)
		if perr != nil {
			writeErr(w, http.StatusBadRequest, perr)
			return
		}
		if len(paths) == 0 {
			writeErr(w, http.StatusBadRequest, errors.New("请指定要暂存的文件"))
			return
		}
		args := append([]string{"--literal-pathspecs", "add", "--"}, paths...)
		_, err = runGit(r.Context(), dir, args...)
	}
	if err != nil {
		gitHTTPErr(w, err)
		return
	}
	st, err := m.refreshStatusResponse(r.Context(), p, dir)
	if err != nil {
		gitHTTPErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": st, "project": p})
}

// handleGitUnstage 接收 w（响应流）、r（整文件撤销请求），无返回值。锁或 Git 失败时提示用户核对索引。
func (m *Module) handleGitUnstage(w http.ResponseWriter, r *http.Request) {
	p, dir, ok := m.project(w, r)
	if !ok {
		return
	}
	var in struct {
		Paths []string `json:"paths"`
		All   bool     `json:"all"`
	}
	if !decode(w, r, &in) {
		return
	}
	release, ok := m.acquireGitOperation(w, r, p, "unstage")
	if !ok {
		return
	}
	defer release()

	var err error
	if in.All {
		_, err = runGit(r.Context(), dir, "reset", "HEAD", "--")
		if err != nil {
			// Repository with no commits yet: clear index entries cleanly.
			var ge *gitError
			if errors.As(err, &ge) && strings.Contains(ge.stderr, "ambiguous argument 'HEAD'") {
				_, err = runGit(r.Context(), dir, "rm", "--cached", "-r", "--quiet", ".")
			}
		}
	} else {
		paths, perr := validateRepoPaths(dir, in.Paths)
		if perr != nil {
			writeErr(w, http.StatusBadRequest, perr)
			return
		}
		if len(paths) == 0 {
			writeErr(w, http.StatusBadRequest, errors.New("请指定要取消暂存的文件"))
			return
		}
		args := append([]string{"--literal-pathspecs", "restore", "--staged", "--"}, paths...)
		_, err = runGit(r.Context(), dir, args...)
		if err != nil {
			// 仅在尚无首次提交的分支上允许移除新建索引项。普通恢复失败不能退化成暂存删除。
			ref, refErr := runGit(r.Context(), dir, "symbolic-ref", "-q", "HEAD")
			if refErr != nil || !strings.HasPrefix(string(ref), "refs/heads/") {
				gitHTTPErr(w, err)
				return
			}
			refs, listErr := runGit(r.Context(), dir, "for-each-ref", "--format=%(refname)", strings.TrimSpace(string(ref)))
			if listErr != nil || len(refs) != 0 {
				gitHTTPErr(w, err)
				return
			}
			fallback := append([]string{"--literal-pathspecs", "rm", "--cached", "--"}, paths...)
			if _, ferr := runGit(r.Context(), dir, fallback...); ferr == nil {
				err = nil
			}
		}
	}
	if err != nil {
		gitHTTPErr(w, err)
		return
	}
	st, err := m.refreshStatusResponse(r.Context(), p, dir)
	if err != nil {
		gitHTTPErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": st, "project": p})
}

// StashEntry 是本机 Git 储藏记录，仅用于当前仓库的操作和展示。
type StashEntry struct {
	Ref     string    `json:"ref"`
	OID     string    `json:"oid"`
	Base    string    `json:"base"`
	Message string    `json:"message"`
	At      time.Time `json:"at"`
}

// gitListStashes 接收 ctx（上下文）、dir（工作树），返回储藏记录或 Git 错误。无法解析的非记录行不参与选择。
func gitListStashes(ctx context.Context, dir string) ([]StashEntry, error) {
	out, err := runGit(ctx, dir, "stash", "list", "--format=%gd%x00%H%x00%P%x00%ct%x00%gs")
	if err != nil {
		return nil, err
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	res := make([]StashEntry, 0, len(lines))
	for _, line := range lines {
		if strings.TrimSpace(line) == "" {
			continue
		}
		parts := strings.SplitN(line, "\x00", 5)
		if len(parts) != 5 || len(strings.Fields(parts[2])) < 2 || validSHA(parts[1]) != nil {
			continue
		}
		sec, _ := strconv.ParseInt(parts[3], 10, 64)
		res = append(res, StashEntry{
			Ref: parts[0],
			At:  time.Unix(sec, 0).UTC(),
			OID: parts[1], Base: strings.Fields(parts[2])[0], Message: parts[4],
		})
	}
	return res, nil
}

var stashRefRE = regexp.MustCompile(`^stash@\{\d+\}$`)

// handleGitStashes 接收 w（响应流）、r（列表请求），无返回值。项目绑定失效或 Git 查询失败时返回错误。
func (m *Module) handleGitStashes(w http.ResponseWriter, r *http.Request) {
	_, dir, ok := m.project(w, r)
	if !ok {
		return
	}
	stashes, err := gitListStashes(r.Context(), dir)
	if err != nil {
		gitHTTPErr(w, err)
		return
	}
	w.Header().Set("Cache-Control", "private, no-store")
	writeJSON(w, http.StatusOK, map[string]any{"stashes": stashes})
}

// handleGitBranch 接收 w（响应流）、r（分支命令），无返回值。工作树被占用或分支变化时报告错误。
func (m *Module) handleGitBranch(w http.ResponseWriter, r *http.Request) {
	p, dir, ok := m.project(w, r)
	if !ok {
		return
	}
	var in struct {
		Action    string `json:"action"` // switch | create | delete
		Name      string `json:"name"`
		Base      string `json:"base"`
		AutoStash bool   `json:"auto_stash"`
	}
	if !decode(w, r, &in) {
		return
	}
	name := strings.TrimSpace(in.Name)
	if name == "" {
		writeErr(w, http.StatusBadRequest, errors.New("分支名不能为空"))
		return
	}
	if err := validRef(name); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if _, err := runGit(r.Context(), dir, "check-ref-format", "--branch", name); err != nil {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("无效的分支名：%s", name))
		return
	}

	release, ok := m.acquireGitOperation(w, r, p, "branch")
	if !ok {
		return
	}
	defer release()

	// 在产生储藏副作用前先核对目标，避免无效起点导致用户的工作区被意外清空。
	base := strings.TrimSpace(in.Base)
	if in.Action == "create" && base != "" {
		if err := validRef(base); err != nil {
			writeErr(w, 400, err)
			return
		}
		if _, err := runGit(r.Context(), dir, "rev-parse", "--verify", base+"^{commit}"); err != nil {
			writeErr(w, 409, errors.New("起点无法解析为提交，请刷新分支列表"))
			return
		}
	}
	var saved *StashEntry
	if (in.Action == "switch" || in.Action == "create") && in.AutoStash {
		var err error
		saved, err = saveBranchStash(r.Context(), dir, in.Action, name)
		if err != nil {
			m.changed("请核对分支切换前的储藏 · " + p.Name)
			writeErr(w, 409, err)
			return
		}
	}

	var out []byte
	var err error
	switch in.Action {
	case "switch":
		out, err = runGit(r.Context(), dir, "switch", name)
	case "create":
		args := []string{"switch", "-c", name}
		if base != "" {
			args = append(args, base)
		}
		out, err = runGit(r.Context(), dir, args...)
	case "delete":
		// 只允许安全删除，交给 Git 拒绝含未合并提交的分支。
		out, err = runGit(r.Context(), dir, "branch", "-d", name)
	default:
		writeErr(w, http.StatusBadRequest, errors.New("不支持的分支操作"))
		return
	}
	if err != nil {
		if saved != nil {
			m.changed("切换未完成，已保留储藏 · " + p.Name)
			writeErr(w, 409, fmt.Errorf("切换未完成，请刷新分支，改动保留在变更页 Stash %s，按对象核对后恢复。%s", saved.OID, err))
			return
		}
		gitHTTPErr(w, err)
		return
	}
	st, _ := m.refreshStatusResponse(r.Context(), p, dir)
	refs, _ := gitRefs(r.Context(), dir)
	m.changed("更新了分支 · " + p.Name)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"output":  strings.TrimSpace(string(out)),
		"stashed": saved != nil, "saved": saved,
		"status":  st,
		"refs":    refs,
		"project": p,
	})
}
