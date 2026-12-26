package projects

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
)

func TestCollabGitHubCustomAccountFallbackWithoutBuiltinToken(t *testing.T) {
	_, st := openTestProjectsStore(t)
	m := NewWithStore(st)
	m.gh.base = "https://github.test"
	m.gh.auth.ghToken = func(context.Context) (string, error) {
		return "", errors.New("gh not installed")
	}

	const customPAT = "ghp_custom_account_token"
	if _, err := st.CreateGitAccount(GitAccountInput{
		Name:     "Work GitHub",
		Provider: GitProviderGitHub,
		BaseURL:  "https://github.com",
		Username: "acme",
		Token:    customPAT,
	}); err != nil {
		t.Fatalf("CreateGitAccount: %v", err)
	}

	proj, err := st.CreateProject(Project{Name: "demo", Kind: ProjectKindCode})
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	remote := "https://github.com/acme/private-app.git"
	ghRepo := "acme/private-app"
	if _, err := st.UpdateProjectMeta(proj.ID, ProjectMeta{RepoRemote: &remote, GithubRepo: &ghRepo}); err != nil {
		t.Fatalf("UpdateProjectMeta: %v", err)
	}

	var gotAuth, gotPath, gotAPIVer string
	m.testTransport = rtFunc(func(r *http.Request) (*http.Response, error) {
		gotAuth = r.Header.Get("Authorization")
		gotPath = r.URL.Path
		gotAPIVer = r.Header.Get("X-GitHub-Api-Version")
		if gotAuth != "Bearer "+customPAT {
			return jsonResp(http.StatusNotFound, map[string]string{"message": "Not Found"}), nil
		}
		return jsonResp(http.StatusOK, []map[string]any{
			{
				"number":   7,
				"title":    "Fix collab",
				"state":    "open",
				"html_url": "https://github.com/acme/private-app/pull/7",
			},
		}), nil
	})

	r := chi.NewRouter()
	m.Mount(r)

	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/projects-hub/"+proj.ID+"/collab/prs?state=open", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("collab prs status=%d body=%s", rec.Code, rec.Body.String())
	}
	if gotAuth != "Bearer "+customPAT {
		t.Fatalf("expected custom account token header, got %q", gotAuth)
	}
	if gotPath != "/repos/acme/private-app/pulls" {
		t.Fatalf("unexpected request path %q", gotPath)
	}
	if gotAPIVer != githubAPIVer {
		t.Fatalf("expected X-GitHub-Api-Version %q, got %q", githubAPIVer, gotAPIVer)
	}
	var payload struct {
		PRs []RemotePR `json:"prs"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if len(payload.PRs) != 1 || payload.PRs[0].Number != 7 {
		t.Fatalf("unexpected PRs: %+v", payload.PRs)
	}
}

func TestPlatformGitHubAPIBaseVariants(t *testing.T) {
	_, st := openTestProjectsStore(t)
	m := NewWithStore(st)

	cases := []struct {
		name    string
		baseURL string
		want    string
	}{
		{"default github.com", "https://github.com", "https://api.github.com"},
		{"www.github.com", "https://www.github.com", "https://api.github.com"},
		{"api.github.com", "https://api.github.com", "https://api.github.com"},
		{"enterprise host", "https://git.corp.example", "https://git.corp.example/api/v3"},
		{"enterprise api/v3", "https://git.corp.example/api/v3", "https://git.corp.example/api/v3"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := m.githubAPIBase(ResolvedRemote{
				Provider:  GitProviderGitHub,
				AccountID: "custom-1",
				BaseURL:   tc.baseURL,
			})
			if got != tc.want {
				t.Fatalf("githubAPIBase(%q) = %q, want %q", tc.baseURL, got, tc.want)
			}
		})
	}
}

func TestPlatformCollabFallbackFromGHToSavedPAT(t *testing.T) {
	_, st := openTestProjectsStore(t)
	const (
		ghTok  = "gho_other_account"
		patTok = "github_pat_valid_repo_access"
	)
	if err := st.SaveGitHubSettings(GitHubSettings{Token: patTok, PreferToken: false}, false); err != nil {
		t.Fatalf("SaveGitHubSettings: %v", err)
	}

	m := NewWithStore(st)
	m.gh.base = "https://github.test"
	m.gh.auth.ghToken = func(context.Context) (string, error) { return ghTok, nil }
	m.testTransport = rtFunc(func(r *http.Request) (*http.Response, error) {
		switch r.Header.Get("Authorization") {
		case "Bearer " + ghTok:
			return jsonResp(http.StatusNotFound, map[string]string{"message": "Not Found"}), nil
		case "Bearer " + patTok:
			return jsonResp(http.StatusOK, []map[string]any{
				{"number": 12, "title": "Private Issue", "state": "open", "html_url": "https://github.com/org/secret/issues/12"},
			}), nil
		default:
			return jsonResp(http.StatusUnauthorized, map[string]string{"message": "Bad credentials"}), nil
		}
	})

	proj, err := st.CreateProject(Project{Name: "secret", Kind: ProjectKindCode})
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	remote := "ssh://git@ssh.github.com:443/org/secret.git"
	if _, err := st.UpdateProjectMeta(proj.ID, ProjectMeta{RepoRemote: &remote}); err != nil {
		t.Fatalf("UpdateProjectMeta: %v", err)
	}

	r := chi.NewRouter()
	m.Mount(r)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/projects-hub/"+proj.ID+"/collab/issues?state=open", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected fallback to PAT to succeed, status=%d body=%s", rec.Code, rec.Body.String())
	}
	var payload struct {
		Issues []RemoteIssue `json:"issues"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(payload.Issues) != 1 || payload.Issues[0].Number != 12 {
		t.Fatalf("unexpected issues: %+v", payload.Issues)
	}
}

func TestPlatformGitHubErrorDiagnostics(t *testing.T) {
	_, st := openTestProjectsStore(t)
	m := NewWithStore(st)
	m.gh.base = "https://github.test"

	makeResp := func(status int, scopes string, msg string) *http.Response {
		h := http.Header{"Content-Type": []string{"application/json"}}
		if scopes != "<omit>" {
			h.Set("X-OAuth-Scopes", scopes)
		}
		b, _ := json.Marshal(map[string]string{"message": msg})
		return &http.Response{
			StatusCode: status,
			Header:     h,
			Body:       io.NopCloser(strings.NewReader(string(b))),
		}
	}

	t.Run("fine-grained PAT 404 explains repository access and PR/Issues permissions", func(t *testing.T) {
		m.testTransport = rtFunc(func(r *http.Request) (*http.Response, error) {
			return makeResp(http.StatusNotFound, "<omit>", "Not Found"), nil
		})
		rr := ResolvedRemote{
			Provider: GitProviderGitHub, BaseURL: "https://github.com", RepoPath: "tp-life/private-repo",
			AccountID: BuiltinGitHubAccountID, Token: "github_pat_limited", TokenSource: tokenSourcePAT, Authed: true,
		}
		_, err := m.listPlatformPRs(context.Background(), rr, "open")
		if err == nil || !strings.Contains(err.Error(), "Fine-grained Token") || !strings.Contains(err.Error(), "tp-life/private-repo") {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	t.Run("classic PAT 404 without repo scope names missing repo scope", func(t *testing.T) {
		m.testTransport = rtFunc(func(r *http.Request) (*http.Response, error) {
			return makeResp(http.StatusNotFound, "public_repo, read:user", "Not Found"), nil
		})
		rr := ResolvedRemote{
			Provider: GitProviderGitHub, BaseURL: "https://github.com", RepoPath: "tp-life/private-repo",
			AccountID: BuiltinGitHubAccountID, Token: "ghp_public_only", TokenSource: tokenSourcePAT, Authed: true,
		}
		_, err := m.listPlatformPRs(context.Background(), rr, "open")
		if err == nil || !strings.Contains(err.Error(), "repo 权限") || !strings.Contains(err.Error(), "public_repo") {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	t.Run("unauthenticated 404 prompts to configure Token", func(t *testing.T) {
		m.testTransport = rtFunc(func(r *http.Request) (*http.Response, error) {
			return makeResp(http.StatusNotFound, "<omit>", "Not Found"), nil
		})
		rr := ResolvedRemote{
			Provider: GitProviderGitHub, BaseURL: "https://github.com", RepoPath: "tp-life/private-repo",
			AccountID: BuiltinGitHubAccountID, Authed: false,
		}
		_, err := m.listPlatformPRs(context.Background(), rr, "open")
		if err == nil || !strings.Contains(err.Error(), "未配置有效 GitHub 凭据") {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	t.Run("fine-grained PAT 403 explains Pull requests / Issues permission", func(t *testing.T) {
		m.testTransport = rtFunc(func(r *http.Request) (*http.Response, error) {
			return makeResp(http.StatusForbidden, "<omit>", "Resource not accessible by personal access token"), nil
		})
		rr := ResolvedRemote{
			Provider: GitProviderGitHub, BaseURL: "https://github.com", RepoPath: "tp-life/private-repo",
			AccountID: BuiltinGitHubAccountID, Token: "github_pat_no_pr", TokenSource: tokenSourcePAT, Authed: true,
		}
		_, err := m.listPlatformPRs(context.Background(), rr, "open")
		if err == nil || !strings.Contains(err.Error(), "Pull requests / Issues") {
			t.Fatalf("unexpected error: %v", err)
		}
	})
}
