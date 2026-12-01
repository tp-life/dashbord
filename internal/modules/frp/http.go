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

	frpkit "dashbord/internal/frp"
	"dashbord/internal/httpx"
	"dashbord/internal/store"

	"github.com/go-chi/chi/v5"
)

// Mount implements module.Module.
func (m *Module) Mount(r chi.Router) {
	r.Get("/frp/overview", m.handleOverview)
	r.Get("/frp/servers/{id}/live", m.handleServerLive)
	r.Put("/frp/servers/{id}", m.handleUpdateServer)
	r.Delete("/frp/servers/{id}", m.handleDeleteServer)
	r.Post("/frp/clients/local", m.handleInstallLocal)
	r.Get("/frp/clients/{id}/live", m.handleClientLive)
	r.Get("/frp/clients/{id}/config", m.handleClientConfig)
	r.Post("/frp/clients/{id}/control", m.handleClientControl)
	r.Post("/frp/clients/{id}/apply", m.handleClientApply)
	r.Delete("/frp/clients/{id}", m.handleDeleteClient)
	r.Post("/frp/proxies", m.handleCreateProxy)
	r.Put("/frp/proxies/{id}", m.handleUpdateProxy)
	r.Delete("/frp/proxies/{id}", m.handleDeleteProxy)
	m.mountServers(r)
	m.mountLocalImport(r)
}

type serverView struct {
	*store.FrpServer
	ClientCount int `json:"client_count"`
}

type clientView struct {
	*store.FrpClient
	Local      bool   `json:"local"`
	ServerName string `json:"server_name"`
	ServerAddr string `json:"server_addr"`
}

func (m *Module) handleOverview(w http.ResponseWriter, r *http.Request) {
	servers, err := m.st.ListFrpServers()
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	clients, err := m.st.ListFrpClients()
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	proxies, err := m.st.ListFrpProxies("")
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	byID := map[string]*store.FrpServer{}
	count := map[string]int{}
	for _, c := range clients {
		count[c.ServerID]++
	}
	sv := make([]serverView, 0, len(servers))
	for _, s := range servers {
		byID[s.ID] = s
		sv = append(sv, serverView{FrpServer: s, ClientCount: count[s.ID]})
	}
	cv := make([]clientView, 0, len(clients))
	for _, c := range clients {
		v := clientView{FrpClient: c, Local: c.IsLocal()}
		if s := byID[c.ServerID]; s != nil {
			v.ServerName, v.ServerAddr = s.HostName, s.Addr
		}
		cv = append(cv, v)
	}
	localErr := ""
	if err := m.localSupported(); err != nil {
		localErr = err.Error()
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"servers": sv, "clients": cv, "proxies": proxies, "local_unsupported": localErr,
	})
}

func (m *Module) handleServerLive(w http.ResponseWriter, r *http.Request) {
	srv, err := m.st.GetFrpServer(chi.URLParam(r, "id"))
	if err != nil {
		httpx.WriteErr(w, http.StatusNotFound, errors.New("未找到该服务端"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()
	info, proxies, err := m.serverLive(ctx, srv)
	out := map[string]any{"info": info, "proxies": proxies}
	if err != nil {
		out["error"] = err.Error()
	}
	httpx.WriteJSON(w, http.StatusOK, out)
}

func (m *Module) clientLive(ctx context.Context, c *store.FrpClient) (string, []ClientProxyStatus, error) {
	if c.IsLocal() {
		return m.localClientStatus(ctx, c)
	}
	return m.remoteClientStatus(ctx, c)
}

func (m *Module) handleClientLive(w http.ResponseWriter, r *http.Request) {
	c, err := m.st.GetFrpClient(chi.URLParam(r, "id"))
	if err != nil {
		httpx.WriteErr(w, http.StatusNotFound, errors.New("未找到该客户端"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()
	state, proxies, err := m.clientLive(ctx, c)
	out := map[string]any{"state": state, "proxies": proxies}
	if err != nil {
		out["error"] = err.Error()
	}
	httpx.WriteJSON(w, http.StatusOK, out)
}

// clientOptions renders the full config of a client from the database.
func (m *Module) clientOptions(c *store.FrpClient) (*store.FrpServer, *frpkit.ClientOptions, error) {
	srv, err := m.st.GetFrpServer(c.ServerID)
	if err != nil {
		return nil, nil, errors.New("该客户端连接的服务端记录已不存在")
	}
	proxies, err := m.st.ListFrpProxies(c.ID)
	if err != nil {
		return nil, nil, err
	}
	opts := frpkit.ClientFromRecords(srv, c, proxies)
	if err := opts.Normalize(); err != nil {
		return nil, nil, err
	}
	return srv, &opts, nil
}

// applyClient pushes a client's current config (local file or remote host) and hot-reloads it.
func (m *Module) applyClient(ctx context.Context, c *store.FrpClient) (string, error) {
	_, opts, err := m.clientOptions(c)
	if err != nil {
		return "", err
	}
	if c.IsLocal() {
		return m.applyLocalClient(ctx, c, opts)
	}
	return m.applyRemoteClient(ctx, c, opts)
}

func (m *Module) handleClientConfig(w http.ResponseWriter, r *http.Request) {
	c, err := m.st.GetFrpClient(chi.URLParam(r, "id"))
	if err != nil {
		httpx.WriteErr(w, http.StatusNotFound, errors.New("未找到该客户端"))
		return
	}
	_, opts, err := m.clientOptions(c)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	cfg := opts.RenderConfig()
	for _, secret := range []string{opts.Token, opts.AdminPass} {
		cfg = strings.ReplaceAll(cfg, secret, "********")
	}
	p := frpkit.FrpcConfig
	if c.IsLocal() {
		p = m.configPath()
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]string{"config": cfg, "path": p})
}

func (m *Module) handleClientApply(w http.ResponseWriter, r *http.Request) {
	c, err := m.st.GetFrpClient(chi.URLParam(r, "id"))
	if err != nil {
		httpx.WriteErr(w, http.StatusNotFound, errors.New("未找到该客户端"))
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer cancel()
	note, err := m.applyClient(ctx, c)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadGateway, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]string{"note": note})
}

func (m *Module) handleClientControl(w http.ResponseWriter, r *http.Request) {
	c, err := m.st.GetFrpClient(chi.URLParam(r, "id"))
	if err != nil {
		httpx.WriteErr(w, http.StatusNotFound, errors.New("未找到该客户端"))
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
	ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
	defer cancel()
	if c.IsLocal() {
		kind, scope, ref := m.localRef()
		_, err = m.local.ControlRef(ctx, kind, scope, ref, body.Action)
	} else {
		err = m.controlRemoteClient(ctx, c, body.Action)
	}
	if err != nil {
		httpx.WriteErr(w, http.StatusBadGateway, err)
		return
	}
	state, _, _ := m.clientLive(ctx, c)
	httpx.WriteJSON(w, http.StatusOK, map[string]string{"state": state})
}

type localInstallRequest struct {
	ServerID  string `json:"server_id"`
	Name      string `json:"name"`
	AdminPort int    `json:"admin_port"`
	Version   string `json:"version"`
	// BinPath runs an frpc already installed on this machine instead of downloading one.
	BinPath string `json:"bin_path"`
}

// handleInstallLocal installs the local frpc synchronously and returns the log.
func (m *Module) handleInstallLocal(w http.ResponseWriter, r *http.Request) {
	var body localInstallRequest
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	srv, err := m.st.GetFrpServer(body.ServerID)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("请选择一个已安装的 frps 服务端"))
		return
	}
	version, err := frpkit.NormalizeVersion(body.Version)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	rec := &store.FrpClient{ServerID: srv.ID, Name: strings.TrimSpace(body.Name), AdminPort: body.AdminPort, BinPath: strings.TrimSpace(body.BinPath)}
	if old, err := m.st.GetFrpClientByHost(""); err == nil {
		// An imported client may have no frp user at all: keep that.
		if rec.Name == "" {
			rec.Name = old.Name
		}
		if rec.AdminPort == 0 {
			rec.AdminPort = old.AdminPort
		}
	} else if rec.Name == "" {
		rec.Name = "local"
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	var mu sync.Mutex
	var logs []string
	emit := func(s string) { mu.Lock(); logs = append(logs, s); mu.Unlock() }
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Minute)
	defer cancel()
	if err := m.installLocal(ctx, srv, rec, version, emit); err != nil {
		httpx.WriteJSON(w, http.StatusBadGateway, map[string]any{"error": err.Error(), "log": logs})
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"log": logs, "client": rec})
}

func (m *Module) handleDeleteClient(w http.ResponseWriter, r *http.Request) {
	c, err := m.st.GetFrpClient(chi.URLParam(r, "id"))
	if err != nil {
		httpx.WriteErr(w, http.StatusNotFound, errors.New("未找到该客户端"))
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer cancel()
	if r.URL.Query().Get("uninstall") == "1" {
		if c.IsLocal() {
			err = m.uninstallLocal(ctx)
		} else {
			err = m.uninstallRemote(ctx, c.HostID, "frpc")
		}
		if err != nil {
			httpx.WriteErr(w, http.StatusBadGateway, fmt.Errorf("卸载失败（记录未删除）: %w", err))
			return
		}
	}
	srv, _ := m.st.GetFrpServer(c.ServerID)
	hadHTTP := false
	if ps, err := m.st.ListFrpProxies(c.ID); err == nil {
		for _, p := range ps {
			hadHTTP = hadHTTP || p.Type == frpkit.TypeHTTP
		}
	}
	if err := m.st.DeleteFrpClient(c.ID); err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	out := map[string]string{}
	if hadHTTP && srv != nil {
		if err := m.applyCaddy(ctx, srv); err != nil {
			out["warning"] = "客户端已删除，但更新服务端 Caddy 失败: " + err.Error()
		}
	}
	httpx.WriteJSON(w, http.StatusOK, out)
}

func (m *Module) handleUpdateServer(w http.ResponseWriter, r *http.Request) {
	srv, err := m.st.GetFrpServer(chi.URLParam(r, "id"))
	if err != nil {
		httpx.WriteErr(w, http.StatusNotFound, errors.New("未找到该服务端"))
		return
	}
	var body struct {
		Addr string `json:"addr"`
		// External servers only: what clients need to connect.
		BindPort      int     `json:"bind_port"`
		Token         *string `json:"token"`
		SubdomainHost *string `json:"subdomain_host"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	addr, err := frpkit.NormalizeHost(body.Addr)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	changed := addr != srv.Addr
	if srv.External {
		next := *srv
		next.Addr = addr
		if body.BindPort != 0 {
			if body.BindPort < 1 || body.BindPort > 65535 {
				httpx.WriteErr(w, http.StatusBadRequest, errors.New("端口需在 1-65535 之间"))
				return
			}
			next.BindPort = body.BindPort
		}
		if body.Token != nil && strings.TrimSpace(*body.Token) != "" {
			next.Token = strings.TrimSpace(*body.Token)
		}
		if body.SubdomainHost != nil {
			sub := strings.TrimPrefix(strings.ToLower(strings.Trim(strings.TrimSpace(*body.SubdomainHost), ".")), "*.")
			if sub != "" {
				if _, err := frpkit.NormalizeHost(sub); err != nil {
					httpx.WriteErr(w, http.StatusBadRequest, fmt.Errorf("子域名根域: %w", err))
					return
				}
			}
			next.SubdomainHost = sub
		}
		changed = changed || next.BindPort != srv.BindPort || next.Token != srv.Token
		if err := m.st.UpsertFrpServer(&next); err != nil {
			httpx.WriteErr(w, http.StatusInternalServerError, err)
			return
		}
	} else if err := m.st.UpdateFrpServerAddr(srv.ID, addr); err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	out := map[string]any{"addr": addr}
	if !changed {
		httpx.WriteJSON(w, http.StatusOK, out)
		return
	}
	// Clients dial the new address after their config is pushed again.
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Minute)
	defer cancel()
	var failed []string
	if clients, err := m.st.ListFrpClients(); err == nil {
		for _, c := range clients {
			if c.ServerID != srv.ID {
				continue
			}
			if _, err := m.applyClient(ctx, c); err != nil {
				failed = append(failed, clientLabel(c)+": "+err.Error())
			}
		}
	}
	if len(failed) > 0 {
		out["warning"] = "已保存，但以下客户端更新配置失败，可稍后在客户端页「重新推送配置」：\n" + strings.Join(failed, "\n")
	}
	httpx.WriteJSON(w, http.StatusOK, out)
}

func clientLabel(c *store.FrpClient) string {
	if c.IsLocal() {
		return "本机"
	}
	if c.HostName != "" {
		return c.HostName
	}
	return c.Name
}

func (m *Module) handleDeleteServer(w http.ResponseWriter, r *http.Request) {
	srv, err := m.st.GetFrpServer(chi.URLParam(r, "id"))
	if err != nil {
		httpx.WriteErr(w, http.StatusNotFound, errors.New("未找到该服务端"))
		return
	}
	if n, err := m.st.CountFrpClients(srv.ID); err != nil || n > 0 {
		httpx.WriteErr(w, http.StatusConflict, fmt.Errorf("还有 %d 个客户端连接到该服务端，请先删除这些客户端", n))
		return
	}
	if r.URL.Query().Get("uninstall") == "1" {
		if !srv.Managed {
			httpx.WriteErr(w, http.StatusBadRequest, errors.New("接管的服务端不由 Dashbord 卸载，只能删除记录"))
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
		defer cancel()
		if err := m.uninstallRemote(ctx, srv.HostID, "frps"); err != nil {
			httpx.WriteErr(w, http.StatusBadGateway, fmt.Errorf("卸载失败（记录未删除）: %w", err))
			return
		}
	}
	if err := m.st.DeleteFrpServer(srv.ID); err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// ---------- tunnels ----------

type proxyRequest struct {
	ClientID   string `json:"client_id"`
	Name       string `json:"name"`
	Type       string `json:"type"`
	LocalIP    string `json:"local_ip"`
	LocalPort  int    `json:"local_port"`
	RemotePort int    `json:"remote_port"`
	Subdomain  string `json:"subdomain"`
	Enabled    *bool  `json:"enabled"`
}

// validateProxy normalises p against its server and checks it does not collide with another
// tunnel on the same server (remote port per protocol, subdomain) or with the server's own ports.
func (m *Module) validateProxy(p *store.FrpProxy, srv *store.FrpServer) error {
	allow, _ := frpkit.ParsePortRanges(srv.AllowPorts)
	kp := frpkit.Proxy{Name: p.Name, Type: p.Type, LocalIP: p.LocalIP, LocalPort: p.LocalPort, RemotePort: p.RemotePort, Subdomain: p.Subdomain}
	if err := kp.Normalize(srv.SubdomainHost, allow); err != nil {
		return err
	}
	p.Name, p.Type, p.LocalIP, p.LocalPort, p.RemotePort, p.Subdomain = kp.Name, kp.Type, kp.LocalIP, kp.LocalPort, kp.RemotePort, kp.Subdomain
	if p.Type == frpkit.TypeTCP {
		reserved := map[int]bool{srv.BindPort: true, srv.DashboardPort: true}
		if srv.SubdomainHost != "" {
			reserved[srv.VhostHTTPPort], reserved[80], reserved[443] = true, true, true
		}
		if reserved[p.RemotePort] {
			return fmt.Errorf("远程端口 %d 已被服务端自身占用", p.RemotePort)
		}
	}
	others, err := m.st.ListFrpProxiesOfServer(srv.ID)
	if err != nil {
		return err
	}
	for _, o := range others {
		if o.ID == p.ID || !o.Enabled || !p.Enabled {
			continue
		}
		if p.Type != frpkit.TypeHTTP && o.Type == p.Type && o.RemotePort == p.RemotePort {
			return fmt.Errorf("远程端口 %d/%s 已被隧道 %s 使用", p.RemotePort, p.Type, o.Name)
		}
		if p.Type == frpkit.TypeHTTP && o.Type == frpkit.TypeHTTP && o.Subdomain == p.Subdomain {
			return fmt.Errorf("子域名 %s 已被隧道 %s 使用", p.Subdomain, o.Name)
		}
	}
	return nil
}

type proxyResult struct {
	Proxy   *store.FrpProxy `json:"proxy,omitempty"`
	Note    string          `json:"note,omitempty"`
	Warning string          `json:"warning,omitempty"`
}

// commit pushes the client config after a tunnel change; on failure undo() restores the database.
// Caddy is refreshed when an HTTP tunnel was involved.
func (m *Module) commit(ctx context.Context, c *store.FrpClient, srv *store.FrpServer, touchesHTTP bool, undo func()) (proxyResult, error) {
	note, err := m.applyClient(ctx, c)
	if err != nil {
		undo()
		return proxyResult{}, err
	}
	res := proxyResult{Note: note}
	if touchesHTTP {
		if err := m.applyCaddy(ctx, srv); err != nil {
			res.Warning = "隧道已生效，但更新服务端 Caddy（HTTPS）失败: " + err.Error()
		}
	}
	return res, nil
}

func (m *Module) loadClientServer(clientID string) (*store.FrpClient, *store.FrpServer, error) {
	c, err := m.st.GetFrpClient(clientID)
	if err != nil {
		return nil, nil, errors.New("未找到该客户端")
	}
	srv, err := m.st.GetFrpServer(c.ServerID)
	if err != nil {
		return nil, nil, errors.New("该客户端连接的服务端记录已不存在")
	}
	return c, srv, nil
}

func writeProxyErr(w http.ResponseWriter, err error) {
	if errors.Is(err, store.ErrFrpConflict) {
		httpx.WriteErr(w, http.StatusConflict, errors.New("该客户端已有同名隧道"))
		return
	}
	httpx.WriteErr(w, http.StatusBadRequest, err)
}

func (m *Module) handleCreateProxy(w http.ResponseWriter, r *http.Request) {
	var body proxyRequest
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	c, srv, err := m.loadClientServer(body.ClientID)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	p := &store.FrpProxy{ClientID: c.ID, Name: body.Name, Type: body.Type, LocalIP: body.LocalIP, LocalPort: body.LocalPort,
		RemotePort: body.RemotePort, Subdomain: body.Subdomain, Enabled: body.Enabled == nil || *body.Enabled}
	if err := m.validateProxy(p, srv); err != nil {
		writeProxyErr(w, err)
		return
	}
	if err := m.st.SaveFrpProxy(p); err != nil {
		writeProxyErr(w, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer cancel()
	res, err := m.commit(ctx, c, srv, p.Type == frpkit.TypeHTTP, func() { _ = m.st.DeleteFrpProxy(p.ID) })
	if err != nil {
		httpx.WriteErr(w, http.StatusBadGateway, fmt.Errorf("隧道未保存: %w", err))
		return
	}
	res.Proxy = p
	httpx.WriteJSON(w, http.StatusCreated, res)
}

func (m *Module) handleUpdateProxy(w http.ResponseWriter, r *http.Request) {
	var body proxyRequest
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	old, err := m.st.GetFrpProxy(chi.URLParam(r, "id"))
	if errors.Is(err, sql.ErrNoRows) {
		httpx.WriteErr(w, http.StatusNotFound, errors.New("未找到该隧道"))
		return
	} else if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	c, srv, err := m.loadClientServer(old.ClientID)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	p := *old
	p.Name, p.Type, p.LocalIP, p.LocalPort, p.RemotePort, p.Subdomain = body.Name, body.Type, body.LocalIP, body.LocalPort, body.RemotePort, body.Subdomain
	if body.Enabled != nil {
		p.Enabled = *body.Enabled
	}
	if err := m.validateProxy(&p, srv); err != nil {
		writeProxyErr(w, err)
		return
	}
	if err := m.st.SaveFrpProxy(&p); err != nil {
		writeProxyErr(w, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer cancel()
	touches := p.Type == frpkit.TypeHTTP || old.Type == frpkit.TypeHTTP
	res, err := m.commit(ctx, c, srv, touches, func() { _ = m.st.SaveFrpProxy(old) })
	if err != nil {
		httpx.WriteErr(w, http.StatusBadGateway, fmt.Errorf("修改未生效，已还原: %w", err))
		return
	}
	res.Proxy = &p
	httpx.WriteJSON(w, http.StatusOK, res)
}

func (m *Module) handleDeleteProxy(w http.ResponseWriter, r *http.Request) {
	m.mu.Lock()
	defer m.mu.Unlock()
	old, err := m.st.GetFrpProxy(chi.URLParam(r, "id"))
	if err != nil {
		httpx.WriteErr(w, http.StatusNotFound, errors.New("未找到该隧道"))
		return
	}
	c, srv, err := m.loadClientServer(old.ClientID)
	if err != nil {
		// Orphaned tunnel: just drop the record.
		_ = m.st.DeleteFrpProxy(old.ID)
		httpx.WriteJSON(w, http.StatusOK, proxyResult{})
		return
	}
	if err := m.st.DeleteFrpProxy(old.ID); err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer cancel()
	res, err := m.commit(ctx, c, srv, old.Type == frpkit.TypeHTTP, func() { _ = m.st.InsertFrpProxy(old) })
	if err != nil {
		httpx.WriteErr(w, http.StatusBadGateway, fmt.Errorf("删除未生效，已还原: %w", err))
		return
	}
	httpx.WriteJSON(w, http.StatusOK, res)
}
