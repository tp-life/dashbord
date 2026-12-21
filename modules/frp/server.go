package frp

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	frpkit "github.com/tp-life/dashbord/modules/hostkit/frp"
	"github.com/tp-life/dashbord/modules/hostkit/sshkit"
	"github.com/tp-life/dashbord/pkg/workbench/httpx"

	"github.com/go-chi/chi/v5"
)

func (m *Module) mountServers(r chi.Router) {
	r.Post("/frp/detect", m.handleDetect)
	r.Post("/frp/servers/adopt", m.handleAdopt)
	r.Post("/frp/servers/{id}/enable-api", m.handleEnableAPI)
	r.Get("/frp/servers/{id}/settings", m.handleGetSettings)
	r.Post("/frp/servers/{id}/settings/preview", m.handlePreviewSettings)
	r.Put("/frp/servers/{id}/settings", m.handleSaveSettings)
	r.Get("/frp/servers/{id}/config", m.handleServerConfig)
	r.Get("/frp/servers/{id}/config/edit", m.handleEditConfig)
	r.Put("/frp/servers/{id}/config", m.handleSaveConfig)
}

// logSink collects progress lines for synchronous operations.
type logSink struct {
	mu    sync.Mutex
	lines []string
}

func (l *logSink) emit(s string) { l.mu.Lock(); l.lines = append(l.lines, s); l.mu.Unlock() }

func (l *logSink) get() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string{}, l.lines...)
}

func maskSecrets(text string, secrets ...string) string {
	for _, s := range secrets {
		if len(s) >= 4 {
			text = strings.ReplaceAll(text, s, "********")
		}
	}
	return text
}

// ---------- detection & adoption ----------

type detectResponse struct {
	*frpkit.DetectResult
	ServerID      string `json:"server_id,omitempty"`      // Dashbord record on this host
	ServerManaged bool   `json:"server_managed,omitempty"` // that record was installed by Dashbord
	Error         string `json:"error,omitempty"`
}

func (m *Module) handleDetect(w http.ResponseWriter, r *http.Request) {
	var body struct {
		HostID string `json:"host_id"`
		Bin    string `json:"bin"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	if body.Bin != "frps" && body.Bin != "frpc" {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("bin 只能是 frps 或 frpc"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 40*time.Second)
	defer cancel()
	out := detectResponse{}
	if body.Bin == "frps" {
		if srv, err := m.st.GetFrpServerByHost(body.HostID); err == nil {
			out.ServerID, out.ServerManaged = srv.ID, srv.Managed
		}
	}
	client, err := m.dialHost(ctx, body.HostID)
	if err != nil {
		out.Error = err.Error()
		httpx.WriteJSON(w, http.StatusOK, out)
		return
	}
	defer client.Close()
	res, err := frpkit.Detect(client, body.Bin)
	if err != nil {
		out.Error = err.Error()
	}
	out.DetectResult = res
	httpx.WriteJSON(w, http.StatusOK, out)
}

type adoptRequest struct {
	HostID    string `json:"host_id"`
	Addr      string `json:"addr"`
	EnableAPI bool   `json:"enable_api"`
}

// pickAPIPort chooses a free-looking port for a newly enabled web API.
func pickAPIPort(st *frpkit.ServerSettings) int {
	used := map[int]bool{st.BindPort: true, st.VhostHTTPPort: true}
	for p := 7500; p < 7600; p++ {
		if !used[p] {
			return p
		}
	}
	return 7599
}

// handleAdopt records an existing frps without touching its process or config (except turning on
// a loopback-only web API when asked).
func (m *Module) handleAdopt(w http.ResponseWriter, r *http.Request) {
	var body adoptRequest
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	host, err := m.hosts.GetHost(body.HostID)
	if err != nil {
		httpx.WriteErr(w, http.StatusNotFound, errors.New("未找到目标机器"))
		return
	}
	old, _ := m.st.GetFrpServerByHost(host.ID)
	addr := strings.TrimSpace(body.Addr)
	if addr == "" && old != nil {
		addr = old.Addr
	}
	if addr == "" {
		addr = host.Host
	}
	if addr, err = frpkit.NormalizeHost(addr); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, fmt.Errorf("客户端连接地址: %w", err))
		return
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()
	client, err := m.dialHost(ctx, host.ID)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadGateway, err)
		return
	}
	defer client.Close()
	res, err := frpkit.Detect(client, "frps")
	if err != nil {
		httpx.WriteErr(w, http.StatusBadGateway, err)
		return
	}
	if !res.Foreign && res.Managed {
		// Installed by Dashbord, possibly by the Dashbord on another computer: take over its
		// record from the config on the host as it is, without reinstalling.
		rec, err := m.importManagedServer(client, host.ID, addr, res)
		if err != nil {
			httpx.WriteErr(w, http.StatusBadGateway, err)
			return
		}
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"server": rec, "warnings": []string{}, "log": []string{}})
		return
	}
	if old != nil && old.Managed {
		httpx.WriteErr(w, http.StatusConflict, errors.New("这台机器上的 frps 已由 Dashbord 安装和管理"))
		return
	}
	if !res.Foreign {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("未检测到可接管的 frps"))
		return
	}
	if res.Settings == nil {
		httpx.WriteErr(w, http.StatusBadRequest, fmt.Errorf("无法接管：%s", res.ConfigErr))
		return
	}
	st := res.Settings
	if st.AuthMethod != "token" {
		httpx.WriteErr(w, http.StatusBadRequest, fmt.Errorf("该 frps 使用 %s 认证，Dashbord 目前只支持 token 认证", st.AuthMethod))
		return
	}
	logs := &logSink{}
	warnings := append([]string{}, st.Warnings...)
	rec := &FrpServer{
		HostID: host.ID, Addr: addr, BindPort: st.BindPort, SubdomainHost: st.SubdomainHost, VhostHTTPPort: st.VhostHTTPPort,
		AllowPorts: st.AllowPorts, DashboardPort: st.DashboardPort, DashboardAddr: st.DashboardAddr, DashboardUser: st.DashboardUser,
		Version: res.Version, Managed: false, ConfigPath: res.ConfigPath, Service: res.Service,
		Token: st.Token, DashboardPass: st.DashboardPass,
	}
	if st.DashboardPort == 0 && body.EnableAPI {
		port, user, pass := pickAPIPort(st), "dashbord", frpkit.RandomSecret(12)
		script, err := frpkit.RenderEnableAPIScript(res.Detection, res.Content(), port, user, pass)
		if err != nil {
			warnings = append(warnings, "未能自动开启管理 API："+strings.TrimPrefix(err.Error(), frpkit.ErrCannotEnableAPI.Error()+": "))
		} else if _, err := client.RunSudoStream(ctx, script, logs.emit); err != nil {
			warnings = append(warnings, "开启管理 API 失败，已还原原配置："+lastLine(strings.Join(logs.get(), "\n")))
		} else {
			rec.DashboardPort, rec.DashboardAddr, rec.DashboardUser, rec.DashboardPass = port, "127.0.0.1", user, pass
			warnings = filterOut(warnings, "未开启管理 API")
		}
	}
	if err := m.st.UpsertFrpServer(rec); err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"server": rec, "warnings": warnings, "log": logs.get()})
}

// importManagedServer records a Dashbord-installed frps from its config on the host, keeping
// the existing record (and the clients linked to it) when there is one.
func (m *Module) importManagedServer(client *sshkit.Client, hostID, addr string, res *frpkit.DetectResult) (*FrpServer, error) {
	content, err := readRemoteFile(client, frpkit.FrpsConfig)
	if err != nil {
		return nil, err
	}
	o, err := frpkit.OptionsFromConfig("toml", content)
	if err != nil {
		return nil, fmt.Errorf("无法解析 %s: %w", frpkit.FrpsConfig, err)
	}
	co, err := frpkit.CarryOverServerConfig("toml", content, o.SubdomainHost != "")
	if err != nil {
		return nil, fmt.Errorf("无法解析 %s: %w", frpkit.FrpsConfig, err)
	}
	form := *co.Options
	form.Inherited, form.Version = co.Inherited, res.Version
	if form.Version == "" {
		form.Version = "latest"
	}
	rec := &FrpServer{
		HostID: hostID, Addr: addr, BindPort: o.BindPort, SubdomainHost: o.SubdomainHost, VhostHTTPPort: o.VhostHTTPPort,
		AllowPorts: o.AllowPorts, DashboardPort: o.DashboardPort, DashboardAddr: "127.0.0.1", DashboardUser: o.DashboardUser,
		Version: res.Version, Managed: true, ConfigPath: frpkit.FrpsConfig, Service: "systemd:frps.service", Options: form.SavedJSON(),
		Token: o.Token, DashboardPass: o.DashboardPass,
	}
	if err := m.st.UpsertFrpServer(rec); err != nil {
		return nil, err
	}
	return rec, nil
}

func filterOut(list []string, prefix string) []string {
	out := list[:0]
	for _, s := range list {
		if !strings.HasPrefix(s, prefix) {
			out = append(out, s)
		}
	}
	return out
}

// handleEnableAPI turns on the loopback web API of an adopted server afterwards.
func (m *Module) handleEnableAPI(w http.ResponseWriter, r *http.Request) {
	srv, err := m.st.GetFrpServer(chi.URLParam(r, "id"))
	if err != nil {
		httpx.WriteErr(w, http.StatusNotFound, errors.New("未找到该服务端"))
		return
	}
	if srv.External {
		httpx.WriteErr(w, http.StatusBadRequest, errExternal)
		return
	}
	if srv.Managed || srv.DashboardPort != 0 {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("该服务端已开启管理 API"))
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()
	client, err := m.dialHost(ctx, srv.HostID)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadGateway, err)
		return
	}
	defer client.Close()
	res, err := frpkit.Detect(client, "frps")
	if err != nil || res.Settings == nil {
		msg := "无法读取该 frps 的配置"
		if err != nil {
			msg = err.Error()
		} else if res.ConfigErr != "" {
			msg = res.ConfigErr
		}
		httpx.WriteErr(w, http.StatusBadGateway, errors.New(msg))
		return
	}
	port, user, pass := pickAPIPort(res.Settings), "dashbord", frpkit.RandomSecret(12)
	script, err := frpkit.RenderEnableAPIScript(res.Detection, res.Content(), port, user, pass)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New(strings.TrimPrefix(err.Error(), frpkit.ErrCannotEnableAPI.Error()+": ")))
		return
	}
	logs := &logSink{}
	if _, err := client.RunSudoStream(ctx, script, logs.emit); err != nil {
		httpx.WriteJSON(w, http.StatusBadGateway, map[string]any{"error": "开启失败，已还原原配置", "log": logs.get()})
		return
	}
	srv.DashboardPort, srv.DashboardAddr, srv.DashboardUser, srv.DashboardPass = port, "127.0.0.1", user, pass
	if err := m.st.UpsertFrpServer(srv); err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"log": logs.get()})
}

// ---------- settings form (managed servers) ----------

// savedOptions returns the settings form of a managed server: the stored form, with the
// authoritative values from the record on top (servers installed before the form existed
// only have the record).
func savedOptions(srv *FrpServer) frpkit.ServerOptions {
	var o frpkit.ServerOptions
	if srv.Options != "" {
		_ = json.Unmarshal([]byte(srv.Options), &o)
	}
	o.BindPort, o.SubdomainHost, o.VhostHTTPPort, o.AllowPorts = srv.BindPort, srv.SubdomainHost, srv.VhostHTTPPort, srv.AllowPorts
	o.DashboardPort, o.DashboardUser = srv.DashboardPort, srv.DashboardUser
	if o.VhostHTTPPort == 0 && o.SubdomainHost != "" {
		o.VhostHTTPPort = 8080
	}
	o.Token, o.DashboardPass, o.Overwrite = "", "", false
	return o
}

func (m *Module) handleGetSettings(w http.ResponseWriter, r *http.Request) {
	srv, err := m.st.GetFrpServer(chi.URLParam(r, "id"))
	if err != nil {
		httpx.WriteErr(w, http.StatusNotFound, errors.New("未找到该服务端"))
		return
	}
	if srv.External {
		httpx.WriteErr(w, http.StatusBadRequest, errExternal)
		return
	}
	if !srv.Managed {
		ctx, cancel := context.WithTimeout(r.Context(), 40*time.Second)
		defer cancel()
		out, err := m.adoptedSettings(ctx, srv)
		if err != nil {
			httpx.WriteErr(w, http.StatusBadGateway, err)
			return
		}
		httpx.WriteJSON(w, http.StatusOK, out)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"options": savedOptions(srv), "managed": srv.Managed, "has_token": srv.Token != "",
		"caddy_available": m.EnsureCaddy != nil, "dns_available": m.UpsertWildcardDNS != nil,
	})
}

type settingsRequest struct {
	frpkit.ServerOptions
	CloudflareDNS bool   `json:"cloudflare_dns"`
	DNSTarget     string `json:"dns_target"`
}

// settingsFrom builds and validates the new options of a managed server; blank secrets keep the
// current ones. (Adopted servers: see adoptedOptions.)
func (m *Module) settingsFrom(srv *FrpServer, body *settingsRequest) (*frpkit.ServerOptions, error) {
	o := body.ServerOptions
	// Settings kept from a replaced frps are stored, not edited through the form.
	o.Inherited = savedOptions(srv).Inherited
	if strings.TrimSpace(o.SubdomainHost) == "" {
		o.VhostHTTPPort = 0 // only opened for HTTP subdomains (an inherited one is kept as is)
	}
	if strings.TrimSpace(o.Token) == "" {
		o.Token = srv.Token
	}
	if strings.TrimSpace(o.DashboardPass) == "" {
		o.DashboardPass = srv.DashboardPass
	}
	o.Version, o.Overwrite = "latest", false
	if err := o.Normalize(); err != nil {
		return nil, err
	}
	if err := m.checkTunnelsFit(srv.ID, &o); err != nil {
		return nil, err
	}
	return &o, nil
}

func (m *Module) handlePreviewSettings(w http.ResponseWriter, r *http.Request) {
	srv, err := m.st.GetFrpServer(chi.URLParam(r, "id"))
	if err != nil {
		httpx.WriteErr(w, http.StatusNotFound, errors.New("未找到该服务端"))
		return
	}
	var body settingsRequest
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	if srv.External {
		httpx.WriteErr(w, http.StatusBadRequest, errExternal)
		return
	}
	if !srv.Managed {
		m.previewAdopted(w, r, srv, &body)
		return
	}
	o, err := m.settingsFrom(srv, &body)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]string{"config": maskSecrets(o.RenderConfig(), o.Token, o.DashboardPass), "path": frpkit.FrpsConfig})
}

// handleSaveSettings pushes a new frps.toml, restarts frps (rolling back on failure), then updates
// Caddy, DNS and every client whose connection settings changed.
func (m *Module) handleSaveSettings(w http.ResponseWriter, r *http.Request) {
	srv, err := m.st.GetFrpServer(chi.URLParam(r, "id"))
	if err != nil {
		httpx.WriteErr(w, http.StatusNotFound, errors.New("未找到该服务端"))
		return
	}
	var body settingsRequest
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	if srv.External {
		httpx.WriteErr(w, http.StatusBadRequest, errExternal)
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if !srv.Managed {
		m.saveAdopted(w, r, srv, &body)
		return
	}
	o, err := m.settingsFrom(srv, &body)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	host, err := m.hosts.GetHost(srv.HostID)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("找不到服务端所在机器"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 6*time.Minute)
	defer cancel()
	logs := &logSink{}
	fail := func(err error) {
		httpx.WriteJSON(w, http.StatusBadGateway, map[string]any{"error": err.Error(), "log": logs.get()})
	}
	client, err := m.dialHost(ctx, srv.HostID)
	if err != nil {
		fail(err)
		return
	}
	defer client.Close()

	subdomainChanged := o.SubdomainHost != srv.SubdomainHost
	if o.SubdomainHost != "" {
		if m.EnsureCaddy != nil {
			if err := m.EnsureCaddy(ctx, client, logs.emit); err != nil {
				fail(err)
				return
			}
		}
		if body.CloudflareDNS {
			if m.UpsertWildcardDNS == nil {
				fail(errors.New("Cloudflare 自动解析不可用"))
				return
			}
			if err := m.UpsertWildcardDNS(ctx, host, client, "*."+o.SubdomainHost, strings.TrimSpace(body.DNSTarget), logs.emit); err != nil {
				fail(err)
				return
			}
		} else if subdomainChanged {
			logs.emit(fmt.Sprintf("[DNS] 请确认 *.%s 已解析到这台机器", o.SubdomainHost))
		}
	}

	if _, err := client.RunSudoStream(ctx, o.RenderServerApplyScript(), logs.emit); err != nil {
		fail(errors.New("应用配置失败，frps 仍在使用原配置"))
		return
	}

	old := *srv
	srv.BindPort, srv.SubdomainHost, srv.VhostHTTPPort, srv.AllowPorts = o.BindPort, o.SubdomainHost, o.VhostHTTPPort, o.AllowPorts
	srv.DashboardPort, srv.DashboardUser, srv.DashboardPass, srv.Token = o.DashboardPort, o.DashboardUser, o.DashboardPass, o.Token
	srv.DashboardAddr, srv.Options = "127.0.0.1", o.SavedJSON()
	if err := m.st.UpsertFrpServer(srv); err != nil {
		fail(fmt.Errorf("frps 已按新配置运行，但保存记录失败: %w", err))
		return
	}

	var warnings []string
	// Caddy: refresh the site for the (new) subdomain root, or empty it when HTTP tunnels were turned off.
	if srv.SubdomainHost != "" || old.SubdomainHost != "" {
		site := frpkit.RenderCaddySite(srv.SubdomainHost, nil, srv.VhostHTTPPort)
		if srv.SubdomainHost != "" {
			if proxies, err := m.st.ListFrpProxiesOfServer(srv.ID); err == nil {
				site = frpkit.RenderCaddySite(srv.SubdomainHost, frpkit.ServerSubdomains(proxies), srv.VhostHTTPPort)
			}
		}
		if _, err := client.RunSudoStream(ctx, frpkit.RenderCaddyApplyScript(site), logs.emit); err != nil {
			warnings = append(warnings, "更新 Caddy 失败，HTTP 隧道的 HTTPS 可能不可用")
		}
	}
	// Clients: their config embeds the token and port.
	if old.Token != srv.Token || old.BindPort != srv.BindPort {
		clients, _ := m.st.ListFrpClients()
		for _, c := range clients {
			if c.ServerID != srv.ID {
				continue
			}
			if _, err := m.restartClient(ctx, c); err != nil {
				warnings = append(warnings, clientLabel(c)+" 更新失败: "+err.Error())
			} else {
				logs.emit("[frpc] 已更新客户端 " + clientLabel(c))
			}
		}
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"log": logs.get(), "warnings": warnings})
}

// handleServerConfig shows the config file as it is on the host (secrets masked).
func (m *Module) handleServerConfig(w http.ResponseWriter, r *http.Request) {
	srv, err := m.st.GetFrpServer(chi.URLParam(r, "id"))
	if errors.Is(err, sql.ErrNoRows) {
		httpx.WriteErr(w, http.StatusNotFound, errors.New("未找到该服务端"))
		return
	} else if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	if srv.External {
		httpx.WriteErr(w, http.StatusBadRequest, errExternal)
		return
	}
	path := srv.ConfigPath
	if path == "" {
		path = frpkit.FrpsConfig
	}
	script, err := frpkit.ReadFileScript(path)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	client, err := m.dialHost(ctx, srv.HostID)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadGateway, err)
		return
	}
	defer client.Close()
	raw, err := client.RunSudo(script)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadGateway, fmt.Errorf("读取 %s 失败", path))
		return
	}
	text, err := decodeB64Line(raw)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadGateway, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]string{"path": path, "config": maskSecrets(text, srv.Token, srv.DashboardPass)})
}
