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

// LocalDetectInfo 是项目侧对路径探测能力的本地消息。提示仅用于当次预览，目录本身不随配置同步。
type LocalDetectInfo struct {
	Name                string            `json:"name"`
	Slug                string            `json:"slug"`
	ServiceType         string            `json:"service_type"`
	Framework           string            `json:"framework"`
	Notes               string            `json:"notes,omitempty"`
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
	// 从宿主读取当前模块开关及本机能力。只登记查询函数，不能把一次请求的许可同步到另一台设备。
	hostAllows     func(string) bool
	syncPaused     bool
	st             *Store
	Events         *events.Bus
	AI             LLMStreamer
	aiReviews      aiReviews
	handoffExports aiReviews       // 交接文件确认独立于模型请求，停止或退出后旧预览不能直接导出。
	replays        actionApprovals // 普通命令从历史重新预览后签发独立批准。
	terminals      actionApprovals // 终端使用独立的一次性授权，项目命令批准和模型授权均不可复用。
	// Broker reaches sibling modules (notes for the linked note tree); nil leaves them out.
	Broker     *broker.Broker
	Detect     Detector
	DetectPath PathDetector
	// ProxyResolver returns proxyd's mixed HTTP/SOCKS5 address ("host:port") when enabled.
	ProxyResolver func(ctx context.Context) (string, error)
	// Loc is the time zone all-day tasks and milestones are laid out in.
	Loc *time.Location

	gh               *githubClient
	ci               ciCache
	localCIApprovals actionApprovals // 本机脚本的单次批准不可用于远端 CI。
	ciApprovals      actionApprovals // 远端运行确认独立于本机命令、发布及模型批准，进程退出即失效。
	readme           readmeCache
	runs             scriptRuns
	workflows        workflowEngine       // 设备内编排授权、活动作业和取消入口。
	profilePermits   profilePermits       // 运行配置只在执行设备申请短期批准。
	environments     environmentApprovals // 本机虚拟环境创建许可，不进入数据库或同步。
	reviews          reviewLedger         // 短时确认与回执只在当前进程有效，不保存凭据或正文。
	repoBatches      repoBatchLedger      // 本机分组操作的单次批准和执行回执，重启后失效。
	clones           cloneManager
	testTransport    http.RoundTripper

	opMu sync.Mutex
	busy map[string]string // 项目标识与正在运行的操作。
	// 同一个仓库可以由多个项目绑定。Git 写入额外按真实公共目录互斥，不持久化本机路径。
	workspaceBusy map[string]chan struct{}

	stopMu sync.Mutex
	stop   chan struct{}
	done   chan struct{}
	// refreshCh carries a new repo status check interval (panel settings, minutes; 0 = off) to the
	// running refresh loop.
	refreshCh chan int
	// 合并短时间内的多次计划变更，关闭和重启期间丢失的信号由启动核对补齐。
	scheduleWake chan struct{}
	checks       checkQueue
	commitPages  commitSegments // 仅缓存本机提交号的只读顺序，无用户偏好。
}

func New(wb *wbstore.Store) *Module {
	return NewWithStore(NewStore(wb))
}

func NewWithStore(st *Store) *Module {
	return &Module{
		st:           st,
		busy:         map[string]string{},
		Loc:          time.Local,
		gh:           newGitHubClient(newGitHubAuth(st)),
		ci:           ciCache{by: map[string]*ciState{}},
		readme:       readmeCache{by: map[string]*readmeCacheEntry{}},
		runs:         scriptRuns{byID: map[string]*ScriptRun{}, list: map[string][]*ScriptRun{}},
		clones:       cloneManager{byID: map[string]*CloneTask{}},
		refreshCh:    make(chan int, 1),
		scheduleWake: make(chan struct{}, 1),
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
	r.Get("/projects-hub/list-page", m.handleProjectPage)
	r.Get("/projects-hub/{id}/detail", m.handleProjectDetail)
	r.Get("/projects-hub/list-activity", m.handleListActivity)
	r.Get("/projects-hub/list-releases", m.handleListReleases)
	r.Get("/projects-hub/display-options", m.handleDisplay)
	r.Post("/projects-hub/display-options", m.handleSaveDisplay)
	r.Get("/projects-hub/shortcuts", m.handleShortcuts)
	r.Post("/projects-hub/shortcuts", m.handleSaveShortcuts)
	r.Get("/projects-hub/list-views", m.handleListViews)
	r.Post("/projects-hub/list-views", m.handleSaveListView)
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
	r.Post("/projects-hub/refresh/stream", m.handleCheckStream)
	// 旧服务端不认识预览字段，会把没有 ids 的拉取视为全量执行。新旧协议必须分路由。
	r.Post("/projects-hub/batch", rejectLegacyBatch)
	r.Post("/projects-hub/batch/v2", m.handleBatch)
	r.Post("/projects-hub/batch/pull", m.handlePullBatch)
	r.Post("/projects-hub/{id}/batch/preview", m.handleRepoBatchPreview)
	r.Post("/projects-hub/{id}/batch/apply", m.handleRepoBatchApply)
	r.Post("/projects-hub/{id}/batch/result", m.handleRepoBatchResult)
	r.Put("/projects-hub/{id}/meta", m.handleMeta)
	r.Post("/projects-hub/{id}/stage", m.handleStage)
	r.Get("/projects-hub/{id}/note-tree", m.handleNoteTree)
	r.Post("/projects-hub/{id}/activity/query", m.handleProjectActivity)
	r.Post("/projects-hub/{id}/activity/linked-tasks", m.handleDevelopmentTasks)
	// 控制台运行单独执行宿主的项目脚本能力检查，不允许借普通检索读取。
	r.Post("/projects-hub/{id}/activity/scripts", m.handleScriptActivity)
	r.Post("/projects-hub/{id}/reports/preview", m.handleProjectReport)
	r.Post("/projects-hub/{id}/reports/risks", m.handleReportRisks)
	// 两类设备资源分别由宿主授权，普通报告预览和保存前重读都不能顺带探测它们。
	r.Get("/projects-hub/{id}/reports/active", m.handleArchiveActive)
	r.Get("/projects-hub/{id}/reports/services", m.handleArchiveServices)
	r.Post("/projects-hub/{id}/reports/ci", m.handleReportCI)
	r.Get("/projects-hub/{id}/knowledge", m.handleKnowledge)
	r.Post("/projects-hub/{id}/knowledge", m.handleKnowledge)
	r.Post("/projects-hub/{id}/knowledge/create", m.handleKnowledgeCreate)
	r.Post("/projects-hub/{id}/refresh", m.handleRefresh)
	r.Get("/projects-hub/{id}/git/status", m.handleStatus)
	r.Get("/projects-hub/{id}/git/log", m.handleLog)
	r.Get("/projects-hub/{id}/git/source", m.handleSource)
	r.Post("/projects-hub/{id}/git/compare/view", m.handleCompare)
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

// Start 无参数，无返回值。幂等启动后台检查和持续集成轮询，关闭后可重启，单轮失败由各自循环处理。
func (m *Module) Start() {
	m.stopMu.Lock()
	if m.stop != nil {
		m.stopMu.Unlock()
		return
	}
	stop, done := make(chan struct{}), make(chan struct{})
	runCtx, runCancel := context.WithCancel(context.Background())
	m.stop, m.done = stop, done
	m.setExecutionEnabled(true)
	if m.st != nil {
		m.st.aiRuns.setEnabled(true)
	}
	m.stopMu.Unlock()
	// 无参监听协程在模块关闭时撤销所有后台订阅，无返回值或错误。
	go func() {
		<-stop
		runCancel()
	}()
	var wg sync.WaitGroup
	wg.Add(3)
	// 无参协程随模块停止取消日程请求，无返回值，临时错误在下一次核对时重试。
	go func() {
		defer wg.Done()
		m.reconcileSchedule(runCtx)
	}()
	// 无参收尾协程等待所有循环完全退出后确认关闭，无返回值或错误。
	go func() {
		wg.Wait()
		runCancel()
		close(done)
	}()
	// 无参持续集成协程自行处理轮询错误，退出时归还等待计数，无返回值。
	go func() {
		defer wg.Done()
		m.ciLoop(runCtx)
	}()
	// 无参后台协程在关闭后归还等待计数，无返回值，仓库异常不会终止模块。
	go func() {
		defer wg.Done()
		m.checkLoop(runCtx)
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

// Stop 无参数、返回值或错误，取消模型调用和工作流调度并等待轮询退出。重复调用安全，重新启动不复用旧批准。
func (m *Module) Stop() {
	m.stopMu.Lock()
	// 与启动串行切换。仅撤销在途请求会留下停用期间新登记的读取，必须同时关闭登记入口。
	if m.st != nil {
		m.st.aiRuns.setEnabled(false)
	}
	m.setExecutionEnabled(false)
	stop, done := m.stop, m.done
	m.stop, m.done = nil, nil
	m.stopMu.Unlock()
	if stop != nil {
		close(stop)
		<-done
	}
}

// Close 无参数，关闭工作流调度与本机进程后返回空错误，等待超时保留本机检查点。
func (m *Module) Close() error {
	m.closeWorkflows()
	m.stopAllScripts()
	m.stopAllClones()
	m.Stop()
	return nil
}

// ---------------------------------------------------------------- refresh

// Refresh 接收 ctx（调用上下文）、p（操作后的项目），返回新快照，探测失败写入 Error。
// 提交、构建等写操作必须重新读取工作区，不能复用操作之前排队的检查。
func (m *Module) Refresh(ctx context.Context, p *Project) *GitSnapshot {
	dir := expandHome(p.LocalDir)
	status, _ := probeRepository(ctx, p, dir)
	snap := status.GitSnapshot
	if ctx.Err() == nil && snap.IsRepo {
		m.syncRemote(ctx, p, dir)
	}
	m.store(ctx, p, &snap, dir)
	return &snap
}

// probeRepository 接收 ctx（读取上下文）、p（项目资料）、dir（展开后的路径），返回状态、工作区文件和路径访问失败标记。
// 本地普通目录和单文件部署都允许没有 Git。错误只写入本机快照，调用方决定是否提交。
func probeRepository(ctx context.Context, p *Project, dir string) (Status, bool) {
	pathFailed := false
	snap := Status{Files: []FileChange{}}
	switch {
	case dir == "":
		if strings.TrimSpace(p.RepoRemote) != "" || strings.TrimSpace(p.GithubRepo) != "" {
			// 仅关联远端的项目无需先克隆。
			snap.IsRepo = false
			snap.Branch = p.DefaultBranch
		} else {
			snap.Error = "未设置本地目录"
		}
	default:
		fi, err := os.Stat(dir)
		if err != nil {
			pathFailed = true
			snap.Error = "本地路径不存在：" + dir
		} else if !fi.IsDir() {
			// 单文件部署无需工作树。
			snap.IsRepo = false
		} else if st, err := gitStatus(ctx, dir); err != nil {
			if errors.Is(err, errNotRepo) {
				// 普通目录同样可以作为部署来源。
				snap.IsRepo = false
			} else {
				snap.Error = err.Error()
			}
		} else {
			snap = *st
		}
	}
	snap.CheckedAt = time.Now().UTC()
	return snap, pathFailed
}

// retainBaseline 接收 prev（原快照，可空）与 snap（新快照），返回旧提交标识，无错误。
// 连续脏状态沿用首次出现时间，读取失败保留提交基线，避免下一次检查漏掉新增提交。
func retainBaseline(prev, snap *GitSnapshot) string {
	head := ""
	if prev != nil {
		head = prev.HeadSHA
	}
	if snap.Dirty() {
		snap.DirtySince = snap.CheckedAt
		if prev.Dirty() && !prev.DirtySince.IsZero() {
			snap.DirtySince = prev.DirtySince
		}
	}
	if snap.Error != "" {
		snap.HeadSHA = head
	}
	return head
}

// store 接收 ctx（操作上下文）、p（项目）、snap（快照）、dir（本机目录）。无返回值，取消或改绑不覆盖当前缓存。
func (m *Module) store(ctx context.Context, p *Project, snap *GitSnapshot, dir string) {
	// 详情可能使用展开后的路径或已解析的符号链接。先核对采样位置，再用数据库中的原始路径裁决并发改绑。
	bound := expandHome(p.LocalDir)
	if ctx.Err() != nil || (dir != bound && !sameDir(dir, bound)) {
		return
	}
	prevHead := retainBaseline(p.Git, snap)
	var commits []Commit
	if snap.Error == "" {
		commits = readCommitLinks(ctx, prevHead, snap.HeadSHA, dir)
	}
	// 历史读取可能耗时。条件写入未接受原工作区时，一并丢弃旧提交，避免把旧仓库的任务编号带到新目录。
	if ctx.Err() != nil || m.st.saveProjectGit(p.ID, snap, &p.LocalDir) != nil {
		return
	}
	snap.bindRisk(p.ID, p.LocalDir)
	p.Git = snap
	m.recordCommitLinks(p, commits)
}

// remoteChanges 接收 p（原资料）和 info（已清理凭据的仓库信息），返回有变化的元数据，无错误。
// 缺少 GitHub 远端时保留手工关联，只有项目尚未选择分支时才采用检测值。
func remoteChanges(p *Project, info *RepoInfo) ProjectMeta {
	meta := ProjectMeta{}
	if info.Remote != p.RepoRemote {
		meta.RepoRemote = &info.Remote
	}
	if info.GithubRepo != "" && info.GithubRepo != p.GithubRepo {
		meta.GithubRepo = &info.GithubRepo
	}
	if p.DefaultBranch == "" && info.DefaultBranch != "" {
		meta.DefaultBranch = &info.DefaultBranch
	}
	return meta
}

// syncRemote 接收 ctx（操作上下文）、p（项目）、dir（本机目录）。读取失败或取消返回 nil，资料写入失败保留原值。
func (m *Module) syncRemote(ctx context.Context, p *Project, dir string) *RepoInfo {
	info, err := gitRepoInfo(ctx, dir)
	if err != nil || ctx.Err() != nil {
		return nil
	}
	meta := remoteChanges(p, info)
	if meta.RepoRemote != nil || meta.GithubRepo != nil || meta.DefaultBranch != nil {
		// 探测期间工作区可被另一窗口改绑。写入与回读之间若再次换目录，也不能拼接旧快照。
		if np, err := m.st.updateProjectMeta(p.ID, meta, &p.LocalDir); err == nil && np.LocalDir == p.LocalDir {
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

// localImportDefaults 接收 pPath（string，本机路径）和 fi（os.FileInfo，已核实的文件状态）。
// 返回项目导入建议，无错误。可选识别能力缺失或失败时只使用项目原有默认值，不调用其他模块的私有接口。
// 预览和正式导入分别探测，写入不信任旧预览中的文件状态。
func (m *Module) localImportDefaults(pPath string, fi os.FileInfo) LocalDetectInfo {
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
	return det
}

// handleScan 接收 w（http.ResponseWriter）与 r（*http.Request），无返回值。路径无效或模式不匹配时返回 400。
// 单路径预览与目录扫描共用文件浏览权限，前者只探测所选目标，无递归、数据库写入或出站登记。
func (m *Module) handleScan(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Mode          string `json:"mode"`
		Path          string `json:"path"`
		Root          string `json:"root"`
		Depth         int    `json:"depth"`
		IncludeNonGit *bool  `json:"include_non_git"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if in.Mode != "" {
		// 使用独立的 path 字段，旧宿主会因缺少 root 拒绝请求，避免误扫描整个目标目录。
		path := expandHome(in.Path)
		if in.Mode != "preview" || path == "" || in.Root != "" {
			writeErr(w, http.StatusBadRequest, errors.New("请选择单个本机目录或文件进行预览"))
			return
		}
		fi, err := os.Stat(path)
		if err != nil || (!fi.IsDir() && !fi.Mode().IsRegular()) {
			writeErr(w, http.StatusBadRequest, errors.New("目标不是可用的本机目录或普通文件"))
			return
		}
		writeJSON(w, http.StatusOK, m.localImportDefaults(path, fi))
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

// handleImportLocal 接收 w（http.ResponseWriter）和 r（*http.Request），导入目录或普通文件，无返回值。
// 输入错误返回 400，重复路径返回已有项目；数据库读取失败时停止，避免把未知状态当作可新建。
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
	if err != nil || (!fi.IsDir() && !fi.Mode().IsRegular()) {
		writeErr(w, http.StatusBadRequest, errors.New("目标不是可用的本机目录或普通文件"))
		return
	}

	// 重复导入返回原有项目，读取失败时不能假定目录空闲。
	existing, err := m.st.ListProjects()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, errors.New("暂时无法核对路径占用"))
		return
	}
	for i := range existing {
		if sameDir(pPath, expandHome(existing[i].LocalDir)) {
			m.Refresh(r.Context(), &existing[i])
			writeJSON(w, http.StatusOK, map[string]any{"project": &existing[i], "existed": true})
			return
		}
	}

	det := m.localImportDefaults(pPath, fi)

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

// handleRefresh 接收 w（HTTP 响应）和 r（项目请求），无返回值。复用同一绑定的检查，失败或版本失效时提示重试。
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
	targets, err := m.st.checkTargets(r.Context(), p.ID, 0)
	if err != nil {
		storeErr(w, err)
		return
	}
	if len(targets) != 1 || targets[0].dir != p.LocalDir {
		writeErr(w, http.StatusConflict, errors.New("项目目录已变化，请重新检查"))
		return
	}
	var result checkResult
	// 接收单仓终态，保存到请求局部变量，无回调错误。
	err = m.runChecks(r.Context(), targets, singleCheck, nil, func(v checkResult) error { result = v; return nil })
	if err != nil {
		return
	}
	if result.State == "stale" {
		writeErr(w, http.StatusConflict, errors.New("项目已变化，请重新检查"))
		return
	}
	if result.State == "failed" && (result.status == nil || result.status.Error == "") {
		writeErr(w, http.StatusServiceUnavailable, errors.New("仓库检查超时或状态未能保存"))
		return
	}
	p, err = m.st.GetProject(p.ID)
	if err != nil {
		storeErr(w, err)
		return
	}
	// 详情页显式请求文件列表时复用同一次 Git 读取。项目再次改绑后不得把旧目录的文件归给新项目。
	if r.URL.Query().Get("include_status") == "1" {
		if p.LocalDir != targets[0].dir || p.Git == nil || result.CheckedAt == nil || !p.Git.CheckedAt.Equal(*result.CheckedAt) {
			writeErr(w, http.StatusConflict, errors.New("工作区已变化，请重新检查"))
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"project": p, "status": result.status})
		return
	}
	writeJSON(w, http.StatusOK, p)
}

// handleRefreshAll 接收 w（HTTP 响应）和 r（兼容请求），无返回值。旧客户端仍获取完整目录，取消时不再读取列表。
func (m *Module) handleRefreshAll(w http.ResponseWriter, r *http.Request) {
	m.RefreshAll(r.Context())
	if r.Context().Err() == nil {
		m.handleList(w, r)
	}
}

// handleLog 接收 w（响应）和 r（历史查询），无返回值。分页协议由客户端显式选择，保留原数组及正文接口。
func (m *Module) handleLog(w http.ResponseWriter, r *http.Request) {
	p, dir, ok := m.project(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	if q.Get("page") == "1" {
		m.handleCommitPage(w, r, p, dir)
		return
	}
	skip, _ := strconv.Atoi(q.Get("skip"))
	limit, _ := strconv.Atoi(q.Get("limit"))
	ref := q.Get("ref")
	if q.Get("all") == "1" {
		ref = "--all"
	}
	commits, err := gitLogFiltered(context.WithValue(r.Context(), isolatedGitRead{}, true), dir, ref, skip, limit, q.Get("q"), q.Get("author"), q.Get("path"))
	if err != nil {
		gitHTTPErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, commits)
}

// handleCommit 接收 w（响应）与 r（只读请求），无返回值。读取完整提交与差异，失败返回 Git 诊断，请求取消时结束辅助进程。
func (m *Module) handleCommit(w http.ResponseWriter, r *http.Request) {
	_, dir, ok := m.project(w, r)
	if !ok {
		return
	}
	d, err := gitShow(context.WithValue(r.Context(), isolatedGitRead{}, true), dir, chi.URLParam(r, "sha"))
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

// handleRefs 接收 w（响应）与 r（只读请求），无返回值。读取分支与标签，失败返回 Git 诊断，请求取消时结束辅助进程。
func (m *Module) handleRefs(w http.ResponseWriter, r *http.Request) {
	_, dir, ok := m.project(w, r)
	if !ok {
		return
	}
	refs, err := gitRefs(context.WithValue(r.Context(), isolatedGitRead{}, true), dir)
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
	release, ok := m.acquireGitOperation(w, r, p, op)
	if !ok {
		return
	}
	defer release()
	// 旧端推送没有请求体，保持按次自愿启用。带检查的请求只能发送已经核对的单一目标。
	var push struct {
		LocalCI localCIRunID `json:"local_ci,omitempty"`
	}
	if op == "push" && r.ContentLength != 0 && !decode(w, r, &push) {
		return
	}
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
	if push.LocalCI != "" {
		// 只在本次受检推送期间传递原身份，用于远端探测前后核对。已发出的操作仍按原超时收尾。
		out, err = m.pushWithLocalCI(context.WithValue(opCtx, localCIReaderKey{}, r), p, string(push.LocalCI))
	} else if p.GitAccountID != "" {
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
	if push.LocalCI == "" && err == nil {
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

// requestIdentity 接收 r（已由宿主鉴权的 HTTP 请求），返回只在本次请求内比较的身份字符串，无解析器时沿用本机模式。
// 不赋予访问能力。空身份不能签发助手授权，普通在线表单仍由宿主鉴权，不把身份写入资料、回执或同步记录。
func (m *Module) requestIdentity(r *http.Request) string {
	if m.DraftOwner == nil {
		return "local"
	}
	return strings.TrimSpace(m.DraftOwner(r))
}
