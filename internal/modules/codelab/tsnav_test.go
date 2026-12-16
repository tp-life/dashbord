package codelab

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha512"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"dashbord/internal/store"
)

func npmArchive(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for name, body := range files {
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(body)), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		_, _ = tw.Write([]byte(body))
	}
	_ = tw.WriteHeader(&tar.Header{Name: "package/link", Linkname: "/etc/passwd", Typeflag: tar.TypeSymlink})
	_ = tw.Close()
	_ = gz.Close()
	return buf.Bytes()
}

func TestInstallTypeScript(t *testing.T) {
	raw := npmArchive(t, map[string]string{"package/lib/tsc": "binary", "package/lib/lib.d.ts": "types", "elsewhere/x": "no"})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "-"+tsVersion+".tgz") {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(raw)
	}))
	defer srv.Close()
	defer func(old string) { tsRegistry = old }(tsRegistry)
	tsRegistry = srv.URL

	m := New(nil, nil, nil, nil, t.TempDir())
	if err := m.installTS(context.Background(), "bm90IGl0"); err == nil || !strings.Contains(err.Error(), "校验") {
		t.Fatalf("wrong checksum accepted: %v", err)
	}
	if _, err := os.Stat(m.tsBinary()); err == nil {
		t.Fatal("unverified file installed")
	}
	sum := sha512.Sum512(raw)
	if err := m.installTS(context.Background(), base64.StdEncoding.EncodeToString(sum[:])); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(m.tsBinary()); err != nil || fi.Mode().Perm() != 0o755 || !m.tsStatus().Installed {
		t.Fatalf("binary: %v %v", fi, err)
	}
	left, _ := os.ReadDir(filepath.Join(m.DataDir, "bin"))
	files, _ := os.ReadDir(m.tsDir())
	if len(left) != 1 || len(files) != 1 {
		t.Fatalf("unexpected files: %v %v", left, files)
	}
	if err := unpackNPM(npmArchive(t, map[string]string{"package/../../evil": "x"}), t.TempDir()); err != nil {
		t.Fatal(err) // cleaned to a path outside of package/: ignored
	}

	m.LocalAllowed = func() bool { return false }
	rec := httptest.NewRecorder()
	m.handleTSInstall(rec, httptest.NewRequest("POST", "/", nil))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("server mode: %d", rec.Code)
	}
}

func TestStartFiles(t *testing.T) {
	got := startFiles(tsRepo{files: []string{"a/src/x.ts", "a/src/y.ts", "b/z.ts", "root.ts"}, configs: []string{"", "a", "b"}})
	if strings.Join(got, " ") != "a/src/x.ts b/z.ts root.ts" {
		t.Fatalf("%v", got)
	}
	if got := startFiles(tsRepo{files: []string{"x.ts", "y.ts"}}); len(got) != 2 {
		t.Fatalf("%v", got)
	}
}

// TestTypeScriptNavigation drives the real compiler: TS_DIR=/path/to/@typescript/typescript-<platform>
func TestTypeScriptNavigation(t *testing.T) {
	tsDir := os.Getenv("TS_DIR")
	if tsDir == "" {
		t.Skip("TS_DIR not set")
	}
	files := map[string]string{
		"packages/core/tsconfig.json": `{"compilerOptions":{"strict":true}}`,
		"packages/core/store.ts":      "/** Keeps things. */\nexport interface Store {\n  save(key: string): void\n}\nexport class Mem implements Store {\n  save(key: string) {}\n}\n",
		"packages/app/tsconfig.json":  `{"compilerOptions":{"strict":true,"jsx":"preserve"}}`,
		"packages/app/main.tsx":       "import { Store, Mem } from '../core/store'\nexport const run = (s: Store) => <b onClick={() => s.save('世界')}>x</b>\nrun(new Mem())\n",
		"plain.js":                    "export function f() {}\nf()\n",
	}
	m := New(nil, nil, nil, nil, t.TempDir())
	defer m.Close()
	if err := os.MkdirAll(filepath.Dir(m.tsDir()), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(tsDir, m.tsDir()); err != nil {
		t.Fatal(err)
	}
	// A name with a space and wide characters must survive the trip through URIs.
	dir := filepath.Join(t.TempDir(), "我的 repo")
	writeTestFiles(t, dir, files)
	rp := &store.CodelabRepo{ID: "r", LocalDir: dir}
	ctx := context.Background()
	nav := func() navigator {
		t.Helper()
		n, err := m.tsNavigator(ctx, rp)
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	n := nav()
	l, c := posOf(t, files["packages/app/main.tsx"], "save(", 1)
	info, err := n.Info(ctx, "packages/app/main.tsx", l, c)
	if err != nil || len(info.Defs) != 1 || info.Defs[0].File != "packages/core/store.ts" || info.Defs[0].Line != 3 || !strings.Contains(info.Signature, "save(key: string)") {
		t.Fatalf("info: %+v %v", info, err)
	}
	l, c = posOf(t, files["packages/core/store.ts"], "Store", 1)
	refs, err := n.References(ctx, "packages/core/store.ts", l, c)
	if err != nil || len(refs.Refs) != 4 || len(refs.Impls) != 1 { // definition, implements, import, parameter
		t.Fatalf("references: %+v %v", refs, err)
	}
	if refs.Refs[0].Kind != "def" && refs.Refs[1].Kind != "def" && refs.Refs[2].Kind != "def" && refs.Refs[3].Kind != "def" {
		t.Fatalf("no definition marked: %+v", refs.Refs)
	}
	if info, err := n.Info(ctx, "plain.js", 2, 0); err != nil || len(info.Defs) != 1 {
		t.Fatalf("javascript: %+v %v", info, err)
	}
	toks, err := n.Tokens(ctx, "packages/app/main.tsx")
	if err != nil || len(toks) < 5 {
		t.Fatalf("tokens: %v %v", toks, err)
	}

	// Same server while nothing changes, a new one after an edit.
	if nav() != n {
		t.Fatal("restarted without a change")
	}
	writeTestFiles(t, dir, map[string]string{"packages/core/store.ts": "\n\n" + files["packages/core/store.ts"]})
	m.tsChecked = m.tsChecked.Add(-2 * tsRecheck)
	n2 := nav()
	l, c = posOf(t, files["packages/app/main.tsx"], "save(", 1)
	if info, err := n2.Info(ctx, "packages/app/main.tsx", l, c); n2 == n || err != nil || info.Defs[0].Line != 5 {
		t.Fatalf("after edit: %+v %v", info, err)
	}
	m.stopTS()
	if n2.(*tsNavigator).client.alive() {
		t.Fatal("still running")
	}
}

// The reader needs a list, not null, to open a repository without Go.
func TestAnalyzeRepoWithoutGo(t *testing.T) {
	dir := t.TempDir()
	writeTestFiles(t, dir, map[string]string{"src/a.tsx": "export {}\n"})
	res, err := AnalyzeRepo(dir, "")
	if err != nil || res.Files == nil {
		t.Fatalf("%+v %v", res, err)
	}
	if files, _ := repoTree(dir); len(files) != 1 {
		t.Fatalf("tree: %v", files)
	}
}
