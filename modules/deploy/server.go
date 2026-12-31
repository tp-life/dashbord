// 部署 HTTP 入口负责请求授权、目标版本核对及恢复占用提示。
package deploy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/events"
	"github.com/tp-life/workbench/httpx"
	"github.com/tp-life/workbench/module"

	"dashbord/modules/deploy/caddy"
	"dashbord/modules/deploy/deployer"
	"dashbord/modules/deploy/domain/delivery"
	deploymodel "dashbord/modules/deploy/model"
	"dashbord/modules/deploy/monitor"
	"dashbord/modules/deploy/records"
	deploystore "dashbord/modules/deploy/store"
	"dashbord/modules/deploy/tasks"
	"dashbord/modules/hostkit/model"
	"dashbord/modules/hostkit/sshkit"
)

// Server 组合部署应用与机器同步声明，装配时不读取其他模块的存储。
type Server struct {
	deploystore.HostSyncCatalog
	// 仅用于调用当前宿主注册的可选组件，不保留其他模块仓储。
	bus         *broker.Broker
	Store       records.Records
	Deployer    *deployer.Engine
	InitTasks   *tasks.InitManager
	DeployTasks *tasks.DeployManager
	CFBaseURL   string // optional override for tests
	// LocalGuard gates __local__ deployment operations in server profile when exec is restricted.
	LocalGuard func() error

	// Events links this module to integrations (e.g. Headscale installed → proxyd); nil disables it.
	Events *events.Bus
	// AutoInspectMinutes returns the panel's auto-inspect interval when the module starts
	// (0 or nil = disabled); later changes arrive through OnAutoInspectMinutes.
	AutoInspectMinutes func() int
	// RemoteSync derives the sync configuration a new Dashbord server joins with (nil = unavailable).
	RemoteSync func(deviceName string) (*RemoteSyncConfig, error)

	// TailnetKey generates Headscale pre-auth keys for 加入 tailnet (set by main from the Tailscale
	// integration); nil means keys must be typed in.
	TailnetKey TailnetKeyFunc

	// 草稿复制和进程控制使用独立的确认集合，同一实例的两种操作不能互相领取许可。
	copies          controlReviews
	controls        controlReviews
	recovery        recoveryBook
	inspectMu       sync.Mutex
	inspectEnabled  bool
	inspectInterval time.Duration
	inspectCancel   context.CancelFunc

	sftpPoolMu sync.Mutex
	sftpPool   *sshkit.SFTPPool
}

func (s *Server) ensureSFTPPool() *sshkit.SFTPPool {
	s.sftpPoolMu.Lock()
	defer s.sftpPoolMu.Unlock()
	if s.sftpPool == nil {
		s.sftpPool = sshkit.NewSFTPPool(0)
	}
	return s.sftpPool
}

func (s *Server) invalidateHostSFTP(hostID string) {
	s.sftpPoolMu.Lock()
	pool := s.sftpPool
	s.sftpPoolMu.Unlock()
	if pool != nil {
		pool.Invalidate(hostID)
	}
}

func (s *Server) effectiveLocalGuard() func() error {
	if s.LocalGuard != nil {
		return s.LocalGuard
	}
	if s.Deployer != nil {
		return s.Deployer.LocalGuard
	}
	return nil
}

// processCtrl 无参数，返回当前引擎的进程端口。没有引擎或未注册时返回 nil，无错误。
func (s *Server) processCtrl() monitor.LocalProcessController {
	if s.Deployer != nil && s.Deployer.ProcessCtrl != nil {
		return s.Deployer.ProcessCtrl
	}
	return nil
}

// HTTPErrorBody is implemented by host errors that carry their own HTTP response (the flagship's
// capability-unavailable error).
type HTTPErrorBody interface {
	error
	HTTPResponse() (status int, body any)
}

func writeGuardErr(w http.ResponseWriter, err error) {
	var he HTTPErrorBody
	if errors.As(err, &he) {
		status, body := he.HTTPResponse()
		httpx.WriteJSON(w, status, body)
		return
	}
	writeErr(w, http.StatusForbidden, err)
}

func (s *Server) checkLocalHostAllowed(w http.ResponseWriter, hostID string) bool {
	if !model.IsLocalHostID(hostID) {
		return true
	}
	if guard := s.effectiveLocalGuard(); guard != nil {
		if err := guard(); err != nil {
			writeGuardErr(w, err)
			return false
		}
	}
	return true
}

// ID implements module.Module.
func (s *Server) ID() string { return "deploy" }

// LifecycleFeatureID implements module.FeatureFollower: auto-inspection follows the "projects"
// feature switch while host/deployment APIs and broker capabilities stay ungated for frp / local / notes.
func (*Server) LifecycleFeatureID() string { return "projects" }

// Migrations implements module.Migrator: the deploy tables (machines, artifacts, deployments,
// releases, init scripts) come from deploy/store.
func (s *Server) Migrations() []module.Migration { return deploystore.Migrations() }

// SetEvents links the module and its task managers to the event bus (integrations, task tray).
func (s *Server) SetEvents(bus *events.Bus) {
	s.Events = bus
	s.InitTasks.Events = bus
	s.DeployTasks.Events = bus
}

// Start 无参数、返回值或错误。允许新预览并按设置恢复巡检，旧确认和定时任务不会因重新启用而恢复。
func (s *Server) Start() {
	s.inspectMu.Lock()
	s.inspectEnabled = true
	s.copies.setEnabled(true)
	s.controls.setEnabled(true)
	if s.DeployTasks != nil {
		s.DeployTasks.SetDeliveryEnabled(true)
	}
	s.inspectMu.Unlock()
	if s.AutoInspectMinutes != nil {
		if min := s.AutoInspectMinutes(); min > 0 {
			s.reloadAutoInspect(min)
		}
	}
}

// Stop 无参数、返回值或错误。先撤销本机许可再取消巡检，保留独立主机管理入口。
func (s *Server) Stop() {
	s.inspectMu.Lock()
	s.inspectEnabled = false
	s.copies.setEnabled(false)
	s.controls.setEnabled(false)
	if s.DeployTasks != nil {
		s.DeployTasks.SetDeliveryEnabled(false)
	}
	s.inspectInterval = 0
	s.recovery.reset(0)
	if s.inspectCancel != nil {
		s.inspectCancel()
		s.inspectCancel = nil
	}
	s.inspectMu.Unlock()
}

// Close implements module.Module: stops the periodic auto-inspection loop and drains pooled SFTP sessions.
func (s *Server) Close() error {
	s.Stop()
	s.sftpPoolMu.Lock()
	pool := s.sftpPool
	s.sftpPoolMu.Unlock()
	if pool != nil {
		pool.CloseAll()
	}
	return nil
}

// OnAutoInspectMinutes follows panel settings changes (flagship module.AutoInspectListener).
func (s *Server) OnAutoInspectMinutes(minutes int) {
	s.reloadAutoInspect(minutes)
}

// NewServer 接收 st（部署仓储）和 dep（执行器），返回本机服务，无错误。构造时不授予任何恢复权限。
func NewServer(st records.Records, dep *deployer.Engine) *Server {
	return &Server{
		Store:       st,
		Deployer:    dep,
		InitTasks:   tasks.NewInitManager(st),
		DeployTasks: tasks.NewDeployManager(st, dep),
		sftpPool:    sshkit.NewSFTPPool(0),
	}
}

// reloadAutoInspect 接收 minutes（周期分钟数），无返回值和错误。切换周期时撤权，旧周期的证据不能用于新周期。
func (s *Server) reloadAutoInspect(minutes int) {
	s.inspectMu.Lock()
	defer s.inspectMu.Unlock()
	// 保存其他面板选项也会广播当前周期，相同设置不得重建循环或意外撤权。
	interval := time.Duration(minutes) * time.Minute
	if s.inspectEnabled && s.inspectCancel != nil && interval == s.inspectInterval {
		return
	}
	s.inspectInterval = 0
	if s.inspectCancel != nil {
		s.inspectCancel()
		s.inspectCancel = nil
	}
	s.recovery.reset(0)
	if !s.inspectEnabled || minutes <= 0 || interval <= 0 {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.inspectCancel = cancel
	s.inspectInterval = interval
	s.recovery.reset(interval)
	// 无参定时任务，无返回值。串行处理每轮巡检，超时或取消时不得沿用旧观察。
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				runCtx, runCancel := context.WithTimeout(ctx, 45*time.Second)
				summary, err := monitor.InspectAllWithProbes(runCtx, s.Store, s.processCtrl(), s.probeFRP)
				s.processRecovery(runCtx, summary)
				if err == nil {
					s.notifyInspection()
				}
				runCancel()
			}
		}
	}()
}

// Mount implements module.Module. Route paths are unchanged from the pre-module layout.
func (s *Server) Mount(r chi.Router) {
	{
		// Overview & fleet actions
		r.Get("/overview", s.handleOverview)
		r.Post("/inspect-all", s.handleInspectAll)
		r.Post("/recover-stopped", s.handleRecoverStopped)

		// Hosts & SSH Key Vault
		r.Get("/hosts", s.handleListHosts)
		r.Post("/hosts", s.handleCreateHost)
		r.Put("/hosts/{id}", s.handleUpdateHost)
		r.Delete("/hosts/{id}", s.audited("删除主机", s.handleDeleteHost))
		r.Put("/hosts/{id}/local-key-path", s.handleSetHostLocalKeyPath)
		r.Get("/deploy/ssh-keys", s.handleListSSHKeys)
		r.Post("/deploy/ssh-keys", s.handleCreateSSHKey)
		r.Put("/deploy/ssh-keys/{id}", s.handleUpdateSSHKey)
		r.Delete("/deploy/ssh-keys/{id}", s.audited("删除密钥", s.handleDeleteSSHKey))
		r.Post("/hosts/{id}/probe", s.handleProbeHost)
		r.Post("/hosts/{id}/ack-reboot", s.handleAckReboot)
		r.Post("/hosts/{id}/reset-host-key", s.audited("重置信任指纹", s.handleResetHostKey))
		r.Get("/hosts/{id}/ws/ssh", s.handleWebSSH)
		r.Get("/hosts/{id}/ws/init", s.handleWSInitHost)
		r.Post("/hosts/{id}/headscale", s.handleInstallHeadscale)
		r.Post("/headscale/preview", s.handlePreviewHeadscale)
		r.Post("/hosts/{id}/dashbord-server", s.handleInstallDashbordServer)
		r.Post("/dashbord-server/preview", s.handlePreviewDashbordServer)
		r.Post("/hosts/{id}/proxy-node", s.handleInstallProxyNode)
		r.Post("/hosts/{id}/tailnet-join", s.handleTailnetJoin)
		r.Post("/proxy-node/preview", s.handlePreviewProxyNode)

		// Host Workbench: Components, Quick Actions Settings, Ops Snapshot & Actions, SFTP
		r.Get("/hosts/{id}/components", s.handleGetHostComponents)
		r.Post("/hosts/{id}/components/{name}/control", s.audited("控制组件", s.handleControlHostComponent))
		r.Get("/settings/host-actions", s.handleGetHostActionsSettings)
		r.Put("/settings/host-actions", s.handleSaveHostActionsSettings)
		r.Get("/hosts/{id}/ops/snapshot", s.handleHostOpsSnapshot)
		r.Post("/hosts/{id}/ops/service", s.audited("服务控制", s.handleHostOpsService))
		r.Get("/hosts/{id}/ops/logs", s.handleHostOpsLogs)
		r.Post("/hosts/{id}/ops/action", s.audited("系统操作", s.handleHostOpsAction))
		r.Post("/hosts/{id}/ssh/push-key", s.audited("推送 SSH 公钥", s.handleHostPushSSHKey))
		r.Get("/hosts/{id}/sftp/list", s.handleSFTPList)
		r.Get("/hosts/{id}/sftp/download", s.handleSFTPDownload)
		r.Get("/hosts/{id}/sftp/read", s.handleSFTPRead)
		r.Put("/hosts/{id}/sftp/write", s.audited("写入远端文件", s.handleSFTPWrite))
		r.Post("/hosts/{id}/sftp/upload", s.audited("上传远端文件", s.handleSFTPUpload))
		r.Post("/hosts/{id}/sftp/mkdir", s.handleSFTPMkdir)
		r.Post("/hosts/{id}/sftp/rename", s.handleSFTPRename)
		r.Post("/hosts/{id}/sftp/delete", s.audited("删除远端文件", s.handleSFTPDelete))

		// Projects & Local Artifact Hub
		r.Get("/projects/{id}/artifacts", s.handleListArtifacts)
		r.Post("/projects/{id}/artifacts/upload", s.handleUploadArtifact)
		r.Post("/projects/{id}/artifacts/import-local", s.handleImportLocalArtifact)
		r.Get("/projects/{id}/ws/build", s.handleWSBuildArtifact)
		r.Get("/projects/{id}/ws/deploy-batch", s.handleWSDeployBatch)
		r.Put("/artifacts/{id}", s.handleUpdateArtifact)
		r.Delete("/artifacts/{id}", s.handleDeleteArtifact)

		// Deployments (Service x Host, supports multiple instances per service/host)
		// 环境只管理实例分组，写入不会打开构建、终端或发布能力。
		r.Get("/deployment-environments/{id}", s.handleEnvironments)
		r.Post("/deployment-environments/{id}", s.handleEnvironments)
		r.Put("/deployments/{id}/environment", s.handleAssignEnvironment)
		r.Get("/deployments", s.handleListDeployments)
		r.Post("/deployments", s.handleCreateDeployment)
		r.Post("/deployments/batch", s.handleCreateDeploymentsBatch)
		r.Get("/deployments/{id}", s.handleGetDeployment)
		r.Put("/deployments/{id}", s.handleUpdateDeployment)
		r.Delete("/deployments/{id}", s.audited("删除部署实例", s.handleDeleteDeployment))
		r.Post("/deployments/{id}/check", s.handleCheckDeployment)
		r.Post("/deployments/{id}/inspect-health", s.handleInspectHealth)
		r.Post("/deployments/{id}/target-receipt", s.audited("核对目标机发布回执", s.handleTargetReceipt))
		r.Get("/deployments/{id}/recovery", s.handleRecovery)
		r.Post("/deployments/{id}/recovery", s.audited("设置实例有限恢复", s.handleRecovery))
		// 确认路径独立，避免新版页面把预览误发到旧服务的直接执行入口。
		r.Post("/deployments/{id}/control/preview", s.handleControlPreview)
		r.Post("/deployments/{id}/control/confirm", s.audited("控制部署实例", s.handleControlDeployment))
		r.Post("/deployments/{id}/control", s.audited("过期实例控制入口", rejectUnreviewedControl))
		r.Get("/deployments/{id}/releases", s.handleListReleases)
		r.Get("/deployments/{id}/remote-releases", s.handleListRemoteReleases)
		r.Get("/deployments/{id}/config-preview", s.handleConfigPreview)
		r.Get("/deployments/{id}/config-history", s.handleConfigurationHistory)
		r.Post("/deployments/{id}/config-history/copy", s.audited("复制本机配置到草稿", s.handleCopyConfiguration))
		r.Get("/deployments/{id}/shared-status", s.handleDeploymentSharedStatus)
		r.Get("/deployments/{id}/shared-diff", s.handleDeploymentSharedDiff)
		r.Put("/deployments/{id}/shared-file", s.audited("写入共享配置", s.handleWriteDeploymentSharedFile))
		r.Post("/deployments/{id}/shared-action", s.audited("修改共享路径", s.handleDeploymentSharedAction))
		r.Post("/deployments/{id}/caddy/preview", s.handleCaddyPreview)
		r.Post("/deployments/{id}/caddy/apply", s.audited("应用站点配置", s.handleCaddyApply))
		r.Get("/deployments/{id}/ws/deploy", s.handleWSDeploy)
		r.Get("/deployments/{id}/ws/logs", s.handleWSLogs)

		// Detached Background Deploy Tasks (Single & Multi-Instance Batch)
		r.Get("/deploy-tasks", s.handleListDeployTasks)
		r.Post("/deploy-tasks/review", s.handleReviewDeployTask)
		r.Post("/deploy-tasks", s.audited("提交部署任务", s.handleStartDeployTask))
		r.Post("/deploy-tasks/clear", s.handleClearFinishedDeployTasks)
		r.Get("/deploy-tasks/{id}", s.handleGetDeployTask)
		r.Post("/deploy-tasks/{id}/cancel", s.handleCancelDeployTask)
		r.Get("/deploy-tasks/{id}/ws", s.handleWSDeployTask)

		// Init Playbook Scripts & Background Init Tasks
		r.Get("/init-scripts", s.handleListInitScripts)
		r.Post("/init-scripts", s.handleCreateInitScript)
		r.Put("/init-scripts/{id}", s.handleUpdateInitScript)
		r.Patch("/init-scripts/{id}/quick", s.handlePatchInitScriptQuick)
		r.Delete("/init-scripts/{id}", s.handleDeleteInitScript)
		r.Get("/init-tasks", s.handleListInitTasks)
		r.Post("/init-tasks", s.handleStartInitTasks)
		r.Post("/init-tasks/clear", s.handleClearFinishedInitTasks)
		r.Get("/init-tasks/{id}", s.handleGetInitTask)
		r.Post("/init-tasks/{id}/cancel", s.handleCancelInitTask)
		r.Delete("/init-tasks/{id}", s.handleDeleteInitTask)
		r.Get("/init-tasks/{id}/ws", s.handleWSInitTask)

		// Cloudflare DNS Integration
		r.Get("/cloudflare/config", s.handleGetCloudflareConfig)
		r.Put("/cloudflare/config", s.handleSaveCloudflareConfig)
		r.Post("/cloudflare/test", s.handleTestCloudflare)
		r.Get("/cloudflare/zones", s.handleListCloudflareZones)
		r.Get("/cloudflare/zones/{zoneId}/records", s.handleListCloudflareRecords)
		r.Post("/cloudflare/records/upsert", s.handleUpsertCloudflareRecord)
		r.Delete("/cloudflare/zones/{zoneId}/records/{recordId}", s.handleDeleteCloudflareRecord)

		// Local Filesystem & macOS Picker
		r.Get("/fs/list", s.handleFSList)
		r.Post("/fs/pick-dir", s.handleFSPickDir)
		r.Get("/fs/ssh-keys", s.handleFSSSHKeys)
		r.Post("/fs/detect-project", s.handleDetectProject)
	}
}

var (
	writeJSON = httpx.WriteJSON
	writeErr  = httpx.WriteErr
)

// ---------- Overview ----------

// handleOverview 接收 w（响应）与 r（读取请求），返回主机、实例及本机巡检摘要，无函数返回值。
// 读取失败按原语义报告错误，运行证据不可用时单独返回空值，不把失败次数或已运行数量推断为零。
func (s *Server) handleOverview(w http.ResponseWriter, r *http.Request) {
	hosts, err := s.Store.ListHosts()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	deps, err := s.Store.ListDeployments("", "")
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	projectCount, err := s.Store.CountDeployProjects()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}

	now := time.Now().UTC()
	signals, signalErr := s.Store.RuntimeSignals(r.Context(), deps, now)
	if signalErr != nil {
		signals = nil
	}
	// 档案中的状态会跨进程保留。只按同一概览时刻的巡检证据统计，重启或证据过期后不能继续宣称运行中。
	// 概览独占路径摘要，不写入实例对象。多台实例共用同一份主机路径，避免逐实例重新读取跳板。
	type overviewDeployment struct {
		*deploymodel.Deployment
		RouteKey string `json:"route_key,omitempty"`
	}
	rows := make([]overviewDeployment, len(deps))
	routes := make(map[string]string, len(hosts))
	byHost := make(map[string]*deploymodel.Host, len(hosts))
	onlineHosts, rebootedHosts := 0, 0
	for i := range hosts {
		h := &hosts[i]
		byHost[h.ID] = h
		// 本机目标没有远端连接，不能因为本机用户名或网络接口变化引入额外的目标约束。
		if !model.IsLocalHostID(h.ID) {
			routes[h.ID] = h.InspectionKey()
		}
		if !h.JumpUnavailable && h.Status == "online" && h.LastCheckedAt != nil && delivery.RecentInspection(now, *h.LastCheckedAt) {
			onlineHosts++
		}
		if h.RebootedRecently {
			rebootedHosts++
		}
	}
	runningDeps, stoppedDeps, failedDeps := 0, 0, 0
	for i := range deps {
		d := &deps[i]
		rows[i].Deployment = d
		h := byHost[d.HostID]
		if !d.MatchesInspectionHost(h) {
			// 主机与实例分开读取，改绑时可能落在两个版本。保留本机回执计数，撤下无法确认归属的实时证据。
			if signal, ok := signals[d.ID]; ok {
				signals[d.ID] = delivery.RuntimeSignal{Failed: signal.Failed, Unverified: signal.Unverified}
			}
			continue
		}
		rows[i].RouteKey = routes[d.HostID]
		var offlineAt *time.Time
		if h != nil && h.Status == "offline" {
			offlineAt = h.LastCheckedAt
		}
		switch signals[d.ID].CurrentStatus(now, offlineAt) {
		case "running":
			runningDeps++
		case "stopped":
			stoppedDeps++
		case "failed":
			failedDeps++
		}
	}
	w.Header().Set("Cache-Control", "private, no-store")
	writeJSON(w, http.StatusOK, map[string]any{
		"signals": signals, "sampled_at": now,
		"recovery":       s.recovery.snapshot(deps, signals, now),
		"hosts":          hosts,
		"deployments":    rows,
		"projects_count": projectCount,
		"hosts_count":    len(hosts),
		"online_hosts":   onlineHosts,
		"rebooted_hosts": rebootedHosts,
		"running_deps":   runningDeps,
		// 旧客户端使用 stopped_deps 展示“停止或异常”。保留合计，同时提供可区分的进程状态数量。
		"stopped_deps":           stoppedDeps + failedDeps,
		"confirmed_stopped_deps": stoppedDeps,
		"failed_deps":            failedDeps,
		"unknown_deps":           len(deps) - runningDeps - stoppedDeps - failedDeps,
	})
}

// handleInspectAll 接收 w（响应）和 r（全量巡检请求），无函数返回值。读取失败时保留原错误，采样完成后再通知其他页面刷新。
func (s *Server) handleInspectAll(w http.ResponseWriter, r *http.Request) {
	summary, err := monitor.InspectAllWithProbes(r.Context(), s.Store, s.processCtrl(), s.probeFRP)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	s.notifyInspection()
	writeJSON(w, http.StatusOK, summary)
}

// handleRecoverStopped 对旧客户端批量恢复请求（*http.Request）通过 w（http.ResponseWriter）返回 409。
// 无返回值。旧协议只有主机筛选，无法证明实例期望运行、维护和故障状态，禁止据此发起控制。
func (s *Server) handleRecoverStopped(w http.ResponseWriter, _ *http.Request) {
	writeErr(w, http.StatusConflict, errors.New("批量恢复缺少运行意图和维护状态，已暂停。请先巡检，再逐个确认需要启动的实例"))
}

// ---------- Hosts ----------

func (s *Server) handleListHosts(w http.ResponseWriter, r *http.Request) {
	hosts, err := s.Store.ListHosts()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, hosts)
}

func (s *Server) handleCreateHost(w http.ResponseWriter, r *http.Request) {
	var in deploymodel.HostInput
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if in.Name == "" || in.Host == "" || in.Username == "" {
		writeErr(w, http.StatusBadRequest, errors.New("机器名称、主机地址和用户名不能为空"))
		return
	}
	h, err := s.Store.CreateHost(in)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusCreated, h)
}

func (s *Server) handleUpdateHost(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var in deploymodel.HostInput
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	h, err := s.Store.UpdateHost(id, in)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	s.invalidateHostSFTP(id)
	writeJSON(w, http.StatusOK, h)
}

// handleDeleteHost 接收 w（http.ResponseWriter）与 r（*http.Request，含机器标识）。
// 无返回值。运行中的初始化任务或已有绑定会阻止移除，仅在成功后失效文件会话。
func (s *Server) handleDeleteHost(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	// 任务列表是本机瞬时快照，仅用于提前提示，持久化关联由仓储在删除时原子复核。
	if s.InitTasks != nil {
		for _, task := range s.InitTasks.List(false) {
			if task.HostID == id && task.Status == "running" {
				writeErr(w, http.StatusConflict, errors.New("机器正在初始化，请等任务结束后再删除"))
				return
			}
		}
	}
	err := s.Store.DeleteHost(id)
	pending := errors.Is(err, deploystore.ErrRemovalPending)
	if err != nil && !pending {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	// 机器档案已经提交删除。即使登记失败也要立即失效旧连接，客户端应刷新并提示补登。
	s.invalidateHostSFTP(id)
	writeJSON(w, http.StatusOK, map[string]bool{"deleted": true, "sync_pending": pending})
}

func (s *Server) handleProbeHost(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	res, err := monitor.ProbeHost(r.Context(), s.Store, id, s.probeFRP)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleAckReboot(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if err := s.Store.AckHostReboot(id); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleResetHostKey(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	h, err := s.Store.ResetHostKeyFP(id)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, h)
}

// ---------- Projects & Artifacts ----------

// handleListArtifacts 接收 w（响应）、r（按项目查询请求），无返回值。引擎存在时附加传输保护原因，读取失败时不返回部分列表。
func (s *Server) handleListArtifacts(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var arts []deploymodel.Artifact
	var err error
	if s.Deployer != nil {
		arts, err = s.Deployer.ArtifactList(id)
	} else {
		arts, err = s.Store.ListArtifacts(id)
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, arts)
}

func (s *Server) handleUploadArtifact(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	proj, err := s.Store.GetProject(id)
	if err != nil {
		writeErr(w, http.StatusNotFound, err)
		return
	}
	// Stream the multipart body to a temp file instead of buffering up to 512MB in memory, and cap the
	// total request size. Parts may arrive in any order, so the file is spooled until all fields are read.
	r.Body = http.MaxBytesReader(w, r.Body, maxArtifactUploadBytes)
	mr, err := r.MultipartReader()
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	var arch, notes, filename string
	var spool *os.File
	defer func() {
		if spool != nil {
			_ = spool.Close()
			_ = os.Remove(spool.Name())
		}
	}()
	uploadErr := func(err error) {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			writeErr(w, http.StatusRequestEntityTooLarge, fmt.Errorf("上传文件超过 %d MB 上限", maxArtifactUploadBytes>>20))
			return
		}
		writeErr(w, http.StatusBadRequest, err)
	}
	for {
		part, err := mr.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			uploadErr(err)
			return
		}
		switch part.FormName() {
		case "arch", "notes":
			val, err := io.ReadAll(io.LimitReader(part, 64<<10))
			if err != nil {
				uploadErr(err)
				return
			}
			if part.FormName() == "arch" {
				arch = string(val)
			} else {
				notes = string(val)
			}
		case "file":
			if part.FileName() == "" || spool != nil {
				continue
			}
			filename = part.FileName()
			if spool, err = os.CreateTemp("", "dashbord-upload-spool-*"); err != nil {
				writeErr(w, http.StatusInternalServerError, err)
				return
			}
			if _, err := io.Copy(spool, part); err != nil {
				uploadErr(err)
				return
			}
		}
	}
	if spool == nil {
		writeErr(w, http.StatusBadRequest, errors.New("请选择要上传的产物文件"))
		return
	}
	if _, err := spool.Seek(0, io.SeekStart); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	art, err := s.Deployer.SaveUploadedArtifact(proj, filename, spool, arch, notes)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusCreated, art)
}

// maxArtifactUploadBytes caps a single artifact upload request.
const maxArtifactUploadBytes = 2 << 30 // 2 GiB

func (s *Server) handleImportLocalArtifact(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	proj, err := s.Store.GetProject(id)
	if err != nil {
		writeErr(w, http.StatusNotFound, err)
		return
	}
	var body struct {
		Path  string `json:"path"`
		Arch  string `json:"arch"`
		Notes string `json:"notes"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if body.Path == "" {
		writeErr(w, http.StatusBadRequest, errors.New("请选择本机文件或目录路径"))
		return
	}
	art, err := s.Deployer.BuildAndArchiveWithOptions(r.Context(), proj, deployer.BuildOptions{
		TargetArch:   body.Arch,
		Notes:        body.Notes,
		SkipBuild:    true,
		OverridePath: body.Path,
	}, nil)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusCreated, art)
}

func (s *Server) handleUpdateArtifact(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var body struct {
		Pinned bool   `json:"pinned"`
		Notes  string `json:"notes"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	art, err := s.Store.UpdateArtifactMeta(id, body.Pinned, body.Notes)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, art)
}

// handleDeleteArtifact 接收 w（响应）、r（本机归档删除请求），无返回值。归档占用或引擎缺席时拒绝删除。
func (s *Server) handleDeleteArtifact(w http.ResponseWriter, r *http.Request) {
	if s.Deployer == nil {
		writeErr(w, http.StatusServiceUnavailable, errors.New("本机归档服务不可用"))
		return
	}
	if err := s.Deployer.RemoveArtifact(chi.URLParam(r, "id")); err != nil {
		writeErr(w, http.StatusConflict, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"deleted": true})
}

// ---------- Deployments ----------

func (s *Server) handleListDeployments(w http.ResponseWriter, r *http.Request) {
	projectID := r.URL.Query().Get("project_id")
	hostID := r.URL.Query().Get("host_id")
	deps, err := s.Store.ListDeployments(projectID, hostID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, deps)
}

// beginInstanceChange 接收 w（HTTP 响应），返回无参幂等释放函数。恢复中写入 409 并返回 nil。
// 多步操作的登记须覆盖第一次目标读取和最后一次撤回或登记，不能只保护其中一条数据库语句。
func (s *Server) beginInstanceChange(w http.ResponseWriter) func() {
	done, err := s.Store.BeginDeploymentOperation()
	if err != nil {
		writeErr(w, http.StatusConflict, err)
		return nil
	}
	return done
}

// handleCreateDeployment 接收 w（HTTP 响应）与 r（实例创建请求），无返回值。授权或目标核对失败时不创建。
func (s *Server) handleCreateDeployment(w http.ResponseWriter, r *http.Request) {
	var in deploymodel.Deployment
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if in.ProjectID == "" || in.HostID == "" {
		writeErr(w, http.StatusBadRequest, errors.New("必须选择服务与目标机器"))
		return
	}
	if !s.checkLocalHostAllowed(w, in.HostID) {
		return
	}
	finishOperation := s.beginInstanceChange(w)
	if finishOperation == nil {
		return
	}
	defer finishOperation()
	if !model.IsLocalHostID(in.HostID) {
		proj, pErr := s.Store.GetProject(in.ProjectID)
		if pErr != nil {
			writeErr(w, http.StatusBadRequest, fmt.Errorf("project lookup: %w", pErr))
			return
		}
		if existingList, lErr := s.Store.ListDeployments(in.ProjectID, in.HostID); lErr == nil && len(existingList) > 0 {
			instName := strings.TrimSpace(in.InstanceName)
			instSlug := deploymodel.SanitizeIdentifier(instName)
			effDir := strings.TrimSpace(in.RemoteDir)
			if effDir == "" {
				if instSlug != "" {
					effDir = strings.TrimRight(proj.DefaultRemoteDir, "/") + "-" + instSlug
				} else {
					effDir = proj.DefaultRemoteDir
				}
			}
			effSvc := strings.TrimSpace(in.ServiceName)
			if effSvc == "" {
				if instSlug != "" {
					effSvc = "dashbord-" + proj.Slug + "-" + instSlug
				} else {
					effSvc = "dashbord-" + proj.Slug
				}
			}
			for _, ex := range existingList {
				label := strings.TrimSpace(ex.InstanceName)
				if label == "" {
					label = ex.ServiceName
				}
				if effDir != "" && strings.TrimSpace(ex.RemoteDir) == effDir {
					writeErr(w, http.StatusConflict, fmt.Errorf("该机器上已存在同目录的部署实例「%s」(%s)，请直接使用现有实例或更换目录/实例名", label, ex.RemoteDir))
					return
				}
				if effSvc != "" && strings.TrimSpace(ex.ServiceName) == effSvc {
					writeErr(w, http.StatusConflict, fmt.Errorf("该机器上已存在同服务名的部署实例「%s」(%s)，请直接使用现有实例或指定不同的实例名", label, ex.ServiceName))
					return
				}
			}
		}
	}
	d, err := s.Store.CreateDeployment(in)
	if errors.Is(err, deploystore.ErrDeploymentReceipt) {
		writeErr(w, http.StatusConflict, err)
		return
	}
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusCreated, d)
}

// handleCreateDeploymentsBatch 接收 w（http.ResponseWriter）和 r（*http.Request，批量目标与模板），无返回值。
// 创建失败时仅撤回本次仍未变化的新实例，无法确认撤回时返回冲突，防止误删并发发布记录。
func (s *Server) handleCreateDeploymentsBatch(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ProjectID       string                   `json:"project_id"`
		HostIDs         []string                 `json:"host_ids"`
		ReplicasPerHost int                      `json:"replicas_per_host"`
		InstancePrefix  string                   `json:"instance_prefix"`
		Template        deploymodel.Deployment   `json:"template"`
		Instances       []deploymodel.Deployment `json:"instances"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}

	for _, item := range req.Instances {
		if !s.checkLocalHostAllowed(w, item.HostID) {
			return
		}
	}
	for _, hostID := range req.HostIDs {
		if !s.checkLocalHostAllowed(w, hostID) {
			return
		}
	}

	finishOperation := s.beginInstanceChange(w)
	if finishOperation == nil {
		return
	}
	defer finishOperation()
	created := make([]deploymodel.Deployment, 0)
	// failBatch 接收 cause（error，创建失败原因），无返回值。逐条撤回并向请求方报告未完成的撤回数量。
	failBatch := func(cause error) {
		// 本机撤回和同步登记有不同的提交时点。已删除的实例只需启动补登，不能引导用户再次清理。
		uncertain, pending := 0, 0
		for _, d := range created {
			err := s.Store.DeleteDeploymentIfUnchanged(d, true)
			if errors.Is(err, deploystore.ErrRemovalPending) {
				pending++
			} else if err != nil {
				uncertain++
			}
		}
		if uncertain > 0 || pending > 0 {
			message := "批量创建中断"
			if uncertain > 0 {
				message += fmt.Sprintf("，有 %d 个实例未能确认撤回，请刷新核对后再重试", uncertain)
			}
			if pending > 0 {
				message += fmt.Sprintf("，有 %d 个实例已在本机撤回，请检查存储后重启补登同步记录", pending)
			}
			writeErr(w, http.StatusConflict, errors.New(message))
			return
		}
		writeErr(w, http.StatusBadRequest, cause)
	}
	if len(req.Instances) > 0 {
		for _, item := range req.Instances {
			if item.ProjectID == "" {
				item.ProjectID = req.ProjectID
			}
			if item.ProjectID == "" || item.HostID == "" {
				failBatch(errors.New("每个实例都必须指定服务和目标机器"))
				return
			}
			d, err := s.Store.CreateDeployment(item)
			// 业务提交后回读失败仍保留原版本用于条件撤回，不能把新的绑定加入撤回范围。
			if d != nil {
				created = append(created, *d)
			}
			if err != nil {
				failBatch(err)
				return
			}
		}
		writeJSON(w, http.StatusCreated, created)
		return
	}

	if req.ProjectID == "" || len(req.HostIDs) == 0 {
		writeErr(w, http.StatusBadRequest, errors.New("必须选择服务与至少一台目标机器"))
		return
	}
	replicas := req.ReplicasPerHost
	if replicas <= 0 {
		replicas = 1
	}
	if replicas > 20 {
		writeErr(w, http.StatusBadRequest, errors.New("单机批量创建实例数不能超过 20"))
		return
	}

	prefix := req.InstancePrefix
	if prefix == "" && replicas > 1 {
		prefix = "node"
	}

	existing, err := s.Store.ListDeployments(req.ProjectID, "")
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	countByHost := make(map[string]int)
	for _, d := range existing {
		countByHost[d.HostID]++
	}

	for _, hostID := range req.HostIDs {
		for i := 0; i < replicas; i++ {
			item := req.Template
			item.ProjectID = req.ProjectID
			item.HostID = hostID
			seq := countByHost[hostID] + i + 1
			if prefix != "" {
				if replicas == 1 && countByHost[hostID] == 0 {
					item.InstanceName = prefix
				} else {
					item.InstanceName = fmt.Sprintf("%s-%d", prefix, seq)
				}
			} else if countByHost[hostID] > 0 || replicas > 1 {
				item.InstanceName = fmt.Sprintf("node-%d", seq)
			}
			// Clear per-instance derived fields when multiple replicas or existing instances exist so Store generates unique paths/names
			if item.InstanceName != "" {
				item.RemoteDir = ""
				item.ServiceName = ""
				item.DockerConfig.ContainerName = ""
			}
			d, err := s.Store.CreateDeployment(item)
			// 业务提交后回读失败仍保留原版本用于条件撤回，不能把新的绑定加入撤回范围。
			if d != nil {
				created = append(created, *d)
			}
			if err != nil {
				failBatch(err)
				return
			}
		}
		countByHost[hostID] += replicas
	}

	writeJSON(w, http.StatusCreated, created)
}

func (s *Server) handleGetDeployment(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	d, err := s.Store.GetDeployment(id)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, d)
}

// handleUpdateDeployment 接收 w（http.ResponseWriter）与 r（*http.Request，配置及可选版本）。
// 无返回值。若客户端未传版本，仍用授权时的版本作条件写入。冲突返回 409，已提交的同步待办由响应实体携带。
func (s *Server) handleUpdateDeployment(w http.ResponseWriter, r *http.Request) {
	finishOperation := s.beginInstanceChange(w)
	if finishOperation == nil {
		return
	}
	defer finishOperation()
	id := chi.URLParam(r, "id")
	existing, err := s.Store.GetDeployment(id)
	if err != nil {
		writeErr(w, http.StatusNotFound, err)
		return
	}
	if !s.checkLocalHostAllowed(w, existing.HostID) {
		return
	}
	var in deploymodel.Deployment
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if in.UpdatedAt.IsZero() {
		in.UpdatedAt = existing.UpdatedAt
	}
	d, err := s.Store.UpdateDeployment(id, in)
	if errors.Is(err, deploystore.ErrDeploymentChanged) || errors.Is(err, deploystore.ErrDeploymentReceipt) {
		writeErr(w, http.StatusConflict, err)
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, d)
}

// handleDeleteDeployment 接收 w（http.ResponseWriter）与 r（*http.Request，含实例及清理选项）。
// 无返回值。目标缺失或链路不完整时返回冲突，强制选项仅允许忽略已核对目标上的清理错误。
func (s *Server) handleDeleteDeployment(w http.ResponseWriter, r *http.Request) {
	finishOperation := s.beginInstanceChange(w)
	if finishOperation == nil {
		return
	}
	defer finishOperation()
	id := chi.URLParam(r, "id")
	dep, err := s.Store.GetDeployment(id)
	if err != nil {
		writeErr(w, http.StatusNotFound, err)
		return
	}

	// 发布历史依赖实例。机器失联时必须保留核实入口，不能把远端不可达当成已完成资源清理。
	if dep.HostMissing {
		writeErr(w, http.StatusConflict, errors.New("原机器记录缺失，请恢复后再处理部署实例"))
		return
	}
	if _, err := s.Store.GetHost(dep.HostID); err != nil {
		writeErr(w, http.StatusConflict, err)
		return
	}

	q := r.URL.Query()
	// 新客户端携带确认页看到的绑定与版本。若另一端已改绑，在任何远端动作之前拒绝旧确认。
	// 旧客户端没有这些字段时，仍保留清理完成后对本次读取快照的条件删除。
	if q.Has("expected_updated_at") || q.Has("expected_host_id") || q.Has("expected_project_id") {
		at, parseErr := time.Parse(time.RFC3339Nano, q.Get("expected_updated_at"))
		if parseErr != nil || !at.Equal(dep.UpdatedAt) || q.Get("expected_host_id") != dep.HostID || q.Get("expected_project_id") != dep.ProjectID {
			writeErr(w, http.StatusConflict, errors.New("部署绑定或版本已变化，请刷新后重新确认，未执行远端清理"))
			return
		}
	}
	opts := deployer.CleanupOptions{
		CleanupService: q.Get("cleanup_service") == "1" || q.Get("cleanup_service") == "true",
		CleanupCaddy:   q.Get("cleanup_caddy") == "1" || q.Get("cleanup_caddy") == "true",
		CleanupFiles:   q.Get("cleanup_files") == "1" || q.Get("cleanup_files") == "true",
	}
	force := q.Get("force") == "1" || q.Get("force") == "true"

	var logs []string
	var cleanupWarn string
	if opts.CleanupService || opts.CleanupCaddy || opts.CleanupFiles {
		if !s.checkLocalHostAllowed(w, dep.HostID) {
			return
		}
		cLogs, cErr := s.Deployer.CleanupRemoteResources(r.Context(), dep, opts)
		logs = cLogs
		if cErr != nil {
			if !force {
				writeErr(w, http.StatusBadRequest, cErr)
				return
			}
			cleanupWarn = cErr.Error()
		}
	}

	err = s.Store.DeleteDeploymentIfUnchanged(*dep, false)
	pending := errors.Is(err, deploystore.ErrRemovalPending)
	if err != nil && !pending {
		// 即使远端清理已经完成，也不能据此删除期间被重新绑定或修改的本机资料。
		if opts.CleanupService || opts.CleanupCaddy || opts.CleanupFiles {
			err = fmt.Errorf("远端清理已尝试，请先核实实际资源状态。%w", err)
		}
		writeErr(w, http.StatusConflict, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"deleted":      true,
		"logs":         logs,
		"cleanup_warn": cleanupWarn,
		"sync_pending": pending,
	})
}

// handleCheckDeployment 接收 w（响应）和 r（实例检查请求），无函数返回值。缺少本机授权或实例失效时不执行检查。
func (s *Server) handleCheckDeployment(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	dep, err := s.Store.GetDeployment(id)
	if err != nil {
		writeErr(w, http.StatusNotFound, err)
		return
	}
	if !s.checkLocalHostAllowed(w, dep.HostID) {
		return
	}
	d, err := monitor.CheckDeploymentStatusWithController(r.Context(), s.Store, s.processCtrl(), id)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	s.notifyInspection()
	writeJSON(w, http.StatusOK, d)
}

func (s *Server) handleListReleases(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	rels, err := s.Store.ListReleases(id, 30)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, rels)
}

// handleListRemoteReleases 接收 w（响应写入器）和 r（请求），无返回值。清单仅限本次授权的实例版本，权限或读取异常不返回空清单。
func (s *Server) handleListRemoteReleases(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	id := chi.URLParam(r, "id")
	dep, err := s.Store.GetDeployment(id)
	if err != nil {
		writeErr(w, http.StatusNotFound, err)
		return
	}
	if !s.checkLocalHostAllowed(w, dep.HostID) {
		return
	}
	// 用户打开弹窗后可能发生改绑。先按页面版本拒绝，避免仅为读取历史而连接新目标。
	// 旧客户端没有携带页面版本，仍然绑定本次授权查询并在远端读取后再次核实。
	if query := r.URL.Query(); query.Has("expected_version") {
		expected, parseErr := time.Parse(time.RFC3339Nano, query.Get("expected_version"))
		if parseErr != nil || !dep.UpdatedAt.Equal(expected) {
			writeErr(w, http.StatusConflict, delivery.ErrTargetChanged)
			return
		}
	}
	versions, err := s.Deployer.ListRemoteReleasesChecked(r.Context(), id, dep.UpdatedAt)
	if errors.Is(err, delivery.ErrTargetChanged) {
		writeErr(w, http.StatusConflict, err)
		return
	}
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deployment_id": id, "updated_at": dep.UpdatedAt, "versions": versions})
}

func (s *Server) handleCaddyPreview(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	dep, err := s.Store.GetDeployment(id)
	if err != nil {
		writeErr(w, http.StatusNotFound, err)
		return
	}
	var body struct {
		CaddyConfig deploymodel.CaddyConfig `json:"caddy_config"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err == nil {
		dep.CaddyConfig = body.CaddyConfig
	}
	writeJSON(w, http.StatusOK, map[string]string{
		"snippet": caddy.RenderSnippet(dep),
	})
}

// handleCaddyApply 接收 w（http.ResponseWriter）与 r（*http.Request，站点配置及预期版本）。
// 无返回值。过期请求在连接前拒绝，远端执行后的本机保存仍核对相同版本，失败时提示先核实目标。
func (s *Server) handleCaddyApply(w http.ResponseWriter, r *http.Request) {
	finishOperation := s.beginInstanceChange(w)
	if finishOperation == nil {
		return
	}
	defer finishOperation()
	id := chi.URLParam(r, "id")
	dep, err := s.Store.GetDeployment(id)
	if err != nil {
		writeErr(w, http.StatusNotFound, err)
		return
	}
	if !s.checkLocalHostAllowed(w, dep.HostID) {
		return
	}
	var body struct {
		ExpectedUpdatedAt time.Time               `json:"expected_updated_at"`
		CaddyEnabled      *bool                   `json:"caddy_enabled"`
		CaddyConfig       deploymodel.CaddyConfig `json:"caddy_config"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if !body.ExpectedUpdatedAt.IsZero() && !body.ExpectedUpdatedAt.Equal(dep.UpdatedAt) {
		writeErr(w, http.StatusConflict, deploystore.ErrDeploymentChanged)
		return
	}
	dep.CaddyEnabled = true
	if body.CaddyEnabled != nil {
		dep.CaddyEnabled = *body.CaddyEnabled
	}
	dep.CaddyConfig = body.CaddyConfig
	// 只生成一次口令摘要，确保远端配置和最终保存的内容一致。
	if err := deploystore.HashBasicAuthPass(&dep.CaddyConfig); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}

	host, err := s.Store.GetHost(dep.HostID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	client, err := sshkit.ConnectTarget(r.Context(), host.Connection(), 12*time.Second)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	defer client.Close()

	// Change the target host first and persist only on success, so the stored config never claims
	// a Caddy state that was not actually applied.
	var logs []string
	if !dep.CaddyEnabled {
		if err := caddy.Remove(client, dep.CaddyKey()); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		logs = append(logs, "已移除 Caddy 站点配置并重载")
	} else {
		if err := caddy.Apply(client, dep, func(msg string) { logs = append(logs, msg) }); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
	}
	dep, err = s.Store.UpdateDeployment(id, *dep)
	if errors.Is(err, deploystore.ErrDeploymentReceipt) {
		writeErr(w, http.StatusConflict, fmt.Errorf("远端已应用 Caddy 配置，%w", err))
		return
	}
	if errors.Is(err, deploystore.ErrDeploymentChanged) {
		writeErr(w, http.StatusConflict, errors.New("远端已应用 Caddy 配置，本机实例已变化，未覆盖新配置，请先核实远端状态"))
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, fmt.Errorf("Caddy 已生效，但保存配置失败: %w", err))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"deployment": dep,
		"logs":       logs,
		"snippet":    caddy.RenderSnippet(dep),
	})
}

// ---------- Init Scripts ----------

func (s *Server) handleListInitScripts(w http.ResponseWriter, r *http.Request) {
	list, err := s.Store.ListInitScripts()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) handleCreateInitScript(w http.ResponseWriter, r *http.Request) {
	var in deploymodel.InitScript
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	in.ID = ""
	sc, err := s.Store.SaveInitScript(in)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusCreated, sc)
}

func (s *Server) handleUpdateInitScript(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var in deploymodel.InitScript
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	in.ID = id
	sc, err := s.Store.SaveInitScript(in)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, sc)
}

func (s *Server) handleDeleteInitScript(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if err := s.Store.DeleteInitScript(id); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"deleted": true})
}
