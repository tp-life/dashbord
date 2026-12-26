package projects

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/tp-life/workbench/events"
	"github.com/tp-life/workbench/module"

	"github.com/go-chi/chi/v5"
)

const (
	ciTick       = 20 * time.Second
	ciIdlePoll   = 5 * time.Minute
	ciCachedRuns = 30
)

// TypeCIFinished is published when a watched workflow run completes.
const TypeCIFinished = "projects.ci"

// ciState is the cached recent runs of one project.
type ciState struct {
	repo    string
	runs    []WorkflowRun
	fetched time.Time
	err     string
}

func (s *ciState) active() bool {
	for i := range s.runs {
		if s.runs[i].Active() {
			return true
		}
	}
	return false
}

type ciCache struct {
	mu sync.Mutex
	by map[string]*ciState // project id
}

// ---------------------------------------------------------------- watcher

// ciLoop polls GitHub for projects with a repository: every 20 s while runs are in progress,
// otherwise every 5 minutes. Finished runs become events (notification center / activity).
func (m *Module) ciLoop(stop <-chan struct{}) {
	t := time.NewTicker(ciTick)
	defer t.Stop()
	for {
		select {
		case <-stop:
			return
		case <-t.C:
			m.pollAllCI(context.Background())
		}
	}
}

func (m *Module) pollAllCI(ctx context.Context) {
	if _, _, err := m.gh.auth.token(ctx); err != nil {
		return // no credentials: nothing to watch
	}
	list, err := m.st.ListProjects()
	if err != nil {
		return
	}
	for i := range list {
		p := &list[i]
		if p.Archived || p.GithubRepo == "" {
			continue
		}
		m.ci.mu.Lock()
		st := m.ci.by[p.ID]
		due := st == nil || st.repo != p.GithubRepo || st.active() || time.Since(st.fetched) > ciIdlePoll
		m.ci.mu.Unlock()
		if due {
			_, _ = m.refreshCI(ctx, p)
		}
	}
}

func (m *Module) githubClientFor(ctx context.Context, rr ResolvedRemote) (*githubClient, error) {
	if rr.AccountID == "" || rr.AccountID == BuiltinGitHubAccountID || strings.TrimSpace(rr.Token) == "" {
		return m.gh, nil
	}
	hc, err := m.providerHTTPClient(ctx, rr.ViaProxy)
	if err != nil {
		return nil, err
	}
	c := newGitHubClient(&githubAuth{st: m.st, fixed: rr.Token})
	c.base = m.githubAPIBase(rr)
	c.http = hc
	return c, nil
}

// refreshCI fetches the latest runs of p, updates the cache and announces runs that finished
// since the previous fetch.
func (m *Module) refreshCI(ctx context.Context, p *Project) ([]WorkflowRun, error) {
	rr := m.resolveProjectRemote(ctx, p)
	repo := p.GithubRepo
	if repo == "" && rr.Provider == GitProviderGitHub {
		repo = rr.RepoPath
	}
	gh, err := m.githubClientFor(ctx, rr)
	if err != nil {
		return nil, err
	}
	runs, _, err := gh.runs(ctx, repo, RunFilter{PerPage: ciCachedRuns})
	m.ci.mu.Lock()
	prev := m.ci.by[p.ID]
	if err != nil {
		if prev != nil && prev.repo == p.GithubRepo {
			prev.err, prev.fetched = err.Error(), time.Now()
		} else {
			m.ci.by[p.ID] = &ciState{repo: p.GithubRepo, err: err.Error(), fetched: time.Now(), runs: []WorkflowRun{}}
		}
		m.ci.mu.Unlock()
		return nil, err
	}
	m.ci.by[p.ID] = &ciState{repo: p.GithubRepo, runs: runs, fetched: time.Now()}
	m.ci.mu.Unlock()

	if prev == nil || prev.repo != p.GithubRepo {
		return runs, nil // first look: baseline only
	}
	wasActive := map[int64]bool{}
	for i := range prev.runs {
		if prev.runs[i].Active() {
			wasActive[prev.runs[i].ID] = true
		}
	}
	changed := false
	for i := range runs {
		r := &runs[i]
		if r.Active() {
			if !wasActive[r.ID] {
				changed = true
			}
			continue
		}
		if !wasActive[r.ID] {
			continue
		}
		changed = true
		sev, verb := events.SeverityOK, "通过"
		switch r.Conclusion {
		case "failure", "timed_out", "startup_failure":
			sev, verb = events.SeverityError, "失败"
		case "cancelled":
			sev, verb = events.SeverityWarn, "已取消"
		case "skipped", "neutral":
			sev, verb = events.SeverityInfo, "已跳过"
		}
		m.publish(events.Event{
			Type: TypeCIFinished, Source: m.ID(), Severity: sev,
			Summary: fmt.Sprintf("%s · %s #%d %s", p.Name, r.Name, r.RunNumber, verb),
			Detail:  fmt.Sprintf("%s · %s · %s", r.DisplayTitle, r.HeadBranch, shortSHA(r.HeadSHA)),
			Link:    &events.Link{Module: "projects", Tab: p.ID, Ref: fmt.Sprintf("run:%d", r.ID)},
		})
	}
	if changed {
		m.changed(p.Name + " 的 CI 状态有变化")
	}
	return runs, nil
}

// ciAlerts reports projects whose latest completed run of a workflow on the default branch failed.
func (m *Module) ciAlerts(list []Project) (alerts []module.Alert, failing int) {
	m.ci.mu.Lock()
	defer m.ci.mu.Unlock()
	for _, p := range list {
		st := m.ci.by[p.ID]
		if p.Archived || st == nil || st.repo != p.GithubRepo {
			continue
		}
		seen := map[int64]bool{}
		for _, r := range st.runs { // newest first
			if r.Active() || seen[r.WorkflowID] || (p.DefaultBranch != "" && r.HeadBranch != p.DefaultBranch) {
				continue
			}
			seen[r.WorkflowID] = true
			if r.Conclusion == "failure" || r.Conclusion == "timed_out" {
				failing++
				alerts = append(alerts, module.Alert{
					ID: fmt.Sprintf("projects.%s.ci.%d", p.ID, r.WorkflowID), Severity: module.ToneError,
					Title:  fmt.Sprintf("%s · %s 失败", p.Name, r.Name),
					Detail: fmt.Sprintf("#%d %s（%s）", r.RunNumber, r.DisplayTitle, r.HeadBranch),
					Link:   &module.Link{Module: "projects", Tab: p.ID},
				})
			}
		}
	}
	return alerts, failing
}

// ---------------------------------------------------------------- HTTP

func (m *Module) mountCI(r chi.Router) {
	r.Get("/projects-hub/{id}/ci/local", m.handleLocalCI)
	r.Get("/projects-hub/{id}/ci/local/{file}", m.handleWorkflowFile)
	r.Put("/projects-hub/{id}/ci/local/{file}", m.handleSaveWorkflowFile)
	r.Get("/projects-hub/{id}/ci/workflows", m.handleWorkflows)
	r.Get("/projects-hub/{id}/ci/runs", m.handleRuns)
	r.Get("/projects-hub/{id}/ci/commits", m.handleCommitCI)
	r.Get("/projects-hub/{id}/ci/runs/{rid}/jobs", m.handleJobs)
	r.Get("/projects-hub/{id}/ci/jobs/{jid}/log", m.handleJobLog)
	r.Post("/projects-hub/{id}/ci/runs/{rid}/{action}", m.handleRunAction)
	r.Post("/projects-hub/{id}/ci/dispatch", m.handleDispatch)
	r.Get("/projects-hub/{id}/ci/templates", m.handleTemplates)
	r.Post("/projects-hub/{id}/ci/templates/{tid}", m.handleWriteTemplate)
}

func ghHTTPErr(w http.ResponseWriter, err error) {
	var ge *GitHubError
	switch {
	case errors.Is(err, errNoGitHubAuth):
		writeErr(w, http.StatusPreconditionRequired, err)
	case errors.As(err, &ge) && ge.Status == http.StatusNotFound:
		writeErr(w, http.StatusNotFound, err)
	default:
		writeErr(w, http.StatusBadGateway, err)
	}
}

// githubProject loads the project and requires a GitHub repository.
func (m *Module) githubProject(w http.ResponseWriter, r *http.Request) (*Project, bool) {
	p, err := m.st.GetProject(chi.URLParam(r, "id"))
	if err != nil {
		storeErr(w, err)
		return nil, false
	}
	if dir := expandHome(p.LocalDir); dir != "" {
		m.syncRemote(r.Context(), p, dir) // the remote comes from git config, read live
	}
	if p.GithubRepo == "" {
		writeErr(w, http.StatusBadRequest, errors.New("没有在 git 远端里找到 GitHub 仓库"))
		return nil, false
	}
	return p, true
}

// handleLocalCI reports what the working tree says about CI: the remote from git config and the
// workflow files. It needs neither GitHub credentials nor a GitHub remote.
func (m *Module) handleLocalCI(w http.ResponseWriter, r *http.Request) {
	p, err := m.st.GetProject(chi.URLParam(r, "id"))
	if err != nil {
		storeErr(w, err)
		return
	}
	dir := expandHome(p.LocalDir)
	if dir == "" {
		info := &RepoInfo{
			Remote:        p.RepoRemote,
			GithubRepo:    p.GithubRepo,
			DefaultBranch: p.DefaultBranch,
		}
		rr := m.resolveProjectRemote(r.Context(), p)
		writeJSON(w, http.StatusOK, map[string]any{
			"repo":           info,
			"manual":         info.GithubRepo != "" && resolveGitHubRepo(r.Context(), info.Remote) == "",
			"workflows":      []LocalWorkflow{},
			"provider":       rr.Provider,
			"provider_label": providerLabel(rr.Provider),
			"repo_path":      rr.RepoPath,
			"web_url":        rr.WebURL,
			"authed":         rr.Authed,
			"account_name":   rr.AccountName,
		})
		return
	}
	info := m.syncRemote(r.Context(), p, dir)
	if info == nil {
		info = &RepoInfo{}
	}
	if info.GithubRepo == "" {
		info.GithubRepo = p.GithubRepo // entered by hand
	}
	rr := m.resolveProjectRemote(r.Context(), p)
	wfs := localWorkflows(dir)
	if len(wfs) == 0 && rr.Provider == GitProviderGitLab {
		wfs = localGitLabWorkflow(dir)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"repo":           info,
		"manual":         info.GithubRepo != "" && resolveGitHubRepo(r.Context(), info.Remote) == "",
		"workflows":      wfs,
		"provider":       rr.Provider,
		"provider_label": providerLabel(rr.Provider),
		"repo_path":      rr.RepoPath,
		"web_url":        rr.WebURL,
		"authed":         rr.Authed,
		"account_name":   rr.AccountName,
	})
}

type githubStatus struct {
	Source      string `json:"source"` // gh | token | ""
	User        string `json:"user,omitempty"`
	Error       string `json:"error,omitempty"`
	GhInstalled bool   `json:"gh_installed"`
	HasToken    bool   `json:"has_token"`
	PreferToken bool   `json:"prefer_token"`
}

func (m *Module) githubStatus(ctx context.Context) githubStatus {
	cfg, _ := m.st.GetGitHubSettings()
	_, ghErr := lookPath("gh")
	st := githubStatus{GhInstalled: ghErr == nil, HasToken: cfg.Token != "", PreferToken: cfg.PreferToken}
	_, src, err := m.gh.auth.token(ctx)
	if err != nil {
		st.Error = err.Error()
		return st
	}
	st.Source = src
	if u, err := m.gh.user(ctx); err != nil {
		st.Error = err.Error()
	} else {
		st.User = u.Login
		if _, effSrc, err := m.gh.auth.token(ctx); err == nil {
			st.Source = effSrc
		}
	}
	return st
}

func (m *Module) handleGitHubStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, m.githubStatus(r.Context()))
}

func (m *Module) handleGitHubSettings(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Token       string `json:"token"`
		ClearToken  bool   `json:"clear_token"`
		PreferToken bool   `json:"prefer_token"`
	}
	if !decode(w, r, &in) {
		return
	}
	t := strings.TrimSpace(in.Token)
	if t != "" {
		// Validate before saving so a typo does not replace a working token.
		probe := newGitHubClient(&githubAuth{st: m.st, fixed: t})
		probe.base = m.gh.base
		if m.gh.http != nil {
			probe.http = m.gh.http
		}
		if _, err := probe.user(r.Context()); err != nil {
			writeErr(w, http.StatusBadRequest, fmt.Errorf("Token 验证失败：%w", err))
			return
		}
	}
	if err := m.st.SaveGitHubSettings(GitHubSettings{Token: t, PreferToken: in.PreferToken}, in.ClearToken); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	m.gh.auth.forget()
	writeJSON(w, http.StatusOK, m.githubStatus(r.Context()))
}

func (m *Module) handleWorkflows(w http.ResponseWriter, r *http.Request) {
	p, ok := m.githubProject(w, r)
	if !ok {
		return
	}
	rr := m.resolveProjectRemote(r.Context(), p)
	gh, err := m.githubClientFor(r.Context(), rr)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err)
		return
	}
	repo := p.GithubRepo
	if repo == "" && rr.Provider == GitProviderGitHub {
		repo = rr.RepoPath
	}
	wfs, err := gh.workflows(r.Context(), repo)
	if err != nil {
		ghHTTPErr(w, err)
		return
	}
	local := localWorkflows(expandHome(p.LocalDir))
	byPath := map[string]LocalWorkflow{}
	for _, l := range local {
		byPath[l.Path] = l
	}
	for i := range wfs {
		if l, ok := byPath[wfs[i].Path]; ok {
			wfs[i].LocalFile, wfs[i].Dispatchable = true, l.Dispatchable
			delete(byPath, wfs[i].Path)
		}
	}
	// Files that exist locally but are not on GitHub yet (not pushed).
	unpushed := []LocalWorkflow{}
	for _, l := range local {
		if _, ok := byPath[l.Path]; ok {
			unpushed = append(unpushed, l)
		}
	}
	if wfs == nil {
		wfs = []Workflow{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"workflows": wfs, "unpushed": unpushed})
}

func (m *Module) handleRuns(w http.ResponseWriter, r *http.Request) {
	p, err := m.st.GetProject(chi.URLParam(r, "id"))
	if err != nil {
		storeErr(w, err)
		return
	}
	if dir := expandHome(p.LocalDir); dir != "" {
		m.syncRemote(r.Context(), p, dir)
	}
	rr := m.resolveProjectRemote(r.Context(), p)
	q := r.URL.Query()
	page, _ := strconv.Atoi(q.Get("page"))
	if rr.Provider == GitProviderGitLab {
		runs, rerr := m.gitlabRuns(r.Context(), rr, q.Get("branch"), page)
		if rerr != nil {
			writeErr(w, http.StatusBadGateway, rerr)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"runs": runs, "total": -1, "provider": rr.Provider})
		return
	}
	if rr.Provider == GitProviderGitea {
		runs, unavail, reason, rerr := m.giteaRuns(r.Context(), rr)
		if rerr != nil {
			writeErr(w, http.StatusBadGateway, rerr)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"runs": runs, "total": len(runs), "provider": rr.Provider, "ci_unavailable": unavail, "ci_reason": reason})
		return
	}
	ghRepo := p.GithubRepo
	if ghRepo == "" && rr.Provider == GitProviderGitHub {
		ghRepo = rr.RepoPath
	}
	if ghRepo == "" {
		writeErr(w, http.StatusBadRequest, errors.New("没有在 git 远端里找到支持的 CI 仓库"))
		return
	}
	f := RunFilter{Branch: q.Get("branch"), Workflow: q.Get("workflow"), Page: page, PerPage: ciCachedRuns}
	if strings.ContainsAny(f.Workflow, "/\\?#") {
		writeErr(w, http.StatusBadRequest, errors.New("无效的 workflow"))
		return
	}
	var runs []WorkflowRun
	var total int
	if f.Branch == "" && f.Workflow == "" && f.Page <= 1 {
		runs, err = m.refreshCI(r.Context(), p) // unfiltered first page also refreshes the watcher
		total = -1
	} else {
		var gh *githubClient
		gh, err = m.githubClientFor(r.Context(), rr)
		if err == nil {
			runs, total, err = gh.runs(r.Context(), ghRepo, f)
		}
	}
	if err != nil {
		ghHTTPErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"runs": runs, "total": total, "provider": GitProviderGitHub})
}

// CommitCI is the combined state of the runs for one commit.
type CommitCI struct {
	State string `json:"state"` // running | success | failure | cancelled
	URL   string `json:"url"`
	Runs  int    `json:"runs"`
}

func (m *Module) handleCommitCI(w http.ResponseWriter, r *http.Request) {
	p, err := m.st.GetProject(chi.URLParam(r, "id"))
	if err != nil {
		storeErr(w, err)
		return
	}
	out := map[string]CommitCI{}
	if p.GithubRepo == "" {
		writeJSON(w, http.StatusOK, out)
		return
	}
	m.ci.mu.Lock()
	st := m.ci.by[p.ID]
	fresh := st != nil && st.repo == p.GithubRepo && time.Since(st.fetched) < ciIdlePoll
	var runs []WorkflowRun
	if st != nil {
		runs = st.runs
	}
	m.ci.mu.Unlock()
	if !fresh {
		if rs, err := m.refreshCI(r.Context(), p); err == nil {
			runs = rs
		}
	}
	writeJSON(w, http.StatusOK, commitStates(runs))
}

func commitStates(runs []WorkflowRun) map[string]CommitCI {
	rank := map[string]int{"success": 1, "cancelled": 2, "failure": 3, "running": 4}
	out := map[string]CommitCI{}
	for _, r := range runs {
		s := "success"
		switch {
		case r.Active():
			s = "running"
		case r.Conclusion == "failure" || r.Conclusion == "timed_out" || r.Conclusion == "startup_failure":
			s = "failure"
		case r.Conclusion == "cancelled":
			s = "cancelled"
		case r.Conclusion == "skipped" || r.Conclusion == "neutral":
			continue
		}
		c := out[r.HeadSHA]
		c.Runs++
		if rank[s] > rank[c.State] {
			c.State, c.URL = s, r.HTMLURL
		}
		out[r.HeadSHA] = c
	}
	return out
}

func idParam(r *http.Request, name string) (int64, error) {
	n, err := strconv.ParseInt(chi.URLParam(r, name), 10, 64)
	if err != nil || n <= 0 {
		return 0, fmt.Errorf("无效的 ID")
	}
	return n, nil
}

func (m *Module) handleJobs(w http.ResponseWriter, r *http.Request) {
	p, err := m.st.GetProject(chi.URLParam(r, "id"))
	if err != nil {
		storeErr(w, err)
		return
	}
	rid, err := idParam(r, "rid")
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	rr := m.resolveProjectRemote(r.Context(), p)
	if rr.Provider == GitProviderGitLab {
		jobs, jerr := m.gitlabJobs(r.Context(), rr, rid)
		if jerr != nil {
			writeErr(w, http.StatusBadGateway, jerr)
			return
		}
		writeJSON(w, http.StatusOK, jobs)
		return
	}
	ghRepo := p.GithubRepo
	if ghRepo == "" && rr.Provider == GitProviderGitHub {
		ghRepo = rr.RepoPath
	}
	if ghRepo == "" {
		writeErr(w, http.StatusBadRequest, errors.New("未关联 CI 仓库"))
		return
	}
	gh, err := m.githubClientFor(r.Context(), rr)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err)
		return
	}
	jobs, err := gh.jobs(r.Context(), ghRepo, rid)
	if err != nil {
		ghHTTPErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, jobs)
}

func (m *Module) handleJobLog(w http.ResponseWriter, r *http.Request) {
	p, err := m.st.GetProject(chi.URLParam(r, "id"))
	if err != nil {
		storeErr(w, err)
		return
	}
	jid, err := idParam(r, "jid")
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	rr := m.resolveProjectRemote(r.Context(), p)
	if rr.Provider == GitProviderGitLab {
		text, truncated, lerr := m.gitlabJobLog(r.Context(), rr, jid)
		if lerr != nil {
			writeErr(w, http.StatusBadGateway, lerr)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"log": text, "truncated": truncated})
		return
	}
	ghRepo := p.GithubRepo
	if ghRepo == "" && rr.Provider == GitProviderGitHub {
		ghRepo = rr.RepoPath
	}
	if ghRepo == "" {
		writeErr(w, http.StatusBadRequest, errors.New("未关联 CI 仓库"))
		return
	}
	gh, err := m.githubClientFor(r.Context(), rr)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err)
		return
	}
	text, truncated, err := gh.jobLog(r.Context(), ghRepo, jid)
	if err != nil {
		ghHTTPErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"log": text, "truncated": truncated})
}

func (m *Module) handleRunAction(w http.ResponseWriter, r *http.Request) {
	p, err := m.st.GetProject(chi.URLParam(r, "id"))
	if err != nil {
		storeErr(w, err)
		return
	}
	rid, err := idParam(r, "rid")
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	act := chi.URLParam(r, "action")
	rr := m.resolveProjectRemote(r.Context(), p)
	if rr.Provider == GitProviderGitLab {
		if act != "rerun" && act != "rerun-failed" && act != "cancel" {
			writeErr(w, http.StatusNotFound, errors.New("不支持的操作"))
			return
		}
		if aerr := m.gitlabPipelineAction(r.Context(), rr, rid, act); aerr != nil {
			writeErr(w, http.StatusBadGateway, aerr)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
		return
	}
	ghRepo := p.GithubRepo
	if ghRepo == "" && rr.Provider == GitProviderGitHub {
		ghRepo = rr.RepoPath
	}
	if ghRepo == "" {
		writeErr(w, http.StatusBadRequest, errors.New("未关联 CI 仓库"))
		return
	}
	gh, err := m.githubClientFor(r.Context(), rr)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err)
		return
	}
	switch act {
	case "rerun":
		err = gh.rerun(r.Context(), ghRepo, rid, false)
	case "rerun-failed":
		err = gh.rerun(r.Context(), ghRepo, rid, true)
	case "cancel":
		err = gh.cancel(r.Context(), ghRepo, rid)
	default:
		writeErr(w, http.StatusNotFound, errors.New("不支持的操作"))
		return
	}
	if err != nil {
		ghHTTPErr(w, err)
		return
	}
	m.forceCIPoll(p.ID)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (m *Module) handleDispatch(w http.ResponseWriter, r *http.Request) {
	p, err := m.st.GetProject(chi.URLParam(r, "id"))
	if err != nil {
		storeErr(w, err)
		return
	}
	var in struct {
		Workflow string            `json:"workflow"` // workflow file name (go.yml) or numeric id
		Ref      string            `json:"ref"`
		Inputs   map[string]string `json:"inputs"`
	}
	if !decode(w, r, &in) {
		return
	}
	if in.Ref == "" {
		in.Ref = p.DefaultBranch
	}
	if in.Ref == "" {
		in.Ref = "main"
	}
	if err := validRef(in.Ref); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	rr := m.resolveProjectRemote(r.Context(), p)
	if rr.Provider == GitProviderGitLab {
		if derr := m.gitlabTriggerPipeline(r.Context(), rr, in.Ref); derr != nil {
			writeErr(w, http.StatusBadGateway, derr)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
		return
	}
	ghRepo := p.GithubRepo
	if ghRepo == "" && rr.Provider == GitProviderGitHub {
		ghRepo = rr.RepoPath
	}
	if ghRepo == "" {
		writeErr(w, http.StatusBadRequest, errors.New("未关联 CI 仓库"))
		return
	}
	if in.Workflow == "" || strings.ContainsAny(in.Workflow, "/\\?#") {
		writeErr(w, http.StatusBadRequest, errors.New("请选择 workflow"))
		return
	}
	gh, err := m.githubClientFor(r.Context(), rr)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err)
		return
	}
	if err := gh.dispatch(r.Context(), ghRepo, in.Workflow, in.Ref, in.Inputs); err != nil {
		ghHTTPErr(w, err)
		return
	}
	m.forceCIPoll(p.ID)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// forceCIPoll makes the watcher look at the project on its next tick (a run was just started).
func (m *Module) forceCIPoll(id string) {
	m.ci.mu.Lock()
	if st := m.ci.by[id]; st != nil {
		st.fetched = time.Time{}
	}
	m.ci.mu.Unlock()
}

func (m *Module) handleTemplates(w http.ResponseWriter, r *http.Request) {
	p, _, ok := m.project(w, r)
	if !ok {
		return
	}
	dir := expandHome(p.LocalDir)
	writeJSON(w, http.StatusOK, map[string]any{"templates": workflowTemplates(dir, p.Name), "local": localWorkflows(dir)})
}

// handleWriteTemplate writes a template into the working tree. An existing file is only replaced
// with overwrite=true; nothing is committed.
func (m *Module) handleWriteTemplate(w http.ResponseWriter, r *http.Request) {
	p, dir, ok := m.project(w, r)
	if !ok {
		return
	}
	var in struct {
		Overwrite bool   `json:"overwrite"`
		Content   string `json:"content"`
		File      string `json:"file"` // file name in .github/workflows (default: the template's)
	}
	if !decode(w, r, &in) {
		return
	}
	var tpl *WorkflowTemplate
	for _, t := range workflowTemplates(dir, p.Name) {
		if t.ID == chi.URLParam(r, "tid") {
			t := t
			tpl = &t
		}
	}
	if tpl == nil {
		writeErr(w, http.StatusNotFound, errors.New("这个项目没有该模板"))
		return
	}
	if in.File != "" {
		if err := validWorkflowFile(in.File); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		tpl.File = workflowsDir + "/" + in.File
		tpl.Exists = exists(filepath.Join(dir, filepath.FromSlash(tpl.File)))
	}
	if tpl.Exists && !in.Overwrite {
		writeErr(w, http.StatusConflict, fmt.Errorf("%s 已存在", tpl.File))
		return
	}
	content := tpl.Content
	if strings.TrimSpace(in.Content) != "" {
		if len(in.Content) > 256<<10 {
			writeErr(w, http.StatusBadRequest, errors.New("内容过长"))
			return
		}
		content = in.Content // edited in the preview
	}
	if err := checkWorkflowYAML(content); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	full := filepath.Join(dir, filepath.FromSlash(tpl.File))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	m.Refresh(r.Context(), p)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "file": tpl.File})
}

// workflowFile resolves {file} to a path inside .github/workflows of the project.
func (m *Module) workflowFile(w http.ResponseWriter, r *http.Request) (*Project, string, string, bool) {
	p, dir, ok := m.project(w, r)
	if !ok {
		return nil, "", "", false
	}
	name := chi.URLParam(r, "file")
	if err := validWorkflowFile(name); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return nil, "", "", false
	}
	return p, name, filepath.Join(dir, filepath.FromSlash(workflowsDir), name), true
}

func (m *Module) handleWorkflowFile(w http.ResponseWriter, r *http.Request) {
	_, name, full, ok := m.workflowFile(w, r)
	if !ok {
		return
	}
	raw, err := readHead(full, 512<<10)
	if errors.Is(err, os.ErrNotExist) {
		writeErr(w, http.StatusNotFound, fmt.Errorf("%s 不存在", name))
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"file": name, "path": workflowsDir + "/" + name, "content": string(raw)})
}

// handleSaveWorkflowFile replaces an existing workflow file after checking the YAML; nothing is committed.
func (m *Module) handleSaveWorkflowFile(w http.ResponseWriter, r *http.Request) {
	p, name, full, ok := m.workflowFile(w, r)
	if !ok {
		return
	}
	var in struct {
		Content string `json:"content"`
	}
	if !decode(w, r, &in) {
		return
	}
	if len(in.Content) > 256<<10 {
		writeErr(w, http.StatusBadRequest, errors.New("内容过长"))
		return
	}
	if err := checkWorkflowYAML(in.Content); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if !exists(full) {
		writeErr(w, http.StatusNotFound, fmt.Errorf("%s 不存在", name))
		return
	}
	if err := os.WriteFile(full, []byte(in.Content), 0o644); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	m.Refresh(r.Context(), p)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "workflow": parseWorkflow(name, []byte(in.Content))})
}
