package codelab

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"dashbord/internal/ai"
	"dashbord/internal/crypto"
	"dashbord/internal/store"

	"github.com/go-chi/chi/v5"
)

const fakeRemote = "https://git.example.test/team/repo"

type labEnv struct {
	t      *testing.T
	m      *Module
	st     *store.Store
	h      http.Handler
	origin string // working copy that plays the remote

	mu      sync.Mutex
	reply   string
	prompts []string
}

// newLab creates a module whose remote "https://git.example.test/team/repo" is a local repository.
func newLab(t *testing.T) *labEnv {
	t.Helper()
	dir := t.TempDir()
	cipher, err := crypto.LoadOrCreate(filepath.Join(dir, "master.key"))
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(filepath.Join(dir, "t.db"), cipher)
	if err != nil {
		t.Fatal(err)
	}
	e := &labEnv{t: t, st: st, origin: filepath.Join(dir, "origin")}
	if err := os.MkdirAll(e.origin, 0o755); err != nil {
		t.Fatal(err)
	}
	for k, v := range map[string]string{
		"GIT_CONFIG_GLOBAL": "/dev/null", "GIT_CONFIG_SYSTEM": "/dev/null",
		"GIT_CONFIG_COUNT": "1", "GIT_CONFIG_KEY_0": "url.file://" + e.origin + ".insteadOf", "GIT_CONFIG_VALUE_0": fakeRemote,
		"GIT_AUTHOR_NAME": "t", "GIT_AUTHOR_EMAIL": "t@example.test", "GIT_COMMITTER_NAME": "t", "GIT_COMMITTER_EMAIL": "t@example.test",
	} {
		t.Setenv(k, v)
	}
	e.git(e.origin, "init", "-q", "-b", "main")

	llm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		e.mu.Lock()
		e.prompts = append(e.prompts, string(raw))
		reply := e.reply
		e.mu.Unlock()
		chunk, _ := json.Marshal(map[string]any{"model": "fake", "choices": []any{map[string]any{"delta": map[string]string{"content": reply}}}})
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintf(w, "data: %s\n\ndata: [DONE]\n\n", chunk)
	}))
	t.Cleanup(llm.Close)
	if _, err := st.SaveAISettings(store.AISettings{Provider: "openai", BaseURL: llm.URL, Model: "fake", APIKey: "k"}, false); err != nil {
		t.Fatal(err)
	}
	e.m = New(st, nil, ai.New(st), nil, filepath.Join(dir, "data"))
	t.Cleanup(func() { e.m.Close(); st.Close() })
	r := chi.NewRouter()
	e.m.Mount(r)
	e.h = r
	return e
}

func (e *labEnv) git(dir string, args ...string) string {
	e.t.Helper()
	out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
	if err != nil {
		e.t.Fatalf("git %v: %v %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// commit writes main.go with the given function name and returns the short SHA.
func (e *labEnv) commit(fn string) string {
	e.t.Helper()
	writeTestFiles(e.t, e.origin, map[string]string{"go.mod": "module example.com/r\n", "main.go": "package main\n\nfunc " + fn + "() {}\n", "sub/s.go": "package sub\n"})
	e.git(e.origin, "add", "-A")
	e.git(e.origin, "commit", "-q", "-m", fn)
	return e.git(e.origin, "rev-parse", "--short", "HEAD")
}

func (e *labEnv) call(method, path string, body, out any) int {
	e.t.Helper()
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, httptest.NewRequest(method, "/codelab"+path, rd))
	if out != nil {
		if err := json.Unmarshal(rec.Body.Bytes(), out); err != nil {
			e.t.Fatalf("%s %s: %v (%s)", method, path, err, rec.Body.String())
		}
	}
	return rec.Code
}

// wait returns the failed clone status, or nil when the clone succeeded.
func (e *labEnv) wait(id string) *CloneStatus {
	e.t.Helper()
	for i := 0; i < 1000; i++ {
		if st := e.m.cloneStatus(id); st == nil || !st.Running {
			return st
		}
		time.Sleep(10 * time.Millisecond)
	}
	e.t.Fatal("clone did not finish")
	return nil
}

func (e *labEnv) add(ref string) string {
	e.t.Helper()
	var r struct{ Repo store.CodelabRepo }
	if code := e.call("POST", "/repos", map[string]any{"remote_url": fakeRemote, "ref": ref, "auto_clone": true}, &r); code != 200 {
		e.t.Fatalf("add: %d", code)
	}
	return r.Repo.ID
}

func (e *labEnv) repo(id string) *store.CodelabRepo {
	e.t.Helper()
	rp, err := e.st.GetCodelabRepo(id)
	if err != nil {
		e.t.Fatal(err)
	}
	return rp
}

func (e *labEnv) src(id string) string {
	e.t.Helper()
	b, err := os.ReadFile(filepath.Join(e.repo(id).LocalDir, "main.go"))
	if err != nil {
		e.t.Fatal(err)
	}
	return string(b)
}

func TestCloneUnknownRefFailsInsteadOfUsingDefaultBranch(t *testing.T) {
	e := newLab(t)
	e.commit("One")
	id := e.add("v9.9.9")
	st := e.wait(id)
	if st == nil || !strings.Contains(st.Error, "v9.9.9") {
		t.Fatalf("want an error naming the ref, got %+v", st)
	}
	if rp := e.repo(id); rp.Cloned || rp.Commit != "" {
		t.Fatalf("must not be bound: %+v", rp)
	}
	if left, _ := filepath.Glob(filepath.Join(e.m.DataDir, "codelab", "*", "*", ".*")); len(left) > 0 {
		t.Fatalf("partial clone left behind: %v", left)
	}
	// The tag appears upstream: a retry works.
	e.git(e.origin, "tag", "v9.9.9")
	e.call("POST", "/repos/"+id+"/clone", nil, nil)
	if st := e.wait(id); st != nil {
		t.Fatalf("retry failed: %+v", st)
	}
	if !e.repo(id).Cloned {
		t.Fatal("not cloned after retry")
	}
}

func TestInterruptedCloneCanBeRetried(t *testing.T) {
	e := newLab(t)
	e.commit("One")
	dest, err := safeCloneDest(e.m.cloneRoot(), fakeRemote)
	if err != nil {
		t.Fatal(err)
	}
	// What a killed process leaves behind.
	writeTestFiles(t, filepath.Join(filepath.Dir(dest), ".repo.partial-123"), map[string]string{".git/HEAD": "junk"})
	id := e.add("")
	if st := e.wait(id); st != nil {
		t.Fatalf("clone failed: %+v", st)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(dest), ".repo.partial-123")); err == nil {
		t.Fatal("stale partial clone was kept")
	}
}

func TestSecondDeviceGetsThePinnedCommit(t *testing.T) {
	e := newLab(t)
	first := e.commit("One")
	e.commit("Two")
	e.commit("Three")
	// The record as it arrives by sync: an old commit on a branch that has moved on.
	saved, err := e.st.SaveCodelabRepo(store.CodelabRepo{RemoteURL: fakeRemote, Ref: "main", Commit: first})
	if err != nil {
		t.Fatal(err)
	}
	e.call("POST", "/repos/"+saved.ID+"/clone", nil, nil)
	if st := e.wait(saved.ID); st != nil {
		t.Fatalf("clone failed: %+v", st)
	}
	if e.repo(saved.ID).Commit != first || !strings.Contains(e.src(saved.ID), "One") {
		t.Fatalf("want commit %s, got %s: %s", first, e.repo(saved.ID).Commit, e.src(saved.ID))
	}
}

func TestMissingPinnedCommitIsReportedAndKept(t *testing.T) {
	e := newLab(t)
	e.commit("One")
	const gone = "abcdef1"
	saved, _ := e.st.SaveCodelabRepo(store.CodelabRepo{RemoteURL: fakeRemote, Ref: "main", Commit: gone})
	e.call("POST", "/repos/"+saved.ID+"/clone", nil, nil)
	st := e.wait(saved.ID)
	if st == nil || !st.PinnedMissing {
		t.Fatalf("want pinned_missing, got %+v", st)
	}
	if rp := e.repo(saved.ID); rp.Commit != gone || rp.Cloned {
		t.Fatalf("synced commit must stay: %+v", rp)
	}
	// The user decides to take the newest version.
	e.call("POST", "/repos/"+saved.ID+"/clone?latest=1", nil, nil)
	if st := e.wait(saved.ID); st != nil {
		t.Fatalf("latest failed: %+v", st)
	}
	if rp := e.repo(saved.ID); rp.Commit == gone || !rp.Cloned {
		t.Fatalf("latest not used: %+v", rp)
	}
}

func TestSwitchVersionOnlyInOwnClones(t *testing.T) {
	e := newLab(t)
	e.commit("One")
	e.git(e.origin, "tag", "v1")
	two := e.commit("Two")
	id := e.add("")
	if st := e.wait(id); st != nil {
		t.Fatalf("%+v", st)
	}
	if code := e.call("POST", "/repos/"+id+"/checkout", map[string]any{"ref": "v1"}, nil); code != 200 {
		t.Fatalf("checkout v1: %d", code)
	}
	if !strings.Contains(e.src(id), "One") || e.repo(id).Ref != "v1" {
		t.Fatalf("not on v1: %+v", e.repo(id))
	}
	if code := e.call("POST", "/repos/"+id+"/checkout", map[string]any{"ref": "nope"}, nil); code != 400 {
		t.Fatalf("unknown ref: %d", code)
	}
	// Going back to the branch gets its newest commit.
	e.call("POST", "/repos/"+id+"/checkout", map[string]any{"ref": "main"}, nil)
	if !sameCommit(e.repo(id).Commit, two) {
		t.Fatalf("want %s, got %s", two, e.repo(id).Commit)
	}
	if code := e.call("POST", "/repos/"+id+"/checkout", map[string]any{"subdir": "missing"}, nil); code != 400 {
		t.Fatalf("missing subdir: %d", code)
	}
	if code := e.call("POST", "/repos/"+id+"/checkout", map[string]any{"subdir": "sub"}, nil); code != 200 || e.repo(id).Subdir != "sub" {
		t.Fatalf("subdir: %d %+v", code, e.repo(id))
	}

	// A project directory of the user is never switched, however it was bound.
	proj := t.TempDir()
	e.git(proj, "init", "-q", "-b", "work")
	writeTestFiles(t, proj, map[string]string{"main.go": "package main\n"})
	e.git(proj, "add", "-A")
	e.git(proj, "commit", "-q", "-m", "x")
	e.git(proj, "branch", "other")
	for _, source := range []string{"project", "clone"} {
		rp, _ := e.st.SaveCodelabRepo(store.CodelabRepo{RemoteURL: "local://" + source})
		_ = e.st.SaveCodelabRepoLocal(store.CodelabRepoLocal{RepoID: rp.ID, LocalDir: proj, Source: source})
		if code := e.call("POST", "/repos/"+rp.ID+"/checkout", map[string]any{"ref": "other"}, nil); code != http.StatusConflict {
			t.Fatalf("%s: want 409, got %d", source, code)
		}
	}
	if b := e.git(proj, "rev-parse", "--abbrev-ref", "HEAD"); b != "work" {
		t.Fatalf("project was switched to %s", b)
	}
}

func TestCloneNeverTouchesForeignDirectory(t *testing.T) {
	e := newLab(t)
	e.commit("One")
	root := t.TempDir()
	if err := e.st.SaveCodelabLocalSettings(store.CodelabLocalSettings{CloneRoot: root}); err != nil {
		t.Fatal(err)
	}
	dest, _ := safeCloneDest(root, fakeRemote)
	writeTestFiles(t, dest, map[string]string{"notes.txt": "mine"})
	id := e.add("")
	if st := e.wait(id); st == nil || !strings.Contains(st.Error, dest) {
		t.Fatalf("want an error naming the directory, got %+v", st)
	}
	if b, _ := os.ReadFile(filepath.Join(dest, "notes.txt")); string(b) != "mine" {
		t.Fatal("user file was touched")
	}
}

func TestAddingKnownRepoKeepsItsVersion(t *testing.T) {
	e := newLab(t)
	e.commit("One")
	e.git(e.origin, "tag", "v1")
	id := e.add("v1")
	e.wait(id)
	before := *e.repo(id)
	if again := e.add("main"); again != id {
		t.Fatal("different id")
	}
	e.wait(id)
	if after := e.repo(id); after.Ref != "v1" || after.Commit != before.Commit {
		t.Fatalf("version changed: %+v", after)
	}
}

const callSrc = `package eng

type Engine interface{ Put(k string) error }

type Mem struct{ n int }

func (m *Mem) Put(k string) error { m.inc(); return nil }
func (m *Mem) inc()               { m.n++ }

type Disk struct{}

func (d *Disk) Flush() { helper() }
func helper()          {}

func Use(e Engine)      { _ = e.Put("a") }
func Direct()           { m := &Mem{}; _ = m.Put("b") }
func Map[T any](v T) T  { return v }
func Generic()          { f := func() {}; f(); _ = Map[int](int(3)) }
`

func edges(list []CallEdge) string {
	var s []string
	for _, e := range list {
		s = append(s, e.Caller+">"+e.Callee)
	}
	return strings.Join(s, " ")
}

func TestCallEdgesUseSymbolNames(t *testing.T) {
	dir := t.TempDir()
	writeTestFiles(t, dir, map[string]string{"go.mod": "module example.com/e\n", "eng/e.go": callSrc})
	res, err := AnalyzeRepo(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	up := edges(ExpandCallGraph(res, "eng.Mem.Put", "up", 1))
	if !strings.Contains(up, "eng.Direct>eng.Mem.Put") || !strings.Contains(up, "eng.Use>eng.Engine.Put") {
		t.Fatalf("callers of Mem.Put: %s", up)
	}
	if down := edges(ExpandCallGraph(res, "eng.Mem.Put", "down", 1)); down != "eng.Mem.Put>eng.Mem.inc" {
		t.Fatalf("callees of Mem.Put: %s", down)
	}
	// Through the interface into the implementation.
	if down := edges(ExpandCallGraph(res, "eng.Use", "down", 2)); !strings.Contains(down, "eng.Mem.Put>eng.Mem.inc") {
		t.Fatalf("two hops from Use: %s", down)
	}
	if down := edges(ExpandCallGraph(res, "eng.Generic", "down", 1)); down != "eng.Generic>eng.Map" {
		t.Fatalf("conversions and local closures are not calls: %s", down)
	}
}

func TestAnalysisFollowsEditedProjectFiles(t *testing.T) {
	e := newLab(t)
	proj := t.TempDir()
	writeTestFiles(t, proj, map[string]string{"go.mod": "module example.com/p\n", "a.go": "package p\n\nfunc Old() {}\n"})
	rp, _ := e.st.SaveCodelabRepo(store.CodelabRepo{RemoteURL: "local://p"})
	_ = e.st.SaveCodelabRepoLocal(store.CodelabRepoLocal{RepoID: rp.ID, LocalDir: proj, Source: "project"})
	has := func(name string) bool {
		var res AnalysisResult
		e.call("GET", "/repos/"+rp.ID+"/analysis", nil, &res)
		for _, s := range res.Symbols {
			if s.Name == name {
				return true
			}
		}
		return false
	}
	if !has("Old") {
		t.Fatal("Old missing")
	}
	writeTestFiles(t, proj, map[string]string{"a.go": "package p\n\nfunc Renamed() {}\n"})
	if !has("Renamed") || has("Old") {
		t.Fatal("stale analysis served after an edit")
	}
}

func TestRouteStepsAreCheckedAgainstTheCode(t *testing.T) {
	e := newLab(t)
	proj := t.TempDir()
	writeTestFiles(t, proj, map[string]string{"go.mod": "module example.com/e\n", "eng/e.go": callSrc})
	rp, _ := e.st.SaveCodelabRepo(store.CodelabRepo{RemoteURL: "local://e"})
	_ = e.st.SaveCodelabRepoLocal(store.CodelabRepoLocal{RepoID: rp.ID, LocalDir: proj, Source: "project"})

	e.reply = "好的：\n" + `[
 {"file":"eng/e.go","symbol":"(*Mem).Put","line":999,"question":"q1","est_min":10},
 {"file":"./wrong/e.go","symbol":"Use","line":1,"question":"q2","est_min":0},
 {"file":"made/up.go","symbol":"Nothing","line":1,"question":"q3","est_min":5},
 {"file":"eng/e.go","symbol":"Ghost","line":5000,"question":"q4","est_min":5},
 {"file":"eng/e.go","line":"not a number"}
]`
	var rt store.CodelabRoute
	if code := e.call("POST", "/repos/"+rp.ID+"/routes", map[string]any{"goal": "g"}, &rt); code != 200 {
		t.Fatalf("route: %d", code)
	}
	if len(rt.Steps) != 3 {
		t.Fatalf("want 3 valid steps, got %+v", rt.Steps)
	}
	if rt.Steps[0].Line != 7 || rt.Steps[1].File != "eng/e.go" || rt.Steps[1].EstMin != 10 || rt.Steps[2].Line != 0 || rt.Steps[2].Symbol != "" {
		t.Fatalf("steps not corrected: %+v", rt.Steps)
	}
	e.reply = "抱歉，我做不到"
	if code := e.call("POST", "/repos/"+rp.ID+"/routes", map[string]any{"goal": "g"}, nil); code != http.StatusBadGateway {
		t.Fatalf("unusable reply: want 502, got %d", code)
	}
	if routes, _ := e.st.ListCodelabRoutes(rp.ID); len(routes) != 1 {
		t.Fatalf("made-up route was saved: %d", len(routes))
	}
}

func TestAskAndQuizSendTheRightCode(t *testing.T) {
	e := newLab(t)
	proj := t.TempDir()
	license := strings.Repeat("// license line\n", 120)
	writeTestFiles(t, proj, map[string]string{"go.mod": "module example.com/e\n", "e.go": license + callSrc})
	rp, _ := e.st.SaveCodelabRepo(store.CodelabRepo{RemoteURL: "local://e"})
	_ = e.st.SaveCodelabRepoLocal(store.CodelabRepoLocal{RepoID: rp.ID, LocalDir: proj, Source: "project"})
	last := func() string { return e.prompts[len(e.prompts)-1] }

	e.reply = "答"
	var qa store.CodelabQA
	e.call("POST", "/repos/"+rp.ID+"/ask", map[string]any{"file": "e.go", "start_line": 132, "end_line": 0, "question": "?"}, &qa)
	if qa.StartLine != 132 || qa.EndLine != 132 || !strings.Contains(last(), "Flush") {
		t.Fatalf("line question: %+v\n%s", qa, last())
	}
	e.call("POST", "/repos/"+rp.ID+"/ask", map[string]any{"file": "e.go", "question": "?"}, &qa)
	if qa.StartLine != 0 || !strings.Contains(last(), "Direct") || strings.Contains(last(), "license line") {
		t.Fatalf("file question: %+v\n%s", qa, last())
	}

	e.reply = `[{"question":"q","key_points":"k"}]`
	if code := e.call("POST", "/repos/"+rp.ID+"/quiz", map[string]any{"file": "e.go"}, nil); code != 200 || !strings.Contains(last(), "Direct") {
		t.Fatalf("quiz: %d\n%s", code, last())
	}
	if code := e.call("POST", "/repos/"+rp.ID+"/quiz", map[string]any{"file": "e.go", "question": "q", "user_answer": " "}, nil); code != 400 {
		t.Fatalf("empty answer: want 400, got %d", code)
	}
}

func TestRepoListOffersTheNextStep(t *testing.T) {
	e := newLab(t)
	rp, _ := e.st.SaveCodelabRepo(store.CodelabRepo{RemoteURL: "local://n"})
	steps := []store.CodelabRouteStep{{File: "a.go", Question: "a"}, {File: "b.go", Line: 7, Question: "b"}}
	old, _ := e.st.SaveCodelabRoute(store.CodelabRoute{RepoID: rp.ID, Goal: "old", Steps: steps, CreatedAt: 100})
	_, _ = e.st.SaveCodelabRoute(store.CodelabRoute{RepoID: rp.ID, Goal: "new", Steps: steps, CreatedAt: 200})
	_, _ = e.st.SaveCodelabProgress(store.CodelabProgress{RouteID: old.ID, StepIndex: 0, DoneAt: 300})
	var out struct {
		Items []struct {
			LastActiveAt int64 `json:"last_active_at"`
			NextStep     struct {
				Goal  string `json:"goal"`
				Index int    `json:"index"`
				File  string `json:"file"`
				Line  int    `json:"line"`
			} `json:"next_step"`
		} `json:"items"`
	}
	e.call("GET", "/repos", nil, &out)
	if n := out.Items[0].NextStep; n.Goal != "old" || n.Index != 1 || n.File != "b.go" || n.Line != 7 || out.Items[0].LastActiveAt != 300 {
		t.Fatalf("%+v", out.Items[0])
	}
}

func TestTreeAndSearch(t *testing.T) {
	e := newLab(t)
	dir := t.TempDir()
	writeTestFiles(t, dir, map[string]string{
		"go.mod": "module x\n", "README.md": "# Hello World\n", "a/a_test.go": "package a\n// hello\n",
		".env": "SECRET=hello", "a/blob.bin": "hello", "vendor/v/v.go": "package v // hello\n",
	})
	rp, _ := e.st.SaveCodelabRepo(store.CodelabRepo{RemoteURL: "local://s"})
	_ = e.st.SaveCodelabRepoLocal(store.CodelabRepoLocal{RepoID: rp.ID, LocalDir: dir, Source: "project"})
	var tree struct{ Files []treeFile }
	e.call("GET", "/repos/"+rp.ID+"/tree", nil, &tree)
	if len(tree.Files) != 3 {
		t.Fatalf("%+v", tree.Files)
	}
	find := func(q string) (out struct{ Items []searchHit }) {
		e.call("GET", "/repos/"+rp.ID+"/search?q="+q, nil, &out)
		return out
	}
	if got := find("hello").Items; len(got) != 2 || got[0].File != "README.md" || got[1].Line != 2 {
		t.Fatalf("%+v", got)
	}
	if got := find("Hello").Items; len(got) != 1 {
		t.Fatalf("an upper-case letter makes the search case-sensitive: %+v", got)
	}
}

func TestQuizIsKeptAndGraded(t *testing.T) {
	e := newLab(t)
	dir := t.TempDir()
	writeTestFiles(t, dir, map[string]string{"go.mod": "module x\n", "m.go": "package m\n\nfunc Run() {}\n"})
	rp, _ := e.st.SaveCodelabRepo(store.CodelabRepo{RemoteURL: "local://q"})
	_ = e.st.SaveCodelabRepoLocal(store.CodelabRepoLocal{RepoID: rp.ID, LocalDir: dir, Source: "project"})
	e.reply = `[{"question":"q1","key_points":"k"},{"question":"q2","key_points":"k"}]`
	if c := e.call("POST", "/repos/"+rp.ID+"/quiz", map[string]string{"file": "m.go"}, nil); c != 200 {
		t.Fatal(c)
	}
	e.reply = "poor\n没答到点上"
	body := map[string]string{"file": "m.go", "question": "q2", "user_answer": "不知道"}
	if c := e.call("POST", "/repos/"+rp.ID+"/quiz", body, nil); c != 200 {
		t.Fatal(c)
	}
	var out struct{ Quizzes []store.CodelabQuiz }
	e.call("GET", "/repos/"+rp.ID, nil, &out)
	if len(out.Quizzes) != 1 {
		t.Fatalf("%+v", out)
	}
	if it := out.Quizzes[0].Items[1]; it.Verdict != "poor" || it.Feedback != "没答到点上" || it.Answer != "不知道" || out.Quizzes[0].Items[0].Answer != "" {
		t.Fatalf("%+v", out.Quizzes[0])
	}
	body["question"] = "gone"
	if c := e.call("POST", "/repos/"+rp.ID+"/quiz", body, nil); c != 409 {
		t.Fatal(c)
	}
}

func TestNotesKeepTheDayAStepWasFinished(t *testing.T) {
	e := newLab(t)
	rp, _ := e.st.SaveCodelabRepo(store.CodelabRepo{RemoteURL: "local://p"})
	rt, _ := e.st.SaveCodelabRoute(store.CodelabRoute{RepoID: rp.ID, Goal: "g", Steps: []store.CodelabRouteStep{{File: "a.go"}}})
	_, _ = e.st.SaveCodelabProgress(store.CodelabProgress{RouteID: rt.ID, DoneAt: 1000})
	e.call("PUT", "/routes/"+rt.ID+"/steps/0", map[string]any{"done": true, "notes": "心得"}, nil)
	e.call("PUT", "/routes/"+rt.ID+"/steps/0", map[string]any{"done": true}, nil)
	ps, _ := e.st.ListCodelabProgress(rt.ID)
	if len(ps) != 1 || ps[0].DoneAt != 1000 || ps[0].Notes != "心得" {
		t.Fatalf("%+v", ps)
	}

	var mk store.CodelabMark
	e.call("POST", "/repos/"+rp.ID+"/marks", map[string]any{"file": "a.go", "line": 3, "content": "x"}, &mk)
	e.call("POST", "/repos/"+rp.ID+"/marks", map[string]any{"id": mk.ID, "kind": "question", "content": "y"}, &mk)
	marks, _ := e.st.ListCodelabMarks(rp.ID, "")
	if len(marks) != 1 || marks[0].Line != 3 || marks[0].Kind != "question" || marks[0].Content != "y" {
		t.Fatalf("%+v", marks)
	}
}
