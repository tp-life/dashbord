// Package proxyd integrates the proxyd daemon (mihomo-based local proxy) through its local HTTP API.
// proxyd keeps running as its own root service; dashbord only talks to 127.0.0.1:19091 with the
// api-secret the user pastes once.
package proxyd

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/tp-life/workbench/module"

	"dashbord/internal/connector"
	"dashbord/internal/httpx"
	"dashbord/modules/hostkit/cmdkit"
)

// ID is the integration identifier and route prefix (/api/x/proxyd).
const ID = "proxyd"

// Meta mirrors proxyd's GET /api/meta.
type Meta struct {
	Name         string   `json:"name"`
	Version      string   `json:"version"`
	APIVersion   int      `json:"api_version"`
	Capabilities []string `json:"capabilities"`
}

// Integration implements connector.Integration for proxyd.
type Integration struct {
	// ConsoleAddr is the listen address of the single-sign-on console proxy ("" disables it).
	ConsoleAddr string
	// Local runs commands on this machine (sudo-capable); used by the installer.
	Local cmdkit.Runner
	// ReleaseAPI overrides the GitHub "latest release" endpoint (tests).
	ReleaseAPI string
	// GOOS overrides the operating system the installer and service refs target (tests).
	GOOS string

	mu     sync.RWMutex
	client *connector.HTTPClient
	webURL string

	// Stale-while-revalidate summary cache so /api/workspace/summary does not block on local HTTP calls.
	sumMu         sync.Mutex
	sumVal        module.Summary
	sumAt         time.Time
	sumGen        uint64
	sumRefreshing bool
}

func (p *Integration) invalidateSummaryCache() {
	p.sumMu.Lock()
	p.sumAt = time.Time{}
	p.sumGen++
	p.sumRefreshing = false
	p.sumMu.Unlock()
}

// New returns an unconfigured proxyd integration.
func New() *Integration { return &Integration{} }

func (p *Integration) ID() string { return ID }

func (p *Integration) Spec() connector.Spec {
	return connector.Spec{
		ID:          ID,
		Title:       "proxyd 代理",
		Description: "本机代理守护进程：模式、TUN、出口与 Tailscale 兼容",
		Kind:        connector.KindHTTP,
		Fields: []connector.Field{
			{Key: "url", Label: "API 地址", Type: connector.FieldURL, Default: "http://127.0.0.1:19091", Required: true, Help: "proxyd 配置里的 api-listen"},
			{Key: "username", Label: "用户名", Type: connector.FieldText, Default: "proxyd", Help: "Basic 认证用户名，proxyd 固定为 proxyd"},
			{Key: "password", Label: "api-secret", Type: connector.FieldPassword, Help: "proxyd 配置中的 api-secret（未设置可留空）"},
			{Key: "web_url", Label: "控制台地址", Type: connector.FieldURL, Placeholder: "留空则与 API 地址相同", Help: "「打开完整控制台」使用的地址"},
		},
		Services: serviceRefs(p.goos()),
		Docs:     "api-secret 位于 " + p.configPath() + "，可执行 sudo grep api-secret " + p.configPath() + " 查看。",
	}
}

func clientFor(spec connector.Spec, cfg connector.Config) *connector.HTTPClient {
	return &connector.HTTPClient{
		BaseURL:  cfg.Get(spec, "url"),
		Username: cfg.Get(spec, "username"),
		Password: cfg.Get(spec, "password"),
		Timeout:  10 * time.Second,
	}
}

func (p *Integration) Configure(cfg connector.Config) {
	spec := p.Spec()
	c := clientFor(spec, cfg)
	web := cfg.Get(spec, "web_url")
	if web == "" {
		web = c.BaseURL
	}
	if n, err := connector.NormalizeBaseURL(web); err == nil {
		web = n
	}
	p.mu.Lock()
	p.client, p.webURL = c, web
	p.mu.Unlock()
	p.invalidateSummaryCache()
}

func (p *Integration) get() (*connector.HTTPClient, string) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.client, p.webURL
}

// Check prefers /api/meta (version + capabilities) and falls back to /healthz plus an authenticated
// /api/overview call so older proxyd builds still work and bad credentials are reported.
func (p *Integration) Check(ctx context.Context, cfg connector.Config) connector.Status {
	c := clientFor(p.Spec(), cfg)
	var meta Meta
	err := c.Get(ctx, "/api/meta", &meta)
	if err == nil && meta.Name == "proxyd" {
		return connector.Status{State: connector.StateOK, Version: meta.Version, Capabilities: meta.Capabilities}
	}
	var he *connector.HTTPError
	if errors.As(err, &he) && (he.Status == http.StatusUnauthorized || he.Status == http.StatusForbidden) {
		return connector.Status{State: connector.StateError, Message: err.Error()}
	}
	if err != nil && !(errors.As(err, &he) && he.Status == http.StatusNotFound) {
		return connector.Status{State: connector.StateError, Message: err.Error()}
	}
	// Older proxyd without /api/meta.
	var ov struct {
		Mode string `json:"mode"`
	}
	if err := c.Get(ctx, "/api/overview", &ov); err != nil {
		return connector.Status{State: connector.StateError, Message: err.Error()}
	}
	return connector.Status{State: connector.StateOK, Message: "旧版 proxyd（无 /api/meta），部分联动功能可能不可用",
		Capabilities: []string{"overview", "traffic-stream", "mode", "tun", "system-proxy", "dns-preset", "group-select", "manual-nodes"}}
}

func (p *Integration) Close() error { return nil }

// ---------- programmatic API (used by event subscribers and other modules) ----------

// Client returns the configured HTTP client, or an error when unconfigured.
func (p *Integration) Client() (*connector.HTTPClient, error) {
	c, _ := p.get()
	if c == nil {
		return nil, errors.New("proxyd 未配置")
	}
	return c, nil
}

// TailscaleCompat mirrors proxyd's tailscale-compat status (subset).
type TailscaleCompat struct {
	Enabled       bool     `json:"enabled"`
	DetectEnabled bool     `json:"detect_enabled"`
	ControlHosts  []string `json:"control_hosts"`
}

// AddControlHost merges host into proxyd's tailscale-compat control-hosts (idempotent).
// It returns whether proxyd's config changed.
func (p *Integration) AddControlHost(ctx context.Context, host string) (bool, error) {
	c, err := p.Client()
	if err != nil {
		return false, err
	}
	host = strings.ToLower(strings.TrimSpace(host))
	if host == "" {
		return false, errors.New("域名为空")
	}
	var cur TailscaleCompat
	if err := c.Get(ctx, "/api/tailscale-compat", &cur); err != nil {
		return false, err
	}
	for _, h := range cur.ControlHosts {
		if strings.EqualFold(h, host) {
			return false, nil
		}
	}
	in := map[string]any{
		"enabled":        cur.Enabled,
		"detect_enabled": cur.DetectEnabled,
		"control_hosts":  append(append([]string(nil), cur.ControlHosts...), host),
	}
	if err := c.Post(ctx, "/api/tailscale-compat", in, nil); err != nil {
		return false, err
	}
	return true, nil
}

// AddManualNode adds a share link (vless://, hysteria2:// ...) as a manual node.
func (p *Integration) AddManualNode(ctx context.Context, name, link string) error {
	c, err := p.Client()
	if err != nil {
		return err
	}
	return c.Post(ctx, "/api/manual-nodes", map[string]string{"url": link, "name": name}, nil)
}

// MixedProxyAddr returns the SOCKS5/HTTP mixed proxy address (host:port) from the overview.
func (p *Integration) MixedProxyAddr(ctx context.Context) (string, error) {
	c, err := p.Client()
	if err != nil {
		return "", err
	}
	var ov struct {
		Listen    string `json:"listen"`
		MixedPort int    `json:"mixed_port"`
	}
	if err := c.Get(ctx, "/api/overview", &ov); err != nil {
		return "", err
	}
	if ov.MixedPort <= 0 {
		return "", errors.New("proxyd 未开启混合代理端口")
	}
	host := ov.Listen
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}
	return fmt.Sprintf("%s:%d", host, ov.MixedPort), nil
}

// ---------- routes (/api/x/proxyd) ----------

func (p *Integration) Mount(r chi.Router) {
	r.Get("/overview", p.handleOverview)
	r.Get("/traffic", p.handleTraffic)
	r.Post("/mode", p.forward("/api/mode", validateMode))
	r.Post("/tun", p.forward("/api/tun", validateEnabled))
	r.Post("/system-proxy", p.forward("/api/system-proxy", validateEnabled))
	r.Post("/dns-preset", p.forward("/api/dns-preset", validatePreset))
	r.Post("/test", p.forward("/api/test", nil))
	r.Post("/groups/{name}/select", p.handleSelect)
	r.Get("/console", p.handleConsole)
	r.Get("/remote/terminal", p.handleTerminal)
	p.mountRelays(r)
}

func writeErr(w http.ResponseWriter, err error) {
	code := http.StatusBadGateway
	var he *connector.HTTPError
	if errors.As(err, &he) && he.Status >= 400 && he.Status < 500 && he.Status != http.StatusUnauthorized && he.Status != http.StatusForbidden {
		code = http.StatusBadRequest
	}
	httpx.WriteJSON(w, code, map[string]string{"error": "proxyd: " + err.Error()})
}

// handleOverview passes proxyd's overview through unchanged; the UI reads the fields it needs.
func (p *Integration) handleOverview(w http.ResponseWriter, r *http.Request) {
	c, err := p.Client()
	if err != nil {
		writeErr(w, err)
		return
	}
	var raw json.RawMessage
	if err := c.Get(r.Context(), "/api/overview", &raw); err != nil {
		writeErr(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_, _ = w.Write(raw)
}

// handleTraffic relays proxyd's NDJSON traffic stream.
func (p *Integration) handleTraffic(w http.ResponseWriter, r *http.Request) {
	c, err := p.Client()
	if err != nil {
		writeErr(w, err)
		return
	}
	resp, err := c.Stream(r.Context(), "/api/traffic")
	if err != nil {
		writeErr(w, err)
		return
	}
	defer resp.Body.Close()
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/x-ndjson; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	br := bufio.NewReader(resp.Body)
	for {
		line, err := br.ReadBytes('\n')
		if len(line) > 0 {
			if _, werr := w.Write(line); werr != nil {
				return
			}
			flusher.Flush()
		}
		if err != nil {
			return
		}
	}
}

func validateMode(b map[string]any) error {
	switch b["mode"] {
	case "rule", "global", "direct":
		return nil
	}
	return errors.New("mode 只能是 rule / global / direct")
}

func validateEnabled(b map[string]any) error {
	if _, ok := b["enabled"].(bool); !ok {
		return errors.New("enabled 必须是布尔值")
	}
	return nil
}

func validatePreset(b map[string]any) error {
	switch b["preset"] {
	case "off", "fake-ip", "redir-host":
		return nil
	}
	return errors.New("preset 只能是 off / fake-ip / redir-host")
}

// forward validates a small JSON body and POSTs it to proxyd, returning proxyd's response body.
func (p *Integration) forward(path string, validate func(map[string]any) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		c, err := p.Client()
		if err != nil {
			writeErr(w, err)
			return
		}
		body := map[string]any{}
		data, _ := io.ReadAll(http.MaxBytesReader(w, r.Body, 64<<10))
		if len(strings.TrimSpace(string(data))) > 0 {
			if err := json.Unmarshal(data, &body); err != nil {
				httpx.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "请求格式错误"})
				return
			}
		}
		if validate != nil {
			if err := validate(body); err != nil {
				httpx.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
				return
			}
		}
		var out json.RawMessage
		if err := c.Post(r.Context(), path, body, &out); err != nil {
			writeErr(w, err)
			return
		}
		p.invalidateSummaryCache()
		if len(out) == 0 {
			out = json.RawMessage(`{"ok":true}`)
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_, _ = w.Write(out)
	}
}

func (p *Integration) handleSelect(w http.ResponseWriter, r *http.Request) {
	name := chi.URLParam(r, "name")
	if name == "" {
		httpx.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "分组名为空"})
		return
	}
	p.forward("/api/groups/"+url.PathEscape(name)+"/select", func(b map[string]any) error {
		if s, _ := b["node"].(string); strings.TrimSpace(s) == "" {
			return errors.New("node 不能为空")
		}
		return nil
	})(w, r)
}

// handleConsole returns the console URL: the single-sign-on proxy when the browser can reach it
// under the panel's hostname, else proxyd's own address (the browser then asks for api-secret).
func (p *Integration) handleConsole(w http.ResponseWriter, r *http.Request) {
	_, web := p.get()
	sso, ok := ConsoleURL(r.Host, p.ConsoleAddr, r.TLS != nil)
	out := map[string]any{"direct_url": web, "sso": ok, "url": web}
	if ok {
		out["url"] = sso
	}
	httpx.WriteJSON(w, http.StatusOK, out)
}

// ExportConfigYAML fetches proxyd's full YAML configuration via GET /api/config/export?mask_tokens=false.
// Tokens must remain unmasked so splicing remote proxy subsets back into local YAML never overwrites
// local secrets or subscription URLs with redacted placeholders.
func (p *Integration) ExportConfigYAML(ctx context.Context) (string, string, error) {
	c, err := p.Client()
	if err != nil {
		return "", "", err
	}
	resp, err := c.DoRaw(ctx, http.MethodGet, "/api/config/export?mask_tokens=false", nil, nil)
	if err != nil {
		return "", "", err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return "", "", err
	}
	if resp.StatusCode/100 != 2 {
		return "", "", fmt.Errorf("proxyd 导出配置失败 (%s): %s", resp.Status, strings.TrimSpace(string(body)))
	}
	return string(body), resp.Header.Get("X-Proxyd-Config-Digest"), nil
}

// PreviewImportYAML posts candidate YAML to proxyd's /api/config/import/preview.
func (p *Integration) PreviewImportYAML(ctx context.Context, yamlText string) (map[string]any, error) {
	return p.postConfigYAML(ctx, "/api/config/import/preview", yamlText, "")
}

// ImportConfigYAML applies candidate YAML to proxyd via /api/config/import.
func (p *Integration) ImportConfigYAML(ctx context.Context, yamlText, digest string) (map[string]any, error) {
	return p.postConfigYAML(ctx, "/api/config/import", yamlText, digest)
}

func (p *Integration) postConfigYAML(ctx context.Context, path, yamlText, digest string) (map[string]any, error) {
	c, err := p.Client()
	if err != nil {
		return nil, err
	}
	h := http.Header{"Content-Type": []string{"application/x-yaml; charset=utf-8"}}
	if digest != "" {
		h.Set("X-Proxyd-Config-Digest", digest)
	}
	resp, err := c.DoRaw(ctx, http.MethodPost, path, strings.NewReader(yamlText), h)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode/100 != 2 {
		return nil, fmt.Errorf("proxyd 配置操作失败 (%s): %s", resp.Status, strings.TrimSpace(string(body)))
	}
	out := map[string]any{}
	if len(body) > 0 {
		if err := json.Unmarshal(body, &out); err != nil {
			out["raw"] = string(body)
		}
	}
	return out, nil
}
