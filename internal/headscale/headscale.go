// Package headscale renders the configuration and the one-shot install script used to
// set up a self-hosted Headscale (Tailscale control server) on a managed Debian/Ubuntu host.
package headscale

import (
	"encoding/base64"
	"errors"
	"fmt"
	"net/netip"
	"regexp"
	"strconv"
	"strings"
)

// TLS / exposure modes.
const (
	// TLSCaddy: headscale listens on 127.0.0.1:<port>, Caddy terminates HTTPS for the domain
	// (auto certificate) and reverse-proxies to it. Coexists with other Caddy sites on 443.
	TLSCaddy = "caddy"
	// TLSBuiltin: headscale itself listens on :443 and obtains a Let's Encrypt certificate (HTTP-01 on :80).
	TLSBuiltin = "builtin"
	// TLSNone: plain HTTP on 0.0.0.0:<port>; for testing or when an external proxy handles TLS.
	TLSNone = "none"
)

// The generated config targets the 0.23–0.29 config schema. Headscale 0.30 renames/removes many
// keys (tls_*, acme_*, grpc_*) and rejects unknown keys at startup, so "latest" resolves to the
// newest release of SupportedSeries rather than the newest release overall.
const (
	SupportedSeries = "0.29"
	minMinor        = 23
	maxMinor        = 29
	// FallbackVersion is installed when the newest SupportedSeries release cannot be resolved on the target.
	FallbackVersion = "0.29.8"
)

// Options are the user-tunable install parameters.
type Options struct {
	Domain       string   `json:"domain"`        // public hostname of the control server, e.g. hs.example.com
	TLSMode      string   `json:"tls_mode"`      // caddy | builtin | none
	ListenPort   int      `json:"listen_port"`   // backend port (caddy/none modes), default 8080
	ACMEEmail    string   `json:"acme_email"`    // builtin mode only, optional
	Version      string   `json:"version"`       // "latest" (newest 0.29.x) or e.g. 0.29.8
	MagicDNS     bool     `json:"magic_dns"`     // enable MagicDNS
	BaseDomain   string   `json:"base_domain"`   // MagicDNS suffix, must differ from Domain
	Nameservers  []string `json:"nameservers"`   // global DNS for clients
	IPv4Prefix   string   `json:"ipv4_prefix"`   // default 100.64.0.0/10
	IPv6Prefix   string   `json:"ipv6_prefix"`   // default fd7a:115c:a1e0::/48, "" disables v6
	EmbeddedDERP bool     `json:"embedded_derp"` // run built-in DERP relay + STUN (3478/udp)
	InitialUser  string   `json:"initial_user"`  // optional user to create, with a reusable pre-auth key
	KeyExpiry    string   `json:"key_expiry"`    // pre-auth key lifetime, default 24h
	OpenFirewall bool     `json:"open_firewall"` // open required ports when ufw is active
	Overwrite    bool     `json:"overwrite"`     // replace an existing /etc/headscale/config.yaml (backed up first)
}

var (
	hostnameRe = regexp.MustCompile(`^(?i)[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?(\.[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)+$`)
	versionRe  = regexp.MustCompile(`^v?\d+\.\d+\.\d+(-[0-9A-Za-z.]+)?$`)
	userRe     = regexp.MustCompile(`^[a-z][a-z0-9._-]{0,62}$`)
	emailRe    = regexp.MustCompile(`^[^@\s"'\\]+@[A-Za-z0-9.-]+\.[A-Za-z]{2,}$`)
	durationRe = regexp.MustCompile(`^\d+(h|m|s)$`)
)

// Normalize fills defaults and validates every field; all values that reach the rendered
// config or shell script are checked against strict patterns here.
func (o *Options) Normalize() error {
	o.Domain = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(o.Domain), "."))
	o.Domain = strings.TrimPrefix(strings.TrimPrefix(o.Domain, "https://"), "http://")
	if o.Domain == "" {
		return errors.New("请填写 Headscale 服务域名，例如 hs.example.com")
	}
	if !hostnameRe.MatchString(o.Domain) || len(o.Domain) > 253 {
		return fmt.Errorf("域名格式不正确: %s", o.Domain)
	}

	o.TLSMode = strings.TrimSpace(o.TLSMode)
	if o.TLSMode == "" {
		o.TLSMode = TLSCaddy
	}
	switch o.TLSMode {
	case TLSCaddy, TLSBuiltin, TLSNone:
	default:
		return fmt.Errorf("未知的 TLS 模式: %s", o.TLSMode)
	}

	if o.ListenPort == 0 {
		o.ListenPort = 8080
	}
	if o.ListenPort < 1 || o.ListenPort > 65535 {
		return errors.New("监听端口需在 1-65535 之间")
	}
	if o.TLSMode != TLSBuiltin && (o.ListenPort == 50443 || o.ListenPort == 9090) {
		return errors.New("端口 9090 / 50443 已被 Headscale 的 metrics / gRPC 占用，请换一个")
	}

	if o.EmbeddedDERP && o.TLSMode == TLSNone {
		return errors.New("内置 DERP 中继需要 HTTPS，请选择「Caddy 反代」或「内置 TLS」模式")
	}

	o.ACMEEmail = strings.TrimSpace(o.ACMEEmail)
	if o.ACMEEmail != "" && !emailRe.MatchString(o.ACMEEmail) {
		return errors.New("ACME 邮箱格式不正确")
	}

	o.Version = strings.TrimSpace(o.Version)
	if o.Version == "" || strings.EqualFold(o.Version, "latest") {
		o.Version = "latest"
	} else {
		if !versionRe.MatchString(o.Version) {
			return fmt.Errorf("版本号格式不正确: %s（例如 %s 或 latest）", o.Version, FallbackVersion)
		}
		o.Version = strings.TrimPrefix(o.Version, "v")
		parts := strings.SplitN(o.Version, ".", 3)
		major, _ := strconv.Atoi(parts[0])
		minor, _ := strconv.Atoi(parts[1])
		if major != 0 || minor < minMinor || minor > maxMinor {
			return fmt.Errorf("暂只支持 Headscale 0.%d.x – 0.%d.x（0.30 起配置格式不兼容），当前: %s", minMinor, maxMinor, o.Version)
		}
	}

	o.BaseDomain = strings.ToLower(strings.Trim(strings.TrimSpace(o.BaseDomain), "."))
	if o.BaseDomain == "" {
		o.BaseDomain = "tailnet.internal"
	}
	if !hostnameRe.MatchString(o.BaseDomain) {
		return fmt.Errorf("MagicDNS 基础域名格式不正确: %s", o.BaseDomain)
	}
	if o.BaseDomain == o.Domain || strings.HasSuffix(o.Domain, "."+o.BaseDomain) {
		return errors.New("MagicDNS 基础域名不能与服务域名相同，也不能是服务域名的上级域（Headscale 限制），例如服务域名 hs.example.com 可用 tailnet.example.com")
	}

	var ns []string
	for _, n := range o.Nameservers {
		n = strings.TrimSpace(n)
		if n == "" {
			continue
		}
		if _, err := netip.ParseAddr(n); err != nil {
			return fmt.Errorf("DNS 服务器需为 IP 地址: %s", n)
		}
		ns = append(ns, n)
	}
	if len(ns) == 0 {
		ns = []string{"1.1.1.1", "8.8.8.8"}
	}
	o.Nameservers = ns

	o.IPv4Prefix = strings.TrimSpace(o.IPv4Prefix)
	if o.IPv4Prefix == "" {
		o.IPv4Prefix = "100.64.0.0/10"
	}
	if p, err := netip.ParsePrefix(o.IPv4Prefix); err != nil || !p.Addr().Is4() {
		return fmt.Errorf("IPv4 地址池格式不正确: %s", o.IPv4Prefix)
	}
	o.IPv6Prefix = strings.TrimSpace(o.IPv6Prefix)
	if o.IPv6Prefix != "" {
		if p, err := netip.ParsePrefix(o.IPv6Prefix); err != nil || !p.Addr().Is6() {
			return fmt.Errorf("IPv6 地址池格式不正确: %s", o.IPv6Prefix)
		}
	}

	o.InitialUser = strings.TrimSpace(o.InitialUser)
	if o.InitialUser != "" && !userRe.MatchString(o.InitialUser) {
		return errors.New("初始用户名只能包含小写字母、数字、._-，且以字母开头")
	}
	o.KeyExpiry = strings.TrimSpace(o.KeyExpiry)
	if o.KeyExpiry == "" {
		o.KeyExpiry = "24h"
	}
	if !durationRe.MatchString(o.KeyExpiry) {
		return errors.New("预授权密钥有效期格式不正确，例如 24h、720h")
	}
	return nil
}

// ServerURL is the URL clients use with `tailscale up --login-server`.
func (o *Options) ServerURL() string {
	switch o.TLSMode {
	case TLSNone:
		return "http://" + o.Domain + ":" + strconv.Itoa(o.ListenPort)
	default:
		return "https://" + o.Domain
	}
}

func (o *Options) listenAddr() string {
	switch o.TLSMode {
	case TLSBuiltin:
		return "0.0.0.0:443"
	case TLSNone:
		return "0.0.0.0:" + strconv.Itoa(o.ListenPort)
	default:
		return "127.0.0.1:" + strconv.Itoa(o.ListenPort)
	}
}

func q(s string) string { return strconv.Quote(s) }

// RenderConfig renders /etc/headscale/config.yaml for Headscale >= 0.23.
func (o *Options) RenderConfig() string {
	var b strings.Builder
	w := func(format string, args ...any) { fmt.Fprintf(&b, format+"\n", args...) }

	w("# Managed by Dashbord - generated Headscale configuration")
	w("server_url: %s", q(o.ServerURL()))
	w("listen_addr: %s", q(o.listenAddr()))
	w("metrics_listen_addr: %s", q("127.0.0.1:9090"))
	w("grpc_listen_addr: %s", q("127.0.0.1:50443"))
	w("grpc_allow_insecure: false")
	w("")
	w("noise:")
	w("  private_key_path: /var/lib/headscale/noise_private.key")
	w("")
	w("prefixes:")
	w("  v4: %s", q(o.IPv4Prefix))
	if o.IPv6Prefix != "" {
		w("  v6: %s", q(o.IPv6Prefix))
	}
	w("  allocation: sequential")
	w("")
	w("derp:")
	w("  server:")
	w("    enabled: %t", o.EmbeddedDERP)
	w("    region_id: 999")
	w("    region_code: %s", q("headscale"))
	w("    region_name: %s", q("Headscale Embedded DERP"))
	w("    stun_listen_addr: %s", q("0.0.0.0:3478"))
	w("    private_key_path: /var/lib/headscale/derp_server_private.key")
	w("    automatically_add_embedded_derp_region: true")
	w("  urls:")
	w("    - https://controlplane.tailscale.com/derpmap/default")
	w("  paths: []")
	w("  auto_update_enabled: true")
	w("  update_frequency: 24h")
	w("")
	w("disable_check_updates: true")
	w("node:")
	w("  ephemeral:")
	w("    inactivity_timeout: 30m")
	w("")
	w("database:")
	w("  type: sqlite")
	w("  sqlite:")
	w("    path: /var/lib/headscale/db.sqlite")
	w("    write_ahead_log: true")
	w("")
	w("acme_url: https://acme-v02.api.letsencrypt.org/directory")
	w("acme_email: %s", q(o.ACMEEmail))
	if o.TLSMode == TLSBuiltin {
		w("tls_letsencrypt_hostname: %s", q(o.Domain))
	} else {
		w("tls_letsencrypt_hostname: \"\"")
	}
	w("tls_letsencrypt_cache_dir: /var/lib/headscale/cache")
	w("tls_letsencrypt_challenge_type: HTTP-01")
	w("tls_letsencrypt_listen: \":http\"")
	w("tls_cert_path: \"\"")
	w("tls_key_path: \"\"")
	w("")
	w("log:")
	w("  format: text")
	w("  level: info")
	w("")
	w("policy:")
	w("  mode: file")
	w("  path: \"\"")
	w("")
	w("dns:")
	w("  magic_dns: %t", o.MagicDNS)
	w("  base_domain: %s", q(o.BaseDomain))
	w("  override_local_dns: true")
	w("  nameservers:")
	w("    global:")
	for _, n := range o.Nameservers {
		w("      - %s", q(n))
	}
	w("    split: {}")
	w("  search_domains: []")
	w("  extra_records: []")
	w("")
	w("unix_socket: /var/run/headscale/headscale.sock")
	w("unix_socket_permission: \"0770\"")
	w("")
	w("logtail:")
	w("  enabled: false")
	return b.String()
}

// RenderCaddySite renders /etc/caddy/conf.d/headscale.caddy for the caddy TLS mode.
func (o *Options) RenderCaddySite() string {
	return fmt.Sprintf("# Managed by Dashbord for headscale\n%s {\n\treverse_proxy 127.0.0.1:%d\n}\n", o.Domain, o.ListenPort)
}

func b64(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }

// RenderInstallScript renders the idempotent bash script run with sudo on the target host.
// It assumes Caddy is already installed when TLSMode is caddy (the caller installs it first).
func (o *Options) RenderInstallScript() string {
	var b strings.Builder
	w := func(s string) { b.WriteString(s); b.WriteString("\n") }

	w(`set -euo pipefail`)
	w(`export DEBIAN_FRONTEND=noninteractive`)
	w(`log() { echo "[headscale] $*"; }`)
	w(`if ! command -v apt-get >/dev/null 2>&1 || ! command -v dpkg >/dev/null 2>&1; then echo "仅支持 Debian / Ubuntu（需要 apt 与 dpkg）" >&2; exit 1; fi`)
	w(`ARCH="$(dpkg --print-architecture)"`)
	w(`case "$ARCH" in amd64|arm64|armhf|386) ;; *) echo "不支持的 CPU 架构: $ARCH" >&2; exit 1;; esac`)
	w(`if ! command -v curl >/dev/null 2>&1; then apt-get update -y && apt-get install -y curl ca-certificates; fi`)
	w(``)

	// Port pre-flight: fail early with an actionable hint instead of a crash-looping service.
	w(`port_owner() { ss -Htlnp "sport = :$1" 2>/dev/null | grep -o 'users:(("[^"]*"' | head -n1 | sed 's/users:(("//;s/"$//' || true; }`)
	switch o.TLSMode {
	case TLSBuiltin:
		w(`for P in 80 443; do OWNER="$(port_owner $P)"; if [ -n "$OWNER" ] && [ "$OWNER" != "headscale" ]; then echo "端口 $P 已被 $OWNER 占用，内置 TLS 模式需要独占 80/443；可改用「Caddy 反代」模式" >&2; exit 1; fi; done`)
	default:
		w(fmt.Sprintf(`OWNER="$(port_owner %d)"; if [ -n "$OWNER" ] && [ "$OWNER" != "headscale" ]; then echo "端口 %d 已被 $OWNER 占用，请换一个 Headscale 监听端口" >&2; exit 1; fi`, o.ListenPort, o.ListenPort))
	}
	w(``)

	// Decide what to do with an existing config BEFORE installing: the .deb ships its own
	// default /etc/headscale/config.yaml, which must not be mistaken for a user's config.
	w(`CFG=/etc/headscale/config.yaml`)
	w(`CFG_STATE=none`)
	w(`if [ -f "$CFG" ]; then if grep -q '^# Managed by Dashbord' "$CFG"; then CFG_STATE=managed; else CFG_STATE=foreign; fi; fi`)
	if o.Overwrite {
		w(`if [ "$CFG_STATE" = foreign ]; then BAK="$CFG.bak-$(date +%Y%m%d%H%M%S)"; cp -a "$CFG" "$BAK"; log "已备份原有配置到 $BAK"; fi`)
	} else {
		w(`if [ "$CFG_STATE" = foreign ]; then echo "检测到已存在非 Dashbord 管理的 $CFG，为避免覆盖已停止；如需替换请勾选「覆盖已有配置」（会先自动备份）" >&2; exit 1; fi`)
	}
	w(``)

	// Resolve and install the package.
	w(fmt.Sprintf(`WANT=%s`, q(o.Version)))
	w(fmt.Sprintf(`FALLBACK=%s`, q(FallbackVersion)))
	w(fmt.Sprintf(`SERIES=%s`, q(SupportedSeries)))
	w(`if [ "$WANT" = "latest" ]; then`)
	w(`  log "查询 GitHub 上 ${SERIES}.x 系列最新正式版本..."`)
	w(`  WANT="$(curl -fsSL --max-time 20 'https://api.github.com/repos/juanfont/headscale/releases?per_page=100' 2>/dev/null | grep -o '"tag_name": *"v[0-9][^"]*"' | sed -E 's/.*"v([^"]+)"/\1/' | grep -E "^${SERIES//./\\.}\.[0-9]+$" | sort -V | tail -n1 || true)"`)
	w(`  if [ -z "$WANT" ]; then log "无法获取版本列表，使用默认版本 $FALLBACK"; WANT="$FALLBACK"; else log "将安装 $WANT（配置模板兼容 0.23–0.29，暂不自动升级到 0.30+）"; fi`)
	w(`fi`)
	w(`CUR="$(dpkg-query -W -f='${Version}' headscale 2>/dev/null || true)"`)
	w(`if [ "$CUR" = "$WANT" ]; then`)
	w(`  log "已安装 headscale $CUR，跳过下载"`)
	w(`else`)
	w(`  URL="https://github.com/juanfont/headscale/releases/download/v${WANT}/headscale_${WANT}_linux_${ARCH}.deb"`)
	w(`  TMP="$(mktemp -d)"; trap 'rm -rf "$TMP"' EXIT`)
	w(`  log "下载 $URL"`)
	w(`  curl -fL --retry 3 --max-time 300 -o "$TMP/headscale.deb" "$URL"`)
	w(`  log "安装 headscale ${WANT}（当前: ${CUR:-未安装}）..."`)
	w(`  apt-get install -y "$TMP/headscale.deb"`)
	w(`fi`)
	w(`headscale version || true`)
	w(``)

	// Config.
	w(`mkdir -p /etc/headscale /var/lib/headscale`)
	w(fmt.Sprintf(`NEW_CFG="$(printf '%%s' %s | base64 -d)"`, q(b64(o.RenderConfig()))))
	w(`rm -f "$CFG.bak-last"; if [ "$CFG_STATE" = managed ]; then cp -a "$CFG" "$CFG.bak-last"; fi`)
	w(`printf '%s\n' "$NEW_CFG" > "$CFG"`)
	w(`chmod 0644 "$CFG"`)
	w(`if id headscale >/dev/null 2>&1; then chown -R headscale:headscale /var/lib/headscale; fi`)
	w(`log "配置已写入 $CFG"`)
	w(`if ! headscale configtest; then if [ -f "$CFG.bak-last" ]; then mv -f "$CFG.bak-last" "$CFG"; echo "headscale 配置校验失败，已还原上一次的配置" >&2; else echo "headscale 配置校验失败，配置保留在 $CFG 供排查" >&2; fi; exit 1; fi`)
	w(``)

	if o.TLSMode == TLSBuiltin {
		w(`mkdir -p /etc/systemd/system/headscale.service.d`)
		w(`printf '[Service]\nAmbientCapabilities=CAP_NET_BIND_SERVICE\nCapabilityBoundingSet=CAP_NET_BIND_SERVICE CAP_CHOWN\n' > /etc/systemd/system/headscale.service.d/10-dashbord-bind.conf`)
		w(`systemctl daemon-reload`)
	} else {
		w(`rm -f /etc/systemd/system/headscale.service.d/10-dashbord-bind.conf && systemctl daemon-reload || true`)
	}

	w(`log "启动 headscale 服务..."`)
	w(`systemctl enable headscale >/dev/null 2>&1 || true`)
	w(`systemctl restart headscale || true`)
	w(`OK=0; for i in $(seq 1 30); do if headscale users list >/dev/null 2>&1; then OK=1; break; fi; sleep 1; done`)
	w(`if [ "$OK" != 1 ]; then echo "headscale 未能在 30 秒内就绪，最近日志：" >&2; journalctl -u headscale -n 30 --no-pager >&2 || true; exit 1; fi`)
	w(`log "headscale 服务已就绪"`)
	w(``)

	if o.TLSMode == TLSCaddy {
		site := "/etc/caddy/conf.d/headscale.caddy"
		w(`log "配置 Caddy 反向代理 ` + o.Domain + ` -> 127.0.0.1:` + strconv.Itoa(o.ListenPort) + `"`)
		w(`mkdir -p /etc/caddy/conf.d`)
		w(`if [ ! -f /etc/caddy/Caddyfile ]; then printf '# Managed by Dashbord\nimport /etc/caddy/conf.d/*.caddy\n' > /etc/caddy/Caddyfile; elif ! grep -q "import /etc/caddy/conf.d/\*.caddy" /etc/caddy/Caddyfile; then printf '\n# Managed by Dashbord\nimport /etc/caddy/conf.d/*.caddy\n' >> /etc/caddy/Caddyfile; fi`)
		w(`SITE=` + site)
		w(`if [ -f "$SITE" ]; then cp -f "$SITE" /tmp/dashbord-headscale-caddy.bak; else rm -f /tmp/dashbord-headscale-caddy.bak; fi`)
		w(fmt.Sprintf(`printf '%%s' %s | base64 -d > "$SITE"`, q(b64(o.RenderCaddySite()))))
		w(`restore_site() { if [ -f /tmp/dashbord-headscale-caddy.bak ]; then mv -f /tmp/dashbord-headscale-caddy.bak "$SITE"; else rm -f "$SITE"; fi; }`)
		w(`if ! caddy validate --config /etc/caddy/Caddyfile --adapter caddyfile; then restore_site; echo "Caddy 配置校验失败，已还原" >&2; exit 1; fi`)
		w(`systemctl enable caddy >/dev/null 2>&1 || true`)
		w(`if systemctl is-active --quiet caddy; then systemctl reload caddy; else systemctl start caddy; fi || { restore_site; journalctl -u caddy -n 15 --no-pager >&2 || true; echo "Caddy 重载失败，已还原" >&2; exit 1; }`)
		w(`rm -f /tmp/dashbord-headscale-caddy.bak`)
		w(`log "Caddy 已生效，证书将在首次访问时自动签发（需域名已解析到本机且 80/443 可达）"`)
		w(``)
	}

	if o.OpenFirewall {
		var ports []string
		switch o.TLSMode {
		case TLSNone:
			ports = append(ports, strconv.Itoa(o.ListenPort)+"/tcp")
		default:
			ports = append(ports, "80/tcp", "443/tcp")
		}
		if o.EmbeddedDERP {
			ports = append(ports, "3478/udp")
		}
		w(`if command -v ufw >/dev/null 2>&1 && ufw status 2>/dev/null | grep -q "Status: active"; then`)
		for _, p := range ports {
			w(`  ufw allow ` + p + ` >/dev/null && log "ufw 已放行 ` + p + `"`)
		}
		w(`else log "ufw 未启用，跳过防火墙配置（如使用云厂商安全组，请自行放行 ` + strings.Join(ports, ", ") + `）"; fi`)
		w(``)
	}

	if o.InitialUser != "" {
		w(fmt.Sprintf(`HS_USER=%s`, q(o.InitialUser)))
		w(`if headscale users list 2>/dev/null | grep -qw "$HS_USER"; then log "用户 $HS_USER 已存在"; else headscale users create "$HS_USER" && log "已创建用户 $HS_USER"; fi`)
		w(`UID_="$(headscale users list -o json 2>/dev/null | python3 -c 'import json,sys
n=sys.argv[1]
for u in json.load(sys.stdin) or []:
    if u.get("name")==n: print(u.get("id","")); break' "$HS_USER" 2>/dev/null || true)"`)
		w(`if [ -z "$UID_" ]; then UID_="$(headscale users list 2>/dev/null | awk -F'|' -v n="$HS_USER" '{id=$1; nm=$2; gsub(/[[:space:]]/,"",id); gsub(/[[:space:]]/,"",nm); if (nm==n && id ~ /^[0-9]+$/) {print id; exit}}' || true)"; fi`)
		w(fmt.Sprintf(`EXP=%s`, q(o.KeyExpiry)))
		w(`KEY=""`)
		w(`if [ -n "$UID_" ]; then KEY="$(headscale preauthkeys create --user "$UID_" --reusable --expiration "$EXP" 2>/dev/null | tail -n1 || true)"; fi`)
		w(`if [ -z "$KEY" ]; then KEY="$(headscale preauthkeys create --user "$HS_USER" --reusable --expiration "$EXP" 2>/dev/null | tail -n1 || true)"; fi`)
		w(`if [ -n "$KEY" ]; then log "已为 $HS_USER 生成可复用预授权密钥（有效期 $EXP）: $KEY"; else log "预授权密钥生成失败，可稍后在终端执行: headscale preauthkeys create --user <用户ID> --reusable"; KEY="<预授权密钥>"; fi`)
	} else {
		w(`KEY="<预授权密钥>"`)
	}
	w(``)
	w(`echo "========================================"`)
	w(`log "安装完成"`)
	w(`echo "控制服务器地址: ` + o.ServerURL() + `"`)
	w(`echo "客户端接入:     tailscale up --login-server ` + o.ServerURL() + ` --authkey $KEY"`)
	w(`echo "常用命令:       headscale users list / headscale nodes list / headscale preauthkeys create --user <ID> --reusable"`)
	if o.MagicDNS {
		w(`echo "MagicDNS:       <设备名>.` + o.BaseDomain + `"`)
	}
	w(`echo "========================================"`)
	return b.String()
}
