package projects

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"dashbord/internal/store"
)

func jsonResp(status int, body string) *http.Response {
	return &http.Response{
		StatusCode: status,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(body)),
	}
}

func TestPlatformGitLabAndGiteaAdapters(t *testing.T) {
	st, mod, h := newProjectsRouter(t)

	// 1. GitLab account + project
	glAcc, err := st.CreateGitAccount(store.GitAccountInput{
		Name:     "Corp GitLab",
		Provider: store.GitProviderGitLab,
		BaseURL:  "https://gitlab.example.com",
		Token:    "glpat-test",
	})
	if err != nil {
		t.Fatal(err)
	}
	glProj, err := st.CreateProject(store.Project{
		Name:         "Backend",
		Slug:         "backend",
		Kind:         store.ProjectKindCode,
		GitAccountID: glAcc.ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	remote := "https://gitlab.example.com/team/sub/backend.git"
	_, _ = st.UpdateProjectMeta(glProj.ID, store.ProjectMeta{RepoRemote: &remote})

	// 2. Gitea account + project
	gtAcc, err := st.CreateGitAccount(store.GitAccountInput{
		Name:     "Self Gitea",
		Provider: store.GitProviderGitea,
		BaseURL:  "https://git.local.dev",
		Token:    "gitea-tok",
	})
	if err != nil {
		t.Fatal(err)
	}
	gtProj, err := st.CreateProject(store.Project{
		Name:         "Tool",
		Slug:         "tool",
		Kind:         store.ProjectKindCode,
		GitAccountID: gtAcc.ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	gtRemote := "https://git.local.dev/alice/tool.git"
	_, _ = st.UpdateProjectMeta(gtProj.ID, store.ProjectMeta{RepoRemote: &gtRemote})

	mod.testTransport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		p := r.URL.Path
		switch {
		case strings.Contains(p, "/api/v4/projects/team%2Fsub%2Fbackend/merge_requests") || strings.Contains(p, "/api/v4/projects/team/sub/backend/merge_requests"):
			return jsonResp(200, `[{"iid":12,"title":"Add OAuth","state":"opened","draft":false,"source_branch":"feat/oauth","target_branch":"main","author":{"username":"bob"},"user_notes_count":3,"web_url":"https://gitlab.example.com/team/sub/backend/-/merge_requests/12","updated_at":"2026-12-15T00:00:00Z"}]`), nil
		case strings.Contains(p, "/issues") && r.Host == "gitlab.example.com":
			return jsonResp(200, `[{"iid":7,"title":"Fix cache","description":"Details","state":"opened","labels":["bug"],"author":{"username":"alice"},"user_notes_count":1,"web_url":"https://gitlab.example.com/team/sub/backend/-/issues/7","updated_at":"2026-12-15T00:00:00Z"}]`), nil
		case strings.Contains(p, "/pipelines/99/jobs") && r.Host == "gitlab.example.com":
			return jsonResp(200, `[{"id":501,"name":"test","stage":"verify","status":"failed","web_url":"https://gitlab.example.com/j/501"}]`), nil
		case strings.Contains(p, "/pipelines") && r.Host == "gitlab.example.com":
			return jsonResp(200, `[{"id":99,"iid":5,"status":"failed","ref":"main","sha":"abcdef123456","source":"push","web_url":"https://gitlab.example.com/p/99","created_at":"2026-12-15T00:00:00Z","updated_at":"2026-12-15T00:01:00Z"}]`), nil
		case strings.Contains(p, "/jobs/501/trace") && r.Host == "gitlab.example.com":
			return jsonResp(200, "FAIL TestAuth: expected 200 got 401\n"), nil
		case strings.Contains(p, "/releases") && r.Host == "gitlab.example.com" && r.Method == http.MethodPost:
			return jsonResp(201, `{"_links":{"self":"https://gitlab.example.com/team/sub/backend/-/releases/v1.0.0"}}`), nil
		case strings.Contains(p, "/actions/runs") && r.Host == "git.local.dev":
			return jsonResp(404, `{"message":"Not Found"}`), nil
		case strings.Contains(p, "/pulls") && r.Host == "git.local.dev":
			return jsonResp(200, `[{"number":3,"title":"Update docs","state":"open","draft":false,"merged":false,"html_url":"https://git.local.dev/alice/tool/pulls/3","comments":0,"head":{"ref":"docs"},"base":{"ref":"main"},"user":{"login":"alice"},"updated_at":"2026-12-15T00:00:00Z"}]`), nil
		default:
			return jsonResp(404, `{"message":"unmatched `+r.URL.String()+`"}`), nil
		}
	})

	// Capabilities check
	rec := doReq(t, h, "GET", "/api/projects-hub/"+glProj.ID+"/remote/capabilities", nil)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"provider":"gitlab"`) || !strings.Contains(rec.Body.String(), `"releases":true`) {
		t.Fatalf("gitlab capabilities mismatch: %d %s", rec.Code, rec.Body.String())
	}

	// GitLab MRs & Issues + Import Issue into Plan Task (idempotent)
	rec = doReq(t, h, "GET", "/api/projects-hub/"+glProj.ID+"/collab/prs", nil)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"Add OAuth"`) {
		t.Fatalf("gitlab prs failed: %d %s", rec.Code, rec.Body.String())
	}
	rec = doReq(t, h, "GET", "/api/projects-hub/"+glProj.ID+"/collab/issues", nil)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"Fix cache"`) {
		t.Fatalf("gitlab issues failed: %d %s", rec.Code, rec.Body.String())
	}
	rec = doReq(t, h, "POST", "/api/projects-hub/"+glProj.ID+"/collab/issues/7/import-task", map[string]any{
		"title": "Fix cache", "body": "Details", "web_url": "https://gitlab.example.com/team/sub/backend/-/issues/7",
	})
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"existed":false`) {
		t.Fatalf("import issue failed: %d %s", rec.Code, rec.Body.String())
	}
	rec = doReq(t, h, "POST", "/api/projects-hub/"+glProj.ID+"/collab/issues/7/import-task", map[string]any{
		"title": "Fix cache", "body": "Details", "web_url": "https://gitlab.example.com/team/sub/backend/-/issues/7",
	})
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"existed":true`) {
		t.Fatalf("duplicate import should return existed=true: %d %s", rec.Code, rec.Body.String())
	}

	// GitLab CI Runs, Jobs, Job Trace
	rec = doReq(t, h, "GET", "/api/projects-hub/"+glProj.ID+"/ci/runs", nil)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"conclusion":"failure"`) {
		t.Fatalf("gitlab ci runs failed: %d %s", rec.Code, rec.Body.String())
	}
	rec = doReq(t, h, "GET", "/api/projects-hub/"+glProj.ID+"/ci/runs/99/jobs", nil)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"verify / test"`) {
		t.Fatalf("gitlab ci jobs failed: %d %s", rec.Code, rec.Body.String())
	}
	rec = doReq(t, h, "GET", "/api/projects-hub/"+glProj.ID+"/ci/jobs/501/log", nil)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "FAIL TestAuth") {
		t.Fatalf("gitlab ci job log failed: %d %s", rec.Code, rec.Body.String())
	}

	// Gitea Actions 404 graceful degradation (returns 200 with ci_unavailable=true)
	rec = doReq(t, h, "GET", "/api/projects-hub/"+gtProj.ID+"/ci/runs", nil)
	if rec.Code != 200 {
		t.Fatalf("gitea 404 should degrade gracefully to 200, got %d %s", rec.Code, rec.Body.String())
	}
	var gtCI struct {
		CIUnavailable bool `json:"ci_unavailable"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &gtCI); err != nil || !gtCI.CIUnavailable {
		t.Fatalf("expected ci_unavailable=true for Gitea without Actions, got %s", rec.Body.String())
	}

	// Gitea PR list
	rec = doReq(t, h, "GET", "/api/projects-hub/"+gtProj.ID+"/collab/prs", nil)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"Update docs"`) {
		t.Fatalf("gitea prs failed: %d %s", rec.Code, rec.Body.String())
	}
}
