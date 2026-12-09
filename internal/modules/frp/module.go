// Package frp manages frp tunnels: frps servers and frpc clients installed by Dashbord (remote ones
// through the deploy module's host actions, the local one here), live status read from their
// loopback admin APIs, and tunnels stored in SQLite and rendered into frpc.toml.
//
// The UI lives inside the 组网 (Tailscale) module; this module has routes but no UI of its own.
package frp

import (
	"context"
	"net/http"
	"path/filepath"
	"runtime"
	"sync"
	"time"

	"dashbord/internal/cmdkit"
	"dashbord/internal/module"
	"dashbord/internal/modules/localsvc"
	"dashbord/internal/sshkit"
	"dashbord/internal/store"
)

// LocalServices is the part of the local services module used to run the local frpc.
type LocalServices interface {
	StatusOfRef(ctx context.Context, kind, scope, ref string) localsvc.RefStatus
	ControlRef(ctx context.Context, kind, scope, ref, action string) (localsvc.RefStatus, error)
}

// Module is the frp management module.
type Module struct {
	st      *store.Store
	runner  cmdkit.Runner
	local   LocalServices
	dataDir string
	http    *http.Client
	goos    string
	goarch  string

	// mu serialises config changes (tunnel edits render and push whole files).
	mu sync.Mutex

	// LocalAllowed, when set, must return nil for frpc to run on this machine (host capability
	// frp.local: on a server-profile panel a local frpc would expose the server, not the desktop).
	LocalAllowed func() error

	// EnsureCaddy installs Caddy on a host when missing (deploy module); nil = Caddy must exist.
	EnsureCaddy func(ctx context.Context, client *sshkit.Client, emit func(string)) error
	// UpsertWildcardDNS writes a Cloudflare DNS-only record to the host (deploy module); nil = unavailable.
	UpsertWildcardDNS func(ctx context.Context, h *store.Host, client *sshkit.Client, name, override string, emit func(string)) error
}

// New creates the module. dataDir holds the local frpc binary and config.
func New(st *store.Store, runner cmdkit.Runner, local LocalServices, dataDir string) *Module {
	return &Module{
		st: st, runner: runner, local: local, dataDir: dataDir,
		http: &http.Client{Timeout: 5 * time.Minute, Transport: &http.Transport{Proxy: http.ProxyFromEnvironment}},
		goos: runtime.GOOS, goarch: runtime.GOARCH,
	}
}

// ID implements module.Module.
func (m *Module) ID() string { return "frp" }

// Manifest implements module.Describer: routes only, the UI is part of the 组网 module.
func (m *Module) Manifest() module.Manifest {
	return module.Manifest{ID: m.ID(), Title: "frp 内网穿透", Kind: module.KindSystem, Enabled: true, State: "ok"}
}

// Close implements module.Module.
func (m *Module) Close() error { return nil }

func (m *Module) binPath() string    { return filepath.Join(m.dataDir, "bin", "frpc") }
func (m *Module) configPath() string { return filepath.Join(m.dataDir, "frp", "frpc.toml") }
func (m *Module) logPath() string    { return filepath.Join(m.dataDir, "frp", "frpc.log") }
