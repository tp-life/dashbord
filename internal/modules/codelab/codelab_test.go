package codelab

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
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

func TestCodelabSecurityGuards(t *testing.T) {
	// 1. Git remote URL and ref option injection checks.
	for _, bad := range []string{
		"--upload-pack=touch /tmp/pwn",
		"-o",
		"file:///etc/passwd",
		"ext::sh -c id",
		"https://github.com/a/b --option",
	} {
		if err := validateGitRemoteURL(bad); err == nil {
			t.Fatalf("expected validateGitRemoteURL to reject %q", bad)
		}
	}
	for _, okURL := range []string{
		"https://github.com/golang/go.git",
		"http://example.com/team/repo",
		"ssh://git@github.com/team/repo.git",
		"git@github.com:team/repo.git",
	} {
		if err := validateGitRemoteURL(okURL); err != nil {
			t.Fatalf("expected validateGitRemoteURL to allow %q, got %v", okURL, err)
		}
	}
	for _, badRef := range []string{"--help", "-b", "main..evil", "HEAD@{0}", "main;id"} {
		if err := validateGitRef(badRef); err == nil {
			t.Fatalf("expected validateGitRef to reject %q", badRef)
		}
	}
	for _, okRef := range []string{"main", "v1.2.3", "release/2026-12", "deadbeef1234"} {
		if err := validateGitRef(okRef); err != nil {
			t.Fatalf("expected validateGitRef to allow %q, got %v", okRef, err)
		}
	}

	// 2. Symlink escape inside repo must be blocked by resolveSafeRepoPath.
	root := t.TempDir()
	outside := filepath.Join(t.TempDir(), "secret.txt")
	if err := os.WriteFile(outside, []byte("SECRET"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "ok.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "escape.go")); err != nil {
		t.Fatal(err)
	}
	if _, _, err := resolveSafeRepoPath(root, "ok.go"); err != nil {
		t.Fatalf("expected ok.go to resolve, got %v", err)
	}
	if _, _, err := resolveSafeRepoPath(root, "escape.go"); err == nil {
		t.Fatalf("expected symlink escape.go to be rejected")
	}
	if _, _, err := resolveSafeRepoPath(root, "../secret.txt"); err == nil {
		t.Fatalf("expected .. traversal to be rejected")
	}

	// 3. Server-mode LocalAllowed=false blocks binding local_dir and custom clone_root.
	m := &Module{LocalAllowed: func() bool { return false }}
	r := chi.NewRouter()
	m.Mount(r)

	req := httptest.NewRequest(http.MethodPost, "/codelab/repos", bytes.NewBufferString(`{"local_dir":"/etc"}`))
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for local_dir when LocalAllowed=false, got %d %s", rec.Code, rec.Body.String())
	}

	req2 := httptest.NewRequest(http.MethodPut, "/codelab/settings", bytes.NewBufferString(`{"local":{"clone_root":"/tmp/x"}}`))
	rec2 := httptest.NewRecorder()
	r.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for clone_root when LocalAllowed=false, got %d %s", rec2.Code, rec2.Body.String())
	}
}
