// 学习导航、命令和入口恢复，仅通过宿主能力和插槽访问外部内容。
import { PreviewQueue } from './PreviewQueue'
import { commandExtension, ExtensionLimits, pendingExtensions } from './StudyExtensions'
import { createPortal } from 'react-dom'
import { Suspense, useCallback, useEffect, useMemo, useState } from 'react'
import { CalendarDays, Network, Library, Share2, FileText, BarChart3, Award, BookOpen, Flame, FolderGit2, Layers, ListChecks, MessageSquare, Plus, RotateCcw, Settings, Sparkles, Target, Timer, Shuffle } from 'lucide-react'
import { Dialog, ShellLayout, SidebarNav } from './runtime'
import { readHash, writeHash } from './runtime'
import { useRegisterCommands, type CommandItem } from './runtime'
import { useFeatures } from './runtime'
import { openRefEvent, useLiveEvent } from './runtime'
import { ModuleDisabled } from './runtime'
import { useModuleSettingsTab, CodelabView } from './runtime'
import { ResearchView } from './ResearchView'
import { LibraryView } from './LibraryView'
import { SubjectsView } from './SubjectsView'
import { EnglishView, type EnglishQuestion } from './EnglishView'
import { PracticeHeatmapWidget } from './PracticeHomeWidgets'
import { ReviewCalendar } from './ReviewCalendar'
import { Page, PageHeader } from './runtime'
import { LabView, type LabQuestion } from './LabView'
import type { Pattern } from './algorithmTrace'
import { ProblemSolver } from './ProblemSolver'
import { TodayView, ProblemsView, ListsView } from './ProblemsViews'
import { CardsView, ReviewView } from './CardsViews'
import { InterviewView } from './InterviewView'
import type { Question } from './ExerciseFields'
import { TrainingView } from './TrainingView'
import { MemoryView, type MemoryDraft } from './MemoryView'
import { TutorConsent } from './TutorConsent'
import { TutorView, type TutorPurpose } from './TutorView'
import { KnowledgeView } from './KnowledgeView'
import { MasteryView } from './MasteryView'
import type { RetrySelection } from './api'
import { MistakesView } from './MistakesView'
import { StudyReturn, useStudyReturn } from './studyReturn'
import { useStudyWorkspace } from './studyWorkspace'
import { GoalsView, type Goal, type Attachment, type DraftOrigin } from './GoalsView'
import { ReportsView, type ReportQuestion } from './ReportsView'
import { StudyNavigation, useStudyNavigation, groups, type Entry, type Navigation } from './StudyNavigation'
import { ShareView } from './ShareView'
import { GrowthView } from './GrowthView'
import { StatsView } from './StatsViews'

// 源码视图由宿主通过运行时插槽注入，学习模块不直接依赖源码模块。

export type Tab =
  | 'calendar'
  | 'lab'
  | 'architecture'
  | 'exam'
  | 'diagnosis'
  | 'today'
  | 'tutor'
  | 'memories'
  | 'goals'
  | 'review'
  | 'training'
  | 'mistakes'
  | 'problems'
  | 'lists'
  | 'english'
  | 'subjects'
  | 'library'
  | 'workshop'
  | 'research'
  | 'interview'
  | 'repos'
  | 'recommended'
  | 'knowledge'
  | 'materials'
  | 'cards'
  | 'mastery'
  | 'reports'
  | 'share'
  | 'growth'
  | 'stats'
  | 'settings'
  | 'codelab-settings'

type SolveMode = 'retest' | 'daily' | 'list' | 'review' | 'free'

/**
 * 学习和源码阅读分别启用。任一功能开启时保留侧栏入口，只展示已启用功能的页面。
 */
const NAV: (Entry<Tab> & { feature?: 'practice' | 'codelab' })[] = [
  { id: 'today', label: '今日计划', icon: Flame, group: 'workspace', aliases: '今日学习 专注', feature: 'practice' },
  { id: 'tutor', label: '私人导师', icon: Sparkles, group: 'intelligence', aliases: 'AI 导师', feature: 'practice' },
  { id: 'goals', label: '学习目标', icon: Target, group: 'workspace', feature: 'practice' },
  { id: 'calendar', label: '学习日历', icon: CalendarDays, group: 'workspace', aliases: '复习日历 热力图 到期', feature: 'practice' },
  { id: 'diagnosis', label: '学习诊断', icon: Target, group: 'intelligence', aliases: '起点诊断 测评', feature: 'practice' },
  { id: 'exam', label: '模拟考试', icon: Timer, group: 'training', aliases: '限时考试 组卷', feature: 'practice' },
  { id: 'lab', label: '编程实验室', icon: FileText, group: 'specialty', aliases: '代码 多语言 运行器', feature: 'practice' },
  { id: 'architecture', label: '系统设计', icon: Network, group: 'specialty', aliases: '架构 画板 容量估算 Mermaid', feature: 'practice' },
  { id: 'review', label: '复习队列', icon: RotateCcw, group: 'training', aliases: '复习中心', feature: 'practice' },
  { id: 'training', label: '专项训练', icon: ListChecks, group: 'training', feature: 'practice' },
  { id: 'mistakes', label: '错题本', icon: ListChecks, group: 'training', feature: 'practice' },
  { id: 'problems', label: '题库', icon: BookOpen, group: 'training', aliases: '算法刷题', feature: 'practice' },
  { id: 'lists', label: '题单', icon: ListChecks, group: 'training', feature: 'practice' },
  { id: 'interview', label: '模拟面试', icon: MessageSquare, aliases: '岗位面试 技术面试 多轮面试 复盘', group: 'specialty', feature: 'practice' },
  { id: 'english', label: '英语学习', icon: BookOpen, group: 'specialty', aliases: '生词本 取词 听写 跟读 口语 造句', feature: 'practice' },
  { id: 'workshop', label: '项目实战', icon: FolderGit2, group: 'specialty', aliases: '缓存服务 分阶段验收 教程 挑战 独立 LRU', feature: 'practice' },
  { id: 'subjects', label: '学科模板', icon: Layers, group: 'specialty', aliases: '数学 金融 量化 区块链 计算机 经济 考证 通识 自定义模板', feature: 'practice' },
  { id: 'research', label: '源码研究', icon: Network, group: 'specialty', aliases: '调用路径 闭卷复述 独立还原', feature: 'practice' },
  { id: 'repos', label: '我的仓库', icon: FolderGit2, group: 'specialty', aliases: '源码阅读 codelab', feature: 'codelab' },
  { id: 'recommended', label: '推荐清单', icon: Sparkles, group: 'specialty', aliases: '源码阅读 codelab', feature: 'codelab' },
  { id: 'knowledge', label: '知识图谱', icon: Network, group: 'knowledge', feature: 'practice', aliases: '跨目标 知识检索 前置' },
  { id: 'materials', label: '学习资料', icon: Library, group: 'knowledge', feature: 'practice', aliases: '资料位置 来源定位' },
  { id: 'cards', label: '知识卡片', icon: Layers, group: 'knowledge', feature: 'practice' },
  { id: 'library', label: '学习内容库', icon: Library, group: 'knowledge', aliases: '私有内容 重新学习 解题模板 复述 收藏 卡组 课程', feature: 'practice' },
  { id: 'mastery', label: '知识点掌握度', icon: Award, group: 'knowledge', aliases: '掌握度', feature: 'practice' },
  { id: 'share', label: '学习分享包', icon: Share2, group: 'management', feature: 'practice' },
  { id: 'growth', label: '成长档案', icon: Award, group: 'management', feature: 'practice' },
  { id: 'reports', label: '学习报告', icon: FileText, group: 'management', feature: 'practice' },
  { id: 'stats', label: '学习统计', icon: BarChart3, group: 'management', feature: 'practice' },
  { id: 'memories', label: '导师记忆', icon: BookOpen, group: 'intelligence', feature: 'practice' },
  { id: 'settings', label: '设置', icon: Settings, group: 'management', aliases: '学习设置' },
]
const FEATURE_OF = new Map(NAV.map((n) => [n.id, n.feature]))

/** 手机底栏只显示学习功能，沿用宿主提供的可用入口。详情和解题页不挂载底栏，以免挡住编辑器。 */
const shortcuts = [
  ['today', '今日'], ['goals', '目标'], ['review', '复习'], ['tutor', '导师'],
] as const

/** MobileStudyNav 接收当前页签、已过滤导航、偏好控制器和切页回调，返回手机快捷入口。弹出更多时保持原页挂载，无持久化或请求错误。 */
function MobileStudyNav({ active, items, select, navigation }: { navigation: Navigation; active: Tab; items: typeof NAV; select: (tab: Tab) => void }) {
  const [more, setMore] = useState(false)
  const rest = items.filter(item => !shortcuts.some(([tab]) => tab === item.id))
  return <div className="h-12 shrink-0 sm:hidden">
    {/* 宿主切页会对内容区应用变换。挂到文档根部保持手机栏与视口对齐，右端预留宿主悬浮按钮的触控区域。 */}
    {createPortal(<nav aria-label="学习快捷导航" className="fixed inset-x-0 z-20 grid h-12 grid-cols-5 border-t border-hairline bg-surface pr-16 text-sm sm:hidden"
      style={{ bottom: 'calc(var(--mobile-nav-h, env(safe-area-inset-bottom)) + var(--ticker-h, 0px))' }}>
      {shortcuts.map(([tab, title]) => <button key={tab} aria-current={tab === active ? 'page' : undefined}
        className={tab === active ? 'font-semibold text-primary' : 'text-muted'} onClick={() => select(tab)}>{title}</button>)}
      <button aria-expanded={more} aria-haspopup="dialog" className={rest.some(item => item.id === active) ? 'font-semibold text-primary' : 'text-muted'}
        onClick={() => setMore(true)}>更多</button>
    </nav>, document.body)}
    <Dialog title="更多学习入口" open={more} onClose={() => setMore(false)}>
      {more && <StudyNavigation items={items} active={active} shortcuts={shortcuts.map(([id]) => id)}
        navigation={navigation} select={id => { setMore(false); select(id) }} />}
    </Dialog>
  </div>
}

/** 当前页面、可恢复的站内定位与一次性草稿分开保存，避免将个人文字放入地址。 */
interface View {
  // 一次性的命令仅负责打开确认面板。恢复地址或实时刷新不能重复新建、抽题或开计时。
  shortcut?: 'focus' | 'card' | 'random' | 'knowledge' | 'job'
  // 导师草案只交付一次，不进入地址、持久导航或同步。离开编辑器后不再自动恢复模型输出。
  cardDraft?: { front: string; back: string }
  memoryDraft?: MemoryDraft
  // 跳转只保留学习模块本身的记录号，卡片正文和答案不得进入地址。
  cardID?: string
  // 只传递本模块训练场次号，原件、字幕和工作区授权不进入地址栏。
  paperID?: string
  weakID?: string
  // 只在组件内传递七种固定专题之一。面试入口不携带原作答、代码、模型授权或自动开始指令。
  jobPattern?: Pattern
  pattern?: Pattern
  feedbackID?: string
  retrySelection?: RetrySelection
  mistakeGroups?: boolean
  guided?: boolean
  goalID?: string
  goalDraft?: Goal
  goalOrigin?: DraftOrigin
  goalMaterials?: Attachment[]
  questionDraft?: Question
  reportSession?: string
  reportID?: string
  growthDay?: string
  labPattern?: Pattern
  englishQuestion?: EnglishQuestion
  dictation?: boolean
  labQuestion?: LabQuestion
  reportQuestion?: ReportQuestion
  tutorPurpose?: TutorPurpose
  concept?: string
  scene?: string
  reviewFilter?: ReviewFilter
  tab: Tab
  problem?: { slug: string; mode: SolveMode }
  repo?: { id: string; at?: { file: string; line?: number } }
}

/** 复习筛选属于导航状态。返回题目列表仍保留原筛选，无需同步设备的浏览历史。 */
export type ReviewFilter = 'cards' | 'problems' | 'all'

/** parseView 接收地址片段，返回可识别的学习入口。未知地址返回空，交由外层导航处理。 */
function parseView(raw: string): View | null {
  if (/^lab:(dp|binary|sort|window|bfs|list|tree)$/.test(raw)) return { tab: 'lab', labPattern: raw.slice(4) as Pattern }
  if (raw === 'interview:architecture') return { tab: 'architecture' }
  if (raw === 'interview:job') return { tab: 'interview', shortcut: 'job' }
  if (raw === 'english:dictation') return { tab: 'english', dictation: true }
  if (raw === 'lab') return { tab: 'lab' }
  if (/^cards:[a-z0-9_.-]{1,128}$/i.test(raw)) return { tab: 'cards', cardID: raw.slice(6) }
  if (/^paper:[0-9a-f-]{36}$/i.test(raw)) return { tab: 'training', paperID: raw.slice(6) }
  if (/^weak:[0-9a-f-]{36}$/i.test(raw)) return { tab: 'training', weakID: raw.slice(5) }
  if (/^pattern:(dp|binary|sort|window|bfs|list|tree)$/.test(raw)) return { tab: 'training', pattern: raw.slice(8) as Pattern }
  if (/^feedback:[0-9a-f-]{36}$/i.test(raw)) return { tab: 'training', feedbackID: raw.slice(9) }
  if (/^subjects:[0-9a-f-]{36}$/i.test(raw)) return { tab: 'subjects', goalID: raw.slice(9) }
  if (/^goals:[0-9a-f-]{36}$/i.test(raw)) return { tab: 'goals', goalID: raw.slice(6) }
  if (raw === 'mistakes:groups') return { tab: 'mistakes', mistakeGroups: true }
  if (raw === 'goals:start') return { tab: 'goals', guided: true }
  // 报告内容号与会话号使用不同入口，避免点击历史存档时按最新数据生成预览。
  if (/^report:[0-9a-f]{64}$/.test(raw)) return { tab: 'reports', reportID: raw.slice(7) }
  if (/^growth:[0-9]{4}-[0-9]{2}-[0-9]{2}$/.test(raw)) return { tab: 'growth', growthDay: raw.slice(7) }
  if (raw.startsWith('knowledge:') && raw.length > 10) {
    try { return { tab: 'knowledge', concept: decodeURIComponent(raw.slice(10)) } }
    catch { return { tab: 'knowledge' } }
  }
  if (raw.startsWith('daily:') && raw.length > 6) return { tab: 'problems', problem: { slug: raw.slice(6), mode: 'daily' } }
  if (/^reports:[0-9a-f-]{36}$/i.test(raw)) return { tab: 'reports', reportSession: raw.slice(8) }
  if (raw === 'tutor:diagnose') return { tab: 'tutor', tutorPurpose: 'diagnose' }
  if (raw === 'tutor:route' || raw === 'tutor:exercise') return { tab: 'tutor', tutorPurpose: raw === 'tutor:route' ? 'route' : 'exercise' }
  if (raw.startsWith('training:') && raw.length > 9) return { tab: 'training', concept: raw.slice(9) }
  if (raw.startsWith('mastery:') && raw.length > 8) return { tab: 'mastery', concept: raw.slice(8) }
  if (raw === 'review:cards' || raw === 'review:problems') return { tab: 'review', reviewFilter: raw === 'review:cards' ? 'cards' : 'problems' }
  if (raw.startsWith('retest:') && raw.length > 7) return { tab: 'mistakes', problem: { slug: raw.slice(7), mode: 'retest' } }
  if (raw.startsWith('problem:') && raw.length > 8) return { tab: 'problems', problem: { slug: raw.slice(8), mode: 'free' } }
  if (raw.startsWith('repo:') && raw.length > 5) return { tab: 'repos', repo: { id: raw.slice(5) } }
  if (raw === 'codelab-settings' || FEATURE_OF.has(raw as Tab)) return { tab: raw as Tab }
  return null
}

/** viewHash 接收当前页面，返回可重新打开的地址。全部复习沿用原地址，兼容历史书签。 */
function viewHash(v: View): string {
  if (v.tab === 'lab') return v.labPattern ? 'lab:' + v.labPattern : 'lab'
  if (v.tab === 'architecture') return 'interview:architecture'
  if (v.tab === 'interview' && v.shortcut === 'job') return 'interview:job'
  if (v.cardID) return 'cards:' + v.cardID
  if (v.tab === 'english' && v.dictation) return 'english:dictation'
  if (v.paperID) return 'paper:' + v.paperID
  if (v.weakID) return 'weak:' + v.weakID
  if (v.pattern) return 'pattern:' + v.pattern
  if (v.feedbackID) return 'feedback:' + v.feedbackID
  if (v.tab === 'subjects' && v.goalID) return 'subjects:' + v.goalID
  if (v.tab === 'goals' && v.goalID) return 'goals:' + v.goalID
  if (v.guided) return 'goals:start'
  if (v.tab === 'growth' && v.growthDay) return 'growth:' + v.growthDay
  if (v.tab === 'reports' && v.reportID) return 'report:' + v.reportID
  if (v.tab === 'knowledge' && v.concept) return 'knowledge:' + encodeURIComponent(v.concept)
  if (v.tab === 'reports' && v.reportSession) return 'reports:' + v.reportSession
  if (v.problem) return (v.problem.mode === 'retest' ? 'retest:' : v.problem.mode === 'daily' ? 'daily:' : 'problem:') + v.problem.slug
  if (v.tab === 'mistakes' && v.mistakeGroups) return 'mistakes:groups'
  if (v.repo) return 'repo:' + v.repo.id
  if ((v.tab === 'mastery' || v.tab === 'training') && v.concept) return v.tab + ':' + v.concept
  if (v.tab === 'tutor' && v.tutorPurpose) return 'tutor:' + v.tutorPurpose
  if (v.tab === 'review' && v.reviewFilter && v.reviewFilter !== 'all') return 'review:' + v.reviewFilter
  return v.tab
}

/** PracticeModule 接收活跃状态 active（boolean），返回已开启功能的学习页面。未知页签回退到首个可用入口。 */
export function PracticeModule({ active }: { active: boolean }) {
  const { enabled } = useFeatures()
  const practiceOn = enabled('practice')
  const codelabOn = enabled('codelab')
  const points = useStudyReturn(active && practiceOn)
  const workspace = useStudyWorkspace(active && practiceOn)
  const firstTab: Tab = practiceOn ? 'today' : 'repos'
  const [view, setView] = useState<View>(() => {
    const h = readHash()
    return (h.module === 'practice' && parseView(h.tab)) || { tab: firstTab }
  })
  const [addOpen, setAddOpen] = useState(false)
  const [rev, setRev] = useState(0)
  const navigation = useStudyNavigation(active && practiceOn, rev)

  // 子页面初始化编辑器后删除临时导航载荷。更新不能覆盖用户已经切换到的其他页面。
  useEffect(() => {
    if (view.shortcut) {
      // 岗位面试受本机开放范围约束。导航回执到达前子组件尚未挂载，提前消费会把旧书签改成普通面试。
      if (view.shortcut === 'job' && (!navigation.data || navigation.data.disabled?.job)) return
      if (active) setView(current => current === view ? { tab: view.tab } : current)
      return
    }
    if (view.englishQuestion || view.labQuestion || view.reportQuestion || view.goalDraft || view.questionDraft || view.cardDraft || view.memoryDraft) setView(current => current === view ? { tab: view.tab } : current)
  }, [view, active, navigation.data])

  const setTab = useCallback((tab: Tab) => setView({ tab }), [])
  const reload = useCallback(() => setRev((n) => n + 1), [])
  /** openReview 接收复习分类，更新页面及地址，无返回值或持久化错误。 */
  const openReview = useCallback((reviewFilter: ReviewFilter) => setView({ tab: 'review', reviewFilter }), [])
  /** openMastery 接收知识点和可选场景，更新导航。场景只在当前页面返回时保留，无持久化或网络错误。 */
  const openMastery = useCallback((concept: string, scene?: string) => setView({ tab: 'mastery', concept, scene }), [])
  /** trainInScene 接收知识点、场景和可选的原作答号（均为字符串），打开训练核对页，无返回值或写入。
   * 场景可能含私人项目名称，只在模块内传递。原题预选由训练页重新核实，跳转本身不会生成练习。 */
  const trainInScene = useCallback((concept: string, scene: string, weakID?: string) => setView({ tab: 'training', concept, scene, weakID }), [])
  /** openProblem 接收题目标识与练习模式，保留复测前查看的场景，无返回值或外部请求。 */
  const openProblem = useCallback((slug: string, mode: SolveMode = 'free') => setView((v) => ({ tab: v.tab, mistakeGroups: v.mistakeGroups, concept: v.concept, scene: v.scene, reviewFilter: v.reviewFilter, problem: { slug, mode } })), [])
  const openRepo = useCallback((id: string, at?: { file: string; line?: number }) => setView((v) => ({ tab: v.tab, repo: { id, at } })), [])
  /** closeEntry 无参数，返回原页面并保留当前筛选，无返回值或外部错误。 */
  const closeEntry = useCallback(() => setView((v) => ({ tab: v.tab, mistakeGroups: v.mistakeGroups, concept: v.concept, scene: v.scene, reviewFilter: v.reviewFilter })), [])

  // 「设置」跳转至当前已启用功能的设置项。
  const settingsOf = view.tab === 'codelab-settings' || !practiceOn ? 'codelab' : 'practice'
  useModuleSettingsTab(settingsOf, view.tab === 'codelab-settings' ? 'settings' : view.tab, setTab, view.tab === 'codelab-settings' ? 'repos' : firstTab, reload)
  useLiveEvent((ev) => {
    if (ev.type === 'practice.changed' || ev.type === 'codelab.changed' || ev.type === 'reset') reload()
  })

  useEffect(() => {
    const onHash = () => {
      const h = readHash()
      const next = h.module === 'practice' ? parseView(h.tab) : null
      // 写入地址也会触发监听，此时保留已打开的条目及行号。
      if (next) setView((cur) => (viewHash(cur) === viewHash(next) ? cur : next))
    }
    window.addEventListener('hashchange', onHash)
    return () => window.removeEventListener('hashchange', onHash)
  }, [])

  useEffect(() => {
    if (!active) return
    // 外部深链激活模块时先读取目标，避免旧页面状态覆盖传入的定位。
    const h = readHash()
    const next = h.module === 'practice' ? parseView(h.tab) : null
    if (!view.shortcut && next && viewHash(view) !== viewHash(next)) {
      setView(next)
      return
    }
    writeHash('practice', viewHash(view))
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [active])

  useEffect(() => {
    if (active) writeHash('practice', viewHash(view))
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [view])

  // 宿主导航按题目标识或仓库标识打开单个条目，不读取来源模块的数据。
  useEffect(() => {
    const on = (e: Event) => {
      const d = (e as CustomEvent<{ module: string; ref?: string }>).detail
      if ((d?.module !== 'practice' && d?.module !== 'codelab') || !d.ref) return
      const next = parseView(d.ref)
      if (next?.problem || next?.repo) setView(next)
    }
    const refEv = openRefEvent()
    window.addEventListener(refEv, on)
    return () => window.removeEventListener(refEv, on)
  }, [])

  // 首次加载未完成时只暂停扩展挂载。通用页、旧版题库和源码提供方均可独立工作。
  const limits = useMemo(() => navigation.data ? navigation.data.disabled ?? {} : pendingExtensions, [navigation.data])
  const nav = useMemo(() => NAV.filter(n => !limits[n.id] && (!n.feature || (n.feature === 'practice' ? practiceOn : codelabOn))), [practiceOn, codelabOn, limits])
  const commands = useMemo<CommandItem[]>(
    () => [
      ...(practiceOn ? [{
        id: 'practice.goals.start', category: '页面跳转', title: '创建学习目标', sub: '学习 · 选择学科与示例路线',
        keywords: ['学习引导', '创建目标', '首次使用'], icon: Target, module: 'practice',
        run: () => setView({ tab: 'goals', guided: true }),
      }, {
        id: 'practice.english.dictation', category: '页面跳转', title: '英语盲听写', sub: '学习 · 从生词本抽一句，不预先展示原文',
        keywords: ['生词本', '英语', '听力'], icon: BookOpen, module: 'practice',
        run: () => setView({ tab: 'english', dictation: true }),
      }, {
        id: 'practice.knowledge.find', category: '页面跳转', title: '知识检索', sub: '学习 · 按知识点、目标、步骤或资料位置查找',
        keywords: ['查找知识点', '知识搜索', '来源'], icon: BookOpen, module: 'practice',
        run: () => setView({ tab: 'goals', shortcut: 'knowledge' }),
      }, {
        id: 'practice.focus.25', category: '页面跳转', title: '25 分钟专注', sub: '学习 · 选择今日任务，休息 5 分钟',
        keywords: ['番茄钟', '25分钟', '今日计划'], icon: Timer, module: 'practice',
        run: () => setView({ tab: 'today', shortcut: 'focus' }),
      }, {
        id: 'practice.cards.new', category: '页面跳转', title: '快速制卡', sub: '学习 · 新建知识卡片',
        keywords: ['闪卡', '卡片', '问答'], icon: Layers, module: 'practice',
        run: () => setView({ tab: 'cards', shortcut: 'card' }),
      }, {
        id: 'practice.interview.architecture', category: '页面跳转', title: '系统设计自练', sub: '学习 · 容量估算、架构画板与故障推演',
        keywords: ['系统设计', '架构', 'QPS', 'Mermaid', '故障推演'], icon: FileText, module: 'practice',
        // 无参数，进入本地推演，不自动保存面试。
        run: () => setTab('architecture'),
      }, {
        id: 'practice.interview.job', category: '页面跳转', title: '定制岗位面试', sub: '学习 · 本机多轮问答与自评',
        keywords: ['面试', '技术面试', '岗位训练', '复盘'], icon: MessageSquare, module: 'practice',
        // 无参数，仅打开设置页，不自动开始计时或请求简历。
        run: () => setView({ tab: 'interview', shortcut: 'job' }),
      }, {
        id: 'practice.problems.lab', category: '页面跳转', title: '编程实验室', sub: '学习 · 多语言编程与版本对比',
        keywords: ['代码', '实验', '多语言'], icon: FileText, module: 'practice',
        // 无参数，仅展示编辑器，不执行代码。
        run: () => setTab('lab'),
      }, {
        id: 'practice.problems.random', category: '页面跳转', title: '随机题', sub: '学习 · 从本地题库抽取一题',
        keywords: ['随机一题', '刷题', '抽题'], icon: Shuffle, module: 'practice',
        run: () => setView({ tab: 'problems', shortcut: 'random' }),
      }].filter(item => !limits[commandExtension[item.id]]) : []),
      // 保留实验室和系统设计原有的命令号，避免同一入口在命令面板重复展示。
      ...nav.filter(item => item.id !== 'lab' && item.id !== 'architecture').map((item) => ({
        id: `practice.page.${item.id}`,
        category: '页面跳转',
        title: item.id === 'settings' || item.id === 'stats' ? `学习 · ${item.label}` : item.feature === 'codelab' ? `源码 · ${item.label}` : item.label,
        sub: `学习 · ${groups[item.group]} · ${item.label}`,
        keywords: item.feature === 'codelab' ? ['codelab', '源码', '学习', item.id] : ['practice', '学习', '刷题', item.id, ...(item.aliases?.split(' ') ?? []), ...(item.id === 'today' ? ['继续学习', '专注'] : item.id === 'goals' ? ['创建目标'] : item.id === 'tutor' ? ['导师问答'] : [])],
        icon: item.icon,
        module: 'practice',
        run: () => setTab(item.id),
      })),
    ],
    [nav, setTab, practiceOn, limits],
  )
  useRegisterCommands('practice', commands)

  if (!active) return null

  // 仅开启源码阅读时不调用已关闭的学习服务，保留原有源码菜单与设置入口。
  const sidebar = practiceOn ? <StudyNavigation items={nav} active={view.tab} select={setTab} navigation={navigation} /> : <SidebarNav items={nav} active={view.tab} onSelect={setTab} />
  const feature = view.repo ? 'codelab' : view.problem ? 'practice' : FEATURE_OF.get(view.tab)
  if (feature && !enabled(feature)) return <ModuleDisabled moduleId={feature} nav={sidebar} />

  // 通过旧链接打开已停用的扩展时保留原地址，供恢复开放后再试。分享页仅保留历史与撤销。
  const target = view.shortcut === 'job' ? 'job' : view.pattern ? 'algorithm' : view.tab
  const restricted = !view.problem && !view.repo && (limits[target] || (view.labPattern && limits.algorithm))
  return (
    <ExtensionLimits.Provider value={limits}>
    <PreviewQueue enabled={active && practiceOn}>
    <StudyReturn.Provider value={points}>
    <ShellLayout
      bleed={Boolean(view.problem || view.repo)}
      actions={
        feature === 'codelab' ? (
          <button
            type="button"
            onClick={() => {
              setTab('repos')
              setAddOpen(true)
            }}
            className="ui-btn ui-btn-primary w-full"
          >
            <Plus className="h-3.5 w-3.5" /> 添加源码仓库
          </button>
        ) : undefined
      }
      nav={sidebar}
    >
      <TutorConsent key={view.tab + (view.problem?.slug ?? "")} />
      {restricted && (target !== 'share' || !navigation.data) ? (
        <Page>
          <PageHeader title={!navigation.data ? (navigation.error || '正在确认本机学习能力…') : '本机已停用这项扩展'}
            description="历史记录和草稿仍然保留。可继续通用训练，或在成长档案中查看已有成果。" />
          <div className="flex flex-wrap gap-2">
            <button className="ui-btn ui-btn-primary" onClick={() => setTab('training')}>进入通用训练</button>
            <button className="ui-btn" onClick={() => setTab('growth')}>查看成长档案</button>
            <button className="ui-btn" onClick={navigation.refresh}>重新检查</button>
          </div>
        </Page>
      ) : view.problem ? (
        <ProblemSolver key={view.problem.mode + view.problem.slug} slug={view.problem.slug} mode={view.problem.mode} onBack={closeEntry} onSolved={reload} />
      ) : (
        <Suspense fallback={<div className="ui-skeleton m-6 h-40 rounded-xl" />}>
          {view.repo ? (
            <CodelabView key={view.repo.id} payload={{ view: 'reader', repoId: view.repo.id, start: view.repo.at, rev, onBack: closeEntry, onReload: reload }} />
          ) : (
            <>
              {view.tab === 'today' && <TodayView navigation={navigation} workspace={workspace} quickFocus={view.shortcut === 'focus'} reload={reload} onMastery={openMastery} onReview={openReview} rev={rev} onOpen={openProblem} onOpenRepo={openRepo} onGoTab={setTab} />}
              {view.tab === 'mistakes' && <MistakesView rev={rev} grouped={!!view.mistakeGroups}
                setGrouped={mistakeGroups => setView({ tab: 'mistakes', mistakeGroups })} retest={slug => openProblem(slug, 'retest')} reload={reload} mastery={openMastery}
                feedback={feedbackID => setView({ tab: 'training', feedbackID, mistakeGroups: true })}
                retryGroup={retrySelection => setView({ tab: 'training', retrySelection })} />}
              {view.tab === 'memories' && <MemoryView rev={rev} seed={view.memoryDraft} />}
              {view.tab === 'reports' && <ReportsView rev={rev} key={view.reportID ?? view.reportSession} reportID={view.reportID} session={view.reportSession} open={openMastery} ask={reportQuestion => setView({ tab: 'tutor', reportQuestion })} />}
              {view.tab === 'tutor' && <TutorView englishQuestion={view.englishQuestion} labQuestion={view.labQuestion} reportQuestion={view.reportQuestion} draftMemory={memoryDraft => setView({ tab: 'memories', memoryDraft })} key={view.tutorPurpose} initial={view.tutorPurpose} rev={rev} draftCard={cardDraft => setView({ tab: 'cards', cardDraft })} draftGoal={goalDraft => setView({ tab: 'goals', goalDraft, goalOrigin: 'tutor' })} draftQuestion={questionDraft => setView({ tab: 'training', questionDraft })} />}
              {(view.tab === 'knowledge' || view.tab === 'materials') && <KnowledgeView key={view.tab + (view.concept ?? '')} materials={view.tab === 'materials'}
                rev={rev} initial={view.concept} mastery={openMastery} draft={(goalDraft, goalMaterials) => setView({ tab: 'goals', goalDraft, goalMaterials })} openPoint={concept => setView({ tab: 'knowledge', concept })}
                openGoal={goalID => setView({ tab: 'goals', goalID })} />}
              {view.tab === 'goals' && <GoalsView goalID={view.goalID} clearGoal={() => setTab('goals')} session={workspace} lookup={view.shortcut === 'knowledge'} key={view.guided ? 'start' : 'goals'} finishGuide={view.guided ? () => setTab('today') : undefined} initialDraft={view.goalDraft} initialOrigin={view.goalOrigin} initialMaterials={view.goalMaterials} rev={rev} onReload={reload} onMastery={openMastery} />}
              {(view.tab === 'training' || view.tab === 'exam' || view.tab === 'diagnosis') && <TrainingView
                interview={jobPattern => setView({ tab: 'interview', shortcut: 'job', jobPattern })}
                preset={view.tab === 'exam' ? 'exam' : view.tab === 'diagnosis' ? 'diagnose' : undefined} initialScene={view.scene} paperID={view.paperID} pattern={view.pattern} weakID={view.weakID} fromMistakes={view.mistakeGroups} retrySelection={view.retrySelection} feedbackID={view.feedbackID} initialDraft={view.questionDraft} key={view.tab !== 'training' ? view.tab : view.paperID ? 'paper:' + view.paperID : view.pattern ? 'pattern:' + view.pattern : view.weakID ? 'weak:' + view.weakID : view.feedbackID ?? view.concept} initial={view.concept} rev={rev} reload={reload} mastery={openMastery} />}
              {view.tab === 'mastery' && <MasteryView train={trainInScene} rev={rev} reload={reload} concept={view.concept} scene={view.scene} select={openMastery} goals={() => setTab('goals')} retest={slug => openProblem(slug, 'retest')} />}
              {view.tab === 'calendar' && <Page>
                <PageHeader title="学习日历" description="回看十周内的学习活动，按规划日核对未来复习量。本机待提交的评分尚未计入。" />
                <div className="grid min-w-0 gap-4">
                  <PracticeHeatmapWidget />
                  <ReviewCalendar rev={rev} filter="all" pending={false} expanded />
                  <div className="flex flex-wrap gap-2">
                    <button className="ui-btn" onClick={() => setTab('today')}>今日计划</button>
                    <button className="ui-btn" onClick={() => setTab('review')}>进入复习</button>
                    <button className="ui-btn" onClick={() => setTab('reports')}>按日查看报告</button>
                  </div>
                </div>
              </Page>}
              {view.tab === 'lab' && <LabView key={view.labPattern} pattern={view.labPattern} rev={rev} review={labQuestion => setView({ tab: 'tutor', labQuestion })} />}
              {view.tab === 'problems' && <ProblemsView draw={view.shortcut === 'random'} rev={rev} onOpen={openProblem} />}
              {view.tab === 'lists' && <ListsView rev={rev} onOpen={(s) => openProblem(s, 'list')} />}
              {view.tab === 'cards' && <CardsView quickCard={view.shortcut === 'card'} key={view.cardID} cardID={view.cardID} initialDraft={view.cardDraft} rev={rev} onReload={reload} />}
              {view.tab === 'review' && <ReviewView filter={view.reviewFilter ?? 'all'} setFilter={openReview} rev={rev} onOpenProblem={(s) => openProblem(s, 'review')} onReload={reload} />}
              {view.tab === 'library' && <LibraryView draftGoal={goalDraft => setView({ tab: 'goals', goalDraft, goalOrigin: 'library' })} rev={rev} />}
              {view.tab === 'subjects' && <SubjectsView key={view.goalID} initial={view.goalID} rev={rev} />}
              {view.tab === 'english' && <EnglishView key={view.dictation ? 'dictation' : 'english'} blind={view.dictation} rev={rev} ask={englishQuestion => setView({ tab: 'tutor', englishQuestion })} />}
              {view.tab === 'workshop' && <LabView workshop draftGoal={goalDraft => setView({ tab: 'goals', goalDraft, goalOrigin: 'workshop' })} rev={rev} review={labQuestion => setView({ tab: 'tutor', labQuestion })} />}
              {view.tab === 'research' && <ResearchView draftGoal={goalDraft => setView({ tab: 'goals', goalDraft, goalOrigin: 'research' })} rev={rev} enabled={codelabOn} reload={reload} />}
              {(view.tab === 'interview' || view.tab === 'architecture') && <InterviewView initialPattern={view.jobPattern}
                shortcut={view.tab === 'architecture' ? 'architecture' : view.shortcut}
                leaveDesign={view.tab === 'architecture' ? () => setTab('interview') : undefined} rev={rev} onReload={reload} />}
              {view.tab === 'share' && <ShareView rev={rev} />}
              {view.tab === 'growth' && <GrowthView key={view.growthDay} initialDay={view.growthDay} rev={rev} />}
              {view.tab === 'stats' && <StatsView rev={rev} />}
              {view.tab === 'repos' && (
                <CodelabView
                  payload={{
                    view: 'repos',
                    rev,
                    addOpen,
                    onOpenAdd: () => setAddOpen(true),
                    onCloseAdd: () => setAddOpen(false),
                    onOpen: openRepo,
                    onOpenSettings: () => setTab('codelab-settings'),
                    onReload: reload,
                  }}
                />
              )}
              {view.tab === 'recommended' && (
                <CodelabView
                  payload={{
                    view: 'recommended',
                    onAdded: (repo) => {
                      reload()
                      if (repo.cloned) openRepo(repo.id)
                      else setTab('repos')
                    },
                  }}
                />
              )}
            </>
          )}
        </Suspense>
      )}
      {practiceOn && !view.problem && !view.repo && feature !== 'codelab' &&
        <MobileStudyNav navigation={navigation} key={view.tab} items={nav} active={view.tab} select={setTab} />}
    </ShellLayout>
    </StudyReturn.Provider>
    </PreviewQueue>
    </ExtensionLimits.Provider>
  )
}
