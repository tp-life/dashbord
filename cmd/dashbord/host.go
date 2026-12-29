package main

import (
	"log"
	"path/filepath"
	"sync/atomic"

	"github.com/tp-life/workbench"
	wbactivity "github.com/tp-life/workbench/activity"
	ai "github.com/tp-life/workbench/ai"
	aianthropic "github.com/tp-life/workbench/ai/anthropic"
	wbbroker "github.com/tp-life/workbench/broker"
	wbconnectors "github.com/tp-life/workbench/extensions/connectors"
	"github.com/tp-life/workbench/extensions/plugins"
	"github.com/tp-life/workbench/module"
	wbmoduledata "github.com/tp-life/workbench/moduledata"
	"github.com/tp-life/workbench/objstore"
	wbstore "github.com/tp-life/workbench/store"
	wbsyncer "github.com/tp-life/workbench/syncer"

	"dashbord/internal/apphost"
	"dashbord/internal/automation"
	"dashbord/internal/autostart"
	"dashbord/internal/briefing"
	"dashbord/internal/config"
	"dashbord/internal/connector"
	"dashbord/internal/copilot"
	"dashbord/internal/events"
	"dashbord/internal/features"
	"dashbord/internal/integrations"
	"dashbord/internal/integrations/proxyd"
	"dashbord/internal/integrations/tailscale"
	"dashbord/internal/mcp"
	"dashbord/internal/pluginhost"
	"dashbord/internal/refs"
	"dashbord/internal/search"
	"dashbord/internal/store"
	"dashbord/internal/syncer"
	syncadapters "dashbord/internal/syncer/adapters"
	"dashbord/internal/toolregistry"
	"dashbord/internal/trending"
	"dashbord/internal/weekly"
	deploystore "dashbord/modules/deploy/store"
	"dashbord/modules/hostkit/cmdkit"
	"dashbord/modules/hostkit/sshkit"
	"dashbord/modules/push"
)

// hostServices groups the host-owned infrastructure assembled before registering feature modules:
// database store, event bus, feature registry, capability broker, AI, integrations, extensions,
// structured records, activity hub and the multi-device sync engine.
type hostServices struct {
	cfg         *config.Config
	st          *store.Store
	wbStore     *wbstore.Store
	consoleAddr string
	eventsToken string

	caps           *features.Capabilities
	bus            *events.Bus
	featReg        *features.Registry
	appRef         atomic.Pointer[workbench.App]
	capBroker      *wbbroker.Broker
	localRunner    cmdkit.Runner
	proxydInteg    *proxyd.Integration
	tailscaleInteg *tailscale.Integration
	connectors     *connector.Manager
	integSet       integrations.Set
	aiSvc          *ai.Service
	syncMod        *syncer.Engine
	modData        *wbmoduledata.Service
	pluginsMod     *plugins.Module
	pluginHost     *pluginhost.Host
	extConns       *wbconnectors.Module
	hub            *wbactivity.Hub
}

func newHostServices(cfg *config.Config, st *store.Store, panelConsoleAddr, eventsToken string) (*hostServices, error) {
	wbStore, err := st.WorkbenchStore()
	if err != nil {
		return nil, err
	}
	h := &hostServices{
		cfg:         cfg,
		st:          st,
		wbStore:     wbStore,
		consoleAddr: panelConsoleAddr,
		eventsToken: eventsToken,
		caps:        newCapabilities(cfg),
		bus:         events.New(),
	}
	// Module stores announce purges / deletions to sibling modules over the event bus.
	st.SetPublisher(h.bus.Publish)
	h.featReg = features.New(st, h.bus)

	// Capability broker: a provider answers while its own switch and any FeatureBinder parent are on
	// (App.ModuleEnabled once the App is built); privileged calls need exec permission.
	h.capBroker = wbbroker.New(func(id string) bool {
		if app := h.appRef.Load(); app != nil {
			return app.ModuleEnabled(id)
		}
		return h.featReg.Enabled(id)
	}, func() bool { return !cfg.IsServer() || cfg.AllowExec }, h.caps.Check)

	// External tools (plan B): separate processes integrated through their API or CLI.
	h.localRunner = cmdkit.NewExecRunner(st.LocalServicesStore().LocalSudoPassword)
	h.proxydInteg = proxyd.New()
	h.proxydInteg.Local = h.localRunner
	h.proxydInteg.ConsoleAddr = panelConsoleAddr
	h.tailscaleInteg = tailscale.New(st, h.localRunner)
	h.tailscaleInteg.Bus = h.bus
	h.tailscaleInteg.LocalAllowed = func() bool { return h.caps.Available(features.CapLocalServices) }
	h.connectors = connector.NewManager(st, h.bus, h.proxydInteg, h.tailscaleInteg)
	h.integSet = integrations.Set{Manager: h.connectors, Proxyd: h.proxydInteg, Tailscale: h.tailscaleInteg}
	h.tailscaleInteg.ProxyResolver = h.integSet.ProxyResolver
	integrations.Link(h.bus, h.integSet)
	sshkit.SetProxyResolver(h.integSet.ProxyResolver)
	objstore.SetProxyResolver(h.integSet.ProxyResolver)

	h.aiSvc = ai.New(st)
	aianthropic.Register(h.aiSvc) // Claude via the official SDK (separate kernel sub-module)
	h.aiSvc.ProxyResolver = h.integSet.ProxyResolver

	// Multi-device sync engine: its bucket also carries 收藏 / 书架 / module_data blob channels.
	h.syncMod = syncer.New(st, cfg.DataDir)
	h.syncMod.Events = h.bus

	// Structured records + blobs (ctx.collection / ctx.blobs / plugin ctx.db) travel on module_data.
	h.modData = wbmoduledata.New(wbStore, cfg.DataDir)
	h.modData.Blobs = h.syncMod
	h.modData.Events = h.bus

	// Frontend JS plugins: package hosting, permissions and the plugin host API.
	h.pluginsMod = plugins.New(st.Plugins(), filepath.Join(cfg.DataDir, "plugins"))
	h.pluginsMod.HostVersion = version
	h.pluginsMod.Events = h.bus
	h.pluginsMod.ProxyResolver = h.integSet.ProxyResolver
	h.pluginsMod.AI = h.aiSvc
	h.pluginsMod.Broker = h.capBroker
	h.pluginHost = pluginhost.Register(h.pluginsMod, st)
	h.pluginHost.Blobs = h.modData

	// Dynamic external connectors: programs that serve their own ESM UI.
	wbconnectors.Brand = "dashbord"
	h.extConns = wbconnectors.New(connectorStore(st), h.bus)
	h.extConns.Host = h.pluginsMod
	h.extConns.PrivateNetAllowed = func() bool { return h.caps.Available(features.CapPrivateNet) }
	h.extConns.Gen = &wbconnectors.ServiceGen{Runner: cmdRunner{h.localRunner}, Euid: -1, Uid: -1}
	h.extConns.LocalServicesAllowed = func() bool { return h.caps.Available(features.CapLocalServices) }
	h.extConns.Releases = h.pluginsMod
	h.extConns.ToolsDir = filepath.Join(cfg.DataDir, "tools")
	h.extConns.DataDir = cfg.DataDir // managed connectors: run/ (sockets), logs/connectors/, connectors-data/
	h.extConns.InstallAllowed = func() bool { return h.caps.Available(features.CapLocalInstall) }

	h.hub = wbactivity.New(st, h.bus)
	h.hub.Persist = events.Persisted
	h.hub.Decorate = events.DecorateActivity
	return h, nil
}

// buildServer wires the home engine, weekly review, trending widget and every module into apphost.Server.
func (h *hostServices) buildServer(mods *moduleBundle) *apphost.Server {
	work := newHome(h.st, h.connectors, mods.homeBuiltins...)
	trendingMod := trending.New()
	weeklyReporters := append([]module.Module{}, mods.homeBuiltins...)
	weeklyReporters = append(weeklyReporters, mods.books, mods.warnings)
	weeklyMod := weekly.New(h.st, weeklyReporters...)
	weeklyMod.Bus = h.bus
	work.FeatureEnabled = func(id string) bool {
		if id == "local" {
			// 本机服务 block: hidden with its module, and on hosts where the capability is unavailable.
			return h.featReg.Enabled("projects") && h.caps.Available(features.CapLocalServices)
		}
		return h.featReg.Enabled(id)
	}
	weeklyMod.FeatureEnabled = work.BlockEnabled
	work.AssembleHome(homeSystemBlocks(), mods.warnings, mods.books, weeklyMod, trendingMod)
	h.featReg.OnChange = func(_ string, _ bool) { work.Invalidate() }
	work.DynamicBlocks = func() []string { return append(h.pluginsMod.VisibleWidgets(), h.extConns.VisibleWidgets()...) }
	work.DynamicPages = func() []string { return append(h.pluginsMod.VisiblePages(), h.extConns.VisiblePages()...) }
	h.hub.OnChange = work.Invalidate

	allMods := append([]module.Module{h.featReg, h.capBroker}, mods.builtins...)

	// F2: Unified cross-module search (GET /api/search + workbench.search.v1) and backlinks graph
	// (GET /api/refs + workbench.backlinks.v1).
	searchMod := search.New(search.DefaultProviders(h.st, nil, h.capBroker)...)
	searchMod.ModuleAllowed = func(id string) bool {
		if id == "local" {
			return h.featReg.Enabled("projects") && h.caps.Available(features.CapLocalServices)
		}
		if id == "books" {
			return h.featReg.Enabled("rss")
		}
		if id == "network" || id == "frp" {
			return true
		}
		return h.featReg.Enabled(id)
	}
	searchMod.RegisterCapabilities(h.capBroker)

	refsMod := refs.New(h.st, h.bus)
	refsMod.RegisterCapabilities(h.capBroker)
	weeklyMod.RegisterCapabilities(h.capBroker)

	// F1: Flagship ToolRegistry (shared by MCP / Automation / Copilot) & MCP Server (/api/mcp).
	toolReg := toolregistry.New(h.st, h.capBroker, searchMod.ModuleAllowed)
	toolregistry.RegisterFlagshipTools(toolReg, h.st, h.capBroker)
	mcpMod := mcp.New(h.st, toolReg, h.st.Tokens(), h.bus, h.cfg.IsServer(), version)

	// F3 Phase 2: Lightweight personal automation engine (Trigger -> ToolRegistry AutoAction).
	var pushPtr *push.Module
	if pm, ok := mods.push.(*push.Module); ok {
		pushPtr = pm
	}
	autoMod := automation.New(h.st, h.wbStore, toolReg, pushPtr, h.bus)

	// F4: Audio Morning Briefing (TTS -> 3-track Media Center, local cache.db).
	briefingMod := briefing.New(h.st, h.aiSvc, toolReg, h.capBroker, h.bus, h.cfg.DataDir)

	// F5: Workbench-wide Personal Knowledge Copilot (bounded read-only exploration + write approval).
	copilotMod := copilot.New(h.st, h.aiSvc, toolReg)

	allMods = append(allMods,
		h.tailscaleInteg.ControlPlaneModule(), h.aiSvc, h.connectors, work, weeklyMod, trendingMod, h.hub, h.syncMod,
		h.pluginsMod, h.extConns, mods.push, autostart.New(h.localRunner, h.cfg.DataDir),
		searchMod, refsMod, mcpMod, autoMod, briefingMod, copilotMod,
	)

	srv := apphost.New(h.st, allMods...)
	srv.Features = h.featReg
	srv.Capabilities = h.caps
	srv.Bus = h.bus
	srv.ModuleData = h.modData
	srv.Profile = h.cfg.Profile
	srv.RequireAuth = h.cfg.RequireAuth()
	srv.AllowExec = h.cfg.AllowExec
	srv.TrustedProxies = apphost.ParseTrustedProxies(trustedProxies(h.cfg))
	srv.AppID, srv.AppName = config.EffectiveAppID(), config.EffectiveAppName()
	srv.Version, srv.DataDir, srv.ConsoleAddr = version, h.cfg.DataDir, h.consoleAddr
	srv.ListenAddr = h.cfg.ListenAddr
	srv.ProxyResolver = h.integSet.ProxyResolver
	srv.BlobChannels, srv.DeviceInfo = h.syncMod, deviceInfo(h.st)
	srv.EventsToken = h.eventsToken
	srv.StartupLog = func(tok string) {
		if tok != "" {
			log.Printf("面板尚未设置访问口令。请用以下初始化令牌登录，然后在「设置 › 通用」中设置访问口令：%s", tok)
		}
		log.Printf("%s %s 已启动 -> http://%s (数据目录: %s, 数据库: %s, 运行画像: %s)", config.EffectiveAppName(), version, h.cfg.ListenAddr, h.cfg.DataDir, h.cfg.DBPath, h.cfg.Profile)
		if h.cfg.IsServer() && !h.cfg.AllowExec {
			log.Printf("服务器模式：本机服务、脚本运行、文件浏览等高危能力已关闭（DASHBORD_ALLOW_EXEC=1 可开启）")
		}
	}
	return srv
}

// registerSync attaches the business sync adapters collected by App.Register and the host's own adapters.
func (h *hostServices) registerSync(app *workbench.App) {
	for _, sm := range app.SyncModules() {
		h.syncMod.RegisterModule(sm.Adapter, sm.Meta, sm.Refresh)
	}
	registerHostSync(h.syncMod, h.st, h.wbStore, h.proxydInteg, h.tailscaleInteg, h.extConns, app.PrefSpecs())
}

// registerHostSync registers the sync modules the host itself owns: machines and scripts, the
// proxyd / Tailscale integrations, preferences, plugins, structured records and connector
// registrations (their catalog entries are internal/syncer's hostModules). modulePrefs are the
// preference items modules contribute (App.PrefSpecs).
func registerHostSync(e *syncer.Engine, st *store.Store, wb *wbstore.Store, px *proxyd.Integration, ts *tailscale.Integration, conns *wbconnectors.Module, modulePrefs []wbsyncer.PrefEntitySpec) {
	e.Register(deploystore.NewHostsAdapter(st.DeployStore()))
	e.Register(syncadapters.NewProxydAdapter(st, px))
	e.Register(syncadapters.NewTailscaleAdapter(st))
	e.OnTailscaleSynced = ts.ReloadFromStore
	e.Register(syncadapters.NewPreferencesAdapter(st, modulePrefs...))
	e.Register(plugins.NewSyncAdapter(st.Plugins(), st))
	e.Register(wbsyncer.NewRecordsAdapter(wb))
	e.Register(wbconnectors.NewSyncAdapter(st.Connectors(), st).WithDataBridge(conns))
}
