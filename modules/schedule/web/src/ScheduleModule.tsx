import { useCallback, useEffect, useMemo, useState } from 'react'
import { useCapabilityAvailable } from '@workbench/shell'
import { pageNotificationsEnabled, api, initialTab, readHash, writeHash, ShellLayout, SidebarNav, type NavItem, useRegisterCommands, useShell, type CommandItem, OPEN_REF_EVENT, openLink, openRefEvent, useLiveEvent } from './runtime'
import {
  CalendarClock,
  CalendarDays,
  CalendarRange,
  CheckCircle2,
  CheckSquare,
  ChevronLeft,
  ChevronRight,
  FolderGit2,
  Inbox,
  Layers,
  List,
  ListTodo,
  Pencil,
  Plus,
  Search,
  Sparkles,
  Sun,
  Target,
  X,
} from 'lucide-react'
import { ScheduleFooterSettings } from './FooterSettings'
import { listProjectsViaBroker, projectColor, TaskDialog } from './bridges'
import {
  NEXT_KEPT_MSG,
  NO_REMINDER,
  openOccurrence,
  scheduleApi,
  todoApi,
  type AggregatedProjectTask,
  type EventInput,
  type Occurrence,
  type RepeatScope,
  type ScheduleEvent,
  type ScheduleTodo,
  type TodoCounts,
  type TodoInput,
  type TodoList,
  type TodoSmartView,
  blankInput,
} from './api'
import { addDays, fmtTime, isPastDay, PAST_DAY_MSG, fromInputs, sameDay, startOfDay, startOfMonth, startOfWeek, toDateInput } from './dates'
import { EventDialog } from './EventDialog'
import { SearchResults } from './SearchResults'
import { shiftDays } from './RepeatField'
import { RepeatScopeDialog } from './RepeatScopeDialog'
import { nextHalfHour, QuickAdd, whenLabel } from './QuickAdd'
import { PromoteTodoDialog, TodoDialog, TodoListDialog } from './TodoDialog'
import { GoalsView } from './GoalsView'
import { TodayPlanView } from './TodayPlanView'
import { TodosView, type TodoScope } from './TodosView'
import { useDayChange, useToday } from './useToday'
import { canSnooze, SNOOZE_CHOICES, snoozeReminder } from './snooze'
import { AgendaView, KIND_COLOR, KIND_LABEL, kindOf, MonthView, WeekView, type ViewProps } from './views'

export type ScheduleTab = 'today' | 'goals' | 'todos' | 'agenda' | 'week' | 'month'
const VALID_TABS: readonly ScheduleTab[] = ['today', 'goals', 'todos', 'agenda', 'week', 'month']

const SHOW_TASKS_KEY = 'workbench:schedule:show_project_tasks'

function range(tab: ScheduleTab, anchor: Date): [Date, Date] {
  if (tab === 'month') {
    const first = startOfWeek(startOfMonth(anchor))
    return [first, addDays(first, 42)]
  }
  if (tab === 'week') {
    const first = startOfWeek(anchor)
    return [first, addDays(first, 7)]
  }
  const from = startOfDay(anchor)
  return [from, addDays(from, 30)]
}

function blankTodoInput(scope: TodoScope): TodoInput {
  const due = scope.kind === 'smart' && scope.view === 'today' ? startOfDay(new Date()).toISOString() : null
  return {
    list_id: scope.kind === 'list' ? scope.listId : '',
    title: '',
    description: '',
    priority: 0,
    tags: [],
    due_at: due,
    all_day: true,
    remind_minutes: NO_REMINDER,
    repeat: 'none',
    repeat_until: null,
    note_id: '',
    project_id: scope.kind === 'project' ? scope.projectId : '',
  }
}

export type DialogState = { event?: ScheduleEvent; initial?: EventInput } | null
export type TodoDialogState = { todo?: ScheduleTodo; initial?: Partial<TodoInput>; asProjectTask?: boolean } | null

const SMART_VIEWS: { id: TodoSmartView; label: string; icon: any }[] = [
  { id: 'inbox', label: '收集箱', icon: Inbox },
  { id: 'today', label: '今天', icon: Sun },
  { id: 'upcoming', label: '近期 7 天', icon: CalendarClock },
  { id: 'all', label: '全部待办', icon: Layers },
  { id: 'done', label: '已完成', icon: CheckCircle2 },
]

/** "日程" module: GTD todos + agenda, week and month views with quick add and reminders. */
export function ScheduleModule({
  active,
  controlledTab,
  onControlledTabChange,
}: {
  active: boolean
  controlledTab?: ScheduleTab
  onControlledTabChange?: (tab: ScheduleTab) => void
}) {
  const { notify, closeSidebar } = useShell()
  const [tabState, setTabState] = useState<ScheduleTab>(() => controlledTab || initialTab('schedule', VALID_TABS, 'agenda'))
  const tab = controlledTab || tabState
  const setTab = useCallback(
    (t: ScheduleTab) => {
      setTabState(t)
      if (onControlledTabChange) onControlledTabChange(t)
      else writeHash('schedule', t)
    },
    [onControlledTabChange],
  )
  useEffect(() => {
    if (controlledTab) {
      setTabState(controlledTab)
      return
    }
    if (!active) return
    const h = readHash()
    if (h.module === 'schedule' && h.tab !== tab && VALID_TABS.includes(h.tab as ScheduleTab)) {
      setTabState(h.tab as ScheduleTab)
      return
    }
    writeHash('schedule', tab)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [active, tab, controlledTab])
  useEffect(() => {
    const onHash = () => {
      const h = readHash()
      if (h.module === 'schedule' && VALID_TABS.includes(h.tab as ScheduleTab)) setTabState(h.tab as ScheduleTab)
    }
    window.addEventListener('hashchange', onHash)
    return () => window.removeEventListener('hashchange', onHash)
  }, [])

  // Calendar state
  const [anchor, setAnchor] = useState(() => new Date())
  const [items, setItems] = useState<Occurrence[] | null>(null)
  const [dialog, setDialog] = useState<DialogState>(null)
  const [search, setSearch] = useState('')
  const [from, to] = useMemo(() => range(tab, anchor), [tab, anchor])
  const today = useToday()
  // Left open overnight: keep showing the current day, unless the user is looking at another date.
  useDayChange(today, (prev) => {
    setAnchor((a) => (sameDay(a, prev) ? new Date() : a))
    reloadAll()
  })

  // Todos state (default to 'all' so both personal todos and aggregated project tasks are immediately visible)
  const [todoScope, setTodoScope] = useState<TodoScope>({ kind: 'smart', view: 'all' })
  const [todoLists, setTodoLists] = useState<TodoList[]>([])
  const [todoCounts, setTodoCounts] = useState<TodoCounts>({ inbox: 0, today: 0, overdue: 0, upcoming: 0, all: 0, done: 0 })
  const [todos, setTodos] = useState<ScheduleTodo[] | null>(null)
  const [allOpenTodos, setAllOpenTodos] = useState<ScheduleTodo[]>([])
  const [projectTasks, setProjectTasks] = useState<AggregatedProjectTask[]>([])
  const [projects, setProjects] = useState<{ id: string; name: string; archived: boolean }[]>([])
  const [showProjectTasks, setShowProjectTasks] = useState<boolean>(() => {
    try {
      return localStorage.getItem(SHOW_TASKS_KEY) !== '0'
    } catch {
      return true
    }
  })
  const toggleShowProjectTasks = useCallback((v: boolean) => {
    setShowProjectTasks(v)
    try {
      localStorage.setItem(SHOW_TASKS_KEY, v ? '1' : '0')
    } catch {
      // ignore
    }
  }, [])

  const [todoDlg, setTodoDlg] = useState<TodoDialogState>(null)
  const [editingTask, setEditingTask] = useState<AggregatedProjectTask | null>(null)
  const [promoteTodo, setPromoteTodo] = useState<ScheduleTodo | null>(null)
  const [listDlg, setListDlg] = useState<{ list?: TodoList | null } | null>(null)

  const loadCalendar = useCallback(async () => {
    try {
      setItems(await scheduleApi.occurrences(from, to))
    } catch (e: any) {
      setItems((prev) => prev ?? [])
      notify('读取日程失败：' + e.message, true)
    }
  }, [from, to, notify])

  // Project tasks and names come from the projects module's backend capabilities, whose catalog
  // loads after the first render: reload once they become available instead of waiting for the
  // next live refresh (cold start used to show no project tasks).
  const projectTasksOn = useCapabilityAvailable('projects.list_tasks.v1')
  const projectsOn = useCapabilityAvailable('projects.list.v1')

  const loadMeta = useCallback(async () => {
    try {
      const [lr, openTodos, tasks, projs] = await Promise.all([
        todoApi.lists(),
        todoApi.list({ view: 'all' }),
        todoApi.projectTasks({ status: 'all' }).catch(() => [] as AggregatedProjectTask[]),
        listProjectsViaBroker().catch(() => []),
      ])
      setTodoLists(lr.lists)
      setTodoCounts(lr.counts)
      setAllOpenTodos(openTodos)
      setProjectTasks(tasks)
      setProjects(projs)
    } catch {
      // keep previous state on transient errors
    }
  }, [projectTasksOn, projectsOn])

  const loadScopedTodos = useCallback(async () => {
    try {
      const params =
        todoScope.kind === 'smart'
          ? { view: todoScope.view }
          : todoScope.kind === 'list'
            ? { list_id: todoScope.listId }
            : { project_id: todoScope.projectId }
      setTodos(await todoApi.list(params))
    } catch (e: any) {
      setTodos((prev) => prev ?? [])
      notify('读取待办失败：' + e.message, true)
    }
  }, [todoScope, notify])

  const reloadAll = useCallback(() => {
    void loadMeta()
    if (tab === 'todos') void loadScopedTodos()
    else if (tab !== 'today' && tab !== 'goals') void loadCalendar()
  }, [tab, loadMeta, loadScopedTodos, loadCalendar])

  useEffect(() => {
    if (!active) return
    void loadMeta()
  }, [active, loadMeta])

  useEffect(() => {
    if (!active) return
    if (tab === 'todos') void loadScopedTodos()
    else if (tab !== 'today' && tab !== 'goals') void loadCalendar()
  }, [active, tab, loadScopedTodos, loadCalendar])

  useLiveEvent((m) => {
    if (!active) return
    if (m.type === 'schedule.changed' || m.type === 'todos.changed' || m.type === 'projects.changed' || m.type === 'practice.changed' || m.type === 'reset') {
      reloadAll()
    }
  })

  // Opening a schedule reminder notification jumps straight to the event or todo detail dialog.
  useEffect(() => {
    const onRef = (e: Event) => {
      const d = (e as CustomEvent).detail
      if (d?.module !== 'schedule' || !d?.ref) return
      const ref = String(d.ref)
      if (d.tab === 'todos' || ref.startsWith('todo:')) {
        const id = ref.replace(/^todo:/, '')
        todoApi
          .get(id)
          .then((td) => setTodoDlg({ todo: td }))
          .catch(() => {})
        return
      }
      scheduleApi
        .get(ref)
        .then((ev) => setDialog({ event: ev }))
        .catch(() => {
          todoApi
            .get(ref)
            .then((td) => setTodoDlg({ todo: td }))
            .catch(() => {})
        })
    }
    // The page's own ref event and the shell's (openLink of a schedule entity) — both filtered to schedule.
    const shellRef = openRefEvent()
    window.addEventListener(OPEN_REF_EVENT, onRef)
    window.addEventListener(shellRef, onRef)
    return () => {
      window.removeEventListener(OPEN_REF_EVENT, onRef)
      window.removeEventListener(shellRef, onRef)
    }
  }, [])

  const openNew = useCallback((initial?: EventInput) => setDialog({ initial: initial || blankInput(nextHalfHour()) }), [])
  const openNewTodo = useCallback(
    (initial?: Partial<TodoInput>, asProjectTask = false) => setTodoDlg({ initial: initial || blankTodoInput(todoScope), asProjectTask }),
    [todoScope],
  )

  const openTodoFromOccurrence = useCallback(
    (o: Occurrence) => {
      if (!o.ref) return
      todoApi
        .get(o.ref)
        .then((td) => setTodoDlg({ todo: td }))
        .catch((e: any) => notify('读取待办失败：' + e.message, true))
    },
    [notify],
  )

  const toggleTodoOccurrence = useCallback(
    async (o: Occurrence) => {
      if (!o.ref) return
      try {
        const res = await todoApi.toggle(o.ref, !o.done)
        if (res.next) notify(`已完成「${o.title}」，已生成下次待办`)
        else if (res.next_kept) notify(NEXT_KEPT_MSG)
        reloadAll()
      } catch (e: any) {
        notify('更新待办失败：' + e.message, true)
      }
    },
    [notify, reloadAll],
  )

  // Dragged on the calendar; repeating events first ask which occurrences to move.
  const [moving, setMoving] = useState<{ o: Occurrence; start: Date; end: Date } | null>(null)
  const applyMove = async (o: Occurrence, start: Date, end: Date, scope: RepeatScope = 'all') => {
    const was = new Date(o.start)
    const days = shiftDays(o.repeat_days || [], was, start)
    const undo = async (fn: () => Promise<unknown>) => {
      try {
        await fn()
        reloadAll()
      } catch (e: any) {
        notify('撤销失败：' + e.message, true)
      }
    }
    try {
      let revert: () => Promise<unknown>
      if (o.source === 'todo') {
        await todoApi.reschedule(o.ref!, { due_at: start.toISOString(), repeat_days: days })
        revert = () => todoApi.reschedule(o.ref!, { due_at: o.start, repeat_days: o.repeat_days || [] })
      } else {
        const saved = await scheduleApi.reschedule(o.id, { start_at: start.toISOString(), end_at: end.toISOString(), repeat_days: days }, { scope, date: o.date })
        // Put back where it was; after a partial change that is the new event or series.
        const shift = Math.round((startOfDay(start).getTime() - startOfDay(was).getTime()) / 86400000)
        const date = saved.repeat !== 'none' && o.date ? toDateInput(addDays(fromInputs(o.date)!, shift)) : undefined
        revert = () => scheduleApi.reschedule(saved.id, { start_at: o.start, end_at: o.end, repeat_days: o.repeat_days || [] }, { scope: 'all', date })
      }
      const day = `${start.getMonth() + 1}月${start.getDate()}日`
      const text = `「${o.title}」已改到 ${day}${o.all_day ? '' : ' ' + fmtTime(start)}`
      // A past day cannot be moved back to.
      if (isPastDay(was) && !sameDay(was, start)) notify(text)
      else notify(text, { actionLabel: '撤销', onClick: () => void undo(revert) })
    } catch (e: any) {
      notify('移动失败：' + e.message, true)
    }
    reloadAll()
  }
  const moveOccurrence = (o: Occurrence, start: Date, end: Date) => {
    if (start.getTime() === new Date(o.start).getTime() && end.getTime() === new Date(o.end).getTime()) return
    if (isPastDay(start) && !sameDay(start, new Date(o.start))) return notify(PAST_DAY_MSG, true)
    setItems((list) => list && list.map((x) => (x === o ? { ...x, start: start.toISOString(), end: end.toISOString() } : x)))
    if (o.date) setMoving({ o, start, end })
    else void applyMove(o, start, end)
  }

  const commands = useMemo<CommandItem[]>(
    () => [
      { id: 'schedule.new', category: '日程', title: '新建日程', icon: Plus, module: 'schedule', run: () => openNew() },
      {
        id: 'schedule.new_todo',
        category: '日程',
        title: '新建待办',
        icon: ListTodo,
        module: 'schedule',
        run: () => {
          setTab('todos')
          openNewTodo()
        },
      },
      { id: 'schedule.page.todos', category: '页面跳转', title: '待办', sub: '日程 · GTD 待办', keywords: ['schedule', 'todo', 'gtd', '日程'], icon: CheckSquare, module: 'schedule', run: () => setTab('todos') },
      { id: 'schedule.page.agenda', category: '页面跳转', title: '日程列表', sub: '日程 · 列表视图', keywords: ['schedule', 'agenda', '日程'], icon: List, module: 'schedule', run: () => setTab('agenda') },
      { id: 'schedule.page.week', category: '页面跳转', title: '周视图', sub: '日程 · 周视图', keywords: ['schedule', 'week', '日程', '日历'], icon: CalendarRange, module: 'schedule', run: () => setTab('week') },
      { id: 'schedule.page.month', category: '页面跳转', title: '月视图', sub: '日程 · 月视图', keywords: ['schedule', 'month', '日程', '日历'], icon: CalendarDays, module: 'schedule', run: () => setTab('month') },
    ],
    [openNew, openNewTodo, setTab],
  )
  useRegisterCommands('schedule', commands)

  // Active projects that have at least one open task or open linked todo.
  const activeProjectGroups = useMemo(() => {
    const counts = new Map<string, { id: string; name: string; count: number }>()
    const pName = new Map(projects.map((p) => [p.id, p.name]))
    for (const tk of projectTasks) {
      if (tk.status === 'done') continue
      const name = tk.project_name || pName.get(tk.project_id)
      if (!name) continue
      const cur = counts.get(tk.project_id) || { id: tk.project_id, name, count: 0 }
      cur.count++
      counts.set(tk.project_id, cur)
    }
    for (const td of allOpenTodos) {
      if (!td.project_id || td.done) continue
      const name = td.project_name || pName.get(td.project_id)
      if (!name) continue
      const cur = counts.get(td.project_id) || { id: td.project_id, name, count: 0 }
      cur.count++
      counts.set(td.project_id, cur)
    }
    return [...counts.values()].sort((a, b) => b.count - a.count || a.name.localeCompare(b.name))
  }, [projectTasks, allOpenTodos, projects])

  // Smart-view counters combining personal todos + aggregated project tasks (when enabled).
  const displayCounts = useMemo(() => {
    const c = { ...todoCounts }
    if (!showProjectTasks) return c
    const now = new Date()
    const today0 = startOfDay(now)
    const tomorrow0 = addDays(today0, 1)
    const next7 = addDays(today0, 7)
    for (const tk of projectTasks) {
      if (tk.status === 'done') {
        c.done++
        continue
      }
      c.all++
      if (tk.due_at) {
        const d = new Date(tk.due_at)
        const overdueCut = tk.all_day ? addDays(startOfDay(d), 1) : d
        if (overdueCut <= now) c.overdue++
        if (d < tomorrow0) c.today++
        if (d < next7) c.upcoming++
      }
    }
    return c
  }, [todoCounts, projectTasks, showProjectTasks])

  const navItems = useMemo<NavItem<ScheduleTab>[]>(
    () => [
      { id: 'today', label: '今日规划', icon: Sparkles },
      { id: 'goals', label: '目标', icon: Target },
      { id: 'todos', label: '待办', icon: CheckSquare, badge: displayCounts.today || displayCounts.all || undefined, alert: displayCounts.overdue > 0 },
      { id: 'agenda', label: '日程列表', icon: List },
      { id: 'week', label: '周视图', icon: CalendarRange },
      { id: 'month', label: '月视图', icon: CalendarDays },
    ],
    [displayCounts.today, displayCounts.all, displayCounts.overdue],
  )

  if (!active) return null

  const step = (dir: number) => {
    if (tab === 'month') setAnchor((a) => new Date(a.getFullYear(), a.getMonth() + dir, 1))
    else if (tab === 'week') setAnchor((a) => addDays(a, 7 * dir))
    else setAnchor((a) => addDays(a, 30 * dir))
  }
  const calTitle =
    tab === 'month' ? `${anchor.getFullYear()}年${anchor.getMonth() + 1}月` : `${from.getMonth() + 1}月${from.getDate()}日 – ${addDays(to, -1).getMonth() + 1}月${addDays(to, -1).getDate()}日`

  const todoScopeTitle =
    todoScope.kind === 'smart'
      ? SMART_VIEWS.find((v) => v.id === todoScope.view)?.label || '待办'
      : todoScope.kind === 'list'
        ? todoLists.find((l) => l.id === todoScope.listId)?.name || '清单'
        : projects.find((p) => p.id === todoScope.projectId)?.name || '项目待办'

  const viewProps: ViewProps = {
    anchor,
    items: items || [],
    onOpen: (o) => openOccurrence(o, (e) => setDialog({ event: e }), openTodoFromOccurrence),
    onMove: (o, start, end) => void moveOccurrence(o, start, end),
    onCreateAt: (start, kind, end) => {
      if (isPastDay(start)) return notify(PAST_DAY_MSG, true)
      openNew(kind === 'allDay' ? blankInput(startOfDay(start), true) : blankInput(kind === 'day' ? new Date(start.getFullYear(), start.getMonth(), start.getDate(), 9) : start, false, end))
    },
    onToggleTodo: toggleTodoOccurrence,
  }

  return (
    <ShellLayout
      actions={
        tab === 'todos' ? (
          <button type="button" onClick={() => openNewTodo()} className="ui-btn ui-btn-primary w-full">
            <Plus className="h-3.5 w-3.5" /> 新建待办
          </button>
        ) : (
          <button type="button" onClick={() => openNew()} className="ui-btn ui-btn-primary w-full">
            <Plus className="h-3.5 w-3.5" /> 新建日程
          </button>
        )
      }
      nav={
        <>
          <SidebarNav items={navItems} active={tab} onSelect={setTab} />
          {tab === 'todos' ? (
            <div className="space-y-4 pt-3">
              {/* Smart views */}
              <div>
                <div className="ui-eyebrow px-2.5 pb-1">智能视图</div>
                <div className="space-y-0.5">
                  {SMART_VIEWS.map((v) => {
                    const Icon = v.icon
                    const isSel = todoScope.kind === 'smart' && todoScope.view === v.id
                    const count = displayCounts[v.id]
                    const isOverdueToday = v.id === 'today' && displayCounts.overdue > 0
                    return (
                      <button
                        key={v.id}
                        type="button"
                        onClick={() => {
                          setTodoScope({ kind: 'smart', view: v.id })
                          closeSidebar()
                        }}
                        className={`flex w-full items-center gap-2 rounded-md px-2.5 py-1.5 text-left text-[12.5px] transition-colors ${
                          isSel ? 'bg-surface-strong font-medium text-ink' : 'text-body hover:bg-surface-strong/60'
                        }`}
                      >
                        <Icon className={`h-3.5 w-3.5 shrink-0 ${isSel ? 'text-primary' : 'text-muted'}`} />
                        <span className="min-w-0 flex-1 truncate">{v.label}</span>
                        {count > 0 && (
                          <span
                            className={`rounded-full px-1.5 font-mono text-[11px] tabular-nums ${
                              isOverdueToday ? 'bg-tone-error-soft font-medium text-tone-error' : 'text-muted'
                            }`}
                          >
                            {count}
                          </span>
                        )}
                      </button>
                    )
                  })}
                </div>
              </div>

              {/* Custom lists */}
              <div>
                <div className="flex items-center justify-between px-2.5 pb-1">
                  <span className="ui-eyebrow !p-0">清单</span>
                  <button
                    type="button"
                    onClick={() => setListDlg({ list: null })}
                    className="rounded p-0.5 text-muted hover:bg-surface-strong hover:text-ink"
                    title="新建清单"
                    aria-label="新建清单"
                  >
                    <Plus className="h-3.5 w-3.5" />
                  </button>
                </div>
                {todoLists.length === 0 ? (
                  <button
                    type="button"
                    onClick={() => setListDlg({ list: null })}
                    className="w-full rounded-md px-2.5 py-1.5 text-left text-[12px] text-muted-soft hover:bg-surface-strong/50 hover:text-muted"
                  >
                    ＋ 新建自定义清单
                  </button>
                ) : (
                  <div className="space-y-0.5">
                    {todoLists.map((l) => {
                      const isSel = todoScope.kind === 'list' && todoScope.listId === l.id
                      return (
                        <div
                          key={l.id}
                          className={`group flex items-center gap-1 rounded-md px-2.5 py-1.5 text-[12.5px] transition-colors ${
                            isSel ? 'bg-surface-strong font-medium text-ink' : 'text-body hover:bg-surface-strong/60'
                          }`}
                        >
                          <button
                            type="button"
                            onClick={() => {
                              setTodoScope({ kind: 'list', listId: l.id })
                              closeSidebar()
                            }}
                            className="flex min-w-0 flex-1 items-center gap-2 text-left"
                          >
                            {l.icon ? (
                              <span className="w-3.5 text-center text-[13px] leading-none">{l.icon}</span>
                            ) : (
                              <span className="h-2 w-2 shrink-0 rounded-full" style={{ backgroundColor: l.color || 'var(--color-primary)' }} />
                            )}
                            <span className="min-w-0 flex-1 truncate">{l.name}</span>
                          </button>
                          <button
                            type="button"
                            onClick={() => setListDlg({ list: l })}
                            className="rounded p-1 text-muted opacity-100 hover:text-ink sm:p-0.5 sm:opacity-0 sm:group-hover:opacity-100"
                            title="编辑清单"
                            aria-label="编辑清单"
                          >
                            <Pencil className="h-3 w-3" />
                          </button>
                          {!!l.todo_count && <span className="font-mono text-[11px] tabular-nums text-muted">{l.todo_count}</span>}
                        </div>
                      )
                    })}
                  </div>
                )}
              </div>

              {/* By project */}
              {activeProjectGroups.length > 0 && (
                <div>
                  <div className="ui-eyebrow px-2.5 pb-1">按项目</div>
                  <div className="space-y-0.5">
                    {activeProjectGroups.map((pg) => {
                      const isSel = todoScope.kind === 'project' && todoScope.projectId === pg.id
                      const c = projectColor(pg.id)
                      return (
                        <button
                          key={pg.id}
                          type="button"
                          onClick={() => {
                            setTodoScope({ kind: 'project', projectId: pg.id })
                            closeSidebar()
                          }}
                          className={`flex w-full items-center gap-2 rounded-md px-2.5 py-1.5 text-left text-[12.5px] transition-colors ${
                            isSel ? 'bg-surface-strong font-medium text-ink' : 'text-body hover:bg-surface-strong/60'
                          }`}
                        >
                          <FolderGit2 className="h-3.5 w-3.5 shrink-0" style={{ color: c.fg }} />
                          <span className="min-w-0 flex-1 truncate">{pg.name}</span>
                          <span className="font-mono text-[11px] tabular-nums text-muted">{pg.count}</span>
                        </button>
                      )
                    })}
                  </div>
                </div>
              )}
            </div>
          ) : (
            <TodayMini onOpen={(o) => openOccurrence(o, (e) => setDialog({ event: e }), openTodoFromOccurrence)} />
          )}
        </>
      }
      footer={<ScheduleFooterSettings />}
    >
      <div className="ui-vivid space-y-5">
        <div className="flex flex-wrap items-end justify-between gap-4">
          <div>
            <h1 className="text-2xl">
              {tab === 'today' ? '今日规划' : tab === 'goals' ? '远期与短期目标' : tab === 'todos' ? todoScopeTitle : '日程'}
            </h1>
            <p className="mt-1 text-[13px] text-muted">
              {tab === 'today'
                ? '结合目标、可配置多模块数据源与笔记增量记忆，每天为你排出最清晰可上手的 3~5 件核心行动。'
                : tab === 'goals'
                  ? '维护远期方向与短期阶段目标，支持自动汇总关联待办进度及 AI 一键拆解。'
                  : tab === 'todos'
                    ? '独立 GTD 个人待办与项目看板双向联动，有截止日的待办自动呈现在日历中。'
                    : '提醒到点会写入通知中心，并在浏览器允许时弹出系统通知。'}
            </p>
          </div>
          {tab !== 'todos' && tab !== 'today' && tab !== 'goals' && (
            <div className="flex flex-wrap items-center gap-1.5">
              <div className="relative mr-1 w-full sm:w-52">
                <Search className="pointer-events-none absolute left-2.5 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-muted-soft" />
                <input
                  value={search}
                  onChange={(e) => setSearch(e.target.value)}
                  onKeyDown={(e) => e.key === 'Escape' && setSearch('')}
                  placeholder="搜索日程与待办…"
                  aria-label="搜索日程与待办"
                  className="ui-input h-8 pl-8 pr-7 text-[12.5px]"
                />
                {search && (
                  <button type="button" onClick={() => setSearch('')} className="absolute right-2 top-1/2 -translate-y-1/2 text-muted hover:text-ink" aria-label="清除搜索">
                    <X className="h-3.5 w-3.5" />
                  </button>
                )}
              </div>
              <button type="button" className="ui-icon-btn" aria-label="上一段" onClick={() => step(-1)}>
                <ChevronLeft className="h-4 w-4" />
              </button>
              <button type="button" className="ui-btn" onClick={() => setAnchor(new Date())}>
                今天
              </button>
              <button type="button" className="ui-icon-btn" aria-label="下一段" onClick={() => step(1)}>
                <ChevronRight className="h-4 w-4" />
              </button>
              <span className="ml-1 font-mono text-[13px] font-semibold tabular-nums text-ink sm:ml-2 sm:min-w-[150px] sm:text-[14px]">{calTitle}</span>
            </div>
          )}
        </div>

        {tab !== 'today' && tab !== 'goals' && (
          <div className="ui-card p-3 sm:p-4">
            <QuickAdd
              defaultMode={tab === 'todos' ? 'todo' : 'event'}
              defaultListId={tab === 'todos' && todoScope.kind === 'list' ? todoScope.listId : ''}
              defaultProjectId={tab === 'todos' && todoScope.kind === 'project' ? todoScope.projectId : ''}
              lists={todoLists}
              projects={projects}
              onCreated={reloadAll}
              onDetail={(input) => openNew(input)}
              onDetailTodo={(input, asTask) => openNewTodo(input, !!asTask)}
            />
          </div>
        )}

        {tab === 'today' ? (
          <TodayPlanView active={active} onChanged={reloadAll} onOpenGoals={() => setTab('goals')} />
        ) : tab === 'goals' ? (
          <GoalsView active={active} projects={projects} onChanged={reloadAll} onOpenPlanToday={() => setTab('today')} />
        ) : tab === 'todos' ? (
          todos === null ? (
            <div className="ui-card space-y-3 p-5" aria-busy="true">
              {Array.from({ length: 4 }, (_, i) => (
                <div key={i} className="ui-skeleton h-4" style={{ width: `${70 - i * 10}%` }} />
              ))}
            </div>
          ) : (
            <TodosView
              scope={todoScope}
              todos={todos}
              projectTasks={projectTasks}
              showProjectTasks={showProjectTasks}
              onToggleShowProjectTasks={toggleShowProjectTasks}
              lists={todoLists}
              projects={projects}
              onChanged={reloadAll}
              onEditTodo={(td) => setTodoDlg({ todo: td })}
              onEditProjectTask={(tk) => setEditingTask(tk)}
              onNewTodo={() => openNewTodo()}
              onPromoteTodo={(td) => setPromoteTodo(td)}
              onSelectProject={(pid) => setTodoScope({ kind: 'project', projectId: pid })}
            />
          )
        ) : search.trim() ? (
          <SearchResults q={search.trim()} onOpenEvent={(o) => setDialog({ event: o })} onOpenTodo={(td) => setTodoDlg({ todo: td })} />
        ) : (
          <>
            <div className="-mt-2 flex flex-wrap items-center gap-4 px-1 text-[12px] text-muted">
              {(Object.keys(KIND_COLOR) as (keyof typeof KIND_COLOR)[]).map((k) => (
                <span key={k} className="inline-flex items-center gap-1.5">
                  <span className={`h-2 w-2 rounded-full ${KIND_COLOR[k].solid}`} />
                  {KIND_LABEL[k]}
                </span>
              ))}
            </div>
            {items === null ? (
              <div className="ui-card space-y-3 p-5" aria-busy="true">
                {Array.from({ length: 4 }, (_, i) => (
                  <div key={i} className="ui-skeleton h-4" style={{ width: `${70 - i * 10}%` }} />
                ))}
              </div>
            ) : tab === 'month' ? (
              <MonthView {...viewProps} />
            ) : tab === 'week' ? (
              <WeekView {...viewProps} />
            ) : (
              <AgendaView {...viewProps} />
            )}
          </>
        )}
      </div>

      {moving && (
        <RepeatScopeDialog
          action="edit"
          onClose={() => {
            setMoving(null)
            reloadAll()
          }}
          onPick={(scope) => {
            setMoving(null)
            void applyMove(moving.o, moving.start, moving.end, scope)
          }}
        />
      )}
      {dialog && <EventDialog event={dialog.event} initial={dialog.initial} onClose={() => setDialog(null)} onSaved={reloadAll} />}
      {todoDlg && (
        <TodoDialog
          todo={todoDlg.todo}
          initial={todoDlg.initial}
          defaultAsProjectTask={todoDlg.asProjectTask}
          lists={todoLists}
          onClose={() => setTodoDlg(null)}
          onSaved={reloadAll}
          onPromote={(td) => setPromoteTodo(td)}
        />
      )}
      {editingTask && (
        <TaskDialog
          projectId={editingTask.project_id}
          projectName={editingTask.project_name}
          task={editingTask}
          onOpenProject={() => openLink({ module: 'projects', tab: editingTask.project_id, ref: 'tab:plan' })}
          onClose={() => setEditingTask(null)}
          onSaved={reloadAll}
        />
      )}
      {promoteTodo && <PromoteTodoDialog todo={promoteTodo} onClose={() => setPromoteTodo(null)} onPromoted={reloadAll} />}
      {listDlg && (
        <TodoListDialog
          list={listDlg.list}
          onClose={() => setListDlg(null)}
          onSaved={reloadAll}
          onDeleted={() => {
            if (listDlg.list && todoScope.kind === 'list' && todoScope.listId === listDlg.list.id) {
              setTodoScope({ kind: 'smart', view: 'inbox' })
            }
            reloadAll()
          }}
        />
      )}
    </ShellLayout>
  )
}

/** Today's occurrences in the module panel. */
function TodayMini({ onOpen }: { onOpen: (o: Occurrence) => void }) {
  const today = useToday()
  const [list, setList] = useState<Occurrence[]>([])
  const load = useCallback(() => {
    scheduleApi.upcoming(1).then(setList, () => {})
  }, [])
  useEffect(load, [load, today])
  useLiveEvent((m) => {
    if (m.type === 'schedule.changed' || m.type === 'projects.changed' || m.type === 'reset') load()
  })
  return (
    <div>
      <div className="ui-eyebrow px-2.5 pb-1.5 pt-4">今天</div>
      {list.length === 0 ? (
        <div className="px-2.5 text-[12px] text-muted-soft">今天没有日程</div>
      ) : (
        list.map((o) => (
          <button key={o.id + o.start} type="button" onClick={() => onOpen(o)} className="flex w-full items-center gap-2 rounded-md px-2.5 py-1 text-left text-[12px] hover:bg-surface-strong/70">
            <span className={`h-1.5 w-1.5 shrink-0 rounded-full ${KIND_COLOR[kindOf(o)].solid}`} />
            <span className="w-10 shrink-0 font-mono tabular-nums text-muted">{o.all_day ? '全天' : fmtTime(new Date(o.start))}</span>
            <span className={`truncate text-body ${o.done ? 'line-through opacity-60' : ''}`}>{o.title}</span>
          </button>
        ))
      )}
    </div>
  )
}

/** Shows a clickable toast and a browser notification for every reminder pushed over the live stream. */
export function ScheduleReminders() {
  const { notify, closeSidebar } = useShell()
  useLiveEvent((m) => {
    if (m.type !== 'schedule.reminder' || !m.activity) return
    const a = m.activity
    const link = a.link || { module: 'schedule', tab: 'agenda' }
    notify(`${a.title}${a.detail ? ' · ' + a.detail : ''}`, {
      link,
      actionLabel: link.tab === 'todos' ? '查看待办' : '查看日程',
      duration: 20000,
      buttons: canSnooze(a) ? SNOOZE_CHOICES.map((c) => ({ label: c.label, onClick: () => void snoozeReminder(a, c.id, notify) })) : undefined,
    })
    try {
      // In the desktop app the shell raises the system notification (also while the window is hidden).
      if (pageNotificationsEnabled() && 'Notification' in window && Notification.permission === 'granted') {
        // The tag collapses duplicates when several dashbord tabs are open.
        const n = new Notification(a.title.replace(/^(日程|待办)提醒：/, ''), { body: a.detail || '', tag: `dashbord-reminder-${a.seq}` })
        n.onclick = () => {
          window.focus()
          openLink(link)
          n.close()
        }
      }
    } catch {
      // ignore
    }
  })
  return null
}

export { whenLabel }
