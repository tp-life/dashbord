// Package tailscale manages a Tailscale client through its CLI — the reference "CLI integration":
// no API is required, every action is a fixed argv run by connector.Executor, either on this
// machine or on a managed host over SSH.
//
// Reads never need root. Writes need either the operator preference (set once with sudo, after
// which the dashbord user may change prefs) or sudo on every call, chosen in the settings.
package tailscale

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"os"
	"os/user"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/module"

	"dashbord/internal/connector"
	"dashbord/internal/events"
	"dashbord/internal/store"
	"dashbord/modules/hostkit/cmdkit"
	"dashbord/modules/hostkit/headscale"
)

// ID is the integration identifier and route prefix (/api/x/tailscale).
const ID = "tailscale"

const (
	privOperator = "operator"
	privSudo     = "sudo"
)

// Integration implements connector.Integration.
type Integration struct {
	// 宿主在启动时注入可选能力总线。组网查询不依赖部署模块存在。
	HostBroker *broker.Broker
	commands   connector.CommandPool
	st         *store.Store
	local      cmdkit.Runner
	// GOOS / statFile override OS detection and file probing (tests).
	GOOS     string
	statFile func(string) bool
	euid     func() int
	// InstallScript overrides the Linux install script URL (tests).
	InstallScript string
	// ProxyResolver returns a proxy URL (e.g. from proxyd) for install downloads.
	ProxyResolver func(context.Context) (string, error)
	// Bus publishes live-only tailscale.changed events and persistent tailscale.alert notices.
	Bus *events.Bus
	// LocalAllowed reports whether executing CLI binaries on this host is permitted (false in
	// server mode without DASHBORD_ALLOW_EXEC=1). nil means allowed.
	LocalAllowed func() bool

	mu  sync.RWMutex
	cfg connector.Config

	// Short-TTL SWR status cache & singleflight dedup to avoid CLI/SSH polling storms on Home & Network views.
	cacheMu         sync.Mutex
	cachedSt        *Status
	cachedAt        time.Time
	cachedKey       string
	cacheGen        uint64
	cacheRefreshing bool
	inflightCh      chan struct{}
	inflightSt      *Status
	inflightEr      error

	// Short-TTL SWR cache for CurrentHeadscaleNodes so /api/remote-access/devices does not block on HTTP.
	hsNodesMu         sync.Mutex
	hsNodesKey        string
	hsNodesAt         time.Time
	hsNodesVal        []headscale.Node
	hsNodesGen        uint64
	hsNodesRefreshing bool

	// Stale-while-revalidate cache for home Summary() so /api/workspace/summary does not block on CLI execution.
	sumMu         sync.Mutex
	sumVal        module.Summary
	sumAt         time.Time
	sumKey        string
	sumGen        uint64
	sumRefreshing bool

	// Cached DERP map JSON (refreshed every 10 minutes).
	derpMu     sync.Mutex
	derpMap    map[int]string
	derpMapAt  time.Time
	derpMapKey string

	// OnChange is called when the observed BackendState changes (login, logout, expiry), so the
	// workbench to-dos follow without a page reload. Set before use.
	OnChange  func()
	stateMu   sync.Mutex
	lastState string
}

// observe records the BackendState seen by any status read and reports a change.
func (t *Integration) observe(state string) {
	t.stateMu.Lock()
	prev := t.lastState
	t.lastState = state
	t.stateMu.Unlock()
	if prev != "" && prev != state {
		if t.OnChange != nil {
			t.OnChange()
		}
		if t.Bus != nil && prev == "Running" && (state == "Stopped" || state == "NeedsLogin" || state == "NeedsMachineAuth") {
			t.Bus.Publish(events.Event{
				Type:     events.TypeTailscaleAlert,
				Severity: events.SeverityWarn,
				Source:   ID,
				Summary:  fmt.Sprintf("Tailscale 状态由 Running 变为 %s", state),
				Link:     &events.Link{Module: "network", Tab: "overview"},
			})
		}
	}
}

// ReloadFromStore refreshes the in-memory connector config from SQLite (e.g. after multi-device
// sync merges portable control profiles) without disturbing the running tailscaled daemon.
func (t *Integration) ReloadFromStore() {
	if t.st == nil {
		return
	}
	c, err := t.st.GetConnector(ID)
	if err != nil {
		return
	}
	t.Configure(connector.Config{Settings: c.Settings, Secrets: c.Secrets})
	t.invalidateCache()
}

func (t *Integration) invalidateCache() {
	t.cacheMu.Lock()
	t.cachedSt = nil
	t.cachedAt = time.Time{}
	t.cacheGen++
	t.cacheRefreshing = false
	t.cacheMu.Unlock()

	t.hsNodesMu.Lock()
	t.hsNodesAt = time.Time{}
	t.hsNodesKey = ""
	t.hsNodesVal = nil
	t.hsNodesGen++
	t.hsNodesRefreshing = false
	t.hsNodesMu.Unlock()

	t.sumMu.Lock()
	t.sumAt = time.Time{}
	t.sumKey = ""
	t.sumGen++
	t.sumRefreshing = false
	t.sumMu.Unlock()
}

// New returns the integration; local runs commands on this machine (with the saved sudo password).
func New(st *store.Store, local cmdkit.Runner) *Integration {
	return &Integration{st: st, local: local}
}

func (t *Integration) ID() string { return ID }

func (t *Integration) Spec() connector.Spec {
	return connector.Spec{
		ID:          ID,
		Title:       "Tailscale",
		Description: "通过命令行管理 Tailscale 客户端：节点、出口节点、子网路由与登录",
		Kind:        connector.KindCLI,
		Fields: []connector.Field{
			{Key: "target", Label: "执行位置", Type: connector.FieldTarget, Default: connector.TargetLocal, Help: "本机，或部署模块中的某台机器（经 SSH 执行）"},
			{Key: "binary", Label: "命令路径", Type: connector.FieldText, Default: "tailscale", Placeholder: "tailscale", Help: "本机为 macOS 时会自动查找 Tailscale.app 内置命令与 Homebrew 安装的 tailscale"},
			{Key: "privilege", Label: "写操作权限", Type: connector.FieldSelect, Default: privOperator, Options: []connector.Option{
				{Value: privOperator, Label: "operator（推荐：一次授权，之后免 sudo）"},
				{Value: privSudo, Label: "每次通过 sudo 执行"},
			}},
			{Key: "headscale_host", Label: "Headscale 所在机器", Type: connector.FieldTarget, Help: "用于在登录页一键批准设备（经 SSH 执行 headscale nodes register）；部署模块安装 Headscale 后自动填写"},
			{Key: "headscale_user", Label: "Headscale 用户", Placeholder: "例如 default", Type: connector.FieldText, Help: "登录 Headscale 时用于生成 headscale nodes register 命令"},
			{Key: "login_servers", Label: "常用控制服务器", Type: connector.FieldText, Placeholder: "https://hs.example.com，多个用逗号分隔", Help: "部署模块安装 Headscale 后会自动加入"},
		},
		Services: t.daemonRefs(),
	}
}

func (t *Integration) Configure(cfg connector.Config) {
	t.mu.Lock()
	t.cfg = cfg
	t.mu.Unlock()
	t.invalidateCache()
}

func (t *Integration) config() connector.Config {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.cfg
}

// Close 无参数，回收当前宿主借用的远端连接，返回底层关闭错误。
func (t *Integration) Close() error { return t.commands.Close() }

// cli is one resolved invocation context.
type cli struct {
	exec   connector.Executor
	bin    string
	sudo   bool // writes use sudo
	remote bool
	// observe sees the BackendState of every status read.
	observe func(string)
}

var binRe = regexp.MustCompile(`^[A-Za-z0-9_./-]+$`)

func (t *Integration) cliFor(cfg connector.Config) (*cli, error) {
	spec := t.Spec()
	target := cfg.Get(spec, "target")
	ex, err := t.commands.ResolveExecutor(target, t.HostBroker, t.local)
	if err != nil {
		return nil, err
	}
	bin := cfg.Get(spec, "binary")
	if !binRe.MatchString(bin) || !isAllowedTailscaleBinary(bin) {
		return nil, fmt.Errorf("命令路径不合法: %s", bin)
	}
	_, remote := ex.(connector.SSHExecutor)
	if !remote {
		if t.LocalAllowed != nil && !t.LocalAllowed() {
			return nil, errors.New("当前服务器模式未开启本机执行能力，不允许在本机执行 tailscale 命令（请改为远程 SSH 主机）")
		}
		bin = t.resolveLocalBinary(bin)
	}
	return &cli{exec: ex, bin: bin, sudo: cfg.Get(spec, "privilege") == privSudo, remote: remote, observe: t.observe}, nil
}

func isAllowedTailscaleBinary(bin string) bool {
	base := strings.ToLower(filepath.Base(strings.TrimSpace(bin)))
	return base == "tailscale" || base == "tailscale.exe"
}

func (c *cli) read(ctx context.Context, args ...string) ([]byte, error) {
	return c.exec.Run(ctx, cmdkit.Cmd{Name: c.bin, Args: args})
}

// write runs a preference-changing command and turns "access denied" into an actionable hint.
func (c *cli) write(ctx context.Context, args ...string) ([]byte, error) {
	out, err := c.exec.Run(ctx, cmdkit.Cmd{Name: c.bin, Args: args, Sudo: c.sudo})
	if err != nil && isAccessDenied(err.Error()) {
		if c.remote {
			return out, errors.New("远端 tailscaled 拒绝了该操作：请在远端机器执行 sudo tailscale set --operator=<SSH用户>，或在 Tailscale 设置中改为通过 sudo 执行")
		}
		return out, errors.New("tailscaled 拒绝了该操作：当前用户不是 operator。请在组网 · Tailscale 页面点击「授权当前用户为 operator」，或在设置中改为通过 sudo 执行")
	}
	return out, err
}

func isAccessDenied(s string) bool {
	s = strings.ToLower(s)
	return strings.Contains(s, "access denied") || strings.Contains(s, "use 'sudo tailscale")
}

// Check verifies the binary works and the daemon answers.
func (t *Integration) Check(ctx context.Context, cfg connector.Config) connector.Status {
	c, err := t.cliFor(cfg)
	if err != nil {
		return connector.Status{State: connector.StateError, Message: err.Error()}
	}
	out, err := c.read(ctx, "version")
	if err != nil {
		return connector.Status{State: connector.StateError, Message: "无法执行 tailscale（" + c.exec.Where() + "）：" + err.Error()}
	}
	version := strings.TrimSpace(strings.SplitN(string(out), "\n", 2)[0])
	st, err := c.status(ctx)
	if err != nil {
		return connector.Status{State: connector.StateError, Version: version, Message: "tailscaled 未响应：" + err.Error()}
	}
	msg := c.exec.Where() + " · " + st.BackendState
	return connector.Status{State: connector.StateOK, Version: version, Message: msg}
}

// ---------- status model ----------

// rawStatus is the subset of `tailscale status --json` we use.
type rawStatus struct {
	Version        string
	BackendState   string
	AuthURL        string
	TailscaleIPs   []string
	MagicDNSSuffix string
	Health         []string
	CurrentTailnet *struct {
		Name            string
		MagicDNSSuffix  string
		MagicDNSEnabled bool
	}
	Self *rawPeer
	Peer map[string]*rawPeer
	User map[string]struct {
		LoginName   string
		DisplayName string
	}
}

type rawPeer struct {
	ID             string
	UserID         json.Number
	HostName       string
	DNSName        string
	OS             string
	TailscaleIPs   []string
	AllowedIPs     []string
	PrimaryRoutes  []string
	Tags           []string
	Relay          string
	CurAddr        string
	RxBytes        int64
	TxBytes        int64
	LastSeen       time.Time
	KeyExpiry      *time.Time
	Expired        bool
	Online         bool
	Active         bool
	ExitNode       bool
	ExitNodeOption bool
}

// Peer is a node as shown in the UI.
type Peer struct {
	ID             string     `json:"id"`
	HostName       string     `json:"host_name"`
	DNSName        string     `json:"dns_name"`
	OS             string     `json:"os"`
	IPs            []string   `json:"ips"`
	Routes         []string   `json:"routes"`
	AllowedIPs     []string   `json:"allowed_ips,omitempty"`
	Tags           []string   `json:"tags,omitempty"`
	CurAddr        string     `json:"cur_addr,omitempty"`
	KeyExpiry      *time.Time `json:"key_expiry,omitempty"`
	Expired        bool       `json:"expired,omitempty"`
	Online         bool       `json:"online"`
	Active         bool       `json:"active"`
	Direct         bool       `json:"direct"`
	Relay          string     `json:"relay,omitempty"`
	ExitNode       bool       `json:"exit_node"`
	ExitNodeOption bool       `json:"exit_node_option"`
	RxBytes        int64      `json:"rx_bytes"`
	TxBytes        int64      `json:"tx_bytes"`
	LastSeen       time.Time  `json:"last_seen"`
	// DeployHostID / DeployHostName name the managed host (deploy module) this node is, if any.
	DeployHostID   string `json:"deploy_host_id,omitempty"`
	DeployHostName string `json:"deploy_host_name,omitempty"`
}

// Prefs is the subset of `tailscale debug prefs` shown and edited in the UI.
type Prefs struct {
	ControlURL             string   `json:"control_url"`
	OperatorUser           string   `json:"operator_user"`
	WantRunning            bool     `json:"want_running"`
	RouteAll               bool     `json:"accept_routes"`
	CorpDNS                bool     `json:"accept_dns"`
	ExitNodeID             string   `json:"exit_node_id"`
	ExitNodeIP             string   `json:"exit_node_ip"`
	ExitNodeAllowLANAccess bool     `json:"exit_node_allow_lan_access"`
	AdvertiseRoutes        []string `json:"advertise_routes"`
	AdvertiseExitNode      bool     `json:"advertise_exit_node"`
	ShieldsUp              bool     `json:"shields_up"`
	Hostname               string   `json:"hostname"`
	RunSSH                 bool     `json:"ssh"`
}

// Status is GET /api/x/tailscale/status.
type Status struct {
	Where  string `json:"where"`
	Remote bool   `json:"remote"`
	// TargetHostID is the managed host tailscale runs on when Remote (nodes are reached through it).
	TargetHostID   string   `json:"target_host_id,omitempty"`
	Version        string   `json:"version"`
	BackendState   string   `json:"backend_state"`
	AuthURL        string   `json:"auth_url,omitempty"`
	IPs            []string `json:"ips"`
	Tailnet        string   `json:"tailnet,omitempty"`
	MagicDNSSuffix string   `json:"magic_dns_suffix,omitempty"`
	Health         []string `json:"health,omitempty"`
	Self           *Peer    `json:"self,omitempty"`
	Peers          []Peer   `json:"peers"`
	Prefs          *Prefs   `json:"prefs,omitempty"`
	PrefsError     string   `json:"prefs_error,omitempty"`
	// IsOperator is true when writes work without sudo for the dashbord user (local only).
	IsOperator      bool                            `json:"is_operator"`
	CurrentUser     string                          `json:"current_user,omitempty"`
	LoginServers    []string                        `json:"login_servers"`
	ControlProfiles []store.TailscaleControlProfile `json:"control_profiles,omitempty"`
	// HeadscaleUser is the saved Headscale user for node registration; RegisterCommand is the
	// `headscale nodes register` line for a pending Headscale login (derived from AuthURL).
	// LoginName is the tailnet account this device is logged in as (the Headscale user name there).
	LoginName       string `json:"login_name,omitempty"`
	HeadscaleUser   string `json:"headscale_user,omitempty"`
	HeadscaleHost   string `json:"headscale_host,omitempty"`
	RegisterKey     string `json:"register_key,omitempty"`
	RegisterCommand string `json:"register_command,omitempty"`
}

func (c *cli) status(ctx context.Context) (*rawStatus, error) {
	out, err := c.read(ctx, "status", "--json")
	if err != nil && len(out) == 0 {
		return nil, err
	}
	var st rawStatus
	if jerr := json.Unmarshal(jsonPart(out), &st); jerr != nil {
		if err != nil {
			return nil, err
		}
		return nil, fmt.Errorf("解析 tailscale status 失败: %w", jerr)
	}
	if c.observe != nil {
		c.observe(st.BackendState)
	}
	return &st, nil
}

// jsonPart strips log/warning lines that some subcommands print before the JSON document.
// Unlike naive IndexAny("{["), it skips non-JSON brackets such as "[warn]" in log prefixes.
func jsonPart(b []byte) []byte {
	s := string(b)
	for i := 0; i < len(s); i++ {
		if s[i] != '{' && s[i] != '[' {
			continue
		}
		if s[i] == '[' {
			// A JSON array starts with '[', optional whitespace, then '{', '"', '[', ']', digit, '-', 't', 'f', 'n'.
			rest := strings.TrimSpace(s[i+1:])
			if rest == "" {
				continue
			}
			ch := rest[0]
			if ch != '{' && ch != '"' && ch != '[' && ch != ']' && ch != '-' && ch != 't' && ch != 'f' && ch != 'n' && (ch < '0' || ch > '9') {
				continue
			}
		}
		if json.Valid([]byte(strings.TrimSpace(s[i:]))) {
			return []byte(strings.TrimSpace(s[i:]))
		}
	}
	if i := strings.IndexAny(s, "{["); i > 0 {
		return []byte(s[i:])
	}
	return b
}

func toPeer(p *rawPeer) Peer {
	routes := p.PrimaryRoutes
	if routes == nil {
		routes = []string{}
	}
	ips := p.TailscaleIPs
	if ips == nil {
		ips = []string{}
	}
	var allowed []string
	for _, cidr := range p.AllowedIPs {
		// Exclude host /32 and /128 tailscale IPs from advertised subnet display.
		if !strings.HasSuffix(cidr, "/32") && !strings.HasSuffix(cidr, "/128") {
			allowed = append(allowed, cidr)
		}
	}
	return Peer{
		ID: p.ID, HostName: p.HostName, DNSName: strings.TrimSuffix(p.DNSName, "."), OS: p.OS, IPs: ips,
		Routes: routes, AllowedIPs: allowed, Tags: p.Tags, CurAddr: p.CurAddr, KeyExpiry: p.KeyExpiry, Expired: p.Expired,
		Online: p.Online, Active: p.Active, Direct: p.CurAddr != "", Relay: p.Relay,
		ExitNode: p.ExitNode, ExitNodeOption: p.ExitNodeOption, RxBytes: p.RxBytes, TxBytes: p.TxBytes, LastSeen: p.LastSeen,
	}
}

func (c *cli) prefs(ctx context.Context) (*Prefs, error) {
	out, err := c.read(ctx, "debug", "prefs")
	if err != nil {
		return nil, err
	}
	var p struct {
		ControlURL             string
		OperatorUser           string
		WantRunning            bool
		RouteAll               bool
		CorpDNS                bool
		ExitNodeID             string
		ExitNodeIP             string
		ExitNodeAllowLANAccess bool
		AdvertiseRoutes        []string
		ShieldsUp              bool
		Hostname               string
		RunSSH                 bool
	}
	if err := json.Unmarshal(jsonPart(out), &p); err != nil {
		return nil, fmt.Errorf("解析 tailscale prefs 失败: %w", err)
	}
	pr := &Prefs{
		ControlURL: p.ControlURL, OperatorUser: p.OperatorUser, WantRunning: p.WantRunning, RouteAll: p.RouteAll,
		CorpDNS: p.CorpDNS, ExitNodeID: p.ExitNodeID, ExitNodeIP: p.ExitNodeIP, ExitNodeAllowLANAccess: p.ExitNodeAllowLANAccess,
		ShieldsUp: p.ShieldsUp, Hostname: p.Hostname, RunSSH: p.RunSSH, AdvertiseRoutes: []string{},
	}
	// Exit-node advertisement is expressed as the default routes inside AdvertiseRoutes.
	for _, r := range p.AdvertiseRoutes {
		if r == "0.0.0.0/0" || r == "::/0" {
			pr.AdvertiseExitNode = true
			continue
		}
		pr.AdvertiseRoutes = append(pr.AdvertiseRoutes, r)
	}
	return pr, nil
}

// sortPeers orders online peers first, then by host name.
func sortPeers(ps []Peer) {
	sort.Slice(ps, func(i, j int) bool {
		if ps[i].Online != ps[j].Online {
			return ps[i].Online
		}
		return strings.ToLower(ps[i].HostName) < strings.ToLower(ps[j].HostName)
	})
}

func currentUser() string {
	if u, err := user.Current(); err == nil {
		return u.Username
	}
	return os.Getenv("USER")
}

func splitList(s string) []string {
	var out []string
	for _, f := range strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == '，' || r == '\n' || r == ' ' }) {
		if f = strings.TrimSpace(f); f != "" {
			out = append(out, f)
		}
	}
	return out
}

// Enabled 报告当前 Tailscale 连接器是否已启用。
func (t *Integration) Enabled() bool {
	return t.config().Enabled
}

// CurrentStatus 返回带 2.5s 单飞缓存的 Tailscale 当前节点状态视图，供宿主装配远程访问与全局搜索使用。
func (t *Integration) CurrentStatus(ctx context.Context) (*Status, error) {
	if !t.Enabled() {
		return nil, nil
	}
	return t.collect(ctx)
}

const (
	statusFreshTTL = 8 * time.Second
	statusStaleTTL = 60 * time.Second
)

// collect builds the full UI status with a stale-while-revalidate + singleflight cache so Home
// and Remote Access loads do not repeatedly block on CLI/SSH calls.
func (t *Integration) collect(ctx context.Context) (*Status, error) {
	cfg := t.config()
	cacheKey := cfg.Settings["target"] + "|" + cfg.Settings["binary"] + "|" + cfg.Settings["privilege"] + "|" + cfg.Settings["control_profiles"] + "|" + cfg.Settings["login_servers"] + "|" + cfg.Settings["headscale_host"] + "|" + cfg.Settings["headscale_user"]

	t.cacheMu.Lock()
	gen := t.cacheGen
	if t.cachedSt != nil && t.cachedKey == cacheKey {
		age := time.Since(t.cachedAt)
		if age < statusFreshTTL {
			cp := *t.cachedSt
			t.cacheMu.Unlock()
			return &cp, nil
		}
		if age < statusStaleTTL {
			cp := *t.cachedSt
			shouldRefresh := !t.cacheRefreshing && t.inflightCh == nil
			if shouldRefresh {
				t.cacheRefreshing = true
			}
			t.cacheMu.Unlock()
			if shouldRefresh {
				go func() {
					bgCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
					defer cancel()
					st, err := t.collectUncached(bgCtx, cfg)
					t.cacheMu.Lock()
					if t.cacheGen == gen && t.cachedKey == cacheKey {
						if err == nil && st != nil {
							t.cachedSt = st
							t.cachedAt = time.Now()
						}
						t.cacheRefreshing = false
					}
					t.cacheMu.Unlock()
				}()
			}
			return &cp, nil
		}
	}
	if ch := t.inflightCh; ch != nil && t.cachedKey == cacheKey {
		t.cacheMu.Unlock()
		select {
		case <-ch:
			t.cacheMu.Lock()
			st, err := t.inflightSt, t.inflightEr
			t.cacheMu.Unlock()
			if st != nil {
				cp := *st
				return &cp, err
			}
			return nil, err
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	ch := make(chan struct{})
	t.inflightCh = ch
	t.cachedKey = cacheKey
	t.cacheMu.Unlock()

	go func() {
		bgCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		st, err := t.collectUncached(bgCtx, cfg)
		t.cacheMu.Lock()
		t.inflightSt = st
		t.inflightEr = err
		if err == nil && st != nil && t.cacheGen == gen {
			t.cachedSt = st
			t.cachedAt = time.Now()
			t.cacheRefreshing = false
		}
		t.inflightCh = nil
		close(ch)
		t.cacheMu.Unlock()
	}()

	select {
	case <-ch:
		t.cacheMu.Lock()
		st, err := t.inflightSt, t.inflightEr
		t.cacheMu.Unlock()
		if st != nil {
			cp := *st
			return &cp, err
		}
		return nil, err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (t *Integration) collectUncached(ctx context.Context, cfg connector.Config) (*Status, error) {
	c, err := t.cliFor(cfg)
	if err != nil {
		return nil, err
	}
	raw, err := c.status(ctx)
	if err != nil {
		return nil, err
	}
	out := &Status{
		Where: c.exec.Where(), Remote: c.remote, Version: raw.Version, BackendState: raw.BackendState,
		AuthURL: raw.AuthURL, IPs: raw.TailscaleIPs, MagicDNSSuffix: raw.MagicDNSSuffix, Health: raw.Health,
		Peers: []Peer{}, LoginServers: splitList(cfg.Get(t.Spec(), "login_servers")),
	}
	if t.st != nil {
		if profs, perr := t.st.ListTailscaleControlProfiles(); perr == nil && len(profs) > 0 {
			out.ControlProfiles = profs
			seen := map[string]bool{}
			mergedURLs := make([]string, 0, len(profs)+len(out.LoginServers))
			for _, p := range profs {
				if p.ServerURL != "" && !seen[p.ServerURL] {
					seen[p.ServerURL] = true
					mergedURLs = append(mergedURLs, p.ServerURL)
				}
			}
			for _, u := range out.LoginServers {
				nu := store.NormalizeTailscaleControlURL(u)
				if nu != "" && !seen[nu] {
					seen[nu] = true
					mergedURLs = append(mergedURLs, nu)
				}
			}
			out.LoginServers = mergedURLs
		}
	}
	if out.IPs == nil {
		out.IPs = []string{}
	}
	if out.LoginServers == nil {
		out.LoginServers = []string{}
	}
	if raw.Self != nil && raw.Self.UserID != "" {
		if u, ok := raw.User[raw.Self.UserID.String()]; ok {
			out.LoginName = u.LoginName
		}
	}
	out.HeadscaleUser = strings.TrimSpace(cfg.Get(t.Spec(), "headscale_user"))
	out.HeadscaleHost = strings.TrimSpace(cfg.Settings["headscale_host"])
	if key := headscaleRegisterKey(raw.AuthURL); key != "" {
		user := out.HeadscaleUser
		if user == "" {
			user = out.LoginName
		}
		out.RegisterKey = key
		out.RegisterCommand = registerCommand(key, user)
	}
	if raw.CurrentTailnet != nil {
		out.Tailnet = raw.CurrentTailnet.Name
	}
	if raw.Self != nil {
		p := toPeer(raw.Self)
		out.Self = &p
	}
	for _, p := range raw.Peer {
		out.Peers = append(out.Peers, toPeer(p))
	}
	sortPeers(out.Peers)
	linkHosts(t.linkedHosts(ctx), out.Self, out.Peers)
	if id, ok := strings.CutPrefix(cfg.Get(t.Spec(), "target"), "host:"); ok && c.remote {
		out.TargetHostID = id
	}
	if pr, err := c.prefs(ctx); err == nil {
		out.Prefs = pr
		if !c.remote {
			out.CurrentUser = currentUser()
			out.IsOperator = pr.OperatorUser != "" && pr.OperatorUser == out.CurrentUser
		}
	} else {
		out.PrefsError = err.Error()
	}
	if t.geteuid() == 0 && !c.remote {
		out.IsOperator = true
	}
	// The macOS app (App Store / standalone) authorises the logged-in user itself; operator is a
	// tailscaled (open-source daemon) concept and does not apply there.
	if !c.remote && isMacAppCLI(c.bin) {
		out.IsOperator = true
	}
	return out, nil
}

// ---------- Headscale registration ----------

var registerKeyRe = regexp.MustCompile(`^[A-Za-z0-9:_-]{6,200}$`)

// headscaleRegisterKey extracts the node key from a Headscale interactive-login URL
// (https://hs.example.com/register/<key>). Tailscale's own login URLs return "".
func headscaleRegisterKey(authURL string) string {
	u, err := url.Parse(strings.TrimSpace(authURL))
	if err != nil || u.Host == "" || strings.HasSuffix(strings.ToLower(u.Hostname()), "tailscale.com") {
		return ""
	}
	key, ok := strings.CutPrefix(strings.TrimRight(u.Path, "/"), "/register/")
	if !ok || !registerKeyRe.MatchString(key) {
		return ""
	}
	return key
}

// registerCommand is what an admin runs on the Headscale server to approve the pending login.
func registerCommand(key, user string) string {
	if user == "" || !headscaleUserRe.MatchString(user) {
		user = "<用户名>"
	}
	return "headscale nodes register --key " + key + " --user " + user
}

// ---------- argument validation ----------

var (
	hostnameRe = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?$`)
	peerRe     = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,252}$`)
	authKeyRe  = regexp.MustCompile(`^[A-Za-z0-9_:-]{8,256}$`)
	userRe     = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.-]{0,31}$`)
	// headscaleUserRe accepts Headscale user names (and e-mail style names from OIDC).
	headscaleUserRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._@+-]{0,62}$`)
)

func validLoginServer(s string) (string, error) {
	if s == "" {
		return "", nil
	}
	n, err := connector.NormalizeBaseURL(s)
	if err != nil {
		return "", errors.New("控制服务器地址不正确")
	}
	if !strings.HasPrefix(n, "https://") && !strings.HasPrefix(n, "http://") {
		return "", errors.New("控制服务器地址必须是 http(s)")
	}
	return n, nil
}

func validRoutes(in []string) ([]string, error) {
	out := make([]string, 0, len(in))
	for _, r := range in {
		r = strings.TrimSpace(r)
		if r == "" {
			continue
		}
		p, err := netip.ParsePrefix(r)
		if err != nil {
			return nil, fmt.Errorf("子网格式不正确: %s", r)
		}
		if p.Bits() == 0 {
			return nil, errors.New("宣告默认路由请使用「作为出口节点」选项")
		}
		out = append(out, p.Masked().String())
	}
	return out, nil
}

func validPeer(s string) error {
	if s == "" {
		return nil
	}
	if _, err := netip.ParseAddr(s); err == nil {
		return nil
	}
	if !peerRe.MatchString(s) {
		return fmt.Errorf("节点名不合法: %s", s)
	}
	return nil
}
