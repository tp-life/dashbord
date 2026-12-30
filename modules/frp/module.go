// Package frp 管理隧道配置及其运行状态，远端主机与本机服务由宿主装配的端口解析。
package frp

import (
	"context"
	"net/http"
	"path/filepath"
	"runtime"
	"sync"
	"time"

	"github.com/tp-life/workbench/broker"
	wbevents "github.com/tp-life/workbench/events"
	"github.com/tp-life/workbench/module"
	wbstore "github.com/tp-life/workbench/store"
	wbsyncer "github.com/tp-life/workbench/syncer"

	frpkit "dashbord/modules/frp/kit"
	"dashbord/modules/hostkit/cmdkit"
	"dashbord/modules/hostkit/sshkit"
)

// TypeFrpChanged is a live-only notice that FRP servers, clients, or tunnels changed.
const TypeFrpChanged = "frp.changed"

// LocalServices 以本模块的消息描述本机 frpc 单元，系统服务的实现和数据由提供者独占。
type LocalServices interface {
	// StatusOfRef 按上下文及类型、作用域、名称（string）读取状态，失败返回未知。
	StatusOfRef(ctx context.Context, kind, scope, ref string) UnitStatus
	// ControlRef 按上下文、单元信息和 action（string）启停进程，返回最新状态及操作错误。
	ControlRef(ctx context.Context, kind, scope, ref, action string) (UnitStatus, error)
	// EnsureListed 按上下文及 reg（UnitRegistration）幂等登记，返回登记错误。
	EnsureListed(ctx context.Context, reg UnitRegistration) error
	// Unlist 按上下文及 ref（ServiceRef）撤销登记，返回撤销错误。
	Unlist(ctx context.Context, ref ServiceRef) error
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
	bus       *broker.Broker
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
	UpsertWildcardDNS func(ctx context.Context, client *sshkit.Client, name, override string, emit func(string)) error
}

// New 接收 wb（内核仓储）、runner（命令执行器）、local（可选本机服务）和 dataDir（数据目录）。
// 返回穿透模块，不访问外部模块。主机能力在注册阶段绑定，缺失时只限制远端操作。
func New(wb *wbstore.Store, runner cmdkit.Runner, local LocalServices, dataDir string) *Module {
	return NewWithStore(NewStore(wb), runner, local, dataDir)
}

// SyncAdapter returns the "frp" sync adapter (frp servers only; clients/tunnels are excluded).
func (m *Module) SyncAdapter() wbsyncer.Adapter { return NewFrpAdapter(m.st) }

// Store returns the module's record store.
func (m *Module) Store() *Store { return m.st }

// Migrations returns the module's standalone schema.
func (m *Module) Migrations() []module.Migration { return Migrations() }

// NewWithStore 接收 st（穿透仓储）、runner（本机命令端口）、local（可空服务端口）及 dataDir（目录）。
// 返回独立实例，初始化不打开主机连接，无错误。可再生的软件包缓存不参与同步或备份。
func NewWithStore(st *Store, runner cmdkit.Runner, local LocalServices, dataDir string) *Module {
	if local == nil {
		local = noLocal{}
	}
	httpClient := &http.Client{Timeout: 5 * time.Minute, Transport: &http.Transport{Proxy: http.ProxyFromEnvironment}}
	localHTTP := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{Proxy: nil}}
	return &Module{
		st: st, runner: runner, local: local, dataDir: dataDir,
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

// Close implements module.Module.
func (m *Module) Close() error { return nil }

func (m *Module) binPath() string    { return filepath.Join(m.dataDir, "bin", "frpc") }
func (m *Module) configPath() string { return filepath.Join(m.dataDir, "frp", "frpc.toml") }
func (m *Module) logPath() string    { return filepath.Join(m.dataDir, "frp", "frpc.log") }
