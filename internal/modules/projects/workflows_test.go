package projects

import (
	"context"
	"os/exec"
	"strings"
	"testing"
)

func TestParseWorkflow(t *testing.T) {
	lw := parseWorkflow("release.yml", []byte(`name: Release
on:
  push:
    branches: [main]
    tags: ["v*"]
  schedule:
    - cron: "0 3 * * 1"
  workflow_dispatch:
    inputs:
      env:
        description: Target
        type: choice
        options: [staging, prod]
        default: staging
        required: true
      dry:
        type: boolean
jobs:
  build:
    runs-on: ubuntu-latest
    steps: [{run: make}]
  deploy:
    name: Deploy it
    runs-on: ubuntu-latest
    steps: [{run: make deploy}]
`))
	if lw.Error != "" || lw.Name != "Release" || lw.Path != ".github/workflows/release.yml" || !lw.Dispatchable {
		t.Fatalf("%+v", lw)
	}
	if strings.Join(lw.Triggers, ",") != "push,schedule,workflow_dispatch" || strings.Join(lw.Branches, ",") != "main" || lw.Schedules[0] != "0 3 * * 1" {
		t.Fatalf("triggers: %+v", lw)
	}
	if strings.Join(lw.Jobs, ",") != "build,deploy（Deploy it）" {
		t.Fatalf("jobs: %v", lw.Jobs)
	}
	if len(lw.Inputs) != 2 || lw.Inputs[0].Name != "env" || lw.Inputs[0].Type != "choice" || lw.Inputs[0].Default != "staging" || !lw.Inputs[0].Required || len(lw.Inputs[0].Options) != 2 || lw.Inputs[1].Type != "boolean" {
		t.Fatalf("inputs: %+v", lw.Inputs)
	}

	for src, want := range map[string]string{
		"on: push\njobs: {a: {runs-on: x}}":                 "push",
		"on: [push, pull_request]\njobs: {a: {runs-on: x}}": "push,pull_request",
	} {
		if got := strings.Join(parseWorkflow("a.yml", []byte(src)).Triggers, ","); got != want {
			t.Errorf("%q → %q", src, got)
		}
	}
	if parseWorkflow("bad.yml", []byte("on: [push\n")).Error == "" {
		t.Error("broken YAML not reported")
	}
	if checkWorkflowYAML("name: x\njobs: {a: {runs-on: x}}\n") == nil {
		t.Error("missing on: accepted")
	}
	for _, bad := range []string{"", "../x.yml", "a/b.yml", ".hidden.yml", "x.txt"} {
		if validWorkflowFile(bad) == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestRemoteResolution(t *testing.T) {
	old := sshHostname
	t.Cleanup(func() { sshHostname = old })
	sshHostname = func(_ context.Context, alias string) string {
		if alias == "github-work" {
			return "github.com"
		}
		return alias
	}
	ctx := context.Background()
	for u, want := range map[string]string{
		"git@github.com:o/r.git":               "o/r",
		"https://github.com/o/r":               "o/r",
		"https://user:tok@github.com/o/r.git":  "o/r",
		"ssh://git@ssh.github.com:443/o/r.git": "o/r",
		"git@github-work:o/r.git":              "o/r",
		"ssh://git@github-work/o/r":            "o/r",
		"git@gitlab.com:o/r.git":               "",
		"https://github.com/o/r/extra":         "",
		"/srv/git/r.git":                       "",
	} {
		if got := resolveGitHubRepo(ctx, u); got != want {
			t.Errorf("%s → %q, want %q", u, got, want)
		}
	}

	// Prefers the remote the branch tracks, but a GitHub remote over a non-GitHub one;
	// url.insteadOf rewrites are applied by git itself.
	dir := t.TempDir()
	g := func(args ...string) {
		t.Helper()
		if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	g("init", "-q", "-b", "main")
	g("remote", "add", "mirror", "git@gitlab.com:o/r.git")
	g("remote", "add", "origin", "gh:o/r")
	g("config", "url.git@github.com:.insteadOf", "gh:")
	info, err := gitRepoInfo(ctx, dir)
	if err != nil || info.RemoteName != "origin" || info.GithubRepo != "o/r" || info.Remote != "git@github.com:o/r" {
		t.Fatalf("%+v %v", info, err)
	}
	g("remote", "remove", "origin")
	info, _ = gitRepoInfo(ctx, dir)
	if info.RemoteName != "mirror" || info.GithubRepo != "" {
		t.Fatalf("non-github remote: %+v", info)
	}
}
