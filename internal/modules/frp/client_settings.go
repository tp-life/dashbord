package frp

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	frpkit "dashbord/internal/frp"
	"dashbord/internal/httpx"
	"dashbord/internal/store"

	"github.com/go-chi/chi/v5"
)

func (m *Module) mountClientSettings(r chi.Router) {
	r.Post("/frp/servers/external", m.handleCreateExternalServer)
	r.Get("/frp/clients/{id}/settings", m.handleGetClientSettings)
	r.Post("/frp/clients/{id}/settings/preview", m.handlePreviewClientSettings)
	r.Put("/frp/clients/{id}/settings", m.handleSaveClientSettings)
}

// renderMaskedClientConfig renders frpc.toml with Token, AdminPass and P2P SecretKeys masked
// structurally so empty or short secrets never corrupt the output.
func renderMaskedClientConfig(opts *frpkit.ClientOptions) string {
	masked := *opts
	if masked.Token != "" {
		masked.Token = "********"
	}
	if masked.AdminPass != "" {
		masked.AdminPass = "********"
	}
	masked.ProxyURL = frpkit.MaskProxyURL(opts.ProxyURL)
	if len(opts.Proxies) > 0 {
		masked.Proxies = append([]frpkit.Proxy(nil), opts.Proxies...)
		for i := range masked.Proxies {
			if masked.Proxies[i].SecretKey != "" {
				masked.Proxies[i].SecretKey = "********"
			}
			if masked.Proxies[i].HTTPPass != "" {
				masked.Proxies[i].HTTPPass = "********"
			}
		}
	}
	if len(opts.Visitors) > 0 {
		masked.Visitors = append([]frpkit.Visitor(nil), opts.Visitors...)
		for i := range masked.Visitors {
			if masked.Visitors[i].SecretKey != "" {
				masked.Visitors[i].SecretKey = "********"
			}
		}
	}
	return maskSecrets(masked.RenderConfig(), opts.Token, opts.AdminPass)
}

type externalServerRequest struct {
	Addr          string `json:"addr"`
	BindPort      int    `json:"bind_port"`
	Token         string `json:"token"`
	SubdomainHost string `json:"subdomain_host"`
}

func parseExternalServer(in *externalServerRequest) (*store.FrpServer, error) {
	addr, err := frpkit.NormalizeHost(in.Addr)
	if err != nil {
		return nil, fmt.Errorf("服务端地址: %w", err)
	}
	port := in.BindPort
	if port == 0 {
		port = 7000
	}
	if port < 1 || port > 65535 {
		return nil, errors.New("服务端端口需在 1-65535 之间")
	}
	token := strings.TrimSpace(in.Token)
	// Reuse ClientOptions validation for token safety.
	check := frpkit.ClientOptions{ServerAddr: addr, ServerPort: port, Token: token}
	if err := check.Normalize(); err != nil {
		return nil, err
	}
	sub := strings.TrimPrefix(strings.ToLower(strings.Trim(strings.TrimSpace(in.SubdomainHost), ".")), "*.")
	if sub != "" {
		if _, err := frpkit.NormalizeHost(sub); err != nil {
			return nil, fmt.Errorf("子域名根域: %w", err)
		}
	}
	return &store.FrpServer{
		Addr:          addr,
		BindPort:      port,
		Token:         token,
		SubdomainHost: sub,
		Managed:       false,
		Service:       "external",
	}, nil
}

// handleCreateExternalServer registers an frps not managed via SSH so clients can connect to it
// on a fresh machine that has no remote frps host.
func (m *Module) handleCreateExternalServer(w http.ResponseWriter, r *http.Request) {
	var body externalServerRequest
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	srv, err := parseExternalServer(&body)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	if existing, err := m.st.FindFrpServerByAddr(srv.Addr, srv.BindPort); err == nil {
		httpx.WriteErr(w, http.StatusConflict, fmt.Errorf("已有 %s:%d 的服务端记录（%s），请直接使用或在服务端页修改", existing.Addr, existing.BindPort, orDash(existing.HostName)))
		return
	} else if !errors.Is(err, sql.ErrNoRows) {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	srv.HostID = store.NewExternalFrpHostID()
	if err := m.st.UpsertFrpServer(srv); err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	got, err := m.st.GetFrpServer(srv.ID)
	if err != nil {
		got = srv
	}
	httpx.WriteJSON(w, http.StatusCreated, map[string]any{"server": got})
}

// ---------- client settings form ----------

type clientSettingsRequest struct {
	ServerID  string `json:"server_id"`
	Name      string `json:"name"`
	AdminPort int    `json:"admin_port"`
	AdminUser string `json:"admin_user"`
	AdminPass string `json:"admin_pass"` // blank = keep current
	frpkit.ClientSettings
	// ProxyURL: nil, or the masked address as shown by the form, keeps the stored one.
	ProxyURL *string `json:"proxy_url"`
	Extra    string  `json:"extra"`
}

func (m *Module) clientConfigPath(c *store.FrpClient) string {
	if c.IsLocal() {
		return m.configPath()
	}
	return frpkit.FrpcConfig
}

func (m *Module) handleGetClientSettings(w http.ResponseWriter, r *http.Request) {
	c, err := m.st.GetFrpClient(chi.URLParam(r, "id"))
	if err != nil {
		httpx.WriteErr(w, http.StatusNotFound, errors.New("未找到该客户端"))
		return
	}
	opts := frpkit.ParseClientSavedSettings(c.Options)
	if opts.LogLevel == "" {
		opts.LogLevel = "info"
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"server_id":      c.ServerID,
		"name":           c.Name,
		"admin_port":     c.AdminPort,
		"admin_user":     c.AdminUser,
		"has_admin_pass": c.AdminPass != "",
		"options":        opts,
		"proxy_url":      frpkit.MaskProxyURL(c.ProxyURL),
		"extra":          c.Extra,
		"path":           m.clientConfigPath(c),
	})
}

// buildClientSettings validates a client settings request against its target server and tunnels,
// returning the next client record, target server and rendered ClientOptions.
func (m *Module) buildClientSettings(c *store.FrpClient, body *clientSettingsRequest) (*store.FrpClient, *store.FrpServer, *frpkit.ClientOptions, error) {
	serverID := strings.TrimSpace(body.ServerID)
	if serverID == "" {
		serverID = c.ServerID
	}
	srv, err := m.st.GetFrpServer(serverID)
	if err != nil {
		return nil, nil, nil, errors.New("未找到所选的服务端")
	}
	proxies, err := m.st.ListFrpProxies(c.ID)
	if err != nil {
		return nil, nil, nil, err
	}
	if srv.ID != c.ServerID {
		if err := m.checkClientServerSwitch(c, srv, proxies); err != nil {
			return nil, nil, nil, err
		}
	}

	next := *c
	next.ServerID = srv.ID
	next.Name = strings.TrimSpace(body.Name)
	next.AdminPort = body.AdminPort
	next.AdminUser = strings.TrimSpace(body.AdminUser)
	if strings.TrimSpace(body.AdminPass) != "" {
		next.AdminPass = strings.TrimSpace(body.AdminPass)
	}
	if body.ProxyURL != nil {
		if v := strings.TrimSpace(*body.ProxyURL); v != frpkit.MaskProxyURL(c.ProxyURL) {
			if strings.Contains(v, ":"+frpkit.MaskedURLPassword+"@") {
				return nil, nil, nil, errors.New("修改代理地址时请重新填写密码")
			}
			next.ProxyURL = v
		}
	}
	next.Extra = strings.TrimSpace(strings.ReplaceAll(body.Extra, "\r\n", "\n"))

	opts := frpkit.ClientFromRecords(srv, &next, proxies, frpkit.StoreLookup(m.st))
	opts.ApplySettings(body.ClientSettings)
	if err := opts.Normalize(); err != nil {
		return nil, nil, nil, err
	}
	if err := frpkit.ValidateClientExtraForOptions(next.Extra, &opts); err != nil {
		return nil, nil, nil, err
	}
	next.ProxyURL = opts.ProxyURL
	next.Name, next.AdminPort, next.AdminUser, next.AdminPass = opts.User, opts.AdminPort, opts.AdminUser, opts.AdminPass
	next.Options = opts.SavedJSON()
	return &next, srv, &opts, nil
}

// checkClientServerSwitch ensures moving c to srv won't violate srv's port/subdomain rules or
// break cross-client P2P visitors.
func (m *Module) checkClientServerSwitch(c *store.FrpClient, srv *store.FrpServer, proxies []*store.FrpProxy) error {
	for _, p := range proxies {
		if p.Type == frpkit.TypeVisitor {
			return fmt.Errorf("客户端有 P2P 访问端「%s」，请先删除访问端再切换服务端", p.Name)
		}
		if isP2P(p.Type) {
			if vs, err := m.st.ListFrpVisitorsOf(p.ID); err == nil && len(vs) > 0 {
				return fmt.Errorf("点对点隧道「%s」正被其他客户端访问，请先删除对应访问端再切换服务端", p.Name)
			}
		}
	}
	allow, _ := frpkit.ParsePortRanges(srv.AllowPorts)
	others, _ := m.st.ListFrpProxiesOfServer(srv.ID)
	for _, p := range proxies {
		if !p.Enabled || isP2P(p.Type) || p.Type == frpkit.TypeVisitor {
			continue
		}
		kp, _ := frpkit.ProxyFromRecord(p)
		if err := kp.Normalize(srv.SubdomainHost, allow); err != nil {
			return fmt.Errorf("现有隧道「%s」不适用于新服务端: %w", p.Name, err)
		}
		for _, o := range others {
			if !o.Enabled || o.ClientID == c.ID {
				continue
			}
			if (p.Type == frpkit.TypeTCP || p.Type == frpkit.TypeUDP) && o.Type == p.Type && o.RemotePort == p.RemotePort {
				return fmt.Errorf("现有隧道「%s」的远程端口 %d/%s 与新服务端上的隧道「%s」冲突", p.Name, p.RemotePort, p.Type, o.Name)
			}
			if p.Type == frpkit.TypeHTTP && o.Type == frpkit.TypeHTTP && p.Subdomain != "" && o.Subdomain == p.Subdomain {
				return fmt.Errorf("现有隧道「%s」的子域名 %s 与新服务端上的隧道「%s」冲突", p.Name, p.Subdomain, o.Name)
			}
		}
	}
	return nil
}

func (m *Module) handlePreviewClientSettings(w http.ResponseWriter, r *http.Request) {
	c, err := m.st.GetFrpClient(chi.URLParam(r, "id"))
	if err != nil {
		httpx.WriteErr(w, http.StatusNotFound, errors.New("未找到该客户端"))
		return
	}
	var body clientSettingsRequest
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	_, _, opts, err := m.buildClientSettings(c, &body)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]string{
		"config": renderMaskedClientConfig(opts),
		"path":   m.clientConfigPath(c),
	})
}

func (m *Module) handleSaveClientSettings(w http.ResponseWriter, r *http.Request) {
	var body clientSettingsRequest
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	c, err := m.st.GetFrpClient(chi.URLParam(r, "id"))
	if err != nil {
		httpx.WriteErr(w, http.StatusNotFound, errors.New("未找到该客户端"))
		return
	}
	next, srv, opts, err := m.buildClientSettings(c, &body)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()
	var note string
	if c.IsLocal() {
		note, err = m.restartLocalClient(ctx, next, opts)
	} else {
		note, err = m.restartRemoteClient(ctx, next, opts)
	}
	if err != nil {
		httpx.WriteErr(w, http.StatusBadGateway, err)
		return
	}
	oldServerID, oldName := c.ServerID, c.Name
	if err := m.st.UpsertFrpClient(next); err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, fmt.Errorf("frpc 已按新配置运行，但保存记录失败: %w", err))
		return
	}

	var warnings []string
	if oldName != next.Name {
		if proxies, err := m.st.ListFrpProxies(next.ID); err == nil {
			for _, p := range proxies {
				if isP2P(p.Type) {
					if wmsg := m.refreshVisitors(ctx, p.ID, false); wmsg != "" {
						warnings = append(warnings, wmsg)
					}
				}
			}
		}
	}
	if oldServerID != next.ServerID {
		if proxies, err := m.st.ListFrpProxies(next.ID); err == nil {
			hasHTTP := false
			for _, p := range proxies {
				hasHTTP = hasHTTP || (p.Enabled && p.Type == frpkit.TypeHTTP)
			}
			if hasHTTP {
				if oldSrv, err := m.st.GetFrpServer(oldServerID); err == nil {
					if err := m.applyCaddy(ctx, oldSrv); err != nil {
						warnings = append(warnings, "更新旧服务端 Caddy 失败: "+err.Error())
					}
				}
				if err := m.applyCaddy(ctx, srv); err != nil {
					warnings = append(warnings, "更新新服务端 Caddy 失败: "+err.Error())
				}
			}
		}
	}
	if !srv.HasToken {
		warnings = append(warnings, "所选服务端当前未记录 Token；若服务端开启了 Token 认证，请在「服务端」页补充 Token")
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"note": note, "warnings": warnings, "client": next, "proxy_url": frpkit.MaskProxyURL(next.ProxyURL)})
}

// restartClient pushes c's current config and restarts frpc (when running), used after server
// connection parameters (addr / bind_port / token) changed.
func (m *Module) restartClient(ctx context.Context, c *store.FrpClient) (string, error) {
	_, opts, err := m.clientOptions(c)
	if err != nil {
		return "", err
	}
	if c.IsLocal() {
		return m.restartLocalClient(ctx, c, opts)
	}
	return m.restartRemoteClient(ctx, c, opts)
}
