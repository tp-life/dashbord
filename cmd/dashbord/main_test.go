package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tp-life/workbench/crypto"
	"github.com/tp-life/workbench/module"
	"dashbord/internal/store"
	wbworkspace "github.com/tp-life/workbench/workspace"

	"github.com/go-chi/chi/v5"
)

type stubMod struct{ id string }

func (s stubMod) ID() string { return s.id }
func (s stubMod) Manifest() module.Manifest {
	return module.Manifest{ID: s.id, Title: s.id, Kind: module.KindBuiltin, Enabled: true, State: "ok"}
}
func (s stubMod) Mount(chi.Router) {}
func (s stubMod) Close() error     { return nil }

func TestDefaultHomeOrderPersistsMarketHKAndUSInSide(t *testing.T) {
	dir := t.TempDir()
	cipher, err := crypto.LoadOrCreate(filepath.Join(dir, "k"))
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(filepath.Join(dir, "test.db"), cipher)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	w := newHome(st, nil,
		stubMod{"projects"},
		stubMod{"deploy"},
		stubMod{"local"},
		stubMod{"schedule"},
		stubMod{"notes"},
		stubMod{"rss"},
		stubMod{"market"},
	)
	w.SetHomeOrder(defaultHomeOrder...)
	w.SetDefaultSide(defaultHomeSide...)

	r := chi.NewRouter()
	w.Mount(r)

	body := `{
		"order": ["alerts","schedule","notes","github-trending","rss","market-cn","market-crypto","projects","deploy","local","tasks","activity","market-hk","market-us"],
		"hidden": [],
		"spans": {"market-hk": 6, "market-us": 6},
		"side": ["tasks","activity","market-hk","market-us"]
	}`
	req := httptest.NewRequest(http.MethodPut, "/workspace/layout", strings.NewReader(body))
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT /workspace/layout = %d: %s", rec.Code, rec.Body.String())
	}

	var saved wbworkspace.Layout
	if err := json.Unmarshal(rec.Body.Bytes(), &saved); err != nil {
		t.Fatalf("decode saved layout: %v", err)
	}
	wantSide := "tasks,activity,market-hk,market-us"
	if got := strings.Join(saved.Side, ","); got != wantSide {
		t.Fatalf("saved side = %q, want %q", got, wantSide)
	}

	sum, err := w.Summary(context.Background(), true)
	if err != nil {
		t.Fatalf("Summary: %v", err)
	}
	if got := strings.Join(sum.Layout.Side, ","); got != wantSide {
		t.Fatalf("summary side after save = %q, want %q", got, wantSide)
	}
	if sum.Layout.Spans["market-hk"] != 6 || sum.Layout.Spans["market-us"] != 6 {
		t.Fatalf("summary spans after save = %+v, want market-hk=6 and market-us=6", sum.Layout.Spans)
	}
}

func TestDefaultHomeOrderPersistsAssetsWidgets(t *testing.T) {
	dir := t.TempDir()
	cipher, err := crypto.LoadOrCreate(filepath.Join(dir, "k"))
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(filepath.Join(dir, "test.db"), cipher)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	assetsEnabled := true
	w := newHome(st, nil,
		stubMod{"projects"},
		stubMod{"deploy"},
		stubMod{"local"},
		stubMod{"schedule"},
		stubMod{"notes"},
		stubMod{"rss"},
		stubMod{"assets"},
	)
	w.FeatureEnabled = func(id string) bool {
		if id == "assets" {
			return assetsEnabled
		}
		return true
	}
	w.BlockFeature = defaultBlockFeature
	w.SetHomeOrder(defaultHomeOrder...)
	w.SetDefaultSide(defaultHomeSide...)

	r := chi.NewRouter()
	w.Mount(r)

	body := `{
		"order": ["assets-recent","alerts","schedule","notes","github-trending","rss","assets-overview","projects","deploy","local","tasks","activity"],
		"hidden": ["assets-overview"],
		"spans": {"assets-recent": 8, "assets-overview": 6},
		"side": ["tasks","activity","assets-recent"]
	}`
	req := httptest.NewRequest(http.MethodPut, "/workspace/layout", strings.NewReader(body))
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT /workspace/layout = %d: %s", rec.Code, rec.Body.String())
	}

	var saved wbworkspace.Layout
	if err := json.Unmarshal(rec.Body.Bytes(), &saved); err != nil {
		t.Fatalf("decode saved layout: %v", err)
	}
	if len(saved.Order) == 0 || saved.Order[0] != "assets-recent" {
		t.Fatalf("saved order = %v, want assets-recent first", saved.Order)
	}
	if got := strings.Join(saved.Hidden, ","); got != "assets-overview" {
		t.Fatalf("saved hidden = %q, want %q", got, "assets-overview")
	}
	if saved.Spans["assets-recent"] != 8 || saved.Spans["assets-overview"] != 6 {
		t.Fatalf("saved spans = %+v, want assets-recent=8 and assets-overview=6", saved.Spans)
	}
	if got := strings.Join(saved.Side, ","); got != "assets-recent,tasks,activity" {
		t.Fatalf("saved side = %q, want %q", got, "assets-recent,tasks,activity")
	}

	sum, err := w.Summary(context.Background(), true)
	if err != nil {
		t.Fatalf("Summary: %v", err)
	}
	if len(sum.Layout.Order) == 0 || sum.Layout.Order[0] != "assets-recent" {
		t.Fatalf("summary order = %v, want assets-recent first", sum.Layout.Order)
	}
	if got := strings.Join(sum.Layout.Hidden, ","); got != "assets-overview" {
		t.Fatalf("summary hidden = %q, want %q", got, "assets-overview")
	}
	if sum.Layout.Spans["assets-recent"] != 8 || sum.Layout.Spans["assets-overview"] != 6 {
		t.Fatalf("summary spans = %+v, want assets-recent=8 and assets-overview=6", sum.Layout.Spans)
	}
	if got := strings.Join(sum.Layout.Side, ","); got != "assets-recent,tasks,activity" {
		t.Fatalf("summary side = %q, want %q", got, "assets-recent,tasks,activity")
	}

	// Disabling the assets feature omits both widgets from the visible layout, while saving another
	// edit keeps their saved slots/hidden/spans/side intact until re-enabled.
	assetsEnabled = false
	sumDisabled, err := w.Summary(context.Background(), true)
	if err != nil {
		t.Fatalf("Summary (disabled): %v", err)
	}
	for _, id := range sumDisabled.Layout.Order {
		if id == "assets-recent" || id == "assets-overview" {
			t.Fatalf("disabled assets widget %q leaked into summary layout order: %v", id, sumDisabled.Layout.Order)
		}
	}

	editDisabled := `{"order":["alerts","notes","schedule","github-trending","rss","projects","deploy","local","tasks","activity"],"hidden":[],"spans":{},"side":["tasks","activity"]}`
	req2 := httptest.NewRequest(http.MethodPut, "/workspace/layout", strings.NewReader(editDisabled))
	rec2 := httptest.NewRecorder()
	r.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusOK {
		t.Fatalf("PUT /workspace/layout (disabled) = %d: %s", rec2.Code, rec2.Body.String())
	}

	assetsEnabled = true
	sumReenabled, err := w.Summary(context.Background(), true)
	if err != nil {
		t.Fatalf("Summary (re-enabled): %v", err)
	}
	if got := strings.Join(sumReenabled.Layout.Hidden, ","); got != "assets-overview" {
		t.Fatalf("re-enabled hidden = %q, want %q", got, "assets-overview")
	}
	if sumReenabled.Layout.Spans["assets-recent"] != 8 || sumReenabled.Layout.Spans["assets-overview"] != 6 {
		t.Fatalf("re-enabled spans = %+v, want assets-recent=8 and assets-overview=6", sumReenabled.Layout.Spans)
	}
	if got := strings.Join(sumReenabled.Layout.Side, ","); got != "assets-recent,tasks,activity" {
		t.Fatalf("re-enabled side = %q, want %q", got, "assets-recent,tasks,activity")
	}
}

func TestDeclarativeCatalogMatchesCanonicalDashbordOrder(t *testing.T) {
	want := []string{
		"getting-started",
		"alerts",
		"warnings",
		"today-focus",
		"weekly-review",
		"schedule",
		"notes",
		"github-trending",
		"rss",
		"books-reading",
		"highlights-review",
		"collect",
		"collect-review",
		"assets-recent",
		"assets-overview",
		"hot-rising",
		"practice-today",
		"codelab-reading",
		"github-inbox",
		"market-cn",
		"market-crypto",
		"market-hk",
		"market-us",
		"projects",
		"deploy",
		"local",
		"network",
		wbworkspace.ConnectorsSlot,
		"tasks",
		"activity",
	}
	if strings.Join(defaultHomeOrder, ",") != strings.Join(want, ",") {
		t.Fatalf("declarative defaultHomeOrder = %v, want %v", defaultHomeOrder, want)
	}
	// Flagship widget modules (internal/weekly, internal/trending) are never feature-gated.
	for _, id := range []string{"weekly-review", "github-trending"} {
		if f, ok := defaultBlockFeature[id]; ok {
			t.Fatalf("%s must not be gated by a feature, got %q", id, f)
		}
	}
	if defaultBlockFeature["deploy"] != "projects" || defaultBlockFeature["books-reading"] != "rss" || defaultBlockFeature["market-hk"] != "market" {
		t.Fatalf("unexpected declarative defaultBlockFeature: %+v", defaultBlockFeature)
	}
}
