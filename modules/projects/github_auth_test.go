package projects

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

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

func TestSaveGitHubSettingsPreserveTrimAndSync(t *testing.T) {
	wb, st := openTestProjectsStore(t)

	// Normal save must trim token and emit sync outbox entry.
	if err := st.SaveGitHubSettings(GitHubSettings{Token: "  github_pat_abc \n", PreferToken: false}, false); err != nil {
		t.Fatalf("SaveGitHubSettings: %v", err)
	}
	got, err := st.GetGitHubSettings()
	if err != nil {
		t.Fatalf("GetGitHubSettings: %v", err)
	}
	if got.Token != "github_pat_abc" || got.PreferToken {
		t.Fatalf("unexpected saved settings: %+v", got)
	}
	var outboxCount int
	if err := wb.DB().QueryRow(`SELECT COUNT(*) FROM sync_outbox WHERE module=? AND entity_type='pref' AND entity_id='github'`, SyncModPreferences).Scan(&outboxCount); err != nil {
		t.Fatalf("query sync_outbox: %v", err)
	}
	if outboxCount == 0 {
		t.Fatalf("expected sync_outbox entry on normal save (clearToken=false)")
	}

	// Toggling PreferToken with empty Token and clearToken=false must preserve Token.
	if err := st.SaveGitHubSettings(GitHubSettings{Token: "", PreferToken: true}, false); err != nil {
		t.Fatalf("SaveGitHubSettings toggle: %v", err)
	}
	got, err = st.GetGitHubSettings()
	if err != nil {
		t.Fatalf("GetGitHubSettings after toggle: %v", err)
	}
	if got.Token != "github_pat_abc" || !got.PreferToken {
		t.Fatalf("toggling PreferToken wiped token: %+v", got)
	}

	// clearToken=true clears Token.
	if err := st.SaveGitHubSettings(GitHubSettings{Token: "", PreferToken: false}, true); err != nil {
		t.Fatalf("SaveGitHubSettings clear: %v", err)
	}
	got, _ = st.GetGitHubSettings()
	if got.Token != "" {
		t.Fatalf("expected cleared token, got %q", got.Token)
	}
}

func TestGitHubSettingsSavePreserveAndFallback(t *testing.T) {
	const (
		expiredGHToken = "gho_expired_cli_token"
		freshGHToken   = "gho_fresh_cli_token"
		validPAT       = "github_pat_valid_fine_grained"
	)

	var currentGHToken = expiredGHToken
	var expiredCalls int

	rt := rtFunc(func(r *http.Request) (*http.Response, error) {
		switch r.Header.Get("Authorization") {
		case "Bearer " + validPAT:
			return jsonResp(http.StatusOK, map[string]string{"login": "octocat"}), nil
		case "Bearer " + freshGHToken:
			return jsonResp(http.StatusOK, map[string]string{"login": "octocat-gh"}), nil
		case "Bearer " + expiredGHToken:
			expiredCalls++
			return jsonResp(http.StatusUnauthorized, map[string]string{"message": "Bad credentials"}), nil
		default:
			return jsonResp(http.StatusUnauthorized, map[string]string{"message": "Bad credentials"}), nil
		}
	})

	wb, st := openTestProjectsStore(t)
	m := NewWithStore(st)
	m.gh.base = "https://github.test"
	m.gh.http = &http.Client{Transport: rt}
	m.gh.auth.ghToken = func(context.Context) (string, error) {
		return currentGHToken, nil
	}

	r := chi.NewRouter()
	m.MountUngated(r)

	doReq := func(method, path, body string, out any) int {
		t.Helper()
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, httptest.NewRequest(method, path, strings.NewReader(body)))
		if out != nil {
			if err := json.Unmarshal(rec.Body.Bytes(), out); err != nil {
				t.Fatalf("%s %s: decode %v (body=%s)", method, path, err, rec.Body.String())
			}
		}
		return rec.Code
	}

	// 1. Save a valid Fine-grained PAT (with surrounding whitespace) while prefer_token is false
	// and gh CLI returns an expired token. Validation passes, token is stored trimmed, sync outbox
	// records the change, and status must automatically fall back to the valid PAT instead of
	// staying stuck on the expired gh CLI token.
	var stResp githubStatus
	code := doReq(http.MethodPut, "/projects-hub/github/settings", `{"token":"  `+validPAT+`\n","prefer_token":false}`, &stResp)
	if code != http.StatusOK {
		t.Fatalf("save PAT: status=%d resp=%+v", code, stResp)
	}
	saved, err := st.GetGitHubSettings()
	if err != nil {
		t.Fatalf("GetGitHubSettings: %v", err)
	}
	if saved.Token != validPAT {
		t.Fatalf("saved token not trimmed: got %q, want %q", saved.Token, validPAT)
	}
	if !stResp.HasToken || stResp.User != "octocat" || stResp.Source != tokenSourcePAT || stResp.Error != "" {
		t.Fatalf("expected fallback to valid PAT after save, got %+v", stResp)
	}

	// Verify sync outbox recorded the preferences change on normal save (clear_token=false).
	var outboxCount int
	if err := wb.DB().QueryRow(`SELECT COUNT(*) FROM sync_outbox WHERE module=? AND entity_type='pref' AND entity_id='github'`, SyncModPreferences).Scan(&outboxCount); err != nil {
		t.Fatalf("query sync_outbox: %v", err)
	}
	if outboxCount == 0 {
		t.Fatalf("expected sync_outbox entry for github settings on save")
	}

	// Subsequent requests should skip the already-rejected expired gh token (no repeated 401).
	prevExpiredCalls := expiredCalls
	var stResp2 githubStatus
	if code := doReq(http.MethodGet, "/projects-hub/github/status", "", &stResp2); code != http.StatusOK {
		t.Fatalf("status 2: code=%d", code)
	}
	if stResp2.User != "octocat" || stResp2.Source != tokenSourcePAT || stResp2.Error != "" {
		t.Fatalf("status 2 unexpected: %+v", stResp2)
	}
	if expiredCalls != prevExpiredCalls {
		t.Fatalf("expected rejected gh token to be skipped, extra 401 calls=%d", expiredCalls-prevExpiredCalls)
	}

	// 2. Toggling prefer_token without re-entering the token must preserve the saved token!
	var stResp3 githubStatus
	code = doReq(http.MethodPut, "/projects-hub/github/settings", `{"prefer_token":true}`, &stResp3)
	if code != http.StatusOK {
		t.Fatalf("toggle prefer_token: status=%d", code)
	}
	saved, err = st.GetGitHubSettings()
	if err != nil {
		t.Fatalf("GetGitHubSettings after toggle: %v", err)
	}
	if saved.Token != validPAT || !saved.PreferToken {
		t.Fatalf("toggling prefer_token wiped token: got %+v", saved)
	}
	if !stResp3.HasToken || !stResp3.PreferToken || stResp3.User != "octocat" || stResp3.Error != "" {
		t.Fatalf("status after toggle unexpected: %+v", stResp3)
	}

	// 3. Invalid PAT on save must return 400 and NOT overwrite the working saved token.
	code = doReq(http.MethodPut, "/projects-hub/github/settings", `{"token":"github_pat_bad","prefer_token":true}`, nil)
	if code != http.StatusBadRequest {
		t.Fatalf("invalid PAT should return 400, got %d", code)
	}
	saved, _ = st.GetGitHubSettings()
	if saved.Token != validPAT {
		t.Fatalf("invalid save overwrote token: %+v", saved)
	}

	// 4. Turning prefer_token back off + refreshing gh CLI to a new token uses gh again.
	currentGHToken = freshGHToken
	var stResp4 githubStatus
	if code := doReq(http.MethodPut, "/projects-hub/github/settings", `{"prefer_token":false}`, &stResp4); code != http.StatusOK {
		t.Fatalf("disable prefer_token: code=%d", code)
	}
	if stResp4.Source != tokenSourceGH || stResp4.User != "octocat-gh" || stResp4.Error != "" {
		t.Fatalf("expected fresh gh token to be used when prefer_token=false, got %+v", stResp4)
	}

	// 5. clear_token=true clears the stored token.
	var stResp5 githubStatus
	if code := doReq(http.MethodPut, "/projects-hub/github/settings", `{"clear_token":true,"prefer_token":false}`, &stResp5); code != http.StatusOK {
		t.Fatalf("clear token: code=%d", code)
	}
	saved, _ = st.GetGitHubSettings()
	if saved.Token != "" {
		t.Fatalf("expected cleared token, got %q", saved.Token)
	}
	if stResp5.HasToken {
		t.Fatalf("expected HasToken=false after clear, got %+v", stResp5)
	}
}
