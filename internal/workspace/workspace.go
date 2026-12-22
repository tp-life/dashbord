// Package workspace serves the workbench home page: an aggregated summary of every module
// (builtin modules and enabled external tools), GitHub Trending feeds, and the user's home layout.
package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sync"
	"time"

	"dashbord/internal/ai"
	"dashbord/internal/connector"
	"dashbord/internal/httpx"
	"github.com/tp-life/workbench/module"
	"dashbord/internal/store"

	"github.com/go-chi/chi/v5"
	wbworkspace "github.com/tp-life/workbench/workspace"
)

const (
	summaryTimeout = 3 * time.Second
	cacheTTL       = 5 * time.Second

	// ConnectorsSlot marks where enabled external-tool cards sit in SetHomeOrder by default.
	ConnectorsSlot = wbworkspace.ConnectorsSlot
)

// Response is GET /api/workspace/summary.
type Response struct {
	// Summaries holds every visible module (hidden cards included) in layout order.
	Summaries []module.Summary `json:"summaries"`
	Layout    Layout           `json:"layout"`
	// Connectors lists every integration, enabled or not, with attach and runtime state.
	Blocks      []module.HomeBlockSpec `json:"blocks,omitempty"`
	Connectors  []connector.State      `json:"connectors"`
	GeneratedAt time.Time              `json:"generated_at"`
}

// Module is the workspace module (kind "system").
type Module struct {
	st          *store.Store
	builtins    []module.Module
	conns       *connector.Manager
	homeOrder     []string
	defaultSide   []string
	leadBlocks    []string
	declaredSpecs []module.HomeBlockSpec

	// Optional overrides for GitHub Trending fetching (proxy fallback and test injection).
	TrendingURL    string
	TrendingClient *http.Client
	ProxyResolver  func(ctx context.Context) (string, error)
	trending       trendingFetcher

	// Weekly review collaborators & scheduler state.
	AI          *ai.Service
	WeeklyNotes WeeklyNoteSink
	Now         func() time.Time
	weeklyMu    sync.Mutex
	weeklyStop  chan struct{}
	weeklyDone  chan struct{}

	// PluginWidgets returns the home block IDs ("plugin:<id>:<widget>") of enabled, installed
	// frontend plugins; PluginPages the rail IDs ("plugin:<id>") of plugins with a page.
	PluginWidgets func() []string
	PluginPages   func() []string

	// FeatureEnabled reports whether a feature ID is enabled on this device (nil = all enabled).
	FeatureEnabled func(id string) bool
	// BlockFeature maps a module or home-widget ID (e.g. "market-cn", "deploy") to its owning
	// feature ID (e.g. "market", "projects") so disabled features are skipped cleanly while
	// keeping their saved layout slots.
	BlockFeature map[string]string

	mu       sync.Mutex // serialises computation so concurrent requests share one result
	cache    *Response
	cachedAt time.Time
}

// New creates the module. builtins are the first-party modules shown on the workbench in this
// order; conns may be nil.
func New(st *store.Store, conns *connector.Manager, builtins ...module.Module) *Module {
	m := &Module{st: st, conns: conns, builtins: builtins}
	for _, b := range builtins {
		if _, ok := b.(module.HomeContributor); ok {
			m.AssembleHome(nil)
			break
		}
	}
	return m
}

// SetHomeOrder defines the default order of blocks on the workbench home page, including
// home-only widgets (such as "alerts", "github-trending", "tasks", "activity") alongside module IDs
// and ConnectorsSlot.
func (w *Module) SetHomeOrder(ids ...string) {
	w.homeOrder = append([]string(nil), ids...)
}

// SetLeadBlocks names home blocks that belong at the very top. A saved layout from before such a
// block existed gets it prepended (instead of appended at the bottom, as Arrange does for other new
// blocks); once the layout is saved with the block in it, the user's placement and hiding win.
func (w *Module) SetLeadBlocks(ids ...string) {
	w.leadBlocks = append([]string(nil), ids...)
}

// SetDefaultSide defines which blocks sit in the right 1/4 vertical rail by default when the user
// has not saved a custom layout yet (or after resetting to default).
func (w *Module) SetDefaultSide(ids ...string) {
	w.defaultSide = append([]string(nil), ids...)
}

func (w *Module) ID() string { return "workspace" }
func (w *Module) Close() error {
	w.stopWeeklyScheduler()
	return nil
}

func (w *Module) Manifest() module.Manifest {
	return module.Manifest{ID: w.ID(), Title: "工作台", Kind: module.KindSystem, Enabled: true, State: "ok"}
}

func (w *Module) Mount(r chi.Router) {
	r.Get("/workspace/summary", w.handleSummary)
	r.Get("/workspace/layout", w.handleGetLayout)
	r.Put("/workspace/layout", w.handleSaveLayout)
	r.Get("/workspace/sidebar", w.handleGetSidebar)
	r.Put("/workspace/sidebar", w.handleSaveSidebar)
	r.Get("/workspace/github-trending", w.handleGitHubTrending)
	w.mountWeekly(r)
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

func (w *Module) blockEnabled(id string) bool {
	if w.FeatureEnabled == nil {
		return true
	}
	fid := id
	if w.BlockFeature != nil {
		if mapped, ok := w.BlockFeature[id]; ok && mapped != "" {
			fid = mapped
		}
	}
	return w.FeatureEnabled(fid)
}

func (w *Module) compute(ctx context.Context) (*Response, error) {
	saved, err := w.st.GetWorkbenchLayout()
	if err != nil {
		return nil, err
	}
	// The aggregate must not depend on the request staying open (results are cached and shared).
	cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), summaryTimeout+time.Second)
	defer cancel()

	enabledBuiltins := make([]module.Module, 0, len(w.builtins))
	for _, m := range w.builtins {
		if w.blockEnabled(m.ID()) {
			enabledBuiltins = append(enabledBuiltins, m)
		}
	}
	builtin := make([]module.Summary, len(enabledBuiltins))
	var conns []connector.State
	var connSums []module.Summary
	var wg sync.WaitGroup
	for i, m := range enabledBuiltins {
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
	visMods := make([]string, 0, len(all))
	for _, s := range all {
		byID[s.ModuleID] = s
		visMods = append(visMods, s.ModuleID)
	}
	visHome := w.withPluginWidgets(w.expandHome(visMods, extractConnectorIDs(connSums), true))
	layout := Arrange(w.upgradeLegacySaved(saved, visHome), visHome)
	ordered := make([]module.Summary, 0, len(all))
	seenMod := make(map[string]bool, len(all))
	for _, id := range layout.Order {
		if s, ok := byID[id]; ok && !seenMod[id] {
			seenMod[id] = true
			ordered = append(ordered, normalize(s))
		}
	}
	for _, id := range visMods {
		if !seenMod[id] {
			seenMod[id] = true
			ordered = append(ordered, normalize(byID[id]))
		}
	}
	return &Response{Summaries: ordered, Blocks: w.visibleBlockSpecs(), Layout: layout, Connectors: conns, GeneratedAt: time.Now()}, nil
}

func extractConnectorIDs(sums []module.Summary) []string {
	out := make([]string, 0, len(sums))
	for _, s := range sums {
		out = append(out, s.ModuleID)
	}
	return out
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

// knownModules returns every module ID that can ever appear in the module rail or summaries.
func (w *Module) knownModules() []string {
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

func (w *Module) withPluginWidgets(ids []string) []string {
	if w.PluginWidgets == nil {
		return ids
	}
	return append(ids, w.PluginWidgets()...)
}

// visibleModules returns the module IDs currently shown: builtin modules, enabled integrations,
// then plugin pages.
func (w *Module) visibleModules() []string {
	ids := w.visibleBuiltinAndConnectors()
	if w.PluginPages != nil {
		ids = append(ids, w.PluginPages()...)
	}
	return ids
}

func (w *Module) visibleBuiltinAndConnectors() []string {
	ids := make([]string, 0, len(w.builtins)+4)
	for _, m := range w.builtins {
		if w.blockEnabled(m.ID()) {
			ids = append(ids, m.ID())
		}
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

func (w *Module) connectorIDs(enabledOnly bool) []string {
	if w.conns == nil {
		return nil
	}
	var ids []string
	for _, st := range w.conns.Manifests() {
		if !enabledOnly || st.Enabled {
			ids = append(ids, st.ID)
		}
	}
	return ids
}

// expandHome produces the default home block list from homeOrder (or falls back to modIDs when
// SetHomeOrder was not called). When filterWidgets is true, non-module widgets belonging to a
// disabled feature are omitted.
func (w *Module) expandHome(modIDs, connIDs []string, filterWidgets bool) []string {
	if len(w.homeOrder) == 0 {
		return modIDs
	}
	modSet := set(modIDs)
	allKnownMods := set(w.knownModules())
	out := make([]string, 0, len(w.homeOrder)+len(connIDs))
	seen := map[string]bool{}
	add := func(id string) {
		if id != "" && !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	for _, id := range w.homeOrder {
		if id == ConnectorsSlot {
			for _, cid := range connIDs {
				if modSet[cid] {
					add(cid)
				}
			}
			continue
		}
		if allKnownMods[id] {
			if modSet[id] {
				add(id)
			}
			continue
		}
		// Non-module home widget (e.g. alerts, github-trending, tasks, activity, market-cn, hot-rising).
		if !filterWidgets || w.blockEnabled(id) {
			add(id)
		}
	}
	replacedByContributor := map[string]bool{}
	for _, b := range w.builtins {
		if hc, ok := b.(module.HomeContributor); ok {
			blocks := hc.HomeBlocks()
			if len(blocks) > 0 {
				hasSelf := false
				for _, sp := range blocks {
					if sp.ID == b.ID() {
						hasSelf = true
						break
					}
				}
				if !hasSelf {
					replacedByContributor[b.ID()] = true
				}
			}
		}
	}
	for _, id := range modIDs {
		if replacedByContributor[id] {
			continue
		}
		add(id)
	}
	return out
}

func (w *Module) visibleHome() []string {
	return w.withPluginWidgets(w.expandHome(w.visibleBuiltinAndConnectors(), w.connectorIDs(true), true))
}

func (w *Module) knownHome() []string {
	return w.expandHome(w.knownModules(), w.connectorIDs(false), false)
}

// upgradeLegacySaved adapts an unsaved or pre-widget saved layout so default right-sidebar blocks
// and newly introduced home blocks land in their natural slots rather than all being appended at
// the bottom. Once saved by the unified layout editor, at least one home-only block is present in
// saved.Order and saved is returned untouched (preserving even an intentionally empty right rail).
func (w *Module) upgradeLegacySaved(saved store.WorkbenchLayout, defaultHome []string) store.WorkbenchLayout {
	return w.placeLeadBlocks(w.upgradeLegacyOrder(saved, defaultHome))
}

// placeLeadBlocks prepends lead blocks (SetLeadBlocks) that a non-empty saved order does not mention.
func (w *Module) placeLeadBlocks(saved store.WorkbenchLayout) store.WorkbenchLayout {
	if len(saved.Order) == 0 || len(w.leadBlocks) == 0 {
		return saved
	}
	var missing []string
	for _, id := range w.leadBlocks {
		if !contains(saved.Order, id) {
			missing = append(missing, id)
		}
	}
	if len(missing) == 0 {
		return saved
	}
	out := saved
	out.Order = append(missing, saved.Order...)
	return out
}

func (w *Module) upgradeLegacyOrder(saved store.WorkbenchLayout, defaultHome []string) store.WorkbenchLayout {
	if len(saved.Order) == 0 {
		if len(w.defaultSide) == 0 || len(saved.Side) > 0 {
			return saved
		}
		out := saved
		out.Side = append([]string(nil), w.defaultSide...)
		return out
	}
	if len(w.homeOrder) == 0 {
		return saved
	}
	knownMods := set(w.knownModules())
	var homeOnly []string
	for _, id := range w.homeOrder {
		if id != ConnectorsSlot && !knownMods[id] {
			homeOnly = append(homeOnly, id)
		}
	}
	if len(homeOnly) == 0 {
		return saved
	}
	for _, id := range saved.Order {
		if contains(homeOnly, id) {
			return saved
		}
	}
	// Legacy layout: preserve the user's relative order of non-fixed module cards while keeping
	// home widgets in their default positions.
	fixedWidgets := map[string]bool{"schedule": true, "notes": true, "rss": true}
	for _, id := range homeOnly {
		fixedWidgets[id] = true
	}
	var userCards []string
	for _, id := range saved.Order {
		if !fixedWidgets[id] {
			userCards = append(userCards, id)
		}
	}
	cardIdx := 0
	upgraded := make([]string, 0, len(defaultHome))
	for _, id := range defaultHome {
		if fixedWidgets[id] {
			upgraded = append(upgraded, id)
		} else if cardIdx < len(userCards) {
			upgraded = append(upgraded, userCards[cardIdx])
			cardIdx++
		} else {
			upgraded = append(upgraded, id)
		}
	}
	for ; cardIdx < len(userCards); cardIdx++ {
		if !contains(upgraded, userCards[cardIdx]) {
			upgraded = append(upgraded, userCards[cardIdx])
		}
	}
	side := saved.Side
	if len(side) == 0 && len(w.defaultSide) > 0 {
		side = append([]string(nil), w.defaultSide...)
	}
	return store.WorkbenchLayout{Order: upgraded, Hidden: saved.Hidden, Spans: saved.Spans, Side: side}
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
	vis := w.visibleHome()
	httpx.WriteJSON(rw, http.StatusOK, Arrange(w.upgradeLegacySaved(saved, vis), vis))
}

// handleSaveLayout persists a new home layout; an empty order with no hidden/spans restores default.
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
	visible := w.visibleHome()
	merged := store.WorkbenchLayout{Order: []string{}, Hidden: []string{}}
	if len(edit.Order) > 0 || len(edit.Hidden) > 0 || len(edit.Spans) > 0 || len(edit.Side) > 0 {
		merged = Merge(w.upgradeLegacySaved(saved, visible), edit, visible, w.knownHome())
	}
	if err := w.st.SaveWorkbenchLayout(merged); err != nil {
		httpx.WriteJSON(rw, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	w.Invalidate()
	httpx.WriteJSON(rw, http.StatusOK, Arrange(w.upgradeLegacySaved(merged, visible), visible))
}

// sidebarState is the module rail order and overflow (hidden) set (home excluded).
// Explicit lists visible IDs that were explicitly present in the saved layout so the UI can
// distinguish newly installed plugins/connectors from ones the user chose to pin on the rail.
type sidebarState struct {
	Order    []string `json:"order"`
	Hidden   []string `json:"hidden"`
	Explicit []string `json:"explicit,omitempty"`
}

func buildSidebarState(saved store.WorkbenchLayout, visible []string) sidebarState {
	arranged := Arrange(saved, visible)
	savedSet := set(saved.Order)
	var explicit []string
	if len(savedSet) > 0 {
		explicit = make([]string, 0, len(arranged.Order))
		for _, id := range arranged.Order {
			if savedSet[id] {
				explicit = append(explicit, id)
			}
		}
	}
	return sidebarState{
		Order:    arranged.Order,
		Hidden:   arranged.Hidden,
		Explicit: explicit,
	}
}

func (w *Module) handleGetSidebar(rw http.ResponseWriter, r *http.Request) {
	saved, err := w.st.GetSidebarOrder()
	if err != nil {
		httpx.WriteJSON(rw, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	httpx.WriteJSON(rw, http.StatusOK, buildSidebarState(saved, w.visibleModules()))
}

// handleSaveSidebar stores a new rail order and hidden set; empty order + hidden restores the default.
func (w *Module) handleSaveSidebar(rw http.ResponseWriter, r *http.Request) {
	var edit sidebarState
	if err := json.NewDecoder(http.MaxBytesReader(rw, r.Body, 64<<10)).Decode(&edit); err != nil {
		httpx.WriteJSON(rw, http.StatusBadRequest, map[string]any{"error": "排序格式不正确"})
		return
	}
	saved, err := w.st.GetSidebarOrder()
	if err != nil {
		httpx.WriteJSON(rw, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	visible := w.visibleModules()
	merged := store.WorkbenchLayout{Order: []string{}, Hidden: []string{}}
	if len(edit.Order) > 0 || len(edit.Hidden) > 0 {
		merged = Merge(saved, Layout{Order: edit.Order, Hidden: edit.Hidden}, visible, w.knownModules())
	}
	if err := w.st.SaveSidebarOrder(merged); err != nil {
		httpx.WriteJSON(rw, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	httpx.WriteJSON(rw, http.StatusOK, buildSidebarState(merged, visible))
}

func (w *Module) handleGitHubTrending(rw http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	resp, err := w.Trending(r.Context(), q.Get("since"), q.Get("language"), q.Get("fresh") == "1")
	if err != nil {
		var bad errInvalidTrendingQuery
		if errors.As(err, &bad) {
			httpx.WriteJSON(rw, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		httpx.WriteJSON(rw, http.StatusBadGateway, map[string]any{"error": err.Error()})
		return
	}
	httpx.WriteJSON(rw, http.StatusOK, resp)
}
