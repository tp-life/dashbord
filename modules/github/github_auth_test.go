package github

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
)

type rtFunc func(*http.Request) (*http.Response, error)

func (f rtFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func jsonResp(status int, body any) *http.Response {
	b, _ := json.Marshal(body)
	return &http.Response{
		StatusCode: status,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(string(b))),
	}
}

type staticTokenProvider struct {
	cfg GitHubTokenSettings
}

func (p *staticTokenProvider) GetGitHubTokenSettings() (GitHubTokenSettings, error) {
	return p.cfg, nil
}

func TestClientFallsBackFromExpiredGHTokenToPAT(t *testing.T) {
	const (
		expiredGH = "gho_expired"
		freshGH   = "gho_fresh"
		validPAT  = "github_pat_valid"
	)

	currentGH := expiredGH
	expiredCalls := 0

	rt := rtFunc(func(r *http.Request) (*http.Response, error) {
		switch r.Header.Get("Authorization") {
		case "Bearer " + validPAT:
			return jsonResp(http.StatusOK, map[string]string{"login": "pat-user"}), nil
		case "Bearer " + freshGH:
			return jsonResp(http.StatusOK, map[string]string{"login": "gh-user"}), nil
		case "Bearer " + expiredGH:
			expiredCalls++
			return jsonResp(http.StatusUnauthorized, map[string]string{"message": "Bad credentials"}), nil
		default:
			return jsonResp(http.StatusUnauthorized, map[string]string{"message": "Bad credentials"}), nil
		}
	})

	prov := &staticTokenProvider{cfg: GitHubTokenSettings{Token: validPAT, PreferToken: false}}
	auth := NewAuth(prov)
	auth.GHToken = func(context.Context) (string, error) { return currentGH, nil }
	client := NewClient(auth)
	client.Base = "https://github.test"
	client.HTTP = &http.Client{Transport: rt}

	// First call tries gh, gets 401, automatically falls back to saved PAT and succeeds.
	var user struct {
		Login string `json:"login"`
	}
	if _, err := client.DoJSON(context.Background(), http.MethodGet, "/user", nil, nil, &user); err != nil {
		t.Fatalf("expected fallback to PAT to succeed, got err: %v", err)
	}
	if user.Login != "pat-user" {
		t.Fatalf("unexpected user: %q", user.Login)
	}

	// Second call skips the known-expired gh token without another 401 round-trip.
	callsBefore := expiredCalls
	user.Login = ""
	if _, err := client.DoJSON(context.Background(), http.MethodGet, "/user", nil, nil, &user); err != nil {
		t.Fatalf("second call failed: %v", err)
	}
	if user.Login != "pat-user" {
		t.Fatalf("unexpected user on second call: %q", user.Login)
	}
	if expiredCalls != callsBefore {
		t.Fatalf("expected expired gh token to be skipped, extra 401 calls=%d", expiredCalls-callsBefore)
	}

	// Once gh CLI is re-authenticated with a new token, it works again.
	currentGH = freshGH
	user.Login = ""
	if _, err := client.DoJSON(context.Background(), http.MethodGet, "/user", nil, nil, &user); err != nil {
		t.Fatalf("fresh gh call failed: %v", err)
	}
	if user.Login != "gh-user" {
		t.Fatalf("expected fresh gh token to take effect, got %q", user.Login)
	}
}

func TestFetchNotificationsFineGrainedPATHint(t *testing.T) {
	rt := rtFunc(func(r *http.Request) (*http.Response, error) {
		return jsonResp(http.StatusForbidden, map[string]string{"message": "Resource not accessible by personal access token"}), nil
	})

	_, st := openTestGitHubStore(t)
	m := NewWithStore(st)
	auth := NewAuth(st)
	auth.Fixed = "github_pat_fine_grained"
	m.GH = NewClient(auth)
	m.GH.Base = "https://github.test"
	m.GH.HTTP = &http.Client{Transport: rt}

	_, _, err := m.fetchNotifications(context.Background())
	if err == nil {
		t.Fatal("expected error for 403 notifications")
	}
	if !strings.Contains(err.Error(), "Fine-grained") && !strings.Contains(err.Error(), "细粒度") {
		t.Fatalf("expected fine-grained PAT hint in notifications error, got: %v", err)
	}
}

func TestSyncStarsDetachedFromRequestCancelAndNoStickyCancelError(t *testing.T) {
	page3Entered := make(chan struct{})
	releasePage3 := make(chan struct{})
	var userCalls atomic.Int32

	rt := rtFunc(func(r *http.Request) (*http.Response, error) {
		if err := r.Context().Err(); err != nil {
			return nil, err
		}
		switch r.URL.Path {
		case "/user":
			userCalls.Add(1)
			return jsonResp(http.StatusOK, map[string]string{"login": "octocat"}), nil
		case "/user/starred":
			page, _ := strconv.Atoi(r.URL.Query().Get("page"))
			if page == 3 {
				close(page3Entered)
				select {
				case <-releasePage3:
				case <-r.Context().Done():
					return nil, r.Context().Err()
				}
			}
			total := 250
			items := []any{}
			for id := total - (page-1)*100; id > 0 && len(items) < 100; id-- {
				items = append(items, map[string]any{
					"starred_at": time.Unix(int64(id), 0).UTC(),
					"repo": map[string]any{
						"id":        id,
						"node_id":   fmt.Sprintf("R_%d", id),
						"full_name": fmt.Sprintf("org/repo%d", id),
					},
				})
			}
			return jsonResp(http.StatusOK, items), nil
		default:
			return jsonResp(http.StatusNotFound, map[string]string{"message": "Not Found"}), nil
		}
	})

	_, st := openTestGitHubStore(t)
	m := NewWithStore(st)
	auth := NewAuth(st)
	auth.Fixed = "github_pat_ok"
	m.GH = NewClient(auth)
	m.GH.Base = "https://github.test"
	m.GH.HTTP = &http.Client{Transport: rt}

	r := chi.NewRouter()
	m.Mount(r)

	// Start GET /github/stars and cancel the client request while page 3 is in flight.
	reqCtx, cancelReq := context.WithCancel(context.Background())
	reqDone := make(chan struct{})
	go func() {
		defer close(reqDone)
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/github/stars", nil).WithContext(reqCtx))
	}()

	<-page3Entered
	cancelReq()
	<-reqDone // HTTP handler returns promptly after client disconnects.

	// Release page 3: background detached sync finishes cleanly and populates all 250 stars.
	close(releasePage3)

	// Second GET /github/stars waits on starsMu, sees FullAt > 0, and returns all 250 stars
	// without running a duplicate full sync or showing "context canceled".
	rec2 := httptest.NewRecorder()
	r.ServeHTTP(rec2, httptest.NewRequest(http.MethodGet, "/github/stars", nil))
	var res struct {
		Items []GitHubStar `json:"items"`
		Error string       `json:"error"`
	}
	if err := json.Unmarshal(rec2.Body.Bytes(), &res); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if res.Error != "" {
		t.Fatalf("unexpected error after request cancel: %q", res.Error)
	}
	if len(res.Items) != 250 {
		t.Fatalf("expected 250 stars, got %d", len(res.Items))
	}
	if got := userCalls.Load(); got != 1 {
		t.Fatalf("expected deduplicated single sync (1 /user call), got %d", got)
	}

	// Direct cancellation (e.g. module Stop()) must not persist "context canceled" into starsState.
	cctx, ccancel := context.WithCancel(context.Background())
	ccancel()
	if err := m.SyncStars(cctx, true); err == nil {
		t.Fatal("expected error from canceled SyncStars")
	}
	if got := m.starsState().Error; got != "" {
		t.Fatalf("context canceled must not be persisted in starsState.Error, got %q", got)
	}
}
