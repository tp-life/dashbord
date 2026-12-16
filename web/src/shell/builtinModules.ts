import {
  Bookmark,
  BookOpenCheck,
  CalendarDays,
  CandlestickChart,
  Code2,
  Flame,
  FolderGit2,
  Github,
  GraduationCap,
  Images,
  LayoutGrid,
  Network,
  NotebookPen,
  Rss,
  Terminal,
} from 'lucide-react'
import type { ModuleId } from './context'

export type SidebarGroup = '工作' | '效率' | '信息' | '学习' | '扩展'

export const SIDEBAR_GROUPS: readonly SidebarGroup[] = ['工作', '效率', '信息', '学习', '扩展']

export interface BuiltinModuleDef {
  id: ModuleId
  label: string
  sub: string
  icon: any
  group?: SidebarGroup
  locked?: boolean
  defaultEnabled: boolean
  isNew?: boolean
  widgets?: string[]
  /** Has its own switch, settings and widgets, but its pages live inside this module (no rail entry). */
  mergedInto?: ModuleId
}

export const HOME_MODULE_DEF: BuiltinModuleDef = {
  id: 'home',
  label: '工作台',
  sub: '所有模块的状态总览',
  icon: LayoutGrid,
  locked: true,
  defaultEnabled: true,
}

/** Canonical registry of all builtin modules (excluding home). */
export const BUILTIN_MODULES: readonly BuiltinModuleDef[] = [
  {
    id: 'projects',
    label: '项目',
    sub: '代码仓库、部署实例、机器与本机服务',
    icon: FolderGit2,
    group: '工作',
    defaultEnabled: true,
    widgets: ['projects', 'deploy', 'local'],
  },
  {
    id: 'network',
    label: '组网',
    sub: 'Tailscale · Headscale · frp 内网穿透',
    icon: Network,
    group: '工作',
    defaultEnabled: true,
    widgets: ['network'],
  },
  {
    id: 'devtools',
    label: '开发',
    sub: 'HTTP、WebSocket 与流式接口调试',
    icon: Terminal,
    group: '工作',
    defaultEnabled: false,
    isNew: true,
    widgets: [],
  },
  {
    id: 'schedule',
    label: '日程',
    sub: 'GTD 待办、日程安排与到点提醒',
    icon: CalendarDays,
    group: '效率',
    defaultEnabled: true,
    widgets: ['schedule'],
  },
  {
    id: 'notes',
    label: '笔记',
    sub: 'Markdown 笔记本',
    icon: NotebookPen,
    group: '效率',
    defaultEnabled: true,
    widgets: ['notes'],
  },
  {
    id: 'collect',
    label: '收藏',
    sub: '链接、摘抄、视频、音频与文件',
    icon: Bookmark,
    group: '效率',
    defaultEnabled: false,
    isNew: true,
    widgets: ['collect', 'collect-review'],
  },
  {
    id: 'assets',
    label: '素材',
    sub: '多 OSS 与本机多媒体素材中心（图片、视频、音频）',
    icon: Images,
    group: '效率',
    defaultEnabled: false,
    isNew: true,
    widgets: ['assets-recent', 'assets-overview'],
  },
  {
    id: 'rss',
    label: '阅读',
    sub: 'RSS 订阅、乔木精选与视频笔记',
    icon: Rss,
    group: '信息',
    defaultEnabled: true,
    widgets: ['rss'],
  },
  {
    id: 'github',
    label: 'GitHub',
    sub: 'Star 仓库整理与 GitHub 动态',
    icon: Github,
    group: '信息',
    defaultEnabled: false,
    isNew: true,
    widgets: ['github-inbox'],
  },
  {
    id: 'market',
    label: '行情',
    sub: 'A 股与加密货币行情',
    icon: CandlestickChart,
    group: '信息',
    defaultEnabled: true,
    widgets: ['market', 'market-cn', 'market-crypto', 'market-hk', 'market-us'],
  },
  {
    id: 'hot',
    label: '热点',
    sub: '多平台热榜、趋势与 AI 解读',
    icon: Flame,
    group: '信息',
    defaultEnabled: false,
    isNew: true,
    widgets: ['hot', 'hot-rising'],
  },
  {
    id: 'practice',
    label: '学习',
    sub: '刷题、源码阅读、知识卡片与复习',
    icon: GraduationCap,
    group: '学习',
    defaultEnabled: false,
    isNew: true,
    widgets: ['practice', 'practice-today'],
  },
  {
    id: 'codelab',
    label: '源码阅读',
    sub: '开源项目源码导读',
    mergedInto: 'practice',
    icon: Code2,
    group: '学习',
    defaultEnabled: false,
    isNew: true,
    widgets: ['codelab', 'codelab-reading'],
  },
]

export const ALL_BUILTIN_IDS: readonly ModuleId[] = [
  'home',
  'local',
  ...BUILTIN_MODULES.map((m) => m.id),
]

export const BUILTIN_BY_ID: Record<string, BuiltinModuleDef> = Object.fromEntries(
  [HOME_MODULE_DEF, ...BUILTIN_MODULES].map((m) => [m.id, m]),
)

/** Whether a module has pages to show: it is enabled itself, or a module merged into it is. */
export function modulePageEnabled(id: ModuleId, enabled: (id: string) => boolean): boolean {
  return enabled(id) || BUILTIN_MODULES.some((m) => m.mergedInto === id && enabled(m.id))
}

/** Maps any home widget / summary block ID to its owning feature ID. */
export const WIDGET_FEATURE_MAP: Record<string, string> = (() => {
  const map: Record<string, string> = {}
  for (const m of BUILTIN_MODULES) {
    map[m.id] = m.id
    for (const w of m.widgets || []) {
      map[w] = m.id
    }
  }
  return map
})()

export { BookOpenCheck }
