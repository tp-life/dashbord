package deployer

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestUniqueReleaseNameNeverRepeats(t *testing.T) {
	a, b := uniqueReleaseName("20261128-120000"), uniqueReleaseName("20261128-120000")
	if a == b {
		t.Fatalf("release names must differ for the same artifact version: %s", a)
	}
	if !strings.HasPrefix(a, "20261128-120000-") {
		t.Fatalf("release name should keep the artifact version as prefix: %s", a)
	}
}

func TestParsePrevRelease(t *testing.T) {
	rels := "/opt/app/releases"
	cases := []struct{ out, want string }{
		{"__DASHBORD_PREV__=/opt/app/releases/v1-abc\n", "v1-abc"},
		{"chown noise\n__DASHBORD_PREV__=/opt/app/releases/v1-abc/\n", "v1-abc"},
		{"__DASHBORD_PREV__=\n", ""},                         // first deploy
		{"__DASHBORD_PREV__=/opt/app/releases/v2-new\n", ""}, // same as new release
		{"__DASHBORD_PREV__=/somewhere/else\n", ""},          // outside releases dir
		{"no marker", ""},
	}
	for _, c := range cases {
		if got := parsePrevRelease(c.out, rels, "v2-new"); got != c.want {
			t.Errorf("parsePrevRelease(%q)=%q want %q", c.out, got, c.want)
		}
	}
}

func TestLockDeploymentRejectsConcurrentRuns(t *testing.T) {
	e := &Engine{}
	unlock, err := e.lockDeployment("dep-1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.lockDeployment("dep-1"); !errors.Is(err, ErrDeploymentBusy) {
		t.Fatalf("expected ErrDeploymentBusy, got %v", err)
	}
	other, err := e.lockDeployment("dep-2")
	if err != nil {
		t.Fatalf("different deployments must not block each other: %v", err)
	}
	other()
	unlock()
	again, err := e.lockDeployment("dep-1")
	if err != nil {
		t.Fatalf("lock should be free after unlock: %v", err)
	}
	again()
}

func TestRollbackRejectsTraversalVersion(t *testing.T) {
	e := &Engine{}
	for _, v := range []string{"", "..", "../../etc", "a/b", `a\b`} {
		if _, err := e.Rollback(t.Context(), "dep", v, nil); err == nil || !strings.Contains(err.Error(), "无效的回滚目标版本") {
			t.Errorf("Rollback(%q) should be rejected, got %v", v, err)
		}
	}
}

func TestLocalShellPrefersPOSIXShell(t *testing.T) {
	dir := t.TempDir()
	fakeBash := filepath.Join(dir, "bash")
	if err := os.WriteFile(fakeBash, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SHELL", fakeBash)
	if got := localShell(); got != fakeBash {
		t.Fatalf("expected $SHELL %s, got %s", fakeBash, got)
	}
	t.Setenv("SHELL", "/usr/bin/fish") // not POSIX: must fall back
	if got := filepath.Base(localShell()); got != "zsh" && got != "bash" && got != "sh" {
		t.Fatalf("expected a POSIX shell fallback, got %s", got)
	}
}

func TestShouldIgnorePatterns(t *testing.T) {
	cases := []struct {
		rel      string
		base     string
		isDir    bool
		patterns []string
		want     bool
	}{
		{"logs", "logs", true, []string{"logs/"}, true},
		{"logs", "logs", false, []string{"logs/"}, false}, // dir-only pattern must not ignore a regular file
		{"logs/app.log", "app.log", false, []string{"logs/"}, true},
		{"data/runs", "runs", true, []string{"./data/runs"}, true},
		{"data/runs/2026/a.txt", "a.txt", false, []string{"/data/runs/"}, true},
		{"data/runs/2026/a.txt", "a.txt", false, []string{"data/runs/**"}, true},
		{"nested/cache", "cache", true, []string{"**/cache"}, true},
		{"a/b/debug.log", "debug.log", false, []string{"*.log"}, true},
		{"a/b/main.go", "main.go", false, []string{"*.log", "logs/"}, false},
	}
	for _, tc := range cases {
		if got := shouldIgnore(tc.rel, tc.base, tc.isDir, tc.patterns); got != tc.want {
			t.Errorf("shouldIgnore(%q, %q, isDir=%v, %v) = %v, want %v", tc.rel, tc.base, tc.isDir, tc.patterns, got, tc.want)
		}
	}
}
