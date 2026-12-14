package proxyd

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"dashbord/internal/connector"
	"dashbord/internal/httpx"

	"github.com/go-chi/chi/v5"
)

// longOp is the timeout for proxyd calls that run synchronously on its side (subscription
// refresh/test/update may take up to 3 minutes there).
const longOp = 3*time.Minute + 15*time.Second

// param kinds accepted in relayed paths.
const (
	pName     = "name"     // free text, path-escaped
	pIndex    = "index"    // non-negative integer
	pID       = "id"       // opaque id: [A-Za-z0-9_.-]
	pModule   = "module"   // proxyd module id
	pProtocol = "protocol" // remote desktop protocol
)

// relay is one allowlisted dashbord route → proxyd endpoint mapping. Only these routes are
// reachable through dashbord. JSON routes pass a JSON object body (≤64 KiB) through unchanged;
// raw routes pass the body, Content-Type and a few known headers as-is (YAML import/export, text).
type relay struct {
	method   string
	path     string            // dashbord route under /api/x/proxyd, chi syntax
	upstream string            // proxyd path, {param} placeholders filled from the route
	params   map[string]string // chi param name → kind (p* constants)
	query    []string          // query keys passed through
	long     bool              // proxyd runs the operation synchronously (up to minutes)
	raw      bool
	stream   bool // body and response are streamed unbuffered with no size cap or timeout (file transfer)
}

func params(kv ...string) map[string]string {
	m := map[string]string{}
	for i := 0; i+1 < len(kv); i += 2 {
		m[kv[i]] = kv[i+1]
	}
	return m
}

const (
	get = http.MethodGet
	pst = http.MethodPost
	put = http.MethodPut
	del = http.MethodDelete
	pch = http.MethodPatch
)

var (
	byName  = params("name", pName)
	byIndex = params("index", pIndex)
	byID    = params("id", pID)
)

var relays = []relay{
	// connections & logs
	{method: get, path: "/connections", upstream: "/api/connections"},
	{method: del, path: "/connections", upstream: "/api/connections"},
	{method: del, path: "/connections/{id}", upstream: "/api/connections/{id}", params: byID},
	{method: get, path: "/logs", upstream: "/api/logs", query: []string{"tail", "level"}},
	// proxy settings
	{method: get, path: "/adblock", upstream: "/api/adblock"},
	{method: put, path: "/adblock", upstream: "/api/adblock"},
	{method: get, path: "/tailscale-compat", upstream: "/api/tailscale-compat"},
	{method: pst, path: "/tailscale-compat", upstream: "/api/tailscale-compat"},
	{method: pst, path: "/port-range", upstream: "/api/port-range"},
	{method: pst, path: "/port-mapping", upstream: "/api/port-mapping"},
	{method: pst, path: "/auto-port", upstream: "/api/auto-port"},
	{method: pst, path: "/main-port", upstream: "/api/main-port"},
	{method: pst, path: "/lan-share", upstream: "/api/lan-share"},
	// subscriptions
	{method: pst, path: "/refresh", upstream: "/api/refresh"},
	{method: pst, path: "/subscriptions", upstream: "/api/subscriptions"},
	{method: put, path: "/subscriptions/{name}", upstream: "/api/subscriptions/{name}", params: byName, long: true},
	{method: del, path: "/subscriptions/{name}", upstream: "/api/subscriptions/{name}", params: byName},
	{method: pst, path: "/subscriptions/{name}/refresh", upstream: "/api/subscriptions/{name}/refresh", params: byName, long: true},
	{method: pst, path: "/subscriptions/{name}/test", upstream: "/api/subscriptions/{name}/test", params: byName, long: true},
	{method: get, path: "/subscriptions/{name}/draft", upstream: "/api/subscriptions/{name}/draft", params: byName},
	{method: pst, path: "/subscriptions/{name}/draft", upstream: "/api/subscriptions/{name}/draft", params: byName, long: true},
	{method: pst, path: "/subscriptions/{name}/draft/{id}/apply", upstream: "/api/subscriptions/{name}/draft/{id}/apply", params: params("name", pName, "id", pID), long: true},
	{method: del, path: "/subscriptions/{name}/draft/{id}", upstream: "/api/subscriptions/{name}/draft/{id}", params: params("name", pName, "id", pID)},
	// nodes & VPN outbounds
	{method: pst, path: "/manual-nodes", upstream: "/api/manual-nodes"},
	{method: del, path: "/manual-nodes/{index}", upstream: "/api/manual-nodes/{index}", params: byIndex},
	{method: pst, path: "/tailscale/setups", upstream: "/api/tailscale/setups", long: true},
	{method: del, path: "/tailscale/setups/{name}", upstream: "/api/tailscale/setups/{name}", params: byName, long: true},
	{method: get, path: "/tailscale/enrollments", upstream: "/api/tailscale/enrollments"},
	{method: get, path: "/tailscale/enrollments/{name}", upstream: "/api/tailscale/enrollments/{name}", params: byName},
	{method: pst, path: "/openvpn/import", upstream: "/api/openvpn/import"},
	{method: pst, path: "/openvpn/setups", upstream: "/api/openvpn/setups", long: true},
	{method: del, path: "/openvpn/setups/{name}", upstream: "/api/openvpn/setups/{name}", params: byName, long: true},
	// groups
	{method: pst, path: "/groups", upstream: "/api/groups"},
	{method: put, path: "/groups/{name}", upstream: "/api/groups/{name}", params: byName},
	{method: del, path: "/groups/{name}", upstream: "/api/groups/{name}", params: byName},
	{method: pst, path: "/imported-groups/{name}/select", upstream: "/api/imported-groups/{name}/select", params: byName},
	{method: pst, path: "/subscription-group-fallback", upstream: "/api/subscription-group-fallback"},
	// rules
	{method: pst, path: "/rules", upstream: "/api/rules"},
	{method: pst, path: "/rules/reorder", upstream: "/api/rules/reorder"},
	{method: put, path: "/rules/{index}", upstream: "/api/rules/{index}", params: byIndex},
	{method: del, path: "/rules/{index}", upstream: "/api/rules/{index}", params: byIndex},
	{method: get, path: "/rules/effective", upstream: "/api/rules/effective", query: []string{"source", "q", "offset", "limit"}},
	{method: get, path: "/rule-urls", upstream: "/api/rule-urls"},
	{method: pst, path: "/rule-urls", upstream: "/api/rule-urls"},
	{method: del, path: "/rule-urls/{name}", upstream: "/api/rule-urls/{name}", params: byName},
	{method: get, path: "/rule-urls/{name}/content", upstream: "/api/rule-urls/{name}/content", params: byName, raw: true},
	// system
	{method: get, path: "/system/settings", upstream: "/api/system/settings"},
	{method: get, path: "/system/status", upstream: "/api/system/status"},
	{method: pst, path: "/update-check", upstream: "/api/update-check"},
	{method: pst, path: "/autostart", upstream: "/api/autostart"},
	{method: pst, path: "/restart", upstream: "/api/restart"},
	{method: get, path: "/modules", upstream: "/api/modules"},
	{method: pst, path: "/modules/{module}", upstream: "/api/modules/{module}", params: params("module", pModule), long: true},
	{method: pst, path: "/modules/{module}/retry", upstream: "/api/modules/{module}/retry", params: params("module", pModule), long: true},
	{method: pst, path: "/diagnostics", upstream: "/api/diagnostics", long: true},
	// remote access (tailcat tunnel, SSH, forwards, files)
	{method: get, path: "/remote", upstream: "/api/remote"},
	{method: pst, path: "/remote", upstream: "/api/remote", long: true},
	{method: get, path: "/remote/token", upstream: "/api/remote/token"},
	{method: get, path: "/remote/relay", upstream: "/api/remote/relay"},
	{method: pst, path: "/remote/relay", upstream: "/api/remote/relay", long: true},
	{method: pst, path: "/remote/hybrid", upstream: "/api/remote/hybrid", long: true},
	{method: pst, path: "/remote/serve", upstream: "/api/remote/serve"},
	{method: pst, path: "/remote/serve-targets", upstream: "/api/remote/serve-targets"},
	{method: pst, path: "/remote/allow", upstream: "/api/remote/allow"},
	{method: pst, path: "/remote/clients/disconnect", upstream: "/api/remote/clients/disconnect"},
	{method: pst, path: "/remote/ping", upstream: "/api/remote/ping", long: true},
	{method: get, path: "/remote/audit", upstream: "/api/remote/audit", query: []string{"tail"}},
	{method: pst, path: "/remote/keyfile", upstream: "/api/remote/keyfile", long: true},
	{method: get, path: "/remote/keyfile/export", upstream: "/api/remote/keyfile/export", raw: true},
	{method: pst, path: "/remote/keyfile/import", upstream: "/api/remote/keyfile/import", raw: true, long: true},
	{method: pst, path: "/remote/builtin-ssh", upstream: "/api/remote/builtin-ssh"},
	{method: pst, path: "/remote/shell-user", upstream: "/api/remote/shell-user"},
	{method: pst, path: "/remote/web-terminal", upstream: "/api/remote/web-terminal"},
	{method: get, path: "/remote/tempkey", upstream: "/api/remote/tempkey"},
	{method: pst, path: "/remote/tempkey/reset", upstream: "/api/remote/tempkey/reset"},
	{method: get, path: "/remote/remotes", upstream: "/api/remote/remotes"},
	{method: pst, path: "/remote/remotes", upstream: "/api/remote/remotes"},
	{method: del, path: "/remote/remotes/{name}", upstream: "/api/remote/remotes/{name}", params: byName},
	{method: get, path: "/remote/remotes/{name}/token", upstream: "/api/remote/remotes/{name}/token", params: byName},
	{method: pst, path: "/remote/files/list", upstream: "/api/remote/files/list", long: true},
	{method: pst, path: "/remote/files/download", upstream: "/api/remote/files/download", stream: true},
	{method: pst, path: "/remote/files/upload", upstream: "/api/remote/files/upload", stream: true},
	{method: pst, path: "/remote/forwards", upstream: "/api/remote/forwards"},
	{method: put, path: "/remote/forwards/{name}", upstream: "/api/remote/forwards/{name}", params: byName},
	{method: del, path: "/remote/forwards/{name}", upstream: "/api/remote/forwards/{name}", params: byName},
	{method: get, path: "/remote/ssh-keys", upstream: "/api/remote/ssh-keys"},
	{method: pst, path: "/remote/ssh-keys", upstream: "/api/remote/ssh-keys"},
	{method: pch, path: "/remote/ssh-keys", upstream: "/api/remote/ssh-keys"},
	{method: del, path: "/remote/ssh-keys", upstream: "/api/remote/ssh-keys"},
	{method: pst, path: "/remote/ssh-auth", upstream: "/api/remote/ssh-auth"},
	{method: pst, path: "/remote/ssh-keys/disconnect", upstream: "/api/remote/ssh-keys/disconnect"},
	// remote desktop (RDP / VNC over the tunnel)
	{method: get, path: "/desktop", upstream: "/api/desktop"},
	{method: pst, path: "/desktop/services/{protocol}", upstream: "/api/desktop/services/{protocol}", params: params("protocol", pProtocol), long: true},
	{method: pst, path: "/desktop/connections", upstream: "/api/desktop/connections"},
	{method: put, path: "/desktop/connections/{name}", upstream: "/api/desktop/connections/{name}", params: byName},
	{method: del, path: "/desktop/connections/{name}", upstream: "/api/desktop/connections/{name}", params: byName},
	{method: pst, path: "/desktop/sessions", upstream: "/api/desktop/sessions", long: true},
	{method: pst, path: "/desktop/sessions/adhoc", upstream: "/api/desktop/sessions/adhoc", long: true},
	{method: del, path: "/desktop/sessions/{id}", upstream: "/api/desktop/sessions/{id}", params: byID},
	{method: get, path: "/desktop/sessions/{id}/rdp", upstream: "/api/desktop/sessions/{id}/rdp", params: byID, raw: true},
	// configuration backup / history
	{method: get, path: "/config/export", upstream: "/api/config/export", query: []string{"mask_tokens"}, raw: true},
	{method: pst, path: "/config/import/preview", upstream: "/api/config/import/preview", raw: true},
	{method: pst, path: "/config/import", upstream: "/api/config/import", raw: true},
	{method: get, path: "/config/history", upstream: "/api/config/history"},
	{method: get, path: "/config/history/{id}/export", upstream: "/api/config/history/{id}/export", params: byID, raw: true},
	{method: pst, path: "/config/history/{id}/preview", upstream: "/api/config/history/{id}/preview", params: byID},
	{method: pst, path: "/config/history/{id}/restore", upstream: "/api/config/history/{id}/restore", params: byID},
}

// rawRequestHeaders / rawResponseHeaders are the headers raw relays pass through.
var (
	rawRequestHeaders  = []string{"Content-Type", "X-Proxyd-Config-Digest"}
	rawResponseHeaders = []string{"Content-Type", "Content-Disposition", "Cache-Control", "X-Content-Type-Options"}
)

func (p *Integration) mountRelays(r chi.Router) {
	for _, rl := range relays {
		r.Method(rl.method, rl.path, p.relayHandler(rl))
	}
}

func validParam(kind, v string) (string, error) {
	switch kind {
	case pIndex:
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			return "", errors.New("序号必须是非负整数")
		}
		return strconv.Itoa(n), nil
	case pID:
		if v == "" || len(v) > 128 || strings.Trim(v, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-_.") != "" || strings.Contains(v, "..") {
			return "", errors.New("ID 不合法")
		}
		return v, nil
	case pModule:
		if v != "proxy" && v != "remote" {
			return "", errors.New("未知模块")
		}
		return v, nil
	case pProtocol:
		if v != "rdp" && v != "vnc" {
			return "", errors.New("未知桌面协议")
		}
		return v, nil
	default:
		if strings.TrimSpace(v) == "" || len(v) > 256 {
			return "", errors.New("名称不合法")
		}
		return url.PathEscape(v), nil
	}
}

func (p *Integration) relayHandler(rl relay) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		c, err := p.Client()
		if err != nil {
			writeErr(w, err)
			return
		}
		path := rl.upstream
		for k, kind := range rl.params {
			raw := chi.URLParam(r, k)
			if r.URL.RawPath != "" { // chi routes on the escaped path then
				if u, err := url.PathUnescape(raw); err == nil {
					raw = u
				}
			}
			v, err := validParam(kind, raw)
			if err != nil {
				httpx.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
				return
			}
			path = strings.Replace(path, "{"+k+"}", v, 1)
		}
		if len(rl.query) > 0 {
			q := url.Values{}
			for _, k := range rl.query {
				if v := r.URL.Query().Get(k); v != "" {
					q.Set(k, v)
				}
			}
			if len(q) > 0 {
				path += "?" + q.Encode()
			}
		}
		if rl.long {
			cc := *c
			cc.Timeout = longOp
			c = &cc
		}
		if rl.stream {
			p.serveStream(w, r, c, rl, path)
			return
		}
		if rl.raw {
			p.serveRaw(w, r, c, rl, path)
			return
		}
		var in any
		if rl.method != http.MethodGet {
			data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 64<<10))
			if err != nil {
				httpx.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "请求体过大"})
				return
			}
			if data = bytes.TrimSpace(data); len(data) > 0 {
				var obj map[string]any
				if json.Unmarshal(data, &obj) != nil {
					httpx.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "请求体必须是 JSON 对象"})
					return
				}
				in = json.RawMessage(data)
			}
		}
		var out json.RawMessage
		if err := c.Do(r.Context(), rl.method, path, in, &out); err != nil {
			writeErr(w, err)
			return
		}
		if len(out) == 0 {
			out = json.RawMessage(`{"ok":true}`)
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_, _ = w.Write(out)
	}
}

// maxRawBody bounds raw request bodies (proxyd itself caps config imports at 1 MiB).
const maxRawBody = 2 << 20

func (p *Integration) serveRaw(w http.ResponseWriter, r *http.Request, c *connector.HTTPClient, rl relay, path string) {
	var body io.Reader
	hdr := http.Header{}
	if rl.method != http.MethodGet {
		data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxRawBody))
		if err != nil {
			httpx.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "请求体过大"})
			return
		}
		body = bytes.NewReader(data)
		for _, k := range rawRequestHeaders {
			if v := r.Header.Get(k); v != "" {
				hdr.Set(k, v)
			}
		}
	}
	resp, err := c.DoRaw(r.Context(), rl.method, path, body, hdr)
	if err != nil {
		writeErr(w, err)
		return
	}
	defer resp.Body.Close()
	for _, k := range rawResponseHeaders {
		if v := resp.Header.Get(k); v != "" {
			w.Header().Set(k, v)
		}
	}
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, io.LimitReader(resp.Body, 32<<20))
}

// streamResponseHeaders are passed back from streamed relays (file downloads).
var streamResponseHeaders = []string{"Content-Type", "Content-Disposition", "Content-Length", "Cache-Control"}

// serveStream relays a file transfer: the request body (a JSON request or a multipart upload of
// up to proxyd's 8 GiB limit) is piped through unbuffered, and the response is copied without a
// size cap. There is no overall timeout; the browser cancelling the request cancels the upstream.
func (p *Integration) serveStream(w http.ResponseWriter, r *http.Request, c *connector.HTTPClient, rl relay, path string) {
	cc := *c
	cc.Client = &http.Client{}
	hdr := http.Header{}
	if ct := r.Header.Get("Content-Type"); ct != "" {
		hdr.Set("Content-Type", ct)
	}
	var body io.Reader = r.Body
	if r.ContentLength == 0 {
		body = nil
	}
	resp, err := cc.DoRaw(r.Context(), rl.method, path, body, hdr)
	if err != nil {
		writeErr(w, err)
		return
	}
	defer resp.Body.Close()
	for _, k := range streamResponseHeaders {
		if v := resp.Header.Get(k); v != "" {
			w.Header().Set(k, v)
		}
	}
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, resp.Body)
}
