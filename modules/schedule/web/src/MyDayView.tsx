/** 日程工作台的当日计划和执行时间轴。页面只提交当前看到的块版本，执行资格由日程服务重新核对。 */
import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import {
  AlertTriangle,
  CalendarClock,
  Check,
  CheckCircle2,
  ChevronLeft,
  ChevronRight,
  Circle,
  Copy,
  Lock,
  PanelRightClose,
  PanelRightOpen,
  Plus,
  Scissors,
  Sparkles,
  Trash2,
  Unlock,
  Wand2,
  Zap,
} from 'lucide-react'
import { EmptyState, Pill } from '@workbench/ui'
import { useLiveEvent, useShell } from './runtime'
import {
  plannerApi,
  scheduleApi,
  todoApi,
  v2Api,
  type AvailabilityResponse,
  type DailyPlan,
  type Occurrence,
  type ProposedBlock,
  type ScheduleTodo,
  type TimeBlock,
  type TodoList,
} from './api'
import { addDays, fmtTime, startOfDay, toDateInput } from './dates'
import { QuickAdd } from './QuickAdd'
import { TodayPlanView } from './TodayPlanView'
import { WhatNowModal } from './WhatNowModal'

/**
 * 「我的一天」（Schedule V2 默认首页，Q2 / Q3 / Q10–Q16 / Q20 / Q38 / Q48）。
 * 严格遵守 Q5 C：不提供番茄钟、专注模式或计时器；「进行中」仅为任务状态。
 * 无 AI、无关联项目、无生成计划时仍可完整使用：手动选重点、安排时间块、完成与收工复盘。
 */
export function MyDayView({
  active,
  lists,
  projects,
  onChanged,
  onEditTodo,
  onOpenGoals,
  onOpenReview,
}: {
  active: boolean
  lists: TodoList[]
  projects: { id: string; name: string; archived: boolean }[]
  onChanged: () => void
  onEditTodo: (td: ScheduleTodo) => void
  onOpenGoals: () => void
  onOpenReview: (date: string) => void
}) {
  const { notify } = useShell()
  const [dateKey, setDateKey] = useState(() => toDateInput(new Date()))
  const [timelineOpen, setTimelineOpen] = useState(true)
  const [leftPct, setLeftPct] = useState<50 | 55 | 60>(55)
  const [mobilePane, setMobilePane] = useState<'tasks' | 'timeline'>('tasks')
  const [showSmartPlan, setShowSmartPlan] = useState(false)
  const [whatNowOpen, setWhatNowOpen] = useState(false)

  const [avail, setAvail] = useState<AvailabilityResponse | null>(null)
  const [blocks, setBlocks] = useState<TimeBlock[]>([])
  const [occurrences, setOccurrences] = useState<Occurrence[]>([])
  const [todayTodos, setTodayTodos] = useState<ScheduleTodo[]>([])
  const [waitingTodos, setWaitingTodos] = useState<ScheduleTodo[]>([])
  const [plan, setPlan] = useState<DailyPlan | null>(null)
  const [lockedFocusIds, setLockedFocusIds] = useState<string[]>([])
  const [previewBlocks, setPreviewBlocks] = useState<ProposedBlock[] | null>(null)
  const [previewUnscheduled, setPreviewUnscheduled] = useState<{ task_id: string; title: string; remaining_minutes: number; reason: string }[]>([])
  const [busy, setBusy] = useState(false)

  const visibleDate = useRef<string | null>(null)
  const loadRevision = useRef(0)
  /** 无参数，返回 Promise<void>。请求失败沿用分项降级，旧日期、离开页面或被后续刷新取代的响应不再写入。 */
  const load = useCallback(async () => {
    if (visibleDate.current !== dateKey) return
    const revision = ++loadRevision.current
    const day0 = new Date(`${dateKey}T00:00:00`)
    const day1 = addDays(day0, 1)
    try {
      const [av, blks, occs, todosToday, todosWaiting, planResp] = await Promise.all([
        v2Api.availability(dateKey).catch(() => null),
        v2Api.listTimeBlocksByDate(dateKey).catch(() => [] as TimeBlock[]),
        scheduleApi.occurrences(day0, day1).catch(() => [] as Occurrence[]),
        todoApi.list({ view: 'today' }).catch(() => [] as ScheduleTodo[]),
        todoApi.list({ view: 'waiting' }).catch(() => [] as ScheduleTodo[]),
        plannerApi.getPlan(dateKey).catch(() => ({ plan: null })),
      ])
      // 时间块写入和同步通知都可能触发加载。旧响应晚到时不能让已释放的块重新变得可操作。
      if (revision !== loadRevision.current || visibleDate.current !== dateKey) return
      setAvail(av)
      setBlocks(blks.filter((b) => b.status !== 'released'))
      setOccurrences(occs)
      setTodayTodos(todosToday)
      setWaitingTodos(todosWaiting)
      setPlan(planResp.plan)
      setLockedFocusIds((planResp.plan as any)?.locked_focus_ids || [])
    } catch {
      // 汇总失败时保留上次快照，禁止自动重发写操作。
    }
  }, [dateKey])

  /** 无参数，激活时读取选中日，返回无参清理函数。切换日期或卸载只撤销本页读取资格，不中断已提交的写入。 */
  useEffect(() => {
    if (!active) return
    visibleDate.current = dateKey
    setBlocks([])
    void load()
    return () => {
      visibleDate.current = null
      loadRevision.current++
    }
  }, [active, dateKey, load])

  useLiveEvent((m) => {
    if (active && (m.type === 'schedule.changed' || m.type === 'todos.changed')) void load()
  })

  /** 接收 blk（TimeBlock，渲染时的块快照）和 action（锁定切换、拆分、复制或移除），返回 Promise<void>。
   * 关联块直接回传服务端版本字符串，不经 Date 截断。失败后展示原因并只读刷新，避免重复创建副本。 */
  const editBlock = async (blk: TimeBlock, action: 'lock' | 'split' | 'duplicate' | 'remove') => {
    const expected = blk.external_source ? blk.updated_at : undefined
    try {
      if (action === 'remove') {
        await v2Api.deleteTimeBlock(blk.id, blk.updated_at)
        notify('已移除时间块')
      } else if (action === 'lock') {
        await v2Api.updateTimeBlock(blk.id, { locked: !blk.locked, updated_at: expected })
      } else if (action === 'split') {
        await v2Api.splitTimeBlock(blk.id, 10, expected)
        notify('已拆分为两段独立时间块')
      } else {
        await v2Api.duplicateTimeBlock(blk.id, expected)
        notify('已复制时间块')
      }
    } catch (error) {
      notify(error instanceof Error ? error.message : '未能确认调整结果，请核对时间轴', true)
    } finally {
      void load()
    }
  }

  const stepDate = (delta: number) => {
    const d = new Date(`${dateKey}T00:00:00`)
    setDateKey(toDateInput(addDays(d, delta)))
  }

  const fixedEvents = useMemo(() => occurrences.filter((o) => o.source !== 'todo' && !o.all_day), [occurrences])
  const allDayItems = useMemo(() => occurrences.filter((o) => o.all_day && o.source !== 'todo'), [occurrences])
  const deadlineMarkers = useMemo(() => occurrences.filter((o) => o.source === 'todo'), [occurrences])

  // 当前时间段安排（只显示当前位置，绝不展示倒计时或计时按钮，Q5 C）。
  const currentSlot = useMemo(() => {
    const nowMs = Date.now()
    const curBlk = blocks.find((b) => new Date(b.start_at).getTime() <= nowMs && new Date(b.end_at).getTime() > nowMs)
    if (curBlk) return { kind: '时间块', title: curBlk.title, range: `${fmtTime(new Date(curBlk.start_at))}–${fmtTime(new Date(curBlk.end_at))}` }
    const curEv = fixedEvents.find((e) => new Date(e.start).getTime() <= nowMs && new Date(e.end).getTime() > nowMs)
    if (curEv) return { kind: '固定日程', title: curEv.title, range: `${fmtTime(new Date(curEv.start))}–${fmtTime(new Date(curEv.end))}` }
    return null
  }, [blocks, fixedEvents])

  const focusList = useMemo(() => {
    const map = new Map(todayTodos.map((t) => [t.id, t]))
    const locked = lockedFocusIds.map((id) => map.get(id)).filter(Boolean) as ScheduleTodo[]
    const rest = todayTodos.filter((t) => !lockedFocusIds.includes(t.id) && !t.done)
    return [...locked, ...rest].slice(0, 3)
  }, [todayTodos, lockedFocusIds])

  const overdueTodos = useMemo(() => todayTodos.filter((t) => t.overdue && !t.done), [todayTodos])

  const toggleFocusLock = async (todoId: string) => {
    const next = lockedFocusIds.includes(todoId) ? lockedFocusIds.filter((id) => id !== todoId) : [...lockedFocusIds, todoId].slice(0, 3)
    setLockedFocusIds(next)
    try {
      await v2Api.confirmBaseline(dateKey, next)
      notify(lockedFocusIds.includes(todoId) ? '已取消重点锁定' : '已锁定今日重点顺序')
      void load()
    } catch (e: any) {
      notify(e.message || '保存失败', true)
    }
  }

  const confirmBaseline = async () => {
    setBusy(true)
    try {
      await v2Api.confirmBaseline(dateKey, lockedFocusIds)
      notify('已确认今日计划并冻结初始基线快照')
      void load()
    } catch (e: any) {
      notify(e.message || '确认基线失败', true)
    } finally {
      setBusy(false)
    }
  }

  const runAutoPreview = async () => {
    setBusy(true)
    try {
      const res = await v2Api.planPreview(dateKey, true)
      setPreviewBlocks(res.result.proposed || [])
      setPreviewUnscheduled(res.result.unscheduled || [])
      if ((res.result.proposed || []).length === 0) {
        notify('当日没有足够空档或待安排任务，请查看未排原因')
      }
    } catch (e: any) {
      notify('生成排程预览失败：' + e.message, true)
    } finally {
      setBusy(false)
    }
  }

  const applyPreview = async () => {
    if (!previewBlocks || previewBlocks.length === 0) return
    setBusy(true)
    try {
      const res = await v2Api.planApply(dateKey, previewBlocks)
      notify(`已采纳 ${res.created.length} 个执行时间块${res.rejected.length > 0 ? `（${res.rejected.length} 个因冲突未写入）` : ''}`)
      setPreviewBlocks(null)
      setPreviewUnscheduled([])
      void load()
      onChanged()
    } catch (e: any) {
      notify('应用排程失败：' + e.message, true)
    } finally {
      setBusy(false)
    }
  }

  const quickScheduleTodo = async (td: ScheduleTodo, slotStart?: string, slotEnd?: string) => {
    const start = slotStart ? new Date(slotStart) : avail?.availability.free_slots?.[0] ? new Date(avail.availability.free_slots[0].start) : null
    if (!start) {
      notify('当天暂无可用连续空档，可先查看明日或调整时间窗口', true)
      return
    }
    const mins = Math.max(td.est_minutes || 30, 15)
    const maxEnd = slotEnd ? new Date(slotEnd) : avail?.availability.free_slots?.[0] ? new Date(avail.availability.free_slots[0].end) : new Date(start.getTime() + mins * 60000)
    const end = new Date(Math.min(start.getTime() + mins * 60000, maxEnd.getTime()))
    if (end <= start) {
      notify('空档时长不足', true)
      return
    }
    try {
      await v2Api.createTimeBlock({
        todo_id: td.id,
        plan_date: dateKey,
        title: td.title,
        start_at: start.toISOString(),
        end_at: end.toISOString(),
        managed_mode: 'manual',
      })
      notify(`已为「${td.title}」创建执行时间块（原截止时间保持不变）`)
      void load()
      onChanged()
    } catch (e: any) {
      notify('排入时间块失败：' + e.message, true)
    }
  }

  const toggleTodo = async (td: ScheduleTodo) => {
    try {
      const res = await v2Api.setTodoStatus(td.id, { status: td.done ? 'todo' : 'done', confirm_parent: true })
      if (!td.done) {
        notify(`已完成「${td.title}」（已自动释放未来时间块，保留历史安排）`)
      } else if (res.block_conflicts && res.block_conflicts.length > 0) {
        notify(`已重新打开「${td.title}」，有 ${res.block_conflicts.length} 个曾释放的时间块与当前安排冲突`)
      } else {
        notify(`已重新打开「${td.title}」`)
      }
      void load()
      onChanged()
    } catch (e: any) {
      notify(e.message || '操作失败', true)
    }
  }

  const freeMin = avail?.availability.total_free_minutes ?? 0
  const quotaMin = avail?.availability.auto_quota_minutes ?? 0
  const reservedMin = avail?.availability.reserved_block_minutes ?? 0
  const isToday = dateKey === toDateInput(new Date())

  return (
    <div className="space-y-4">
      {/* 页首：日期导航、完成统计、实际空档 vs 自动排程额度、基线确认与收工复盘入口 */}
      <div className="ui-card flex flex-wrap items-center justify-between gap-3 p-3.5">
        <div className="flex flex-wrap items-center gap-2">
          <button type="button" className="ui-icon-btn h-8 w-8" aria-label="前一天" onClick={() => stepDate(-1)}>
            <ChevronLeft className="h-4 w-4" />
          </button>
          <span className="font-mono text-[14px] font-semibold tabular-nums text-ink">{dateKey}</span>
          <button type="button" className="ui-icon-btn h-8 w-8" aria-label="后一天" onClick={() => stepDate(1)}>
            <ChevronRight className="h-4 w-4" />
          </button>
          {!isToday && (
            <button type="button" className="ui-btn ui-btn-sm" onClick={() => setDateKey(toDateInput(new Date()))}>
              回到今天
            </button>
          )}
          <Pill tone="info" label={`空档 ${freeMin}m · 自动额度 ${quotaMin}m · 已排 ${reservedMin}m`} />
        </div>

        <div className="flex flex-wrap items-center gap-1.5">
          <button type="button" className="ui-btn ui-btn-sm" onClick={() => setWhatNowOpen(true)}>
            <Zap className="h-3.5 w-3.5 text-primary" /> 下一步建议
          </button>
          <button type="button" className="ui-btn ui-btn-sm" disabled={busy} onClick={() => void runAutoPreview()}>
            <Wand2 className="h-3.5 w-3.5" /> 智能排程预览
          </button>
          <button type="button" className="ui-btn ui-btn-sm" disabled={busy} onClick={() => void confirmBaseline()}>
            <Check className="h-3.5 w-3.5" /> {(plan as any)?.baseline ? '已冻结基线' : '确认今日计划'}
          </button>
          <button type="button" className="ui-btn ui-btn-sm ui-btn-primary" onClick={() => onOpenReview(dateKey)}>
            收工复盘
          </button>
          <button
            type="button"
            className="ui-icon-btn hidden h-8 w-8 lg:inline-flex"
            title={timelineOpen ? '收起时间轴' : '展开时间轴'}
            aria-label={timelineOpen ? '收起时间轴' : '展开时间轴'}
            onClick={() => setTimelineOpen((v) => !v)}
          >
            {timelineOpen ? <PanelRightClose className="h-4 w-4" /> : <PanelRightOpen className="h-4 w-4" />}
          </button>
        </div>
      </div>

      {/* 手机单栏切换（Q48） */}
      <div className="flex gap-1 rounded-lg bg-surface-strong/70 p-1 lg:hidden">
        <button
          type="button"
          onClick={() => setMobilePane('tasks')}
          className={`flex-1 rounded-md py-1.5 text-[12.5px] font-medium ${mobilePane === 'tasks' ? 'bg-surface text-ink shadow-xs' : 'text-muted'}`}
        >
          今日任务（{todayTodos.length}）
        </button>
        <button
          type="button"
          onClick={() => setMobilePane('timeline')}
          className={`flex-1 rounded-md py-1.5 text-[12.5px] font-medium ${mobilePane === 'timeline' ? 'bg-surface text-ink shadow-xs' : 'text-muted'}`}
        >
          时间轴（{fixedEvents.length + blocks.length}）
        </button>
      </div>

      {/* 自动排程差异预览条（Q15 / Q16） */}
      {previewBlocks !== null && (
        <div className="ui-card border-primary/40 bg-primary-soft/20 p-3.5 space-y-2.5">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div className="text-[13px] font-medium text-ink">
              排程建议预览：拟新增 {previewBlocks.length} 个时间块
              {previewUnscheduled.length > 0 && `，另有 ${previewUnscheduled.length} 项未排下`}
            </div>
            <div className="flex items-center gap-1.5">
              <button type="button" className="ui-btn ui-btn-sm" onClick={() => setPreviewBlocks(null)}>
                取消
              </button>
              <button type="button" className="ui-btn ui-btn-sm ui-btn-primary" disabled={busy || previewBlocks.length === 0} onClick={() => void applyPreview()}>
                采纳全部建议
              </button>
            </div>
          </div>
          {previewBlocks.map((pb, idx) => (
            <div key={idx} className="flex items-center justify-between rounded-md bg-surface px-2.5 py-1.5 text-[12.5px]">
              <span className="font-medium text-ink">{pb.title}</span>
              <span className="font-mono text-[12px] text-primary">
                {fmtTime(new Date(pb.start))}–{fmtTime(new Date(pb.end))} · {pb.reason}
              </span>
            </div>
          ))}
          {previewUnscheduled.map((u) => (
            <div key={u.task_id} className="flex items-center justify-between rounded-md bg-surface-subtle px-2.5 py-1.5 text-[12px] text-muted">
              <span>未排下：{u.title}（剩余 {u.remaining_minutes}m）</span>
              <span>{u.reason}</span>
            </div>
          ))}
        </div>
      )}

      {/* 桌面双栏（55% / 45%，支持宽度调节与收起） */}
      <div className="flex flex-col gap-4 lg:flex-row lg:items-start">
        {/* 左栏：快捷录入、当前时段、今日重点 Top 3、今日待办、需要关注、可折叠 AI 规划 */}
        <div
          className={`space-y-4 min-w-0 ${mobilePane === 'timeline' ? 'hidden lg:block' : 'block'}`}
          style={{ flex: timelineOpen ? `0 0 ${leftPct}%` : '1 1 100%' }}
        >
          <div className="ui-card p-3">
            <QuickAdd defaultMode="todo" lists={lists} projects={projects} onCreated={() => { void load(); onChanged() }} />
          </div>

          {currentSlot && (
            <div className="ui-card flex items-center justify-between border-primary/30 bg-primary-soft/20 px-3.5 py-2.5 text-[13px]">
              <div className="flex items-center gap-2">
                <CalendarClock className="h-4 w-4 text-primary" />
                <span className="font-medium text-ink">当前安排：{currentSlot.title}</span>
                <span className="rounded bg-surface px-1.5 py-0.5 text-[11px] text-muted">{currentSlot.kind}</span>
              </div>
              <span className="font-mono text-[12px] tabular-nums text-primary">{currentSlot.range}</span>
            </div>
          )}

          {/* 今日重点 Top 3 */}
          <section className="ui-card p-3.5 space-y-2.5">
            <div className="flex items-center justify-between">
              <h2 className="text-[14px] font-semibold text-ink">今日重点 Top 3</h2>
              <span className="text-[11.5px] text-muted">锁定后重排将保留位置</span>
            </div>
            {focusList.length === 0 ? (
              <div className="rounded-lg border border-dashed border-hairline py-4 text-center text-[12.5px] text-muted">
                暂无今日重点，直接在上方录入任务或从待办加入今天即可开始。
              </div>
            ) : (
              <div className="divide-y divide-hairline-soft">
                {focusList.map((td, idx) => {
                  const locked = lockedFocusIds.includes(td.id)
                  return (
                    <div key={td.id} className="flex items-center gap-2.5 py-2 first:pt-0 last:pb-0">
                      <span className="w-5 font-mono text-[11.5px] font-semibold text-primary">#{idx + 1}</span>
                      <button type="button" onClick={() => void toggleTodo(td)} className="text-muted hover:text-primary" aria-label="切换完成">
                        {td.done ? <CheckCircle2 className="h-4 w-4 text-tone-ok" /> : <Circle className="h-4 w-4" />}
                      </button>
                      <button type="button" onClick={() => onEditTodo(td)} className={`min-w-0 flex-1 truncate text-left text-[13.5px] ${td.done ? 'line-through text-muted' : 'text-ink'}`}>
                        {td.title}
                      </button>
                      {td.est_minutes ? <span className="font-mono text-[11px] text-muted">{td.est_minutes}m</span> : null}
                      <button
                        type="button"
                        onClick={() => void quickScheduleTodo(td)}
                        className="ui-btn ui-btn-sm h-6 px-2 text-[11px]"
                        title="安排执行时间块（不改截止）"
                      >
                        + 时间块
                      </button>
                      <button
                        type="button"
                        onClick={() => void toggleFocusLock(td.id)}
                        className={`ui-icon-btn h-6 w-6 ${locked ? 'text-primary' : 'text-muted'}`}
                        title={locked ? '取消锁定重点' : '锁定重点位置'}
                      >
                        {locked ? <Lock className="h-3.5 w-3.5" /> : <Unlock className="h-3.5 w-3.5" />}
                      </button>
                    </div>
                  )
                })}
              </div>
            )}
          </section>

          {/* 今日待办 & 待安排 */}
          <section className="ui-card p-3.5 space-y-2">
            <div className="flex items-center justify-between">
              <h2 className="text-[14px] font-semibold text-ink">今日待办（{todayTodos.length}）</h2>
              <button type="button" className="text-[12px] text-primary hover:underline" onClick={onOpenGoals}>
                查看目标 →
              </button>
            </div>
            {todayTodos.length === 0 ? (
              <p className="py-2 text-[12.5px] text-muted">今天没有计划或到期的待办。</p>
            ) : (
              <div className="divide-y divide-hairline-soft">
                {todayTodos.map((td) => (
                  <div key={td.id} className="flex items-center gap-2 py-1.5">
                    <button type="button" onClick={() => void toggleTodo(td)} className="text-muted hover:text-primary" aria-label="切换完成">
                      {td.done ? <CheckCircle2 className="h-4 w-4 text-tone-ok" /> : <Circle className="h-4 w-4" />}
                    </button>
                    <button type="button" onClick={() => onEditTodo(td)} className={`min-w-0 flex-1 truncate text-left text-[13px] ${td.done ? 'line-through text-muted' : 'text-ink'}`}>
                      {td.title}
                    </button>
                    {td.status === 'in_progress' && <Pill tone="info" label="进行中" />}
                    {td.overdue && <Pill tone="error" label="逾期" />}
                    <button type="button" onClick={() => void quickScheduleTodo(td)} className="text-[11.5px] text-muted hover:text-primary">
                      排入空档
                    </button>
                  </div>
                ))}
              </div>
            )}
          </section>

          {/* 需要关注（逾期 + 等待跟进） */}
          {(overdueTodos.length > 0 || waitingTodos.length > 0) && (
            <section className="ui-card border-tone-warn/30 bg-tone-warn-soft/20 p-3.5 space-y-2">
              <div className="flex items-center justify-between">
                <div className="flex items-center gap-1.5 text-[13px] font-semibold text-ink">
                  <AlertTriangle className="h-4 w-4 text-tone-warn" />
                  需要关注（逾期 {overdueTodos.length} · 等待中 {waitingTodos.length}）
                </div>
                <button type="button" className="text-[12px] text-primary hover:underline" onClick={() => onOpenReview(dateKey)}>
                  集中处理结转
                </button>
              </div>
              {waitingTodos.slice(0, 4).map((td) => (
                <div key={td.id} className="flex items-center justify-between text-[12.5px]">
                  <button type="button" onClick={() => onEditTodo(td)} className="truncate text-body hover:text-ink">
                    [等待] {td.title}
                  </button>
                  {td.waiting_until && <span className="font-mono text-[11px] text-muted">跟进 {toDateInput(new Date(td.waiting_until))}</span>}
                </div>
              ))}
            </section>
          )}

          {/* 可折叠智能规划建议（原 TodayPlanView 完整能力） */}
          <section className="ui-card p-3">
            <button
              type="button"
              onClick={() => setShowSmartPlan((v) => !v)}
              className="flex w-full items-center justify-between text-[13px] font-medium text-ink"
            >
              <span className="flex items-center gap-1.5">
                <Sparkles className="h-4 w-4 text-primary" /> 智能规划建议与多来源推荐（可折叠）
              </span>
              <span className="text-[12px] text-muted">{showSmartPlan ? '收起' : '展开'}</span>
            </button>
            {showSmartPlan && (
              <div className="mt-3 border-t border-hairline-soft pt-3">
                <TodayPlanView active={active} onChanged={() => { void load(); onChanged() }} onOpenGoals={onOpenGoals} />
              </div>
            )}
          </section>
        </div>

        {/* 桌面键盘可达的列宽调整条（Q38） */}
        {timelineOpen && (
          <div className="hidden lg:flex lg:flex-col lg:items-center lg:gap-1 lg:pt-12">
            <button
              type="button"
              aria-label="切换双栏宽度比例"
              title="切换左/右栏比例（50% / 55% / 60%）"
              onClick={() => setLeftPct((p) => (p === 55 ? 60 : p === 60 ? 50 : 55))}
              className="h-12 w-1.5 rounded-full bg-hairline hover:bg-primary focus:outline-none focus:ring-2 focus:ring-primary"
            />
          </div>
        )}

        {/* 右栏：全天与截止标记、固定日程、独立执行时间块与可安排空档 */}
        {timelineOpen && (
          <div className={`min-w-0 flex-1 space-y-3 ${mobilePane === 'tasks' ? 'hidden lg:block' : 'block'}`}>
            {/* 全天事项与截止标记（不占用可用时段，独立表达，Q10） */}
            {(allDayItems.length > 0 || deadlineMarkers.length > 0) && (
              <div className="ui-card p-3 space-y-1.5">
                <div className="text-[11.5px] font-medium text-muted">全天事项与截止标记（不占用排程时段）</div>
                <div className="flex flex-wrap gap-1.5">
                  {allDayItems.map((o) => (
                    <span key={o.id} className="rounded-md bg-surface-strong px-2 py-0.5 text-[12px] text-ink">
                      全天 · {o.title}
                    </span>
                  ))}
                  {deadlineMarkers.map((o) => (
                    <span key={o.id} className="rounded-md border border-tone-warn/40 bg-tone-warn-soft/30 px-2 py-0.5 text-[12px] text-ink">
                      截止 · {o.title}
                    </span>
                  ))}
                </div>
              </div>
            )}

            {/* 固定日程与执行时间块时间轴 */}
            <section className="ui-card p-3.5 space-y-3">
              <div className="flex items-center justify-between">
                <h2 className="text-[14px] font-semibold text-ink">当日时间轴</h2>
                <span className="text-[11.5px] text-muted">固定日程 {fixedEvents.length} · 执行块 {blocks.length}</span>
              </div>

              {fixedEvents.length === 0 && blocks.length === 0 ? (
                <EmptyState icon={CalendarClock} title="今天时间轴尚空" description="点击下方空档或左侧「+ 时间块」为任务预留执行时段。" />
              ) : (
                <div className="space-y-2">
                  {fixedEvents.map((ev) => (
                    <div key={ev.id + ev.start} className="flex items-center justify-between rounded-lg border border-hairline bg-surface-subtle px-3 py-2">
                      <div>
                        <div className="text-[12.5px] font-medium text-ink">固定日程 · {ev.title}</div>
                        {ev.location && <div className="text-[11px] text-muted">{ev.location}</div>}
                      </div>
                      <span className="font-mono text-[12px] tabular-nums text-muted">
                        {fmtTime(new Date(ev.start))}–{fmtTime(new Date(ev.end))}
                      </span>
                    </div>
                  ))}
                  {blocks.map((blk) => (
                    <div key={blk.id} className="flex items-center justify-between gap-2 rounded-lg border border-primary/35 bg-primary-soft/20 px-3 py-2">
                      <div className="min-w-0 flex-1">
                        <div className="flex items-center gap-1.5">
                          <span className="truncate text-[13px] font-medium text-ink">{blk.title}</span>
                          {blk.locked && <Lock className="h-3 w-3 shrink-0 text-primary" />}
                        </div>
                        <div className="font-mono text-[11.5px] tabular-nums text-primary">
                          {fmtTime(new Date(blk.start_at))}–{fmtTime(new Date(blk.end_at))} · {blk.managed_mode === 'auto' ? '自动' : blk.managed_mode === 'suggested' ? '建议' : '手动'}
                        </div>
                      </div>
                      <div className="flex items-center gap-1">
                        <button
                          type="button"
                          title={blk.locked ? '解锁时间块' : '锁定时间块'}
                          onClick={() => void editBlock(blk, 'lock')}
                          className="ui-icon-btn h-7 w-7"
                        >
                          {blk.locked ? <Lock className="h-3.5 w-3.5 text-primary" /> : <Unlock className="h-3.5 w-3.5" />}
                        </button>
                        {!blk.locked && (
                          <button
                            type="button"
                            title="拆分为两段"
                            onClick={() => void editBlock(blk, 'split')}
                            className="ui-icon-btn h-7 w-7"
                          >
                            <Scissors className="h-3.5 w-3.5" />
                          </button>
                        )}
                        <button
                          type="button"
                          title="复制时间块"
                          onClick={() => void editBlock(blk, 'duplicate')}
                          className="ui-icon-btn h-7 w-7"
                        >
                          <Copy className="h-3.5 w-3.5" />
                        </button>
                        <button
                          type="button"
                          title="移除时间块"
                          onClick={() => void editBlock(blk, 'remove')}
                          className="ui-icon-btn h-7 w-7 hover:text-tone-error"
                        >
                          <Trash2 className="h-3.5 w-3.5" />
                        </button>
                      </div>
                    </div>
                  ))}
                </div>
              )}

              {/* 可安排空档列表（支持点击一键排入，非拖拽等价操作，Q11/Q48） */}
              <div className="border-t border-hairline-soft pt-2.5 space-y-1.5">
                <div className="text-[11.5px] font-medium text-muted">可安排空档</div>
                {(avail?.availability.free_slots || []).length === 0 ? (
                  <div className="text-[12px] text-muted-soft">当日剩余可用窗口暂无空档。</div>
                ) : (
                  <div className="flex flex-wrap gap-1.5">
                    {(avail?.availability.free_slots || []).map((slot, i) => (
                      <button
                        key={i}
                        type="button"
                        disabled={todayTodos.filter((t) => !t.done).length === 0}
                        onClick={() => {
                          const firstOpen = focusList.find((t) => !t.done) || todayTodos.find((t) => !t.done)
                          if (firstOpen) void quickScheduleTodo(firstOpen, slot.start, slot.end)
                        }}
                        className="inline-flex items-center gap-1 rounded-md border border-dashed border-hairline px-2 py-1 font-mono text-[11.5px] text-body hover:border-primary hover:text-primary"
                        title="点击将首个未完成重点排入此空档"
                      >
                        <Plus className="h-3 w-3" />
                        {fmtTime(new Date(slot.start))}–{fmtTime(new Date(slot.end))}
                      </button>
                    ))}
                  </div>
                )}
              </div>
            </section>
          </div>
        )}
      </div>

      {whatNowOpen && (
        <WhatNowModal
          onClose={() => setWhatNowOpen(false)}
          onTodoAdded={() => {
            setWhatNowOpen(false)
            void load()
            onChanged()
          }}
        />
      )}
    </div>
  )
}
