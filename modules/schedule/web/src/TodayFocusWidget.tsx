import React, { useCallback, useEffect, useState } from 'react'
import { ArrowRight, CheckCircle2, Circle, Compass, Loader2, Sparkles } from 'lucide-react'
import type { WorkbenchModuleContext } from '@workbench/sdk'
import { Card, Pill } from '@workbench/ui'
import { plannerApi, todoApi, type DailyPlan, type DailyPlanItem } from './api'
import { openPlanItem, planItemHasTarget, resolveItemTargets } from './planItemLink'
import { PlanTargetChips } from './PlanTargetChips'
import { bindScheduleContext, formatToastCall } from './runtime'

export function TodayFocusHomeWidget({ ctx }: { ctx: WorkbenchModuleContext; span: number }) {
  bindScheduleContext(ctx)
  const [plan, setPlan] = useState<DailyPlan | null>(null)
  const [loading, setLoading] = useState(true)
  const [generating, setGenerating] = useState(false)

  const load = useCallback(async () => {
    try {
      const res = await plannerApi.getPlan('today')
      setPlan(res.plan)
    } catch {
      // ignore initial empty state
    } finally {
      setLoading(false)
    }
  }, [])

  useEffect(() => {
    void load()
    return ctx.events.subscribe((ev) => {
      if (ev.type === 'schedule.changed' || ev.type === 'todos.changed' || ev.type === 'practice.changed') {
        void load()
      }
    })
  }, [ctx.events, load])

  const generateNow = async () => {
    setGenerating(true)
    try {
      const next = await plannerApi.generate({})
      setPlan(next)
      formatToastCall(ctx, '已生成今日聚焦计划')
    } catch (e: any) {
      formatToastCall(ctx, e.message || '生成失败', true)
    } finally {
      setGenerating(false)
    }
  }

  const toggleItem = async (it: DailyPlanItem) => {
    if (!it.todo_id) {
      ctx.navigate({ module: 'schedule', tab: 'today' })
      return
    }
    try {
      await todoApi.toggle(it.todo_id, !it.done)
      void load()
    } catch (e: any) {
      formatToastCall(ctx, e.message || '操作失败', true)
    }
  }

  const visibleItems = (plan?.items || []).filter((it) => !it.dismissed).slice(0, 4)
  const doneCount = visibleItems.filter((it) => it.done).length

  return (
    <Card
      title="今日专注"
      subtitle={plan?.summary || '从日程、待办与远短期目标中提炼今天最重要的 3~5 件事'}
      action={
        <div className="flex items-center gap-2">
          {visibleItems.length > 0 && (
            <Pill tone={doneCount === visibleItems.length ? 'ok' : 'info'} label={`${doneCount}/${visibleItems.length} 已完成`} />
          )}
          <button
            type="button"
            className="ui-btn ui-btn-sm"
            onClick={() => ctx.navigate({ module: 'schedule', tab: 'today' })}
          >
            <span>打开规划</span>
            <ArrowRight className="h-3.5 w-3.5" />
          </button>
        </div>
      }
    >
      {loading ? (
        <div className="space-y-2.5 py-2">
          <div className="ui-skeleton h-4 w-3/4" />
          <div className="ui-skeleton h-4 w-1/2" />
        </div>
      ) : visibleItems.length === 0 ? (
        <div className="flex flex-wrap items-center justify-between gap-3 rounded-lg border border-dashed border-hairline bg-surface-subtle/60 p-3.5">
          <div className="text-[13px] text-muted">今天还没有生成聚焦清单，可一键根据待办与目标自动生成。</div>
          <div className="flex items-center gap-2">
            <button
              type="button"
              className="ui-btn ui-btn-sm ui-btn-primary"
              disabled={generating}
              onClick={() => void generateNow()}
            >
              {generating ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Sparkles className="h-3.5 w-3.5" />}
              <span>生成今日聚焦</span>
            </button>
            <button
              type="button"
              className="ui-btn ui-btn-sm"
              onClick={() => ctx.navigate({ module: 'schedule', tab: 'todos' })}
            >
              <Compass className="h-3.5 w-3.5" />
              <span>管理待办</span>
            </button>
          </div>
        </div>
      ) : (
        <div className="space-y-1.5">
          {visibleItems.map((it) => {
            const targets = resolveItemTargets(it)
            const openable = planItemHasTarget(it)
            const open = () => openPlanItem(it).catch((e: any) => formatToastCall(ctx, e?.message || '打开失败', true))
            return (
              <div
                key={it.id}
                className="flex items-start gap-2.5 rounded-md px-2.5 py-2 transition-colors hover:bg-surface-strong/60"
              >
                <button
                  type="button"
                  onClick={() => void toggleItem(it)}
                  className="mt-0.5 shrink-0 text-muted hover:text-primary"
                  aria-label={it.done ? '标记未完成' : '标记已完成'}
                >
                  {it.done ? <CheckCircle2 className="h-4 w-4 text-tone-ok" /> : <Circle className="h-4 w-4" />}
                </button>
                <div
                  className={`group min-w-0 flex-1 ${openable ? 'cursor-pointer' : ''}`}
                  role={openable ? 'button' : undefined}
                  tabIndex={openable ? 0 : undefined}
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
                  <div
                    className={`truncate text-[13px] font-medium ${it.done ? 'text-muted line-through' : 'text-ink'} ${
                      openable ? 'group-hover:text-primary group-hover:underline' : ''
                    }`}
                  >
                    {it.is_top && (
                      <span className="mr-1.5 inline-block rounded bg-primary-soft px-1.5 py-0.5 text-[10.5px] font-semibold text-primary">
                        TOP 1
                      </span>
                    )}
                    {it.title}
                  </div>
                  {it.reason && <div className="truncate text-[11.5px] text-muted">{it.reason}</div>}
                  {targets.length > 0 && (
                    <PlanTargetChips
                      targets={targets}
                      compact
                      className="mt-1"
                      onError={(e) => formatToastCall(ctx, e.message || '打开失败', true)}
                    />
                  )}
                </div>
                <span className="mt-0.5 shrink-0 font-mono text-[11.5px] tabular-nums text-muted">{it.est_minutes}m</span>
              </div>
            )
          })}
        </div>
      )}
    </Card>
  )
}
