package frp

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/tp-life/workbench/broker"

	frpkit "dashbord/modules/frp/kit"
	"dashbord/modules/hostkit/sshkit"
)

// dialHost 以 ctx（请求上下文）和 hostID（主机标识）申请受控连接，由调用方关闭。
// 宿主在每次调用时检查模块开关，不缓存主机凭据，不回退到直接读取主机仓储。
func (m *Module) dialHost(ctx context.Context, hostID string) (*sshkit.Client, error) {
	if strings.TrimSpace(hostID) == "" {
		return nil, fmt.Errorf("缺少远端主机标识")
	}
	if m.bus == nil {
		return nil, broker.ErrCapabilityUnavailable
	}
	raw, err := m.bus.CallLocal(ctx, broker.BuiltinCaller(m.ID()), capDeployHostDialV1, struct{ HostID string }{hostID})
	if err != nil {
		return nil, err
	}
	client, ok := raw.(*sshkit.Client)
	if !ok || client == nil {
		return nil, fmt.Errorf("远端主机连接响应无效")
	}
	return client, nil
}

// apiHost is where the host itself reaches an API bound to addr.
func apiHost(addr string) string {
	switch addr {
	case "", "0.0.0.0", "::", "[::]":
		return "127.0.0.1"
	}
	if strings.Contains(addr, ":") {
		return "[" + addr + "]"
	}
	return addr
}

// remoteAPI GETs an frp admin API on the host through SSH and decodes the JSON reply.
func remoteAPI(client *sshkit.Client, port int, user, pass, path string, out any) error {
	return remoteAPIAt(client, "127.0.0.1", port, user, pass, path, out)
}

func remoteAPIAt(client *sshkit.Client, host string, port int, user, pass, path string, out any) error {
	cmd := fmt.Sprintf("%s --max-time 5 http://%s:%d%s\n", frpkit.CurlAuth(user, pass), host, port, path)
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
	// How visitors reach HTTP(S) tunnels.
	BindPort       int    `json:"bindPort"`
	VhostHTTPPort  int    `json:"vhostHTTPPort"`
	VhostHTTPSPort int    `json:"vhostHTTPSPort"`
	SubdomainHost  string `json:"subdomainHost"`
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
	// Conf is read from frps and dropped before responding (it may hold plugin secrets).
	Conf map[string]any `json:"conf,omitempty"`
	// Access are the public addresses visitors use.
	Access []string `json:"access,omitempty"`
}

// serverLive reads an frps's info and all proxy types through a single SSH command (instead of 5+
// sequential SSH round-trips) and caches the result for summaries and cross-machine collision checks.
func (m *Module) serverLive(ctx context.Context, srv *FrpServer) (*ServerInfo, []ServerProxy, error) {
	if srv.External {
		return nil, nil, fmt.Errorf("外部服务端：Dashbord 无法登录它所在的机器，不显示在线状态")
	}
	if srv.DashboardPort == 0 {
		return nil, nil, fmt.Errorf("该服务端未开启管理 API（webServer），无法读取在线状态；可在服务端菜单中选择「开启管理 API」")
	}
	client, err := m.dialHost(ctx, srv.HostID)
	if err != nil {
		m.recordServerLive(srv.ID, nil, nil, err)
		return nil, nil, err
	}
	defer client.Close()
	info, all, err := m.fetchServerLiveOnce(client, srv)
	if err != nil {
		// The config may have been changed outside this Dashbord (by hand, or by Dashbord on
		// another computer redeploying the same frps): follow the file on the host and retry.
		if !m.resyncServer(ctx, client, srv) {
			m.recordServerLive(srv.ID, nil, nil, err)
			return nil, nil, err
		}
		if srv.DashboardPort == 0 {
			err = fmt.Errorf("该服务端的配置中已没有管理 API（webServer），无法读取在线状态")
			m.recordServerLive(srv.ID, nil, nil, err)
			return nil, nil, err
		}
		info, all, err = m.fetchServerLiveOnce(client, srv)
		if err != nil {
			m.recordServerLive(srv.ID, nil, nil, err)
			return nil, nil, err
		}
	}
	m.recordServerLive(srv.ID, info, all, nil)
	return info, all, nil
}

func (m *Module) fetchServerLiveOnce(client *sshkit.Client, srv *FrpServer) (*ServerInfo, []ServerProxy, error) {
	host := apiHost(srv.DashboardAddr)
	auth := frpkit.CurlAuth(srv.DashboardUser, srv.DashboardPass)
	types := []string{frpkit.TypeTCP, frpkit.TypeUDP, frpkit.TypeHTTP, "https", frpkit.TypeSTCP, frpkit.TypeXTCP, "sudp", "tcpmux"}

	var script strings.Builder
	fmt.Fprintf(&script, "INFO=$(%s --max-time 5 http://%s:%d/api/serverinfo) || exit 1\n", auth, host, srv.DashboardPort)
	script.WriteString(`printf '__INFO__=%s\n' "$(printf '%s' "$INFO" | base64 | tr -d '\n')"` + "\n")
	for _, t := range types {
		fmt.Fprintf(&script, "P=$(%s --max-time 5 http://%s:%d/api/proxy/%s 2>/dev/null || true)\n", auth, host, srv.DashboardPort, t)
		fmt.Fprintf(&script, `if [ -n "$P" ]; then printf '__PROXY_%s__=%%s\n' "$(printf '%%s' "$P" | base64 | tr -d '\n')"; fi`+"\n", t)
	}

	raw, err := client.RunPOSIXScript(script.String())
	if err != nil {
		msg := firstLine(raw)
		if msg == "" {
			msg = err.Error()
		}
		return nil, nil, fmt.Errorf("管理 API 无响应（%s）", msg)
	}

	var info ServerInfo
	var infoOK bool
	var all []ServerProxy
	rawProxies := map[string][]byte{}
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if b64, ok := strings.CutPrefix(line, "__INFO__="); ok {
			if data, derr := base64.StdEncoding.DecodeString(b64); derr == nil {
				if jerr := json.Unmarshal(data, &info); jerr == nil {
					infoOK = true
				}
			}
			continue
		}
		for _, t := range types {
			prefix := "__PROXY_" + t + "__="
			if b64, ok := strings.CutPrefix(line, prefix); ok {
				if data, derr := base64.StdEncoding.DecodeString(b64); derr == nil {
					rawProxies[t] = data
				}
				break
			}
		}
	}
	if !infoOK {
		return nil, nil, fmt.Errorf("管理 API 返回格式异常")
	}
	for _, t := range types {
		data, ok := rawProxies[t]
		if !ok {
			continue
		}
		var res struct {
			Proxies []ServerProxy `json:"proxies"`
		}
		if json.Unmarshal(data, &res) != nil {
			continue
		}
		for i := range res.Proxies {
			p := &res.Proxies[i]
			p.Type = t
			p.Access = proxyAccess(srv, &info, p)
			p.Conf = nil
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
func (m *Module) remoteClientStatus(ctx context.Context, c *FrpClient) (string, []ClientProxyStatus, error) {
	client, err := m.dialHost(ctx, c.HostID)
	if err != nil {
		return stateUnknown, nil, err
	}
	defer client.Close()
	active, _ := client.Run(frpkit.ClientStateCmd(sshkit.IsDarwinHost(client)))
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
func (m *Module) applyRemoteClient(ctx context.Context, c *FrpClient, opts *frpkit.ClientOptions) (string, error) {
	client, err := m.dialHost(ctx, c.HostID)
	if err != nil {
		return "", err
	}
	defer client.Close()
	out, err := client.RunSudoStream(ctx, opts.RenderClientApplyScript(sshkit.IsDarwinHost(client)), nil)
	if err != nil {
		return "", fmt.Errorf("%s", strings.TrimSpace(lastLines(out, err)))
	}
	return lastLine(out), nil
}

// restartRemoteClient pushes a remote client's config and restarts frpc with rollback.
func (m *Module) restartRemoteClient(ctx context.Context, c *FrpClient, opts *frpkit.ClientOptions) (string, error) {
	client, err := m.dialHost(ctx, c.HostID)
	if err != nil {
		return "", err
	}
	defer client.Close()
	out, err := client.RunSudoStream(ctx, opts.RenderClientRestartScript(sshkit.IsDarwinHost(client)), nil)
	if err != nil {
		return "", fmt.Errorf("%s", strings.TrimSpace(lastLines(out, err)))
	}
	return lastLine(out), nil
}

// controlRemoteClient starts / stops / restarts frpc on the host (systemd, or launchd on macOS).
func (m *Module) controlRemoteClient(ctx context.Context, c *FrpClient, action string) error {
	client, err := m.dialHost(ctx, c.HostID)
	if err != nil {
		return err
	}
	defer client.Close()
	script, err := frpkit.ClientControlScript(action, sshkit.IsDarwinHost(client))
	if err != nil {
		return err
	}
	if out, err := client.RunSudo(script); err != nil {
		return fmt.Errorf("%s frpc 失败: %s", action, firstLine(lastLines(out, err)))
	}
	return nil
}

// applyCaddy refreshes the frps host's Caddy site with the server's HTTP tunnel subdomains.
// Adopted servers are left alone: their HTTPS front end is not Dashbord's.
func (m *Module) applyCaddy(ctx context.Context, srv *FrpServer) error {
	if srv.SubdomainHost == "" || !srv.Managed {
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
	if out, err := client.RunSudoStream(ctx, frpkit.RenderUninstallScript(bin, sshkit.IsDarwinHost(client)), nil); err != nil {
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

// decodeB64Line decodes the last non-empty line of a command's output as base64.
func decodeB64Line(out string) (string, error) {
	lines := strings.Split(strings.TrimSpace(out), "\n")
	data, err := base64.StdEncoding.DecodeString(strings.TrimSpace(lines[len(lines)-1]))
	if err != nil {
		return "", fmt.Errorf("读取结果格式异常")
	}
	return string(data), nil
}

// resyncServer re-reads the frps config on the host and updates the record when it no longer
// matches (true = something changed). When the token or bind port moved, the clients Dashbord
// manages are rewritten in the background so they reconnect.
func (m *Module) resyncServer(ctx context.Context, client *sshkit.Client, srv *FrpServer) bool {
	p := configPathOf(srv)
	content, err := readRemoteFile(client, p)
	if err != nil || strings.TrimSpace(content) == "" {
		return false
	}
	st, err := frpkit.ParseServerConfig(frpkit.ConfigFormat(p), content)
	if err != nil || st.BindPort == 0 {
		return false
	}
	if st.DashboardPort == srv.DashboardPort && st.DashboardAddr == srv.DashboardAddr && st.DashboardUser == srv.DashboardUser &&
		st.DashboardPass == srv.DashboardPass && st.Token == srv.Token && st.BindPort == srv.BindPort &&
		st.SubdomainHost == srv.SubdomainHost && st.VhostHTTPPort == srv.VhostHTTPPort && st.AllowPorts == srv.AllowPorts {
		return false
	}
	old := *srv
	srv.BindPort, srv.Token, srv.SubdomainHost, srv.VhostHTTPPort, srv.AllowPorts = st.BindPort, st.Token, st.SubdomainHost, st.VhostHTTPPort, st.AllowPorts
	srv.DashboardPort, srv.DashboardAddr, srv.DashboardUser, srv.DashboardPass = st.DashboardPort, st.DashboardAddr, st.DashboardUser, st.DashboardPass
	if err := m.st.UpsertFrpServer(srv); err != nil {
		*srv = old
		return false
	}
	if old.Token != srv.Token || old.BindPort != srv.BindPort {
		go func(serverID string) {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
			defer cancel()
			clients, _ := m.st.ListFrpClients()
			for _, c := range clients {
				if c.ServerID == serverID {
					unlock := m.lockKey("client:" + c.ID)
					_, _ = m.restartClient(ctx, c)
					unlock()
				}
			}
		}(srv.ID)
	}
	m.emitChanged("同步更新 FRP 服务端远端配置")
	return true
}
