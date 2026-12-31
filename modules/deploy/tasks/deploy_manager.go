// 部署任务管理器保留当前进程的执行现场，持久化回执独立于可清理的任务日志。
package tasks

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"sync"
	"time"

	"github.com/tp-life/workbench/events"

	"dashbord/modules/deploy/deployer"
	"dashbord/modules/deploy/domain/delivery"
	deploymodel "dashbord/modules/deploy/model"
	"dashbord/modules/deploy/records"
	"dashbord/modules/deploy/targetguard"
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
	Status  string `json:"status"` // queued | running | success | failed | skipped
	Message string `json:"message,omitempty"`
}

// DeployTaskSnapshot 是任务实时状态或已归档的最小回执，归档结果不能取消或重启。
type DeployTaskSnapshot struct {
	// 批次位置仅用于原确认号的只读查询，运行订阅仍按实例标识推送现场。
	BatchProgress  [][]string                     `json:"batch_progress,omitempty"`
	Replayed       bool                           `json:"replayed,omitempty"`
	ReceiptOnly    bool                           `json:"receipt_only,omitempty"`
	ID             string                         `json:"id"`
	Kind           string                         `json:"kind"` // single | batch
	ProjectID      string                         `json:"project_id"`
	ProjectName    string                         `json:"project_name"`
	DeploymentID   string                         `json:"deployment_id,omitempty"`
	DeploymentIDs  []string                       `json:"deployment_ids,omitempty"`
	Title          string                         `json:"title"`
	Action         string                         `json:"action"` // deploy | rollback | config_sync
	Status         string                         `json:"status"` // running | success | error | cancelled | unverified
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

// DeployTaskRequest 描述当前交付意图，ExpectedVersions 只用于本次执行，绝不进入任务历史或备份。
type DeployTaskRequest struct {
	// RequestID 由一次用户确认生成，digest 只由本机计算，拒绝从客户端接收预计算摘要。
	RequestID string `json:"request_id,omitempty"`
	// 可选运行编号仅代表核对意图，平台、仓库、提交与是否成功一律从项目所有者读取。
	CIRun string `json:"ci_run,omitempty"`
	// 时间只表达用户选择。授权及运行证据仅在服务器核对一次性确认后绑定，JSON 无法传入。
	StartAt       *time.Time `json:"start_at,omitempty"`
	AuthorizeOnce bool       `json:"authorize_once,omitempty"`
	scheduled     *reviewPermit
	// 内部位置从已确认的分批计划派生，不能由客户端提供，也不重复参与原始请求摘要。
	slots []delivery.ReceiptSlot
	// 确认号只在本机进程消费，不计入历史输入摘要。级别属于用户意图，更改级别必须重新确认。
	Level               delivery.Level `json:"level,omitempty"`
	Confirmation        string         `json:"confirmation,omitempty"`
	AcknowledgeWarnings bool           `json:"acknowledge_warnings,omitempty"`
	reviewedSource      deployer.ReviewedSource
	// 仅受理后由服务端赋值。批次间重读平台必须与同一次确认的运行完全一致。
	ciSnapshot       delivery.CheckRun
	approved         map[string]deployer.TargetBinding
	digest           string
	ExpectedVersions delivery.TargetVersions `json:"expected_versions,omitempty"`
	Kind             string                  `json:"kind"` // single | batch
	DeploymentID     string                  `json:"deployment_id"`
	ProjectID        string                  `json:"project_id"`
	DeploymentIDs    []string                `json:"deployment_ids"`
	Mode             string                  `json:"mode"`     // deploy | rollback
	Action           string                  `json:"action"`   // deploy | config_sync
	Strategy         string                  `json:"strategy"` // 串行、有限并行、滚动或金丝雀
	Rollout          *delivery.Rollout       `json:"rollout,omitempty"`
	StopOnError      bool                    `json:"stop_on_error"`
	ArtifactID       string                  `json:"artifact_id"`
	// 本次选包时页面所见的内容摘要。旧请求未携带时省略，保持已有回执的输入摘要兼容。
	ArtifactSHA256   string   `json:"artifact_sha256,omitempty"`
	BuildNow         bool     `json:"build_now"`
	SkipBuild        bool     `json:"skip_build"`
	Incremental      bool     `json:"incremental"`
	OverridePath     string   `json:"override_path"`
	OverrideConfigs  []string `json:"override_configs"`
	FillMissingPaths []string `json:"fill_missing_paths"`
	ReinitPaths      []string `json:"reinit_paths"`
	TargetVersion    string   `json:"target_version"`
	Notes            string   `json:"notes"`
}

// deployTask 只持有当前进程中的执行状态，后台协程结束前写入终态回执。
type deployTask struct {
	receipts       records.DeliveryReceipts
	digest         string
	mu             sync.Mutex
	id             string
	kind           string
	projectID      string
	projectName    string
	deploymentID   string
	deploymentIDs  []string
	title          string
	conditional    bool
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

// trayLocked 无参数，返回托盘事件快照，无错误。调用者需持有任务锁，避免混用不同阶段的状态和说明。
func (t *deployTask) trayLocked() events.Task {
	link := &events.Link{Module: "deploy", Tab: "deployments", Ref: t.deploymentID}
	info := events.Task{
		ID: t.id, Kind: "deploy", Module: "deploy", Title: t.title, Status: t.status, Stage: t.lastStage,
		Link: link, StartedAt: t.startedAt, FinishedAt: t.finishedAt,
	}
	// 总线可能把事件送往外部通知。错误正文只在授权任务详情保留，避免传播命令、主机路径和日志。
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

// publish 接收 started（bool，是否首次开始），无返回值。调用时不能持锁，避免总线订阅者回查任务造成死锁。
// 任务终态使用 error，实例终态才使用 failed。待核实只发任务状态，不将未知结果当成可重试的明确失败。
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

// setInstanceState 接收 depID、status 和 msg（string，实例标识、状态与说明），无返回值。
// 任务锁只保护内存快照和订阅广播，不跨越回执写入。慢订阅者可重新读取快照。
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

// finish 接收 status、summary、errMsg（string，终态、提示与错误），无返回值。
// 当前任务只有一个完成方。先写固定状态，避免广播成功后进程退出仍然没有回执，回执失败时只提示核实。
func (t *deployTask) finish(status, summary, errMsg string) {
	now := time.Now().UTC()
	if t.receipts != nil {
		if err := t.receipts.FinishDelivery(t.id, t.digest, status, now); err != nil {
			status = "unverified"
			summary = "任务已结束，但终态回执保存失败。请核实发布历史，切勿重复执行"
			errMsg = summary
		}
	}
	t.mu.Lock()
	// 构建、选包或预检阶段失败时，未启动的实例不能永久显示为排队中。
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
	// 慢客户端可能因缓冲区已满错过终态事件。关闭通道后由订阅者主动读取最终快照。
	for ch := range t.subs {
		close(ch)
	}
	t.subs = make(map[chan DeployTaskEvent]struct{})
	t.mu.Unlock()
	t.publish(false)
}

// TerminalEventType 接收 status（string，终态），返回实时事件名，无错误。只有明确成功才发送完成事件。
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
	// admission 只序列化同进程的受理，跨进程是否首次执行由数据库主键决定。
	admission sync.Mutex
	// 默认允许独立管理器进行人工预览，L3 仍需显式启用会话。
	// 预览、恢复和发布共用受理锁，仅保护标识登记，网络调用期间不持有受理锁。
	// 停用时递增代次，阻止跨越停用和重新启用的慢查询将旧证据签发成新许可。
	reviewsDisabled bool
	reviewEpoch     uint64
	reviewOrder     uint64
	// 只记录最近签发的任务号和请求顺序。许可被消费或撤销后，慢查询仍须知道自己已被取代。
	reviewCount   uint64
	reviewHistory [reviewLimit]issuedReview
	recovering    map[string]bool
	session       *automaticSession
	reviews       map[string]reviewPermit
	Checks        RunReader
	store         records.Records
	deployer      *deployer.Engine
	// Events 向任务中心发布生命周期事件，未配置时跳过。
	Events *events.Bus

	mu    sync.RWMutex
	tasks map[string]*deployTask
}

// NewDeployManager 接收 st（records.Records，本机仓储）和 eng（*deployer.Engine，执行器），返回空的运行现场，无错误。
// 重启时不扫描或重新执行已受理任务，旧回执按需查询。
func NewDeployManager(st records.Records, eng *deployer.Engine) *DeployManager {
	return &DeployManager{
		store:    st,
		deployer: eng,
		tasks:    make(map[string]*deployTask),
	}
}

// Start 接收 req（DeployTaskRequest，模块内请求），返回任务快照或受理错误。
// 内部调用没有额外的 HTTP 授权版本，但必须使用同一回执协议。
func (m *DeployManager) Start(req DeployTaskRequest) (*DeployTaskSnapshot, error) {
	return m.StartAuthorized(context.Background(), req, nil)
}

// startSingle 接收 req（DeployTaskRequest，单项任务），返回任务快照或目标错误。
// 启动前校验授权版本，后台执行仍要在取得实例锁后复核。
func (m *DeployManager) startSingle(req DeployTaskRequest) (*DeployTaskSnapshot, error) {
	if req.DeploymentID == "" {
		return nil, errors.New("缺少部署实例 ID")
	}
	dep, err := m.store.GetDeployment(req.DeploymentID)
	if err != nil {
		return nil, err
	}
	if dep.HostMissing || req.ExpectedVersions.Check(dep.ID, dep.UpdatedAt) != nil {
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

	parent := context.Background()
	initial := DeployInstanceState{Status: "running"}
	if req.Level == delivery.Conditional {
		if req.scheduled == nil || req.scheduled.session == nil {
			return nil, delivery.ErrAutomationUnavailable
		}
		parent = req.scheduled.session.ctx
		initial = DeployInstanceState{Status: "queued", Message: "等待定时窗口，尚未执行"}
		title = "L3 · " + req.scheduled.plan.From.Local().Format("2006-01-02 15:04 MST") + " · " + title
	}
	ctx, cancel := context.WithCancel(deployer.WithReviewedSource(deployer.WithConfirmation(targetguard.WithRequest(parent, req.RequestID), req.approved), req.reviewedSource))
	task := &deployTask{
		id:             req.RequestID,
		kind:           "single",
		projectID:      dep.ProjectID,
		projectName:    dep.ProjectName,
		deploymentID:   dep.ID,
		deploymentIDs:  []string{dep.ID},
		title:          title,
		action:         action,
		status:         "running",
		conditional:    req.Level == delivery.Conditional,
		instanceStatus: map[string]DeployInstanceState{dep.ID: initial},
		startedAt:      time.Now().UTC(),
		cancel:         cancel,
		subs:           make(map[chan DeployTaskEvent]struct{}),
	}

	// 尚未共享任务时复制初始状态，避免取消或订阅并发读写。未抢到受理权的候选必须释放上下文。
	snap := task.snapshotLocked(true)
	if prior, err := m.admit(req, task); prior != nil || err != nil {
		cancel()
		return prior, err
	}
	task.publish(true)

	// 无参数的后台执行函数不返回结果，错误通过任务终态上报。只有首次占用成功才会启动。
	go func() {
		defer cancel()
		// 接收阶段和经过执行器处理的日志，无返回值。只发送到本机任务现场，不写入核对回执。
		onLog := func(stage, msg string) {
			task.emitLog(dep.ID, "", stage, msg)
		}
		var runErr error
		if req.Level == delivery.Conditional {
			task.emitLog(dep.ID, "", "schedule", "已登记一次授权，计划开始于 "+req.scheduled.plan.From.Format(time.RFC3339)+"，可在任务列表中止")
			ctx, runErr = m.awaitSchedule(ctx, req)
			if runErr != nil {
				if ctx.Err() != nil {
					task.setInstanceState(dep.ID, "skipped", "授权已撤销，未开始")
					task.finish("cancelled", "定时发布已中止，未开始", "授权已撤销")
				} else {
					task.setInstanceState(dep.ID, "skipped", "到时核对未通过")
					task.finish("error", "定时发布未开始："+runErr.Error(), runErr.Error())
				}
				return
			}
			task.setInstanceState(dep.ID, "running", "正在核对目标机占用与当前版本")
		}
		var release *deploymodel.Release
		if req.Mode == "rollback" {
			release, runErr = m.deployer.RollbackChecked(ctx, dep.ID, req.TargetVersion, dep.UpdatedAt, onLog)
		} else {
			release, runErr = m.deployer.Deploy(ctx, dep.ID, deployer.DeployOptions{
				ExpectedUpdatedAt: dep.UpdatedAt,
				ArtifactID:        req.ArtifactID,
				BuildNow:          req.BuildNow,
				SkipBuild:         req.SkipBuild,
				Incremental:       req.Incremental,
				OverridePath:      req.OverridePath,
				OverrideConfigs:   req.OverrideConfigs,
				FillMissingPaths:  req.FillMissingPaths,
				ReinitPaths:       req.ReinitPaths,
				Notes:             req.Notes,
				Action:            req.Action,
			}, onLog)
		}
		// 已修改目标后的取消不证明切换被撤销。先判定执行证据，再处理明确失败和人工中止。
		if executionStatus(dep.ID, release, runErr) == "unverified" {
			const message = "目标结果待核实，请核对发布历史和目标机回执，勿重复执行"
			task.setInstanceState(dep.ID, "unverified", message)
			task.finish("unverified", message, message)
			return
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

// executionStatus 接收 id（预期实例标识）、release（本机发布流水）和 err（执行错误），返回任务结论，无额外错误。
// 单项、批量及回滚遵循同一规则。收到其他实例的记录时禁止将其当作本次操作结果。
func executionStatus(id string, release *deploymodel.Release, err error) string {
	if release == nil {
		return delivery.ExecutionStatus("", false, err != nil)
	}
	if release.DeploymentID != id {
		return "unverified"
	}
	return delivery.ExecutionStatus(release.Status, true, err != nil)
}

// wavePlan 无额外参数，返回由请求中有序目标与策略派生的分批计划或输入错误。
// 兼容旧客户端的策略字段。无论旧版是否勾选遇错即停，后续批次都必须等待上一批全部通过。
func (req DeployTaskRequest) wavePlan() (delivery.WavePlan, error) {
	var policy delivery.Rollout
	if req.Rollout != nil {
		policy = *req.Rollout
	}
	return delivery.PlanWaves(req.DeploymentIDs, req.Strategy, policy)
}

// startBatch 接收 req（DeployTaskRequest，批量任务），返回已接收快照或选择、目标错误。
// 批量构建可能持续较久，每次实际交付仍需核对排队时的实例配置，不能忽略未能解析的选择。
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
	// 位置和实际执行均使用这一份计划。并发完成的顺序不能改变核对时的批内编号。
	slots, positions, err := plan.ReceiptSlots()
	if err != nil {
		return nil, err
	}
	req.slots = slots
	type targetItem struct {
		dep   *deploymodel.Deployment
		host  *deploymodel.Host
		label string
		arch  string
	}
	targets := make([]targetItem, 0, len(req.DeploymentIDs))
	initState := make(map[string]DeployInstanceState, len(req.DeploymentIDs))
	validIDs := make([]string, 0, len(req.DeploymentIDs))

	if err := req.ExpectedVersions.Validate(req.DeploymentIDs); err != nil {
		return nil, err
	}
	for _, did := range req.DeploymentIDs {
		dep, err := m.store.GetDeployment(did)
		if err != nil || dep == nil || dep.ID != did || dep.ProjectID != proj.ID || dep.HostMissing || req.ExpectedVersions.Check(did, dep.UpdatedAt) != nil {
			return nil, delivery.ErrTargetChanged
		}
		host, err := m.store.GetHost(dep.HostID)
		if err != nil {
			return nil, delivery.ErrTargetChanged
		}
		// 批量打包会在单实例执行锁之前运行，必须先核对实际读取到的构建项目和主机。
		binding, _, bindErr := deployer.BindReleaseTarget(dep, proj, host)
		if bindErr != nil || req.approved[did] != binding {
			return nil, delivery.ErrTargetChanged
		}
		lbl := host.Name
		if dep.InstanceName != "" {
			lbl += " / " + dep.InstanceName
		}
		// 平台包含操作系统与架构，仅不依赖目标系统的项目可共用通用包。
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

	ctx, cancel := context.WithCancel(deployer.WithReviewedSource(deployer.WithConfirmation(targetguard.WithRequest(context.Background(), req.RequestID), req.approved), req.reviewedSource))
	task := &deployTask{
		id:             req.RequestID,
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

	// 尚未共享任务时复制初始状态，避免取消或订阅并发读写。未抢到受理权的候选必须释放上下文。
	snap := task.snapshotLocked(true)
	if prior, err := m.admit(req, task); prior != nil || err != nil {
		cancel()
		return prior, err
	}
	task.publish(true)

	// 无参数的后台执行函数不返回结果，错误通过任务终态上报。只有首次占用成功才会启动。
	go func() {
		defer cancel()
		// 一次占用覆盖所有平台的构建和传输，中途失败也必须释放，避免清理先构建的架构。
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

		// 发布任意一台之前，先核对整批已锁定的标识。通用构建键也必须按主机实际平台校验用户选包。
		selected := make(map[string]string)
		for _, t := range targets {
			if deployer.UsesPackage(proj, t.dep, action) {
				selected[t.host.TargetPlatform()] = artifactByArch[t.arch]
			}
		}
		verified, err := m.deployer.CheckBatchPackages(ctx, proj.ID, selected)
		if err != nil {
			// 大文件校验期间可以取消，此时还没触及任何目标，不能把用户中止误报成归档损坏。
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
		// 调度器等待上一批全部协程退出后才调用下一轮核对。切换副本与并发读取互斥，无需跨网络持锁。
		var wave *deployer.WaveTransfers
		// 无参数、无返回值。取消、首批失败与最后一批结束时均需移除当前暂存文件。
		defer func() { wave.Close() }()
		// runOne 接收 id（已核对的批次成员），返回本机执行与观察的最终结论。不在失败或失联后重发。
		runOne := func(id string) waveResult {
			t := byID[id]
			task.emitLog(id, t.label, "deploy", "开始发布实例 "+t.label)
			// 同批构建的包也须绑定到核实过的归档记录，防止观察期间被替换为同一提交下的另一份产物。
			execution := ctx
			artifactID := ""
			if deployer.UsesPackage(proj, t.dep, action) {
				artifactID = artifactByArch[t.arch]
				proof, ok := verified[artifactID]
				if !ok {
					return waveResult{"failed", "本机归档未通过整批核对"}
				}
				execution = deployer.WithReviewedSource(ctx, proof)
			}
			release, runErr := m.deployer.Deploy(execution, id, deployer.DeployOptions{
				ExpectedUpdatedAt: t.dep.UpdatedAt, ArtifactID: artifactID, Incremental: req.Incremental, Wave: wave,
				OverrideConfigs: req.OverrideConfigs, FillMissingPaths: req.FillMissingPaths, ReinitPaths: req.ReinitPaths, Action: action, Notes: req.Notes,
				// 阶段和消息由引擎产生，无返回值。按实例隔离日志以便并行时回查。
			}, func(stage, msg string) { task.emitLog(id, t.label, stage, msg) })
			if executionStatus(id, release, runErr) == "unverified" {
				return waveResult{"unverified", "执行结果待核实，停止后续批次"}
			}
			if runErr != nil {
				if ctx.Err() != nil && release == nil {
					return waveResult{"unverified", "操作中止，尚未核实远端结果"}
				}
				return waveResult{"failed", "发布失败，请核对实例日志"}
			}
			if plan.ObserveSeconds > 0 {
				task.setInstanceState(id, "observing", "正在观察健康状态")
				task.emitLog(id, t.label, "health", fmt.Sprintf("开始 %d 秒观察，确认后才进入下一批", plan.ObserveSeconds))
				if err := m.deployer.ObserveRelease(execution, t.dep, release, time.Duration(plan.ObserveSeconds)*time.Second); err != nil {
					task.emitLog(id, t.label, "error", "发布完成但观察未通过，停止后续批次")
					return waveResult{"unverified", "已切换，观察结果待核实"}
				}
			}
			return waveResult{"success", "发布成功"}
		}
		// 接收 index（从零开始的批号）和 ids（本批全部实例），返回运行或配置变化错误。
		// 选用已有包的首批沿用刚完成的 CI 确认，后续批次各读取一次。平台等待结束再复核目标，避免等待期间失效。
		recheck := func(index int, ids []string) error {
			wave.Close()
			if index > 0 && req.CIRun != "" {
				current, err := m.checkArchive(ctx, proj.ID, req.CIRun, req.reviewedSource)
				if err != nil || current != req.ciSnapshot {
					task.emitLog("", "批次预检", "error", "指定 CI 运行已变化或无法核实，停止后续批次")
					return delivery.ErrRunEvidence
				}
			}
			// 逐批重新读取原包。上一批观察期间即使只损坏后一台所需的包，也要在本批任何启动登记前停止。
			packages := make(map[string]string)
			for _, id := range ids {
				item := byID[id]
				if deployer.UsesPackage(proj, item.dep, action) {
					platform := item.host.TargetPlatform()
					packages[platform] = selected[platform]
				}
			}
			prepared, err := m.deployer.PrepareWaveTransfers(ctx, proj.ID, packages, verified)
			if err != nil {
				task.emitLog("", "批次预检", "error", "本批归档已变化或无法暂存，请核对来源和临时空间")
				return errWavePackages
			}
			wave = prepared
			// 暂存可能耗时，必须在所有文件就绪后再核对目标和权限。
			for _, id := range ids {
				if err := m.deployer.RecheckTarget(ctx, id); err != nil {
					task.emitLog(id, byID[id].label, "error", "本批目标或预检条件已变化，停止本批及后续发布")
					return err
				}
			}
			return nil
		}
		// 接收 id（当前批次的实例标识），返回持久化后的执行结论。只读位置映射由并行成员共享。
		recorded := func(id string) waveResult {
			return task.runRecorded(ctx, positions[id], id, runOne)
		}
		status, summary := runWaves(ctx, plan, recorded, task.setInstanceState, recheck)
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

// Get 接收 id（string，任务标识）和 includeLogs（bool，是否附带运行日志），返回当前任务或只读回执及查询错误。
func (m *DeployManager) Get(id string, includeLogs bool) (*DeployTaskSnapshot, error) {
	if snap := m.liveSnapshot(id, includeLogs); snap != nil {
		return snap, nil
	}
	return m.archivedSnapshot(id)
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

// ClearFinished 无参数，返回已清理的内存任务数，无错误。保留本机回执，历史请求不能重新取得执行权。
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

// Subscribe 接收 id（string，任务标识），返回快照、事件通道、取消函数及查询错误。
// 已归档任务只交付一次快照，不建立后台监听或重新执行。
func (m *DeployManager) Subscribe(id string) (*DeployTaskSnapshot, <-chan DeployTaskEvent, func(), error) {
	m.mu.RLock()
	t, ok := m.tasks[id]
	m.mu.RUnlock()
	if !ok {
		snap, err := m.archivedSnapshot(id)
		// 无参数，无返回值或错误。归档快照没有占用订阅资源，兼容统一释放流程。
		release := func() {}
		return snap, nil, release, err
	}

	ch := make(chan DeployTaskEvent, 256)
	t.mu.Lock()
	snap := t.snapshotLocked(true)
	if t.status == "running" {
		t.subs[ch] = struct{}{}
	}
	t.mu.Unlock()

	// 取消订阅无参数、返回值或错误。与结束广播共用任务锁，防止并发修改集合。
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
