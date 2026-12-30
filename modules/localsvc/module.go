// 本机服务负责设备上的进程、采样与可选项目关联。
package localsvc

import (
	"context"
	"log"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/events"
	"github.com/tp-life/workbench/module"
	wbstore "github.com/tp-life/workbench/store"
)

const (
	historyWindow  = time.Hour
	idleAfter      = 2 * time.Minute
	idleSampleRate = 30 * time.Second
)

// Module 持有本机服务仓储和采样缓存，跨模块核对通过宿主总线完成。
type Module struct {
	// 仅在模块注册阶段注入，服务运行期间只读。缺席时仍允许编辑未变更的引用。
	projectBus *broker.Broker
	st         *Store
	r          Runner
	col        *collector
	sup        *supervisor
	cfg        *configManager
	providers  map[string]Provider
	order      []string

	mu             sync.RWMutex
	snaps          map[string]*Snapshot
	hist           map[string][]MetricPoint
	hostInfo       HostInfo
	hostRefreshing atomic.Bool

	sniff      sniffCache
	aboutC     aboutCache
	procReader func(ctx context.Context, pid int32, withOpen bool) (procSnap, bool) // tests only

	discMu    sync.Mutex
	discCache map[string]discEntry

	// Events receives service state changes (activity feed); nil disables them.
	Events *events.Bus

	// building holds the ids of services being rebuilt (one build at a time per service).
	building sync.Map

	sudoMu        sync.Mutex
	sudoCheckedAt time.Time
	sudoNoPass    bool

	lastAccess atomic.Int64
	wake       chan struct{}
	startMu    sync.Mutex
	ctx        context.Context
	cancel     context.CancelFunc
	wg         sync.WaitGroup
}

type discEntry struct {
	at   time.Time
	resp discoverResponse
}

// New creates the module on the host kernel store. dataDir holds pidfiles and process logs
// (e.g. ~/.dashbord/local).
func New(wb *wbstore.Store, dataDir string) (*Module, error) {
	return NewWithStore(NewStore(wb), dataDir)
}

// NewWithStore creates the module with a pre-built *Store.
func NewWithStore(st *Store, dataDir string) (*Module, error) {
	return newModule(st, dataDir, nil)
}

// Store returns the local services store.
func (m *Module) Store() *Store { return m.st }

// Migrations declares the SQLite schema for standalone workbench hosts.
func (m *Module) Migrations() []module.Migration { return Migrations() }

// newModule 接收 st（本机服务仓储）、dataDir（本机数据目录）和 r（可选执行器）。
// 返回模块或进程管理器初始化错误。外部提供执行器时不再额外绑定设备认证。
func newModule(st *Store, dataDir string, r Runner) (*Module, error) {
	if r == nil {
		r = newExecRunner(st.fillSudoInput)
	}
	m := &Module{
		st:        st,
		r:         r,
		col:       newCollector(),
		cfg:       &configManager{r: r},
		snaps:     map[string]*Snapshot{},
		hist:      map[string][]MetricPoint{},
		discCache: map[string]discEntry{},
		wake:      make(chan struct{}, 1),
	}
	sup, err := newSupervisor(filepath.Clean(dataDir), r, st.GetLocalService)
	if err != nil {
		return nil, err
	}
	m.sup = sup
	sup.col = m.col
	sup.failed = m.reportProcessExit
	for _, p := range []Provider{
		newSystemdProvider(r),
		newLaunchdProvider(r),
		newBrewProvider(r),
		newDockerProvider(r),
		&processProvider{sup: sup},
		&attachProvider{r: r, col: m.col, sup: sup},
	} {
		m.register(p)
	}
	return m, nil
}

func (m *Module) register(p Provider) {
	if m.providers == nil {
		m.providers = map[string]Provider{}
	}
	if _, ok := m.providers[p.Kind()]; !ok {
		m.order = append(m.order, p.Kind())
	}
	m.providers[p.Kind()] = p
}

// Start adopts leftover processes, autostarts configured ones and launches the background sampler.
// Implements module.Starter; safe to call more than once.
func (m *Module) Start() {
	m.startMu.Lock()
	if m.cancel != nil {
		m.startMu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	m.ctx, m.cancel = ctx, cancel
	m.startMu.Unlock()
	if list, err := m.st.ListLocalServices(); err == nil {
		m.sup.Adopt(list)
	} else {
		log.Printf("[local] 读取本机服务失败: %v", err)
	}
	m.wg.Add(1)
	go m.samplerLoop(ctx)
}

func (m *Module) ID() string { return "local" }

func (m *Module) Close() error {
	m.startMu.Lock()
	cancel := m.cancel
	m.startMu.Unlock()
	if cancel != nil {
		cancel()
	}
	m.wg.Wait()
	m.sup.Shutdown()
	return nil
}

func (m *Module) provider(kind string) (Provider, bool) {
	p, ok := m.providers[kind]
	return p, ok
}

// touch records UI activity; coming back from idle wakes the sampler at once instead of waiting
// out the slow idle interval.
func (m *Module) touch() {
	prev := m.lastAccess.Swap(time.Now().UnixMilli())
	if time.Since(time.UnixMilli(prev)) > idleAfter {
		m.kick()
	}
}

func (m *Module) kick() {
	select {
	case m.wake <- struct{}{}:
	default:
	}
}

func (m *Module) interval() time.Duration {
	if time.Since(time.UnixMilli(m.lastAccess.Load())) > idleAfter {
		return idleSampleRate
	}
	sec := DefaultLocalSampleSeconds
	if ls, err := m.st.GetLocalSettings(); err == nil && ls.SampleSeconds > 0 {
		sec = ls.SampleSeconds
	}
	return time.Duration(sec) * time.Second
}

func (m *Module) samplerLoop(ctx context.Context) {
	defer m.wg.Done()
	m.sampleAll(ctx)
	for {
		timer := time.NewTimer(m.interval())
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-m.wake:
			timer.Stop()
		case <-timer.C:
		}
		m.sampleAll(ctx)
	}
}

func (m *Module) sampleAll(ctx context.Context) {
	list, err := m.st.ListLocalServices()
	if err != nil {
		return
	}
	idle := time.Since(time.UnixMilli(m.lastAccess.Load())) > idleAfter
	if len(list) == 0 && idle {
		// Nothing to watch and nobody is viewing the Local page: skip host metrics and full PID scan.
		m.mu.Lock()
		clear(m.snaps)
		clear(m.hist)
		m.mu.Unlock()
		m.col.prune(5 * time.Minute)
		return
	}

	var (
		tableOnce sync.Once
		table     *procTable
	)
	getTable := func() *procTable {
		tableOnce.Do(func() { table = m.col.table(ctx) })
		return table
	}

	if len(list) > 0 {
		sem := make(chan struct{}, 8)
		var wg sync.WaitGroup
		for i := range list {
			svc := list[i]
			wg.Add(1)
			sem <- struct{}{}
			go func() {
				defer wg.Done()
				defer func() { <-sem }()
				m.sampleOneWithTable(ctx, &svc, getTable)
			}()
		}
		wg.Wait()
	}

	live := map[string]bool{}
	for _, s := range list {
		live[s.ID] = true
	}
	hi := m.col.hostInfo(ctx)
	m.mu.Lock()
	for id := range m.snaps {
		if !live[id] {
			delete(m.snaps, id)
			delete(m.hist, id)
		}
	}
	m.hostInfo = hi
	m.mu.Unlock()
	m.col.prune(5 * time.Minute)
}

// sampleOne refreshes status + usage of one service and records a history point.
func (m *Module) sampleOne(ctx context.Context, svc *LocalService, table *procTable) *Snapshot {
	return m.sampleOneWithTable(ctx, svc, func() *procTable {
		if table != nil {
			return table
		}
		return m.col.table(ctx)
	})
}

func (m *Module) sampleOneWithTable(ctx context.Context, svc *LocalService, getTable func() *procTable) *Snapshot {
	snap := &Snapshot{LocalService: *svc, CheckedAt: time.Now(), Usage: Usage{Ports: []int{}}}
	p, ok := m.provider(svc.Kind)
	switch {
	case !ok:
		snap.Status = Status{State: StateUnknown, Error: "未知的服务类型"}
	case !p.Available():
		snap.Status = Status{State: StateUnknown, Error: "当前系统不支持该类型（" + svc.Kind + "）"}
	default:
		sctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		st, err := p.Status(sctx, svc)
		cancel()
		if err != nil {
			snap.Status = Status{State: StateUnknown, Error: err.Error()}
		} else {
			snap.Status = *st
		}
	}
	if len(snap.Status.PIDs) > 0 {
		pids := getTable().expand(snap.Status.PIDs)
		snap.Usage = m.col.usage(ctx, pids)
	}
	m.mu.Lock()
	prev := m.snaps[svc.ID]
	m.snaps[svc.ID] = snap
	h := append(m.hist[svc.ID], MetricPoint{T: snap.CheckedAt.UnixMilli(), CPU: snap.Usage.CPU, RSS: snap.Usage.RSS})
	cutoff := time.Now().Add(-historyWindow).UnixMilli()
	i := 0
	for i < len(h) && h[i].T < cutoff {
		i++
	}
	m.hist[svc.ID] = h[i:]
	m.mu.Unlock()
	// 受管进程退出由监督器即时通知，采样只补充其他服务类型及后续恢复状态。
	if prev != nil && !(snap.Status.State == StateFailed && (svc.Kind == LocalKindProcess || svc.Kind == LocalKindAttach && svc.Spec.Command != "")) {
		m.publishStateChange(svc, prev.Status.State, snap.Status)
	}
	return snap
}

func (m *Module) snapshots(ctx context.Context) ([]Snapshot, error) {
	list, err := m.st.ListLocalServices()
	if err != nil {
		return nil, err
	}
	out := make([]Snapshot, 0, len(list))
	var missing []int
	m.mu.RLock()
	for i, svc := range list {
		if s, ok := m.snaps[svc.ID]; ok {
			cp := *s
			cp.LocalService = svc // reflect edits immediately
			out = append(out, cp)
		} else {
			out = append(out, Snapshot{})
			missing = append(missing, i)
		}
	}
	m.mu.RUnlock()
	if len(missing) > 0 {
		table := m.col.table(ctx)
		for _, i := range missing {
			out[i] = *m.sampleOne(ctx, &list[i], table)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].GroupName != out[j].GroupName {
			return out[i].GroupName < out[j].GroupName
		}
		if out[i].SortOrder != out[j].SortOrder {
			return out[i].SortOrder < out[j].SortOrder
		}
		return out[i].Name < out[j].Name
	})
	return out, nil
}

func (m *Module) history(id string) []MetricPoint {
	m.mu.RLock()
	defer m.mu.RUnlock()
	h := m.hist[id]
	out := make([]MetricPoint, len(h))
	copy(out, h)
	return out
}

func (m *Module) host(ctx context.Context) HostInfo {
	m.mu.RLock()
	hi := m.hostInfo
	m.mu.RUnlock()
	if !hi.SampledAt.IsZero() {
		age := time.Since(hi.SampledAt)
		if age <= 15*time.Second {
			return hi
		}
		if age <= 2*time.Minute {
			if m.hostRefreshing.CompareAndSwap(false, true) {
				go func() {
					defer m.hostRefreshing.Store(false)
					bgCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
					defer cancel()
					fresh := m.col.hostInfo(bgCtx)
					m.mu.Lock()
					m.hostInfo = fresh
					m.mu.Unlock()
				}()
			}
			return hi
		}
	}
	hi = m.col.hostInfo(ctx)
	m.mu.Lock()
	m.hostInfo = hi
	m.mu.Unlock()
	return hi
}

const sudoCheckTTL = 60 * time.Second

func (m *Module) invalidateSudoCache() {
	m.sudoMu.Lock()
	m.sudoCheckedAt = time.Time{}
	m.sudoMu.Unlock()
}

func (m *Module) sudoInfo(ctx context.Context) map[string]any {
	root := os.Geteuid() == 0
	passwordless := false
	if !root && m.r.LookPath("sudo") {
		m.sudoMu.Lock()
		fresh := !m.sudoCheckedAt.IsZero() && time.Since(m.sudoCheckedAt) < sudoCheckTTL
		cached := m.sudoNoPass
		m.sudoMu.Unlock()
		if fresh {
			passwordless = cached
		} else {
			cctx, cancel := context.WithTimeout(ctx, 3*time.Second)
			_, err := m.r.Run(cctx, Cmd{Name: "sudo", Args: []string{"-n", "true"}})
			cancel()
			passwordless = err == nil
			m.sudoMu.Lock()
			m.sudoNoPass = passwordless
			m.sudoCheckedAt = time.Now()
			m.sudoMu.Unlock()
		}
	}
	stored := false
	if ls, err := m.st.GetLocalSettings(); err == nil {
		stored = ls.HasSudoPassword
	}
	return map[string]any{"root": root, "passwordless": passwordless, "stored_password": stored}
}

// reportProcessExit 发布两次采样之间也可能发生的短暂异常退出。
// 参数 svc 为服务指针，message 为退出说明。无返回值，未配置事件总线时静默跳过。
func (m *Module) reportProcessExit(svc *LocalService, message string) {
	m.publishStateChange(svc, StateRunning, Status{State: StateFailed, Error: message})
}
