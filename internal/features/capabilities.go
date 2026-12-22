package features

// Host capabilities: which host-bound features work on the machine this Dashbord process runs on.
//
// Multi-device sync policy (AGENTS.md 1.1-3 — explicitly excluded):
// Capabilities are pure runtime state derived from the environment (DASHBORD_PROFILE,
// DASHBORD_ALLOW_EXEC) and from probing installed binaries / service managers. Nothing here is
// persisted in dashbord.db or app_settings, nothing emits to sync_outbox, and nothing is part of
// snapshots or full-device backups: each machine (desktop vs remote server) answers for itself.
//
// Capabilities are independent of feature switches (Registry.Gate, 409 module_disabled): a feature
// switch is the user's choice, a capability is what the host allows. Missing capabilities answer
// 403 {"error":"capability_unavailable"} and the web UI shows "在此主机不可用" without an enable button.
// The registry itself is the kernel's (github.com/tp-life/workbench/features).

import (
	"net/http"

	wbfeatures "github.com/tp-life/workbench/features"
)

type (
	CapStatus       = wbfeatures.CapStatus
	Capability      = wbfeatures.Capability
	Probe           = wbfeatures.Probe
	Capabilities    = wbfeatures.Capabilities
	CapabilityError = wbfeatures.CapabilityError
)

const (
	CapAvailable   = wbfeatures.CapAvailable
	CapUnavailable = wbfeatures.CapUnavailable
	CapRestricted  = wbfeatures.CapRestricted
	CapExec        = wbfeatures.CapExec
)

var ErrCapability = wbfeatures.ErrCapability

// Well-known capability IDs (shared with the web UI, see web/src/shell/features.tsx).
const (
	CapLocalServices  = "local.services"   // 本机服务 module (systemd / launchd / docker / processes / sudo config edits)
	CapProjectScripts = "projects.scripts" // project scripts, release & CI files written into local repos
	CapLocalBuild     = "deploy.build"     // local build & pack before deploying
	CapFileBrowser    = "deploy.fs"        // browse this host's filesystem, ~/.ssh keys, local artifacts
	CapCodeRunner     = "practice.run"     // compile & run practice code
	CapLocalTerminal  = "terminal.local"   // shell on this host (proxyd terminal)
	CapLocalInstall   = "connectors.install"
	CapPrivateNet     = "net.private"  // outbound requests to loopback / private / metadata addresses (HTTP debugger)
	CapLocalFrpc      = "frp.local"    // frpc running on this machine
	CapAutostart      = "autostart"    // install / remove this panel's own service unit
	CapToolBinaries   = "tools.binary" // configure & self-update helper binaries (yt-dlp, go) and plugin dev-link paths
)

// NewCapabilities builds the registry. server is the server profile; allowExec is DASHBORD_ALLOW_EXEC.
func NewCapabilities(server, allowExec bool) *Capabilities {
	c := wbfeatures.NewCapabilities(server, allowExec)
	c.RestrictedHint = "确有需要时，在服务器的服务环境中设置 DASHBORD_ALLOW_EXEC=1 并重启 Dashbord"
	return c
}

// WriteUnavailable answers a request blocked by capability cp.
func WriteUnavailable(w http.ResponseWriter, cp Capability) { wbfeatures.WriteUnavailable(w, cp) }
