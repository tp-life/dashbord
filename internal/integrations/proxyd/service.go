package proxyd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"runtime"
	"strings"

	"dashbord/internal/cmdkit"
	"dashbord/internal/connector"
)

// macOS LaunchDaemon that runs proxyd as root (the counterpart of proxyd.service on Linux).
const (
	launchdLabel = "com.dashbord.proxyd"
	plistPath    = "/Library/LaunchDaemons/" + launchdLabel + ".plist"
	darwinLog    = "/var/log/proxyd.log"
)

// goos is the operating system the installer targets (overridable in tests).
func (p *Integration) goos() string {
	if p.GOOS != "" {
		return p.GOOS
	}
	return runtime.GOOS
}

// configPath is where a fresh install writes its config (root's home differs per OS).
func (p *Integration) configPath() string {
	if p.goos() == "darwin" {
		return darwinConfigPath
	}
	return defaultConfigPath
}

// serviceRefs are the services running proxyd on this OS, for the connector runtime view.
func serviceRefs(goos string) []connector.ServiceRef {
	if goos == "darwin" {
		return []connector.ServiceRef{{Kind: "launchd", Scope: "system", Ref: launchdLabel, Name: "proxyd"}}
	}
	return []connector.ServiceRef{{Kind: "systemd", Scope: "system", Ref: unitName, Name: "proxyd"}}
}

// svcBackend registers and inspects the root service that runs proxyd.
type svcBackend interface {
	name() string
	state(ctx context.Context, r cmdkit.Runner) unitState
	start(ctx context.Context, p *Integration, r cmdkit.Runner) error
	// register installs the service definition for bin/cfg, enables it at boot and starts it.
	register(ctx context.Context, p *Integration, r cmdkit.Runner, dir, bin, cfg string, logf func(string, ...any)) error
	logHint() string
}

func (p *Integration) backend(r cmdkit.Runner) (svcBackend, error) {
	switch p.goos() {
	case "linux":
		if !r.LookPath("systemctl") {
			return nil, errors.New("未找到 systemctl，自动安装需要 systemd")
		}
		return systemdBackend{}, nil
	case "darwin":
		if !r.LookPath("launchctl") {
			return nil, errors.New("未找到 launchctl")
		}
		return launchdBackend{}, nil
	}
	return nil, fmt.Errorf("自动安装目前仅支持 Linux（systemd）与 macOS（launchd），当前系统为 %s", p.goos())
}

// ---------- systemd ----------

type systemdBackend struct{}

func (systemdBackend) name() string    { return unitName }
func (systemdBackend) logHint() string { return "可查看 journalctl -u proxyd" }

func (systemdBackend) state(ctx context.Context, r cmdkit.Runner) unitState {
	out, err := r.Run(ctx, cmdkit.Cmd{Name: "systemctl", Args: []string{"show", unitName, "-p", "LoadState", "-p", "ActiveState", "-p", "ExecStart", "--no-pager"}})
	if err != nil {
		return unitState{}
	}
	return parseUnitShow(string(out))
}

func (systemdBackend) start(ctx context.Context, p *Integration, r cmdkit.Runner) error {
	return p.sudo(ctx, r, "systemctl", "start", unitName)
}

func (systemdBackend) register(ctx context.Context, p *Integration, r cmdkit.Runner, dir, bin, cfg string, logf func(string, ...any)) error {
	logf("[服务] 注册 %s", unitPath)
	if err := p.writeRootFile(ctx, r, dir, unitPath, "0644", renderUnit(bin, cfg)); err != nil {
		return err
	}
	if err := p.sudo(ctx, r, "systemctl", "daemon-reload"); err != nil {
		return err
	}
	logf("[服务] 设置开机自启并启动…")
	return p.sudo(ctx, r, "systemctl", "enable", "--now", unitName)
}

// ---------- launchd ----------

type launchdBackend struct{}

func (launchdBackend) name() string    { return launchdLabel }
func (launchdBackend) logHint() string { return "可查看 " + darwinLog }

func (launchdBackend) state(ctx context.Context, r cmdkit.Runner) unitState {
	var u unitState
	// LaunchDaemon plists are world-readable, so no sudo is needed to inspect them.
	out, err := r.Run(ctx, cmdkit.Cmd{Name: "plutil", Args: []string{"-convert", "json", "-o", "-", plistPath}})
	if err != nil {
		return u
	}
	var pl struct {
		ProgramArguments []string `json:"ProgramArguments"`
	}
	if json.Unmarshal(out, &pl) != nil {
		return u
	}
	u.Loaded = true
	u.Binary, u.ConfigPath = parseArgv(pl.ProgramArguments)
	if pr, err := r.Run(ctx, cmdkit.Cmd{Name: "launchctl", Args: []string{"print", "system/" + launchdLabel}}); err == nil {
		u.Active = strings.Contains(string(pr), "state = running")
	}
	return u
}

func (launchdBackend) start(ctx context.Context, p *Integration, r cmdkit.Runner) error {
	if _, err := r.Run(ctx, cmdkit.Cmd{Name: "launchctl", Args: []string{"print", "system/" + launchdLabel}}); err != nil {
		if err := p.sudo(ctx, r, "launchctl", "bootstrap", "system", plistPath); err != nil {
			return err
		}
	}
	return p.sudo(ctx, r, "launchctl", "kickstart", "system/"+launchdLabel)
}

func (b launchdBackend) register(ctx context.Context, p *Integration, r cmdkit.Runner, dir, bin, cfg string, logf func(string, ...any)) error {
	logf("[服务] 注册 %s", plistPath)
	if err := p.writeRootFile(ctx, r, dir, plistPath, "0644", renderPlist(bin, cfg)); err != nil {
		return err
	}
	if err := p.sudo(ctx, r, "chown", "root:wheel", plistPath); err != nil {
		return err
	}
	logf("[服务] 设置开机自启并启动…")
	// Reload a stale definition if one was loaded before; a missing job is not an error here.
	_ = p.sudo(ctx, r, "launchctl", "bootout", "system/"+launchdLabel)
	if err := p.sudo(ctx, r, "launchctl", "enable", "system/"+launchdLabel); err != nil {
		return err
	}
	if err := p.sudo(ctx, r, "launchctl", "bootstrap", "system", plistPath); err != nil {
		return err
	}
	return p.sudo(ctx, r, "launchctl", "kickstart", "-k", "system/"+launchdLabel)
}

func renderPlist(bin, cfg string) string {
	x := html.EscapeString
	return `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key><string>` + launchdLabel + `</string>
  <key>ProgramArguments</key>
  <array><string>` + x(bin) + `</string><string>serve</string><string>-c</string><string>` + x(cfg) + `</string></array>
  <key>EnvironmentVariables</key><dict><key>HOME</key><string>/var/root</string></dict>
  <key>RunAtLoad</key><true/>
  <key>KeepAlive</key><dict><key>SuccessfulExit</key><false/></dict>
  <key>ThrottleInterval</key><integer>5</integer>
  <key>SoftResourceLimits</key><dict><key>NumberOfFiles</key><integer>1048576</integer></dict>
  <key>StandardOutPath</key><string>` + darwinLog + `</string>
  <key>StandardErrorPath</key><string>` + darwinLog + `</string>
</dict>
</plist>
`
}
