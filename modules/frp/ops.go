package frp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/tp-life/dashbord/modules/hostkit/cmdkit"
	frpkit "github.com/tp-life/dashbord/modules/hostkit/frp"
	"github.com/tp-life/dashbord/modules/hostkit/sshkit"
	"github.com/tp-life/dashbord/pkg/workbench/httpx"

	"github.com/go-chi/chi/v5"
)

func (m *Module) mountOps(r chi.Router) {
	r.Post("/frp/servers/{id}/control", m.handleServerControl)
	r.Get("/frp/servers/{id}/logs", m.handleServerLogs)
	r.Get("/frp/clients/{id}/logs", m.handleClientLogs)
	r.Get("/frp/releases/check", m.handleCheckReleases)
	r.Post("/frp/servers/{id}/upgrade", m.handleUpgradeServer)
	r.Post("/frp/clients/{id}/upgrade", m.handleUpgradeClient)
	r.Post("/frp/servers/{id}/export-external", m.handleExportExternal)
}

// ---------- Server control (systemd / docker) ----------

func (m *Module) handleServerControl(w http.ResponseWriter, r *http.Request) {
	srv, err := m.st.GetFrpServer(chi.URLParam(r, "id"))
	if err != nil {
		httpx.WriteErr(w, http.StatusNotFound, errors.New("未找到该服务端"))
		return
	}
	if srv.External {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("外部服务端不由 Dashbord 控制"))
		return
	}
	var body struct {
		Action string `json:"action"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	switch body.Action {
	case "start", "stop", "restart":
	default:
		httpx.WriteErr(w, http.StatusBadRequest, fmt.Errorf("不支持的操作: %s", body.Action))
		return
	}

	unlock := m.lockKey("server:" + srv.ID)
	defer unlock()
	ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
	defer cancel()
	client, err := m.dialHost(ctx, srv.HostID)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadGateway, err)
		return
	}
	defer client.Close()

	var cmd string
	svc := strings.TrimSpace(srv.Service)
	switch {
	case strings.HasPrefix(svc, "docker:"):
		cname := strings.TrimSpace(strings.TrimPrefix(svc, "docker:"))
		cmd = fmt.Sprintf("docker %s %s", body.Action, sshkit.ShellQuote(cname))
	case strings.HasPrefix(svc, "systemd:"):
		unit := strings.TrimSpace(strings.TrimPrefix(svc, "systemd:"))
		cmd = fmt.Sprintf("systemctl %s %s", body.Action, sshkit.ShellQuote(unit))
	case srv.Managed || svc == "":
		cmd = fmt.Sprintf("systemctl %s frps", body.Action)
	default:
		httpx.WriteErr(w, http.StatusBadRequest, fmt.Errorf("当前服务类型（%s）不支持直接启停，请在机器上手动管理", svc))
		return
	}

	if out, err := client.RunSudo(cmd); err != nil {
		httpx.WriteErr(w, http.StatusBadGateway, fmt.Errorf("%s frps 失败: %s", body.Action, firstLine(lastLines(out, err))))
		return
	}
	m.emitChanged("变更 FRP 服务端运行态")
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// ---------- Live logs (server & client) ----------

func parseLogLines(r *http.Request) int {
	n, _ := strconv.Atoi(r.URL.Query().Get("lines"))
	if n <= 0 {
		n = 150
	}
	if n > 500 {
		n = 500
	}
	return n
}

func (m *Module) handleServerLogs(w http.ResponseWriter, r *http.Request) {
	srv, err := m.st.GetFrpServer(chi.URLParam(r, "id"))
	if err != nil {
		httpx.WriteErr(w, http.StatusNotFound, errors.New("未找到该服务端"))
		return
	}
	if srv.External {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("外部服务端无法读取日志"))
		return
	}
	lines := parseLogLines(r)
	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()
	client, err := m.dialHost(ctx, srv.HostID)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadGateway, err)
		return
	}
	defer client.Close()

	svc := strings.TrimSpace(srv.Service)
	var cmd, source string
	switch {
	case strings.HasPrefix(svc, "docker:"):
		cname := strings.TrimSpace(strings.TrimPrefix(svc, "docker:"))
		cmd = fmt.Sprintf("docker logs --tail %d %s 2>&1", lines, sshkit.ShellQuote(cname))
		source = "docker:" + cname
	case strings.HasPrefix(svc, "systemd:"):
		unit := strings.TrimSpace(strings.TrimPrefix(svc, "systemd:"))
		cmd = fmt.Sprintf("journalctl -u %s -n %d --no-pager 2>&1", sshkit.ShellQuote(unit), lines)
		source = "systemd:" + unit
	default:
		cmd = fmt.Sprintf("journalctl -u frps -n %d --no-pager 2>&1", lines)
		source = "systemd:frps"
	}
	out, err := client.RunSudo(cmd)
	if err != nil && strings.TrimSpace(out) == "" {
		httpx.WriteErr(w, http.StatusBadGateway, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"logs": out, "source": source})
}

func (m *Module) handleClientLogs(w http.ResponseWriter, r *http.Request) {
	c, err := m.st.GetFrpClient(chi.URLParam(r, "id"))
	if err != nil {
		httpx.WriteErr(w, http.StatusNotFound, errors.New("未找到该客户端"))
		return
	}
	lines := parseLogLines(r)
	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()

	if c.IsLocal() {
		if m.goos == "darwin" {
			p := m.logPathOf(c)
			txt := readTailLines(p, lines)
			httpx.WriteJSON(w, http.StatusOK, map[string]any{"logs": txt, "source": p})
			return
		}
		unit := m.localUnitOf(c)
		out, err := m.runner.Run(ctx, cmdkit.Cmd{Name: "journalctl", Args: []string{"--user", "-u", unit, "-n", strconv.Itoa(lines), "--no-pager"}})
		if err != nil && len(out) == 0 {
			httpx.WriteErr(w, http.StatusBadGateway, err)
			return
		}
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"logs": string(out), "source": "systemd --user " + unit})
		return
	}

	client, err := m.dialHost(ctx, c.HostID)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadGateway, err)
		return
	}
	defer client.Close()
	if frpkit.IsDarwinHost(client) {
		cmd := fmt.Sprintf("tail -n %d /var/log/dashbord/frpc.log 2>&1 || true", lines)
		out, _ := client.RunSudo(cmd)
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"logs": out, "source": "/var/log/dashbord/frpc.log"})
		return
	}
	cmd := fmt.Sprintf("journalctl -u frpc -n %d --no-pager 2>&1", lines)
	out, err := client.RunSudo(cmd)
	if err != nil && strings.TrimSpace(out) == "" {
		httpx.WriteErr(w, http.StatusBadGateway, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"logs": out, "source": "systemd:frpc"})
}

func readTailLines(p string, maxLines int) string {
	data, err := os.ReadFile(p)
	if err != nil {
		return ""
	}
	// Cap huge macOS log files defensively.
	if len(data) > 512<<10 {
		data = data[len(data)-(512<<10):]
	}
	all := strings.Split(string(data), "\n")
	if len(all) > maxLines {
		all = all[len(all)-maxLines:]
	}
	return strings.Join(all, "\n")
}

// ---------- Release version check & in-place upgrade ----------

func (m *Module) handleCheckReleases(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	latest := ""
	if m.releases != nil {
		latest = m.releases.Latest(ctx)
	}
	if latest == "" {
		latest = frpkit.FallbackVersion
	}
	servers, _ := m.st.ListFrpServers()
	clients, _ := m.st.ListFrpClients()
	srvUp := map[string]bool{}
	for _, s := range servers {
		if s.Managed && !s.External && s.Version != "" && s.Version != latest {
			srvUp[s.ID] = true
		}
	}
	cliUp := map[string]bool{}
	for _, c := range clients {
		if c.BinPath == "" && c.Version != "" && c.Version != latest {
			cliUp[c.ID] = true
		}
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"latest":            latest,
		"server_upgradable": srvUp,
		"client_upgradable": cliUp,
	})
}

func (m *Module) handleUpgradeServer(w http.ResponseWriter, r *http.Request) {
	srv, err := m.st.GetFrpServer(chi.URLParam(r, "id"))
	if err != nil {
		httpx.WriteErr(w, http.StatusNotFound, errors.New("未找到该服务端"))
		return
	}
	if srv.External || !srv.Managed {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("仅 Dashbord 托管安装的 frps 支持原地升级"))
		return
	}
	var body struct {
		Version string `json:"version"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	ver, err := frpkit.NormalizeVersion(body.Version)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}

	unlock := m.lockKey("server:" + srv.ID)
	defer unlock()
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Minute)
	defer cancel()
	if ver == "latest" && m.releases != nil {
		if l := m.releases.Latest(ctx); l != "" {
			ver = l
		} else {
			ver = frpkit.FallbackVersion
		}
	}
	client, err := m.dialHost(ctx, srv.HostID)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadGateway, err)
		return
	}
	defer client.Close()

	archOut, _ := client.Run("uname -m")
	goarch := normalizeRemoteArch(strings.TrimSpace(archOut))
	pkg, err := m.releases.Fetch(ctx, ver, "linux", goarch, func(string) {})
	if err != nil {
		httpx.WriteErr(w, http.StatusBadGateway, fmt.Errorf("下载 frp %s 失败: %w", ver, err))
		return
	}
	remoteTar := fmt.Sprintf("/tmp/dashbord-frp-upgrade-%s.tar.gz", ver)
	if err := client.UploadFile(ctx, pkg.Path, remoteTar, nil); err != nil {
		httpx.WriteErr(w, http.StatusBadGateway, fmt.Errorf("上传安装包失败: %w", err))
		return
	}
	script := fmt.Sprintf(`set -euo pipefail
TAR=%s
trap 'rm -f "$TAR"' EXIT
GOT=$(sha256sum "$TAR" | awk '{print $1}')
if [ "$GOT" != %s ]; then echo "SHA256 校验失败" >&2; exit 1; fi
TMP=$(mktemp -d)
trap 'rm -rf "$TMP" "$TAR"' EXIT
tar -xzf "$TAR" -C "$TMP"
NEWBIN="$TMP/%s/frps"
cp -a /usr/local/bin/frps /usr/local/bin/frps.bak-upgrade
install -m 0755 "$NEWBIN" /usr/local/bin/frps
if ! /usr/local/bin/frps verify -c /etc/frp/frps.toml >&2; then
  mv -f /usr/local/bin/frps.bak-upgrade /usr/local/bin/frps
  echo "新版本配置校验失败，已自动回滚" >&2
  exit 1
fi
if ! systemctl restart frps; then
  mv -f /usr/local/bin/frps.bak-upgrade /usr/local/bin/frps
  systemctl restart frps || true
  echo "新版本启动失败，已自动回滚" >&2
  exit 1
fi
rm -f /usr/local/bin/frps.bak-upgrade
echo "__FRP_VERSION__=$(/usr/local/bin/frps --version)"
`, sshkit.ShellQuote(remoteTar), sshkit.ShellQuote(pkg.SHA256), pkg.Name)

	out, err := client.RunSudoStream(ctx, script, nil)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadGateway, fmt.Errorf("升级失败: %s", firstLine(lastLines(out, err))))
		return
	}
	if actual := frpkit.ParseVersionMarker(out); actual != "" {
		srv.Version = actual
	} else {
		srv.Version = ver
	}
	_ = m.st.UpsertFrpServer(srv)
	m.emitChanged("升级 FRP 服务端")
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"version": srv.Version})
}

func (m *Module) handleUpgradeClient(w http.ResponseWriter, r *http.Request) {
	c, err := m.st.GetFrpClient(chi.URLParam(r, "id"))
	if err != nil {
		httpx.WriteErr(w, http.StatusNotFound, errors.New("未找到该客户端"))
		return
	}
	if c.BinPath != "" {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("该客户端使用自定义本机 frpc 路径，请自行升级"))
		return
	}
	var body struct {
		Version string `json:"version"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	ver, err := frpkit.NormalizeVersion(body.Version)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}

	unlock := m.lockKey("client:" + c.ID)
	defer unlock()
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Minute)
	defer cancel()
	if ver == "latest" && m.releases != nil {
		if l := m.releases.Latest(ctx); l != "" {
			ver = l
		} else {
			ver = frpkit.FallbackVersion
		}
	}

	if c.IsLocal() {
		pkg, err := m.releases.Fetch(ctx, ver, m.goos, m.goarch, func(string) {})
		if err != nil {
			httpx.WriteErr(w, http.StatusBadGateway, fmt.Errorf("下载 frp %s 失败: %w", ver, err))
			return
		}
		bin := m.binPath()
		f, err := os.Open(pkg.Path)
		if err != nil {
			httpx.WriteErr(w, http.StatusInternalServerError, err)
			return
		}
		err = extractFile(f, path.Join(pkg.Name, "frpc"), bin)
		f.Close()
		if err != nil {
			httpx.WriteErr(w, http.StatusInternalServerError, err)
			return
		}
		// Restart every local frpc instance sharing Dashbord's frpc binary.
		locals, _ := m.st.ListFrpClientsByHost("")
		for _, lc := range locals {
			if lc.BinPath != "" {
				continue
			}
			kind, scope, ref := m.localRefOf(lc)
			_, _ = m.local.ControlRef(ctx, kind, scope, ref, "restart")
			lc.Version = ver
			_ = m.st.UpsertFrpClient(lc)
		}
		m.emitChanged("升级本机 FRP 客户端")
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"version": ver})
		return
	}

	client, err := m.dialHost(ctx, c.HostID)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadGateway, err)
		return
	}
	defer client.Close()
	goos := "linux"
	if frpkit.IsDarwinHost(client) {
		goos = "darwin"
	}
	archOut, _ := client.Run("uname -m")
	goarch := normalizeRemoteArch(strings.TrimSpace(archOut))
	pkg, err := m.releases.Fetch(ctx, ver, goos, goarch, func(string) {})
	if err != nil {
		httpx.WriteErr(w, http.StatusBadGateway, fmt.Errorf("下载 frp %s 失败: %w", ver, err))
		return
	}
	remoteTar := fmt.Sprintf("/tmp/dashbord-frpc-upgrade-%s.tar.gz", ver)
	if err := client.UploadFile(ctx, pkg.Path, remoteTar, nil); err != nil {
		httpx.WriteErr(w, http.StatusBadGateway, fmt.Errorf("上传安装包失败: %w", err))
		return
	}
	restartCmd := "systemctl restart frpc"
	if goos == "darwin" {
		restartCmd = "launchctl kickstart -k system/com.dashbord.frpc"
	}
	script := fmt.Sprintf(`set -euo pipefail
TAR=%s
TMP=$(mktemp -d)
trap 'rm -rf "$TMP" "$TAR"' EXIT
tar -xzf "$TAR" -C "$TMP"
cp -a /usr/local/bin/frpc /usr/local/bin/frpc.bak-upgrade
install -m 0755 "$TMP/%s/frpc" /usr/local/bin/frpc
if ! %s; then
  mv -f /usr/local/bin/frpc.bak-upgrade /usr/local/bin/frpc
  %s || true
  echo "重启失败，已回滚旧版本" >&2
  exit 1
fi
rm -f /usr/local/bin/frpc.bak-upgrade
echo "__FRP_VERSION__=$(/usr/local/bin/frpc --version)"
`, sshkit.ShellQuote(remoteTar), pkg.Name, restartCmd, restartCmd)
	out, err := client.RunSudoStream(ctx, script, nil)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadGateway, fmt.Errorf("升级失败: %s", firstLine(lastLines(out, err))))
		return
	}
	if actual := frpkit.ParseVersionMarker(out); actual != "" {
		c.Version = actual
	} else {
		c.Version = ver
	}
	_ = m.st.UpsertFrpClient(c)
	m.emitChanged("升级远端 FRP 客户端")
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"version": c.Version})
}

func normalizeRemoteArch(m string) string {
	switch strings.ToLower(m) {
	case "x86_64", "amd64":
		return "amd64"
	case "aarch64", "arm64":
		return "arm64"
	case "armv7l", "armv6l", "arm":
		return "arm"
	case "i386", "i686":
		return "386"
	}
	return "amd64"
}

// ---------- External device config export (Windows / NAS / Router / Docker) ----------

func (m *Module) handleExportExternal(w http.ResponseWriter, r *http.Request) {
	srv, err := m.st.GetFrpServer(chi.URLParam(r, "id"))
	if err != nil {
		httpx.WriteErr(w, http.StatusNotFound, errors.New("未找到该服务端"))
		return
	}
	var body struct {
		DeviceName   string `json:"device_name"`
		IncludeToken bool   `json:"include_token"`
		Preset       string `json:"preset"` // ssh | rdp | web | empty
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	user := strings.TrimSpace(body.DeviceName)
	if user == "" || frpkit.CheckName(user) != nil {
		user = "nas-device"
	}
	tok := "<请替换为服务端 Token>"
	if body.IncludeToken && srv.Token != "" {
		tok = srv.Token
	}

	var toml strings.Builder
	fmt.Fprintf(&toml, "# Dashbord 导出的外部设备 frpc.toml（服务端 %s:%d）\n", srv.Addr, srv.BindPort)
	fmt.Fprintf(&toml, "serverAddr = %q\n", srv.Addr)
	fmt.Fprintf(&toml, "serverPort = %d\n", srv.BindPort)
	if srv.Token != "" {
		fmt.Fprintf(&toml, "auth.method = \"token\"\n")
		fmt.Fprintf(&toml, "auth.token = %q\n", tok)
	}
	fmt.Fprintf(&toml, "user = %q\n", user)
	fmt.Fprintf(&toml, "loginFailExit = false\n\n")
	switch body.Preset {
	case "rdp":
		fmt.Fprintf(&toml, "[[proxies]]\nname = \"rdp\"\ntype = \"tcp\"\nlocalIP = \"127.0.0.1\"\nlocalPort = 3389\nremotePort = 6389\ntransport.useEncryption = true\ntransport.useCompression = true\n")
	case "web":
		if srv.SubdomainHost != "" {
			fmt.Fprintf(&toml, "[[proxies]]\nname = \"web\"\ntype = \"http\"\nlocalIP = \"127.0.0.1\"\nlocalPort = 8080\nsubdomain = %q\n", user)
		} else {
			fmt.Fprintf(&toml, "[[proxies]]\nname = \"web\"\ntype = \"tcp\"\nlocalIP = \"127.0.0.1\"\nlocalPort = 8080\nremotePort = 6080\n")
		}
	default:
		fmt.Fprintf(&toml, "[[proxies]]\nname = \"ssh\"\ntype = \"tcp\"\nlocalIP = \"127.0.0.1\"\nlocalPort = 22\nremotePort = 6022\ntransport.useEncryption = true\n")
	}

	compose := fmt.Sprintf(`services:
  frpc:
    image: snowdreamtech/frpc:latest
    container_name: frpc-%s
    restart: unless-stopped
    network_mode: host
    volumes:
      - ./frpc.toml:/etc/frp/frpc.toml:ro
`, user)

	ver := srv.Version
	if ver == "" {
		ver = frpkit.FallbackVersion
	}
	cliCmd := fmt.Sprintf("# 将上方内容保存为 frpc.toml 后运行：\nfrpc -c ./frpc.toml\n# 或使用 Docker：\ndocker compose up -d\n# 官方发布页：https://github.com/fatedier/frp/releases/tag/v%s", ver)

	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"frpc_toml":      toml.String(),
		"docker_compose": compose,
		"cli_hint":       cliCmd,
		"config_dir":     filepath.Base(m.dataDir),
	})
}
