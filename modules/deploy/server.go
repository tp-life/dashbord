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
	"github.com/tp-life/workbench/events"
	"github.com/tp-life/workbench/httpx"
	"github.com/tp-life/workbench/module"

	"dashbord/modules/deploy/deployer"
	"dashbord/modules/deploy/monitor"
	"dashbord/modules/deploy/records"
	deploystore "dashbord/modules/deploy/store"
	"dashbord/modules/deploy/tasks"
	"dashbord/modules/hostkit/caddy"
	"dashbord/modules/hostkit/model"
	"dashbord/modules/hostkit/sshkit"
)

type Server struct {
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

	inspectMu      sync.Mutex
	inspectEnabled bool
	inspectCancel  context.CancelFunc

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

func (s *Server) processCtrl() monitor.LocalProcessController {
	if s.Deployer != nil && s.Deployer.ProcessCtrl != nil {
		return s.Deployer.ProcessCtrl
	}
	return monitor.GetLocalProcessController()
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

// Start enables the periodic auto-inspection loop (if configured in panel settings).
// Implements module.Lifecycle so disabling "projects" pauses inspections while keeping host APIs.
func (s *Server) Start() {
	s.inspectMu.Lock()
	s.inspectEnabled = true
	s.inspectMu.Unlock()
	if s.AutoInspectMinutes != nil {
		if min := s.AutoInspectMinutes(); min > 0 {
			s.reloadAutoInspect(min)
		}
	}
}

// Stop pauses the periodic auto-inspection loop without shutting down host data endpoints.
func (s *Server) Stop() {
	s.inspectMu.Lock()
	s.inspectEnabled = false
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

func NewServer(st records.Records, dep *deployer.Engine) *Server {
	return &Server{
		Store:       st,
		Deployer:    dep,
		InitTasks:   tasks.NewInitManager(st),
		DeployTasks: tasks.NewDeployManager(st, dep),
		sftpPool:    sshkit.NewSFTPPool(0),
	}
}

func (s *Server) reloadAutoInspect(minutes int) {
	s.inspectMu.Lock()
	defer s.inspectMu.Unlock()
	if s.inspectCancel != nil {
		s.inspectCancel()
		s.inspectCancel = nil
	}
	if !s.inspectEnabled || minutes <= 0 {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.inspectCancel = cancel
	interval := time.Duration(minutes) * time.Minute
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				runCtx, runCancel := context.WithTimeout(ctx, 45*time.Second)
				_, _ = monitor.InspectAll(runCtx, s.Store)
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
		r.Post("/hosts/{id}/frps", s.handleInstallFrps)
		r.Post("/hosts/{id}/frpc", s.handleInstallFrpc)
		r.Post("/frps/preview", s.handlePreviewFrps)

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
		r.Get("/projects", s.handleListProjects)
		r.Post("/projects", s.handleCreateProject)
		r.Put("/projects/{id}", s.handleUpdateProject)
		r.Delete("/projects/{id}", s.handleDeleteProject)
		r.Get("/projects/{id}/artifacts", s.handleListArtifacts)
		r.Post("/projects/{id}/artifacts/upload", s.handleUploadArtifact)
		r.Post("/projects/{id}/artifacts/import-local", s.handleImportLocalArtifact)
		r.Get("/projects/{id}/ws/build", s.handleWSBuildArtifact)
		r.Get("/projects/{id}/ws/deploy-batch", s.handleWSDeployBatch)
		r.Put("/artifacts/{id}", s.handleUpdateArtifact)
		r.Delete("/artifacts/{id}", s.handleDeleteArtifact)

		// Deployments (Service x Host, supports multiple instances per service/host)
		r.Get("/deployments", s.handleListDeployments)
		r.Post("/deployments", s.handleCreateDeployment)
		r.Post("/deployments/batch", s.handleCreateDeploymentsBatch)
		r.Get("/deployments/{id}", s.handleGetDeployment)
		r.Put("/deployments/{id}", s.handleUpdateDeployment)
		r.Delete("/deployments/{id}", s.audited("删除部署实例", s.handleDeleteDeployment))
		r.Post("/deployments/{id}/check", s.handleCheckDeployment)
		r.Post("/deployments/{id}/control", s.audited("控制部署实例", s.handleControlDeployment))
		r.Get("/deployments/{id}/releases", s.handleListReleases)
		r.Get("/deployments/{id}/remote-releases", s.handleListRemoteReleases)
		r.Get("/deployments/{id}/config-preview", s.handleConfigPreview)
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
	projects, err := s.Store.ListDeployProjects()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}

	onlineHosts := 0
	rebootedHosts := 0
	for _, h := range hosts {
		if h.Status == "online" {
			onlineHosts++
		}
		if h.RebootedRecently {
			rebootedHosts++
		}
	}
	runningDeps := 0
	stoppedDeps := 0
	for _, d := range deps {
		if d.RuntimeStatus == "running" {
			runningDeps++
		} else if d.RuntimeStatus == "stopped" || d.RuntimeStatus == "failed" {
			stoppedDeps++
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"hosts":          hosts,
		"deployments":    deps,
		"projects_count": len(projects),
		"hosts_count":    len(hosts),
		"online_hosts":   onlineHosts,
		"rebooted_hosts": rebootedHosts,
		"running_deps":   runningDeps,
		"stopped_deps":   stoppedDeps,
	})
}

func (s *Server) handleInspectAll(w http.ResponseWriter, r *http.Request) {
	summary, err := monitor.InspectAll(r.Context(), s.Store)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, summary)
}

func (s *Server) handleRecoverStopped(w http.ResponseWriter, r *http.Request) {
	var body struct {
		HostID string `json:"host_id"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	if !s.checkLocalHostAllowed(w, body.HostID) {
		return
	}
	items, err := monitor.RecoverStoppedServices(r.Context(), s.Store, body.HostID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"results": items})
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
	var in model.HostInput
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
	var in model.HostInput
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

func (s *Server) handleDeleteHost(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if err := s.Store.DeleteHost(id); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	s.invalidateHostSFTP(id)
	writeJSON(w, http.StatusOK, map[string]bool{"deleted": true})
}

func (s *Server) handleProbeHost(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	res, err := monitor.ProbeHost(r.Context(), s.Store, id)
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

func (s *Server) handleListProjects(w http.ResponseWriter, r *http.Request) {
	projects, err := s.Store.ListDeployProjects()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, projects)
}

func (s *Server) handleCreateProject(w http.ResponseWriter, r *http.Request) {
	var in model.Project
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if in.Name == "" {
		writeErr(w, http.StatusBadRequest, errors.New("服务名称不能为空"))
		return
	}
	p, err := s.Store.CreateProject(in)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusCreated, p)
}

func (s *Server) handleUpdateProject(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var in model.Project
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	p, err := s.Store.UpdateProject(id, in)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, p)
}

func (s *Server) handleDeleteProject(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if err := s.Store.DeleteProject(id); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"deleted": true})
}

func (s *Server) handleListArtifacts(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	arts, err := s.Store.ListArtifacts(id)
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

func (s *Server) handleDeleteArtifact(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	art, err := s.Store.DeleteArtifact(id)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	if art.FilePath != "" {
		_ = os.Remove(art.FilePath)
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

func (s *Server) handleCreateDeployment(w http.ResponseWriter, r *http.Request) {
	var in model.Deployment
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
	if !model.IsLocalHostID(in.HostID) {
		proj, pErr := s.Store.GetProject(in.ProjectID)
		if pErr != nil {
			writeErr(w, http.StatusBadRequest, fmt.Errorf("project lookup: %w", pErr))
			return
		}
		if existingList, lErr := s.Store.ListDeployments(in.ProjectID, in.HostID); lErr == nil && len(existingList) > 0 {
			instName := strings.TrimSpace(in.InstanceName)
			instSlug := model.SanitizeIdentifier(instName)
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
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusCreated, d)
}

func (s *Server) handleCreateDeploymentsBatch(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ProjectID       string             `json:"project_id"`
		HostIDs         []string           `json:"host_ids"`
		ReplicasPerHost int                `json:"replicas_per_host"`
		InstancePrefix  string             `json:"instance_prefix"`
		Template        model.Deployment   `json:"template"`
		Instances       []model.Deployment `json:"instances"`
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

	created := make([]model.Deployment, 0)
	// All-or-nothing: if any instance fails validation or creation, remove the ones already created.
	rollbackCreated := func() {
		for _, d := range created {
			_ = s.Store.DeleteDeployment(d.ID)
		}
	}
	if len(req.Instances) > 0 {
		for _, item := range req.Instances {
			if item.ProjectID == "" {
				item.ProjectID = req.ProjectID
			}
			if item.ProjectID == "" || item.HostID == "" {
				rollbackCreated()
				writeErr(w, http.StatusBadRequest, errors.New("每个实例都必须指定服务和目标机器"))
				return
			}
			d, err := s.Store.CreateDeployment(item)
			if err != nil {
				rollbackCreated()
				writeErr(w, http.StatusBadRequest, err)
				return
			}
			created = append(created, *d)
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

	existing, _ := s.Store.ListDeployments(req.ProjectID, "")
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
			if err != nil {
				rollbackCreated()
				writeErr(w, http.StatusBadRequest, err)
				return
			}
			created = append(created, *d)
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

func (s *Server) handleUpdateDeployment(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	existing, err := s.Store.GetDeployment(id)
	if err != nil {
		writeErr(w, http.StatusNotFound, err)
		return
	}
	if !s.checkLocalHostAllowed(w, existing.HostID) {
		return
	}
	var in model.Deployment
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	d, err := s.Store.UpdateDeployment(id, in)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, d)
}

func (s *Server) handleDeleteDeployment(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	dep, err := s.Store.GetDeployment(id)
	if err != nil {
		writeErr(w, http.StatusNotFound, err)
		return
	}

	q := r.URL.Query()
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

	if err := s.Store.DeleteDeployment(id); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"deleted":      true,
		"logs":         logs,
		"cleanup_warn": cleanupWarn,
	})
}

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
	writeJSON(w, http.StatusOK, d)
}

func (s *Server) handleControlDeployment(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	existing, err := s.Store.GetDeployment(id)
	if err != nil {
		writeErr(w, http.StatusNotFound, err)
		return
	}
	if !s.checkLocalHostAllowed(w, existing.HostID) {
		return
	}
	var body struct {
		Action string `json:"action"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	dep, out, err := monitor.ControlDeploymentWithController(r.Context(), s.Store, s.processCtrl(), id, body.Action)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"deployment": dep,
		"output":     out,
	})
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

func (s *Server) handleListRemoteReleases(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	dep, err := s.Store.GetDeployment(id)
	if err != nil {
		writeErr(w, http.StatusNotFound, err)
		return
	}
	if !s.checkLocalHostAllowed(w, dep.HostID) {
		return
	}
	versions, err := s.Deployer.ListRemoteReleases(r.Context(), id)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"versions": versions})
}

func (s *Server) handleCaddyPreview(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	dep, err := s.Store.GetDeployment(id)
	if err != nil {
		writeErr(w, http.StatusNotFound, err)
		return
	}
	var body struct {
		CaddyConfig model.CaddyConfig `json:"caddy_config"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err == nil {
		dep.CaddyConfig = body.CaddyConfig
	}
	writeJSON(w, http.StatusOK, map[string]string{
		"snippet": caddy.RenderSnippet(dep),
	})
}

func (s *Server) handleCaddyApply(w http.ResponseWriter, r *http.Request) {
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
		CaddyEnabled *bool             `json:"caddy_enabled"`
		CaddyConfig  model.CaddyConfig `json:"caddy_config"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	dep.CaddyEnabled = true
	if body.CaddyEnabled != nil {
		dep.CaddyEnabled = *body.CaddyEnabled
	}
	dep.CaddyConfig = body.CaddyConfig
	// Hash once up front so the snippet applied on target is byte-identical to what gets saved.
	if err := deploystore.HashBasicAuthPass(&dep.CaddyConfig); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}

	host, err := s.Store.GetHost(dep.HostID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	client, err := sshkit.ConnectTarget(r.Context(), host, 12*time.Second)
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
	var in model.InitScript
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
	var in model.InitScript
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
