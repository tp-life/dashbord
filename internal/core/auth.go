package core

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
	"time"

	"dashbord/internal/config"
	"dashbord/internal/httpx"
	"dashbord/internal/store"
)

const sessionCookieName = "dashbord_session"

func (s *Server) sessionCookie() string {
	id := s.appID()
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

// isAllowedHost blocks DNS-rebinding attacks: a malicious domain re-resolved to 127.0.0.1 would
// otherwise pass the same-origin check because its Origin and Host headers match each other.
// IP literals and localhost cannot be rebound, so they are always allowed; any other hostname
// must be listed explicitly via DASHBORD_ALLOWED_HOSTS (comma separated).
func (s *Server) isAllowedHost(hostport string) bool {
	h := hostport
	if hh, _, err := net.SplitHostPort(hostport); err == nil {
		h = hh
	}
	h = strings.TrimSuffix(strings.Trim(h, "[]"), ".")
	if h == "" {
		return false
	}
	if strings.EqualFold(h, "localhost") || net.ParseIP(h) != nil {
		return true
	}
	for _, allowed := range s.AllowedHosts {
		if strings.EqualFold(strings.TrimSpace(allowed), h) {
			return true
		}
	}
	return false
}

func parseAllowedHosts(raw string) []string {
	var out []string
	for _, part := range strings.Split(raw, ",") {
		if p := strings.TrimSpace(part); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func (s *Server) originGuardMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.isAllowedHost(r.Host) {
			httpx.WriteJSON(w, http.StatusForbidden, map[string]string{
				"error": "已拦截非法 Host 请求头 (可通过 DASHBORD_ALLOWED_HOSTS 放行自定义域名)",
			})
			return
		}
		// External connectors' embedded pages (internal/extconn/embed.go) run in an opaque-origin
		// sandbox and send "Origin: null": they authenticate with a per-session token in the path,
		// never with the ambient panel cookie, so the cross-site check (and CORS) does not apply.
		if strings.HasPrefix(r.URL.Path, "/connectors-embed/") || r.URL.Path == "/sdk/dashbord-embed-sdk.js" {
			next.ServeHTTP(w, r)
			return
		}
		// The browser extension calls from its own origin with a scoped dbt_ token and no reliance on
		// cookies (apiAuthMiddleware authenticates such requests by the token alone).
		if origin := r.Header.Get("Origin"); isExtensionOrigin(origin) && strings.HasPrefix(r.URL.Path, "/api/") {
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Set("Vary", "Origin")
			if r.Method == http.MethodOptions {
				w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PATCH, OPTIONS")
				w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization")
				w.WriteHeader(http.StatusNoContent)
				return
			}
			if apiTokenFromRequest(r) == "" {
				httpx.WriteJSON(w, http.StatusForbidden, map[string]string{"error": "浏览器扩展需要使用接入令牌"})
				return
			}
			next.ServeHTTP(w, r)
			return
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
func (s *Server) configuredToken() string {
	if s.AccessToken != "" {
		return s.AccessToken
	}
	return strings.TrimSpace(os.Getenv("DASHBORD_TOKEN"))
}

// envAccessToken is the token accepted in place of the panel password: the configured token, or,
// while a server-profile panel has no password yet, the one-time setup token printed at startup.
func (s *Server) envAccessToken() string {
	if tok := s.configuredToken(); tok != "" {
		return tok
	}
	if s.setupTokenActive() {
		return s.setupToken
	}
	return ""
}

// setupTokenActive reports whether the panel is waiting for its first password: auth is mandatory
// (RequireAuth) but neither DASHBORD_TOKEN nor a panel password is configured.
func (s *Server) setupTokenActive() bool {
	if s.setupToken == "" || s.configuredToken() != "" {
		return false
	}
	st, err := s.Store.GetPanelSettings(false)
	if err != nil {
		return true
	}
	return !st.PasswordEnabled
}

// PrepareSetup generates the one-time setup token when auth is mandatory but nothing is configured
// yet, and returns it (empty when not needed). The token is kept in memory only, never persisted:
// it is re-generated on every start until a panel password has been set.
func (s *Server) PrepareSetup() string {
	if !s.RequireAuth || s.configuredToken() != "" {
		return ""
	}
	if st, err := s.Store.GetPanelSettings(false); err == nil && st.PasswordEnabled {
		return ""
	}
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		log.Fatalf("生成初始化令牌失败: %v", err)
	}
	s.setupToken = hex.EncodeToString(buf)
	return s.setupToken
}

func (s *Server) isAuthRequired() bool {
	if s.RequireAuth {
		// Server profile / public listen: never run open, even if settings are unreadable.
		return true
	}
	if s.envAccessToken() != "" {
		return true
	}
	st, err := s.Store.GetPanelSettings(false)
	if err != nil {
		// Fail closed: an unreadable/undecryptable settings row must never silently disable auth.
		log.Printf("读取面板访问设置失败，按需要鉴权处理: %v", err)
		return true
	}
	return st.PasswordEnabled
}

func (s *Server) isRequestAuthenticated(r *http.Request) bool {
	if !s.isAuthRequired() {
		return true
	}
	envTok := s.envAccessToken()

	// 1. Authorization: Bearer <token>
	if authHdr := strings.TrimSpace(r.Header.Get("Authorization")); strings.HasPrefix(strings.ToLower(authHdr), "bearer ") {
		tok := strings.TrimSpace(authHdr[7:])
		if s.Store.VerifySessionOrBearer(tok, envTok) {
			return true
		}
	}
	// 2. Cookie session
	if c, err := r.Cookie(s.sessionCookie()); err == nil && s.Store.VerifySessionOrBearer(c.Value, envTok) {
		return true
	}
	// 3. Query param fallback for WebSocket if needed
	if q := strings.TrimSpace(r.URL.Query().Get("token")); q != "" && s.Store.VerifySessionOrBearer(q, envTok) {
		return true
	}
	return false
}

func (s *Server) apiAuthMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		if p == "/api/health" || p == "/api/auth/status" || p == "/api/auth/login" || p == "/api/auth/logout" {
			next.ServeHTTP(w, r)
			return
		}
		if s.isEventsTokenRequest(r) {
			next.ServeHTTP(w, r)
			return
		}
		// Inbound pushes authenticate with a scoped API token in their own handler (always, even
		// when the panel has no password); the panel session is never accepted there.
		if strings.HasPrefix(p, "/api/inbound/") {
			next.ServeHTTP(w, r)
			return
		}
		// A scoped API token (browser extension) is checked on its own: it opens only the routes of
		// its scopes (token_scopes.go) and never falls back to the cookie / panel password.
		if tok := apiTokenFromRequest(r); tok != "" {
			if r = s.authorizeAPIToken(w, r, tok); r != nil {
				next.ServeHTTP(w, r)
			}
			return
		}
		if !s.isRequestAuthenticated(r) {
			httpx.WriteJSON(w, http.StatusUnauthorized, map[string]any{
				"error":         "需要验证面板访问口令",
				"auth_required": true,
			})
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) handleAuthStatus(w http.ResponseWriter, r *http.Request) {
	ps, err := s.Store.GetPanelSettings(s.configuredToken() != "")
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	reqAuth := ps.PasswordEnabled || ps.EnvTokenEnabled || s.RequireAuth
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"app_id":               s.appID(),
		"app_name":             s.appName(),
		"auth_required":        reqAuth,
		"authenticated":        s.isRequestAuthenticated(r),
		"password_enabled":     ps.PasswordEnabled,
		"env_token_enabled":    ps.EnvTokenEnabled,
		"auto_inspect_minutes": ps.AutoInspectMinutes,
		"repo_refresh_minutes": ps.RepoRefreshMinutes,
		// setup_required: log in with the setup token from the server log, then set a password.
		"setup_required": s.setupTokenActive(),
		// password_mandatory: the password cannot be cleared (server profile / public listen).
		"password_mandatory": s.RequireAuth && s.configuredToken() == "",
	})
}

func (s *Server) handleAuthLogin(w http.ResponseWriter, r *http.Request) {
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
	clientKey := s.clientIP(r)
	if wait := s.loginLimiter.blockedFor(clientKey); wait > 0 {
		httpx.WriteErr(w, http.StatusTooManyRequests, fmt.Errorf("登录失败次数过多，请 %d 秒后再试", int(wait.Seconds())+1))
		return
	}
	envTok := s.envAccessToken()
	matched := false
	if envTok != "" && subtle.ConstantTimeCompare([]byte(cand), []byte(envTok)) == 1 {
		matched = true
	}
	if !matched && s.Store.VerifyPanelPassword(cand) {
		matched = true
	}
	if !matched {
		s.loginLimiter.fail(clientKey)
		httpx.WriteErr(w, http.StatusUnauthorized, errors.New("访问口令不正确"))
		return
	}
	s.loginLimiter.reset(clientKey)

	s.setSessionCookie(w, r, s.Store.PanelSessionToken(envTok))
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleAuthLogout(w http.ResponseWriter, r *http.Request) {
	// Rotate the session secret so the old cookie is invalid server-side, not just deleted in this browser.
	// Only an authenticated caller may rotate, otherwise anyone could log every browser out.
	if s.isAuthRequired() && s.isRequestAuthenticated(r) {
		if err := s.Store.RotatePanelSession(); err != nil {
			httpx.WriteErr(w, http.StatusInternalServerError, err)
			return
		}
	}
	s.clearSessionCookie(w, r)
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleSavePanelSettings(w http.ResponseWriter, r *http.Request) {
	var in store.PanelSettingsInput
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	if in.ClearPassword && s.RequireAuth && s.configuredToken() == "" {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("服务器模式或对外监听时必须保留访问口令（或改用 DASHBORD_TOKEN）"))
		return
	}
	ps, err := s.Store.SavePanelSettings(in, s.configuredToken() != "")
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	s.notifyPanelSettings(ps)

	// Refresh session cookie immediately so setting/changing password doesn't lock out the current browser
	// session. Re-read the token after saving: setting the first password retires the setup token.
	if sess := s.Store.PanelSessionToken(s.envAccessToken()); sess != "" {
		s.setSessionCookie(w, r, sess)
	} else {
		s.clearSessionCookie(w, r)
	}
	httpx.WriteJSON(w, http.StatusOK, ps)
}

func (s *Server) setSessionCookie(w http.ResponseWriter, r *http.Request, value string) {
	http.SetCookie(w, &http.Cookie{
		Name:     s.sessionCookie(),
		Value:    value,
		Path:     "/",
		HttpOnly: true,
		Secure:   s.isSecureRequest(r),
		SameSite: http.SameSiteStrictMode,
		MaxAge:   30 * 24 * 3600,
	})
}

func (s *Server) clearSessionCookie(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name:     s.sessionCookie(),
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		Secure:   s.isSecureRequest(r),
		SameSite: http.SameSiteStrictMode,
		MaxAge:   -1,
	})
}

// remoteIP is the address of the direct peer (the reverse proxy when there is one).
func remoteIP(r *http.Request) string {
	if h, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		return h
	}
	return r.RemoteAddr
}

// fromTrustedProxy reports whether the direct peer is a configured reverse proxy, whose
// X-Forwarded-* headers may be believed. Headers from any other peer are ignored (spoofable).
func (s *Server) fromTrustedProxy(r *http.Request) bool {
	ip := net.ParseIP(remoteIP(r))
	if ip == nil {
		return false
	}
	for _, n := range s.TrustedProxies {
		if n.Contains(ip) {
			return true
		}
	}
	return false
}

// clientIP is the real client address: the right-most untrusted X-Forwarded-For entry when the
// request came through a trusted proxy, otherwise the direct peer.
func (s *Server) clientIP(r *http.Request) string {
	direct := remoteIP(r)
	if !s.fromTrustedProxy(r) {
		return direct
	}
	var hops []string
	for _, v := range r.Header.Values("X-Forwarded-For") {
		for _, part := range strings.Split(v, ",") {
			if p := strings.TrimSpace(part); p != "" {
				hops = append(hops, p)
			}
		}
	}
	for i := len(hops) - 1; i >= 0; i-- {
		ip := net.ParseIP(hops[i])
		if ip == nil {
			break
		}
		trusted := false
		for _, n := range s.TrustedProxies {
			if n.Contains(ip) {
				trusted = true
				break
			}
		}
		if !trusted {
			return ip.String()
		}
	}
	return direct
}

// isSecureRequest reports whether the browser reached the panel over HTTPS (directly, or through
// a trusted TLS-terminating proxy such as Caddy).
func (s *Server) isSecureRequest(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	if !s.fromTrustedProxy(r) {
		return false
	}
	proto := strings.TrimSpace(strings.Split(r.Header.Get("X-Forwarded-Proto"), ",")[0])
	return strings.EqualFold(proto, "https")
}

// ParseTrustedProxies parses a comma separated list of IPs / CIDRs (DASHBORD_TRUSTED_PROXIES).
func ParseTrustedProxies(raw string) []*net.IPNet {
	var out []*net.IPNet
	for _, part := range strings.Split(raw, ",") {
		p := strings.TrimSpace(part)
		if p == "" {
			continue
		}
		if !strings.Contains(p, "/") {
			if ip := net.ParseIP(p); ip != nil {
				bits := 128
				if ip.To4() != nil {
					ip = ip.To4()
					bits = 32
				}
				out = append(out, &net.IPNet{IP: ip, Mask: net.CIDRMask(bits, bits)})
			} else {
				log.Printf("忽略无效的可信代理地址: %q", p)
			}
			continue
		}
		if _, n, err := net.ParseCIDR(p); err == nil {
			out = append(out, n)
		} else {
			log.Printf("忽略无效的可信代理网段: %q", p)
		}
	}
	return out
}

// loginLimiter throttles password guessing: after loginMaxFailures failures from one client
// address, further attempts are rejected until loginLockout has passed.
const (
	loginMaxFailures = 5
	loginLockout     = time.Minute
)

type loginAttempt struct {
	failures    int
	lockedUntil time.Time
}

type loginLimiter struct {
	mu       sync.Mutex
	attempts map[string]*loginAttempt
}

func (l *loginLimiter) blockedFor(key string) time.Duration {
	l.mu.Lock()
	defer l.mu.Unlock()
	if a := l.attempts[key]; a != nil {
		if d := time.Until(a.lockedUntil); d > 0 {
			return d
		}
	}
	return 0
}

func (l *loginLimiter) fail(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.attempts == nil {
		l.attempts = make(map[string]*loginAttempt)
	}
	a := l.attempts[key]
	if a == nil {
		a = &loginAttempt{}
		l.attempts[key] = a
	}
	a.failures++
	if a.failures >= loginMaxFailures {
		a.failures = 0
		a.lockedUntil = time.Now().Add(loginLockout)
	}
}

func (l *loginLimiter) reset(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.attempts, key)
}

// GuardSibling protects a sibling listener (e.g. the proxyd console proxy on another local port)
// with the panel's own rules: allowed Host header, same-origin browser requests, and a valid panel
// session. Cookies are not port-scoped, so the panel session cookie set on the main port is sent
// to the sibling port of the same host as well.
func (s *Server) GuardSibling(loginURL func(r *http.Request) string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.isAllowedHost(r.Host) {
			http.Error(w, "已拦截非法 Host 请求头", http.StatusForbidden)
			return
		}
		if !httpx.CheckSameOrigin(r) {
			http.Error(w, "已拦截跨站请求", http.StatusForbidden)
			return
		}
		if !s.isRequestAuthenticated(r) {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.WriteHeader(http.StatusUnauthorized)
			fmt.Fprintf(w, `<!doctype html><meta charset="utf-8"><title>需要登录</title><body style="font-family:sans-serif;background:#0f172a;color:#e2e8f0;padding:3rem">请先<a style="color:#818cf8" href="%s">登录 Dashbord 面板</a>，然后重新打开此页面。</body>`, html.EscapeString(loginURL(r)))
			return
		}
		next.ServeHTTP(w, r)
	})
}

// isEventsTokenRequest admits the desktop shell's own event subscriber (docs/plans/desktop-app.md
// §6.2): a loopback GET of the activity stream carrying the one-time token the shell handed over
// through --events-token-fd. The token opens nothing else — no other API, no session cookie — so a
// panel password still guards everything a person can do, while tray notifications work before
// anyone signs in to the window. Never in the server profile.
func (s *Server) isEventsTokenRequest(r *http.Request) bool {
	if s.Profile == config.ProfileServer {
		return false
	}
	if r.Method != http.MethodGet || r.URL.Path != "/api/events/stream" {
		return false
	}
	h := strings.TrimSpace(r.Header.Get("Authorization"))
	if len(h) < 7 || !strings.EqualFold(h[:7], "bearer ") {
		return false
	}
	if !s.validEventsToken(strings.TrimSpace(h[7:])) {
		return false
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return false
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func (s *Server) validEventsToken(tok string) bool {
	if tok == "" {
		return false
	}
	if s.EventsToken != "" && subtle.ConstantTimeCompare([]byte(tok), []byte(s.EventsToken)) == 1 {
		return true
	}
	s.eventsMu.Lock()
	defer s.eventsMu.Unlock()
	for _, t := range s.mintedEventsTokens {
		if subtle.ConstantTimeCompare([]byte(tok), []byte(t)) == 1 {
			return true
		}
	}
	return false
}

// handleMintEventsToken (POST /api/auth/events-token, behind panel auth) issues an events-only
// token for the desktop shell attached to a password-protected panel: the signed-in page passes it
// to the shell, whose notifier then reads /api/events/stream with it (isEventsTokenRequest). Tokens
// live in memory until restart; the newest 8 are kept. Loopback callers in the desktop profile only.
func (s *Server) handleMintEventsToken(w http.ResponseWriter, r *http.Request) {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	ip := net.ParseIP(host)
	if s.Profile == config.ProfileServer || err != nil || ip == nil || !ip.IsLoopback() {
		httpx.WriteErr(w, http.StatusForbidden, errors.New("仅本机桌面端可用"))
		return
	}
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	tok := hex.EncodeToString(b)
	s.eventsMu.Lock()
	s.mintedEventsTokens = append(s.mintedEventsTokens, tok)
	if n := len(s.mintedEventsTokens); n > 8 {
		s.mintedEventsTokens = s.mintedEventsTokens[n-8:]
	}
	s.eventsMu.Unlock()
	httpx.WriteJSON(w, http.StatusOK, map[string]string{"token": tok})
}
