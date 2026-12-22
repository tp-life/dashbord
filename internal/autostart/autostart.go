// Package autostart registers dashbord itself to start with the machine:
//
//   - Linux, normal user: a systemd user unit (~/.config/systemd/user/dashbord.service) plus
//     `loginctl enable-linger`, so it starts at boot without anyone logging in.
//   - Linux, root: a system unit (/etc/systemd/system/dashbord.service).
//   - macOS: a LaunchAgent (~/Library/LaunchAgents/com.dashbord.panel.plist), started by launchd
//     when the user logs in (enable auto-login for a headless Mac).
//
// The service runs the current executable with the current DASHBORD_* environment and PATH, so it
// comes back with the same data directory and listen address. Enabling only registers it for the
// next boot; it never starts a second copy next to the running one.
package autostart

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"net/http"
	"os"
	"os/user"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/tp-life/dashbord/modules/hostkit/cmdkit"
	"dashbord/internal/httpx"
	"github.com/tp-life/workbench/module"

	"github.com/go-chi/chi/v5"
)

const (
	unitName     = "dashbord.service"
	launchdLabel = "com.dashbord.panel"
	// legacyLaunchdLabel is what older `make install-launchd` registered. Two agents for the same
	// binary would start two panels at login; the second cannot bind the port, exits non-zero and
	// launchd respawns it forever. Enabling here takes over (removes) the legacy agent.
	legacyLaunchdLabel = "com.local.dashbord"
)

// Manager implements module.Module (routes under /api/settings/autostart).
type Manager struct {
	runner  cmdkit.Runner
	dataDir string

	// Overridable in tests.
	GOOS    string
	Home    string
	Euid    int
	Exe     string
	Environ []string
}

func New(runner cmdkit.Runner, dataDir string) *Manager {
	return &Manager{runner: runner, dataDir: dataDir, Euid: -1}
}

func (m *Manager) ID() string   { return "autostart" }
func (m *Manager) Close() error { return nil }

func (m *Manager) Manifest() module.Manifest {
	return module.Manifest{ID: m.ID(), Title: "开机启动", Kind: module.KindSystem, Enabled: true, State: "ok"}
}

func (m *Manager) Mount(r chi.Router) {
	r.Get("/settings/autostart", m.handleGet)
	r.Put("/settings/autostart", m.handlePut)
}

// Status is GET /api/settings/autostart.
type Status struct {
	Supported bool   `json:"supported"`
	Enabled   bool   `json:"enabled"`
	Mode      string `json:"mode,omitempty"` // systemd-user | systemd-system | launchd
	Path      string `json:"path,omitempty"` // unit / plist file
	Exec      string `json:"exec,omitempty"`
	// Linger (systemd-user only): the user manager starts at boot, not just at login.
	Linger  bool   `json:"linger"`
	Message string `json:"message,omitempty"`
}

func (m *Manager) goos() string {
	if m.GOOS != "" {
		return m.GOOS
	}
	return runtime.GOOS
}

func (m *Manager) euid() int {
	if m.Euid >= 0 {
		return m.Euid
	}
	return os.Geteuid()
}

func (m *Manager) home() string {
	if m.Home != "" {
		return m.Home
	}
	h, _ := os.UserHomeDir()
	return h
}

func (m *Manager) environ() []string {
	if m.Environ != nil {
		return m.Environ
	}
	return os.Environ()
}

// executable is the binary to register; `go run` builds are refused (they vanish after exit).
func (m *Manager) executable() (string, error) {
	exe := m.Exe
	if exe == "" {
		p, err := os.Executable()
		if err != nil {
			return "", err
		}
		if r, err := filepath.EvalSymlinks(p); err == nil {
			p = r
		}
		exe = p
	}
	if strings.Contains(exe, "go-build") {
		return "", errors.New("当前是 go run 的临时编译产物，请用构建好的 dashbord 程序运行后再开启开机启动")
	}
	return exe, nil
}

func (m *Manager) mode() string {
	switch m.goos() {
	case "linux":
		if m.euid() == 0 {
			return "systemd-system"
		}
		return "systemd-user"
	case "darwin":
		return "launchd"
	}
	return ""
}

func (m *Manager) path() string {
	switch m.mode() {
	case "systemd-system":
		return "/etc/systemd/system/" + unitName
	case "systemd-user":
		return filepath.Join(m.home(), ".config/systemd/user", unitName)
	case "launchd":
		return filepath.Join(m.home(), "Library/LaunchAgents", launchdLabel+".plist")
	}
	return ""
}

func (m *Manager) legacyPlist() string {
	return filepath.Join(m.home(), "Library/LaunchAgents", legacyLaunchdLabel+".plist")
}

// env is what the service inherits: every DASHBORD_* variable plus PATH and TZ, sorted. TZ matters on
// servers, whose system zone is often UTC: schedule reminders and "today" follow the process zone.
func (m *Manager) env() [][2]string {
	var out [][2]string
	for _, kv := range m.environ() {
		k, v, ok := strings.Cut(kv, "=")
		if !ok || strings.ContainsAny(v, "\n\r") {
			continue
		}
		if strings.HasPrefix(k, "DASHBORD_") || k == "PATH" || k == "TZ" {
			out = append(out, [2]string{k, v})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i][0] < out[j][0] })
	return out
}

func (m *Manager) systemctl(ctx context.Context, args ...string) ([]byte, error) {
	if m.mode() == "systemd-user" {
		args = append([]string{"--user"}, args...)
	}
	return m.runner.Run(ctx, cmdkit.Cmd{Name: "systemctl", Args: args})
}

// Status reports whether autostart is registered.
func (m *Manager) Status(ctx context.Context) Status {
	mode := m.mode()
	if mode == "" {
		return Status{Message: "当前系统（" + m.goos() + "）不支持开机启动设置"}
	}
	st := Status{Supported: true, Mode: mode, Path: m.path()}
	exe, err := m.executable()
	if err != nil {
		st.Supported, st.Message = false, err.Error()
		return st
	}
	st.Exec = exe
	switch mode {
	case "launchd":
		_, err := os.Stat(st.Path)
		st.Enabled = err == nil
		if _, err := os.Stat(m.legacyPlist()); err == nil {
			st.Enabled = true
			st.Message = "已通过 make install-launchd 注册（" + legacyLaunchdLabel + "）；在这里重新开启会改用 " + launchdLabel + " 并移除旧的注册"
		}
	default:
		if !m.runner.LookPath("systemctl") {
			return Status{Mode: mode, Message: "未找到 systemctl，开机启动需要 systemd"}
		}
		out, _ := m.systemctl(ctx, "is-enabled", unitName)
		st.Enabled = strings.TrimSpace(string(out)) == "enabled"
		if mode == "systemd-user" {
			st.Linger = m.linger(ctx)
		}
	}
	return st
}

func currentUser() string {
	if u, err := user.Current(); err == nil {
		return u.Username
	}
	return os.Getenv("USER")
}

func (m *Manager) linger(ctx context.Context) bool {
	out, err := m.runner.Run(ctx, cmdkit.Cmd{Name: "loginctl", Args: []string{"show-user", currentUser(), "-p", "Linger", "--value"}})
	return err == nil && strings.TrimSpace(string(out)) == "yes"
}

// Enable writes the service definition and registers it for boot (without starting it now).
func (m *Manager) Enable(ctx context.Context) (string, error) {
	st := m.Status(ctx)
	if !st.Supported {
		return "", errors.New(st.Message)
	}
	if err := os.MkdirAll(filepath.Dir(st.Path), 0o755); err != nil {
		return "", err
	}
	switch st.Mode {
	case "launchd":
		if err := os.WriteFile(st.Path, []byte(m.renderPlist(st.Exec)), 0o600); err != nil {
			return "", err
		}
		// Only the file is removed: a legacy job that is running now (maybe this very panel) keeps
		// running until logout, and only the new agent loads at the next login.
		if err := os.Remove(m.legacyPlist()); err != nil && !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
		return "已注册 LaunchAgent，下次登录本机账户时 dashbord 会自动启动（无人值守的 Mac 请开启自动登录）", nil
	}
	if err := os.WriteFile(st.Path, []byte(m.renderUnit(st.Exec)), 0o600); err != nil {
		return "", err
	}
	if _, err := m.systemctl(ctx, "daemon-reload"); err != nil {
		return "", err
	}
	if _, err := m.systemctl(ctx, "enable", unitName); err != nil {
		return "", err
	}
	if st.Mode == "systemd-system" {
		return "已注册 " + unitName + "，下次开机自动启动", nil
	}
	if m.linger(ctx) {
		return "已注册用户服务 " + unitName + "，下次开机自动启动", nil
	}
	u := currentUser()
	if _, err := m.runner.Run(ctx, cmdkit.Cmd{Name: "loginctl", Args: []string{"enable-linger", u}}); err != nil {
		if _, err := m.runner.Run(ctx, cmdkit.Cmd{Name: "loginctl", Args: []string{"enable-linger", u}, Sudo: true}); err != nil {
			return "已注册用户服务，但开启 linger 失败，目前只会在 " + u + " 登录后启动：" + err.Error(), nil
		}
	}
	return "已注册用户服务 " + unitName + " 并开启 linger，下次开机自动启动（无需登录）", nil
}

// Disable unregisters autostart. It does not stop the running panel.
func (m *Manager) Disable(ctx context.Context) (string, error) {
	st := m.Status(ctx)
	if st.Mode == "" {
		return "", errors.New(st.Message)
	}
	if st.Mode != "launchd" {
		_, _ = m.systemctl(ctx, "disable", unitName)
	}
	if err := os.Remove(st.Path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	if st.Mode == "launchd" {
		if err := os.Remove(m.legacyPlist()); err != nil && !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
	}
	if st.Mode != "launchd" {
		_, _ = m.systemctl(ctx, "daemon-reload")
	}
	return "已关闭开机启动（当前运行中的 dashbord 不受影响）", nil
}

// systemdQuote quotes a value for an Environment= / ExecStart= line.
func systemdQuote(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `"`, `\"`)
	s = strings.ReplaceAll(s, "%", "%%")
	return `"` + s + `"`
}

func (m *Manager) renderUnit(exe string) string {
	var b strings.Builder
	b.WriteString("[Unit]\nDescription=dashbord panel (registered by dashbord)\n")
	b.WriteString("Wants=network-online.target\nAfter=network-online.target\n\n[Service]\nType=simple\n")
	fmt.Fprintf(&b, "ExecStart=%s\n", systemdQuote(exe))
	fmt.Fprintf(&b, "WorkingDirectory=%s\n", systemdQuote(m.dataDir))
	for _, kv := range m.env() {
		fmt.Fprintf(&b, "Environment=%s\n", systemdQuote(kv[0]+"="+kv[1]))
	}
	if m.mode() == "systemd-system" {
		// HOME decides the default data dir; keep it stable when started by the system manager.
		fmt.Fprintf(&b, "Environment=%s\n", systemdQuote("HOME="+m.home()))
	}
	b.WriteString("Restart=on-failure\nRestartSec=5\n")
	// Processes the panel supervises (local services of kind "process") live in this unit's cgroup.
	// Only stop the panel itself so they keep running and are re-adopted from their pidfiles.
	b.WriteString("KillMode=process\n\n[Install]\n")
	if m.mode() == "systemd-system" {
		b.WriteString("WantedBy=multi-user.target\n")
	} else {
		b.WriteString("WantedBy=default.target\n")
	}
	return b.String()
}

func (m *Manager) renderPlist(exe string) string {
	x := html.EscapeString
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key><string>` + launchdLabel + `</string>
  <key>ProgramArguments</key><array><string>` + x(exe) + `</string></array>
  <key>WorkingDirectory</key><string>` + x(m.dataDir) + `</string>
  <key>RunAtLoad</key><true/>
  <key>KeepAlive</key><dict><key>SuccessfulExit</key><false/></dict>
  <key>ThrottleInterval</key><integer>10</integer>
  <key>StandardOutPath</key><string>` + x(filepath.Join(m.dataDir, "dashbord.log")) + `</string>
  <key>StandardErrorPath</key><string>` + x(filepath.Join(m.dataDir, "dashbord.log")) + `</string>
  <key>EnvironmentVariables</key>
  <dict>
`)
	for _, kv := range m.env() {
		fmt.Fprintf(&b, "    <key>%s</key><string>%s</string>\n", x(kv[0]), x(kv[1]))
	}
	b.WriteString("  </dict>\n</dict>\n</plist>\n")
	return b.String()
}

// ---------- HTTP ----------

func (m *Manager) handleGet(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	httpx.WriteJSON(w, http.StatusOK, m.Status(ctx))
}

func (m *Manager) handlePut(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Enabled bool `json:"enabled"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<10)).Decode(&in); err != nil {
		httpx.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "请求格式错误"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	var msg string
	var err error
	if in.Enabled {
		msg, err = m.Enable(ctx)
	} else {
		msg, err = m.Disable(ctx)
	}
	if err != nil {
		httpx.WriteJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"message": msg, "status": m.Status(ctx)})
}
