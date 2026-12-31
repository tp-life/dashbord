package connector

import (
	"context"
	"sync"
	"time"

	wbconnector "github.com/tp-life/workbench/connector"
	"github.com/tp-life/workbench/module"
)

// Runtime states and types (github.com/tp-life/workbench/connector).
const (
	RuntimeRunning      = wbconnector.RuntimeRunning
	RuntimeStopped      = wbconnector.RuntimeStopped
	RuntimeFailed       = wbconnector.RuntimeFailed
	RuntimeNotInstalled = wbconnector.RuntimeNotInstalled
	RuntimeUnknown      = wbconnector.RuntimeUnknown
)

type (
	ServiceRuntime = wbconnector.ServiceRuntime
	Runtime        = wbconnector.Runtime
	RuntimeProbe   = wbconnector.RuntimeProbe
)

// Summarizer is optionally implemented by integrations that provide a workbench summary.
// It is only called while the integration is enabled and its last health check succeeded.
type Summarizer = module.Summarizer

// State is the two-dimensional view of one integration: attached (enabled + health) × runtime.
type State struct {
	ID      string  `json:"id"`
	Title   string  `json:"title"`
	Enabled bool    `json:"enabled"`
	Health  Status  `json:"health"`
	Runtime Runtime `json:"runtime"`
}

const (
	probeTimeout    = 3 * time.Second
	summaryTimeout  = 3 * time.Second
	runtimeFreshTTL = 30 * time.Second
	runtimeStaleTTL = 3 * time.Minute
)

type runtimeCacheEntry struct {
	val        Runtime
	at         time.Time
	gen        uint64
	refreshing bool
}

// SetRuntimeProbe installs the local service probe; without one, runtime state is unknown.
func (m *Manager) SetRuntimeProbe(p RuntimeProbe) {
	m.mu.Lock()
	m.probe = p
	m.mu.Unlock()
	m.invalidateAllRuntime()
}

func (m *Manager) invalidateRuntime(id string) {
	m.rtMu.Lock()
	if m.rtCache == nil {
		m.rtCache = map[string]*runtimeCacheEntry{}
	}
	if ent, ok := m.rtCache[id]; ok {
		ent.at = time.Time{}
		ent.gen++
		ent.refreshing = false
	}
	m.rtMu.Unlock()
}

func (m *Manager) invalidateAllRuntime() {
	m.rtMu.Lock()
	for _, ent := range m.rtCache {
		ent.at = time.Time{}
		ent.gen++
		ent.refreshing = false
	}
	m.rtMu.Unlock()
}

func (m *Manager) storeRuntime(id string, gen uint64, rt Runtime) {
	m.rtMu.Lock()
	if m.rtCache == nil {
		m.rtCache = map[string]*runtimeCacheEntry{}
	}
	ent, ok := m.rtCache[id]
	if !ok {
		ent = &runtimeCacheEntry{}
		m.rtCache[id] = ent
	}
	if ent.gen == gen {
		ent.val = rt
		ent.at = time.Now()
		ent.refreshing = false
	}
	m.rtMu.Unlock()
}

func (m *Manager) warmRuntime(id string) {
	m.mu.RLock()
	hasProbe := m.probe != nil
	m.mu.RUnlock()
	if !hasProbe {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), probeTimeout+time.Second)
	defer cancel()
	_ = m.cachedRuntime(ctx, id)
}

// cachedRuntime serves Runtime from a short-TTL stale-while-revalidate cache so /api/workspace/summary
// does not block on synchronous launchctl/systemd service probing.
func (m *Manager) cachedRuntime(ctx context.Context, id string) Runtime {
	m.mu.RLock()
	hasProbe := m.probe != nil
	m.mu.RUnlock()
	if !hasProbe {
		return m.probeRuntime(ctx, id)
	}

	m.rtMu.Lock()
	if m.rtCache == nil {
		m.rtCache = map[string]*runtimeCacheEntry{}
	}
	ent, ok := m.rtCache[id]
	if !ok {
		ent = &runtimeCacheEntry{}
		m.rtCache[id] = ent
	}
	gen := ent.gen
	if !ent.at.IsZero() {
		age := time.Since(ent.at)
		if age < runtimeFreshTTL {
			val := ent.val
			m.rtMu.Unlock()
			return val
		}
		if age < runtimeStaleTTL {
			val := ent.val
			shouldRefresh := !ent.refreshing
			if shouldRefresh {
				ent.refreshing = true
			}
			m.rtMu.Unlock()
			if shouldRefresh {
				go func() {
					bgCtx, cancel := context.WithTimeout(context.Background(), probeTimeout+time.Second)
					defer cancel()
					rt := m.probeRuntime(bgCtx, id)
					m.storeRuntime(id, gen, rt)
				}()
			}
			return val
		}
	}
	m.rtMu.Unlock()

	rt := m.probeRuntime(ctx, id)
	m.storeRuntime(id, gen, rt)
	return rt
}

// Runtime probes the declared services of integration id immediately and refreshes the cache.
func (m *Manager) Runtime(ctx context.Context, id string) Runtime {
	m.rtMu.Lock()
	var gen uint64
	if m.rtCache != nil {
		if ent, ok := m.rtCache[id]; ok {
			gen = ent.gen
		}
	}
	m.rtMu.Unlock()
	rt := m.probeRuntime(ctx, id)
	m.storeRuntime(id, gen, rt)
	return rt
}

func (m *Manager) probeRuntime(ctx context.Context, id string) Runtime {
	in, ok := m.byID[id]
	if !ok {
		return Runtime{State: RuntimeUnknown, Services: []ServiceRuntime{}}
	}
	m.mu.RLock()
	probe := m.probe
	m.mu.RUnlock()
	refs := in.Spec().Services
	out := make([]ServiceRuntime, len(refs))
	var wg sync.WaitGroup
	for i, ref := range refs {
		if probe == nil {
			out[i] = ServiceRuntime{ServiceRef: ref, State: RuntimeUnknown}
			continue
		}
		wg.Add(1)
		go func(i int, ref ServiceRef) {
			defer wg.Done()
			pctx, cancel := context.WithTimeout(ctx, probeTimeout)
			defer cancel()
			sr := probe(pctx, ref)
			sr.ServiceRef = ref
			if sr.State == "" {
				sr.State = RuntimeUnknown
			}
			out[i] = sr
		}(i, ref)
	}
	wg.Wait()
	if len(out) == 1 && out[0].State != RuntimeRunning && m.Enabled(id) {
		// The tool answered its health check just now, so its process is up even though the
		// service manager says otherwise (e.g. it was started outside launchd/systemd and the
		// registered job exited to make way for it). Report what the tool itself shows.
		if h := m.Status(id); h.State == StateOK && time.Since(h.CheckedAt) < healthFreshness {
			out[0].State = RuntimeRunning
			out[0].Message = "接口正常响应，但进程不在该系统服务的托管下（例如手动启动）；可点「重启」交回系统服务托管"
		}
	}
	return Runtime{State: combineRuntime(out), Services: out}
}

// healthFreshness is how recent a successful health check must be to vouch for a running tool.
const healthFreshness = 2 * time.Minute

func combineRuntime(svcs []ServiceRuntime) string { return wbconnector.CombineRuntime(svcs) }

// States reports every integration (enabled or not) with health and runtime, using cached
// stale-while-revalidate runtime probes so home summaries stay fast.
func (m *Manager) States(ctx context.Context) []State {
	out := make([]State, len(m.integ))
	var wg sync.WaitGroup
	for i, in := range m.integ {
		out[i] = State{ID: in.ID(), Title: in.Spec().Title, Enabled: m.Enabled(in.ID()), Health: m.Status(in.ID())}
		wg.Add(1)
		go func(i int, id string) {
			defer wg.Done()
			out[i].Runtime = m.cachedRuntime(ctx, id)
		}(i, in.ID())
	}
	wg.Wait()
	return out
}

// Summaries returns one workbench summary per enabled integration. Integrations that are not
// healthy (or do not implement Summarizer) get a summary derived from their health check; calls
// are bounded by ctx.
func (m *Manager) Summaries(ctx context.Context) []module.Summary {
	var enabled []Integration
	for _, in := range m.integ {
		if m.Enabled(in.ID()) {
			enabled = append(enabled, in)
		}
	}
	out := make([]module.Summary, len(enabled))
	var wg sync.WaitGroup
	for i, in := range enabled {
		wg.Add(1)
		go func(i int, in Integration) {
			defer wg.Done()
			out[i] = m.summaryOf(ctx, in)
		}(i, in)
	}
	wg.Wait()
	return out
}

func (m *Manager) summaryOf(ctx context.Context, in Integration) module.Summary {
	spec := in.Spec()
	health := m.Status(in.ID())
	base := module.Summary{ModuleID: in.ID(), Title: spec.Title, Kind: module.KindConnector, Metrics: []module.Metric{}, Alerts: []module.Alert{}, UpdatedAt: time.Now()}
	switch health.State {
	case StateError:
		base.State = module.ToneError
		base.Headline = "连接失败"
		base.Alerts = append(base.Alerts, module.Alert{
			ID: in.ID() + ".health", Severity: module.ToneError, Title: spec.Title + " 连接失败", Detail: health.Message,
			Link: &module.Link{Module: in.ID()},
		})
		return base
	case StateUnknown, "":
		base.State = module.ToneUnknown
		base.Headline = "正在检测连接…"
		return base
	}
	s, ok := in.(Summarizer)
	if !ok {
		base.State = module.ToneOK
		base.Headline = "已连接"
		if health.Version != "" {
			base.Headline += " · " + health.Version
		}
		return base
	}
	sum, err := module.Collect(ctx, summaryTimeout, s)
	if err != nil {
		base.State = module.ToneUnknown
		base.Error = err.Error()
		return base
	}
	sum.ModuleID, sum.Title, sum.Kind = in.ID(), spec.Title, module.KindConnector
	if sum.UpdatedAt.IsZero() {
		sum.UpdatedAt = time.Now()
	}
	return sum
}
