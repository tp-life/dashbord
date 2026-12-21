package tailscale

// One-click install / adopt of Tailscale on this machine (connector.Installer). Ticking 启用 in
// 外部工具 starts it automatically; the result enables the integration with target=local.
//
//   - Adopt: the daemon already answers `tailscale status` → nothing to install.
//   - macOS with Tailscale.app: launch the app (its IPNExtension is the daemon).
//   - macOS otherwise: `brew install tailscale` as the dashbord user, then
//     `sudo tailscaled install-system-daemon` (LaunchDaemon com.tailscale.tailscaled, boot start).
//   - Linux: the official https://tailscale.com/install.sh (picks the distro's package repo) when the
//     CLI is missing, then `systemctl enable --now tailscaled`.
//
// Afterwards the dashbord user is made operator (when that privilege mode is selected) so writes
// need no sudo. Root steps use the sudo password saved in 本机服务 · 设置.

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	neturl "net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/tp-life/dashbord/modules/hostkit/cmdkit"
	"dashbord/internal/connector"
)

const defaultInstallScript = "https://tailscale.com/install.sh"

var macBrewCandidates = []string{"/opt/homebrew/bin/brew", "/usr/local/bin/brew"}

// installPlan is what Install will do on this machine, decided by Detect-time probing.
type installPlan int

const (
	planUnsupported installPlan = iota
	planAdopt                   // daemon already answers
	planMacApp                  // start Tailscale.app
	planMacBrew                 // brew install + tailscaled install-system-daemon
	planLinux                   // install.sh (if needed) + systemctl enable --now
)

// hasCommand reports whether name is on PATH (uncached, unlike Runner.LookPath, so a fresh install
// is seen). Tests probe through statFile.
func (t *Integration) hasCommand(name string) bool {
	if t.statFile != nil {
		return t.statFile("PATH:" + name)
	}
	_, err := exec.LookPath(name)
	return err == nil
}

func (t *Integration) brewPath() string {
	for _, c := range macBrewCandidates {
		if t.exists(c) {
			return c
		}
	}
	if t.hasCommand("brew") {
		return "brew"
	}
	return ""
}

func (t *Integration) geteuid() int {
	if t.euid != nil {
		return t.euid()
	}
	return os.Geteuid()
}

// localCLI resolves the CLI for this machine using the saved settings (binary path, privilege).
func (t *Integration) localCLI() (*cli, error) {
	cfg := t.config()
	if tgt := strings.TrimSpace(cfg.Get(t.Spec(), "target")); tgt != "" && tgt != connector.TargetLocal {
		return nil, errors.New("自动安装仅支持本机；远程机器请在部署模块中安装 Tailscale，或将「执行位置」改为本机")
	}
	cfg.Settings = copySettings(cfg.Settings)
	cfg.Settings["target"] = connector.TargetLocal
	return t.cliFor(cfg)
}

func copySettings(in map[string]string) map[string]string {
	out := make(map[string]string, len(in)+1)
	for k, v := range in {
		out[k] = v
	}
	return out
}

// plan probes the machine (never needs root) and decides what Install would do.
func (t *Integration) plan(ctx context.Context) (installPlan, connector.InstallInfo) {
	c, err := t.localCLI()
	if err != nil {
		return planUnsupported, connector.InstallInfo{Message: err.Error()}
	}
	info := connector.InstallInfo{Supported: true, Action: "install"}
	if out, err := c.read(ctx, "version"); err == nil {
		info.Installed = true
		info.Version = strings.TrimSpace(strings.SplitN(string(out), "\n", 2)[0])
	}
	if st, err := c.status(ctx); err == nil {
		info.Installed, info.Running, info.Action = true, true, "adopt"
		info.Message = "检测到正在运行的 Tailscale（" + st.BackendState + "），将直接接入"
		return planAdopt, info
	}

	switch t.goos() {
	case "darwin":
		if t.exists(macAppCLI) {
			info.Installed, info.Action = true, "adopt"
			info.Message = "检测到 Tailscale.app，将启动它并接入（首次启动需在弹出的系统提示中允许网络扩展）"
			return planMacApp, info
		}
		if t.geteuid() == 0 {
			return planUnsupported, connector.InstallInfo{Message: "dashbord 以 root 运行，Homebrew 不允许 root 安装：请安装 Tailscale App，或以普通管理员用户运行 dashbord"}
		}
		if t.brewPath() == "" {
			return planUnsupported, connector.InstallInfo{Message: "未检测到 Homebrew 或 Tailscale.app：请先安装 Homebrew（https://brew.sh）或 Tailscale App 后重试"}
		}
		if info.Installed {
			info.Message = "检测到 tailscale 命令，将注册 tailscaled 系统守护（launchd，开机自启）并启动"
		} else {
			info.Message = "将通过 Homebrew 安装开源版 tailscale，并注册 tailscaled 系统守护（launchd，开机自启）"
		}
		return planMacBrew, info
	case "linux":
		if !t.hasCommand("systemctl") {
			return planUnsupported, connector.InstallInfo{Message: "未找到 systemctl，自动安装需要 systemd"}
		}
		if info.Installed {
			info.Message = "检测到 tailscale 命令，将启用并启动 tailscaled.service"
		} else {
			info.Message = "将通过官方脚本 " + t.installScriptURL() + " 安装 Tailscale，并启用 tailscaled.service（开机自启）"
		}
		return planLinux, info
	}
	return planUnsupported, connector.InstallInfo{Message: "自动安装目前仅支持 Linux（systemd）与 macOS，当前系统为 " + t.goos()}
}

// Detect implements connector.Installer.
func (t *Integration) Detect(ctx context.Context) connector.InstallInfo {
	_, info := t.plan(ctx)
	return info
}

// Install implements connector.Installer.
func (t *Integration) Install(ctx context.Context, logf func(string, ...any)) (connector.InstallResult, error) {
	var res connector.InstallResult
	p, info := t.plan(ctx)
	if p == planUnsupported {
		return res, errors.New(info.Message)
	}
	logf("[检查] %s", info.Message)

	switch p {
	case planMacApp:
		logf("[启动] open -a Tailscale")
		if _, err := t.local.Run(ctx, cmdkit.Cmd{Name: "open", Args: []string{"-a", "Tailscale"}}); err != nil {
			return res, fmt.Errorf("启动 Tailscale.app 失败：%w", err)
		}
	case planMacBrew, planLinux:
		logf("[检查] 获取 root 权限…")
		if _, err := t.local.Run(ctx, cmdkit.Cmd{Name: "true", Sudo: true}); err != nil {
			return res, err
		}
		var err error
		if p == planMacBrew {
			err = t.installMac(ctx, info.Installed, logf)
		} else {
			err = t.installLinux(ctx, info.Installed, logf)
		}
		if err != nil {
			return res, err
		}
	}

	c, err := t.localCLI()
	if err != nil {
		return res, err
	}
	logf("[连接] 等待 tailscaled 响应（%s）…", c.bin)
	st, err := waitStatus(ctx, c, 60*time.Second)
	if err != nil {
		if p == planMacApp {
			return res, fmt.Errorf("Tailscale.app 已启动但未响应：请在 App 中完成首次设置（允许网络扩展）后重试（%v）", err)
		}
		return res, fmt.Errorf("tailscaled 未响应：%w", err)
	}
	logf("[连接] tailscaled 已响应：%s", st.BackendState)

	t.ensureOperator(ctx, c, logf)

	res.Settings = map[string]string{"target": connector.TargetLocal}
	res.Message = "Tailscale 已就绪"
	if st.BackendState == "NeedsLogin" || st.BackendState == "NoState" {
		res.Message = "Tailscale 已就绪，请在 Tailscale 页面登录"
	}
	return res, nil
}

func waitStatus(ctx context.Context, c *cli, max time.Duration) (*rawStatus, error) {
	deadline := time.Now().Add(max)
	for {
		st, err := c.status(ctx)
		if err == nil {
			return st, nil
		}
		if time.Now().After(deadline) || ctx.Err() != nil {
			return nil, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
}

// ensureOperator makes the dashbord user operator so later writes need no sudo. Best effort.
func (t *Integration) ensureOperator(ctx context.Context, c *cli, logf func(string, ...any)) {
	if c.sudo || isMacAppCLI(c.bin) || t.geteuid() == 0 {
		return
	}
	u := currentUser()
	if !userRe.MatchString(u) {
		return
	}
	if pr, err := c.prefs(ctx); err == nil && pr.OperatorUser == u {
		return
	}
	logf("[权限] 将 %s 设为 Tailscale operator（之后的操作无需 sudo）", u)
	if _, err := c.exec.Run(ctx, cmdkit.Cmd{Name: c.bin, Args: []string{"set", "--operator=" + u}, Sudo: true}); err != nil {
		logf("[权限] 设置 operator 失败（可稍后在 Tailscale 页面重试）：%v", err)
	}
}

func (t *Integration) installMac(ctx context.Context, haveCLI bool, logf func(string, ...any)) error {
	// A tailscaled LaunchDaemon already exists (sudo brew services / an earlier install): restart it
	// rather than registering a second daemon that would fight over the socket.
	if refs := t.daemonRefs(); len(refs) > 0 {
		logf("[服务] 重启已有的系统守护 %s", refs[0].Ref)
		// Load it first in case it was booted out (fails harmlessly when already loaded).
		_, _ = t.local.Run(ctx, cmdkit.Cmd{Name: "launchctl", Args: []string{"bootstrap", "system", "/Library/LaunchDaemons/" + refs[0].Ref + ".plist"}, Sudo: true})
		return t.stream(ctx, cmdkit.Cmd{Name: "launchctl", Args: []string{"kickstart", "-k", "system/" + refs[0].Ref}, Sudo: true}, logf)
	}
	brew := t.brewPath()
	brewTailscaled := "tailscaled"
	hasBrewTailscaled := false
	if strings.Contains(brew, "/") {
		brewTailscaled = path.Join(path.Dir(brew), "tailscaled")
		hasBrewTailscaled = t.exists(brewTailscaled)
	} else {
		_, err := exec.LookPath("tailscaled")
		hasBrewTailscaled = err == nil
	}
	if !haveCLI || !hasBrewTailscaled {
		logf("[安装] brew install tailscale")
		if err := t.stream(ctx, cmdkit.Cmd{Name: brew, Args: []string{"install", "tailscale"}}, logf); err != nil {
			return fmt.Errorf("brew install tailscale 失败：%w", err)
		}
		if strings.Contains(brew, "/") {
			brewTailscaled = path.Join(path.Dir(brew), "tailscaled")
		} else if p, err := exec.LookPath("tailscaled"); err == nil {
			brewTailscaled = p
		}
	}
	daemon := brewTailscaled
	logf("[服务] %s install-system-daemon", daemon)
	if err := t.stream(ctx, cmdkit.Cmd{Name: daemon, Args: []string{"install-system-daemon"}, Sudo: true}, logf); err != nil {
		return fmt.Errorf("注册 tailscaled 系统守护失败：%w", err)
	}
	return nil
}

func (t *Integration) installLinux(ctx context.Context, haveCLI bool, logf func(string, ...any)) error {
	if !haveCLI {
		dir, err := os.MkdirTemp("", "dashbord-tailscale-")
		if err != nil {
			return err
		}
		defer os.RemoveAll(dir)
		script := filepath.Join(dir, "install.sh")
		logf("[下载] %s", t.installScriptURL())
		if err := t.download(ctx, t.installScriptURL(), script); err != nil {
			return fmt.Errorf("下载安装脚本失败：%w", err)
		}
		logf("[安装] 运行官方安装脚本（root）…")
		if err := t.stream(ctx, cmdkit.Cmd{Name: "sh", Args: []string{script}, Sudo: true}, logf); err != nil {
			return fmt.Errorf("安装脚本执行失败：%w", err)
		}
	}
	logf("[服务] systemctl enable --now tailscaled")
	return t.stream(ctx, cmdkit.Cmd{Name: "systemctl", Args: []string{"enable", "--now", "tailscaled"}, Sudo: true}, logf)
}

// stream runs c and forwards its output line by line to logf.
func (t *Integration) stream(ctx context.Context, c cmdkit.Cmd, logf func(string, ...any)) error {
	rc, err := t.local.Stream(ctx, c)
	if err != nil {
		return err
	}
	defer rc.Close()
	sc := bufio.NewScanner(rc)
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	for sc.Scan() {
		if line := strings.TrimRight(sc.Text(), "\r"); strings.TrimSpace(line) != "" {
			logf("  %s", line)
		}
	}
	if err := sc.Err(); err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	return nil
}

func (t *Integration) installScriptURL() string {
	if t.InstallScript != "" {
		return t.InstallScript
	}
	return defaultInstallScript
}

func (t *Integration) download(ctx context.Context, url, dest string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "dashbord-installer")
	tr := &http.Transport{Proxy: http.ProxyFromEnvironment}
	if t.ProxyResolver != nil {
		if rawProxy, err := t.ProxyResolver(ctx); err == nil && strings.TrimSpace(rawProxy) != "" {
			if pu, perr := neturl.Parse(strings.TrimSpace(rawProxy)); perr == nil {
				tr.Proxy = http.ProxyURL(pu)
			}
		}
	}
	resp, err := (&http.Client{Timeout: 2 * time.Minute, Transport: tr}).Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	f, err := os.OpenFile(dest, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	if _, err := io.Copy(f, io.LimitReader(resp.Body, 4<<20)); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}
