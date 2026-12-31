package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"dashbord/internal/store"
	"github.com/tp-life/workbench/crypto"
	"github.com/tp-life/workbench/module"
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

// TestConnectorWidgetsPersistInSide 输入测试上下文 t，验证扩展组件侧栏位置和宽度可往返。失败时报告布局差异，无返回值。
func TestConnectorWidgetsPersistInSide(t *testing.T) {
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
	)
	// 仅由已安装连接器贡献组件，未安装时不能出现在静态清单。
	w.DynamicBlocks = func() []string { return []string{"connector:market-v2:hk", "connector:market-v2:us"} }
	w.SetHomeOrder(defaultHomeOrder...)
	w.SetDefaultSide(defaultHomeSide...)

	r := chi.NewRouter()
	w.Mount(r)

	body := `{
		"order": ["alerts","schedule","notes","github-trending","rss","projects","deploy","local","tasks","activity","connector:market-v2:hk","connector:market-v2:us"],
		"hidden": [],
		"spans": {"connector:market-v2:hk": 6, "connector:market-v2:us": 6},
		"side": ["tasks","activity","connector:market-v2:hk","connector:market-v2:us"]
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
	wantSide := "tasks,activity,connector:market-v2:hk,connector:market-v2:us"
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
	if sum.Layout.Spans["connector:market-v2:hk"] != 6 || sum.Layout.Spans["connector:market-v2:us"] != 6 {
		t.Fatalf("summary spans after save = %+v, want connector:market-v2:hk=6 and connector:market-v2:us=6", sum.Layout.Spans)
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

// TestDeclarativeCatalogMatchesCanonicalDashbordOrder 接收测试上下文 t，无返回值。默认次序或功能归属变化时提示核对前后端登记。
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
		"practice-goals",
		"practice-daily",
		"practice-knowledge",
		"practice-quick-review",
		"practice-advice",
		"practice-heatmap",
		"practice-reports",
		"codelab-reading",
		"github-inbox",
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
	if defaultBlockFeature["deploy"] != "projects" || defaultBlockFeature["books-reading"] != "rss" {
		t.Fatalf("unexpected declarative defaultBlockFeature: %+v", defaultBlockFeature)
	}
}
