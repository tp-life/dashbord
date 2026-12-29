// 旗舰宿主装配同步模块、独立归档及刷新通知。
package syncer

import (
	"context"
	"sync"

	"dashbord/internal/events"
	"dashbord/internal/store"

	"github.com/go-chi/chi/v5"
	wbstore "github.com/tp-life/workbench/store"
	wbsyncer "github.com/tp-life/workbench/syncer"
)

// The sync engine lives in github.com/tp-life/workbench/syncer. This file adapts it to flagship
// Dashbord: the typed SyncSettings JSON the settings UI uses, the module catalog, flagship events,
// and the legacy /api/sync/proxyd/* routes.

// Engine 组合内核同步引擎与宿主归档保护。注册表只保存适配器，不缓存模块的导出数据。
type Engine struct {
	*wbsyncer.Engine
	st         *store.Store
	archives   map[string]archivePreparer
	registered map[string]wbsyncer.Adapter
	guardDir   string
	recovering map[string]bool // 目标模块恢复占位只在本进程生效。中断后的持久暂停由模块保存。
	reviews    map[string]reviewTicket
	stop       context.CancelFunc
	done       chan struct{}

	mu      sync.RWMutex
	refresh map[string][]wbsyncer.RefreshEvent // declared by business modules (RegisterModule)

	// Events receives sync status, conflict, proxyd-pending and per-module change events.
	Events *events.Bus
	// ProxyResolver 在启动时由宿主装配，让带创建条件的日志上传也遵循面板代理设置。
	ProxyResolver func(context.Context) (string, error)
	// OnTailscaleSynced is invoked when Tailscale control profiles were updated by sync, so the
	// in-memory integration reloads its control-server directory without restarting tailscaled.
	OnTailscaleSynced func()
}

// hostModules is the catalog metadata of the sync modules the host itself owns (integrations,
// preferences, plugin and connector registrations, host records). Business modules declare theirs
// (syncer.MetaProvider) and arrive through RegisterModule; store.AllSyncModules fixes the display
// order of both.
var hostModules = map[string]wbsyncer.ModuleMeta{
	store.SyncModHosts:       {Title: "机器与脚本"},
	store.SyncModProxyd:      {Title: "proxyd 代理", PerMachine: true},
	store.SyncModTailscale:   {Title: "Tailscale / Headscale 控制面", PerMachine: true},
	store.SyncModPreferences: {Title: "全局偏好与集成", DefaultEnabled: true, Priority: -10}, // credentials first: hosts/projects reference them
	store.SyncModPlugins:     {Title: "前端插件", DefaultEnabled: true},
	store.SyncModModuleData:  {Title: "结构化模块数据底座", DefaultEnabled: true, BlobChannel: true},
	store.SyncModConnectors:  {Title: "外部连接器登记"},
}

// New 使用 st（*store.Store，宿主存储）和 dataDir（string，数据目录）创建并返回同步引擎，无额外错误。
func New(st *store.Store, dataDir string) *Engine {
	// 内核 v0.6.1 的数据目录仅用于写入明文恢复副本且忽略失败。关闭该路径，由宿主统一生成并验证本机密文。
	e := &Engine{st: st, guardDir: dataDir, registered: map[string]wbsyncer.Adapter{}, archives: map[string]archivePreparer{},
		Engine: wbsyncer.New(st.SyncTables, flagshipSettings{st}, ""), refresh: map[string][]wbsyncer.RefreshEvent{}}
	for i, id := range store.AllSyncModules {
		if m, ok := hostModules[id]; ok {
			m.ID, m.Order = id, i
			e.SetModuleMeta(m)
		}
	}
	e.UseDatasetBackend(nil)
	e.Notify = e.notify
	return e
}

// RegisterModule registers a business module's adapter with the catalog metadata and refresh
// events it declared (syncer.MetaProvider, collected by App.Register; meta may be nil).
func (e *Engine) RegisterModule(ad wbsyncer.Adapter, meta *wbsyncer.ModuleMeta, refresh []wbsyncer.RefreshEvent) {
	id := ad.Module()
	if meta != nil {
		m := *meta
		m.ID, m.Order = id, displayOrder(id)
		e.SetModuleMeta(m)
	}
	e.mu.Lock()
	e.refresh[id] = append([]wbsyncer.RefreshEvent(nil), refresh...)
	e.mu.Unlock()
	e.Register(ad)
}

// displayOrder is id's position in the sync settings list (unknown modules go last).
func displayOrder(id string) int {
	for i, x := range store.AllSyncModules {
		if x == id {
			return i
		}
	}
	return len(store.AllSyncModules)
}

// Mount 向 r（chi.Router）注册同步及归档路由，无返回值，路由冲突由宿主启动检查报告。
func (e *Engine) Mount(r chi.Router) {
	e.Engine.Mount(r.With(e.archiveRoute))
	r.Post("/sync/restore/preview", e.handleRestorePreview)
	r.Get("/sync/restore/local", e.handleLocalGuards)
	// 路由固定读取或提交意图，调用方不能通过修改预览请求字段触发正式恢复。
	r.Post("/sync/restore/local/preview", e.recordRestore(localPreview))
	r.Post("/sync/restore/local/apply", e.recordRestore(localApply))
	r.Post("/sync/restore/selection/options", e.recordRestore(selectionOptions))
	r.Post("/sync/restore/selection/preview", e.recordRestore(selectionPreview))
	r.Post("/sync/restore/selection/apply", e.recordRestore(selectionApply))
	e.MountPendingRoutes(r, "/sync/proxyd", store.SyncModProxyd)
}

// BlobChannel opens the encrypted sync bucket for collect file bodies (blobs/collect/<sha256>).
func (e *Engine) BlobChannel(ctx context.Context) (wbsyncer.Backend, []byte, error) {
	return e.ModuleBlobChannel(ctx, store.SyncModCollect)
}

func (e *Engine) notify(n wbsyncer.Notice) {
	if n.Kind == wbsyncer.NoticeModuleChanged && n.Module == store.SyncModTailscale && e.OnTailscaleSynced != nil {
		e.OnTailscaleSynced()
	}
	if e.Events == nil {
		return
	}
	src := e.ID()
	switch n.Kind {
	case wbsyncer.NoticeStatus:
		e.Events.Publish(events.Event{
			Type:     events.TypeSyncStatus,
			Source:   src,
			Severity: n.Severity,
			Summary:  n.Summary,
			Detail:   n.Detail,
			Link:     &events.Link{Module: "settings", Tab: "sync"},
		})
	case wbsyncer.NoticeConflict:
		e.Events.Publish(events.Event{
			Type:     events.TypeSyncConflict,
			Source:   src,
			Severity: events.SeverityWarn,
			Summary:  n.Summary,
			Link:     &events.Link{Module: "settings", Tab: "sync", Ref: "conflicts"},
		})
	case wbsyncer.NoticePending:
		if n.Event == events.TypeSyncProxydPending {
			e.Events.Publish(events.Event{
				Type:     events.TypeSyncProxydPending,
				Source:   src,
				Severity: events.SeverityInfo,
				Summary:  "收到远端 proxyd 代理配置更新，请前往设置预览并应用",
				Link:     &events.Link{Module: "settings", Tab: "sync", Ref: "proxyd-preview"},
			})
		}
	case wbsyncer.NoticeModuleChanged:
		e.mu.RLock()
		declared, ok := e.refresh[n.Module]
		e.mu.RUnlock()
		if ok {
			for _, ev := range declared {
				e.Events.Publish(events.Event{Type: ev.Type, Source: src, Summary: ev.Summary, Payload: ev.Payload})
			}
			return
		}
		publishModuleChanged(e.Events, src, n.Module)
	}
}

// publishModuleChanged emits the live-refresh events of the host-owned sync modules after remote
// data was merged (AGENTS.md §1.2 #7); business modules declare theirs (RegisterModule).
func publishModuleChanged(bus *events.Bus, src, mod string) {
	pub := func(typ, summary string, data any) {
		bus.Publish(events.Event{Type: typ, Source: src, Summary: summary, Payload: data})
	}
	switch mod {
	case store.SyncModHosts:
		pub(events.TypeHostsChanged, "同步更新机器与脚本", nil)
	case store.SyncModPreferences:
		pub(events.TypePreferencesChanged, "同步更新全局偏好与集成配置", nil)
	case store.SyncModPlugins:
		// Plugin rows and KV may both have changed; the browser refreshes the extension center and
		// fires ctx.storage.onChange({source: 'sync'}) for every running plugin.
		pub(events.TypePluginsChanged, "同步更新前端插件", events.PluginChange{Source: "sync"})
		pub(events.TypePluginsKVChanged, "同步更新插件数据", events.PluginChange{Source: "sync"})
	case store.SyncModModuleData:
		pub(events.TypeModuleDataChanged, "同步更新结构化模块数据底座", events.PluginChange{Source: "sync"})
	case store.SyncModTailscale:
		pub(events.TypeTailscaleChanged, "同步更新 Tailscale / Headscale 控制面目录", nil)
	case store.SyncModConnectors:
		// The connector manager reads registrations from the store on every request and health
		// tick, so only the browser needs telling (extension center, rail, workbench widgets).
		pub(events.TypeConnectorsChanged, "同步更新外部连接器登记", events.PluginChange{Source: "sync"})
	}
}

// flagshipSettings is the store (which already speaks the kernel settings shape) plus a decoder
// that still accepts the pre-kernel "proxyd_apply_mode" field from older clients.
type flagshipSettings struct{ *store.Store }

func (f flagshipSettings) EncodeSyncSettings(k wbstore.SyncSettings) any { return k }

func (f flagshipSettings) DecodeSyncSettings(raw []byte) (wbstore.SyncSettings, error) {
	return store.DecodeSyncSettings(raw, wbstore.SyncSettings{})
}
