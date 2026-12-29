// Package panel is Dashbord's panel access layer: the panel password and session cookie, the
// DASHBORD_TOKEN / one-time setup token, the desktop shell's loopback events-only token, the
// Host/Origin guard (connector embeds, browser-extension CORS) and the /api/health fields the
// desktop shell attaches by. Auth implements the kernel's core.AuthProvider.
package panel

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"log"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"

	"dashbord/internal/config"
	"dashbord/internal/httpx"
	"dashbord/internal/store"

	"github.com/go-chi/chi/v5"
	"github.com/tp-life/workbench/apitokens"
	wbcore "github.com/tp-life/workbench/core"
	"github.com/tp-life/workbench/datadir"
)

const sessionCookieName = "dashbord_session"

// Auth is the panel's authentication and request guard. Configure the exported fields before use.
type Auth struct {
	Store *store.Store
	// Tokens answers browser-extension CORS in OriginGuard (scoped tokens are authorised by the core).
	Tokens *apitokens.Service
	// AccessToken overrides DASHBORD_TOKEN (tests).
	AccessToken string
	// AllowedHosts lists extra hostnames (besides IP literals and localhost) accepted in Host.
	AllowedHosts []string
	// Profile is config.ProfileDesktop or config.ProfileServer.
	Profile string
	// RequireAuth forbids running without authentication (server profile or a non-loopback listen).
	RequireAuth bool
	// TrustedProxies are reverse proxies whose X-Forwarded-For / X-Forwarded-Proto are believed.
	TrustedProxies []*net.IPNet
	// AppID and AppName identify the binary variant (default config.EffectiveAppID/Name).
	AppID   string
	AppName string
	// EventsToken, when set, lets a loopback client read /api/events/stream with it as a bearer
	// token and nothing else (the desktop shell's notifier, see IsEventsTokenRequest).
	EventsToken string
	// OnPanelSettings runs after the panel settings were saved (e.g. to push intervals to modules).
	OnPanelSettings func(*store.PanelSettings)
	// OnAuthRotated runs when logout or password rotation invalidates existing sessions.
	OnAuthRotated func()

	eventsMu           sync.Mutex
	mintedEventsTokens []string

	setupMu      sync.Mutex
	setupToken   string // one-time first-login token, memory only (see PrepareSetup)
	loginLimiter wbcore.LoginLimiter
}

var _ wbcore.AuthProvider = (*Auth)(nil)

// ParseAllowedHosts parses DASHBORD_ALLOWED_HOSTS.
func ParseAllowedHosts(raw string) []string { return wbcore.ParseAllowedHosts(raw) }

// ParseTrustedProxies parses a comma separated list of IPs / CIDRs (DASHBORD_TRUSTED_PROXIES).
var ParseTrustedProxies = wbcore.ParseTrustedProxies

// AppIDOrDefault returns AppID, or the build's effective app ID.
func (a *Auth) AppIDOrDefault() string {
	if a.AppID != "" {
		return a.AppID
	}
	return config.EffectiveAppID()
}

// AppNameOrDefault returns AppName, or the build's effective app name.
func (a *Auth) AppNameOrDefault() string {
	if a.AppName != "" {
		return a.AppName
	}
	return config.EffectiveAppName()
}

// SessionCookie is the panel session cookie name ("dashbord_session", or "<app id>_session").
func (a *Auth) SessionCookie() string {
	id := a.AppIDOrDefault()
	if id == "" || id == "dashbord" {
		return sessionCookieName
	}
	var b strings.Builder
	for _, r := range strings.ToLower(id) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	prefix := strings.Trim(b.String(), "_")
	if prefix == "" {
		return sessionCookieName
	}
	return prefix + "_session"
}

// IsAllowedHost blocks DNS-rebinding attacks: a malicious domain re-resolved to 127.0.0.1 would
// otherwise pass the same-origin check because its Origin and Host headers match each other.
// IP literals and localhost cannot be rebound, so they are always allowed; any other hostname
// must be listed explicitly via DASHBORD_ALLOWED_HOSTS (comma separated).
func (a *Auth) IsAllowedHost(hostport string) bool {
	return wbcore.IsAllowedHost(hostport, a.AllowedHosts)
}

// clipPreflight 仅在剪藏预检时包装响应。允许的来源、令牌要求和其余响应头由内核维护。
type clipPreflight struct{ http.ResponseWriter }

// WriteHeader 在内核已批准扩展预检时追加幂等请求头。参数 status 为 HTTP 状态码，无返回值。
// 只处理成功预检，拒绝响应保持原样。真正的 POST 仍须通过令牌和 collect:write 作用域检查。
func (w clipPreflight) WriteHeader(status int) {
	if status == http.StatusNoContent && w.Header().Get("Access-Control-Allow-Origin") != "" {
		w.Header().Add("Access-Control-Allow-Headers", "Idempotency-Key")
	}
	w.ResponseWriter.WriteHeader(status)
}

// OriginGuard 包装下一层 HTTP 处理器 next，返回校验 Host 与来源的处理器。请求不合规时直接返回拒绝响应。
func (a *Auth) OriginGuard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !a.IsAllowedHost(r.Host) {
			httpx.WriteJSON(w, http.StatusForbidden, map[string]string{
				"error": "已拦截非法 Host 请求头 (可通过 DASHBORD_ALLOWED_HOSTS 放行自定义域名)",
			})
			return
		}
		// External connectors' embedded pages (workbench extensions/connectors/embed.go) run in an opaque-origin
		// sandbox and send "Origin: null": they authenticate with a per-session token in the path,
		// never with the ambient panel cookie, so the cross-site check (and CORS) does not apply.
		if strings.HasPrefix(r.URL.Path, "/connectors-embed/") || r.URL.Path == "/sdk/dashbord-embed-sdk.js" {
			next.ServeHTTP(w, r)
			return
		}
		// 扩展无需获得“所有网站”权限即可向工作台请求剪藏。内核默认预检仅允许内容类型和令牌头，
		// 此处限定到创建剪藏的预检，避免把离线重放所需的额外请求头扩展到其他接口。
		if a.Tokens != nil {
			cors := w
			if r.Method == http.MethodOptions && r.URL.Path == "/api/collect/items" &&
				r.Header.Get("Access-Control-Request-Method") == http.MethodPost {
				cors = clipPreflight{w}
			}
			if handled, ext := a.Tokens.ExtensionCORS(cors, r); handled {
				return
			} else if ext {
				next.ServeHTTP(w, r)
				return
			}
		}
		if !httpx.CheckSameOrigin(r) {
			httpx.WriteJSON(w, http.StatusForbidden, map[string]string{
				"error": "已拦截跨站请求 (Origin 校验未通过)",
			})
			return
		}
		if origin := r.Header.Get("Origin"); origin != "" {
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Set("Access-Control-Allow-Credentials", "true")
			w.Header().Set("Vary", "Origin")
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE, OPTIONS")
			w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization, X-Note-Unlock, Idempotency-Key")
		}
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// configuredToken is the operator-provided access token (test override or DASHBORD_TOKEN).
func (a *Auth) configuredToken() string {
	if a.AccessToken != "" {
		return a.AccessToken
	}
	return strings.TrimSpace(os.Getenv("DASHBORD_TOKEN"))
}

// envAccessToken is the token accepted in place of the panel password: the configured token, or,
// while a server-profile panel has no password yet, the one-time setup token printed at startup.
func (a *Auth) envAccessToken() string {
	if tok := a.configuredToken(); tok != "" {
		return tok
	}
	if a.setupTokenActive() {
		a.setupMu.Lock()
		defer a.setupMu.Unlock()
		return a.setupToken
	}
	return ""
}

// setupTokenActive reports whether the panel is waiting for its first password: auth is mandatory
// (RequireAuth) but neither DASHBORD_TOKEN nor a panel password is configured.
func (a *Auth) setupTokenActive() bool {
	a.setupMu.Lock()
	tok := a.setupToken
	a.setupMu.Unlock()
	if tok == "" || a.configuredToken() != "" {
		return false
	}
	st, err := a.Store.GetPanelSettings(false)
	if err != nil {
		return true
	}
	return !st.PasswordEnabled
}

// PrepareSetup generates the one-time setup token when auth is mandatory but nothing is configured
// yet, and returns it (empty when not needed). The token is kept in memory only, never persisted:
// it is re-generated on every start until a panel password has been set.
func (a *Auth) PrepareSetup() string {
	if !a.RequireAuth || a.configuredToken() != "" {
		return ""
	}
	if st, err := a.Store.GetPanelSettings(false); err == nil && st.PasswordEnabled {
		return ""
	}
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		log.Fatalf("生成初始化令牌失败: %v", err)
	}
	a.setupMu.Lock()
	a.setupToken = hex.EncodeToString(buf)
	a.setupMu.Unlock()
	return hex.EncodeToString(buf)
}

func (a *Auth) isAuthRequired() bool {
	if a.RequireAuth {
		// Server profile / public listen: never run open, even if settings are unreadable.
		return true
	}
	if a.envAccessToken() != "" {
		return true
	}
	st, err := a.Store.GetPanelSettings(false)
	if err != nil {
		// Fail closed: an unreadable/undecryptable settings row must never silently disable auth.
		log.Printf("读取面板访问设置失败，按需要鉴权处理: %v", err)
		return true
	}
	return st.PasswordEnabled
}

// Authenticated reports whether r carries a valid panel credential (bearer, session cookie, or the
// ?token= fallback for WebSockets), or the panel needs none.
func (a *Auth) Authenticated(r *http.Request) bool {
	if !a.isAuthRequired() {
		return true
	}
	envTok := a.envAccessToken()

	// 1. Authorization: Bearer <token>
	if authHdr := strings.TrimSpace(r.Header.Get("Authorization")); strings.HasPrefix(strings.ToLower(authHdr), "bearer ") {
		tok := strings.TrimSpace(authHdr[7:])
		if a.Store.VerifySessionOrBearer(tok, envTok) {
			return true
		}
	}
	// 2. Cookie session
	if c, err := r.Cookie(a.SessionCookie()); err == nil && a.Store.VerifySessionOrBearer(c.Value, envTok) {
		return true
	}
	// 3. Query param fallback for WebSocket if needed
	if q := strings.TrimSpace(r.URL.Query().Get("token")); q != "" && a.Store.VerifySessionOrBearer(q, envTok) {
		return true
	}
	return false
}

// Admit lets the desktop shell's events-only bearer read the activity stream, and lets inbound
// pushes through (they authenticate with a scoped API token in their own handler, always, even when
// the panel has no password; the panel session is never accepted there).
func (a *Auth) Admit(r *http.Request) bool {
	return a.IsEventsTokenRequest(r) || strings.HasPrefix(r.URL.Path, "/api/inbound/")
}

// Deny answers an unauthenticated /api request.
func (a *Auth) Deny(w http.ResponseWriter, _ *http.Request) {
	httpx.WriteJSON(w, http.StatusUnauthorized, map[string]any{
		"error":         "需要验证面板访问口令",
		"auth_required": true,
	})
}

// MountPublic mounts the unauthenticated auth routes (full paths).
func (a *Auth) MountPublic(r chi.Router) {
	r.Get("/api/auth/status", a.handleAuthStatus)
	r.Post("/api/auth/login", a.handleAuthLogin)
	r.Post("/api/auth/logout", a.handleAuthLogout)
}

// Mount mounts the auth routes behind panel auth (inside /api).
func (a *Auth) Mount(r chi.Router) {
	r.Post("/auth/events-token", a.handleMintEventsToken)
	r.Put("/settings/panel", a.handleSavePanelSettings)
}

func (a *Auth) handleAuthStatus(w http.ResponseWriter, r *http.Request) {
	ps, err := a.Store.GetPanelSettings(a.configuredToken() != "")
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	reqAuth := ps.PasswordEnabled || ps.EnvTokenEnabled || a.RequireAuth
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"app_id":               a.AppIDOrDefault(),
		"app_name":             a.AppNameOrDefault(),
		"auth_required":        reqAuth,
		"authenticated":        a.Authenticated(r),
		"password_enabled":     ps.PasswordEnabled,
		"env_token_enabled":    ps.EnvTokenEnabled,
		"auto_inspect_minutes": ps.AutoInspectMinutes,
		"repo_refresh_minutes": ps.RepoRefreshMinutes,
		// setup_required: log in with the setup token from the server log, then set a password.
		"setup_required": a.setupTokenActive(),
		// password_mandatory: the password cannot be cleared (server profile / public listen).
		"password_mandatory": a.RequireAuth && a.configuredToken() == "",
	})
}

func (a *Auth) handleAuthLogin(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Password string `json:"password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	cand := strings.TrimSpace(body.Password)
	if cand == "" {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("请输入访问口令"))
		return
	}
	clientKey := a.clientIP(r)
	if wait := a.loginLimiter.BlockedFor(clientKey); wait > 0 {
		httpx.WriteErr(w, http.StatusTooManyRequests, fmt.Errorf("登录失败次数过多，请 %d 秒后再试", int(wait.Seconds())+1))
		return
	}
	envTok := a.envAccessToken()
	matched := false
	if envTok != "" && subtle.ConstantTimeCompare([]byte(cand), []byte(envTok)) == 1 {
		matched = true
	}
	if !matched && a.Store.VerifyPanelPassword(cand) {
		matched = true
	}
	if !matched {
		a.loginLimiter.Fail(clientKey)
		httpx.WriteErr(w, http.StatusUnauthorized, errors.New("访问口令不正确"))
		return
	}
	a.loginLimiter.Reset(clientKey)

	a.setSessionCookie(w, r, a.Store.PanelSessionToken(envTok))
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (a *Auth) handleAuthLogout(w http.ResponseWriter, r *http.Request) {
	// Rotate the session secret so the old cookie is invalid server-side, not just deleted in this browser.
	// Only an authenticated caller may rotate, otherwise anyone could log every browser out.
	if a.isAuthRequired() && a.Authenticated(r) {
		if err := a.Store.RotatePanelSession(); err != nil {
			httpx.WriteErr(w, http.StatusInternalServerError, err)
			return
		}
		if a.OnAuthRotated != nil {
			a.OnAuthRotated()
		}
	}
	a.clearSessionCookie(w, r)
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (a *Auth) handleSavePanelSettings(w http.ResponseWriter, r *http.Request) {
	var in store.PanelSettingsInput
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	if in.ClearPassword && a.RequireAuth && a.configuredToken() == "" {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("服务器模式或对外监听时必须保留访问口令（或改用 DASHBORD_TOKEN）"))
		return
	}
	ps, err := a.Store.SavePanelSettings(in, a.configuredToken() != "")
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	if a.OnPanelSettings != nil && ps != nil {
		a.OnPanelSettings(ps)
	}
	if (in.ClearPassword || strings.TrimSpace(in.NewPassword) != "") && a.OnAuthRotated != nil {
		a.OnAuthRotated()
	}

	// Refresh session cookie immediately so setting/changing password doesn't lock out the current browser
	// session. Re-read the token after saving: setting the first password retires the setup token.
	if sess := a.Store.PanelSessionToken(a.envAccessToken()); sess != "" {
		a.setSessionCookie(w, r, sess)
	} else {
		a.clearSessionCookie(w, r)
	}
	httpx.WriteJSON(w, http.StatusOK, ps)
}

func (a *Auth) setSessionCookie(w http.ResponseWriter, r *http.Request, value string) {
	http.SetCookie(w, &http.Cookie{
		Name:     a.SessionCookie(),
		Value:    value,
		Path:     "/",
		HttpOnly: true,
		Secure:   a.IsSecureRequest(r),
		SameSite: http.SameSiteStrictMode,
		MaxAge:   30 * 24 * 3600,
	})
}

func (a *Auth) clearSessionCookie(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name:     a.SessionCookie(),
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		Secure:   a.IsSecureRequest(r),
		SameSite: http.SameSiteStrictMode,
		MaxAge:   -1,
	})
}

func (a *Auth) clientIP(r *http.Request) string {
	return wbcore.ClientIP(r, a.TrustedProxies)
}

// IsSecureRequest reports whether r arrived over HTTPS (directly or via a trusted proxy).
func (a *Auth) IsSecureRequest(r *http.Request) bool {
	return wbcore.IsSecureRequest(r, a.TrustedProxies)
}

// GuardSibling protects a sibling listener (e.g. the proxyd console proxy on another local port)
// with the panel's own rules: allowed Host header, same-origin browser requests, and a valid panel
// session. Cookies are not port-scoped, so the panel session cookie set on the main port is sent
// to the sibling port of the same host as well.
func (a *Auth) GuardSibling(loginURL func(r *http.Request) string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !a.IsAllowedHost(r.Host) {
			http.Error(w, "已拦截非法 Host 请求头", http.StatusForbidden)
			return
		}
		if !httpx.CheckSameOrigin(r) {
			http.Error(w, "已拦截跨站请求", http.StatusForbidden)
			return
		}
		if !a.Authenticated(r) {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.WriteHeader(http.StatusUnauthorized)
			fmt.Fprintf(w, `<!doctype html><meta charset="utf-8"><title>需要登录</title><body style="font-family:sans-serif;background:#0f172a;color:#e2e8f0;padding:3rem">请先<a style="color:#818cf8" href="%s">登录 Dashbord 面板</a>，然后重新打开此页面。</body>`, html.EscapeString(loginURL(r)))
			return
		}
		next.ServeHTTP(w, r)
	})
}

// IsEventsTokenRequest admits the desktop shell's own event subscriber (docs/plans/desktop-app.md
// §6.2): a loopback GET of the activity stream carrying the one-time token the shell handed over
// through --events-token-fd. The token opens nothing else — no other API, no session cookie — so a
// panel password still guards everything a person can do, while tray notifications work before
// anyone signs in to the window. Never in the server profile.
func (a *Auth) IsEventsTokenRequest(r *http.Request) bool {
	if a.Profile == config.ProfileServer {
		return false
	}
	if r.Method != http.MethodGet || r.URL.Path != "/api/events/stream" {
		return false
	}
	h := strings.TrimSpace(r.Header.Get("Authorization"))
	if len(h) < 7 || !strings.EqualFold(h[:7], "bearer ") {
		return false
	}
	if !a.validEventsToken(strings.TrimSpace(h[7:])) {
		return false
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return false
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func (a *Auth) validEventsToken(tok string) bool {
	if tok == "" {
		return false
	}
	if a.EventsToken != "" && subtle.ConstantTimeCompare([]byte(tok), []byte(a.EventsToken)) == 1 {
		return true
	}
	a.eventsMu.Lock()
	defer a.eventsMu.Unlock()
	for _, t := range a.mintedEventsTokens {
		if subtle.ConstantTimeCompare([]byte(tok), []byte(t)) == 1 {
			return true
		}
	}
	return false
}

// handleMintEventsToken (POST /api/auth/events-token, behind panel auth) issues an events-only
// token for the desktop shell attached to a password-protected panel: the signed-in page passes it
// to the shell, whose notifier then reads /api/events/stream with it (IsEventsTokenRequest). Tokens
// live in memory until restart; the newest 8 are kept. Loopback callers in the desktop profile only.
func (a *Auth) handleMintEventsToken(w http.ResponseWriter, r *http.Request) {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	ip := net.ParseIP(host)
	if a.Profile == config.ProfileServer || err != nil || ip == nil || !ip.IsLoopback() {
		httpx.WriteErr(w, http.StatusForbidden, errors.New("仅本机桌面端可用"))
		return
	}
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	tok := hex.EncodeToString(b)
	a.eventsMu.Lock()
	a.mintedEventsTokens = append(a.mintedEventsTokens, tok)
	if n := len(a.mintedEventsTokens); n > 8 {
		a.mintedEventsTokens = a.mintedEventsTokens[n-8:]
	}
	a.eventsMu.Unlock()
	httpx.WriteJSON(w, http.StatusOK, map[string]string{"token": tok})
}

// Health describes this process in the unauthenticated /api/health probe so the desktop shell can
// decide whether to attach to it (docs/plans/desktop-app.md §4.1): data_dir_id is a hash, so a
// server-profile panel never reveals its paths; the plain data directory and the proxyd console
// address are only included when the panel is loopback-only.
type Health struct {
	Auth          *Auth
	SchemaVersion int
	// ModuleSchemaVersions reports each module's applied migration version (_module_schema_versions).
	ModuleSchemaVersions func() (map[string]int, error)
	Version              string
	DataDir              string
	ConsoleAddr          string
}

// Body returns the /api/health body.
func (h Health) Body() map[string]any {
	body := map[string]any{
		"ok":             true,
		"app":            h.Auth.AppIDOrDefault(),
		"schema_version": h.SchemaVersion,
	}
	h.Extend(body)
	return body
}

// Extend rewrites a kernel /api/health body into the panel's (kernel.App WithHealthExtender).
func (h Health) Extend(body map[string]any) {
	body["ok"] = true
	body["app"] = h.Auth.AppIDOrDefault()
	body["schema_version"] = h.SchemaVersion
	if h.ModuleSchemaVersions != nil {
		if v, err := h.ModuleSchemaVersions(); err == nil && len(v) > 0 {
			body["module_schema_versions"] = v
		}
	}
	delete(body, "app_name")
	delete(body, "version")
	delete(body, "data_dir")
	delete(body, "data_dir_id")
	if name := h.Auth.AppNameOrDefault(); name != "" && name != "Dashbord" {
		body["app_name"] = name
	}
	if h.Version != "" {
		body["version"] = h.Version
	}
	if h.DataDir != "" {
		body["data_dir_id"] = datadir.ID(h.DataDir)
	}
	if !h.Auth.RequireAuth && h.Auth.Profile != config.ProfileServer {
		if h.DataDir != "" {
			body["data_dir"] = h.DataDir
		}
		if h.ConsoleAddr != "" {
			body["console_addr"] = h.ConsoleAddr
		}
	}
}
