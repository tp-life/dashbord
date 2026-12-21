package tailscale

import (
	"context"
	"io"
	"testing"

	"github.com/tp-life/dashbord/modules/hostkit/cmdkit"
)

type noPath struct{}

func (noPath) Run(context.Context, cmdkit.Cmd) ([]byte, error)           { return nil, nil }
func (noPath) Stream(context.Context, cmdkit.Cmd) (io.ReadCloser, error) { return nil, nil }
func (noPath) LookPath(string) bool                                      { return false }

func TestMacBinaryAndDaemonDetection(t *testing.T) {
	files := map[string]bool{}
	ts := &Integration{local: noPath{}, GOOS: "darwin", statFile: func(p string) bool { return files[p] }}

	if got := ts.resolveLocalBinary("tailscale"); got != "tailscale" {
		t.Fatalf("nothing installed: got %q", got)
	}
	if refs := ts.daemonRefs(); len(refs) != 0 {
		t.Fatalf("app-only mac must expose no daemon, got %+v", refs)
	}

	files["/Applications/Tailscale.app/Contents/MacOS/Tailscale"] = true
	if got := ts.resolveLocalBinary("tailscale"); !isMacAppCLI(got) {
		t.Fatalf("app CLI not found: %q", got)
	}
	files["/opt/homebrew/bin/tailscale"] = true
	files["/Library/LaunchDaemons/homebrew.mxcl.tailscale.plist"] = true
	if got := ts.resolveLocalBinary("tailscale"); got != "/opt/homebrew/bin/tailscale" {
		t.Fatalf("homebrew CLI should win: %q", got)
	}
	if refs := ts.daemonRefs(); len(refs) != 1 || refs[0].Kind != "launchd" || refs[0].Ref != "homebrew.mxcl.tailscale" {
		t.Fatalf("refs = %+v", refs)
	}
	if got := ts.resolveLocalBinary("/custom/tailscale"); got != "/custom/tailscale" {
		t.Fatalf("explicit path must be kept: %q", got)
	}

	linux := &Integration{local: noPath{}, GOOS: "linux"}
	if refs := linux.daemonRefs(); len(refs) != 1 || refs[0].Ref != "tailscaled.service" {
		t.Fatalf("linux refs = %+v", refs)
	}
	if got := linux.resolveLocalBinary("tailscale"); got != "tailscale" {
		t.Fatalf("linux binary = %q", got)
	}
}

type onPath struct{ noPath }

func (onPath) LookPath(string) bool { return true }

// A Homebrew/PATH CLI cannot reach the GUI app's IPNExtension; the app's own CLI must be used.
func TestMacAppExtensionBeatsPathCLI(t *testing.T) {
	files := map[string]bool{"/Applications/Tailscale.app/Contents/MacOS/Tailscale": true}
	ts := &Integration{local: onPath{}, GOOS: "darwin", statFile: func(p string) bool { return files[p] }}
	if got := ts.resolveLocalBinary("tailscale"); !isMacAppCLI(got) {
		t.Fatalf("app extension daemon: got %q", got)
	}
	files["/var/run/tailscaled.socket"] = true
	if got := ts.resolveLocalBinary("tailscale"); got != "tailscale" {
		t.Fatalf("open-source tailscaled running: PATH CLI should be kept, got %q", got)
	}
}
