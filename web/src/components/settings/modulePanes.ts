import { lazy, type ComponentType, type LazyExoticComponent } from 'react'
import type { ModuleId } from '../../shell/context'

/**
 * Modules whose own settings live in the settings center (「模块设置」 group). Each pane is
 * self-contained: it loads and saves its own data and, after saving, calls
 * emitSettingsChanged(moduleSettingsTab(id)) so an open module view can reload. Modules keep a
 * shortcut (gear / footer) that opens openPanelSettings(moduleSettingsTab(id)).
 *
 * Only modules that are enabled on this device are listed. Label and icon come from the builtin
 * module registry.
 */
export interface ModuleSettingsDef {
  id: ModuleId
  description: string
  syncBadge: { label: string; tone: 'neutral' | 'info' }
  Pane: LazyExoticComponent<ComponentType>
}

export const MODULE_SETTINGS: readonly ModuleSettingsDef[] = [
  {
    id: 'projects',
    description: '仓库状态检查、部署机器后台巡检与本机服务资源采样。',
    syncBadge: { label: '仅本机 · 不同步', tone: 'neutral' },
    Pane: lazy(() => import('../../modules/projects/SettingsPane').then((m) => ({ default: m.ProjectsSettingsPane }))),
  },
  {
    id: 'devtools',
    description: 'GitHub 动态关注的仓库范围与 Star 仓库新版本追踪。',
    syncBadge: { label: '随「开发」同步', tone: 'info' },
    Pane: lazy(() => import('../../modules/devtools/SettingsPane').then((m) => ({ default: m.DevtoolsSettingsPane }))),
  },
  {
    id: 'collect',
    description: '快速收藏快捷键、书签小工具、工作台回顾，以及文件与快照图片的保存方式。浏览器扩展在「接入令牌」。',
    syncBadge: { label: '仅本机 · 不同步', tone: 'neutral' },
    Pane: lazy(() => import('../../modules/collect/SettingsPane').then((m) => ({ default: m.CollectSettingsPane }))),
  },
  {
    id: 'rss',
    description: '刷新间隔、文章保留、排版，以及视频下载工具。推送源的接口与令牌在「接入令牌」。',
    syncBadge: { label: '随「阅读」同步 · yt-dlp 路径仅本机', tone: 'info' },
    Pane: lazy(() => import('../../modules/rss/SettingsPane').then((m) => ({ default: m.RSSSettingsPane }))),
  },
  {
    id: 'hot',
    description: 'DailyHotApi 地址、缓存天数、盯梢词与屏蔽词、数据源开关。',
    syncBadge: { label: '随「热点雷达」同步', tone: 'info' },
    Pane: lazy(() => import('../../modules/hot/SettingsPane').then((m) => ({ default: m.HotSettingsPane }))),
  },
  {
    id: 'practice',
    description: '每日题目与卡片配额，以及本机 Go 运行环境。',
    syncBadge: { label: '配额随「学习」同步 · Go 路径仅本机', tone: 'info' },
    Pane: lazy(() => import('../../modules/practice/SettingsPane').then((m) => ({ default: m.PracticeSettingsPane }))),
  },
  {
    id: 'codelab',
    description: '调用图默认深度、架构地图提示与本机克隆目录。',
    syncBadge: { label: '随「源码」同步 · 克隆目录仅本机', tone: 'info' },
    Pane: lazy(() => import('../../modules/codelab/SettingsPane').then((m) => ({ default: m.CodelabSettingsPane }))),
  },
]

export const MODULE_SETTINGS_BY_ID: Record<string, ModuleSettingsDef> = Object.fromEntries(MODULE_SETTINGS.map((d) => [d.id, d]))
