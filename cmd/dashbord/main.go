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

	"dashbord/extension"
	"dashbord/internal/activity"
	"dashbord/internal/ai"
	"dashbord/internal/autostart"
	"dashbord/internal/broker"
	"dashbord/internal/config"
	"dashbord/internal/connector"
	"dashbord/internal/core"
	"dashbord/internal/crypto"
	"dashbord/internal/datadir"
	"dashbord/internal/events"
	"dashbord/internal/extconn"
	"dashbord/internal/features"
	"dashbord/internal/integrations"
	"dashbord/internal/integrations/proxyd"
	"dashbord/internal/integrations/tailscale"
	"dashbord/internal/moduledata"
	"dashbord/internal/objstore"
	"dashbord/internal/plugins"
	"dashbord/internal/store"
	"dashbord/internal/syncer"
	syncadapters "dashbord/internal/syncer/adapters"
	"dashbord/internal/workspace"
	assetsmod "github.com/tp-life/dashbord/modules/assets"
	booksmod "github.com/tp-life/dashbord/modules/books"
	"github.com/tp-life/dashbord/modules/codelab"
	collectmod "github.com/tp-life/dashbord/modules/collect"
	"github.com/tp-life/dashbord/modules/deploy"
	"github.com/tp-life/dashbord/modules/deploy/deployer"
	frpmod "github.com/tp-life/dashbord/modules/frp"
	"github.com/tp-life/dashbord/modules/hostkit/cmdkit"
	"github.com/tp-life/dashbord/modules/hostkit/sshkit"
	"github.com/tp-life/dashbord/modules/localsvc"
	"github.com/tp-life/dashbord/modules/practice"
	"github.com/tp-life/dashbord/modules/push"
	"github.com/tp-life/dashbord/modules/rss"

	"github.com/tp-life/dashbord/modules/devtools"
	githubmod "github.com/tp-life/dashbord/modules/github"
	"github.com/tp-life/dashbord/modules/hot"
	"github.com/tp-life/dashbord/modules/market"
	"github.com/tp-life/dashbord/modules/notes"
	"github.com/tp-life/dashbord/modules/projects"
	"github.com/tp-life/dashbord/modules/schedule"
	"github.com/tp-life/dashbord/modules/warnings"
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
	// The event bus links modules (integrations, activity feed); create it before anything publishes.
	bus := events.New()
	wbBus := newWorkbenchBus(bus)
	localMod, err := localsvc.NewWithStore(st.LocalServicesStore(), filepath.Join(cfg.DataDir, "local"))
	if err != nil {
		log.Fatalf("init local services module: %v", err)
	}
	localMod.Deployments = st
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
	localMod.Events = wbBus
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
	deployMod.SetEvents(wbBus)
	deployMod.TailnetKey = tailscaleInteg.CreatePreauthKey
	deployMod.AutoInspectMinutes = func() int {
		if ps, err := st.GetPanelSettings(false); err == nil {
			return ps.AutoInspectMinutes
		}
		return 0
	}
	deployMod.RemoteSync = func(deviceName string) (*deploy.RemoteSyncConfig, error) {
		cur, err := st.GetSyncSettings()
		if err != nil {
			return nil, err
		}
		sc, err := store.ServerSyncSettings(cur, deviceName)
		if err != nil {
			return nil, err
		}
		return &deploy.RemoteSyncConfig{Bucket: sc.Bucket, Provider: sc.Provider, DeviceName: sc.DeviceName, Settings: sc}, nil
	}

	deployMod.RegisterCapabilities(capBroker.Broker)

	wbStore, err := st.WorkbenchStore()
	if err != nil {
		log.Fatalf("init workbench store wrapper: %v", err)
	}
	warningsMod := warnings.NewWithStore(st.WarningsStore())
	warningsMod.Events = wbBus
	warningsMod.RegisterCapabilities(capBroker.Broker)
	scheduleMod := schedule.New(wbStore, wbBus, capBroker.Broker)
	// Schedule reminders also go out as Web Push to subscribed phones (needs HTTPS in the browser).
	// Subscribed on the flagship bus (not wbBus) so deliveries stay in the integrations delivery log.
	pushMod := push.New(wbStore, nil, push.Subject(os.Getenv("DASHBORD_ALLOWED_HOSTS")))
	bus.Subscribe(events.TypeScheduleReminder, "webpush", func(ctx context.Context, ev events.Event) (string, error) {
		return pushMod.OnReminder(ctx, toWBEvent(ev))
	})
	notesMod := notes.NewWithStore(st.NotesStore(), filepath.Join(cfg.DataDir, "notes-assets"))
	notesMod.Events = wbBus
	notesMod.Calendar = noteCalendar{cal: capBroker.ScheduleCalendarFor("notes", func() *time.Location { return scheduleMod.Loc })}
	warnAdapter := capBroker.WarningSourceFor("notes")
	notesMod.Warnings = warnAdapter
	notesMod.OnPurged = func(noteID string) { warnAdapter.DetachNote(noteID, true) }
	notesMod.ObjectStoreFactory = func(cfg notes.ObjectStoreConfig) (notes.ObjectStoreClient, error) {
		return objstore.New(objstore.Config{
			Endpoint: cfg.Endpoint, Region: cfg.Region, Bucket: cfg.Bucket,
			AccessKey: cfg.AccessKey, SecretKey: cfg.SecretKey,
			PathStyle: cfg.PathStyle, PublicACL: cfg.PublicACL, PublicBase: cfg.PublicBase,
		})
	}
	notesMod.AssetSourceBridge = notesAssetSourceBridge{st: st}
	notesMod.HostLookup = func(hostID string) (string, error) {
		h, err := st.GetHost(hostID)
		if err != nil {
			return "", err
		}
		return h.Name, nil
	}
	notesMod.HostDial = func(ctx context.Context, hostID string) (notes.RemoteWriter, error) {
		h, err := st.GetHost(hostID)
		if err != nil {
			return nil, err
		}
		c, err := sshkit.DialContext(ctx, h, 15*time.Second)
		if err != nil {
			return nil, err
		}
		return notesSSHWriter{c}, nil
	}
	notesMod.RegisterCapabilities(capBroker.Broker)
	notesMod.IsEnabled = func() bool { return featReg.Enabled("notes") }
	notesMod.PublicOnly = func() bool { return !caps.Available(features.CapPrivateNet) }

	aiSvc := ai.New(st)
	aiSvc.ProxyResolver = integSet.ProxyResolver
	notesMod.AI = notesAIAdapter{svc: aiSvc}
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
	rssMod := rss.NewWithStore(st.RSSStore())
	rssMod.Events = wbBus
	rssMod.AI = rssAIAdapter{svc: aiSvc}
	rssMod.Notes = rssNoteSinkAdapter{sink: capBroker.NoteSinkFor("rss")}
	rssMod.CollectItems = rssCollectItemsAdapter{st: st}
	rssMod.Tokens = rssTokenVerifierAdapter{st: st}
	rssMod.ProxyResolver = integSet.ProxyResolver
	rssMod.PublicOnly = func() bool { return !caps.Available(features.CapPrivateNet) }
	rssMod.RegisterCapabilities(capBroker.Broker)

	hotMod := hot.NewWithStore(st.HotStore())
	hotMod.Events = wbBus
	hotMod.AI = hotAIAdapter{svc: aiSvc}
	hotMod.Notes = hotNoteSinkAdapter{sink: capBroker.NoteSinkFor("hot")}
	hotMod.Todos = hotTodoSinkAdapter{sink: capBroker.TodoSinkFor("hot")}
	hotMod.Pages = capBroker.PageToolsFor("hot")
	hotMod.ProxyResolver = integSet.ProxyResolver
	hotMod.RegisterCapabilities(capBroker.Broker)

	// Multi-device sync engine; constructed early so modules (收藏 file content) can reach its bucket.
	syncMod := syncer.New(st, cfg.DataDir)
	syncMod.Events = bus

	// 收藏: links / excerpts / media / files; file content optionally synced through the sync bucket.
	collectMod := collectmod.NewWithStore(st.CollectStore(), cfg.DataDir)
	collectMod.Events = wbBus
	collectMod.Notes = collectNoteSinkAdapter{sink: capBroker.NoteSinkFor("collect")}
	collectMod.Pages = capBroker.PageToolsFor("collect")
	collectMod.RSS = collectRSSBridgeAdapter{st: st}
	collectMod.Blobs = collectBlobChannelAdapter{sync: syncMod}
	collectMod.AI = collectAIAdapter{svc: aiSvc}
	collectMod.WriteExtensionZip = extension.WriteZip
	collectMod.RegisterCapabilities(capBroker.Broker)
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
	booksMod := booksmod.NewWithStore(st.BooksStore(), cfg.DataDir)
	booksMod.Events = wbBus
	booksMod.Blobs = booksBlobChannelAdapter{sync: syncMod, st: st}
	booksMod.Notes = booksNoteSinkAdapter{sink: capBroker.NoteSinkFor("books")}
	booksMod.Collect = capBroker.CollectFilesFor("books")
	booksMod.CollectItems = booksCollectItemsAdapter{st: st}
	booksMod.Chats = booksChatStoreAdapter{st: st}
	booksMod.AI = booksAIAdapter{svc: aiSvc}
	booksMod.DeviceInfo = func() (string, string) {
		cfg, _ := st.GetSyncSettings()
		return cfg.DeviceID, cfg.DeviceName
	}
	booksMod.ClientFor = capBroker.PageToolsFor("books").ClientFor
	booksMod.PublicOnly = func() bool { return !caps.Available(features.CapPrivateNet) }
	booksMod.LocalFS = func() bool { return caps.Available(features.CapFileBrowser) }
	booksMod.RegisterCapabilities(capBroker.Broker)

	// 素材中心: multi-OSS & local volume creative asset library.
	assetsMod := assetsmod.NewWithStore(st.AssetsStore(), cfg.DataDir)
	assetsMod.Events = wbBus
	assetsMod.AI = assetsAIAdapter{svc: aiSvc}
	assetsMod.Collect = capBroker.CollectFilesFor("assets")
	assetsMod.CollectItems = assetsCollectItemsAdapter{st: st}
	assetsMod.LocalAllowed = func() bool { return caps.Available(features.CapLocalServices) }
	assetsMod.RegisterCapabilities(capBroker.Broker)

	practiceMod := practice.NewWithStore(st.PracticeStore(), wbBus, practiceAIAdapter{svc: aiSvc}, practiceNoteSinkAdapter{sink: capBroker.NoteSinkFor("practice")}, cfg.DataDir)
	practiceMod.CodelabActivityTimestamps = func() []int64 {
		steps, _ := st.ListCodelabProgress("")
		out := make([]int64, len(steps))
		for i, p := range steps {
			out[i] = p.DoneAt
		}
		return out
	}
	practiceMod.RegisterCapabilities(capBroker.Broker)
	scheduleMod.Practice = practiceScheduleAdapter{m: practiceMod}
	codelabMod := codelab.NewWithStore(st.CodelabStore(), wbBus, codelabAIAdapter{svc: aiSvc}, codelabNoteSinkAdapter{sink: capBroker.NoteSinkFor("codelab")}, cfg.DataDir)
	codelabMod.Projects = codelabProjectSourceAdapter{st: st}
	codelabMod.LocalAllowed = func() bool { return caps.Available(features.CapFileBrowser) }
	codelabMod.RegisterCapabilities(capBroker.Broker)
	devtoolsMod := devtools.NewWithStore(st.DevtoolsStore())
	devtoolsMod.Events = wbBus
	devtoolsMod.PublicOnly = func() bool { return !caps.Available(features.CapPrivateNet) }
	devtoolsMod.ProxyResolver = integSet.ProxyResolver
	devtoolsMod.RegisterCapabilities(capBroker.Broker)
	githubMod := githubmod.NewWithStore(st.GitHubStore())
	githubMod.Events = wbBus
	githubMod.AI = githubAIAdapter{svc: aiSvc}
	githubMod.RegisterCapabilities(capBroker.Broker)

	frpMod := frpmod.NewWithStore(st.FrpStore(), localRunner, localMod, st, cfg.DataDir)
	frpMod.LocalRecords = st.LocalServicesStore()
	frpMod.Bus = wbBus
	frpMod.LocalAllowed = func() error { return caps.Check(features.CapLocalFrpc) }
	frpMod.EnsureCaddy = capBroker.EnsureCaddyFor("frp")
	frpMod.UpsertWildcardDNS = capBroker.UpsertWildcardDNSFor("frp")

	// 行情: crypto exchanges are reached through proxyd's mixed port whenever proxyd is connected.
	marketMod := market.NewWithStore(st.MarketStore(), integSet.ProxyResolver)
	marketMod.Events = wbBus
	marketMod.AI = marketAIAdapter{svc: aiSvc}
	marketMod.Notes = marketNoteSinkAdapter{sink: capBroker.NoteSinkFor("market")}
	marketMod.RSSSearch = func(query string, limit int) ([]market.RSSArticleSummary, error) {
		arts, err := st.ListRSSArticles(store.RSSFilter{Query: query, Limit: limit})
		if err != nil {
			return nil, err
		}
		out := make([]market.RSSArticleSummary, 0, len(arts))
		for _, a := range arts {
			out = append(out, market.RSSArticleSummary{
				ID:        a.ID,
				Title:     a.Title,
				TitleZh:   a.TitleZh,
				URL:       a.URL,
				FeedTitle: a.FeedTitle,
				Summary:   a.Summary,
				SortAt:    a.SortAt,
			})
		}
		return out, nil
	}
	marketMod.RegisterCapabilities(capBroker.Broker)
	notesMod.Market = noteMarket{snap: capBroker.MarketSnapshotFor("notes")}
	bus.Tap(func(ev events.Event) {
		if cs, ok := ev.Data.(events.ConnectorStatus); ok && ev.Type == events.TypeConnectorStatus && cs.ID == proxyd.ID {
			marketMod.OnProxyChange()
		}
	})

	projectsMod := projects.NewWithStore(st.ProjectsStore())
	projectsMod.Events = wbBus
	projectsMod.AI = projectsAIAdapter{svc: aiSvc}
	projectsMod.NoteTree = projectsNoteTreeAdapter{st: notesMod.Store()}
	projectsMod.ProxyResolver = integSet.ProxyResolver
	projectsMod.RegisterCapabilities(capBroker.Broker)
	bus.Tap(func(ev events.Event) {
		if ev.Type == events.TypePreferencesChanged {
			if ps, err := st.GetPanelSettings(false); err == nil {
				projectsMod.SetRepoRefreshMinutes(ps.RepoRefreshMinutes)
			}
		}
	})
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
		schedule.GatedSource{ModuleID: "projects", Enabled: featReg.Enabled, Source: projectsCalendarAdapter{src: projectsMod.CalendarSource()}},
		schedule.GatedSource{ModuleID: "market", Enabled: featReg.Enabled, Source: marketCalendarAdapter{src: marketMod.CalendarSource()}},
		schedule.GatedSource{ModuleID: "practice", Enabled: featReg.Enabled, Source: practiceCalendarAdapter{m: practiceMod}},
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
	notesAdapter := notes.NewNotesAdapter(notesMod.Store())
	notesAdapter.OnNotePurged = func(noteID string) { warnAdapter.DetachNote(noteID, false) }
	syncMod.Register(notesAdapter)
	syncMod.Register(scheduleMod.SyncAdapter())
	syncMod.Register(projectsMod.SyncAdapter())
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

// newWorkbenchBus creates the kernel event bus compiled modules publish on and taps every event into
// the flagship bus (activity feed, SSE stream, integration subscribers), converting task payloads.
func newWorkbenchBus(bus *events.Bus) *wbevents.Bus {
	wbBus := wbevents.New()
	wbBus.Tap(func(ev wbevents.Event) {
		var link *events.Link
		if ev.Link != nil {
			link = &events.Link{Module: ev.Link.Module, Tab: ev.Link.Tab, Ref: ev.Link.Ref}
		}
		var data any = ev.Payload
		if t, ok := ev.Payload.(wbevents.Task); ok {
			var tl *events.Link
			if t.Link != nil {
				tl = &events.Link{Module: t.Link.Module, Tab: t.Link.Tab, Ref: t.Link.Ref}
			}
			data = events.Task{
				ID: t.ID, Kind: t.Kind, Module: t.Module, Title: t.Title,
				Status: t.Status, Stage: t.Stage, Message: t.Message,
				Link: tl, StartedAt: t.StartedAt, FinishedAt: t.FinishedAt,
			}
		}
		bus.Publish(events.Event{
			Type:     ev.Type,
			Source:   ev.Source,
			Summary:  ev.Summary,
			Detail:   ev.Detail,
			Severity: ev.Severity,
			Link:     link,
			Data:     data,
			At:       ev.At,
		})
	})
	return wbBus
}

// toWBEvent converts a flagship bus event to the workbench kernel event shape (the reverse of the
// wbBus tap) for compiled modules subscribed through the flagship bus.
func toWBEvent(ev events.Event) wbevents.Event {
	var link *wbevents.Link
	if ev.Link != nil {
		link = &wbevents.Link{Module: ev.Link.Module, Tab: ev.Link.Tab, Ref: ev.Link.Ref}
	}
	return wbevents.Event{
		Type: ev.Type, Source: ev.Source, Summary: ev.Summary, Detail: ev.Detail,
		Severity: ev.Severity, Link: link, Payload: ev.Data, At: ev.At,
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

// projectsAIAdapter adapts flagship internal/ai.Service to standalone projects.LLMStreamer.
type projectsAIAdapter struct {
	svc *ai.Service
}

func (a projectsAIAdapter) Configured() bool {
	return a.svc != nil && a.svc.Configured()
}

func (a projectsAIAdapter) Stream(ctx context.Context, req projects.LLMRequest, onDelta func(string)) (projects.LLMResult, error) {
	msgs := make([]ai.Message, len(req.Messages))
	for i, m := range req.Messages {
		msgs[i] = ai.Message{Role: m.Role, Content: m.Content}
	}
	res, err := a.svc.Stream(ctx, ai.Request{
		System:    req.System,
		Messages:  msgs,
		MaxTokens: req.MaxTokens,
	}, onDelta)
	if err != nil {
		return projects.LLMResult{}, err
	}
	return projects.LLMResult{Text: res.Text, Model: res.Model}, nil
}

// projectsNoteTreeAdapter links standalone modules/projects to standalone modules/notes without
// coupling either module package to the other.
type projectsNoteTreeAdapter struct {
	st *notes.Store
}

func (a projectsNoteTreeAdapter) GetNote(id string) (*projects.NoteSummaryItem, error) {
	n, err := a.st.GetNote(id)
	if err != nil || n == nil || n.DeletedAt != nil {
		return nil, err
	}
	return &projects.NoteSummaryItem{
		ID: n.ID, ParentID: n.ParentID, Title: n.Title, Icon: n.Icon,
		Pinned: n.Pinned, SortOrder: n.SortOrder, Locked: n.Locked,
		Excerpt: n.Excerpt, UpdatedAt: n.UpdatedAt,
	}, nil
}

func (a projectsNoteTreeAdapter) ListNotes() ([]projects.NoteSummaryItem, error) {
	list, err := a.st.ListNotes("")
	if err != nil {
		return nil, err
	}
	out := make([]projects.NoteSummaryItem, 0, len(list))
	for _, n := range list {
		if n.DeletedAt != nil {
			continue
		}
		out = append(out, projects.NoteSummaryItem{
			ID: n.ID, ParentID: n.ParentID, Title: n.Title, Icon: n.Icon,
			Pinned: n.Pinned, SortOrder: n.SortOrder, Locked: n.Locked,
			Excerpt: n.Excerpt, UpdatedAt: n.UpdatedAt,
		})
	}
	return out, nil
}

// projectsCalendarAdapter bridges standalone projects.Calendar onto standalone schedule.ExternalSource.
type projectsCalendarAdapter struct {
	src *projects.Calendar
}

func (a projectsCalendarAdapter) ProjectName(id string) string {
	return a.src.ProjectName(id)
}

func (a projectsCalendarAdapter) CalendarItems(from, to time.Time) ([]schedule.ExternalItem, error) {
	items, err := a.src.CalendarItems(from, to)
	if err != nil {
		return nil, err
	}
	out := make([]schedule.ExternalItem, 0, len(items))
	for _, it := range items {
		out = append(out, schedule.ExternalItem{
			ScheduleEvent: schedule.ScheduleEvent{
				ID: it.ID, Title: it.Title, Description: it.Description,
				StartAt: it.StartAt, EndAt: it.EndAt, AllDay: it.AllDay,
				RemindMinutes: it.RemindMinutes, Repeat: schedule.RepeatNone,
				ProjectID: it.ProjectID, RemindedAt: it.RemindedAt,
			},
			Source:      it.Source,
			Ref:         it.Ref,
			ProjectName: it.ProjectName,
			Done:        it.Done,
			Link:        &wbevents.Link{Module: "projects", Tab: it.Tab, Ref: it.LinkRef},
		})
	}
	return out, nil
}

func (a projectsCalendarAdapter) SetItemReminded(it schedule.ExternalItem, occ time.Time) error {
	return a.src.SetItemReminded(it.Source, it.Ref, occ)
}

// marketAIAdapter adapts flagship internal/ai.Service to standalone market.LLMStreamer.
type marketAIAdapter struct {
	svc *ai.Service
}

func (a marketAIAdapter) Configured() bool {
	return a.svc != nil && a.svc.Configured()
}

func (a marketAIAdapter) Stream(ctx context.Context, req market.LLMRequest, onDelta func(string)) (market.LLMResult, error) {
	if a.svc == nil {
		return market.LLMResult{}, errors.New("未配置 AI 服务")
	}
	msgs := make([]ai.Message, 0, len(req.Messages))
	for _, m := range req.Messages {
		msgs = append(msgs, ai.Message{Role: m.Role, Content: m.Content})
	}
	res, err := a.svc.Stream(ctx, ai.Request{System: req.System, Messages: msgs}, onDelta)
	return market.LLMResult{Text: res.Text, Model: res.Model}, err
}

type marketNoteSinkAdapter struct {
	sink interface {
		CreateFromMarkdown(parentID, title, md string) (*store.Note, error)
	}
}

func (a marketNoteSinkAdapter) CreateFromMarkdown(parentID, title, md string) (string, error) {
	n, err := a.sink.CreateFromMarkdown(parentID, title, md)
	if err != nil {
		return "", err
	}
	if n == nil {
		return "", nil
	}
	return n.ID, nil
}

type marketCalendarAdapter struct {
	src market.CalendarProvider
}

func (a marketCalendarAdapter) ProjectName(string) string { return "" }

func (a marketCalendarAdapter) CalendarItems(from, to time.Time) ([]schedule.ExternalItem, error) {
	items, err := a.src.CalendarItems(from, to)
	if err != nil {
		return nil, err
	}
	out := make([]schedule.ExternalItem, 0, len(items))
	for _, it := range items {
		out = append(out, schedule.ExternalItem{
			ScheduleEvent: schedule.ScheduleEvent{
				ID:            it.ID,
				Title:         it.Title,
				Description:   it.Description,
				StartAt:       it.StartAt,
				EndAt:         it.EndAt,
				AllDay:        it.AllDay,
				RemindMinutes: schedule.NoReminder,
				Repeat:        schedule.RepeatNone,
			},
			Source: "market",
			Ref:    it.Ref,
			Link:   &wbevents.Link{Module: "market", Ref: it.Ref},
		})
	}
	return out, nil
}

func (a marketCalendarAdapter) SetItemReminded(schedule.ExternalItem, time.Time) error { return nil }

// hotAIAdapter adapts flagship internal/ai.Service to standalone hot.LLMStreamer.
type hotAIAdapter struct {
	svc *ai.Service
}

func (a hotAIAdapter) Configured() bool {
	return a.svc != nil && a.svc.Configured()
}

func (a hotAIAdapter) Stream(ctx context.Context, req hot.LLMRequest, onDelta func(string)) (hot.LLMResult, error) {
	if a.svc == nil {
		return hot.LLMResult{}, errors.New("未配置 AI 服务")
	}
	msgs := make([]ai.Message, 0, len(req.Messages))
	for _, m := range req.Messages {
		msgs = append(msgs, ai.Message{Role: m.Role, Content: m.Content})
	}
	res, err := a.svc.Stream(ctx, ai.Request{System: req.System, Messages: msgs}, onDelta)
	return hot.LLMResult{Text: res.Text, Model: res.Model}, err
}

type hotNoteSinkAdapter struct {
	sink interface {
		CreateFromMarkdown(parentID, title, md string) (*store.Note, error)
	}
}

func (a hotNoteSinkAdapter) CreateFromMarkdown(parentID, title, md string) (any, error) {
	return a.sink.CreateFromMarkdown(parentID, title, md)
}

type hotTodoSinkAdapter struct {
	sink interface {
		CreateTodo(title, desc string) (*store.ScheduleTodo, error)
	}
}

func (a hotTodoSinkAdapter) CreateTodo(title, desc string) (any, error) {
	return a.sink.CreateTodo(title, desc)
}

// githubAIAdapter adapts flagship internal/ai.Service to standalone github.TextSummarizer.
type githubAIAdapter struct {
	svc *ai.Service
}

func (a githubAIAdapter) Summarize(ctx context.Context, system, prompt string) (string, error) {
	if a.svc == nil {
		return "", errors.New("未配置 AI 服务")
	}
	res, err := a.svc.Stream(ctx, ai.Request{
		System:   system,
		Messages: []ai.Message{{Role: "user", Content: prompt}},
	}, nil)
	if err != nil {
		return "", err
	}
	return res.Text, nil
}

// notesAIAdapter adapts flagship internal/ai.Service to standalone notes.DiagramLLM.
type notesAIAdapter struct {
	svc *ai.Service
}

func (a notesAIAdapter) Configured() bool {
	return a.svc != nil && a.svc.Configured()
}

func (a notesAIAdapter) Complete(ctx context.Context, systemPrompt, userPrompt string) (string, string, error) {
	res, err := a.svc.Stream(ctx, ai.Request{
		System:    systemPrompt,
		Messages:  []ai.Message{{Role: "user", Content: userPrompt}},
		MaxTokens: 4096,
	}, nil)
	if err != nil {
		return "", "", err
	}
	return res.Text, res.Model, nil
}

type notesSSHWriter struct{ c *sshkit.Client }

func (w notesSSHWriter) WriteFile(ctx context.Context, p string, data []byte, mode uint32) (string, error) {
	return w.c.WriteFile(ctx, p, data, os.FileMode(mode))
}
func (w notesSSHWriter) Close() error { return w.c.Close() }

type notesAssetSourceBridge struct{ st *store.Store }

func (b notesAssetSourceBridge) GetSource(id string) (*notes.AssetSourceInfo, error) {
	src, err := b.st.GetAssetSource(id, true)
	if err != nil {
		return nil, err
	}
	return &notes.AssetSourceInfo{
		ID:           src.ID,
		Name:         src.Name,
		Kind:         src.Kind,
		ReadOnly:     src.ReadOnly,
		UploadPrefix: src.UploadPrefix,
		Config: notes.ObjectStoreConfig{
			Endpoint:   src.Endpoint,
			Region:     src.Region,
			Bucket:     src.Bucket,
			AccessKey:  src.AccessKey,
			SecretKey:  src.SecretKey,
			PathStyle:  src.PathStyle,
			PublicACL:  src.PublicACL,
			PublicBase: src.PublicBase,
		},
	}, nil
}

func (b notesAssetSourceBridge) ResolveKey(src *notes.AssetSourceInfo, customPrefix, fileName string, now time.Time) (string, error) {
	raw, err := b.st.GetAssetSource(src.ID, false)
	if err != nil {
		return "", err
	}
	tpl := strings.TrimSpace(customPrefix)
	if tpl == "" {
		tpl = strings.TrimSpace(raw.UploadPrefix)
	}
	if tpl == "" {
		tpl = "notes/{yyyy}/{mm}/"
	}
	expanded := strings.NewReplacer(
		"{yyyy}", now.Format("2006"),
		"{mm}", now.Format("01"),
		"{dd}", now.Format("02"),
	).Replace(tpl)
	expanded = strings.Trim(expanded, "/")
	if expanded != "" {
		expanded += "/"
	}
	key := store.NormalizeAssetObjectKey(expanded + fileName)
	if !raw.AllowsKey(key) {
		return "", fmt.Errorf("上传路径 %q 不在素材源「%s」的前缀白名单内，请调整笔记图床路径前缀", key, raw.Name)
	}
	return key, nil
}

func (b notesAssetSourceBridge) RegisterUpload(rec notes.AssetUploadRecord) {
	metaStatus := store.AssetMetaReady
	if rec.Kind == store.AssetKindImage && (rec.Width <= 0 || rec.Height <= 0) {
		metaStatus = store.AssetMetaPending
	}
	_, _, _ = b.st.UpsertAsset(store.Asset{
		SourceID:    rec.SourceID,
		ObjectKey:   rec.ObjectKey,
		Kind:        rec.Kind,
		Title:       rec.Title,
		Filename:    rec.Filename,
		MimeType:    rec.MimeType,
		SizeBytes:   rec.SizeBytes,
		SHA256:      rec.SHA256,
		Width:       rec.Width,
		Height:      rec.Height,
		AspectRatio: store.ClassifyAspectRatio(rec.Width, rec.Height),
		LicenseType: store.AssetLicenseOwned,
		Origin:      "notes",
		MetaStatus:  metaStatus,
	}, nil)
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

// ---------- Standalone collect module adapters ----------

type collectNoteSinkAdapter struct {
	sink *broker.NoteSinkAdapter
}

func (a collectNoteSinkAdapter) CreateFromMarkdown(parentID, title, md string) (*collectmod.CreatedNote, error) {
	n, err := a.sink.CreateFromMarkdown(parentID, title, md)
	if err != nil {
		return nil, err
	}
	return &collectmod.CreatedNote{ID: n.ID, Title: n.Title, Content: n.Content}, nil
}

type collectRSSBridgeAdapter struct {
	st *store.Store
}

func (a collectRSSBridgeAdapter) MigrateStarred() (int, error) {
	return a.st.MigrateRSSStarredToCollect()
}
func (a collectRSSBridgeAdapter) ArticleSource(articleID string) (string, error) {
	return a.st.RSSArticleCollectSource(articleID)
}
func (a collectRSSBridgeAdapter) ArticleForSource(source, rawURL, title string) (string, error) {
	return a.st.RSSArticleForCollectSource(source, rawURL, title)
}
func (a collectRSSBridgeAdapter) ArticleCollect(articleID string) (collectmod.CollectItemInput, string, error) {
	return a.st.RSSArticleCollect(articleID)
}
func (a collectRSSBridgeAdapter) ArticleExcerptCollect(articleID, content string) (collectmod.CollectItemInput, error) {
	return a.st.RSSArticleExcerptCollect(articleID, content)
}
func (a collectRSSBridgeAdapter) ClearLater(articleID string) error {
	no := false
	return a.st.SetRSSArticleFlags(articleID, nil, nil, &no)
}

type collectBlobChannelAdapter struct {
	sync *syncer.Engine
}

func (a collectBlobChannelAdapter) OpenBlobStore(ctx context.Context) (collectmod.BlobStore, error) {
	be, key, err := a.sync.BlobChannel(ctx)
	if err != nil {
		return nil, err
	}
	return collectSealedBlobStore{be: be, key: key}, nil
}

type collectSealedBlobStore struct {
	be  syncer.Backend
	key []byte
}

func (s collectSealedBlobStore) Head(ctx context.Context, key string) error {
	_, err := s.be.Head(ctx, key)
	return err
}

func (s collectSealedBlobStore) Get(ctx context.Context, key string) ([]byte, error) {
	sealed, err := s.be.Get(ctx, key)
	if errors.Is(err, syncer.ErrNotFound) {
		return nil, collectmod.ErrBlobNotFound
	}
	if err != nil {
		return nil, err
	}
	return syncer.Open(s.key, key, sealed)
}

func (s collectSealedBlobStore) Put(ctx context.Context, key string, plaintext []byte) error {
	sealed, err := syncer.Seal(s.key, key, plaintext)
	if err != nil {
		return err
	}
	return s.be.Put(ctx, key, sealed, "application/octet-stream")
}

func (s collectSealedBlobStore) Delete(ctx context.Context, key string) error {
	return s.be.Delete(ctx, key)
}

func (s collectSealedBlobStore) List(ctx context.Context, prefix string) ([]collectmod.BlobObject, error) {
	objs, err := s.be.List(ctx, prefix)
	if err != nil {
		return nil, err
	}
	out := make([]collectmod.BlobObject, len(objs))
	for i, o := range objs {
		out[i] = collectmod.BlobObject{Key: o.Key, LastModified: o.LastModified}
	}
	return out, nil
}

type collectAIAdapter struct {
	svc *ai.Service
}

func (a collectAIAdapter) Configured() bool {
	return a.svc != nil && a.svc.Configured()
}

func (a collectAIAdapter) Stream(ctx context.Context, req collectmod.LLMRequest, onDelta func(string)) (collectmod.LLMResult, error) {
	if a.svc == nil {
		return collectmod.LLMResult{}, collectmod.ErrAINotConfigured
	}
	msgs := make([]ai.Message, len(req.Messages))
	for i, m := range req.Messages {
		imgs := make([]ai.ImagePart, len(m.Images))
		for j, img := range m.Images {
			imgs[j] = ai.ImagePart{MediaType: img.MediaType, Base64Data: img.Base64Data}
		}
		msgs[i] = ai.Message{Role: m.Role, Content: m.Content, Images: imgs}
	}
	res, err := a.svc.Stream(ctx, ai.Request{System: req.System, Messages: msgs}, onDelta)
	if err != nil {
		return collectmod.LLMResult{}, err
	}
	return collectmod.LLMResult{Text: res.Text, Model: res.Model}, nil
}

// ---------- Standalone assets module adapters ----------

type assetsAIAdapter struct {
	svc *ai.Service
}

func (a assetsAIAdapter) Configured() bool {
	return a.svc != nil && a.svc.Configured()
}

func (a assetsAIAdapter) Stream(ctx context.Context, req assetsmod.LLMRequest, onDelta func(string)) (assetsmod.LLMResult, error) {
	if a.svc == nil {
		return assetsmod.LLMResult{}, assetsmod.ErrAINotConfigured
	}
	msgs := make([]ai.Message, len(req.Messages))
	for i, m := range req.Messages {
		imgs := make([]ai.ImagePart, len(m.Images))
		for j, img := range m.Images {
			imgs[j] = ai.ImagePart{MediaType: img.MediaType, Base64Data: img.Base64Data}
		}
		msgs[i] = ai.Message{Role: m.Role, Content: m.Content, Images: imgs}
	}
	res, err := a.svc.Stream(ctx, ai.Request{System: req.System, Messages: msgs, MaxTokens: req.MaxTokens}, onDelta)
	if err != nil {
		return assetsmod.LLMResult{}, err
	}
	return assetsmod.LLMResult{Text: res.Text, Model: res.Model}, nil
}

type assetsCollectItemsAdapter struct {
	st *store.Store
}

func (a assetsCollectItemsAdapter) GetCollectItem(id string) (*assetsmod.CollectItemRef, error) {
	it, err := a.st.GetCollectItem(id)
	if err != nil {
		return nil, err
	}
	ref := &assetsmod.CollectItemRef{
		ID:          it.ID,
		Title:       it.Title,
		URL:         it.URL,
		Note:        it.Note,
		SourceLabel: it.SourceLabel,
		FileSHA256:  it.FileSHA256,
	}
	if it.File != nil {
		ref.FileName = it.File.Name
		ref.FileMIME = it.File.MIME
	}
	return ref, nil
}

// ---------- Standalone practice module adapters ----------

type practiceAIAdapter struct {
	svc *ai.Service
}

func (a practiceAIAdapter) Configured() bool {
	return a.svc != nil && a.svc.Configured()
}

func (a practiceAIAdapter) Stream(ctx context.Context, req practice.LLMRequest, onDelta func(string)) (practice.LLMResult, error) {
	if a.svc == nil {
		return practice.LLMResult{}, practice.ErrAINotConfigured
	}
	msgs := make([]ai.Message, len(req.Messages))
	for i, m := range req.Messages {
		msgs[i] = ai.Message{Role: m.Role, Content: m.Content}
	}
	res, err := a.svc.Stream(ctx, ai.Request{System: req.System, Messages: msgs, MaxTokens: req.MaxTokens}, onDelta)
	if err != nil {
		return practice.LLMResult{}, err
	}
	return practice.LLMResult{Text: res.Text, Model: res.Model}, nil
}

type practiceNoteSinkAdapter struct {
	sink *broker.NoteSinkAdapter
}

func (a practiceNoteSinkAdapter) CreateFromMarkdown(parentID, title, md string) (*practice.CreatedNote, error) {
	n, err := a.sink.CreateFromMarkdown(parentID, title, md)
	if err != nil {
		return nil, err
	}
	return &practice.CreatedNote{ID: n.ID, Title: n.Title, Content: n.Content}, nil
}

type practiceScheduleAdapter struct {
	m *practice.Module
}

func (a practiceScheduleAdapter) PlannerSummary(now time.Time) schedule.PracticeSummary {
	s := a.m.PlannerSummary(now)
	out := schedule.PracticeSummary{
		CardsDue: s.CardsDue,
		Problems: make([]schedule.PracticeProblemRef, len(s.Problems)),
	}
	for i, p := range s.Problems {
		out.Problems[i] = schedule.PracticeProblemRef{Slug: p.Slug, Title: p.Title, Difficulty: p.Difficulty}
	}
	return out
}

type practiceCalendarAdapter struct {
	m *practice.Module
}

func (a practiceCalendarAdapter) CalendarItems(from, to time.Time) ([]schedule.ExternalItem, error) {
	items, err := a.m.CalendarItems(from, to)
	if err != nil {
		return nil, err
	}
	out := make([]schedule.ExternalItem, len(items))
	for i, it := range items {
		out[i] = schedule.ExternalItem{
			ScheduleEvent: schedule.ScheduleEvent{
				ID:      it.ID,
				Title:   it.Title,
				AllDay:  it.AllDay,
				StartAt: it.StartAt,
				EndAt:   it.EndAt,
				Repeat:  "none",
			},
			Source: it.Source,
			Ref:    it.Ref,
			Done:   it.Done,
			Link:   it.Link,
		}
	}
	return out, nil
}

func (a practiceCalendarAdapter) SetItemReminded(schedule.ExternalItem, time.Time) error { return nil }
func (a practiceCalendarAdapter) ProjectName(string) string                              { return "" }

// ---------- Standalone codelab module adapters ----------

type codelabAIAdapter struct {
	svc *ai.Service
}

func (a codelabAIAdapter) Configured() bool {
	return a.svc != nil && a.svc.Configured()
}

func (a codelabAIAdapter) Stream(ctx context.Context, req codelab.LLMRequest, onDelta func(string)) (codelab.LLMResult, error) {
	if a.svc == nil {
		return codelab.LLMResult{}, codelab.ErrAINotConfigured
	}
	msgs := make([]ai.Message, len(req.Messages))
	for i, m := range req.Messages {
		msgs[i] = ai.Message{Role: m.Role, Content: m.Content}
	}
	res, err := a.svc.Stream(ctx, ai.Request{System: req.System, Messages: msgs, MaxTokens: req.MaxTokens}, onDelta)
	if err != nil {
		return codelab.LLMResult{}, err
	}
	return codelab.LLMResult{Text: res.Text, Model: res.Model}, nil
}

type codelabNoteSinkAdapter struct {
	sink *broker.NoteSinkAdapter
}

func (a codelabNoteSinkAdapter) CreateFromMarkdown(parentID, title, md string) (*codelab.CreatedNote, error) {
	n, err := a.sink.CreateFromMarkdown(parentID, title, md)
	if err != nil {
		return nil, err
	}
	return &codelab.CreatedNote{ID: n.ID, Title: n.Title, Content: n.Content}, nil
}

type codelabProjectSourceAdapter struct {
	st *store.Store
}

func (a codelabProjectSourceAdapter) ListProjects() ([]codelab.ProjectRef, error) {
	ps, err := a.st.ListProjects()
	if err != nil {
		return nil, err
	}
	out := make([]codelab.ProjectRef, len(ps))
	for i, p := range ps {
		out[i] = codelab.ProjectRef{ID: p.ID, Name: p.Name, LocalDir: p.LocalDir}
	}
	return out, nil
}

func (a codelabProjectSourceAdapter) GetProject(id string) (*codelab.ProjectRef, error) {
	p, err := a.st.GetProject(id)
	if err != nil {
		return nil, err
	}
	return &codelab.ProjectRef{ID: p.ID, Name: p.Name, LocalDir: p.LocalDir}, nil
}

// ---------- Standalone books module adapters ----------

type booksAIAdapter struct {
	svc *ai.Service
}

func (a booksAIAdapter) Configured() bool {
	return a.svc != nil && a.svc.Configured()
}

func (a booksAIAdapter) Stream(ctx context.Context, req booksmod.LLMRequest, onDelta func(string)) (booksmod.LLMResult, error) {
	if a.svc == nil {
		return booksmod.LLMResult{}, booksmod.ErrAINotConfigured
	}
	msgs := make([]ai.Message, len(req.Messages))
	for i, m := range req.Messages {
		msgs[i] = ai.Message{Role: m.Role, Content: m.Content}
	}
	res, err := a.svc.Stream(ctx, ai.Request{System: req.System, Messages: msgs}, onDelta)
	if err != nil {
		return booksmod.LLMResult{}, err
	}
	return booksmod.LLMResult{Text: res.Text, Model: res.Model}, nil
}

type booksNoteSinkAdapter struct {
	sink *broker.NoteSinkAdapter
}

func (a booksNoteSinkAdapter) CreateFromMarkdownWithID(id, parentID, title, md string, overwrite bool, source string) (*booksmod.CreatedNote, error) {
	n, err := a.sink.CreateFromMarkdownWithID(id, parentID, title, md, overwrite, source)
	if err != nil {
		return nil, err
	}
	return &booksmod.CreatedNote{ID: n.ID, Title: n.Title, Content: n.Content}, nil
}

type booksCollectItemsAdapter struct {
	st *store.Store
}

func (a booksCollectItemsAdapter) GetCollectItem(id string) (*booksmod.CollectItemRef, error) {
	it, err := a.st.GetCollectItem(id)
	if err != nil {
		return nil, err
	}
	ref := &booksmod.CollectItemRef{
		ID:         it.ID,
		Title:      it.Title,
		FileSHA256: it.FileSHA256,
	}
	if it.File != nil {
		ref.FileName = it.File.Name
	}
	return ref, nil
}

type booksChatStoreAdapter struct {
	st *store.Store
}

func (a booksChatStoreAdapter) GetReadingChat(subject string) ([]booksmod.ChatTurn, error) {
	turns, err := a.st.GetReadingChat(subject)
	if err != nil {
		return nil, err
	}
	out := make([]booksmod.ChatTurn, len(turns))
	for i, t := range turns {
		out[i] = booksmod.ChatTurn{Role: t.Role, Content: t.Content, Quote: t.Quote}
	}
	return out, nil
}

func (a booksChatStoreAdapter) SaveReadingChat(subject string, turns []booksmod.ChatTurn) error {
	in := make([]store.ReadingChatTurn, len(turns))
	for i, t := range turns {
		in[i] = store.ReadingChatTurn{Role: t.Role, Content: t.Content, Quote: t.Quote}
	}
	return a.st.SaveReadingChat(subject, in)
}

type booksBlobChannelAdapter struct {
	sync *syncer.Engine
	st   *store.Store
}

func (a booksBlobChannelAdapter) OpenBooksBlobStore(ctx context.Context) (booksmod.BlobStore, error) {
	be, key, err := a.sync.ModuleBlobChannel(ctx, store.SyncModBooks)
	if err != nil {
		return nil, err
	}
	return booksSealedBlobStore{be: be, key: key, st: a.st}, nil
}

func (a booksBlobChannelAdapter) BooksChannelHint() string {
	cfg, err := a.st.GetSyncSettings()
	switch {
	case err != nil:
		return err.Error()
	case cfg.Bucket == "" || cfg.Endpoint == "":
		return "多端同步尚未配置"
	case !cfg.Enabled:
		return "多端同步未启用"
	case !cfg.Modules.Enabled(store.SyncModBooks):
		return "同步设置中未勾选「书架」"
	}
	return ""
}

type booksSealedBlobStore struct {
	be  syncer.Backend
	key []byte
	st  *store.Store
}

func (s booksSealedBlobStore) Head(ctx context.Context, key string) error {
	_, err := s.be.Head(ctx, key)
	return err
}

func (s booksSealedBlobStore) Get(ctx context.Context, key string) ([]byte, error) {
	sealed, err := s.be.Get(ctx, key)
	if errors.Is(err, syncer.ErrNotFound) {
		return nil, booksmod.ErrBlobNotFound
	}
	if err != nil {
		return nil, err
	}
	return syncer.Open(s.key, key, sealed)
}

func (s booksSealedBlobStore) Put(ctx context.Context, key string, plaintext []byte) error {
	sealed, err := syncer.Seal(s.key, key, plaintext)
	if err != nil {
		return err
	}
	return s.be.Put(ctx, key, sealed, "application/octet-stream")
}

func (s booksSealedBlobStore) Delete(ctx context.Context, key string) error {
	return s.be.Delete(ctx, key)
}

func (s booksSealedBlobStore) List(ctx context.Context, prefix string) ([]booksmod.BlobObject, error) {
	objs, err := s.be.List(ctx, prefix)
	if err != nil {
		return nil, err
	}
	out := make([]booksmod.BlobObject, len(objs))
	for i, o := range objs {
		out[i] = booksmod.BlobObject{Key: o.Key, LastModified: o.LastModified}
	}
	return out, nil
}

func (s booksSealedBlobStore) Usage(ctx context.Context) (int64, int64) {
	cfg, err := s.st.GetSyncSettings()
	if err != nil {
		return 0, 0
	}
	rep, err := syncer.ComputeUsage(ctx, s.be, cfg.QuotaMB)
	if err != nil {
		return 0, 0
	}
	return rep.TotalBytes, int64(cfg.QuotaMB) << 20
}

// ---------- Standalone rss module adapters ----------

type rssAIAdapter struct {
	svc *ai.Service
}

func (a rssAIAdapter) Configured() bool {
	return a.svc != nil && a.svc.Configured()
}

func (a rssAIAdapter) Stream(ctx context.Context, req rss.LLMRequest, onDelta func(string)) (rss.LLMResult, error) {
	if a.svc == nil {
		return rss.LLMResult{}, rss.ErrAINotConfigured
	}
	msgs := make([]ai.Message, len(req.Messages))
	for i, m := range req.Messages {
		msgs[i] = ai.Message{Role: m.Role, Content: m.Content}
	}
	res, err := a.svc.Stream(ctx, ai.Request{System: req.System, Messages: msgs, MaxTokens: req.MaxTokens}, onDelta)
	if err != nil {
		return rss.LLMResult{}, err
	}
	return rss.LLMResult{Text: res.Text, Model: res.Model}, nil
}

func (a rssAIAdapter) ASRConfigured() bool {
	return a.svc != nil && a.svc.ASRConfigured()
}

func (a rssAIAdapter) TranscribeFile(ctx context.Context, path, lang string) ([]rss.ASRSegment, string, error) {
	if a.svc == nil {
		return nil, "", rss.ErrASRNotConfigured
	}
	segs, outLang, err := a.svc.TranscribeFile(ctx, path, lang)
	if err != nil {
		if errors.Is(err, ai.ErrASRNotConfigured) {
			return nil, "", rss.ErrASRNotConfigured
		}
		return nil, "", err
	}
	out := make([]rss.ASRSegment, len(segs))
	for i, s := range segs {
		out[i] = rss.ASRSegment{Start: s.Start, End: s.End, Text: s.Text}
	}
	return out, outLang, nil
}

type rssNoteSinkAdapter struct {
	sink *broker.NoteSinkAdapter
}

func (a rssNoteSinkAdapter) CreateFromMarkdown(parentID, title, md string) (*rss.CreatedNote, error) {
	n, err := a.sink.CreateFromMarkdown(parentID, title, md)
	if err != nil {
		return nil, err
	}
	return &rss.CreatedNote{ID: n.ID, Title: n.Title, Content: n.Content}, nil
}

type rssCollectItemsAdapter struct {
	st *store.Store
}

func (a rssCollectItemsAdapter) GetCollectItem(id string) (*rss.CollectItemRef, error) {
	it, err := a.st.GetCollectItem(id)
	if err != nil {
		return nil, err
	}
	ref := &rss.CollectItemRef{
		ID:          it.ID,
		Kind:        it.Kind,
		Title:       it.Title,
		URL:         it.URL,
		SourceLabel: it.SourceLabel,
		FileSHA256:  it.FileSHA256,
		Meta:        it.Meta,
	}
	if it.File != nil {
		ref.FileName = it.File.Name
		ref.FileMIME = it.File.MIME
	}
	return ref, nil
}

type rssTokenVerifierAdapter struct {
	st *store.Store
}

func (a rssTokenVerifierAdapter) VerifyAPIToken(rawToken, scope string) error {
	_, err := a.st.VerifyAPIToken(rawToken, scope)
	if errors.Is(err, store.ErrTokenScope) {
		return rss.ErrTokenScope
	}
	return err
}
