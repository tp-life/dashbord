package projects

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"dashbord/internal/store"

	"github.com/go-chi/chi/v5"
)

func TestHandleReadmeLocalDiscoveryAndPriority(t *testing.T) {
	st := testStore(t)
	m := New(st)
	r := chi.NewRouter()
	m.Mount(r)

	// 1. Project without any README returns exists=false.
	emptyDir := t.TempDir()
	pEmpty, err := st.CreateProject(store.Project{Name: "empty", LocalDir: emptyDir, Kind: store.ProjectKindCode})
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/projects-hub/"+pEmpty.ID+"/readme", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("empty readme status=%d body=%s", rec.Code, rec.Body.String())
	}
	var res ReadmeResult
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	if res.Exists {
		t.Fatalf("expected exists=false, got %+v", res)
	}

	// 2. Root README.md beats README.txt and docs/README.md.
	dir := t.TempDir()
	write(t, filepath.Join(dir, "README.txt"), "plain text")
	write(t, filepath.Join(dir, "docs", "README.md"), "# docs readme")
	write(t, filepath.Join(dir, "README.md"), "# Root Title\n\nHello **world**!\n")
	p, err := st.CreateProject(store.Project{Name: "app", LocalDir: dir, Kind: store.ProjectKindCode})
	if err != nil {
		t.Fatal(err)
	}
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/projects-hub/"+p.ID+"/readme", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d", rec.Code)
	}
	res = ReadmeResult{}
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	if !res.Exists || res.Path != "README.md" || res.Format != "markdown" || res.Source != "local" || !strings.Contains(res.Content, "# Root Title") {
		t.Fatalf("unexpected readme: %+v", res)
	}

	// 3. Fallback to docs/README.md when root has no README.
	docsOnly := t.TempDir()
	write(t, filepath.Join(docsOnly, "docs", "README.md"), "# Docs Only")
	pDocs, err := st.CreateProject(store.Project{Name: "docs-only", LocalDir: docsOnly, Kind: store.ProjectKindCode})
	if err != nil {
		t.Fatal(err)
	}
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/projects-hub/"+pDocs.ID+"/readme", nil))
	res = ReadmeResult{}
	_ = json.Unmarshal(rec.Body.Bytes(), &res)
	if !res.Exists || res.Path != "docs/README.md" || res.Name != "README.md" || res.Format != "markdown" {
		t.Fatalf("docs fallback: %+v", res)
	}

	// 4. Truncation preserves valid UTF-8.
	bigDir := t.TempDir()
	bigContent := strings.Repeat("你好世界", (maxReadmeBytes/len("你好世界"))+100)
	write(t, filepath.Join(bigDir, "README.md"), bigContent)
	got, ok := readLocalReadme(bigDir)
	if !ok || !got.Truncated || !utf8.ValidString(got.Content) || len(got.Content) > maxReadmeBytes {
		t.Fatalf("truncation failed: ok=%v truncated=%v valid=%v len=%d", ok, got.Truncated, utf8.ValidString(got.Content), len(got.Content))
	}
}

func TestHandleReadmeRemoteGitHub(t *testing.T) {
	hits := 0
	rt := handlerRoundTripper(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		if r.URL.Path != "/repos/acme/demo/readme" {
			http.NotFound(w, r)
			return
		}
		md := "# Demo Remote\n\n![logo](docs/logo.png)\n"
		_ = json.NewEncoder(w).Encode(map[string]any{
			"name":         "README.md",
			"path":         "README.md",
			"size":         len(md),
			"encoding":     "base64",
			"content":      base64.StdEncoding.EncodeToString([]byte(md)),
			"html_url":     "https://github.com/acme/demo/blob/main/README.md",
			"download_url": "https://raw.githubusercontent.com/acme/demo/main/README.md",
		})
	}))

	m, r := newTestProjectsRouter(t, rt)
	st := m.st

	p, err := st.CreateProject(store.Project{Name: "demo", Kind: store.ProjectKindCode})
	if err != nil {
		t.Fatal(err)
	}
	repo := "acme/demo"
	p, err = st.UpdateProjectMeta(p.ID, store.ProjectMeta{GithubRepo: &repo})
	if err != nil {
		t.Fatal(err)
	}

	// First fetch hits server.
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/projects-hub/"+p.ID+"/readme", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	var res ReadmeResult
	_ = json.Unmarshal(rec.Body.Bytes(), &res)
	if !res.Exists || res.Source != "remote" || res.RawBaseURL != "https://raw.githubusercontent.com/acme/demo/main" || !strings.Contains(res.Content, "# Demo Remote") {
		t.Fatalf("unexpected remote readme: %+v", res)
	}
	if hits != 1 {
		t.Fatalf("expected 1 hit, got %d", hits)
	}

	// Second fetch uses cache.
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/projects-hub/"+p.ID+"/readme", nil))
	if hits != 1 {
		t.Fatalf("expected cached hit count 1, got %d", hits)
	}

	// refresh=1 bypasses cache.
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/projects-hub/"+p.ID+"/readme?refresh=1", nil))
	if hits != 2 {
		t.Fatalf("expected refreshed hit count 2, got %d", hits)
	}
}

func TestHandleReadmeAssetSecurity(t *testing.T) {
	dir := t.TempDir()
	outside := t.TempDir()
	write(t, filepath.Join(dir, "docs", "logo.svg"), `<svg xmlns="http://www.w3.org/2000/svg"></svg>`)
	write(t, filepath.Join(dir, "secret.env"), "TOKEN=123")
	write(t, filepath.Join(outside, "escape.png"), "PNGDATA")
	_ = os.Symlink(filepath.Join(outside, "escape.png"), filepath.Join(dir, "escape.png"))

	st := testStore(t)
	m := New(st)
	p, err := st.CreateProject(store.Project{Name: "assets", LocalDir: dir, Kind: store.ProjectKindCode})
	if err != nil {
		t.Fatal(err)
	}
	r := chi.NewRouter()
	m.Mount(r)

	// Valid SVG asset succeeds with sandbox CSP.
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/projects-hub/"+p.ID+"/readme/asset?path=docs/logo.svg", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("svg asset status=%d body=%s", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "image/svg+xml") {
		t.Fatalf("unexpected content-type: %q", ct)
	}
	if csp := rec.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "sandbox") {
		t.Fatalf("expected sandbox CSP for svg, got %q", csp)
	}

	// Non-image file is rejected.
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/projects-hub/"+p.ID+"/readme/asset?path=secret.env", nil))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("non-image expected 403, got %d", rec.Code)
	}

	// Path traversal is rejected.
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/projects-hub/"+p.ID+"/readme/asset?path=../escape.png", nil))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("traversal expected 403, got %d", rec.Code)
	}

	// Symlink pointing outside project directory is rejected.
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/projects-hub/"+p.ID+"/readme/asset?path=escape.png", nil))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("symlink escape expected 403, got %d", rec.Code)
	}
}
