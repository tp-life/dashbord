package frp

import (
	"fmt"
	"html"
	"strings"

	"github.com/tp-life/dashbord/modules/hostkit/model"
)

// macOS remote layout: the same binary and config paths as on Linux (/usr/local/bin, /etc/frp,
// which macOS resolves to /private/etc/frp), run by a system LaunchDaemon instead of systemd.
// launchd has no journal, so stdout/stderr go to a log file.

// LaunchdLabel is the LaunchDaemon label Dashbord uses for bin on macOS hosts.
func LaunchdLabel(bin string) string { return "com.dashbord." + bin }

// LaunchdPlist is the LaunchDaemon file Dashbord writes for bin on macOS hosts.
func LaunchdPlist(bin string) string { return "/Library/LaunchDaemons/" + LaunchdLabel(bin) + ".plist" }

func darwinLogPath(bin string) string { return "/var/log/dashbord/" + bin + ".log" }

// HostRunner is an SSH connection that knows its host (sshkit.Client).
type HostRunner interface {
	Host() *model.Host
	Run(cmd string) (string, error)
}

// IsDarwinHost reports whether the connected host runs macOS, asking it when the host was never probed.
func IsDarwinHost(c HostRunner) bool {
	if h := c.Host(); h != nil && h.OSFamily != "" {
		return h.IsDarwin()
	}
	out, _ := c.Run("uname -s")
	return strings.TrimSpace(out) == "Darwin"
}

// darwinHeader: strict mode, logging, platform checks and $ARCH for macOS (bash 3.2).
func (s *scriptWriter) darwinHeader() {
	s.w(`set -euo pipefail`)
	s.w(`log() { echo "[frp] $*"; }`)
	s.w(`if [ "$(uname -s)" != Darwin ] || ! command -v launchctl >/dev/null 2>&1; then echo "这台机器不是 macOS，请刷新机器信息后重试" >&2; exit 1; fi`)
	s.w(`case "$(uname -m)" in x86_64|amd64) ARCH=amd64;; arm64|aarch64) ARCH=arm64;; *) echo "不支持的 CPU 架构: $(uname -m)" >&2; exit 1;; esac`)
	s.w(`for c in curl tar; do if ! command -v $c >/dev/null 2>&1; then echo "缺少 $c，请先安装" >&2; exit 1; fi; done`)
}

// darwinPreflight is preflight for macOS: the LaunchDaemon plist takes the place of the systemd unit.
func (s *scriptWriter) darwinPreflight(bin, cfg string, overwrite bool) {
	label := LaunchdLabel(bin)
	s.w(`TS="$(date +%Y%m%d%H%M%S)"`)
	s.f(`CFG=%s; UNIT=%s`, cfg, LaunchdPlist(bin))
	s.f(`FOREIGN_CFG=0; if [ -f "$CFG" ] && ! grep -q '^%s' "$CFG"; then FOREIGN_CFG=1; fi`, managedMarker)
	s.w(`FOREIGN_UNIT=0; if [ -f "$UNIT" ] && ! grep -qi 'managed by Dashbord' "$UNIT"; then FOREIGN_UNIT=1; fi`)
	if overwrite {
		s.w(`if [ "$FOREIGN_CFG" = 1 ]; then cp -p "$CFG" "$CFG.bak-$TS"; log "已备份原有配置到 $CFG.bak-$TS"; fi`)
		s.f(`if [ "$FOREIGN_UNIT" = 1 ]; then launchctl bootout system/%s >/dev/null 2>&1 || true; mv -f "$UNIT" "$UNIT.bak-dashbord-$TS"; log "已停止原有服务，服务文件备份为 $UNIT.bak-dashbord-$TS"; fi`, label)
	} else {
		s.w(`if [ "$FOREIGN_CFG" = 1 ]; then echo "检测到已存在非 Dashbord 管理的 $CFG，为避免覆盖已停止；如需替换请勾选「覆盖已有配置」（会先自动备份）" >&2; exit 1; fi`)
		s.w(`if [ "$FOREIGN_UNIT" = 1 ]; then echo "检测到已存在非 Dashbord 管理的 $UNIT，为避免覆盖已停止；如需替换请选择「替换」或勾选「覆盖已有配置」（会先自动备份）" >&2; exit 1; fi`)
	}
}

// launchdBootstrap loads the plist into the system domain, retrying while a previous bootout is
// still tearing the job down ("Bootstrap failed: 5").
func launchdBootstrap(bin string) string {
	label, plist := "system/"+LaunchdLabel(bin), LaunchdPlist(bin)
	return fmt.Sprintf(`{ for __i in 1 2 3 4 5; do launchctl bootstrap system %s 2>/dev/null && break; sleep 1; done; launchctl print %s >/dev/null 2>&1 || launchctl bootstrap system %s; }`, plist, label, plist)
}

// launchdDaemon writes bin's LaunchDaemon (started at boot, kept alive) and (re)starts it.
func (s *scriptWriter) launchdDaemon(bin, cfg string) {
	x := html.EscapeString
	logPath := darwinLogPath(bin)
	plist := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!-- %s (managed by Dashbord) -->
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key><string>%s</string>
  <key>ProgramArguments</key>
  <array><string>%s</string><string>-c</string><string>%s</string></array>
  <key>RunAtLoad</key><true/>
  <key>KeepAlive</key><true/>
  <key>ThrottleInterval</key><integer>5</integer>
  <key>SoftResourceLimits</key><dict><key>NumberOfFiles</key><integer>65535</integer></dict>
  <key>StandardOutPath</key><string>%s</string>
  <key>StandardErrorPath</key><string>%s</string>
</dict>
</plist>
`, bin, x(LaunchdLabel(bin)), x(binDir+"/"+bin), x(cfg), x(logPath), x(logPath))
	label := "system/" + LaunchdLabel(bin)
	s.w(`mkdir -p /var/log/dashbord`)
	s.f(`printf '%%s' %s | %s > %s`, q(b64(plist)), s.b64d(), LaunchdPlist(bin))
	s.f(`chown root:wheel %s && chmod 0644 %s`, LaunchdPlist(bin), LaunchdPlist(bin))
	s.f(`launchctl bootout %s >/dev/null 2>&1 || true`, label)
	s.f(`launchctl enable %s`, label)
	s.w(launchdBootstrap(bin))
	s.f(`launchctl kickstart -k %s`, label)
	s.f(`log "已注册 LaunchDaemon %s（开机自启，日志 %s）"`, LaunchdLabel(bin), logPath)
}

func renderDarwinUninstallScript(bin string) string {
	if bin != "frpc" {
		return "echo \"macOS 上不支持 " + bin + "\" >&2\nexit 1\n"
	}
	var s scriptWriter
	s.w(`set -u`)
	s.f(`UNIT=%s`, LaunchdPlist(bin))
	s.w(`if [ -f "$UNIT" ] && ! grep -qi 'managed by Dashbord' "$UNIT"; then echo "$UNIT 不是 Dashbord 安装的，未做改动" >&2; exit 1; fi`)
	s.f(`launchctl bootout system/%s >/dev/null 2>&1 || true`, LaunchdLabel(bin))
	s.w(`rm -f "$UNIT"`)
	s.f(`[ -f %s ] && grep -q '^%s' %s && mv -f %s %s.removed || true`, FrpcConfig, managedMarker, FrpcConfig, FrpcConfig, FrpcConfig)
	s.f(`rm -f %s/%s`, binDir, bin)
	s.f(`echo "%s 已卸载（配置保留为 %s.removed，日志 %s）"`, bin, FrpcConfig, darwinLogPath(bin))
	return s.b.String()
}

// ClientStateCmd prints active | failed | inactive for the remote frpc service (no root needed).
func ClientStateCmd(darwin bool) string {
	if !darwin {
		return "systemctl is-active frpc 2>/dev/null || true"
	}
	return fmt.Sprintf(`O="$(launchctl print system/%s 2>/dev/null)"; if echo "$O" | grep -q 'state = running'; then echo active; elif echo "$O" | grep -Eq 'last exit code = (-|[1-9])'; then echo failed; else echo inactive; fi`, LaunchdLabel("frpc"))
}

// ClientControlScript is the root script for start | stop | restart of the remote frpc service.
func ClientControlScript(action string, darwin bool) (string, error) {
	switch action {
	case "start", "stop", "restart":
	default:
		return "", fmt.Errorf("不支持的操作: %s", action)
	}
	if !darwin {
		return "systemctl " + action + " frpc", nil
	}
	label := "system/" + LaunchdLabel("frpc")
	missing := fmt.Sprintf("[ -f %s ] || { echo '未找到 frpc 的 LaunchDaemon，请重新安装' >&2; exit 1; }\n", LaunchdPlist("frpc"))
	ensure := fmt.Sprintf("launchctl print %s >/dev/null 2>&1 || %s\n", label, launchdBootstrap("frpc"))
	switch action {
	case "start":
		return "set -e\n" + missing + ensure + "launchctl kickstart " + label + "\n", nil
	case "restart":
		return "set -e\n" + missing + ensure + "launchctl kickstart -k " + label + "\n", nil
	}
	// Unloading is the only way to keep a KeepAlive job down; it comes back at boot, like
	// `systemctl stop` on an enabled unit.
	return "launchctl bootout " + label + " 2>/dev/null || true\n", nil
}
