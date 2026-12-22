// Package features manages per-device enable/disable switches for builtin Dashbord modules.
//
// Multi-device sync policy (AGENTS.md 1.1-3 — explicitly excluded):
// Feature switch overrides are persisted under app_settings["features_local"] and are strictly
// machine-local so each device can independently enable or disable builtin modules (e.g. a server
// or secondary laptop may hide heavy modules while keeping its synced database up to date).
// Therefore features_local never emits to sync_outbox, is excluded from PreferencesAdapter, and is
// omitted from snapshots and full-device backups.
package features

import (
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"sync"

	"dashbord/internal/events"
	"dashbord/internal/httpx"
	"github.com/tp-life/workbench/module"
	"dashbord/internal/store"

	"github.com/go-chi/chi/v5"
)

var (
	ErrNotFound = errors.New("feature not found")
	ErrLocked   = errors.New("feature cannot be disabled")
)

// Feature describes one controllable builtin module.
type Feature struct {
	ID             string   `json:"id"`
	Title          string   `json:"title"`
	Group          string   `json:"group"`
	Desc           string   `json:"desc"`
	Locked         bool     `json:"locked"`
	DefaultEnabled bool     `json:"default_enabled"`
	Affects        []string `json:"affects,omitempty"`
	IsNew          bool     `json:"is_new,omitempty"`
	HasWidgets     bool     `json:"has_widgets,omitempty"`
}

// State is the runtime view of a Feature returned by GET /api/features.
type State struct {
	Feature
	Enabled bool `json:"enabled"`
}

// DefaultCatalog returns the canonical builtin module feature catalog in display order.
func DefaultCatalog() []Feature {
	return []Feature{
		{
			ID:             "home",
			Title:          "工作台",
			Group:          "",
			Desc:           "所有模块的状态总览与警示",
			Locked:         true,
			DefaultEnabled: true,
		},
		{
			ID:             "projects",
			Title:          "项目",
			Group:          "工作",
			Desc:           "代码仓库、部署实例、机器与本机服务",
			DefaultEnabled: true,
			HasWidgets:     true,
			Affects: []string{
				"组网与 FRP 中的机器链接将跳转至停用占位页（机器数据接口仍保留）",
				"项目仓库扫描与部署自动巡检停止",
				"日程中的项目任务与里程碑隐藏",
				"源码模块的「从项目导入」入口隐藏",
			},
		},
		{
			ID:             "network",
			Title:          "组网",
			Group:          "工作",
			Desc:           "Tailscale、Headscale 控制面与 FRP 内网穿透",
			DefaultEnabled: true,
			HasWidgets:     true,
			Affects: []string{
				"工作台组网小组件隐藏",
				"项目与本机服务的「一键暴露端口」入口隐藏",
			},
		},
		{
			ID:             "devtools",
			Title:          "开发",
			Group:          "工作",
			Desc:           "HTTP、WebSocket 与流式接口调试",
			DefaultEnabled: false,
			IsNew:          true,
			HasWidgets:     false,
			Affects:        []string{"已保存的请求、环境与变量保留，重新开启后可继续使用"},
		},
		{
			ID:             "schedule",
			Title:          "日程",
			Group:          "效率",
			Desc:           "GTD 待办、日程与到点提醒",
			DefaultEnabled: true,
			HasWidgets:     true,
			Affects: []string{
				"到点提醒循环停止",
				"项目 / 行情 / 插件的日历外部条目与热点「加入待办」入口隐藏",
				"插件的日程与待办读写接口返回 409",
			},
		},
		{
			ID:             "notes",
			Title:          "笔记",
			Group:          "效率",
			Desc:           "Markdown 笔记本",
			DefaultEnabled: true,
			HasWidgets:     true,
			Affects: []string{
				"阅读 / 行情 / 热点 / 学习 / 源码的「存为笔记」入口隐藏",
				"每周回顾周报将仅保存在工作台组件中",
				"笔记中的警示块与 /警示 入口隐藏（首页警示照常显示）",
				"插件的笔记读写接口返回 409",
			},
		},
		{
			ID:             "collect",
			Title:          "收藏",
			Group:          "效率",
			Desc:           "链接、摘抄、视频、音频与文件收藏",
			DefaultEnabled: false,
			IsNew:          true,
			HasWidgets:     true,
			Affects: []string{
				"阅读、播放条与笔记中的收藏按钮隐藏（已收藏的数据不受影响）",
				"快速收藏快捷键与书签小工具停用",
				"收藏文件的后台上传、下载与清理停止",
				"工作台「最近收藏」「随机回顾」组件隐藏",
			},
		},
		{
			ID:             "assets",
			Title:          "素材中心",
			Group:          "效率",
			Desc:           "多 OSS 与本机多媒体素材库（图片、视频、音频）",
			DefaultEnabled: false,
			IsNew:          true,
			HasWidgets:     true,
			Affects: []string{
				"多 OSS 扫描、上传与媒体预览缓存入口隐藏（已索引元数据与远端文件不受影响）",
				"笔记、收藏与项目中的素材中心联动入口隐藏",
				"工作台「最近素材」「素材存储概览」组件隐藏",
			},
		},
		{
			ID:             "rss",
			Title:          "阅读",
			Group:          "信息",
			Desc:           "RSS 订阅、乔木精选与视频笔记",
			DefaultEnabled: true,
			HasWidgets:     true,
			Affects: []string{
				"订阅抓取与文章清理循环停止",
				"视频笔记随阅读一起停用",
			},
		},
		{
			ID:             "market",
			Title:          "行情",
			Group:          "信息",
			Desc:           "A 股、港股、美股与加密货币行情",
			DefaultEnabled: true,
			HasWidgets:     true,
			Affects: []string{
				"行情轮询、价格预警与底部行情条停止",
				"日程中的财报日历隐藏",
			},
		},
		{
			ID:             "hot",
			Title:          "热点",
			Group:          "信息",
			Desc:           "多平台热榜、趋势与 AI 解读",
			DefaultEnabled: false,
			IsNew:          true,
			HasWidgets:     true,
			Affects: []string{
				"热榜采样循环停止",
				"工作台「正在上升」组件隐藏",
			},
		},
		{
			ID:             "github",
			Title:          "GitHub",
			Group:          "信息",
			Desc:           "Star 管理、通知、PR 与新版本动态",
			DefaultEnabled: false,
			IsNew:          true,
			HasWidgets:     true,
			Affects: []string{
				"GitHub 动态与 Star 列表轮询停止",
				"工作台「GitHub 动态」组件隐藏",
			},
		},
		{
			ID:             "practice",
			Title:          "学习",
			Group:          "学习",
			Desc:           "刷题、知识卡片、复习与模拟面试",
			DefaultEnabled: false,
			IsNew:          true,
			HasWidgets:     true,
			Affects: []string{
				"笔记 / 阅读 / 热点 / 视频 / 源码中的「生成卡片」「存为卡片」入口隐藏",
				"日程中的「今日练习」条目隐藏",
				"「源码阅读」仍开启时，「学习」入口保留，只显示源码",
			},
		},
		{
			ID:             "codelab",
			Title:          "源码阅读",
			Group:          "学习",
			Desc:           "开源项目源码导读（在「学习」里打开）",
			DefaultEnabled: false,
			IsNew:          true,
			HasWidgets:     true,
			Affects: []string{
				"「学习」里的「源码」分组隐藏",
				"工作台「正在阅读」组件隐藏",
			},
		},
	}
}

// Registry holds the feature catalog, per-device overrides, and bound module lifecycles.
type Registry struct {
	st  *store.Store
	bus *events.Bus

	// OnChange is optionally called after any switch changes (e.g. workspace.Invalidate).
	OnChange func(id string, enabled bool)

	mu         sync.RWMutex
	order      []string
	catalog    map[string]Feature
	overrides  map[string]bool
	lifecycles map[string][]module.Lifecycle
}

// New creates a Registry backed by st (may be nil in unit tests) using DefaultCatalog when feats is empty.
func New(st *store.Store, bus *events.Bus, feats ...Feature) *Registry {
	if len(feats) == 0 {
		feats = DefaultCatalog()
	}
	r := &Registry{
		st:         st,
		bus:        bus,
		order:      make([]string, 0, len(feats)),
		catalog:    make(map[string]Feature, len(feats)),
		overrides:  map[string]bool{},
		lifecycles: map[string][]module.Lifecycle{},
	}
	for _, f := range feats {
		r.order = append(r.order, f.ID)
		r.catalog[f.ID] = f
	}
	if st != nil {
		if saved, err := st.GetLocalFeatures(); err != nil {
			log.Printf("[features] 读取本机模块开关失败: %v", err)
		} else {
			for k, v := range saved {
				if f, ok := r.catalog[k]; ok && !f.Locked {
					r.overrides[k] = v
				}
			}
		}
	}
	return r
}

// ID implements module.Module.
func (r *Registry) ID() string { return "features" }

// Close implements module.Module.
func (r *Registry) Close() error { return nil }

// Manifest implements module.Describer.
func (r *Registry) Manifest() module.Manifest {
	return module.Manifest{ID: r.ID(), Title: "功能模块开关", Kind: module.KindSystem, Enabled: true, State: "ok"}
}

// Has reports whether id is registered in the feature catalog.
func (r *Registry) Has(id string) bool {
	if r == nil {
		return false
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	_, ok := r.catalog[id]
	return ok
}

// Locked reports whether id cannot be toggled off.
func (r *Registry) Locked(id string) bool {
	if r == nil {
		return false
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	f, ok := r.catalog[id]
	return ok && f.Locked
}

// Enabled reports whether feature id is enabled on this device.
// Unregistered IDs (system modules, connectors, plugins) default to true.
func (r *Registry) Enabled(id string) bool {
	if r == nil {
		return true
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	f, ok := r.catalog[id]
	if !ok {
		return true
	}
	if f.Locked {
		return true
	}
	if v, ok := r.overrides[id]; ok {
		return v
	}
	return f.DefaultEnabled
}

// List returns the full catalog with resolved enabled state.
func (r *Registry) List() []State {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]State, 0, len(r.order))
	for _, id := range r.order {
		f := r.catalog[id]
		en := f.DefaultEnabled
		if f.Locked {
			en = true
		} else if v, ok := r.overrides[id]; ok {
			en = v
		}
		out = append(out, State{Feature: f, Enabled: en})
	}
	return out
}

// Bind associates a module Lifecycle with feature id. Multiple lifecycles may be bound to one id.
func (r *Registry) Bind(id string, lc module.Lifecycle) {
	if r == nil || lc == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.lifecycles[id] = append(r.lifecycles[id], lc)
}

// StartEnabled starts every lifecycle bound to a currently enabled feature.
func (r *Registry) StartEnabled() {
	r.mu.RLock()
	var toStart []module.Lifecycle
	for _, id := range r.order {
		f := r.catalog[id]
		en := f.DefaultEnabled
		if f.Locked {
			en = true
		} else if v, ok := r.overrides[id]; ok {
			en = v
		}
		if en {
			toStart = append(toStart, r.lifecycles[id]...)
		}
	}
	r.mu.RUnlock()
	for _, lc := range toStart {
		lc.Start()
	}
}

// Set toggles feature id, persists to features_local, starts/stops bound lifecycles, and emits features.changed.
func (r *Registry) Set(id string, on bool) error {
	r.mu.Lock()
	f, ok := r.catalog[id]
	if !ok {
		r.mu.Unlock()
		return ErrNotFound
	}
	if f.Locked {
		r.mu.Unlock()
		return ErrLocked
	}
	prev := f.DefaultEnabled
	if v, exists := r.overrides[id]; exists {
		prev = v
	}
	r.overrides[id] = on
	snapshot := make(map[string]bool, len(r.overrides))
	for k, v := range r.overrides {
		snapshot[k] = v
	}
	lcs := append([]module.Lifecycle(nil), r.lifecycles[id]...)
	cb := r.OnChange
	r.mu.Unlock()

	if r.st != nil {
		if err := r.st.SaveLocalFeatures(snapshot); err != nil {
			// Roll back in-memory override on persistence failure.
			r.mu.Lock()
			r.overrides[id] = prev
			r.mu.Unlock()
			return err
		}
	}

	if prev != on {
		for _, lc := range lcs {
			if on {
				lc.Start()
			} else {
				lc.Stop()
			}
		}
	}
	if cb != nil {
		cb(id, on)
	}
	if r.bus != nil {
		action := "停用"
		if on {
			action = "启用"
		}
		r.bus.Publish(events.Event{
			Type:    events.TypeFeaturesChanged,
			Source:  r.ID(),
			Summary: action + "功能模块：" + f.Title,
		})
	}
	return nil
}

// Gate returns a chi middleware that blocks requests with 409 when feature id is disabled.
func (r *Registry) Gate(id string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			if !r.Enabled(id) {
				httpx.WriteJSON(w, http.StatusConflict, map[string]any{
					"error":  "module_disabled",
					"module": id,
				})
				return
			}
			next.ServeHTTP(w, req)
		})
	}
}

// Mount registers GET /api/features and PUT /api/features/{id}.
func (r *Registry) Mount(rt chi.Router) {
	rt.Get("/features", r.handleList)
	rt.Put("/features/{id}", r.handleSet)
}

func (r *Registry) handleList(w http.ResponseWriter, _ *http.Request) {
	httpx.WriteJSON(w, http.StatusOK, r.List())
}

func (r *Registry) handleSet(w http.ResponseWriter, req *http.Request) {
	id := chi.URLParam(req, "id")
	var body struct {
		Enabled bool `json:"enabled"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, req.Body, 4<<10)).Decode(&body); err != nil {
		httpx.WriteJSON(w, http.StatusBadRequest, map[string]any{"error": "请求格式不正确"})
		return
	}
	if err := r.Set(id, body.Enabled); err != nil {
		switch {
		case errors.Is(err, ErrLocked):
			httpx.WriteJSON(w, http.StatusBadRequest, map[string]any{"error": "该模块不可停用"})
		case errors.Is(err, ErrNotFound):
			httpx.WriteJSON(w, http.StatusNotFound, map[string]any{"error": "未知功能模块"})
		default:
			httpx.WriteJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		}
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true, "id": id, "enabled": body.Enabled, "features": r.List()})
}
