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
    Pane: lazy(() => import('@workbench-modules/projects/SettingsPane').then((m) => ({ default: m.ProjectsSettingsPane }))),
  },
  {
    id: 'github',
    description: '跟踪哪些仓库的新版本与 Issue。',
    syncBadge: { label: '随「GitHub」同步', tone: 'info' },
    Pane: lazy(() => import('@workbench-modules/github/SettingsPane').then((m) => ({ default: m.GitHubSettingsPane }))),
  },
  {
    id: 'collect',
    description: '快速收藏快捷键、书签小工具、工作台回顾，以及文件与快照图片的保存方式。浏览器扩展在「接入令牌」。',
    syncBadge: { label: '仅本机 · 不同步', tone: 'neutral' },
    Pane: lazy(() => import('@workbench-modules/collect/SettingsPane').then((m) => ({ default: m.CollectSettingsPane }))),
  },
  {
    id: 'rss',
    description: '刷新间隔、文章保留、排版，以及视频下载工具。推送源的接口与令牌在「接入令牌」。',
    syncBadge: { label: '随「阅读」同步 · yt-dlp 路径仅本机', tone: 'info' },
    Pane: lazy(() => import('@workbench-modules/rss/SettingsPane').then((m) => ({ default: m.RSSSettingsPane }))),
  },
  {
    id: 'hot',
    description: '默认视图、历史保留天数、盯梢词与屏蔽词、数据源的开关与抓取间隔。',
    syncBadge: { label: '随「热点雷达」同步', tone: 'info' },
    Pane: lazy(() => import('@workbench-modules/hot/SettingsPane').then((m) => ({ default: m.HotSettingsPane }))),
  },
  {
    id: 'practice',
    description: '每日题目与卡片配额，以及本机 Go 运行环境。',
    syncBadge: { label: '配额随「学习」同步 · Go 路径仅本机', tone: 'info' },
    Pane: lazy(() => import('@workbench-modules/practice/SettingsPane').then((m) => ({ default: m.PracticeSettingsPane }))),
  },
  {
    id: 'codelab',
    description: '调用图默认深度、架构地图提示与本机克隆目录。',
    syncBadge: { label: '随「源码阅读」同步 · 克隆目录仅本机', tone: 'info' },
    Pane: lazy(() => import('@workbench-modules/codelab/SettingsPane').then((m) => ({ default: m.CodelabSettingsPane }))),
  },
  {
    id: 'schedule',
    description: '提醒送达方式（通知中心、浏览器弹窗、后台推送），以及每日规划的数据源、作息与 AI 记忆。',
    syncBadge: { label: '规划随「全局偏好」同步 · 提醒方式仅本机', tone: 'info' },
    Pane: lazy(() => import('@workbench-modules/schedule/SettingsPane').then((m) => ({ default: m.ScheduleSettingsPane }))),
  },
  {
    id: 'notes',
    description: '排版主题、代码配色，以及图片与附件存储（本机或 S3 兼容对象存储）。',
    syncBadge: { label: '外观随「笔记」同步 · 图床随「全局偏好」同步', tone: 'info' },
    Pane: lazy(() => import('@workbench-modules/notes/SettingsPane').then((m) => ({ default: m.NotesSettingsPane }))),
  },
  {
    id: 'market',
    description: '涨跌颜色、底部滚动行情，以及财报与分红日期是否写入日程。',
    syncBadge: { label: '随「行情」同步', tone: 'info' },
    Pane: lazy(() => import('@workbench-modules/market/FooterSettings').then((m) => ({ default: m.MarketSettingsPane }))),
  },
]

export const MODULE_SETTINGS_BY_ID: Record<string, ModuleSettingsDef> = Object.fromEntries(MODULE_SETTINGS.map((d) => [d.id, d]))
