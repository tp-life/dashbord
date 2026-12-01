package projects

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"dashbord/internal/events"
	"dashbord/internal/store"
)

func TestGitHubAuthOrder(t *testing.T) {
	st := testStore(t)
	a := newGitHubAuth(st)
	ghOK := true
	a.ghToken = func(context.Context) (string, error) {
		if ghOK {
			return "gh-token", nil
		}
		return "", errors.New("not logged in")
	}
	ctx := context.Background()

	if tok, src, err := a.token(ctx); err != nil || tok != "gh-token" || src != tokenSourceGH {
		t.Fatalf("gh first: %q %q %v", tok, src, err)
	}
	ghOK = false
	a.forget()
	if _, _, err := a.token(ctx); !errors.Is(err, errNoGitHubAuth) {
		t.Fatalf("no auth: %v", err)
	}
	if err := st.SaveGitHubSettings(store.GitHubSettings{Token: "pat"}, false); err != nil {
		t.Fatal(err)
	}
	if tok, src, _ := a.token(ctx); tok != "pat" || src != tokenSourcePAT {
		t.Fatalf("pat fallback: %q %q", tok, src)
	}
	// Prefer the token even while gh works.
	ghOK = true
	if err := st.SaveGitHubSettings(store.GitHubSettings{PreferToken: true}, false); err != nil {
		t.Fatal(err)
	}
	if tok, src, _ := a.token(ctx); tok != "pat" || src != tokenSourcePAT {
		t.Fatalf("prefer token: %q %q (empty token keeps the saved one)", tok, src)
	}
	if err := st.SaveGitHubSettings(store.GitHubSettings{}, true); err != nil {
		t.Fatal(err)
	}
	if cfg, _ := st.GetGitHubSettings(); cfg.Token != "" {
		t.Fatal("token not cleared")
	}
}

// fakeGitHub serves the few endpoints the module uses.
type fakeGitHub struct {
	mu       sync.Mutex
	runs     []WorkflowRun
	auth     []string
	reruns   []string
	dispatch []map[string]any
}

func (f *fakeGitHub) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/user", func(w http.ResponseWriter, r *http.Request) {
		f.record(r)
		if r.Header.Get("Authorization") == "Bearer bad" {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"message":"Bad credentials"}`))
			return
		}
		_, _ = w.Write([]byte(`{"login":"octo"}`))
	})
	mux.HandleFunc("/repos/o/r/actions/runs", func(w http.ResponseWriter, r *http.Request) {
		f.record(r)
		f.mu.Lock()
		defer f.mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{"total_count": len(f.runs), "workflow_runs": f.runs})
	})
	mux.HandleFunc("/repos/o/r/actions/runs/7/rerun-failed-jobs", func(w http.ResponseWriter, r *http.Request) {
		f.record(r)
		f.mu.Lock()
		f.reruns = append(f.reruns, r.Method+" "+r.URL.Path)
		f.mu.Unlock()
		w.WriteHeader(http.StatusCreated)
	})
	mux.HandleFunc("/repos/o/r/actions/workflows/go.yml/dispatches", func(w http.ResponseWriter, r *http.Request) {
		f.record(r)
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.mu.Lock()
		f.dispatch = append(f.dispatch, body)
		f.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("/repos/o/r/actions/jobs/9/logs", func(w http.ResponseWriter, r *http.Request) {
		f.record(r)
		http.Redirect(w, r, "/signed-log", http.StatusFound)
	})
	mux.HandleFunc("/signed-log", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("step 1\nstep 2\n"))
	})
	return mux
}

func (f *fakeGitHub) record(r *http.Request) {
	f.mu.Lock()
	f.auth = append(f.auth, r.Header.Get("Authorization"))
	f.mu.Unlock()
}

func (f *fakeGitHub) setRuns(rs ...WorkflowRun) {
	f.mu.Lock()
	f.runs = rs
	f.mu.Unlock()
}

func ghRun(id int64, status, conclusion string) WorkflowRun {
	r := WorkflowRun{ID: id, Name: "Go", WorkflowID: 3, HeadBranch: "main", HeadSHA: "abc1234def", Status: status, Conclusion: conclusion, RunNumber: int(id), DisplayTitle: "commit"}
	return r
}

func newCIModule(t *testing.T) (*Module, *fakeGitHub, *store.Project, *[]events.Event) {
	t.Helper()
	st := testStore(t)
	fake := &fakeGitHub{}
	srv := httptest.NewServer(fake.handler())
	t.Cleanup(srv.Close)
	m := New(st)
	m.gh.base = srv.URL
	m.gh.auth.ghToken = func(context.Context) (string, error) { return "gh-token", nil }
	bus := events.New()
	var got []events.Event
	var mu sync.Mutex
	bus.Tap(func(ev events.Event) {
		if ev.Type == TypeCIFinished {
			mu.Lock()
			got = append(got, ev)
			mu.Unlock()
		}
	})
	m.Events = bus
	p, err := st.CreateProject(store.Project{Name: "demo", LocalDir: t.TempDir(), Kind: store.ProjectKindCode})
	if err != nil {
		t.Fatal(err)
	}
	repo, branch := "o/r", "main"
	if p, err = st.UpdateProjectMeta(p.ID, store.ProjectMeta{GithubRepo: &repo, DefaultBranch: &branch}); err != nil {
		t.Fatal(err)
	}
	return m, fake, p, &got
}

func TestCIWatcherEventsAndAlerts(t *testing.T) {
	m, fake, p, got := newCIModule(t)
	ctx := context.Background()

	// Baseline: an already finished failure does not notify, but is a workbench alert.
	fake.setRuns(ghRun(1, "completed", "failure"))
	m.pollAllCI(ctx)
	if len(*got) != 0 {
		t.Fatalf("baseline notified: %+v", *got)
	}
	list, _ := m.st.ListProjects()
	if alerts, n := m.ciAlerts(list); n != 1 || len(alerts) != 1 {
		t.Fatalf("alerts: %d %+v", n, alerts)
	}

	// A new run starts, then finishes successfully: one event, and the alert clears.
	fake.setRuns(ghRun(2, "in_progress", ""), ghRun(1, "completed", "failure"))
	m.forceCIPoll(p.ID)
	m.pollAllCI(ctx)
	fake.setRuns(ghRun(2, "completed", "success"), ghRun(1, "completed", "failure"))
	m.pollAllCI(ctx) // active → polled again without waiting 5 minutes
	m.Events.Wait()
	if len(*got) != 1 || (*got)[0].Severity != events.SeverityOK || !strings.Contains((*got)[0].Summary, "#2 通过") {
		t.Fatalf("events: %+v", *got)
	}
	if _, n := m.ciAlerts(list); n != 0 {
		t.Fatalf("alert should clear after a green run, got %d", n)
	}

	// Polling again does not repeat the event.
	m.forceCIPoll(p.ID)
	m.pollAllCI(ctx)
	m.Events.Wait()
	if len(*got) != 1 {
		t.Fatalf("duplicate events: %d", len(*got))
	}

	states := commitStates([]WorkflowRun{ghRun(3, "completed", "success"), ghRun(4, "completed", "failure"), {ID: 5, HeadSHA: "x", Status: "queued"}})
	if states["abc1234def"].State != "failure" || states["abc1234def"].Runs != 2 || states["x"].State != "running" {
		t.Fatalf("commit states: %+v", states)
	}

	for _, a := range fake.auth {
		if a != "Bearer gh-token" {
			t.Fatalf("unexpected auth header %q", a)
		}
	}
}

func TestCIActionsAndLog(t *testing.T) {
	m, fake, p, _ := newCIModule(t)
	ctx := context.Background()
	if err := m.gh.rerun(ctx, p.GithubRepo, 7, true); err != nil {
		t.Fatal(err)
	}
	if err := m.gh.dispatch(ctx, p.GithubRepo, "go.yml", "main", map[string]string{"env": "prod"}); err != nil {
		t.Fatal(err)
	}
	if len(fake.reruns) != 1 || fake.reruns[0] != "POST /repos/o/r/actions/runs/7/rerun-failed-jobs" {
		t.Fatalf("rerun: %v", fake.reruns)
	}
	if fake.dispatch[0]["ref"] != "main" || fake.dispatch[0]["inputs"].(map[string]any)["env"] != "prod" {
		t.Fatalf("dispatch: %v", fake.dispatch)
	}
	text, trunc, err := m.gh.jobLog(ctx, p.GithubRepo, 9)
	if err != nil || text != "step 1\nstep 2\n" || trunc {
		t.Fatalf("log: %q %v %v", text, trunc, err)
	}
	if _, _, err := m.gh.runs(ctx, "../etc", RunFilter{}); err == nil {
		t.Fatal("bad repo accepted")
	}

	// A bad token is reported, not saved.
	if err := (&GitHubError{Status: 401}); !strings.Contains(err.Error(), "无效") {
		t.Fatal(err)
	}
}

func TestWorkflowTemplates(t *testing.T) {
	dir := t.TempDir()
	write(t, filepath.Join(dir, "go.mod"), "module x\n\ngo 1.22\n")
	write(t, filepath.Join(dir, "cmd", "srv", "main.go"), "package main\n")
	write(t, filepath.Join(dir, "web", "package.json"), "{}")
	write(t, filepath.Join(dir, "web", "pnpm-lock.yaml"), "")
	write(t, filepath.Join(dir, "Dockerfile"), "FROM scratch\n")
	write(t, filepath.Join(dir, ".github", "workflows", "go.yml"), "name: Existing\non:\n  workflow_dispatch:\n")

	tpls := workflowTemplates(dir, "My App")
	ids := []string{}
	for _, tp := range tpls {
		ids = append(ids, tp.ID)
	}
	if strings.Join(ids, ",") != "go,node,docker,basic" {
		t.Fatalf("templates: %v", ids)
	}
	if !tpls[0].Exists || !strings.Contains(tpls[0].Content, "./cmd/srv") || !strings.Contains(tpls[0].Content, `dist/srv-$os-$arch`) {
		t.Fatalf("go template: %+v", tpls[0])
	}
	node := tpls[1].Content
	for _, want := range []string{"working-directory: web", "pnpm/action-setup", "pnpm install --frozen-lockfile", "path: web/dist", "cache-dependency-path: web/pnpm-lock.yaml", "version: 10"} {
		if !strings.Contains(node, want) {
			t.Errorf("node template missing %q:\n%s", want, node)
		}
	}
	local := localWorkflows(dir)
	if len(local) != 1 || local[0].Name != "Existing" || !local[0].Dispatchable || local[0].Error != "没有定义 jobs" {
		t.Fatalf("local: %+v", local)
	}
	if _, err := os.Stat(filepath.Join(dir, ".github", "workflows", "frontend.yml")); err == nil {
		t.Fatal("listing templates must not write files")
	}
}
