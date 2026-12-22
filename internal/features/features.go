// Package features is the flagship's module switch catalog and host capability IDs over the kernel
// registry (github.com/tp-life/workbench/features).
//
// Multi-device sync policy (AGENTS.md 1.1-3 — explicitly excluded):
// Feature switch overrides are persisted under app_settings["features_local"] and are strictly
// machine-local so each device can independently enable or disable builtin modules (e.g. a server
// or secondary laptop may hide heavy modules while keeping its synced database up to date).
// Therefore features_local never emits to sync_outbox, is excluded from PreferencesAdapter, and is
// omitted from snapshots and full-device backups.
package features

import (
	"dashbord/internal/events"
	"dashbord/internal/store"

	wbfeatures "github.com/tp-life/workbench/features"
)

type (
	Feature  = wbfeatures.Feature
	State    = wbfeatures.State
	Registry = wbfeatures.Registry
)

var (
	ErrNotFound = wbfeatures.ErrNotFound
	ErrLocked   = wbfeatures.ErrLocked
)

// New creates a Registry backed by st (may be nil in unit tests) using DefaultCatalog when feats is empty.
func New(st *store.Store, bus *events.Bus, feats ...Feature) *Registry {
	if len(feats) == 0 {
		feats = DefaultCatalog()
	}
	if st == nil {
		return wbfeatures.New(nil, bus, feats...)
	}
	return wbfeatures.New(st, bus, feats...)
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
