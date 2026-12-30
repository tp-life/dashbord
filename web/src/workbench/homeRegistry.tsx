import { Component, lazy, Suspense, type ComponentType, type ErrorInfo, type ReactNode } from 'react'
import { useFeatures, registerHomeBlock, type HomeBlockRegistration, type HomeBlockRenderContext } from '@workbench/shell'
import {
  Bell,
  BookOpen,
  Bookmark,
  CalendarDays,
  FileText,
  Flame,
  GraduationCap,
  Layers,
  Lightbulb,
  Highlighter,
  Images,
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
const HotRisingWidget = lazy(() => import('@workbench-modules/hot/HotModule').then((m) => ({ default: m.HotRisingWidget })))
// 快速复习只在工作台实际展示时加载，隐藏块不启动浏览器补交任务。
/** 无参数，按需异步加载学习模块自己的建议组件。加载失败由首页统一的组件错误边界接管。 */
const PracticeAdviceWidget = lazy(() => import('@workbench-modules/practice/Advice').then((m) => ({ default: m.PracticeAdviceWidget })))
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

function lazyRender(Comp: ComponentType<{ active: boolean }>) {
  return ({ active }: HomeBlockRenderContext) => (
    <WidgetErrorBoundary>
      <Suspense fallback={null}>
        <Comp active={active} />
      </Suspense>
    </WidgetErrorBoundary>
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
    render: lazyRender(WarningsWidget),
  },
  {
    id: 'today-focus',
    title: '我的一天',
    icon: Target,
    defaultSpan: 6,
    priority: 40,
    requiresSummary: 'schedule',
    render: lazyRender(TodayFocusWidget),
  },
  {
    id: 'weekly-review',
    title: '每周回顾',
    icon: Sparkles,
    defaultSpan: 6,
    priority: 50,
    render: lazyRender(WeeklyReviewWidget),
  },
  {
    id: 'schedule',
    title: '日程',
    icon: CalendarDays,
    defaultSpan: 6,
    priority: 60,
    requiresSummary: 'schedule',
    render: lazyRender(AgendaWidget),
  },
  {
    id: 'notes',
    title: '笔记',
    icon: NotebookPen,
    defaultSpan: 6,
    priority: 70,
    requiresSummary: 'notes',
    render: lazyRender(NotesWidget),
  },
  {
    id: 'github-trending',
    title: 'GitHub Trending',
    icon: Flame,
    defaultSpan: 6,
    priority: 80,
    render: lazyRender(GitHubTrendingWidget),
  },
  {
    id: 'rss',
    title: '阅读',
    icon: Rss,
    defaultSpan: 6,
    priority: 90,
    requiresSummary: 'rss',
    render: lazyRender(RSSWidget),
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
    id: 'practice-goals',
    title: '学习目标',
    icon: Target,
    defaultSpan: 6,
    priority: 141,
    requiresSummary: 'practice',
    render: lazyRender(PracticeGoalsWidget),
  },
  {
    id: 'practice-daily',
    title: '每日一题',
    icon: BookOpen,
    defaultSpan: 6,
    priority: 142,
    requiresSummary: 'practice',
    render: lazyRender(PracticeDailyWidget),
  },
  {
    id: 'practice-knowledge',
    title: '知识回顾',
    icon: Lightbulb,
    defaultSpan: 6,
    priority: 143,
    requiresSummary: 'practice',
    render: lazyRender(PracticeKnowledgeWidget),
  },
  {
    id: 'practice-quick-review',
    title: '快速复习',
    icon: Layers,
    defaultSpan: 6,
    priority: 145,
    requiresSummary: 'practice',
    render: lazyRender(PracticeQuickReviewWidget),
  },
  {
    id: 'practice-advice',
    title: '导师建议',
    icon: GraduationCap,
    defaultSpan: 6,
    priority: 146,
    requiresSummary: 'practice',
    render: lazyRender(PracticeAdviceWidget),
  },
  {
    id: 'practice-heatmap',
    title: '学习热力图',
    icon: CalendarDays,
    defaultSpan: 6,
    priority: 147,
    requiresSummary: 'practice',
    render: lazyRender(PracticeHeatmapWidget),
  },
  {
    id: 'practice-reports',
    title: '学习报告',
    icon: FileText,
    defaultSpan: 6,
    priority: 148,
    requiresSummary: 'practice',
    render: lazyRender(PracticeReportsWidget),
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
