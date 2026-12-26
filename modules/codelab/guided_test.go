package codelab

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	ai "github.com/tp-life/workbench/ai"
	"github.com/tp-life/workbench/crypto"
	wbstore "github.com/tp-life/workbench/store"
)

type fakeLLM struct {
	replies []string
	idx     int
}

func (f *fakeLLM) Configured() bool { return true }

func (f *fakeLLM) Stream(_ context.Context, _ ai.Request, onDelta func(string)) (ai.Result, error) {
	txt := ""
	if f.idx < len(f.replies) {
		txt = f.replies[f.idx]
		f.idx++
	}
	if onDelta != nil && txt != "" {
		onDelta(txt)
	}
	return ai.Result{Text: txt, Model: "fake-model"}, nil
}

func openTestModule(t *testing.T, llm LLMStreamer) (*Module, chi.Router) {
	t.Helper()
	dir := t.TempDir()
	cip, err := crypto.LoadOrCreate(filepath.Join(dir, "master.key"))
	if err != nil {
		t.Fatal(err)
	}
	mainDB, err := wbstore.Open(filepath.Join(dir, "main.db"), cip)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = mainDB.Close() })
	cacheDB, err := wbstore.Open(filepath.Join(dir, "cache.db"), cip)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cacheDB.Close() })
	wb, err := wbstore.Wrap(mainDB.DB(), cip, wbstore.WithCacheDB(cacheDB.DB()))
	if err != nil {
		t.Fatal(err)
	}
	if err := wb.MigrateModule("codelab", Migrations()); err != nil {
		t.Fatal(err)
	}
	m := New(wb, dir)
	m.AI = llm
	r := chi.NewRouter()
	m.Mount(r)
	return m, r
}

func writeTestRepoFiles(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for rel, content := range files {
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func TestBuildRepoProfile_NonGoAndSubdir(t *testing.T) {
	repoDir := writeTestRepoFiles(t, map[string]string{
		"README.md":            "# Root Repo\nMonorepo docs.",
		"web/package.json":     `{"name":"web","dependencies":{"react":"19.0.0","vite":"6.0.0"}}`,
		"web/README.md":        "# Web App\nFrontend README.",
		"web/src/main.tsx":     "import App from './App'\nexport function boot() {}\n",
		"web/src/App.tsx":      "export default function App() { return null }\n",
		"py/main.py":           "def run():\n    pass\n",
	})

	prof := BuildRepoProfile(repoDir, "sha1", "web", nil)
	if prof.PrimaryLanguage != "TypeScript" {
		t.Fatalf("PrimaryLanguage = %q, want TypeScript", prof.PrimaryLanguage)
	}
	if prof.TotalFiles != 4 {
		t.Fatalf("TotalFiles = %d, want 4", prof.TotalFiles)
	}
	if prof.ReadmePath != "web/README.md" {
		t.Fatalf("ReadmePath = %q, want web/README.md", prof.ReadmePath)
	}
	stack := strings.Join(prof.TechStack, ",")
	if !strings.Contains(stack, "React") || !strings.Contains(stack, "Vite") {
		t.Fatalf("TechStack = %v, want React and Vite", prof.TechStack)
	}
	if len(prof.EntryCandidates) == 0 || prof.EntryCandidates[0].Path != "web/src/main.tsx" {
		t.Fatalf("EntryCandidates = %+v, want web/src/main.tsx first", prof.EntryCandidates)
	}
	if len(prof.PresetGoals) < 2 {
		t.Fatalf("PresetGoals = %+v, want >= 2", prof.PresetGoals)
	}
}

func TestValidRouteSteps_NonGoAndNarrated(t *testing.T) {
	repoDir := writeTestRepoFiles(t, map[string]string{
		"src/main.ts":   "line1\nline2\nline3\nline4\nline5\n",
		"src/router.ts": "a\nb\nc\n",
	})
	in := []CodelabRouteStep{
		{
			Title:       "  入口启动  ",
			File:        "src/main.ts",
			Line:        2,
			EndLine:     99, // should clamp to 6
			Guide:       "初始化并注册路由",
			Transition:  "从这里开始",
			FocusPoints: []string{"看点1", " "},
			Question:    "为什么在这里注册？",
			EstMin:      5,
		},
		{
			Title: "幻觉文件",
			File:  "src/nonexistent.ts",
			Line:  1,
		},
	}
	out := validRouteSteps(in, repoDir, "", nil)
	if len(out) != 1 {
		t.Fatalf("len(out) = %d, want 1", len(out))
	}
	if out[0].Title != "入口启动" || out[0].EndLine != 6 || len(out[0].FocusPoints) != 1 {
		t.Fatalf("unexpected step: %+v", out[0])
	}
}

func TestGuidedMapRouteAndRouteQuiz_NonGo(t *testing.T) {
	repoDir := writeTestRepoFiles(t, map[string]string{
		"README.md":     "# MiniTS\nA tiny TypeScript app.",
		"package.json":  `{"name":"mini-ts","dependencies":{"react":"19.0.0"}}`,
		"src/main.ts":   "import { run } from './engine'\nexport function main() {\n  return run()\n}\n",
		"src/engine.ts": "export function run() {\n  return 42\n}\n",
	})

	llm := &fakeLLM{
		replies: []string{
			// 1. handleGenMap explore round 1: read src/main.ts
			`{"done":false,"actions":[{"action":"read_file","path":"src/main.ts","start_line":1,"end_line":20,"reason":"查看入口"}]}`,
			// 2. handleGenMap explore round 2: done
			`{"done":true,"actions":[]}`,
			// 3. handleGenMap final JSON
			`{"one_liner":"MiniTS 示例项目","tech_stack":["TypeScript","React"],"entry_files":[{"path":"src/main.ts","line":2,"role":"应用入口"},{"path":"src/fake.ts","line":1,"role":"幻觉"}],"modules":[{"name":"Core Engine","role":"核心执行逻辑","key_files":["src/engine.ts","src/ghost.ts"],"suggested_goal":"看引擎执行流程"}],"mermaid":"flowchart TD\n  Main --> Engine","diagram_links":[{"label":"Engine","path":"src/engine.ts","line":1}],"recommended_routes":[{"title":"主流程","goal":"从 main 到 engine","difficulty":"入门","est_min":15}],"summary_md":"## 架构说明\n从 main.ts 调用 engine.ts。"}`,
			// 4. handleGenRoute explore round 1: done
			`{"done":true,"actions":[]}`,
			// 5. handleGenRoute final JSON
			`[{"title":"入口调用","file":"src/main.ts","line":2,"end_line":4,"guide":"调用引擎运行","transition":"入口起点","focus_points":["观察返回值"],"question":"main 做了什么？","est_min":5},{"title":"核心执行","file":"src/engine.ts","line":1,"end_line":3,"guide":"返回结果 42","transition":"承接上一步的 run()","focus_points":["核心计算"],"question":"run 返回什么？","est_min":5}]`,
			// 6. handleQuiz for route
			`[{"question":"main 与 engine 如何协作？","key_points":"main 调用 engine.run"}]`,
		},
	}
	m, router := openTestModule(t, llm)

	repo, err := m.Store.SaveCodelabRepo(CodelabRepo{
		RemoteURL:   "https://example.test/org/mini-ts",
		DisplayName: "org/mini-ts",
		Commit:      "c1",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Store.SaveCodelabRepoLocal(CodelabRepoLocal{
		RepoID:   repo.ID,
		LocalDir: repoDir,
		Source:   "project",
	}); err != nil {
		t.Fatal(err)
	}

	// Profile endpoint
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/codelab/repos/"+repo.ID+"/profile", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("profile status = %d: %s", rec.Code, rec.Body.String())
	}

	// GenMap via SSE
	req := httptest.NewRequest(http.MethodPost, "/codelab/repos/"+repo.ID+"/map", nil)
	req.Header.Set("Accept", "text/event-stream")
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "event: trace") || !strings.Contains(rec.Body.String(), "event: done") {
		t.Fatalf("map SSE unexpected: %d\n%s", rec.Code, rec.Body.String())
	}
	maps, err := m.Store.ListCodelabMaps(repo.ID)
	if err != nil || len(maps) != 1 || maps[0].Guide == nil {
		t.Fatalf("saved maps = %+v, err = %v", maps, err)
	}
	if len(maps[0].Guide.EntryFiles) != 1 || maps[0].Guide.EntryFiles[0].Path != "src/main.ts" {
		t.Fatalf("hallucinated entry file not filtered: %+v", maps[0].Guide.EntryFiles)
	}
	if len(maps[0].Guide.ExploredFiles) != 1 || maps[0].Guide.ExploredFiles[0] != "src/main.ts" {
		t.Fatalf("ExploredFiles = %+v", maps[0].Guide.ExploredFiles)
	}

	// GenRoute for non-Go repo
	body, _ := json.Marshal(map[string]any{"goal": "从 main 到 engine"})
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/codelab/repos/"+repo.ID+"/routes", bytes.NewReader(body)))
	if rec.Code != http.StatusOK {
		t.Fatalf("route status = %d: %s", rec.Code, rec.Body.String())
	}
	var rt CodelabRoute
	if err := json.Unmarshal(rec.Body.Bytes(), &rt); err != nil || len(rt.Steps) != 2 {
		t.Fatalf("route = %+v, err = %v", rt, err)
	}
	if rt.Steps[0].Title != "入口调用" || rt.Steps[0].Guide == "" {
		t.Fatalf("narrated fields missing: %+v", rt.Steps[0])
	}

	// Route-level quiz
	qBody, _ := json.Marshal(map[string]any{"route_id": rt.ID})
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/codelab/repos/"+repo.ID+"/quiz", bytes.NewReader(qBody)))
	if rec.Code != http.StatusOK {
		t.Fatalf("route quiz status = %d: %s", rec.Code, rec.Body.String())
	}
	var qz CodelabQuiz
	if err := json.Unmarshal(rec.Body.Bytes(), &qz); err != nil || qz.File != "route:"+rt.ID || len(qz.Items) != 1 {
		t.Fatalf("route quiz = %+v, err = %v", qz, err)
	}
}
