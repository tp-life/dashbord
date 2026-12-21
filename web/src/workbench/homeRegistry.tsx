import { lazy, Suspense, type ReactNode } from 'react'
import {
  Bell,
  Bitcoin,
  BookOpen,
  Bookmark,
  Building2,
  CalendarDays,
  CandlestickChart,
  Flame,
  Globe2,
  Highlighter,
  Images,
  Network,
  NotebookPen,
  Rss,
  ShieldAlert,
  Sparkles,
  Target,
} from 'lucide-react'
import type { HomeBlockSpec, ModuleSummary } from '../shell/live'
import { WarningsWidget } from '@workbench-modules/warnings/WarningsUI'
import { AgendaWidget, GitHubTrendingWidget, NotesWidget, RSSWidget, WIDGET_MODULES } from './HomeWidgets'
import { MarketCNWidget, MarketCryptoWidget, MarketHKWidget, MarketUSWidget } from './MarketWidgets'
import { TodayFocusWidget } from './TodayFocusWidget'
import { WeeklyReviewWidget } from './WeeklyReviewWidget'

/*
 * Declarative Home Block Registry (Phase 1 — pairs with Go `module.HomeContributor`):
 * Modules register their home widgets once here (or via `registerHomeBlock`) instead of
 * hardcoding `if (summaries.some(...))` branches and manual ordering arrays inside HomeModule.tsx.
 * Server-declared `summary.blocks` (from `GET /api/workspace/summary`) automatically supply
 * canonical ordering and server-side title / default_span overrides when present.
 */

export type ColumnSpan = 3 | 4 | 6 | 8 | 12

export function normalizeColumnSpan(n: number | undefined, fallback: ColumnSpan): ColumnSpan {
  if (n === 3 || n === 4 || n === 6 || n === 8 || n === 12) return n
  return fallback
}

// Opt-in module widgets stay code-split in their respective feature chunks.
const BooksReadingWidget = lazy(() => import('@workbench-modules/rss/books/Widgets').then((m) => ({ default: m.BooksReadingWidget })))
const CollectRecentWidget = lazy(() => import('@workbench-modules/collect/Widgets').then((m) => ({ default: m.CollectRecentWidget })))
const HighlightsReviewWidget = lazy(() => import('@workbench-modules/rss/HighlightsWidget').then((m) => ({ default: m.HighlightsReviewWidget })))
const CollectReviewWidget = lazy(() => import('@workbench-modules/collect/Widgets').then((m) => ({ default: m.CollectReviewWidget })))
const NetworkWidget = lazy(() => import('./NetworkWidget').then((m) => ({ default: m.NetworkWidget })))
const AssetsRecentWidget = lazy(() => import('@workbench-modules/assets/Widgets').then((m) => ({ default: m.AssetsRecentWidget })))
const AssetsOverviewWidget = lazy(() => import('@workbench-modules/assets/Widgets').then((m) => ({ default: m.AssetsOverviewWidget })))
const HotRisingWidget = lazy(() => import('@workbench-modules/hot/HotModule').then((m) => ({ default: m.HotRisingWidget })))
const PracticeTodayWidget = lazy(() => import('@workbench-modules/practice/PracticeTodayWidget').then((m) => ({ default: m.PracticeTodayWidget })))
const CodelabReadingWidget = lazy(() => import('@workbench-modules/codelab/CodelabReadingWidget').then((m) => ({ default: m.CodelabReadingWidget })))
const GitHubInboxWidget = lazy(() => import('@workbench-modules/github/InboxWidget').then((m) => ({ default: m.GitHubInboxWidget })))

export interface HomeBlockRenderContext {
  active: boolean
  editing: boolean
  index: number
}

export interface HomeBlockRegistration {
  id: string
  title: string
  icon?: any
  defaultSpan: ColumnSpan
  priority: number
  /** Builtin module ID that must appear in `summary.summaries` for this widget to mount. */
  requiresSummary?: string
  /** Feature toggle ID required when the widget is not tied to a `summary.summaries` entry. */
  requiresFeature?: string
  defaultSide?: boolean
  render: (ctx: HomeBlockRenderContext) => ReactNode
}

const registry = new Map<string, HomeBlockRegistration>()

export function registerHomeBlock(entry: HomeBlockRegistration) {
  registry.set(entry.id, entry)
}

export function getRegisteredHomeBlocks(): HomeBlockRegistration[] {
  return [...registry.values()].sort((a, b) => a.priority - b.priority)
}

function lazyRender(Comp: React.ComponentType<{ active: boolean }>) {
  return ({ active }: HomeBlockRenderContext) => (
    <Suspense fallback={null}>
      <Comp active={active} />
    </Suspense>
  )
}

// Register builtin module & workbench blocks declaratively (priorities mirror Go HomeContributor).
const BUILTIN_REGISTRATIONS: HomeBlockRegistration[] = [
  {
    id: 'warnings',
    title: '自我警示',
    icon: ShieldAlert,
    defaultSpan: 6,
    priority: 30,
    render: ({ active }) => <WarningsWidget active={active} />,
  },
  {
    id: 'today-focus',
    title: '今日专注',
    icon: Target,
    defaultSpan: 6,
    priority: 40,
    requiresSummary: 'schedule',
    render: ({ active }) => <TodayFocusWidget active={active} />,
  },
  {
    id: 'weekly-review',
    title: '每周回顾',
    icon: Sparkles,
    defaultSpan: 6,
    priority: 50,
    render: ({ active }) => <WeeklyReviewWidget active={active} />,
  },
  {
    id: 'schedule',
    title: '日程',
    icon: CalendarDays,
    defaultSpan: 6,
    priority: 60,
    requiresSummary: 'schedule',
    render: ({ active }) => <AgendaWidget active={active} />,
  },
  {
    id: 'notes',
    title: '笔记',
    icon: NotebookPen,
    defaultSpan: 6,
    priority: 70,
    requiresSummary: 'notes',
    render: ({ active }) => <NotesWidget active={active} />,
  },
  {
    id: 'github-trending',
    title: 'GitHub Trending',
    icon: Flame,
    defaultSpan: 6,
    priority: 80,
    render: ({ active }) => <GitHubTrendingWidget active={active} />,
  },
  {
    id: 'rss',
    title: '阅读',
    icon: Rss,
    defaultSpan: 6,
    priority: 90,
    requiresSummary: 'rss',
    render: ({ active }) => <RSSWidget active={active} />,
  },
  {
    id: 'books-reading',
    title: '在读',
    icon: BookOpen,
    defaultSpan: 4,
    priority: 95,
    requiresSummary: 'rss',
    render: lazyRender(BooksReadingWidget),
  },
  {
    id: 'highlights-review',
    title: '划线回顾',
    icon: Highlighter,
    defaultSpan: 4,
    priority: 100,
    requiresSummary: 'rss',
    render: lazyRender(HighlightsReviewWidget),
  },
  {
    id: 'collect',
    title: '最近收藏',
    icon: Bookmark,
    defaultSpan: 4,
    priority: 110,
    requiresSummary: 'collect',
    render: lazyRender(CollectRecentWidget),
  },
  {
    id: 'collect-review',
    title: '随机回顾',
    icon: Sparkles,
    defaultSpan: 4,
    priority: 115,
    requiresSummary: 'collect',
    render: lazyRender(CollectReviewWidget),
  },
  {
    id: 'assets-recent',
    title: '最近素材',
    icon: Images,
    defaultSpan: 4,
    priority: 120,
    requiresSummary: 'assets',
    render: lazyRender(AssetsRecentWidget),
  },
  {
    id: 'assets-overview',
    title: '素材存储概览',
    icon: Images,
    defaultSpan: 4,
    priority: 125,
    requiresSummary: 'assets',
    render: lazyRender(AssetsOverviewWidget),
  },
  {
    id: 'hot-rising',
    title: '热点 · 正在上升',
    icon: Flame,
    defaultSpan: 6,
    priority: 130,
    requiresSummary: 'hot',
    render: lazyRender(HotRisingWidget),
  },
  {
    id: 'practice-today',
    title: '今日学习',
    icon: Sparkles,
    defaultSpan: 6,
    priority: 140,
    requiresSummary: 'practice',
    render: lazyRender(PracticeTodayWidget),
  },
  {
    id: 'codelab-reading',
    title: '源码阅读',
    icon: NotebookPen,
    defaultSpan: 6,
    priority: 150,
    requiresSummary: 'codelab',
    render: lazyRender(CodelabReadingWidget),
  },
  {
    id: 'github-inbox',
    title: 'GitHub 动态',
    icon: Bell,
    defaultSpan: 4,
    priority: 160,
    requiresSummary: 'github',
    render: lazyRender(GitHubInboxWidget),
  },
  {
    id: 'market-cn',
    title: 'A 股',
    icon: CandlestickChart,
    defaultSpan: 6,
    priority: 170,
    requiresSummary: 'market',
    render: ({ active }) => <MarketCNWidget active={active} />,
  },
  {
    id: 'market-crypto',
    title: '加密货币',
    icon: Bitcoin,
    defaultSpan: 6,
    priority: 175,
    requiresSummary: 'market',
    render: ({ active }) => <MarketCryptoWidget active={active} />,
  },
  {
    id: 'market-hk',
    title: '港股',
    icon: Building2,
    defaultSpan: 6,
    priority: 180,
    requiresSummary: 'market',
    render: ({ active }) => <MarketHKWidget active={active} />,
  },
  {
    id: 'market-us',
    title: '美股',
    icon: Globe2,
    defaultSpan: 6,
    priority: 185,
    requiresSummary: 'market',
    render: ({ active }) => <MarketUSWidget active={active} />,
  },
  {
    id: 'network',
    title: '组网',
    icon: Network,
    defaultSpan: 4,
    priority: 230,
    requiresFeature: 'network',
    render: lazyRender(NetworkWidget),
  },
]

for (const item of BUILTIN_REGISTRATIONS) {
  registerHomeBlock(item)
}

/**
 * Resolves the canonical default block order from server-aggregated `summary.blocks` (when present)
 * merged with registered client blocks and dynamic module summary cards.
 */
export function buildCanonicalHomeOrder(
  leadBlockId: string,
  summaries: ModuleSummary[],
  serverBlocks?: HomeBlockSpec[],
): string[] {
  const cards = summaries.filter((s) => !WIDGET_MODULES.has(s.module_id)).map((s) => s.module_id)
  if (serverBlocks && serverBlocks.length > 0) {
    const out: string[] = []
    let insertedCards = false
    for (const b of serverBlocks) {
      if ((b.id === 'tasks' || b.id === 'activity') && !insertedCards) {
        out.push(...cards)
        insertedCards = true
      }
      out.push(b.id)
    }
    if (!insertedCards) out.push(...cards)
    return Array.from(new Set(out))
  }

  const reg = getRegisteredHomeBlocks()
  const beforeCards = reg.filter((r) => r.priority < 200).map((r) => r.id)
  const afterCards = reg.filter((r) => r.priority >= 200).map((r) => r.id)
  return Array.from(new Set([leadBlockId, 'alerts', ...beforeCards, ...cards, ...afterCards, 'tasks', 'activity']))
}
