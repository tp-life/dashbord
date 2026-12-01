package workspace

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"dashbord/internal/connector"
	"dashbord/internal/store"

	"github.com/go-chi/chi/v5"
)

const sampleTrendingHTML = `<!DOCTYPE html>
<html>
<body>
  <div class="Box">
    <article class="Box-row">
      <h2 class="h3 lh-condensed">
        <a href="/sponsors/foo">Sponsor</a>
      </h2>
    </article>
    <article class="Box-row">
      <h2 class="h3 lh-condensed">
        <a href="/golang/go" data-hydro-click="{}">
          <span class="text-normal">golang /</span> go
        </a>
      </h2>
      <p class="col-9 color-fg-muted my-1 pr-4">
        The Go programming language
      </p>
      <div class="f6 color-fg-muted mt-2">
        <span class="d-inline-block ml-0 mr-3">
          <span class="repo-language-color" style="background-color: #00ADD8"></span>
          <span itemprop="programmingLanguage">Go</span>
        </span>
        <a href="/golang/go/stargazers" class="Link Link--muted d-inline-block mr-3">
          125,432
        </a>
        <a href="/golang/go/forks" class="Link Link--muted d-inline-block mr-3">
          17,890
        </a>
        <span class="d-inline-block float-sm-right">
          342 stars today
        </span>
      </div>
    </article>
    <article class="Box-row">
      <h2 class="h3 lh-condensed">
        <a href="/vercel/next.js">vercel / next.js</a>
      </h2>
      <p class="col-9 color-fg-muted my-1 pr-4">The React Framework</p>
      <div class="f6 color-fg-muted mt-2">
        <span class="repo-language-color" style="background-color: #f1e05a;"></span>
        <span itemprop="programmingLanguage">JavaScript</span>
        <a href="/vercel/next.js/stargazers">130,100</a>
        <a href="/vercel/next.js/forks">27,500</a>
        <span class="d-inline-block float-sm-right">4,120 stars this week</span>
      </div>
    </article>
  </div>
</body>
</html>`

func TestParseTrendingHTML(t *testing.T) {
	items, err := parseTrendingHTML(strings.NewReader(sampleTrendingHTML))
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 2 {
		t.Fatalf("got %d items, want 2: %+v", len(items), items)
	}
	first := items[0]
	if first.FullName != "golang/go" || first.Author != "golang" || first.Name != "go" {
		t.Fatalf("first repo identity = %+v", first)
	}
	if first.URL != "https://github.com/golang/go" || first.Description != "The Go programming language" {
		t.Fatalf("first repo metadata = %+v", first)
	}
	if first.Language != "Go" || first.LanguageColor != "#00ADD8" {
		t.Fatalf("first repo language = %+v", first)
	}
	if first.Stars != 125432 || first.Forks != 17890 || first.PeriodStars != 342 {
		t.Fatalf("first repo counts = %+v", first)
	}

	second := items[1]
	if second.FullName != "vercel/next.js" || second.PeriodStars != 4120 || second.LanguageColor != "#f1e05a" {
		t.Fatalf("second repo = %+v", second)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestTrendingCacheStaleAndHTTP(t *testing.T) {
	var hits atomic.Int32
	var fail atomic.Bool
	var lastSince atomic.Value
	var lastPath atomic.Value

	st := openStore(t)
	w := New(st, nil)
	w.TrendingClient = &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			hits.Add(1)
			lastSince.Store(req.URL.Query().Get("since"))
			lastPath.Store(req.URL.Path)
			rec := httptest.NewRecorder()
			if fail.Load() {
				rec.WriteHeader(http.StatusServiceUnavailable)
				return rec.Result(), nil
			}
			rec.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = rec.WriteString(sampleTrendingHTML)
			return rec.Result(), nil
		}),
	}

	r := chi.NewRouter()
	w.Mount(r)

	get := func(target string) (int, TrendingResponse, string) {
		req := httptest.NewRequest(http.MethodGet, target, nil)
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		var out TrendingResponse
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return rec.Code, out, rec.Body.String()
	}

	// Default since=daily, cached across calls.
	code, resp, raw := get("/workspace/github-trending")
	if code != http.StatusOK || resp.Since != "daily" || len(resp.Items) != 2 {
		t.Fatalf("initial: %d %+v body=%s", code, resp, raw)
	}
	if _, _, _ = get("/workspace/github-trending?since=daily"); hits.Load() != 1 {
		t.Fatalf("expected cache hit, hits = %d", hits.Load())
	}

	// Switching to weekly + language hits upstream with /trending/go?since=weekly.
	code, resp, raw = get("/workspace/github-trending?since=weekly&language=Go")
	if code != http.StatusOK || resp.Since != "weekly" || resp.Language != "go" || lastSince.Load() != "weekly" || lastPath.Load() != "/trending/go" || hits.Load() != 2 {
		t.Fatalf("weekly: %d %+v path=%v hits=%d body=%s", code, resp, lastPath.Load(), hits.Load(), raw)
	}

	// Upstream failure with cached data serves stale copy instead of failing.
	fail.Store(true)
	code, resp, raw = get("/workspace/github-trending?since=daily&fresh=1")
	if code != http.StatusOK || !resp.Stale || len(resp.Items) != 2 || resp.Warning == "" {
		t.Fatalf("stale fallback: %d %+v body=%s", code, resp, raw)
	}

	// Upstream failure without cached data (monthly) returns 502.
	if code, _, _ = get("/workspace/github-trending?since=monthly"); code != http.StatusBadGateway {
		t.Fatalf("uncached error: got %d, want 502", code)
	}

	// Invalid query parameters return 400.
	if code, _, _ = get("/workspace/github-trending?since=yearly"); code != http.StatusBadRequest {
		t.Fatalf("invalid since: got %d, want 400", code)
	}
	if code, _, _ = get("/workspace/github-trending?language=../etc"); code != http.StatusBadRequest {
		t.Fatalf("invalid language: got %d, want 400", code)
	}
}

func TestHomeOrderWithWidgetsAndLegacyUpgrade(t *testing.T) {
	st := openStore(t)
	px := &fakeInteg{id: "proxyd", health: connector.Status{State: connector.StateOK}}
	conns := newManager(t, st, []string{"proxyd"}, px)

	w := New(st, conns,
		&fakeMod{id: "projects", sum: okSummary("p")},
		&fakeMod{id: "deploy", sum: okSummary("d")},
		&fakeMod{id: "schedule", sum: okSummary("s")},
		&fakeMod{id: "rss", sum: okSummary("r")},
	)
	w.SetHomeOrder("alerts", "schedule", "github-trending", "rss", "projects", "deploy", ConnectorsSlot, "tasks", "activity")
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
	var saved Layout
	_ = json.Unmarshal(rec.Body.Bytes(), &saved)
	if saved.Order[0] != "github-trending" || saved.Spans["alerts"] != 3 || strings.Join(saved.Side, ",") != "github-trending,tasks" {
		t.Fatalf("custom layout = %+v", saved)
	}

	// Clearing side explicitly keeps it empty (does not re-inject defaultSide).
	clearSideReq := httptest.NewRequest(http.MethodPut, "/workspace/layout", strings.NewReader(`{"order":["alerts","schedule","github-trending","rss","projects","deploy","proxyd","tasks","activity"],"side":[]}`))
	clearSideRec := httptest.NewRecorder()
	r.ServeHTTP(clearSideRec, clearSideReq)
	var cleared Layout
	_ = json.Unmarshal(clearSideRec.Body.Bytes(), &cleared)
	if len(cleared.Side) != 0 {
		t.Fatalf("explicit empty side was overwritten: %+v", cleared.Side)
	}

	// Sidebar rail order excludes home-only widgets.
	sreq := httptest.NewRequest(http.MethodGet, "/workspace/sidebar", nil)
	srec := httptest.NewRecorder()
	r.ServeHTTP(srec, sreq)
	var sb sidebarOrder
	_ = json.Unmarshal(srec.Body.Bytes(), &sb)
	if strings.Contains(strings.Join(sb.Order, ","), "github-trending") || strings.Contains(strings.Join(sb.Order, ","), "alerts") {
		t.Fatalf("sidebar leaked home widgets: %v", sb.Order)
	}

	// Empty order resets to default home order and restores defaultSide.
	rreq := httptest.NewRequest(http.MethodPut, "/workspace/layout", strings.NewReader(`{"order":[]}`))
	rrec := httptest.NewRecorder()
	r.ServeHTTP(rrec, rreq)
	var reset Layout
	_ = json.Unmarshal(rrec.Body.Bytes(), &reset)
	if got := strings.Join(reset.Order, ","); got != "alerts,schedule,github-trending,rss,projects,deploy,proxyd,tasks,activity" || len(reset.Spans) != 0 || len(reset.Hidden) != 0 || strings.Join(reset.Side, ",") != "tasks,activity" {
		t.Fatalf("reset layout = %+v", reset)
	}
}
