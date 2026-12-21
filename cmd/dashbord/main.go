package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"dashbord/internal/activity"
	"dashbord/internal/ai"
	"dashbord/internal/autostart"
	"dashbord/internal/broker"
	"dashbord/internal/cmdkit"
	"dashbord/internal/config"
	"dashbord/internal/connector"
	"dashbord/internal/core"
	"dashbord/internal/crypto"
	"dashbord/internal/datadir"
	"dashbord/internal/deployer"
	"dashbord/internal/events"
	"dashbord/internal/extconn"
	"dashbord/internal/features"
	"dashbord/internal/integrations"
	"dashbord/internal/integrations/proxyd"
	"dashbord/internal/integrations/tailscale"
	"dashbord/internal/moduledata"
	assetsmod "dashbord/internal/modules/assets"
	booksmod "dashbord/internal/modules/books"
	"dashbord/internal/modules/codelab"
	collectmod "dashbord/internal/modules/collect"
	"dashbord/internal/modules/deploy"
	"dashbord/internal/modules/devtools"
	frpmod "dashbord/internal/modules/frp"
	githubmod "dashbord/internal/modules/github"
	"dashbord/internal/modules/hot"
	"dashbord/internal/modules/localsvc"
	"dashbord/internal/modules/market"
	"dashbord/internal/modules/notes"
	"dashbord/internal/modules/practice"
	"dashbord/internal/modules/projects"
	"dashbord/internal/modules/push"
	"dashbord/internal/modules/rss"
	"dashbord/internal/objstore"
	"dashbord/internal/plugins"
	"dashbord/internal/sshkit"
	"dashbord/internal/store"
	"dashbord/internal/syncer"
	syncadapters "dashbord/internal/syncer/adapters"
	"dashbord/internal/warnings"
	"dashbord/internal/workspace"

	"github.com/tp-life/dashbord/modules/schedule"
	wbevents "github.com/tp-life/dashbord/pkg/workbench/events"
)

// version is stamped at build time: -ldflags "-X main.version=v1.2.3".
var version = "dev"

// defaultHomeCatalog aggregates DefaultSystemBlocks() and every builtin module's declarative
// HomeBlocks() so neither main.go nor HomeModule.tsx needs a duplicated manual list.
var (
	defaultHomeCatalog = workspace.CollectHomeCatalog(
		workspace.DefaultSystemBlocks(),
		(*warnings.Module)(nil),
		(*projects.Module)(nil),
		(*deploy.Server)(nil),
		(*localsvc.Module)(nil),
		(*frpmod.Module)(nil),
		(*schedule.Module)(nil),
		(*notes.Module)(nil),
		(*rss.Module)(nil),
		(*booksmod.Module)(nil),
		(*market.Module)(nil),
		(*hot.Module)(nil),
		(*practice.Module)(nil),
		(*codelab.Module)(nil),
		(*devtools.Module)(nil),
		(*githubmod.Module)(nil),
		(*collectmod.Module)(nil),
		(*assetsmod.Module)(nil),
	)
	defaultHomeOrder    = defaultHomeCatalog.Order
	defaultHomeSide     = defaultHomeCatalog.DefaultSide
	defaultBlockFeature = defaultHomeCatalog.BlockFeature
)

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
	dirLock, holder, err := datadir.Acquire(cfg.DataDir, datadir.Holder{PID: os.Getpid(), Addr: cfg.ListenAddr, ConsoleAddr: panelConsoleAddr, Version: version})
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

	var cipher *crypto.Cipher
	if *masterKeyFD >= 0 {
		key, err := readSecretFD(*masterKeyFD, 32)
		if err == nil {
			cipher, err = crypto.FromKey(key)
			clear(key)
		}
		if err != nil {
			log.Fatalf("init master key from fd %d: %v", *masterKeyFD, err)
		}
	} else if cipher, err = crypto.LoadOrCreate(cfg.KeyPath); err != nil {
		log.Fatalf("init master key: %v", err)
	}
	var eventsToken string
	if *eventsTokenFD >= 0 {
		tok, err := readSecretFD(*eventsTokenFD, 256)
		if err != nil {
			log.Fatalf("read events token from fd %d: %v", *eventsTokenFD, err)
		}
		eventsToken = strings.TrimSpace(string(tok))
		clear(tok)
	}

	st, err := store.Open(cfg.DBPath, cipher)
	if errors.Is(err, store.ErrSchemaTooNew) {
		log.Printf("open database: %v", err)
		os.Exit(datadir.ExitSchemaTooNew)
	}
	if err != nil {
		log.Fatalf("open database: %v", err)
	}
	defer st.Close()
	if err := st.SyncLegacyModuleSchemaBaseline(); err != nil {
		log.Printf("[store] 初始化模块 schema 版本基线失败: %v", err)
	}

	caps := newCapabilities(cfg)
	depEngine := &deployer.Engine{
		Store:        st,
		ArtifactsDir: cfg.ArtifactsDir,
		BuildGuard:   func() error { return caps.Check(features.CapLocalBuild) },
	}
	practice.RunGuard = func() error { return caps.Check(features.CapCodeRunner) }
	localMod, err := localsvc.New(st, filepath.Join(cfg.DataDir, "local"))
	if err != nil {
		log.Fatalf("init local services module: %v", err)
	}
	// The event bus links modules (integrations, activity feed); create it before anything publishes.
	bus := events.New()
	featReg := features.New(st, bus)
	capBroker := broker.New(
		func(id string) bool {
			if id == "books" {
				return featReg.Enabled("rss")
			}
			return featReg.Enabled(id)
		},
		func() bool { return !cfg.IsServer() || cfg.AllowExec },
		caps.Check,
	)
	localMod.Events = bus
	localMod.Start()

	// External tools (plan B): separate processes integrated through their API or CLI.
	localRunner := cmdkit.NewExecRunner(st.LocalSudoPassword)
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
	connectors.Start()

	deployMod := deploy.NewServer(st, depEngine)
	deployMod.SetEvents(bus)
	deployMod.TailnetKey = tailscaleInteg.CreatePreauthKey

	warningsMod := warnings.New(st)
	warningsMod.Events = bus
	deployMod.RegisterCapabilities(capBroker)
	warningsMod.RegisterCapabilities(capBroker)

	wbStore, err := st.WorkbenchStore()
	if err != nil {
		log.Fatalf("init workbench store wrapper: %v", err)
	}
	wbBus := wbevents.New()
	wbBus.Tap(func(ev wbevents.Event) {
		var link *events.Link
		if ev.Link != nil {
			link = &events.Link{Module: ev.Link.Module, Tab: ev.Link.Tab, Ref: ev.Link.Ref}
		}
		bus.Publish(events.Event{
			Type:     ev.Type,
			Source:   ev.Source,
			Summary:  ev.Summary,
			Detail:   ev.Detail,
			Severity: ev.Severity,
			Link:     link,
			At:       ev.At,
		})
	})
	scheduleMod := schedule.New(wbStore, wbBus, capBroker.Broker)
	// Schedule reminders also go out as Web Push to subscribed phones (needs HTTPS in the browser).
	pushMod := push.New(st, bus, push.Subject(os.Getenv("DASHBORD_ALLOWED_HOSTS")))
	notesMod := notes.New(st, filepath.Join(cfg.DataDir, "notes-assets"))
	notesMod.Events = bus
	notesMod.Calendar = noteCalendar{cal: capBroker.ScheduleCalendarFor("notes", func() *time.Location { return scheduleMod.Loc })}
	warnAdapter := capBroker.WarningSourceFor("notes")
	notesMod.Warnings = warnAdapter
	notesMod.OnPurged = func(noteID string) { warnAdapter.DetachNote(noteID, true) }
	notesMod.RegisterCapabilities(capBroker)
	notesMod.IsEnabled = func() bool { return featReg.Enabled("notes") }
	notesMod.PublicOnly = func() bool { return !caps.Available(features.CapPrivateNet) }

	aiSvc := ai.New(st)
	aiSvc.ProxyResolver = integSet.ProxyResolver
	notesMod.AI = aiSvc
	scheduleMod.AI = scheduleAIAdapter{svc: aiSvc}
	scheduleMod.NoteDecryptor = func(noteID string, lock *schedule.NoteLockPayload, password string) (string, error) {
		if lock == nil {
			return "", errors.New("missing note lock")
		}
		return notes.DecryptNoteLock(noteID, &store.NoteLock{
			Salt:   lock.Salt,
			Iter:   lock.Iter,
			Sealed: lock.Sealed,
		}, password)
	}
	scheduleMod.ExcludedNotesFn = st.ListAIExcludedNoteIDs
	scheduleMod.FeatureEnabled = featReg.Enabled
	rssMod := rss.New(st)
	rssMod.Events = bus
	rssMod.AI = aiSvc
	rssMod.Notes = capBroker.NoteSinkFor("rss")
	rssMod.ProxyResolver = integSet.ProxyResolver
	rssMod.PublicOnly = func() bool { return !caps.Available(features.CapPrivateNet) }
	rssMod.RegisterCapabilities(capBroker)

	hotMod := hot.New(st)
	hotMod.Events = bus
	hotMod.AI = aiSvc
	hotMod.Notes = capBroker.NoteSinkFor("hot")
	hotMod.Todos = capBroker.TodoSinkFor("hot")
	hotMod.Pages = capBroker.PageToolsFor("hot")
	hotMod.ProxyResolver = integSet.ProxyResolver
	hotMod.RegisterCapabilities(capBroker)

	// Multi-device sync engine; constructed early so modules (收藏 file content) can reach its bucket.
	syncMod := syncer.New(st, cfg.DataDir)
	syncMod.Events = bus

	// 收藏: links / excerpts / media / files; file content optionally synced through the sync bucket.
	collectMod := collectmod.New(st, cfg.DataDir)
	collectMod.Events = bus
	collectMod.Notes = capBroker.NoteSinkFor("collect")
	collectMod.Pages = capBroker.PageToolsFor("collect")
	collectMod.Blobs = syncMod
	collectMod.AI = aiSvc
	collectMod.RegisterCapabilities(capBroker)
	rssMod.CollectFiles = capBroker.CollectFilesFor("rss")
	collectMod.PublicOnly = func() bool { return !caps.Available(features.CapPrivateNet) }
	collectMod.DeviceName = func() string {
		if c, err := st.GetSyncSettings(); err == nil && c.DeviceName != "" {
			return c.DeviceName
		}
		h, _ := os.Hostname()
		return h
	}
	notesMod.Collect = capBroker.CollectSourceFor("notes")
	// 书架 (local books) lives in 阅读: its lifecycle follows the rss feature (bound below).
	booksMod := booksmod.New(st, cfg.DataDir)
	booksMod.Events = bus
	booksMod.Blobs = syncMod
	booksMod.Notes = capBroker.NoteSinkFor("books")
	booksMod.Collect = capBroker.CollectFilesFor("books")
	booksMod.AI = aiSvc
	booksMod.ClientFor = capBroker.PageToolsFor("books").ClientFor
	booksMod.PublicOnly = func() bool { return !caps.Available(features.CapPrivateNet) }
	booksMod.LocalFS = func() bool { return caps.Available(features.CapFileBrowser) }
	booksMod.RegisterCapabilities(capBroker)

	// 素材中心: multi-OSS & local volume creative asset library.
	assetsMod := assetsmod.New(st, cfg.DataDir)
	assetsMod.Events = bus
	assetsMod.AI = aiSvc
	assetsMod.Collect = capBroker.CollectFilesFor("assets")
	assetsMod.LocalAllowed = func() bool { return caps.Available(features.CapLocalServices) }
	assetsMod.RegisterCapabilities(capBroker)

	practiceMod := practice.New(st, bus, aiSvc, capBroker.NoteSinkFor("practice"), cfg.DataDir)
	practiceMod.RegisterCapabilities(capBroker)
	scheduleMod.Practice = practiceMod
	codelabMod := codelab.New(st, bus, aiSvc, capBroker.NoteSinkFor("codelab"), cfg.DataDir)
	codelabMod.LocalAllowed = func() bool { return caps.Available(features.CapFileBrowser) }
	codelabMod.RegisterCapabilities(capBroker)
	devtoolsMod := devtools.New(st, bus, aiSvc)
	devtoolsMod.PublicOnly = func() bool { return !caps.Available(features.CapPrivateNet) }
	devtoolsMod.ProxyResolver = integSet.ProxyResolver
	devtoolsMod.RegisterCapabilities(capBroker)
	githubMod := githubmod.New(st, bus, aiSvc)
	githubMod.RegisterCapabilities(capBroker)

	frpMod := frpmod.New(st, localRunner, localMod, cfg.DataDir)
	frpMod.Bus = bus
	frpMod.LocalAllowed = func() error { return caps.Check(features.CapLocalFrpc) }
	frpMod.EnsureCaddy = capBroker.EnsureCaddyFor("frp")
	frpMod.UpsertWildcardDNS = capBroker.UpsertWildcardDNSFor("frp")

	// 行情: crypto exchanges are reached through proxyd's mixed port whenever proxyd is connected.
	marketMod := market.New(st, integSet.ProxyResolver)
	marketMod.Events = bus
	marketMod.AI = aiSvc
	marketMod.Notes = capBroker.NoteSinkFor("market")
	marketMod.RegisterCapabilities(capBroker)
	notesMod.Market = noteMarket{snap: capBroker.MarketSnapshotFor("notes")}
	bus.Tap(func(ev events.Event) {
		if cs, ok := ev.Data.(events.ConnectorStatus); ok && ev.Type == events.TypeConnectorStatus && cs.ID == proxyd.ID {
			marketMod.OnProxyChange()
		}
	})

	projectsMod := projects.New(st)
	projectsMod.Events = bus
	projectsMod.AI = aiSvc
	projectsMod.ProxyResolver = integSet.ProxyResolver
	projectsMod.RegisterCapabilities(capBroker)
	projDetect := capBroker.DetectProjectFor("projects")
	projectsMod.Detect = projDetect.DetectDir
	projectsMod.DetectPath = func(p string) (projects.LocalDetectInfo, error) {
		d, err := projDetect.DetectPath(p)
		if err != nil {
			return projects.LocalDetectInfo{}, err
		}
		return projects.LocalDetectInfo{
			Name:                d.Name,
			Slug:                d.Slug,
			ServiceType:         d.ServiceType,
			Framework:           d.Framework,
			BuildCommand:        d.BuildCommand,
			ArtifactMappings:    d.ArtifactMappings,
			DefaultExecStart:    d.DefaultExecStart,
			PostExtractCmd:      d.PostExtractCmd,
			DefaultRemoteDir:    d.DefaultRemoteDir,
			DefaultDockerConfig: d.DefaultDockerConfig,
		}, nil
	}
	// Frontend JS plugins: package hosting, permissions and the plugin host API.
	modData := moduledata.New(st, cfg.DataDir, syncMod, bus)
	pluginsMod := plugins.New(st, filepath.Join(cfg.DataDir, "plugins"))
	pluginsMod.HostVersion = version
	pluginsMod.Events = bus
	pluginsMod.ProxyResolver = integSet.ProxyResolver
	pluginsMod.Notes = notesMod
	pluginsMod.AI = aiSvc
	pluginsMod.Broker = capBroker
	pluginsMod.Blobs = modData
	pluginsMod.Start()

	// Dynamic external connectors: programs that serve their own ESM UI.
	extConns := extconn.New(st, bus)
	extConns.Host = pluginsMod
	extConns.PrivateNetAllowed = func() bool { return caps.Available(features.CapPrivateNet) }
	extConns.Probe = integrations.RuntimeProbe(localMod)
	extConns.Control = integrations.ServiceController(localMod)
	extConns.Gen = &extconn.ServiceGen{Runner: localRunner, Euid: -1, Uid: -1}
	extConns.LocalServicesAllowed = func() bool { return caps.Available(features.CapLocalServices) }
	extConns.Releases = pluginsMod
	extConns.ToolsDir = filepath.Join(cfg.DataDir, "tools")
	extConns.InstallAllowed = func() bool { return caps.Available(features.CapLocalInstall) }
	extConns.Start()

	// Project tasks and milestones (and plugin items) appear on the calendar; set before the reminder loop starts.
	scheduleMod.External = schedule.Sources{
		schedule.GatedSource{ModuleID: "projects", Enabled: featReg.Enabled, Source: projectsMod.CalendarSource()},
		schedule.GatedSource{ModuleID: "market", Enabled: featReg.Enabled, Source: marketMod.CalendarSource()},
		schedule.GatedSource{ModuleID: "practice", Enabled: featReg.Enabled, Source: practiceMod.CalendarSource()},
		pluginsMod.CalendarSource(),
	}

	// Bind per-device feature lifecycles and start only currently enabled modules.
	featReg.Bind("projects", projectsMod)
	featReg.Bind("projects", deployMod)
	featReg.Bind("schedule", scheduleMod)
	featReg.Bind("notes", notesMod)
	featReg.Bind("rss", rssMod)
	featReg.Bind("rss", booksMod)
	featReg.Bind("market", marketMod)
	featReg.Bind("hot", hotMod)
	featReg.Bind("github", githubMod)
	featReg.Bind("collect", collectMod)
	featReg.Bind("assets", assetsMod)
	featReg.StartEnabled()

	work := workspace.New(st, connectors, projectsMod, deployMod, localMod, frpMod, scheduleMod, notesMod, rssMod, marketMod, hotMod, practiceMod, codelabMod, devtoolsMod, githubMod, collectMod, assetsMod)
	work.ProxyResolver = integSet.ProxyResolver
	work.FeatureEnabled = func(id string) bool {
		if id == "local" {
			// 本机服务 block: hidden with its module, and on hosts where the capability is unavailable.
			return featReg.Enabled("projects") && caps.Available(features.CapLocalServices)
		}
		return featReg.Enabled(id)
	}
	work.AI = aiSvc
	work.WeeklyNotes = capBroker.NoteSinkFor("workspace")
	work.AssembleHome(workspace.DefaultSystemBlocks(), warningsMod, booksMod)
	featReg.OnChange = func(_ string, _ bool) { work.Invalidate() }
	work.PluginWidgets = func() []string { return append(pluginsMod.VisibleWidgets(), extConns.VisibleWidgets()...) }
	work.PluginPages = func() []string { return append(pluginsMod.VisiblePages(), extConns.VisiblePages()...) }
	work.StartWeeklyScheduler()
	hub := activity.New(st, bus)
	hub.OnChange = work.Invalidate
	hub.Start()

	// Multi-device selective sync & encrypted R2 backup engine (independent of notes.image_store).
	notesAdapter := syncadapters.NewNotesAdapter(st)
	notesAdapter.OnNotePurged = func(noteID string) { warnAdapter.DetachNote(noteID, false) }
	syncMod.Register(notesAdapter)
	syncMod.Register(scheduleMod.SyncAdapter())
	syncMod.Register(syncadapters.NewProjectsAdapter(st))
	syncMod.Register(syncadapters.NewRSSAdapter(st))
	syncMod.Register(syncadapters.NewMarketAdapter(st))
	syncMod.Register(syncadapters.NewHostsAdapter(st))
	proxydSync := syncadapters.NewProxydAdapter(st, proxydInteg)
	syncMod.Register(proxydSync)
	syncMod.ProxydPendingFn = proxydSync.PendingPreview
	syncMod.ProxydApplyFn = proxydSync.ApplyPending
	syncMod.ProxydDismissFn = proxydSync.DismissPending
	syncMod.Register(syncadapters.NewTailscaleAdapter(st))
	syncMod.OnTailscaleSynced = tailscaleInteg.ReloadFromStore
	syncMod.Register(syncadapters.NewFrpAdapter(st))
	syncMod.Register(syncadapters.NewPreferencesAdapter(st))
	syncMod.Register(syncadapters.NewPluginsAdapter(st))
	syncMod.Register(syncadapters.NewModuleDataAdapter(st))
	syncMod.Register(syncadapters.NewWarningsAdapter(st))
	syncMod.Register(syncadapters.NewHotAdapter(st))
	syncMod.Register(syncadapters.NewPracticeAdapter(st))
	syncMod.Register(syncadapters.NewCodelabAdapter(st))
	syncMod.Register(syncadapters.NewDevtoolsAdapter(st))
	syncMod.Register(syncadapters.NewConnectorsAdapter(st).WithDataBridge(extConns))
	syncMod.Register(syncadapters.NewCollectAdapter(st))
	syncMod.Register(syncadapters.NewAssetsAdapter(st))
	syncMod.Register(syncadapters.NewBooksAdapter(st))
	syncMod.Register(syncadapters.NewGitHubAdapter(st))
	syncMod.Start()

	srv := core.New(st,
		featReg,
		capBroker,
		modData,
		warningsMod,
		projectsMod,
		deployMod,
		localMod,
		scheduleMod,
		notesMod,
		rssMod,
		marketMod,
		hotMod,
		practiceMod,
		codelabMod,
		devtoolsMod,
		githubMod,
		collectMod,
		assetsMod,
		booksMod,
		frpMod,
		tailscaleInteg.ControlPlaneModule(),
		aiSvc,
		connectors,
		work,
		hub,
		syncMod,
		pluginsMod,
		extConns,
		pushMod,
		autostart.New(localRunner, cfg.DataDir),
	)
	srv.Features = featReg
	srv.Capabilities = caps
	srv.Profile = cfg.Profile
	srv.RequireAuth = cfg.RequireAuth()
	srv.TrustedProxies = core.ParseTrustedProxies(trustedProxies(cfg))
	srv.AppID, srv.AppName = config.EffectiveAppID(), config.EffectiveAppName()
	srv.Version, srv.DataDir, srv.ConsoleAddr = version, cfg.DataDir, panelConsoleAddr
	srv.EventsToken = eventsToken
	if tok := srv.PrepareSetup(); tok != "" {
		log.Printf("面板尚未设置访问口令。请用以下初始化令牌登录，然后在「设置 › 通用」中设置访问口令：%s", tok)
	}
	defer srv.Close()

	httpServer := &http.Server{
		Addr:              cfg.ListenAddr,
		Handler:           srv.Router(),
		ReadHeaderTimeout: 15 * time.Second,
	}
	// End event streams first so a graceful shutdown does not wait for long-lived SSE requests.
	httpServer.RegisterOnShutdown(func() { _ = hub.Close() })

	// Single-sign-on proxy for the full proxyd console on a sibling port (see proxyd.ConsoleProxy).
	if addr := proxydInteg.ConsoleAddr; addr != "" {
		_, panelPort, _ := net.SplitHostPort(cfg.ListenAddr)
		console := &http.Server{
			Addr: addr,
			Handler: srv.GuardSibling(func(r *http.Request) string {
				h := r.Host
				if hh, _, err := net.SplitHostPort(r.Host); err == nil {
					h = hh
				}
				return "http://" + net.JoinHostPort(h, panelPort) + "/"
			}, &proxyd.ConsoleProxy{Integration: proxydInteg, Enabled: func() bool { return connectors.Enabled(proxyd.ID) }}),
			ReadHeaderTimeout: 15 * time.Second,
		}
		go func() {
			if err := console.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
				log.Printf("proxyd 控制台单点登录代理未启动 (%s): %v", addr, err)
			}
		}()
		go func() {
			<-ctx.Done()
			_ = console.Close()
		}()
	}
	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = httpServer.Shutdown(shutdownCtx)
	}()

	log.Printf("%s %s 已启动 -> http://%s (数据目录: %s, 数据库: %s, 运行画像: %s)", config.EffectiveAppName(), version, cfg.ListenAddr, cfg.DataDir, cfg.DBPath, cfg.Profile)
	if cfg.IsServer() && !cfg.AllowExec {
		log.Printf("服务器模式：本机服务、脚本运行、文件浏览等高危能力已关闭（DASHBORD_ALLOW_EXEC=1 可开启）")
	}
	if err := httpServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatalf("server error: %v", err)
	}
}

// readSecretFD reads a secret the desktop shell wrote into an inherited pipe and closed, so it never
// appears in argv or the environment (/proc/<pid>/cmdline, /proc/<pid>/environ). At most max bytes.
func readSecretFD(fd, max int) ([]byte, error) {
	f := os.NewFile(uintptr(fd), "secret-fd")
	if f == nil {
		return nil, fmt.Errorf("invalid fd %d", fd)
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, int64(max)+1))
	if err != nil {
		return nil, err
	}
	if len(data) > max {
		clear(data)
		return nil, fmt.Errorf("secret longer than %d bytes", max)
	}
	return data, nil
}

// watchParent stops the server once the process that launched it (the desktop shell, passed as
// --parent-pid) is gone, so a crashed shell never leaves an orphaned backend behind that the next
// launch would mistake for an independent service. An orphan is re-parented, so its parent pid
// changes; comparing pids is immune to pid reuse.
func watchParent(ctx context.Context, pid int, stop context.CancelFunc) {
	t := time.NewTicker(time.Second)
	defer t.Stop()
	for {
		if os.Getppid() != pid {
			log.Printf("父进程 %d 已退出，正在关闭 %s", pid, config.EffectiveAppName())
			stop()
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// consoleAddr returns the proxyd console proxy listen address: DASHBORD_PROXYD_CONSOLE_ADDR, "off"
// to disable, or by default the panel's listen host with port 9528 (off in the server profile: a
// second plain-HTTP port would bypass the HTTPS reverse proxy in front of the panel).
func consoleAddr(cfg *config.Config) string {
	if v := strings.TrimSpace(os.Getenv("DASHBORD_PROXYD_CONSOLE_ADDR")); v != "" {
		if strings.EqualFold(v, "off") {
			return ""
		}
		return v
	}
	if cfg.IsServer() {
		return ""
	}
	host, _, err := net.SplitHostPort(cfg.ListenAddr)
	if err != nil {
		host = "127.0.0.1"
	}
	port := strings.TrimSpace(config.DefaultConsolePort)
	if port == "" {
		port = "9528"
	}
	return net.JoinHostPort(host, port)
}

// trustedProxies returns DASHBORD_TRUSTED_PROXIES, defaulting to loopback in the server profile
// (Caddy on the same host).
func trustedProxies(cfg *config.Config) string {
	if v := strings.TrimSpace(os.Getenv("DASHBORD_TRUSTED_PROXIES")); v != "" {
		return v
	}
	if cfg.IsServer() {
		return "127.0.0.1,::1"
	}
	return ""
}

// newCapabilities declares the host-bound capabilities (see features/capabilities.go). Exec-group
// capabilities are restricted in the server profile unless DASHBORD_ALLOW_EXEC=1.
func newCapabilities(cfg *config.Config) *features.Capabilities {
	caps := features.NewCapabilities(cfg.IsServer(), cfg.AllowExec)
	caps.Register(features.CapLocalServices, "本机服务", true, nil)
	caps.Register(features.CapProjectScripts, "项目脚本与本地仓库写入", true, nil)
	caps.Register(features.CapLocalBuild, "本地构建", true, nil)
	caps.Register(features.CapFileBrowser, "本机文件浏览", true, nil)
	caps.Register(features.CapCodeRunner, "代码运行", true, nil)
	caps.Register(features.CapLocalTerminal, "本机终端", true, nil)
	caps.Register(features.CapLocalInstall, "在本机安装外部工具", true, nil)
	caps.Register(features.CapPrivateNet, "访问本机与内网地址", true, nil)
	caps.Register(features.CapAutostart, "开机自启", true, nil)
	caps.Register(features.CapToolBinaries, "辅助程序路径与更新", true, nil)
	caps.Register(features.CapLocalFrpc, "本机 frpc", false, func() (features.CapStatus, string) {
		if cfg.IsServer() {
			return features.CapUnavailable, "服务器上的 frpc 只会暴露服务器自身的服务；本机 frpc 请在桌面端管理"
		}
		return features.CapAvailable, ""
	})
	return caps
}

// scheduleAIAdapter adapts flagship internal/ai.Service to standalone schedule.PlannerLLM.
type scheduleAIAdapter struct {
	svc *ai.Service
}

func (a scheduleAIAdapter) Configured() bool {
	return a.svc != nil && a.svc.Configured()
}

func (a scheduleAIAdapter) Complete(ctx context.Context, req schedule.LLMRequest) (schedule.LLMResult, error) {
	msgs := make([]ai.Message, len(req.Messages))
	for i, m := range req.Messages {
		msgs[i] = ai.Message{Role: m.Role, Content: m.Content}
	}
	res, err := a.svc.Stream(ctx, ai.Request{
		System:    req.System,
		Messages:  msgs,
		MaxTokens: req.MaxTokens,
	}, nil)
	if err != nil {
		return schedule.LLMResult{}, err
	}
	return schedule.LLMResult{Text: res.Text, Model: res.Model}, nil
}

// noteCalendar lets notes render calendar blocks and event chips from schedule via CapabilityBroker.
type noteCalendar struct {
	cal *broker.ScheduleCalendarAdapter
}

func (c noteCalendar) Range(from, to time.Time) ([]notes.CalendarItem, error) {
	occ, err := c.cal.Range(from, to)
	if err != nil {
		return nil, err
	}
	out := make([]notes.CalendarItem, len(occ))
	for i, o := range occ {
		out[i] = notes.CalendarItem{Title: o.Title, Start: o.Start, End: o.End, AllDay: o.AllDay}
	}
	return out, nil
}

func (c noteCalendar) Event(id string) (notes.CalendarItem, bool) {
	o, ok := c.cal.Event(id)
	return notes.CalendarItem{Title: o.Title, Start: o.Start, End: o.End, AllDay: o.AllDay}, ok
}

func (c noteCalendar) Location() *time.Location { return c.cal.Location() }

// noteMarket lets published notes render embedded market quote & trend cards via CapabilityBroker.
type noteMarket struct {
	snap *broker.MarketSnapshotAdapter
}

func (nm noteMarket) Snapshot(ctx context.Context, ref, period string) (notes.MarketSnapshot, error) {
	s, err := nm.snap.Snapshot(ctx, ref, period)
	if err != nil {
		return notes.MarketSnapshot{}, err
	}
	return notes.MarketSnapshot{
		Ref:       s.Ref,
		Name:      s.Name,
		Code:      s.Code,
		Exchange:  s.Exchange,
		Period:    s.Period,
		Price:     s.Price,
		Change:    s.Change,
		ChangePct: s.ChangePct,
		Time:      s.Time,
		Series:    s.Series,
		Base:      s.Base,
		UpGreen:   s.UpGreen,
	}, nil
}
