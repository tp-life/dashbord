package deploy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/tp-life/workbench/broker"

	deploymodel "dashbord/modules/deploy/model"
	"dashbord/modules/deploy/monitor"
	"dashbord/modules/deploy/records"
	"dashbord/modules/hostkit/model"
	"dashbord/modules/hostkit/proxynode"
	"dashbord/modules/hostkit/sshkit"
	"dashbord/modules/hostkit/svcmgr"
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
	deploymodel.ComponentStatus
}

// buildComponentItems 接收 ctx（请求上下文）、host（目标主机）及 c（巡检状态），返回面板条目。
// 穿透模块不可用时保留已采集的运行状态，不推断服务名、配置路径或提供控制操作。
func (s *Server) buildComponentItems(ctx context.Context, host *deploymodel.Host, c deploymodel.HostComponents) []ComponentItem {
	darwin := host != nil && host.IsDarwin()
	meta, metaErr := s.frpComponent(ctx, nil, map[string]any{"op": "describe", "darwin": darwin})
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
			ConfigPath:      meta.ServerConfig,
			Supported:       metaErr == nil && !darwin,
			ComponentStatus: c.Frps,
		},
		{
			Name:            "frpc",
			Label:           "frpc 客户端",
			Description:     "内网穿透客户端，将本机服务暴露至公网 frps",
			Connector:       "tailscale",
			ServiceName:     meta.ClientService,
			ConfigPath:      meta.ClientConfig,
			Supported:       metaErr == nil,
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

// probeComponentsLive 接收 ctx（请求上下文）、client（连接）、st（部署仓储）、host（主机），返回巡检结果及执行或保存错误。单次更新主机缓存，不持有跨网络事务。
func (s *Server) probeComponentsLive(ctx context.Context, client *sshkit.Client, st records.Records, host *deploymodel.Host) (deploymodel.HostComponents, error) {
	out, err := client.RunPOSIXScript(monitor.HostProbeScript())
	if err != nil {
		return host.Components, err
	}
	kv, _, comps := monitor.ParseProbeOutput(out)
	comps, complete := monitor.RefreshComponents(ctx, client, comps, host.Components, s.probeFRP)
	saved, err := st.SaveHostProbeComponents(host.ID, comps, complete)
	if err != nil {
		return comps, err
	}
	if ips := monitor.ParseIPs(kv["TS_IPS"]); strings.Join(ips, " ") != strings.Join(host.TailscaleIPs, " ") {
		_ = st.SetHostTailscaleIPs(host.ID, ips)
	}
	return saved, nil
}

// handleGetHostComponents 接收 w（响应）和 r（请求），无返回值。读取失败返回错误，连接不可用时返回上次巡检结果。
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
			"items":      s.buildComponentItems(r.Context(), host, host.Components),
		})
		return
	}

	// 每次操作独占会话通道，归还租约时保留其他请求共用的传输连接。
	client, release, err := s.ensureSFTPPool().AcquireSSH(r.Context(), host.Connection(), 12*time.Second)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"host_id":    host.ID,
			"live":       false,
			"error":      err.Error(),
			"components": host.Components,
			"items":      s.buildComponentItems(r.Context(), host, host.Components),
		})
		return
	}
	defer release()

	comps, probeErr := s.probeComponentsLive(r.Context(), client, s.Store, host)
	resp := map[string]any{
		"host_id":    host.ID,
		"live":       probeErr == nil,
		"components": comps,
		"items":      s.buildComponentItems(r.Context(), host, comps),
	}
	if probeErr != nil {
		resp["error"] = probeErr.Error()
	}
	writeJSON(w, http.StatusOK, resp)
}

// buildComponentControlScript 接收 name、action（组件名、动作）及 darwin（平台），返回部署自有组件脚本，不支持的操作返回错误。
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

// handleControlHostComponent 接收 w（HTTP 响应）与 r（请求），无返回值。鉴权、确认和执行失败通过 HTTP 报告。
// 在获取 SSH 连接之前先判断可选提供者的状态，执行时由总线再次校验，停用时不运行任何后备脚本。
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
	isFrp := name == "frps" || name == "frpc"
	if isFrp && !broker.Available(s.bus, frpComponentV1) {
		writeErr(w, http.StatusServiceUnavailable, errors.New("穿透组件未启用"))
		return
	}
	if action == "uninstall" && !body.Confirm {
		writeErr(w, http.StatusBadRequest, errors.New("卸载组件需要明确确认 (confirm=true)"))
		return
	}

	host, err := s.Store.GetHost(hostID)
	if err != nil {
		writeErr(w, http.StatusNotFound, errors.New("未找到目标机器"))
		return
	}

	// 每次操作独占会话通道，归还租约时保留其他请求共用的传输连接。
	client, release, err := s.ensureSFTPPool().AcquireSSH(r.Context(), host.Connection(), 15*time.Second)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	defer release()

	var out string
	if isFrp {
		result, err := s.frpComponent(r.Context(), client, map[string]any{"op": "control", "name": name, "action": action, "confirm": body.Confirm})
		if err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		out = result.Output
	} else {
		script, err := buildComponentControlScript(name, action, sshkit.IsDarwinHost(client))
		if err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		out, err = client.RunSudo(script)
		if err != nil {
			msg := strings.TrimSpace(out)
			if msg == "" {
				msg = err.Error()
			}
			writeErr(w, http.StatusBadRequest, fmt.Errorf("执行组件 %s %s 失败: %s", name, action, msg))
			return
		}
		if action == "uninstall" && name == "tailscale" {
			_ = s.Store.SetHostTailscaleIPs(host.ID, nil)
		}
	}
	// 平台服务状态切换存在短暂延迟，等候后再向面板返回巡检结果。
	time.Sleep(400 * time.Millisecond)
	comps, _ := s.probeComponentsLive(r.Context(), client, s.Store, host)

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":         true,
		"component":  name,
		"action":     action,
		"output":     strings.TrimSpace(out),
		"components": comps,
		"items":      s.buildComponentItems(r.Context(), host, comps),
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
	var in deploymodel.HostActionsPrefs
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
