package projects

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func run(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=T", "GIT_AUTHOR_EMAIL=t@example.com",
		"GIT_COMMITTER_NAME=T", "GIT_COMMITTER_EMAIL=t@example.com",
		"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// newRepos makes a bare "remote" and a clone with two commits pushed and one local commit ahead.
func newRepos(t *testing.T) (remote, work string) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	t.Setenv("GIT_CONFIG_SYSTEM", "/dev/null")
	root := t.TempDir()
	remote = filepath.Join(root, "remote.git")
	work = filepath.Join(root, "work")
	run(t, root, "init", "--bare", "-b", "main", remote)
	run(t, root, "clone", remote, work)
	run(t, work, "checkout", "-b", "main")
	// User settings that change diff / log output must not break parsing.
	run(t, work, "config", "diff.mnemonicPrefix", "true")
	run(t, work, "config", "diff.noprefix", "true")
	write(t, filepath.Join(work, "a.txt"), "one\n")
	run(t, work, "add", ".")
	run(t, work, "commit", "-m", "first")
	write(t, filepath.Join(work, "a.txt"), "one\ntwo\n")
	run(t, work, "commit", "-am", "second #3")
	run(t, work, "push", "-u", "origin", "main")
	write(t, filepath.Join(work, "b.txt"), "bee\n")
	run(t, work, "add", "b.txt")
	run(t, work, "commit", "-m", "third", "-m", "body text")
	return remote, work
}

func TestStatusLogShow(t *testing.T) {
	_, work := newRepos(t)
	ctx := context.Background()

	// Dirty tree: one modified, one staged rename, one untracked file with a space.
	write(t, filepath.Join(work, "a.txt"), "changed\n")
	run(t, work, "mv", "b.txt", "c.txt")
	write(t, filepath.Join(work, "new dir", "n e w.txt"), "x\n")

	st, err := gitStatus(ctx, work)
	if err != nil {
		t.Fatal(err)
	}
	if st.Branch != "main" || st.Upstream != "origin/main" || st.Ahead != 1 || st.Behind != 0 {
		t.Fatalf("branch info: %+v", st.GitSnapshot)
	}
	if st.Changed != 2 || st.Untracked != 1 || st.HeadMsg != "third" {
		t.Fatalf("counts: %+v files=%+v", st.GitSnapshot, st.Files)
	}
	var renamed, untracked bool
	for _, f := range st.Files {
		if f.Kind == "renamed" && f.Path == "c.txt" && f.OrigPath == "b.txt" && f.Staged {
			renamed = true
		}
		if f.Kind == "untracked" && f.Path == "new dir/n e w.txt" {
			untracked = true
		}
	}
	if !renamed || !untracked {
		t.Fatalf("files: %+v", st.Files)
	}

	commits, err := gitLog(ctx, work, "", 0, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(commits) != 3 || commits[0].Subject != "third" || commits[0].Body != "body text" || len(commits[2].Parents) != 0 || commits[0].Parents[0] != commits[1].SHA {
		t.Fatalf("log: %+v", commits)
	}
	if !strings.Contains(strings.Join(commits[1].Refs, ","), "origin/main") {
		t.Fatalf("refs: %v", commits[1].Refs)
	}

	d, err := gitShow(ctx, work, commits[1].SHA)
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Files) != 1 || d.Files[0].Path != "a.txt" || d.Files[0].Additions != 1 || d.Files[0].Deletions != 0 {
		t.Fatalf("show: %+v", d.Files)
	}
	root, err := gitShow(ctx, work, commits[2].SHA)
	if err != nil || len(root.Files) != 1 || root.Files[0].Status != "A" {
		t.Fatalf("root show: %v %+v", err, root)
	}

	wd, err := gitWorkDiff(ctx, work, "a.txt", false)
	if err != nil || wd.Additions != 1 || wd.Deletions != 2 {
		t.Fatalf("work diff: %v %+v", err, wd)
	}
	ud, err := gitWorkDiff(ctx, work, "new dir/n e w.txt", false)
	if err != nil || ud.Status != "A" || ud.Additions != 1 {
		t.Fatalf("untracked diff: %v %+v", err, ud)
	}
	if _, err := gitWorkDiff(ctx, work, "../etc/passwd", false); err == nil {
		t.Fatal("path escape accepted")
	}

	refs, err := gitRefs(ctx, work)
	if err != nil {
		t.Fatal(err)
	}
	var cur bool
	for _, r := range refs {
		if r.Kind == "local" && r.Name == "main" && r.Current && r.Upstream == "origin/main" {
			cur = true
		}
	}
	if !cur {
		t.Fatalf("refs: %+v", refs)
	}
}

func TestRemoteOps(t *testing.T) {
	remote, work := newRepos(t)
	ctx := context.Background()
	if _, err := gitRemoteOp(ctx, work, "push"); err != nil {
		t.Fatal(err)
	}
	st, _ := gitStatus(ctx, work)
	if st.Ahead != 0 {
		t.Fatalf("ahead after push: %d", st.Ahead)
	}

	// Another clone pushes; work fetches (behind 1) and fast-forwards.
	other := filepath.Join(filepath.Dir(remote), "other")
	run(t, filepath.Dir(remote), "clone", remote, other)
	write(t, filepath.Join(other, "o.txt"), "o\n")
	run(t, other, "add", ".")
	run(t, other, "commit", "-m", "other")
	run(t, other, "push")

	if _, err := gitRemoteOp(ctx, work, "fetch"); err != nil {
		t.Fatal(err)
	}
	st, _ = gitStatus(ctx, work)
	if st.Behind != 1 {
		t.Fatalf("behind after fetch: %d", st.Behind)
	}
	if _, err := gitRemoteOp(ctx, work, "pull"); err != nil {
		t.Fatal(err)
	}

	// Diverged history: pull --ff-only must refuse instead of merging.
	write(t, filepath.Join(other, "o.txt"), "o2\n")
	run(t, other, "commit", "-am", "other2")
	run(t, other, "push")
	write(t, filepath.Join(work, "w.txt"), "w\n")
	run(t, work, "add", ".")
	run(t, work, "commit", "-m", "local")
	if _, err := gitRemoteOp(ctx, work, "pull"); err == nil {
		t.Fatal("diverged pull succeeded")
	}
	// Push is rejected (non-fast-forward), never forced.
	if _, err := gitRemoteOp(ctx, work, "push"); err == nil {
		t.Fatal("diverged push succeeded")
	}
	if _, err := gitRemoteOp(ctx, work, "rebase"); err == nil {
		t.Fatal("unknown op accepted")
	}
}

func TestEmptyRepoAndNotRepo(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	dir := t.TempDir()
	if _, err := gitStatus(context.Background(), dir); err != errNotRepo {
		t.Fatalf("want errNotRepo, got %v", err)
	}
	run(t, dir, "init", "-b", "main")
	st, err := gitStatus(context.Background(), dir)
	if err != nil || st.Branch != "main" || st.HeadSHA != "" {
		t.Fatalf("empty status: %v %+v", err, st)
	}
	if c, err := gitLog(context.Background(), dir, "", 0, 10); err != nil || len(c) != 0 {
		t.Fatalf("empty log: %v %v", err, c)
	}
}

func TestGithubRepoFromURL(t *testing.T) {
	cases := map[string]string{
		"git@github.com:foo/bar.git":         "foo/bar",
		"https://github.com/foo/bar":         "foo/bar",
		"https://github.com/foo/bar.git/":    "foo/bar",
		"ssh://git@github.com/foo/bar.git":   "foo/bar",
		"https://tok@github.com/foo/bar.git": "foo/bar",
		"https://gitlab.com/foo/bar.git":     "",
		"git@github.com:foo/bar/extra.git":   "",
	}
	for in, want := range cases {
		if got := githubRepoFromURL(in); got != want {
			t.Errorf("%s: got %q want %q", in, got, want)
		}
	}
}

func TestValidRef(t *testing.T) {
	for _, bad := range []string{"-x", "--output=/tmp/x", "a..b", "a b", "HEAD~1", "a:b"} {
		if validRef(bad) == nil {
			t.Errorf("accepted %q", bad)
		}
	}
	for _, ok := range []string{"main", "origin/main", "v1.2.3", "feat/x-y"} {
		if validRef(ok) != nil {
			t.Errorf("rejected %q", ok)
		}
	}
}

func TestScanRepos(t *testing.T) {
	root := t.TempDir()
	for _, d := range []string{"a/.git", "b/c/.git", "b/c/inner/.git", "node_modules/x/.git", ".hidden/y/.git", "d/e/f/g/h/.git"} {
		if err := os.MkdirAll(filepath.Join(root, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	got, _ := scanRepos(root, 3)
	var names []string
	for _, c := range got {
		rel, _ := filepath.Rel(root, c.Dir)
		names = append(names, rel)
	}
	if strings.Join(names, ",") != "a,b/c" {
		t.Fatalf("scan: %v", names)
	}
}
