// 项目 Git 写操作与回收确认共享启动锁，访问仓库前复核项目可见性。
package projects

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
)

func (m *Module) mountGitOps(r chi.Router) {
	r.Post("/projects-hub/{id}/git/stage", m.handleGitStage)
	r.Post("/projects-hub/{id}/git/unstage", m.handleGitUnstage)
	r.Post("/projects-hub/{id}/git/discard", m.handleGitDiscard)
	r.Post("/projects-hub/{id}/git/commit", m.handleGitCommit)
	r.Get("/projects-hub/{id}/git/stashes", m.handleGitStashes)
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

func validateRepoPaths(dir string, paths []string) ([]string, error) {
	clean := make([]string, 0, len(paths))
	for _, p := range paths {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if _, err := repoPath(dir, p); err != nil {
			return nil, err
		}
		clean = append(clean, p)
	}
	return clean, nil
}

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
	release, ok := m.acquireProjectOp(w, p, "stage")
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
		args := append([]string{"add", "--"}, paths...)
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
	release, ok := m.acquireProjectOp(w, p, "unstage")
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
		args := append([]string{"restore", "--staged", "--"}, paths...)
		_, err = runGit(r.Context(), dir, args...)
		if err != nil {
			// Fallback for unborn HEAD or older git.
			fallback := append([]string{"rm", "--cached", "--"}, paths...)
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

func (m *Module) handleGitDiscard(w http.ResponseWriter, r *http.Request) {
	p, dir, ok := m.project(w, r)
	if !ok {
		return
	}
	var in struct {
		Path      string `json:"path"`
		Untracked bool   `json:"untracked"`
	}
	if !decode(w, r, &in) {
		return
	}
	rel, err := repoPath(dir, strings.TrimSpace(in.Path))
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	abs := filepath.Join(dir, filepath.FromSlash(rel))
	release, ok := m.acquireProjectOp(w, p, "discard")
	if !ok {
		return
	}
	defer release()

	if in.Untracked {
		fi, serr := os.Lstat(abs)
		if serr != nil {
			writeErr(w, http.StatusBadRequest, fmt.Errorf("无法读取文件：%w", serr))
			return
		}
		if fi.IsDir() {
			writeErr(w, http.StatusBadRequest, errors.New("出于安全限制，暂不支持直接删除未跟踪目录"))
			return
		}
		if rerr := os.Remove(abs); rerr != nil {
			writeErr(w, http.StatusInternalServerError, rerr)
			return
		}
	} else {
		if _, err := runGit(r.Context(), dir, "checkout", "--", rel); err != nil {
			gitHTTPErr(w, err)
			return
		}
	}
	st, err := m.refreshStatusResponse(r.Context(), p, dir)
	if err != nil {
		gitHTTPErr(w, err)
		return
	}
	m.changed("丢弃了文件改动 · " + p.Name)
	writeJSON(w, http.StatusOK, map[string]any{"status": st, "project": p})
}

func (m *Module) handleGitCommit(w http.ResponseWriter, r *http.Request) {
	p, dir, ok := m.project(w, r)
	if !ok {
		return
	}
	var in struct {
		Message string `json:"message"`
		Amend   bool   `json:"amend"`
	}
	if !decode(w, r, &in) {
		return
	}
	msg := strings.TrimSpace(in.Message)
	if msg == "" {
		writeErr(w, http.StatusBadRequest, errors.New("提交说明不能为空"))
		return
	}
	release, ok := m.acquireProjectOp(w, p, "commit")
	if !ok {
		return
	}
	defer release()

	args := []string{"commit", "-m", msg}
	if in.Amend {
		args = append(args, "--amend")
	}
	out, err := runGit(r.Context(), dir, args...)
	if err != nil {
		gitHTTPErr(w, err)
		return
	}
	st, err := m.refreshStatusResponse(r.Context(), p, dir)
	if err != nil {
		gitHTTPErr(w, err)
		return
	}
	m.changed("提交了代码 · " + p.Name)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"output":  strings.TrimSpace(string(out)),
		"status":  st,
		"project": p,
	})
}

// StashEntry represents one git stash entry.
type StashEntry struct {
	Ref     string    `json:"ref"`
	Message string    `json:"message"`
	At      time.Time `json:"at"`
}

func gitListStashes(ctx context.Context, dir string) ([]StashEntry, error) {
	out, err := runGit(ctx, dir, "stash", "list", "--format=%gd%x00%ct%x00%gs")
	if err != nil {
		return nil, err
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	res := make([]StashEntry, 0, len(lines))
	for _, line := range lines {
		if strings.TrimSpace(line) == "" {
			continue
		}
		parts := strings.SplitN(line, "\x00", 3)
		if len(parts) < 3 {
			continue
		}
		sec, _ := strconv.ParseInt(parts[1], 10, 64)
		res = append(res, StashEntry{
			Ref:     parts[0],
			At:      time.Unix(sec, 0).UTC(),
			Message: parts[2],
		})
	}
	return res, nil
}

var stashRefRE = regexp.MustCompile(`^stash@\{\d+\}$`)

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
	writeJSON(w, http.StatusOK, map[string]any{"stashes": stashes})
}

func (m *Module) handleGitStash(w http.ResponseWriter, r *http.Request) {
	p, dir, ok := m.project(w, r)
	if !ok {
		return
	}
	var in struct {
		Action           string `json:"action"` // push | pop | apply | drop
		Ref              string `json:"ref"`
		Message          string `json:"message"`
		IncludeUntracked bool   `json:"include_untracked"`
	}
	if !decode(w, r, &in) {
		return
	}
	release, ok := m.acquireProjectOp(w, p, "stash")
	if !ok {
		return
	}
	defer release()

	var args []string
	switch in.Action {
	case "push":
		args = []string{"stash", "push"}
		if in.IncludeUntracked {
			args = append(args, "-u")
		}
		if msg := strings.TrimSpace(in.Message); msg != "" {
			args = append(args, "-m", msg)
		}
	case "pop", "apply", "drop":
		args = []string{"stash", in.Action}
		if ref := strings.TrimSpace(in.Ref); ref != "" {
			if !stashRefRE.MatchString(ref) {
				writeErr(w, http.StatusBadRequest, errors.New("无效的 stash 引用"))
				return
			}
			args = append(args, ref)
		}
	default:
		writeErr(w, http.StatusBadRequest, errors.New("不支持的 stash 操作"))
		return
	}

	out, err := runGit(r.Context(), dir, args...)
	if err != nil {
		gitHTTPErr(w, err)
		return
	}
	st, _ := m.refreshStatusResponse(r.Context(), p, dir)
	stashes, _ := gitListStashes(r.Context(), dir)
	m.changed("更新了 Stash · " + p.Name)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"output":  strings.TrimSpace(string(out)),
		"status":  st,
		"stashes": stashes,
		"project": p,
	})
}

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

	release, ok := m.acquireProjectOp(w, p, "branch")
	if !ok {
		return
	}
	defer release()

	stashed := false
	if (in.Action == "switch" || in.Action == "create") && in.AutoStash {
		if st, serr := gitStatus(r.Context(), dir); serr == nil && st.Dirty() {
			if _, serr = runGit(r.Context(), dir, "stash", "push", "-u", "-m", "dashbord auto-stash before switching to "+name); serr != nil {
				gitHTTPErr(w, serr)
				return
			}
			stashed = true
		}
	}

	var out []byte
	var err error
	switch in.Action {
	case "switch":
		out, err = runGit(r.Context(), dir, "switch", name)
	case "create":
		args := []string{"switch", "-c", name}
		if base := strings.TrimSpace(in.Base); base != "" {
			if berr := validRef(base); berr != nil {
				writeErr(w, http.StatusBadRequest, berr)
				return
			}
			args = append(args, base)
		}
		out, err = runGit(r.Context(), dir, args...)
	case "delete":
		// Safety boundary: strictly use `-d` (merged-only), never `-D`.
		out, err = runGit(r.Context(), dir, "branch", "-d", name)
	default:
		writeErr(w, http.StatusBadRequest, errors.New("不支持的分支操作"))
		return
	}
	if err != nil {
		gitHTTPErr(w, err)
		return
	}
	st, _ := m.refreshStatusResponse(r.Context(), p, dir)
	refs, _ := gitRefs(r.Context(), dir)
	m.changed("更新了分支 · " + p.Name)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"output":  strings.TrimSpace(string(out)),
		"stashed": stashed,
		"status":  st,
		"refs":    refs,
		"project": p,
	})
}
