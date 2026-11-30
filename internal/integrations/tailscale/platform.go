package tailscale

import (
	"os"
	"runtime"
	"strings"

	"dashbord/internal/connector"
)

// macOS locations of the tailscale CLI, in preference order. The app's bundled binary acts as the CLI
// when invoked from a terminal; Homebrew installs the open-source tailscale + tailscaled.
var macCLICandidates = []string{
	"/opt/homebrew/bin/tailscale",
	"/usr/local/bin/tailscale",
	macAppCLI,
}

// LaunchDaemons that run the open-source tailscaled on macOS: `tailscaled install-system-daemon`
// and `sudo brew services start tailscale`. The App Store / standalone app runs as a system
// extension managed by the app itself, so it has no service to show or control here.
var macDaemons = []string{"com.tailscale.tailscaled", "homebrew.mxcl.tailscale"}

func (t *Integration) goos() string {
	if t.GOOS != "" {
		return t.GOOS
	}
	return runtime.GOOS
}

func (t *Integration) exists(p string) bool {
	if t.statFile != nil {
		return t.statFile(p)
	}
	st, err := os.Stat(p)
	return err == nil && !st.IsDir()
}

// daemonRefs are the services that run tailscaled on this OS.
func (t *Integration) daemonRefs() []connector.ServiceRef {
	if t.goos() != "darwin" {
		return []connector.ServiceRef{{Kind: "systemd", Scope: "system", Ref: "tailscaled.service", Name: "tailscaled"}}
	}
	for _, label := range macDaemons {
		if t.exists("/Library/LaunchDaemons/" + label + ".plist") {
			return []connector.ServiceRef{{Kind: "launchd", Scope: "system", Ref: label, Name: "tailscaled"}}
		}
	}
	return nil
}

const (
	macAppCLI       = "/Applications/Tailscale.app/Contents/MacOS/Tailscale"
	macDaemonSocket = "/var/run/tailscaled.socket"
)

// resolveLocalBinary keeps an explicit path or a command found on PATH; on macOS a bare "tailscale"
// that is not on PATH (common when dashbord runs from launchd) falls back to the known locations.
// When the GUI app (IPNExtension) is the daemon — no open-source tailscaled socket or LaunchDaemon —
// only the app's bundled CLI can reach it, so it wins over a Homebrew/PATH CLI that would dial
// /var/run/tailscaled.socket and fail.
func (t *Integration) resolveLocalBinary(bin string) string {
	if strings.Contains(bin, "/") || t.goos() != "darwin" {
		return bin
	}
	if bin == "tailscale" && t.macAppOwnsDaemon() {
		return macAppCLI
	}
	if t.local != nil && t.local.LookPath(bin) {
		return bin
	}
	if bin != "tailscale" {
		return bin
	}
	for _, c := range macCLICandidates {
		if t.exists(c) {
			return c
		}
	}
	return bin
}

// macAppOwnsDaemon: the Tailscale app is installed and no open-source tailscaled is set up.
func (t *Integration) macAppOwnsDaemon() bool {
	return t.exists(macAppCLI) && !t.exists(macDaemonSocket) && len(t.daemonRefs()) == 0
}

func isMacAppCLI(bin string) bool {
	return strings.Contains(bin, "/Tailscale.app/")
}
