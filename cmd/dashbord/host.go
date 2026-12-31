// 旗舰宿主按注册结果装配公共服务、模块与同步引擎。
package main

import (
	"context"
	"errors"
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
	"dashbord/internal/localmodels"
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
	"dashbord/modules/hostkit/cmdkit"
	"dashbord/modules/hostkit/sshkit"
	"dashbord/modules/hostkit/syncledger"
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
	localModels    *localmodels.Module
	syncMod        *syncer.Engine
	modData        *wbmoduledata.Service
	pluginsMod     *plugins.Module
	pluginHost     *pluginhost.Host
	extConns       *wbconnectors.Module
	marketReads    *externalReads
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
	// 输入模块标识 id，返回当前是否允许调用。外部程序按本机信任和开关判定，读取失败返回 false。
	h.capBroker = wbbroker.New(func(id string) bool {
		// 存档导出与外部读协议共用本机信任检查，未安装时两者都不能调用。
		if id == "market" || (h.marketReads != nil && id == h.marketReads.ID()) {
			return h.marketReads != nil && h.marketReads.enabled()
		}
		if app := h.appRef.Load(); app != nil {
			return app.ModuleEnabled(id)
		}
		return h.featReg.Enabled(id)
	}, func() bool { return !cfg.IsServer() || cfg.AllowExec }, h.caps.Check)

	// 先装配能力总线，后续部署读取才会随功能开关和模块注册状态实时失效。
	st.SetModuleBroker(h.capBroker)

	// External tools (plan B): separate processes integrated through their API or CLI.
	h.localRunner = systemRunner(h.capBroker)
	h.proxydInteg = proxyd.New()
	h.proxydInteg.Local = h.localRunner
	h.proxydInteg.ConsoleAddr = panelConsoleAddr
	h.tailscaleInteg = tailscale.New(st, h.localRunner)
	h.tailscaleInteg.HostBroker = h.capBroker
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

	// 托管模型与独立进程绑定本机，只有用户选择的默认音色随偏好同步。
	h.localModels = localmodels.New(st, cfg.DataDir, h.bus)
	h.localModels.Manager().ProxyResolver = h.integSet.ProxyResolver
	// 权限回调无参数，返回是否允许及拒绝原因，所有推理入口共用同一检查。
	h.localModels.Manager().CanInstallCheck = func() (bool, string) {
		if err := h.caps.Check(features.CapLocalInstall); err != nil {
			return false, err.Error()
		}
		return true, ""
	}

	// Multi-device sync engine: its bucket also carries 收藏 / 书架 / module_data blob channels.
	h.syncMod = syncer.New(st, cfg.DataDir)
	// 条件上传沿用私有对象存储的代理来源，适配器只拿解析函数，不依赖具体代理实现。
	h.syncMod.ProxyResolver = h.integSet.ProxyResolver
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
	h.marketReads = marketConnectorReads(h.extConns)
	// 旧版迁移是宿主授予外部连接器的一次只读导出，不装配旧模块、业务路由或同步适配器。
	if err := h.marketReads.registerArchiveExport(h.capBroker, st.ExportLegacyWatchArchive); err != nil {
		return nil, err
	}
	h.extConns.ToolsDir = filepath.Join(cfg.DataDir, "tools")
	h.extConns.DataDir = cfg.DataDir // managed connectors: run/ (sockets), logs/connectors/, connectors-data/
	h.extConns.InstallAllowed = func() bool { return h.caps.Available(features.CapLocalInstall) }

	h.hub = wbactivity.New(st, h.bus)
	h.hub.Persist = events.Persisted
	h.hub.Decorate = events.DecorateActivity
	return h, nil
}

// buildServer 接收 mods（*moduleBundle，已发现模块），返回装配后的宿主服务。实际注册错误由启动流程处理。
func (h *hostServices) buildServer(mods *moduleBundle) *apphost.Server {
	work := newHome(h.st, h.connectors, mods.homeBuiltins...)
	trendingMod := trending.New()
	weeklyReporters := append([]module.Module{}, mods.homeBuiltins...)
	weeklyReporters = append(weeklyReporters, mods.books, mods.warnings)
	weeklyMod := weekly.New(h.st, weeklyReporters...)
	weeklyMod.Bus = h.bus
	// 输入功能标识 id，返回本机是否展示对应摘要和组件。读取失败按未安装处理。
	work.FeatureEnabled = func(id string) bool {
		if id == "market" {
			return h.marketReads.enabled()
		}
		if id == "local" {
			// 本机服务 block: hidden with its module, and on hosts where the capability is unavailable.
			return h.featReg.Enabled("projects") && h.caps.Available(features.CapLocalServices)
		}
		return h.featReg.Enabled(id)
	}
	weeklyMod.FeatureEnabled = work.BlockEnabled
	work.AssembleHome(homeSystemBlocks(), mods.warnings, mods.books, weeklyMod, trendingMod)
	h.featReg.OnChange = func(_ string, _ bool) {
		work.Invalidate()
		weeklyMod.InvalidateSectionsCache()
	}
	work.DynamicBlocks = func() []string { return append(h.pluginsMod.VisibleWidgets(), h.extConns.VisibleWidgets()...) }
	work.DynamicPages = func() []string { return append(h.pluginsMod.VisiblePages(), h.extConns.VisiblePages()...) }
	h.hub.OnChange = work.MarkStale
	// 输入总线事件 ev，安装、停用或卸载后立即丢弃旧首页摘要。无返回值，不改写布局或同步数据。
	h.bus.Tap(func(ev events.Event) {
		if ev.Type == events.TypeConnectorsChanged {
			work.Invalidate()
		}
	})

	allMods := append([]module.Module{h.featReg, h.capBroker}, mods.builtins...)

	// 将已发现模块交给检索端按公开插槽装配，不向搜索提供业务仓储或宿主数据库连接。
	searchMod := search.New(search.DefaultProviders(mods.builtins, buildSearchNetworkPeers(h, mods.remoteAccess), h.capBroker)...)
	// 输入搜索提供者 id，返回本机可用性。未安装行情时不创建搜索分组或发出查询。
	searchMod.ModuleAllowed = func(id string) bool {
		if id == "market" {
			return work.BlockEnabled(id)
		}
		// 检索插槽本身没有外部接口，调用前后均以宿主登记状态为准。虚拟网络入口由组网开关独立控制。
		if app := h.appRef.Load(); app != nil && id != "network" && !app.ModuleEnabled(id) {
			return false
		}
		if id == "local" {
			return h.featReg.Enabled("projects") && h.caps.Available(features.CapLocalServices)
		}
		if id == "deploy" {
			return h.featReg.Enabled("projects")
		}
		if id == "books" {
			return h.featReg.Enabled("rss")
		}
		if id == "network" || id == "frp" {
			return h.featReg.Enabled("network")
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
	var notify automation.NotifyV1
	if pm, ok := mods.push.(*push.Module); ok {
		pm.ReportV1 = h.marketReads.reportV1
		// 输入上下文和通知请求，只做协议字段映射并在调用时检查模块授权。返回投递摘要，模块关闭时拒绝转发。
		notify = func(ctx context.Context, v automation.NotificationV1) (string, error) {
			if !searchMod.ModuleAllowed("push") {
				return "", errors.New("推送模块已停用")
			}
			return pm.Notify(ctx, push.NotifyMessage{Source: v.Source, Priority: v.Priority, Title: v.Title, Body: v.Body, URL: v.URL, Tag: v.Tag})
		}
	}
	autoMod := automation.New(h.st, h.wbStore, toolReg, notify, h.bus)
	autoMod.ReportV1 = h.marketReads.reportV1

	// F4: Audio Morning Briefing (TTS -> 3-track Media Center, local cache.db).
	briefingMod := briefing.New(h.st, h.aiSvc, toolReg, h.capBroker, h.bus, h.cfg.DataDir)
	// 接收请求上下文、正文和云端音色，返回音频、是否已由本地接管和合成错误。
	// 云端音色与本机音色标识不兼容，使用当前设备解析的本地偏好。
	briefingMod.LocalSpeak = func(ctx context.Context, text, _ string) ([]byte, bool, error) {
		if h.localModels == nil || !h.localModels.Manager().TTSEnabled() {
			return nil, false, nil
		}
		b, err := h.localModels.Manager().Speak(ctx, text, "", "high")
		return b, true, err
	}

	// F5: Workbench-wide Personal Knowledge Copilot (bounded read-only exploration + write approval).
	copilotMod := copilot.New(h.st, h.aiSvc, toolReg)

	allMods = append(allMods,
		h.tailscaleInteg.ControlPlaneModule(), h.aiSvc, h.localModels, h.connectors, work, weeklyMod, trendingMod, h.hub, h.syncMod,
		h.pluginsMod, h.extConns, h.marketReads, mods.push, autostart.New(h.localRunner, h.cfg.DataDir),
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

// registerSync 接收 app（已完成迁移与注册的工作台），装配同步适配器，无返回值。
// 订阅已就绪且同步引擎尚未启动。账号恢复失败时仅暂停有关的数据通道，其他模块和本机页面仍可使用。
func (h *hostServices) registerSync(app *workbench.App) {
	// 密钥删除与账号解绑分别补登。单独的密钥登记失败只暂停偏好，不阻断项目拉取。
	keyErr := h.st.RecoverSSHKeyRemovals()
	recoveryErr := h.st.RecoverGitAccountChanges()
	modules := app.SyncModules()
	// 先连接实际注册的所有者。部署缺席时不能仅凭旧表仍存在就创建部署仓储。
	bindProjectPartitions(modules)
	for _, sm := range modules {
		// 删除通知可能已提交项目解绑却未登记出站。仅替换实际装配的通道，裁剪版不增加缺席的模块。
		if recoveryErr != nil && sm.Adapter.Module() == store.SyncModProjects {
			sm.Adapter = syncledger.Paused(store.SyncModProjects)
		}
		h.syncMod.RegisterModule(sm.Adapter, sm.Meta, sm.Refresh)
	}
	registerHostSync(h.syncMod, h.st, h.wbStore, h.proxydInteg, h.tailscaleInteg, h.extConns, app.PrefSpecs())
	if recoveryErr != nil || keyErr != nil {
		// 内核按模块名替换适配器，保留设置页元数据。日志不输出账号、待办或密钥内容。
		h.syncMod.Register(syncledger.Paused(store.SyncModPreferences))
		if recoveryErr != nil {
			log.Print("Git 账号待办恢复失败，本次启动暂停偏好和项目同步，请检查数据库后重启")
		} else {
			log.Print("托管密钥待办恢复失败，本次启动暂停偏好同步，请检查数据库后重启")
		}
	}
}

// registerHostSync 接收同步引擎 e、宿主仓储 st、内核仓储 wb、代理 px、组网 ts、连接器 conns 及偏好声明 modulePrefs。
// 只注册宿主自有通道，无返回值或错误。机器与脚本跟随部署模块，未注册部署的发行版不实例化该仓储。
func registerHostSync(e *syncer.Engine, st *store.Store, wb *wbstore.Store, px *proxyd.Integration, ts *tailscale.Integration, conns *wbconnectors.Module, modulePrefs []wbsyncer.PrefEntitySpec) {
	e.Register(syncadapters.NewProxydAdapter(st, px))
	e.Register(syncadapters.NewTailscaleAdapter(st))
	e.OnTailscaleSynced = ts.ReloadFromStore
	e.Register(syncadapters.NewPreferencesAdapter(st, modulePrefs...))
	e.Register(plugins.NewSyncAdapter(st.Plugins(), st))
	e.Register(wbsyncer.NewRecordsAdapter(wb))
	e.Register(wbconnectors.NewSyncAdapter(st.Connectors(), st).WithDataBridge(conns))
}
