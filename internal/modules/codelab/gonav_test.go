package codelab

import (
	"context"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"dashbord/internal/store"
)

var navRepo = map[string]string{
	"go.mod": "module example.com/nav\n",
	"store/store.go": `// Package store keeps things.
package store

import "fmt"

// Store saves values.
type Store interface {
	// Save writes one value.
	Save(key string) error
}

type Mem struct{ n int }

func (m *Mem) Save(key string) error {
	m.n++
	return fmt.Errorf("x %s", key)
}

type File struct{}

func (File) Save(name string) error { return nil }
`,
	"app/app.go": `package app

import (
	"example.com/nav/store"
	"github.com/absent/lib"
)

type Service struct{ Save int }

func Run(s store.Store, v any) {
	名, x := "世界", 1; _ = s.Save(名)
	_ = x
	lib.Do(x)
	switch t := v.(type) {
	case int:
		_ = t
	}
}

var _ = Service{Save: 1}.Save
`,
	"app/app_test.go": `package app

import "example.com/nav/store"

func helper() { Run(&store.Mem{}, nil) }
`,
	"app/app_plan9.go": "package app\n\nfunc plan9() { Run(nil, nil) }\n",
}

// posOf finds the n-th occurrence of sub and returns its line and UTF-16 column.
func posOf(t *testing.T, src, sub string, n int) (int, int) {
	t.Helper()
	at := -1
	for ; n > 0; n-- {
		i := strings.Index(src[at+1:], sub)
		if i < 0 {
			t.Fatalf("%q not found", sub)
		}
		at += 1 + i
	}
	head := src[:at]
	start := strings.LastIndexByte(head, '\n') + 1
	return strings.Count(head, "\n") + 1, utf16Col(src[start:], at-start)
}

func TestGoNavigation(t *testing.T) {
	dir := t.TempDir()
	writeTestFiles(t, dir, navRepo)
	ix, err := buildGoIndex(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	info := func(file, sub string, n int) *navInfo {
		t.Helper()
		l, c := posOf(t, navRepo[file], sub, n)
		in, err := ix.Info(ctx, file, l, c)
		if err != nil || !in.Found {
			t.Fatalf("%s %q: %+v %v", file, sub, in, err)
		}
		return in
	}

	// The method of the interface, not the same-named methods or the field; after wide characters.
	save := info("app/app.go", "Save(名", 1)
	if len(save.Defs) != 1 || save.Defs[0].File != "store/store.go" || save.Defs[0].Line != 9 || save.Doc != "Save writes one value." {
		t.Fatalf("Save: %+v", save)
	}
	if v := info("app/app.go", "x)", 1); v.Kind != "var" || v.Defs[0].Line != 11 || v.Defs[0].Col != 4 {
		t.Fatalf("local variable: %+v", v)
	}
	if v := info("app/app.go", "t\n", 1); v.Defs[0].Line != 14 {
		t.Fatalf("type switch variable: %+v", v)
	}
	if v := info("app/app.go", "Save: 1", 1); v.Kind != "field" || v.Defs[0].File != "app/app.go" {
		t.Fatalf("field: %+v", v)
	}
	if v := info("store/store.go", "Errorf", 1); !v.External || v.URL != "https://pkg.go.dev/fmt#Errorf" {
		t.Fatalf("standard library: %+v", v)
	}
	if v := info("app/app.go", "Do(x", 1); !v.External || v.URL != "https://pkg.go.dev/github.com/absent/lib#Do" {
		t.Fatalf("missing dependency: %+v", v)
	}
	if v := info("app/app.go", "store.Store", 1); v.Kind != "pkg" || v.Doc != "Package store keeps things." || len(v.Defs) != 1 {
		t.Fatalf("package: %+v", v)
	}

	// Uses in tests and in files for other platforms belong to the same function.
	l, c := posOf(t, navRepo["app/app.go"], "Run(", 1)
	refs, err := ix.References(ctx, "app/app.go", l, c)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, r := range refs.Refs {
		got[r.File] = r.Kind + " " + r.In
	}
	if len(refs.Refs) != 3 || got["app/app.go"] != "def " || got["app/app_test.go"] != "call helper" || got["app/app_plan9.go"] != "call plan9" {
		t.Fatalf("references of Run: %+v", refs.Refs)
	}

	l, c = posOf(t, navRepo["store/store.go"], "Save(key", 1)
	refs, _ = ix.References(ctx, "store/store.go", l, c)
	if len(refs.Impls) != 2 || len(refs.Refs) != 2 {
		t.Fatalf("interface method: %+v", refs)
	}
	toks, _ := ix.Tokens(ctx, "app/app.go")
	if len(toks) == 0 {
		t.Fatal("no tokens")
	}
}

func TestNavigationAPI(t *testing.T) {
	e := newLab(t)
	dir := t.TempDir()
	writeTestFiles(t, dir, navRepo)
	var added struct {
		Repo store.CodelabRepo `json:"repo"`
	}
	if code := e.call("POST", "/repos", map[string]any{"display_name": "nav", "local_dir": dir, "remote_url": "https://example.com/a/nav.git"}, &added); code != http.StatusOK && code != http.StatusCreated {
		t.Fatalf("add: %d", code)
	}
	at := func(kind, file, sub string, n int) string {
		l, c := posOf(t, navRepo[file], sub, n)
		return "/repos/" + added.Repo.ID + "/nav/" + kind + "?path=" + url.QueryEscape(file) + "&line=" + strconv.Itoa(l) + "&col=" + strconv.Itoa(c)
	}
	var info navInfo
	if code := e.call("GET", at("info", "app/app.go", "Save(名", 1), nil, &info); code != 200 || info.AtDef || info.Defs[0].Text != "\tSave(key string) error" {
		t.Fatalf("info: %d %+v", code, info)
	}
	var refs navRefs
	if code := e.call("GET", at("references", "app/app_test.go", "Run(", 1), nil, &refs); code != 200 || len(refs.Refs) != 3 || refs.Refs[0].File != "app/app_test.go" {
		t.Fatalf("references: %d %+v", code, refs)
	}
	// An edit of the file shows in the next answer.
	src := strings.Replace(navRepo["store/store.go"], "\tSave(key string) error", "\n\n\tSave(key string) error", 1)
	if err := os.WriteFile(filepath.Join(dir, "store/store.go"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	if e.call("GET", at("info", "app/app.go", "Save(名", 1), nil, &info); info.Defs[0].Line != 11 {
		t.Fatalf("after edit: %+v", info.Defs)
	}
	var fail map[string]any
	if code := e.call("GET", "/repos/"+added.Repo.ID+"/nav/info?path=../../etc/passwd&line=1&col=0", nil, &fail); code != http.StatusBadRequest {
		t.Fatalf("escape: %d", code)
	}
}

// TestGoNavigationRepo reports coverage on a real repository: NAV_REPO=/path go test -run NavigationRepo -v
func TestGoNavigationRepo(t *testing.T) {
	dir := os.Getenv("NAV_REPO")
	if dir == "" {
		t.Skip("NAV_REPO not set")
	}
	start := time.Now()
	ix, err := buildGoIndex(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, l := range ix.byFile {
		n += len(l)
	}
	t.Logf("%d files, %d objects, %d identifiers in %v", len(ix.files), len(ix.objs), n, time.Since(start))
}
