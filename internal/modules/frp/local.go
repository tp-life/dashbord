package frp

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/user"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"dashbord/internal/cmdkit"
	frpkit "dashbord/internal/frp"
	"dashbord/internal/modules/localsvc"
	"dashbord/internal/store"
)

// The local frpc runs as a user-level service: no root needed (plan B — a separate process,
// controlled through the local services module).
const (
	localUnit  = "dashbord-frpc.service"
	localLabel = "com.dashbord.frpc"
)

// localRef is how the local services module addresses the local frpc.
func (m *Module) localRef() (kind, scope, ref string) {
	if m.goos == "darwin" {
		return store.LocalKindLaunchd, "user", localLabel
	}
	return store.LocalKindSystemd, "user", localUnit
}

func (m *Module) localSupported() error {
	switch m.goos {
	case "linux", "darwin":
	default:
		return fmt.Errorf("本机 frpc 暂只支持 Linux 与 macOS（当前 %s）", m.goos)
	}
	switch m.goarch {
	case "amd64", "arm64", "arm", "386":
		return nil
	}
	return fmt.Errorf("不支持的 CPU 架构: %s", m.goarch)
}

var tagRe = regexp.MustCompile(`^v?(\d+\.\d+\.\d+)$`)

// resolveVersion turns "latest" into the newest release tag (falling back to a pinned version).
func (m *Module) resolveVersion(ctx context.Context, want string, emit func(string)) string {
	if want != "latest" {
		return want
	}
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "https://api.github.com/repos/fatedier/frp/releases/latest", nil)
	req.Header.Set("Accept", "application/vnd.github+json")
	cctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	resp, err := m.http.Do(req.WithContext(cctx))
	if err == nil {
		defer resp.Body.Close()
		var rel struct {
			Tag string `json:"tag_name"`
		}
		if resp.StatusCode == http.StatusOK && json.NewDecoder(resp.Body).Decode(&rel) == nil {
			if mm := tagRe.FindStringSubmatch(rel.Tag); mm != nil {
				return mm[1]
			}
		}
	}
	emit("无法查询最新版本，使用 " + frpkit.FallbackVersion)
	return frpkit.FallbackVersion
}

// installLocalBinary downloads the release archive and installs frpc into the data dir,
// unless the same version is already there.
func (m *Module) installLocalBinary(ctx context.Context, version string, emit func(string)) error {
	bin := m.binPath()
	if out, err := m.runner.Run(ctx, cmdkit.Cmd{Name: bin, Args: []string{"--version"}}); err == nil && strings.TrimSpace(string(out)) == version {
		emit("已安装 frpc " + version + "，跳过下载")
		return nil
	}
	pkg := fmt.Sprintf("frp_%s_%s_%s", version, m.goos, m.goarch)
	url := fmt.Sprintf("https://github.com/fatedier/frp/releases/download/v%s/%s.tar.gz", version, pkg)
	emit("下载 " + url)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	resp, err := m.http.Do(req)
	if err != nil {
		return fmt.Errorf("下载失败: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("下载失败: HTTP %d", resp.StatusCode)
	}
	if err := os.MkdirAll(filepath.Dir(bin), 0o755); err != nil {
		return err
	}
	if err := extractFile(resp.Body, path.Join(pkg, "frpc"), bin); err != nil {
		return err
	}
	emit("已安装 frpc " + version + " → " + bin)
	return nil
}

// extractFile copies one entry of a .tar.gz stream to dst (atomically, mode 0755).
func extractFile(r io.Reader, entry, dst string) error {
	gz, err := gzip.NewReader(r)
	if err != nil {
		return fmt.Errorf("解压失败: %w", err)
	}
	tr := tar.NewReader(gz)
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return fmt.Errorf("安装包中没有 %s", entry)
		}
		if err != nil {
			return fmt.Errorf("解压失败: %w", err)
		}
		if path.Clean(h.Name) != entry || h.Typeflag != tar.TypeReg {
			continue
		}
		tmp := dst + ".tmp"
		f, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
		if err != nil {
			return err
		}
		if _, err := io.Copy(f, io.LimitReader(tr, 200<<20)); err != nil {
			f.Close()
			os.Remove(tmp)
			return err
		}
		if err := f.Close(); err != nil {
			os.Remove(tmp)
			return err
		}
		return os.Rename(tmp, dst)
	}
}

// verifyConfig runs `frpc verify` on a config file.
func (m *Module) verifyConfig(ctx context.Context, cfg string) error {
	out, err := m.runner.Run(ctx, cmdkit.Cmd{Name: m.binPath(), Args: []string{"verify", "-c", cfg}})
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if msg == "" {
			msg = err.Error()
		}
		return fmt.Errorf("frpc 配置校验失败: %s", firstLine(msg))
	}
	return nil
}

// localAPI calls the local frpc admin API.
func (m *Module) localAPI(ctx context.Context, c *store.FrpClient, apiPath string, out any) error {
	cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(cctx, http.MethodGet, fmt.Sprintf("http://127.0.0.1:%d%s", c.AdminPort, apiPath), nil)
	if err != nil {
		return err
	}
	req.SetBasicAuth(c.AdminUser, c.AdminPass)
	resp, err := (&http.Client{}).Do(req) // loopback: never through a proxy
	if err != nil {
		return fmt.Errorf("管理 API 无响应: %w", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("管理 API 返回 HTTP %d: %s", resp.StatusCode, firstLine(string(body)))
	}
	if out != nil {
		return json.Unmarshal(body, out)
	}
	return nil
}

func writeFileAtomic(p string, data []byte, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, data, mode); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}

// applyLocalClient writes the local frpc.toml and hot-reloads it, restoring the previous file
// when verification or the reload fails. A stopped frpc only gets the file.
func (m *Module) applyLocalClient(ctx context.Context, c *store.FrpClient, opts *frpkit.ClientOptions) (string, error) {
	cfg := m.configPath()
	next := cfg + ".new"
	if err := writeFileAtomic(next, []byte(opts.RenderConfig()), 0o600); err != nil {
		return "", err
	}
	if err := m.verifyConfig(ctx, next); err != nil {
		os.Remove(next)
		return "", err
	}
	prev, prevErr := os.ReadFile(cfg)
	if err := os.Rename(next, cfg); err != nil {
		return "", err
	}
	kind, scope, ref := m.localRef()
	if st := m.local.StatusOfRef(ctx, kind, scope, ref); localState(st.State) != stateRunning {
		return "frpc 未在运行，配置已保存，启动后生效", nil
	}
	if err := m.localAPI(ctx, c, "/api/reload", nil); err != nil {
		if prevErr == nil {
			_ = writeFileAtomic(cfg, prev, 0o600)
			_ = m.localAPI(ctx, c, "/api/reload", nil)
		}
		return "", fmt.Errorf("frpc 热加载失败，已还原上一份配置: %w", err)
	}
	return "frpc 配置已热加载", nil
}

// localClientStatus reports the local frpc process state and its proxies.
func (m *Module) localClientStatus(ctx context.Context, c *store.FrpClient) (string, []ClientProxyStatus, error) {
	kind, scope, ref := m.localRef()
	st := m.local.StatusOfRef(ctx, kind, scope, ref)
	state := localState(st.State)
	if state != stateRunning {
		return state, nil, nil
	}
	raw := map[string][]ClientProxyStatus{}
	if err := m.localAPI(ctx, c, "/api/status", &raw); err != nil {
		return state, nil, err
	}
	return state, flattenStatus(raw), nil
}

func localState(s string) string {
	switch s {
	case localsvc.StateRunning, localsvc.StateStarting:
		return stateRunning
	case localsvc.StateStopped, localsvc.StateStopping:
		return stateStopped
	case localsvc.StateFailed:
		return stateFailed
	case localsvc.StateNotFound:
		return stateNotInstalled
	}
	return stateUnknown
}

func (m *Module) userUnitPath() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".config", "systemd", "user", localUnit)
}

func (m *Module) launchAgentPath() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, "Library", "LaunchAgents", localLabel+".plist")
}

func xmlEscape(s string) string {
	r := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;")
	return r.Replace(s)
}

// registerLocalService writes the user unit / LaunchAgent and (re)starts it.
func (m *Module) registerLocalService(ctx context.Context, emit func(string)) error {
	run := func(name string, args ...string) error {
		out, err := m.runner.Run(ctx, cmdkit.Cmd{Name: name, Args: args})
		if err != nil {
			msg := strings.TrimSpace(string(out))
			if msg == "" {
				msg = err.Error()
			}
			return fmt.Errorf("%s %s: %s", name, strings.Join(args, " "), firstLine(msg))
		}
		return nil
	}
	if m.goos == "darwin" {
		plist := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>Label</key><string>%s</string>
	<key>ProgramArguments</key>
	<array><string>%s</string><string>-c</string><string>%s</string></array>
	<key>RunAtLoad</key><true/>
	<key>KeepAlive</key><dict><key>SuccessfulExit</key><false/></dict>
	<key>StandardOutPath</key><string>%s</string>
	<key>StandardErrorPath</key><string>%s</string>
</dict>
</plist>
`, localLabel, xmlEscape(m.binPath()), xmlEscape(m.configPath()), xmlEscape(m.logPath()), xmlEscape(m.logPath()))
		p := m.launchAgentPath()
		if err := writeFileAtomic(p, []byte(plist), 0o644); err != nil {
			return err
		}
		domain := fmt.Sprintf("gui/%d", os.Getuid())
		_ = run("launchctl", "bootout", domain+"/"+localLabel)
		if err := run("launchctl", "bootstrap", domain, p); err != nil {
			return err
		}
		emit("已注册 LaunchAgent " + localLabel + "（登录后自动启动）")
		return nil
	}

	unit := fmt.Sprintf("[Unit]\nDescription=frpc (managed by Dashbord)\nAfter=network-online.target\n\n[Service]\nType=simple\nExecStart=%q -c %q\nRestart=on-failure\nRestartSec=5\n\n[Install]\nWantedBy=default.target\n",
		m.binPath(), m.configPath())
	if err := writeFileAtomic(m.userUnitPath(), []byte(unit), 0o644); err != nil {
		return err
	}
	if err := run("systemctl", "--user", "daemon-reload"); err != nil {
		return err
	}
	if err := run("systemctl", "--user", "enable", localUnit); err != nil {
		return err
	}
	if err := run("systemctl", "--user", "restart", localUnit); err != nil {
		return err
	}
	emit("已注册用户服务 " + localUnit)
	if u, err := user.Current(); err == nil {
		if run("loginctl", "enable-linger", u.Username) == nil {
			emit("已开启 linger：开机后无需登录即可自动启动")
		} else {
			emit("提示：未能开启 linger，frpc 只会在 " + u.Username + " 登录后启动；可手动执行 sudo loginctl enable-linger " + u.Username)
		}
	}
	return nil
}

// ensureLocalServiceListed adds the local frpc to the local services list (once).
func (m *Module) ensureLocalServiceListed() {
	kind, scope, ref := m.localRef()
	list, err := m.st.ListLocalServices()
	if err != nil {
		return
	}
	for _, s := range list {
		if s.Kind == kind && s.Ref == ref && s.Scope == scope {
			return
		}
	}
	svc := store.LocalService{
		Name: "frpc", GroupName: "frp", Kind: kind, Ref: ref, Scope: scope,
		ConfigPaths: []string{m.configPath()}, Notes: "frp 客户端，由 Dashbord「组网 · frp」管理；隧道请在那里编辑",
	}
	if kind == store.LocalKindLaunchd {
		svc.Spec.LogPath = m.logPath()
	}
	_, _ = m.st.CreateLocalService(svc)
}

// installLocal installs the local frpc connected to srv and records it.
func (m *Module) installLocal(ctx context.Context, srv *store.FrpServer, rec *store.FrpClient, version string, emit func(string)) error {
	if err := m.localSupported(); err != nil {
		return err
	}
	var proxies []*store.FrpProxy
	if old, err := m.st.GetFrpClientByHost(""); err == nil {
		if rec.AdminPass == "" {
			rec.AdminUser, rec.AdminPass = old.AdminUser, old.AdminPass
		}
		if proxies, err = m.st.ListFrpProxies(old.ID); err != nil {
			return err
		}
	}
	opts := frpkit.ClientFromRecords(srv, rec, proxies)
	if err := opts.Normalize(); err != nil {
		return err
	}
	rec.Name, rec.AdminPort, rec.AdminUser, rec.AdminPass = opts.User, opts.AdminPort, opts.AdminUser, opts.AdminPass

	version = m.resolveVersion(ctx, version, emit)
	if err := m.installLocalBinary(ctx, version, emit); err != nil {
		return err
	}
	cfg := m.configPath()
	next := cfg + ".new"
	if err := writeFileAtomic(next, []byte(opts.RenderConfig()), 0o600); err != nil {
		return err
	}
	if err := m.verifyConfig(ctx, next); err != nil {
		os.Remove(next)
		return err
	}
	if err := os.Rename(next, cfg); err != nil {
		return err
	}
	emit("配置已写入 " + cfg)
	if err := m.registerLocalService(ctx, emit); err != nil {
		return err
	}
	rec.Version = version
	ready := false
	for i := 0; i < 15 && !ready; i++ {
		if m.localAPI(ctx, rec, "/api/status", nil) == nil {
			ready = true
			break
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
	}
	if !ready {
		return errors.New("frpc 已启动但管理 API 15 秒内未就绪，请在「本机服务」中查看 frpc 日志")
	}
	if err := m.st.UpsertFrpClient(rec); err != nil {
		return err
	}
	m.ensureLocalServiceListed()
	emit(fmt.Sprintf("本机 frpc 已就绪，连接 %s:%d", srv.Addr, srv.BindPort))
	return nil
}

// uninstallLocal stops and removes the local frpc service and binary (config kept as .removed).
func (m *Module) uninstallLocal(ctx context.Context) error {
	if m.goos == "darwin" {
		_, _ = m.runner.Run(ctx, cmdkit.Cmd{Name: "launchctl", Args: []string{"bootout", fmt.Sprintf("gui/%d/%s", os.Getuid(), localLabel)}})
		_ = os.Remove(m.launchAgentPath())
	} else {
		_, _ = m.runner.Run(ctx, cmdkit.Cmd{Name: "systemctl", Args: []string{"--user", "disable", "--now", localUnit}})
		_ = os.Remove(m.userUnitPath())
		_, _ = m.runner.Run(ctx, cmdkit.Cmd{Name: "systemctl", Args: []string{"--user", "daemon-reload"}})
	}
	if _, err := os.Stat(m.configPath()); err == nil {
		_ = os.Rename(m.configPath(), m.configPath()+".removed")
	}
	_ = os.Remove(m.binPath())
	kind, scope, ref := m.localRef()
	if list, err := m.st.ListLocalServices(); err == nil {
		for _, s := range list {
			if s.Kind == kind && s.Ref == ref && s.Scope == scope {
				_ = m.st.DeleteLocalService(s.ID)
			}
		}
	}
	return nil
}
