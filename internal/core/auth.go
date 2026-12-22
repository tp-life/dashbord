package core

import (
	"net/http"

	"dashbord/internal/panel"
)

// panel returns the panel access layer built from the server's fields (on first use, after the
// caller configured them).
func (s *Server) panel() *panel.Auth {
	s.panelOnce.Do(func() { s.panelAuth = &panel.Auth{} })
	return s.panelAuth
}

// syncPanel copies the server's configuration into the panel access layer. It runs where the
// server is wired up (Router, PrepareSetup, GuardSibling), never per request: callers (and tests)
// configure the server's fields after New.
func (s *Server) syncPanel() *panel.Auth {
	a := s.panel()
	a.Store, a.Tokens, a.AccessToken = s.Store, s.tokens(), s.AccessToken
	a.AllowedHosts, a.Profile, a.RequireAuth, a.TrustedProxies = s.AllowedHosts, s.Profile, s.RequireAuth, s.TrustedProxies
	a.AppID, a.AppName, a.EventsToken = s.AppID, s.AppName, s.EventsToken
	a.OnPanelSettings = s.notifyPanelSettings
	return a
}

// PrepareSetup generates the one-time setup token when auth is mandatory but nothing is configured
// yet, and returns it (empty when not needed).
func (s *Server) PrepareSetup() string { return s.syncPanel().PrepareSetup() }

// apiAuthMiddleware mirrors the kernel core's /api auth order: public auth routes, admitted routes
// (events-only bearer, inbound pushes), scoped API tokens, then the panel credential.
func (s *Server) apiAuthMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		if p == "/api/health" || p == "/api/auth/status" || p == "/api/auth/login" || p == "/api/auth/logout" {
			next.ServeHTTP(w, r)
			return
		}
		pa := s.panel()
		if pa.Admit(r) {
			next.ServeHTTP(w, r)
			return
		}
		// A scoped API token (browser extension) is checked on its own: it opens only the routes of
		// its scopes (token_scopes.go) and never falls back to the cookie / panel password.
		if tok := s.tokens().FromRequest(r); tok != "" {
			if r = s.tokens().Authorize(w, r, tok); r != nil {
				next.ServeHTTP(w, r)
			}
			return
		}
		if !pa.Authenticated(r) {
			pa.Deny(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// GuardSibling protects a sibling listener with the panel's own rules (see panel.Auth.GuardSibling).
func (s *Server) GuardSibling(loginURL func(r *http.Request) string, next http.Handler) http.Handler {
	return s.syncPanel().GuardSibling(loginURL, next)
}

// ParseTrustedProxies parses a comma separated list of IPs / CIDRs (DASHBORD_TRUSTED_PROXIES).
var ParseTrustedProxies = panel.ParseTrustedProxies

func parseAllowedHosts(raw string) []string { return panel.ParseAllowedHosts(raw) }
