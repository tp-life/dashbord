package trending

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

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

	w := New()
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

func TestTrendingSWRAndCallerCancel(t *testing.T) {
	gate := make(chan struct{})
	var hits atomic.Int32
	w := New()
	w.TrendingClient = &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			hits.Add(1)
			<-gate
			rec := httptest.NewRecorder()
			rec.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = rec.WriteString(sampleTrendingHTML)
			return rec.Result(), nil
		}),
	}

	// Cold request must respect caller context cancellation promptly.
	cctx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer cancel()
	start := time.Now()
	if _, err := w.Trending(cctx, "daily", "", false); err == nil {
		t.Fatal("expected context deadline error on slow cold fetch")
	}
	if time.Since(start) > 500*time.Millisecond {
		t.Fatalf("caller cancel did not unblock promptly: %v", time.Since(start))
	}

	// Release the in-flight fetch so cache populates.
	close(gate)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		w.trending.mu.Lock()
		_, ok := w.trending.cache["daily|"]
		w.trending.mu.Unlock()
		if ok {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	// Expire cache and verify stale-while-revalidate returns immediately while refreshing in background.
	gate2 := make(chan struct{})
	w.TrendingClient = &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			hits.Add(1)
			<-gate2
			rec := httptest.NewRecorder()
			rec.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = rec.WriteString(sampleTrendingHTML)
			return rec.Result(), nil
		}),
	}
	w.trending.mu.Lock()
	ent := w.trending.cache["daily|"]
	ent.fetchedAt = time.Now().Add(-trendingCacheTTL - time.Minute)
	w.trending.cache["daily|"] = ent
	w.trending.mu.Unlock()

	start = time.Now()
	resp, err := w.Trending(context.Background(), "daily", "", false)
	if err != nil || len(resp.Items) != 2 {
		t.Fatalf("SWR response: %v %+v", err, resp)
	}
	if time.Since(start) > 200*time.Millisecond {
		t.Fatalf("SWR blocked on background refresh: %v", time.Since(start))
	}
	close(gate2)
}
