// 工作流执行器仅持有自己启动的短任务句柄和服务所有者签发的内存回执。单个调度协程串行写检查点，独立步骤可以并行等待子进程。
package projects

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sync"
	"syscall"
	"time"

	"dashbord/modules/projects/domain/script"
	"github.com/google/uuid"
)

// workflowStepRecord 是本机检查点。PID 和文件摘要只用于重启后核对，发往浏览器前需清除。
type workflowStepRecord struct {
	// 重试前由调度协程在落盘后关闭，永不序列化。避免用上一轮进程号误判新一轮已经退出。
	durable chan struct{}
	// 非导出回执只用于本次进程内收尾。数据库与浏览器仅保留结果文案。
	service  *workflowServiceRequest
	Cleanup  string `json:"cleanup,omitempty"`
	Key      string `json:"key"`
	Project  string `json:"project"`
	State    string `json:"state"`
	Run      string `json:"run,omitempty"`
	Attempts int    `json:"attempts"`
	Message  string `json:"message,omitempty"`
	Input    string `json:"input,omitempty"`
	Output   string `json:"output,omitempty"`
	PID      int    `json:"pid,omitempty"`
}

// missingProcessReceipt 无参数，返回短任务的检查点是否丢失了启动身份，无异常。
// 只对已结束调度的短任务调用。准备重试时旧进程号已清空，尝试次数不能证明新进程是否已启动。
// 等待派发和只读复核均未执行命令，服务则由实例所有者核对，不能按短任务进程号判断。
func (row workflowStepRecord) missingProcessReceipt() bool {
	return row.PID <= 0 && (row.State == "running" || row.State == "unknown")
}

// workflowRecord 属于本机工作台，历史只持有流程标识、版本与结果，不复制程序参数、环境或日志。
type workflowRecord struct {
	ID        string                        `json:"id"`
	Owner     string                        `json:"owner"`
	Flow      string                        `json:"flow"`
	Version   string                        `json:"version"`
	Name      string                        `json:"name"`
	State     string                        `json:"state"`
	Steps     map[string]workflowStepRecord `json:"steps"`
	At        time.Time                     `json:"at"`
	Active    bool                          `json:"active"`
	Finishing bool                          `json:"finishing,omitempty"`
}

// workflowTicket 绑定预检摘要，有效期内也只能消费一次。
type workflowTicket struct {
	digest  string
	expires time.Time
}

// workflowJob 保存取消权与受影响项目，关闭时只等待本模块调度的作业。
type workflowJob struct {
	owner     string
	cancel    context.CancelFunc
	done      chan struct{}
	finishing bool
}

// workflowEngine 保护批准和运行索引。不会跨数据库写入、文件检查、进程等待或消息发布持有互斥锁。
type workflowEngine struct {
	last       map[string]workflowBaseline
	mu         sync.Mutex
	tickets    map[string]workflowTicket
	jobs       map[string]workflowJob
	generation uint64
	paused     bool
	closed     bool
}

// setExecutionEnabled 接收 enabled（bool，项目模块是否启用），无返回值或错误。由模块生命周期锁串行调用。
// 停用仅撤销本机临时批准与在途调度，不修改便携定义、历史记录或其他模块的服务。重新启用不能解除永久关闭。
func (m *Module) setExecutionEnabled(enabled bool) {
	e := &m.workflows
	e.mu.Lock()
	e.paused = !enabled
	if !enabled {
		// 清空票据只能挡住尚未确认的请求。递增代次还会拦住在途预检和已确认但尚未登记的作业。
		e.generation++
		clear(e.tickets)
		for _, job := range e.jobs {
			// 取消通知与登记、收尾决定共用一把锁。已开始收尾的作业不能改判，进程等待交给调度协程。
			if !job.finishing {
				job.cancel()
			}
		}
	}
	e.mu.Unlock()

	// 评审、建单和 CI 共用启用周期。停用先改变周期，使在途外部请求无法沿用旧授权。
	m.reviews.setEnabled(enabled)
	if !enabled {
		// 清理尚未领取的批准，避免恢复后旧票据仍占满容量。已经领取的请求在发出前再次检查周期。
		for _, approvals := range []*actionApprovals{&m.ciApprovals, &m.localCIApprovals} {
			approvals.mu.Lock()
			clear(approvals.pending)
			approvals.mu.Unlock()
		}
	}

	// 和实际启动一样先取项目操作锁，再取批准锁。进程已入册才能越过停用边界，排队中的旧批准一律失效。
	m.opMu.Lock()
	m.repoBatches.setEnabled(enabled)
	a := &m.profilePermits
	a.mu.Lock()
	a.paused = !enabled
	if !enabled {
		a.generation++
		clear(a.entries)
	}
	a.mu.Unlock()
	m.opMu.Unlock()
}

// authorize 接收 plan（重读后的设备计划）、token（预览时为空），返回单次确认值或范围变化错误。
// 文件摘要、全部实际命令版本、复用决定和上次运行身份一并核对，禁止用局部确认启动其他分支。
func (e *workflowEngine) authorize(plan workflowPlan, token string) (string, error) {
	digest, err := partialDigest(plan.owner, plan.id, plan.version, plan.workflowPreview, plan.inputs, plan.outputs, plan.services)
	if err != nil {
		return "", err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return "", errors.New("工作流调度已关闭")
	}
	if e.paused || plan.generation != e.generation {
		return "", errors.New("项目启用状态已变化，请重新预检")
	}
	now := time.Now()
	if e.tickets == nil {
		e.tickets = map[string]workflowTicket{}
	}
	for id, item := range e.tickets {
		if !now.Before(item.expires) {
			delete(e.tickets, id)
		}
	}
	if token == "" {
		if len(e.tickets) >= 128 {
			return "", errors.New("待确认流程过多，请稍后再试")
		}
		token = uuid.NewString()
		e.tickets[token] = workflowTicket{digest, now.Add(3 * time.Minute)}
		return token, nil
	}
	saved, ok := e.tickets[token]
	delete(e.tickets, token)
	if !ok || saved.digest != digest {
		return "", errors.New("流程范围已变化或批准失效，请重新预检")
	}
	// 只记住批准时的版本和步骤摘要。退出宿主后基线清空，历史检查点不自动恢复批准。
	if e.last == nil || len(e.last) >= 256 {
		e.last = map[string]workflowBaseline{}
	}
	e.last[plan.owner+"/"+plan.id] = workflowBaseline{version: plan.version, steps: maps.Clone(plan.inputs)}
	return token, nil
}

// workflowBaseline 只记录上一次明确批准的步骤输入摘要，用于对照流程和引用命令的变化。
type workflowBaseline struct {
	version string
	steps   map[string]string
}

// differences 接收 plan（当前预检），返回发生变化的流程和步骤标签，无错误。锁内只读不可变摘要，不访问文件或数据库。
func (e *workflowEngine) differences(plan workflowPlan) []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	old, ok := e.last[plan.owner+"/"+plan.id]
	if !ok {
		return []string{"本机本次启动后首次确认"}
	}
	var changes []string
	if old.version != plan.version {
		changes = append(changes, "流程定义或前置关系")
	}
	for _, step := range plan.Definition.Steps {
		if old.steps[step.Key] != plan.inputs[step.Key] {
			changes = append(changes, step.Key+" 的命令或本机输入")
		}
	}
	return changes
}

// checkpoint 接收 record（本次全量执行记录），返回编码或持久化错误。每次状态转换单独原子提交，禁止长事务等待外部命令。
// 只有调度协程写同一运行标识，异常退出后只允许创建新的续办记录，不在旧记录上并发覆盖。
func (s *Store) checkpoint(record workflowRecord) error {
	record.At = time.Now().UTC()
	raw, err := json.Marshal(record)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`INSERT INTO projects_workflow_runs(id,project_id,workflow_id,state,payload,updated_at)
 VALUES(?,?,?,?,?,?) ON CONFLICT(id) DO UPDATE SET state=excluded.state,payload=excluded.payload,updated_at=excluded.updated_at`, record.ID, record.Owner, record.Flow, record.State, string(raw), record.At)
	return err
}

// workflowHistory 按 owner（项目）、id（运行）读取一个本机检查点或返回错误。先完成只读查询再对照进程内索引。
// 没有内存句柄的在途记录按中断处理，绝不凭数据库记录向系统发送停止信号。
func (m *Module) workflowHistory(owner, id string) (workflowRecord, error) {
	var record workflowRecord
	var raw []byte
	err := m.st.db.QueryRow("SELECT payload FROM projects_workflow_runs WHERE project_id=? AND id=?", owner, id).Scan(&raw)
	if err != nil || json.Unmarshal(raw, &record) != nil || record.Owner != owner || record.ID != id {
		return record, errors.New("本机运行记录不存在或已损坏")
	}
	m.workflows.mu.Lock()
	job, active := m.workflows.jobs[id]
	record.Active, record.Finishing = active, active && job.finishing
	m.workflows.mu.Unlock()
	if !record.Active && record.State == "running" {
		record.State = "interrupted"
	}
	return record, nil
}

// closeWorkflows 无入参和返回值。停止接受新调度后先取消全部自有作业，给进程组留出正常终止和检查点收尾时间。
func (m *Module) closeWorkflows() {
	e := &m.workflows
	e.mu.Lock()
	e.closed = true
	jobs := make([]workflowJob, 0, len(e.jobs))
	for _, job := range e.jobs {
		jobs = append(jobs, job)
		// 关闭通知与收尾决策共享互斥锁。已选定收尾策略的作业只等待完成，不能再切换为停止服务。
		if !job.finishing {
			job.cancel()
		}
	}
	e.mu.Unlock()
	timer := time.NewTimer(28 * time.Second)
	defer timer.Stop()
	for _, job := range jobs {
		select {
		case <-job.done:
		case <-timer.C:
			return
		}
	}
}

// startWorkflow 接收 plan（已批准的冻结计划），返回新运行标识或冲突错误。
// 所有参与项目在同一操作锁内占用，防止排队空档被回收或解绑。只有首个检查点提交成功才允许启动任何命令。
func (m *Module) startWorkflow(plan workflowPlan) (string, error) {
	record := workflowRecord{ID: uuid.NewString(), Owner: plan.owner, Flow: plan.id, Version: plan.version, Name: plan.Definition.Name, State: "running", Steps: map[string]workflowStepRecord{}}
	projects := map[string]bool{plan.owner: true}
	for _, step := range plan.Definition.Steps {
		project := plan.Choices[step.Key].Project
		projects[project] = true
		row := workflowStepRecord{Key: step.Key, Project: project, State: "pending", Input: plan.inputs[step.Key]}
		// 复用也要排队。批准后到实际轮到该步骤之间可能有其他程序改写文件，不能提前释放后继。
		record.Steps[step.Key] = row
	}
	m.opMu.Lock()
	for id := range projects {
		if m.busy[id] != "" || !m.st.projectVisible(id) {
			m.opMu.Unlock()
			return "", errors.New("参与项目正在操作或已不可见")
		}
	}
	for id := range projects {
		m.busy[id] = "执行工作流"
	}
	m.opMu.Unlock()
	// 无参释放函数仅由申请方调用一次，无返回值。每条退出路径都需释放全部项目，不能只释放流程归属项目。
	release := func() {
		m.opMu.Lock()
		for id := range projects {
			delete(m.busy, id)
		}
		m.opMu.Unlock()
	}
	ctx, cancel := context.WithCancel(context.Background())
	job := workflowJob{owner: plan.owner, cancel: cancel, done: make(chan struct{})}
	engine := &m.workflows
	engine.mu.Lock()
	// 和停用共用登记锁。旧批准即使已经成功消费，也不能在重新启用后登记一个新作业。
	if engine.closed || engine.paused || plan.generation != engine.generation {
		engine.mu.Unlock()
		cancel()
		release()
		return "", errors.New("工作流调度已关闭或项目启用状态已变化，请重新预检")
	}
	if engine.jobs == nil {
		engine.jobs = map[string]workflowJob{}
	}
	engine.jobs[record.ID] = job
	engine.mu.Unlock()
	// 无参收尾函数解除引用并通知关闭等待方，无返回值或异常，不持锁调用外部代码。
	finish := func() {
		cancel()
		release()
		engine.mu.Lock()
		delete(engine.jobs, record.ID)
		engine.mu.Unlock()
		close(job.done)
		m.changed("工作流执行记录已更新")
	}
	if err := m.st.checkpoint(record); err != nil {
		finish()
		return "", err
	}
	// 参数 r（执行记录）只由该协程写入。错误保留在本机检查点，不自动重放未确认结果。
	go func(r workflowRecord) {
		defer finish()
		m.scheduleWorkflow(ctx, cancel, plan, r)
	}(record)
	return record.ID, nil
}

// scheduleWorkflow 接收 ctx、cancel（作业生命周期）、plan（批准内容）及 record（检查点），无返回值。
// 只有调度协程修改状态，工作协程通过消息报告新进程与结果。写入失败立即停止派发，并收回本次仍持有的任务。
func (m *Module) scheduleWorkflow(ctx context.Context, cancel context.CancelFunc, plan workflowPlan, record workflowRecord) {
	flow := plan.Definition
	updates := make(chan workflowStepRecord, flow.Parallel)
	failedWrite, stoppedOnError := false, false
	for {
		states := map[string]string{}
		running := 0
		failed := false
		for key, row := range record.Steps {
			states[key] = row.State
			// 复核只读文件也占并发名额。检查点单独标记，宿主中断后不能把无进程的复核误判成失联命令。
			if row.State == "running" || row.State == "checking" {
				states[key] = "running"
				running++
			}
			if row.State == "error" || row.State == "cancelled" || row.State == "unknown" {
				failed = true
			}
		}
		ready, skip := flow.Next(states, ctx.Err() != nil)
		for _, key := range skip {
			row := record.Steps[key]
			row.State = "skipped"
			row.Message = "依赖未成功或流程已停止"
			record.Steps[key] = row
		}
		for _, step := range flow.Steps {
			if !slices.Contains(ready, step.Key) {
				continue
			}
			row := record.Steps[step.Key]
			row.State = "running"
			if plan.Reuse[step.Key] {
				row.State = "checking"
				row.Message = "正在复核历史输入与产物"
			} else if step.ReadySeconds > 0 {
				// 宿主可能在调用所有者后、取得回执前退出。检查点只保存核对提示，不能持久化停止权。
				row.Message = "正在核对本机服务"
				row.Cleanup = "服务交接未完成，中断后请核对本机实例"
			}
			record.Steps[step.Key] = row
			if err := m.st.checkpoint(record); err != nil {
				row.State = "error"
				row.Message = "检查点写入失败，未启动"
				row.Cleanup = ""
				record.Steps[step.Key] = row
				failedWrite = true
				cancel()
				break
			}
			running++
			// 工作者只取当前前驱的不可变产物摘要，不与调度器并发读取可变检查点。
			parents := map[string]string{}
			for _, key := range step.Needs {
				parents[key] = record.Steps[key].Output
			}
			services := workflowPrerequisites(flow, step.Key, record.Steps)
			go m.executeWorkflowStep(ctx, plan, step, row, parents, services, updates)
		}
		if running == 0 {
			if len(skip) > 0 || len(ready) > 0 {
				continue
			}
			// 收尾策略只决定一次。与取消入口串行，避免已经交回服务后仍向用户报告取消已受理。
			m.workflows.mu.Lock()
			if job, ok := m.workflows.jobs[record.ID]; ok {
				job.finishing = true
				m.workflows.jobs[record.ID] = job
			}
			aborted := ctx.Err() != nil
			m.workflows.mu.Unlock()
			switch {
			case failedWrite:
				record.State = "interrupted"
			case stoppedOnError:
				record.State = "error"
			case aborted:
				record.State = "cancelled"
			case failed:
				record.State = "error"
			default:
				record.State = "success"
			}
			if m.finishWorkflowServices(plan, &record, aborted) {
				record.State = "cleanup_required"
			}
			if err := m.st.checkpoint(record); err != nil {
				m.changed("工作流结果保存失败，请核对本机进程")
			}
			return
		}
		next := <-updates
		durable := next.durable
		next.durable = nil
		record.Steps[next.Key] = next
		// 遇错即停只撤销本次作业的自有进程。保留已完成步骤及所有外部资源，不将失败伪装成手动取消。
		if next.State == "error" || next.State == "cancelled" || next.State == "unknown" {
			for _, step := range flow.Steps {
				if step.Key == next.Key && (flow.Failure == "stop" || step.Stop) && ctx.Err() == nil {
					stoppedOnError = true
					cancel()
				}
			}
		}
		if err := m.st.checkpoint(record); err != nil {
			failedWrite = true
			cancel()
		}
		if durable != nil {
			close(durable)
		}
	}
}

// workflowProcessPresent 接收 pid（本次启动的进程组首进程号），返回仍有成员或无法排除存活的情况，无错误。
// 信号零只核对存活状态，不重新获得对历史进程的控制权。权限不足、PID 重用或组内仍有成员时一律保守处理。
func workflowProcessPresent(pid int) bool {
	return pid <= 0 || syscall.Kill(-pid, 0) != syscall.ESRCH || syscall.Kill(pid, 0) != syscall.ESRCH
}

// executeWorkflowStep 接收 ctx（作业取消）、plan（设备范围）、step（步骤）、row（状态副本）、parents（前驱摘要）、services（服务前驱）和 updates（调度通道）。
// 必须恰好上报一次终态。每轮重新核对成员、定义和文件，只有明确临时失败才按一、二、四秒退避。
func (m *Module) executeWorkflowStep(ctx context.Context, plan workflowPlan, step script.Step, row workflowStepRecord, parents map[string]string, services []workflowServiceRequest, updates chan<- workflowStepRecord) {
	// 无参回调只投递最后状态，无返回值。若预检失败则阻止后继步骤，取消只终止本次实际创建的运行。
	defer func() { updates <- row }()
	row.State = "error"
	row.Cleanup = ""
	for attempt := 1; ; attempt++ {
		if ctx.Err() != nil {
			row.State = "cancelled"
			row.Message = "启动前取消"
			return
		}
		// 首次派发已写入无进程号的启动意图。每次重试同样先清空旧句柄，再等持久化，崩溃时宁可要求核对也不推断已结束。
		if attempt > 1 {
			intent := row
			intent.State, intent.PID, intent.Run, intent.Message = "running", 0, "", "准备重试"
			intent.durable = make(chan struct{})
			updates <- intent
			<-intent.durable
			if ctx.Err() != nil {
				row.State = "cancelled"
				row.Message = "重试前取消"
				return
			}
		}
		flow, err := m.st.workflowVersion(plan.owner, plan.id, plan.version)
		if err != nil {
			row.Message = "工作流版本变化"
			return
		}
		choices, _, err := m.st.resolveWorkflow(plan.owner, flow)
		if err != nil || !maps.Equal(choices, plan.Choices) {
			row.Message = "配置版本或项目归属变化"
			return
		}
		// 排队或退避期间外部程序可能替换上游产物。按批准的原目录重读，缺失或变化不能继续使用旧结果。
		for _, parent := range flow.Steps {
			if expected := parents[parent.Key]; expected != "" {
				digest, err := workflowArtifacts(ctx, plan.Tasks[parent.Key].Dir, parent.Outputs)
				if err != nil || digest != expected || choices[parent.Key] != plan.Choices[parent.Key] {
					row.Message = "前驱配置或产物已变化，请重新核对"
					return
				}
			}
		}
		p, view, command, input, err := m.workflowTask(ctx, choices[step.Key], plan.runtime[step.Key])
		if err != nil || input != row.Input {
			row.Message = "程序、端口、变量或输入发生变化"
			return
		}
		if ctx.Err() != nil {
			row.State = "cancelled"
			row.Message = "启动前取消"
			return
		}
		// 依赖服务可能在排队或重试期间被手动重启，所有传递前驱必须仍是先前就绪的同一实例。
		for _, ref := range services {
			check, finish := context.WithTimeout(ctx, 3*time.Second)
			reply, err := m.callWorkflowService(check, "probe", ref)
			finish()
			if err != nil || reply.State != "ready" {
				row.Message = "前驱服务已不可用或实例已更换"
				return
			}
		}
		if ctx.Err() != nil {
			row.State = "cancelled"
			row.Message = "启动前取消"
			return
		}
		if step.ReadySeconds > 0 {
			if !command.permit.current(view.Dir, view.Executable) {
				row.Message = "服务目录或程序已变化，请重新核对"
				return
			}
			row = m.executeWorkflowService(ctx, step, plan.services[step.Key], row, updates)
			return
		}
		if plan.Reuse[step.Key] {
			// 用户只批准跳过此步，复用依据丢失时不得自动改为启动命令。空摘要代表没有声明产物。
			output, err := workflowArtifacts(ctx, view.Dir, step.Outputs)
			if err != nil || output == "" || output != plan.outputs[step.Key] || !command.permit.current(view.Dir, view.Executable) {
				row.Message = "历史产物或目录已变化，请重新核对续办范围"
				return
			}
			row.State, row.Output, row.Message = "reused", output, "已核对输入与产物"
			return
		}
		// 排队期间产物目录可能被换成符号链接，首次派发和重试均须拒绝继续。
		if _, err := workflowOutputKeys(view.Dir, step.Outputs); err != nil {
			row.Message = "产物路径已变化，请重新核对"
			return
		}
		command.flowOwner = plan.owner
		command.flowContext = ctx
		run, err := m.startScript(p, view.Root, command)
		if err != nil && ctx.Err() != nil {
			row.State = "cancelled"
			row.Message = "启动前取消"
			return
		}
		if err != nil {
			row.Message = "无法启动，请核对设备权限和活动任务"
			return
		}
		row.Attempts, row.Run, row.PID = attempt, run.ID, run.pid
		progress := row
		progress.State = "running"
		progress.Message = "等待命令完成"
		updates <- progress
		select {
		case <-ctx.Done():
			m.stopScript(run.ID)
			<-run.done
		case <-run.done:
		}
		// 进程组首进程退出不等同于全部成员退出。残留进程不得借重试或续办重复启动，也不按已失效句柄强杀。
		if workflowProcessPresent(run.pid) {
			row.State = "unknown"
			row.Message = "主进程已退出，仍无法确认进程组已清理，请人工核对"
			return
		}
		info := run.snapshot()
		row.Message = fmt.Sprintf("退出码 %d", info.ExitCode)
		if info.Status == "success" {
			// 同批其他任务触发停止时仍保留已成功项。只给产物核对独立的短时限，不会因此启动新进程。
			check, finishCheck := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
			digest, err := workflowArtifacts(check, view.Dir, step.Outputs)
			finishCheck()
			if err != nil {
				row.Message = "命令已成功，声明产物未能核实"
				return
			}
			row.Output = digest
			row.State = "success"
			return
		}
		if info.Status == "cancelled" || ctx.Err() != nil {
			row.State = "cancelled"
			row.Message = "已取消本次任务"
			return
		}
		if info.TimedOut {
			row.Message = "步骤超时"
		}
		if !step.Retry(attempt, info.ExitCode, info.Status, info.TimedOut) {
			return
		}
		progress.Message = "临时故障，等待重试"
		updates <- progress
		select {
		case <-ctx.Done():
			row.State = "cancelled"
			row.Message = "退避时取消"
			return
		case <-time.After(time.Second << (attempt - 1)):
		}
	}
}
