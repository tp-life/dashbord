import { Widget, ENTER_Y, useEnterOnChange, fmtAgo } from '@workbench/ui'
import { lazy, Suspense, useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import { ArrowUpRight, CalendarDays, CheckCircle2, CheckSquare, Circle, FileText, Flag, Flame, GitFork, ListChecks, NotebookPen, Pin, RefreshCw, Rss, Square, Star } from 'lucide-react'
import { api } from '../api'
import { openLink, useLiveEvent, startPolling, useShellChrome } from '@workbench/shell'
import { isOverdue as isTaskOverdue, planApi, STATUS_LABEL, taskInput } from '@workbench-modules/projects/api'
import {
  openOccurrence,
  scheduleApi,
  todoApi,
  type AggregatedProjectTask,
  type EventInput,
  type Occurrence,
  type ScheduleEvent,
  type ScheduleTodo,
  type TodoCounts,
  type TodoInput,
  type TodoList,
} from '@workbench-modules/schedule/api'
import { fmtDay, fmtTime } from '@workbench/ui/datetime'
import { QuickAdd } from '@workbench-modules/schedule/QuickAdd'
import { OccurrenceRow, ProjectChip } from '@workbench-modules/schedule/views'
import { notesApi, noteTitle, type Note } from '@workbench-modules/notes/api'
import { QuickNote } from '@workbench-modules/notes/QuickNote'
import { articleTitle, rssApi, type Article } from '@workbench-modules/rss/api'
import { invalidateWidgetCache, isWidgetCacheFresh, readWidgetCache, writeWidgetCache } from './widgetCache'

// Dialogs only open on click: keep them out of the entry bundle.
const TaskDialog = lazy(() => import('@workbench-modules/projects/PlanDialogs').then((m) => ({ default: m.TaskDialog })))
const EventDialog = lazy(() => import('@workbench-modules/schedule/EventDialog').then((m) => ({ default: m.EventDialog })))
const TodoDialog = lazy(() => import('@workbench-modules/schedule/TodoDialog').then((m) => ({ default: m.TodoDialog })))
const PromoteTodoDialog = lazy(() => import('@workbench-modules/schedule/TodoDialog').then((m) => ({ default: m.PromoteTodoDialog })))

const WIDGET_PRIO_CHECK: Record<number, string> = {
  0: 'text-muted-soft hover:text-[var(--cal-todo-solid)]',
  1: 'text-tone-info',
  2: 'text-tone-warn',
  3: 'text-tone-error',
}

type HomeTodoEntry =
  | { kind: 'todo'; id: string; overdue: boolean; dueMs: number; priority: number; sortOrder: number; todo: ScheduleTodo }
  | { kind: 'task'; id: string; overdue: boolean; dueMs: number; priority: number; sortOrder: number; task: AggregatedProjectTask }

type AgendaCache = {
  items: Occurrence[] | null
  todos: ScheduleTodo[] | null
  projectTasks: AggregatedProjectTask[]
  todoLists: TodoList[]
  counts: TodoCounts
}
const DEFAULT_TODO_COUNTS: TodoCounts = { inbox: 0, today: 0, overdue: 0, upcoming: 0, all: 0, done: 0 }

/** Today and the next days + GTD personal todos & project tasks, with quick add and direct check-off. */
export function AgendaWidget({ active }: { active: boolean }) {
  const { notify } = useShellChrome()
  const initial = readWidgetCache<AgendaCache>('agenda')
  const [view, setView] = useState<'agenda' | 'todos'>('agenda')
  const [items, setItems] = useState<Occurrence[] | null>(() => initial?.items ?? null)
  const [todos, setTodos] = useState<ScheduleTodo[] | null>(() => initial?.todos ?? null)
  const [projectTasks, setProjectTasks] = useState<AggregatedProjectTask[]>(() => initial?.projectTasks ?? [])
  const [todoLists, setTodoLists] = useState<TodoList[]>(() => initial?.todoLists ?? [])
  const [counts, setCounts] = useState<TodoCounts>(() => initial?.counts ?? DEFAULT_TODO_COUNTS)
  const [dialog, setDialog] = useState<{ event?: ScheduleEvent; initial?: EventInput } | null>(null)
  const [todoDlg, setTodoDlg] = useState<{ todo?: ScheduleTodo; initial?: Partial<TodoInput>; asProjectTask?: boolean } | null>(null)
  const [editingTask, setEditingTask] = useState<AggregatedProjectTask | null>(null)
  const [promoteTodo, setPromoteTodo] = useState<ScheduleTodo | null>(null)

  const patchAgendaCache = useCallback((patch: Partial<AgendaCache>) => {
    const prev = readWidgetCache<AgendaCache>('agenda') ?? {
      items: null,
      todos: null,
      projectTasks: [],
      todoLists: [],
      counts: DEFAULT_TODO_COUNTS,
    }
    writeWidgetCache<AgendaCache>('agenda', { ...prev, ...patch })
  }, [])

  const abortRef = useRef<AbortController | null>(null)
  const todosAbortRef = useRef<AbortController | null>(null)
  const liveTimer = useRef<ReturnType<typeof setTimeout> | null>(null)

  const loadTodos = useCallback((force = false) => {
    if (!force && isWidgetCacheFresh('agenda:todos', 15_000)) return
    todosAbortRef.current?.abort()
    const ctl = new AbortController()
    todosAbortRef.current = ctl
    todoApi.list({ view: 'all' }, ctl.signal).then(
      (next) => {
        if (ctl.signal.aborted) return
        writeWidgetCache('agenda:todos', true)
        patchAgendaCache({ todos: next })
        setTodos(next)
      },
      () => {
        if (!ctl.signal.aborted) setTodos((p) => p ?? [])
      },
    )
  }, [patchAgendaCache])

  const load = useCallback((force = false) => {
    if (!force && isWidgetCacheFresh('agenda', 15_000)) return
    abortRef.current?.abort()
    const ctl = new AbortController()
    abortRef.current = ctl
    const { signal } = ctl
    scheduleApi.upcoming(7, signal).then(
      (list) => {
        if (signal.aborted) return
        const next = list.filter((o) => !o.done && (new Date(o.end) > new Date() || o.all_day))
        patchAgendaCache({ items: next })
        setItems(next)
      },
      () => {
        if (!signal.aborted) setItems((p) => p ?? [])
      },
    )
    todoApi.projectTasks({ status: 'open' }).then(
      (next) => {
        if (signal.aborted) return
        patchAgendaCache({ projectTasks: next })
        setProjectTasks(next)
      },
      () => {},
    )
    todoApi.lists(signal).then(
      (r) => {
        if (signal.aborted) return
        patchAgendaCache({ todoLists: r.lists, counts: r.counts })
        setTodoLists(r.lists)
        setCounts(r.counts)
      },
      () => {},
    )
    if (view === 'todos') loadTodos(force)
  }, [patchAgendaCache, view, loadTodos])

  useEffect(() => {
    if (!active) {
      abortRef.current?.abort()
      todosAbortRef.current?.abort()
      return
    }
    const stop = startPolling(() => load(false), 60_000) // drop finished events as time passes
    return () => {
      stop()
      abortRef.current?.abort()
      todosAbortRef.current?.abort()
    }
  }, [active, load])
  useEffect(() => {
    if (active && view === 'todos') loadTodos(false)
  }, [active, view, loadTodos])
  useEffect(() => () => {
    if (liveTimer.current) clearTimeout(liveTimer.current)
  }, [])
  useLiveEvent((m) => {
    if (m.type === 'schedule.changed' || m.type === 'projects.changed' || m.type === 'reset') {
      invalidateWidgetCache('agenda')
      if (!active) return
      if (liveTimer.current) clearTimeout(liveTimer.current)
      liveTimer.current = setTimeout(() => load(true), 400)
    }
  })

  const today = new Date().toDateString()
  const todayCount = items?.filter((o) => new Date(o.start).toDateString() === today || (o.all_day && new Date(o.start) <= new Date())).length ?? 0

  const combinedTodos = useMemo<HomeTodoEntry[]>(() => {
    const out: HomeTodoEntry[] = []
    for (const t of todos || []) {
      out.push({
        kind: 'todo',
        id: t.id,
        overdue: !!t.overdue,
        dueMs: t.due_at ? new Date(t.due_at).getTime() : Number.MAX_SAFE_INTEGER,
        priority: t.priority,
        sortOrder: t.sort_order,
        todo: t,
      })
    }
    for (const tk of projectTasks) {
      out.push({
        kind: 'task',
        id: `task:${tk.id}`,
        overdue: isTaskOverdue(tk),
        dueMs: tk.due_at ? new Date(tk.due_at).getTime() : Number.MAX_SAFE_INTEGER,
        priority: tk.priority,
        sortOrder: tk.sort_order,
        task: tk,
      })
    }
    out.sort((a, b) => {
      const ao = a.overdue ? 0 : 1
      const bo = b.overdue ? 0 : 1
      if (ao !== bo) return ao - bo
      if (a.dueMs !== b.dueMs) return a.dueMs - b.dueMs
      if (a.priority !== b.priority) return b.priority - a.priority
      return a.sortOrder - b.sortOrder
    })
    return out
  }, [todos, projectTasks])

  const taskOverdueCount = useMemo(() => projectTasks.filter((tk) => isTaskOverdue(tk)).length, [projectTasks])
  const totalOverdue = counts.overdue + taskOverdueCount
  const totalOpenTodos = counts.all + projectTasks.length

  const toggleTodo = async (id: string, title: string, curDone = false) => {
    try {
      const res = await todoApi.toggle(id, !curDone)
      if (res.next) notify(`已完成「${title}」，已生成下次待办`)
      else if (res.completed.done) notify(`已完成待办：${title}`)
      load(true)
    } catch (e: any) {
      notify('更新待办失败：' + e.message, true)
    }
  }

  const toggleProjectTask = async (tk: AggregatedProjectTask) => {
    try {
      await planApi.updateTask(tk.id, { ...taskInput(tk), status: 'done' })
      notify(`已完成项目任务 #${tk.number}：${tk.title}`)
      load(true)
    } catch (e: any) {
      notify('更新项目任务失败：' + e.message, true)
    }
  }

  return (
    <Widget
      title="日程与待办"
      icon={CalendarDays}
      iconTone="bg-primary-soft text-primary border-tone-info-line/70"
      href={view === 'todos' ? '#schedule/todos' : '#schedule/agenda'}
      meta={
        <span className="flex items-center gap-1.5 font-mono text-[12px] font-normal text-muted">
          {view === 'agenda' ? (
            items && <span>今天 {todayCount}</span>
          ) : (
            <span>共 {totalOpenTodos}</span>
          )}
          {totalOverdue > 0 && (
            <span className="rounded-full bg-tone-error-soft px-1.5 text-[11px] font-medium text-tone-error">逾期 {totalOverdue}</span>
          )}
        </span>
      }
      actions={
        <div className="inline-flex items-center rounded-md border border-hairline bg-surface p-0.5 text-[11.5px]" role="tablist">
          <button
            type="button"
            role="tab"
            aria-selected={view === 'agenda'}
            onClick={() => setView('agenda')}
            className={`rounded-[4px] px-2 py-0.5 font-medium transition-colors ${view === 'agenda' ? 'bg-canvas text-ink shadow-xs' : 'text-muted hover:text-ink'}`}
          >
            日程
          </button>
          <button
            type="button"
            role="tab"
            aria-selected={view === 'todos'}
            onClick={() => setView('todos')}
            className={`inline-flex items-center gap-1 rounded-[4px] px-2 py-0.5 font-medium transition-colors ${view === 'todos' ? 'bg-canvas text-ink shadow-xs' : 'text-muted hover:text-ink'}`}
          >
            待办
            {totalOpenTodos > 0 && <span className="font-mono text-[10.5px] opacity-75">{totalOpenTodos}</span>}
          </button>
        </div>
      }
    >
      <div className="border-b border-hairline-soft px-4 pb-2 pt-3">
        <QuickAdd
          defaultMode={view === 'todos' ? 'todo' : 'event'}
          lists={todoLists}
          compact
          onCreated={() => load(true)}
          onDetail={(initial) => setDialog({ initial })}
          onDetailTodo={(initial, asTask) => setTodoDlg({ initial, asProjectTask: !!asTask })}
          placeholder={view === 'todos' ? '快记待办：买咖啡 / 周五 交周报 !高' : '明天 15:00 周会 / 输入「待办 」快记待办'}
        />
      </div>
      <div className="max-h-[300px] flex-1 overflow-y-auto p-1">
        {view === 'agenda' ? (
          items === null ? (
            <div className="space-y-2 p-3" aria-busy="true">
              <div className="ui-skeleton h-4 w-3/4" />
              <div className="ui-skeleton h-4 w-1/2" />
            </div>
          ) : items.length === 0 ? (
            <div className="px-3 py-7 text-center text-[12px] text-muted">接下来 7 天没有日程</div>
          ) : (
            items.slice(0, 8).map((o) => (
              <OccurrenceRow
                key={o.id + o.start}
                o={o}
                showDay
                onOpen={() =>
                  openOccurrence(
                    o,
                    (e) => setDialog({ event: e }),
                    (occ) => {
                      if (occ.ref) todoApi.get(occ.ref).then((td) => setTodoDlg({ todo: td }), () => {})
                    },
                  )
                }
                onToggleTodo={(occ) => occ.ref && void toggleTodo(occ.ref, occ.title, !!occ.done)}
              />
            ))
          )
        ) : todos === null ? (
          <div className="space-y-2 p-3" aria-busy="true">
            <div className="ui-skeleton h-4 w-3/4" />
            <div className="ui-skeleton h-4 w-1/2" />
          </div>
        ) : combinedTodos.length === 0 ? (
          <div className="px-3 py-7 text-center text-[12px] text-muted">没有未完成的待办，在上方随手记一条</div>
        ) : (
          combinedTodos.slice(0, 12).map((entry) => {
            if (entry.kind === 'task') {
              const tk = entry.task
              return (
                <div key={entry.id} className="ui-row-hover group flex items-start gap-2.5 rounded-lg px-3 py-2">
                  <button
                    type="button"
                    onClick={() => void toggleProjectTask(tk)}
                    className="-m-1.5 mt-0 shrink-0 p-1.5 text-[var(--cal-task-solid)] transition-transform active:scale-90"
                    aria-label="勾选完成项目任务"
                    title="勾选完成（同步项目看板）"
                  >
                    {tk.status === 'done' ? <CheckSquare className="h-4 w-4" /> : <Square className="h-4 w-4" />}
                  </button>
                  <button
                    type="button"
                    onClick={() => setEditingTask(tk)}
                    className="min-w-0 flex-1 text-left"
                  >
                    <div className="flex items-center gap-1.5">
                      <span className="shrink-0 font-mono text-[11.5px] text-[var(--cal-task-ink)]">#{tk.number}</span>
                      <span className="truncate text-[13px] font-medium text-ink group-hover:text-primary">{tk.title}</span>
                      {tk.status === 'doing' && (
                        <span className="shrink-0 rounded-sm bg-[var(--cal-task-soft)] px-1 text-[10.5px] font-medium text-[var(--cal-task-ink)]">{STATUS_LABEL.doing}</span>
                      )}
                      {tk.priority >= 2 && <Flag className={`h-3 w-3 shrink-0 ${tk.priority === 3 ? 'text-tone-error' : 'text-tone-warn'}`} />}
                      <ProjectChip id={tk.project_id} name={tk.project_name} />
                    </div>
                    {tk.description.trim() && <div className="mt-0.5 truncate text-[12px] text-muted">{tk.description.trim()}</div>}
                    {tk.due_at && (
                      <div className={`mt-0.5 text-[11.5px] ${entry.overdue ? 'font-medium text-tone-error' : 'text-muted'}`}>
                        {tk.all_day ? fmtDay(new Date(tk.due_at)) : `${fmtDay(new Date(tk.due_at))} ${fmtTime(new Date(tk.due_at))}`}
                        {entry.overdue && ' · 逾期'}
                      </div>
                    )}
                  </button>
                  <button
                    type="button"
                    onClick={() => openLink({ module: 'projects', tab: tk.project_id, ref: 'tab:plan' })}
                    className="ui-icon-btn h-7 w-7 shrink-0 text-muted-soft opacity-100 hover:text-ink sm:h-6 sm:w-6 sm:opacity-0 sm:group-hover:opacity-100"
                    title={`跳转到项目「${tk.project_name}」`}
                    aria-label={`跳转到项目「${tk.project_name}」`}
                  >
                    <ArrowUpRight className="h-3.5 w-3.5" />
                  </button>
                </div>
              )
            }
            const t = entry.todo
            const subTotal = t.subtasks?.length || 0
            const subDone = t.subtasks?.filter((s) => s.done).length || 0
            return (
              <div key={entry.id} className="ui-row-hover group flex items-start gap-2.5 rounded-lg px-3 py-2">
                <button
                  type="button"
                  onClick={() => void toggleTodo(t.id, t.title, t.done)}
                  className={`-m-1.5 mt-0 shrink-0 p-1.5 transition-transform active:scale-90 ${t.done ? 'text-[var(--cal-todo-solid)]' : WIDGET_PRIO_CHECK[t.priority] || WIDGET_PRIO_CHECK[0]}`}
                  aria-label="勾选完成"
                >
                  {t.done ? <CheckCircle2 className="h-4 w-4" /> : <Circle className="h-4 w-4" />}
                </button>
                <button type="button" onClick={() => setTodoDlg({ todo: t })} className="min-w-0 flex-1 text-left">
                  <div className="flex items-center gap-1.5">
                    <span className="truncate text-[13px] font-medium text-ink group-hover:text-primary">{t.title}</span>
                    {t.priority >= 2 && <Flag className={`h-3 w-3 shrink-0 ${t.priority === 3 ? 'text-tone-error' : 'text-tone-warn'}`} />}
                    {t.project_name && <ProjectChip id={t.project_id} name={t.project_name} />}
                  </div>
                  {t.description.trim() && <div className="mt-0.5 truncate text-[12px] text-muted">{t.description.trim()}</div>}
                  <div className="mt-0.5 flex flex-wrap items-center gap-2 text-[11.5px] text-muted">
                    {t.due_at ? (
                      <span className={t.overdue ? 'font-medium text-tone-error' : ''}>
                        {t.all_day ? fmtDay(new Date(t.due_at)) : `${fmtDay(new Date(t.due_at))} ${fmtTime(new Date(t.due_at))}`}
                        {t.overdue && ' · 逾期'}
                      </span>
                    ) : (
                      <span className="text-muted-soft">收集箱</span>
                    )}
                    {subTotal > 0 && (
                      <span className="inline-flex items-center gap-0.5 font-mono">
                        <ListChecks className="h-3 w-3" />
                        {subDone}/{subTotal}
                      </span>
                    )}
                  </div>
                </button>
              </div>
            )
          })
        )}
      </div>
      <Suspense fallback={null}>
        {dialog && <EventDialog event={dialog.event} initial={dialog.initial} onClose={() => setDialog(null)} onSaved={() => load(true)} />}
        {todoDlg && (
          <TodoDialog
            todo={todoDlg.todo}
            initial={todoDlg.initial}
            defaultAsProjectTask={todoDlg.asProjectTask}
            lists={todoLists}
            onClose={() => setTodoDlg(null)}
            onSaved={() => load(true)}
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
            onSaved={() => load(true)}
          />
        )}
        {promoteTodo && <PromoteTodoDialog todo={promoteTodo} onClose={() => setPromoteTodo(null)} onPromoted={() => load(true)} />}
      </Suspense>
    </Widget>
  )
}

/** Quick capture plus pinned and recently edited notes. */
export function NotesWidget({ active }: { active: boolean }) {
  const [notes, setNotes] = useState<Note[] | null>(() => readWidgetCache<Note[]>('notes') ?? null)
  const abortRef = useRef<AbortController | null>(null)
  const load = useCallback((force = false) => {
    if (!force && isWidgetCacheFresh('notes', 15_000)) return
    abortRef.current?.abort()
    const ctl = new AbortController()
    abortRef.current = ctl
    notesApi.list('', ctl.signal).then(
      (next) => {
        if (ctl.signal.aborted) return
        writeWidgetCache('notes', next)
        setNotes(next)
      },
      () => {
        if (!ctl.signal.aborted) setNotes((p) => p ?? [])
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
    if (m.type === 'notes.changed' || m.type === 'reset') {
      invalidateWidgetCache('notes')
      if (active) load(true)
    }
  })
  const pinned = (notes || []).filter((n) => n.pinned)
  const recent = (notes || []).filter((n) => !n.pinned).slice(0, Math.max(0, 6 - pinned.length))
  const shown = [...pinned.slice(0, 6), ...recent]

  return (
    <Widget
      title="笔记"
      icon={NotebookPen}
      iconTone="bg-tone-warn-soft text-tone-warn border-tone-warn-line/70"
      href="#notes/"
      meta={notes && <span className="font-mono text-[12px] font-normal text-muted">{notes.length}</span>}
    >
      <div className="border-b border-hairline-soft px-4 py-3">
        <QuickNote onCreated={() => load(true)} compact />
      </div>
      <div className="max-h-[300px] flex-1 overflow-y-auto p-1">
        {notes === null ? (
          <div className="space-y-2 p-3" aria-busy="true">
            <div className="ui-skeleton h-4 w-3/4" />
            <div className="ui-skeleton h-4 w-1/2" />
          </div>
        ) : shown.length === 0 ? (
          <div className="px-3 py-7 text-center text-[12px] text-muted">还没有笔记，在上面随手记一笔</div>
        ) : (
          shown.map((n) => (
            <a key={n.id} href={`#notes/${n.id}`} className="ui-row-hover group flex items-start gap-3 rounded-lg px-3 py-2">
              {n.icon ? <span className="w-4 pt-px text-center text-[14px] leading-5">{n.icon}</span> : <FileText className="mt-0.5 h-4 w-4 shrink-0 text-muted" strokeWidth={1.8} />}
              <span className="min-w-0 flex-1">
                <span className="flex items-center gap-1.5">
                  <span className="truncate text-[13px] font-medium text-ink group-hover:text-primary">{noteTitle(n)}</span>
                  {n.pinned && <Pin className="h-3 w-3 shrink-0 text-muted-soft" />}
                </span>
                {n.locked ? <span className="block truncate text-[12px] text-muted">🔒 已加密</span> : n.excerpt && <span className="block truncate text-[12px] text-muted">{n.excerpt}</span>}
              </span>
              <span className="shrink-0 pt-0.5 text-[11px] text-muted-soft">{fmtAgo(n.updated_at)}</span>
            </a>
          ))
        )}
      </div>
    </Widget>
  )
}

type RssCache = { items: Article[] | null; unread: number }

/** Latest unread articles. */
export function RSSWidget({ active }: { active: boolean }) {
  const initial = readWidgetCache<RssCache>('rss')
  const [items, setItems] = useState<Article[] | null>(() => initial?.items ?? null)
  const [unread, setUnread] = useState(() => initial?.unread ?? 0)
  const abortRef = useRef<AbortController | null>(null)
  const load = useCallback((force = false) => {
    if (!force && isWidgetCacheFresh('rss', 15_000)) return
    abortRef.current?.abort()
    const ctl = new AbortController()
    abortRef.current = ctl
    const { signal } = ctl
    rssApi
      .articles({ selection: { kind: 'unread' }, unreadOnly: true, q: '' }, undefined, 8, signal)
      .then(
        (r) => {
          if (signal.aborted) return
          const prev = readWidgetCache<RssCache>('rss') ?? { items: null, unread: 0 }
          writeWidgetCache<RssCache>('rss', { ...prev, items: r.articles })
          setItems(r.articles)
        },
        () => {
          if (!signal.aborted) setItems((p) => p ?? [])
        },
      )
    rssApi.feeds(signal).then(
      (f) => {
        if (signal.aborted) return
        const nextUnread = f.reduce((s, x) => s + x.unread, 0)
        const prev = readWidgetCache<RssCache>('rss') ?? { items: null, unread: 0 }
        writeWidgetCache<RssCache>('rss', { ...prev, unread: nextUnread })
        setUnread(nextUnread)
      },
      () => {},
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
  const timer = useRef<ReturnType<typeof setTimeout> | null>(null)
  useEffect(() => () => { if (timer.current) clearTimeout(timer.current) }, [])
  useLiveEvent((m) => {
    if (m.type !== 'rss.changed' && m.type !== 'reset') return
    invalidateWidgetCache('rss')
    if (!active) return
    if (timer.current) clearTimeout(timer.current)
    timer.current = setTimeout(() => load(true), 800)
  })

  return (
    <Widget
      title="阅读"
      icon={Rss}
      iconTone="bg-tone-ok-soft text-tone-ok border-tone-ok-line/70"
      href="#rss/unread"
      meta={items && <span className="font-mono text-[12px] font-normal text-muted">未读 {unread}</span>}
    >
      <div className="max-h-[320px] flex-1 overflow-y-auto p-1">
        {items === null ? (
          <div className="space-y-2 p-3" aria-busy="true">
            <div className="ui-skeleton h-4 w-3/4" />
            <div className="ui-skeleton h-4 w-1/2" />
          </div>
        ) : items.length === 0 ? (
          <div className="px-3 py-7 text-center text-[12px] text-muted">
            没有未读文章 ·{' '}
            <a href="#rss/all" className="text-primary hover:underline">
              去订阅
            </a>
          </div>
        ) : (
          <div className="grid @[620px]:grid-cols-2">
            {items.map((a) => (
              <a key={a.id} href={`#rss/unread/${a.id}`} className="ui-row-hover group flex min-w-0 items-start gap-3 rounded-lg px-3 py-2">
                <span className="mt-[7px] h-1.5 w-1.5 shrink-0 rounded-full bg-primary" aria-hidden />
                <span className="min-w-0 flex-1">
                  <span className="block truncate text-[13px] font-medium text-ink group-hover:text-primary">{articleTitle(a)}</span>
                  <span className="block truncate text-[12px] text-muted">
                    {a.feed_title} · {fmtAgo(a.published_at || a.sort_at)}
                  </span>
                </span>
              </a>
            ))}
          </div>
        )}
      </div>
    </Widget>
  )
}

// ---------- GitHub Trending ----------

export type TrendingSince = 'daily' | 'weekly' | 'monthly'

export interface TrendingRepo {
  author: string
  name: string
  full_name: string
  url: string
  description: string
  language?: string
  language_color?: string
  stars: number
  forks: number
  period_stars: number
}

interface TrendingResponse {
  since: TrendingSince
  language?: string
  items: TrendingRepo[]
  fetched_at: string
  stale?: boolean
  warning?: string
}

const TRENDING_SINCE_KEY = 'dashbord_trending_since'

const SINCE_OPTIONS: { value: TrendingSince; label: string }[] = [
  { value: 'daily', label: '今日' },
  { value: 'weekly', label: '本周' },
  { value: 'monthly', label: '本月' },
]

function readSavedSince(): TrendingSince {
  try {
    const v = localStorage.getItem(TRENDING_SINCE_KEY)
    if (v === 'daily' || v === 'weekly' || v === 'monthly') return v
  } catch {
    // ignore storage failures
  }
  return 'daily'
}

function fmtCount(n: number): string {
  if (n >= 100_000) return `${Math.round(n / 1000)}k`
  if (n >= 10_000) return `${(n / 1000).toFixed(1).replace(/\.0$/, '')}k`
  return n.toLocaleString('en-US')
}

function CompactRangeTabs({ value, onChange }: { value: TrendingSince; onChange: (v: TrendingSince) => void }) {
  return <CompactTabs options={SINCE_OPTIONS} value={value} onChange={onChange} label="Trending 时间范围" />
}

/** Small segmented switch for widget headers. */
export function CompactTabs<T extends string>({
  options,
  value,
  onChange,
  label,
}: {
  options: { value: T; label: string }[]
  value: T
  onChange: (v: T) => void
  label: string
}) {
  const wrap = useRef<HTMLDivElement | null>(null)
  const ind = useRef<HTMLDivElement | null>(null)
  const placed = useRef(false)

  useLayoutEffect(() => {
    const c = wrap.current
    const i = ind.current
    const el = c?.querySelector<HTMLElement>('[data-active="true"]')
    if (!c || !i || !el) return
    if (!placed.current) i.style.transition = 'none'
    i.style.transform = `translateX(${el.offsetLeft}px)`
    i.style.width = `${el.offsetWidth}px`
    i.style.opacity = '1'
    if (!placed.current) {
      void i.offsetWidth
      i.style.transition = ''
      placed.current = true
    }
  }, [value, options.length])

  return (
    <div
      ref={wrap}
      role="tablist"
      aria-label={label}
      className="relative inline-flex h-7 items-center rounded-md border border-hairline bg-surface-sunken p-0.5"
    >
      <div
        ref={ind}
        aria-hidden
        style={{ boxShadow: 'var(--shadow-indicator)' }}
        className="absolute bottom-0.5 left-0 top-0.5 rounded-[5px] border border-hairline-soft bg-canvas opacity-0 transition-[transform,width] duration-[var(--duration-slow)] ease-[var(--ease-spring)]"
      />
      {options.map((o) => {
        const on = o.value === value
        return (
          <button
            key={o.value}
            type="button"
            role="tab"
            aria-selected={on}
            data-active={on}
            onClick={() => onChange(o.value)}
            className={`relative z-10 inline-flex h-full items-center rounded-[5px] px-2 text-[12px] transition-colors duration-[var(--duration-fast)] active:scale-[0.97] ${
              on ? 'font-medium text-ink' : 'text-muted hover:text-ink'
            }`}
          >
            {o.label}
          </button>
        )
      })}
    </div>
  )
}

/** GitHub Trending repositories with daily / weekly / monthly switcher. */
export function GitHubTrendingWidget({ active }: { active: boolean }) {
  const [since, setSince] = useState<TrendingSince>(readSavedSince)
  const [cache, setCache] = useState<Partial<Record<TrendingSince, TrendingResponse>>>(() => readWidgetCache<Partial<Record<TrendingSince, TrendingResponse>>>('github-trending') ?? {})
  const [errors, setErrors] = useState<Partial<Record<TrendingSince, string>>>({})
  const [loading, setLoading] = useState(false)
  const listRef = useRef<HTMLDivElement | null>(null)

  const current = cache[since]
  const errMsg = errors[since]
  const periodLabel = SINCE_OPTIONS.find((o) => o.value === since)?.label || '今日'

  useEnterOnChange(listRef, since, ENTER_Y, 180)

  const abortRef = useRef<AbortController | null>(null)
  const fetchSince = useCallback(async (target: TrendingSince, fresh = false) => {
    abortRef.current?.abort()
    const ctl = new AbortController()
    abortRef.current = ctl
    setLoading(true)
    try {
      const qs = new URLSearchParams({ since: target })
      if (fresh) qs.set('fresh', '1')
      const res = await api<TrendingResponse>(`/api/workspace/github-trending?${qs.toString()}`, { signal: ctl.signal, timeoutMs: 18_000 })
      if (ctl.signal.aborted) return
      setCache((prev) => {
        const next = { ...prev, [target]: res }
        writeWidgetCache('github-trending', next)
        return next
      })
      setErrors((prev) => ({ ...prev, [target]: undefined }))
    } catch (e: any) {
      if (ctl.signal.aborted) return
      setErrors((prev) => ({ ...prev, [target]: e?.message || '请求失败' }))
    } finally {
      if (abortRef.current === ctl) {
        abortRef.current = null
        setLoading(false)
      }
    }
  }, [])

  useEffect(() => {
    if (!active) {
      abortRef.current?.abort()
      return
    }
    if (!cache[since]) {
      void fetchSince(since, false)
    }
    return () => abortRef.current?.abort()
  }, [active, since, cache, fetchSince])

  const selectSince = (next: TrendingSince) => {
    setSince(next)
    try {
      localStorage.setItem(TRENDING_SINCE_KEY, next)
    } catch {
      // ignore
    }
  }

  return (
    <Widget
      title="GitHub Trending"
      icon={Flame}
      iconTone="bg-violet-500/10 text-violet-400 border-violet-500/20"
      href={`https://github.com/trending?since=${since}`}
      external
      linkLabel="GitHub"
      meta={
        current?.stale ? (
          <span className="rounded bg-tone-warn-soft px-1.5 py-px text-[11px] font-normal text-tone-warn" title={current.warning || '展示上次缓存结果'}>
            缓存
          </span>
        ) : current ? (
          <span className="hidden font-mono text-[11px] font-normal text-muted-soft @[460px]:inline">{fmtAgo(current.fetched_at)}</span>
        ) : null
      }
      actions={
        <>
          <CompactRangeTabs value={since} onChange={selectSince} />
          <button
            type="button"
            onClick={() => fetchSince(since, true)}
            disabled={loading}
            title="刷新热门仓库"
            aria-label="刷新热门仓库"
            className="ui-icon-btn h-7 w-7"
          >
            <RefreshCw className={`h-3.5 w-3.5 ${loading ? 'animate-spin text-primary' : ''}`} />
          </button>
        </>
      }
    >
      <div className="max-h-[320px] flex-1 overflow-y-auto p-1.5">
        {!current && loading ? (
          <div className="space-y-2.5 p-2.5" aria-busy="true">
            {Array.from({ length: 5 }, (_, i) => (
              <div key={i} className="space-y-1.5">
                <div className="flex items-center justify-between gap-4">
                  <div className="ui-skeleton h-3.5 w-2/5" />
                  <div className="ui-skeleton h-3.5 w-14" />
                </div>
                <div className="ui-skeleton h-2.5 w-4/5" />
              </div>
            ))}
          </div>
        ) : !current && errMsg ? (
          <div className="flex flex-col items-center justify-center gap-2 px-4 py-8 text-center">
            <div className="text-[13px] font-medium text-body">暂时无法获取 GitHub Trending</div>
            <div className="max-w-sm text-[12px] text-muted">{errMsg}</div>
            <button type="button" onClick={() => fetchSince(since, true)} className="ui-btn mt-1 h-7 text-[12px]">
              <RefreshCw className="h-3 w-3" /> 重试
            </button>
          </div>
        ) : !current || current.items.length === 0 ? (
          <div className="px-3 py-8 text-center text-[12px] text-muted">暂无 {periodLabel} 热门仓库数据</div>
        ) : (
          <div ref={listRef} className="grid gap-0.5 @[620px]:grid-cols-2">
            {current.items.slice(0, 12).map((repo, i) => (
              <a
                key={repo.full_name}
                href={repo.url}
                target="_blank"
                rel="noopener noreferrer"
                className="ui-row-hover group flex min-w-0 items-start gap-2.5 rounded-lg px-2.5 py-2"
              >
                <span
                  className={`w-4 shrink-0 pt-0.5 text-right font-mono text-[11px] tabular-nums ${
                    i < 3 ? 'font-semibold text-primary' : 'text-muted-soft'
                  }`}
                >
                  {i + 1}
                </span>
                <span className="min-w-0 flex-1">
                  <span className="flex items-center justify-between gap-2">
                    <span className="min-w-0 truncate text-[13px] text-muted">
                      {repo.author}
                      <span className="mx-0.5 text-muted-soft">/</span>
                      <span className="font-semibold text-ink transition-colors duration-[var(--duration-fast)] group-hover:text-primary">{repo.name}</span>
                    </span>
                    {repo.period_stars > 0 && (
                      <span
                        className="inline-flex shrink-0 items-center gap-1 rounded bg-tone-warn-soft/75 px-1.5 py-px font-mono text-[11px] font-medium tabular-nums text-tone-warn"
                        title={`${periodLabel}新增 ${repo.period_stars.toLocaleString('en-US')} Star`}
                      >
                        <Star className="h-2.5 w-2.5 fill-current" />+{fmtCount(repo.period_stars)}
                      </span>
                    )}
                  </span>
                  {repo.description && <span className="mt-0.5 block truncate text-[12px] text-muted">{repo.description}</span>}
                  <span className="mt-1 flex flex-wrap items-center gap-x-3 gap-y-0.5 text-[11px] text-muted-soft">
                    {repo.language && (
                      <span className="inline-flex items-center gap-1.5 truncate">
                        <span
                          className="h-2 w-2 shrink-0 rounded-full"
                          style={{ backgroundColor: repo.language_color || 'var(--color-tone-muted)' }}
                        />
                        {repo.language}
                      </span>
                    )}
                    <span className="inline-flex items-center gap-1 font-mono tabular-nums">
                      <Star className="h-3 w-3" />
                      {fmtCount(repo.stars)}
                    </span>
                    {repo.forks > 0 && (
                      <span className="inline-flex items-center gap-1 font-mono tabular-nums">
                        <GitFork className="h-3 w-3" />
                        {fmtCount(repo.forks)}
                      </span>
                    )}
                  </span>
                </span>
              </a>
            ))}
          </div>
        )}
      </div>
    </Widget>
  )
}
