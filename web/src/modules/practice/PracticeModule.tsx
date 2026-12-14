import { useCallback, useEffect, useMemo, useState } from 'react'
import { BarChart3, BookOpen, Flame, Layers, ListChecks, MessageSquare, RotateCcw, Settings } from 'lucide-react'
import { ShellLayout, SidebarNav, type NavItem } from '../../shell/Layout'
import { initialTab, readHash, writeHash } from '../../shell/hash'
import { useRegisterCommands, type CommandItem } from '../../shell/context'
import { OPEN_REF_EVENT, useLiveEvent } from '../../shell/live'
import { Pill, Tag } from '../../ui/kit'
import { Widget } from '../../workbench/HomeWidgets'
import { ProblemSolver } from './ProblemSolver'
import { practiceApi, type TodayPlan } from './api'
import { DIFF_META } from './shared'
import { TodayView, ProblemsView, ListsView } from './ProblemsViews'
import { CardsView, ReviewView } from './CardsViews'
import { InterviewView } from './InterviewView'
import { StatsView } from './StatsViews'
import { useModuleSettingsTab } from '../../components/settings/useModuleSettingsTab'

export type Tab = 'today' | 'problems' | 'lists' | 'cards' | 'review' | 'interview' | 'stats' | 'settings'
const VALID_TABS: readonly Tab[] = ['today', 'problems', 'lists', 'cards', 'review', 'interview', 'stats', 'settings']

const NAV: NavItem<Tab>[] = [
  { id: 'today', label: '今日计划', icon: Flame, section: '练习' },
  { id: 'problems', label: '题库', icon: BookOpen, section: '练习' },
  { id: 'lists', label: '题单', icon: ListChecks, section: '练习' },
  { id: 'interview', label: '模拟面试', icon: MessageSquare, section: '练习' },
  { id: 'cards', label: '知识卡片', icon: Layers, section: '沉淀与复习' },
  { id: 'review', label: '复习队列', icon: RotateCcw, section: '沉淀与复习' },
  { id: 'stats', label: '统计', icon: BarChart3, section: '管理' },
  { id: 'settings', label: '设置', icon: Settings, section: '管理' },
]

export function PracticeModule({ active }: { active: boolean }) {
  const [tab, setTab] = useState<Tab>(() => initialTab('practice', VALID_TABS, 'today'))
  const [activeSlug, setActiveSlug] = useState<string | null>(null)
  const [activeMode, setActiveMode] = useState<'daily' | 'list' | 'review' | 'free'>('free')
  const [rev, setRev] = useState(0)

  const reload = useCallback(() => setRev((n) => n + 1), [])
  // 「设置」 opens 设置 › this module in the settings center.
  useModuleSettingsTab('practice', tab, setTab, 'today', reload)
  useLiveEvent((ev) => {
    if (ev.type === 'practice.changed' || ev.type === 'reset') reload()
  })

  useEffect(() => {
    const onHash = () => {
      const h = readHash()
      if (h.module === 'practice' && VALID_TABS.includes(h.tab as Tab)) {
        setActiveSlug(null)
        setTab(h.tab as Tab)
      }
    }
    window.addEventListener('hashchange', onHash)
    return () => window.removeEventListener('hashchange', onHash)
  }, [])

  useEffect(() => {
    if (active) writeHash('practice', tab)
  }, [active, tab])

  // Links to one problem (e.g. from 今日规划): {module:'practice', ref:'problem:<slug>'}.
  useEffect(() => {
    const on = (e: Event) => {
      const d = (e as CustomEvent<{ module: string; ref?: string }>).detail
      if (d?.module !== 'practice' || !d.ref?.startsWith('problem:')) return
      const slug = d.ref.slice('problem:'.length)
      if (!slug) return
      setTab('problems')
      setActiveMode('free')
      setActiveSlug(slug)
    }
    window.addEventListener(OPEN_REF_EVENT, on)
    return () => window.removeEventListener(OPEN_REF_EVENT, on)
  }, [])

  const commands = useMemo<CommandItem[]>(
    () =>
      NAV.map((item) => ({
        id: `practice.page.${item.id}`,
        category: '页面跳转',
        title: item.id === 'settings' || item.id === 'stats' ? `学习 · ${item.label}` : item.label,
        sub: `学习 · ${item.label}`,
        keywords: ['practice', '学习', '刷题', item.id],
        icon: item.icon,
        module: 'practice',
        run: () => {
          setActiveSlug(null)
          setTab(item.id)
        },
      })),
    [],
  )
  useRegisterCommands('practice', commands)

  if (!active) return null

  const openProblem = (slug: string, mode: 'daily' | 'list' | 'review' | 'free' = 'free') => {
    setActiveSlug(slug)
    setActiveMode(mode)
  }

  return (
    <ShellLayout
      bleed={Boolean(activeSlug)}
      nav={
        <SidebarNav
          items={NAV}
          active={tab}
          onSelect={(next) => {
            setActiveSlug(null)
            setTab(next)
          }}
        />
      }
    >
      {activeSlug ? (
        <ProblemSolver slug={activeSlug} mode={activeMode} onBack={() => setActiveSlug(null)} onSolved={reload} />
      ) : (
        <>
          {tab === 'today' && <TodayView rev={rev} onOpen={(s, m) => openProblem(s, m)} onGoTab={setTab} />}
          {tab === 'problems' && <ProblemsView rev={rev} onOpen={(s) => openProblem(s, 'free')} />}
          {tab === 'lists' && <ListsView rev={rev} onOpen={(s) => openProblem(s, 'list')} />}
          {tab === 'cards' && <CardsView rev={rev} onReload={reload} />}
          {tab === 'review' && <ReviewView rev={rev} onOpenProblem={(s) => openProblem(s, 'review')} onReload={reload} />}
          {tab === 'interview' && <InterviewView rev={rev} onReload={reload} />}
          {tab === 'stats' && <StatsView rev={rev} />}
        </>
      )}
    </ShellLayout>
  )
}

// ---------------------------------------------------------------- Today

export function PracticeTodayWidget({ active = true }: { active?: boolean }) {
  const [plan, setPlan] = useState<TodayPlan | null>(null)
  const load = useCallback(() => {
    if (!active) return
    practiceApi.today().then(setPlan).catch(() => {})
  }, [active])
  useEffect(load, [load])
  useLiveEvent((ev) => {
    if (ev.type === 'practice.changed' || ev.type === 'reset') load()
  })

  return (
    <Widget
      title="今日学习"
      icon={Flame}
      iconTone="text-primary bg-primary-soft border-primary/20"
      href="#practice/today"
      linkLabel="进入学习"
      meta={
        plan && (
          <span className="font-mono text-[11px] font-normal tabular-nums text-muted">
            {plan.daily_done}/{plan.items.length} · 连续 {plan.streak} 天
          </span>
        )
      }
    >
      <div className="flex flex-1 flex-col gap-3 p-4">
        <div className="grid grid-cols-2 gap-2.5">
          <a
            href="#practice/review"
            className="rounded-lg border border-hairline-soft bg-surface px-3 py-2 transition-colors hover:border-hairline-strong"
          >
            <div className="text-[11px] text-muted">待复习题目</div>
            <div className={`mt-0.5 font-mono text-[16px] font-semibold tabular-nums ${(plan?.due_problems ?? 0) > 0 ? 'text-tone-warn' : 'text-ink'}`}>
              {plan?.due_problems ?? 0}
            </div>
          </a>
          <a
            href="#practice/review"
            className="rounded-lg border border-hairline-soft bg-surface px-3 py-2 transition-colors hover:border-hairline-strong"
          >
            <div className="text-[11px] text-muted">待复习卡片</div>
            <div className={`mt-0.5 font-mono text-[16px] font-semibold tabular-nums ${(plan?.due_cards ?? 0) > 0 ? 'text-primary' : 'text-ink'}`}>
              {plan?.due_cards ?? 0}
            </div>
          </a>
        </div>

        {!plan ? (
          <div className="space-y-1.5">
            <div className="ui-skeleton h-7" />
            <div className="ui-skeleton h-7" />
          </div>
        ) : plan.items.length === 0 ? (
          <div className="py-4 text-center text-[12px] text-muted">今日暂无推荐题目</div>
        ) : (
          <div className="divide-y divide-hairline-soft">
            {plan.items.map((it) => {
              const dm = DIFF_META[it.difficulty]
              return (
                <a
                  key={it.slug}
                  href="#practice/today"
                  className="ui-row-hover flex items-center justify-between gap-2 rounded-md px-1.5 py-2 text-[13px]"
                >
                  <span className="truncate text-ink">{it.title_cn || it.title}</span>
                  {it.done_today ? (
                    <Pill tone="ok">已完成</Pill>
                  ) : dm ? (
                    <Tag>{dm.label}</Tag>
                  ) : (
                    <Tag>{it.difficulty}</Tag>
                  )}
                </a>
              )
            })}
          </div>
        )}
      </div>
    </Widget>
  )
}
