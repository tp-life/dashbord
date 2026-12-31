// 项目模块的 CI 观察器与运行接口。运行缓存仅属于当前设备，不进入同步和备份。
package projects

import (
	"context"
	"dashbord/modules/projects/domain/ci"
	"errors"
	"fmt"
	"net/http"
	"net/url"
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

// TypeCIFinished 表示本机已观察到运行中的工作流结束。
const TypeCIFinished = "projects.ci"

// ciState 只保存当前设备最近一次取得的运行和刷新状态。
type ciState struct {
	// 仓库同名也可能来自不同账号和服务。只保留本机绑定身份用于缓存隔离，不导出到摘要或同步记录。
	account string
	// 自动选择时项目字段为空，另记真实账号，便于同名仓库切换身份后隔离观察结果。只留本机标识，不保存凭据。
	resolved string
	remote   string
	repo     string
	runs     []WorkflowRun
	fetched  time.Time
	err      string
}

// matches 接收 p（项目），返回是否仍是同一远端与账号绑定。不存在的快照不能代表空的成功结果。
func (s *ciState) matches(p *Project) bool {
	return s != nil && s.repo == p.GithubRepo && s.account == p.GitAccountID && s.remote == p.RepoRemote
}

// active 无参数，返回是否还有运行未结束，调用者持有缓存锁，无异常。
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
	by map[string]*ciState
	// 按项目登记最后发起的采样。每轮使用全新的指针，撤权时连同尚未返回的请求一起作废。
	pending map[string]*ciState
}

// ---------------------------------------------------------------- watcher

// ciLoop 接收 ctx（模块运行期上下文），无返回值。运行中每二十秒检查一次，其他绑定由缓存控制五分钟间隔。
// 单个协程串行完成各轮。停用时取消正在进行的查询与平台请求，避免等待整批仓库返回。
func (m *Module) ciLoop(ctx context.Context) {
	t := time.NewTicker(ciTick)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			m.pollAllCI(ctx)
		}
	}
}

// pollAllCI 接收 ctx（观察器上下文），无返回值。授权或刷新失败时留待下一周期，绑定变化时不等待旧缓存过期。
func (m *Module) pollAllCI(ctx context.Context) {
	list, err := m.st.ciTargets(ctx)
	if err != nil {
		return
	}
	for _, target := range list {
		if ctx.Err() != nil {
			return
		}
		// 只把远端解析和结束通知需要的字段交给观察器。显式账号仍独立授权，缺少凭据的项目按空闲间隔重查。
		p := &Project{ID: target.id, Name: target.name, GithubRepo: target.repo, RepoRemote: target.remote, GitAccountID: target.account}
		m.ci.mu.Lock()
		st := m.ci.by[p.ID]
		due := !st.matches(p) || st.active() || time.Since(st.fetched) > ciIdlePoll
		m.ci.mu.Unlock()
		if due {
			_, _ = m.refreshCI(ctx, p)
		}
	}
}

// githubClientFor 接收上下文和已解析绑定，返回身份固定的客户端或授权错误。同一次读取不因平台拒绝而切换其他凭据。
func (m *Module) githubClientFor(ctx context.Context, rr ResolvedRemote) (*githubClient, error) {
	if rr.Provider != GitProviderGitHub || strings.TrimSpace(rr.Token) == "" {
		return nil, errNoGitHubAuth
	}
	if rr.AccountID == BuiltinGitHubAccountID {
		client := *m.gh
		client.auth = &githubAuth{fixed: rr.Token}
		return &client, nil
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

// invalidateCIAccount 接收 account（变更的账号标识），无返回值，不访问数据库或远端。
// 自动匹配的项目可能切换身份，需同时移除其缓存和在途采样。释放锁后才通知页面，避免回调重入。
func (m *Module) invalidateCIAccount(account string) {
	m.ci.mu.Lock()
	for _, states := range []map[string]*ciState{m.ci.by, m.ci.pending} {
		for id, state := range states {
			if state.account == "" || state.account == account {
				delete(states, id)
			}
		}
	}
	m.ci.mu.Unlock()
	m.changed("Git 账号已变化，请重新核对 CI")
}

// refreshCI 接收 ctx（请求上下文）和 p（项目），返回本轮运行或远端错误。
// 同一绑定的暂时故障可保留上次采样。权限丢失、仓库不可见或绑定改变时必须丢弃旧运行。
func (m *Module) refreshCI(ctx context.Context, p *Project) ([]WorkflowRun, error) {
	// 在解析账号前登记，防止读取旧凭据期间发生撤权。锁仅保护登记及最终发布，网络等待期间不阻塞其他项目。
	current := &ciState{repo: p.GithubRepo, account: p.GitAccountID, remote: p.RepoRemote}
	m.ci.mu.Lock()
	if m.ci.pending == nil {
		m.ci.pending = map[string]*ciState{}
	}
	m.ci.pending[p.ID] = current
	m.ci.mu.Unlock()
	rr := m.resolveProjectRemote(ctx, p)
	repo := p.GithubRepo
	if repo == "" && rr.Provider == GitProviderGitHub {
		repo = rr.RepoPath
	}
	gh, err := m.githubClientFor(ctx, rr)
	var runs []WorkflowRun
	if err == nil && !strings.EqualFold(repo, rr.RepoPath) {
		// 手工仓库和账号实际绑定不一致时，不应把另一个仓库的提交状态送进观察缓存。
		err = errNoGitHubAuth
	}
	if err == nil {
		runs, _, err = gh.runs(ctx, repo, RunFilter{PerPage: ciCachedRuns})
	}
	if err == nil {
		// 平台读取期间可能轮换凭据。复核不持有缓存锁，稍后仍以登记指针判断是否被更新的请求取代。
		if !m.currentCISource(ctx, p.ID, ciSource(p, rr), rr, false) {
			err = errNoGitHubAuth
		} else {
			// 提交历史和风险页直接读取缓存，不经过运行列表的展示副本。入缓存前就清除跨仓库及带签名的地址。
			for i := range runs {
				runs[i].HTMLURL = ciWebLink(rr, runs[i].HTMLURL)
			}
		}
	}
	m.ci.mu.Lock()
	if m.ci.pending[p.ID] != current {
		m.ci.mu.Unlock()
		return nil, context.Canceled
	}
	delete(m.ci.pending, p.ID)
	if ctx.Err() != nil {
		m.ci.mu.Unlock()
		return nil, ctx.Err()
	}
	prev := m.ci.by[p.ID]
	current.fetched = time.Now()
	current.resolved = rr.AccountID
	if err != nil {
		var remoteErr *GitHubError
		denied := errors.Is(err, errNoGitHubAuth) || errors.As(err, &remoteErr) && (remoteErr.Status == http.StatusUnauthorized ||
			remoteErr.Status == http.StatusForbidden || remoteErr.Status == http.StatusNotFound)
		// 短暂故障保留同一绑定的待核实证据。无凭据与平台拒绝都必须清空，并给下一次探测留出空闲间隔。
		current.err = err.Error()
		if prev.matches(p) && prev.resolved == current.resolved && !denied {
			current.runs = prev.runs
		}
		m.ci.by[p.ID] = current
		m.ci.mu.Unlock()
		if denied && prev.matches(p) && len(prev.runs) > 0 {
			m.changed("CI 授权已失效")
		}
		return nil, err
	}
	current.runs = runs
	m.ci.by[p.ID] = current
	m.ci.mu.Unlock()

	if !prev.matches(p) || prev.resolved != current.resolved {
		return runs, nil // 首次采样只建立基线，避免对历史运行重复通知。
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

// ciAlerts 接收 list（项目集合），返回默认分支最近失败的告警和数量。绑定不一致的快照直接跳过，无异常。
func (m *Module) ciAlerts(list []Project) (alerts []module.Alert, failing int) {
	m.ci.mu.Lock()
	defer m.ci.mu.Unlock()
	for _, p := range list {
		st := m.ci.by[p.ID]
		if p.Archived || !st.matches(&p) {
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

// mountCI 接收 chi.Router，登记项目的只读 CI、预览及独立确认路由，无返回值。旧写入接口只返回升级提示。
func (m *Module) mountCI(r chi.Router) {
	r.Get("/projects-hub/{id}/ci/local", m.handleCIRepository)
	r.Get("/projects-hub/{id}/ci/local/{file}", m.handleWorkflowFile)
	r.Put("/projects-hub/{id}/ci/local/{file}", m.handleSaveWorkflowFile)
	r.Get("/projects-hub/{id}/ci/workflows", m.handleGitHubWorkflows)
	r.Get("/projects-hub/{id}/ci/runs", m.handleRuns)
	r.Get("/projects-hub/{id}/ci/commits", m.handleCommitCI)
	r.Get("/projects-hub/{id}/ci/runs/{rid}/jobs", m.handleJobs)
	r.Get("/projects-hub/{id}/ci/jobs/{jid}/log", m.handleJobLog)
	r.Get("/projects-hub/{id}/ci/runs/{rid}/artifacts", m.handleCIArtifacts)
	r.Post("/projects-hub/{id}/ci/runs/{rid}/actions/{step}", m.handleCICommand)
	r.Post("/projects-hub/{id}/ci/runs/{rid}/{action}", rejectLegacyCIAction)
	r.Post("/projects-hub/{id}/ci/dispatch", rejectLegacyCIAction)
	r.Post("/projects-hub/{id}/ci/dispatch/{step}", m.handleDispatch)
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

// handleCIRepository 接收响应和项目请求，无返回值。无目录或路径不可读时仍从项目绑定取得远端来源，读取失败显示存储错误。
func (m *Module) handleCIRepository(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	window := m.platformWindow(r)
	p, err := m.st.GetProject(chi.URLParam(r, "id"))
	if err != nil {
		storeErr(w, err)
		return
	}
	dir := expandHome(p.LocalDir)
	// 无工作树的项目仍可浏览绑定的远端仓库。已绑定路径但本机读取失败时不把旧文件列表当作当前工作流。
	info := &RepoInfo{Remote: p.RepoRemote, GithubRepo: p.GithubRepo, DefaultBranch: p.DefaultBranch}
	if dir != "" {
		info = m.syncRemote(r.Context(), p, dir)
		if info == nil {
			info = &RepoInfo{}
		}
		if info.GithubRepo == "" {
			info.GithubRepo = p.GithubRepo
		}
	}
	rr := m.resolveProjectRemote(r.Context(), p)
	wfs := []LocalWorkflow{}
	if dir != "" {
		wfs = localWorkflows(dir)
		if len(wfs) == 0 && rr.Provider == GitProviderGitLab {
			wfs = localGitLabWorkflow(dir)
		}
	}
	manual := info.GithubRepo != "" && resolveGitHubRepo(r.Context(), info.Remote) == ""
	// 读取文件和解析远端可能等待外部进程。无账号的本机项目同样检查目录和用户，不能强制要求平台授权。
	if !m.collabConnectionCurrent(r.Context(), p, rr) || !window.current(m, r) {
		writeErr(w, http.StatusConflict, errPlatformDispatchDenied)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"repo":           info,
		"manual":         manual,
		"workflows":      wfs,
		"source":         ciSource(p, rr),
		"provider":       rr.Provider,
		"provider_label": providerLabel(rr.Provider),
		"repo_path":      rr.RepoPath,
		"web_url":        collabWebURL(rr.WebURL),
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

// handleGitHubSettings 接收 w（响应）和 r（凭据更新请求），无返回值。校验或保存失败时保留原有授权，成功后作废旧采样。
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
		// 先验证再保存，避免输入错误导致原凭据失效。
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
	m.invalidateCIAccount(BuiltinGitHubAccountID)
	writeJSON(w, http.StatusOK, m.githubStatus(r.Context()))
}

// handleGitHubWorkflows 接收 w（HTTP 响应）及 r（仓库请求），返回平台工作流列表，无 Go 返回值。
// 远端工作流与项目中的本机编排独立，仓库不可用或读取失败时只返回对应的 HTTP 错误。
func (m *Module) handleGitHubWorkflows(w http.ResponseWriter, r *http.Request) {
	window := m.platformWindow(r)
	w.Header().Set("Cache-Control", "private, no-store")
	p, ok := m.githubProject(w, r)
	if !ok {
		return
	}
	rr := m.resolveProjectRemote(r.Context(), p)
	if rr.Provider != GitProviderGitHub || !strings.EqualFold(p.GithubRepo, rr.RepoPath) {
		writeErr(w, http.StatusConflict, errors.New("工作流与项目仓库绑定不一致，请重新核对"))
		return
	}
	gh, err := m.githubClientFor(r.Context(), rr)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err)
		return
	}
	wfs, err := gh.workflows(r.Context(), rr.RepoPath)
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
		wfs[i].HTMLURL = ciWebLink(rr, wfs[i].HTMLURL)
		if l, ok := byPath[wfs[i].Path]; ok {
			wfs[i].LocalFile, wfs[i].Dispatchable = true, l.Dispatchable
			delete(byPath, wfs[i].Path)
		}
	}
	// 保留本机尚未推送的工作流，顺序沿用本机文件列表。
	unpushed := []LocalWorkflow{}
	for _, l := range local {
		if _, ok := byPath[l.Path]; ok {
			unpushed = append(unpushed, l)
		}
	}
	if wfs == nil {
		wfs = []Workflow{}
	}
	// 远端工作流和本机文件都可能耗时，响应前再次检查授权，切换账号后不交付之前的文件名或链接。
	if !m.currentCISource(r.Context(), p.ID, ciSource(p, rr), rr, false) || !window.current(m, r) {
		writeErr(w, http.StatusConflict, errors.New("工作流来源已变化，请刷新列表"))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"workflows": wfs, "unpushed": unpushed})
}

// handleRuns 接收 w（http.ResponseWriter）和 r（*http.Request，项目和筛选条件），返回一页运行，无 Go 返回值。
// 筛选条件无法解析或来源变动时中止，凭据缺失和不可达均不能作为空列表返回。
func (m *Module) handleRuns(w http.ResponseWriter, r *http.Request) {
	window := m.platformWindow(r)
	w.Header().Set("Cache-Control", "no-store")
	// 不能让查询解析器忽略损坏的提交或目标而退回全仓库列表，否则其他提交的通过结果可能被当作发布依据。
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil || len(q["sha"]) > 1 || len(q["target"]) > 1 || len(q["branch"]) > 1 || len(q["page"]) > 1 || len(q["workflow"]) > 1 {
		writeErr(w, http.StatusBadRequest, errors.New("运行筛选条件无效，请重新选择"))
		return
	}
	p, err := m.st.GetProject(chi.URLParam(r, "id"))
	if err != nil {
		storeErr(w, err)
		return
	}
	if dir := expandHome(p.LocalDir); dir != "" {
		m.syncRemote(r.Context(), p, dir)
	}
	rr := m.resolveProjectRemote(r.Context(), p)
	if !rr.Authed || rr.RepoPath == "" {
		writeErr(w, 403, errors.New("当前仓库的 CI 账号未授权或已失效"))
		return
	}
	if rr.Provider == GitProviderGitHub && p.GithubRepo != "" && !strings.EqualFold(p.GithubRepo, rr.RepoPath) {
		writeErr(w, 409, errors.New("CI 与项目仓库绑定不一致，请在项目设置中核对"))
		return
	}
	sha := q.Get("sha")
	if q.Has("sha") || q.Has("target") {
		// 计划只有仓库摘要。服务器从当前绑定重算，防止已重绑的同名项目误用另一仓库的成功状态。
		if !reviewSHA.MatchString(sha) || !matchesReviewRemote(rr, p.RepoRemote) || q.Get("target") != releaseDigest("projects.release.target.v1", p.ID, p.RepoRemote) {
			writeErr(w, 409, errors.New("所选计划与当前 CI 仓库不匹配，无法核对提交"))
			return
		}
	}
	// send 接收 reply（运行结果字段），按需附加对象身份并写回，无返回值。禁止向轮询缓存原地写入任务字段。
	send := func(reply map[string]any) {
		// 缓存切片还会被后台观察器读取，复制后再添加页面所需的版本摘要，避免修改共享状态。
		source := ciSource(p, rr)
		raw, _ := reply["runs"].([]WorkflowRun)
		display := make([]WorkflowRun, 0, len(raw))
		// 按原始平台编号去重检查，再按提交筛选。先筛选可能掩盖同号运行指向不同提交的异常。
		seen := make(map[int64]bool, len(raw))
		for _, run := range raw {
			if run.ID <= 0 || seen[run.ID] {
				writeErr(w, http.StatusBadGateway, errors.New("平台返回的运行编号无效或重复"))
				return
			}
			seen[run.ID] = true
			if sha == "" || run.HeadSHA == sha {
				display = append(display, run)
			}
		}
		for i := range display {
			display[i].TaskObjectID = strconv.FormatInt(display[i].ID, 10)
			display[i].Revision = ciRevision(source, display[i])
			display[i].HTMLURL = ciWebLink(rr, display[i].HTMLURL)
		}
		reply["runs"], reply["source"], reply["checked_at"] = display, source, time.Now().UTC()
		// GitHub 列表可能使用独立指定的仓库，来源不一致时不猜测身份，仅保留页面。
		if q.Get("task_refs") == "1" {
			// 只筛选任务候选，完整运行列表仍提供平台首页作为查看入口。
			eligible, objects := taskCandidates(rr, display, func(run WorkflowRun) (string, int64) {
				return run.HTMLURL, run.ID
			})
			reply["runs"] = eligible
			if rr.Provider != GitProviderGitHub || p.GithubRepo == "" || strings.EqualFold(p.GithubRepo, rr.RepoPath) {
				reply["task_keys"] = m.taskPlatformKeys(r.Context(), p.ID, rr, "ci", objects)
			}
		}
		// 仓库查询和任务候选读取都可能跨过账号变更。发出整页前最后复核，防止同号运行被新账号接收。
		if !m.currentCISource(r.Context(), p.ID, source, rr, false) || !window.current(m, r) {
			writeErr(w, http.StatusConflict, errors.New("CI 来源已变化，请刷新列表"))
			return
		}
		writeJSON(w, http.StatusOK, reply)
	}
	page := 1
	if q.Has("page") {
		page, err = strconv.Atoi(q.Get("page"))
		if err != nil || page < 1 {
			writeErr(w, http.StatusBadRequest, errors.New("运行页码无效"))
			return
		}
	}
	if rr.Provider == GitProviderGitLab {
		runs, rerr := m.gitlabRuns(r.Context(), rr, q.Get("branch"), sha, page)
		if rerr != nil {
			writeErr(w, http.StatusBadGateway, rerr)
			return
		}
		send(map[string]any{"runs": runs, "total": -1, "provider": rr.Provider})
		return
	}
	if rr.Provider == GitProviderGitea {
		runs, unavail, reason, rerr := m.giteaRuns(r.Context(), rr)
		if rerr != nil {
			writeErr(w, http.StatusBadGateway, errors.New("平台运行记录不可用，请核对账号权限或在平台查看"))
			return
		}
		send(map[string]any{"runs": runs, "total": len(runs), "provider": rr.Provider, "ci_unavailable": unavail, "ci_reason": reason})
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
	f := RunFilter{HeadSHA: sha, Branch: q.Get("branch"), Workflow: q.Get("workflow"), Page: page, PerPage: ciCachedRuns}
	if strings.ContainsAny(f.Workflow, "/\\?#") {
		writeErr(w, http.StatusBadRequest, errors.New("无效的 workflow"))
		return
	}
	var runs []WorkflowRun
	var total int
	if sha == "" && f.Branch == "" && f.Workflow == "" && f.Page <= 1 {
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
		var ge *GitHubError
		if errors.As(err, &ge) && (ge.Status == 401 || ge.Status == 403 || ge.Status == 404) {
			writeErr(w, 403, errors.New("当前账号无权读取或仓库不可见"))
			return
		}
		writeErr(w, 502, errors.New("平台运行记录暂不可用，请稍后刷新"))
		return
	}
	send(map[string]any{"runs": runs, "total": total, "provider": GitProviderGitHub})
}

// CommitCI 按完整提交汇总，运行结果未知时不展示成功。
type CommitCI struct {
	State string `json:"state"` // 运行中、成功、失败、取消或未知
	URL   string `json:"url"`
	Runs  int    `json:"runs"`
}

// handleCommitCI 接收 w（响应）和 r（项目请求），无返回值。只允许使用匹配的缓存，刷新失败不能泄露已撤权运行。
func (m *Module) handleCommitCI(w http.ResponseWriter, r *http.Request) {
	window := m.platformWindow(r)
	w.Header().Set("Cache-Control", "private, no-store")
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
	rr := m.resolveProjectRemote(r.Context(), p)
	if !rr.Authed || rr.Provider != GitProviderGitHub || !strings.EqualFold(rr.RepoPath, p.GithubRepo) {
		writeJSON(w, http.StatusOK, out)
		return
	}
	m.ci.mu.Lock()
	st := m.ci.by[p.ID]
	fresh := st.matches(p) && st.resolved == rr.AccountID && time.Since(st.fetched) < ciIdlePoll
	m.ci.mu.Unlock()
	if !fresh {
		_, _ = m.refreshCI(r.Context(), p)
	}
	// 刷新可能清空过期凭据对应的运行。重新取得快照，不能返回刷新前捕获的切片。
	m.ci.mu.Lock()
	var runs []WorkflowRun
	if current := m.ci.by[p.ID]; current.matches(p) && current.resolved == rr.AccountID && current.err == "" && time.Since(current.fetched) < ciIdlePoll {
		runs = current.runs
	}
	m.ci.mu.Unlock()
	// 同名仓库的账号切换可能发生在等待刷新期间。只读摘要沿用无证据时的空映射，不能误报成功。
	if len(runs) > 0 && m.currentCISource(r.Context(), p.ID, ciSource(p, rr), rr, false) && window.current(m, r) {
		out = commitStates(runs)
	}
	writeJSON(w, http.StatusOK, out)
}

// commitStates 接收运行列表，返回按完整提交聚合的证据。未认识的结果覆盖成功，不能把未知当成通过，无错误。
func commitStates(runs []WorkflowRun) map[string]CommitCI {
	rank := map[string]int{"success": 1, "unknown": 2, "cancelled": 3, "failure": 4, "running": 5}
	out := map[string]CommitCI{}
	for _, r := range runs {
		if !reviewSHA.MatchString(r.HeadSHA) {
			continue
		}
		s := "unknown"
		switch {
		case r.Status == "unknown" || r.Status == "":
		case r.Active():
			s = "running"
		case r.Conclusion == "success":
			s = "success"
		case ci.Failed(r.Conclusion):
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

// ciEvidenceSource 接收 r（*http.Request，作业、产物或日志读取请求），返回唯一来源摘要。
// 查询损坏、缺失或重复时返回空串，交给来源核对逻辑统一拒绝，不能只取首个可解析值。
func ciEvidenceSource(r *http.Request) string {
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil || len(query["source"]) != 1 {
		return ""
	}
	return query.Get("source")
}

// handleJobs 接收 w（http.ResponseWriter）和 r（*http.Request，选定运行），无返回值。来源已切换时返回冲突，不交付旧作业。
func (m *Module) handleJobs(w http.ResponseWriter, r *http.Request) {
	window := m.platformWindow(r)
	w.Header().Set("Cache-Control", "no-store")
	p, err := m.st.GetProject(chi.URLParam(r, "id"))
	if err != nil {
		storeErr(w, err)
		return
	}
	id, err := idParam(r, "rid")
	if err != nil {
		writeErr(w, 400, err)
		return
	}
	source := ciEvidenceSource(r)
	rr, err := m.ciTarget(r.Context(), p, source)
	if err != nil {
		writeErr(w, 409, err)
		return
	}
	var jobs []Job
	if rr.Provider == GitProviderGitLab {
		jobs, err = m.gitlabJobs(r.Context(), rr, id)
	} else {
		var gh *githubClient
		gh, err = m.githubClientFor(r.Context(), rr)
		if err == nil {
			jobs, err = gh.jobs(r.Context(), rr.RepoPath, id)
		}
	}
	if err != nil {
		writeErr(w, 502, errors.New("无法读取作业，请核对平台权限或稍后刷新"))
		return
	}
	if !m.currentCISource(r.Context(), p.ID, source, rr, false) || !window.current(m, r) {
		writeErr(w, http.StatusConflict, errors.New("CI 来源已变化，请刷新运行后再查作业"))
		return
	}
	// 日志入口目前只接受浏览器能精确表示的数字。重复或舍入后可能指向其他作业，整批停用并提示回平台查看。
	seen := make(map[int64]bool, len(jobs))
	for i := range jobs {
		id := jobs[i].ID
		if id < 1 || id > 1<<53-1 || seen[id] {
			writeErr(w, http.StatusBadGateway, errors.New("无法准确区分作业编号，请在平台查看"))
			return
		}
		seen[id] = true
		jobs[i].HTMLURL = ciWebLink(rr, jobs[i].HTMLURL)
	}
	writeJSON(w, 200, jobs)
}

// handleJobLog 接收响应与选定作业请求，无返回值。先验证来源，失败时仅返回安全说明，日志不缓存。
func (m *Module) handleJobLog(w http.ResponseWriter, r *http.Request) {
	window := m.platformWindow(r)
	w.Header().Set("Cache-Control", "no-store")
	p, err := m.st.GetProject(chi.URLParam(r, "id"))
	if err != nil {
		storeErr(w, err)
		return
	}
	id, err := idParam(r, "jid")
	if err != nil {
		writeErr(w, 400, err)
		return
	}
	snapshot, _, err := m.readJobSnapshot(r.Context(), p, ciEvidenceSource(r), id)
	if !window.current(m, r) {
		writeErr(w, http.StatusConflict, errCILogChanged)
		return
	}
	if errors.Is(err, errCILogChanged) {
		writeErr(w, http.StatusConflict, err)
		return
	}
	if err != nil {
		writeErr(w, http.StatusBadGateway, err)
		return
	}
	writeJSON(w, http.StatusOK, snapshot)
}

// forceCIPoll 接收 id（刚发起运行的项目），无返回值，无错误。只在缓存锁内标记下轮应刷新。
func (m *Module) forceCIPoll(id string) {
	m.ci.mu.Lock()
	// 发起重跑前已经在途的旧样本不能覆盖强制刷新标记，否则可能推迟到下一轮空闲轮询。
	delete(m.ci.pending, id)
	if st := m.ci.by[id]; st != nil {
		st.fetched = time.Time{}
	}
	m.ci.mu.Unlock()
}

// handleTemplates 接收 w（http.ResponseWriter）和 r（*http.Request），无返回值。
// 工作树或用户切换后返回冲突，避免将旧项目的工作流正文带入另一份预览。
func (m *Module) handleTemplates(w http.ResponseWriter, r *http.Request) {
	a, ok := m.ciFileRequest(w, r)
	if !ok {
		return
	}
	templates, local := workflowTemplates(a.dir, a.project.Name), localWorkflows(a.dir)
	if !a.current(m, r, false) {
		writeErr(w, http.StatusConflict, errCIFileChanged)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"templates": templates, "local": local})
}

// handleWriteTemplate 接收 w（http.ResponseWriter）和 r（*http.Request，模板编号和用户选择），无返回值。
// 允许新建。只有用户明确允许覆盖时才替换已有普通文件，错误时不提交、不触发远端工作流。
func (m *Module) handleWriteTemplate(w http.ResponseWriter, r *http.Request) {
	a, ok := m.ciFileRequest(w, r)
	if !ok {
		return
	}
	var in struct {
		Overwrite bool   `json:"overwrite"`
		Content   string `json:"content"`
		File      string `json:"file"`
	}
	if !decodeProjectRequest(w, r, &in) {
		return
	}
	for _, tpl := range workflowTemplates(a.dir, a.project.Name) {
		if tpl.ID != chi.URLParam(r, "tid") {
			continue
		}
		if in.File == "" {
			in.File = filepath.Base(tpl.File)
		}
		if strings.TrimSpace(in.Content) == "" {
			in.Content = tpl.Content
		}
		if m.saveCIFile(w, r, a, in.File, in.Content, true, in.Overwrite) {
			writeJSON(w, http.StatusOK, map[string]any{"ok": true, "file": workflowsDir + "/" + in.File})
		}
		return
	}
	writeErr(w, http.StatusNotFound, errors.New("这个项目没有该模板"))
}

// handleWorkflowFile 接收 w（http.ResponseWriter）和 r（*http.Request，项目及文件名），无返回值。
// 文件不存在时返回 404，读取不完整或绑定已变时拒绝将原文交给编辑器。
func (m *Module) handleWorkflowFile(w http.ResponseWriter, r *http.Request) {
	a, ok := m.ciFileRequest(w, r)
	if !ok {
		return
	}
	name := chi.URLParam(r, "file")
	if err := validWorkflowFile(name); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	var raw []byte
	root, err := openCIDirectory(a.dir, nil)
	if err == nil {
		defer root.Close()
		raw, err = readCIFile(root, name)
	}
	if errors.Is(err, os.ErrNotExist) {
		writeErr(w, http.StatusNotFound, fmt.Errorf("%s 不存在", name))
		return
	}
	if err != nil || !a.current(m, r, false) {
		writeErr(w, http.StatusConflict, errCIFileChanged)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"file": name, "path": workflowsDir + "/" + name, "content": string(raw)})
}

// handleSaveWorkflowFile 接收 w（http.ResponseWriter）和 r（*http.Request，文件名与正文），无返回值。
// 编辑器仅能替换已有工作流。文件已删除时不自动重建，保存失败时由用户重新读取。
func (m *Module) handleSaveWorkflowFile(w http.ResponseWriter, r *http.Request) {
	a, ok := m.ciFileRequest(w, r)
	if !ok {
		return
	}
	var in struct {
		Content string `json:"content"`
	}
	if !decodeProjectRequest(w, r, &in) {
		return
	}
	name := chi.URLParam(r, "file")
	if m.saveCIFile(w, r, a, name, in.Content, false, true) {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "workflow": parseWorkflow(name, []byte(in.Content))})
	}
}

// saveCIFile 接收 w（http.ResponseWriter）、r（*http.Request）、a（ciFileAccess，原工作树）、
// name 和 content（string，文件名及正文）、create 和 overwrite（bool，创建与替换意图）。
// 返回写入是否成功，校验失败或并发冲突直接写入响应。同项目两种入口互斥，不持有数据库事务。
func (m *Module) saveCIFile(w http.ResponseWriter, r *http.Request, a ciFileAccess, name, content string, create, overwrite bool) bool {
	if err := validWorkflowFile(name); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return false
	}
	if len(content) > 256<<10 {
		writeErr(w, http.StatusBadRequest, errors.New("内容过长"))
		return false
	}
	if err := checkWorkflowYAML(content); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return false
	}
	unlock, ok := m.acquireProjectOp(w, a.project, "保存工作流")
	if !ok {
		return false
	}
	defer unlock()
	if err := a.save(m, r, name, content, create, overwrite); err != nil {
		if !create && errors.Is(err, os.ErrNotExist) {
			writeErr(w, http.StatusNotFound, fmt.Errorf("%s 不存在", name))
		} else if !overwrite && errors.Is(err, os.ErrExist) {
			writeErr(w, http.StatusConflict, fmt.Errorf("%s 已存在", name))
		} else {
			writeErr(w, http.StatusConflict, errCIFileChanged)
		}
		return false
	}
	m.Refresh(r.Context(), a.project)
	return true
}
