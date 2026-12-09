import { api } from '../../api'
import { pageNotificationsEnabled } from '../../shell/desktop'
import { openLink } from '../../shell/live'
import { openMarketDetail } from '../market/api'
import type { Task } from '../projects/api'

export type Repeat = 'none' | 'daily' | 'weekdays' | 'weekly' | 'monthly' | 'yearly'

export const REPEAT_LABEL: Record<Repeat, string> = {
  none: '不重复',
  daily: '每天',
  weekdays: '每个工作日',
  weekly: '每周',
  monthly: '每月',
  yearly: '每年',
}

export const NO_REMINDER = -1

export const TODO_PRIORITY_LABEL = ['无', '低', '中', '高'] as const

export interface ScheduleEvent {
  id: string
  title: string
  description: string
  start_at: string
  /** Exclusive end; all-day events end at local midnight after their last day. */
  end_at: string
  all_day: boolean
  location: string
  remind_minutes: number
  repeat: Repeat
  repeat_until?: string | null
  note_id: string
  /** Project the event belongs to ('' = none). */
  project_id: string
  created_at: string
  updated_at: string
}

export type EventInput = Omit<ScheduleEvent, 'id' | 'created_at' | 'updated_at'>

/** One expanded occurrence of an event (repeating events have many). */
export interface Occurrence extends ScheduleEvent {
  start: string
  end: string
  /** Set for personal todos, project tasks / milestones (edited in 项目), and 行情 dates. */
  source?: 'todo' | 'task' | 'milestone' | 'market' | 'plugin'
  ref?: string
  /** Plugin items: where the item opens (the plugin's page). */
  link?: { module: string; tab?: string; ref?: string }
  project_name?: string
  done?: boolean
  priority?: number
}

// ---------------------------------------------------------------- GTD Todos

export type TodoSmartView = 'inbox' | 'today' | 'upcoming' | 'all' | 'done'

export interface TodoList {
  id: string
  name: string
  color: string
  icon: string
  sort_order: number
  todo_count?: number
  created_at: string
  updated_at: string
}

export type TodoListInput = Pick<TodoList, 'name' | 'color' | 'icon' | 'sort_order'>

export interface TodoSubtask {
  id: string
  todo_id: string
  title: string
  done: boolean
  sort_order: number
  created_at: string
}

export interface ScheduleTodo {
  id: string
  list_id: string
  title: string
  description: string
  done: boolean
  done_at?: string | null
  priority: number // 0 none | 1 low | 2 medium | 3 high
  tags: string[]
  due_at?: string | null
  all_day: boolean
  remind_minutes: number
  repeat: Repeat
  repeat_until?: string | null
  note_id: string
  project_id: string
  project_name?: string
  overdue?: boolean
  sort_order: number
  subtasks: TodoSubtask[]
  created_at: string
  updated_at: string
}

export interface TodoInput {
  list_id: string
  title: string
  description: string
  done?: boolean
  priority: number
  tags: string[]
  due_at: string | null
  all_day: boolean
  remind_minutes: number
  repeat: Repeat
  repeat_until?: string | null
  note_id: string
  project_id: string
  subtasks?: { title: string; done?: boolean }[]
}

export interface TodoCounts {
  inbox: number
  today: number
  overdue: number
  upcoming: number
  all: number
  done: number
}

export interface AggregatedProjectTask extends Task {
  project_name: string
  milestone_title?: string
}

/** Project tasks, milestones and market dates open in their own modules; personal todos stay in 日程. */
export function isExternal(o: Occurrence): boolean {
  return !!o.source && o.source !== 'todo'
}

export function openExternal(o: Occurrence) {
  if (o.source === 'plugin') {
    const pid = o.link?.module || (o.ref || '').split(':')[1]
    if (pid) openLink({ module: pid, tab: o.link?.tab, ref: o.link?.ref })
    return
  }
  if (o.source === 'market') {
    if (o.ref) openMarketDetail(o.ref, { name: o.title.split(' ')[0] })
    return
  }
  openLink({ module: 'projects', tab: o.project_id, ref: 'tab:plan' })
}

/** Opens an occurrence: project/market items jump out, todos use openTodo (or jump to #schedule/todos), plain events use openEvent. */
export function openOccurrence(o: Occurrence, openEvent: (o: Occurrence) => void, openTodo?: (o: Occurrence) => void) {
  if (o.source === 'todo') {
    if (openTodo) openTodo(o)
    else openLink({ module: 'schedule', tab: 'todos', ref: o.ref })
    return
  }
  if (isExternal(o)) openExternal(o)
  else openEvent(o)
}

export const scheduleApi = {
  occurrences: (from: Date, to: Date) =>
    api<{ occurrences: Occurrence[] }>(`/api/schedule/occurrences?from=${encodeURIComponent(from.toISOString())}&to=${encodeURIComponent(to.toISOString())}`).then((r) => r.occurrences),
  upcoming: (days = 7) => api<{ occurrences: Occurrence[] }>(`/api/schedule/upcoming?days=${days}`).then((r) => r.occurrences),
  get: (id: string) => api<ScheduleEvent>(`/api/schedule/events/${id}`),
  create: (e: EventInput) => api<ScheduleEvent>('/api/schedule/events', { method: 'POST', body: JSON.stringify(e) }),
  update: (id: string, e: EventInput) => api<ScheduleEvent>(`/api/schedule/events/${id}`, { method: 'PUT', body: JSON.stringify(e) }),
  remove: (id: string) => api(`/api/schedule/events/${id}`, { method: 'DELETE' }),
}

export const todoApi = {
  lists: () => api<{ lists: TodoList[]; counts: TodoCounts }>('/api/schedule/todo-lists'),
  createList: (l: Partial<TodoListInput> & { name: string }) => api<TodoList>('/api/schedule/todo-lists', { method: 'POST', body: JSON.stringify(l) }),
  updateList: (id: string, l: Partial<TodoListInput> & { name: string }) => api<TodoList>(`/api/schedule/todo-lists/${id}`, { method: 'PUT', body: JSON.stringify(l) }),
  removeList: (id: string) => api(`/api/schedule/todo-lists/${id}`, { method: 'DELETE' }),

  list: (params: { view?: TodoSmartView; list_id?: string; project_id?: string; tag?: string; priority?: number; q?: string; include_done?: boolean } = {}) => {
    const q = new URLSearchParams()
    if (params.view) q.set('view', params.view)
    if (params.list_id) q.set('list_id', params.list_id)
    if (params.project_id) q.set('project_id', params.project_id)
    if (params.tag) q.set('tag', params.tag)
    if (params.priority !== undefined) q.set('priority', String(params.priority))
    if (params.q) q.set('q', params.q)
    if (params.include_done) q.set('include_done', '1')
    const qs = q.toString()
    return api<{ todos: ScheduleTodo[] }>(`/api/schedule/todos${qs ? '?' + qs : ''}`).then((r) => r.todos)
  },
  get: (id: string) => api<ScheduleTodo>(`/api/schedule/todos/${id}`),
  create: (t: TodoInput) => api<ScheduleTodo>('/api/schedule/todos', { method: 'POST', body: JSON.stringify(t) }),
  update: (id: string, t: TodoInput) => api<ScheduleTodo>(`/api/schedule/todos/${id}`, { method: 'PUT', body: JSON.stringify(t) }),
  remove: (id: string) => api(`/api/schedule/todos/${id}`, { method: 'DELETE' }),
  toggle: (id: string, done?: boolean) =>
    api<{ completed: ScheduleTodo; next?: ScheduleTodo }>(`/api/schedule/todos/${id}/toggle`, {
      method: 'POST',
      body: JSON.stringify(done === undefined ? {} : { done }),
    }),
  reorder: (ids: string[]) => api('/api/schedule/todos/reorder', { method: 'POST', body: JSON.stringify({ ids }) }),

  createSubtask: (todoId: string, title: string) =>
    api<TodoSubtask>(`/api/schedule/todos/${todoId}/subtasks`, { method: 'POST', body: JSON.stringify({ title }) }),
  updateSubtask: (todoId: string, sid: string, patch: { title?: string; done?: boolean; sort_order?: number }) =>
    api<TodoSubtask>(`/api/schedule/todos/${todoId}/subtasks/${sid}`, { method: 'PUT', body: JSON.stringify(patch) }),
  removeSubtask: (todoId: string, sid: string) => api(`/api/schedule/todos/${todoId}/subtasks/${sid}`, { method: 'DELETE' }),

  promote: (id: string, body: { project_id: string; milestone_id?: string; archive_todo?: boolean; keep_todo?: boolean }) =>
    api<{ task: Task; deleted_todo_id?: string }>(`/api/schedule/todos/${id}/promote`, { method: 'POST', body: JSON.stringify(body) }),

  projectTasks: (params: { status?: 'open' | 'done' | 'all'; project_id?: string } = {}) => {
    const q = new URLSearchParams()
    if (params.status) q.set('status', params.status)
    if (params.project_id) q.set('project_id', params.project_id)
    const qs = q.toString()
    return api<{ tasks: AggregatedProjectTask[] }>(`/api/projects-hub/tasks${qs ? '?' + qs : ''}`).then((r) => r.tasks)
  },
}

export function reminderLabel(min: number, allDay = false): string {
  if (min < 0) return '不提醒'
  if (min === 0) return allDay ? '当天 0 点提醒' : '开始时提醒'
  if (min % 1440 === 0) return `提前 ${min / 1440} 天提醒`
  if (min % 60 === 0) return `提前 ${min / 60} 小时提醒`
  return `提前 ${min} 分钟提醒`
}

/** Asks for browser notification permission once (call from a user gesture). */
export function askNotificationPermission() {
  // The desktop app notifies through the shell; WebKit's permission prompt would only confuse.
  if (!pageNotificationsEnabled()) return
  try {
    if ('Notification' in window && Notification.permission === 'default') void Notification.requestPermission()
  } catch {
    // ignore (insecure context, unsupported browser)
  }
}
