// Package projects 管理项目、仓库与研发计划。项目独占自身资料与关联标识，外部能力由宿主按协议装配。
package projects

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/events"
	"github.com/tp-life/workbench/httpx"
	"github.com/tp-life/workbench/module"
	wbstore "github.com/tp-life/workbench/store"
	"github.com/tp-life/workbench/syncer"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"dashbord/modules/hostkit/syncledger"
)

const (
	// staleDirty is how long uncommitted changes may sit before the workbench warns.
	staleDirty                = 72 * time.Hour
	refreshPar                = 4
	DefaultRepoRefreshMinutes = 15
)

// Detector infers build settings for a directory (the deploy module's detection).
type Detector func(dir string) (serviceType, buildCommand string)

// LocalDetectInfo holds full deployment metadata inferred from a local directory or single file.
type LocalDetectInfo struct {
	Name                string            `json:"name"`
	Slug                string            `json:"slug"`
	ServiceType         string            `json:"service_type"`
	Framework           string            `json:"framework"`
	BuildCommand        string            `json:"build_command"`
	ArtifactMappings    []ArtifactMapping `json:"artifact_mappings"`
	DefaultExecStart    string            `json:"default_exec_start"`
	PostExtractCmd      string            `json:"post_extract_cmd"`
	DefaultRemoteDir    string            `json:"default_remote_dir"`
	DefaultDockerConfig DockerConfig      `json:"default_docker_config"`
}

// PathDetector inspects any local directory or file (Git or non-Git) and returns deployment defaults.
type PathDetector func(path string) (LocalDetectInfo, error)

// Module implements module.Module, module.Migrator, module.Summarizer, module.HomeContributor,
// module.UngatedMounter, and syncer.Provider.
type Module struct {
	// 仅在注册阶段写入，之后只读。项目待办异常不应阻塞整个工作台启动。
	// DraftOwner 由宿主从已鉴权请求中解析稳定的库内用户标识。未提供时只允许普通在线表单。
	DraftOwner func(*http.Request) string
	syncPaused bool
	st         *Store
	Events     *events.Bus
	AI         LLMStreamer
	aiReviews  aiReviews
	// Broker reaches sibling modules (notes for the linked note tree); nil leaves them out.
	Broker     *broker.Broker
	Detect     Detector
	DetectPath PathDetector
	// ProxyResolver returns proxyd's mixed HTTP/SOCKS5 address ("host:port") when enabled.
	ProxyResolver func(ctx context.Context) (string, error)
	// Loc is the time zone all-day tasks and milestones are laid out in.
	Loc *time.Location

	gh            *githubClient
	ci            ciCache
	readme        readmeCache
	runs          scriptRuns
	clones        cloneManager
	testTransport http.RoundTripper

	opMu sync.Mutex
	busy map[string]string // project id -> running remote op

	stopMu sync.Mutex
	stop   chan struct{}
	done   chan struct{}
	// refreshCh carries a new repo status check interval (panel settings, minutes; 0 = off) to the
	// running refresh loop.
	refreshCh chan int
}

func New(wb *wbstore.Store) *Module {
	return NewWithStore(NewStore(wb))
}

func NewWithStore(st *Store) *Module {
	return &Module{
		st:        st,
		busy:      map[string]string{},
		Loc:       time.Local,
		gh:        newGitHubClient(newGitHubAuth(st)),
		ci:        ciCache{by: map[string]*ciState{}},
		readme:    readmeCache{by: map[string]*readmeCacheEntry{}},
		runs:      scriptRuns{byID: map[string]*ScriptRun{}, list: map[string][]*ScriptRun{}},
		clones:    cloneManager{byID: map[string]*CloneTask{}},
		refreshCh: make(chan int, 1),
	}
}

func (m *Module) Store() *Store         { return m.st }
func (m *Module) SetHooks(h StoreHooks) { m.st.SetHooks(h) }

// SyncAdapter 无参数，返回项目同步适配器。注册恢复未完成时保留模块可见性，各同步操作显式返回暂停错误。
func (m *Module) SyncAdapter() syncer.Adapter {
	if m.syncPaused {
		return syncledger.Paused(SyncModProjects)
	}
	return &registeredProjectsAdapter{owner: m, ProjectsAdapter: NewProjectsAdapter(m.st)}
}

func (m *Module) ID() string { return "projects" }

// MountUngated exposes cross-module GitHub credentials and Git platform accounts outside the
// "projects" feature gate so other modules (e.g. devtools, plugins, global panel settings) can
// manage credentials even when the Projects module is disabled on this device.
func (m *Module) MountUngated(r chi.Router) {
	r.Get("/projects-hub/github/status", m.handleGitHubStatus)
	r.Put("/projects-hub/github/settings", m.handleGitHubSettings)
	m.mountGitAccounts(r)
}

// Mount 将项目接口注册到受功能开关保护的 r（chi.Router），无返回值。重复路由由宿主检查。
// 旧版移除路径归项目所有，部署模块缺席时也应给旧客户端明确的归档提示。
func (m *Module) Mount(r chi.Router) {
	// 旧地址保持可用，操作由项目所有者执行。公开的发布配置协议只传配置子集，写入必须匹配版本。
	r.Get("/projects", m.handleListProjects)
	r.Post("/projects", m.handleCreateProject)
	r.Put("/projects/{id}", m.handleUpdateProject)
	r.Delete("/projects/{id}", rejectLegacyRemoval)
	r.Get("/projects-hub/deployment/v1", m.handleDeploymentList)
	r.Post("/projects-hub/deployment/v1", m.handleDeploymentCreate)
	r.Put("/projects-hub/deployment/v1/{id}", m.handleDeploymentUpdate)
	r.Get("/projects-hub", m.handleList)
	r.Get("/projects-hub/groups", m.handleGroups)
	r.Post("/projects-hub/groups", m.handleGroupChange)
	r.Get("/projects-hub/groups/{groupID}/cleanup", m.handleCleanupPreview)
	r.Post("/projects-hub/groups/{groupID}/cleanup", m.handleCleanupPlan)
	r.Get("/projects-hub/recycled-projects", m.handleRecycledProjects)
	r.Get("/projects-hub/field-conflicts", m.handleFieldReviews)
	r.Get("/projects-hub/field-conflicts/{conflict}", m.handleFieldReview)
	r.Post("/projects-hub/field-conflicts/{conflict}", m.handleFieldReview)
	r.Get("/projects-hub/{id}/recycle/preview", m.handleProjectImpact)
	r.Get("/projects-hub/{id}/recycle/cleanup", m.handleCleanupPreview)
	r.Post("/projects-hub/{id}/recycle/cleanup", m.handleCleanupPlan)
	r.Post("/projects-hub/{id}/recycle/project", m.handleProjectBatch)
	r.Post("/projects-hub/scan", m.handleScan)
	r.Post("/projects-hub/import", m.handleImport)
	r.Post("/projects-hub/import-local", m.handleImportLocal)
	r.Post("/projects-hub/refresh", m.handleRefreshAll)
	// 旧服务端不认识预览字段，会把没有 ids 的拉取视为全量执行。新旧协议必须分路由。
	r.Post("/projects-hub/batch", rejectLegacyBatch)
	r.Post("/projects-hub/batch/v2", m.handleBatch)
	r.Put("/projects-hub/{id}/meta", m.handleMeta)
	r.Get("/projects-hub/{id}/note-tree", m.handleNoteTree)
	r.Post("/projects-hub/{id}/refresh", m.handleRefresh)
	r.Get("/projects-hub/{id}/git/status", m.handleStatus)
	r.Get("/projects-hub/{id}/git/log", m.handleLog)
	r.Get("/projects-hub/{id}/git/commits/{sha}", m.handleCommit)
	r.Get("/projects-hub/{id}/git/diff", m.handleWorkDiff)
	r.Get("/projects-hub/{id}/git/refs", m.handleRefs)
	r.Post("/projects-hub/{id}/git/{op}", m.handleRemoteOp)
	m.mountGitOps(r)
	m.mountAI(r)
	m.mountPlatform(r)
	m.mountPlan(r)
	m.mountCI(r)
	m.mountScripts(r)
	m.mountOpeners(r)
	m.mountRelease(r)
	m.mountRemoteImport(r)
	m.mountReadme(r)
}

// Start runs the background status refresher until Stop/Close. Idempotent and safe to restart.
func (m *Module) Start() {
	m.stopMu.Lock()
	if m.stop != nil {
		m.stopMu.Unlock()
		return
	}
	stop, done := make(chan struct{}), make(chan struct{})
	runCtx, runCancel := context.WithCancel(context.Background())
	m.stop, m.done = stop, done
	m.stopMu.Unlock()
	go func() {
		<-stop
		runCancel()
	}()
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		wg.Wait()
		runCancel()
		close(done)
	}()
	go func() {
		defer wg.Done()
		m.ciLoop(stop)
	}()
	go func() {
		defer wg.Done()
		select {
		case <-stop:
			return
		case <-time.After(5 * time.Second):
		}
		m.RefreshAll(runCtx)
		minutes := DefaultRepoRefreshMinutes
		if m.st.hooks.RepoRefreshMinutes != nil {
			minutes = m.st.hooks.RepoRefreshMinutes()
		}
		var t *time.Ticker
		var tick <-chan time.Time
		reset := func(min int) {
			if t != nil {
				t.Stop()
				t, tick = nil, nil
			}
			if min > 0 {
				t = time.NewTicker(time.Duration(min) * time.Minute)
				tick = t.C
			}
		}
		reset(minutes)
		defer func() { reset(0) }()
		for {
			select {
			case <-stop:
				return
			case min := <-m.refreshCh:
				reset(min)
			case <-tick:
				m.RefreshAll(runCtx)
			}
		}
	}()
}

// SetRepoRefreshMinutes applies a changed repo check interval to the background loop.
func (m *Module) SetRepoRefreshMinutes(minutes int) {
	select {
	case m.refreshCh <- minutes:
	default:
		// The loop is not running (or a change is already queued); Start reads the stored value.
		select {
		case <-m.refreshCh:
		default:
		}
		select {
		case m.refreshCh <- minutes:
		default:
		}
	}
}

// Stop halts background repo refresh and CI polling; Start may be called again later.
func (m *Module) Stop() {
	m.stopMu.Lock()
	stop, done := m.stop, m.done
	m.stop, m.done = nil, nil
	m.stopMu.Unlock()
	if stop != nil {
		close(stop)
		<-done
	}
}

func (m *Module) Close() error {
	m.stopAllScripts()
	m.stopAllClones()
	m.Stop()
	return nil
}

// ---------------------------------------------------------------- refresh

// Refresh reads the repository status of p and stores the snapshot.
func (m *Module) Refresh(ctx context.Context, p *Project) *GitSnapshot {
	dir := expandHome(p.LocalDir)
	var snap GitSnapshot
	switch {
	case dir == "":
		if strings.TrimSpace(p.RepoRemote) != "" || strings.TrimSpace(p.GithubRepo) != "" {
			// Remote-reference project (not yet cloned locally): normal state, not an error.
			snap.IsRepo = false
			snap.Branch = p.DefaultBranch
		} else {
			snap.Error = "未设置本地目录"
		}
	default:
		fi, err := os.Stat(dir)
		if err != nil {
			snap.Error = "本地路径不存在：" + dir
		} else if !fi.IsDir() {
			// Single-file local deploy project (e.g. compiled binary): normal state without Git.
			snap.IsRepo = false
		} else if st, err := gitStatus(ctx, dir); err != nil {
			if errors.Is(err, errNotRepo) {
				// Plain local directory (e.g. compiled dist folder): normal state without Git.
				snap.IsRepo = false
			} else {
				snap.Error = err.Error()
			}
		} else {
			snap = st.GitSnapshot
			m.syncRemote(ctx, p, dir)
		}
	}
	snap.CheckedAt = time.Now().UTC()
	m.store(ctx, p, &snap, dir)
	return &snap
}

// store saves a new snapshot: keeps DirtySince across dirty snapshots and links commits that
// arrived since the previous one to tasks.
func (m *Module) store(ctx context.Context, p *Project, snap *GitSnapshot, dir string) {
	prevHead := ""
	if p.Git != nil {
		prevHead = p.Git.HeadSHA
	}
	if snap.Dirty() {
		snap.DirtySince = snap.CheckedAt
		if p.Git != nil && p.Git.Dirty() && !p.Git.DirtySince.IsZero() {
			snap.DirtySince = p.Git.DirtySince
		}
	}
	if snap.Error == "" {
		m.linkCommits(ctx, p, prevHead, snap.HeadSHA, dir)
	} else if prevHead != "" {
		snap.HeadSHA = prevHead // keep the baseline while the repository is unreadable
	}
	_ = m.st.SetProjectGit(p.ID, snap)
	p.Git = snap
}

// RefreshAll refreshes every non-archived project that has a local directory.
func (m *Module) RefreshAll(ctx context.Context) {
	list, err := m.st.ListProjects()
	if err != nil {
		return
	}
	sem := make(chan struct{}, refreshPar)
	var wg sync.WaitGroup
	for i := range list {
		p := &list[i]
		if p.Archived || strings.TrimSpace(p.LocalDir) == "" {
			continue
		}
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			m.Refresh(ctx, p)
		}()
	}
	wg.Wait()
}

// syncRemote updates the stored remote / GitHub repository from git config. A GitHub repository
// entered by hand is kept while no remote points at GitHub.
func (m *Module) syncRemote(ctx context.Context, p *Project, dir string) *RepoInfo {
	info, err := gitRepoInfo(ctx, dir)
	if err != nil {
		return nil
	}
	meta := ProjectMeta{}
	changed := false
	if info.Remote != p.RepoRemote {
		meta.RepoRemote, changed = &info.Remote, true
	}
	if info.GithubRepo != "" && info.GithubRepo != p.GithubRepo {
		meta.GithubRepo, changed = &info.GithubRepo, true
	}
	if p.DefaultBranch == "" && info.DefaultBranch != "" {
		meta.DefaultBranch, changed = &info.DefaultBranch, true
	}
	if changed {
		if np, err := m.st.UpdateProjectMeta(p.ID, meta); err == nil {
			np.Git = p.Git
			*p = *np
		}
	}
	return info
}

// ---------------------------------------------------------------- summary

// Summary implements module.Summarizer.
func (m *Module) Summary(ctx context.Context) (module.Summary, error) {
	list, err := m.st.ListProjects()
	if err != nil {
		return module.Summary{}, err
	}
	var total, dirty, ahead, behind int
	alerts := []module.Alert{}
	now := time.Now()
	for _, p := range list {
		if p.Archived {
			continue
		}
		total++
		g := p.Git
		if g == nil {
			continue
		}
		if g.Error != "" && p.Kind == ProjectKindCode {
			if strings.TrimSpace(p.LocalDir) == "" && (strings.TrimSpace(p.RepoRemote) != "" || strings.TrimSpace(p.GithubRepo) != "") {
				continue
			}
			alerts = append(alerts, module.Alert{
				ID: "projects." + p.ID + ".error", Severity: module.ToneWarn,
				Title: p.Name + " 仓库不可用", Detail: g.Error,
				Link: &module.Link{Module: "projects", Tab: p.ID},
			})
			continue
		}
		if g.Dirty() {
			dirty++
			if !g.DirtySince.IsZero() && now.Sub(g.DirtySince) > staleDirty {
				alerts = append(alerts, module.Alert{
					ID: "projects." + p.ID + ".dirty", Severity: module.ToneWarn,
					Title:  p.Name + " 有未提交的改动",
					Detail: fmt.Sprintf("%d 个文件已改动超过 %d 天", g.Changed+g.Untracked+g.Conflicted, int(now.Sub(g.DirtySince).Hours()/24)),
					Link:   &module.Link{Module: "projects", Tab: p.ID},
				})
			}
		}
		if g.Ahead > 0 {
			ahead++
		}
		if g.Behind > 0 {
			behind++
		}
	}
	names := map[string]string{}
	for _, p := range list {
		if !p.Archived {
			names[p.ID] = p.Name
		}
	}
	overdue := 0
	for _, a := range m.overdueAlerts(now, names) {
		overdue += a.n
		alerts = append(alerts, module.Alert{
			ID: "projects." + a.projectID + ".overdue", Severity: module.ToneWarn,
			Title: fmt.Sprintf("%s 有 %d 个任务已过期", names[a.projectID], a.n),
			Link:  &module.Link{Module: "projects", Tab: a.projectID},
		})
	}
	ciAlerts, ciFailing := m.ciAlerts(list)
	alerts = append(alerts, ciAlerts...)
	headline := fmt.Sprintf("%d 个项目", total)
	if ciFailing > 0 {
		headline += fmt.Sprintf(" · %d 个 CI 失败", ciFailing)
	}
	if overdue > 0 {
		headline += fmt.Sprintf(" · %d 个任务过期", overdue)
	}
	if dirty > 0 {
		headline += fmt.Sprintf(" · %d 个有未提交改动", dirty)
	}
	if ahead > 0 {
		headline += fmt.Sprintf(" · %d 个待推送", ahead)
	}
	tone := func(n int) module.Tone {
		if n > 0 {
			return module.ToneWarn
		}
		return ""
	}
	return module.Summary{
		State:    module.StateFromAlerts(alerts),
		Headline: headline,
		Metrics: []module.Metric{
			{Key: "total", Label: "项目", Value: strconv.Itoa(total)},
			{Key: "dirty", Label: "未提交", Value: strconv.Itoa(dirty), Tone: tone(dirty)},
			{Key: "ahead", Label: "待推送", Value: strconv.Itoa(ahead), Tone: tone(ahead)},
			{Key: "behind", Label: "落后远端", Value: strconv.Itoa(behind)},
		},
		Alerts: alerts,
	}, nil
}

// ---------------------------------------------------------------- HTTP

var (
	writeJSON = httpx.WriteJSON
	writeErr  = httpx.WriteErr
)

func (m *Module) project(w http.ResponseWriter, r *http.Request) (*Project, string, bool) {
	p, err := m.st.GetProject(chi.URLParam(r, "id"))
	if err != nil {
		code := http.StatusInternalServerError
		if errors.Is(err, ErrNotFound) {
			code = http.StatusNotFound
			err = errors.New("项目不存在")
		}
		writeErr(w, code, err)
		return nil, "", false
	}
	dir := expandHome(p.LocalDir)
	if dir == "" {
		writeErr(w, http.StatusBadRequest, errors.New("项目没有设置本地目录"))
		return nil, "", false
	}
	return p, dir, true
}

func gitHTTPErr(w http.ResponseWriter, err error) {
	code := http.StatusBadGateway
	if errors.Is(err, errNotRepo) {
		code = http.StatusBadRequest
	}
	writeErr(w, code, err)
}

func (m *Module) handleList(w http.ResponseWriter, r *http.Request) {
	list, err := m.st.ListProjects()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	sort.SliceStable(list, func(i, j int) bool { return strings.ToLower(list[i].Name) < strings.ToLower(list[j].Name) })
	writeJSON(w, http.StatusOK, list)
}

func (m *Module) handleScan(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Root          string `json:"root"`
		Depth         int    `json:"depth"`
		IncludeNonGit *bool  `json:"include_non_git"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	root := expandHome(in.Root)
	if root == "" {
		writeErr(w, http.StatusBadRequest, errors.New("请选择要扫描的目录"))
		return
	}
	if fi, err := os.Stat(root); err != nil || !fi.IsDir() {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("目录不存在：%s", root))
		return
	}
	includeNonGit := true
	if in.IncludeNonGit != nil {
		includeNonGit = *in.IncludeNonGit
	}
	cands, truncated := scanProjects(root, in.Depth, includeNonGit)
	list, _ := m.st.ListProjects()
	for i := range cands {
		for _, p := range list {
			if sameDir(cands[i].Dir, expandHome(p.LocalDir)) {
				cands[i].ProjectID = p.ID
				break
			}
		}
	}
	if cands == nil {
		cands = []Candidate{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"root": root, "candidates": cands, "truncated": truncated})
}

type importResult struct {
	Dir     string   `json:"dir"`
	Project *Project `json:"project,omitempty"`
	Error   string   `json:"error,omitempty"`
	Existed bool     `json:"existed,omitempty"`
}

func (m *Module) handleImport(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Dirs []string `json:"dirs"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if len(in.Dirs) == 0 {
		writeErr(w, http.StatusBadRequest, errors.New("没有选择目录"))
		return
	}
	existing, _ := m.st.ListProjects()
	out := make([]importResult, 0, len(in.Dirs))
	for _, raw := range in.Dirs {
		res := m.importOne(r.Context(), expandHome(raw), existing)
		if res.Project != nil && !res.Existed {
			existing = append(existing, *res.Project)
		}
		out = append(out, res)
	}
	m.changed("导入了项目")
	writeJSON(w, http.StatusOK, out)
}

// handleImportLocal registers any existing local directory or single file (e.g. compiled binary or
// Node dist/ folder) as a project without requiring a .git repository.
func (m *Module) handleImportLocal(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Path                string            `json:"path"`
		Name                string            `json:"name"`
		Slug                string            `json:"slug"`
		ServiceType         string            `json:"service_type"`
		Description         string            `json:"description"`
		BuildCommand        *string           `json:"build_command"`
		ArtifactMappings    []ArtifactMapping `json:"artifact_mappings"`
		IgnorePatterns      []string          `json:"ignore_patterns"`
		DefaultRemoteDir    string            `json:"default_remote_dir"`
		DefaultExecStart    *string           `json:"default_exec_start"`
		PostExtractCmd      *string           `json:"post_extract_cmd"`
		DefaultDockerConfig *DockerConfig     `json:"default_docker_config"`
		Kind                string            `json:"kind"` // default "deploy"
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	pPath := expandHome(in.Path)
	if pPath == "" {
		writeErr(w, http.StatusBadRequest, errors.New("请选择本地目录或文件路径"))
		return
	}
	fi, err := os.Stat(pPath)
	if err != nil {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("本地路径不存在：%s", pPath))
		return
	}

	// If this exact path is already managed, return it cleanly.
	existing, _ := m.st.ListProjects()
	for i := range existing {
		if sameDir(pPath, expandHome(existing[i].LocalDir)) {
			m.Refresh(r.Context(), &existing[i])
			writeJSON(w, http.StatusOK, map[string]any{"project": &existing[i], "existed": true})
			return
		}
	}

	var det LocalDetectInfo
	if m.DetectPath != nil {
		if d, derr := m.DetectPath(pPath); derr == nil {
			det = d
		}
	}
	if det.Name == "" {
		det.Name = baseName(pPath)
	}
	if det.ServiceType == "" {
		if !fi.IsDir() {
			det.ServiceType = "binary"
		} else {
			det.ServiceType = "script"
		}
	}
	if len(det.ArtifactMappings) == 0 {
		if !fi.IsDir() {
			det.ArtifactMappings = []ArtifactMapping{{Source: ".", Target: baseName(pPath), Executable: det.ServiceType == "binary"}}
		} else {
			det.ArtifactMappings = []ArtifactMapping{{Source: ".", Target: ".", Executable: false}}
		}
	}
	if !fi.IsDir() && det.DefaultExecStart == "" && det.ServiceType == "binary" {
		det.DefaultExecStart = "./" + baseName(pPath)
	}

	name := strings.TrimSpace(in.Name)
	if name == "" {
		name = det.Name
	}
	slug, err := m.st.UniqueProjectSlug(strings.TrimSpace(in.Slug), name)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	svcType := strings.TrimSpace(in.ServiceType)
	if svcType == "" {
		svcType = det.ServiceType
	}
	kind := strings.TrimSpace(in.Kind)
	if kind != ProjectKindCode {
		kind = ProjectKindDeploy
	}
	desc := strings.TrimSpace(in.Description)
	if desc == "" {
		desc = det.Framework
	}
	buildCmd := det.BuildCommand
	if in.BuildCommand != nil {
		buildCmd = *in.BuildCommand
	}
	mappings := det.ArtifactMappings
	if in.ArtifactMappings != nil {
		mappings = in.ArtifactMappings
	}
	execStart := det.DefaultExecStart
	if in.DefaultExecStart != nil {
		execStart = strings.TrimSpace(*in.DefaultExecStart)
	}
	postExtract := det.PostExtractCmd
	if in.PostExtractCmd != nil {
		postExtract = strings.TrimSpace(*in.PostExtractCmd)
	}
	remoteDir := strings.TrimSpace(in.DefaultRemoteDir)
	if remoteDir == "" {
		remoteDir = "/opt/dashbord/apps/" + slug
	}
	dockerCfg := det.DefaultDockerConfig
	if in.DefaultDockerConfig != nil {
		dockerCfg = *in.DefaultDockerConfig
	}

	proj := Project{
		Name:                name,
		Slug:                slug,
		ServiceType:         svcType,
		Description:         desc,
		LocalDir:            pPath,
		BuildCommand:        buildCmd,
		ArtifactMappings:    mappings,
		IgnorePatterns:      in.IgnorePatterns,
		DefaultRemoteDir:    remoteDir,
		DefaultExecStart:    execStart,
		PostExtractCmd:      postExtract,
		DefaultDockerConfig: dockerCfg,
		Kind:                kind,
	}
	created, err := m.st.CreateProject(proj)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	// If the chosen directory itself happens to be a git repo root, attach its remote metadata too.
	if fi.IsDir() {
		if info, gerr := gitRepoInfo(r.Context(), pPath); gerr == nil && sameDir(pPath, info.Root) {
			if updated, uerr := m.st.UpdateProjectMeta(created.ID, ProjectMeta{
				RepoRemote: &info.Remote, GithubRepo: &info.GithubRepo, DefaultBranch: &info.DefaultBranch,
			}); uerr == nil {
				created = updated
			}
		}
	}
	m.Refresh(r.Context(), created)
	m.changed("添加了本地项目 " + created.Name)
	writeJSON(w, http.StatusCreated, map[string]any{"project": created, "existed": false})
}

func (m *Module) importOne(ctx context.Context, dir string, existing []Project) importResult {
	res := importResult{Dir: dir}
	fi, statErr := os.Stat(dir)
	if statErr != nil {
		res.Error = fmt.Sprintf("本地路径不存在：%s", dir)
		return res
	}

	var info *RepoInfo
	isGitRepo := false
	if fi.IsDir() {
		if gi, err := gitRepoInfo(ctx, dir); err == nil {
			info = gi
			dir = gi.Root
			res.Dir = dir
			isGitRepo = true
		} else if !errors.Is(err, errNotRepo) {
			res.Error = err.Error()
			return res
		}
	}

	for i := range existing {
		if sameDir(dir, expandHome(existing[i].LocalDir)) {
			res.Project, res.Existed = &existing[i], true
			// Fill in repository metadata a deploy project did not have yet.
			if isGitRepo && existing[i].RepoRemote == "" && info.Remote != "" {
				if p, err := m.st.UpdateProjectMeta(existing[i].ID, ProjectMeta{
					RepoRemote: &info.Remote, GithubRepo: &info.GithubRepo, DefaultBranch: &info.DefaultBranch,
				}); err == nil {
					res.Project = p
				}
			}
			m.Refresh(ctx, res.Project)
			return res
		}
	}

	if isGitRepo {
		name := baseName(dir)
		slug, err := m.st.UniqueProjectSlug("", name)
		if err != nil {
			res.Error = err.Error()
			return res
		}
		p := Project{Name: name, Slug: slug, LocalDir: dir, Kind: ProjectKindCode, ServiceType: "script"}
		if m.Detect != nil {
			p.ServiceType, p.BuildCommand = m.Detect(dir)
		}
		created, err := m.st.CreateProject(p)
		if err != nil {
			res.Error = err.Error()
			return res
		}
		created, err = m.st.UpdateProjectMeta(created.ID, ProjectMeta{
			RepoRemote: &info.Remote, GithubRepo: &info.GithubRepo, DefaultBranch: &info.DefaultBranch,
		})
		if err != nil {
			res.Error = err.Error()
			return res
		}
		m.Refresh(ctx, created)
		res.Project = created
		return res
	}

	// Non-Git local directory or single file (e.g. compiled dist/ or pre-built binary):
	// import directly as a deployable local project without requiring .git.
	var det LocalDetectInfo
	if m.DetectPath != nil {
		if d, derr := m.DetectPath(dir); derr == nil {
			det = d
		}
	}
	name := det.Name
	if name == "" {
		name = baseName(dir)
	}
	slug, err := m.st.UniqueProjectSlug(det.Slug, name)
	if err != nil {
		res.Error = err.Error()
		return res
	}
	svcType := det.ServiceType
	if svcType == "" {
		if !fi.IsDir() {
			svcType = "binary"
		} else {
			svcType = "script"
		}
	}
	mappings := det.ArtifactMappings
	if len(mappings) == 0 {
		if !fi.IsDir() {
			mappings = []ArtifactMapping{{Source: ".", Target: baseName(dir), Executable: svcType == "binary"}}
		} else {
			mappings = []ArtifactMapping{{Source: ".", Target: ".", Executable: false}}
		}
	}
	execStart := det.DefaultExecStart
	if !fi.IsDir() && execStart == "" && svcType == "binary" {
		execStart = "./" + baseName(dir)
	}
	remoteDir := det.DefaultRemoteDir
	if remoteDir == "" {
		remoteDir = "/opt/dashbord/apps/" + slug
	}
	p := Project{
		Name:                name,
		Slug:                slug,
		ServiceType:         svcType,
		Description:         det.Framework,
		LocalDir:            dir,
		BuildCommand:        det.BuildCommand,
		ArtifactMappings:    mappings,
		DefaultRemoteDir:    remoteDir,
		DefaultExecStart:    execStart,
		PostExtractCmd:      det.PostExtractCmd,
		DefaultDockerConfig: det.DefaultDockerConfig,
		Kind:                ProjectKindDeploy,
	}
	created, err := m.st.CreateProject(p)
	if err != nil {
		res.Error = err.Error()
		return res
	}
	m.Refresh(ctx, created)
	res.Project = created
	return res
}

func baseName(dir string) string {
	dir = strings.TrimRight(dir, "/\\")
	if i := strings.LastIndexAny(dir, "/\\"); i >= 0 {
		return dir[i+1:]
	}
	return dir
}

// handleMeta 接收 w（响应）和 r（兼容在线资料请求），无返回值。缺少草稿支持的浏览器也必须核对新引用。
// 旧表单可能回传未改动的悬空标识，去掉这些字段以免错误重置绑定时间，目标解析失败时不写入其余字段。
func (m *Module) handleMeta(w http.ResponseWriter, r *http.Request) {
	var in ProjectMeta
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	id := chi.URLParam(r, "id")
	if in.NoteID != nil || in.GitAccountID != nil {
		// 原关联由项目单行查询提供。查询结束后再访问能力，避免持有数据库锁或连接等待其他所有者。
		current, err := m.st.profileSnapshot(r.Context(), id)
		if err != nil {
			if errors.Is(err, ErrNotFound) {
				storeErr(w, ErrNotFound)
			} else {
				writeErr(w, http.StatusInternalServerError, errors.New("无法读取项目关联"))
			}
			return
		}
		in.NoteID = changedReference(in.NoteID, current.NoteID)
		in.GitAccountID = changedReference(in.GitAccountID, current.GitAccountID)
		if err = m.checkProfileReferences(r.Context(), in.NoteID, in.GitAccountID); err != nil {
			if errors.Is(err, errDraftNoteDenied) {
				writeErr(w, http.StatusForbidden, err)
			} else if errors.Is(err, errDraftNoteUnavailable) || errors.Is(err, errDraftAccountUnavailable) {
				writeErr(w, http.StatusServiceUnavailable, err)
			} else {
				writeErr(w, http.StatusConflict, err)
			}
			return
		}
	}
	p, err := m.st.UpdateProjectMeta(id, in)
	if err != nil {
		code := http.StatusInternalServerError
		if errors.Is(err, ErrNotFound) {
			code = http.StatusNotFound
		}
		writeErr(w, code, err)
		return
	}
	m.changed("更新了项目 " + p.Name)
	writeJSON(w, http.StatusOK, p)
}

func (m *Module) handleRefresh(w http.ResponseWriter, r *http.Request) {
	p, err := m.st.GetProject(chi.URLParam(r, "id"))
	if err != nil {
		storeErr(w, err)
		return
	}
	dir := expandHome(p.LocalDir)
	if dir == "" {
		if strings.TrimSpace(p.RepoRemote) != "" || strings.TrimSpace(p.GithubRepo) != "" {
			m.Refresh(r.Context(), p)
			writeJSON(w, http.StatusOK, p)
			return
		}
		writeErr(w, http.StatusBadRequest, errors.New("项目没有设置本地目录"))
		return
	}
	if fi, err := os.Stat(dir); err == nil && fi.IsDir() {
		m.syncRemote(r.Context(), p, dir)
	}
	m.Refresh(r.Context(), p)
	writeJSON(w, http.StatusOK, p)
}

func (m *Module) handleRefreshAll(w http.ResponseWriter, r *http.Request) {
	m.RefreshAll(r.Context())
	m.handleList(w, r)
}

func (m *Module) handleStatus(w http.ResponseWriter, r *http.Request) {
	p, dir, ok := m.project(w, r)
	if !ok {
		return
	}
	fi, err := os.Stat(dir)
	if err != nil {
		m.Refresh(r.Context(), p)
		writeErr(w, http.StatusBadRequest, fmt.Errorf("本地路径不存在：%s", dir))
		return
	}
	if !fi.IsDir() {
		snap := GitSnapshot{IsRepo: false, CheckedAt: time.Now().UTC()}
		m.store(r.Context(), p, &snap, dir)
		writeJSON(w, http.StatusOK, &Status{GitSnapshot: snap, Files: []FileChange{}})
		return
	}
	st, err := gitStatus(r.Context(), dir)
	if err != nil {
		if errors.Is(err, errNotRepo) {
			snap := GitSnapshot{IsRepo: false, CheckedAt: time.Now().UTC()}
			m.store(r.Context(), p, &snap, dir)
			writeJSON(w, http.StatusOK, &Status{GitSnapshot: snap, Files: []FileChange{}})
			return
		}
		m.Refresh(r.Context(), p)
		gitHTTPErr(w, err)
		return
	}
	// Keep the cached snapshot in step with what the user is looking at.
	snap := st.GitSnapshot
	m.store(r.Context(), p, &snap, dir)
	st.GitSnapshot = snap
	writeJSON(w, http.StatusOK, st)
}

func (m *Module) handleLog(w http.ResponseWriter, r *http.Request) {
	_, dir, ok := m.project(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	skip, _ := strconv.Atoi(q.Get("skip"))
	limit, _ := strconv.Atoi(q.Get("limit"))
	ref := q.Get("ref")
	if q.Get("all") == "1" {
		ref = "--all"
	}
	commits, err := gitLogFiltered(r.Context(), dir, ref, skip, limit, q.Get("q"), q.Get("author"), q.Get("path"))
	if err != nil {
		gitHTTPErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, commits)
}

func (m *Module) handleCommit(w http.ResponseWriter, r *http.Request) {
	_, dir, ok := m.project(w, r)
	if !ok {
		return
	}
	d, err := gitShow(r.Context(), dir, chi.URLParam(r, "sha"))
	if err != nil {
		gitHTTPErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, d)
}

func (m *Module) handleWorkDiff(w http.ResponseWriter, r *http.Request) {
	_, dir, ok := m.project(w, r)
	if !ok {
		return
	}
	d, err := gitWorkDiff(r.Context(), dir, r.URL.Query().Get("path"), r.URL.Query().Get("staged") == "1")
	if err != nil {
		gitHTTPErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, d)
}

func (m *Module) handleRefs(w http.ResponseWriter, r *http.Request) {
	_, dir, ok := m.project(w, r)
	if !ok {
		return
	}
	refs, err := gitRefs(r.Context(), dir)
	if err != nil {
		gitHTTPErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, refs)
}

var opLabel = map[string]string{"fetch": "拉取远端（fetch）", "pull": "更新（pull --ff-only）", "push": "推送（push）"}

// handleRemoteOp 接收 w（响应）和 r（指定项目与 Git 动作的请求），无返回值。非法动作、忙碌或已回收时拒绝启动。
// 操作登记后可独立于浏览器继续运行，退出时释放占用，避免回收预检误判任务已结束。
func (m *Module) handleRemoteOp(w http.ResponseWriter, r *http.Request) {
	op := chi.URLParam(r, "op")
	label, known := opLabel[op]
	if !known {
		writeErr(w, http.StatusNotFound, fmt.Errorf("不支持的操作：%s", op))
		return
	}
	p, dir, ok := m.project(w, r)
	if !ok {
		return
	}
	release, ok := m.acquireProjectOp(w, p, op)
	if !ok {
		return
	}
	defer release()

	task := events.Task{
		ID: uuid.NewString(), Kind: "git", Module: "projects", Title: p.Name + " · " + label,
		Status: "running", Link: &events.Link{Module: "projects", Tab: p.ID}, StartedAt: time.Now().UTC(),
	}
	m.publish(events.TaskEvent(task, true))
	// 浏览器关闭后远端任务仍可继续，凭据只从本机已关联的账号解析。
	opCtx := context.WithoutCancel(r.Context())
	var execCfg *gitExecConfig
	var out string
	var err error
	if p.GitAccountID != "" {
		viaProxy := false
		if p.GitAccountID != BuiltinGitHubAccountID {
			if acct, aerr := m.st.GetGitAccount(p.GitAccountID); aerr == nil {
				viaProxy = acct.ViaProxy
			}
		}
		execCfg, err = m.prepareGitExec(opCtx, p.RepoRemote, p.GitAccountID, "", viaProxy)
		if execCfg != nil {
			defer execCfg.cleanup()
		}
	}
	if err == nil {
		out, err = gitRemoteOpWithExec(opCtx, dir, op, execCfg)
	}
	fin := time.Now().UTC()
	task.FinishedAt = &fin
	if err != nil {
		task.Status, task.Message = "error", err.Error()
	} else {
		task.Status, task.Message = "success", lastLines(out, 2)
	}
	m.publish(events.TaskEvent(task, false))
	m.Refresh(context.Background(), p)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "output": out, "error": err.Error(), "project": p})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "output": out, "project": p})
}

func (m *Module) publish(ev events.Event) {
	if m.Events != nil {
		m.Events.Publish(ev)
	}
}

// changed tells open clients the project list changed (live-only, not an activity entry).
func (m *Module) changed(summary string) {
	m.publish(events.Event{Type: TypeProjectsChanged, Source: "projects", Summary: summary})
}
