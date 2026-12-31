import { Component, lazy, memo, Suspense, useEffect, useRef, useState, type ComponentType, type ErrorInfo, type ReactNode } from 'react'
import { useFeatures, useLive, registerHomeBlock, type HomeBlockRegistration, type HomeBlockRenderContext } from '@workbench/shell'
import {
  Bell,
  FileText,
  Lightbulb,
  GraduationCap,
  BookOpen,
  Bookmark,
  CalendarDays,
  Flame,
  Highlighter,
  Images,
  Layers,
  Network,
  NotebookPen,
  Rss,
  ShieldAlert,
  Sparkles,
  Target,
} from 'lucide-react'

/*
 * The flagship's home blocks, registered with the kernel home registry (pairs with Go
 * `module.HomeContributor`; priorities mirror it). Imported for its side effect by homeConfig.
 */

// Keep all home widgets code-split out of the entry chunk so module API clients stay in their own chunks.
const homeWidgets = () => import('./HomeWidgets')
const WarningsWidget = lazy(() => import('@workbench-modules/warnings/WarningsUI').then((m) => ({ default: m.WarningsWidget })))
const TodayFocusWidget = lazy(() => import('./TodayFocusWidget').then((m) => ({ default: m.TodayFocusWidget })))
const WeeklyReviewWidget = lazy(() => import('./WeeklyReviewWidget').then((m) => ({ default: m.WeeklyReviewWidget })))
const AgendaWidget = lazy(() => homeWidgets().then((m) => ({ default: m.AgendaWidget })))
const GitHubTrendingWidget = lazy(() => homeWidgets().then((m) => ({ default: m.GitHubTrendingWidget })))
const NotesWidget = lazy(() => homeWidgets().then((m) => ({ default: m.NotesWidget })))
const RSSWidget = lazy(() => homeWidgets().then((m) => ({ default: m.RSSWidget })))
const BooksReadingWidget = lazy(() => import('@workbench-modules/rss/books/Widgets').then((m) => ({ default: m.BooksReadingWidget })))
const CollectRecentWidget = lazy(() => import('@workbench-modules/collect/Widgets').then((m) => ({ default: m.CollectRecentWidget })))
const HighlightsReviewWidget = lazy(() => import('@workbench-modules/rss/HighlightsWidget').then((m) => ({ default: m.HighlightsReviewWidget })))
const CollectReviewWidget = lazy(() => import('@workbench-modules/collect/Widgets').then((m) => ({ default: m.CollectReviewWidget })))
const NetworkFrame = lazy(() => import('./NetworkWidget').then((m) => ({ default: m.NetworkWidget })))
// 仅组合根知道插槽提供方。三个独立加载边界共用原来的 network 块及其布局标识。
const NetworkStatus = lazy(() => import('../modules/tailscale/NetworkHome').then((m) => ({ default: m.TailscaleNetworkHomeV1 })))
const NetworkRemote = lazy(() => import('@workbench-modules/remoteaccess/NetworkHome').then((m) => ({ default: m.RemoteNetworkHomeV1 })))
const NetworkTunnels = lazy(() => import('@workbench-modules/frp/NetworkHome').then((m) => ({ default: m.FrpNetworkHomeV1 })))

/** 接收 active（boolean，首页是否前台），返回授权范围内的首页插槽。单个提供者出错时保留其余入口。 */
function NetworkWidget({ active }: { active: boolean }) {
  const { enabled } = useFeatures()
  if (!active || !enabled('network')) return null
  return (
    <NetworkFrame>
      <WidgetErrorBoundary><Suspense fallback={null}><NetworkStatus /></Suspense></WidgetErrorBoundary>
      {enabled('remote_access') && (
        <WidgetErrorBoundary><Suspense fallback={null}><NetworkRemote /></Suspense></WidgetErrorBoundary>
      )}
      <WidgetErrorBoundary><Suspense fallback={null}><NetworkTunnels /></Suspense></WidgetErrorBoundary>
    </NetworkFrame>
  )
}

const AssetsRecentWidget = lazy(() => import('@workbench-modules/assets/Widgets').then((m) => ({ default: m.AssetsRecentWidget })))
const AssetsOverviewWidget = lazy(() => import('@workbench-modules/assets/Widgets').then((m) => ({ default: m.AssetsOverviewWidget })))
const HotRisingWidget = lazy(() => import('@workbench-modules/hot/HotRisingWidget').then((m) => ({ default: m.HotRisingWidget })))
// 快速复习只在工作台实际展示时加载，隐藏块不启动浏览器补交任务。
/** 无参数，按需异步加载学习模块自己的建议组件。加载失败由首页统一的组件错误边界接管。 */
const PracticeAdviceWidget = lazy(() => import('@workbench-modules/practice/PracticeAdviceWidget').then((m) => ({ default: m.PracticeAdviceWidget })))
const PracticeQuickReviewWidget = lazy(() => import('@workbench-modules/practice/PracticeQuickReviewWidget').then((m) => ({ default: m.PracticeQuickReviewWidget })))
// 以下五项仅在用户添加后挂载。加载函数均无参数，返回学习模块自己的异步组件，加载异常交给宿主组件错误边界。
const PracticeGoalsWidget = lazy(() => import('@workbench-modules/practice/PracticeHomeWidgets').then((m) => ({ default: m.PracticeGoalsWidget })))
const PracticeDailyWidget = lazy(() => import('@workbench-modules/practice/PracticeHomeWidgets').then((m) => ({ default: m.PracticeDailyWidget })))
const PracticeKnowledgeWidget = lazy(() => import('@workbench-modules/practice/PracticeHomeWidgets').then((m) => ({ default: m.PracticeKnowledgeWidget })))
const PracticeHeatmapWidget = lazy(() => import('@workbench-modules/practice/PracticeHomeWidgets').then((m) => ({ default: m.PracticeHeatmapWidget })))
const PracticeReportsWidget = lazy(() => import('@workbench-modules/practice/PracticeHomeWidgets').then((m) => ({ default: m.PracticeReportsWidget })))
const PracticeTodayWidget = lazy(() => import('@workbench-modules/practice/PracticeTodayWidget').then((m) => ({ default: m.PracticeTodayWidget })))
const CodelabReadingWidget = lazy(() => import('@workbench-modules/codelab/CodelabReadingWidget').then((m) => ({ default: m.CodelabReadingWidget })))
const GitHubInboxWidget = lazy(() => import('@workbench-modules/github/InboxWidget').then((m) => ({ default: m.GitHubInboxWidget })))

class WidgetErrorBoundary extends Component<{ children: ReactNode }, { error: Error | null }> {
  state: { error: Error | null } = { error: null }
  static getDerivedStateFromError(error: Error) {
    return { error }
  }
  componentDidCatch(_error: Error, _info: ErrorInfo) {
    // Isolated inside the widget card so the rest of the workbench stays usable.
  }
  render() {
    if (this.state.error) {
      return (
        <div className="flex flex-col items-start gap-2 rounded-lg border border-tone-error/30 bg-tone-error-soft/40 p-3 text-xs text-tone-error">
          <div className="font-medium">该工作台组件加载异常</div>
          <div className="line-clamp-2 opacity-80">{this.state.error.message || '未知渲染错误'}</div>
          <button
            type="button"
            className="ui-btn ui-btn-sm"
            onClick={() => this.setState({ error: null })}
          >
            重试
          </button>
        </div>
      )
    }
    return this.props.children
  }
}

function WidgetSkeleton({ title }: { title: string }) {
  return (
    <div className="ui-card flex min-h-[220px] flex-col overflow-hidden" aria-busy="true" aria-label={`正在加载${title}`}>
      <div className="flex h-11 shrink-0 items-center border-b border-hairline-soft bg-surface/50 px-4">
        <span className="text-[13px] font-medium text-muted">{title}</span>
      </div>
      <div className="space-y-2.5 p-4">
        <div className="ui-skeleton h-4 w-3/5" />
        <div className="ui-skeleton h-4 w-4/5" />
        <div className="ui-skeleton h-4 w-2/5" />
      </div>
    </div>
  )
}

/**
 * Wave-based mount scheduler for Home widgets:
 * Browsers only allow 6 concurrent HTTP/1.1 connections per origin (and SSE permanently holds 1),
 * so hydrating 12+ visible widgets in the same tick blasts 25-35 requests + lazy JS chunks at once,
 * starving above-the-fold cards and stalling navigation to other pages.
 * Releasing visible widgets in small prioritized waves (3 per wave, 100ms apart) keeps the first
 * cards fast and cancels all remaining queued mounts immediately if the user leaves Home.
 */
const HOME_MOUNT_WAVE_SIZE = 3
const HOME_MOUNT_WAVE_DELAY_MS = 100

interface MountQueueEntry {
  priority: number
  run: () => void
}

const mountQueue: MountQueueEntry[] = []
let mountWaveTimer: ReturnType<typeof setTimeout> | null = null
let mountWaveInFlight = 0

function drainMountQueue() {
  mountWaveTimer = null
  if (mountQueue.length === 0) {
    mountWaveInFlight = 0
    return
  }
  mountQueue.sort((a, b) => a.priority - b.priority)
  const batch = mountQueue.splice(0, HOME_MOUNT_WAVE_SIZE)
  mountWaveInFlight = batch.length
  for (const entry of batch) {
    entry.run()
  }
  if (mountQueue.length > 0) {
    mountWaveTimer = setTimeout(drainMountQueue, HOME_MOUNT_WAVE_DELAY_MS)
  } else {
    mountWaveTimer = setTimeout(() => {
      mountWaveTimer = null
      mountWaveInFlight = 0
    }, HOME_MOUNT_WAVE_DELAY_MS)
  }
}

function enqueueHomeMount(priority: number, run: () => void): () => void {
  // Fast path: if no wave is currently draining, release the first batch immediately.
  if (mountWaveTimer === null && mountWaveInFlight < HOME_MOUNT_WAVE_SIZE) {
    mountWaveInFlight++
    run()
    if (mountWaveInFlight >= HOME_MOUNT_WAVE_SIZE && mountWaveTimer === null) {
      mountWaveTimer = setTimeout(drainMountQueue, HOME_MOUNT_WAVE_DELAY_MS)
    }
    return () => {}
  }
  const entry: MountQueueEntry = { priority, run }
  mountQueue.push(entry)
  if (mountWaveTimer === null) {
    mountWaveTimer = setTimeout(drainMountQueue, HOME_MOUNT_WAVE_DELAY_MS)
  }
  return () => {
    const idx = mountQueue.indexOf(entry)
    if (idx >= 0) mountQueue.splice(idx, 1)
  }
}

/**
 * Prevents mounted Home widgets inside HomeModule's off-screen portal from re-rendering when
 * the user is working on other pages (tasks/summary/route changes keep re-rendering HomeModule).
 * Transitioning active true -> false still propagates once so widgets abort fetches & pause timers.
 */
const InactiveFreeze = memo(
  function InactiveFreeze({ children }: { active: boolean; editing: boolean; children: ReactNode }) {
    return <>{children}</>
  },
  (prev, next) => !prev.active && !next.active && !prev.editing && !next.editing,
)

/**
 * Viewport & visibility gate for every home widget:
 * - Blocks in `summary.layout.hidden` never mount, download lazy chunks, or issue network requests.
 * - Off-screen widgets defer chunk loading & data fetching until scrolled near the viewport
 *   (rootMargin 60px), and visible widgets hydrate in prioritized waves to protect HTTP/1.1 slots.
 * - While Home is inactive in the background portal, mounted widgets skip re-renders completely.
 */
function HomeWidgetSlot({
  blockId,
  title,
  priority,
  active,
  editing,
  children,
}: {
  blockId: string
  title: string
  priority: number
  active: boolean
  editing: boolean
  children: ReactNode
}) {
  const { summary } = useLive()
  const hidden = !summary || (summary.layout.hidden?.includes(blockId) ?? false)
  const hiddenNow = hidden && !editing
  const [inView, setInView] = useState(false)
  const hostRef = useRef<HTMLDivElement | null>(null)

  useEffect(() => {
    if (!active || hiddenNow || inView) return
    const el = hostRef.current
    if (!el || typeof IntersectionObserver === 'undefined') {
      return enqueueHomeMount(priority, () => setInView(true))
    }
    let cancelQueued: (() => void) | null = null
    const io = new IntersectionObserver(
      (entries) => {
        if (entries.some((e) => e.isIntersecting)) {
          io.disconnect()
          cancelQueued = enqueueHomeMount(priority, () => setInView(true))
        }
      },
      { rootMargin: '60px 0px' },
    )
    io.observe(el)
    return () => {
      io.disconnect()
      cancelQueued?.()
    }
  }, [active, hiddenNow, inView, priority])

  // Hidden blocks must never mount, download lazy chunks, or trigger network requests.
  // When HomeModule is kept alive in the background (active=false), already-mounted visible
  // widgets stay mounted and receive active=false once so they abort fetches and pause polling,
  // then stay frozen (zero re-renders) until Home becomes active again.
  if (hiddenNow) return null

  const fallback = <WidgetSkeleton title={title} />
  if (!inView) {
    return (
      <div ref={hostRef} className="h-full min-h-[220px]">
        {fallback}
      </div>
    )
  }

  return (
    <InactiveFreeze active={active} editing={editing}>
      <WidgetErrorBoundary>
        <Suspense fallback={fallback}>{children}</Suspense>
      </WidgetErrorBoundary>
    </InactiveFreeze>
  )
}

function lazyRender(blockId: string, title: string, Comp: ComponentType<{ active: boolean }>) {
  return ({ active, editing, index }: HomeBlockRenderContext) => (
    <HomeWidgetSlot blockId={blockId} title={title} priority={index} active={active} editing={editing}>
      <Comp active={active} />
    </HomeWidgetSlot>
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
    render: lazyRender('warnings', '自我警示', WarningsWidget),
  },
  {
    id: 'today-focus',
    title: '我的一天',
    icon: Target,
    defaultSpan: 6,
    priority: 40,
    requiresSummary: 'schedule',
    render: lazyRender('today-focus', '我的一天', TodayFocusWidget),
  },
  {
    id: 'weekly-review',
    title: '每周回顾',
    icon: Sparkles,
    defaultSpan: 6,
    priority: 50,
    render: lazyRender('weekly-review', '每周回顾', WeeklyReviewWidget),
  },
  {
    id: 'schedule',
    title: '日程',
    icon: CalendarDays,
    defaultSpan: 6,
    priority: 60,
    requiresSummary: 'schedule',
    render: lazyRender('schedule', '日程', AgendaWidget),
  },
  {
    id: 'notes',
    title: '笔记',
    icon: NotebookPen,
    defaultSpan: 6,
    priority: 70,
    requiresSummary: 'notes',
    render: lazyRender('notes', '笔记', NotesWidget),
  },
  {
    id: 'github-trending',
    title: 'GitHub Trending',
    icon: Flame,
    defaultSpan: 6,
    priority: 80,
    render: lazyRender('github-trending', 'GitHub Trending', GitHubTrendingWidget),
  },
  {
    id: 'rss',
    title: '阅读',
    icon: Rss,
    defaultSpan: 6,
    priority: 90,
    requiresSummary: 'rss',
    render: lazyRender('rss', '阅读', RSSWidget),
  },
  {
    id: 'books-reading',
    title: '在读',
    icon: BookOpen,
    defaultSpan: 4,
    priority: 95,
    requiresSummary: 'rss',
    render: lazyRender('books-reading', '在读', BooksReadingWidget),
  },
  {
    id: 'highlights-review',
    title: '划线回顾',
    icon: Highlighter,
    defaultSpan: 4,
    priority: 100,
    requiresSummary: 'rss',
    render: lazyRender('highlights-review', '划线回顾', HighlightsReviewWidget),
  },
  {
    id: 'collect',
    title: '最近收藏',
    icon: Bookmark,
    defaultSpan: 4,
    priority: 110,
    requiresSummary: 'collect',
    render: lazyRender('collect', '最近收藏', CollectRecentWidget),
  },
  {
    id: 'collect-review',
    title: '随机回顾',
    icon: Sparkles,
    defaultSpan: 4,
    priority: 115,
    requiresSummary: 'collect',
    render: lazyRender('collect-review', '随机回顾', CollectReviewWidget),
  },
  {
    id: 'assets-recent',
    title: '最近素材',
    icon: Images,
    defaultSpan: 4,
    priority: 120,
    requiresSummary: 'assets',
    render: lazyRender('assets-recent', '最近素材', AssetsRecentWidget),
  },
  {
    id: 'assets-overview',
    title: '素材存储概览',
    icon: Images,
    defaultSpan: 4,
    priority: 125,
    requiresSummary: 'assets',
    render: lazyRender('assets-overview', '素材存储概览', AssetsOverviewWidget),
  },
  {
    id: 'hot-rising',
    title: '热点 · 正在上升',
    icon: Flame,
    defaultSpan: 6,
    priority: 130,
    requiresSummary: 'hot',
    render: lazyRender('hot-rising', '热点 · 正在上升', HotRisingWidget),
  },
  {
    id: 'practice-today',
    title: '今日学习',
    icon: Sparkles,
    defaultSpan: 6,
    priority: 140,
    requiresSummary: 'practice',
    render: lazyRender('practice-today', '今日学习', PracticeTodayWidget),
  },
  {
    id: 'practice-goals',
    title: '学习目标',
    icon: Target,
    defaultSpan: 6,
    priority: 141,
    requiresSummary: 'practice',
    render: lazyRender('practice-goals', '学习目标', PracticeGoalsWidget),
  },
  {
    id: 'practice-daily',
    title: '每日一题',
    icon: BookOpen,
    defaultSpan: 6,
    priority: 142,
    requiresSummary: 'practice',
    render: lazyRender('practice-daily', '每日一题', PracticeDailyWidget),
  },
  {
    id: 'practice-knowledge',
    title: '知识回顾',
    icon: Lightbulb,
    defaultSpan: 6,
    priority: 143,
    requiresSummary: 'practice',
    render: lazyRender('practice-knowledge', '知识回顾', PracticeKnowledgeWidget),
  },
  {
    id: 'practice-quick-review',
    title: '快速复习',
    icon: Layers,
    defaultSpan: 6,
    priority: 145,
    requiresSummary: 'practice',
    render: lazyRender('practice-quick-review', '快速复习', PracticeQuickReviewWidget),
  },
  {
    id: 'practice-advice',
    title: '导师建议',
    icon: GraduationCap,
    defaultSpan: 6,
    priority: 146,
    requiresSummary: 'practice',
    render: lazyRender('practice-advice', '导师建议', PracticeAdviceWidget),
  },
  {
    id: 'practice-heatmap',
    title: '学习热力图',
    icon: CalendarDays,
    defaultSpan: 6,
    priority: 147,
    requiresSummary: 'practice',
    render: lazyRender('practice-heatmap', '学习热力图', PracticeHeatmapWidget),
  },
  {
    id: 'practice-reports',
    title: '学习报告',
    icon: FileText,
    defaultSpan: 6,
    priority: 148,
    requiresSummary: 'practice',
    render: lazyRender('practice-reports', '学习报告', PracticeReportsWidget),
  },
  {
    id: 'codelab-reading',
    title: '源码阅读',
    icon: NotebookPen,
    defaultSpan: 6,
    priority: 150,
    requiresSummary: 'codelab',
    render: lazyRender('codelab-reading', '源码阅读', CodelabReadingWidget),
  },
  {
    id: 'github-inbox',
    title: 'GitHub 动态',
    icon: Bell,
    defaultSpan: 4,
    priority: 160,
    requiresSummary: 'github',
    render: lazyRender('github-inbox', 'GitHub 动态', GitHubInboxWidget),
  },
  {
    id: 'network',
    title: '组网',
    icon: Network,
    defaultSpan: 4,
    priority: 230,
    requiresFeature: 'network',
    render: lazyRender('network', '组网', NetworkWidget),
  },
]

for (const item of BUILTIN_REGISTRATIONS) {
  registerHomeBlock(item)
}
