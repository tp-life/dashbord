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
	r.Get("/frp/servers/{id}/token", m.handleServerToken)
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
	r.Get("/frp/proxies/{id}/secret", m.handleProxySecret)
	r.Post("/frp/probe", m.handleProbe)
	m.mountServers(r)
	m.mountLocalImport(r)
	m.mountClientSettings(r)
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
	for _, p := range proxies {
		p.SecretKey = "" // revealed on demand (handleProxySecret)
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
	out := map[string]any{"state": state, "proxies": proxies, "probes": m.probeClient(ctx, c)}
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
	opts := frpkit.ClientFromRecords(srv, c, proxies, frpkit.StoreLookup(m.st))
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
	cfg := renderMaskedClientConfig(opts)
	p := m.clientConfigPath(c)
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
	ServerID string `json:"server_id"`
	// ExternalServer lets a fresh machine install local frpc directly against an external frps
	// without setting up a remote host first.
	ExternalServer *externalServerRequest `json:"external_server,omitempty"`
	Name           string                 `json:"name"`
	AdminPort      int                    `json:"admin_port"`
	Version        string                 `json:"version"`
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
	var srv *store.FrpServer
	var updateExtSrv bool
	if strings.TrimSpace(body.ServerID) != "" {
		var err error
		srv, err = m.st.GetFrpServer(body.ServerID)
		if err != nil {
			httpx.WriteErr(w, http.StatusBadRequest, errors.New("请选择一个已有的 frps 服务端，或切换到手动填写外部服务端"))
			return
		}
	} else if body.ExternalServer != nil {
		parsed, err := parseExternalServer(body.ExternalServer)
		if err != nil {
			httpx.WriteErr(w, http.StatusBadRequest, err)
			return
		}
		if existing, err := m.st.FindFrpServerByAddr(parsed.Addr, parsed.BindPort); err == nil {
			if existing.External {
				srv = existing
				if parsed.Token != "" && parsed.Token != existing.Token {
					srv.Token = parsed.Token
					updateExtSrv = true
				}
				if parsed.SubdomainHost != "" && parsed.SubdomainHost != existing.SubdomainHost {
					srv.SubdomainHost = parsed.SubdomainHost
					updateExtSrv = true
				}
			} else if parsed.Token != "" && existing.Token != "" && parsed.Token != existing.Token {
				httpx.WriteErr(w, http.StatusConflict, errors.New("该地址已存在服务端记录，但填写的 Token 与记录不一致；请直接选择该服务端或在服务端页确认 Token"))
				return
			} else {
				srv = existing
			}
		} else if errors.Is(err, sql.ErrNoRows) {
			srv = parsed
		} else {
			httpx.WriteErr(w, http.StatusInternalServerError, err)
			return
		}
	} else {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("请选择一个服务端，或填写外部服务端地址"))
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
	if err := m.installLocal(ctx, srv, rec, version, updateExtSrv, emit); err != nil {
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
	hostMissing := !srv.External
	if hostMissing {
		if _, err := m.st.GetHost(srv.HostID); err == nil {
			hostMissing = false
		}
	}
	if srv.External || hostMissing {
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
			if _, err := m.restartClient(ctx, c); err != nil {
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
	// stcp / xtcp: empty keeps the current key (or generates one).
	SecretKey string `json:"secret_key"`
	// visitor: the stcp / xtcp tunnel to open and the local port to listen on.
	TargetID string `json:"target_id"`
	BindPort int    `json:"bind_port"`
}

func (b *proxyRequest) apply(p *store.FrpProxy) {
	p.Name, p.Type, p.LocalIP, p.LocalPort, p.RemotePort, p.Subdomain = b.Name, b.Type, b.LocalIP, b.LocalPort, b.RemotePort, b.Subdomain
	p.TargetID, p.BindPort = b.TargetID, b.BindPort
	if strings.TrimSpace(b.SecretKey) != "" {
		p.SecretKey = b.SecretKey
	}
	if b.Enabled != nil {
		p.Enabled = *b.Enabled
	}
}

// validateProxy normalises p against its server and checks it does not collide with another
// tunnel on the same server (remote port per protocol, subdomain) or with the server's own ports.
func (m *Module) validateProxy(p *store.FrpProxy, srv *store.FrpServer) error {
	p.Type = strings.ToLower(strings.TrimSpace(p.Type))
	if p.Type == frpkit.TypeVisitor {
		return m.validateVisitor(p, srv)
	}
	p.TargetID, p.BindPort = "", 0
	if p.Type == frpkit.TypeSTCP || p.Type == frpkit.TypeXTCP {
		if strings.TrimSpace(p.SecretKey) == "" {
			p.SecretKey = frpkit.RandomSecret(12)
		}
	} else {
		p.SecretKey = ""
	}
	allow, _ := frpkit.ParsePortRanges(srv.AllowPorts)
	kp := frpkit.Proxy{Name: p.Name, Type: p.Type, LocalIP: p.LocalIP, LocalPort: p.LocalPort, RemotePort: p.RemotePort, Subdomain: p.Subdomain, SecretKey: p.SecretKey}
	if err := kp.Normalize(srv.SubdomainHost, allow); err != nil {
		return err
	}
	p.Name, p.Type, p.LocalIP, p.LocalPort, p.RemotePort, p.Subdomain, p.SecretKey = kp.Name, kp.Type, kp.LocalIP, kp.LocalPort, kp.RemotePort, kp.Subdomain, kp.SecretKey
	if p.Type == frpkit.TypeSTCP || p.Type == frpkit.TypeXTCP {
		return nil // nothing public to collide with
	}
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
		if (p.Type == frpkit.TypeTCP || p.Type == frpkit.TypeUDP) && o.Type == p.Type && o.RemotePort == p.RemotePort {
			return fmt.Errorf("远程端口 %d/%s 已被隧道 %s 使用", p.RemotePort, p.Type, o.Name)
		}
		if p.Type == frpkit.TypeHTTP && o.Type == frpkit.TypeHTTP && o.Subdomain == p.Subdomain {
			return fmt.Errorf("子域名 %s 已被隧道 %s 使用", p.Subdomain, o.Name)
		}
	}
	return nil
}

// validateVisitor checks the accessing side of a P2P tunnel: the target must be an stcp / xtcp
// tunnel of another client on the same frps, and the local port must be free among its visitors.
func (m *Module) validateVisitor(p *store.FrpProxy, srv *store.FrpServer) error {
	p.Name = strings.TrimSpace(p.Name)
	if err := frpkit.CheckName(p.Name); err != nil {
		return err
	}
	t, err := m.st.GetFrpProxy(p.TargetID)
	if err != nil || (t.Type != frpkit.TypeSTCP && t.Type != frpkit.TypeXTCP) {
		return errors.New("请选择一条点对点（stcp / xtcp）隧道作为访问目标")
	}
	if t.ClientID == p.ClientID {
		return errors.New("访问端和提供端不能是同一个客户端")
	}
	tc, err := m.st.GetFrpClient(t.ClientID)
	if err != nil || tc.ServerID != srv.ID {
		return errors.New("访问端和提供端需要连接同一个 frps 服务端")
	}
	addr, err := frpkit.NormalizeVisitorBind(p.LocalIP, p.BindPort)
	if err != nil {
		return err
	}
	p.LocalIP, p.LocalPort, p.RemotePort, p.Subdomain, p.SecretKey = addr, 0, 0, "", ""
	mine, err := m.st.ListFrpProxies(p.ClientID)
	if err != nil {
		return err
	}
	for _, o := range mine {
		if o.ID != p.ID && o.Enabled && p.Enabled && o.Type == frpkit.TypeVisitor && o.BindPort == p.BindPort {
			return fmt.Errorf("本地端口 %d 已被访问端 %s 使用", p.BindPort, o.Name)
		}
	}
	return nil
}

// refreshVisitors re-applies the clients that visit a P2P tunnel after it changed (key, name,
// type, enabled) or was deleted; returns a warning for clients that could not be updated.
func (m *Module) refreshVisitors(ctx context.Context, targetID string, deleted bool) string {
	visitors, err := m.st.ListFrpVisitorsOf(targetID)
	if err != nil || len(visitors) == 0 {
		return ""
	}
	done := map[string]bool{}
	var failed []string
	for _, v := range visitors {
		if deleted {
			_ = m.st.DeleteFrpProxy(v.ID)
		}
		if done[v.ClientID] {
			continue
		}
		done[v.ClientID] = true
		c, err := m.st.GetFrpClient(v.ClientID)
		if err != nil {
			continue
		}
		if _, err := m.applyClient(ctx, c); err != nil {
			failed = append(failed, c.Name+"（"+err.Error()+"）")
		}
	}
	if len(failed) > 0 {
		return "以下访问端未能同步更新：" + strings.Join(failed, "、")
	}
	return ""
}

func isP2P(t string) bool { return t == frpkit.TypeSTCP || t == frpkit.TypeXTCP }

func joinWarn(a, b string) string {
	if a == "" {
		return b
	}
	if b == "" {
		return a
	}
	return a + "；" + b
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
	p := &store.FrpProxy{ClientID: c.ID, Enabled: true}
	body.apply(p)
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
	res.Warning = joinWarn(res.Warning, m.probeWarning(ctx, c, p))
	cp := *p
	cp.SecretKey = ""
	res.Proxy = &cp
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
	body.apply(&p)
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
	if isP2P(old.Type) {
		res.Warning = joinWarn(res.Warning, m.refreshVisitors(ctx, p.ID, !isP2P(p.Type)))
	}
	res.Warning = joinWarn(res.Warning, m.probeWarning(ctx, c, &p))
	p.SecretKey = ""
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
	if isP2P(old.Type) {
		res.Warning = joinWarn(res.Warning, m.refreshVisitors(ctx, old.ID, true))
	}
	httpx.WriteJSON(w, http.StatusOK, res)
}

// handleProxySecret reveals a P2P tunnel's key, for configuring a visitor by hand.
func (m *Module) handleProxySecret(w http.ResponseWriter, r *http.Request) {
	p, err := m.st.GetFrpProxy(chi.URLParam(r, "id"))
	if err != nil || p.SecretKey == "" {
		httpx.WriteErr(w, http.StatusNotFound, errors.New("该隧道没有访问密钥"))
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]string{"secret_key": p.SecretKey})
}
