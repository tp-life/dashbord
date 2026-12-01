// Package workspace serves the workbench home page: an aggregated summary of every module
// (builtin modules and enabled external tools) and the user's card layout.
package workspace

import (
	"context"
	"encoding/json"
	"net/http"
	"sync"
	"time"

	"dashbord/internal/connector"
	"dashbord/internal/httpx"
	"dashbord/internal/module"
	"dashbord/internal/store"

	"github.com/go-chi/chi/v5"
)

const (
	summaryTimeout = 3 * time.Second
	cacheTTL       = 5 * time.Second
)

// Response is GET /api/workspace/summary.
type Response struct {
	// Summaries holds every visible module (hidden cards included) in layout order.
	Summaries []module.Summary `json:"summaries"`
	Layout    Layout           `json:"layout"`
	// Connectors lists every integration, enabled or not, with attach and runtime state.
	Connectors  []connector.State `json:"connectors"`
	GeneratedAt time.Time         `json:"generated_at"`
}

// Module is the workspace module (kind "system").
type Module struct {
	st       *store.Store
	builtins []module.Module
	conns    *connector.Manager

	mu       sync.Mutex // serialises computation so concurrent requests share one result
	cache    *Response
	cachedAt time.Time
}

// New creates the module. builtins are the first-party modules shown on the workbench in this
// order; conns may be nil.
func New(st *store.Store, conns *connector.Manager, builtins ...module.Module) *Module {
	return &Module{st: st, conns: conns, builtins: builtins}
}

func (w *Module) ID() string   { return "workspace" }
func (w *Module) Close() error { return nil }

func (w *Module) Manifest() module.Manifest {
	return module.Manifest{ID: w.ID(), Title: "工作台", Kind: module.KindSystem, Enabled: true, State: "ok"}
}

func (w *Module) Mount(r chi.Router) {
	r.Get("/workspace/summary", w.handleSummary)
	r.Get("/workspace/layout", w.handleGetLayout)
	r.Put("/workspace/layout", w.handleSaveLayout)
	r.Get("/workspace/sidebar", w.handleGetSidebar)
	r.Put("/workspace/sidebar", w.handleSaveSidebar)
}

// Invalidate drops the cached summary (after layout changes and on activity events).
func (w *Module) Invalidate() {
	w.mu.Lock()
	w.cache = nil
	w.mu.Unlock()
}

// Summary returns the aggregated workbench state, cached for cacheTTL unless fresh is set.
func (w *Module) Summary(ctx context.Context, fresh bool) (*Response, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if !fresh && w.cache != nil && time.Since(w.cachedAt) < cacheTTL {
		return w.cache, nil
	}
	resp, err := w.compute(ctx)
	if err != nil {
		return nil, err
	}
	w.cache, w.cachedAt = resp, time.Now()
	return resp, nil
}

func (w *Module) compute(ctx context.Context) (*Response, error) {
	saved, err := w.st.GetWorkbenchLayout()
	if err != nil {
		return nil, err
	}
	// The aggregate must not depend on the request staying open (results are cached and shared).
	cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), summaryTimeout+time.Second)
	defer cancel()

	builtin := make([]module.Summary, len(w.builtins))
	var conns []connector.State
	var connSums []module.Summary
	var wg sync.WaitGroup
	for i, m := range w.builtins {
		wg.Add(1)
		go func(i int, m module.Module) {
			defer wg.Done()
			builtin[i] = builtinSummary(cctx, m)
		}(i, m)
	}
	if w.conns != nil {
		wg.Add(2)
		go func() { defer wg.Done(); conns = w.conns.States(cctx) }()
		go func() { defer wg.Done(); connSums = w.conns.Summaries(cctx) }()
	}
	wg.Wait()
	if conns == nil {
		conns = []connector.State{}
	}

	all := append(builtin, connSums...)
	byID := make(map[string]module.Summary, len(all))
	visible := make([]string, 0, len(all))
	for _, s := range all {
		byID[s.ModuleID] = s
		visible = append(visible, s.ModuleID)
	}
	layout := Arrange(saved, visible)
	ordered := make([]module.Summary, 0, len(layout.Order))
	for _, id := range layout.Order {
		ordered = append(ordered, normalize(byID[id]))
	}
	return &Response{Summaries: ordered, Layout: layout, Connectors: conns, GeneratedAt: time.Now()}, nil
}

func builtinSummary(ctx context.Context, m module.Module) module.Summary {
	man := module.Describe(m)
	base := module.Summary{ModuleID: m.ID(), Title: man.Title, Kind: module.KindBuiltin, State: module.ToneMuted, UpdatedAt: time.Now()}
	s, ok := m.(module.Summarizer)
	if !ok {
		return base
	}
	sum, err := module.Collect(ctx, summaryTimeout, s)
	if err != nil {
		base.State, base.Error = module.ToneUnknown, err.Error()
		return base
	}
	sum.ModuleID, sum.Title, sum.Kind = m.ID(), man.Title, module.KindBuiltin
	if sum.UpdatedAt.IsZero() {
		sum.UpdatedAt = time.Now()
	}
	return sum
}

// normalize guarantees non-nil slices and the metric limit so the UI can rely on the shape.
func normalize(s module.Summary) module.Summary {
	if s.Metrics == nil {
		s.Metrics = []module.Metric{}
	}
	if len(s.Metrics) > module.MaxMetrics {
		s.Metrics = s.Metrics[:module.MaxMetrics]
	}
	if s.Alerts == nil {
		s.Alerts = []module.Alert{}
	}
	if s.State == "" {
		s.State = module.StateFromAlerts(s.Alerts)
	}
	return s
}

// known returns every module ID that can ever appear on the workbench.
func (w *Module) known() []string {
	ids := make([]string, 0, len(w.builtins)+4)
	for _, m := range w.builtins {
		ids = append(ids, m.ID())
	}
	if w.conns != nil {
		for _, st := range w.conns.Manifests() {
			ids = append(ids, st.ID)
		}
	}
	return ids
}

// visible returns the IDs currently shown: builtin modules then enabled integrations.
func (w *Module) visible() []string {
	ids := make([]string, 0, len(w.builtins)+4)
	for _, m := range w.builtins {
		ids = append(ids, m.ID())
	}
	if w.conns != nil {
		for _, st := range w.conns.Manifests() {
			if st.Enabled {
				ids = append(ids, st.ID)
			}
		}
	}
	return ids
}

// ---------- HTTP ----------

func (w *Module) handleSummary(rw http.ResponseWriter, r *http.Request) {
	resp, err := w.Summary(r.Context(), r.URL.Query().Get("fresh") == "1")
	if err != nil {
		httpx.WriteJSON(rw, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	httpx.WriteJSON(rw, http.StatusOK, resp)
}

func (w *Module) handleGetLayout(rw http.ResponseWriter, r *http.Request) {
	saved, err := w.st.GetWorkbenchLayout()
	if err != nil {
		httpx.WriteJSON(rw, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	httpx.WriteJSON(rw, http.StatusOK, Arrange(saved, w.visible()))
}

func (w *Module) handleSaveLayout(rw http.ResponseWriter, r *http.Request) {
	var edit Layout
	if err := json.NewDecoder(http.MaxBytesReader(rw, r.Body, 64<<10)).Decode(&edit); err != nil {
		httpx.WriteJSON(rw, http.StatusBadRequest, map[string]any{"error": "布局格式不正确"})
		return
	}
	saved, err := w.st.GetWorkbenchLayout()
	if err != nil {
		httpx.WriteJSON(rw, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	visible := w.visible()
	merged := Merge(saved, edit, visible, w.known())
	if err := w.st.SaveWorkbenchLayout(merged); err != nil {
		httpx.WriteJSON(rw, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	w.Invalidate()
	httpx.WriteJSON(rw, http.StatusOK, Arrange(merged, visible))
}

// sidebarOrder is the module rail order (home excluded) of the modules currently shown.
type sidebarOrder struct {
	Order []string `json:"order"`
}

func (w *Module) handleGetSidebar(rw http.ResponseWriter, r *http.Request) {
	saved, err := w.st.GetSidebarOrder()
	if err != nil {
		httpx.WriteJSON(rw, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	httpx.WriteJSON(rw, http.StatusOK, sidebarOrder{Order: Arrange(saved, w.visible()).Order})
}

// handleSaveSidebar stores a new rail order; an empty order restores the default.
func (w *Module) handleSaveSidebar(rw http.ResponseWriter, r *http.Request) {
	var edit sidebarOrder
	if err := json.NewDecoder(http.MaxBytesReader(rw, r.Body, 64<<10)).Decode(&edit); err != nil {
		httpx.WriteJSON(rw, http.StatusBadRequest, map[string]any{"error": "排序格式不正确"})
		return
	}
	saved, err := w.st.GetSidebarOrder()
	if err != nil {
		httpx.WriteJSON(rw, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	visible := w.visible()
	merged := store.WorkbenchLayout{Order: []string{}, Hidden: []string{}}
	if len(edit.Order) > 0 {
		merged = Merge(saved, Layout{Order: edit.Order}, visible, w.known())
	}
	if err := w.st.SaveSidebarOrder(merged); err != nil {
		httpx.WriteJSON(rw, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	httpx.WriteJSON(rw, http.StatusOK, sidebarOrder{Order: Arrange(merged, visible).Order})
}
