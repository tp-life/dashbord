// Package core is the panel shell: Host/Origin guard, panel authentication, panel settings,
// the embedded web UI, and the mounting point for feature modules.
package core

import (
	"log"
	"net/http"
	"os"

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

		r.Get("/health", func(w http.ResponseWriter, r *http.Request) {
			httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true})
		})
		r.Get("/modules", s.handleListModules)

		// Auth & Panel Settings
		r.Get("/auth/status", s.handleAuthStatus)
		r.Post("/auth/login", s.handleAuthLogin)
		r.Post("/auth/logout", s.handleAuthLogout)
		r.Put("/settings/panel", s.handleSavePanelSettings)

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

func (s *Server) notifyPanelSettings(ps *store.PanelSettings) {
	for _, m := range s.Modules {
		if l, ok := m.(module.PanelSettingsListener); ok {
			l.OnPanelSettings(ps)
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
