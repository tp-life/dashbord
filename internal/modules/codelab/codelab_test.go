package codelab

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeTestFiles(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for rel, content := range files {
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestAnalyzeRepo_MultiPackageTyped(t *testing.T) {
	dir := t.TempDir()
	writeTestFiles(t, dir, map[string]string{
		"go.mod": "module example.com/mini\n\ngo 1.22\n",
		"storage/store.go": `package storage

type Engine interface {
	Put(k, v string) error
	Get(k string) (string, bool)
}

type MemEngine struct {
	data map[string]string
}

func NewMemEngine() *MemEngine {
	return &MemEngine{data: map[string]string{}}
}

func (m *MemEngine) Put(k, v string) error {
	m.data[k] = v
	return nil
}

func (m *MemEngine) Get(k string) (string, bool) {
	v, ok := m.data[k]
	return v, ok
}
`,
		"storage/store_test.go": `package storage
import "testing"
func TestMem(t *testing.T) {}
`,
		"server/http.go": `package server

import (
	"net/http"
	"example.com/mini/storage"
)

type Server struct {
	eng storage.Engine
}

func New(e storage.Engine) *Server {
	return &Server{eng: e}
}

func (s *Server) Routes(mux *http.ServeMux) {
	mux.HandleFunc("/api/kv", s.handleKV)
}

func (s *Server) handleKV(w http.ResponseWriter, r *http.Request) {
	_ = s.eng.Put("a", "b")
}
`,
		"cmd/app/main.go": `package main

import (
	"net/http"
	"example.com/mini/server"
	"example.com/mini/storage"
)

func init() {}

func main() {
	eng := storage.NewMemEngine()
	srv := server.New(eng)
	mux := http.NewServeMux()
	srv.Routes(mux)
}
`,
	})

	res, err := AnalyzeRepo(dir, "")
	if err != nil {
		t.Fatalf("AnalyzeRepo failed: %v", err)
	}
	if res.Mode != "typed" {
		t.Fatalf("expected typed mode, got %s (%s)", res.Mode, res.FallbackWarning)
	}
	if len(res.Packages) != 3 {
		t.Fatalf("expected 3 packages, got %d", len(res.Packages))
	}

	// Verify package dep graph & core package marking (storage imported by both server and cmd/app)
	foundCore := false
	for _, p := range res.Packages {
		if p.ImportPath == "example.com/mini/storage" {
			if !p.HasTests || p.InboundDeps != 2 || !p.IsCore {
				t.Fatalf("expected storage to be core with tests & 2 inbound deps, got %+v", p)
			}
			foundCore = true
		}
	}
	if !foundCore {
		t.Fatal("missing storage package")
	}

	// Verify interface implementation: MemEngine implements Engine
	foundImpl := false
	for _, im := range res.Impls {
		if im.InterfaceName == "Engine" && im.ConcreteName == "MemEngine" {
			foundImpl = true
		}
	}
	if !foundImpl {
		t.Fatalf("expected MemEngine to implement Engine, got %+v", res.Impls)
	}

	// Verify entrypoints: main, init, HTTP /api/kv
	epKinds := map[string]bool{}
	for _, ep := range res.Entrypoints {
		epKinds[ep.Kind] = true
	}
	if !epKinds["main"] || !epKinds["init"] || !epKinds["http"] {
		t.Fatalf("missing expected entrypoints: %+v", res.Entrypoints)
	}

	// Verify call graph + interface call detection
	down := ExpandCallGraph(res, "main.main", "down", 2)
	if len(down) == 0 {
		t.Fatal("expected non-empty callgraph from main.main")
	}
	foundIfaceCall := false
	for _, e := range res.CallEdges {
		if strings.Contains(e.Caller, "handleKV") && e.ViaIface {
			foundIfaceCall = true
		}
	}
	if !foundIfaceCall {
		t.Fatalf("expected interface call edge from handleKV, got %+v", res.CallEdges)
	}

	// Verify context pruning around handleKV
	pruned := BuildPrunedContext(res, dir, "server/http.go", 20, 22)
	if !strings.Contains(pruned, "handleKV") || !strings.Contains(pruned, "Server") {
		t.Fatalf("pruned context missing expected symbol/type: %s", pruned)
	}

	// Verify gzip cache roundtrip
	gz, err := CompressAnalysis(res)
	if err != nil {
		t.Fatal(err)
	}
	rt, err := DecompressAnalysis(gz)
	if err != nil || len(rt.Packages) != len(res.Packages) {
		t.Fatalf("gzip roundtrip failed: %v", err)
	}
}

func TestAnalyzeRepo_SyntaxFallback(t *testing.T) {
	dir := t.TempDir()
	writeTestFiles(t, dir, map[string]string{
		"go.mod": "module example.com/broken\n\ngo 1.22\n",
		"main.go": `package main

import "github.com/nonexistent/thirdparty/gin"

type Runner interface {
	Run()
}

type Worker struct{}
func (w *Worker) Run() {}

func main() {
	r := gin.Default()
	r.GET("/health", nil)
}
`,
	})
	res, err := AnalyzeRepo(dir, "")
	if err != nil {
		t.Fatalf("AnalyzeRepo should not fail on missing external dep: %v", err)
	}
	if res.Mode != "syntax_fallback" || res.FallbackWarning == "" {
		t.Fatalf("expected syntax_fallback mode, got %s", res.Mode)
	}
	// Should STILL detect Worker implements Runner and gin GET /health route!
	foundImpl, foundRoute := false, false
	for _, im := range res.Impls {
		if im.InterfaceName == "Runner" && im.ConcreteName == "Worker" {
			foundImpl = true
		}
	}
	for _, ep := range res.Entrypoints {
		if ep.Kind == "http" && ep.Detail == "/health" {
			foundRoute = true
		}
	}
	if !foundImpl || !foundRoute {
		t.Fatalf("fallback mode missed impl=%v or route=%v", foundImpl, foundRoute)
	}
}
