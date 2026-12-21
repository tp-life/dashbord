package syncer

import (
	"context"
	"encoding/json"

	"dashbord/internal/events"
	"dashbord/internal/store"

	"github.com/go-chi/chi/v5"
	wbstore "github.com/tp-life/dashbord/pkg/workbench/store"
	wbsyncer "github.com/tp-life/dashbord/pkg/workbench/syncer"
)

// The sync engine lives in pkg/workbench/syncer. This file adapts it to flagship Dashbord: the
// typed SyncSettings JSON the settings UI uses, the module catalog, flagship events, and the
// legacy /api/sync/proxyd/* routes.

// ErrProxydPreviewStale indicates the candidate proxyd YAML changed between preview and apply.
var ErrProxydPreviewStale = wbsyncer.ErrPendingPreviewStale

type (
	ConflictView = wbsyncer.ConflictView
	ModuleMeta   = wbsyncer.ModuleMeta
	Notice       = wbsyncer.Notice
)

// ComputeUsage summarizes remote bucket usage against quotaMB.
func ComputeUsage(ctx context.Context, be Backend, quotaMB int) (UsageReport, error) {
	return wbsyncer.ComputeUsage(ctx, be, quotaMB)
}

// Engine is the kernel sync engine plus flagship hooks.
type Engine struct {
	*wbsyncer.Engine

	// Events receives sync status, conflict, proxyd-pending and per-module change events.
	Events *events.Bus
	// OnTailscaleSynced is invoked when Tailscale control profiles were updated by sync, so the
	// in-memory integration reloads its control-server directory without restarting tailscaled.
	OnTailscaleSynced func()
}

// flagshipModules lists the sync modules in UI order with their catalog metadata.
var flagshipModules = map[string]ModuleMeta{
	store.SyncModNotes:       {Title: "笔记", DefaultEnabled: true},
	store.SyncModSchedule:    {Title: "日程与待办", DefaultEnabled: true},
	store.SyncModProjects:    {Title: "项目与计划", DefaultEnabled: true},
	store.SyncModRSS:         {Title: "阅读", DefaultEnabled: true},
	store.SyncModMarket:      {Title: "行情", DefaultEnabled: true},
	store.SyncModHosts:       {Title: "机器与脚本"},
	store.SyncModProxyd:      {Title: "proxyd 代理", PerMachine: true},
	store.SyncModTailscale:   {Title: "Tailscale / Headscale 控制面", PerMachine: true},
	store.SyncModFrp:         {Title: "FRP 服务端目录"},
	store.SyncModPreferences: {Title: "全局偏好与集成", DefaultEnabled: true, Priority: -10}, // credentials first: hosts/projects reference them
	store.SyncModPlugins:     {Title: "前端插件", DefaultEnabled: true},
	store.SyncModModuleData:  {Title: "结构化模块数据底座", DefaultEnabled: true, BlobChannel: true},
	store.SyncModWarnings:    {Title: "自我警示"},
	store.SyncModHot:         {Title: "热点雷达"},
	store.SyncModPractice:    {Title: "学习"},
	store.SyncModCodelab:     {Title: "源码阅读"},
	store.SyncModDevtools:    {Title: "开发"},
	store.SyncModConnectors:  {Title: "外部连接器登记"},
	store.SyncModCollect:     {Title: "收藏", DefaultEnabled: true, BlobChannel: true},
	store.SyncModAssets:      {Title: "素材中心"},
	store.SyncModBooks:       {Title: "书架", DefaultEnabled: true, BlobChannel: true},
	store.SyncModGitHub:      {Title: "GitHub"},
}

// New creates the flagship sync engine over st (settings in their legacy typed shape).
func New(st *store.Store, dataDir string) *Engine {
	e := &Engine{Engine: wbsyncer.New(st.SyncTables, flagshipSettings{st}, dataDir)}
	for i, id := range store.AllSyncModules {
		m := flagshipModules[id]
		m.ID, m.Order = id, i
		e.SetModuleMeta(m)
	}
	e.Notify = e.notify
	return e
}

// Mount registers /api/sync/* plus the legacy proxyd preview routes the settings UI calls.
func (e *Engine) Mount(r chi.Router) {
	e.Engine.Mount(r)
	e.MountPendingRoutes(r, "/sync/proxyd", store.SyncModProxyd)
}

// BlobChannel opens the encrypted sync bucket for collect file bodies (blobs/collect/<sha256>).
func (e *Engine) BlobChannel(ctx context.Context) (Backend, []byte, error) {
	return e.ModuleBlobChannel(ctx, store.SyncModCollect)
}

func (e *Engine) notify(n Notice) {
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
		publishModuleChanged(e.Events, src, n.Module)
	}
}

// publishModuleChanged emits the live-refresh event each flagship module listens for after remote
// data was merged (AGENTS.md §1.2 #7).
func publishModuleChanged(bus *events.Bus, src, mod string) {
	pub := func(typ, summary string, data any) {
		bus.Publish(events.Event{Type: typ, Source: src, Summary: summary, Payload: data})
	}
	switch mod {
	case store.SyncModNotes:
		pub(events.TypeNotesChanged, "同步更新笔记", nil)
	case store.SyncModSchedule:
		pub(events.TypeScheduleChanged, "同步更新日程", nil)
		pub(events.TypeTodosChanged, "同步更新待办", nil)
	case store.SyncModProjects:
		pub(events.TypeProjectsChanged, "同步更新项目与计划", nil)
	case store.SyncModRSS:
		pub(events.TypeRSSChanged, "同步更新阅读", nil)
	case store.SyncModMarket:
		pub(events.TypeMarketChanged, "同步更新行情", nil)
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
	case store.SyncModWarnings:
		pub(events.TypeWarningsChanged, "同步更新自我警示", nil)
	case store.SyncModHot:
		pub(events.TypeHotChanged, "同步更新热点雷达", nil)
	case store.SyncModPractice:
		pub(events.TypePracticeChanged, "同步更新学习记录与卡片", nil)
	case store.SyncModCodelab:
		pub(events.TypeCodelabChanged, "同步更新源码阅读记录", nil)
	case store.SyncModDevtools:
		pub(events.TypeDevtoolsChanged, "同步更新开发工具配置", nil)
	case store.SyncModGitHub:
		pub(events.TypeGitHubChanged, "同步更新 GitHub 标签与设置", nil)
	case store.SyncModCollect:
		pub(events.TypeCollectChanged, "同步更新收藏", nil)
	case store.SyncModAssets:
		pub(events.TypeAssetsChanged, "同步更新素材中心", nil)
	case store.SyncModBooks:
		pub(events.TypeBooksChanged, "同步更新书架", nil)
	case store.SyncModTailscale:
		pub(events.TypeTailscaleChanged, "同步更新 Tailscale / Headscale 控制面目录", nil)
	case store.SyncModFrp:
		pub(events.TypeFrpChanged, "同步更新 FRP 服务端目录", nil)
	case store.SyncModConnectors:
		// The connector manager reads registrations from the store on every request and health
		// tick, so only the browser needs telling (extension center, rail, workbench widgets).
		pub(events.TypeConnectorsChanged, "同步更新外部连接器登记", events.PluginChange{Source: "sync"})
	}
}

// flagshipSettings stores sync settings in the flagship's typed shape (its UI and defaults) and
// hands the engine the kernel shape.
type flagshipSettings struct{ st *store.Store }

func (f flagshipSettings) GetSyncSettings() (wbstore.SyncSettings, error) {
	c, err := f.st.GetSyncSettings()
	return c.Kernel(), err
}

func (f flagshipSettings) SaveSyncSettings(in wbstore.SyncSettings) (wbstore.SyncSettings, error) {
	c, err := f.st.SaveSyncSettings(store.SyncSettingsFromKernel(in))
	return c.Kernel(), err
}

func (f flagshipSettings) EncodeSyncSettings(k wbstore.SyncSettings) any {
	return store.SyncSettingsFromKernel(k)
}

func (f flagshipSettings) DecodeSyncSettings(raw []byte) (wbstore.SyncSettings, error) {
	var c store.SyncSettings
	if err := json.Unmarshal(raw, &c); err != nil {
		return wbstore.SyncSettings{}, err
	}
	return c.Kernel(), nil
}
