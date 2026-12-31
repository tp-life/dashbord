// 部署任务管理器负责直接启动并跟踪单项和批量发布，关闭弹窗或断开观察连接不会中止任务。
package tasks

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/tp-life/workbench/events"

	"dashbord/modules/deploy/deployer"
	"dashbord/modules/deploy/domain/delivery"
	deploymodel "dashbord/modules/deploy/model"
	"dashbord/modules/deploy/records"
	"dashbord/modules/hostkit/model"
)

const (
	maxDeployLogsPerTask   = 4000
	maxRetainedDeployTasks = 40
)

type DeployLogEntry struct {
	Timestamp    string `json:"timestamp"`
	DeploymentID string `json:"deployment_id,omitempty"`
	Instance     string `json:"instance,omitempty"`
	Stage        string `json:"stage"`
	Message      string `json:"message"`
}

type DeployInstanceState struct {
	Status  string `json:"status"` // queued | running | observing | success | failed | unverified | skipped
	Message string `json:"message,omitempty"`
}

type DeployTaskSnapshot struct {
	ID             string                         `json:"id"`
	Kind           string                         `json:"kind"` // single | batch
	ProjectID      string                         `json:"project_id"`
	ProjectName    string                         `json:"project_name"`
	DeploymentID   string                         `json:"deployment_id,omitempty"`
	DeploymentIDs  []string                       `json:"deployment_ids,omitempty"`
	Title          string                         `json:"title"`
	Action         string                         `json:"action"` // deploy | rollback | config_sync
	Status         string                         `json:"status"` // running | success | error | cancelled
	Summary        string                         `json:"summary,omitempty"`
	Error          string                         `json:"error,omitempty"`
	InstanceStatus map[string]DeployInstanceState `json:"instance_status,omitempty"`
	LogCount       int                            `json:"log_count"`
	Logs           []DeployLogEntry               `json:"logs,omitempty"`
	StartedAt      time.Time                      `json:"started_at"`
	FinishedAt     *time.Time                     `json:"finished_at,omitempty"`
}

type DeployTaskEvent struct {
	Type         string               `json:"type"` // snapshot | log | instance_status | done | error | cancelled
	Task         *DeployTaskSnapshot  `json:"task,omitempty"`
	Entry        *DeployLogEntry      `json:"entry,omitempty"`
	DeploymentID string               `json:"deployment_id,omitempty"`
	State        *DeployInstanceState `json:"state,omitempty"`
	Message      string               `json:"message,omitempty"`
}

// DeployTaskRequest 描述单项或批量发布请求。
type DeployTaskRequest struct {
	Kind             string            `json:"kind"` // single | batch
	DeploymentID     string            `json:"deployment_id"`
	ProjectID        string            `json:"project_id"`
	DeploymentIDs    []string          `json:"deployment_ids"`
	Mode             string            `json:"mode"`     // deploy | rollback
	Action           string            `json:"action"`   // deploy | config_sync
	Strategy         string            `json:"strategy"` // serial | rolling | parallel | canary
	Rollout          *delivery.Rollout `json:"rollout,omitempty"`
	StopOnError      bool              `json:"stop_on_error"`
	ArtifactID       string            `json:"artifact_id"`
	BuildNow         bool              `json:"build_now"`
	SkipBuild        bool              `json:"skip_build"`
	Incremental      bool              `json:"incremental"`
	OverridePath     string            `json:"override_path"`
	OverrideConfigs  []string          `json:"override_configs"`
	FillMissingPaths []string          `json:"fill_missing_paths"`
	ReinitPaths      []string          `json:"reinit_paths"`
	TargetVersion    string            `json:"target_version"`
	Notes            string            `json:"notes"`
}

type deployTask struct {
	mu             sync.Mutex
	id             string
	kind           string
	projectID      string
	projectName    string
	deploymentID   string
	deploymentIDs  []string
	title          string
	action         string
	status         string
	summary        string
	errMsg         string
	instanceStatus map[string]DeployInstanceState
	logs           []DeployLogEntry
	startedAt      time.Time
	finishedAt     *time.Time
	cancel         context.CancelFunc
	subs           map[chan DeployTaskEvent]struct{}
	bus            *events.Bus
	lastStage      string
}

// trayLocked 无参数，返回托盘事件快照，无错误。调用者需持有任务锁。
func (t *deployTask) trayLocked() events.Task {
	link := &events.Link{Module: "deploy", Tab: "deployments", Ref: t.deploymentID}
	info := events.Task{
		ID: t.id, Kind: "deploy", Module: "deploy", Title: t.title, Status: t.status, Stage: t.lastStage,
		Link: link, StartedAt: t.startedAt, FinishedAt: t.finishedAt,
	}
	switch t.status {
	case "error":
		info.Message = "交付失败，请查看任务详情和发布历史"
	case "unverified":
		info.Message = "交付结果待核实，请先检查目标状态"
	case "success", "cancelled":
		info.Message = t.summary
	}
	return info
}

// publish 接收 started（bool，是否首次开始），无返回值。调用时不能持锁。
func (t *deployTask) publish(started bool) {
	if t.bus == nil {
		return
	}
	t.mu.Lock()
	info := t.trayLocked()
	status := t.status
	title := t.title
	projID := t.projectID
	projName := t.projectName
	errMsg := info.Message
	taskID := t.id
	t.mu.Unlock()
	t.bus.Publish(events.TaskEvent(info, started))
	if !started && status == "error" {
		t.bus.Publish(events.Event{
			Type:     "deploy.failed",
			Source:   "deploy",
			Severity: events.SeverityError,
			Summary:  "部署失败：" + title,
			Detail:   errMsg,
			Link:     &events.Link{Module: "deploy", Tab: "deployments"},
			Payload: map[string]any{
				"task_id":      taskID,
				"project_id":   projID,
				"project_name": projName,
				"error":        errMsg,
				"dedup_key":    "deploy:fail:" + taskID,
			},
		})
	}
}

func (t *deployTask) snapshotLocked(includeLogs bool) DeployTaskSnapshot {
	instCopy := make(map[string]DeployInstanceState, len(t.instanceStatus))
	for k, v := range t.instanceStatus {
		instCopy[k] = v
	}
	snap := DeployTaskSnapshot{
		ID:             t.id,
		Kind:           t.kind,
		ProjectID:      t.projectID,
		ProjectName:    t.projectName,
		DeploymentID:   t.deploymentID,
		DeploymentIDs:  append([]string(nil), t.deploymentIDs...),
		Title:          t.title,
		Action:         t.action,
		Status:         t.status,
		Summary:        t.summary,
		Error:          t.errMsg,
		InstanceStatus: instCopy,
		LogCount:       len(t.logs),
		StartedAt:      t.startedAt,
	}
	if t.finishedAt != nil {
		ft := *t.finishedAt
		snap.FinishedAt = &ft
	}
	if includeLogs {
		snap.Logs = append([]DeployLogEntry(nil), t.logs...)
	}
	return snap
}

func (t *deployTask) emitLog(depID, instance, stage, msg string) {
	entry := DeployLogEntry{
		Timestamp:    time.Now().Format("15:04:05"),
		DeploymentID: depID,
		Instance:     instance,
		Stage:        stage,
		Message:      msg,
	}
	t.mu.Lock()
	if len(t.logs) >= maxDeployLogsPerTask {
		t.logs = append(t.logs[200:], entry)
	} else {
		t.logs = append(t.logs, entry)
	}
	t.broadcastLocked(DeployTaskEvent{Type: "log", Entry: &entry})
	stageChanged := stage != "" && stage != t.lastStage
	if stageChanged {
		t.lastStage = stage
	}
	t.mu.Unlock()
	// Only stage transitions reach the task tray; log lines stay on the task's own WebSocket.
	if stageChanged {
		t.publish(false)
	}
}

func (t *deployTask) setInstanceState(depID, status, msg string) {
	st := DeployInstanceState{Status: status, Message: msg}
	t.mu.Lock()
	t.instanceStatus[depID] = st
	t.broadcastLocked(DeployTaskEvent{
		Type:         "instance_status",
		DeploymentID: depID,
		State:        &st,
	})
	t.mu.Unlock()
}

func (t *deployTask) finish(status, summary, errMsg string) {
	now := time.Now().UTC()
	t.mu.Lock()
	for id, state := range t.instanceStatus {
		if state.Status == "queued" {
			t.instanceStatus[id] = DeployInstanceState{Status: "skipped", Message: "任务已结束，未开始"}
		}
	}
	t.status = status
	t.summary = summary
	t.errMsg = errMsg
	t.finishedAt = &now
	evType := TerminalEventType(status)
	snap := t.snapshotLocked(false)
	t.broadcastLocked(DeployTaskEvent{
		Type:    evType,
		Task:    &snap,
		Message: summary,
	})
	for ch := range t.subs {
		close(ch)
	}
	t.subs = make(map[chan DeployTaskEvent]struct{})
	t.mu.Unlock()
	t.publish(false)
	if status == "success" && t.bus != nil {
		t.bus.Publish(events.Event{Type: "deploy.inspected", Source: "deploy", Summary: "部署巡检已更新"})
	}
}

func TerminalEventType(status string) string {
	switch status {
	case "success":
		return "done"
	case "cancelled":
		return "cancelled"
	default:
		return "error"
	}
}

func (t *deployTask) broadcastLocked(ev DeployTaskEvent) {
	for ch := range t.subs {
		select {
		case ch <- ev:
		default:
		}
	}
}

// DeployManager 独立管理单项和批量交付，关闭弹窗、切换标签或刷新页面只断开观察连接。
type DeployManager struct {
	admission  sync.Mutex
	recovering map[string]bool
	store      records.Records
	deployer   *deployer.Engine
	// Events 向任务中心发布生命周期事件，未配置时跳过。
	Events *events.Bus

	mu    sync.RWMutex
	tasks map[string]*deployTask
}

func NewDeployManager(st records.Records, eng *deployer.Engine) *DeployManager {
	return &DeployManager{
		store:    st,
		deployer: eng,
		tasks:    make(map[string]*deployTask),
	}
}

// register 在进程内登记任务并排斥与自动恢复/手动控制冲突的实例。
func (m *DeployManager) register(t *deployTask) error {
	m.admission.Lock()
	defer m.admission.Unlock()
	if m.recovering[t.deploymentID] {
		return deployer.ErrDeploymentBusy
	}
	for _, id := range t.deploymentIDs {
		if m.recovering[id] {
			return deployer.ErrDeploymentBusy
		}
	}
	t.bus = m.Events
	m.mu.Lock()
	m.tasks[t.id] = t
	m.pruneLocked()
	m.mu.Unlock()
	return nil
}

// Start 直接启动单项或批量发布任务。
func (m *DeployManager) Start(req DeployTaskRequest) (*DeployTaskSnapshot, error) {
	batch := req.Kind == "batch" || len(req.DeploymentIDs) > 0
	if err := delivery.ValidateIntent(req.Kind, req.Mode, req.Action, req.Strategy, batch); err != nil {
		return nil, err
	}
	if batch && req.DeploymentID != "" {
		return nil, delivery.ErrTargetChanged
	}
	if batch {
		return m.startBatch(req)
	}
	return m.startSingle(req)
}

func (m *DeployManager) startSingle(req DeployTaskRequest) (*DeployTaskSnapshot, error) {
	if req.DeploymentID == "" {
		return nil, errors.New("缺少部署实例 ID")
	}
	dep, err := m.store.GetDeployment(req.DeploymentID)
	if err != nil {
		return nil, err
	}
	if dep == nil || dep.HostMissing {
		return nil, delivery.ErrTargetChanged
	}
	action := req.Action
	if req.Mode == "rollback" {
		action = "rollback"
	} else if action == "" {
		action = "deploy"
	}

	title := fmt.Sprintf("%s → %s", dep.ProjectName, dep.HostName)
	if dep.InstanceName != "" {
		title += " (" + dep.InstanceName + ")"
	}

	ctx, cancel := context.WithCancel(context.Background())
	task := &deployTask{
		id:             uuid.NewString(),
		kind:           "single",
		projectID:      dep.ProjectID,
		projectName:    dep.ProjectName,
		deploymentID:   dep.ID,
		deploymentIDs:  []string{dep.ID},
		title:          title,
		action:         action,
		status:         "running",
		instanceStatus: map[string]DeployInstanceState{dep.ID: {Status: "running"}},
		startedAt:      time.Now().UTC(),
		cancel:         cancel,
		subs:           make(map[chan DeployTaskEvent]struct{}),
	}

	snap := task.snapshotLocked(true)
	if err := m.register(task); err != nil {
		cancel()
		return nil, err
	}
	task.publish(true)

	go func() {
		defer cancel()
		onLog := func(stage, msg string) {
			task.emitLog(dep.ID, "", stage, msg)
		}
		var runErr error
		if req.Mode == "rollback" {
			_, runErr = m.deployer.Rollback(ctx, dep.ID, req.TargetVersion, onLog)
		} else {
			_, runErr = m.deployer.Deploy(ctx, dep.ID, deployer.DeployOptions{
				ArtifactID:       req.ArtifactID,
				BuildNow:         req.BuildNow,
				SkipBuild:        req.SkipBuild,
				Incremental:      req.Incremental,
				OverridePath:     req.OverridePath,
				OverrideConfigs:  req.OverrideConfigs,
				FillMissingPaths: req.FillMissingPaths,
				ReinitPaths:      req.ReinitPaths,
				Notes:            req.Notes,
				Action:           req.Action,
			}, onLog)
		}
		if runErr != nil {
			if errors.Is(runErr, context.Canceled) || ctx.Err() == context.Canceled {
				task.setInstanceState(dep.ID, "failed", "已中止")
				task.emitLog(dep.ID, "", "error", "任务已被手动中止")
				task.finish("cancelled", "部署已手动中止", "用户手动中止")
				return
			}
			task.setInstanceState(dep.ID, "failed", runErr.Error())
			task.finish("error", runErr.Error(), runErr.Error())
			return
		}
		task.setInstanceState(dep.ID, "success", "已完成")
		doneMsg := "部署成功"
		if req.Mode == "rollback" {
			doneMsg = "回滚完成"
		}
		task.finish("success", doneMsg, "")
	}()

	return &snap, nil
}

func (req DeployTaskRequest) wavePlan() (delivery.WavePlan, error) {
	var policy delivery.Rollout
	if req.Rollout != nil {
		policy = *req.Rollout
	}
	return delivery.PlanWaves(req.DeploymentIDs, req.Strategy, policy)
}

func (m *DeployManager) startBatch(req DeployTaskRequest) (*DeployTaskSnapshot, error) {
	if req.ProjectID == "" || len(req.DeploymentIDs) == 0 {
		return nil, errors.New("请选择服务与至少一个部署实例")
	}
	proj, err := m.store.GetProject(req.ProjectID)
	if err != nil {
		return nil, err
	}
	if proj == nil || proj.ID != req.ProjectID {
		return nil, delivery.ErrTargetChanged
	}

	plan, err := req.wavePlan()
	if err != nil {
		return nil, err
	}

	type targetItem struct {
		dep   *deploymodel.Deployment
		host  *deploymodel.Host
		label string
		arch  string
	}
	targets := make([]targetItem, 0, len(req.DeploymentIDs))
	initState := make(map[string]DeployInstanceState, len(req.DeploymentIDs))
	validIDs := make([]string, 0, len(req.DeploymentIDs))

	for _, did := range req.DeploymentIDs {
		dep, err := m.store.GetDeployment(did)
		if err != nil || dep == nil || dep.ID != did || dep.ProjectID != proj.ID || dep.HostMissing {
			return nil, delivery.ErrTargetChanged
		}
		host, err := m.store.GetHost(dep.HostID)
		if err != nil || host == nil {
			return nil, delivery.ErrTargetChanged
		}
		lbl := host.Name
		if dep.InstanceName != "" {
			lbl += " / " + dep.InstanceName
		}
		arch := host.TargetPlatform()
		if proj.ServiceType == "frontend" || proj.ServiceType == "script" || proj.ServiceType == "docker" {
			arch = "any"
		}
		targets = append(targets, targetItem{dep: dep, host: host, label: lbl, arch: arch})
		initState[dep.ID] = DeployInstanceState{Status: "queued", Message: "排队中"}
		validIDs = append(validIDs, dep.ID)
	}
	if len(targets) == 0 {
		return nil, errors.New("未找到有效的目标部署实例")
	}

	action := req.Action
	if action == "" {
		action = "deploy"
	}

	ctx, cancel := context.WithCancel(context.Background())
	task := &deployTask{
		id:             uuid.NewString(),
		kind:           "batch",
		projectID:      proj.ID,
		projectName:    proj.Name,
		deploymentIDs:  validIDs,
		title:          fmt.Sprintf("%s (批量 %d 实例)", proj.Name, len(targets)),
		action:         action,
		status:         "running",
		instanceStatus: initState,
		startedAt:      time.Now().UTC(),
		cancel:         cancel,
		subs:           make(map[chan DeployTaskEvent]struct{}),
	}

	snap := task.snapshotLocked(true)
	if err := m.register(task); err != nil {
		cancel()
		return nil, err
	}
	task.publish(true)

	go func() {
		defer cancel()
		defer m.deployer.RetainBatch(proj)()
		artifactByArch := make(map[string]string)
		needArch := make(map[string]bool)
		for _, t := range targets {
			if deployer.UsesPackage(proj, t.dep, action) {
				needArch[t.arch] = true
			}
		}
		if action != "config_sync" {
			if req.ArtifactID != "" && !req.BuildNow {
				for arch := range needArch {
					artifactByArch[arch] = req.ArtifactID
				}
			} else {
				for arch := range needArch {
					task.emitLog("", "全局构建", "build", fmt.Sprintf("正在为架构 %s 统一构建并打包产物（同架构实例自动共享）...", arch))
					art, err := m.deployer.BuildAndArchiveWithOptions(ctx, proj, deployer.BuildOptions{
						TargetArch: arch,
						Notes:      req.Notes,
						SkipBuild:  req.SkipBuild,
					}, func(stage, msg string) {
						task.emitLog("", "全局构建", stage, msg)
					})
					if err != nil {
						if errors.Is(err, context.Canceled) || ctx.Err() == context.Canceled {
							task.finish("cancelled", "批量发布已在构建阶段手动中止", "用户手动中止")
							return
						}
						task.emitLog("", "全局构建", "error", "统一构建失败: "+err.Error())
						task.finish("error", "统一构建失败: "+err.Error(), err.Error())
						return
					}
					artifactByArch[arch] = art.ID
				}
			}
		}

		selected := make(map[string]string)
		for _, t := range targets {
			if deployer.UsesPackage(proj, t.dep, action) {
				selected[t.host.TargetPlatform()] = artifactByArch[t.arch]
			}
		}
		if err := m.deployer.CheckBatchPackages(ctx, proj.ID, selected); err != nil {
			if ctx.Err() != nil {
				task.finish("cancelled", "批量发布已在产物预检阶段中止", "用户手动中止")
				return
			}
			task.finish("error", "产物预检失败", err.Error())
			return
		}
		byID := make(map[string]targetItem, len(targets))
		for _, item := range targets {
			byID[item.dep.ID] = item
		}
		runOne := func(id string) waveResult {
			t := byID[id]
			task.emitLog(id, t.label, "deploy", "开始发布实例 "+t.label)
			artifactID := ""
			if deployer.UsesPackage(proj, t.dep, action) {
				artifactID = artifactByArch[t.arch]
			}
			release, runErr := m.deployer.Deploy(ctx, id, deployer.DeployOptions{
				ArtifactID:       artifactID,
				Incremental:      req.Incremental,
				OverrideConfigs:  req.OverrideConfigs,
				FillMissingPaths: req.FillMissingPaths,
				ReinitPaths:      req.ReinitPaths,
				Action:           action,
				Notes:            req.Notes,
			}, func(stage, msg string) { task.emitLog(id, t.label, stage, msg) })
			if runErr != nil {
				return waveResult{"failed", runErr.Error()}
			}
			if plan.ObserveSeconds > 0 {
				task.setInstanceState(id, "observing", "正在观察健康状态")
				task.emitLog(id, t.label, "health", fmt.Sprintf("开始 %d 秒观察，确认后才进入下一批", plan.ObserveSeconds))
				if err := m.deployer.ObserveRelease(ctx, t.dep, release, time.Duration(plan.ObserveSeconds)*time.Second); err != nil {
					task.emitLog(id, t.label, "error", "发布完成但观察未通过，停止后续批次")
					return waveResult{"failed", err.Error()}
				}
			}
			return waveResult{"success", "发布成功"}
		}
		status, summary := runWaves(ctx, plan, runOne, task.setInstanceState, nil)
		if status == "success" {
			task.finish(status, summary, "")
		} else {
			task.finish(status, summary, summary)
		}
	}()

	return &snap, nil
}

func (m *DeployManager) List(includeLogs bool) []DeployTaskSnapshot {
	m.mu.RLock()
	list := make([]*deployTask, 0, len(m.tasks))
	for _, t := range m.tasks {
		list = append(list, t)
	}
	m.mu.RUnlock()

	out := make([]DeployTaskSnapshot, 0, len(list))
	for _, t := range list {
		t.mu.Lock()
		out = append(out, t.snapshotLocked(includeLogs))
		t.mu.Unlock()
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].StartedAt.After(out[j].StartedAt)
	})
	return out
}

func (m *DeployManager) Get(id string, includeLogs bool) (*DeployTaskSnapshot, error) {
	m.mu.RLock()
	t, ok := m.tasks[id]
	m.mu.RUnlock()
	if !ok {
		return nil, model.ErrNotFound
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	snap := t.snapshotLocked(includeLogs)
	return &snap, nil
}

func (m *DeployManager) Cancel(id string) (*DeployTaskSnapshot, error) {
	m.mu.RLock()
	t, ok := m.tasks[id]
	m.mu.RUnlock()
	if !ok {
		return nil, model.ErrNotFound
	}
	t.mu.Lock()
	cancel := t.cancel
	running := t.status == "running"
	snap := t.snapshotLocked(false)
	t.mu.Unlock()
	if running && cancel != nil {
		cancel()
	}
	return &snap, nil
}

func (m *DeployManager) ClearFinished() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	removed := 0
	for id, t := range m.tasks {
		t.mu.Lock()
		running := t.status == "running"
		t.mu.Unlock()
		if !running {
			delete(m.tasks, id)
			removed++
		}
	}
	return removed
}

func (m *DeployManager) Subscribe(id string) (*DeployTaskSnapshot, <-chan DeployTaskEvent, func(), error) {
	m.mu.RLock()
	t, ok := m.tasks[id]
	m.mu.RUnlock()
	if !ok {
		return nil, nil, nil, model.ErrNotFound
	}

	ch := make(chan DeployTaskEvent, 256)
	t.mu.Lock()
	snap := t.snapshotLocked(true)
	if t.status == "running" {
		t.subs[ch] = struct{}{}
	}
	t.mu.Unlock()

	unsub := func() {
		t.mu.Lock()
		delete(t.subs, ch)
		t.mu.Unlock()
	}
	return &snap, ch, unsub, nil
}

func (m *DeployManager) pruneLocked() {
	if len(m.tasks) <= maxRetainedDeployTasks {
		return
	}
	type pair struct {
		id        string
		startedAt time.Time
	}
	var finished []pair
	for id, t := range m.tasks {
		t.mu.Lock()
		if t.status != "running" {
			finished = append(finished, pair{id: id, startedAt: t.startedAt})
		}
		t.mu.Unlock()
	}
	sort.Slice(finished, func(i, j int) bool {
		return finished[i].startedAt.Before(finished[j].startedAt)
	})
	for _, p := range finished {
		if len(m.tasks) <= maxRetainedDeployTasks {
			break
		}
		delete(m.tasks, p.id)
	}
}
