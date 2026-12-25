import { useCallback, useEffect, useMemo, useState } from 'react'
import {
  CalendarPlus,
  Check,
  CheckCircle2,
  ChevronLeft,
  ChevronRight,
  Circle,
  ArrowUpRight,
  Clock,
  Compass,
  Lightbulb,
  Loader2,
  RefreshCw,
  Settings2,
  Sparkles,
  Target,
  X,
  Zap,
} from 'lucide-react'
import { useShell, useLiveEvent } from './runtime'
import { planApi } from './bridges'
import {
  PLANNER_SOURCE_META,
  localDateKey,
  plannerApi,
  todoApi,
  type DailyPlan,
  type DailyPlanItem,
  type PlannerSettingsResponse,
  type PlannerSources,
} from './api'
import { PlannerSettingsModal } from './PlannerSettingsModal'
import { formatTargetLabel, openPlanItem, planItemHasTarget, resolveItemTargets } from './planItemLink'
import { PlanTargetChips } from './PlanTargetChips'
import { WhatNowModal } from './WhatNowModal'
import { useDayChange, useToday } from './useToday'

const SOURCE_KIND_LABEL: Record<string, string> = {
  todo: '已有待办',
  project_task: '项目任务',
  goal_new: '目标拆分',
  practice: '学习复习',
  codelab: '源码阅读',
  collect: '收藏复习',
  rss: '稍后阅读',
  note: '笔记复盘',
  weekly: '周报延续',
}

function shiftDate(dateStr: string, deltaDays: number): string {
  const [y, m, d] = dateStr.split('-').map(Number)
  const dt = new Date(y, (m || 1) - 1, (d || 1) + deltaDays)
  return localDateKey(dt)
}

export function TodayPlanView({
  active = true,
  onChanged,
  onOpenGoals,
}: {
  active?: boolean
  onChanged?: () => void
  onOpenGoals?: () => void
}) {
  const { notify } = useShell()
  const today = useToday()
  const todayStr = localDateKey(today)
  const [planDate, setPlanDate] = useState(todayStr)
  useDayChange(today, (prev, next) => setPlanDate((d) => (d === localDateKey(prev) ? localDateKey(next) : d)))
  const [plan, setPlan] = useState<DailyPlan | null | undefined>(undefined)
  const [settingsResp, setSettingsResp] = useState<PlannerSettingsResponse | null>(null)
  const [activeSources, setActiveSources] = useState<PlannerSources | null>(null)
  const [focusHint, setFocusHint] = useState('')
  const [generating, setGenerating] = useState(false)
  const [busyId, setBusyId] = useState<string | null>(null)
  const [showWhatNow, setShowWhatNow] = useState(false)
  const [showSettings, setShowSettings] = useState(false)

  const load = useCallback(async () => {
    try {
      const [pResp, sResp] = await Promise.all([plannerApi.getPlan(planDate), plannerApi.getSettings()])
      setPlan(pResp.plan)
      setSettingsResp(sResp)
      setActiveSources((prev) => prev || sResp.settings.sources)
    } catch (e: any) {
      notify(e.message || '加载今日规划失败', true)
      setPlan(null)
    }
  }, [planDate, notify])

  useEffect(() => {
    if (!active) return
    void load()
  }, [active, load])

  useLiveEvent((m) => {
    if (!active) return
    if (
      m.type === 'schedule.changed' ||
      m.type === 'todos.changed' ||
      m.type === 'projects.changed' ||
      m.type === 'practice.changed' ||
      m.type === 'preferences.changed' ||
      m.type === 'reset'
    ) {
      void load()
    }
  })

  const generate = async (replaceAdopted = false) => {
    setGenerating(true)
    try {
      const p = await plannerApi.generate({
        date: planDate,
        sources_override: activeSources || undefined,
        focus_hint: focusHint.trim() || undefined,
        replace_adopted: replaceAdopted,
      })
      setPlan(p)
      notify(p.model === 'rule-fallback' ? '已用本地规则生成今日计划' : '已为您规划今日聚焦任务')
      onChanged?.()
    } catch (e: any) {
      notify(e.message || '生成今日规划失败', true)
    } finally {
      setGenerating(false)
    }
  }

  const adopt = async (itemIds?: string[], adoptAll = false) => {
    setBusyId(adoptAll ? '__all__' : itemIds?.[0] || '')
    try {
      const p = await plannerApi.adopt(planDate, { item_ids: itemIds, adopt_all: adoptAll })
      setPlan(p)
      notify(adoptAll ? '已采纳全部建议并落库为待办' : '已采纳并落库为待办')
      onChanged?.()
    } catch (e: any) {
      notify(e.message || '采纳失败', true)
    } finally {
      setBusyId(null)
    }
  }

  const dismiss = async (body: { item_id?: string; suggestion_id?: string }) => {
    setBusyId(body.item_id || body.suggestion_id || '')
    try {
      const p = await plannerApi.dismiss(planDate, body)
      setPlan(p)
    } catch (e: any) {
      notify(e.message || '操作失败', true)
    } finally {
      setBusyId(null)
    }
  }

  const acceptGoalSuggestion = async (suggestionId: string) => {
    setBusyId(suggestionId)
    try {
      const r = await plannerApi.acceptGoalSuggestion(planDate, suggestionId)
      setPlan(r.plan)
      notify(`已创建目标「${r.goal.title}」`)
      onChanged?.()
    } catch (e: any) {
      notify(e.message || '创建目标失败', true)
    } finally {
      setBusyId(null)
    }
  }

  const scheduleToCalendar = async (item: DailyPlanItem) => {
    setBusyId('cal:' + item.id)
    try {
      const r = await plannerApi.scheduleItem(planDate, item.id)
      setPlan(r.plan)
      const st = new Date(r.event.start_at).toLocaleTimeString('zh-CN', { hour: '2-digit', minute: '2-digit', hour12: false })
      notify(`已排入日历：${st}「${item.title}」`)
      onChanged?.()
    } catch (e: any) {
      notify(e.message || '排入日历失败', true)
    } finally {
      setBusyId(null)
    }
  }

  const toggleItemDone = async (item: DailyPlanItem) => {
    setBusyId('done:' + item.id)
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
      await load()
      onChanged?.()
    } catch (e: any) {
      notify(e.message || '更新状态失败', true)
    } finally {
      setBusyId(null)
    }
  }

  const openItem = (item: DailyPlanItem) => {
    openPlanItem(item).catch((e: any) => notify(e?.message || '打开失败', true))
  }

  const toggleSourceChip = (k: keyof PlannerSources) => {
    setActiveSources((prev) => (prev ? { ...prev, [k]: !prev[k] } : prev))
  }

  const visibleItems = useMemo(() => (plan?.items || []).filter((i) => !i.dismissed), [plan])
  const pendingCount = useMemo(() => visibleItems.filter((i) => !i.adopted).length, [visibleItems])
  const doneCount = useMemo(() => visibleItems.filter((i) => i.done).length, [visibleItems])
  const topItem = useMemo(() => visibleItems.find((i) => i.is_top) || visibleItems[0], [visibleItems])
  const otherItems = useMemo(() => visibleItems.filter((i) => i.id !== topItem?.id), [visibleItems, topItem])
  const pendingSuggestions = useMemo(() => (plan?.goal_suggestions || []).filter((s) => s.status === 'pending'), [plan])

  return (
    <div className="space-y-4">
      {/* Control bar + Configurable Data Source Pills */}
      <div className="ui-card space-y-3 p-4">
        <div className="flex flex-wrap items-center justify-between gap-2.5">
          <div className="flex items-center gap-1.5">
            <button type="button" className="ui-icon-btn h-8 w-8" onClick={() => setPlanDate((d) => shiftDate(d, -1))} aria-label="前一天">
              <ChevronLeft className="h-4 w-4" />
            </button>
            <button type="button" className="ui-btn h-8 px-2.5 font-mono text-[12.5px]" onClick={() => setPlanDate(todayStr)}>
              {planDate === todayStr ? `今天 · ${planDate}` : planDate}
            </button>
            <button type="button" className="ui-icon-btn h-8 w-8" onClick={() => setPlanDate((d) => shiftDate(d, 1))} aria-label="后一天">
              <ChevronRight className="h-4 w-4" />
            </button>
          </div>

          <div className="flex flex-wrap items-center gap-2">
            <button type="button" className="ui-btn h-8 text-[12.5px]" onClick={() => setShowWhatNow(true)}>
              <Zap className="h-3.5 w-3.5 text-primary" /> 我现在该干嘛？
            </button>
            {onOpenGoals && (
              <button type="button" className="ui-btn h-8 text-[12.5px]" onClick={onOpenGoals}>
                <Target className="h-3.5 w-3.5" /> 管理目标
              </button>
            )}
            <button type="button" className="ui-icon-btn h-8 w-8" title="规划设置、数据源与笔记记忆" onClick={() => setShowSettings(true)}>
              <Settings2 className="h-4 w-4" />
            </button>
            <button type="button" className="ui-btn ui-btn-primary h-8 text-[12.5px]" disabled={generating} onClick={() => void generate(false)}>
              {generating ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : plan ? <RefreshCw className="h-3.5 w-3.5" /> : <Sparkles className="h-3.5 w-3.5" />}
              {plan ? '重新规划' : '规划今日'}
            </button>
          </div>
        </div>

        {/* One-line optional hint + configurable source toggles */}
        <div className="flex flex-wrap items-center gap-2">
          <input
            type="text"
            className="ui-input h-8 min-w-[200px] flex-1 text-[12.5px]"
            placeholder="给今天的规划一句补充（可选，如：下午有 2 小时深度时间 / 今天状态一般别排太满）"
            value={focusHint}
            onChange={(e) => setFocusHint(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === 'Enter' && !generating) void generate(false)
            }}
          />
        </div>

        {activeSources && (
          <div className="flex flex-wrap items-center gap-1.5 pt-0.5">
            <span className="mr-1 text-[11.5px] text-muted">本次数据源：</span>
            {PLANNER_SOURCE_META.map((m) => {
              const featureOn = settingsResp ? settingsResp.enabled_features[m.key] !== false : true
              const on = featureOn && activeSources[m.key]
              return (
                <button
                  key={m.key}
                  type="button"
                  disabled={!featureOn}
                  title={featureOn ? `${m.label}：${m.desc}（点击临时切换）` : `${m.label}（模块未启用）`}
                  onClick={() => toggleSourceChip(m.key)}
                  className={`rounded-full border px-2.5 py-0.5 text-[11.5px] transition-colors ${
                    !featureOn
                      ? 'cursor-not-allowed border-hairline-soft bg-surface-sunken text-muted-soft opacity-50'
                      : on
                        ? 'border-primary/40 bg-primary-soft font-medium text-primary-ink'
                        : 'border-hairline bg-surface text-muted hover:text-ink'
                  }`}
                >
                  {on ? '✓ ' : ''}
                  {m.shortLabel}
                </button>
              )
            })}
            <button type="button" className="ml-auto text-[11.5px] text-primary hover:underline" onClick={() => setShowSettings(true)}>
              默认源与记忆设置
            </button>
          </div>
        )}
      </div>

      {/* Main Plan Content */}
      {plan === undefined ? (
        <div className="ui-card space-y-3 p-5" aria-busy="true">
          <div className="ui-skeleton h-5 w-1/2" />
          <div className="ui-skeleton h-20 w-full" />
        </div>
      ) : !plan ? (
        <div className="ui-card flex flex-col items-center justify-center gap-3 px-6 py-12 text-center">
          <div className="flex h-11 w-11 items-center justify-center rounded-xl bg-primary-soft text-primary">
            <Sparkles className="h-5 w-5" />
          </div>
          <div>
            <div className="text-[14.5px] font-medium text-ink">{planDate === todayStr ? '今天还没有聚焦计划' : `${planDate} 暂无计划记录`}</div>
            <p className="mt-1 max-w-md text-[12.5px] text-muted">
              点击上方「规划今日」，系统会结合你勾选的数据源（目标、笔记记忆、待办、日程等）为你排出 3~5 件清晰可上手的行动。
            </p>
          </div>
          <div className="flex items-center gap-2">
            <button type="button" className="ui-btn ui-btn-primary h-8 text-[12.5px]" disabled={generating} onClick={() => void generate(false)}>
              {generating ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Sparkles className="h-3.5 w-3.5" />}
              立即规划今天
            </button>
            <button type="button" className="ui-btn h-8 text-[12.5px]" onClick={() => setShowWhatNow(true)}>
              <Zap className="h-3.5 w-3.5 text-primary" /> 只想问“现在干嘛？”
            </button>
          </div>
        </div>
      ) : (
        <div className="space-y-4">
          {/* Summary Banner */}
          <div className="ui-card flex flex-wrap items-center justify-between gap-3 bg-surface/60 px-4 py-3">
            <div className="min-w-0 flex-1">
              <div className="text-[13.5px] font-medium text-ink">{plan.summary || '今日聚焦清单'}</div>
              {plan.focus_note && <p className="mt-0.5 text-[12px] text-muted">{plan.focus_note}</p>}
            </div>
            <div className="flex shrink-0 items-center gap-2">
              <span className="rounded-full bg-surface-sunken px-2.5 py-0.5 font-mono text-[11.5px] text-muted">
                完成 {doneCount}/{visibleItems.length}
              </span>
              {pendingCount > 0 && (
                <button
                  type="button"
                  disabled={busyId === '__all__'}
                  onClick={() => void adopt(undefined, true)}
                  className="ui-btn ui-btn-primary h-7 px-2.5 text-[12px]"
                >
                  {busyId === '__all__' ? <Loader2 className="h-3 w-3 animate-spin" /> : <Check className="h-3.5 w-3.5" />}
                  全部采纳 ({pendingCount})
                </button>
              )}
            </div>
          </div>

          {/* Top 1 Hero Focus Card */}
          {topItem && (
            <PlanItemCard
              item={topItem}
              hero
              busyId={busyId}
              onToggleDone={() => void toggleItemDone(topItem)}
              onAdopt={() => void adopt([topItem.id])}
              onDismiss={() => void dismiss({ item_id: topItem.id })}
              onSchedule={() => void scheduleToCalendar(topItem)}
              onOpen={() => openItem(topItem)}
              onOpenError={(msg) => notify(msg, true)}
            />
          )}

          {/* Other Focus Items */}
          {otherItems.length > 0 && (
            <div className="space-y-2">
              {otherItems.map((it) => (
                <PlanItemCard
                  key={it.id}
                  item={it}
                  busyId={busyId}
                  onToggleDone={() => void toggleItemDone(it)}
                  onAdopt={() => void adopt([it.id])}
                  onDismiss={() => void dismiss({ item_id: it.id })}
                  onSchedule={() => void scheduleToCalendar(it)}
                  onOpen={() => openItem(it)}
                  onOpenError={(msg) => notify(msg, true)}
                />
              ))}
            </div>
          )}

          {/* AI Goal Suggestions / Stalled Nudges */}
          {pendingSuggestions.length > 0 && (
            <div className="space-y-2 pt-1">
              <div className="flex items-center gap-1.5 text-[12px] font-medium text-muted">
                <Lightbulb className="h-3.5 w-3.5 text-tone-warn" /> 目标建议与停滞提醒
              </div>
              <div className="grid grid-cols-1 gap-2.5 sm:grid-cols-2">
                {pendingSuggestions.map((s) => (
                  <div key={s.id} className="ui-card flex flex-col justify-between gap-2.5 p-3.5">
                    <div>
                      <div className="flex items-center gap-1.5 text-[11px] font-medium text-tone-warn">
                        <span>{s.kind === 'stalled_nudge' ? '停滞唤醒' : s.kind === 'new_milestone' ? '建议新增阶段' : '发现潜在目标'}</span>
                      </div>
                      <div className="mt-1 text-[13.5px] font-medium text-ink">{s.title}</div>
                      {s.description && <p className="mt-0.5 text-[12px] text-body">{s.description}</p>}
                      {s.reason && <p className="mt-1 text-[11.5px] text-muted">{s.reason}</p>}
                    </div>
                    <div className="flex items-center justify-end gap-1.5">
                      <button type="button" className="ui-btn ui-btn-ghost h-7 px-2 text-[11.5px]" disabled={busyId === s.id} onClick={() => void dismiss({ suggestion_id: s.id })}>
                        忽略
                      </button>
                      {s.kind !== 'stalled_nudge' && (
                        <button type="button" className="ui-btn ui-btn-primary h-7 px-2.5 text-[11.5px]" disabled={busyId === s.id} onClick={() => void acceptGoalSuggestion(s.id)}>
                          {busyId === s.id && <Loader2 className="h-3 w-3 animate-spin" />}
                          确认创建
                        </button>
                      )}
                    </div>
                  </div>
                ))}
              </div>
            </div>
          )}

          <div className="flex flex-wrap items-center justify-between gap-2 px-1 text-[11px] text-muted-soft">
            <span>本次参考数据源：{plan.sources_used.length ? plan.sources_used.join(' · ') : '无'}</span>
            <span>{plan.model === 'rule-fallback' ? '本地规则引擎生成（配置 AI 后可深度结合笔记与目标）' : `生成模型：${plan.model}`}</span>
          </div>
        </div>
      )}

      {showWhatNow && <WhatNowModal initialSources={activeSources || undefined} onClose={() => setShowWhatNow(false)} onTodoAdded={() => { void load(); onChanged?.() }} />}
      {showSettings && (
        <PlannerSettingsModal
          onClose={() => setShowSettings(false)}
          onSaved={() => {
            plannerApi.getSettings().then((r) => {
              setSettingsResp(r)
              setActiveSources(r.settings.sources)
            }, () => {})
          }}
        />
      )}
    </div>
  )
}

function PlanItemCard({
  item,
  hero = false,
  busyId,
  onToggleDone,
  onAdopt,
  onDismiss,
  onSchedule,
  onOpen,
  onOpenError,
}: {
  item: DailyPlanItem
  hero?: boolean
  busyId: string | null
  onToggleDone: () => void
  onAdopt: () => void
  onDismiss: () => void
  onSchedule: () => void
  onOpen: () => void
  onOpenError: (msg: string) => void
}) {
  const targets = resolveItemTargets(item)
  const openable = planItemHasTarget(item)
  const canCheck = item.adopted && (!!item.todo_id || (item.source_kind === 'project_task' && !!item.source_id))
  const openTitle =
    targets.length > 1
      ? '点击打开下一未完成目标，或点击下方标签直达指定条目'
      : targets.length === 1
        ? `打开：${formatTargetLabel(targets[0])}`
        : openable
          ? '打开对应事项'
          : undefined
  return (
    <div
      className={`rounded-xl border p-4 transition-colors ${
        hero
          ? item.adopted
            ? 'border-primary/40 bg-primary-soft/35'
            : 'border-dashed border-primary/50 bg-primary-soft/20'
          : item.adopted
            ? 'border-hairline bg-canvas'
            : 'border-dashed border-hairline-strong bg-surface/50'
      }`}
    >
      <div className="flex items-start gap-3">
        {canCheck ? (
          <button
            type="button"
            disabled={busyId === 'done:' + item.id}
            onClick={onToggleDone}
            className={`mt-0.5 shrink-0 transition-colors ${item.done ? 'text-tone-ok' : 'text-muted hover:text-primary'}`}
            title={item.done ? '取消完成' : '标记完成'}
          >
            {item.done ? <CheckCircle2 className="h-5 w-5" /> : <Circle className="h-5 w-5" />}
          </button>
        ) : (
          <span className="mt-1 flex h-4 w-4 shrink-0 items-center justify-center rounded-full border border-dashed border-muted-soft text-[10px] text-muted">
            {hero ? '★' : '·'}
          </span>
        )}

        <div
          className={`group min-w-0 flex-1 ${openable ? 'cursor-pointer' : ''}`}
          role={openable ? 'button' : undefined}
          tabIndex={openable ? 0 : undefined}
          title={openTitle}
          onClick={openable ? onOpen : undefined}
          onKeyDown={
            openable
              ? (e) => {
                  if (e.key === 'Enter' || e.key === ' ') {
                    e.preventDefault()
                    onOpen()
                  }
                }
              : undefined
          }
        >
          <div className="flex flex-wrap items-center gap-2">
            {hero && (
              <span className="rounded-full bg-primary px-2 py-0.5 text-[10.5px] font-semibold text-white">今日 Top 1</span>
            )}
            <span
              className={`inline-flex items-center gap-1 text-[14px] font-medium ${item.done ? 'text-muted line-through' : 'text-ink'} ${
                openable ? 'group-hover:text-primary group-hover:underline' : ''
              }`}
            >
              {item.title}
              {openable && <ArrowUpRight className="h-3.5 w-3.5 shrink-0 opacity-0 transition-opacity group-hover:opacity-100" />}
            </span>
            <span className="inline-flex items-center gap-1 rounded bg-surface-sunken px-1.5 py-0.5 font-mono text-[11px] text-muted">
              <Clock className="h-3 w-3" /> {item.est_minutes}m
            </span>
            <span className="rounded bg-surface-sunken px-1.5 py-0.5 text-[11px] text-muted">
              {SOURCE_KIND_LABEL[item.source_kind] || item.source_kind}
            </span>
            {item.goal_title && (
              <span className="inline-flex items-center gap-1 rounded-full bg-primary-soft px-2 py-0.5 text-[11px] font-medium text-primary-ink">
                <Compass className="h-3 w-3" /> {item.goal_title}
              </span>
            )}
            {item.event_id && (
              <span className="rounded-full bg-tone-ok-soft px-2 py-0.5 text-[10.5px] font-medium text-tone-ok">已排入时间轴</span>
            )}
          </div>
          {item.description && <p className="mt-1 text-[12.5px] text-body">{item.description}</p>}
          {targets.length > 0 && (
            <PlanTargetChips
              targets={targets}
              className="mt-2"
              onError={(e) => onOpenError(e.message || '打开失败')}
            />
          )}
          {item.reason && <p className="mt-1 text-[11.5px] text-muted">推荐理由：{item.reason}</p>}
        </div>

        <div className="flex shrink-0 items-center gap-1.5">
          {!item.adopted ? (
            <>
              <button type="button" className="ui-btn ui-btn-primary h-7 px-2.5 text-[12px]" disabled={busyId === item.id} onClick={onAdopt}>
                {busyId === item.id ? <Loader2 className="h-3 w-3 animate-spin" /> : <Check className="h-3.5 w-3.5" />}
                采纳
              </button>
              <button type="button" className="ui-icon-btn h-7 w-7 text-muted hover:text-ink" title="跳过" disabled={busyId === item.id} onClick={onDismiss}>
                <X className="h-3.5 w-3.5" />
              </button>
            </>
          ) : (
            !item.event_id &&
            !item.done && (
              <button
                type="button"
                className="ui-btn h-7 px-2 text-[11.5px]"
                disabled={busyId === 'cal:' + item.id}
                onClick={onSchedule}
                title="自动找今日下一个空闲时段排入日历"
              >
                {busyId === 'cal:' + item.id ? <Loader2 className="h-3 w-3 animate-spin" /> : <CalendarPlus className="h-3.5 w-3.5" />}
                排入时间轴
              </button>
            )
          )}
        </div>
      </div>
    </div>
  )
}
