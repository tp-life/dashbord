// Package frp manages frp tunnels: frps servers and frpc clients installed by Dashbord (remote ones
// through the deploy module's host actions, the local one here), live status read from their
// loopback admin APIs, and tunnels stored in SQLite and rendered into frpc.toml.
//
// The UI lives inside the 组网 (Network) module; this module has routes and Summary alerts.
package frp

import (
	"context"
	"database/sql"
	"net/http"
	"path/filepath"
	"runtime"
	"sync"
	"time"

	wbevents "github.com/tp-life/workbench/events"
	"github.com/tp-life/workbench/module"
	wbstore "github.com/tp-life/workbench/store"
	wbsyncer "github.com/tp-life/workbench/syncer"

	deploycontract "dashbord/modules/deploy/contract"
	"dashbord/modules/hostkit/cmdkit"
	frpkit "dashbord/modules/hostkit/frp"
	"dashbord/modules/hostkit/hostcaps"
	"dashbord/modules/hostkit/model"
	"dashbord/modules/hostkit/sshkit"
	localcontract "dashbord/modules/localsvc/contract"
)

// TypeFrpChanged is a live-only notice that FRP servers, clients, or tunnels changed.
const TypeFrpChanged = "frp.changed"

// Hosts resolves managed hosts (deploy module) for remote frps / frpc operations.
type Hosts interface {
	GetHost(id string) (*model.Host, error)
}

// LocalServices is the part of 本机服务 used to run the local frpc unit and list it there
// (local.ref_status / control_ref / register / unregister through the broker, see Register).
type LocalServices interface {
	StatusOfRef(ctx context.Context, kind, scope, ref string) localcontract.RefStatus
	ControlRef(ctx context.Context, kind, scope, ref, action string) (localcontract.RefStatus, error)
	// EnsureListed lists the unit in 本机服务 unless the same kind / scope / ref is listed already.
	EnsureListed(ctx context.Context, reg localcontract.Registration) error
	// Unlist removes the unit from 本机服务.
	Unlist(ctx context.Context, ref localcontract.ServiceRef) error
}

type cachedServerLive struct {
	Info      *ServerInfo
	Proxies   []ServerProxy
	Err       string
	UpdatedAt time.Time
}

type cachedClientLive struct {
	State     string
	Proxies   []ClientProxyStatus
	Err       string
	UpdatedAt time.Time
}

// Module is the frp management module.
type Module struct {
	st        *Store
	runner    cmdkit.Runner
	local     LocalServices
	hosts     Hosts
	dataDir   string
	http      *http.Client
	localHTTP *http.Client
	releases  *frpkit.ReleaseFetcher
	goos      string
	goarch    string

	// mu serialises global operations; per-server/per-client operations use lockKey so long
	// SSH/download operations on one node do not block unrelated nodes.
	mu      sync.Mutex
	locksMu sync.Mutex
	locks   map[string]*sync.Mutex

	// Cached live snapshots updated by handleServerLive / handleClientLive for non-blocking
	// workbench summaries and cross-machine port/subdomain collision checking.
	liveCacheMu     sync.RWMutex
	serverLiveCache map[string]cachedServerLive
	clientLiveCache map[string]cachedClientLive

	// Bus publishes live-only frp.changed events when servers, clients, or tunnels change.
	Bus *wbevents.Bus

	// LocalAllowed, when set, must return nil for frpc to run on this machine (host capability
	// frp.local: on a server-profile panel a local frpc would expose the server, not the desktop).
	LocalAllowed func() error

	// EnsureCaddy installs Caddy on a host when missing (deploy module); nil = Caddy must exist.
	EnsureCaddy func(ctx context.Context, client *sshkit.Client, emit func(string)) error
	// UpsertWildcardDNS writes a Cloudflare DNS-only record to the host (deploy module); nil = unavailable.
	UpsertWildcardDNS func(ctx context.Context, h *model.Host, client *sshkit.Client, name, override string, emit func(string)) error
}

// New creates the module over the kernel store. hosts resolves deploy hosts (nil = remote
// operations report the host as missing); dataDir holds the local frpc binary and config.
func New(wb *wbstore.Store, runner cmdkit.Runner, local LocalServices, hosts Hosts, dataDir string) *Module {
	return NewWithStore(NewStore(wb), runner, local, hosts, dataDir)
}

// SyncAdapter returns the "frp" sync adapter (frp servers only; clients/tunnels are excluded).
func (m *Module) SyncAdapter() wbsyncer.Adapter { return NewFrpAdapter(m.st) }

// Store returns the module's record store.
func (m *Module) Store() *Store { return m.st }

// Migrations returns the module's standalone schema.
func (m *Module) Migrations() []module.Migration { return Migrations() }

type noHosts struct{}

func (noHosts) GetHost(string) (*model.Host, error) { return nil, sql.ErrNoRows }

// NewWithStore creates the module over an existing store (the flagship binds it to its database).
func NewWithStore(st *Store, runner cmdkit.Runner, local LocalServices, hosts Hosts, dataDir string) *Module {
	if hosts == nil {
		hosts = noHosts{}
	}
	if local == nil {
		local = noLocal{}
	}
	httpClient := &http.Client{Timeout: 5 * time.Minute, Transport: &http.Transport{Proxy: http.ProxyFromEnvironment}}
	localHTTP := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{Proxy: nil}}
	return &Module{
		st: st, runner: runner, local: local, hosts: hosts, dataDir: dataDir,
		http:            httpClient,
		localHTTP:       localHTTP,
		releases:        &frpkit.ReleaseFetcher{HTTP: httpClient, CacheDir: filepath.Join(dataDir, "cache", "frp")},
		goos:            runtime.GOOS,
		goarch:          runtime.GOARCH,
		locks:           map[string]*sync.Mutex{},
		serverLiveCache: map[string]cachedServerLive{},
		clientLiveCache: map[string]cachedClientLive{},
	}
}

func (m *Module) lockKey(key string) func() {
	m.locksMu.Lock()
	if m.locks == nil {
		m.locks = map[string]*sync.Mutex{}
	}
	lk, ok := m.locks[key]
	if !ok {
		lk = &sync.Mutex{}
		m.locks[key] = lk
	}
	m.locksMu.Unlock()
	lk.Lock()
	return lk.Unlock
}

func (m *Module) emitChanged(summary string) {
	if m.Bus != nil {
		m.Bus.Publish(wbevents.Event{Type: TypeFrpChanged, Source: m.ID(), Summary: summary})
	}
}

func (m *Module) recordServerLive(serverID string, info *ServerInfo, proxies []ServerProxy, err error) {
	m.liveCacheMu.Lock()
	defer m.liveCacheMu.Unlock()
	if m.serverLiveCache == nil {
		m.serverLiveCache = map[string]cachedServerLive{}
	}
	entry := cachedServerLive{Info: info, Proxies: proxies, UpdatedAt: time.Now()}
	if err != nil {
		entry.Err = err.Error()
	}
	m.serverLiveCache[serverID] = entry
}

func (m *Module) recordClientLive(clientID, state string, proxies []ClientProxyStatus, err error) {
	m.liveCacheMu.Lock()
	defer m.liveCacheMu.Unlock()
	if m.clientLiveCache == nil {
		m.clientLiveCache = map[string]cachedClientLive{}
	}
	entry := cachedClientLive{State: state, Proxies: proxies, UpdatedAt: time.Now()}
	if err != nil {
		entry.Err = err.Error()
	}
	m.clientLiveCache[clientID] = entry
}

func (m *Module) cachedServerProxies(serverID string) []ServerProxy {
	m.liveCacheMu.RLock()
	defer m.liveCacheMu.RUnlock()
	c, ok := m.serverLiveCache[serverID]
	if !ok || time.Since(c.UpdatedAt) > 10*time.Minute {
		return nil
	}
	return c.Proxies
}

// ID implements module.Module.
func (m *Module) ID() string { return "frp" }

// Manifest implements module.Describer: routes + summary, UI is part of the 组网 module.
func (m *Module) Manifest() module.Manifest {
	return module.Manifest{ID: m.ID(), Title: "frp 内网穿透", Kind: module.KindSystem, Enabled: true, State: "ok",
		Consumes: []module.ConsumedCapability{
			{ID: hostcaps.EnsureCaddyV1, Optional: true},
			{ID: hostcaps.UpsertWildcardDNSV1, Optional: true},
			{ID: localcontract.RefStatusV1.ID, Optional: true},
			{ID: localcontract.ControlRefV1.ID, Optional: true},
			{ID: localcontract.RegisterV1.ID, Optional: true},
			{ID: localcontract.UnregisterV1.ID, Optional: true},
			{ID: deploycontract.HostLookupV1.ID, Optional: true},
		},
		Subscribes: []string{deploycontract.EventHostDeleted}}
}

// Close implements module.Module.
func (m *Module) Close() error { return nil }

func (m *Module) binPath() string    { return filepath.Join(m.dataDir, "bin", "frpc") }
func (m *Module) configPath() string { return filepath.Join(m.dataDir, "frp", "frpc.toml") }
func (m *Module) logPath() string    { return filepath.Join(m.dataDir, "frp", "frpc.log") }
