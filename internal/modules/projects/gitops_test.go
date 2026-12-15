package projects

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"dashbord/internal/store"

	"github.com/go-chi/chi/v5"
)

func initTestRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Tester",
			"GIT_AUTHOR_EMAIL=tester@example.com",
			"GIT_COMMITTER_NAME=Tester",
			"GIT_COMMITTER_EMAIL=tester@example.com",
		)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, out)
		}
	}
	run("init", "-b", "main")
	run("config", "user.name", "Tester")
	run("config", "user.email", "tester@example.com")
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("# Demo\n"), 0644); err != nil {
		t.Fatal(err)
	}
	run("add", "README.md")
	run("commit", "-m", "initial commit")
	return dir
}

func newProjectsRouter(t *testing.T) (*store.Store, *Module, http.Handler) {
	t.Helper()
	st := testStore(t)
	mod := New(st)
	r := chi.NewRouter()
	r.Route("/api", func(r chi.Router) {
		mod.Mount(r)
	})
	return st, mod, r
}

func doReq(t *testing.T, h http.Handler, method, url string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			t.Fatal(err)
		}
	}
	req := httptest.NewRequest(method, url, &buf)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestGitOpsStageCommitStashBranchAndSearch(t *testing.T) {
	dir := initTestRepo(t)
	st, _, h := newProjectsRouter(t)

	proj, err := st.CreateProject(store.Project{
		Name:     "Demo",
		Slug:     "demo",
		Kind:     store.ProjectKindCode,
		LocalDir: dir,
	})
	if err != nil {
		t.Fatal(err)
	}
	task, err := st.CreateTask(store.Task{ProjectID: proj.ID, Title: "实现登录"})
	if err != nil {
		t.Fatal(err)
	}

	// Create a new file and modify README.md.
	if err := os.WriteFile(filepath.Join(dir, "app.txt"), []byte("hello\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("# Demo Updated\n"), 0644); err != nil {
		t.Fatal(err)
	}

	// Stage app.txt only.
	rec := doReq(t, h, "POST", "/api/projects-hub/"+proj.ID+"/git/stage", map[string]any{"paths": []string{"app.txt"}})
	if rec.Code != 200 {
		t.Fatalf("stage failed: %d %s", rec.Code, rec.Body.String())
	}

	// Unstage app.txt, then stage all.
	rec = doReq(t, h, "POST", "/api/projects-hub/"+proj.ID+"/git/unstage", map[string]any{"paths": []string{"app.txt"}})
	if rec.Code != 200 {
		t.Fatalf("unstage failed: %d %s", rec.Code, rec.Body.String())
	}
	rec = doReq(t, h, "POST", "/api/projects-hub/"+proj.ID+"/git/stage", map[string]any{"all": true})
	if rec.Code != 200 {
		t.Fatalf("stage all failed: %d %s", rec.Code, rec.Body.String())
	}

	// Commit with "fixes #1" -> should also close task #1 automatically!
	rec = doReq(t, h, "POST", "/api/projects-hub/"+proj.ID+"/git/commit", map[string]any{"message": "feat: add app fixes #1"})
	if rec.Code != 200 {
		t.Fatalf("commit failed: %d %s", rec.Code, rec.Body.String())
	}
	gotTask, err := st.GetTask(task.ID)
	if err != nil || gotTask.Status != store.TaskDone {
		t.Fatalf("expected task #1 auto-closed by commit, got status=%v err=%v", gotTask.Status, err)
	}

	// Discard tracked modification and untracked file.
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("temp noise\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "junk.tmp"), []byte("junk\n"), 0644); err != nil {
		t.Fatal(err)
	}
	rec = doReq(t, h, "POST", "/api/projects-hub/"+proj.ID+"/git/discard", map[string]any{"path": "README.md"})
	if rec.Code != 200 {
		t.Fatalf("discard tracked failed: %d %s", rec.Code, rec.Body.String())
	}
	rec = doReq(t, h, "POST", "/api/projects-hub/"+proj.ID+"/git/discard", map[string]any{"path": "junk.tmp", "untracked": true})
	if rec.Code != 200 {
		t.Fatalf("discard untracked failed: %d %s", rec.Code, rec.Body.String())
	}
	if _, err := os.Stat(filepath.Join(dir, "junk.tmp")); !os.IsNotExist(err) {
		t.Fatalf("expected junk.tmp removed")
	}

	// Stash push, list, and pop.
	if err := os.WriteFile(filepath.Join(dir, "wip.txt"), []byte("wip\n"), 0644); err != nil {
		t.Fatal(err)
	}
	rec = doReq(t, h, "POST", "/api/projects-hub/"+proj.ID+"/git/stash", map[string]any{
		"action": "push", "message": "work in progress", "include_untracked": true,
	})
	if rec.Code != 200 {
		t.Fatalf("stash push failed: %d %s", rec.Code, rec.Body.String())
	}
	rec = doReq(t, h, "GET", "/api/projects-hub/"+proj.ID+"/git/stashes", nil)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "work in progress") {
		t.Fatalf("stash list mismatch: %d %s", rec.Code, rec.Body.String())
	}
	rec = doReq(t, h, "POST", "/api/projects-hub/"+proj.ID+"/git/stash", map[string]any{"action": "pop", "ref": "stash@{0}"})
	if rec.Code != 200 {
		t.Fatalf("stash pop failed: %d %s", rec.Code, rec.Body.String())
	}

	// Create branch with auto_stash (since wip.txt is dirty!).
	rec = doReq(t, h, "POST", "/api/projects-hub/"+proj.ID+"/git/branch", map[string]any{
		"action": "create", "name": "feat/unmerged", "auto_stash": true,
	})
	if rec.Code != 200 {
		t.Fatalf("branch create failed: %d %s", rec.Code, rec.Body.String())
	}
	// Make a commit on feat/unmerged, switch back to main, verify safe `-d` refuses deleting unmerged branch!
	if err := os.WriteFile(filepath.Join(dir, "feat.txt"), []byte("new\n"), 0644); err != nil {
		t.Fatal(err)
	}
	_ = doReq(t, h, "POST", "/api/projects-hub/"+proj.ID+"/git/stage", map[string]any{"all": true})
	_ = doReq(t, h, "POST", "/api/projects-hub/"+proj.ID+"/git/commit", map[string]any{"message": "feat work"})
	rec = doReq(t, h, "POST", "/api/projects-hub/"+proj.ID+"/git/branch", map[string]any{"action": "switch", "name": "main"})
	if rec.Code != 200 {
		t.Fatalf("switch main failed: %d %s", rec.Code, rec.Body.String())
	}
	rec = doReq(t, h, "POST", "/api/projects-hub/"+proj.ID+"/git/branch", map[string]any{"action": "delete", "name": "feat/unmerged"})
	if rec.Code == 200 {
		t.Fatalf("expected safe delete (-d) to refuse unmerged branch, got 200")
	}

	// Filtered git log search by q and path.
	rec = doReq(t, h, "GET", "/api/projects-hub/"+proj.ID+"/git/log?q=fixes+%231&path=app.txt", nil)
	if rec.Code != 200 {
		t.Fatalf("filtered log failed: %d %s", rec.Code, rec.Body.String())
	}
	var commits []Commit
	if err := json.Unmarshal(rec.Body.Bytes(), &commits); err != nil || len(commits) != 1 || !strings.Contains(commits[0].Subject, "fixes #1") {
		t.Fatalf("unexpected filtered commits: err=%v commits=%+v", err, commits)
	}
}

func TestParseDecomposedTasks(t *testing.T) {
	raw := "```json\n[{\"title\":\" 搭建接口 \",\"description\":\"实现 CRUD\",\"priority\":5,\"suggested_due_days\":3},{\"title\":\"\",\"description\":\"skip\"}]\n```"
	tasks, err := parseDecomposedTasks(raw)
	if err != nil {
		t.Fatal(err)
	}
	if len(tasks) != 1 || tasks[0].Title != "搭建接口" || tasks[0].Priority != 3 || tasks[0].SuggestedDueDays != 3 {
		t.Fatalf("unexpected parsed tasks: %+v", tasks)
	}
}
