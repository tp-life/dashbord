import { Suspense, useCallback, useEffect, useMemo, useState } from 'react'
import { BarChart3, BookOpen, Flame, FolderGit2, Layers, ListChecks, MessageSquare, Plus, RotateCcw, Settings, Sparkles, Target } from 'lucide-react'
import { ShellLayout, SidebarNav, type NavItem } from './runtime'
import { readHash, writeHash } from './runtime'
import { useRegisterCommands, type CommandItem } from './runtime'
import { useFeatures } from './runtime'
import { openRefEvent, useLiveEvent } from './runtime'
import { ModuleDisabled } from './runtime'
import { useModuleSettingsTab, CodelabView } from './runtime'
import { ProblemSolver } from './ProblemSolver'
import { TodayView, ProblemsView, ListsView } from './ProblemsViews'
import { CardsView, ReviewView } from './CardsViews'
import { InterviewView } from './InterviewView'
import { GoalsView } from './GoalsView'
import { StatsView } from './StatsViews'

// Codelab views are injected via ./runtime so practice stays decoupled from codelab.

export type Tab =
  | 'today'
  | 'goals'
  | 'review'
  | 'problems'
  | 'lists'
  | 'interview'
  | 'repos'
  | 'recommended'
  | 'cards'
  | 'stats'
  | 'settings'
  | 'codelab-settings'

type SolveMode = 'daily' | 'list' | 'review' | 'free'

/**
 * 学习 hosts two features with separate switches: practice (刷题与卡片) and codelab (源码阅读). Either one
 * keeps the module in the sidebar; pages of a disabled feature are left out of the navigation.
 */
const NAV: (NavItem<Tab> & { feature?: 'practice' | 'codelab' })[] = [
  { id: 'today', label: '今日计划', icon: Flame, section: '今日', feature: 'practice' },
  { id: 'goals', label: '学习目标', icon: Target, section: '今日', feature: 'practice' },
  { id: 'review', label: '复习队列', icon: RotateCcw, section: '今日', feature: 'practice' },
  { id: 'problems', label: '题库', icon: BookOpen, section: '刷题', feature: 'practice' },
  { id: 'lists', label: '题单', icon: ListChecks, section: '刷题', feature: 'practice' },
  { id: 'interview', label: '模拟面试', icon: MessageSquare, section: '刷题', feature: 'practice' },
  { id: 'repos', label: '我的仓库', icon: FolderGit2, section: '源码', feature: 'codelab' },
  { id: 'recommended', label: '推荐清单', icon: Sparkles, section: '源码', feature: 'codelab' },
  { id: 'cards', label: '知识卡片', icon: Layers, section: '沉淀', feature: 'practice' },
  { id: 'stats', label: '统计', icon: BarChart3, section: '沉淀', feature: 'practice' },
  { id: 'settings', label: '设置', icon: Settings, section: '管理' },
]
const FEATURE_OF = new Map(NAV.map((n) => [n.id, n.feature]))

/** What is on screen: a page, or one problem / repository opened from a page. */
interface View {
  tab: Tab
  problem?: { slug: string; mode: SolveMode }
  repo?: { id: string; at?: { file: string; line?: number } }
}

/** "problem:<slug>" and "repo:<id>" address one entry; everything else is a page. */
function parseView(raw: string): View | null {
  if (raw.startsWith('problem:') && raw.length > 8) return { tab: 'problems', problem: { slug: raw.slice(8), mode: 'free' } }
  if (raw.startsWith('repo:') && raw.length > 5) return { tab: 'repos', repo: { id: raw.slice(5) } }
  if (raw === 'codelab-settings' || FEATURE_OF.has(raw as Tab)) return { tab: raw as Tab }
  return null
}

const viewHash = (v: View): string => (v.problem ? `problem:${v.problem.slug}` : v.repo ? `repo:${v.repo.id}` : v.tab)

/** PracticeModule 接收活跃状态 active（boolean），返回已开启功能的学习页面。未知页签回退到首个可用入口。 */
export function PracticeModule({ active }: { active: boolean }) {
  const { enabled } = useFeatures()
  const practiceOn = enabled('practice')
  const codelabOn = enabled('codelab')
  const firstTab: Tab = practiceOn ? 'today' : 'repos'
  const [view, setView] = useState<View>(() => {
    const h = readHash()
    return (h.module === 'practice' && parseView(h.tab)) || { tab: firstTab }
  })
  const [addOpen, setAddOpen] = useState(false)
  const [rev, setRev] = useState(0)

  const setTab = useCallback((tab: Tab) => setView({ tab }), [])
  const reload = useCallback(() => setRev((n) => n + 1), [])
  const openProblem = useCallback((slug: string, mode: SolveMode = 'free') => setView((v) => ({ tab: v.tab, problem: { slug, mode } })), [])
  const openRepo = useCallback((id: string, at?: { file: string; line?: number }) => setView((v) => ({ tab: v.tab, repo: { id, at } })), [])
  const closeEntry = useCallback(() => setView((v) => ({ tab: v.tab })), [])

  // 「设置」 opens the settings center, at the feature that is switched on.
  const settingsOf = view.tab === 'codelab-settings' || !practiceOn ? 'codelab' : 'practice'
  useModuleSettingsTab(settingsOf, view.tab === 'codelab-settings' ? 'settings' : view.tab, setTab, view.tab === 'codelab-settings' ? 'repos' : firstTab, reload)
  useLiveEvent((ev) => {
    if (ev.type === 'practice.changed' || ev.type === 'codelab.changed' || ev.type === 'reset') reload()
  })

  useEffect(() => {
    const onHash = () => {
      const h = readHash()
      const next = h.module === 'practice' ? parseView(h.tab) : null
      // The address also changes because of writeHash below: keep the open entry (and its line) then.
      if (next) setView((cur) => (viewHash(cur) === viewHash(next) ? cur : next))
    }
    window.addEventListener('hashchange', onHash)
    return () => window.removeEventListener('hashchange', onHash)
  }, [])

  useEffect(() => {
    if (!active) return
    // Becoming active through a deep link (e.g. #practice/problem:<slug>): follow it instead of overwriting it.
    const h = readHash()
    const next = h.module === 'practice' ? parseView(h.tab) : null
    if (next && viewHash(view) !== viewHash(next)) {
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

  // Links to one entry (e.g. from 今日规划): {module:'practice', ref:'problem:<slug>'} or {module:'codelab', ref:'repo:<id>'}.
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

  const nav = useMemo(() => NAV.filter((n) => !n.feature || (n.feature === 'practice' ? practiceOn : codelabOn)), [practiceOn, codelabOn])
  const commands = useMemo<CommandItem[]>(
    () =>
      nav.map((item) => ({
        id: `practice.page.${item.id}`,
        category: '页面跳转',
        title: item.id === 'settings' || item.id === 'stats' ? `学习 · ${item.label}` : item.feature === 'codelab' ? `源码 · ${item.label}` : item.label,
        sub: `学习 · ${item.section} · ${item.label}`,
        keywords: item.feature === 'codelab' ? ['codelab', '源码', '学习', item.id] : ['practice', '学习', '刷题', item.id],
        icon: item.icon,
        module: 'practice',
        run: () => setTab(item.id),
      })),
    [nav, setTab],
  )
  useRegisterCommands('practice', commands)

  if (!active) return null

  const sidebar = <SidebarNav items={nav} active={view.tab} onSelect={setTab} />
  const feature = view.repo ? 'codelab' : view.problem ? 'practice' : FEATURE_OF.get(view.tab)
  if (feature && !enabled(feature)) return <ModuleDisabled moduleId={feature} nav={sidebar} />

  return (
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
      {view.problem ? (
        <ProblemSolver key={view.problem.slug} slug={view.problem.slug} mode={view.problem.mode} onBack={closeEntry} onSolved={reload} />
      ) : (
        <Suspense fallback={<div className="ui-skeleton m-6 h-40 rounded-xl" />}>
          {view.repo ? (
            <CodelabView key={view.repo.id} payload={{ view: 'reader', repoId: view.repo.id, start: view.repo.at, rev, onBack: closeEntry, onReload: reload }} />
          ) : (
            <>
              {view.tab === 'today' && <TodayView rev={rev} onOpen={openProblem} onOpenRepo={openRepo} onGoTab={setTab} />}
              {view.tab === 'goals' && <GoalsView rev={rev} onReload={reload} />}
              {view.tab === 'problems' && <ProblemsView rev={rev} onOpen={openProblem} />}
              {view.tab === 'lists' && <ListsView rev={rev} onOpen={(s) => openProblem(s, 'list')} />}
              {view.tab === 'cards' && <CardsView rev={rev} onReload={reload} />}
              {view.tab === 'review' && <ReviewView rev={rev} onOpenProblem={(s) => openProblem(s, 'review')} onReload={reload} />}
              {view.tab === 'interview' && <InterviewView rev={rev} onReload={reload} />}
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
    </ShellLayout>
  )
}
