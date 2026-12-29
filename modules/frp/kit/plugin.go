package frp

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"path"
	"regexp"
	"sort"
	"strings"
)

// frpc plugins Dashbord can configure: frpc itself answers the tunnel instead of a local port.
const (
	// PluginHTTP2HTTPS forwards to a local service that only speaks HTTPS (NAS, router...).
	PluginHTTP2HTTPS = "http2https"
	// PluginStaticFile serves a folder over HTTP.
	PluginStaticFile = "static_file"
	// PluginSocks5 and PluginHTTPProxy turn the tunnel into a proxy into the client's network.
	PluginSocks5    = "socks5"
	PluginHTTPProxy = "http_proxy"
)

// ServesItself reports whether the tunnel has no local port because frpc serves it.
func (p *Proxy) ServesItself() bool {
	return p.Plugin == PluginStaticFile || p.Plugin == PluginSocks5 || p.Plugin == PluginHTTPProxy
}

func hasControl(s string) bool {
	return strings.ContainsFunc(s, func(r rune) bool { return r < 0x20 || r == 0x7f })
}

func (p *Proxy) normalizePlugin() error {
	p.HTTPUser = strings.TrimSpace(p.HTTPUser)
	if hasControl(p.HTTPUser) || hasControl(p.HTTPPass) || strings.Contains(p.HTTPUser, ":") {
		return errors.New("访问用户名不能包含冒号，用户名和密码不能包含换行等控制字符")
	}
	if p.Plugin != PluginStaticFile {
		p.PluginPath, p.PluginStripPrefix = "", ""
	}
	switch p.Plugin {
	case "":
		return nil
	case PluginHTTP2HTTPS:
		if p.Type != TypeHTTP {
			return errors.New("本地 HTTPS 服务需使用 HTTP 子域名 / 自定义域名隧道；用 TCP 端口时可直接转发，不需要此选项")
		}
	case PluginStaticFile:
		if p.Type != TypeTCP && p.Type != TypeHTTP {
			return errors.New("共享文件夹只支持 TCP 或 HTTP 隧道")
		}
		p.PluginPath = strings.TrimSpace(p.PluginPath)
		if !path.IsAbs(p.PluginPath) || hasControl(p.PluginPath) {
			return errors.New("请填写要共享的文件夹的绝对路径")
		}
		if p.PluginPath = path.Clean(p.PluginPath); p.PluginPath == "/" {
			return errors.New("不能共享整个磁盘，请选择具体的文件夹")
		}
		if p.PluginStripPrefix = strings.Trim(strings.TrimSpace(p.PluginStripPrefix), "/"); hasControl(p.PluginStripPrefix) {
			return errors.New("URL 前缀格式不正确")
		}
	case PluginSocks5, PluginHTTPProxy:
		switch p.Type {
		case TypeTCP:
			// A public proxy without a login would let anyone into the client's network.
			if p.HTTPUser == "" || len(p.HTTPPass) < 8 {
				return errors.New("代理会让外部进入这台机器所在的网络，必须设置用户名和至少 8 位的密码")
			}
		case TypeSTCP, TypeXTCP:
		default:
			return errors.New("代理只支持 TCP 或点对点隧道")
		}
	default:
		return fmt.Errorf("不支持的插件: %s", p.Plugin)
	}
	if (p.HTTPUser == "") != (p.HTTPPass == "") && p.ServesItself() {
		return errors.New("访问用户名和密码需同时填写")
	}
	return nil
}

var headerNameRe = regexp.MustCompile(`^[A-Za-z0-9-]{1,64}$`)

func (p *Proxy) normalizeHeaders() error {
	if p.Type != TypeHTTP || len(p.RequestHeaders) == 0 {
		p.RequestHeaders = nil
		return nil
	}
	if len(p.RequestHeaders) > 20 {
		return errors.New("请求头最多 20 个")
	}
	for k, v := range p.RequestHeaders {
		if !headerNameRe.MatchString(k) {
			return fmt.Errorf("请求头名称只能包含字母、数字和 -: %s", k)
		}
		if hasControl(v) || len(v) > 1024 {
			return fmt.Errorf("请求头 %s 的值不正确", k)
		}
	}
	return nil
}

// renderPlugin writes the plugin as dotted keys: a [proxies.plugin] table would swallow the
// proxy's keys that follow it.
func (p *Proxy) renderPlugin(w func(string, ...any)) {
	if p.Plugin == "" {
		return
	}
	w("plugin.type = %s", q(p.Plugin))
	user, pass := "httpUser", "httpPassword"
	switch p.Plugin {
	case PluginHTTP2HTTPS:
		w("plugin.localAddr = %s", q(net.JoinHostPort(p.LocalIP, fmt.Sprint(p.LocalPort))))
		return // the login is checked by frps, like any http tunnel
	case PluginStaticFile:
		w("plugin.localPath = %s", q(p.PluginPath))
		if p.PluginStripPrefix != "" {
			w("plugin.stripPrefix = %s", q(p.PluginStripPrefix))
		}
	case PluginSocks5:
		user, pass = "username", "password"
	}
	if p.HTTPUser != "" {
		w("plugin.%s = %s", user, q(p.HTTPUser))
		w("plugin.%s = %s", pass, q(p.HTTPPass))
	}
}

func sortedKeys(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// hasFormTransport reports whether the settings form writes any transport.* key.
func (o *ClientOptions) hasFormTransport() bool {
	return o.Protocol != "" || o.TLSEnable != nil || o.TCPMux != nil || o.PoolCount > 0 ||
		o.HeartbeatInterval > 0 || o.HeartbeatTimeout > 0 || o.ProxyURL != ""
}

// normalizeNetwork validates how frpc reaches the server: proxy, DNS and STUN servers.
func (o *ClientOptions) normalizeNetwork() error {
	if o.ProxyURL = strings.TrimSpace(o.ProxyURL); o.ProxyURL != "" {
		u, err := url.Parse(o.ProxyURL)
		if err != nil || u.Hostname() == "" || u.Port() == "" || (u.Scheme != "http" && u.Scheme != "socks5") || hasControl(o.ProxyURL) {
			// The address may hold a password: never echo it.
			return errors.New("代理地址格式应为 http://主机:端口 或 socks5://主机:端口，可带 用户名:密码@")
		}
		if o.Protocol == "kcp" || o.Protocol == "quic" {
			return errors.New("kcp / quic 使用 UDP，不能经代理连接；请改用 tcp / websocket / wss 或清空代理地址")
		}
	}
	if o.DNSServer = strings.TrimSpace(o.DNSServer); o.DNSServer != "" {
		host := o.DNSServer
		if h, port, err := net.SplitHostPort(o.DNSServer); err == nil {
			if validPort(atoi(port), "DNS 端口") != nil {
				return errors.New("DNS 服务器端口不正确")
			}
			host = h
		}
		if net.ParseIP(host) == nil {
			return errors.New("DNS 服务器需为 IP，可带端口，例如 223.5.5.5 或 1.1.1.1:53")
		}
	}
	if o.StunServer = strings.TrimSpace(o.StunServer); o.StunServer != "" {
		h, port, err := net.SplitHostPort(o.StunServer)
		if err == nil {
			_, err = NormalizeHost(h)
		}
		if err != nil || validPort(atoi(port), "STUN 端口") != nil {
			return errors.New("STUN 服务器格式应为 主机:端口，例如 stun.example.com:3478")
		}
	}
	return nil
}

func atoi(s string) int { return toInt(s) }

// MaskedURLPassword replaces the password in a proxy address shown to the user.
const MaskedURLPassword = "******"

// MaskProxyURL hides the password of a proxy address.
func MaskProxyURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	if _, ok := u.User.Password(); !ok {
		return raw
	}
	return u.Scheme + "://" + url.User(u.User.Username()).String() + ":" + MaskedURLPassword + "@" + u.Host
}

// tableReader takes known keys out of a TOML table; whatever is left (or has an unexpected type)
// cannot be represented and keeps the whole proxy verbatim.
type tableReader struct{ left map[string]any }

func newTableReader(prefix string, t map[string]any, into map[string]any) {
	for k, v := range t {
		if sub, ok := v.(map[string]any); ok {
			newTableReader(prefix+k+".", sub, into)
			continue
		}
		into[prefix+k] = v
	}
}

func (r tableReader) str(k string) string {
	if s, ok := r.left[k].(string); ok {
		delete(r.left, k)
		return s
	}
	return ""
}

func (r tableReader) num(k string) int {
	switch r.left[k].(type) {
	case int, int64, uint64, float64:
		n := toInt(r.left[k])
		if u, ok := r.left[k].(uint64); ok {
			n = int(u)
		}
		delete(r.left, k)
		return n
	}
	return 0
}

func (r tableReader) flag(k string) bool {
	b, ok := r.left[k].(bool)
	if ok {
		delete(r.left, k)
	}
	return b
}

func (r tableReader) list(k string) []string {
	arr, ok := r.left[k].([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(arr))
	for _, v := range arr {
		s, ok := v.(string)
		if !ok {
			return nil
		}
		out = append(out, s)
	}
	delete(r.left, k)
	return out
}

// proxyFromTable reads a [[proxies]] table. unknown lists the keys Dashbord cannot represent.
func proxyFromTable(t map[string]any) (p Proxy, unknown []string) {
	r := tableReader{left: map[string]any{}}
	newTableReader("", t, r.left)
	p = Proxy{
		Name: r.str("name"), Type: strings.ToLower(r.str("type")), LocalIP: r.str("localIP"), LocalPort: r.num("localPort"),
		RemotePort: r.num("remotePort"), Subdomain: r.str("subdomain"),
	}
	web := p.Type == TypeHTTP || p.Type == TypeHTTPS || p.Type == TypeTCPMux
	if web {
		p.CustomDomains = r.list("customDomains")
	}
	if p.Type == TypeHTTP {
		p.Locations = r.list("locations")
		p.HTTPUser, p.HTTPPass = r.str("httpUser"), r.str("httpPassword")
		p.HostHeaderRewrite = r.str("hostHeaderRewrite")
		const pre = "requestHeaders.set."
		for k := range r.left {
			if name, ok := strings.CutPrefix(k, pre); ok {
				if v, ok := r.left[k].(string); ok {
					if p.RequestHeaders == nil {
						p.RequestHeaders = map[string]string{}
					}
					p.RequestHeaders[name] = v
					delete(r.left, k)
				}
			}
		}
	}
	if p.Type == TypeTCPMux && r.left["multiplexer"] == "httpconnect" {
		delete(r.left, "multiplexer")
	}
	p.UseEncryption, p.UseCompression = r.flag("transport.useEncryption"), r.flag("transport.useCompression")
	p.BandwidthLimit, p.ProxyProtocolVersion = r.str("transport.bandwidthLimit"), r.str("transport.proxyProtocolVersion")
	if p.HealthCheckType = r.str("healthCheck.type"); p.HealthCheckType != "" {
		p.HealthCheckURL = r.str("healthCheck.path")
		p.HealthCheckTimeout = r.num("healthCheck.timeoutSeconds")
		p.HealthCheckInterval = r.num("healthCheck.intervalSeconds")
		p.HealthCheckMaxFailed = r.num("healthCheck.maxFailed")
	}
	// Only take a plugin whose login is not already used by the proxy itself.
	if kind, _ := r.left["plugin.type"].(string); kind != "" && (kind == PluginHTTP2HTTPS || p.HTTPUser+p.HTTPPass == "") {
		user, pass := "plugin.httpUser", "plugin.httpPassword"
		switch kind {
		case PluginHTTP2HTTPS:
			addr, _ := r.left["plugin.localAddr"].(string)
			if h, port, err := net.SplitHostPort(addr); err == nil {
				p.Plugin, p.LocalIP, p.LocalPort = kind, h, atoi(port)
				delete(r.left, "plugin.localAddr")
			}
		case PluginStaticFile:
			p.Plugin, p.PluginPath, p.PluginStripPrefix = kind, r.str("plugin.localPath"), r.str("plugin.stripPrefix")
		case PluginSocks5:
			p.Plugin, user, pass = kind, "plugin.username", "plugin.password"
		case PluginHTTPProxy:
			p.Plugin = kind
		}
		if p.Plugin != "" {
			delete(r.left, "plugin.type")
			if p.ServesItself() {
				p.HTTPUser, p.HTTPPass = r.str(user), r.str(pass)
			}
		}
	}
	for k := range r.left {
		unknown = append(unknown, k)
	}
	sort.Strings(unknown)
	return p, unknown
}
