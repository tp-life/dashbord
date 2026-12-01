package frp

import (
	"fmt"
	"strconv"
	"strings"
)

// Remote install layout (Linux / systemd).
const (
	ConfDir        = "/etc/frp"
	FrpsConfig     = ConfDir + "/frps.toml"
	FrpcConfig     = ConfDir + "/frpc.toml"
	CaddySite      = "/etc/caddy/conf.d/frp.caddy"
	binDir         = "/usr/local/bin"
	managedMarker  = "# Managed by Dashbord"
	frpsUnitName   = "frps"
	frpcUnitName   = "frpc"
	releaseAPI     = "https://api.github.com/repos/fatedier/frp/releases/latest"
	releaseBaseURL = "https://github.com/fatedier/frp/releases/download"
)

type scriptWriter struct {
	b strings.Builder
	// darwin renders for macOS (launchd, BSD userland) instead of Linux (systemd, GNU userland).
	darwin bool
}

// b64d is the base64 decode command; --decode is understood by GNU, old Apple and new BSD base64.
func (s *scriptWriter) b64d() string {
	if s.darwin {
		return "base64 --decode"
	}
	return "base64 -d"
}

func (s *scriptWriter) w(line string)                { s.b.WriteString(line); s.b.WriteString("\n") }
func (s *scriptWriter) f(format string, args ...any) { s.w(fmt.Sprintf(format, args...)) }

// header: strict mode, logging, platform checks and $ARCH.
func (s *scriptWriter) header() {
	s.w(`set -euo pipefail`)
	s.w(`log() { echo "[frp] $*"; }`)
	s.w(`if ! command -v systemctl >/dev/null 2>&1; then echo "仅支持使用 systemd 的 Linux 机器" >&2; exit 1; fi`)
	s.w(`case "$(uname -m)" in x86_64|amd64) ARCH=amd64;; aarch64|arm64) ARCH=arm64;; armv7l|armv6l) ARCH=arm;; i386|i686) ARCH=386;; *) echo "不支持的 CPU 架构: $(uname -m)" >&2; exit 1;; esac`)
	s.w(`for c in curl tar; do if ! command -v $c >/dev/null 2>&1; then if command -v apt-get >/dev/null 2>&1; then DEBIAN_FRONTEND=noninteractive apt-get update -y && DEBIAN_FRONTEND=noninteractive apt-get install -y curl tar ca-certificates; elif command -v dnf >/dev/null 2>&1; then dnf install -y curl tar; else echo "缺少 $c，请先安装" >&2; exit 1; fi; fi; done`)
}

// installBinary resolves the version and installs /usr/local/bin/<bin> when it differs.
func (s *scriptWriter) installBinary(bin, version string) {
	s.f(`WANT=%s`, q(version))
	s.f(`FALLBACK=%s`, q(FallbackVersion))
	s.w(`if [ -n "${DASHBORD_PKG:-}" ]; then WANT="$DASHBORD_PKG_VER"; fi`)
	s.w(`if [ "$WANT" = "latest" ]; then`)
	s.f(`  WANT="$(curl -fsSL --max-time 20 %s 2>/dev/null | grep -o '"tag_name": *"v[0-9][^"]*"' | sed -E 's/.*"v([^"]+)"/\1/' | head -n1 || true)"`, q(releaseAPI))
	s.w(`  if [ -z "$WANT" ]; then log "无法查询最新版本，使用 $FALLBACK"; WANT="$FALLBACK"; fi`)
	s.w(`fi`)
	s.f(`BIN=%s/%s`, binDir, bin)
	s.w(`CUR="$("$BIN" --version 2>/dev/null || true)"`)
	s.w(`if [ "$CUR" = "$WANT" ]; then`)
	s.f(`  log "已安装 %s $CUR，跳过下载"`, bin)
	s.w(`else`)
	goos := "linux"
	if s.darwin {
		goos = "darwin"
	}
	s.f(`  PKG="frp_${WANT}_%s_${ARCH}"`, goos)
	s.f(`  URL="%s/v${WANT}/${PKG}.tar.gz"`, releaseBaseURL)
	s.w(`  TMP="$(mktemp -d)"; trap 'rm -rf "$TMP"' EXIT`)
	s.w(`  if [ -n "${DASHBORD_PKG:-}" ]; then`)
	s.w(`    log "使用 Dashbord 上传的安装包 ${PKG}.tar.gz"`)
	s.w(`    GOT=""`)
	s.w(`    if command -v sha256sum >/dev/null 2>&1; then GOT="$(sha256sum "$DASHBORD_PKG" | cut -d' ' -f1)"; elif command -v shasum >/dev/null 2>&1; then GOT="$(shasum -a 256 "$DASHBORD_PKG" | cut -d' ' -f1)"; fi`)
	s.w(`    if [ -n "$GOT" ] && [ "$GOT" != "$DASHBORD_PKG_SHA" ]; then echo "上传的安装包校验失败（SHA-256 不一致），已停止" >&2; exit 1; fi`)
	s.w(`    cp "$DASHBORD_PKG" "$TMP/frp.tgz"`)
	s.w(`  else`)
	s.w(`    log "下载 $URL"`)
	s.w(`    if ! curl -fL --retry 3 --connect-timeout 15 --max-time 300 -o "$TMP/frp.tgz" "$URL"; then`)
	s.w(`      echo "目标机器无法下载 frp 安装包（可能无法访问 GitHub）；可在安装弹窗把「安装包来源」改为「本机下载后上传」" >&2; exit 1`)
	s.w(`    fi`)
	s.w(`  fi`)
	s.w(`  tar -xzf "$TMP/frp.tgz" -C "$TMP"`)
	s.f(`  mkdir -p %s`, binDir)
	s.f(`  install -m 0755 "$TMP/$PKG/%s" "$BIN"`, bin)
	if s.darwin {
		s.w(`  xattr -c "$BIN" 2>/dev/null || true`)
	}
	s.f(`  log "已安装 %s ${WANT}（原版本: ${CUR:-未安装}）"`, bin)
	s.w(`fi`)
}

// preflight refuses to touch a config file or systemd unit that Dashbord did not write, unless
// overwrite is set, in which case both are backed up. It runs before anything is changed.
func (s *scriptWriter) preflight(bin, cfg string, overwrite bool) {
	s.w(`TS="$(date +%Y%m%d%H%M%S)"`)
	s.f(`CFG=%s; UNIT=/etc/systemd/system/%s.service`, cfg, bin)
	s.f(`FOREIGN_CFG=0; if [ -f "$CFG" ] && ! grep -q '^%s' "$CFG"; then FOREIGN_CFG=1; fi`, managedMarker)
	s.w(`FOREIGN_UNIT=0; if [ -f "$UNIT" ] && ! grep -qi 'managed by Dashbord' "$UNIT"; then FOREIGN_UNIT=1; fi`)
	if overwrite {
		s.w(`if [ "$FOREIGN_CFG" = 1 ]; then cp -a "$CFG" "$CFG.bak-$TS"; log "已备份原有配置到 $CFG.bak-$TS"; fi`)
		s.w(`if [ "$FOREIGN_UNIT" = 1 ]; then systemctl disable --now "$(basename "$UNIT")" >/dev/null 2>&1 || true; cp -a "$UNIT" "$UNIT.bak-dashbord-$TS"; log "已停止原有服务，服务文件备份为 $UNIT.bak-dashbord-$TS"; fi`)
	} else {
		s.w(`if [ "$FOREIGN_CFG" = 1 ]; then echo "检测到已存在非 Dashbord 管理的 $CFG，为避免覆盖已停止；如需替换请勾选「覆盖已有配置」（会先自动备份）" >&2; exit 1; fi`)
		s.w(`if [ "$FOREIGN_UNIT" = 1 ]; then echo "检测到已存在非 Dashbord 管理的 $UNIT，为避免覆盖已停止；如需替换请选择「替换」或勾选「覆盖已有配置」（会先自动备份）" >&2; exit 1; fi`)
	}
}

// writeConfig verifies and installs a config (preflight already dealt with a foreign one).
func (s *scriptWriter) writeConfig(bin, path, content string) {
	s.f(`mkdir -p %s && chmod 0755 %s`, ConfDir, ConfDir)
	s.f(`CFG=%s`, path)
	s.f(`printf '%%s' %s | %s > "$CFG.new"`, q(b64(content)), s.b64d())
	s.w(`chmod 0600 "$CFG.new"`)
	s.f(`if ! "$BIN" verify -c "$CFG.new"; then rm -f "$CFG.new"; echo "%s 配置校验失败" >&2; exit 1; fi`, bin)
	s.w(`mv -f "$CFG.new" "$CFG"`)
	s.w(`log "配置已写入 $CFG"`)
}

func (s *scriptWriter) unit(name, bin, cfg string) {
	unit := fmt.Sprintf("[Unit]\nDescription=%s (managed by Dashbord)\nAfter=network-online.target\nWants=network-online.target\n\n[Service]\nType=simple\nExecStart=%s/%s -c %s\nRestart=on-failure\nRestartSec=5\nLimitNOFILE=1048576\n\n[Install]\nWantedBy=multi-user.target\n", name, binDir, bin, cfg)
	s.f(`printf '%%s' %s | base64 -d > /etc/systemd/system/%s.service`, q(b64(unit)), name)
	s.w(`systemctl daemon-reload`)
	s.f(`systemctl enable %s >/dev/null 2>&1 || true`, name)
	s.f(`systemctl restart %s`, name)
}

// CurlAuth returns a shell pipeline prefix that hands basic-auth credentials to curl on stdin
// (printf is a shell builtin), so they never appear in the process list. user and pass must
// already be validated (no quotes or backslashes).
func CurlAuth(user, pass string) string {
	return fmt.Sprintf(`printf 'user = "%%s"\n' %s | curl -K - -fsS`, ShellSingleQuote(user+":"+pass))
}

// ShellSingleQuote quotes s for POSIX shells.
func ShellSingleQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

func (s *scriptWriter) waitAPI(name string, port int, user, pass, path string) {
	s.f(`OK=0; for i in $(seq 1 20); do if %s --max-time 2 http://127.0.0.1:%d%s >/dev/null 2>&1; then OK=1; break; fi; sleep 1; done`,
		CurlAuth(user, pass), port, path)
	logs := fmt.Sprintf("journalctl -u %s -n 30 --no-pager", name)
	if s.darwin {
		logs = "tail -n 30 " + darwinLogPath(name)
	}
	s.f(`if [ "$OK" != 1 ]; then echo "%s 未能在 20 秒内就绪，最近日志：" >&2; %s >&2 || true; exit 1; fi`, name, logs)
	s.f(`log "%s 已就绪"`, name)
}

func (s *scriptWriter) firewall(ports []string) {
	if len(ports) == 0 {
		return
	}
	s.w(`if command -v ufw >/dev/null 2>&1 && ufw status 2>/dev/null | grep -q "Status: active"; then`)
	for _, p := range ports {
		s.f(`  ufw allow %s >/dev/null && log "ufw 已放行 %s"`, p, p)
	}
	s.f(`else log "ufw 未启用，跳过防火墙配置（如使用云厂商安全组，请自行放行 %s）"; fi`, strings.Join(ports, ", "))
}

// caddyApply writes the frp Caddy site, validates and reloads Caddy, restoring the old file on failure.
func (s *scriptWriter) caddyApply(site string) {
	s.w(`if ! command -v caddy >/dev/null 2>&1; then echo "未安装 Caddy，无法为 HTTP 隧道提供 HTTPS" >&2; exit 1; fi`)
	s.w(`mkdir -p /etc/caddy/conf.d`)
	s.w(`if [ ! -f /etc/caddy/Caddyfile ]; then printf '# Managed by Dashbord\nimport /etc/caddy/conf.d/*.caddy\n' > /etc/caddy/Caddyfile; elif ! grep -q "import /etc/caddy/conf.d/\*.caddy" /etc/caddy/Caddyfile; then printf '\n# Managed by Dashbord\nimport /etc/caddy/conf.d/*.caddy\n' >> /etc/caddy/Caddyfile; fi`)
	s.f(`SITE=%s`, CaddySite)
	s.w(`BAK="$(mktemp)"; if [ -f "$SITE" ]; then cp -f "$SITE" "$BAK"; else : > "$BAK"; fi`)
	s.f(`printf '%%s' %s | base64 -d > "$SITE"`, q(b64(site)))
	s.w(`restore_site() { cp -f "$BAK" "$SITE"; }`)
	s.w(`if ! caddy validate --config /etc/caddy/Caddyfile --adapter caddyfile >/dev/null 2>&1; then restore_site; caddy validate --config /etc/caddy/Caddyfile --adapter caddyfile >&2 || true; echo "Caddy 配置校验失败，已还原" >&2; exit 1; fi`)
	s.w(`systemctl enable caddy >/dev/null 2>&1 || true`)
	// A Caddy started by hand (`caddy start` / `caddy run`) is not the systemd unit: starting the
	// unit then fails on the busy admin port and 80/443. Reload whichever instance is running.
	s.w(`CADDY_FAIL=""`)
	s.w(`if systemctl is-active --quiet caddy; then`)
	s.w(`  systemctl reload caddy || CADDY_FAIL=systemd`)
	s.w(`elif caddy reload --config /etc/caddy/Caddyfile --adapter caddyfile >/dev/null 2>&1; then`)
	s.w(`  log "Caddy 不是由 systemd 管理（手动 caddy start/run 启动），已通过 caddy reload 热加载"`)
	s.w(`else`)
	s.w(`  systemctl start caddy || CADDY_FAIL=systemd`)
	s.w(`fi`)
	s.w(`if [ -n "$CADDY_FAIL" ]; then`)
	s.w(`  restore_site`)
	s.w(`  journalctl -u caddy -n 15 --no-pager >&2 || true`)
	s.w(`  if command -v ss >/dev/null 2>&1; then ss -ltnp 2>/dev/null | grep -E ':(80|443|2019) ' >&2 || true; fi`)
	s.w(`  echo "Caddy 重载失败，已还原（若 80/443/2019 被其他程序占用，请先停止它或改用 systemctl 管理 Caddy）" >&2; exit 1`)
	s.w(`fi`)
	s.w(`rm -f "$BAK"`)
	s.w(`log "Caddy 已更新，将自动申请 HTTPS 证书（需泛解析已生效且 80/443 可达）"`)
}

// RenderServerInstallScript renders the idempotent sudo script that installs frps.
// When SubdomainHost is set the caller must make sure Caddy is installed first.
func (o *ServerOptions) RenderServerInstallScript() string {
	var s scriptWriter
	s.header()
	s.w(`port_owner() { ss -Htlnp "sport = :$1" 2>/dev/null | grep -o 'users:(("[^"]*"' | head -n1 | sed 's/users:(("//;s/"$//' || true; }`)
	for _, p := range o.listenPorts() {
		s.f(`OWNER="$(port_owner %d)"; if [ -n "$OWNER" ] && [ "$OWNER" != "frps" ]; then echo "%s %d 已被 $OWNER 占用，请在表单中换一个端口" >&2; exit 1; fi`, p.port, p.label, p.port)
	}
	s.preflight("frps", FrpsConfig, o.Overwrite)
	s.installBinary("frps", o.Version)
	s.writeConfig("frps", FrpsConfig, o.RenderConfig())
	s.unit(frpsUnitName, "frps", FrpsConfig)
	s.waitAPI("frps", o.DashboardPort, o.DashboardUser, o.DashboardPass, "/api/serverinfo")
	if o.SubdomainHost != "" {
		// Start with an empty site; tunnels add their subdomains later.
		s.w(`if [ ! -f ` + CaddySite + ` ]; then`)
		s.caddyApply(RenderCaddySite(o.SubdomainHost, nil, o.VhostHTTPPort))
		s.w(`fi`)
	}
	if o.OpenFirewall {
		s.firewall(o.firewallPorts())
	}
	s.w(`echo "__FRP_VERSION__=$("$BIN" --version)"`)
	return s.b.String()
}

// RenderServerApplyScript replaces the managed frps.toml with o's config and restarts frps,
// restoring the previous file (and restarting again) when verification or startup fails.
func (o *ServerOptions) RenderServerApplyScript() string {
	var s scriptWriter
	s.w(`set -euo pipefail`)
	s.w(`log() { echo "[frp] $*"; }`)
	s.f(`BIN=%s/frps; CFG=%s`, binDir, FrpsConfig)
	s.f(`if [ -f "$CFG" ] && ! grep -q '^%s' "$CFG"; then echo "$CFG 不是 Dashbord 生成的，已停止" >&2; exit 1; fi`, managedMarker)
	s.w(`port_owner() { ss -Htlnp "sport = :$1" 2>/dev/null | grep -o 'users:(("[^"]*"' | head -n1 | sed 's/users:(("//;s/"$//' || true; }`)
	for _, p := range o.listenPorts() {
		s.f(`OWNER="$(port_owner %d)"; if [ -n "$OWNER" ] && [ "$OWNER" != "frps" ]; then echo "%s %d 已被 $OWNER 占用，请在表单中换一个端口" >&2; exit 1; fi`, p.port, p.label, p.port)
	}
	s.f(`printf '%%s' %s | base64 -d > "$CFG.new"`, q(b64(o.RenderConfig())))
	s.w(`chmod 0600 "$CFG.new"`)
	s.w(`if ! "$BIN" verify -c "$CFG.new" >&2; then rm -f "$CFG.new"; echo "frps 配置校验失败，未做改动" >&2; exit 1; fi`)
	s.w(`cp -a "$CFG" "$CFG.bak-last"`)
	s.w(`mv -f "$CFG.new" "$CFG"`)
	s.w(`log "配置已写入，重启 frps..."`)
	s.w(`restore() { mv -f "$CFG.bak-last" "$CFG"; systemctl restart frps || true; }`)
	s.w(`systemctl restart frps || { restore; echo "frps 重启失败，已还原上一份配置" >&2; exit 1; }`)
	s.f(`OK=0; for i in $(seq 1 20); do if %s --max-time 2 http://127.0.0.1:%d/api/serverinfo >/dev/null 2>&1; then OK=1; break; fi; sleep 1; done`,
		CurlAuth(o.DashboardUser, o.DashboardPass), o.DashboardPort)
	s.w(`if [ "$OK" != 1 ]; then journalctl -u frps -n 20 --no-pager >&2 || true; restore; echo "frps 20 秒内未就绪，已还原上一份配置" >&2; exit 1; fi`)
	s.w(`rm -f "$CFG.bak-last"`)
	s.w(`log "frps 已按新配置运行"`)
	if o.OpenFirewall {
		s.firewall(o.firewallPorts())
	}
	return s.b.String()
}

type labeledPort struct {
	port  int
	label string
}

// listenPorts are the TCP ports frps will listen on (the vhost port only with HTTP subdomains).
func (o *ServerOptions) listenPorts() []labeledPort {
	ports := []labeledPort{{o.BindPort, "监听端口（bindPort）"}, {o.DashboardPort, "管理 API 端口"}}
	if o.VhostHTTPPort > 0 {
		ports = append(ports, labeledPort{o.VhostHTTPPort, "HTTP 虚拟主机端口（vhostHTTPPort）"})
	}
	return ports
}

func (o *ServerOptions) firewallPorts() []string {
	fw := []string{strconv.Itoa(o.BindPort) + "/tcp"}
	if o.KCPBindPort > 0 {
		fw = append(fw, strconv.Itoa(o.KCPBindPort)+"/udp")
	}
	if o.QUICBindPort > 0 {
		fw = append(fw, strconv.Itoa(o.QUICBindPort)+"/udp")
	}
	if r, _ := ParsePortRange(o.AllowPorts); r != nil {
		rng := fmt.Sprintf("%d:%d", r.Start, r.End)
		if r.Start == r.End {
			rng = strconv.Itoa(r.Start)
		}
		fw = append(fw, rng+"/tcp", rng+"/udp")
	}
	if o.SubdomainHost != "" {
		fw = append(fw, "80/tcp", "443/tcp")
	}
	return fw
}

// RenderClientInstallScript renders the sudo script that installs frpc on a remote host: a systemd
// service on Linux, a LaunchDaemon on macOS (darwin).
func (o *ClientOptions) RenderClientInstallScript(version string, overwrite, darwin bool) string {
	s := scriptWriter{darwin: darwin}
	if darwin {
		s.darwinHeader()
		s.darwinPreflight("frpc", FrpcConfig, overwrite)
	} else {
		s.header()
		s.preflight("frpc", FrpcConfig, overwrite)
	}
	s.installBinary("frpc", version)
	s.writeConfig("frpc", FrpcConfig, o.RenderConfig())
	if darwin {
		s.launchdDaemon("frpc", FrpcConfig)
	} else {
		s.unit(frpcUnitName, "frpc", FrpcConfig)
	}
	s.waitAPI("frpc", o.AdminPort, o.AdminUser, o.AdminPass, "/api/status")
	s.w(`echo "__FRP_VERSION__=$("$BIN" --version)"`)
	return s.b.String()
}

// RenderClientApplyScript renders the sudo script that replaces a remote frpc.toml and hot-reloads
// it through the admin API, restoring the previous config when verification or reload fails.
func (o *ClientOptions) RenderClientApplyScript(darwin bool) string {
	s := scriptWriter{darwin: darwin}
	running, restart := `systemctl is-active --quiet frpc`, `systemctl restart frpc`
	if darwin {
		running = fmt.Sprintf(`launchctl print system/%s 2>/dev/null | grep -q 'state = running'`, LaunchdLabel("frpc"))
		restart = "launchctl kickstart -k system/" + LaunchdLabel("frpc")
	}
	s.w(`set -euo pipefail`)
	s.f(`BIN=%s/frpc; CFG=%s`, binDir, FrpcConfig)
	s.f(`printf '%%s' %s | %s > "$CFG.new"`, q(b64(o.RenderConfig())), s.b64d())
	s.w(`chmod 0600 "$CFG.new"`)
	s.w(`if ! "$BIN" verify -c "$CFG.new" >&2; then rm -f "$CFG.new"; echo "frpc 配置校验失败" >&2; exit 1; fi`)
	s.w(`cp -a "$CFG" "$CFG.bak-last" 2>/dev/null || true`)
	s.w(`mv -f "$CFG.new" "$CFG"`)
	s.w(`if ! ` + running + `; then rm -f "$CFG.bak-last"; echo "frpc 未在运行，配置已保存，启动后生效"; exit 0; fi`)
	reload := fmt.Sprintf(`%s --max-time 10 http://127.0.0.1:%d/api/reload`, CurlAuth(o.AdminUser, o.AdminPass), o.AdminPort)
	s.f(`if ! OUT="$(%s 2>&1)"; then`, reload)
	s.w(`  if [ -f "$CFG.bak-last" ]; then mv -f "$CFG.bak-last" "$CFG"; ` + reload + ` >/dev/null 2>&1 || ` + restart + ` || true; fi`)
	s.w(`  echo "frpc 热加载失败，已还原上一份配置: $OUT" >&2; exit 1`)
	s.w(`fi`)
	s.w(`rm -f "$CFG.bak-last"`)
	s.w(`echo "frpc 配置已热加载"`)
	return s.b.String()
}

// RenderClientRestartScript replaces a remote frpc.toml and restarts frpc (needed when server,
// auth, user, webServer, transport or log settings change), restoring the old file on failure.
func (o *ClientOptions) RenderClientRestartScript(darwin bool) string {
	s := scriptWriter{darwin: darwin}
	running, restart, logs := `systemctl is-active --quiet frpc`, `systemctl restart frpc`, `journalctl -u frpc -n 20 --no-pager`
	if darwin {
		running = fmt.Sprintf(`launchctl print system/%s 2>/dev/null | grep -q 'state = running'`, LaunchdLabel("frpc"))
		restart = "launchctl kickstart -k system/" + LaunchdLabel("frpc")
		logs = "tail -n 20 " + darwinLogPath("frpc")
	}
	s.w(`set -euo pipefail`)
	s.f(`BIN=%s/frpc; CFG=%s`, binDir, FrpcConfig)
	s.f(`printf '%%s' %s | %s > "$CFG.new"`, q(b64(o.RenderConfig())), s.b64d())
	s.w(`chmod 0600 "$CFG.new"`)
	s.w(`if ! "$BIN" verify -c "$CFG.new" >&2; then rm -f "$CFG.new"; echo "frpc 配置校验失败" >&2; exit 1; fi`)
	s.w(`cp -a "$CFG" "$CFG.bak-last" 2>/dev/null || true`)
	s.w(`mv -f "$CFG.new" "$CFG"`)
	s.w(`if ! ` + running + `; then rm -f "$CFG.bak-last"; echo "frpc 未在运行，配置已保存，启动后生效"; exit 0; fi`)
	s.w(`restore() { if [ -f "$CFG.bak-last" ]; then mv -f "$CFG.bak-last" "$CFG"; ` + restart + ` || true; fi; }`)
	s.w(restart + ` || { restore; echo "frpc 重启失败，已还原上一份配置" >&2; exit 1; }`)
	s.f(`OK=0; for i in $(seq 1 20); do if %s --max-time 2 http://127.0.0.1:%d/api/status >/dev/null 2>&1; then OK=1; break; fi; sleep 1; done`,
		CurlAuth(o.AdminUser, o.AdminPass), o.AdminPort)
	s.w(`if [ "$OK" != 1 ]; then ` + logs + ` >&2 || true; restore; echo "frpc 20 秒内未就绪，已还原上一份配置" >&2; exit 1; fi`)
	s.w(`rm -f "$CFG.bak-last"`)
	s.w(`echo "frpc 配置已应用并重启"`)
	return s.b.String()
}

// RenderCaddyApplyScript renders the sudo script that refreshes the frps host's HTTP tunnel site.
func RenderCaddyApplyScript(site string) string {
	var s scriptWriter
	s.w(`set -euo pipefail`)
	s.w(`log() { echo "[frp] $*"; }`)
	s.caddyApply(site)
	return s.b.String()
}

// RenderUninstallScript stops and removes a remote frps or frpc ("frps" | "frpc"); configs are kept as .removed.
// darwin selects the macOS (LaunchDaemon) layout, which only frpc supports.
func RenderUninstallScript(bin string, darwin bool) string {
	if bin != "frps" && bin != "frpc" {
		return "exit 1\n"
	}
	if darwin {
		return renderDarwinUninstallScript(bin)
	}
	cfg := FrpsConfig
	if bin == "frpc" {
		cfg = FrpcConfig
	}
	var s scriptWriter
	s.w(`set -u`)
	s.f(`UNIT=/etc/systemd/system/%s.service`, bin)
	s.f(`if [ -f "$UNIT" ] && ! grep -qi 'managed by Dashbord' "$UNIT"; then echo "$UNIT 不是 Dashbord 安装的，未做改动" >&2; exit 1; fi`)
	s.f(`systemctl disable --now %s >/dev/null 2>&1 || true`, bin)
	s.w(`rm -f "$UNIT" && systemctl daemon-reload || true`)
	s.f(`[ -f %s ] && grep -q '^%s' %s && mv -f %s %s.removed || true`, cfg, managedMarker, cfg, cfg, cfg)
	if bin == "frps" {
		s.f(`if [ -f %s ]; then rm -f %s; command -v caddy >/dev/null 2>&1 && systemctl reload caddy >/dev/null 2>&1 || true; fi`, CaddySite, CaddySite)
	}
	s.f(`rm -f %s/%s`, binDir, bin)
	s.f(`echo "%s 已卸载（配置保留为 %s.removed）"`, bin, cfg)
	return s.b.String()
}
