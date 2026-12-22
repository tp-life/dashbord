package main

import (
	"context"
	"encoding/json"
	wbworkspace "github.com/tp-life/workbench/workspace"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"dashbord/internal/connector"
	"dashbord/internal/store"

	"github.com/go-chi/chi/v5"
)

func TestHomeOrderWithWidgetsAndLegacyUpgrade(t *testing.T) {
	st := openStore(t)
	px := &fakeInteg{id: "proxyd", health: connector.Status{State: connector.StateOK}}
	conns := newManager(t, st, []string{"proxyd"}, px)

	w := newHome(st, conns,
		&fakeMod{id: "projects", sum: okSummary("p")},
		&fakeMod{id: "deploy", sum: okSummary("d")},
		&fakeMod{id: "schedule", sum: okSummary("s")},
		&fakeMod{id: "rss", sum: okSummary("r")},
	)
	w.SetHomeOrder("alerts", "schedule", "github-trending", "rss", "projects", "deploy", wbworkspace.ConnectorsSlot, "tasks", "activity")
	w.SetDefaultSide("tasks", "activity")

	// Legacy layout only stored module IDs (deploy before projects); home widgets stay in natural slots.
	if err := st.SaveWorkbenchLayout(store.WorkbenchLayout{
		Order:  []string{"deploy", "projects", "schedule", "rss"},
		Hidden: []string{"deploy"},
	}); err != nil {
		t.Fatal(err)
	}

	sum, err := w.Summary(context.Background(), true)
	if err != nil {
		t.Fatal(err)
	}
	wantHome := "alerts,schedule,github-trending,rss,deploy,projects,proxyd,tasks,activity"
	if got := strings.Join(sum.Layout.Order, ","); got != wantHome {
		t.Fatalf("legacy upgraded order = %s, want %s", got, wantHome)
	}
	// Summaries contain only modules (no home-only widgets).
	var sumIDs []string
	for _, s := range sum.Summaries {
		sumIDs = append(sumIDs, s.ModuleID)
	}
	if got := strings.Join(sumIDs, ","); got != "schedule,rss,deploy,projects,proxyd" {
		t.Fatalf("summary module IDs = %s", got)
	}

	// Saving a unified custom order puts github-trending in the right sidebar and alerts at 1/4 width.
	r := chi.NewRouter()
	w.Mount(r)
	body := `{"order":["github-trending","tasks","alerts","projects","deploy","proxyd","schedule","rss","activity"],"hidden":["activity"],"spans":{"alerts":3,"projects":4},"side":["github-trending","tasks"]}`
	req := httptest.NewRequest(http.MethodPut, "/workspace/layout", strings.NewReader(body))
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("save custom layout: %d %s", rec.Code, rec.Body.String())
	}
	var saved wbworkspace.Layout
	_ = json.Unmarshal(rec.Body.Bytes(), &saved)
	if saved.Order[0] != "github-trending" || saved.Spans["alerts"] != 3 || strings.Join(saved.Side, ",") != "github-trending,tasks" {
		t.Fatalf("custom layout = %+v", saved)
	}

	// Clearing side explicitly keeps it empty (does not re-inject defaultSide).
	clearSideReq := httptest.NewRequest(http.MethodPut, "/workspace/layout", strings.NewReader(`{"order":["alerts","schedule","github-trending","rss","projects","deploy","proxyd","tasks","activity"],"side":[]}`))
	clearSideRec := httptest.NewRecorder()
	r.ServeHTTP(clearSideRec, clearSideReq)
	var cleared wbworkspace.Layout
	_ = json.Unmarshal(clearSideRec.Body.Bytes(), &cleared)
	if len(cleared.Side) != 0 {
		t.Fatalf("explicit empty side was overwritten: %+v", cleared.Side)
	}

	// Sidebar rail order excludes home-only widgets.
	sreq := httptest.NewRequest(http.MethodGet, "/workspace/sidebar", nil)
	srec := httptest.NewRecorder()
	r.ServeHTTP(srec, sreq)
	var sb wbworkspace.SidebarState
	_ = json.Unmarshal(srec.Body.Bytes(), &sb)
	if strings.Contains(strings.Join(sb.Order, ","), "github-trending") || strings.Contains(strings.Join(sb.Order, ","), "alerts") {
		t.Fatalf("sidebar leaked home widgets: %v", sb.Order)
	}

	// Empty order resets to default home order and restores defaultSide.
	rreq := httptest.NewRequest(http.MethodPut, "/workspace/layout", strings.NewReader(`{"order":[]}`))
	rrec := httptest.NewRecorder()
	r.ServeHTTP(rrec, rreq)
	var reset wbworkspace.Layout
	_ = json.Unmarshal(rrec.Body.Bytes(), &reset)
	if got := strings.Join(reset.Order, ","); got != "alerts,schedule,github-trending,rss,projects,deploy,proxyd,tasks,activity" || len(reset.Spans) != 0 || len(reset.Hidden) != 0 || strings.Join(reset.Side, ",") != "tasks,activity" {
		t.Fatalf("reset layout = %+v", reset)
	}
}
