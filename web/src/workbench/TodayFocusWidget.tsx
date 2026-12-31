import { lazy, Suspense, useCallback, useEffect, useRef, useState } from 'react'
import { Check, CheckCircle2, Circle, Clock, Compass, Loader2, Sparkles, Target, Zap } from 'lucide-react'
import { Widget } from '@workbench/ui'
import { useLiveEvent, useShellChrome } from '@workbench/shell'
import { planApi } from '@workbench-modules/projects/api'
import { plannerApi, todoApi, type DailyPlan, type DailyPlanItem } from '@workbench-modules/schedule/api'
import { openPlanItem, planItemHasTarget, resolveItemTargets } from '@workbench-modules/schedule/planItemLink'
import { PlanTargetChips } from '@workbench-modules/schedule/PlanTargetChips'
import { invalidateWidgetCache, isWidgetCacheFresh, readWidgetCache, writeWidgetCache } from './widgetCache'

const WhatNowModal = lazy(() => import('@workbench-modules/schedule/WhatNowModal').then((m) => ({ default: m.WhatNowModal })))

/** Home workbench card: today's goal-driven focus list + instant "What Now?" launcher. */
export function TodayFocusWidget({ active }: { active: boolean }) {
  const { notify } = useShellChrome()
  const [plan, setPlan] = useState<DailyPlan | null | undefined>(() => readWidgetCache<DailyPlan | null>('today-focus'))
  const [generating, setGenerating] = useState(false)
  const [busyId, setBusyId] = useState<string | null>(null)
  const [whatNowOpen, setWhatNowOpen] = useState(false)

  const abortRef = useRef<AbortController | null>(null)
  const load = useCallback((force = false) => {
    if (!force && isWidgetCacheFresh('today-focus', 15_000)) return
    abortRef.current?.abort()
    const ctl = new AbortController()
    abortRef.current = ctl
    plannerApi.getPlan('today', ctl.signal).then(
      (r) => {
        if (ctl.signal.aborted) return
        writeWidgetCache('today-focus', r.plan)
        setPlan(r.plan)
      },
      () => {
        if (!ctl.signal.aborted) setPlan((p) => (p === undefined ? null : p))
      },
    )
  }, [])

  useEffect(() => {
    if (!active) {
      abortRef.current?.abort()
      return
    }
    load(false)
    return () => abortRef.current?.abort()
  }, [active, load])

  useLiveEvent((m) => {
    if (m.type === 'schedule.changed' || m.type === 'todos.changed' || m.type === 'practice.changed' || m.type === 'reset') {
      invalidateWidgetCache('today-focus')
      if (active) load(true)
    }
  })

  const generate = async () => {
    setGenerating(true)
    try {
      const p = await plannerApi.generate({})
      writeWidgetCache('today-focus', p)
      setPlan(p)
      notify(p.model === 'rule-fallback' ? '已用本地规则生成今日聚焦清单' : '已为您生成今日聚焦计划')
    } catch (e: any) {
      notify(e.message || '规划失败', true)
    } finally {
      setGenerating(false)
    }
  }

  const adopt = async (item: DailyPlanItem) => {
    if (!plan) return
    setBusyId(item.id)
    try {
      const p = await plannerApi.adopt(plan.plan_date, { item_ids: [item.id] })
      writeWidgetCache('today-focus', p)
      setPlan(p)
      notify(`已采纳「${item.title}」`)
    } catch (e: any) {
      notify(e.message || '采纳失败', true)
    } finally {
      setBusyId(null)
    }
  }

  const toggleDone = async (item: DailyPlanItem) => {
    setBusyId(item.id)
    try {
      if (item.todo_id) {
        await todoApi.toggle(item.todo_id, !item.done)
      } else if (item.source_kind === 'project_task' && item.source_id) {
        const tasks = await todoApi.projectTasks({ status: 'all' })
        const tk = tasks.find((t) => t.id === item.source_id)
        if (tk) {
          await planApi.moveTasks(tk.project_id, item.done ? 'todo' : 'done', [tk.id])
        }
      }
      load(true)
    } catch (e: any) {
      notify(e.message || '更新失败', true)
    } finally {
      setBusyId(null)
    }
  }

  const visible = (plan?.items || []).filter((i) => !i.dismissed)
  const doneCount = visible.filter((i) => i.done).length

  return (
    <>
      <Widget
        title="我的一天"
        icon={Target}
        iconTone="bg-primary-soft text-primary border-tone-info-line/70"
        href="#schedule/today"
        linkLabel="打开我的一天"
        meta={
          visible.length > 0 ? (
            <span className="rounded-full bg-surface-sunken px-1.5 py-0.5 font-mono text-[10.5px] tabular-nums text-muted">
              {doneCount}/{visible.length}
            </span>
          ) : undefined
        }
        actions={
          <button
            type="button"
            className="inline-flex h-6 items-center gap-1 rounded-md border border-hairline bg-surface px-2 text-[11.5px] font-medium text-ink hover:bg-surface-strong"
            onClick={() => setWhatNowOpen(true)}
            title="按当前空闲时长与精力推荐下一步"
          >
            <Zap className="h-3 w-3 text-primary" /> 现在干嘛？
          </button>
        }
      >
        <div className="flex flex-1 flex-col p-3.5">
          {plan === undefined ? (
            <div className="space-y-2.5 py-2" aria-busy="true">
              <div className="ui-skeleton h-4 w-3/4" />
              <div className="ui-skeleton h-4 w-1/2" />
            </div>
          ) : visible.length === 0 ? (
            <div className="flex flex-1 flex-col items-center justify-center gap-2.5 py-5 text-center">
              <p className="max-w-xs text-[12.5px] text-muted">还没决定今天做什么？结合你的远期/短期目标与笔记记忆排个清单吧。</p>
              <div className="flex items-center gap-2">
                <button type="button" className="ui-btn ui-btn-primary h-7 px-3 text-[12px]" disabled={generating} onClick={() => void generate()}>
                  {generating ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Sparkles className="h-3.5 w-3.5" />}
                  规划今日
                </button>
                <a href="#schedule/goals" className="ui-btn h-7 px-2.5 text-[12px]">
                  设置目标
                </a>
              </div>
            </div>
          ) : (
            <div className="space-y-2">
              {plan?.summary && <p className="line-clamp-2 text-[12px] text-muted">{plan.summary}</p>}
              <ul className="divide-y divide-hairline-soft">
                {visible.slice(0, 5).map((item) => {
                  const targets = resolveItemTargets(item)
                  const openable = planItemHasTarget(item)
                  const open = () => openPlanItem(item).catch((e: any) => notify(e?.message || '打开失败', true))
                  const canCheck = item.adopted && (!!item.todo_id || (item.source_kind === 'project_task' && !!item.source_id))
                  return (
                    <li key={item.id} className="flex items-start gap-2.5 py-2 first:pt-1 last:pb-0">
                      {canCheck ? (
                        <button
                          type="button"
                          disabled={busyId === item.id}
                          onClick={() => void toggleDone(item)}
                          className={`mt-0.5 shrink-0 ${item.done ? 'text-tone-ok' : 'text-muted hover:text-primary'}`}
                          title={item.done ? '取消完成' : '标记完成'}
                        >
                          {item.done ? <CheckCircle2 className="h-4 w-4" /> : <Circle className="h-4 w-4" />}
                        </button>
                      ) : (
                        <button
                          type="button"
                          disabled={busyId === item.id}
                          onClick={() => void adopt(item)}
                          className="mt-0.5 flex h-4 w-4 shrink-0 items-center justify-center rounded border border-dashed border-primary/60 text-primary hover:bg-primary-soft"
                          title="采纳并加入今日待办"
                        >
                          {busyId === item.id ? <Loader2 className="h-2.5 w-2.5 animate-spin" /> : <Check className="h-2.5 w-2.5" />}
                        </button>
                      )}
                      <div
                        className={`group min-w-0 flex-1 ${openable ? 'cursor-pointer' : ''}`}
                        role={openable ? 'button' : undefined}
                        tabIndex={openable ? 0 : undefined}
                        title={openable ? '打开对应事项' : undefined}
                        onClick={openable ? open : undefined}
                        onKeyDown={
                          openable
                            ? (e) => {
                                if (e.key === 'Enter' || e.key === ' ') {
                                  e.preventDefault()
                                  void open()
                                }
                              }
                            : undefined
                        }
                      >
                        <div className="flex items-center gap-1.5">
                          {item.is_top && <span className="shrink-0 rounded bg-primary-soft px-1.5 py-0.5 text-[10px] font-semibold text-primary-ink">TOP 1</span>}
                          <span
                            className={`truncate text-[13px] ${item.done ? 'text-muted line-through' : 'font-medium text-ink'} ${
                              openable ? 'group-hover:text-primary group-hover:underline' : ''
                            }`}
                          >
                            {item.title}
                          </span>
                        </div>
                        <div className="mt-0.5 flex flex-wrap items-center gap-2 text-[11px] text-muted">
                          <span className="inline-flex items-center gap-0.5 font-mono">
                            <Clock className="h-2.5 w-2.5" /> {item.est_minutes}m
                          </span>
                          {item.goal_title && (
                            <span className="inline-flex items-center gap-0.5 truncate text-primary-ink">
                              <Compass className="h-2.5 w-2.5 shrink-0" /> {item.goal_title}
                            </span>
                          )}
                          {!item.adopted && <span className="text-tone-info">待采纳</span>}
                        </div>
                        {targets.length > 0 && (
                          <PlanTargetChips
                            targets={targets}
                            compact
                            className="mt-1.5"
                            onError={(e) => notify(e.message || '打开失败', true)}
                          />
                        )}
                      </div>
                    </li>
                  )
                })}
              </ul>
            </div>
          )}
        </div>
      </Widget>
      {whatNowOpen && (
        <Suspense fallback={null}>
          <WhatNowModal onClose={() => setWhatNowOpen(false)} onTodoAdded={() => load(true)} />
        </Suspense>
      )}
    </>
  )
}
