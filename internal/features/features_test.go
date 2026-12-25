package features_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	wbbroker "github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/crypto"
	"github.com/tp-life/workbench/module"
	"github.com/tp-life/workbench/syncer"
	wbworkspace "github.com/tp-life/workbench/workspace"

	"dashbord/internal/apphost"
	"dashbord/internal/events"
	"dashbord/internal/features"
	"dashbord/internal/store"
	"dashbord/internal/syncer/adapters"
	"dashbord/modules/deploy"
	"dashbord/modules/deploy/deployer"
	"dashbord/modules/market"
	"dashbord/modules/projects"
	"dashbord/modules/rss"
	"dashbord/modules/schedule"
	schedulecontract "dashbord/modules/schedule/contract"
)

func openTestStore(t *testing.T) *store.Store {
	t.Helper()
	dir := t.TempDir()
	c, err := crypto.LoadOrCreate(filepath.Join(dir, "master.key"))
	if err != nil {
		t.Fatalf("crypto: %v", err)
	}
	st, err := store.Open(filepath.Join(dir, "dashbord.db"), c)
	if err != nil {
		t.Fatalf("store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

type fakeLifecycle struct {
	starts atomic.Int32
	stops  atomic.Int32
}

func (f *fakeLifecycle) Start() { f.starts.Add(1) }
func (f *fakeLifecycle) Stop()  { f.stops.Add(1) }

type dummyMod struct {
	id string
}

func (d dummyMod) ID() string   { return d.id }
func (d dummyMod) Close() error { return nil }
func (d dummyMod) Mount(r chi.Router) {
	r.Get("/"+d.id+"/ping", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("pong"))
	})
}
func (d dummyMod) Summary(_ context.Context) (module.Summary, error) {
	return module.Summary{ModuleID: d.id, Title: d.id, State: module.ToneOK}, nil
}

func TestRegistryDefaultsPersistenceAndLocked(t *testing.T) {
	st := openTestStore(t)
	bus := events.New()
	var gotEv atomic.Int32
	bus.Tap(func(ev events.Event) {
		if ev.Type == events.TypeFeaturesChanged {
			gotEv.Add(1)
		}
	})

	reg := features.New(st, bus)
	if !reg.Enabled("home") || !reg.Enabled("rss") {
		t.Fatalf("expected home and rss enabled by default")
	}
	if reg.Enabled("hot") || reg.Enabled("practice") || reg.Enabled("codelab") || reg.Enabled("devtools") {
		t.Fatalf("expected new modules disabled by default")
	}
	if err := reg.Set("home", false); err != features.ErrLocked {
		t.Fatalf("expected ErrLocked for home, got %v", err)
	}
	if err := reg.Set("unknown-mod", false); err != features.ErrNotFound {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}

	lc := &fakeLifecycle{}
	reg.Bind("rss", lc)
	reg.StartEnabled()
	if lc.starts.Load() != 1 {
		t.Fatalf("expected StartEnabled to start rss once, got %d", lc.starts.Load())
	}

	if err := reg.Set("rss", false); err != nil {
		t.Fatalf("disable rss: %v", err)
	}
	if reg.Enabled("rss") || lc.stops.Load() != 1 {
		t.Fatalf("expected rss disabled and stopped")
	}
	if err := reg.Set("hot", true); err != nil {
		t.Fatalf("enable hot: %v", err)
	}
	if gotEv.Load() != 2 {
		t.Fatalf("expected 2 features.changed events, got %d", gotEv.Load())
	}

	// Re-open registry from same store and verify persistence.
	reg2 := features.New(st, nil)
	if reg2.Enabled("rss") {
		t.Fatalf("expected rss to remain disabled after reload")
	}
	if !reg2.Enabled("hot") {
		t.Fatalf("expected hot to remain enabled after reload")
	}
}

func TestRouteGateAndAPIEndpoints(t *testing.T) {
	st := openTestStore(t)
	reg := features.New(st, events.New())
	srv := apphost.New(st, reg, dummyMod{id: "rss"}, dummyMod{id: "deploy"})
	srv.Features = reg
	h := srv.Router()

	req := httptest.NewRequest(http.MethodGet, "/api/rss/ping", nil)
	req.Host = "127.0.0.1:8080"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 when rss enabled, got %d", rec.Code)
	}

	// Disable rss via HTTP API.
	putReq := httptest.NewRequest(http.MethodPut, "/api/features/rss", bytes.NewBufferString(`{"enabled":false}`))
	putReq.Host = "127.0.0.1:8080"
	putRec := httptest.NewRecorder()
	h.ServeHTTP(putRec, putReq)
	if putRec.Code != http.StatusOK {
		t.Fatalf("PUT /api/features/rss failed: %d %s", putRec.Code, putRec.Body.String())
	}

	// Now /api/rss/ping must return 409 {"error":"module_disabled","module":"rss"}.
	req2 := httptest.NewRequest(http.MethodGet, "/api/rss/ping", nil)
	req2.Host = "127.0.0.1:8080"
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusConflict {
		t.Fatalf("expected 409 when rss disabled, got %d", rec2.Code)
	}
	var errBody map[string]string
	_ = json.Unmarshal(rec2.Body.Bytes(), &errBody)
	if errBody["error"] != "module_disabled" || errBody["module"] != "rss" {
		t.Fatalf("unexpected 409 body: %v", errBody)
	}

	// Exempt module (deploy) is not gated by features.
	req3 := httptest.NewRequest(http.MethodGet, "/api/deploy/ping", nil)
	req3.Host = "127.0.0.1:8080"
	rec3 := httptest.NewRecorder()
	h.ServeHTTP(rec3, req3)
	if rec3.Code != http.StatusOK {
		t.Fatalf("expected exempt deploy route 200, got %d", rec3.Code)
	}

	// Locked module returns 400.
	lockReq := httptest.NewRequest(http.MethodPut, "/api/features/home", bytes.NewBufferString(`{"enabled":false}`))
	lockReq.Host = "127.0.0.1:8080"
	lockRec := httptest.NewRecorder()
	h.ServeHTTP(lockRec, lockReq)
	if lockRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for locked home, got %d", lockRec.Code)
	}
}

func TestUngatedSharedCredentialsSurviveProjectsDisabled(t *testing.T) {
	st := openTestStore(t)
	reg := features.New(st, events.New())
	projMod := projects.NewWithStore(st.ProjectsStore())
	srv := apphost.New(st, reg, projMod)
	srv.Features = reg
	h := srv.Router()

	// Disable projects module via API.
	putReq := httptest.NewRequest(http.MethodPut, "/api/features/projects", bytes.NewBufferString(`{"enabled":false}`))
	putReq.Host = "127.0.0.1:8080"
	putRec := httptest.NewRecorder()
	h.ServeHTTP(putRec, putReq)
	if putRec.Code != http.StatusOK {
		t.Fatalf("PUT /api/features/projects failed: %d %s", putRec.Code, putRec.Body.String())
	}

	// Normal project hub route must be gated (409).
	gatedReq := httptest.NewRequest(http.MethodGet, "/api/projects-hub", nil)
	gatedReq.Host = "127.0.0.1:8080"
	gatedRec := httptest.NewRecorder()
	h.ServeHTTP(gatedRec, gatedReq)
	if gatedRec.Code != http.StatusConflict {
		t.Fatalf("expected 409 for /api/projects-hub when projects disabled, got %d", gatedRec.Code)
	}

	// Shared GitHub credentials & Git accounts routes must stay ungated (200).
	for _, path := range []string{"/api/projects-hub/github/status", "/api/projects-hub/git-accounts"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Host = "127.0.0.1:8080"
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200 for ungated %s when projects disabled, got %d: %s", path, rec.Code, rec.Body.String())
		}
	}
}

func TestModulesStartStopRestartable(t *testing.T) {
	st := openTestStore(t)
	wb, err := st.WorkbenchStore()
	if err != nil {
		t.Fatalf("WorkbenchStore: %v", err)
	}
	recs := st.DeployRecords()
	lifecycles := []module.Lifecycle{
		rss.NewWithStore(st.RSSStore()),
		market.NewWithStore(st.MarketStore(), nil),
		schedule.New(wb, nil, nil),
		projects.NewWithStore(st.ProjectsStore()),
		deploy.NewServer(recs, &deployer.Engine{Store: recs}),
	}
	for _, lc := range lifecycles {
		lc.Start()
		lc.Start() // idempotent
		lc.Stop()
		lc.Stop() // idempotent
		lc.Start()
		lc.Stop()
	}
}

func TestScheduleCalendarContributionsFollowFeatures(t *testing.T) {
	st := openTestStore(t)
	reg := features.New(st, nil)
	brk := wbbroker.New(reg.Enabled, func() bool { return true })
	if err := schedulecontract.CalendarItemsV1.Declare(brk, "schedule", module.ExtensionPointSpec{}); err != nil {
		t.Fatal(err)
	}
	_ = schedulecontract.CalendarItemsV1.Contribute(brk, "projects", func(context.Context, wbbroker.Caller, schedulecontract.CalendarRange) (schedulecontract.CalendarItems, error) {
		return schedulecontract.CalendarItems{Items: []schedulecontract.CalendarItem{{ID: "t1", Title: "task", Source: "task"}}}, nil
	})
	collect := func() int {
		t.Helper()
		now := time.Now()
		res, err := schedulecontract.CalendarItemsV1.Collect(context.Background(), brk, "schedule", schedulecontract.CalendarRange{From: now, To: now.Add(time.Hour)})
		if err != nil {
			t.Fatal(err)
		}
		n := 0
		for _, r := range res {
			n += len(r.Value.Items)
		}
		return n
	}
	if n := collect(); n != 1 {
		t.Fatalf("expected 1 item when projects is enabled, got %d", n)
	}
	_ = reg.Set("projects", false)
	if n := collect(); n != 0 {
		t.Fatalf("expected 0 items when projects is disabled, got %d", n)
	}
}

func TestWorkspaceSkipsDisabledModules(t *testing.T) {
	st := openTestStore(t)
	reg := features.New(st, nil)
	_ = reg.Set("projects", false)

	// Workspace skips disabled modules in Summary while preserving layout position.
	w := wbworkspace.NewHome(st, nil, dummyMod{id: "projects"}, dummyMod{id: "rss"})
	w.FeatureEnabled = reg.Enabled
	w.SetHomeOrder("projects", "rss")
	resp, err := w.Summary(context.Background(), true)
	if err != nil {
		t.Fatalf("workspace summary: %v", err)
	}
	if len(resp.Summaries) != 1 || resp.Summaries[0].ModuleID != "rss" {
		t.Fatalf("expected only rss in summary, got %+v", resp.Summaries)
	}
}

func TestFeaturesLocalExcludedFromSync(t *testing.T) {
	st := openTestStore(t)
	reg := features.New(st, nil)
	if err := reg.Set("rss", false); err != nil {
		t.Fatalf("set rss: %v", err)
	}
	if err := reg.Set("hot", true); err != nil {
		t.Fatalf("set hot: %v", err)
	}
	// Outbox must have zero entries for features_local.
	outbox, err := st.ListSyncOutbox(store.SyncModPreferences)
	if err != nil {
		t.Fatalf("outbox: %v", err)
	}
	if len(outbox) != 0 {
		t.Fatalf("features_local must not emit to sync_outbox, got %+v", outbox)
	}
	// PreferencesAdapter must not export features_local.
	pa := adapters.NewPreferencesAdapter(st)
	recs, err := pa.ExportAll(context.Background(), syncer.ExportOpts{IncludeCredentials: true})
	if err != nil {
		t.Fatalf("export: %v", err)
	}
	for _, r := range recs {
		if r.EntityID == store.FeaturesLocalKey || r.EntityID == "features" {
			t.Fatalf("features_local leaked into preferences export: %+v", r)
		}
	}
}
