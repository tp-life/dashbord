package projects

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"encoding/pem"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"dashbord/internal/events"
	"dashbord/internal/store"

	"github.com/go-chi/chi/v5"
	"golang.org/x/crypto/ssh"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func handlerRoundTripper(h http.Handler) http.RoundTripper {
	return roundTripFunc(func(r *http.Request) (*http.Response, error) {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		return rec.Result(), nil
	})
}

func newTestProjectsRouter(t *testing.T, rt http.RoundTripper) (*Module, chi.Router) {
	t.Helper()
	st := testStore(t)
	m := New(st)
	m.Events = events.New()
	m.testTransport = rt
	m.gh.auth.ghToken = func(context.Context) (string, error) { return "", errors.New("no gh") }
	if rt != nil {
		m.gh.http = &http.Client{Transport: rt}
	}
	m.Detect = func(dir string) (string, string) {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return "binary", "go build ./..."
		}
		return "script", ""
	}
	r := chi.NewRouter()
	m.MountUngated(r)
	m.Mount(r)
	t.Cleanup(func() { _ = m.Close() })
	return m, r
}

func doJSONReq(t *testing.T, r http.Handler, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var rd *bytes.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal body: %v", err)
		}
		rd = bytes.NewReader(raw)
	} else {
		rd = bytes.NewReader(nil)
	}
	req := httptest.NewRequest(method, path, rd)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	return rec
}

func TestRemoteProvidersGitHubGitLabGitea(t *testing.T) {
	mux := http.NewServeMux()

	// GitHub API mock
	mux.HandleFunc("/user", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer gh-valid-tok" {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"message":"Bad credentials"}`))
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"login": "octocat"})
	})
	mux.HandleFunc("/user/repos", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer gh-valid-tok" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_ = json.NewEncoder(w).Encode([]map[string]any{
			{
				"full_name":      "octocat/hello-world",
				"name":           "hello-world",
				"description":    "Demo repo",
				"language":       "Go",
				"clone_url":      "https://github.com/octocat/hello-world.git",
				"ssh_url":        "git@github.com:octocat/hello-world.git",
				"html_url":       "https://github.com/octocat/hello-world",
				"default_branch": "main",
				"private":        true,
				"updated_at":     time.Now().UTC(),
				"owner":          map[string]any{"login": "octocat"},
			},
			{
				"full_name":      "org-x/public-tool",
				"name":           "public-tool",
				"description":    "CLI tool",
				"language":       "Rust",
				"clone_url":      "https://github.com/org-x/public-tool.git",
				"ssh_url":        "git@github.com:org-x/public-tool.git",
				"html_url":       "https://github.com/org-x/public-tool",
				"default_branch": "main",
				"private":        false,
				"updated_at":     time.Now().UTC(),
				"owner":          map[string]any{"login": "org-x"},
			},
		})
	})

	// GitLab API mock
	mux.HandleFunc("/api/v4/user", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("PRIVATE-TOKEN") != "glpat-valid" {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"message":"401 Unauthorized"}`))
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"username": "gl-dev"})
	})
	mux.HandleFunc("/api/v4/projects", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("PRIVATE-TOKEN") != "glpat-valid" {
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"message":"forbidden"}`))
			return
		}
		if r.URL.Query().Get("membership") != "true" {
			t.Errorf("expected membership=true in gitlab query, got %s", r.URL.RawQuery)
		}
		w.Header().Set("X-Next-Page", "2")
		_ = json.NewEncoder(w).Encode([]map[string]any{
			{
				"name":                "backend-api",
				"path_with_namespace": "team/backend-api",
				"description":         "Internal service",
				"http_url_to_repo":    "https://gitlab.example.com/team/backend-api.git",
				"ssh_url_to_repo":     "git@gitlab.example.com:team/backend-api.git",
				"web_url":             "https://gitlab.example.com/team/backend-api",
				"default_branch":      "main",
				"visibility":          "private",
				"archived":            false,
				"last_activity_at":    time.Now().UTC(),
				"namespace":           map[string]any{"full_path": "team"},
			},
		})
	})

	// Gitea / Forgejo API mock
	mux.HandleFunc("/api/v1/user", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "token gitea-valid" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"login": "gitea-admin"})
	})
	mux.HandleFunc("/api/v1/user/repos", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode([]map[string]any{
			{
				"full_name":      "gitea-admin/homelab",
				"name":           "homelab",
				"description":    "Home lab configs",
				"language":       "Shell",
				"clone_url":      "https://git.home.lan/gitea-admin/homelab.git",
				"ssh_url":        "git@git.home.lan:gitea-admin/homelab.git",
				"html_url":       "https://git.home.lan/gitea-admin/homelab",
				"default_branch": "master",
				"private":        true,
				"updated_at":     time.Now().UTC(),
				"owner":          map[string]any{"login": "gitea-admin"},
			},
		})
	})
	mux.HandleFunc("/api/v1/repos/search", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ok": true,
			"data": []map[string]any{
				{
					"full_name":      "gitea-admin/notes-sync",
					"name":           "notes-sync",
					"clone_url":      "https://git.home.lan/gitea-admin/notes-sync.git",
					"ssh_url":        "git@git.home.lan:gitea-admin/notes-sync.git",
					"html_url":       "https://git.home.lan/gitea-admin/notes-sync",
					"default_branch": "main",
					"private":        false,
					"updated_at":     time.Now().UTC(),
					"owner":          map[string]any{"login": "gitea-admin"},
				},
			},
		})
	})

	m, r := newTestProjectsRouter(t, handlerRoundTripper(mux))

	// Pre-register one project so we verify managed project_id annotation
	existingProj, err := m.st.CreateProject(store.Project{Name: "hello-world", Kind: store.ProjectKindCode})
	if err != nil {
		t.Fatal(err)
	}
	ghName := "octocat/hello-world"
	_, _ = m.st.UpdateProjectMeta(existingProj.ID, store.ProjectMeta{GithubRepo: &ghName})

	// 1. Bad token must be rejected during account creation
	rec := doJSONReq(t, r, http.MethodPost, "/projects-hub/git-accounts", map[string]any{
		"name":     "Bad GH",
		"provider": "github",
		"token":    "wrong-token",
	})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid token, got %d: %s", rec.Code, rec.Body.String())
	}

	// 2. Create GitHub, GitLab, Gitea accounts
	createAcct := func(payload map[string]any) GitAccountView {
		rec := doJSONReq(t, r, http.MethodPost, "/projects-hub/git-accounts", payload)
		if rec.Code != http.StatusCreated {
			t.Fatalf("create account failed (%d): %s", rec.Code, rec.Body.String())
		}
		if strings.Contains(rec.Body.String(), payload["token"].(string)) {
			t.Fatalf("raw token leaked in create response: %s", rec.Body.String())
		}
		var v GitAccountView
		if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil {
			t.Fatalf("decode account: %v", err)
		}
		return v
	}

	ghAcct := createAcct(map[string]any{
		"name":     "Personal GH",
		"provider": "github",
		"token":    "gh-valid-tok",
	})
	if ghAcct.Username != "octocat" || !ghAcct.HasToken {
		t.Fatalf("unexpected gh account: %+v", ghAcct)
	}

	glAcct := createAcct(map[string]any{
		"name":     "Corp GitLab",
		"provider": "gitlab",
		"base_url": "https://gitlab.example.com",
		"token":    "glpat-valid",
	})
	if glAcct.Username != "gl-dev" {
		t.Fatalf("unexpected gitlab account: %+v", glAcct)
	}

	gtAcct := createAcct(map[string]any{
		"name":     "Home Gitea",
		"provider": "gitea",
		"base_url": "https://git.home.lan",
		"token":    "gitea-valid",
	})
	if gtAcct.Username != "gitea-admin" {
		t.Fatalf("unexpected gitea account: %+v", gtAcct)
	}

	// List accounts must include builtin + 3 custom, never raw tokens
	listRec := doJSONReq(t, r, http.MethodGet, "/projects-hub/git-accounts", nil)
	if listRec.Code != http.StatusOK {
		t.Fatalf("list accounts: %d %s", listRec.Code, listRec.Body.String())
	}
	if strings.Contains(listRec.Body.String(), "gh-valid-tok") || strings.Contains(listRec.Body.String(), "glpat-valid") {
		t.Fatal("raw token leaked in list accounts response")
	}
	var accts []GitAccountView
	if err := json.Unmarshal(listRec.Body.Bytes(), &accts); err != nil || len(accts) != 4 {
		t.Fatalf("expected 4 accounts (builtin + 3), got %d (err=%v)", len(accts), err)
	}

	// 3. GitHub repo listing & managed project_id + query filter
	ghReposRec := doJSONReq(t, r, http.MethodGet, "/projects-hub/git-accounts/"+ghAcct.ID+"/repos", nil)
	if ghReposRec.Code != http.StatusOK {
		t.Fatalf("gh repos: %d %s", ghReposRec.Code, ghReposRec.Body.String())
	}
	var ghRes RepoListResult
	_ = json.Unmarshal(ghReposRec.Body.Bytes(), &ghRes)
	if len(ghRes.Repos) != 2 || ghRes.Repos[0].ProjectID != existingProj.ID || ghRes.Repos[1].ProjectID != "" {
		t.Fatalf("unexpected gh repos: %+v", ghRes.Repos)
	}

	// Filter by query + owner
	ghSearchRec := doJSONReq(t, r, http.MethodGet, "/projects-hub/git-accounts/"+ghAcct.ID+"/repos?q=rust&owner=org-x", nil)
	var ghSearch RepoListResult
	_ = json.Unmarshal(ghSearchRec.Body.Bytes(), &ghSearch)
	if len(ghSearch.Repos) != 1 || ghSearch.Repos[0].Name != "public-tool" {
		t.Fatalf("unexpected filtered gh repos: %+v", ghSearch.Repos)
	}

	// 4. GitLab repo listing & X-Next-Page pagination
	glReposRec := doJSONReq(t, r, http.MethodGet, "/projects-hub/git-accounts/"+glAcct.ID+"/repos?q=backend", nil)
	if glReposRec.Code != http.StatusOK {
		t.Fatalf("gl repos: %d %s", glReposRec.Code, glReposRec.Body.String())
	}
	var glRes RepoListResult
	_ = json.Unmarshal(glReposRec.Body.Bytes(), &glRes)
	if len(glRes.Repos) != 1 || glRes.Repos[0].FullName != "team/backend-api" || !glRes.Repos[0].Private || !glRes.HasMore {
		t.Fatalf("unexpected gitlab repos: %+v", glRes)
	}

	// 5. Gitea list + search
	gtReposRec := doJSONReq(t, r, http.MethodGet, "/projects-hub/git-accounts/"+gtAcct.ID+"/repos", nil)
	var gtRes RepoListResult
	_ = json.Unmarshal(gtReposRec.Body.Bytes(), &gtRes)
	if len(gtRes.Repos) != 1 || gtRes.Repos[0].FullName != "gitea-admin/homelab" {
		t.Fatalf("unexpected gitea repos: %+v", gtRes)
	}
	gtSearchRec := doJSONReq(t, r, http.MethodGet, "/projects-hub/git-accounts/"+gtAcct.ID+"/repos?q=notes", nil)
	var gtSearch RepoListResult
	_ = json.Unmarshal(gtSearchRec.Body.Bytes(), &gtSearch)
	if len(gtSearch.Repos) != 1 || gtSearch.Repos[0].Name != "notes-sync" {
		t.Fatalf("unexpected gitea search repos: %+v", gtSearch)
	}
}

func TestGitAuthIsolationAskpassSSHAndRedaction(t *testing.T) {
	m, _ := newTestProjectsRouter(t, nil)
	m.ProxyResolver = func(context.Context) (string, error) { return "127.0.0.1:17890", nil }

	secretToken := "ghp_SuperSecretToken987654"
	acct, err := m.st.CreateGitAccount(store.GitAccountInput{
		Name:     "Secret GH",
		Provider: store.GitProviderGitHub,
		Username: "alice",
		Token:    secretToken,
	})
	if err != nil {
		t.Fatal(err)
	}

	// 1. HTTPS + GIT_ASKPASS + proxy
	cfg, err := m.prepareGitExec(context.Background(), "https://github.com/alice/private.git", acct.ID, "", true)
	if err != nil {
		t.Fatalf("prepareGitExec https: %v", err)
	}
	var askpassPath string
	var hasEnvTok bool
	for _, kv := range cfg.env {
		if strings.HasPrefix(kv, "GIT_ASKPASS=") {
			askpassPath = strings.TrimPrefix(kv, "GIT_ASKPASS=")
		}
		if kv == "DASHBORD_GIT_TOKEN="+secretToken {
			hasEnvTok = true
		}
	}
	if askpassPath == "" || !hasEnvTok {
		t.Fatalf("expected GIT_ASKPASS and DASHBORD_GIT_TOKEN in env")
	}
	scriptBytes, err := os.ReadFile(askpassPath)
	if err != nil {
		t.Fatalf("read askpass script: %v", err)
	}
	if strings.Contains(string(scriptBytes), secretToken) {
		t.Fatal("askpass script MUST NOT contain raw token on disk")
	}
	joinedFlags := strings.Join(cfg.globalFlags, " ")
	if !strings.Contains(joinedFlags, "http.proxy=http://127.0.0.1:17890") || !strings.Contains(joinedFlags, "credential.helper=") {
		t.Fatalf("unexpected global flags: %v", cfg.globalFlags)
	}

	// Cleanup must delete temp askpass script
	cfg.cleanup()
	if _, err := os.Stat(askpassPath); !os.IsNotExist(err) {
		t.Fatalf("expected askpass script deleted on cleanup, err=%v", err)
	}

	// 2. Output redaction in CloneTask
	task := &CloneTask{secrets: cfg.secrets}
	_, _ = task.Write([]byte("fatal: auth failed for https://alice:" + secretToken + "@github.com/a/b.git\n"))
	out, _, _ := task.output(0)
	if strings.Contains(out, secretToken) || !strings.Contains(out, "***") {
		t.Fatalf("token not redacted from clone output: %q", out)
	}

	// 3. Managed SSH key isolation
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	block, err := ssh.MarshalPrivateKey(priv, "")
	if err != nil {
		t.Fatal(err)
	}
	pemKey := string(pem.EncodeToMemory(block))
	sshKey, err := m.st.CreateSSHKey(store.SSHKeyInput{Name: "Deploy Key", PrivateKey: pemKey})
	if err != nil {
		t.Fatal(err)
	}

	sshCfg, err := m.prepareGitExec(context.Background(), "git@git.example.com:team/repo.git", "", sshKey.ID, false)
	if err != nil {
		t.Fatalf("prepareGitExec ssh: %v", err)
	}
	var sshCmd string
	for _, kv := range sshCfg.env {
		if strings.HasPrefix(kv, "GIT_SSH_COMMAND=") {
			sshCmd = strings.TrimPrefix(kv, "GIT_SSH_COMMAND=")
		}
	}
	if !strings.Contains(sshCmd, "IdentitiesOnly=yes") || !strings.Contains(sshCmd, "StrictHostKeyChecking=accept-new") || !strings.Contains(sshCmd, "id_key") {
		t.Fatalf("unexpected GIT_SSH_COMMAND: %s", sshCmd)
	}
	// Verify key file permissions are 0600 and removed on cleanup
	start := strings.Index(sshCmd, "'")
	end := strings.Index(sshCmd[start+1:], "'")
	keyFile := sshCmd[start+1 : start+1+end]
	fi, err := os.Stat(keyFile)
	if err != nil {
		t.Fatalf("stat temp ssh key: %v", err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("temp ssh key mode = %o, want 0600", fi.Mode().Perm())
	}
	sshCfg.cleanup()
	if _, err := os.Stat(keyFile); !os.IsNotExist(err) {
		t.Fatalf("expected temp ssh key removed on cleanup")
	}
}

func TestPathTraversalAndConflictValidation(t *testing.T) {
	root := t.TempDir()
	// Non-empty directory conflict
	nonEmpty := filepath.Join(root, "existing-app")
	if err := os.MkdirAll(nonEmpty, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(nonEmpty, "README.md"), []byte("hi"), 0o644); err != nil {
		t.Fatal(err)
	}

	badNames := []string{"", ".", "..", "../escape", "a/b", `a\b`, "-evil", "existing-app"}
	for _, n := range badNames {
		if _, _, err := resolveCloneTarget(root, n); err == nil {
			t.Errorf("expected error for dir name %q, got nil", n)
		}
	}

	// Empty existing directory is allowed
	emptyDir := filepath.Join(root, "empty-app")
	_ = os.MkdirAll(emptyDir, 0o755)
	if got, existed, err := resolveCloneTarget(root, "empty-app"); err != nil || !existed || got != emptyDir {
		t.Fatalf("empty dir should succeed: got=%q existed=%v err=%v", got, existed, err)
	}

	// URL injection, remote-helper, option-host, and embedded-credential rejection
	for _, badURL := range []string{
		"", "--upload-pack=sh", "-u", "not a url", "ftp://example.com/repo.git",
		"ext::sh% -c% id", "fd::123", "git@-oProxyCommand=id:owner/repo.git",
		"ssh://-oProxyCommand=id/owner/repo.git", "https://user:secret@github.com/owner/repo.git",
	} {
		if _, err := validateCloneURL(badURL); err == nil {
			t.Errorf("expected error for invalid URL %q", badURL)
		}
	}

	// Proxy address validation
	for _, badProxy := range []string{"", "127.0.0.1", "127.0.0.1:7890;id", "127.0.0.1:7890'foo"} {
		if _, err := validateProxyAddr(badProxy); err == nil {
			t.Errorf("expected error for invalid proxy addr %q", badProxy)
		}
	}
	if got, err := validateProxyAddr("127.0.0.1:7890"); err != nil || got != "127.0.0.1:7890" {
		t.Fatalf("valid proxy addr rejected: %q %v", got, err)
	}

	// Concurrent target reservation prevents duplicate-name clone race
	var cm cloneManager
	if err := cm.reserve(filepath.Join(root, "dup"), "proj-1"); err != nil {
		t.Fatalf("first reserve failed: %v", err)
	}
	if err := cm.reserve(filepath.Join(root, "dup"), "proj-2"); err == nil {
		t.Fatal("expected duplicate targetDir reserve to fail")
	}
	if err := cm.reserve(filepath.Join(root, "other"), "proj-1"); err == nil {
		t.Fatal("expected duplicate projectID reserve to fail")
	}
	cm.release(filepath.Join(root, "dup"), "proj-1")
	if err := cm.reserve(filepath.Join(root, "dup"), "proj-1"); err != nil {
		t.Fatalf("reserve after release failed: %v", err)
	}
}

func createBareGitRepo(t *testing.T, name string) (bareURL string, workDir string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	base := t.TempDir()
	bare := filepath.Join(base, name+".git")
	work := filepath.Join(base, "seed")
	run := func(dir string, args ...string) {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Tester", "GIT_AUTHOR_EMAIL=t@example.com",
			"GIT_COMMITTER_NAME=Tester", "GIT_COMMITTER_EMAIL=t@example.com",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	_ = os.MkdirAll(bare, 0o755)
	_ = os.MkdirAll(work, 0o755)
	run(bare, "init", "--bare")
	run(work, "init")
	run(work, "checkout", "-b", "main")
	_ = os.WriteFile(filepath.Join(work, "go.mod"), []byte("module example.com/"+name+"\n\ngo 1.22\n"), 0o644)
	_ = os.WriteFile(filepath.Join(work, "main.go"), []byte("package main\nfunc main(){}\n"), 0o644)
	run(work, "add", ".")
	run(work, "commit", "-m", "initial commit")
	run(work, "remote", "add", "origin", bare)
	run(work, "push", "-u", "origin", "main")
	run(bare, "symbolic-ref", "HEAD", "refs/heads/main")
	return "file://" + bare, work
}

func waitCloneTask(t *testing.T, r http.Handler, taskID string) CloneTaskInfo {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		rec := doJSONReq(t, r, http.MethodGet, "/projects-hub/clone-tasks/"+taskID, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("get clone task: %d %s", rec.Code, rec.Body.String())
		}
		var resp struct {
			Task   CloneTaskInfo `json:"task"`
			Output string        `json:"output"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &resp)
		if resp.Task.Status != "running" {
			return resp.Task
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("clone task %s timed out", taskID)
	return CloneTaskInfo{}
}

func TestE2ECloneReferenceAndBindLocal(t *testing.T) {
	bareURL, seedWork := createBareGitRepo(t, "sample-svc")
	m, r := newTestProjectsRouter(t, nil)
	targetRoot := t.TempDir()

	// 1. Direct Clone & Import via file:// URL
	rec := doJSONReq(t, r, http.MethodPost, "/projects-hub/remote/import", map[string]any{
		"mode":        "clone",
		"target_root": targetRoot,
		"items": []map[string]any{
			{"name": "sample-svc", "repo_url": bareURL, "default_branch": "main"},
		},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("remote clone import failed: %d %s", rec.Code, rec.Body.String())
	}
	var cloneResp struct {
		Mode  string          `json:"mode"`
		Tasks []CloneTaskInfo `json:"tasks"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &cloneResp)
	if len(cloneResp.Tasks) != 1 {
		t.Fatalf("expected 1 clone task, got %d", len(cloneResp.Tasks))
	}
	doneTask := waitCloneTask(t, r, cloneResp.Tasks[0].ID)
	if doneTask.Status != "success" || doneTask.ProjectID == "" {
		t.Fatalf("clone failed: %+v", doneTask)
	}

	proj, err := m.st.GetProject(doneTask.ProjectID)
	if err != nil {
		t.Fatalf("GetProject: %v", err)
	}
	if proj.LocalDir != filepath.Join(targetRoot, "sample-svc") || proj.ServiceType != "binary" || proj.BuildCommand != "go build ./..." {
		t.Fatalf("unexpected cloned project: %+v", proj)
	}
	if proj.Git == nil || !proj.Git.IsRepo || proj.Git.Branch != "main" {
		t.Fatalf("expected refreshed git snapshot, got %+v", proj.Git)
	}
	// Verify .git/config has no leaked proxy or token
	gitCfgRaw, _ := os.ReadFile(filepath.Join(proj.LocalDir, ".git", "config"))
	if strings.Contains(string(gitCfgRaw), "proxy") || strings.Contains(string(gitCfgRaw), "token") {
		t.Fatalf("unexpected proxy/token in .git/config:\n%s", gitCfgRaw)
	}

	// 2. Reference-only import (no local_dir) -> verify no error alerts and CI endpoint works
	bareURL2, _ := createBareGitRepo(t, "remote-only-app")
	refRec := doJSONReq(t, r, http.MethodPost, "/projects-hub/remote/import", map[string]any{
		"mode": "reference",
		"items": []map[string]any{
			{
				"name":           "remote-only-app",
				"repo_url":       bareURL2,
				"default_branch": "main",
				"github_repo":    "acme/remote-only-app",
			},
		},
	})
	if refRec.Code != http.StatusOK {
		t.Fatalf("reference import failed: %d %s", refRec.Code, refRec.Body.String())
	}
	var refResp struct {
		Mode    string                  `json:"mode"`
		Results []remoteImportRefResult `json:"results"`
	}
	_ = json.Unmarshal(refRec.Body.Bytes(), &refResp)
	if len(refResp.Results) != 1 || refResp.Results[0].Project == nil || refResp.Results[0].Project.LocalDir != "" {
		t.Fatalf("unexpected reference import result: %+v", refResp)
	}
	refProj := refResp.Results[0].Project
	if refProj.Git != nil && refProj.Git.Error != "" {
		t.Fatalf("remote-reference project should not have git error, got %q", refProj.Git.Error)
	}

	// Summary must NOT emit a warning alert for remote-reference project
	sum, err := m.Summary(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, al := range sum.Alerts {
		if strings.Contains(al.ID, refProj.ID) {
			t.Fatalf("unexpected alert for remote-reference project: %+v", al)
		}
	}

	// /ci/local must return 200 with github_repo for remote-reference project
	ciRec := doJSONReq(t, r, http.MethodGet, "/projects-hub/"+refProj.ID+"/ci/local", nil)
	if ciRec.Code != http.StatusOK {
		t.Fatalf("ci/local for remote-ref failed: %d %s", ciRec.Code, ciRec.Body.String())
	}

	// Deduplication on second reference import
	dupRec := doJSONReq(t, r, http.MethodPost, "/projects-hub/remote/import", map[string]any{
		"mode":  "reference",
		"items": []map[string]any{{"repo_url": bareURL2}},
	})
	var dupResp struct {
		Results []remoteImportRefResult `json:"results"`
	}
	_ = json.Unmarshal(dupRec.Body.Bytes(), &dupResp)
	if len(dupResp.Results) != 1 || !dupResp.Results[0].Existed || dupResp.Results[0].Project.ID != refProj.ID {
		t.Fatalf("expected deduplicated existing project, got %+v", dupResp)
	}

	// 3. One-click clone on remote-reference project -> transitions same project to local repo
	oneClickRec := doJSONReq(t, r, http.MethodPost, "/projects-hub/"+refProj.ID+"/clone", map[string]any{
		"target_root": targetRoot,
	})
	if oneClickRec.Code != http.StatusOK {
		t.Fatalf("one-click clone failed: %d %s", oneClickRec.Code, oneClickRec.Body.String())
	}
	var oneTask CloneTaskInfo
	_ = json.Unmarshal(oneClickRec.Body.Bytes(), &oneTask)
	oneDone := waitCloneTask(t, r, oneTask.ID)
	if oneDone.Status != "success" || oneDone.ProjectID != refProj.ID {
		t.Fatalf("one-click clone did not succeed: %+v", oneDone)
	}
	afterClone, err := m.st.GetProject(refProj.ID)
	if err != nil {
		t.Fatal(err)
	}
	if afterClone.LocalDir != filepath.Join(targetRoot, "remote-only-app") || afterClone.Git == nil || !afterClone.Git.IsRepo {
		t.Fatalf("project not updated after one-click clone: %+v", afterClone)
	}

	// 4. Bind existing local directory to a remote-reference project (and conflict check)
	ref3, _ := m.st.CreateProject(store.Project{Name: "bind-me", Kind: store.ProjectKindCode})
	remoteStr := "https://github.com/acme/bind-me.git"
	_, _ = m.st.UpdateProjectMeta(ref3.ID, store.ProjectMeta{RepoRemote: &remoteStr})

	// Binding a dir already owned by proj -> 409 Conflict
	conflictRec := doJSONReq(t, r, http.MethodPost, "/projects-hub/"+ref3.ID+"/bind-local", map[string]any{
		"local_dir": proj.LocalDir,
	})
	if conflictRec.Code != http.StatusConflict {
		t.Fatalf("expected 409 conflict when binding owned dir, got %d: %s", conflictRec.Code, conflictRec.Body.String())
	}

	// Binding seedWork (unowned valid git repo) -> 200 OK
	bindRec := doJSONReq(t, r, http.MethodPost, "/projects-hub/"+ref3.ID+"/bind-local", map[string]any{
		"local_dir": seedWork,
	})
	if bindRec.Code != http.StatusOK {
		t.Fatalf("bind-local failed: %d %s", bindRec.Code, bindRec.Body.String())
	}
	var boundProj store.Project
	_ = json.Unmarshal(bindRec.Body.Bytes(), &boundProj)
	if boundProj.LocalDir == "" || boundProj.Git == nil || !boundProj.Git.IsRepo {
		t.Fatalf("unexpected bound project: %+v", boundProj)
	}
}

func TestBuiltinGitHubAccountErrorsAndShallowClone(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/user", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"login": "builtin-user"})
	})
	mux.HandleFunc("/user/repos", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("visibility") == "private" {
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"message":"API rate limit exceeded"}`))
			return
		}
		_ = json.NewEncoder(w).Encode([]map[string]any{
			{
				"full_name":      "builtin-user/dashbord",
				"name":           "dashbord",
				"clone_url":      "https://github.com/builtin-user/dashbord.git",
				"ssh_url":        "git@github.com:builtin-user/dashbord.git",
				"html_url":       "https://github.com/builtin-user/dashbord",
				"default_branch": "main",
				"private":        false,
				"updated_at":     time.Now().UTC(),
				"owner":          map[string]any{"login": "builtin-user"},
			},
		})
	})

	m, r := newTestProjectsRouter(t, handlerRoundTripper(mux))
	m.gh.auth.ghToken = func(context.Context) (string, error) { return "gh-cli-tok", nil }

	// Builtin GitHub repos listing works
	rec := doJSONReq(t, r, http.MethodGet, "/projects-hub/git-accounts/builtin-github/repos", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("builtin-github repos: %d %s", rec.Code, rec.Body.String())
	}
	var res RepoListResult
	_ = json.Unmarshal(rec.Body.Bytes(), &res)
	if len(res.Repos) != 1 || res.Repos[0].FullName != "builtin-user/dashbord" {
		t.Fatalf("unexpected builtin repos: %+v", res)
	}

	// Rate limit 403 surfaces friendly message
	rlRec := doJSONReq(t, r, http.MethodGet, "/projects-hub/git-accounts/builtin-github/repos?visibility=private", nil)
	if rlRec.Code != http.StatusBadGateway || !strings.Contains(rlRec.Body.String(), "速率限制") {
		t.Fatalf("expected 502 rate limit error, got %d: %s", rlRec.Code, rlRec.Body.String())
	}

	// Cannot delete builtin account
	delRec := doJSONReq(t, r, http.MethodDelete, "/projects-hub/git-accounts/builtin-github", nil)
	if delRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 deleting builtin account, got %d", delRec.Code)
	}

	// Shallow clone (depth=1) E2E
	bareURL, _ := createBareGitRepo(t, "shallow-repo")
	targetRoot := t.TempDir()
	cloneRec := doJSONReq(t, r, http.MethodPost, "/projects-hub/remote/import", map[string]any{
		"mode":        "clone",
		"target_root": targetRoot,
		"depth":       1,
		"items":       []map[string]any{{"name": "shallow-repo", "repo_url": bareURL}},
	})
	if cloneRec.Code != http.StatusOK {
		t.Fatalf("shallow clone start: %d %s", cloneRec.Code, cloneRec.Body.String())
	}
	var cResp struct {
		Tasks []CloneTaskInfo `json:"tasks"`
	}
	_ = json.Unmarshal(cloneRec.Body.Bytes(), &cResp)
	done := waitCloneTask(t, r, cResp.Tasks[0].ID)
	if done.Status != "success" || done.Depth != 1 {
		t.Fatalf("unexpected shallow clone result: %+v", done)
	}
}

