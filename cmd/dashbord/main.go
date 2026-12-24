package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"sync/atomic"
	"syscall"

	"github.com/tp-life/workbench"
	wbactivity "github.com/tp-life/workbench/activity"
	ai "github.com/tp-life/workbench/ai"
	aianthropic "github.com/tp-life/workbench/ai/anthropic"
	wbbroker "github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/datadir"
	wbconnectors "github.com/tp-life/workbench/extensions/connectors"
	"github.com/tp-life/workbench/extensions/plugins"
	"github.com/tp-life/workbench/module"
	wbmoduledata "github.com/tp-life/workbench/moduledata"
	"github.com/tp-life/workbench/objstore"
	wbstore "github.com/tp-life/workbench/store"
	wbsyncer "github.com/tp-life/workbench/syncer"

	"dashbord/extension"
	"dashbord/internal/apphost"
	"dashbord/internal/autostart"
	"dashbord/internal/config"
	"dashbord/internal/connector"
	"dashbord/internal/events"
	"dashbord/internal/features"
	"dashbord/internal/integrations"
	"dashbord/internal/integrations/proxyd"
	"dashbord/internal/integrations/tailscale"
	"dashbord/internal/pluginhost"
	"dashbord/internal/store"
	"dashbord/internal/syncer"
	syncadapters "dashbord/internal/syncer/adapters"
	"dashbord/internal/trending"
	"dashbord/internal/weekly"
	assetsmod "dashbord/modules/assets"
	booksmod "dashbord/modules/books"
	"dashbord/modules/codelab"
	collectmod "dashbord/modules/collect"
	"dashbord/modules/deploy"
	"dashbord/modules/deploy/deployer"
	deploystore "dashbord/modules/deploy/store"
	"dashbord/modules/devtools"
	frpmod "dashbord/modules/frp"
	githubmod "dashbord/modules/github"
	"dashbord/modules/hostkit/cmdkit"
	"dashbord/modules/hostkit/sshkit"
	"dashbord/modules/hot"
	"dashbord/modules/localsvc"
	"dashbord/modules/market"
	"dashbord/modules/notes"
	"dashbord/modules/practice"
	"dashbord/modules/projects"
	"dashbord/modules/push"
	"dashbord/modules/rss"
	"dashbord/modules/schedule"
	"dashbord/modules/warnings"
)

// version is stamped at build time: -ldflags "-X main.version=v1.2.3".
var version = "dev"

func main() {
	if len(os.Args) > 1 && (os.Args[1] == "--version" || os.Args[1] == "-v" || os.Args[1] == "version") {
		fmt.Println(config.EffectiveAppID(), version)
		return
	}

	flags := flag.NewFlagSet(config.EffectiveAppID(), flag.ExitOnError)
	parentPID := flags.Int("parent-pid", 0, "exit gracefully when this parent process goes away (set by the desktop shell)")
	masterKeyFD := flags.Int("master-key-fd", -1, "read the 32-byte master key from this inherited pipe instead of master.key (desktop shell, key ring mode)")
	eventsTokenFD := flags.Int("events-token-fd", -1, "read a loopback-only /api/events/stream token from this inherited pipe (desktop shell notifier)")
	_ = flags.Parse(os.Args[1:])

	cfg, err := config.Load()
	if err != nil {
		log.Fatalf("load config: %v", err)
	}
	panelConsoleAddr := consoleAddr(cfg)

	// One writer per data directory (docs/plans/desktop-app.md §4.0). Taken before the master key
	// and the database are touched; released by the kernel when the process exits.
	dirLock, holder, err := datadir.Acquire(cfg.DataDir, config.EffectiveLockFile(), datadir.Holder{PID: os.Getpid(), Addr: cfg.ListenAddr, ConsoleAddr: panelConsoleAddr, Version: version})
	if errors.Is(err, datadir.ErrLocked) {
		if holder != nil {
			log.Printf("%s（数据目录 %s，pid %d，地址 http://%s）", err, cfg.DataDir, holder.PID, holder.Addr)
		} else {
			log.Printf("%s（数据目录 %s）", err, cfg.DataDir)
		}
		os.Exit(datadir.ExitLocked)
	}
	if err != nil {
		log.Fatalf("lock data directory: %v", err)
	}
	defer dirLock.Release()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if *parentPID > 0 {
		go watchParent(ctx, *parentPID, stop)
	}

	cipher := loadCipher(cfg, *masterKeyFD)
	eventsToken := readEventsToken(*eventsTokenFD)
	st := openDatabase(cfg, cipher)
	defer st.Close()

	caps := newCapabilities(cfg)
	deployRecs := st.DeployRecords()
	depEngine := &deployer.Engine{
		Store:        deployRecs,
		ArtifactsDir: cfg.ArtifactsDir,
		BuildGuard:   func() error { return caps.Check(features.CapLocalBuild) },
	}
	// The event bus links modules (integrations, activity feed); create it before anything publishes.
	bus := events.New()
	st.SetPublisher(bus.Publish) // module stores announce purges / deletions to the modules referencing them
	localMod, err := localsvc.NewWithStore(st.LocalServicesStore(), filepath.Join(cfg.DataDir, "local"))
	if err != nil {
		log.Fatalf("init local services module: %v", err)
	}
	localMod.Deployments = deployRecs
	featReg := features.New(st, bus)
	// Capability broker: a provider answers while its own switch and the feature it follows are on
	// (App.ModuleEnabled once the App is built); privileged calls need exec permission.
	var appRef atomic.Pointer[workbench.App]
	capBroker := wbbroker.New(func(id string) bool {
		if app := appRef.Load(); app != nil {
			return app.ModuleEnabled(id)
		}
		return featReg.Enabled(id)
	}, func() bool { return !cfg.IsServer() || cfg.AllowExec }, caps.Check)
	localMod.Events = bus

	// External tools (plan B): separate processes integrated through their API or CLI.
	localRunner := cmdkit.NewExecRunner(st.LocalServicesStore().LocalSudoPassword)
	proxydInteg := proxyd.New()
	proxydInteg.Local = localRunner
	proxydInteg.ConsoleAddr = panelConsoleAddr
	tailscaleInteg := tailscale.New(st, localRunner)
	tailscaleInteg.Bus = bus
	connectors := connector.NewManager(st, bus, proxydInteg, tailscaleInteg)
	integSet := integrations.Set{Manager: connectors, Proxyd: proxydInteg, Tailscale: tailscaleInteg}
	tailscaleInteg.ProxyResolver = integSet.ProxyResolver
	integrations.Link(bus, integSet)
	sshkit.SetProxyResolver(integSet.ProxyResolver)
	objstore.SetProxyResolver(integSet.ProxyResolver)
	connectors.SetRuntimeProbe(integrations.RuntimeProbe(localMod))
	connectors.SetServiceController(integrations.ServiceController(localMod))

	deployMod := deploy.NewServer(deployRecs, depEngine)
	deployMod.TailnetKey = tailscaleInteg.CreatePreauthKey
	deployMod.AutoInspectMinutes = func() int {
		if ps, err := st.GetPanelSettings(false); err == nil {
			return ps.AutoInspectMinutes
		}
		return 0
	}
	deployMod.RemoteSync = deployRemoteSync(st)

	wbStore, err := st.WorkbenchStore()
	if err != nil {
		log.Fatalf("init workbench store wrapper: %v", err)
	}
	// Modules implement host.Registrar: the App hands them the bus, broker, AI, tokens, proxy
	// routing, blob channels and host capabilities, and they reach each other only through
	// capabilities, events and extension points. Main keeps the host-owned stores they are built on.
	warningsMod := warnings.NewWithStore(st.WarningsStore())
	scheduleMod := schedule.New(wbStore, nil, nil)
	// Schedule reminders also go out as Web Push to subscribed phones (needs HTTPS in the browser).
	pushMod := push.New(wbStore, nil, push.Subject(os.Getenv("DASHBORD_ALLOWED_HOSTS")))
	notesMod := notes.NewWithStore(st.NotesStore(), filepath.Join(cfg.DataDir, "notes-assets"))
	aiSvc := ai.New(st)
	aianthropic.Register(aiSvc) // Claude via the official SDK (separate kernel sub-module)
	aiSvc.ProxyResolver = integSet.ProxyResolver
	rssMod := rss.NewWithStore(st.RSSStore())

	hotMod := hot.NewWithStore(st.HotStore())
	// Multi-device sync engine: its bucket also carries 收藏 / 书架 file bodies (blob channels).
	syncMod := syncer.New(st, cfg.DataDir)
	syncMod.Events = bus
	collectMod := collectmod.NewWithStore(st.CollectStore(), cfg.DataDir)
	collectMod.WriteExtensionZip = extension.WriteZip
	// 书架 (local books) lives in 阅读: its lifecycle follows the rss feature (module.FeatureBinder).
	booksMod := booksmod.NewWithStore(st.BooksStore(), cfg.DataDir)
	assetsMod := assetsmod.NewWithStore(st.AssetsStore(), cfg.DataDir)
	practiceMod := practice.NewWithStore(st.PracticeStore(), cfg.DataDir)
	codelabMod := codelab.NewWithStore(st.CodelabStore(), cfg.DataDir)
	devtoolsMod := devtools.NewWithStore(st.DevtoolsStore())
	githubMod := githubmod.NewWithStore(st.GitHubStore())
	// frp runs and lists its local frpc unit through 本机服务's capabilities (localsvc.*).
	frpMod := frpmod.NewWithStore(st.FrpStore(), localRunner, nil, deployRecs, cfg.DataDir)
	marketMod := market.NewWithStore(st.MarketStore(), nil)
	projectsMod := projects.NewWithStore(st.ProjectsStore())
	bus.Tap(func(ev events.Event) {
		if ev.Type == events.TypePreferencesChanged {
			if ps, err := st.GetPanelSettings(false); err == nil {
				projectsMod.SetRepoRefreshMinutes(ps.RepoRefreshMinutes)
			}
		}
	})
	// Frontend JS plugins: package hosting, permissions and the plugin host API.
	// Structured records + blobs (ctx.collection / ctx.blobs / plugin ctx.db) are the kernel's;
	// blobs travel on the flagship sync engine's module_data channel.
	modData := wbmoduledata.New(wbStore, cfg.DataDir)
	modData.Blobs = syncMod
	modData.Events = bus
	pluginsMod := plugins.New(st.Plugins(), filepath.Join(cfg.DataDir, "plugins"))
	pluginsMod.HostVersion = version
	pluginsMod.Events = bus
	pluginsMod.ProxyResolver = integSet.ProxyResolver
	pluginsMod.AI = aiSvc
	pluginsMod.Broker = capBroker
	pluginHost := pluginhost.Register(pluginsMod, st)
	pluginHost.Notes = notesMod
	pluginHost.Blobs = modData
	pluginsMod.Start()

	// Dynamic external connectors: programs that serve their own ESM UI.
	wbconnectors.Brand = "dashbord"
	extConns := wbconnectors.New(connectorStore(st), bus)
	extConns.Host = pluginsMod
	extConns.PrivateNetAllowed = func() bool { return caps.Available(features.CapPrivateNet) }
	extConns.Probe = integrations.RuntimeProbe(localMod)
	extConns.Control = integrations.ServiceController(localMod)
	extConns.Gen = &wbconnectors.ServiceGen{Runner: cmdRunner{localRunner}, Euid: -1, Uid: -1}
	extConns.LocalServicesAllowed = func() bool { return caps.Available(features.CapLocalServices) }
	extConns.Releases = pluginsMod
	extConns.ToolsDir = filepath.Join(cfg.DataDir, "tools")
	extConns.DataDir = cfg.DataDir // managed connectors: run/ (sockets), logs/connectors/, connectors-data/
	extConns.InstallAllowed = func() bool { return caps.Available(features.CapLocalInstall) }
	extConns.Start()

	homeBuiltins := []module.Module{projectsMod, deployMod, localMod, frpMod, scheduleMod, notesMod, rssMod, marketMod, hotMod, practiceMod, codelabMod, devtoolsMod, githubMod, collectMod, assetsMod}
	work := newHome(st, connectors, homeBuiltins...)
	trendingMod := trending.New()
	weeklyMod := weekly.New(st, homeBuiltins...)
	work.FeatureEnabled = func(id string) bool {
		if id == "local" {
			// 本机服务 block: hidden with its module, and on hosts where the capability is unavailable.
			return featReg.Enabled("projects") && caps.Available(features.CapLocalServices)
		}
		return featReg.Enabled(id)
	}
	weeklyMod.FeatureEnabled = work.BlockEnabled
	work.AssembleHome(homeSystemBlocks(), warningsMod, booksMod, weeklyMod, trendingMod)
	featReg.OnChange = func(_ string, _ bool) { work.Invalidate() }
	work.DynamicBlocks = func() []string { return append(pluginsMod.VisibleWidgets(), extConns.VisibleWidgets()...) }
	work.DynamicPages = func() []string { return append(pluginsMod.VisiblePages(), extConns.VisiblePages()...) }
	hub := wbactivity.New(st, bus)
	hub.Persist = events.Persisted
	hub.Decorate = events.DecorateActivity
	hub.OnChange = work.Invalidate
	hub.Start() // module lifecycles stay with main (apphost runs the App WithHostLifecycle)

	builtins := []module.Module{warningsMod, projectsMod, deployMod, localMod, scheduleMod, notesMod, rssMod, marketMod, hotMod, practiceMod, codelabMod, devtoolsMod, githubMod, collectMod, assetsMod, booksMod, frpMod}
	srv := apphost.New(st, append(append([]module.Module{featReg, capBroker}, builtins...),
		tailscaleInteg.ControlPlaneModule(), aiSvc, connectors, work, weeklyMod, trendingMod, hub, syncMod,
		pluginsMod, extConns, pushMod, autostart.New(localRunner, cfg.DataDir))...)
	srv.Features = featReg
	srv.Capabilities = caps
	srv.Bus = bus
	srv.ModuleData = modData
	srv.Profile = cfg.Profile
	srv.RequireAuth = cfg.RequireAuth()
	srv.AllowExec = cfg.AllowExec
	srv.TrustedProxies = apphost.ParseTrustedProxies(trustedProxies(cfg))
	srv.AppID, srv.AppName = config.EffectiveAppID(), config.EffectiveAppName()
	srv.Version, srv.DataDir, srv.ConsoleAddr = version, cfg.DataDir, panelConsoleAddr
	srv.ListenAddr = cfg.ListenAddr
	srv.ProxyResolver = integSet.ProxyResolver
	srv.BlobChannels, srv.DeviceInfo = syncMod, deviceInfo(st)
	srv.EventsToken = eventsToken
	srv.StartupLog = func(tok string) {
		if tok != "" {
			log.Printf("面板尚未设置访问口令。请用以下初始化令牌登录，然后在「设置 › 通用」中设置访问口令：%s", tok)
		}
		log.Printf("%s %s 已启动 -> http://%s (数据目录: %s, 数据库: %s, 运行画像: %s)", config.EffectiveAppName(), version, cfg.ListenAddr, cfg.DataDir, cfg.DBPath, cfg.Profile)
		if cfg.IsServer() && !cfg.AllowExec {
			log.Printf("服务器模式：本机服务、脚本运行、文件浏览等高危能力已关闭（DASHBORD_ALLOW_EXEC=1 可开启）")
		}
	}
	defer srv.Close()
	app, err := srv.App()
	if errors.Is(err, wbstore.ErrModuleSchemaTooNew) {
		// A module's tables were migrated by a newer Dashbord: same exit as a too-new dashbord.db.
		log.Printf("init panel host: %v", err)
		os.Exit(datadir.ExitSchemaTooNew)
	}
	if err != nil {
		log.Fatalf("init panel host: %v", err)
	}
	appRef.Store(app)
	// 本机服务 and the connector manager (which probes it) start only once registration ran the
	// module migrations.
	localMod.Start()
	connectors.Start()
	// Building the App registered every module (host.Registrar modules got their platform services
	// and published their capabilities); only now wire what the registrations declared and start
	// background work that may call across modules.
	bindFeatures(app, featReg, builtins, localMod)
	featReg.Bind("projects", deployMod) // 部署 follows 项目 without gating its own APIs (frp, 本机服务)
	for _, sm := range app.SyncModules() {
		syncMod.RegisterModule(sm.Adapter, sm.Meta, sm.Refresh)
	}
	registerHostSync(syncMod, st, wbStore, proxydInteg, tailscaleInteg, extConns, app.PrefSpecs())
	featReg.StartEnabled()
	weeklyMod.StartWeeklyScheduler()
	syncMod.Start()
	startConsoleProxy(ctx, srv, cfg.ListenAddr, proxydInteg, connectors)
	// The App serves the panel until ctx is cancelled (graceful shutdown ends event streams first).
	if err := srv.Run(ctx); err != nil {
		log.Fatalf("server error: %v", err)
	}
}

// bindFeatures binds every module with a Start/Stop lifecycle to the feature switch it is gated by
// (its own ID, or the parent a module.FeatureBinder names). skip lists modules main starts itself.
func bindFeatures(app *workbench.App, reg *features.Registry, mods []module.Module, skip ...module.Module) {
next:
	for _, m := range mods {
		for _, s := range skip {
			if m == s {
				continue next
			}
		}
		lc, ok := m.(module.Lifecycle)
		if f := app.FeatureOf(m.ID()); ok && reg.Has(f) {
			reg.Bind(f, lc)
		}
	}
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
	e.Register(syncadapters.NewPluginsAdapter(st))
	e.Register(wbsyncer.NewRecordsAdapter(wb))
	e.Register(syncadapters.NewConnectorsAdapter(st).WithDataBridge(conns))
}
