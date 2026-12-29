package tasks

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/tp-life/workbench/events"

	deploymodel "dashbord/modules/deploy/model"
	"dashbord/modules/deploy/monitor"
	"dashbord/modules/deploy/records"
	"dashbord/modules/hostkit/model"
	"dashbord/modules/hostkit/sshkit"
)

const (
	maxLogsPerTask   = 4000
	maxRetainedTasks = 40
)

type InitLogEntry struct {
	Timestamp string `json:"timestamp"`
	Message   string `json:"message"`
}

type InitTaskSnapshot struct {
	ID          string         `json:"id"`
	HostID      string         `json:"host_id"`
	HostName    string         `json:"host_name"`
	HostAddr    string         `json:"host_addr"`
	ScriptIDs   []string       `json:"script_ids"`
	ScriptNames []string       `json:"script_names"`
	Status      string         `json:"status"` // running | success | error | cancelled
	Error       string         `json:"error,omitempty"`
	LogCount    int            `json:"log_count"`
	Logs        []InitLogEntry `json:"logs,omitempty"`
	StartedAt   time.Time      `json:"started_at"`
	FinishedAt  *time.Time     `json:"finished_at,omitempty"`
}

type InitTaskEvent struct {
	Type    string            `json:"type"` // snapshot | log | done | error | cancelled
	Task    *InitTaskSnapshot `json:"task,omitempty"`
	Entry   *InitLogEntry     `json:"entry,omitempty"`
	Message string            `json:"message,omitempty"`
}

// InitRunner executes initialization scripts for a single host.
// Can be overridden in unit tests.
type InitRunner func(ctx context.Context, host *deploymodel.Host, scripts []deploymodel.InitScript, customScript string, emit func(msg string)) error

type initTask struct {
	mu          sync.Mutex
	id          string
	hostID      string
	hostName    string
	hostAddr    string
	scriptIDs   []string
	scriptNames []string
	status      string
	errMsg      string
	logs        []InitLogEntry
	startedAt   time.Time
	finishedAt  *time.Time
	cancel      context.CancelFunc
	subs        map[chan InitTaskEvent]struct{}
	bus         *events.Bus
	lastPub     time.Time
}

// progressEvery bounds how often a task's log output is reported to the task tray.
const progressEvery = time.Second

func (t *initTask) trayLocked() events.Task {
	title := t.hostName
	if len(t.scriptNames) > 0 {
		title += " · " + strings.Join(t.scriptNames, "、")
	}
	info := events.Task{
		ID: t.id, Kind: "init", Module: "deploy", Title: title, Status: t.status,
		Link: &events.Link{Module: "deploy", Tab: "init", Ref: t.id}, StartedAt: t.startedAt, FinishedAt: t.finishedAt,
	}
	if t.status != "running" {
		info.Message = t.errMsg
	} else if n := len(t.logs); n > 0 {
		info.Message = t.logs[n-1].Message
	}
	return info
}

// publish sends a task lifecycle event (call without holding t.mu).
func (t *initTask) publish(started bool) {
	if t.bus == nil {
		return
	}
	t.mu.Lock()
	info := t.trayLocked()
	t.mu.Unlock()
	t.bus.Publish(events.TaskEvent(info, started))
}

func (t *initTask) snapshotLocked(includeLogs bool) InitTaskSnapshot {
	snap := InitTaskSnapshot{
		ID:          t.id,
		HostID:      t.hostID,
		HostName:    t.hostName,
		HostAddr:    t.hostAddr,
		ScriptIDs:   append([]string(nil), t.scriptIDs...),
		ScriptNames: append([]string(nil), t.scriptNames...),
		Status:      t.status,
		Error:       t.errMsg,
		LogCount:    len(t.logs),
		StartedAt:   t.startedAt,
	}
	if t.finishedAt != nil {
		ft := *t.finishedAt
		snap.FinishedAt = &ft
	}
	if includeLogs {
		snap.Logs = append([]InitLogEntry(nil), t.logs...)
	}
	return snap
}

func (t *initTask) appendLog(msg string) {
	entry := InitLogEntry{
		Timestamp: time.Now().Format("15:04:05"),
		Message:   msg,
	}
	t.mu.Lock()
	if len(t.logs) >= maxLogsPerTask {
		// Drop oldest 200 lines to bound memory
		t.logs = append(t.logs[200:], entry)
	} else {
		t.logs = append(t.logs, entry)
	}
	t.broadcastLocked(InitTaskEvent{
		Type:  "log",
		Entry: &entry,
	})
	// Scripts can print thousands of lines: report at most one progress update per second.
	report := t.bus != nil && time.Since(t.lastPub) >= progressEvery
	if report {
		t.lastPub = time.Now()
	}
	t.mu.Unlock()
	if report {
		t.publish(false)
	}
}

func (t *initTask) finish(status, errMsg, notice string) {
	now := time.Now().UTC()
	t.mu.Lock()
	t.status = status
	t.errMsg = errMsg
	t.finishedAt = &now
	if notice != "" {
		entry := InitLogEntry{
			Timestamp: time.Now().Format("15:04:05"),
			Message:   notice,
		}
		t.logs = append(t.logs, entry)
	}
	snap := t.snapshotLocked(false)
	evType := "done"
	if status == "error" {
		evType = "error"
	} else if status == "cancelled" {
		evType = "cancelled"
	}
	t.broadcastLocked(InitTaskEvent{
		Type:    evType,
		Task:    &snap,
		Message: notice,
	})
	// Close every subscriber channel so listeners always observe task completion,
	// even when the terminal event above was dropped because a buffer was full.
	for ch := range t.subs {
		close(ch)
	}
	t.subs = make(map[chan InitTaskEvent]struct{})
	t.mu.Unlock()
	t.publish(false)
}

func (t *initTask) broadcastLocked(ev InitTaskEvent) {
	for ch := range t.subs {
		select {
		case ch <- ev:
		default:
			// Slow subscriber; drop incremental frame (full logs remain queryable via REST)
		}
	}
}

// InitManager runs host initialization tasks in detached background goroutines
// so browser tab switches or WebSocket disconnects never interrupt remote execution.
type InitManager struct {
	// 启动时注入，任务运行期间不更换。缺席时只刷新通用状态。
	ProbeComponents monitor.ComponentProbe
	// 串行化检查和登记，避免两个入口同时看到主机空闲。执行和外部连接不持有这把锁。
	submitMu sync.Mutex
	store    records.Records
	runner   InitRunner
	// Events receives task lifecycle events for the task tray; nil disables them.
	Events *events.Bus

	mu    sync.RWMutex
	tasks map[string]*initTask
}

func NewInitManager(st records.Records) *InitManager {
	m := &InitManager{
		store: st,
		tasks: make(map[string]*initTask),
	}
	m.runner = m.defaultRunner
	return m
}

// SetRunner overrides the script runner (intended for tests).
func (m *InitManager) SetRunner(r InitRunner) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.runner = r
}

// Start 接收 hostIDs、scriptIDs（标识列表）以及 customScript（脚本文本），返回任务快照列表或校验、排队错误。
// 先完成全部目标的校验和忙碌检查，避免批量提交只执行了一部分。
func (m *InitManager) Start(hostIDs, scriptIDs []string, customScript string) ([]InitTaskSnapshot, error) {
	if len(hostIDs) == 0 {
		return nil, errors.New("请至少选择一台目标机器")
	}
	customTrim := strings.TrimSpace(customScript)
	if len(scriptIDs) == 0 && customTrim == "" {
		return nil, errors.New("请至少选择一个初始化脚本或填写自定义脚本")
	}

	var scripts []deploymodel.InitScript
	var scriptNames []string
	for _, sid := range scriptIDs {
		sc, err := m.store.GetInitScript(sid)
		if err != nil {
			continue
		}
		scripts = append(scripts, *sc)
		scriptNames = append(scriptNames, sc.Name)
	}
	if len(scripts) == 0 && customTrim == "" {
		return nil, errors.New("所选初始化脚本不存在")
	}
	if customTrim != "" {
		scriptNames = append(scriptNames, "自定义脚本")
	}

	var hosts []*deploymodel.Host
	seenHost := map[string]bool{}
	for _, hid := range hostIDs {
		if seenHost[hid] {
			continue
		}
		seenHost[hid] = true
		h, err := m.store.GetHost(hid)
		if err != nil {
			return nil, fmt.Errorf("未找到目标机器 %s: %w", hid, err)
		}
		for _, sc := range scripts {
			if !model.PlatformMatches(sc.Platforms, h.OSFamily) {
				return nil, fmt.Errorf("脚本「%s」适用于 %s，与机器 %s 的系统（%s）不匹配", sc.Name, sc.Platforms, h.Name, hostOSLabel(h))
			}
		}
		hosts = append(hosts, h)
	}

	m.mu.RLock()
	runner := m.runner
	m.mu.RUnlock()
	scCopy := append([]deploymodel.InitScript(nil), scripts...)
	job := func(ctx context.Context, host *deploymodel.Host, emit func(string)) error {
		return runner(ctx, host, scCopy, customTrim, emit)
	}

	m.submitMu.Lock()
	defer m.submitMu.Unlock()
	if err := m.requireIdle(seenHost); err != nil {
		return nil, err
	}
	out := make([]InitTaskSnapshot, 0, len(hosts))
	for _, host := range hosts {
		out = append(out, m.launch(host, scriptIDs, scriptNames, job, ">>> 全部初始化项执行完成"))
	}
	return out, nil
}

// InitJob is an arbitrary unit of remote work run as a background init task.
type InitJob func(ctx context.Context, host *deploymodel.Host, emit func(msg string)) error

// requireIdle 在提交锁内检查 ids（主机标识集合），任一目标正在执行时返回冲突错误，否则返回 nil。
// 任务状态由各自互斥锁保护，持有任务列表读锁只遍历内存，不等待远端执行。
func (m *InitManager) requireIdle(ids map[string]bool) error {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, t := range m.tasks {
		t.mu.Lock()
		busy := ids[t.hostID] && t.status == "running"
		t.mu.Unlock()
		if busy {
			return errors.New("该机器已有运行中的初始化任务，请等待完成或先中止")
		}
	}
	return nil
}

// StartJob 以 hostID、name（主机标识与任务名）登记 job（任务回调），返回初始快照或校验、忙碌错误。
// 主机读取在提交锁外执行，避免慢查询阻塞其他主机。
func (m *InitManager) StartJob(hostID, name string, job InitJob) (*InitTaskSnapshot, error) {
	if job == nil {
		return nil, errors.New("任务内容为空")
	}
	host, err := m.store.GetHost(hostID)
	if err != nil {
		return nil, fmt.Errorf("未找到目标机器 %s: %w", hostID, err)
	}
	m.submitMu.Lock()
	defer m.submitMu.Unlock()
	if err := m.requireIdle(map[string]bool{host.ID: true}); err != nil {
		return nil, err
	}
	snap := m.launch(host, nil, []string{name}, job, ">>> "+name+" 执行完成")
	return &snap, nil
}

// launch 在提交锁内按 host（主机）、scriptIDs、names（脚本标识和名称列表）、job（回调）、successNotice（成功提示）登记任务。
// 返回初始快照，后台执行错误记入终态。先登记再启动，避免另一提交者错过正在运行的任务。
func (m *InitManager) launch(host *deploymodel.Host, scriptIDs, names []string, job InitJob, successNotice string) InitTaskSnapshot {
	ctx, cancel := context.WithCancel(context.Background())
	t := &initTask{
		id:          uuid.NewString(),
		hostID:      host.ID,
		hostName:    host.Name,
		hostAddr:    host.Host,
		scriptIDs:   append([]string{}, scriptIDs...),
		scriptNames: append([]string(nil), names...),
		status:      "running",
		startedAt:   time.Now().UTC(),
		cancel:      cancel,
		subs:        make(map[chan InitTaskEvent]struct{}),
	}
	t.logs = []InitLogEntry{
		{
			Timestamp: time.Now().Format("15:04:05"),
			Message:   fmt.Sprintf("已创建后台任务，目标机器 %s (%s)，共 %d 项（切换页面不会中断执行）", host.Name, host.Host, len(names)),
		},
	}

	t.bus = m.Events
	m.mu.Lock()
	m.tasks[t.id] = t
	m.pruneFinishedLocked()
	m.mu.Unlock()
	t.publish(true)

	snap := t.snapshotLocked(true)

	go func(task *initTask) {
		defer cancel()
		err := job(ctx, host, task.appendLog)
		if err != nil {
			if errors.Is(err, context.Canceled) || ctx.Err() == context.Canceled {
				task.finish("cancelled", "用户已手动中止任务", "[已中止] 任务已被手动取消")
				return
			}
			task.finish("error", err.Error(), "[ERROR] "+err.Error())
			return
		}
		task.finish("success", "", successNotice)
	}(t)
	return snap
}

func (m *InitManager) defaultRunner(ctx context.Context, host *deploymodel.Host, scripts []deploymodel.InitScript, customScript string, emit func(msg string)) error {
	emit(fmt.Sprintf("正在连接目标机器 %s (%s@%s)...", host.Name, host.Username, host.Host))
	client, err := sshkit.DialContext(ctx, host.Connection(), 15*time.Second)
	if err != nil {
		return err
	}
	defer client.Close()

	for _, sc := range scripts {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		emit("========================================")
		emit("开始执行初始化项: " + sc.Name)
		emit("========================================")
		if _, err := client.RunSudoStream(ctx, sc.Script, emit); err != nil {
			return fmt.Errorf("执行 [%s] 失败: %w", sc.Name, err)
		}
	}

	if customScript != "" {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		emit("========================================")
		emit("开始执行自定义初始化脚本")
		emit("========================================")
		if _, err := client.RunSudoStream(ctx, customScript, emit); err != nil {
			return fmt.Errorf("执行自定义脚本失败: %w", err)
		}
	}

	emit("初始化完成，正在重新探测目标机器组件状态...")
	_, _ = monitor.ProbeHost(ctx, m.store, host.ID, m.ProbeComponents)
	return nil
}

func (m *InitManager) List(includeLogs bool) []InitTaskSnapshot {
	m.mu.RLock()
	list := make([]*initTask, 0, len(m.tasks))
	for _, t := range m.tasks {
		list = append(list, t)
	}
	m.mu.RUnlock()

	out := make([]InitTaskSnapshot, 0, len(list))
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

func (m *InitManager) Get(id string, includeLogs bool) (*InitTaskSnapshot, error) {
	m.mu.RLock()
	t, ok := m.tasks[id]
	m.mu.RUnlock()
	if !ok {
		return nil, model.ErrNotFound
	}
	t.mu.Lock()
	snap := t.snapshotLocked(includeLogs)
	t.mu.Unlock()
	return &snap, nil
}

func (m *InitManager) Cancel(id string) (*InitTaskSnapshot, error) {
	m.mu.RLock()
	t, ok := m.tasks[id]
	m.mu.RUnlock()
	if !ok {
		return nil, model.ErrNotFound
	}
	t.mu.Lock()
	cancel := t.cancel
	status := t.status
	snap := t.snapshotLocked(false)
	t.mu.Unlock()
	if status == "running" && cancel != nil {
		cancel()
	}
	return &snap, nil
}

func (m *InitManager) Delete(id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.tasks[id]
	if !ok {
		return model.ErrNotFound
	}
	t.mu.Lock()
	running := t.status == "running"
	t.mu.Unlock()
	if running {
		return errors.New("运行中的任务无法直接删除，请先中止")
	}
	delete(m.tasks, id)
	return nil
}

func (m *InitManager) ClearFinished() int {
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

func (m *InitManager) Subscribe(id string) (*InitTaskSnapshot, <-chan InitTaskEvent, func(), error) {
	m.mu.RLock()
	t, ok := m.tasks[id]
	m.mu.RUnlock()
	if !ok {
		return nil, nil, nil, model.ErrNotFound
	}

	ch := make(chan InitTaskEvent, 256)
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

func (m *InitManager) pruneFinishedLocked() {
	if len(m.tasks) <= maxRetainedTasks {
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
		if len(m.tasks) <= maxRetainedTasks {
			break
		}
		delete(m.tasks, p.id)
	}
}

func hostOSLabel(h *deploymodel.Host) string {
	switch {
	case h.OSInfo != "":
		return h.OSInfo
	case h.OSFamily != "":
		return h.OSFamily
	default:
		return "未探测，请先测试连接"
	}
}
