import { lazy, Suspense, useCallback, useEffect, useMemo, useState } from 'react'
import { Bell, BellOff, CalendarPlus, Check, ChevronDown, Clock, Compass, ListTodo, Loader2, MapPin, Plus, Repeat as RepeatIcon, Sparkles, Zap } from 'lucide-react'
import { useShell } from '../shell/context'
import { useLiveEvent } from '../shell/live'
import { localDateKey, plannerApi, repeatText, scheduleApi, todoApi, blankInput, isExternal, NEXT_KEPT_MSG, type DailyPlan, type DailyPlanItem, type EventInput, type Occurrence, type RepeatScope, type ScheduleTodo, type TodoList } from '@workbench-modules/schedule/api'
import { moveToDay, patchTodos, tomorrow } from '@workbench-modules/schedule/postpone'
import { RepeatScopeDialog } from '@workbench-modules/schedule/RepeatScopeDialog'
import { shiftDays } from '@workbench-modules/schedule/RepeatField'
import { WhatNowModal } from '@workbench-modules/schedule/WhatNowModal'
import { addDays, fmtDay, fmtTime, sameDay, startOfDay } from '@workbench-modules/schedule/dates'
import { startCapture } from './CapturePage'
import { disablePush, enablePush, pushStatus, pushSupport, testPush, type PushStatus } from './push'

const EventDialog = lazy(() => import('@workbench-modules/schedule/EventDialog').then((m) => ({ default: m.EventDialog })))
const TodoDialog = lazy(() => import('@workbench-modules/schedule/TodoDialog').then((m) => ({ default: m.TodoDialog })))

const DAYS = 7

/** Next half hour from now, for a new event. */
function newEvent(): EventInput {
  const at = new Date()
  at.setMinutes(at.getMinutes() < 30 ? 30 : 60, 0, 0)
  return blankInput(at)
}

/** 编辑 / 改到明天 / 删除 under an opened item. */
function ItemActions({ onEdit, onTomorrow, onDelete }: { onEdit: () => void; onTomorrow?: () => void; onDelete: () => void }) {
  const btn = 'ui-btn h-9 flex-1 text-[13px]'
  return (
    <div className="ml-[34px] mt-2.5 flex gap-2">
      <button type="button" className={btn} onClick={onEdit}>
        编辑
      </button>
      {onTomorrow && (
        <button type="button" className={btn} onClick={onTomorrow}>
          改到明天
        </button>
      )}
      <button type="button" className={`${btn} !text-tone-error`} onClick={onDelete}>
        删除
      </button>
    </div>
  )
}

/** 提醒推送: turn schedule reminder notifications on for this phone. */
function PushCard() {
  const { notify } = useShell()
  const support = useMemo(pushSupport, [])
  const [st, setSt] = useState<PushStatus | null>(null)
  const [busy, setBusy] = useState(false)

  useEffect(() => {
    if (!support.ok) return
    pushStatus().then(setSt, () => setSt({ enabled: false, permission: Notification.permission }))
  }, [support.ok])

  const run = async (fn: () => Promise<void>, ok: string) => {
    setBusy(true)
    try {
      await fn()
      notify(ok)
      setSt(await pushStatus())
    } catch (e: any) {
      notify(e.message || '操作失败', true)
    } finally {
      setBusy(false)
    }
  }

  if (!support.ok) {
    return (
      <div className="ui-card flex items-start gap-3 px-4 py-3 text-[13px] text-muted">
        <BellOff className="mt-0.5 h-4 w-4 shrink-0" />
        <span>提醒推送暂不可用：{support.reason}</span>
      </div>
    )
  }
  if (!st) return null
  return (
    <div className="ui-card flex items-center gap-3 px-4 py-3">
      {st.enabled ? <Bell className="h-4 w-4 shrink-0 text-tone-ok" /> : <BellOff className="h-4 w-4 shrink-0 text-muted" />}
      <div className="min-w-0 flex-1">
        <div className="text-[14px] text-ink">{st.enabled ? '提醒推送已开启' : '日程提醒推送到这台手机'}</div>
        <div className={`text-[12px] ${st.lastError ? 'text-tone-error' : 'text-muted'}`}>
          {st.lastError ? `上次推送失败：${st.lastError}` : st.enabled ? '应用未打开时也会收到日程和待办提醒' : st.permission === 'denied' ? '通知权限已被拒绝，请在系统设置中允许' : '开启后，应用未打开时也能收到提醒'}
        </div>
      </div>
      {busy ? (
        <Loader2 className="h-4 w-4 animate-spin text-muted" />
      ) : st.enabled ? (
        <div className="flex shrink-0 gap-1">
          <button type="button" className="ui-btn h-8 px-2.5 text-[12px]" onClick={() => run(testPush, '已发送测试通知')}>
            测试
          </button>
          <button type="button" className="ui-btn ui-btn-ghost h-8 px-2.5 text-[12px]" onClick={() => run(disablePush, '已关闭提醒推送')}>
            关闭
          </button>
        </div>
      ) : (
        <button type="button" className="ui-btn ui-btn-primary h-8 shrink-0 px-3 text-[12px]" disabled={st.permission === 'denied'} onClick={() => run(enablePush, '已开启提醒推送')}>
          开启
        </button>
      )}
    </div>
  )
}

const PRIORITY_DOT = ['', 'bg-tone-info', 'bg-tone-warn', 'bg-tone-error']

function dueText(t: ScheduleTodo, now: Date): string {
  if (!t.due_at) return ''
  const d = new Date(t.due_at)
  const day = sameDay(d, now) ? '今天' : fmtDay(d, now)
  return t.all_day ? day : `${day} ${fmtTime(d)}`
}

function occTime(o: Occurrence): string {
  if (o.all_day) return '全天'
  const s = new Date(o.start)
  const e = new Date(o.end)
  if (o.source === 'todo' || e.getTime() <= s.getTime()) return fmtTime(s)
  return `${fmtTime(s)}–${fmtTime(e)}`
}

const SOURCE_LABEL: Record<string, string> = { task: '项目任务', milestone: '里程碑', market: '行情', plugin: '插件' }

/**
 * 日程: what needs doing today (due and overdue todos, tick to complete) and the next 7 days of
 * events. Tapping an item offers editing, moving to tomorrow and deleting; new todos go through 记录.
 */
export function AgendaPage() {
  const { notify, confirm } = useShell()
  const [todos, setTodos] = useState<ScheduleTodo[] | null>(null)
  const [occ, setOcc] = useState<Occurrence[] | null>(null)
  const [todayPlan, setTodayPlan] = useState<DailyPlan | null>(null)
  const [planning, setPlanning] = useState(false)
  const [whatNowOpen, setWhatNowOpen] = useState(false)
  const [err, setErr] = useState('')
  const [busy, setBusy] = useState<Set<string>>(new Set())
  const [open, setOpen] = useState<string | null>(null)
  const [eventDlg, setEventDlg] = useState<{ event?: Occurrence; initial?: EventInput } | null>(null)
  const [todoDlg, setTodoDlg] = useState<ScheduleTodo | null>(null)
  const [lists, setLists] = useState<TodoList[]>([])
  const [scopeAsk, setScopeAsk] = useState<{ o: Occurrence; action: 'edit' | 'delete' } | null>(null)
  const [adding, setAdding] = useState(false)

  const load = useCallback(async () => {
    try {
      const [t, o, p] = await Promise.all([
        todoApi.list({ view: 'today' }),
        scheduleApi.upcoming(DAYS),
        plannerApi.getPlan(localDateKey()).catch(() => ({ plan: null, date: '' })),
      ])
      setTodos(t)
      setOcc(o)
      setTodayPlan(p.plan)
      setErr('')
    } catch (e: any) {
      setErr(e.message)
    }
  }, [])

  useEffect(() => {
    void load()
  }, [load])
  useLiveEvent((m) => {
    if (m.type === 'schedule.changed') void load()
  })

  const attempt = async (text: string, fn: () => Promise<(() => Promise<unknown>) | void>) => {
    try {
      const undo = await fn()
      setOpen(null)
      notify(text, undo ? { actionLabel: '撤销', onClick: () => void undo().then(load, (e: any) => notify('撤销失败：' + e.message, true)) } : undefined)
    } catch (e: any) {
      notify(e.message || '操作失败', true)
    }
    await load()
  }
  const withTodo = (id: string, fn: (t: ScheduleTodo) => void) => void todoApi.get(id).then(fn, (e: any) => notify('读取待办失败：' + e.message, true))
  const editTodo = (t: ScheduleTodo) => {
    todoApi.lists().then((r) => setLists(r.lists), () => {})
    setTodoDlg(t)
  }
  const postponeTodo = (t: ScheduleTodo) => void attempt(`「${t.title}」已改到明天`, () => patchTodos([t], (x) => moveToDay(x, tomorrow())))
  const deleteTodo = (t: ScheduleTodo) =>
    confirm({
      title: `删除待办「${t.title}」？`,
      description: '删除后无法恢复。',
      confirmLabel: '删除',
      danger: true,
      onConfirm: () => attempt('待办已删除', async () => void (await todoApi.remove(t.id))),
    })
  const postponeEvent = (o: Occurrence, scope: RepeatScope = 'all') => {
    const was = new Date(o.start)
    const day = tomorrow()
    const start = new Date(day.getFullYear(), day.getMonth(), day.getDate(), was.getHours(), was.getMinutes())
    const end = new Date(start.getTime() + new Date(o.end).getTime() - was.getTime())
    void attempt(`「${o.title}」已改到明天`, async () => {
      await scheduleApi.reschedule(o.id, { start_at: start.toISOString(), end_at: end.toISOString(), repeat_days: shiftDays(o.repeat_days || [], was, start) }, { scope, date: o.date })
    })
  }
  const removeEvent = (o: Occurrence, scope: RepeatScope = 'all') => attempt('日程已删除', async () => void (await scheduleApi.remove(o.id, { scope, date: o.date })))
  const deleteEvent = (o: Occurrence) => {
    if (o.date) setScopeAsk({ o, action: 'delete' })
    else confirm({ title: `删除日程「${o.title}」？`, description: '删除后无法恢复。', confirmLabel: '删除', danger: true, onConfirm: () => removeEvent(o) })
  }

  const toggle = async (id: string, done: boolean) => {
    setBusy((b) => new Set(b).add(id))
    try {
      const r = await todoApi.toggle(id, done)
      notify(done ? `已完成：${r.completed.title}${r.next ? '（已生成下一期）' : ''}` : r.next_kept ? NEXT_KEPT_MSG : `已恢复：${r.completed.title}`)
      await load()
    } catch (e: any) {
      notify(e.message || '操作失败', true)
    } finally {
      setBusy((b) => {
        const n = new Set(b)
        n.delete(id)
        return n
      })
    }
  }

  const now = new Date()
  const todoIds = useMemo(() => new Set((todos || []).map((t) => t.id)), [todos])
  const days = useMemo(() => {
    const out: { day: Date; items: Occurrence[] }[] = []
    const today = startOfDay(new Date())
    for (let i = 0; i < DAYS; i++) {
      const day = addDays(today, i)
      const next = addDays(day, 1)
      const items = (occ || [])
        // Today's todos are listed above; keep other dated todos in the agenda.
        .filter((o) => !(o.source === 'todo' && o.ref && todoIds.has(o.ref)))
        .filter((o) => {
          const s = new Date(o.start)
          const e = new Date(o.end)
          return s < next && (e > day || (e.getTime() <= s.getTime() && s >= day))
        })
        .sort((a, b) => (a.all_day === b.all_day ? a.start.localeCompare(b.start) : a.all_day ? -1 : 1))
      out.push({ day, items })
    }
    return out
  }, [occ, todoIds])

  if (err && !todos) return <div className="mt-10 text-center text-[14px] text-tone-error">{err}</div>
  if (!todos || !occ) {
    return (
      <div className="mt-16 flex justify-center text-muted">
        <Loader2 className="h-5 w-5 animate-spin" />
      </div>
    )
  }

  const generateToday = async () => {
    setPlanning(true)
    try {
      const p = await plannerApi.generate({ date: localDateKey() })
      setTodayPlan(p)
      notify('已为您规划今日聚焦任务')
    } catch (e: any) {
      notify(e.message || '规划失败', true)
    } finally {
      setPlanning(false)
    }
  }

  const toggleFocusItem = async (item: DailyPlanItem) => {
    setBusy((b) => new Set(b).add('plan:' + item.id))
    try {
      if (!item.adopted && todayPlan) {
        const p = await plannerApi.adopt(todayPlan.plan_date, { item_ids: [item.id] })
        setTodayPlan(p)
        notify(`已采纳：${item.title}`)
      } else if (item.todo_id) {
        await todoApi.toggle(item.todo_id, !item.done)
        notify(item.done ? `已恢复：${item.title}` : `已完成：${item.title}`)
      }
      await load()
    } catch (e: any) {
      notify(e.message || '操作失败', true)
    } finally {
      setBusy((b) => {
        const n = new Set(b)
        n.delete('plan:' + item.id)
        return n
      })
    }
  }

  const focusItems = (todayPlan?.items || []).filter((i) => !i.dismissed)
  const emptyWeek = days.every((d) => d.items.length === 0)

  return (
    <div className="flex flex-col gap-5 pb-20">
      {/* Mobile Today's Focus Card */}
      <section>
        <div className="mb-2 flex items-center justify-between px-1">
          <h2 className="text-[13px] font-medium text-muted">今日聚焦 · {focusItems.length}</h2>
          <div className="flex items-center gap-1.5">
            <button
              type="button"
              onClick={() => setWhatNowOpen(true)}
              className="inline-flex h-7 items-center gap-1 rounded-md border border-hairline bg-surface px-2 text-[12px] text-ink"
            >
              <Zap className="h-3 w-3 text-primary" /> 现在干嘛
            </button>
            <button
              type="button"
              disabled={planning}
              onClick={() => void generateToday()}
              className="inline-flex h-7 items-center gap-1 rounded-md bg-primary px-2.5 text-[12px] font-medium text-white"
            >
              {planning ? <Loader2 className="h-3 w-3 animate-spin" /> : <Sparkles className="h-3 w-3" />}
              {focusItems.length ? '重排' : '规划今日'}
            </button>
          </div>
        </div>
        {focusItems.length === 0 ? (
          <div className="ui-card px-4 py-4 text-center text-[13px] text-muted">点击右上角「规划今日」，结合目标安排今天最重要的几件事</div>
        ) : (
          <ul className="ui-card divide-y divide-hairline-soft overflow-hidden">
            {focusItems.map((it) => (
              <li key={it.id} className="flex items-start gap-3 px-4 py-3">
                <button
                  type="button"
                  disabled={busy.has('plan:' + it.id)}
                  onClick={() => void toggleFocusItem(it)}
                  aria-label={it.adopted ? `切换 ${it.title}` : `采纳 ${it.title}`}
                  className={`mt-0.5 flex h-[22px] w-[22px] shrink-0 items-center justify-center rounded-full border-2 ${
                    it.done
                      ? 'border-tone-ok bg-tone-ok-soft text-tone-ok'
                      : it.adopted
                        ? 'border-hairline-strong text-transparent'
                        : 'border-dashed border-primary text-primary'
                  }`}
                >
                  {busy.has('plan:' + it.id) ? <Loader2 className="h-3 w-3 animate-spin text-muted" /> : <Check className="h-3 w-3" />}
                </button>
                <div className="min-w-0 flex-1">
                  <div className="flex flex-wrap items-center gap-1.5 text-[14.5px]">
                    {it.is_top && <span className="rounded bg-primary-soft px-1.5 py-0.5 text-[10px] font-semibold text-primary-ink">TOP 1</span>}
                    <span className={it.done ? 'text-muted line-through' : 'font-medium text-ink'}>{it.title}</span>
                  </div>
                  <div className="mt-0.5 flex flex-wrap items-center gap-2 text-[12px] text-muted">
                    <span className="inline-flex items-center gap-0.5 font-mono">
                      <Clock className="h-3 w-3" /> {it.est_minutes}m
                    </span>
                    {it.goal_title && (
                      <span className="inline-flex items-center gap-0.5 text-primary-ink">
                        <Compass className="h-3 w-3" /> {it.goal_title}
                      </span>
                    )}
                    {!it.adopted && <span className="text-tone-info">点圆圈采纳</span>}
                  </div>
                </div>
              </li>
            ))}
          </ul>
        )}
      </section>

      {whatNowOpen && <WhatNowModal onClose={() => setWhatNowOpen(false)} onTodoAdded={() => void load()} />}

      <section>
        <h2 className="mb-2 px-1 text-[13px] font-medium text-muted">今天要做 · {todos.length}</h2>
        {todos.length === 0 ? (
          <div className="ui-card px-4 py-5 text-center text-[14px] text-muted">今天没有到期的待办</div>
        ) : (
          <ul className="ui-card divide-y divide-hairline-soft overflow-hidden">
            {todos.map((t) => {
              const late = Boolean(t.overdue)
              return (
                <li key={t.id} className="px-4 py-3">
                  <div className="flex items-start gap-3">
                  <button
                    type="button"
                    disabled={busy.has(t.id)}
                    onClick={() => toggle(t.id, true)}
                    aria-label={`完成 ${t.title}`}
                    className="mt-0.5 flex h-[22px] w-[22px] shrink-0 items-center justify-center rounded-full border-2 border-hairline-strong text-transparent active:bg-tone-ok-soft active:text-tone-ok"
                  >
                    {busy.has(t.id) ? <Loader2 className="h-3 w-3 animate-spin text-muted" /> : <Check className="h-3 w-3" />}
                  </button>
                  <button type="button" className="min-w-0 flex-1 text-left" aria-expanded={open === t.id} onClick={() => setOpen(open === t.id ? null : t.id)}>
                    <div className="flex items-center gap-1.5 text-[15px] text-ink">
                      {t.priority > 0 && <span className={`h-1.5 w-1.5 shrink-0 rounded-full ${PRIORITY_DOT[t.priority]}`} />}
                      <span className="break-words">{t.title}</span>
                    </div>
                    <div className={`mt-0.5 text-[12px] ${late ? 'text-tone-error' : 'text-muted'}`}>
                      {late ? '已逾期 · ' : ''}
                      {dueText(t, now)}
                      {t.subtasks.length > 0 && ` · 子任务 ${t.subtasks.filter((s) => s.done).length}/${t.subtasks.length}`}
                      {t.project_name && ` · ${t.project_name}`}
                    </div>
                  </button>
                  </div>
                  {open === t.id && <ItemActions onEdit={() => editTodo(t)} onTomorrow={() => postponeTodo(t)} onDelete={() => deleteTodo(t)} />}
                </li>
              )
            })}
          </ul>
        )}
      </section>

      <section>
        <h2 className="mb-2 px-1 text-[13px] font-medium text-muted">接下来 {DAYS} 天</h2>
        {emptyWeek ? (
          <div className="ui-card px-4 py-5 text-center text-[14px] text-muted">这周没有安排</div>
        ) : (
          <div className="flex flex-col gap-3">
            {days
              .filter((d) => d.items.length > 0)
              .map(({ day, items }) => (
                <div key={day.toISOString()}>
                  <div className="mb-1.5 px-1 text-[12px] font-medium text-ink">{fmtDay(day, now)}</div>
                  <ul className="ui-card divide-y divide-hairline-soft overflow-hidden">
                    {items.map((o) => {
                      const key = `${day.toISOString()}|${o.id}|${o.start}`
                      const expanded = open === key
                      const isTodo = o.source === 'todo'
                      const editable = !isExternal(o)
                      const extra = editable || o.description || o.location || (o.repeat && o.repeat !== 'none')
                      return (
                        <li key={key} className="px-4 py-3">
                          <div className="flex items-start gap-3">
                            {isTodo && o.ref ? (
                              <button
                                type="button"
                                disabled={busy.has(o.ref)}
                                onClick={() => toggle(o.ref!, !o.done)}
                                aria-label={o.done ? `恢复 ${o.title}` : `完成 ${o.title}`}
                                className={`mt-0.5 flex h-[22px] w-[22px] shrink-0 items-center justify-center rounded-full border-2 ${
                                  o.done ? 'border-tone-ok bg-tone-ok text-on-primary' : 'border-hairline-strong text-transparent'
                                }`}
                              >
                                <Check className="h-3 w-3" />
                              </button>
                            ) : (
                              <span className="mt-1.5 h-2.5 w-2.5 shrink-0 rounded-full bg-primary" />
                            )}
                            <button
                              type="button"
                              disabled={!extra}
                              onClick={() => setOpen(expanded ? null : key)}
                              className="min-w-0 flex-1 text-left"
                            >
                              <div className={`text-[15px] ${o.done ? 'text-muted line-through' : 'text-ink'}`}>{o.title}</div>
                              <div className="mt-0.5 flex flex-wrap items-center gap-x-2 text-[12px] text-muted">
                                <span className="inline-flex items-center gap-1">
                                  <Clock className="h-3 w-3" />
                                  {occTime(o)}
                                </span>
                                {o.source && SOURCE_LABEL[o.source] && <span>{SOURCE_LABEL[o.source]}</span>}
                                {o.project_name && <span>{o.project_name}</span>}
                                {o.location && !expanded && <span className="truncate">{o.location}</span>}
                              </div>
                            </button>
                            {extra && (
                              <ChevronDown className={`mt-1 h-4 w-4 shrink-0 text-muted transition ${expanded ? 'rotate-180' : ''}`} />
                            )}
                          </div>
                          {expanded && (
                            <div className="ml-[34px] mt-2 flex flex-col gap-1.5 text-[13px] text-body">
                              {o.location && (
                                <div className="flex items-start gap-1.5">
                                  <MapPin className="mt-0.5 h-3.5 w-3.5 shrink-0 text-muted" />
                                  {o.location}
                                </div>
                              )}
                              {o.repeat && o.repeat !== 'none' && (
                                <div className="flex items-center gap-1.5">
                                  <RepeatIcon className="h-3.5 w-3.5 text-muted" />
                                  {repeatText(o)}
                                </div>
                              )}
                              {o.description && <div className="whitespace-pre-wrap break-words">{o.description}</div>}
                            </div>
                          )}
                          {expanded && editable && (
                            <ItemActions
                              onEdit={() => (isTodo ? withTodo(o.ref!, editTodo) : setEventDlg({ event: o }))}
                              onTomorrow={
                                sameDay(new Date(o.start), tomorrow()) || o.done
                                  ? undefined
                                  : () => (isTodo ? withTodo(o.ref!, postponeTodo) : o.date ? setScopeAsk({ o, action: 'edit' }) : postponeEvent(o))
                              }
                              onDelete={() => (isTodo ? withTodo(o.ref!, deleteTodo) : deleteEvent(o))}
                            />
                          )}
                        </li>
                      )
                    })}
                  </ul>
                </div>
              ))}
          </div>
        )}
      </section>

      <PushCard />

      {scopeAsk && (
        <RepeatScopeDialog
          action={scopeAsk.action}
          onClose={() => setScopeAsk(null)}
          onPick={(scope) => {
            setScopeAsk(null)
            if (scopeAsk.action === 'delete') void removeEvent(scopeAsk.o, scope)
            else postponeEvent(scopeAsk.o, scope)
          }}
        />
      )}
      <Suspense fallback={null}>
        {eventDlg && <EventDialog event={eventDlg.event} initial={eventDlg.initial} onClose={() => setEventDlg(null)} onSaved={() => void load()} />}
        {todoDlg && <TodoDialog todo={todoDlg} lists={lists} onClose={() => setTodoDlg(null)} onSaved={() => void load()} />}
      </Suspense>

      {adding && (
        <>
          <div className="fixed inset-0 z-10" onClick={() => setAdding(false)} />
          <div className="ui-glass-menu fixed bottom-[calc(146px+env(safe-area-inset-bottom))] right-5 z-20 flex flex-col overflow-hidden rounded-xl border border-hairline text-[15px] text-ink shadow-lg" role="menu">
            <button
              type="button"
              role="menuitem"
              className="flex items-center gap-2.5 px-5 py-3 active:bg-surface-strong"
              onClick={() => {
                setAdding(false)
                setEventDlg({ initial: newEvent() })
              }}
            >
              <CalendarPlus className="h-4 w-4 text-muted" /> 新建日程
            </button>
            <button
              type="button"
              role="menuitem"
              className="flex items-center gap-2.5 border-t border-hairline-soft px-5 py-3 active:bg-surface-strong"
              onClick={() => {
                setAdding(false)
                startCapture('todo')
              }}
            >
              <ListTodo className="h-4 w-4 text-muted" /> 新建待办
            </button>
          </div>
        </>
      )}

      <button
        type="button"
        onClick={() => setAdding((v) => !v)}
        aria-label="新建日程或待办"
        aria-expanded={adding}
        className="fixed bottom-[calc(80px+env(safe-area-inset-bottom))] right-5 flex h-14 w-14 items-center justify-center rounded-full bg-primary text-on-primary shadow-lg active:scale-95"
      >
        <Plus className="h-6 w-6" />
      </button>
    </div>
  )
}
