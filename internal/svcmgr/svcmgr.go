// Package svcmgr installs and drives the long-running process of a "service" deployment (process_mode
// "systemd") on whatever init system the target host uses: systemd on Linux, launchd on macOS.
// It also hides the same difference for the host-wide Caddy daemon.
package svcmgr

import (
	"fmt"
	"html"
	"path"
	"regexp"
	"strconv"
	"strings"

	"dashbord/internal/sshkit"
	"dashbord/internal/store"
)

// Kind returns the init system name shown in logs for a host.
func Kind(h *store.Host) string {
	if h.IsDarwin() {
		return "launchd"
	}
	return "systemd"
}

// LaunchdLabel is the launchd job label for a deployment service.
func LaunchdLabel(serviceName string) string { return "com.dashbord." + serviceName }

func launchdPlistPath(serviceName string) string {
	return "/Library/LaunchDaemons/" + LaunchdLabel(serviceName) + ".plist"
}

// LaunchdLogPath is where a launchd-managed service writes stdout/stderr (launchd has no journal).
func LaunchdLogPath(serviceName string) string { return "/var/log/dashbord/" + serviceName + ".log" }

func launchdWrapperPath(dep *store.Deployment) string {
	return path.Join(dep.RemoteDir, "shared", ".dashbord-launchd.sh")
}

// envFileLoader defines a bash (3.2+, as shipped with macOS) function that exports KEY=VALUE lines
// read from stdin the way systemd's EnvironmentFile= does, so one shared/.env means the same on Linux
// and macOS: blank lines and lines starting with # or ; are skipped, whitespace around the key and
// value is trimmed, and a value wrapped in "..." or '...' loses its quotes ("..." also unescapes
// \" and \\). Nothing is evaluated by the shell.
const envFileLoader = `__dashbord_load_env() {
  local __l __k __v
  while IFS= read -r __l || [ -n "$__l" ]; do
    __l=${__l%$'\r'}
    __l=${__l#"${__l%%[![:space:]]*}"}
    case "$__l" in ''|'#'*|';'*) continue ;; *=*) ;; *) continue ;; esac
    __k=${__l%%=*}
    __k=${__k%"${__k##*[![:space:]]}"}
    case "$__k" in ''|[0-9]*|*[!A-Za-z0-9_]*) continue ;; esac
    __v=${__l#*=}
    __v=${__v#"${__v%%[![:space:]]*}"}
    __v=${__v%"${__v##*[![:space:]]}"}
    case "$__v" in
      \"*\") __v=${__v:1:${#__v}-2}; __v=${__v//\\\"/\"}; __v=${__v//\\\\/\\} ;;
      \'*\') __v=${__v:1:${#__v}-2} ;;
    esac
    export "$__k=$__v"
  done
}
`

func runUserOf(client *sshkit.Client, dep *store.Deployment) string {
	if u := strings.TrimSpace(dep.RunUser); u != "" {
		return u
	}
	return client.Host().Username
}

// Install writes the unit / LaunchDaemon for dep, applies its auto-start setting and (re)starts it.
func Install(client *sshkit.Client, dep *store.Deployment, emit func(format string, args ...any)) error {
	execStart := strings.TrimSpace(dep.ExecStart)
	if execStart == "" {
		return fmt.Errorf("系统服务模式必须填写启动命令 (exec_start)")
	}
	if client.Host().IsDarwin() {
		return installLaunchd(client, dep, execStart, emit)
	}
	return installSystemd(client, dep, execStart, emit)
}

func installSystemd(client *sshkit.Client, dep *store.Deployment, execStart string, emit func(format string, args ...any)) error {
	workDir := path.Join(dep.RemoteDir, "current")
	// systemd requires an absolute path for ExecStart; wrap relative commands cleanly via /bin/bash -lc
	if !strings.HasPrefix(execStart, "/") {
		execStart = fmt.Sprintf("/bin/bash -lc %s", quoteForSystemd(execStart))
	}
	unit := fmt.Sprintf(`[Unit]
Description=%s (Managed by Dashbord)
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
User=%s
WorkingDirectory=%s
EnvironmentFile=-%s/shared/.env
ExecStart=%s
Restart=always
RestartSec=3
LimitNOFILE=65535

[Install]
WantedBy=multi-user.target
`, dep.ProjectName, runUserOf(client, dep), workDir, dep.RemoteDir, execStart)

	unitPath := fmt.Sprintf("/etc/systemd/system/%s.service", dep.ServiceName)
	emit("生成并更新 systemd 服务单元 %s (开机自启=%v)...", unitPath, dep.AutoStart)
	if err := client.WriteRemoteFileSudo(unitPath, unit, "0644"); err != nil {
		return err
	}
	enableCmd := "systemctl disable " + sshkit.ShellQuote(dep.ServiceName) + " >/dev/null 2>&1 || true"
	if dep.AutoStart {
		enableCmd = "systemctl enable " + sshkit.ShellQuote(dep.ServiceName)
	}
	script := fmt.Sprintf("set -e\nsystemctl daemon-reload\n%s\nsystemctl restart %s\n",
		enableCmd, sshkit.ShellQuote(dep.ServiceName))
	if out, err := client.RunSudo(script); err != nil {
		return fmt.Errorf("启动 systemd 服务失败: %w (%s)", err, strings.TrimSpace(out))
	}
	emit("服务 %s 已重启并注册 systemd 守护", dep.ServiceName)
	return nil
}

// launchdKeepAlive mirrors systemd's enabled/disabled: an auto-start job starts at boot and is always kept
// alive; otherwise it only starts when asked and is restarted only after a crash.
func launchdKeepAlive(autoStart bool) string {
	if autoStart {
		return "<key>RunAtLoad</key><true/>\n  <key>KeepAlive</key><true/>"
	}
	return "<key>RunAtLoad</key><false/>\n  <key>KeepAlive</key><dict><key>SuccessfulExit</key><false/></dict>"
}

func installLaunchd(client *sshkit.Client, dep *store.Deployment, execStart string, emit func(format string, args ...any)) error {
	runUser := runUserOf(client, dep)
	workDir := path.Join(dep.RemoteDir, "current")
	envPath := path.Join(dep.RemoteDir, "shared", ".env")
	wrapper := launchdWrapperPath(dep)
	logPath := LaunchdLogPath(dep.ServiceName)
	label := LaunchdLabel(dep.ServiceName)
	plistPath := launchdPlistPath(dep.ServiceName)

	execLine := "exec " + execStart
	if !strings.HasPrefix(execStart, "/") {
		execLine = "exec /bin/bash -lc " + sshkit.ShellQuote(execStart)
	}
	// launchd has no EnvironmentFile: the wrapper loads shared/.env (no shell evaluation, parsed like
	// systemd's EnvironmentFile) before exec'ing the real command.
	wrapperBody := fmt.Sprintf(`#!/bin/bash
# Managed by Dashbord: launchd entrypoint for %s
export PATH="/opt/homebrew/bin:/opt/homebrew/sbin:/usr/local/bin:/usr/local/sbin:/usr/bin:/bin:/usr/sbin:/sbin"
cd %s || exit 1
`, dep.ServiceName, sshkit.ShellQuote(workDir)) +
		envFileLoader + "if [ -r " + sshkit.ShellQuote(envPath) + " ]; then __dashbord_load_env < " + sshkit.ShellQuote(envPath) + "; fi\n" +
		"unset -f __dashbord_load_env\n" + execLine + "\n"

	x := html.EscapeString
	plist := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key><string>%s</string>
  <key>ProgramArguments</key>
  <array><string>/bin/bash</string><string>%s</string></array>
  <key>UserName</key><string>%s</string>
  <key>WorkingDirectory</key><string>%s</string>
  %s
  <key>ThrottleInterval</key><integer>3</integer>
  <key>SoftResourceLimits</key><dict><key>NumberOfFiles</key><integer>65535</integer></dict>
  <key>StandardOutPath</key><string>%s</string>
  <key>StandardErrorPath</key><string>%s</string>
</dict>
</plist>
`, x(label), x(wrapper), x(runUser), x(workDir), launchdKeepAlive(dep.AutoStart), x(logPath), x(logPath))

	emit("生成并更新 launchd 守护 %s (开机自启=%v)...", plistPath, dep.AutoStart)
	if err := client.WriteRemoteFileSudo(wrapper, wrapperBody, "0755"); err != nil {
		return err
	}
	if err := client.WriteRemoteFileSudo(plistPath, plist, "0644"); err != nil {
		return err
	}
	qUser, qLog, qLabel := sshkit.ShellQuote(runUser), sshkit.ShellQuote(logPath), sshkit.ShellQuote("system/"+label)
	script := fmt.Sprintf(`set -e
chown root:wheel %s
mkdir -p /var/log/dashbord
touch %s
chown %s %s %s %s 2>/dev/null || true
launchctl bootout %s >/dev/null 2>&1 || true
launchctl enable %s
launchctl bootstrap system %s
launchctl kickstart -k %s
`, sshkit.ShellQuote(plistPath), qLog,
		qUser, qLog, sshkit.ShellQuote(wrapper), sshkit.ShellQuote(path.Join(dep.RemoteDir, "shared", ".env")),
		qLabel, qLabel, sshkit.ShellQuote(plistPath), qLabel)
	if out, err := client.RunSudo(script); err != nil {
		return fmt.Errorf("启动 launchd 服务失败: %w (%s)", err, strings.TrimSpace(out))
	}
	emit("服务 %s 已重启并注册 launchd 守护 (%s)", dep.ServiceName, label)
	return nil
}

// Status reports runtime status ("running" | "stopped" | "failed") and a human message.
func Status(client *sshkit.Client, dep *store.Deployment) (string, string) {
	if client.Host().IsDarwin() {
		return statusLaunchd(client, dep)
	}
	out, err := client.Run(fmt.Sprintf("systemctl is-active %s 2>/dev/null; echo \"|$(systemctl is-enabled %s 2>/dev/null)\"",
		sshkit.ShellQuote(dep.ServiceName), sshkit.ShellQuote(dep.ServiceName)))
	parts := strings.Split(strings.TrimSpace(out), "|")
	active := strings.TrimSpace(parts[0])
	enabled := ""
	if len(parts) > 1 {
		enabled = strings.TrimSpace(parts[1])
	}
	switch {
	case err == nil && active == "active":
		return "running", fmt.Sprintf("systemd active (自启: %s)", enabled)
	case active == "failed":
		return "failed", fmt.Sprintf("systemd failed (自启: %s)", enabled)
	default:
		if active == "" {
			active = "未安装或未运行"
		}
		return "stopped", fmt.Sprintf("systemd %s (自启: %s)", active, enabled)
	}
}

var (
	reLaunchdState = regexp.MustCompile(`(?m)^\s*state = (.+)$`)
	reLaunchdPID   = regexp.MustCompile(`(?m)^\s*pid = (\d+)`)
	reLaunchdExit  = regexp.MustCompile(`(?m)^\s*last exit code = (-?\d+)`)
)

func statusLaunchd(client *sshkit.Client, dep *store.Deployment) (string, string) {
	label := LaunchdLabel(dep.ServiceName)
	plistPath := launchdPlistPath(dep.ServiceName)
	out, _ := client.Run(fmt.Sprintf(
		"if [ ! -f %s ]; then echo __MISSING__; exit 0; fi; launchctl print %s 2>/dev/null || echo __UNLOADED__; echo \"__RUNATLOAD__=$(/usr/libexec/PlistBuddy -c 'Print :RunAtLoad' %s 2>/dev/null)\"",
		sshkit.ShellQuote(plistPath), sshkit.ShellQuote("system/"+label), sshkit.ShellQuote(plistPath)))
	return parseLaunchdStatus(out)
}

func parseLaunchdStatus(out string) (string, string) {
	if strings.Contains(out, "__MISSING__") {
		return "stopped", "launchd 未安装或未运行"
	}
	auto := "disabled"
	if strings.Contains(out, "__RUNATLOAD__=true") {
		auto = "enabled"
	}
	if strings.Contains(out, "__UNLOADED__") {
		return "stopped", fmt.Sprintf("launchd 未加载 (自启: %s)", auto)
	}
	state := ""
	if m := reLaunchdState.FindStringSubmatch(out); m != nil {
		state = strings.TrimSpace(m[1])
	}
	if state == "running" {
		pid := ""
		if m := reLaunchdPID.FindStringSubmatch(out); m != nil {
			pid = " pid " + m[1]
		}
		return "running", fmt.Sprintf("launchd running%s (自启: %s)", pid, auto)
	}
	if m := reLaunchdExit.FindStringSubmatch(out); m != nil {
		if code, _ := strconv.Atoi(m[1]); code != 0 {
			return "failed", fmt.Sprintf("launchd %s, 退出码 %d (自启: %s)", orDefault(state, "not running"), code, auto)
		}
	}
	return "stopped", fmt.Sprintf("launchd %s (自启: %s)", orDefault(state, "not running"), auto)
}

func orDefault(s, d string) string {
	if s == "" {
		return d
	}
	return s
}

// Control runs start | stop | restart | enable | disable.
func Control(client *sshkit.Client, dep *store.Deployment, action string) (string, error) {
	switch action {
	case "start", "stop", "restart", "enable", "disable":
	default:
		return "", fmt.Errorf("不支持的操作: %s", action)
	}
	var cmd string
	if client.Host().IsDarwin() {
		cmd = launchdControlScript(dep.ServiceName, action)
	} else {
		cmd = fmt.Sprintf("systemctl %s %s", action, sshkit.ShellQuote(dep.ServiceName))
	}
	out, err := client.RunSudo(cmd)
	if err != nil {
		return out, fmt.Errorf("执行 %s 失败: %w (%s)", action, err, strings.TrimSpace(out))
	}
	return out, nil
}

// launchdControlScript is the root shell script performing action on a deployment's LaunchDaemon.
func launchdControlScript(serviceName, action string) string {
	var cmd string
	label := sshkit.ShellQuote("system/" + LaunchdLabel(serviceName))
	plistPath := sshkit.ShellQuote(launchdPlistPath(serviceName))
	// launchd keeps the plist it loaded: edits (KeepAlive / RunAtLoad) only apply after bootout +
	// bootstrap. "Stopped" jobs are unloaded here (stop = bootout), and a loaded job that is not
	// running is dropped before starting so it comes back with the current plist.
	missing := fmt.Sprintf("[ -f %s ] || { echo '服务尚未部署 (缺少 LaunchDaemon)' >&2; exit 1; }\n", plistPath)
	running := "launchctl print " + label + " 2>/dev/null | grep -q 'state = running'"
	dropIdle := fmt.Sprintf("if launchctl print %s >/dev/null 2>&1 && ! %s; then launchctl bootout %s 2>/dev/null || true; fi\n", label, running, label)
	// Right after a bootout launchd may still be tearing the job down ("Bootstrap failed: 5"): retry briefly.
	bootstrap := fmt.Sprintf("{ for __i in 1 2 3 4 5; do launchctl bootstrap system %s 2>/dev/null && break; sleep 1; done; launchctl print %s >/dev/null 2>&1 || launchctl bootstrap system %s; }", plistPath, label, plistPath)
	ensureLoaded := fmt.Sprintf("launchctl print %s >/dev/null 2>&1 || %s\n", label, bootstrap)
	switch action {
	case "start":
		cmd = "set -e\n" + missing + dropIdle + ensureLoaded + "launchctl kickstart " + label
	case "restart":
		// Reload the definition too, so a changed auto-start setting takes effect now.
		cmd = "set -e\n" + missing + "launchctl bootout " + label + " 2>/dev/null || true\n" +
			bootstrap + "\nlaunchctl kickstart " + label
	case "stop":
		// Unloading is the only way to keep a KeepAlive job down; the plist stays, so it returns at boot
		// when auto-start is on, just like `systemctl stop` on an enabled unit.
		cmd = "launchctl bootout " + label + " 2>/dev/null || true"
	case "enable", "disable":
		edit := "-c 'Set :RunAtLoad true' -c 'Delete :KeepAlive' -c 'Add :KeepAlive bool true'"
		if action == "disable" {
			edit = "-c 'Set :RunAtLoad false' -c 'Delete :KeepAlive' -c 'Add :KeepAlive dict' -c 'Add :KeepAlive:SuccessfulExit bool false'"
		}
		// Like systemctl enable/disable this never starts or stops the service. A running instance
		// keeps its old keep-alive behaviour until the next restart, which reloads the plist.
		cmd = fmt.Sprintf("set -e\n%s/usr/libexec/PlistBuddy %s %s\n%sif %s; then echo '运行中的实例在下次重启后按新设置守护'; fi", missing, edit, plistPath, dropIdle, running)
	}
	return cmd
}

// Remove stops the service and deletes its unit / LaunchDaemon.
func Remove(client *sshkit.Client, dep *store.Deployment) error {
	var script string
	if client.Host().IsDarwin() {
		script = fmt.Sprintf("launchctl bootout %s 2>/dev/null || true\nrm -f %s %s\n",
			sshkit.ShellQuote("system/"+LaunchdLabel(dep.ServiceName)),
			sshkit.ShellQuote(launchdPlistPath(dep.ServiceName)), sshkit.ShellQuote(launchdWrapperPath(dep)))
	} else {
		unitPath := fmt.Sprintf("/etc/systemd/system/%s.service", dep.ServiceName)
		script = fmt.Sprintf(`set -e
systemctl stop %s 2>/dev/null || true
systemctl disable %s 2>/dev/null || true
rm -f %s
systemctl daemon-reload
`, sshkit.ShellQuote(dep.ServiceName), sshkit.ShellQuote(dep.ServiceName), sshkit.ShellQuote(unitPath))
	}
	if out, err := client.RunSudo(script); err != nil {
		return fmt.Errorf("清理 %s 服务失败: %w (%s)", Kind(client.Host()), err, strings.TrimSpace(out))
	}
	return nil
}

// LogsCmd returns a command printing the last n log lines of the service (following when follow is set).
func LogsCmd(h *store.Host, serviceName string, n int, follow bool) string {
	if h.IsDarwin() {
		if follow {
			return fmt.Sprintf("tail -n %d -F %s", n, sshkit.ShellQuote(LaunchdLogPath(serviceName)))
		}
		return fmt.Sprintf("tail -n %d %s 2>/dev/null", n, sshkit.ShellQuote(LaunchdLogPath(serviceName)))
	}
	f := ""
	if follow {
		f = " -f"
	}
	return fmt.Sprintf("journalctl -u %s -n %d%s --no-pager", sshkit.ShellQuote(serviceName), n, f)
}

func quoteForSystemd(s string) string {
	escaped := strings.ReplaceAll(s, `\`, `\\`)
	escaped = strings.ReplaceAll(escaped, `"`, `\"`)
	return `"` + escaped + `"`
}

// ---------- Caddy (host-wide daemon) ----------

// CaddyLaunchdLabel is the LaunchDaemon that runs Caddy on macOS hosts.
const CaddyLaunchdLabel = "com.dashbord.caddy"

// CaddyActiveCmd prints "active" when the host's Caddy daemon is running.
func CaddyActiveCmd(h *store.Host) string {
	if h.IsDarwin() {
		return "launchctl print system/" + CaddyLaunchdLabel + " 2>/dev/null | grep -q 'state = running' && echo active || echo inactive"
	}
	return "systemctl is-active caddy 2>/dev/null"
}

// CaddyReloadScript enables Caddy at boot and reloads it (or starts it when it is not running).
func CaddyReloadScript(h *store.Host) string {
	if h.IsDarwin() {
		return "set -e\n" +
			"if launchctl print system/" + CaddyLaunchdLabel + " 2>/dev/null | grep -q 'state = running'; then\n" +
			"  caddy reload --config /etc/caddy/Caddyfile --adapter caddyfile\n" +
			"else\n" + store.DarwinCaddyDaemonScript +
			"  launchctl kickstart -k system/" + CaddyLaunchdLabel + "\n" +
			"  sleep 1\n" +
			"  launchctl print system/" + CaddyLaunchdLabel + " | grep -q 'state = running'\n" +
			"fi\n"
	}
	return `set -e
systemctl enable caddy >/dev/null 2>&1 || true
if systemctl is-active --quiet caddy; then
  systemctl reload caddy
else
  systemctl start caddy
fi
`
}

// CaddyReloadIfRunningScript reloads Caddy only when it is already running.
func CaddyReloadIfRunningScript(h *store.Host) string {
	if h.IsDarwin() {
		return "if launchctl print system/" + CaddyLaunchdLabel + " 2>/dev/null | grep -q 'state = running'; then caddy reload --config /etc/caddy/Caddyfile --adapter caddyfile; fi\n"
	}
	return "if systemctl is-active --quiet caddy; then systemctl reload caddy; fi\n"
}

// CaddyDiagScript prints recent Caddy errors and who holds ports 80/443.
func CaddyDiagScript(h *store.Host) string {
	if h.IsDarwin() {
		return `echo "=== Caddy 最近错误日志 ==="
tail -n 40 /var/log/caddy/caddy.log 2>/dev/null | grep -iE 'error|bind|fail|listen|tls|denied' | tail -n 6 || true
echo "=== 80 / 443 端口当前占用 ==="
lsof -nP -iTCP:80 -iTCP:443 -sTCP:LISTEN 2>/dev/null || echo "(80/443 未被占用)"`
	}
	return `echo "=== Caddy 最近错误日志 ==="
journalctl -u caddy -n 12 --no-pager | grep -iE 'error|bind|fail|listen|tls|denied' | tail -n 6 || journalctl -u caddy -n 8 --no-pager
echo "=== 80 / 443 端口当前占用 ==="
ss -tlnp 2>/dev/null | grep -E ':80 |:443 ' || echo "(80/443 未被占用)"`
}

// CaddyLogsCmd follows the Caddy daemon log.
func CaddyLogsCmd(h *store.Host) (cmd, label string) {
	if h.IsDarwin() {
		return "tail -n 200 -F /var/log/caddy/caddy.log", "/var/log/caddy/caddy.log"
	}
	return "journalctl -u caddy -n 200 -f --no-pager", "journalctl -u caddy"
}
