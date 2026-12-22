package main

import (
	"context"
	"encoding/json"
	wbworkspace "github.com/tp-life/workbench/workspace"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"dashbord/internal/connector"
	"dashbord/internal/events"
	"dashbord/internal/store"
	"github.com/tp-life/workbench/crypto"
	"github.com/tp-life/workbench/module"

	"github.com/go-chi/chi/v5"
)

// ---------- fakes ----------

type fakeMod struct {
	id    string
	sum   func(ctx context.Context) (module.Summary, error)
	calls atomic.Int32
}

func (f *fakeMod) ID() string       { return f.id }
func (f *fakeMod) Mount(chi.Router) {}
func (f *fakeMod) Close() error     { return nil }
func (f *fakeMod) Manifest() module.Manifest {
	return module.Manifest{ID: f.id, Title: "T-" + f.id, Kind: module.KindBuiltin, Enabled: true}
}
func (f *fakeMod) Summary(ctx context.Context) (module.Summary, error) {
	f.calls.Add(1)
	return f.sum(ctx)
}

// plainMod has no Summarizer.
type plainMod struct{ id string }

func (p plainMod) ID() string       { return p.id }
func (p plainMod) Mount(chi.Router) {}
func (p plainMod) Close() error     { return nil }

type fakeInteg struct {
	id     string
	calls  atomic.Int32
	health connector.Status
}

func (f *fakeInteg) ID() string { return f.id }
func (f *fakeInteg) Spec() connector.Spec {
	return connector.Spec{ID: f.id, Title: "Tool " + f.id, Kind: connector.KindHTTP,
		Services: []connector.ServiceRef{{Kind: "systemd", Scope: "system", Ref: f.id + ".service", Name: f.id}}}
}
func (f *fakeInteg) Configure(connector.Config) {}
func (f *fakeInteg) Check(context.Context, connector.Config) connector.Status {
	return f.health
}
func (f *fakeInteg) Mount(chi.Router) {}
func (f *fakeInteg) Close() error     { return nil }
func (f *fakeInteg) Summary(context.Context) (module.Summary, error) {
	f.calls.Add(1)
	return module.Summary{State: module.ToneOK, Headline: "fine", Metrics: []module.Metric{{Key: "a"}, {Key: "b"}, {Key: "c"}, {Key: "d"}, {Key: "e"}}}, nil
}

func openStore(t *testing.T) *store.Store {
	t.Helper()
	dir := t.TempDir()
	cipher, err := crypto.LoadOrCreate(filepath.Join(dir, "k"))
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(filepath.Join(dir, "db"), cipher)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

// newManager enables the integrations listed in enabled and waits for their first health check.
func newManager(t *testing.T, st *store.Store, enabled []string, integs ...connector.Integration) *connector.Manager {
	t.Helper()
	for _, id := range enabled {
		if _, err := st.SaveConnector(id, store.ConnectorInput{Enabled: true}); err != nil {
			t.Fatal(err)
		}
	}
	m := connector.NewManager(st, events.New(), integs...)
	m.SetRuntimeProbe(func(ctx context.Context, ref connector.ServiceRef) connector.ServiceRuntime {
		return connector.ServiceRuntime{State: connector.RuntimeRunning}
	})
	m.Start()
	t.Cleanup(func() { _ = m.Close() })
	deadline := time.Now().Add(2 * time.Second)
	for _, id := range enabled {
		for m.Status(id).State == connector.StateUnknown && time.Now().Before(deadline) {
			time.Sleep(5 * time.Millisecond)
		}
	}
	return m
}

func okSummary(headline string) func(context.Context) (module.Summary, error) {
	return func(context.Context) (module.Summary, error) {
		return module.Summary{State: module.ToneOK, Headline: headline}, nil
	}
}

// ---------- tests ----------

func TestSummaryAggregatesAndDegrades(t *testing.T) {
	st := openStore(t)
	on := &fakeInteg{id: "on", health: connector.Status{State: connector.StateOK}}
	off := &fakeInteg{id: "off", health: connector.Status{State: connector.StateOK}}
	broken := &fakeInteg{id: "broken", health: connector.Status{State: connector.StateError, Message: "refused"}}
	conns := newManager(t, st, []string{"on", "broken"}, on, off, broken)

	fast := &fakeMod{id: "deploy", sum: okSummary("3 台机器")}
	slow := &fakeMod{id: "local", sum: func(ctx context.Context) (module.Summary, error) {
		time.Sleep(10 * time.Second) // ignores ctx on purpose
		return module.Summary{}, nil
	}}
	panics := &fakeMod{id: "boom", sum: func(context.Context) (module.Summary, error) { panic("kaboom") }}
	w := newHome(st, conns, fast, slow, panics, plainMod{id: "plain"})

	start := time.Now()
	resp, err := w.Summary(context.Background(), false)
	if err != nil {
		t.Fatal(err)
	}
	if d := time.Since(start); d > 4*time.Second { // the kernel bounds each module summary at 3s
		t.Fatalf("aggregate took %v, slow module was not bounded", d)
	}

	got := map[string]module.Summary{}
	var order []string
	for _, s := range resp.Summaries {
		got[s.ModuleID] = s
		order = append(order, s.ModuleID)
	}
	if strings.Join(order, ",") != "deploy,local,boom,plain,on,broken" {
		t.Fatalf("order = %v", order)
	}
	if got["deploy"].Headline != "3 台机器" || got["deploy"].Title != "T-deploy" || got["deploy"].Kind != module.KindBuiltin {
		t.Fatalf("deploy = %+v", got["deploy"])
	}
	if got["local"].State != module.ToneUnknown || !strings.Contains(got["local"].Error, "超时") {
		t.Fatalf("slow module = %+v", got["local"])
	}
	if got["boom"].State != module.ToneUnknown || !strings.Contains(got["boom"].Error, "kaboom") {
		t.Fatalf("panicking module = %+v", got["boom"])
	}
	if got["plain"].State != module.ToneMuted || got["plain"].Metrics == nil || got["plain"].Alerts == nil {
		t.Fatalf("plain module = %+v", got["plain"])
	}
	if s := got["on"]; s.Headline != "fine" || s.Kind != module.KindConnector || len(s.Metrics) != module.MaxMetrics {
		t.Fatalf("enabled connector = %+v", s)
	}
	if s := got["broken"]; s.State != module.ToneError || len(s.Alerts) != 1 {
		t.Fatalf("unhealthy connector = %+v", s)
	}
	if broken.calls.Load() != 0 {
		t.Fatal("unhealthy connector's Summary must not be called")
	}
	if _, ok := got["off"]; ok || off.calls.Load() != 0 {
		t.Fatal("disabled connector must not be summarized")
	}

	// Every integration (also disabled) is listed with its runtime state.
	states, _ := resp.Connectors.([]connector.State)
	if len(states) != 3 {
		t.Fatalf("connectors = %+v", resp.Connectors)
	}
	for _, c := range states {
		if c.Runtime.State != connector.RuntimeRunning || len(c.Runtime.Services) != 1 {
			t.Fatalf("connector %s runtime = %+v", c.ID, c.Runtime)
		}
		if c.ID == "off" && (c.Enabled || c.Health.State != connector.StateDisabled) {
			t.Fatalf("off = %+v", c)
		}
	}
}

func TestSummaryCache(t *testing.T) {
	st := openStore(t)
	m := &fakeMod{id: "deploy", sum: okSummary("x")}
	w := newHome(st, nil, m)
	for i := 0; i < 3; i++ {
		if _, err := w.Summary(context.Background(), false); err != nil {
			t.Fatal(err)
		}
	}
	if n := m.calls.Load(); n != 1 {
		t.Fatalf("cached: %d calls", n)
	}
	if _, err := w.Summary(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	if n := m.calls.Load(); n != 2 {
		t.Fatalf("fresh: %d calls", n)
	}
}

func TestLayoutAPI(t *testing.T) {
	st := openStore(t)
	px := &fakeInteg{id: "proxyd", health: connector.Status{State: connector.StateOK}}
	conns := newManager(t, st, nil, px)
	w := newHome(st, conns, &fakeMod{id: "deploy", sum: okSummary("")}, &fakeMod{id: "local", sum: okSummary("")})
	r := chi.NewRouter()
	w.Mount(r)

	do := func(method, body string) (int, wbworkspace.Layout) {
		req := httptest.NewRequest(method, "/workspace/layout", strings.NewReader(body))
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		var l wbworkspace.Layout
		_ = json.Unmarshal(rec.Body.Bytes(), &l)
		return rec.Code, l
	}

	if code, l := do(http.MethodGet, ""); code != 200 || strings.Join(l.Order, ",") != "deploy,local" {
		t.Fatalf("initial: %d %+v", code, l)
	}
	if code, l := do(http.MethodPut, `{"order":["local","deploy"],"hidden":["deploy"]}`); code != 200 || strings.Join(l.Order, ",") != "local,deploy" || strings.Join(l.Hidden, ",") != "deploy" {
		t.Fatalf("save: %d %+v", code, l)
	}
	if code, _ := do(http.MethodPut, `not json`); code != http.StatusBadRequest {
		t.Fatalf("bad body: %d", code)
	}

	// Persisted in SQLite and reflected in the summary order.
	saved, err := st.GetWorkbenchLayout()
	if err != nil || strings.Join(saved.Order, ",") != "local,deploy" {
		t.Fatalf("stored: %+v %v", saved, err)
	}
	resp, err := w.Summary(context.Background(), false)
	if err != nil {
		t.Fatal(err)
	}
	if resp.Summaries[0].ModuleID != "local" || strings.Join(resp.Layout.Hidden, ",") != "deploy" {
		t.Fatalf("summary layout: %+v", resp.Layout)
	}
}

// A lead block (getting-started) introduced after a layout was saved goes to the top, not the
// bottom; once the user saves a layout containing it (moved or hidden), that choice is kept.
func TestLeadBlockPlacement(t *testing.T) {
	st := openStore(t)
	w := newHome(st, nil, &fakeMod{id: "deploy", sum: okSummary("")}, &fakeMod{id: "local", sum: okSummary("")})
	w.SetHomeOrder("getting-started", "alerts", "deploy", "local", "tasks")
	w.SetLeadBlocks("getting-started")
	r := chi.NewRouter()
	w.Mount(r)
	do := func(method, body string) wbworkspace.Layout {
		req := httptest.NewRequest(method, "/workspace/layout", strings.NewReader(body))
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != 200 {
			t.Fatalf("%s: %d %s", method, rec.Code, rec.Body.String())
		}
		var l wbworkspace.Layout
		_ = json.Unmarshal(rec.Body.Bytes(), &l)
		return l
	}

	// Fresh install: default order already leads with it.
	if l := do(http.MethodGet, ""); len(l.Order) == 0 || l.Order[0] != "getting-started" {
		t.Fatalf("fresh: %+v", l)
	}

	// Layout saved by a version that did not know the block: prepended, rest untouched.
	if err := st.SyncSaveWorkbenchLayout(store.WorkbenchLayout{Order: []string{"alerts", "local", "deploy", "tasks"}, Hidden: []string{"tasks"}}); err != nil {
		t.Fatal(err)
	}
	if l := do(http.MethodGet, ""); strings.Join(l.Order, ",") != "getting-started,alerts,local,deploy,tasks" || strings.Join(l.Hidden, ",") != "tasks" {
		t.Fatalf("legacy saved: %+v", l)
	}

	// The user moves it down and hides it: both stick (no re-prepending).
	do(http.MethodPut, `{"order":["alerts","local","deploy","getting-started","tasks"],"hidden":["getting-started","tasks"]}`)
	if l := do(http.MethodGet, ""); strings.Join(l.Order, ",") != "alerts,local,deploy,getting-started,tasks" || strings.Join(l.Hidden, ",") != "getting-started,tasks" {
		t.Fatalf("after save: %+v", l)
	}
}

func TestSidebarOrderAPI(t *testing.T) {
	st := openStore(t)
	w := newHome(st, nil, &fakeMod{id: "deploy", sum: okSummary("")}, &fakeMod{id: "local", sum: okSummary("")}, &fakeMod{id: "rss", sum: okSummary("")})
	pluginsVisible := []string{"plugin:alpha"}
	w.DynamicPages = func() []string { return pluginsVisible }
	r := chi.NewRouter()
	w.Mount(r)

	type resp struct {
		Order    []string `json:"order"`
		Hidden   []string `json:"hidden"`
		Explicit []string `json:"explicit"`
	}
	do := func(method, body string) (int, resp) {
		req := httptest.NewRequest(method, "/workspace/sidebar", strings.NewReader(body))
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		var o resp
		_ = json.Unmarshal(rec.Body.Bytes(), &o)
		return rec.Code, o
	}

	// Initial unsaved state: default order, no hidden, no explicit IDs.
	code, o := do(http.MethodGet, "")
	if code != 200 || strings.Join(o.Order, ",") != "deploy,local,rss,plugin:alpha" || len(o.Hidden) != 0 || len(o.Explicit) != 0 {
		t.Fatalf("initial: %d %+v", code, o)
	}
	// Partial / unknown IDs + hidden: listed ones first, hidden persisted, explicit populated.
	code, o = do(http.MethodPut, `{"order":["rss","nope"],"hidden":["local","plugin:alpha"]}`)
	if code != 200 || strings.Join(o.Order, ",") != "rss,deploy,local,plugin:alpha" || strings.Join(o.Hidden, ",") != "local,plugin:alpha" || strings.Join(o.Explicit, ",") != "rss,deploy,local,plugin:alpha" {
		t.Fatalf("save: %d %+v", code, o)
	}
	// Newly installed plugin later appears in Order but NOT in Explicit (so UI can apply auto-overflow rule).
	pluginsVisible = []string{"plugin:alpha", "plugin:beta"}
	code, o = do(http.MethodGet, "")
	if code != 200 || strings.Join(o.Order, ",") != "rss,deploy,local,plugin:alpha,plugin:beta" || strings.Join(o.Hidden, ",") != "local,plugin:alpha" || strings.Join(o.Explicit, ",") != "rss,deploy,local,plugin:alpha" {
		t.Fatalf("with new plugin: %d %+v", code, o)
	}
	// Disabling plugin:alpha temporarily and saving keeps plugin:alpha's hidden status when re-enabled.
	pluginsVisible = []string{"plugin:beta"}
	code, o = do(http.MethodPut, `{"order":["rss","deploy","local","plugin:beta"],"hidden":["local"]}`)
	if code != 200 || strings.Join(o.Hidden, ",") != "local" {
		t.Fatalf("save while alpha hidden: %d %+v", code, o)
	}
	pluginsVisible = []string{"plugin:alpha", "plugin:beta"}
	code, o = do(http.MethodGet, "")
	if code != 200 || strings.Join(o.Hidden, ",") != "local,plugin:alpha" {
		t.Fatalf("alpha restored hidden: %d %+v", code, o)
	}
	// Independent of the workbench card layout.
	if l, _ := st.GetWorkbenchLayout(); len(l.Order) != 0 {
		t.Fatalf("workbench layout touched: %+v", l)
	}
	// An empty order + hidden restores the default (clearing explicit too).
	code, o = do(http.MethodPut, `{"order":[],"hidden":[]}`)
	if code != 200 || strings.Join(o.Order, ",") != "deploy,local,rss,plugin:alpha,plugin:beta" || len(o.Hidden) != 0 || len(o.Explicit) != 0 {
		t.Fatalf("reset: %d %+v", code, o)
	}
}

type contributorMod struct {
	id     string
	blocks []module.HomeBlockSpec
}

func (c contributorMod) ID() string                         { return c.id }
func (c contributorMod) Mount(chi.Router)                   {}
func (c contributorMod) Close() error                       { return nil }
func (c contributorMod) HomeBlocks() []module.HomeBlockSpec { return c.blocks }

func TestDeclarativeHomeContributorsAutoDiscovery(t *testing.T) {
	st := openStore(t)
	mktEnabled := true
	mkt := contributorMod{
		id: "market",
		blocks: []module.HomeBlockSpec{
			{ID: "market-cn", Title: "A 股", FeatureID: "market", Priority: 170, DefaultSpan: 6},
			{ID: "market-us", Title: "美股", FeatureID: "market", Priority: 176, DefaultSpan: 6},
		},
	}
	sch := contributorMod{
		id: "schedule",
		blocks: []module.HomeBlockSpec{
			{ID: "today-focus", Title: "今日专注", FeatureID: "schedule", Priority: 40, DefaultSpan: 6},
			{ID: "schedule", Title: "日程", FeatureID: "schedule", Priority: 60, DefaultSpan: 6},
		},
	}
	// Flagship widget modules (internal/weekly, internal/trending) opt out of feature gating with "-".
	widgets := contributorMod{
		id: "widgets",
		blocks: []module.HomeBlockSpec{
			{ID: "weekly-review", Title: "每周回顾", FeatureID: "-", Priority: 50, DefaultSpan: 6},
			{ID: "github-trending", Title: "GitHub Trending", FeatureID: "-", Priority: 80, DefaultSpan: 6},
		},
	}
	w := newHome(st, nil, mkt, sch)
	w.AssembleHome(homeSystemBlocks(), widgets)
	w.FeatureEnabled = func(id string) bool {
		switch id {
		case "market":
			return mktEnabled
		case "widgets":
			t.Fatalf("FeatureID \"-\" blocks must not be gated by their module ID")
		}
		return true
	}

	resp, err := w.Summary(context.Background(), true)
	if err != nil {
		t.Fatalf("Summary: %v", err)
	}
	wantOrder := "getting-started,alerts,today-focus,weekly-review,schedule,github-trending,market-cn,market-us,tasks,activity"
	if got := strings.Join(resp.Layout.Order, ","); got != wantOrder {
		t.Fatalf("declarative order = %q, want %q", got, wantOrder)
	}
	if got := strings.Join(resp.Layout.Side, ","); got != "tasks,activity" {
		t.Fatalf("declarative default side = %q, want tasks,activity", got)
	}
	if len(resp.Blocks) == 0 {
		t.Fatalf("expected Response.Blocks metadata populated")
	}

	mktEnabled = false
	respDisabled, err := w.Summary(context.Background(), true)
	if err != nil {
		t.Fatalf("Summary (disabled): %v", err)
	}
	for _, id := range respDisabled.Layout.Order {
		if id == "market-cn" || id == "market-us" {
			t.Fatalf("disabled feature block %q remained visible", id)
		}
	}
}
