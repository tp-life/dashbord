// Package svcmgr 负责部署实例的系统服务生命周期，按目标系统生成 systemd 或 launchd 配置。
package svcmgr

import (
	"context"
	"fmt"
	"html"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"

	"dashbord/modules/deploy/model"
	"dashbord/modules/hostkit/model"
	"dashbord/modules/hostkit/sshkit"
)

// Kind 接收 h（目标主机），返回系统服务管理器名称，非苹果平台默认使用 systemd，无错误。
func Kind(h *model.Host) string {
	if h.IsDarwin() {
		return "launchd"
	}
	return "systemd"
}

// LaunchdLabel 用 serviceName（服务名字符串）生成作业标识，返回兼容现有配置的名称，无错误。
func LaunchdLabel(serviceName string) string { return "com.dashbord." + serviceName }

// launchdPlistPath 将 serviceName（服务名字符串）映射到系统作业文件路径，无错误。
func launchdPlistPath(serviceName string) string {
	return "/Library/LaunchDaemons/" + LaunchdLabel(serviceName) + ".plist"
}

// LaunchdLogPath 以 serviceName（服务名字符串）生成标准输出和错误日志的合并路径，无错误。
func LaunchdLogPath(serviceName string) string { return "/var/log/dashbord/" + serviceName + ".log" }

// launchdWrapperPath 接收 dep（实例），返回加载共享环境的启动脚本路径，无错误。
func launchdWrapperPath(dep *deploymodel.Deployment) string {
	return path.Join(dep.EffectiveRemoteDir(), "shared", ".dashbord-launchd.sh")
}

// 环境文件与 systemd 采用相同的空行、注释、引号及空白规则。按键值解析，禁止把文件内容交给 shell 求值。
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

// runUserOf 接收 client（目标连接）及 dep（实例），返回显式运行用户或连接用户，无错误。
func runUserOf(client sshkit.Target, dep *deploymodel.Deployment) string {
	if u := strings.TrimSpace(dep.RunUser); u != "" {
		return u
	}
	return client.Host().Username
}

// Install 接收 client（目标连接）、dep（实例）和 emit（日志回调），按平台安装服务。缺少命令或安装失败返回错误。
func Install(client sshkit.Target, dep *deploymodel.Deployment, emit func(format string, args ...any)) error {
	execStart := strings.TrimSpace(dep.ExecStart)
	if execStart == "" {
		return fmt.Errorf("系统服务模式必须填写启动命令 (exec_start)")
	}
	if client.Host().IsDarwin() {
		return installLaunchd(client, dep, execStart, emit)
	}
	return installSystemd(client, dep, execStart, emit)
}

// installSystemd 通过 client（目标连接）为 dep（实例）安装 execStart（命令字符串），向 emit（回调）报告进度，返回写入和启动错误。
func installSystemd(client sshkit.Target, dep *deploymodel.Deployment, execStart string, emit func(format string, args ...any)) error {
	depDir := dep.EffectiveRemoteDir()
	workDir := path.Join(depDir, "current")
	// 系统服务需要绝对可执行路径，通过固定解释器兼容项目提供的相对命令。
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
`, dep.ProjectName, runUserOf(client, dep), workDir, depDir, execStart)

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

// launchdKeepAlive 按 autoStart（布尔值）返回自启与保活配置片段。关闭自启时只在异常退出后重启，无错误。
func launchdKeepAlive(autoStart bool) string {
	if autoStart {
		return "<key>RunAtLoad</key><true/>\n  <key>KeepAlive</key><true/>"
	}
	return "<key>RunAtLoad</key><false/>\n  <key>KeepAlive</key><dict><key>SuccessfulExit</key><false/></dict>"
}

// installLaunchd 通过 client（目标连接）为 dep（实例）安装 execStart（命令字符串），向 emit（回调）记录进度，返回配置和加载错误。
func installLaunchd(client sshkit.Target, dep *deploymodel.Deployment, execStart string, emit func(format string, args ...any)) error {
	runUser := runUserOf(client, dep)
	depDir := dep.EffectiveRemoteDir()
	workDir := path.Join(depDir, "current")
	envPath := path.Join(depDir, "shared", ".env")
	wrapper := launchdWrapperPath(dep)
	logPath := LaunchdLogPath(dep.ServiceName)
	label := LaunchdLabel(dep.ServiceName)
	plistPath := launchdPlistPath(dep.ServiceName)

	execLine := "exec " + execStart
	if !strings.HasPrefix(execStart, "/") {
		execLine = "exec /bin/bash -lc " + sshkit.ShellQuote(execStart)
	}
	// 作业管理器没有环境文件选项，在执行真实命令前按键值读取共享环境，不执行文件内容。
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
		qUser, qLog, sshkit.ShellQuote(wrapper), sshkit.ShellQuote(envPath),
		qLabel, qLabel, sshkit.ShellQuote(plistPath), qLabel)
	if out, err := client.RunSudo(script); err != nil {
		return fmt.Errorf("启动 launchd 服务失败: %w (%s)", err, strings.TrimSpace(out))
	}
	emit("服务 %s 已重启并注册 launchd 守护 (%s)", dep.ServiceName, label)
	return nil
}

// Status 接收 client（sshkit.Target，当前目标）和 dep（*deploymodel.Deployment，实例），返回进程状态、说明和单元启用证据。
// 读取失败通过未知状态表示。仅 systemd 提供恢复需要的启用状态，不能从自启配置或展示文案反推现场事实。
func Status(client sshkit.Target, dep *deploymodel.Deployment) (string, string, string) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	return StatusContext(ctx, client, dep)
}

// StatusContext 在 ctx 约束下检查系统服务状态，超时或取消时立即中止而不挂起巡检。
func StatusContext(ctx context.Context, client sshkit.Target, dep *deploymodel.Deployment) (string, string, string) {
	if client.Host().IsDarwin() {
		status, msg := statusLaunchdContext(ctx, client, dep)
		return status, msg, ""
	}
	unit := sshkit.ShellQuote(dep.ServiceName)
	out, err := sshkit.RunTargetContext(ctx, client, fmt.Sprintf(`systemctl is-active %s 2>/dev/null; echo "|$(systemctl is-enabled %s 2>/dev/null)"`, unit, unit))
	return parseSystemdStatus(out, err)
}

// parseSystemdStatus 接收 out（string，运行与启用状态）和 err（error，连接或命令错误），返回状态、说明及启用证据。
// 只有明确 inactive 才判为停止。切换中、查询异常和输出截断都不能支持自动启动，也不能冒充用户停服。
func parseSystemdStatus(out string, err error) (string, string, string) {
	active, enabled, ok := strings.Cut(strings.TrimSpace(out), "|")
	if err != nil || !ok || strings.Contains(enabled, "|") {
		return "unknown", "无法核对 systemd 状态", ""
	}
	active, enabled = strings.TrimSpace(active), strings.TrimSpace(enabled)
	unitState := ""
	switch enabled {
	case "enabled":
		unitState = "enabled"
	case "disabled", "masked", "masked-runtime", "static", "indirect", "not-found", "enabled-runtime", "linked", "linked-runtime", "generated", "transient":
		// 手工屏蔽或取消开机启用后必须重新授权，临时启用不满足持续运行的条件。
		unitState = "disabled"
	default:
		enabled = "未知"
	}
	switch active {
	case "active":
		return "running", fmt.Sprintf("systemd active (自启: %s)", enabled), unitState
	case "failed":
		return "failed", fmt.Sprintf("systemd failed (自启: %s)", enabled), unitState
	case "inactive":
		return "stopped", fmt.Sprintf("systemd inactive (自启: %s)", enabled), unitState
	default:
		return "unknown", "无法确认 systemd 稳定运行状态", unitState
	}
}

var (
	reLaunchdState = regexp.MustCompile(`(?m)^\s*state = (.+)$`)
	reLaunchdPID   = regexp.MustCompile(`(?m)^\s*pid = (\d+)`)
	reLaunchdExit  = regexp.MustCompile(`(?m)^\s*last exit code = (-?\d+)`)
)

// statusLaunchdContext 用 client（目标连接）在 ctx 约束下检查 dep（实例）的作业，返回解析后的状态与说明，缺失作业按停止处理。
func statusLaunchdContext(ctx context.Context, client sshkit.Target, dep *deploymodel.Deployment) (string, string) {
	label := LaunchdLabel(dep.ServiceName)
	plistPath := launchdPlistPath(dep.ServiceName)
	out, err := sshkit.RunTargetContext(ctx, client, fmt.Sprintf(
		"if [ ! -f %s ]; then echo __MISSING__; exit 0; fi; launchctl print %s 2>/dev/null || echo __UNLOADED__; echo \"__RUNATLOAD__=$(/usr/libexec/PlistBuddy -c 'Print :RunAtLoad' %s 2>/dev/null)\"",
		sshkit.ShellQuote(plistPath), sshkit.ShellQuote("system/"+label), sshkit.ShellQuote(plistPath)))
	if err != nil && ctx.Err() != nil {
		return "unknown", "检查 launchd 状态超时或已取消"
	}
	return parseLaunchdStatus(out)
}

// parseLaunchdStatus 解析 out（命令输出字符串），返回运行状态和说明，未加载的作业按停止处理，无额外错误。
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

// orDefault 接收 s、d（字符串），空值时返回默认值 d，否则返回 s，无错误。
func orDefault(s, d string) string {
	if s == "" {
		return d
	}
	return s
}

// Control 通过 client（目标连接）对 dep（实例）执行 action（动作字符串），返回命令输出、动作校验或执行错误。
func Control(client sshkit.Target, dep *deploymodel.Deployment, action string) (string, error) {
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

// launchdControlScript 接收 serviceName、action（服务名和操作字符串），返回控制脚本，无直接执行或读写错误。
func launchdControlScript(serviceName, action string) string {
	var cmd string
	label := sshkit.ShellQuote("system/" + LaunchdLabel(serviceName))
	plistPath := sshkit.ShellQuote(launchdPlistPath(serviceName))
	// 已加载的作业会缓存旧配置，重新加载后才能应用保活及启动设置。
	missing := fmt.Sprintf("[ -f %s ] || { echo '服务尚未部署 (缺少 LaunchDaemon)' >&2; exit 1; }\n", plistPath)
	running := "launchctl print " + label + " 2>/dev/null | grep -q 'state = running'"
	dropIdle := fmt.Sprintf("if launchctl print %s >/dev/null 2>&1 && ! %s; then launchctl bootout %s 2>/dev/null || true; fi\n", label, running, label)
	// 卸载完成后系统可能仍在回收旧作业。仅在重新加载的短暂窗口内有限重试。
	bootstrap := fmt.Sprintf("{ for __i in 1 2 3 4 5; do launchctl bootstrap system %s 2>/dev/null && break; sleep 1; done; launchctl print %s >/dev/null 2>&1 || launchctl bootstrap system %s; }", plistPath, label, plistPath)
	ensureLoaded := fmt.Sprintf("launchctl print %s >/dev/null 2>&1 || %s\n", label, bootstrap)
	switch action {
	case "start":
		cmd = "set -e\n" + missing + dropIdle + ensureLoaded + "launchctl kickstart " + label
	case "restart":
		// 重载定义，使当前作业使用最新的自动启动配置。
		cmd = "set -e\n" + missing + "launchctl bootout " + label + " 2>/dev/null || true\n" +
			bootstrap + "\nlaunchctl kickstart " + label
	case "stop":
		// 保活作业需要卸载才能保持停止。保留配置文件使已启用自启的实例可随系统启动。
		cmd = "launchctl bootout " + label + " 2>/dev/null || true"
	case "enable", "disable":
		edit := "-c 'Set :RunAtLoad true' -c 'Delete :KeepAlive' -c 'Add :KeepAlive bool true'"
		if action == "disable" {
			edit = "-c 'Set :RunAtLoad false' -c 'Delete :KeepAlive' -c 'Add :KeepAlive dict' -c 'Add :KeepAlive:SuccessfulExit bool false'"
		}
		// 自启设置不影响当前运行状态，下次重启再加载新的保活策略。
		cmd = fmt.Sprintf("set -e\n%s/usr/libexec/PlistBuddy %s %s\n%sif %s; then echo '运行中的实例在下次重启后按新设置守护'; fi", missing, edit, plistPath, dropIdle, running)
	}
	return cmd
}

// Remove 通过 client（目标连接）停止并移除 dep（实例）的系统服务，返回清理或执行错误。
func Remove(client sshkit.Target, dep *deploymodel.Deployment) error {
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

// LogsCmd 按 h（目标主机）、serviceName（服务名）、n（行数）及 follow（是否追踪）返回日志命令，无执行错误。
func LogsCmd(h *model.Host, serviceName string, n int, follow bool) string {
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

// quoteForSystemd 对 s（字符串）进行服务配置引用转义，返回安全的配置参数，无错误。
func quoteForSystemd(s string) string {
	escaped := strings.ReplaceAll(s, `\`, `\\`)
	escaped = strings.ReplaceAll(escaped, `"`, `\"`)
	return `"` + escaped + `"`
}
