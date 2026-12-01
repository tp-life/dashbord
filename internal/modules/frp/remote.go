package frp

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	frpkit "dashbord/internal/frp"
	"dashbord/internal/sshkit"
	"dashbord/internal/store"
)

// dialHost opens an SSH connection to a managed host.
func (m *Module) dialHost(ctx context.Context, hostID string) (*sshkit.Client, error) {
	h, err := m.st.GetHost(hostID)
	if err != nil {
		return nil, fmt.Errorf("找不到所在机器（可能已从部署模块删除）")
	}
	return sshkit.DialContext(ctx, h, 15*time.Second)
}

// remoteAPI GETs a loopback frp admin API on the host through SSH and decodes the JSON reply.
func remoteAPI(client *sshkit.Client, port int, user, pass, path string, out any) error {
	cmd := fmt.Sprintf("%s --max-time 5 http://127.0.0.1:%d%s\n", frpkit.CurlAuth(user, pass), port, path)
	raw, err := client.RunPOSIXScript(cmd)
	if err != nil {
		msg := firstLine(raw)
		if msg == "" {
			msg = err.Error()
		}
		return fmt.Errorf("管理 API 无响应（%s）", msg)
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal([]byte(raw), out); err != nil {
		return fmt.Errorf("管理 API 返回格式异常: %w", err)
	}
	return nil
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	if len(s) > 200 {
		s = s[:200] + "…"
	}
	return s
}

// ServerInfo is the subset of frps /api/serverinfo shown in the UI.
type ServerInfo struct {
	Version         string         `json:"version"`
	TotalTrafficIn  int64          `json:"totalTrafficIn"`
	TotalTrafficOut int64          `json:"totalTrafficOut"`
	CurConns        int            `json:"curConns"`
	ClientCounts    int            `json:"clientCounts"`
	ProxyTypeCount  map[string]int `json:"proxyTypeCount"`
}

// ServerProxy is one proxy as frps reports it (name carries the client's user prefix).
type ServerProxy struct {
	Name            string `json:"name"`
	Type            string `json:"type"`
	Status          string `json:"status"` // online | offline
	TodayTrafficIn  int64  `json:"todayTrafficIn"`
	TodayTrafficOut int64  `json:"todayTrafficOut"`
	CurConns        int    `json:"curConns"`
	LastStartTime   string `json:"lastStartTime"`
	ClientVersion   string `json:"clientVersion"`
}

// serverLive reads an frps's info and proxies through SSH.
func (m *Module) serverLive(ctx context.Context, srv *store.FrpServer) (*ServerInfo, []ServerProxy, error) {
	client, err := m.dialHost(ctx, srv.HostID)
	if err != nil {
		return nil, nil, err
	}
	defer client.Close()
	var info ServerInfo
	if err := remoteAPI(client, srv.DashboardPort, srv.DashboardUser, srv.DashboardPass, "/api/serverinfo", &info); err != nil {
		return nil, nil, err
	}
	var all []ServerProxy
	for _, t := range []string{frpkit.TypeTCP, frpkit.TypeUDP, frpkit.TypeHTTP} {
		var res struct {
			Proxies []ServerProxy `json:"proxies"`
		}
		if err := remoteAPI(client, srv.DashboardPort, srv.DashboardUser, srv.DashboardPass, "/api/proxy/"+t, &res); err != nil {
			continue
		}
		for i := range res.Proxies {
			res.Proxies[i].Type = t
		}
		all = append(all, res.Proxies...)
	}
	return &info, all, nil
}

// ClientProxyStatus is one proxy as frpc reports it.
type ClientProxyStatus struct {
	Name       string `json:"name"`
	Type       string `json:"type"`
	Status     string `json:"status"` // running | start error | wait start | check failed | closed
	Err        string `json:"err"`
	LocalAddr  string `json:"local_addr"`
	RemoteAddr string `json:"remote_addr"`
}

func flattenStatus(raw map[string][]ClientProxyStatus) []ClientProxyStatus {
	out := []ClientProxyStatus{}
	for _, list := range raw {
		out = append(out, list...)
	}
	return out
}

// remoteClientStatus reads a remote frpc's proxy status through SSH.
func (m *Module) remoteClientStatus(ctx context.Context, c *store.FrpClient) (string, []ClientProxyStatus, error) {
	client, err := m.dialHost(ctx, c.HostID)
	if err != nil {
		return stateUnknown, nil, err
	}
	defer client.Close()
	active, _ := client.Run("systemctl is-active frpc 2>/dev/null || true")
	state := svcState(strings.TrimSpace(active))
	if state != stateRunning {
		return state, nil, nil
	}
	raw := map[string][]ClientProxyStatus{}
	if err := remoteAPI(client, c.AdminPort, c.AdminUser, c.AdminPass, "/api/status", &raw); err != nil {
		return state, nil, err
	}
	return state, flattenStatus(raw), nil
}

// Client process states reported to the UI.
const (
	stateRunning      = "running"
	stateStopped      = "stopped"
	stateFailed       = "failed"
	stateNotInstalled = "not_installed"
	stateUnknown      = "unknown"
)

func svcState(systemctlActive string) string {
	switch systemctlActive {
	case "active", "activating", "reloading":
		return stateRunning
	case "failed":
		return stateFailed
	case "inactive", "deactivating":
		return stateStopped
	}
	return stateUnknown
}

// applyRemoteClient pushes a remote client's config and hot-reloads it.
func (m *Module) applyRemoteClient(ctx context.Context, c *store.FrpClient, opts *frpkit.ClientOptions) (string, error) {
	client, err := m.dialHost(ctx, c.HostID)
	if err != nil {
		return "", err
	}
	defer client.Close()
	out, err := client.RunSudoStream(ctx, opts.RenderClientApplyScript(), nil)
	if err != nil {
		return "", fmt.Errorf("%s", strings.TrimSpace(lastLines(out, err)))
	}
	return lastLine(out), nil
}

// controlRemoteClient runs systemctl start|stop|restart frpc on the host.
func (m *Module) controlRemoteClient(ctx context.Context, c *store.FrpClient, action string) error {
	client, err := m.dialHost(ctx, c.HostID)
	if err != nil {
		return err
	}
	defer client.Close()
	if _, err := client.RunSudo("systemctl " + action + " frpc"); err != nil {
		return fmt.Errorf("systemctl %s frpc 失败: %s", action, firstLine(err.Error()))
	}
	return nil
}

// applyCaddy refreshes the frps host's Caddy site with the server's HTTP tunnel subdomains.
func (m *Module) applyCaddy(ctx context.Context, srv *store.FrpServer) error {
	if srv.SubdomainHost == "" {
		return nil
	}
	proxies, err := m.st.ListFrpProxiesOfServer(srv.ID)
	if err != nil {
		return err
	}
	site := frpkit.RenderCaddySite(srv.SubdomainHost, frpkit.ServerSubdomains(proxies), srv.VhostHTTPPort)
	client, err := m.dialHost(ctx, srv.HostID)
	if err != nil {
		return err
	}
	defer client.Close()
	if out, err := client.RunSudoStream(ctx, frpkit.RenderCaddyApplyScript(site), nil); err != nil {
		return fmt.Errorf("%s", strings.TrimSpace(lastLines(out, err)))
	}
	return nil
}

// uninstallRemote removes frps / frpc from a host.
func (m *Module) uninstallRemote(ctx context.Context, hostID, bin string) error {
	client, err := m.dialHost(ctx, hostID)
	if err != nil {
		return err
	}
	defer client.Close()
	if out, err := client.RunSudoStream(ctx, frpkit.RenderUninstallScript(bin), nil); err != nil {
		return fmt.Errorf("%s", strings.TrimSpace(lastLines(out, err)))
	}
	return nil
}

func lastLine(out string) string {
	lines := strings.Split(strings.TrimSpace(out), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}

// lastLines picks the most useful error text: the script's own last stderr/stdout lines, or err.
func lastLines(out string, err error) string {
	out = strings.TrimSpace(out)
	if out == "" {
		return err.Error()
	}
	lines := strings.Split(out, "\n")
	if len(lines) > 3 {
		lines = lines[len(lines)-3:]
	}
	return strings.Join(lines, "\n")
}
