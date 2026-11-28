package api

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"

	"dashbord/internal/store"
)

const sessionCookieName = "dashbord_session"

// checkSameOrigin verifies that browser Origin / Sec-Fetch-Site headers match the target server host,
// blocking Cross-Site Request Forgery (CSRF) and Cross-Site WebSocket Hijacking (CSWSH) against 127.0.0.1.
func checkSameOrigin(r *http.Request) bool {
	if strings.EqualFold(r.Header.Get("Sec-Fetch-Site"), "cross-site") {
		return false
	}
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	if origin == "" {
		return true
	}
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" {
		return false
	}
	if strings.EqualFold(u.Host, r.Host) {
		return true
	}
	// Allow localhost <-> 127.0.0.1 equivalence ONLY when on the exact same port (e.g. Vite dev proxy or localhost URL)
	oHost, oPort, oErr := splitHostPortDefault(u.Host, u.Scheme)
	rHost, rPort, rErr := splitHostPortDefault(r.Host, "http")
	if oErr == nil && rErr == nil && oPort == rPort && isLoopbackHost(oHost) && isLoopbackHost(rHost) {
		return true
	}
	return false
}

func splitHostPortDefault(hostport, scheme string) (string, string, error) {
	if h, p, err := net.SplitHostPort(hostport); err == nil {
		return h, p, nil
	}
	defPort := "80"
	if strings.EqualFold(scheme, "https") || strings.EqualFold(scheme, "wss") {
		defPort = "443"
	}
	return hostport, defPort, nil
}

func isLoopbackHost(h string) bool {
	if strings.EqualFold(h, "localhost") {
		return true
	}
	ip := net.ParseIP(strings.Trim(h, "[]"))
	return ip != nil && ip.IsLoopback()
}

func originGuardMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !checkSameOrigin(r) {
			writeJSON(w, http.StatusForbidden, map[string]string{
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
	return err == nil && st.PasswordEnabled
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
			writeJSON(w, http.StatusUnauthorized, map[string]any{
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
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	reqAuth := ps.PasswordEnabled || ps.EnvTokenEnabled
	writeJSON(w, http.StatusOK, map[string]any{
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
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	cand := strings.TrimSpace(body.Password)
	if cand == "" {
		writeErr(w, http.StatusBadRequest, errors.New("请输入访问口令"))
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
		writeErr(w, http.StatusUnauthorized, errors.New("访问口令不正确"))
		return
	}

	sess := s.Store.PanelSessionToken(envTok)
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    sess,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
		MaxAge:   30 * 24 * 3600,
	})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleAuthLogout(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
		MaxAge:   -1,
	})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleSavePanelSettings(w http.ResponseWriter, r *http.Request) {
	var in store.PanelSettingsInput
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	envTok := s.envAccessToken()
	ps, err := s.Store.SavePanelSettings(in, envTok != "")
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	s.reloadAutoInspect(ps.AutoInspectMinutes)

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
	writeJSON(w, http.StatusOK, ps)
}
