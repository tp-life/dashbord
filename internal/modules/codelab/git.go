package codelab

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"dashbord/internal/store"

	"github.com/go-chi/chi/v5"
)

const cloneTimeout = 20 * time.Minute

// cloneMarker is written into .git of every clone made here. Only such directories (and everything
// below the module's own data directory) may be switched to another version: a custom clone root can
// be a folder the user works in.
const cloneMarker = "dashbord-clone"

// errPinnedMissing: the commit recorded for the repository cannot be fetched from its remote.
var errPinnedMissing = errors.New("取不到记录的版本")

var commitSHARe = regexp.MustCompile(`^[0-9a-f]{7,40}$`)

// CloneStatus is the state of the background clone of one repository. It describes work on this
// machine only, so it lives in memory and is never synced.
type CloneStatus struct {
	Running bool   `json:"running"`
	Error   string `json:"error,omitempty"`
	// PinnedMissing offers to take the newest version instead of the recorded commit.
	PinnedMissing bool `json:"pinned_missing,omitempty"`
}

func (m *Module) cloneStatus(repoID string) *CloneStatus {
	m.cloneMu.Lock()
	defer m.cloneMu.Unlock()
	if st, ok := m.clones[repoID]; ok {
		cp := *st
		return &cp
	}
	return nil
}

// beginGit reserves a repository for one clone or version switch at a time.
func (m *Module) beginGit(repoID string) bool {
	m.cloneMu.Lock()
	defer m.cloneMu.Unlock()
	if st := m.clones[repoID]; st != nil && st.Running {
		return false
	}
	m.clones[repoID] = &CloneStatus{Running: true}
	return true
}

func (m *Module) endGit(repoID string, err error) {
	m.cloneMu.Lock()
	defer m.cloneMu.Unlock()
	if err == nil {
		delete(m.clones, repoID)
		return
	}
	m.clones[repoID] = &CloneStatus{Error: err.Error(), PinnedMissing: errors.Is(err, errPinnedMissing)}
}

// startClone clones in the background, so closing the page does not interrupt it.
func (m *Module) startClone(rp store.CodelabRepo, useLatest bool) {
	if !m.beginGit(rp.ID) {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(m.ctx, cloneTimeout)
		defer cancel()
		_, err := m.cloneRepo(ctx, &rp, useLatest)
		m.endGit(rp.ID, err)
		m.emitChanged()
	}()
}

// cloneRepo makes the repository available on this machine at its recorded commit. The recorded
// commit is shared between devices, so it is only written when there was none or with useLatest.
func (m *Module) cloneRepo(ctx context.Context, rp *store.CodelabRepo, useLatest bool) (string, error) {
	remoteURL := strings.TrimSpace(rp.RemoteURL)
	if err := validateGitRemoteURL(remoteURL); err != nil {
		return "", err
	}
	for _, ref := range []string{rp.Ref, rp.Commit} {
		if err := validateGitRef(ref); err != nil {
			return "", err
		}
	}
	dest, err := safeCloneDest(m.cloneRoot(), remoteURL)
	if err != nil {
		return "", err
	}
	want := rp.Commit
	if useLatest {
		want = ""
	}

	if _, err := os.Stat(dest); err == nil {
		if gitHeadCommit(dest) == "" {
			return "", fmt.Errorf("目录 %s 已存在，但不是完整的 Git 仓库。请移走或改名后重试", dest)
		}
		if got := gitOriginURL(dest); store.CanonicalRepoRemote(got) != store.CanonicalRepoRemote(remoteURL) {
			return "", fmt.Errorf("目录 %s 已被另一个仓库（%s）占用。请移走或改名后重试", dest, got)
		}
		if !m.ownsDir(dest) {
			if want != "" && !sameCommit(gitHeadCommit(dest), want) {
				return "", fmt.Errorf("目录 %s 不是由 Dashbord 克隆的，不会切换它的版本（当前 %s，需要 %s）", dest, gitHeadCommit(dest), want)
			}
		} else if want != "" {
			if err := checkoutCommit(ctx, dest, want); err != nil {
				return "", err
			}
		} else if rp.Ref != "" {
			if err := checkoutRef(ctx, dest, rp.Ref); err != nil {
				return "", err
			}
		}
	} else {
		if err := freshClone(ctx, remoteURL, rp.Ref, want, dest); err != nil {
			return "", err
		}
	}

	cur, err := m.Store.GetCodelabRepo(rp.ID)
	if err != nil {
		return "", errors.New("仓库已被删除") // removed while cloning: do not bring it back
	}
	if want == "" {
		if sha := gitHeadCommit(dest); sha != "" && !sameCommit(sha, cur.Commit) {
			cur.Commit = sha
			if _, err := m.Store.SaveCodelabRepo(*cur); err != nil {
				return "", err
			}
		}
	}
	return dest, m.Store.SaveCodelabRepoLocal(store.CodelabRepoLocal{RepoID: rp.ID, LocalDir: dest, Source: "clone"})
}

// freshClone clones next to dest and renames at the end, so dest is never a half-finished clone.
func freshClone(ctx context.Context, remoteURL, ref, commit, dest string) error {
	parent := filepath.Dir(dest)
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return err
	}
	prefix := "." + filepath.Base(dest) + ".partial-"
	if old, _ := filepath.Glob(filepath.Join(parent, prefix+"*")); len(old) > 0 {
		for _, dir := range old { // left behind by a crash; clones of one repository never overlap
			_ = os.RemoveAll(dir)
		}
	}
	tmp, err := os.MkdirTemp(parent, prefix)
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)

	args := []string{"clone", "--depth", "1"}
	refIsCommit := commitSHARe.MatchString(ref)
	if ref != "" && !refIsCommit {
		args = append(args, "--branch", ref)
	}
	if out, err := runGit(ctx, "", append(args, "--", remoteURL, tmp)...); err != nil {
		if strings.Contains(out, "Remote branch") && strings.Contains(out, "not found") {
			return fmt.Errorf("仓库里没有名为「%s」的分支或标签", ref)
		}
		return fmt.Errorf("git clone 失败: %s", gitFailure(ctx, out, err))
	}
	if commit == "" && refIsCommit {
		commit = ref
	}
	if commit != "" {
		if err := checkoutCommit(ctx, tmp, commit); err != nil {
			return err
		}
	}
	if err := os.WriteFile(filepath.Join(tmp, ".git", cloneMarker), []byte("cloned by dashbord\n"), 0o644); err != nil {
		return err
	}
	if err := os.Chmod(tmp, 0o755); err != nil { // MkdirTemp makes it private
		return err
	}
	return os.Rename(tmp, dest)
}

// checkoutCommit checks out a possibly abbreviated commit, fetching older history when needed:
// a remote only serves single commits by their full SHA.
func checkoutCommit(ctx context.Context, dir, sha string) error {
	if sameCommit(gitHeadCommit(dir), sha) {
		return nil
	}
	has := func() bool {
		_, err := runGit(ctx, dir, "rev-parse", "--verify", "--quiet", sha+"^{commit}")
		return err == nil
	}
	if !has() && len(sha) == 40 {
		_, _ = runGit(ctx, dir, "fetch", "--depth", "1", "origin", sha)
	}
	if !has() {
		args := []string{"fetch", "--tags", "--force"}
		if out, _ := runGit(ctx, dir, "rev-parse", "--is-shallow-repository"); strings.TrimSpace(out) == "true" {
			args = append(args, "--unshallow")
		}
		_, _ = runGit(ctx, dir, append(args, "origin", "+refs/heads/*:refs/remotes/origin/*")...)
	}
	if !has() {
		if ctx.Err() != nil {
			return errors.New("拉取超时或已取消")
		}
		return fmt.Errorf("%w %s，远端可能已改写历史，或网络不可用", errPinnedMissing, sha)
	}
	if out, err := runGit(ctx, dir, "checkout", "--detach", sha); err != nil {
		return fmt.Errorf("切换版本失败: %s", gitFailure(ctx, out, err))
	}
	return nil
}

// checkoutRef fetches a branch, tag or commit from the remote and checks it out.
func checkoutRef(ctx context.Context, dir, ref string) error {
	if out, err := runGit(ctx, dir, "fetch", "--depth", "1", "origin", ref); err != nil {
		if commitSHARe.MatchString(ref) {
			return checkoutCommit(ctx, dir, ref)
		}
		if strings.Contains(out, "couldn't find remote ref") {
			return fmt.Errorf("仓库里没有名为「%s」的分支或标签", ref)
		}
		return fmt.Errorf("拉取版本失败: %s", gitFailure(ctx, out, err))
	}
	if out, err := runGit(ctx, dir, "checkout", "--detach", "FETCH_HEAD"); err != nil {
		return fmt.Errorf("切换版本失败: %s", gitFailure(ctx, out, err))
	}
	return nil
}

func (m *Module) handleCloneRepo(w http.ResponseWriter, r *http.Request) {
	rp, err := m.Store.GetCodelabRepo(chi.URLParam(r, "id"))
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "仓库不存在"})
		return
	}
	if err := validateGitRemoteURL(rp.RemoteURL); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	m.startClone(*rp, r.URL.Query().Get("latest") == "1")
	m.emitChanged()
	writeJSON(w, http.StatusAccepted, map[string]any{"clone": m.cloneStatus(rp.ID)})
}

// handleCheckoutRepo switches the version and/or the focus directory of a repository. Versions are
// only switched in directories cloned by Dashbord, never in the user's own project directories.
func (m *Module) handleCheckoutRepo(w http.ResponseWriter, r *http.Request) {
	rp, err := m.Store.GetCodelabRepo(chi.URLParam(r, "id"))
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "仓库不存在"})
		return
	}
	var body struct {
		Ref    string  `json:"ref"`
		Subdir *string `json:"subdir"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if rp.LocalDir == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "仓库尚未克隆到本机"})
		return
	}
	if !m.beginGit(rp.ID) {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "正在克隆或切换版本，请稍候"})
		return
	}
	defer m.endGit(rp.ID, nil)

	if ref := strings.TrimSpace(body.Ref); ref != "" {
		if err := validateGitRef(ref); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		if rp.Source != "clone" || !m.ownsDir(rp.LocalDir) {
			writeJSON(w, http.StatusConflict, map[string]string{"error": "这是你自己的项目目录，源码模块不会切换它的版本。请在项目里用 Git 切换"})
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), cloneTimeout)
		defer cancel()
		if err := checkoutRef(ctx, rp.LocalDir, ref); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		rp.Ref = ref
		rp.Commit = gitHeadCommit(rp.LocalDir)
	}
	var subErr error
	if body.Subdir != nil {
		sub := strings.Trim(strings.TrimSpace(*body.Subdir), "/")
		if sub != "" {
			full, _, err := resolveSafeRepoPath(rp.LocalDir, sub)
			if st, serr := os.Stat(full); err != nil || serr != nil || !st.IsDir() {
				subErr = fmt.Errorf("这个版本里没有目录「%s」", sub)
			}
		}
		if subErr == nil {
			rp.Subdir = sub
		}
	}
	// A wrong directory must not lose the version that was just checked out.
	if _, err := m.Store.SaveCodelabRepo(*rp); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	m.emitChanged()
	if subErr != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": subErr.Error()})
		return
	}
	full, _ := m.Store.GetCodelabRepo(rp.ID)
	writeJSON(w, http.StatusOK, full)
}

// ownsDir reports whether dir was cloned by Dashbord.
func (m *Module) ownsDir(dir string) bool {
	if _, err := os.Stat(filepath.Join(dir, ".git", cloneMarker)); err == nil {
		return true
	}
	root, err := filepath.Abs(filepath.Join(m.DataDir, "codelab")) // clones from before the marker existed
	if err != nil {
		return false
	}
	abs, err := filepath.Abs(dir)
	return err == nil && strings.HasPrefix(abs, root+string(os.PathSeparator))
}

// sameCommit compares possibly abbreviated SHAs (the abbreviation length differs between clones).
func sameCommit(a, b string) bool {
	if len(a) < 7 || len(b) < 7 {
		return a == b
	}
	return strings.HasPrefix(a, b) || strings.HasPrefix(b, a)
}

func runGit(ctx context.Context, dir string, args ...string) (string, error) {
	if dir != "" {
		args = append([]string{"-C", dir}, args...)
	}
	cmd := exec.CommandContext(ctx, "git", args...)
	// A missing repository must fail instead of waiting for a password nobody can type; messages are
	// matched above, so they must be English.
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "LC_ALL=C")
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func gitFailure(ctx context.Context, out string, err error) string {
	if ctx.Err() != nil {
		return "超时或已取消"
	}
	if out = strings.TrimSpace(out); out != "" {
		return truncateRunes(out, 600)
	}
	return err.Error()
}
