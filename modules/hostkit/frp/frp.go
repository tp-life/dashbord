// Package frp renders frps / frpc TOML configuration and the one-shot install scripts used to
// set them up on managed Linux (systemd) hosts. Everything that reaches a rendered file or shell
// script is validated against strict patterns first.
package frp

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

// FallbackVersion is installed when "latest" cannot be resolved. TOML configs need frp >= 0.52.
const (
	FallbackVersion = "0.61.1"
	minMinor        = 52
)

// Proxy types. stcp/xtcp (visitor side needs frpc too) are deliberately not offered: they
// overlap with Tailscale. HTTPS is served by Caddy in front of the frps vhost HTTP port.
const (
	TypeTCP    = "tcp"
	TypeUDP    = "udp"
	TypeHTTP   = "http"
	TypeHTTPS  = "https"  // SNI pass-through (customDomains / subdomain)
	TypeTCPMux = "tcpmux" // HTTP CONNECT multiplexing (customDomains / subdomain)
	// P2P: the provider exposes nothing publicly; visitors (another frpc) open it with SecretKey.
	TypeSTCP = "stcp" // relayed through frps
	TypeXTCP = "xtcp" // direct (NAT hole punching), may fail behind strict NATs
	TypeSUDP = "sudp" // P2P secure UDP
	// TypeVisitor is the accessing side of an stcp / xtcp / sudp tunnel (rendered as [[visitors]]).
	TypeVisitor = "visitor"
)

var (
	hostnameRe = regexp.MustCompile(`^(?i)[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?(\.[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)+$`)
	labelRe    = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
	nameRe     = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,62}$`)
	versionRe  = regexp.MustCompile(`^v?\d+\.\d+\.\d+$`)
	tokenRe    = regexp.MustCompile(`^[A-Za-z0-9._~+/=-]{8,128}$`)
)

// checkToken accepts any token frp itself accepts (existing servers may use anything): it only
// has to be valid UTF-8 without control characters. Tokens are only ever written TOML-quoted
// into config files (shipped base64 encoded), never into a shell command.
func checkToken(t string) error {
	if len(t) > 256 || !utf8.ValidString(t) {
		return errors.New("Token 过长（最多 256 个字符）或包含无效字符")
	}
	for _, r := range t {
		if r < 0x20 || r == 0x7f {
			return errors.New("Token 不能包含换行、制表符等控制字符")
		}
	}
	return nil
}

// RandomSecret returns a hex secret of n random bytes.
func RandomSecret(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func q(s string) string { return strconv.Quote(s) }

func b64(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }

func validPort(p int, what string) error {
	if p < 1 || p > 65535 {
		return fmt.Errorf("%s需在 1-65535 之间", what)
	}
	return nil
}

// NormalizeVersion accepts "", "latest" or x.y.z (>= 0.52.0).
func NormalizeVersion(v string) (string, error) {
	v = strings.TrimSpace(v)
	if v == "" || strings.EqualFold(v, "latest") {
		return "latest", nil
	}
	if !versionRe.MatchString(v) {
		return "", fmt.Errorf("版本号格式不正确: %s（例如 %s 或 latest）", v, FallbackVersion)
	}
	v = strings.TrimPrefix(v, "v")
	parts := strings.SplitN(v, ".", 3)
	major, _ := strconv.Atoi(parts[0])
	minor, _ := strconv.Atoi(parts[1])
	if major == 0 && minor < minMinor {
		return "", fmt.Errorf("需要 frp 0.%d.0 及以上版本（TOML 配置格式），当前: %s", minMinor, v)
	}
	return v, nil
}

// NormalizeHost validates a domain name or IP address.
func NormalizeHost(h string) (string, error) {
	h = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(h), "."))
	if h == "" {
		return "", errors.New("地址不能为空")
	}
	if net.ParseIP(h) != nil {
		return h, nil
	}
	if !hostnameRe.MatchString(h) || len(h) > 253 {
		return "", fmt.Errorf("地址需为 IP 或域名: %s", h)
	}
	return h, nil
}

// ---------- frps ----------

// ServerOptions are the frps install parameters.
type ServerOptions struct {
	BindPort int    `json:"bind_port"` // frpc connects here, default 7000
	Token    string `json:"token"`     // generated when empty
	// SubdomainHost enables HTTP tunnels as <sub>.<SubdomainHost>, served over HTTPS by Caddy.
	SubdomainHost string `json:"subdomain_host"`
	VhostHTTPPort int    `json:"vhost_http_port"` // frps vhost HTTP port behind Caddy, default 8080
	AllowPorts    string `json:"allow_ports"`     // remote ports for tcp/udp, e.g. "6000-7000,8000"
	DashboardPort int    `json:"dashboard_port"`  // frps web API, bound to 127.0.0.1, default 7500
	DashboardUser string `json:"dashboard_user"`
	DashboardPass string `json:"dashboard_pass"`
	Version       string `json:"version"`
	OpenFirewall  bool   `json:"open_firewall"`
	Overwrite     bool   `json:"overwrite"`

	// Advanced settings (the settings form).
	MaxPortsPerClient int    `json:"max_ports_per_client"` // 0 = unlimited
	TLSForce          bool   `json:"tls_force"`            // only accept TLS connections from frpc
	TCPMux            *bool  `json:"tcp_mux"`              // nil = frp default (true)
	KCPBindPort       int    `json:"kcp_bind_port"`        // UDP port for kcp transport, 0 = off
	QUICBindPort      int    `json:"quic_bind_port"`       // UDP port for quic transport, 0 = off
	LogLevel          string `json:"log_level"`            // trace | debug | info | warn | error
	LogMaxDays        int    `json:"log_max_days"`
	// Custom is extra TOML appended to the generated config (validated by `frps verify`).
	Custom string `json:"custom"`
	// Inherited is the rest of a replaced frps's config (see CarryOverServerConfig), merged under
	// the generated config. Set and stored by the server; request values are ignored.
	Inherited string `json:"inherited,omitempty"`
}

var logLevels = map[string]bool{"trace": true, "debug": true, "info": true, "warn": true, "error": true}

// reservedCustomKeys must be edited through the form so Dashbord keeps working.
var reservedCustomKeys = regexp.MustCompile(`(?m)^\s*(bindPort|auth\.|webServer\.|vhostHTTPPort|subDomainHost|allowPorts|\[\s*(auth|webServer)\s*\])`)

// PortRange is an inclusive remote port range.
type PortRange struct{ Start, End int }

// PortRanges is a list of allowed remote ports; empty means unrestricted.
type PortRanges []PortRange

// ParsePortRange parses "6000-7000" or "6000"; "" means unrestricted.
func ParsePortRange(s string) (*PortRange, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil, nil
	}
	a, b, found := strings.Cut(s, "-")
	start, err1 := strconv.Atoi(strings.TrimSpace(a))
	end := start
	var err2 error
	if found {
		end, err2 = strconv.Atoi(strings.TrimSpace(b))
	}
	if err1 != nil || err2 != nil || start < 1 || end > 65535 || start > end {
		return nil, fmt.Errorf("端口范围格式不正确: %s（例如 6000-7000）", s)
	}
	return &PortRange{start, end}, nil
}

// ParsePortRanges parses a comma separated list such as "6000-7000,8000,9000-9100".
func ParsePortRanges(s string) (PortRanges, error) {
	var out PortRanges
	for _, part := range strings.Split(s, ",") {
		r, err := ParsePortRange(part)
		if err != nil {
			return nil, err
		}
		if r != nil {
			out = append(out, *r)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Start < out[j].Start })
	return out, nil
}

// String formats the ranges the way ParsePortRanges reads them.
func (rs PortRanges) String() string {
	parts := make([]string, 0, len(rs))
	for _, r := range rs {
		if r.Start == r.End {
			parts = append(parts, strconv.Itoa(r.Start))
		} else {
			parts = append(parts, fmt.Sprintf("%d-%d", r.Start, r.End))
		}
	}
	return strings.Join(parts, ",")
}

// Allows reports whether port is allowed (always true when unrestricted).
func (rs PortRanges) Allows(port int) bool {
	if len(rs) == 0 {
		return true
	}
	for _, r := range rs {
		if port >= r.Start && port <= r.End {
			return true
		}
	}
	return false
}

// toml renders the ranges as frp's allowPorts value.
func (rs PortRanges) toml() string {
	parts := make([]string, 0, len(rs))
	for _, r := range rs {
		if r.Start == r.End {
			parts = append(parts, fmt.Sprintf("{ single = %d }", r.Start))
		} else {
			parts = append(parts, fmt.Sprintf("{ start = %d, end = %d }", r.Start, r.End))
		}
	}
	return "[" + strings.Join(parts, ", ") + "]"
}

// Normalize fills defaults and validates.
func (o *ServerOptions) Normalize() error {
	if o.BindPort == 0 {
		o.BindPort = 7000
	}
	// The vhost port is only opened for HTTP subdomains (Caddy proxies to it).
	if o.VhostHTTPPort == 0 && strings.TrimSpace(o.SubdomainHost) != "" {
		o.VhostHTTPPort = 8080
	}
	if o.DashboardPort == 0 {
		o.DashboardPort = 7500
	}
	for _, c := range []struct {
		p    int
		what string
	}{{o.BindPort, "监听端口"}, {o.DashboardPort, "管理 API 端口"}} {
		if err := validPort(c.p, c.what); err != nil {
			return err
		}
	}
	if o.VhostHTTPPort != 0 {
		if err := validPort(o.VhostHTTPPort, "HTTP 虚拟主机端口"); err != nil {
			return err
		}
	}
	if o.BindPort == o.VhostHTTPPort || o.BindPort == o.DashboardPort || (o.VhostHTTPPort != 0 && o.VhostHTTPPort == o.DashboardPort) {
		return errors.New("监听端口、HTTP 虚拟主机端口、管理 API 端口不能相同")
	}
	o.Token = strings.TrimSpace(o.Token)
	if o.Token == "" {
		o.Token = RandomSecret(16)
	}
	if err := checkToken(o.Token); err != nil {
		return err
	}
	o.SubdomainHost = strings.ToLower(strings.Trim(strings.TrimSpace(o.SubdomainHost), "."))
	o.SubdomainHost = strings.TrimPrefix(o.SubdomainHost, "*.")
	if o.SubdomainHost != "" && !hostnameRe.MatchString(o.SubdomainHost) {
		return fmt.Errorf("子域名根域格式不正确: %s", o.SubdomainHost)
	}
	ranges, err := ParsePortRanges(o.AllowPorts)
	if err != nil {
		return err
	}
	o.AllowPorts = ranges.String()
	if o.DashboardUser = strings.TrimSpace(o.DashboardUser); o.DashboardUser == "" {
		o.DashboardUser = "admin"
	}
	if !nameRe.MatchString(o.DashboardUser) {
		return errors.New("管理 API 用户名只能包含字母数字、_-")
	}
	if o.DashboardPass = strings.TrimSpace(o.DashboardPass); o.DashboardPass == "" {
		o.DashboardPass = RandomSecret(12)
	}
	if !tokenRe.MatchString(o.DashboardPass) {
		return errors.New("管理 API 密码需为 8-128 位字母数字或 ._~+/=-")
	}
	if o.MaxPortsPerClient < 0 {
		return errors.New("每个客户端最大端口数不能为负数")
	}
	for _, c := range []struct {
		p    int
		what string
	}{{o.KCPBindPort, "KCP 端口"}, {o.QUICBindPort, "QUIC 端口"}} {
		if c.p != 0 {
			if err := validPort(c.p, c.what); err != nil {
				return err
			}
		}
	}
	if o.LogLevel = strings.ToLower(strings.TrimSpace(o.LogLevel)); o.LogLevel == "" {
		o.LogLevel = "info"
	}
	if !logLevels[o.LogLevel] {
		return fmt.Errorf("日志级别只能是 trace / debug / info / warn / error")
	}
	if o.LogMaxDays < 0 || o.LogMaxDays > 365 {
		return errors.New("日志保留天数需在 0-365 之间")
	}
	o.Custom = strings.TrimSpace(strings.ReplaceAll(o.Custom, "\r\n", "\n"))
	if len(o.Custom) > 8000 {
		return errors.New("自定义配置过长（最多 8000 字符）")
	}
	if m := reservedCustomKeys.FindString(o.Custom); m != "" {
		return fmt.Errorf("自定义配置中不能设置 %s，请使用上方表单（Dashbord 需要这些值与配置保持一致）", strings.TrimSpace(m))
	}
	if strings.Contains(o.Custom, managedMarker) {
		return errors.New("自定义配置中不能包含 Dashbord 标记行")
	}
	if o.Inherited != "" {
		if _, err := decodeTree("toml", o.Inherited); err != nil {
			return fmt.Errorf("沿用的原配置无效: %w", err)
		}
	}
	o.Version, err = NormalizeVersion(o.Version)
	return err
}

// RenderConfig renders /etc/frp/frps.toml.
func (o *ServerOptions) RenderConfig() string {
	var b strings.Builder
	w := func(format string, args ...any) { fmt.Fprintf(&b, format+"\n", args...) }
	w("# Managed by Dashbord - generated frps configuration")
	w("bindPort = %d", o.BindPort)
	w("auth.method = %s", q("token"))
	w("auth.token = %s", q(o.Token))
	if o.VhostHTTPPort > 0 {
		w("vhostHTTPPort = %d", o.VhostHTTPPort)
	}
	if o.SubdomainHost != "" {
		w("subDomainHost = %s", q(o.SubdomainHost))
	}
	if rs, _ := ParsePortRanges(o.AllowPorts); len(rs) > 0 {
		w("allowPorts = %s", rs.toml())
	}
	w("")
	w("webServer.addr = %s", q("127.0.0.1"))
	w("webServer.port = %d", o.DashboardPort)
	w("webServer.user = %s", q(o.DashboardUser))
	w("webServer.password = %s", q(o.DashboardPass))
	w("")
	w("log.to = %s", q("console"))
	level := o.LogLevel
	if level == "" {
		level = "info"
	}
	w("log.level = %s", q(level))
	if o.LogMaxDays > 0 {
		w("log.maxDays = %d", o.LogMaxDays)
	}
	if o.MaxPortsPerClient > 0 {
		w("maxPortsPerClient = %d", o.MaxPortsPerClient)
	}
	if o.TLSForce {
		w("transport.tls.force = true")
	}
	if o.TCPMux != nil {
		w("transport.tcpMux = %t", *o.TCPMux)
	}
	if o.KCPBindPort > 0 {
		w("kcpBindPort = %d", o.KCPBindPort)
	}
	if o.QUICBindPort > 0 {
		w("quicBindPort = %d", o.QUICBindPort)
	}
	if o.Inherited != "" {
		merged, err := mergeInherited(b.String(), o.Inherited, o.SubdomainHost != "")
		if err == nil {
			b.Reset()
			b.WriteString(merged)
		}
	}
	if o.Custom != "" {
		w("")
		w("# ---- 自定义配置 ----")
		w("%s", o.Custom)
	}
	return b.String()
}

// ---------- frpc ----------

// Proxy is one tunnel rendered into frpc.toml.
type Proxy struct {
	Name       string `json:"name"`
	Type       string `json:"type"`
	LocalIP    string `json:"local_ip"`
	LocalPort  int    `json:"local_port"`
	RemotePort int    `json:"remote_port,omitempty"` // tcp / udp
	Subdomain  string `json:"subdomain,omitempty"`   // http / https / tcpmux
	SecretKey  string `json:"secret_key,omitempty"`  // stcp / xtcp / sudp

	// Advanced HTTP / HTTPS / TCPMux options
	CustomDomains     []string `json:"custom_domains,omitempty"`
	Locations         []string `json:"locations,omitempty"`
	HTTPUser          string   `json:"http_user,omitempty"`
	HTTPPass          string   `json:"-"` // never sent to the browser
	HostHeaderRewrite string   `json:"host_header_rewrite,omitempty"`
	// RequestHeaders are set on every request before it reaches the local service (http only).
	RequestHeaders map[string]string `json:"request_headers,omitempty"`

	// Plugin makes frpc itself serve the tunnel (see plugin.go); HTTPUser / HTTPPass are its login.
	Plugin            string `json:"plugin,omitempty"`
	PluginPath        string `json:"plugin_path,omitempty"`         // static_file: the shared folder
	PluginStripPrefix string `json:"plugin_strip_prefix,omitempty"` // static_file: URL prefix to drop

	// Per-tunnel transport & health check options
	UseEncryption        bool   `json:"use_encryption,omitempty"`
	UseCompression       bool   `json:"use_compression,omitempty"`
	BandwidthLimit       string `json:"bandwidth_limit,omitempty"`        // e.g. "1MB", "500KB"
	ProxyProtocolVersion string `json:"proxy_protocol_version,omitempty"` // "" | "v1" | "v2"
	HealthCheckType      string `json:"health_check_type,omitempty"`      // "" | "tcp" | "http"
	HealthCheckURL       string `json:"health_check_url,omitempty"`
	HealthCheckTimeout   int    `json:"health_check_timeout,omitempty"`
	HealthCheckInterval  int    `json:"health_check_interval,omitempty"`
	HealthCheckMaxFailed int    `json:"health_check_max_failed,omitempty"`
}

// ProxyExtraOptions is stored as JSON in model.FrpProxy.Options.
type ProxyExtraOptions struct {
	CustomDomains        []string          `json:"custom_domains,omitempty"`
	Locations            []string          `json:"locations,omitempty"`
	HTTPUser             string            `json:"http_user,omitempty"`
	HostHeaderRewrite    string            `json:"host_header_rewrite,omitempty"`
	RequestHeaders       map[string]string `json:"request_headers,omitempty"`
	Plugin               string            `json:"plugin,omitempty"`
	PluginPath           string            `json:"plugin_path,omitempty"`
	PluginStripPrefix    string            `json:"plugin_strip_prefix,omitempty"`
	UseEncryption        bool              `json:"use_encryption,omitempty"`
	UseCompression       bool              `json:"use_compression,omitempty"`
	BandwidthLimit       string            `json:"bandwidth_limit,omitempty"`
	ProxyProtocolVersion string            `json:"proxy_protocol_version,omitempty"`
	HealthCheckType      string            `json:"health_check_type,omitempty"`
	HealthCheckURL       string            `json:"health_check_url,omitempty"`
	HealthCheckTimeout   int               `json:"health_check_timeout,omitempty"`
	HealthCheckInterval  int               `json:"health_check_interval,omitempty"`
	HealthCheckMaxFailed int               `json:"health_check_max_failed,omitempty"`
}

var bandwidthRe = regexp.MustCompile(`(?i)^\d+(KB|MB)$`)

// Visitor opens another client's stcp / xtcp tunnel on a local port.
type Visitor struct {
	Name       string `json:"name"`
	Type       string `json:"type"` // stcp | xtcp (the target's type)
	ServerUser string `json:"server_user"`
	ServerName string `json:"server_name"`
	SecretKey  string `json:"secret_key"`
	BindAddr   string `json:"bind_addr"`
	BindPort   int    `json:"bind_port"`
	// FallbackTo names an stcp visitor used when an xtcp connection cannot be made.
	FallbackTo string `json:"fallback_to,omitempty"`
}

var secretKeyRe = regexp.MustCompile(`^[A-Za-z0-9._~+/=-]{8,128}$`)

// NormalizeSecretKey validates a P2P secret key.
func NormalizeSecretKey(k string) (string, error) {
	k = strings.TrimSpace(k)
	if !secretKeyRe.MatchString(k) {
		return "", errors.New("访问密钥需为 8-128 位字母数字或 ._~+/=-")
	}
	return k, nil
}

// ValidName reports whether s is a valid tunnel / client name.
func ValidName(s string) bool { return nameRe.MatchString(s) }

// CheckName explains why a tunnel name is rejected (nil = valid).
func CheckName(s string) error {
	switch {
	case s == "":
		return errors.New("请填写隧道名称（如 ssh、web）")
	case len(s) > 63:
		return errors.New("隧道名称不能超过 63 个字符")
	case !nameRe.MatchString(s):
		return fmt.Errorf("隧道名称「%s」只能用英文字母、数字、_ 和 -，且以字母或数字开头（不能有中文、空格或点）", s)
	}
	return nil
}

// NormalizeVisitorBind validates the local listen address of a visitor.
func NormalizeVisitorBind(addr string, port int) (string, error) {
	addr = strings.TrimSpace(addr)
	if addr == "" {
		addr = "127.0.0.1"
	}
	if net.ParseIP(addr) == nil {
		return "", fmt.Errorf("监听地址需为 IP，例如 127.0.0.1: %s", addr)
	}
	return addr, validPort(port, "本地监听端口")
}

// Normalize validates a proxy. subdomainHost is the server's subdomain root ("" = http unsupported);
// allow is the server's remote port ranges (empty = unrestricted).
func (p *Proxy) Normalize(subdomainHost string, allow PortRanges) error {
	p.Name = strings.TrimSpace(p.Name)
	if err := CheckName(p.Name); err != nil {
		return err
	}
	p.Type = strings.ToLower(strings.TrimSpace(p.Type))
	p.LocalIP = strings.TrimSpace(p.LocalIP)
	if p.LocalIP == "" {
		p.LocalIP = "127.0.0.1"
	}
	if _, err := NormalizeHost(p.LocalIP); err != nil {
		return fmt.Errorf("本地地址需为 IP 或域名: %s", p.LocalIP)
	}
	if p.ServesItself() {
		p.LocalPort = 0
	} else if err := validPort(p.LocalPort, "本地端口"); err != nil {
		return err
	}
	if err := p.normalizePlugin(); err != nil {
		return err
	}
	if err := p.normalizeHeaders(); err != nil {
		return err
	}
	switch p.Type {
	case TypeTCP, TypeUDP:
		p.Subdomain = ""
		if err := validPort(p.RemotePort, "远程端口"); err != nil {
			return err
		}
		if !allow.Allows(p.RemotePort) {
			return fmt.Errorf("远程端口 %d 不在服务端允许的范围 %s 内", p.RemotePort, allow)
		}
	case TypeSTCP, TypeXTCP, TypeSUDP:
		p.RemotePort, p.Subdomain = 0, ""
		k, err := NormalizeSecretKey(p.SecretKey)
		if err != nil {
			return err
		}
		p.SecretKey = k
	case TypeHTTP, TypeHTTPS, TypeTCPMux:
		p.RemotePort = 0
		p.Subdomain = strings.ToLower(strings.TrimSpace(p.Subdomain))
		cleanDomains := make([]string, 0, len(p.CustomDomains))
		for _, d := range p.CustomDomains {
			d = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(d), "."))
			if d == "" {
				continue
			}
			if !hostnameRe.MatchString(d) {
				return fmt.Errorf("自定义域名格式不正确: %s", d)
			}
			cleanDomains = append(cleanDomains, d)
		}
		p.CustomDomains = cleanDomains
		if p.Subdomain == "" && len(p.CustomDomains) == 0 {
			if subdomainHost == "" {
				return errors.New("该服务端未配置子域名根域，请填写自定义域名（customDomains）")
			}
			return errors.New("请填写子域名或自定义域名")
		}
		if p.Subdomain != "" {
			if subdomainHost == "" {
				return errors.New("该服务端未配置子域名根域，不能使用子域名；请改填自定义域名或为 frps 配置子域名根域")
			}
			if !labelRe.MatchString(p.Subdomain) {
				return errors.New("子域名只能包含小写字母、数字和 -")
			}
		}
	default:
		return fmt.Errorf("不支持的隧道类型: %s（可选 tcp / udp / http / https / tcpmux / stcp / xtcp / sudp）", p.Type)
	}
	if p.BandwidthLimit = strings.TrimSpace(p.BandwidthLimit); p.BandwidthLimit != "" && !bandwidthRe.MatchString(p.BandwidthLimit) {
		return fmt.Errorf("限速格式不正确（示例：500KB、2MB）: %s", p.BandwidthLimit)
	}
	if p.ProxyProtocolVersion = strings.ToLower(strings.TrimSpace(p.ProxyProtocolVersion)); p.ProxyProtocolVersion != "" && p.ProxyProtocolVersion != "v1" && p.ProxyProtocolVersion != "v2" {
		return errors.New("Proxy Protocol 版本只能是 v1 或 v2")
	}
	if p.HealthCheckType = strings.ToLower(strings.TrimSpace(p.HealthCheckType)); p.HealthCheckType != "" && p.HealthCheckType != "tcp" && p.HealthCheckType != "http" {
		return errors.New("健康检查类型只能是 tcp 或 http")
	}
	if p.HealthCheckType != "" && p.ServesItself() {
		return errors.New("该用途没有本地端口，不能设置健康检查")
	}
	if p.HealthCheckType == "http" && p.Plugin == PluginHTTP2HTTPS {
		return errors.New("本地 HTTPS 服务只支持 TCP 健康检查")
	}
	for _, v := range []int{p.HealthCheckTimeout, p.HealthCheckInterval, p.HealthCheckMaxFailed} {
		if v < 0 || v > 3600 {
			return errors.New("健康检查的间隔、超时和失败次数需在 0-3600 之间")
		}
	}
	return nil
}

// ClientOptions describe one frpc instance.
type ClientOptions struct {
	ServerAddr string    `json:"server_addr"`
	ServerPort int       `json:"server_port"`
	Token      string    `json:"token"`
	User       string    `json:"user"` // frp "user": prefixes proxy names on the server, keeps clients apart
	AdminPort  int       `json:"admin_port"`
	AdminUser  string    `json:"admin_user"`
	AdminPass  string    `json:"admin_pass"`
	Proxies    []Proxy   `json:"proxies"`
	Visitors   []Visitor `json:"visitors,omitempty"`
	// Extra is TOML kept verbatim from an imported config (visitors, plugins, transport...).
	Extra string `json:"extra"`

	// Form settings (persisted in frp_clients.options_json).
	Protocol          string `json:"protocol,omitempty"`           // "" | tcp | kcp | quic | websocket | wss
	TLSEnable         *bool  `json:"tls_enable,omitempty"`         // nil = frp default
	TCPMux            *bool  `json:"tcp_mux,omitempty"`            // nil = frp default
	PoolCount         int    `json:"pool_count,omitempty"`         // 0 = frp default
	HeartbeatInterval int    `json:"heartbeat_interval,omitempty"` // 0 = frp default (seconds)
	HeartbeatTimeout  int    `json:"heartbeat_timeout,omitempty"`  // 0 = frp default (seconds)
	LogLevel          string `json:"log_level,omitempty"`          // trace | debug | info | warn | error
	LogMaxDays        int    `json:"log_max_days,omitempty"`       // 0 = frp default
	LoginFailExit     *bool  `json:"login_fail_exit,omitempty"`    // nil = false
	DNSServer         string `json:"dns_server,omitempty"`         // "" = system resolver
	StunServer        string `json:"stun_server,omitempty"`        // xtcp hole punching, "" = frp default

	// ProxyURL is the proxy frpc dials the server through. It may hold a password, so it is
	// stored encrypted and is not part of ClientSettings.
	ProxyURL string `json:"-"`
}

// ClientSettings is the subset of ClientOptions persisted in frp_clients.options_json.
type ClientSettings struct {
	Protocol          string `json:"protocol,omitempty"`
	TLSEnable         *bool  `json:"tls_enable,omitempty"`
	TCPMux            *bool  `json:"tcp_mux,omitempty"`
	PoolCount         int    `json:"pool_count,omitempty"`
	HeartbeatInterval int    `json:"heartbeat_interval,omitempty"`
	HeartbeatTimeout  int    `json:"heartbeat_timeout,omitempty"`
	LogLevel          string `json:"log_level,omitempty"`
	LogMaxDays        int    `json:"log_max_days,omitempty"`
	LoginFailExit     *bool  `json:"login_fail_exit,omitempty"`
	DNSServer         string `json:"dns_server,omitempty"`
	StunServer        string `json:"stun_server,omitempty"`
}

var clientProtocols = map[string]bool{"": true, "tcp": true, "kcp": true, "quic": true, "websocket": true, "wss": true}

// Settings returns the form settings portion of o.
func (o ClientOptions) Settings() ClientSettings {
	return ClientSettings{
		Protocol: o.Protocol, TLSEnable: o.TLSEnable, TCPMux: o.TCPMux, PoolCount: o.PoolCount,
		HeartbeatInterval: o.HeartbeatInterval, HeartbeatTimeout: o.HeartbeatTimeout,
		LogLevel: o.LogLevel, LogMaxDays: o.LogMaxDays, LoginFailExit: o.LoginFailExit,
		DNSServer: o.DNSServer, StunServer: o.StunServer,
	}
}

// ApplySettings copies form settings into o.
func (o *ClientOptions) ApplySettings(s ClientSettings) {
	o.Protocol, o.TLSEnable, o.TCPMux, o.PoolCount = s.Protocol, s.TLSEnable, s.TCPMux, s.PoolCount
	o.HeartbeatInterval, o.HeartbeatTimeout = s.HeartbeatInterval, s.HeartbeatTimeout
	o.LogLevel, o.LogMaxDays, o.LoginFailExit = s.LogLevel, s.LogMaxDays, s.LoginFailExit
	o.DNSServer, o.StunServer = s.DNSServer, s.StunServer
}

// SavedJSON serialises the client form settings for storage in frp_clients.options_json.
func (o ClientOptions) SavedJSON() string {
	b, _ := json.Marshal(o.Settings())
	return string(b)
}

// ParseClientSavedSettings decodes frp_clients.options_json into ClientSettings.
func ParseClientSavedSettings(raw string) ClientSettings {
	var s ClientSettings
	if strings.TrimSpace(raw) != "" {
		_ = json.Unmarshal([]byte(raw), &s)
	}
	return s
}

// Normalize fills defaults and validates the connection part (proxies are validated on save).
func (o *ClientOptions) Normalize() error {
	var err error
	if o.ServerAddr, err = NormalizeHost(o.ServerAddr); err != nil {
		return fmt.Errorf("服务端地址: %w", err)
	}
	if o.ServerPort == 0 {
		o.ServerPort = 7000
	}
	if err := validPort(o.ServerPort, "服务端端口"); err != nil {
		return err
	}
	// Adopted servers may run without a token.
	if err := checkToken(o.Token); err != nil {
		return err
	}
	if o.User = strings.TrimSpace(o.User); o.User != "" && !nameRe.MatchString(o.User) {
		return errors.New("客户端标识只能包含字母数字、_-")
	}
	if o.AdminPort == 0 {
		o.AdminPort = 7400
	}
	if err := validPort(o.AdminPort, "管理端口"); err != nil {
		return err
	}
	if o.AdminUser = strings.TrimSpace(o.AdminUser); o.AdminUser == "" {
		o.AdminUser = "admin"
	}
	if !nameRe.MatchString(o.AdminUser) {
		return errors.New("管理用户名只能包含字母数字、_-")
	}
	if o.AdminPass == "" {
		o.AdminPass = RandomSecret(12)
	}
	if !tokenRe.MatchString(o.AdminPass) {
		return errors.New("管理密码格式不正确")
	}
	o.Protocol = strings.ToLower(strings.TrimSpace(o.Protocol))
	if !clientProtocols[o.Protocol] {
		return errors.New("传输协议只能是 tcp / kcp / quic / websocket / wss")
	}
	if err := o.normalizeNetwork(); err != nil {
		return err
	}
	if o.PoolCount < 0 || o.PoolCount > 100 {
		return errors.New("连接池大小需在 0-100 之间")
	}
	if o.HeartbeatInterval < 0 || o.HeartbeatInterval > 3600 {
		return errors.New("心跳间隔需在 0-3600 秒之间")
	}
	if o.HeartbeatTimeout < 0 || o.HeartbeatTimeout > 3600 {
		return errors.New("心跳超时需在 0-3600 秒之间")
	}
	if o.HeartbeatInterval > 0 && o.HeartbeatTimeout > 0 && o.HeartbeatTimeout <= o.HeartbeatInterval {
		return errors.New("心跳超时需大于心跳间隔")
	}
	if o.LogLevel = strings.ToLower(strings.TrimSpace(o.LogLevel)); o.LogLevel == "" {
		o.LogLevel = "info"
	}
	if !logLevels[o.LogLevel] {
		return errors.New("日志级别只能是 trace / debug / info / warn / error")
	}
	if o.LogMaxDays < 0 || o.LogMaxDays > 365 {
		return errors.New("日志保留天数需在 0-365 之间")
	}
	return nil
}

// RenderConfig renders frpc.toml with every proxy.
func (o *ClientOptions) RenderConfig() string {
	var b strings.Builder
	w := func(format string, args ...any) { fmt.Fprintf(&b, format+"\n", args...) }
	w("# Managed by Dashbord - generated frpc configuration; edit tunnels in Dashbord")
	w("serverAddr = %s", q(o.ServerAddr))
	w("serverPort = %d", o.ServerPort)
	if o.Token != "" {
		w("auth.method = %s", q("token"))
		w("auth.token = %s", q(o.Token))
	}
	if o.User != "" {
		w("user = %s", q(o.User))
	}
	loginFailExit := false
	if o.LoginFailExit != nil {
		loginFailExit = *o.LoginFailExit
	}
	w("loginFailExit = %t", loginFailExit)
	if o.DNSServer != "" {
		w("dnsServer = %s", q(o.DNSServer))
	}
	if o.StunServer != "" {
		w("natHoleStunServer = %s", q(o.StunServer))
	}
	w("")
	w("webServer.addr = %s", q("127.0.0.1"))
	w("webServer.port = %d", o.AdminPort)
	w("webServer.user = %s", q(o.AdminUser))
	w("webServer.password = %s", q(o.AdminPass))
	w("")
	w("log.to = %s", q("console"))
	level := o.LogLevel
	if level == "" {
		level = "info"
	}
	w("log.level = %s", q(level))
	if o.LogMaxDays > 0 {
		w("log.maxDays = %d", o.LogMaxDays)
	}
	if o.hasFormTransport() {
		w("")
		if o.ProxyURL != "" {
			w("transport.proxyURL = %s", q(o.ProxyURL))
		}
		if o.Protocol != "" {
			w("transport.protocol = %s", q(o.Protocol))
		}
		if o.TLSEnable != nil {
			w("transport.tls.enable = %t", *o.TLSEnable)
		}
		if o.TCPMux != nil {
			w("transport.tcpMux = %t", *o.TCPMux)
		}
		if o.PoolCount > 0 {
			w("transport.poolCount = %d", o.PoolCount)
		}
		if o.HeartbeatInterval > 0 {
			w("transport.heartbeatInterval = %d", o.HeartbeatInterval)
		}
		if o.HeartbeatTimeout > 0 {
			w("transport.heartbeatTimeout = %d", o.HeartbeatTimeout)
		}
	}
	if extra := strings.TrimSpace(o.Extra); extra != "" {
		w("")
		w("# ---- 原有配置（导入时保留，Dashbord 不解析） ----")
		w("%s", extra)
		w("# ---- 以下隧道由 Dashbord 管理 ----")
	}
	for _, p := range o.Proxies {
		w("")
		w("[[proxies]]")
		w("name = %s", q(p.Name))
		w("type = %s", q(p.Type))
		if !p.ServesItself() {
			w("localIP = %s", q(p.LocalIP))
			w("localPort = %d", p.LocalPort)
		}
		p.renderPlugin(w)
		switch p.Type {
		case TypeTCP, TypeUDP:
			w("remotePort = %d", p.RemotePort)
		case TypeHTTP, TypeHTTPS, TypeTCPMux:
			if p.Type == TypeTCPMux {
				w("multiplexer = %s", q("httpconnect"))
			}
			if p.Subdomain != "" {
				w("subdomain = %s", q(p.Subdomain))
			}
			if len(p.CustomDomains) > 0 {
				quoted := make([]string, len(p.CustomDomains))
				for i, d := range p.CustomDomains {
					quoted[i] = q(d)
				}
				w("customDomains = [%s]", strings.Join(quoted, ", "))
			}
			if p.Type == TypeHTTP {
				if len(p.Locations) > 0 {
					quoted := make([]string, len(p.Locations))
					for i, l := range p.Locations {
						quoted[i] = q(l)
					}
					w("locations = [%s]", strings.Join(quoted, ", "))
				}
				if p.HTTPUser != "" && !p.ServesItself() {
					w("httpUser = %s", q(p.HTTPUser))
				}
				if p.HTTPPass != "" && !p.ServesItself() {
					w("httpPassword = %s", q(p.HTTPPass))
				}
				if p.HostHeaderRewrite != "" {
					w("hostHeaderRewrite = %s", q(p.HostHeaderRewrite))
				}
				for _, k := range sortedKeys(p.RequestHeaders) {
					w("requestHeaders.set.%s = %s", q(k), q(p.RequestHeaders[k]))
				}
			}
		case TypeSTCP, TypeXTCP, TypeSUDP:
			w("secretKey = %s", q(p.SecretKey))
			w(`allowUsers = ["*"]`) // visitors are other clients (other users); the key guards access
		}
		if p.UseEncryption {
			w("transport.useEncryption = true")
		}
		if p.UseCompression {
			w("transport.useCompression = true")
		}
		if p.BandwidthLimit != "" {
			w("transport.bandwidthLimit = %s", q(p.BandwidthLimit))
		}
		if p.ProxyProtocolVersion != "" {
			w("transport.proxyProtocolVersion = %s", q(p.ProxyProtocolVersion))
		}
		if p.HealthCheckType != "" {
			w("healthCheck.type = %s", q(p.HealthCheckType))
			if p.HealthCheckType == "http" && p.HealthCheckURL != "" {
				w("healthCheck.path = %s", q(p.HealthCheckURL))
			}
			if p.HealthCheckTimeout > 0 {
				w("healthCheck.timeoutSeconds = %d", p.HealthCheckTimeout)
			}
			if p.HealthCheckInterval > 0 {
				w("healthCheck.intervalSeconds = %d", p.HealthCheckInterval)
			}
			if p.HealthCheckMaxFailed > 0 {
				w("healthCheck.maxFailed = %d", p.HealthCheckMaxFailed)
			}
		}
	}
	for _, v := range o.Visitors {
		w("")
		w("[[visitors]]")
		w("name = %s", q(v.Name))
		w("type = %s", q(v.Type))
		w("serverUser = %s", q(v.ServerUser))
		w("serverName = %s", q(v.ServerName))
		w("secretKey = %s", q(v.SecretKey))
		w("bindAddr = %s", q(v.BindAddr))
		w("bindPort = %d", v.BindPort)
		if v.FallbackTo != "" {
			w("fallbackTo = %s", q(v.FallbackTo))
			w("fallbackTimeoutMs = 1000")
		}
	}
	return b.String()
}

// ServerProxyName is the name frps knows a proxy by (frpc prefixes it with its user).
func ServerProxyName(user, name string) string {
	if user == "" {
		return name
	}
	return user + "." + name
}

// RenderCaddySite renders the Caddy site file that terminates HTTPS for every HTTP tunnel
// subdomain of a server and forwards to the frps vhost port with the original Host header.
func RenderCaddySite(subdomainHost string, subdomains []string, vhostPort int) string {
	var b strings.Builder
	b.WriteString("# Managed by Dashbord for frps HTTP tunnels\n")
	if len(subdomains) == 0 {
		return b.String()
	}
	names := make([]string, 0, len(subdomains))
	for _, s := range subdomains {
		names = append(names, s+"."+subdomainHost)
	}
	fmt.Fprintf(&b, "%s {\n\treverse_proxy 127.0.0.1:%d\n}\n", strings.Join(names, ", "), vhostPort)
	return b.String()
}

// SavedJSON is the settings form as stored with the server record: secrets and one-shot
// install flags are left out.
func (o ServerOptions) SavedJSON() string {
	o.Token, o.DashboardPass, o.Overwrite = "", "", false
	b, _ := json.Marshal(o)
	return string(b)
}
