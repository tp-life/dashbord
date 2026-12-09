package main

import (
	"context"
	"errors"
	"fmt"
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
	"dashbord/internal/cmdkit"
	"dashbord/internal/config"
	"dashbord/internal/connector"
	"dashbord/internal/core"
	"dashbord/internal/crypto"
	"dashbord/internal/deployer"
	"dashbord/internal/events"
	"dashbord/internal/features"
	"dashbord/internal/integrations"
	"dashbord/internal/integrations/proxyd"
	"dashbord/internal/integrations/tailscale"
	"dashbord/internal/modules/codelab"
	"dashbord/internal/modules/deploy"
	"dashbord/internal/modules/devtools"
	frpmod "dashbord/internal/modules/frp"
	"dashbord/internal/modules/hot"
	"dashbord/internal/modules/localsvc"
	"dashbord/internal/modules/market"
	"dashbord/internal/modules/notes"
	"dashbord/internal/modules/practice"
	"dashbord/internal/modules/projects"
	"dashbord/internal/modules/rss"
	"dashbord/internal/modules/schedule"
	"dashbord/internal/plugins"
	"dashbord/internal/sshkit"
	"dashbord/internal/store"
	"dashbord/internal/syncer"
	syncadapters "dashbord/internal/syncer/adapters"
	"dashbord/internal/warnings"
	"dashbord/internal/workspace"
)

// version is stamped at build time: -ldflags "-X main.version=v1.2.3".
var version = "dev"

var defaultHomeOrder = []string{
	"getting-started", // 开始使用清单：全部完成后前端不再渲染；隐藏状态随工作台布局（preferences）同步
	"alerts",
	"warnings",
	"weekly-review",
	"schedule",
	"notes",
	"github-trending",
	"rss",
	"hot-rising",
	"practice-today",
	"codelab-reading",
	"github-inbox",
	"market-cn",
	"market-crypto",
	"market-hk",
	"market-us",
	"projects",
	"deploy",
	"local",
	workspace.ConnectorsSlot,
	"tasks",
	"activity",
}

var defaultHomeSide = []string{"tasks", "activity"}

func main() {
	if len(os.Args) > 1 && (os.Args[1] == "--version" || os.Args[1] == "-v" || os.Args[1] == "version") {
		fmt.Println("dashbord", version)
		return
	}

	cfg, err := config.Load()
	if err != nil {
		log.Fatalf("load config: %v", err)
	}

	cipher, err := crypto.LoadOrCreate(cfg.KeyPath)
	if err != nil {
		log.Fatalf("init master key: %v", err)
	}

	st, err := store.Open(cfg.DBPath, cipher)
	if err != nil {
		log.Fatalf("open database: %v", err)
	}
	defer st.Close()

	depEngine := &deployer.Engine{
		Store:        st,
		ArtifactsDir: cfg.ArtifactsDir,
	}
	localMod, err := localsvc.New(st, filepath.Join(cfg.DataDir, "local"))
	if err != nil {
		log.Fatalf("init local services module: %v", err)
	}
	// The event bus links modules (integrations, activity feed); create it before anything publishes.
	bus := events.New()
	featReg := features.New(st, bus)
	localMod.Events = bus
	localMod.Start()

	// External tools (plan B): separate processes integrated through their API or CLI.
	localRunner := cmdkit.NewExecRunner(st.LocalSudoPassword)
	proxydInteg := proxyd.New()
	proxydInteg.Local = localRunner
	proxydInteg.ConsoleAddr = consoleAddr(cfg.ListenAddr)
	tailscaleInteg := tailscale.New(st, localRunner)
	connectors := connector.NewManager(st, bus, proxydInteg, tailscaleInteg)
	integSet := integrations.Set{Manager: connectors, Proxyd: proxydInteg, Tailscale: tailscaleInteg}
	integrations.Link(bus, integSet)
	sshkit.SetProxyResolver(integSet.ProxyResolver)
	connectors.SetRuntimeProbe(integrations.RuntimeProbe(localMod))
	connectors.SetServiceController(integrations.ServiceController(localMod))
	connectors.Start()

	deployMod := deploy.NewServer(st, depEngine)
	deployMod.SetEvents(bus)
	deployMod.TailnetKey = tailscaleInteg.CreatePreauthKey

	warningsMod := warnings.New(st)
	warningsMod.Events = bus

	scheduleMod := schedule.New(st)
	scheduleMod.Events = bus
	notesMod := notes.New(st, filepath.Join(cfg.DataDir, "notes-assets"))
	notesMod.Events = bus
	notesMod.Calendar = noteCalendar{scheduleMod}
	notesMod.Warnings = warningsMod
	notesMod.OnPurged = func(noteID string) { warningsMod.DetachNote(noteID, true) }
	notesMod.IsEnabled = func() bool { return featReg.Enabled("notes") }

	aiSvc := ai.New(st)
	aiSvc.ProxyResolver = integSet.ProxyResolver
	rssMod := rss.New(st)
	rssMod.Events = bus
	rssMod.AI = aiSvc
	rssMod.Notes = notesMod

	hotMod := hot.New(st)
	hotMod.Events = bus
	hotMod.AI = aiSvc
	hotMod.Notes = notesMod
	hotMod.ProxyResolver = integSet.ProxyResolver

	practiceMod := practice.New(st, bus, aiSvc, notesMod, cfg.DataDir)
	codelabMod := codelab.New(st, bus, aiSvc, notesMod, cfg.DataDir)
	devtoolsMod := devtools.New(st, bus, aiSvc)
	devtoolsMod.ProxyResolver = integSet.ProxyResolver

	frpMod := frpmod.New(st, localRunner, localMod, cfg.DataDir)
	frpMod.EnsureCaddy = deployMod.EnsureCaddy
	frpMod.UpsertWildcardDNS = deployMod.UpsertWildcardDNS

	// 行情: crypto exchanges are reached through proxyd's mixed port whenever proxyd is connected.
	marketMod := market.New(st, integSet.ProxyResolver)
	marketMod.Events = bus
	marketMod.AI = aiSvc
	notesMod.Market = noteMarket{marketMod}
	bus.Tap(func(ev events.Event) {
		if cs, ok := ev.Data.(events.ConnectorStatus); ok && ev.Type == events.TypeConnectorStatus && cs.ID == proxyd.ID {
			marketMod.OnProxyChange()
		}
	})

	projectsMod := projects.New(st)
	projectsMod.Events = bus
	projectsMod.ProxyResolver = integSet.ProxyResolver
	projectsMod.Detect = func(dir string) (string, string) {
		d := deploy.DetectLocalProject(dir)
		return d.ServiceType, d.BuildCommand
	}
	// Frontend JS plugins: package hosting, permissions and the plugin host API.
	pluginsMod := plugins.New(st, filepath.Join(cfg.DataDir, "plugins"))
	pluginsMod.HostVersion = version
	pluginsMod.Events = bus
	pluginsMod.ProxyResolver = integSet.ProxyResolver
	pluginsMod.Notes = notesMod
	pluginsMod.AI = aiSvc
	pluginsMod.Start()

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
	featReg.Bind("market", marketMod)
	featReg.Bind("hot", hotMod)
	featReg.Bind("devtools", devtoolsMod)
	featReg.StartEnabled()

	work := workspace.New(st, connectors, projectsMod, deployMod, localMod, scheduleMod, notesMod, rssMod, marketMod, hotMod, practiceMod, codelabMod, devtoolsMod)
	work.ProxyResolver = integSet.ProxyResolver
	work.FeatureEnabled = featReg.Enabled
	work.AI = aiSvc
	work.WeeklyNotes = notesMod
	work.BlockFeature = map[string]string{
		"deploy":          "projects",
		"local":           "projects",
		"market-cn":       "market",
		"market-crypto":   "market",
		"market-hk":       "market",
		"market-us":       "market",
		"hot-rising":      "hot",
		"practice-today":  "practice",
		"codelab-reading": "codelab",
		"github-inbox":    "devtools",
	}
	featReg.OnChange = func(_ string, _ bool) { work.Invalidate() }
	work.SetHomeOrder(defaultHomeOrder...)
	work.SetDefaultSide(defaultHomeSide...)
	work.SetLeadBlocks("getting-started")
	work.PluginWidgets = pluginsMod.VisibleWidgets
	work.PluginPages = pluginsMod.VisiblePages
	work.StartWeeklyScheduler()
	hub := activity.New(st, bus)
	hub.OnChange = work.Invalidate
	hub.Start()

	// Multi-device selective sync & encrypted R2 backup engine (independent of notes.image_store).
	syncMod := syncer.New(st, cfg.DataDir)
	syncMod.Events = bus
	notesAdapter := syncadapters.NewNotesAdapter(st)
	notesAdapter.OnNotePurged = func(noteID string) { warningsMod.DetachNote(noteID, false) }
	syncMod.Register(notesAdapter)
	syncMod.Register(syncadapters.NewScheduleAdapter(st))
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
	syncMod.Register(syncadapters.NewPreferencesAdapter(st))
	syncMod.Register(syncadapters.NewPluginsAdapter(st))
	syncMod.Register(syncadapters.NewWarningsAdapter(st))
	syncMod.Register(syncadapters.NewHotAdapter(st))
	syncMod.Register(syncadapters.NewPracticeAdapter(st))
	syncMod.Register(syncadapters.NewCodelabAdapter(st))
	syncMod.Register(syncadapters.NewDevtoolsAdapter(st))
	syncMod.Start()

	srv := core.New(st,
		featReg,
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
		frpMod,
		aiSvc,
		connectors,
		work,
		hub,
		syncMod,
		pluginsMod,
		autostart.New(localRunner, cfg.DataDir),
	)
	srv.Features = featReg
	defer srv.Close()

	httpServer := &http.Server{
		Addr:              cfg.ListenAddr,
		Handler:           srv.Router(),
		ReadHeaderTimeout: 15 * time.Second,
	}
	// End event streams first so a graceful shutdown does not wait for long-lived SSE requests.
	httpServer.RegisterOnShutdown(func() { _ = hub.Close() })

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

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

	log.Printf("Dashbord %s 已启动 -> http://%s (数据目录: %s)", version, cfg.ListenAddr, cfg.DataDir)
	if err := httpServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatalf("server error: %v", err)
	}
}

// consoleAddr returns the proxyd console proxy listen address: DASHBORD_PROXYD_CONSOLE_ADDR, "off"
// to disable, or by default the panel's listen host with port 9528.
func consoleAddr(panelListen string) string {
	if v := strings.TrimSpace(os.Getenv("DASHBORD_PROXYD_CONSOLE_ADDR")); v != "" {
		if strings.EqualFold(v, "off") {
			return ""
		}
		return v
	}
	host, _, err := net.SplitHostPort(panelListen)
	if err != nil {
		host = "127.0.0.1"
	}
	return net.JoinHostPort(host, "9528")
}

// noteCalendar lets notes render calendar blocks and event chips from the schedule.
type noteCalendar struct{ m *schedule.Module }

func (c noteCalendar) Range(from, to time.Time) ([]notes.CalendarItem, error) {
	occ, err := c.m.Occurrences(from, to)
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
	o, ok := c.m.NextOccurrence(id)
	return notes.CalendarItem{Title: o.Title, Start: o.Start, End: o.End, AllDay: o.AllDay}, ok
}

func (c noteCalendar) Location() *time.Location { return c.m.Loc }

// noteMarket lets published notes render embedded market quote & trend cards.
type noteMarket struct{ m *market.Module }

func (nm noteMarket) Snapshot(ctx context.Context, ref, period string) (notes.MarketSnapshot, error) {
	s, err := nm.m.NoteSnapshot(ctx, ref, period)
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
