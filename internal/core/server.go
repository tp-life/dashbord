// Package core is the panel shell: Host/Origin guard, panel authentication, panel settings,
// the embedded web UI, and the mounting point for feature modules.
package core

import (
	"log"
	"net"
	"net/http"
	"os"
	"runtime"
	"sync"
	"time"

	"dashbord/internal/config"
	"dashbord/internal/datadir"
	"dashbord/internal/features"
	"dashbord/internal/httpx"
	"dashbord/internal/module"
	"dashbord/internal/store"
	"dashbord/internal/webui"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
)

type Server struct {
	Store       *store.Store
	Modules     []module.Module
	Features    *features.Registry
	AccessToken string // optional override for tests

	// AllowedHosts lists extra hostnames (besides IP literals and localhost) accepted in the Host header.
	AllowedHosts []string

	// Profile is config.ProfileDesktop or config.ProfileServer (environment only, never synced).
	Profile string
	// RequireAuth forbids running without authentication (server profile or a non-loopback listen).
	RequireAuth bool
	// TrustedProxies are reverse proxies whose X-Forwarded-For / X-Forwarded-Proto are believed.
	TrustedProxies []*net.IPNet
	// Capabilities reports which host-bound features work on this machine (see features.Capabilities).
	Capabilities *features.Capabilities

	// AppID and AppName identify the binary variant (default "dashbord" / "Dashbord"; overridden by make build-next).
	AppID   string
	AppName string

	// Version, DataDir and ConsoleAddr describe this process in /api/health (see handleHealth).
	Version     string
	DataDir     string
	ConsoleAddr string
	// EventsToken, when set, lets a loopback client read /api/events/stream with it as a bearer
	// token and nothing else (the desktop shell's notifier, see isEventsTokenRequest).
	EventsToken string

	eventsMu           sync.Mutex
	mintedEventsTokens []string // see handleMintEventsToken

	setupToken   string // one-time first-login token, memory only (see PrepareSetup)
	loginLimiter loginLimiter
}

func New(st *store.Store, modules ...module.Module) *Server {
	return &Server{
		Store:        st,
		Modules:      modules,
		AllowedHosts: parseAllowedHosts(os.Getenv("DASHBORD_ALLOWED_HOSTS")),
	}
}

func (s *Server) Router() http.Handler {
	r := chi.NewRouter()
	r.Use(middleware.Recoverer)
	r.Use(s.originGuardMiddleware)

	r.Route("/api", func(r chi.Router) {
		r.Use(s.apiAuthMiddleware)
		r.Use(s.capabilityMiddleware)
		r.Use((&idempotency{st: s.Store}).middleware)

		r.Get("/health", s.handleHealth)
		r.Post("/auth/events-token", s.handleMintEventsToken)
		r.Get("/host", s.handleHostInfo)
		if s.Capabilities != nil {
			r.Get("/capabilities", s.Capabilities.HandleList)
		}
		r.Get("/modules", s.handleListModules)

		// Auth & Panel Settings
		r.Get("/auth/status", s.handleAuthStatus)
		r.Post("/auth/login", s.handleAuthLogin)
		r.Post("/auth/logout", s.handleAuthLogout)
		r.Put("/settings/panel", s.handleSavePanelSettings)

		// Scoped API tokens for external programs (machine-local, never synced)
		r.Get("/api-tokens", s.handleListAPITokens)
		r.Post("/api-tokens", s.handleCreateAPIToken)
		r.Delete("/api-tokens/{id}", s.handleDeleteAPIToken)
		r.Get("/token/self", s.handleTokenSelf)

		for _, m := range s.Modules {
			if um, ok := m.(module.UngatedMounter); ok {
				um.MountUngated(r)
			}
			if s.Features != nil && s.Features.Has(m.ID()) && !s.Features.Locked(m.ID()) {
				mod := m
				r.Group(func(r chi.Router) {
					r.Use(s.Features.Gate(mod.ID()))
					mod.Mount(r)
				})
				continue
			}
			m.Mount(r)
		}
	})

	// Routes outside /api still require the panel session (never the unauthenticated web UI handler).
	for _, m := range s.Modules {
		if rm, ok := m.(module.RootMounter); ok {
			rm.MountRoot(r, s.apiAuthMiddleware)
		}
	}

	r.Handle("/*", webui.Handler())
	for _, m := range s.Modules {
		if a, ok := m.(module.APIHandlerAware); ok {
			a.SetAPIHandler(r)
		}
	}
	return r
}

// handleListModules returns every module's ID (kept for compatibility) and its manifest, which the
// web shell uses to register connector modules dynamically.
func (s *Server) handleListModules(w http.ResponseWriter, r *http.Request) {
	ids := make([]string, 0, len(s.Modules))
	manifests := make([]module.Manifest, 0, len(s.Modules))
	for _, m := range s.Modules {
		ids = append(ids, m.ID())
		man := module.Describe(m)
		if s.Features != nil && s.Features.Has(man.ID) && !s.Features.Enabled(man.ID) {
			man.Enabled = false
			man.State = "disabled"
		}
		manifests = append(manifests, man)
		if p, ok := m.(module.ManifestProvider); ok {
			manifests = append(manifests, p.Manifests()...)
		}
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"modules": ids, "manifests": manifests})
}

// handleHostInfo describes the machine this panel runs on, so the UI can say "服务器 xyz" instead
// of "本机" and warn about time zone differences. Authenticated (unlike /health): it reveals the hostname.
func (s *Server) handleHostInfo(w http.ResponseWriter, r *http.Request) {
	hostname, _ := os.Hostname()
	now := time.Now()
	zone, offset := now.Zone()
	profile := s.Profile
	if profile == "" {
		profile = "desktop"
	}
	ip := net.ParseIP(s.clientIP(r))
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"profile":          profile,
		"hostname":         hostname,
		"os":               runtime.GOOS,
		"tz":               time.Local.String(),
		"tz_abbr":          zone,
		"tz_offset_minute": offset / 60,
		"secure":           s.isSecureRequest(r),
		// local_client: the browser runs on this same machine (loopback), so "本机" and 127.0.0.1 links make sense.
		"local_client": ip != nil && ip.IsLoopback(),
	})
}

func (s *Server) notifyPanelSettings(ps *store.PanelSettings) {
	for _, m := range s.Modules {
		if l, ok := m.(module.PanelSettingsListener); ok {
			l.OnPanelSettings(ps)
		}
		if l, ok := m.(module.AutoInspectListener); ok && ps != nil {
			l.OnAutoInspectMinutes(ps.AutoInspectMinutes)
		}
	}
}

// Close shuts down every module's background work.
func (s *Server) Close() {
	for _, m := range s.Modules {
		if err := m.Close(); err != nil {
			log.Printf("关闭模块 %s 失败: %v", m.ID(), err)
		}
	}
}

// handleHealth answers the unauthenticated liveness probe. Besides "ok" it identifies the process
// so the desktop shell can decide whether to attach to it (docs/plans/desktop-app.md §4.1):
// data_dir_id is a hash, so a server-profile panel never reveals its paths here; the plain data
// directory and the proxyd console address are only included when the panel is loopback-only.
func (s *Server) appID() string {
	if s.AppID != "" {
		return s.AppID
	}
	return config.EffectiveAppID()
}

func (s *Server) appName() string {
	if s.AppName != "" {
		return s.AppName
	}
	return config.EffectiveAppName()
}

func (s *Server) handleHealth(w http.ResponseWriter, _ *http.Request) {
	body := map[string]any{
		"ok":             true,
		"app":            s.appID(),
		"schema_version": store.SchemaVersion,
	}
	if name := s.appName(); name != "" && name != "Dashbord" {
		body["app_name"] = name
	}
	if s.Version != "" {
		body["version"] = s.Version
	}
	if s.DataDir != "" {
		body["data_dir_id"] = datadir.ID(s.DataDir)
	}
	if !s.RequireAuth && s.Profile != config.ProfileServer {
		if s.DataDir != "" {
			body["data_dir"] = s.DataDir
		}
		if s.ConsoleAddr != "" {
			body["console_addr"] = s.ConsoleAddr
		}
	}
	httpx.WriteJSON(w, http.StatusOK, body)
}
