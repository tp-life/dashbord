package core

import (
	"crypto/subtle"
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

	"dashbord/internal/httpx"
	"dashbord/internal/store"
)

const sessionCookieName = "dashbord_session"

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
		if !httpx.CheckSameOrigin(r) {
			httpx.WriteJSON(w, http.StatusForbidden, map[string]string{
				"error": "已拦截跨站请求 (Origin 校验未通过)",
			})
			return
		}
		if origin := r.Header.Get("Origin"); origin != "" {
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Set("Vary", "Origin")
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
			w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization")
		}
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) envAccessToken() string {
	if s.AccessToken != "" {
		return s.AccessToken
	}
	return strings.TrimSpace(os.Getenv("DASHBORD_TOKEN"))
}

func (s *Server) isAuthRequired() bool {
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
	if c, err := r.Cookie(sessionCookieName); err == nil && s.Store.VerifySessionOrBearer(c.Value, envTok) {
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
	envTok := s.envAccessToken()
	ps, err := s.Store.GetPanelSettings(envTok != "")
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	reqAuth := ps.PasswordEnabled || ps.EnvTokenEnabled
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"auth_required":        reqAuth,
		"authenticated":        s.isRequestAuthenticated(r),
		"password_enabled":     ps.PasswordEnabled,
		"env_token_enabled":    ps.EnvTokenEnabled,
		"auto_inspect_minutes": ps.AutoInspectMinutes,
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
	clientKey := clientIP(r)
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

	sess := s.Store.PanelSessionToken(envTok)
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    sess,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
		MaxAge:   30 * 24 * 3600,
	})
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
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
		MaxAge:   -1,
	})
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleSavePanelSettings(w http.ResponseWriter, r *http.Request) {
	var in store.PanelSettingsInput
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	envTok := s.envAccessToken()
	ps, err := s.Store.SavePanelSettings(in, envTok != "")
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	s.notifyPanelSettings(ps)

	// Refresh session cookie immediately so setting/changing password doesn't lock out the current browser session
	if ps.PasswordEnabled || ps.EnvTokenEnabled {
		sess := s.Store.PanelSessionToken(envTok)
		http.SetCookie(w, &http.Cookie{
			Name:     sessionCookieName,
			Value:    sess,
			Path:     "/",
			HttpOnly: true,
			SameSite: http.SameSiteStrictMode,
			MaxAge:   30 * 24 * 3600,
		})
	} else {
		http.SetCookie(w, &http.Cookie{
			Name:     sessionCookieName,
			Value:    "",
			Path:     "/",
			HttpOnly: true,
			SameSite: http.SameSiteStrictMode,
			MaxAge:   -1,
		})
	}
	httpx.WriteJSON(w, http.StatusOK, ps)
}

func clientIP(r *http.Request) string {
	if h, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		return h
	}
	return r.RemoteAddr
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
