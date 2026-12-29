import { useEffect, useMemo, useState } from 'react'
import {
  AlertCircle,
  ArrowUpRight,
  Bell,
  CalendarDays,
  CheckCircle2,
  CheckSquare,
  ChevronDown,
  ChevronRight,
  Circle,
  FileText,
  Flag,
  FolderGit2,
  FolderUp,
  GripVertical,
  Inbox,
  ListChecks,
  Plus,
  Repeat2,
  Search,
  Square,
  SquareCheckBig,
  X,
} from 'lucide-react'
import { EmptyState } from '@workbench/ui'
import { useShell, openLink } from './runtime'
import { openNote, isOverdue as isTaskOverdue, planApi, STATUS_LABEL, taskInput } from './bridges'
import {
  NEXT_KEPT_MSG,
  repeatText,
  TODO_PRIORITY_LABEL,
  todoApi,
  v2Api,
  type AggregatedProjectTask,
  type ScheduleTodo,
  type TodoList,
  type TodoSmartView,
  type TodoStatus,
} from './api'
import { addDays, fmtDay, fmtTime, startOfDay } from './dates'
import { BatchBar } from './BatchBar'
import { moveToDay, patchTodos } from './postpone'
import { ProjectChip } from './views'
import { PlanTargetChips } from './PlanTargetChips'

export type TodoScope =
  | { kind: 'smart'; view: TodoSmartView }
  | { kind: 'list'; listId: string }
  | { kind: 'project'; projectId: string }

const PRIO_CHECK: Record<number, string> = {
  0: 'text-muted-soft hover:text-[var(--cal-todo-solid)]',
  1: 'text-tone-info',
  2: 'text-tone-warn',
  3: 'text-tone-error',
}

const PRIO_BADGE: Record<number, string> = {
  1: 'bg-tone-info-soft text-tone-info',
  2: 'bg-tone-warn-soft text-tone-warn',
  3: 'bg-tone-error-soft text-tone-error',
}

type GroupKey = 'overdue' | 'today' | 'upcoming' | 'nodate'

function classifyDate(dueIso?: string | null, allDay = true, done = false, now = new Date()): GroupKey {
  if (!dueIso) return 'nodate'
  const due = new Date(dueIso)
  const today0 = startOfDay(now)
  const tomorrow0 = addDays(today0, 1)
  if (!done) {
    const overdueCut = allDay ? addDays(startOfDay(due), 1) : due
    if (overdueCut <= now) return 'overdue'
  }
  if (due < tomorrow0) return 'today'
  return 'upcoming'
}

function fmtDueShort(iso: string, allDay: boolean): string {
  const d = new Date(iso)
  return allDay ? fmtDay(d) : `${fmtDay(d)} ${fmtTime(d)}`
}

export function TodosView({
  scope,
  todos,
  projectTasks,
  showProjectTasks,
  onToggleShowProjectTasks,
  lists,
  projects,
  onChanged,
  onEditTodo,
  onEditProjectTask,
  onNewTodo,
  onPromoteTodo,
  onSelectProject,
}: {
  scope: TodoScope
  todos: ScheduleTodo[]
  projectTasks: AggregatedProjectTask[]
  showProjectTasks: boolean
  onToggleShowProjectTasks: (v: boolean) => void
  lists: TodoList[]
  projects: { id: string; name: string }[]
  onChanged: () => void
  onEditTodo: (t: ScheduleTodo) => void
  onEditProjectTask: (t: AggregatedProjectTask) => void
  onNewTodo: () => void
  onPromoteTodo: (t: ScheduleTodo) => void
  onSelectProject?: (projectId: string) => void
}) {
  const { notify } = useShell()
  const [q, setQ] = useState('')
  const [viewMode, setViewMode] = useState<'list' | 'kanban'>('list')
  const [prioFilter, setPrioFilter] = useState<number | null>(null)
  const [tagFilter, setTagFilter] = useState('')
  const [expanded, setExpanded] = useState<Record<string, boolean>>({})
  const [subDrafts, setSubDrafts] = useState<Record<string, string>>({})
  const [dragId, setDragId] = useState<string | null>(null)

  const scopeKey = scope.kind === 'smart' ? `s:${scope.view}` : scope.kind === 'list' ? `l:${scope.listId}` : `p:${scope.projectId}`
  useEffect(() => {
    setTagFilter('')
  }, [scopeKey])

  // Multi-select: ids picked (null = not selecting). Only what the filters show is acted on.
  const [picked, setPicked] = useState<Set<string> | null>(null)
  useEffect(() => setPicked(null), [scopeKey])
  const pick = (ids: string[], on: boolean) =>
    setPicked((cur) => {
      const next = new Set(cur)
      for (const id of ids) on ? next.add(id) : next.delete(id)
      return next
    })
  const filtering = !!q.trim() || prioFilter !== null || !!tagFilter

  const listById = useMemo(() => new Map(lists.map((l) => [l.id, l])), [lists])
  const allTags = useMemo(() => {
    const s = new Set<string>()
    for (const t of todos) for (const tg of t.tags || []) s.add(tg)
    return [...s].sort()
  }, [todos])

  const isDoneScope = scope.kind === 'smart' && scope.view === 'done'
  const allowProjectTasks =
    scope.kind === 'project' ||
    (showProjectTasks && (scope.kind === 'smart' && (scope.view === 'today' || scope.view === 'upcoming' || scope.view === 'all' || scope.view === 'done')))

  const filteredTodos = useMemo(() => {
    const ql = q.trim().toLowerCase()
    return todos.filter((t) => {
      if (prioFilter !== null && t.priority !== prioFilter) return false
      if (tagFilter && !(t.tags || []).includes(tagFilter)) return false
      if (ql) {
        const hit =
          t.title.toLowerCase().includes(ql) ||
          t.description.toLowerCase().includes(ql) ||
          (t.tags || []).some((tg) => tg.toLowerCase().includes(ql)) ||
          (t.project_name || '').toLowerCase().includes(ql)
        if (!hit) return false
      }
      return true
    })
  }, [todos, q, prioFilter, tagFilter])

  const filteredTasks = useMemo(() => {
    if (!allowProjectTasks) return []
    const now = new Date()
    const today0 = startOfDay(now)
    const tomorrow0 = addDays(today0, 1)
    const next7 = addDays(today0, 7)
    const ql = q.trim().toLowerCase()

    return projectTasks.filter((t) => {
      if (scope.kind === 'project' && t.project_id !== scope.projectId) return false
      if (isDoneScope) {
        if (t.status !== 'done') return false
      } else {
        if (t.status === 'done') return false
      }
      if (scope.kind === 'smart' && scope.view === 'today') {
        if (!t.due_at || new Date(t.due_at) >= tomorrow0) return false
      } else if (scope.kind === 'smart' && scope.view === 'upcoming') {
        if (!t.due_at || new Date(t.due_at) >= next7) return false
      }
      if (prioFilter !== null && t.priority !== prioFilter) return false
      if (tagFilter) return false // project tasks don't have personal todo tags
      if (ql) {
        const hit =
          t.title.toLowerCase().includes(ql) ||
          t.description.toLowerCase().includes(ql) ||
          t.project_name.toLowerCase().includes(ql) ||
          `#${t.number}`.includes(ql)
        if (!hit) return false
      }
      return true
    })
  }, [allowProjectTasks, projectTasks, scope, isDoneScope, q, prioFilter, tagFilter])

  const toggleTodo = async (t: ScheduleTodo) => {
    try {
      const res = await todoApi.toggle(t.id, !t.done)
      if (res.next) {
        notify(`已完成「${t.title}」，已生成下次待办（${res.next.due_at ? fmtDueShort(res.next.due_at, res.next.all_day) : ''}）`)
      } else if (res.completed.done) {
        notify(`已完成：${t.title}`)
      } else if (res.next_kept) {
        notify(NEXT_KEPT_MSG)
      }
      onChanged()
    } catch (e: any) {
      notify('更新待办失败：' + e.message, true)
    }
  }

  const postponeOverdue = async (list: ScheduleTodo[]) => {
    try {
      const undo = await patchTodos(list, (t) => moveToDay(t, new Date()))
      notify(`已将 ${list.length} 条逾期待办顺延到今天`, {
        actionLabel: '撤销',
        onClick: () => {
          undo().then(onChanged, (e: any) => notify('撤销失败：' + e.message, true))
        },
      })
      onChanged()
    } catch (e: any) {
      notify('顺延失败：' + e.message, true)
    }
  }

  const toggleTask = async (t: AggregatedProjectTask) => {
    const nextStatus = t.status === 'done' ? 'todo' : 'done'
    try {
      await planApi.updateTask(t.id, { ...taskInput(t), status: nextStatus })
      notify(nextStatus === 'done' ? `已完成项目任务 #${t.number}：${t.title}` : `已重新打开项目任务 #${t.number}`)
      onChanged()
    } catch (e: any) {
      notify('更新项目任务失败：' + e.message, true)
    }
  }

  const toggleSubtask = async (todoId: string, sid: string, done: boolean) => {
    try {
      await todoApi.updateSubtask(todoId, sid, { done })
      onChanged()
    } catch (e: any) {
      notify('更新子任务失败：' + e.message, true)
    }
  }

  const addSubtask = async (todoId: string) => {
    const title = (subDrafts[todoId] || '').trim()
    if (!title) return
    setSubDrafts((d) => ({ ...d, [todoId]: '' }))
    try {
      await todoApi.createSubtask(todoId, title)
      onChanged()
    } catch (e: any) {
      notify('添加子任务失败：' + e.message, true)
    }
  }

  const reorderWithin = async (groupTodos: ScheduleTodo[], fromId: string, toId: string) => {
    if (fromId === toId) return
    const ids = groupTodos.map((x) => x.id)
    const fromIdx = ids.indexOf(fromId)
    const toIdx = ids.indexOf(toId)
    if (fromIdx < 0 || toIdx < 0) return
    ids.splice(fromIdx, 1)
    ids.splice(toIdx, 0, fromId)
    try {
      await todoApi.reorder(ids)
      onChanged()
    } catch (e: any) {
      notify('排序失败：' + e.message, true)
    }
  }

  const groups = useMemo(() => {
    const map: Record<GroupKey, { todos: ScheduleTodo[]; tasks: AggregatedProjectTask[] }> = {
      overdue: { todos: [], tasks: [] },
      today: { todos: [], tasks: [] },
      upcoming: { todos: [], tasks: [] },
      nodate: { todos: [], tasks: [] },
    }
    const now = new Date()
    for (const t of filteredTodos) {
      map[classifyDate(t.due_at, t.all_day, t.done, now)].todos.push(t)
    }
    if (scope.kind !== 'project') {
      for (const tk of filteredTasks) {
        map[classifyDate(tk.due_at, tk.all_day, tk.status === 'done', now)].tasks.push(tk)
      }
    }
    return map
  }, [filteredTodos, filteredTasks, scope.kind])

  const activeProject = scope.kind === 'project' ? projects.find((p) => p.id === scope.projectId) : null

  const renderTodoRow = (t: ScheduleTodo, groupTodos: ScheduleTodo[]) => {
    const listObj = t.list_id ? listById.get(t.list_id) : undefined
    const subTotal = t.subtasks?.length || 0
    const subDone = t.subtasks?.filter((s) => s.done).length || 0
    const isExp = !!expanded[t.id]
    const overdue = !!t.overdue && !t.done

    return (
      <div
        key={t.id}
        // Sorting a filtered list would shuffle the hidden todos.
        draggable={!isDoneScope && !filtering && !picked}
        onDragStart={() => setDragId(t.id)}
        onDragOver={(e) => {
          if (dragId && dragId !== t.id) e.preventDefault()
        }}
        onDrop={(e) => {
          e.preventDefault()
          if (dragId) void reorderWithin(groupTodos, dragId, t.id)
          setDragId(null)
        }}
        onDragEnd={() => setDragId(null)}
        className={`group rounded-lg transition-colors ${dragId === t.id ? 'opacity-40' : ''}`}
      >
        <div className="flex items-start gap-2 rounded-lg px-2.5 py-2 hover:bg-surface">
          {!isDoneScope && !filtering && !picked && (
            <span className="mt-1 hidden cursor-grab text-muted-soft opacity-0 group-hover:opacity-100 sm:inline-flex" title="拖拽排序">
              <GripVertical className="h-3.5 w-3.5" />
            </span>
          )}
          {picked && (
            <input
              type="checkbox"
              checked={picked.has(t.id)}
              onChange={(e) => pick([t.id], e.target.checked)}
              aria-label={`选择 ${t.title}`}
              className="mt-1 h-4 w-4 shrink-0 accent-[var(--color-primary)]"
            />
          )}
          <button
            type="button"
            onClick={() => void toggleTodo(t)}
            className={`mt-0.5 shrink-0 transition-transform active:scale-90 ${t.done ? 'text-[var(--cal-todo-solid)]' : PRIO_CHECK[t.priority] || PRIO_CHECK[0]}`}
            aria-label={t.done ? '取消完成' : '勾选完成'}
            title={t.done ? '取消完成' : t.repeat !== 'none' ? '完成并生成下一周期' : '勾选完成'}
          >
            {t.done ? <CheckCircle2 className="h-[18px] w-[18px]" /> : <Circle className="h-[18px] w-[18px]" />}
          </button>

          <div
            role="button"
            tabIndex={0}
            onClick={() => (picked ? pick([t.id], !picked.has(t.id)) : onEditTodo(t))}
            onKeyDown={(e) => e.key === 'Enter' && onEditTodo(t)}
            className="min-w-0 flex-1 cursor-pointer"
          >
            <div className="flex flex-wrap items-center gap-1.5">
              <span className={`text-[13.5px] font-medium ${t.done ? 'text-muted line-through' : 'text-ink'}`}>{t.title}</span>
              {t.priority > 0 && (
                <span className={`inline-flex items-center gap-0.5 rounded-sm px-1.5 text-[11px] font-medium ${PRIO_BADGE[t.priority]}`}>
                  <Flag className="h-2.5 w-2.5" />
                  {TODO_PRIORITY_LABEL[t.priority]}
                </span>
              )}
              {t.project_name && scope.kind !== 'project' && (
                <button
                  type="button"
                  onClick={(e) => {
                    e.stopPropagation()
                    if (onSelectProject && t.project_id) onSelectProject(t.project_id)
                  }}
                >
                  <ProjectChip id={t.project_id} name={t.project_name} />
                </button>
              )}
              {listObj && scope.kind !== 'list' && (
                <span className="inline-flex items-center gap-1 rounded-sm bg-surface-strong px-1.5 text-[11px] text-muted">
                  {listObj.color && <span className="h-1.5 w-1.5 rounded-full" style={{ backgroundColor: listObj.color }} />}
                  {listObj.icon ? `${listObj.icon} ` : ''}
                  {listObj.name}
                </span>
              )}
            </div>

            {t.description.trim() && (
              <p className={`mt-0.5 line-clamp-2 whitespace-pre-line text-[12px] leading-relaxed ${t.done ? 'text-muted-soft' : 'text-muted'}`}>
                {t.description.trim()}
              </p>
            )}

            {t.targets && t.targets.length > 0 && (
              <PlanTargetChips
                targets={t.targets}
                compact
                className="mt-1.5"
                onError={(e) => notify(e.message || '打开失败', true)}
              />
            )}

            <div className="mt-1 flex flex-wrap items-center gap-x-2.5 gap-y-1 text-[12px] text-muted">
              {t.due_at && (
                <span className={`inline-flex items-center gap-1 font-mono text-[11.5px] tabular-nums ${overdue ? 'font-medium text-tone-error' : ''}`}>
                  <CalendarDays className="h-3 w-3" />
                  {fmtDueShort(t.due_at, t.all_day)}
                  {overdue && ' · 逾期'}
                </span>
              )}
              {t.repeat !== 'none' && (
                <span className="inline-flex items-center gap-1">
                  <Repeat2 className="h-3 w-3" />
                  {repeatText(t)}
                </span>
              )}
              {t.due_at && t.remind_minutes >= 0 && (
                <span className="inline-flex items-center gap-1">
                  <Bell className="h-3 w-3" />
                  提醒
                </span>
              )}
              {subTotal > 0 && (
                <button
                  type="button"
                  onClick={(e) => {
                    e.stopPropagation()
                    setExpanded((prev) => ({ ...prev, [t.id]: !prev[t.id] }))
                  }}
                  className="inline-flex items-center gap-1 rounded px-1 py-px hover:bg-surface-strong hover:text-ink"
                >
                  {isExp ? <ChevronDown className="h-3 w-3" /> : <ChevronRight className="h-3 w-3" />}
                  <ListChecks className="h-3 w-3" />
                  <span className="font-mono text-[11.5px]">
                    {subDone}/{subTotal}
                  </span>
                </button>
              )}
              {(t.tags || []).map((tg) => (
                <button
                  key={tg}
                  type="button"
                  onClick={(e) => {
                    e.stopPropagation()
                    setTagFilter((cur) => (cur === tg ? '' : tg))
                  }}
                  className="rounded-sm bg-surface-sunken px-1.5 text-[11px] text-muted hover:text-ink"
                >
                  #{tg}
                </button>
              ))}
              {t.done && t.done_at && <span className="text-[11px] text-muted-soft">完成于 {fmtDay(new Date(t.done_at))} {fmtTime(new Date(t.done_at))}</span>}
            </div>
          </div>

          <div className="flex shrink-0 items-center gap-1">
            {t.note_id && (
              <button
                type="button"
                onClick={(e) => {
                  e.stopPropagation()
                  openNote(t.note_id)
                }}
                className="ui-icon-btn h-7 w-7"
                title="打开关联笔记"
              >
                <FileText className="h-3.5 w-3.5" />
              </button>
            )}
            {!t.done && (
              <button
                type="button"
                onClick={(e) => {
                  e.stopPropagation()
                  onPromoteTodo(t)
                }}
                className="ui-icon-btn h-7 w-7 opacity-100 sm:opacity-0 sm:group-hover:opacity-100"
                title="转为项目任务…"
                aria-label="转为项目任务"
              >
                <FolderUp className="h-3.5 w-3.5" />
              </button>
            )}
          </div>
        </div>

        {/* Expandable inline subtasks */}
        {isExp && (
          <div className="mb-1.5 ml-6 mr-2 space-y-1 border-l-2 border-hairline pl-2.5 sm:ml-10 sm:mr-3 sm:pl-3">
            {(t.subtasks || []).map((st) => (
              <div key={st.id} className="flex items-center gap-2 py-0.5 text-[12.5px]">
                <button
                  type="button"
                  onClick={() => void toggleSubtask(t.id, st.id, !st.done)}
                  className="shrink-0 text-[var(--cal-todo-solid)]"
                >
                  {st.done ? <CheckCircle2 className="h-3.5 w-3.5" /> : <Circle className="h-3.5 w-3.5 text-muted-soft hover:text-[var(--cal-todo-solid)]" />}
                </button>
                <span className={st.done ? 'text-muted line-through' : 'text-body'}>{st.title}</span>
              </div>
            ))}
            {!t.done && (
              <div className="flex items-center gap-1.5 pt-0.5">
                <input
                  value={subDrafts[t.id] || ''}
                  onChange={(e) => setSubDrafts((d) => ({ ...d, [t.id]: e.target.value }))}
                  onKeyDown={(e) => {
                    if (e.key === 'Enter' && !e.nativeEvent.isComposing) {
                      e.preventDefault()
                      void addSubtask(t.id)
                    }
                  }}
                  placeholder="添加子任务，回车保存…"
                  className="ui-input h-7 text-[12px]"
                />
                <button type="button" onClick={() => void addSubtask(t.id)} className="ui-btn h-7 px-2 text-[12px]">
                  <Plus className="h-3 w-3" />
                </button>
              </div>
            )}
          </div>
        )}
      </div>
    )
  }

  const renderProjectTaskRow = (tk: AggregatedProjectTask) => {
    const done = tk.status === 'done'
    const overdue = isTaskOverdue(tk)
    return (
      <div key={`task:${tk.id}`} className="group flex items-start gap-2.5 rounded-lg px-2.5 py-2 hover:bg-surface">
        <button
          type="button"
          onClick={() => void toggleTask(tk)}
          className="mt-0.5 shrink-0 text-[var(--cal-task-solid)] transition-transform active:scale-90"
          aria-label={done ? '标为未完成' : '勾选完成项目任务'}
          title={done ? '重新打开任务' : '完成任务（同步项目看板）'}
        >
          {done ? <CheckSquare className="h-[18px] w-[18px]" /> : <Square className="h-[18px] w-[18px]" />}
        </button>
        <div
          role="button"
          tabIndex={0}
          onClick={() => onEditProjectTask(tk)}
          onKeyDown={(e) => e.key === 'Enter' && onEditProjectTask(tk)}
          className="min-w-0 flex-1 cursor-pointer"
        >
          <div className="flex flex-wrap items-center gap-1.5">
            <span className="font-mono text-[12px] text-[var(--cal-task-ink)]">#{tk.number}</span>
            <span className={`text-[13.5px] font-medium ${done ? 'text-muted line-through' : 'text-ink'}`}>{tk.title}</span>
            <span className="rounded-sm bg-[var(--cal-task-soft)] px-1.5 text-[11px] font-medium text-[var(--cal-task-ink)]">
              {tk.status === 'doing' ? STATUS_LABEL.doing : '项目任务'}
            </span>
            {tk.priority > 0 && (
              <span className={`inline-flex items-center gap-0.5 rounded-sm px-1.5 text-[11px] font-medium ${PRIO_BADGE[tk.priority]}`}>
                <Flag className="h-2.5 w-2.5" />
                {TODO_PRIORITY_LABEL[tk.priority]}
              </span>
            )}
            {scope.kind !== 'project' && (
              <button
                type="button"
                onClick={(e) => {
                  e.stopPropagation()
                  openLink({ module: 'projects', tab: tk.project_id, ref: 'tab:plan' })
                }}
                title={`跳转到项目「${tk.project_name}」`}
              >
                <ProjectChip id={tk.project_id} name={tk.project_name} />
              </button>
            )}
            {tk.milestone_title && <span className="rounded-sm bg-surface-strong px-1.5 text-[11px] text-muted">{tk.milestone_title}</span>}
          </div>
          {tk.description.trim() && (
            <p className={`mt-0.5 line-clamp-2 whitespace-pre-line text-[12px] leading-relaxed ${done ? 'text-muted-soft' : 'text-muted'}`}>
              {tk.description.trim()}
            </p>
          )}
          {tk.due_at && (
            <div className={`mt-0.5 inline-flex items-center gap-1 font-mono text-[11.5px] tabular-nums ${overdue ? 'font-medium text-tone-error' : 'text-muted'}`}>
              <CalendarDays className="h-3 w-3" />
              {fmtDueShort(tk.due_at, tk.all_day)}
              {overdue && ' · 逾期'}
            </div>
          )}
        </div>
        <button
          type="button"
          onClick={(e) => {
            e.stopPropagation()
            openLink({ module: 'projects', tab: tk.project_id, ref: 'tab:plan' })
          }}
          className="ui-icon-btn h-7 w-7 shrink-0 text-muted-soft hover:text-ink"
          title={`跳转到项目「${tk.project_name}」计划看板`}
          aria-label={`跳转到项目「${tk.project_name}」`}
        >
          <ArrowUpRight className="h-3.5 w-3.5" />
        </button>
      </div>
    )
  }

  const totalShown = filteredTodos.length + filteredTasks.length

  const GROUP_META: { key: GroupKey; label: string; accent?: string }[] = [
    { key: 'overdue', label: '已逾期', accent: 'border-t-2 border-t-tone-error-bright' },
    { key: 'today', label: '今天', accent: 'border-t-2 border-t-primary' },
    { key: 'upcoming', label: '近期 / 排期' },
    { key: 'nodate', label: '无日期' },
  ]

  return (
    <div className="space-y-4">
      {/* Filter bar */}
      <div className="flex flex-wrap items-center gap-2">
        <div className="relative min-w-[180px] flex-1 max-w-xs">
          <Search className="pointer-events-none absolute left-2.5 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-muted-soft" />
          <input value={q} onChange={(e) => setQ(e.target.value)} placeholder="搜索待办、标签、项目…" className="ui-input h-8 pl-8 pr-7 text-[12.5px]" />
          {q && (
            <button type="button" onClick={() => setQ('')} className="absolute right-2 top-1/2 -translate-y-1/2 text-muted hover:text-ink" aria-label="清除搜索">
              <X className="h-3.5 w-3.5" />
            </button>
          )}
        </div>

        <div className="inline-flex items-center rounded-md border border-hairline bg-surface p-0.5 text-[12px]">
          <button
            type="button"
            onClick={() => setViewMode('list')}
            className={`rounded px-2 py-1 ${viewMode === 'list' ? 'bg-surface-strong font-medium text-ink' : 'text-muted hover:text-ink'}`}
          >
            列表
          </button>
          <button
            type="button"
            onClick={() => setViewMode('kanban')}
            className={`rounded px-2 py-1 ${viewMode === 'kanban' ? 'bg-surface-strong font-medium text-ink' : 'text-muted hover:text-ink'}`}
          >
            个人看板
          </button>
        </div>

        <div className="inline-flex items-center rounded-md border border-hairline bg-surface p-0.5 text-[12px]">
          {[
            { v: null, label: '全部优先级' },
            { v: 3, label: '高' },
            { v: 2, label: '中' },
            { v: 1, label: '低' },
          ].map((opt) => (
            <button
              key={String(opt.v)}
              type="button"
              onClick={() => setPrioFilter(opt.v)}
              className={`rounded-[5px] px-2 py-1 transition-colors ${prioFilter === opt.v ? 'bg-canvas font-medium text-ink shadow-xs' : 'text-muted hover:text-ink'}`}
            >
              {opt.label}
            </button>
          ))}
        </div>

        {(allTags.length > 0 || tagFilter) && (
          <select value={tagFilter} onChange={(e) => setTagFilter(e.target.value)} className="ui-select h-8 w-28 text-[12px]" aria-label="按标签筛选">
            <option value="">全部标签</option>
            {(tagFilter && !allTags.includes(tagFilter) ? [tagFilter, ...allTags] : allTags).map((tg) => (
              <option key={tg} value={tg}>
                #{tg}
              </option>
            ))}
          </select>
        )}

        {filteredTodos.length > 0 && !isDoneScope && (
          <button
            type="button"
            aria-pressed={!!picked}
            onClick={() => setPicked(picked ? null : new Set())}
            className={`ui-btn h-8 px-2.5 text-[12px] ${picked ? '!border-primary !text-primary-ink' : ''}`}
          >
            <SquareCheckBig className="h-3.5 w-3.5" /> 多选
          </button>
        )}

        {scope.kind === 'smart' && scope.view !== 'inbox' && (
          <button
            type="button"
            onClick={() => onToggleShowProjectTasks(!showProjectTasks)}
            className={`ml-auto inline-flex h-8 items-center gap-1.5 rounded-md border px-2.5 text-[12px] font-medium transition-colors ${
              showProjectTasks
                ? 'border-[var(--cal-task-solid)]/40 bg-[var(--cal-task-soft)] text-[var(--cal-task-ink)]'
                : 'border-hairline bg-surface text-muted hover:text-ink'
            }`}
          >
            <CheckSquare className="h-3.5 w-3.5" />
            聚合项目任务
          </button>
        )}

        {scope.kind === 'project' && activeProject && (
          <button
            type="button"
            onClick={() => openLink({ module: 'projects', tab: activeProject.id, ref: 'tab:plan' })}
            className="ui-btn ml-auto h-8 px-2.5 text-[12px]"
          >
            <FolderGit2 className="h-3.5 w-3.5" /> 打开项目计划看板 <ArrowUpRight className="h-3.5 w-3.5" />
          </button>
        )}
      </div>

      {/* Main list content */}
      {totalShown === 0 ? (
        <EmptyState
          icon={Inbox}
          title={q || prioFilter !== null || tagFilter ? '没有匹配的待办' : isDoneScope ? '还没有已完成的待办' : '这里空空如也'}
          description={
            q || prioFilter !== null || tagFilter
              ? '试着清空搜索或筛选条件。'
              : isDoneScope
                ? '勾选完成的待办会保留在这里作为记录。'
                : '在上方输入框随手记一笔（无日期自动落入收集箱），或点击新建待办。'
          }
          action={
            !isDoneScope && !q && prioFilter === null && !tagFilter ? (
              <button type="button" className="ui-btn ui-btn-primary" onClick={onNewTodo}>
                <Plus className="h-3.5 w-3.5" /> 新建待办
              </button>
            ) : undefined
          }
        />
      ) : viewMode === 'kanban' ? (
        <div className="grid grid-cols-1 gap-3 md:grid-cols-2 xl:grid-cols-4">
          {(
            [
              { key: 'todo', label: '待处理' },
              { key: 'in_progress', label: '进行中' },
              { key: 'waiting', label: '等待中' },
              { key: 'done', label: '已完成' },
            ] as { key: TodoStatus; label: string }[]
          ).map((col) => {
            const colTodos = filteredTodos.filter((t) => (t.status || (t.done ? 'done' : 'todo')) === col.key)
            return (
              <section key={col.key} className="ui-card flex flex-col overflow-hidden">
                <div className="flex items-center justify-between border-b border-hairline-soft px-3 py-2">
                  <h3 className="text-[13px] font-semibold text-ink">{col.label}</h3>
                  <span className="font-mono text-[11.5px] text-muted">{colTodos.length}</span>
                </div>
                <div className="flex-1 space-y-2 p-2">
                  {colTodos.length === 0 ? (
                    <div className="py-4 text-center text-[12px] text-muted-soft">暂无事项</div>
                  ) : (
                    colTodos.map((t) => (
                      <div key={t.id} className="rounded-lg border border-hairline-soft bg-surface p-2.5 space-y-1.5">
                        <button type="button" onClick={() => onEditTodo(t)} className={`block w-full text-left text-[13px] font-medium ${t.done ? 'line-through text-muted' : 'text-ink'}`}>
                          {t.title}
                        </button>
                        <div className="flex flex-wrap items-center justify-between gap-1 text-[11px] text-muted">
                          <span>{t.est_minutes ? `预计 ${t.est_minutes}m` : t.due_at ? fmtDueShort(t.due_at, t.all_day) : '无日期'}</span>
                          <select
                            aria-label={`修改「${t.title}」状态`}
                            value={col.key}
                            onChange={async (e) => {
                              const nextSt = e.target.value as TodoStatus
                              try {
                                await v2Api.setTodoStatus(t.id, { status: nextSt, confirm_parent: true })
                                onChanged()
                              } catch (err: any) {
                                notify('切换状态失败：' + err.message, true)
                              }
                            }}
                            className="rounded border border-hairline bg-surface-subtle px-1 py-0.5 text-[11px] text-body"
                          >
                            <option value="todo">待处理</option>
                            <option value="in_progress">进行中</option>
                            <option value="waiting">等待中</option>
                            <option value="done">已完成</option>
                          </select>
                        </div>
                      </div>
                    ))
                  )}
                </div>
              </section>
            )
          })}
        </div>
      ) : isDoneScope ? (
        <section className="ui-card overflow-hidden">
          <div className="flex items-center justify-between border-b border-hairline-soft px-4 py-2.5">
            <h3 className="text-[13px] font-medium text-ink">已完成记录</h3>
            <span className="font-mono text-[12px] text-muted-soft">{totalShown}</span>
          </div>
          <div className="p-1.5">
            {filteredTodos.map((t) => renderTodoRow(t, filteredTodos))}
            {filteredTasks.map(renderProjectTaskRow)}
          </div>
        </section>
      ) : scope.kind === 'project' ? (
        <div className="space-y-4">
          {filteredTasks.length > 0 && (
            <section className="ui-card overflow-hidden border-t-2 border-t-[var(--cal-task-solid)]">
              <div className="flex items-center justify-between border-b border-hairline-soft bg-[var(--cal-task-soft)]/40 px-4 py-2.5">
                <h3 className="flex items-center gap-1.5 text-[13px] font-medium text-[var(--cal-task-ink)]">
                  <CheckSquare className="h-3.5 w-3.5" /> 项目看板任务
                </h3>
                <span className="font-mono text-[12px] text-muted">{filteredTasks.length}</span>
              </div>
              <div className="p-1.5">{filteredTasks.map(renderProjectTaskRow)}</div>
            </section>
          )}
          {filteredTodos.length > 0 && (
            <section className="ui-card overflow-hidden border-t-2 border-t-[var(--cal-todo-solid)]">
              <div className="flex items-center justify-between border-b border-hairline-soft px-4 py-2.5">
                <h3 className="flex items-center gap-1.5 text-[13px] font-medium text-ink">
                  <CheckCircle2 className="h-3.5 w-3.5 text-[var(--cal-todo-solid)]" /> 关联的个人待办
                </h3>
                <span className="font-mono text-[12px] text-muted">{filteredTodos.length}</span>
              </div>
              <div className="p-1.5">{filteredTodos.map((t) => renderTodoRow(t, filteredTodos))}</div>
            </section>
          )}
        </div>
      ) : (
        <div className="space-y-4">
          {GROUP_META.map(({ key, label, accent }) => {
            const g = groups[key]
            const count = g.todos.length + g.tasks.length
            if (count === 0) return null
            return (
              <section key={key} className={`ui-card overflow-hidden ${accent || ''}`}>
                <div
                  className={`flex items-center gap-2 border-b border-hairline-soft px-4 py-2.5 ${
                    key === 'overdue' ? 'bg-tone-error-soft/60' : key === 'today' ? 'bg-primary-soft/50' : ''
                  }`}
                >
                  {key === 'overdue' && <AlertCircle className="h-3.5 w-3.5 text-tone-error" />}
                  <h3 className={`text-[13px] font-medium ${key === 'overdue' ? 'text-tone-error' : key === 'today' ? 'text-primary-ink' : 'text-ink'}`}>{label}</h3>
                  <span className="ml-auto flex items-center gap-2">
                    {picked && g.todos.length > 0 && (
                      <button
                        type="button"
                        className="ui-btn ui-btn-sm ui-btn-ghost"
                        onClick={() => {
                          const ids = g.todos.map((t) => t.id)
                          pick(ids, !ids.every((id) => picked.has(id)))
                        }}
                      >
                        {g.todos.every((t) => picked.has(t.id)) ? '取消全选' : '全选'}
                      </button>
                    )}
                    {key === 'overdue' && !picked && g.todos.length > 0 && (
                      <button type="button" className="ui-btn ui-btn-sm" onClick={() => void postponeOverdue(g.todos)} title="只顺延个人待办，项目任务请在项目中调整">
                        全部顺延到今天（{g.todos.length}）
                      </button>
                    )}
                    <span className="font-mono text-[12px] text-muted-soft">{count}</span>
                  </span>
                </div>
                <div className="p-1.5">
                  {g.todos.map((t) => renderTodoRow(t, g.todos))}
                  {g.tasks.map(renderProjectTaskRow)}
                </div>
              </section>
            )
          })}
        </div>
      )}
      {picked && (
        <BatchBar
          todos={filteredTodos.filter((t) => picked.has(t.id))}
          total={filteredTodos.length}
          lists={lists}
          onSelectAll={() => pick(filteredTodos.map((t) => t.id), true)}
          onChanged={onChanged}
          onClose={() => setPicked(null)}
        />
      )}
    </div>
  )
}
