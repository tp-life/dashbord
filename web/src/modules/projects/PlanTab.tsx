import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { ArrowUpRight, CalendarDays, CheckCircle2, ChevronDown, ChevronRight, Circle, Flag, FolderUp, GitCommitHorizontal, Loader2, Plus, Sparkles } from 'lucide-react'
import { useShell } from '../../shell/context'
import { openLink, useLiveEvent } from '../../shell/live'
import { Dialog } from '../../ui/forms'
import { Notice, SearchField } from '../../ui/kit'
import { NO_REMINDER, todoApi, type ScheduleTodo, type TodoList } from '@workbench-modules/schedule/api'
import { fmtTime } from '@workbench-modules/schedule/dates'
import { parseQuick } from '@workbench-modules/schedule/quickParse'
import { PromoteTodoDialog, TodoDialog } from '@workbench-modules/schedule/TodoDialog'
import { isOverdue, planApi, PRIORITY_LABEL, projectAiApi, STATUS_LABEL, taskInput, type DecomposedTask, type Milestone, type Task, type TaskInput, type TaskStatus } from './api'
import { useAIReady } from './AIDiagnoseBox'
import { MilestoneDialog, TaskDialog } from './PlanDialogs'
import { projectColor } from './visual'

/** Board column colours: 待办 blue, 进行中 amber, 完成 green. */
const COLUMN_STYLE: Record<TaskStatus, { edge: string; dot: string; count: string }> = {
  todo: { edge: 'border-t-tone-info-bright', dot: 'bg-tone-info-bright', count: 'bg-tone-info-soft text-tone-info' },
  doing: { edge: 'border-t-tone-warn-bright', dot: 'bg-tone-warn-bright', count: 'bg-tone-warn-soft text-tone-warn' },
  done: { edge: 'border-t-tone-ok-bright', dot: 'bg-tone-ok-bright', count: 'bg-tone-ok-soft text-tone-ok' },
}

const COLUMNS: TaskStatus[] = ['todo', 'doing', 'done']
const ALL = '*'
const NONE = '-'

/** A ref to open once the plan has loaded ("task:<id>" / "milestone:<id>"). */
export interface PlanFocus {
  ref: string
  seq: number
}

export function PlanTab({
  projectId,
  focus,
  onConsumeFocus,
}: {
  projectId: string
  focus?: PlanFocus | null
  onConsumeFocus?: (seq: number) => void
}) {
  const { notify } = useShell()
  const [plan, setPlan] = useState<{ milestones: Milestone[]; tasks: Task[] } | null>(null)
  const [error, setError] = useState('')
  const [msFilter, setMsFilter] = useState<string>(ALL)
  const [taskDlg, setTaskDlg] = useState<{ task?: Task; initial?: Partial<TaskInput> } | null>(null)
  const [msDlg, setMsDlg] = useState<{ milestone?: Milestone } | null>(null)
  const [linkedTodos, setLinkedTodos] = useState<ScheduleTodo[]>([])
  const [todoLists, setTodoLists] = useState<TodoList[]>([])
  const [todosOpen, setTodosOpen] = useState(true)
  const [todoDlg, setTodoDlg] = useState<ScheduleTodo | null>(null)
  const [promoteTodo, setPromoteTodo] = useState<ScheduleTodo | null>(null)
  const [searchQ, setSearchQ] = useState('')
  const [prioFilter, setPrioFilter] = useState(-1)
  const [decomposeOpen, setDecomposeOpen] = useState(false)
  const aiReady = useAIReady()

  const load = useCallback(async () => {
    try {
      const [pl, tds, lr] = await Promise.all([
        planApi.get(projectId),
        todoApi.list({ project_id: projectId }).catch(() => [] as ScheduleTodo[]),
        todoApi.lists().catch(() => ({ lists: [] as TodoList[] })),
      ])
      setPlan(pl)
      setLinkedTodos(tds)
      setTodoLists(lr.lists)
      setError('')
    } catch (e: any) {
      setError(e.message)
    }
  }, [projectId])
  useEffect(() => {
    load()
  }, [load])

  const reloadTimer = useRef<ReturnType<typeof setTimeout> | null>(null)
  useLiveEvent((m) => {
    if (m.type !== 'projects.changed' && m.type !== 'schedule.changed' && m.type !== 'reset') return
    if (reloadTimer.current) clearTimeout(reloadTimer.current)
    reloadTimer.current = setTimeout(load, 300)
  })

  // Open the referenced task / milestone (from the calendar or a reminder).
  const handled = useRef(0)
  useEffect(() => {
    if (!plan || !focus || handled.current === focus.seq) return
    handled.current = focus.seq
    onConsumeFocus?.(focus.seq)
    const [kind, id] = focus.ref.split(':')
    if (kind === 'task') {
      const t = plan.tasks.find((x) => x.id === id)
      if (t) setTaskDlg({ task: t })
      else notify('任务不存在或已删除', true)
    } else if (kind === 'milestone') {
      const m = plan.milestones.find((x) => x.id === id)
      if (m) setMsDlg({ milestone: m })
    }
  }, [plan, focus, notify, onConsumeFocus])

  const tasks = useMemo(() => {
    const all = plan?.tasks || []
    const kw = searchQ.trim().toLowerCase()
    return all.filter((t) => {
      if (msFilter === NONE && t.milestone_id) return false
      if (msFilter !== ALL && msFilter !== NONE && t.milestone_id !== msFilter) return false
      if (prioFilter >= 0 && t.priority !== prioFilter) return false
      if (kw && !t.title.toLowerCase().includes(kw) && !t.description.toLowerCase().includes(kw) && !`#${t.number}`.includes(kw)) return false
      return true
    })
  }, [plan, msFilter, prioFilter, searchQ])

  if (error) return <Notice tone="error">{error}</Notice>
  if (!plan) return <div className="text-[13px] text-muted">加载中…</div>

  const milestones = plan.milestones
  const msName = (id: string) => milestones.find((m) => m.id === id)?.title

  return (
    <div className="space-y-5">
      <div className="flex flex-wrap items-center gap-2">
        <div className="min-w-[240px] flex-1">
          <QuickTask
            onCreate={async (input) => {
              try {
                const t = await planApi.createTask(projectId, { ...input, milestone_id: msFilter !== ALL && msFilter !== NONE ? msFilter : '' })
                notify(`已添加任务 #${t.number}`)
                load()
              } catch (e: any) {
                notify(e.message, true)
              }
            }}
            onDetail={(initial) => setTaskDlg({ initial: { ...initial, milestone_id: msFilter !== ALL && msFilter !== NONE ? msFilter : '' } })}
          />
        </div>
        {aiReady && (
          <button type="button" className="ui-btn h-9 shrink-0" onClick={() => setDecomposeOpen(true)} title="输入需求描述，用 AI 自动拆解为多个任务卡片">
            <Sparkles className="h-3.5 w-3.5 text-primary" /> AI 拆解需求
          </button>
        )}
      </div>

      <MilestoneStrip milestones={milestones} tasks={plan.tasks} active={msFilter} onFilter={setMsFilter} onEdit={(m) => setMsDlg({ milestone: m })} onAdd={() => setMsDlg({})} />

      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex items-center gap-2">
          <select className="ui-select h-8 w-auto text-[12px]" value={prioFilter} onChange={(e) => setPrioFilter(Number(e.target.value))}>
            <option value={-1}>全部优先级</option>
            <option value={3}>高优先</option>
            <option value={2}>中优先</option>
            <option value={1}>低优先</option>
            <option value={0}>无优先级</option>
          </select>
        </div>
        <SearchField value={searchQ} onChange={setSearchQ} placeholder="搜索看板任务或 #编号" />
      </div>

      <Board
        projectId={projectId}
        tasks={tasks}
        msName={msName}
        onOpen={(t) => setTaskDlg({ task: t })}
        onQuickStatus={async (t, next) => {
          try {
            await planApi.updateTask(t.id, { ...taskInput(t), status: next })
            load()
          } catch (e: any) {
            notify(e.message, true)
          }
        }}
        onMoved={load}
      />

      {linkedTodos.length > 0 && (
        <section className="ui-card overflow-hidden">
          <div className="flex items-center justify-between gap-2 border-b border-hairline-soft bg-surface/50 px-4 py-2.5">
            <button
              type="button"
              onClick={() => setTodosOpen((v) => !v)}
              className="flex items-center gap-1.5 text-[13px] font-medium text-ink"
            >
              {todosOpen ? <ChevronDown className="h-4 w-4 text-muted" /> : <ChevronRight className="h-4 w-4 text-muted" />}
              <CheckCircle2 className="h-3.5 w-3.5 text-[var(--cal-todo-solid)]" />
              关联的个人待办
              <span className="rounded-full bg-[var(--cal-todo-soft)] px-2 font-mono text-[11px] text-[var(--cal-todo-ink)]">{linkedTodos.length}</span>
            </button>
            <button
              type="button"
              onClick={() => openLink({ module: 'schedule', tab: 'todos' })}
              className="inline-flex items-center gap-1 text-[12px] text-muted hover:text-primary"
            >
              在待办中查看 <ArrowUpRight className="h-3 w-3" />
            </button>
          </div>
          {todosOpen && (
            <div className="divide-y divide-hairline-soft/70 p-1.5">
              {linkedTodos.map((td) => (
                <div key={td.id} className="group flex items-start gap-2.5 rounded-md px-2.5 py-2 hover:bg-surface">
                  <button
                    type="button"
                    onClick={async () => {
                      try {
                        const res = await todoApi.toggle(td.id, !td.done)
                        if (res.next) notify(`已完成「${td.title}」，已生成下次待办`)
                        else notify(`已完成待办：${td.title}`)
                        load()
                      } catch (e: any) {
                        notify('更新待办失败：' + e.message, true)
                      }
                    }}
                    className="mt-0.5 shrink-0 text-[var(--cal-todo-solid)]"
                    title="勾选完成"
                    aria-label="勾选完成"
                  >
                    {td.done ? <CheckCircle2 className="h-4 w-4" /> : <Circle className="h-4 w-4" />}
                  </button>
                  <button type="button" onClick={() => setTodoDlg(td)} className="min-w-0 flex-1 text-left">
                    <div className="truncate text-[13px] font-medium text-ink hover:text-primary">{td.title}</div>
                    {td.description.trim() && (
                      <div className="mt-0.5 line-clamp-2 whitespace-pre-line text-[12px] leading-relaxed text-muted">{td.description.trim()}</div>
                    )}
                  </button>
                  {td.due_at ? (
                    <span className={`shrink-0 font-mono text-[11.5px] ${td.overdue ? 'font-medium text-tone-error' : 'text-muted'}`}>
                      {dueLabel(td.due_at, td.all_day)}
                      {td.overdue ? ' · 逾期' : ''}
                    </span>
                  ) : (
                    <span className="shrink-0 text-[11.5px] text-muted-soft">无日期</span>
                  )}
                  <button
                    type="button"
                    onClick={() => setPromoteTodo(td)}
                    className="ui-btn h-6 shrink-0 px-2 text-[11.5px] opacity-100 sm:opacity-0 sm:group-hover:opacity-100"
                    title="升级为项目看板任务"
                  >
                    <FolderUp className="h-3 w-3" /> 转入看板
                  </button>
                </div>
              ))}
            </div>
          )}
        </section>
      )}

      {taskDlg && (
        <TaskDialog projectId={projectId} task={taskDlg.task} initial={taskDlg.initial} milestones={milestones} onClose={() => setTaskDlg(null)} onSaved={load} />
      )}
      {msDlg && <MilestoneDialog projectId={projectId} milestone={msDlg.milestone} onClose={() => setMsDlg(null)} onSaved={load} />}
      {todoDlg && (
        <TodoDialog
          todo={todoDlg}
          lists={todoLists}
          onClose={() => setTodoDlg(null)}
          onSaved={load}
          onPromote={(td) => setPromoteTodo(td)}
        />
      )}
      {promoteTodo && <PromoteTodoDialog todo={promoteTodo} onClose={() => setPromoteTodo(null)} onPromoted={load} />}
      {decomposeOpen && (
        <AIDecomposeDialog
          projectId={projectId}
          milestones={milestones}
          defaultMilestoneId={msFilter !== ALL && msFilter !== NONE ? msFilter : ''}
          onClose={() => setDecomposeOpen(false)}
          onCreated={() => {
            setDecomposeOpen(false)
            load()
          }}
        />
      )}
    </div>
  )
}

// ---------------------------------------------------------------- quick add

/** One-line task entry; date phrases ("周五", "明天 15:00") become the due date. */
function QuickTask({ onCreate, onDetail }: { onCreate: (t: TaskInput) => Promise<void>; onDetail: (t: Partial<TaskInput>) => void }) {
  const [text, setText] = useState('')
  const parsed = useMemo(() => toTask(text), [text])
  const submit = async () => {
    if (!parsed) return
    await onCreate(parsed)
    setText('')
  }
  return (
    <div>
      <div className="flex gap-2">
        <input
          className="ui-input"
          value={text}
          onChange={(e) => setText(e.target.value)}
          onKeyDown={(e) => e.key === 'Enter' && !e.nativeEvent.isComposing && submit()}
          placeholder="添加任务，例如：周五 完成登录页 / 明天 15:00 联调接口 提前30分钟"
        />
        <button type="button" className="ui-btn shrink-0" onClick={() => onDetail(parsed || { title: text })}>
          <Plus className="h-3.5 w-3.5" /> 详细
        </button>
      </div>
      {parsed && text.trim() && (
        <div className="mt-1.5 flex items-center gap-2 pl-1 text-[12px] text-muted">
          <span className="text-ink">{parsed.title}</span>
          {parsed.due_at && (
            <span className="inline-flex items-center gap-1">
              <CalendarDays className="h-3 w-3" />
              {dueLabel(parsed.due_at, parsed.all_day)}
              {parsed.remind_minutes >= 0 && ` · 提醒`}
            </span>
          )}
          <span className="ml-auto text-muted-soft">回车添加</span>
        </div>
      )}
    </div>
  )
}

function toTask(text: string): TaskInput | null {
  const raw = text.trim()
  if (!raw) return null
  const base: TaskInput = { title: raw, description: '', status: 'todo', priority: 0, milestone_id: '', due_at: null, all_day: true, remind_minutes: NO_REMINDER }
  const q = parseQuick(raw)
  if (!q || q.matched.length === 0 || !q.title.trim()) return base
  const explicitRemind = q.matched.some((m) => /提前|提醒/.test(m))
  return {
    ...base,
    title: q.title.trim(),
    due_at: q.start.toISOString(),
    all_day: q.allDay,
    remind_minutes: explicitRemind ? q.remind : NO_REMINDER,
  }
}

export function dueLabel(iso: string, allDay: boolean): string {
  const d = new Date(iso)
  const today = new Date()
  today.setHours(0, 0, 0, 0)
  const days = Math.round((new Date(d.getFullYear(), d.getMonth(), d.getDate()).getTime() - today.getTime()) / 86400000)
  const day = days === 0 ? '今天' : days === 1 ? '明天' : days === -1 ? '昨天' : `${d.getMonth() + 1}月${d.getDate()}日`
  return allDay ? day : `${day} ${fmtTime(d)}`
}

// ---------------------------------------------------------------- milestones

function MilestoneStrip({
  milestones,
  tasks,
  active,
  onFilter,
  onEdit,
  onAdd,
}: {
  milestones: Milestone[]
  tasks: Task[]
  active: string
  onFilter: (id: string) => void
  onEdit: (m: Milestone) => void
  onAdd: () => void
}) {
  const chip = (id: string, label: string, count: number, color?: { bg: string; fg: string }) => (
    <button
      key={id}
      type="button"
      onClick={() => onFilter(id)}
      className={`inline-flex items-center gap-1.5 rounded-full border px-3 py-1 text-[12.5px] ${active === id ? (color ? 'font-medium' : 'border-ink bg-ink text-canvas') : 'border-hairline text-muted hover:text-ink'}`}
      style={active === id && color ? { background: color.bg, color: color.fg, borderColor: color.fg } : undefined}
    >
      {color && <span className="h-2 w-2 rounded-full" style={{ background: color.fg }} />}
      {label} <span className="font-mono text-[11px] opacity-70">{count}</span>
    </button>
  )
  return (
    <div className="space-y-3">
      {milestones.length > 0 && (
        <div className="grid gap-3 sm:grid-cols-2 xl:grid-cols-3">
          {milestones.map((m) => {
            const mine = tasks.filter((t) => t.milestone_id === m.id)
            const done = mine.filter((t) => t.status === 'done').length
            const pct = mine.length ? Math.round((done / mine.length) * 100) : 0
            const late = !m.done && m.due_at && new Date(m.due_at).getTime() + 86400000 <= Date.now()
            const c = projectColor(m.id)
            return (
              <button
                key={m.id}
                type="button"
                onClick={() => onEdit(m)}
                className={`ui-card ui-card-link border-t-[3px] p-3.5 text-left ${late ? '!border-tone-error-bright/70' : ''}`}
                style={{ borderTopColor: m.done ? 'var(--color-tone-ok-bright)' : late ? 'var(--color-tone-error-bright)' : c.fg }}
              >
                <div className="flex items-center gap-2">
                  <span className="flex h-6 w-6 shrink-0 items-center justify-center rounded-md" style={{ background: m.done ? 'var(--color-tone-ok-soft)' : late ? 'var(--color-tone-error-soft)' : c.bg }}>
                    <Flag className="h-3.5 w-3.5" style={{ color: m.done ? 'var(--color-tone-ok-bright)' : late ? 'var(--color-tone-error-bright)' : c.fg }} />
                  </span>
                  <span className={`truncate text-[13.5px] font-medium ${m.done ? 'text-muted line-through' : 'text-ink'}`}>{m.title}</span>
                  <span className={`ml-auto shrink-0 rounded-full px-2 text-[12px] leading-5 ${late ? 'bg-tone-error-soft font-medium text-tone-error' : m.done ? 'bg-tone-ok-soft text-tone-ok' : 'text-muted'}`}>
                    {m.done ? '已完成' : m.due_at ? dueLabel(m.due_at, true) + (late ? ' · 逾期' : '') : '未定日期'}
                  </span>
                </div>
                <div className="mt-2.5 h-1.5 overflow-hidden rounded-full bg-surface-sunken">
                  <div
                    className="h-full rounded-full"
                    style={{ width: `${m.done ? 100 : pct}%`, background: m.done || pct === 100 ? 'var(--color-tone-ok-bright)' : late ? 'var(--color-tone-error-bright)' : c.fg }}
                  />
                </div>
                <div className="mt-1.5 flex text-[11.5px] text-muted">
                  {done}/{mine.length} 个任务完成
                  <span className="ml-auto font-mono font-medium" style={{ color: m.done || pct === 100 ? 'var(--color-tone-ok)' : c.fg }}>
                    {m.done ? 100 : pct}%
                  </span>
                </div>
              </button>
            )
          })}
        </div>
      )}
      <div className="flex flex-wrap items-center gap-2">
        {chip(ALL, '全部', tasks.length)}
        {milestones.map((m) => chip(m.id, m.title, tasks.filter((t) => t.milestone_id === m.id).length, projectColor(m.id)))}
        {milestones.length > 0 && chip(NONE, '未分配', tasks.filter((t) => !t.milestone_id).length)}
        <button type="button" className="ui-btn ui-btn-ghost h-7 px-2 text-[12px]" onClick={onAdd}>
          <Flag className="h-3.5 w-3.5" /> 新建里程碑
        </button>
      </div>
    </div>
  )
}

// ---------------------------------------------------------------- board

function Board({
  projectId,
  tasks,
  msName,
  onOpen,
  onQuickStatus,
  onMoved,
}: {
  projectId: string
  tasks: Task[]
  msName: (id: string) => string | undefined
  onOpen: (t: Task) => void
  onQuickStatus: (t: Task, next: TaskStatus) => void
  onMoved: () => void
}) {
  const { notify } = useShell()
  const [dragId, setDragId] = useState<string | null>(null)
  const [over, setOver] = useState<{ col: TaskStatus; index: number } | null>(null)
  const [optimistic, setOptimistic] = useState<Task[] | null>(null)
  const list = optimistic || tasks
  useEffect(() => setOptimistic(null), [tasks])

  const columns = useMemo(() => {
    const by: Record<TaskStatus, Task[]> = { todo: [], doing: [], done: [] }
    for (const t of list) by[t.status].push(t)
    for (const c of COLUMNS) by[c].sort((a, b) => a.sort_order - b.sort_order || a.number - b.number)
    // Done: most recently finished first is more useful than manual order.
    by.done.sort((a, b) => (b.done_at || '').localeCompare(a.done_at || '') || a.sort_order - b.sort_order)
    return by
  }, [list])

  const drop = async (col: TaskStatus, index: number) => {
    const id = dragId
    setDragId(null)
    setOver(null)
    if (!id) return
    const moving = list.find((t) => t.id === id)
    if (!moving) return
    const target = columns[col].filter((t) => t.id !== id)
    target.splice(Math.min(index, target.length), 0, { ...moving, status: col })
    const ids = target.map((t) => t.id)
    // Apply locally first so the card does not jump back while the request runs.
    setOptimistic(
      list.map((t) => {
        const i = ids.indexOf(t.id)
        return i >= 0 ? { ...t, status: col, sort_order: i + 1, done_at: col === 'done' ? t.done_at || new Date().toISOString() : null } : t
      }),
    )
    try {
      await planApi.moveTasks(projectId, col, ids)
    } catch (e: any) {
      notify(e.message, true)
      setOptimistic(null)
    }
    onMoved()
  }

  return (
    <div className="grid gap-4 lg:grid-cols-3">
      {COLUMNS.map((col) => (
        <div
          key={col}
          className={`flex min-h-[200px] flex-col rounded-lg border border-t-[3px] bg-surface p-2 ${COLUMN_STYLE[col].edge} ${over?.col === col ? 'border-x-tone-info-bright border-b-tone-info-bright' : 'border-x-hairline-soft border-b-hairline-soft'}`}
          onDragOver={(e) => {
            if (!dragId) return
            e.preventDefault()
            if (over?.col !== col || over.index < 0) setOver({ col, index: columns[col].length })
          }}
          onDrop={(e) => {
            e.preventDefault()
            drop(col, over?.col === col ? over.index : columns[col].length)
          }}
          onDragLeave={(e) => {
            if (!e.currentTarget.contains(e.relatedTarget as Node)) setOver(null)
          }}
        >
          <div className="flex items-center justify-between px-1.5 pb-2 pt-1">
            <span className="inline-flex items-center gap-2 text-[12.5px] font-medium text-ink">
              <span className={`h-2 w-2 rounded-full ${COLUMN_STYLE[col].dot}`} />
              {STATUS_LABEL[col]}
            </span>
            <span className={`rounded-full px-2 font-mono text-[11px] leading-[18px] ${COLUMN_STYLE[col].count}`}>{columns[col].length}</span>
          </div>
          <div className="flex-1 space-y-1.5">
            {columns[col].map((t, i) => (
              <div
                key={t.id}
                onDragOver={(e) => {
                  if (!dragId) return
                  e.preventDefault()
                  e.stopPropagation()
                  const r = e.currentTarget.getBoundingClientRect()
                  const index = e.clientY < r.top + r.height / 2 ? i : i + 1
                  if (over?.col !== col || over.index !== index) setOver({ col, index })
                }}
              >
                {over?.col === col && over.index === i && dragId !== t.id && <DropLine />}
                <TaskCard t={t} msName={msName} done={col === 'done'} dragging={dragId === t.id} onOpen={() => onOpen(t)} onQuickStatus={(next) => onQuickStatus(t, next)} onDragStart={() => setDragId(t.id)} onDragEnd={() => (setDragId(null), setOver(null))} />
              </div>
            ))}
            {over?.col === col && over.index >= columns[col].length && <DropLine />}
            {columns[col].length === 0 && !dragId && <div className="px-2 py-6 text-center text-[12px] text-muted-soft">拖动任务到这里</div>}
          </div>
        </div>
      ))}
    </div>
  )
}

function DropLine() {
  return <div className="mb-1.5 h-0.5 rounded-full bg-tone-info" />
}

const PRIORITY_CLS = ['', 'bg-tone-info-soft text-tone-info', 'bg-tone-warn-soft text-tone-warn', 'bg-tone-error-soft text-tone-error']
const PRIORITY_STRIPE = ['before:bg-transparent', 'before:bg-tone-info-bright', 'before:bg-tone-warn-bright', 'before:bg-tone-error-bright']

function TaskCard({
  t,
  msName,
  done,
  dragging,
  onOpen,
  onQuickStatus,
  onDragStart,
  onDragEnd,
}: {
  t: Task
  msName: (id: string) => string | undefined
  done?: boolean
  dragging: boolean
  onOpen: () => void
  onQuickStatus: (next: TaskStatus) => void
  onDragStart: () => void
  onDragEnd: () => void
}) {
  const overdue = isOverdue(t)
  const ms = t.milestone_id ? msName(t.milestone_id) : undefined
  const nextStatus: TaskStatus = t.status === 'todo' ? 'doing' : t.status === 'doing' ? 'done' : 'todo'
  return (
    <div
      role="button"
      tabIndex={0}
      draggable
      onDragStart={(e) => {
        e.dataTransfer.effectAllowed = 'move'
        e.dataTransfer.setData('text/plain', t.id)
        onDragStart()
      }}
      onDragEnd={onDragEnd}
      onClick={onOpen}
      onKeyDown={(e) => e.key === 'Enter' && onOpen()}
      className={`group relative cursor-pointer overflow-hidden rounded-md border bg-canvas px-3 py-2 shadow-xs before:absolute before:inset-y-0 before:left-0 before:w-[3px] ${
        done ? 'border-hairline-soft before:bg-tone-ok-bright' : overdue ? 'border-tone-error-line hover:border-tone-error-bright/60 ' + PRIORITY_STRIPE[t.priority] : 'border-hairline hover:border-hairline-strong ' + PRIORITY_STRIPE[t.priority]
      } ${dragging ? 'opacity-40' : ''}`}
    >
      <div className="flex items-start gap-2">
        <span className="shrink-0 pt-px font-mono text-[11px] text-muted-soft">#{t.number}</span>
        <span className={`min-w-0 flex-1 text-[13px] leading-snug ${t.status === 'done' ? 'text-muted line-through' : 'text-ink'}`}>{t.title}</span>
        <button
          type="button"
          onClick={(e) => {
            e.stopPropagation()
            onQuickStatus(nextStatus)
          }}
          className="shrink-0 rounded px-1 text-[11px] text-muted opacity-100 hover:bg-surface hover:text-primary sm:opacity-0 sm:group-hover:opacity-100"
          title={`快捷移至「${STATUS_LABEL[nextStatus]}」`}
        >
          → {STATUS_LABEL[nextStatus]}
        </button>
      </div>
      {t.description.trim() && (
        <p className={`mt-1 line-clamp-2 whitespace-pre-line pl-6 text-[12px] leading-relaxed ${t.status === 'done' ? 'text-muted-soft' : 'text-muted'}`}>
          {t.description.trim()}
        </p>
      )}
      {(t.due_at || ms || t.priority > 0 || (t.commits?.length || 0) > 0) && (
        <div className="mt-1.5 flex flex-wrap items-center gap-x-2.5 gap-y-1 pl-6 text-[11.5px] text-muted">
          {t.priority > 0 && <span className={`rounded-sm px-1.5 font-medium leading-[18px] ${PRIORITY_CLS[t.priority]}`}>{PRIORITY_LABEL[t.priority]}优先</span>}
          {t.due_at && (
            <span className={`inline-flex items-center gap-1 ${overdue ? 'rounded-sm bg-tone-error-soft px-1.5 font-medium leading-[18px] text-tone-error' : ''}`}>
              <CalendarDays className="h-3 w-3" />
              {dueLabel(t.due_at, t.all_day)}
              {overdue && ' · 已过期'}
            </span>
          )}
          {ms && (
            <span className="inline-flex min-w-0 items-center gap-1" style={{ color: projectColor(t.milestone_id!).fg }}>
              <Flag className="h-3 w-3 shrink-0" />
              <span className="truncate">{ms}</span>
            </span>
          )}
          {(t.commits?.length || 0) > 0 && (
            <span className="inline-flex items-center gap-1" title={t.closed_by_commit ? '由提交关闭' : '关联提交'}>
              <GitCommitHorizontal className="h-3 w-3" />
              {t.commits!.length}
            </span>
          )}
        </div>
      )}
    </div>
  )
}

function AIDecomposeDialog({
  projectId,
  milestones,
  defaultMilestoneId,
  onClose,
  onCreated,
}: {
  projectId: string
  milestones: Milestone[]
  defaultMilestoneId: string
  onClose: () => void
  onCreated: () => void
}) {
  const { notify } = useShell()
  const [prompt, setPrompt] = useState('')
  const [milestoneId, setMilestoneId] = useState(defaultMilestoneId)
  const [items, setItems] = useState<(DecomposedTask & { checked: boolean })[]>([])
  const [loading, setLoading] = useState(false)
  const [saving, setSaving] = useState(false)
  const [err, setErr] = useState('')

  const generate = async () => {
    if (!prompt.trim()) return
    setLoading(true)
    setErr('')
    try {
      const r = await projectAiApi.decomposePlan(projectId, prompt.trim(), milestoneId)
      setItems((r.tasks || []).map((t) => ({ ...t, checked: true })))
    } catch (e: any) {
      setErr(e.message || '拆解失败')
    } finally {
      setLoading(false)
    }
  }

  const commit = async () => {
    const selected = items.filter((x) => x.checked && x.title.trim())
    if (selected.length === 0) return
    setSaving(true)
    try {
      for (const t of selected) {
        let dueAt: string | null = null
        if (t.suggested_due_days && t.suggested_due_days > 0) {
          const d = new Date()
          d.setHours(0, 0, 0, 0)
          d.setDate(d.getDate() + t.suggested_due_days)
          dueAt = d.toISOString()
        }
        await planApi.createTask(projectId, {
          title: t.title.trim(),
          description: t.description.trim(),
          status: 'todo',
          priority: t.priority,
          milestone_id: milestoneId,
          due_at: dueAt,
          all_day: true,
          remind_minutes: NO_REMINDER,
        })
      }
      notify(`已批量创建 ${selected.length} 个任务`)
      onCreated()
    } catch (e: any) {
      setErr(e.message || '创建失败')
    } finally {
      setSaving(false)
    }
  }

  return (
    <Dialog
      title="AI 拆解需求为看板任务"
      description="输入一段需求、Feature 或重构目标，AI 将拆解为可执行任务列表供确认后批量创建。"
      onClose={onClose}
      wide="xl"
      footer={
        <>
          <button type="button" className="ui-btn" onClick={onClose}>
            取消
          </button>
          {items.length > 0 && (
            <button
              type="button"
              className="ui-btn ui-btn-primary"
              disabled={saving || items.filter((x) => x.checked).length === 0}
              onClick={() => void commit()}
            >
              {saving && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
              批量创建 ({items.filter((x) => x.checked).length})
            </button>
          )}
        </>
      }
    >
      <div className="space-y-4">
        <div className="space-y-2">
          <textarea
            className="ui-textarea min-h-[96px]"
            placeholder="例如：为项目补充 OAuth2 登录与角色权限管理，支持 GitHub 和 Google 两种登录方式，并补齐审计日志与集成测试…"
            value={prompt}
            onChange={(e) => setPrompt(e.target.value)}
          />
          <div className="flex flex-wrap items-center justify-between gap-2">
            <select className="ui-select h-8 w-auto text-[12.5px]" value={milestoneId} onChange={(e) => setMilestoneId(e.target.value)}>
              <option value="">不关联里程碑</option>
              {milestones.map((m) => (
                <option key={m.id} value={m.id}>
                  归属里程碑：{m.title}
                </option>
              ))}
            </select>
            <button type="button" className="ui-btn ui-btn-primary h-8" disabled={loading || !prompt.trim()} onClick={() => void generate()}>
              {loading ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Sparkles className="h-3.5 w-3.5" />}
              {items.length > 0 ? '重新拆解' : '开始拆解'}
            </button>
          </div>
        </div>

        {err && <Notice tone="error">{err}</Notice>}

        {items.length > 0 && (
          <div className="space-y-2">
            <div className="text-[12px] font-medium text-muted">预览任务（可勾选与微调标题/说明）</div>
            <div className="max-h-[42vh] space-y-2 overflow-y-auto pr-1">
              {items.map((it, idx) => (
                <div key={idx} className="flex items-start gap-2.5 rounded-lg border border-hairline-soft bg-surface/60 p-2.5">
                  <input
                    type="checkbox"
                    className="mt-2"
                    checked={it.checked}
                    onChange={(e) => setItems(items.map((x, j) => (j === idx ? { ...x, checked: e.target.checked } : x)))}
                  />
                  <div className="min-w-0 flex-1 space-y-1.5">
                    <div className="flex flex-wrap items-center gap-2">
                      <input
                        className="ui-input h-8 min-w-[160px] flex-1 text-[13px]"
                        value={it.title}
                        onChange={(e) => setItems(items.map((x, j) => (j === idx ? { ...x, title: e.target.value } : x)))}
                      />
                      <select
                        className="ui-select h-8 w-24 text-[12px]"
                        value={it.priority}
                        onChange={(e) => setItems(items.map((x, j) => (j === idx ? { ...x, priority: Number(e.target.value) as 0 | 1 | 2 | 3 } : x)))}
                      >
                        <option value={0}>无优先</option>
                        <option value={1}>低优先</option>
                        <option value={2}>中优先</option>
                        <option value={3}>高优先</option>
                      </select>
                      {it.suggested_due_days ? <span className="text-[11.5px] text-muted">+{it.suggested_due_days}天</span> : null}
                    </div>
                    <input
                      className="ui-input h-7 text-[12px] text-muted"
                      value={it.description}
                      placeholder="任务说明（可选）"
                      onChange={(e) => setItems(items.map((x, j) => (j === idx ? { ...x, description: e.target.value } : x)))}
                    />
                  </div>
                </div>
              ))}
            </div>
          </div>
        )}
      </div>
    </Dialog>
  )
}
