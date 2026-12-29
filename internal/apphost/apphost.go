// Package apphost runs the panel on the workbench kernel App. Server keeps the flagship's wiring
// surface (the fields main and the tests set); Router and Run hand every piece to the App as a
// host-owned service: the flagship store, panel auth (internal/panel), the capability rules, the
// scoped token routes, idempotency over dashbord.db, and the kernel services found among Modules.
package apphost

import (
	"context"
	"log"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"

	"dashbord/internal/events"
	"dashbord/internal/features"
	"dashbord/internal/panel"
	"dashbord/internal/store"
	"dashbord/internal/webui"

	"github.com/tp-life/workbench"
	"github.com/tp-life/workbench/activity"
	"github.com/tp-life/workbench/ai"
	"github.com/tp-life/workbench/apitokens"
	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/module"
	"github.com/tp-life/workbench/moduledata"
	wbsyncer "github.com/tp-life/workbench/syncer"
)

type Server struct {
	Store *store.Store
	// Modules are mounted under /api in order. The kernel services among them (the feature
	// registry, the activity hub, the AI service, the capability broker, the home) are handed to
	// the App as those services instead of being mounted as plain modules.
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
	// AllowExec mirrors DASHBORD_ALLOW_EXEC for /api/host (the capabilities above enforce it).
	AllowExec bool

	// AppID and AppName identify the binary variant (default "dashbord" / "Dashbord"; overridden by make build-next).
	AppID   string
	AppName string

	// Version, DataDir and ConsoleAddr describe this process in /api/health (see panel.Health).
	Version     string
	DataDir     string
	ConsoleAddr string
	// ListenAddr is where Run serves the panel.
	ListenAddr string
	// EventsToken, when set, lets a loopback client read /api/events/stream with it as a bearer
	// token and nothing else (the desktop shell's notifier, see panel.Auth.Admit).
	EventsToken string

	// Bus is the process event bus (a fresh one when nil).
	Bus *events.Bus
	// ModuleData is the kernel records + blobs service (its Blobs channel is the flagship sync
	// engine); the kernel mounts /module-data/v1, /collections/v1 and /blobs/v1 from it.
	ModuleData *moduledata.Service
	// StartupLog prints Run's startup lines; it receives the one-time setup token ("" when none).
	StartupLog func(setupToken string)
	// ProxyResolver is proxyd's mixed proxy address for modules' outbound requests
	// (host.Context.ProxyResolver); nil means direct connections.
	ProxyResolver func(ctx context.Context) (string, error)
	// BlobChannels opens modules' encrypted sync-bucket channels (host.Context.BlobChannel: collect
	// and books file bodies); nil means none.
	BlobChannels wbsyncer.BlobChannelProvider
	// DeviceInfo returns this device's sync ID and name (host.Context.DeviceInfo).
	DeviceInfo func() (id, name string)

	tokensOnce sync.Once
	tokenSvc   *apitokens.Service
	panelOnce  sync.Once
	panelAuth  *panel.Auth
	appOnce    sync.Once
	app        *workbench.App
	appErr     error
	handler    http.Handler
}

func New(st *store.Store, modules ...module.Module) *Server {
	return &Server{
		Store:        st,
		Modules:      modules,
		AllowedHosts: panel.ParseAllowedHosts(os.Getenv("DASHBORD_ALLOWED_HOSTS")),
	}
}

// tokens returns the kernel token service with the flagship's scoped routes registered once.
func (s *Server) tokens() *apitokens.Service {
	s.tokensOnce.Do(func() {
		t := s.Store.Tokens()
		t.AddRoutes(scopedRoutes...)
		t.SelfInfo = tokenSelfInfo
		s.tokenSvc = t
	})
	return s.tokenSvc
}

// panel returns the panel access layer (filled in by syncPanel where the server is wired up).
func (s *Server) panel() *panel.Auth {
	s.panelOnce.Do(func() { s.panelAuth = &panel.Auth{} })
	return s.panelAuth
}

// syncPanel copies the server's configuration into the panel access layer. It runs where the
// server is wired up (Router, Run, PrepareSetup, GuardSibling), never per request: callers (and
// tests) configure the server's fields after New.
func (s *Server) syncPanel() *panel.Auth {
	a := s.panel()
	a.Store, a.Tokens, a.AccessToken = s.Store, s.tokens(), s.AccessToken
	a.AllowedHosts, a.Profile, a.RequireAuth, a.TrustedProxies = s.AllowedHosts, s.Profile, s.RequireAuth, s.TrustedProxies
	a.AppID, a.AppName, a.EventsToken = s.AppID, s.AppName, s.EventsToken
	a.OnPanelSettings = s.notifyPanelSettings
	a.OnAuthRotated = func() {
		if s.Bus != nil {
			s.Bus.Publish(events.Event{Type: events.TypePanelAuthRotated, Source: "panel", Summary: "面板登录态已轮换"})
		}
	}
	return a
}

// PrepareSetup generates the one-time setup token when auth is mandatory but nothing is configured
// yet, and returns it (empty when not needed).
func (s *Server) PrepareSetup() string { return s.syncPanel().PrepareSetup() }

// GuardSibling protects a sibling listener with the panel's own rules (see panel.Auth.GuardSibling).
func (s *Server) GuardSibling(loginURL func(r *http.Request) string, next http.Handler) http.Handler {
	return s.syncPanel().GuardSibling(loginURL, next)
}

// ParseTrustedProxies parses a comma separated list of IPs / CIDRs (DASHBORD_TRUSTED_PROXIES).
var ParseTrustedProxies = panel.ParseTrustedProxies

// notifyPanelSettings tells modules about panel settings they follow (machine auto-inspection).
func (s *Server) notifyPanelSettings(ps *store.PanelSettings) {
	if ps == nil {
		return
	}
	for _, m := range s.Modules {
		if l, ok := m.(interface{ OnAutoInspectMinutes(int) }); ok {
			l.OnAutoInspectMinutes(ps.AutoInspectMinutes)
		}
	}
}

// App builds the kernel App once, from the server's fields as they are now.
func (s *Server) App() (*workbench.App, error) {
	s.appOnce.Do(func() { s.app, s.appErr = s.build() })
	return s.app, s.appErr
}

// Router returns the panel's root handler.
func (s *Server) Router() http.Handler {
	app, err := s.App()
	if err != nil {
		log.Printf("面板宿主初始化失败: %v", err)
		return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, "panel host failed to start", http.StatusInternalServerError)
		})
	}
	if s.handler == nil {
		s.handler = app.BuildHandler()
	}
	return s.handler
}

// Run starts enabled modules (and resident Starters), binds feature lifecycles, and serves the
// panel on ListenAddr until ctx is cancelled.
func (s *Server) Run(ctx context.Context) error {
	app, err := s.App()
	if err != nil {
		return err
	}
	return app.Run(ctx)
}

// Close shuts down every module's background work (when Run was not used; Run closes on return).
func (s *Server) Close() {
	if s.app != nil {
		_ = s.app.Close()
		return
	}
	for _, m := range s.Modules {
		if err := m.Close(); err != nil {
			log.Printf("关闭模块 %s 失败: %v", m.ID(), err)
		}
	}
}

func (s *Server) build() (*workbench.App, error) {
	pa := s.syncPanel()
	appID, appName := s.AppID, s.AppName
	if appID == "" {
		appID = "dashbord"
	}
	if appName == "" {
		appName = "Dashbord"
	}
	wst, err := s.Store.WorkbenchStore()
	if err != nil {
		return nil, err
	}
	health := panel.Health{Auth: pa, SchemaVersion: store.SchemaVersion, ModuleSchemaVersions: s.Store.ListModuleSchemaVersions, Version: s.Version, DataDir: s.DataDir, ConsoleAddr: s.ConsoleAddr}

	opts := []workbench.Option{
		// The flagship store is opened, locked, keyed and schema-checked by main (dashbord.db). The
		// kernel runs the modules' own migrations past the v1 baseline the flagship DDL created
		// (store.SyncLegacyModuleSchemaBaseline; docs/plans/host-assembly.md B5.1).
		workbench.WithExistingStore(wst),
		workbench.WithTokenService(s.tokens()),
		workbench.WithCapabilities(s.Capabilities),
		workbench.WithCapRules(capRules...),
		workbench.WithIdempotencyStore(storeIdempotencyAdapter{st: s.Store}),
		workbench.WithAuthProvider(pa),
		workbench.WithOriginPolicy(pa.OriginGuard),
		workbench.WithHealthExtender(health.Extend),
		// Kept by the flagship as its own modules: the sync engine (internal/syncer), plugins and
		// external connectors (main mounts them). Structured records are the kernel's (ModuleData).
		workbench.WithoutKernelSettings(),
		workbench.WithoutSync(),
		workbench.WithoutExtensions(),
		workbench.WithBrandOverrides(func(rb *workbench.ResolvedBrand) {
			if s.ListenAddr != "" {
				rb.ListenAddr = s.ListenAddr
			}
			if s.DataDir != "" {
				rb.DataDir = s.DataDir
			}
			rb.Profile = workbench.ProfileDesktop
			if strings.EqualFold(s.Profile, workbench.ProfileServer) {
				rb.Profile = workbench.ProfileServer
			}
			rb.AllowExec = s.AllowExec
			rb.AllowedHosts = s.AllowedHosts
			rb.TrustedProxies = joinNets(s.TrustedProxies)
		}),
	}
	if s.Bus != nil {
		opts = append(opts, workbench.WithBus(s.Bus))
	}
	if s.ModuleData != nil {
		opts = append(opts, workbench.WithModuleData(s.ModuleData))
	}
	if s.StartupLog != nil {
		opts = append(opts, workbench.WithStartupLogger(s.StartupLog))
	}
	if s.ProxyResolver != nil {
		opts = append(opts, workbench.WithProxyResolver(s.ProxyResolver))
	}
	if s.Features != nil {
		opts = append(opts, workbench.WithFeatureRegistry(s.Features))
	}
	if s.BlobChannels != nil {
		opts = append(opts, workbench.WithBlobChannelProvider(s.BlobChannels))
	}
	if s.DeviceInfo != nil {
		opts = append(opts, workbench.WithDeviceInfoProvider(s.DeviceInfo))
	}

	var mods []module.Module
	var haveAI, haveWorkspace bool
	for _, m := range s.Modules {
		switch v := m.(type) {
		case *features.Registry:
			if s.Features == nil {
				s.Features = v
				opts = append(opts, workbench.WithFeatureRegistry(v))
			}
		case *activity.Hub:
			opts = append(opts, workbench.WithActivityHub(v))
		case *ai.Service:
			opts, haveAI = append(opts, workbench.WithAIService(v)), true
		case *broker.Broker:
			opts = append(opts, workbench.WithBroker(v))
		default:
			if m.ID() == "workspace" {
				ws := m
				opts, haveWorkspace = append(opts, workbench.WithWorkspace(func(*workbench.App) module.Module { return ws })), true
				continue
			}
			mods = append(mods, m)
		}
	}
	if !haveAI {
		opts = append(opts, workbench.WithoutAI())
	}
	_ = haveWorkspace // without one the kernel serves its default home engine

	app, err := workbench.New(workbench.BrandConfig{
		AppID:     appID,
		AppName:   appName,
		Version:   s.Version,
		EnvPrefix: "DASHBORD",
		WebFS:     webui.FS(),
	}, opts...)
	if err != nil {
		return nil, err
	}
	if err := app.Register(mods...); err != nil {
		_ = app.Close()
		return nil, err
	}
	return app, nil
}

func joinNets(nets []*net.IPNet) string {
	parts := make([]string, 0, len(nets))
	for _, n := range nets {
		if n != nil {
			parts = append(parts, n.String())
		}
	}
	return strings.Join(parts, ",")
}
