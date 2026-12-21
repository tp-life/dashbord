package deploy

import (
	"encoding/json"
	"errors"
	"fmt"
	"github.com/tp-life/dashbord/modules/deploy/records"
	"github.com/tp-life/dashbord/modules/hostkit/model"
	"net/http"
	"strings"
	"time"

	"github.com/tp-life/dashbord/modules/deploy/monitor"
	"github.com/tp-life/dashbord/modules/hostkit/frp"
	"github.com/tp-life/dashbord/modules/hostkit/proxynode"
	"github.com/tp-life/dashbord/modules/hostkit/sshkit"
	"github.com/tp-life/dashbord/modules/hostkit/svcmgr"

	"github.com/go-chi/chi/v5"
)

// ComponentItem enriches ComponentStatus with display metadata and host compatibility.
type ComponentItem struct {
	Name        string `json:"name"`
	Label       string `json:"label"`
	Description string `json:"description"`
	Connector   string `json:"connector"`
	ServiceName string `json:"service_name"`
	ConfigPath  string `json:"config_path"`
	Supported   bool   `json:"supported"`
	model.ComponentStatus
}

func buildComponentItems(host *model.Host, c model.HostComponents) []ComponentItem {
	darwin := host != nil && host.IsDarwin()
	frpcSvc, frpcCfg := "frpc.service", frp.FrpcConfig
	if darwin {
		frpcSvc = frp.LaunchdLabel("frpc")
	}
	return []ComponentItem{
		{
			Name:            "tailscale",
			Label:           "Tailscale",
			Description:     "Mesh VPN 组网客户端，免公网直连内网机器",
			Connector:       "tailscale",
			ServiceName:     "tailscaled",
			ConfigPath:      "/var/lib/tailscale",
			Supported:       true,
			ComponentStatus: c.Tailscale,
		},
		{
			Name:            "headscale",
			Label:           "Headscale",
			Description:     "自托管 Tailscale 控制服务器（私有 tailnet）",
			Connector:       "tailscale",
			ServiceName:     "headscale.service",
			ConfigPath:      "/etc/headscale/config.yaml",
			Supported:       !darwin,
			ComponentStatus: c.Headscale,
		},
		{
			Name:            "frps",
			Label:           "frps 服务端",
			Description:     "内网穿透服务端，接收内网 frpc 隧道转发",
			Connector:       "tailscale",
			ServiceName:     "frps.service",
			ConfigPath:      frp.FrpsConfig,
			Supported:       !darwin,
			ComponentStatus: c.Frps,
		},
		{
			Name:            "frpc",
			Label:           "frpc 客户端",
			Description:     "内网穿透客户端，将本机服务暴露至公网 frps",
			Connector:       "tailscale",
			ServiceName:     frpcSvc,
			ConfigPath:      frpcCfg,
			Supported:       true,
			ComponentStatus: c.Frpc,
		},
		{
			Name:            "proxynode",
			Label:           "自建代理节点",
			Description:     "Xray VLESS + Reality 代理节点",
			Connector:       "proxyd",
			ServiceName:     "xray.service",
			ConfigPath:      proxynode.ConfigPath,
			Supported:       !darwin,
			ComponentStatus: c.ProxyNode,
		},
	}
}

func probeComponentsLive(client *sshkit.Client, st records.Records, host *model.Host) (model.HostComponents, error) {
	out, err := client.RunPOSIXScript(monitor.HostProbeScript())
	if err != nil {
		return host.Components, err
	}
	kv, _, comps := monitor.ParseProbeOutput(out)
	if err := st.SetHostComponents(host.ID, comps); err != nil {
		return comps, err
	}
	if ips := monitor.ParseIPs(kv["TS_IPS"]); strings.Join(ips, " ") != strings.Join(host.TailscaleIPs, " ") {
		_ = st.SetHostTailscaleIPs(host.ID, ips)
	}
	return comps, nil
}

// GET /api/hosts/{id}/components
func (s *Server) handleGetHostComponents(w http.ResponseWriter, r *http.Request) {
	hostID := chi.URLParam(r, "id")
	host, err := s.Store.GetHost(hostID)
	if err != nil {
		writeErr(w, http.StatusNotFound, errors.New("未找到目标机器"))
		return
	}
	if r.URL.Query().Get("cached") == "1" {
		writeJSON(w, http.StatusOK, map[string]any{
			"host_id":    host.ID,
			"live":       false,
			"components": host.Components,
			"items":      buildComponentItems(host, host.Components),
		})
		return
	}

	client, err := sshkit.DialContext(r.Context(), host, 12*time.Second)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"host_id":    host.ID,
			"live":       false,
			"error":      err.Error(),
			"components": host.Components,
			"items":      buildComponentItems(host, host.Components),
		})
		return
	}
	defer client.Close()

	comps, probeErr := probeComponentsLive(client, s.Store, host)
	resp := map[string]any{
		"host_id":    host.ID,
		"live":       probeErr == nil,
		"components": comps,
		"items":      buildComponentItems(host, comps),
	}
	if probeErr != nil {
		resp["error"] = probeErr.Error()
	}
	writeJSON(w, http.StatusOK, resp)
}

func buildComponentControlScript(name, action string, darwin bool) (string, error) {
	switch action {
	case "start", "stop", "restart", "uninstall":
	default:
		return "", fmt.Errorf("不支持的操作: %s", action)
	}

	switch name {
	case "headscale":
		if darwin {
			return "", errors.New("macOS 暂不支持托管 Headscale")
		}
		if action == "uninstall" {
			return `set -u
systemctl disable --now headscale >/dev/null 2>&1 || true
if command -v apt-get >/dev/null 2>&1 && dpkg -s headscale >/dev/null 2>&1; then
  DEBIAN_FRONTEND=noninteractive apt-get remove -y headscale >/dev/null 2>&1 || true
fi
rm -f /etc/systemd/system/headscale.service
rm -rf /etc/systemd/system/headscale.service.d/10-dashbord-bind.conf
systemctl daemon-reload >/dev/null 2>&1 || true
if [ -f /etc/caddy/conf.d/headscale.caddy ]; then
  rm -f /etc/caddy/conf.d/headscale.caddy
  if command -v caddy >/dev/null 2>&1; then
` + svcmgr.CaddyReloadIfRunningScript(nil) + `  fi || true
fi
if [ -f /etc/headscale/config.yaml ]; then
  mv -f /etc/headscale/config.yaml /etc/headscale/config.yaml.removed
fi
rm -f /usr/local/bin/headscale /usr/bin/headscale
echo "Headscale 已卸载（原配置已保留为 /etc/headscale/config.yaml.removed）"
`, nil
		}
		return fmt.Sprintf("systemctl %s headscale", action), nil

	case "frps":
		if darwin {
			return "", errors.New("macOS 暂不支持 frps")
		}
		if action == "uninstall" {
			return frp.RenderUninstallScript("frps", false), nil
		}
		return fmt.Sprintf("systemctl %s frps", action), nil

	case "frpc":
		if action == "uninstall" {
			return frp.RenderUninstallScript("frpc", darwin), nil
		}
		return frp.ClientControlScript(action, darwin)

	case "proxynode":
		if darwin {
			return "", errors.New("macOS 暂不支持托管代理节点 (Xray)")
		}
		if action == "uninstall" {
			return `set -u
systemctl disable --now xray >/dev/null 2>&1 || true
rm -f /etc/systemd/system/xray.service /etc/systemd/system/xray@.service
rm -rf /etc/systemd/system/xray.service.d
systemctl daemon-reload >/dev/null 2>&1 || true
if [ -f /usr/local/etc/xray/config.json ]; then
  mv -f /usr/local/etc/xray/config.json /usr/local/etc/xray/config.json.removed
fi
rm -f /usr/local/bin/xray
echo "Xray 代理节点已卸载（原配置已保留为 /usr/local/etc/xray/config.json.removed）"
`, nil
		}
		return fmt.Sprintf("systemctl %s xray", action), nil

	case "tailscale":
		if darwin {
			tsFind := `TS=$(command -v tailscale 2>/dev/null); [ -z "$TS" ] && [ -x /Applications/Tailscale.app/Contents/MacOS/Tailscale ] && TS=/Applications/Tailscale.app/Contents/MacOS/Tailscale; [ -n "$TS" ] || { echo "未找到 tailscale 命令" >&2; exit 1; }`
			switch action {
			case "start":
				return tsFind + "\n\"$TS\" up\n", nil
			case "stop":
				return tsFind + "\n\"$TS\" down\n", nil
			case "restart":
				return tsFind + "\n\"$TS\" down >/dev/null 2>&1 || true\n\"$TS\" up\n", nil
			case "uninstall":
				return "", errors.New("macOS 上的 Tailscale.app 请通过应用商店或 Homebrew 手动卸载")
			}
		}
		switch action {
		case "start":
			return "set -e\nsystemctl start tailscaled\ntailscale up >/dev/null 2>&1 || true\n", nil
		case "stop":
			return "set -e\ntailscale down\n", nil
		case "restart":
			return "set -e\nsystemctl restart tailscaled\n", nil
		case "uninstall":
			return `set -u
tailscale logout >/dev/null 2>&1 || true
systemctl disable --now tailscaled >/dev/null 2>&1 || true
if command -v apt-get >/dev/null 2>&1; then
  DEBIAN_FRONTEND=noninteractive apt-get remove -y tailscale >/dev/null 2>&1 || true
elif command -v dnf >/dev/null 2>&1; then
  dnf remove -y tailscale >/dev/null 2>&1 || true
elif command -v yum >/dev/null 2>&1; then
  yum remove -y tailscale >/dev/null 2>&1 || true
elif command -v pacman >/dev/null 2>&1; then
  pacman -Rns --noconfirm tailscale >/dev/null 2>&1 || true
elif command -v apk >/dev/null 2>&1; then
  apk del tailscale >/dev/null 2>&1 || true
fi
echo "Tailscale 已登出并卸载"
`, nil
		}
	}
	return "", fmt.Errorf("未知组件: %s", name)
}

// POST /api/hosts/{id}/components/{name}/control
func (s *Server) handleControlHostComponent(w http.ResponseWriter, r *http.Request) {
	hostID := chi.URLParam(r, "id")
	name := strings.ToLower(strings.TrimSpace(chi.URLParam(r, "name")))

	var body struct {
		Action  string `json:"action"`
		Confirm bool   `json:"confirm"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10)).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, errors.New("请求格式错误"))
		return
	}
	action := strings.ToLower(strings.TrimSpace(body.Action))
	if action == "uninstall" && !body.Confirm {
		writeErr(w, http.StatusBadRequest, errors.New("卸载组件需要明确确认 (confirm=true)"))
		return
	}

	host, err := s.Store.GetHost(hostID)
	if err != nil {
		writeErr(w, http.StatusNotFound, errors.New("未找到目标机器"))
		return
	}

	client, err := sshkit.DialContext(r.Context(), host, 15*time.Second)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	defer client.Close()

	darwin := frp.IsDarwinHost(client)
	script, err := buildComponentControlScript(name, action, darwin)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}

	out, runErr := client.RunSudo(script)
	if runErr != nil {
		msg := strings.TrimSpace(out)
		if msg == "" {
			msg = runErr.Error()
		}
		writeErr(w, http.StatusBadRequest, fmt.Errorf("执行组件 %s %s 失败: %s", name, action, msg))
		return
	}

	// Clean up related DB records on uninstall when appropriate.
	if action == "uninstall" {
		switch name {
		case "frps":
			if srv, err := s.Store.GetFrpServerByHost(host.ID); err == nil && srv != nil {
				if cnt, _ := s.Store.CountFrpClients(srv.ID); cnt == 0 {
					_ = s.Store.DeleteFrpServer(srv.ID)
				}
			}
		case "frpc":
			if cli, err := s.Store.GetFrpClientByHost(host.ID); err == nil && cli != nil {
				_ = s.Store.DeleteFrpClient(cli.ID)
			}
		case "tailscale":
			_ = s.Store.SetHostTailscaleIPs(host.ID, nil)
		}
	}

	// Wait briefly for systemd/launchd to settle, then re-probe components.
	time.Sleep(400 * time.Millisecond)
	comps, _ := probeComponentsLive(client, s.Store, host)

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":         true,
		"component":  name,
		"action":     action,
		"output":     strings.TrimSpace(out),
		"components": comps,
		"items":      buildComponentItems(host, comps),
	})
}

// GET /api/settings/host-actions
func (s *Server) handleGetHostActionsSettings(w http.ResponseWriter, r *http.Request) {
	settings, err := s.Store.GetHostActionsSettings()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, settings)
}

// PUT /api/settings/host-actions
func (s *Server) handleSaveHostActionsSettings(w http.ResponseWriter, r *http.Request) {
	var raw map[string]json.RawMessage
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&raw); err != nil {
		writeErr(w, http.StatusBadRequest, errors.New("请求格式错误"))
		return
	}
	var in model.HostActionsPrefs
	if nested, ok := raw["prefs"]; ok {
		if err := json.Unmarshal(nested, &in); err != nil {
			writeErr(w, http.StatusBadRequest, errors.New("无效的快捷操作配置"))
			return
		}
	} else {
		buf, _ := json.Marshal(raw)
		if err := json.Unmarshal(buf, &in); err != nil {
			writeErr(w, http.StatusBadRequest, errors.New("无效的快捷操作配置"))
			return
		}
	}
	if _, err := s.Store.SaveHostActionsPrefs(in); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	settings, err := s.Store.GetHostActionsSettings()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, settings)
}

// PATCH /api/init-scripts/{id}/quick
func (s *Server) handlePatchInitScriptQuick(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var body struct {
		PinnedToHostMenu *bool  `json:"pinned_to_host_menu"`
		ExecMode         string `json:"exec_mode"`
		SortOrder        *int   `json:"sort_order"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, errors.New("请求格式错误"))
		return
	}
	cur, err := s.Store.GetInitScript(id)
	if err != nil {
		if errors.Is(err, model.ErrNotFound) {
			writeErr(w, http.StatusNotFound, errors.New("未找到脚本"))
			return
		}
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	pinned := cur.PinnedToHostMenu
	if body.PinnedToHostMenu != nil {
		pinned = *body.PinnedToHostMenu
	}
	sc, err := s.Store.UpdateInitScriptQuickMeta(id, pinned, body.ExecMode, body.SortOrder)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, sc)
}
