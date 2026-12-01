package projects

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"dashbord/internal/store"

	"github.com/go-chi/chi/v5"
)

func TestDetectScripts(t *testing.T) {
	dir := t.TempDir()
	write(t, filepath.Join(dir, "Makefile"), ".PHONY: build\nVAR := 1\nbuild: deps\n\tgo build\n%.o: %.c\n\ttest\ndev:\n\trun\n")
	write(t, filepath.Join(dir, "justfile"), "set shell := [\"bash\"]\nlint:\n  golangci-lint run\n_private:\n  x\ndeploy env=\"prod\":\n  echo\n")
	write(t, filepath.Join(dir, "web", "package.json"), `{"name":"w","scripts":{"predev":"x","dev":"vite","build":"vite build","test:unit":"vitest"}}`)
	write(t, filepath.Join(dir, "web", "pnpm-lock.yaml"), "")
	write(t, filepath.Join(dir, "go.mod"), "module x\n")
	got := detectScripts(dir, []store.ProjectScript{{Name: "serve-docs", Command: "mkdocs serve"}})
	ids := []string{}
	long := map[string]bool{}
	for _, s := range got {
		ids = append(ids, s.ID)
		long[s.ID] = s.Long
	}
	want := "make:build,make:dev,just:lint,just:deploy,pnpm:web:dev,pnpm:web:build,pnpm:web:test:unit,go:build,go:test,go:vet,custom:serve-docs"
	if strings.Join(ids, ",") != want {
		t.Fatalf("scripts:\n got %s\nwant %s", strings.Join(ids, ","), want)
	}
	if !long["make:dev"] || !long["pnpm:web:dev"] || !long["custom:serve-docs"] || long["make:build"] {
		t.Fatalf("long-running guess: %v", long)
	}
	if got[4].Dir != "web" || got[4].Command != "pnpm run dev" {
		t.Fatalf("npm script: %+v", got[4])
	}
}

func waitRun(t *testing.T, r *ScriptRun) RunInfo {
	t.Helper()
	select {
	case <-r.done:
	case <-time.After(10 * time.Second):
		t.Fatal("script did not finish")
	}
	time.Sleep(10 * time.Millisecond) // trailer written after done
	return r.snapshot()
}

func TestScriptRunStopAndLimit(t *testing.T) {
	st := testStore(t)
	m := New(st)
	dir := t.TempDir()
	p, err := st.CreateProject(store.Project{Name: "s", LocalDir: dir, Kind: store.ProjectKindCode})
	if err != nil {
		t.Fatal(err)
	}
	r, err := m.startScript(p, dir, Script{ID: "custom:fail", Name: "fail", Dir: ".", Command: "echo hello; echo oops >&2; exit 3"})
	if err != nil {
		t.Fatal(err)
	}
	snap := waitRun(t, r)
	out, next, _ := r.output(0)
	if snap.Status != "error" || snap.ExitCode != 3 || !strings.Contains(out, "hello\n") || !strings.Contains(out, "oops") {
		t.Fatalf("%+v %q", snap, out)
	}
	if rest, _, _ := r.output(next); rest != "" {
		t.Fatalf("output after end offset: %q", rest)
	}

	// A long-running script (with a child process) stops as a group.
	long := Script{ID: "custom:long", Name: "long", Dir: ".", Command: "sleep 30 & sleep 30; wait"}
	r2, err := m.startScript(p, dir, long)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.startScript(p, dir, long); err == nil {
		t.Fatal("same script started twice")
	}
	start := time.Now()
	m.stopScript(r2.ID)
	if s := waitRun(t, r2); s.Status != "cancelled" || time.Since(start) > 7*time.Second {
		t.Fatalf("stop: %+v after %s", s, time.Since(start))
	}

	for i := 0; i < keptRuns+3; i++ {
		r, _ := m.startScript(p, dir, Script{ID: "custom:ok", Name: "ok", Dir: ".", Command: "true"})
		waitRun(t, r)
	}
	if n := len(m.projectRuns(p.ID)); n != keptRuns {
		t.Fatalf("kept %d runs", n)
	}
	// Output is capped to the tail.
	r3 := &ScriptRun{}
	r3.Write(bytes.Repeat([]byte("a"), maxScriptOutput))
	r3.Write([]byte("END"))
	if out, _, trunc := r3.output(0); !trunc || !strings.HasSuffix(out, "END") || len(out) != maxScriptOutput {
		t.Fatalf("cap: %d %v", len(out), trunc)
	}
}

func TestReleaseVersioning(t *testing.T) {
	v, _ := parseSemver("v1.4.2")
	if v.bump("patch").String() != "v1.4.3" || v.bump("minor").String() != "v1.5.0" || v.bump("major").String() != "v2.0.0" {
		t.Fatal("bump")
	}
	z, _ := parseSemver("0.3.1")
	if z.bump("major").String() != "0.4.0" {
		t.Fatalf("0.x breaking: %s", z.bump("major"))
	}
	pre, _ := parseSemver("v2.0.0-rc.1")
	if pre.bump("patch").String() != "v2.0.0" {
		t.Fatal("pre-release")
	}
	groups, level := groupCommits([]Commit{
		{SHA: "a1b2c3d4e5", Subject: "feat(ui): 新的看板"},
		{SHA: "b1", Subject: "fix: 空指针"},
		{SHA: "c1", Subject: "修复登录跳转"},
		{SHA: "d1", Subject: "chore: deps"},
		{SHA: "e1", Subject: "Merge branch x", Parents: []string{"a", "b"}},
	})
	if level != "minor" || len(groups) != 3 || groups[0].Key != "feat" || groups[0].Commits[0].Subject != "ui：新的看板" || len(groups[1].Commits) != 2 {
		t.Fatalf("%s %+v", level, groups)
	}
	if _, l := groupCommits([]Commit{{Subject: "refactor!: drop v1 API"}}); l != "major" {
		t.Fatal("breaking")
	}
	if !strings.Contains(changelog(groups), "- ui：新的看板 (a1b2c3d)") {
		t.Fatal(changelog(groups))
	}
}

func TestReleaseTagAndPush(t *testing.T) {
	remote, work := newRepos(t)
	t.Setenv("GIT_COMMITTER_NAME", "T")
	t.Setenv("GIT_COMMITTER_EMAIL", "t@example.com")
	run(t, work, "tag", "-a", "v0.2.0", "-m", "old", "HEAD~1")
	write(t, filepath.Join(work, "c.txt"), "c\n")
	run(t, work, "add", "c.txt")
	run(t, work, "commit", "-m", "feat: 新功能")

	st := testStore(t)
	m := New(st)
	p, err := st.CreateProject(store.Project{Name: "rel", LocalDir: work, Kind: store.ProjectKindCode})
	if err != nil {
		t.Fatal(err)
	}
	r := chi.NewRouter()
	m.Mount(r)
	call := func(method, path, body string) (int, map[string]any) {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		var out map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return rec.Code, out
	}
	code, plan := call(http.MethodGet, "/projects-hub/"+p.ID+"/release", "")
	if code != 200 || plan["last_tag"] != "v0.2.0" || plan["suggested"] != "v0.3.0" || plan["commits"].(float64) != 2 {
		t.Fatalf("plan %d %v", code, plan)
	}
	code, res := call(http.MethodPost, "/projects-hub/"+p.ID+"/release", `{"version":"v0.3.0","notes":"### 新功能\n- x","push":true}`)
	if code != 200 || res["ok"] != true {
		t.Fatalf("release %d %v", code, res)
	}
	if _, err := runGit(context.Background(), remote, "rev-parse", "-q", "--verify", "refs/tags/v0.3.0"); err != nil {
		t.Fatal("tag not pushed")
	}
	if code, _ := call(http.MethodPost, "/projects-hub/"+p.ID+"/release", `{"version":"v0.3.0"}`); code != http.StatusConflict {
		t.Fatalf("duplicate tag: %d", code)
	}
	if code, _ := call(http.MethodPost, "/projects-hub/"+p.ID+"/release", `{"version":"1.2"}`); code != http.StatusBadRequest {
		t.Fatalf("bad version: %d", code)
	}
}

func TestOpenCommand(t *testing.T) {
	old := lookPath
	t.Cleanup(func() { lookPath = old })
	have := map[string]bool{"kitty": true, "nvim": true, "code": true, "xdg-open": true}
	lookPath = func(b string) (string, error) {
		if have[b] {
			return "/usr/bin/" + b, nil
		}
		return "", &notFound{b}
	}
	t.Setenv("WAYLAND_DISPLAY", "wayland-1")
	m := New(testStore(t))
	ids := []string{}
	for _, o := range m.openers() {
		ids = append(ids, o.ID)
	}
	if strings.Join(ids, ",") != "code,nvim,terminal,files" {
		t.Fatalf("openers: %v", ids)
	}
	argv, _ := m.openCommand("nvim", "/p", "/p")
	if strings.Join(argv, " ") != "kitty --directory /p /usr/bin/nvim /p" {
		t.Fatalf("nvim: %v", argv)
	}
	argv, _ = m.openCommand("code", "/p", "/p/a.go")
	if strings.Join(argv, " ") != "/usr/bin/code /p -g /p/a.go" {
		t.Fatalf("code file: %v", argv)
	}
	argv, _ = m.openCommand("files", "/p", "/p/x/a.go")
	if strings.Join(argv, " ") != "xdg-open /p/x" {
		t.Fatalf("files: %v", argv)
	}
	if _, err := m.openCommand("zed", "/p", "/p"); err == nil {
		t.Fatal("missing editor accepted")
	}
}

type notFound struct{ b string }

func (e *notFound) Error() string { return e.b + " not found" }
