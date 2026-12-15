import { api } from '../../api'
import { pageNotificationsEnabled } from '../../shell/desktop'
import { openLink } from '../../shell/live'
import { openMarketDetail } from '../market/api'
import type { Task } from '../projects/api'
import { addDays, addMinutes, startOfDay } from './dates'
import { allDayRemindTime } from './settings'

export type Repeat = 'none' | 'daily' | 'weekdays' | 'workdays' | 'weekly' | 'monthly' | 'yearly'

export const REPEAT_LABEL: Record<Repeat, string> = {
  none: '不重复',
  daily: '每天',
  weekdays: '每周一至周五',
  workdays: '法定工作日（含调休）',
  weekly: '每周',
  monthly: '每月',
  yearly: '每年',
}

const WEEKDAY_NAMES = ['一', '二', '三', '四', '五', '六', '日']

/** "每 2 周的周一、三" — the rule of a repeating event or todo in words. */
export function repeatText(r: { repeat: Repeat; repeat_interval?: number; repeat_days?: number[] }): string {
  const n = r.repeat_interval || 1
  const days = r.repeat === 'weekly' ? (r.repeat_days || []).map((d) => WEEKDAY_NAMES[d - 1]).join('、') : ''
  const unit = { daily: '天', weekly: '周', monthly: '个月', yearly: '年' }[r.repeat as string]
  const base = n > 1 && unit ? `每 ${n} ${unit}` : REPEAT_LABEL[r.repeat]
  if (!days) return base
  return n > 1 ? `${base}的周${days}` : `每周${days}`
}

/** Which occurrences of a repeating event a change applies to. */
export type RepeatScope = 'one' | 'following' | 'all'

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
  repeat_interval?: number
  /** Weekly rules: ISO weekdays (1 = Monday); empty = the start's. */
  repeat_days?: number[]
  /** Set on an event that replaces one occurrence of a series. */
  series_id?: string
  note_id: string
  /** Project the event belongs to ('' = none). */
  project_id: string
  created_at: string
  updated_at: string
}

export type EventInput = Omit<ScheduleEvent, 'id' | 'created_at' | 'updated_at' | 'series_id'>

/** One expanded occurrence of an event (repeating events have many). */
export interface Occurrence extends ScheduleEvent {
  start: string
  end: string
  /** Repeating events: identifies this occurrence when editing just it. */
  date?: string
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
  repeat_interval?: number
  repeat_days?: number[]
  note_id: string
  project_id: string
  goal_id?: string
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
  repeat_interval?: number
  repeat_days?: number[]
  note_id: string
  project_id: string
  goal_id?: string
  subtasks?: { title: string; done?: boolean }[]
}

/** Shown when a completed repeating todo is reopened but its next cycle was already edited. */
export const NEXT_KEPT_MSG = '已重新打开；下一期待办已被修改过，予以保留'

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

function scopeQuery(at?: { scope: RepeatScope; date?: string }): string {
  return at?.date ? `?scope=${at.scope}&date=${at.date}` : ''
}

export const scheduleApi = {
  occurrences: (from: Date, to: Date) =>
    api<{ occurrences: Occurrence[] }>(`/api/schedule/occurrences?from=${encodeURIComponent(from.toISOString())}&to=${encodeURIComponent(to.toISOString())}`).then((r) => r.occurrences),
  upcoming: (days = 7) => api<{ occurrences: Occurrence[] }>(`/api/schedule/upcoming?days=${days}`).then((r) => r.occurrences),
  search: (q: string, signal?: AbortSignal) => api<{ events: Occurrence[]; todos: ScheduleTodo[] }>(`/api/schedule/search?q=${encodeURIComponent(q)}`, { signal }),
  /** The event at its current or next occurrence (the last known time when it is over). */
  get: (id: string) => api<Occurrence>(`/api/schedule/events/${id}?occurrence=next`),
  create: (e: EventInput) => api<ScheduleEvent>('/api/schedule/events', { method: 'POST', body: JSON.stringify(e) }),
  /** Changes only the time; everything else keeps its value. */
  reschedule: (id: string, t: Pick<EventInput, 'start_at' | 'end_at' | 'repeat_days'>, at?: { scope: RepeatScope; date?: string }) =>
    api<ScheduleEvent>(`/api/schedule/events/${id}${scopeQuery(at)}`, { method: 'PUT', body: JSON.stringify(t) }),
  /** For repeating events, `at` names the edited occurrence; e carries that occurrence's new time. */
  update: (id: string, e: EventInput, at?: { scope: RepeatScope; date?: string }) => api<ScheduleEvent>(`/api/schedule/events/${id}${scopeQuery(at)}`, { method: 'PUT', body: JSON.stringify(e) }),
  remove: (id: string, at?: { scope: RepeatScope; date?: string }) => api(`/api/schedule/events/${id}${scopeQuery(at)}`, { method: 'DELETE' }),
}

/** One todo of a batch edit; fields left out keep their value, due_at null removes the date. */
export type TodoPatch = { id: string } & Partial<Pick<TodoInput, 'due_at' | 'all_day' | 'remind_minutes' | 'priority' | 'list_id' | 'repeat_days'>>

export const todoApi = {
  lists: () => api<{ lists: TodoList[]; counts: TodoCounts }>('/api/schedule/todo-lists'),
  createList: (l: Partial<TodoListInput> & { name: string }) => api<TodoList>('/api/schedule/todo-lists', { method: 'POST', body: JSON.stringify(l) }),
  updateList: (id: string, l: Partial<TodoListInput> & { name: string }) => api<TodoList>(`/api/schedule/todo-lists/${id}`, { method: 'PUT', body: JSON.stringify(l) }),
  removeList: (id: string) => api(`/api/schedule/todo-lists/${id}`, { method: 'DELETE' }),

  list: (params: { view?: TodoSmartView; list_id?: string; project_id?: string; goal_id?: string; tag?: string; priority?: number; q?: string; include_done?: boolean } = {}) => {
    const q = new URLSearchParams()
    if (params.view) q.set('view', params.view)
    if (params.list_id) q.set('list_id', params.list_id)
    if (params.project_id) q.set('project_id', params.project_id)
    if (params.goal_id) q.set('goal_id', params.goal_id)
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
  batch: (action: 'complete' | 'reopen' | 'delete', ids: string[]) =>
    api<{ count: number; ids?: string[]; next?: number }>('/api/schedule/todos/batch', { method: 'POST', body: JSON.stringify({ action, ids }) }),
  /** Edits several todos in one go. Moving a repeating todo moves this cycle, not its rule. */
  batchSet: (items: TodoPatch[]) => api<{ count: number }>('/api/schedule/todos/batch', { method: 'POST', body: JSON.stringify({ action: 'set', items }) }),
  /** Changes only the due time; everything else keeps its value. */
  reschedule: (id: string, t: Partial<Pick<TodoInput, 'due_at' | 'all_day' | 'repeat_days'>>) =>
    api<ScheduleTodo>(`/api/schedule/todos/${id}`, { method: 'PUT', body: JSON.stringify(t) }),
  remove: (id: string) => api(`/api/schedule/todos/${id}`, { method: 'DELETE' }),
  toggle: (id: string, done?: boolean) =>
    api<{ completed: ScheduleTodo; next?: ScheduleTodo; next_kept?: boolean }>(`/api/schedule/todos/${id}/toggle`, {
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
  if (allDay && min % 1440 === 0) return `${min ? `提前 ${min / 1440} 天` : '当天'} ${allDayRemindTime()} 提醒`
  if (min === 0) return '开始时提醒'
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

// ---------------------------------------------------------------- Goals & Daily Planner

export type GoalHorizon = 'long' | 'quarterly' | 'monthly' | 'weekly' | 'short'
export type GoalStatus = 'active' | 'paused' | 'done' | 'archived'
export type GoalProgressMode = 'auto' | 'manual'

export const GOAL_HORIZON_LABEL: Record<GoalHorizon, string> = {
  long: '远期长期',
  quarterly: '季度目标',
  monthly: '月度阶段',
  weekly: '本周阶段',
  short: '短期目标',
}

export const GOAL_STATUS_LABEL: Record<GoalStatus, string> = {
  active: '进行中',
  paused: '已暂停',
  done: '已完成',
  archived: '已归档',
}

export interface Goal {
  id: string
  parent_id: string
  title: string
  description: string
  horizon: GoalHorizon
  status: GoalStatus
  priority: number
  target_date?: string | null
  progress_mode: GoalProgressMode
  manual_progress: number
  color: string
  project_id: string
  note_id: string
  sort_order: number
  completed_at?: string | null
  created_at: string
  updated_at: string
  progress?: number
  todo_total?: number
  todo_done?: number
  stalled_days?: number
}

export type GoalInput = Partial<Pick<Goal, 'parent_id' | 'title' | 'description' | 'horizon' | 'status' | 'priority' | 'target_date' | 'progress_mode' | 'manual_progress' | 'color' | 'project_id' | 'note_id' | 'sort_order'>> & {
  title: string
}

export interface PlannerSources {
  goals: boolean
  schedule_events: boolean
  todos: boolean
  projects: boolean
  notes: boolean
  weekly_review: boolean
  practice: boolean
  codelab: boolean
  collect: boolean
  rss: boolean
}

export const PLANNER_SOURCE_META: {
  key: keyof PlannerSources
  label: string
  shortLabel: string
  desc: string
}[] = [
  { key: 'goals', label: '远期与短期目标', shortLabel: '目标', desc: '活跃目标、阶段进度、截止日与停滞天数' },
  { key: 'schedule_events', label: '日历日程', shortLabel: '日历', desc: '今日与近期已有日程，用于计算空闲时长' },
  { key: 'todos', label: '个人待办', shortLabel: '待办', desc: '逾期、今日到期及高优个人 GTD 待办' },
  { key: 'projects', label: '项目任务与里程碑', shortLabel: '项目', desc: '各项目未完成任务与近期里程碑' },
  { key: 'notes', label: '笔记增量记忆', shortLabel: '笔记', desc: '个人日常画像与近期未排除笔记摘要（关闭后同步暂停自动消化）' },
  { key: 'weekly_review', label: '周报下周建议', shortLabel: '周报', desc: '最近一份每周回顾中的下周行动项' },
  { key: 'practice', label: '学习与记忆卡片', shortLabel: '学习', desc: '活跃待复习卡片与未刷练习题' },
  { key: 'codelab', label: '源码阅读进度', shortLabel: '源码', desc: '阅读路线中的下一步节点' },
  { key: 'collect', label: '收藏待复习', shortLabel: '收藏', desc: '近期或置顶收藏条目' },
  { key: 'rss', label: 'RSS 稍后阅读', shortLabel: '阅读', desc: '稍后看队列与重点未读文章' },
]

export interface PlannerSettings {
  auto_daily_enabled: boolean
  auto_daily_hour: number
  auto_daily_minute: number
  max_daily_focus: number
  workday_hours: number
  weekend_hours: number
  sources: PlannerSources
  note_digest_recent_days: number
  note_digest_batch_size: number
  note_digest_max_chars: number
  note_unlock_password?: string
  has_note_unlock_password?: boolean
}

export interface PlannerLocal {
  auto_gen_on_this_device: boolean
  last_auto_plan_date?: string
  last_digest_run_at?: string
  last_digest_error?: string
  locked_skipped_count?: number
}

export interface PlannerSettingsResponse {
  settings: PlannerSettings
  local: PlannerLocal
  ai_configured: boolean
  enabled_features: Record<keyof PlannerSources, boolean>
}

export interface DailyPlanItem {
  id: string
  title: string
  description?: string
  is_top: boolean
  est_minutes: number
  reason: string
  goal_id?: string
  goal_title?: string
  goal_color?: string
  source_kind: string
  source_id?: string
  todo_id?: string
  event_id?: string
  adopted: boolean
  dismissed: boolean
  done: boolean
  sort_order: number
}

export interface GoalSuggestion {
  id: string
  kind: 'new_goal' | 'new_milestone' | 'stalled_nudge'
  title: string
  description: string
  horizon?: GoalHorizon
  parent_id?: string
  reason: string
  status: 'pending' | 'accepted' | 'dismissed'
}

export interface DailyPlan {
  id: string
  plan_date: string
  status: 'draft' | 'active'
  summary: string
  focus_note: string
  items: DailyPlanItem[]
  goal_suggestions: GoalSuggestion[]
  sources_used: string[]
  model: string
  generated_at: string
  created_at: string
  updated_at: string
}

export interface WhatNowOption {
  title: string
  first_step: string
  est_minutes: number
  reason: string
  goal_id?: string
  goal_title?: string
  source_kind: string
  source_id?: string
  todo_id?: string
}

export interface WhatNowResponse {
  primary: WhatNowOption
  alternatives: WhatNowOption[]
  sources_used: string[]
  model: string
  generated_at: string
}

export interface BreakdownMilestone {
  title: string
  description: string
  horizon: GoalHorizon
}

export interface BreakdownTodo {
  title: string
  description: string
  priority: number
  est_minutes: number
}

export interface BreakdownResult {
  goal_id: string
  milestones: BreakdownMilestone[]
  todos: BreakdownTodo[]
  model: string
}

export interface AIUserProfile {
  content: string
  needs_rebuild: boolean
  digested_count: number
  updated_at: string
}

export interface MemoryDigestView {
  note_id: string
  title: string
  summary: string
  themes: string[]
  goal_hints: string[]
  daily_signals: string[]
  source_locked: boolean
  note_updated_at: string
  digested_at: string
}

export interface MemoryStatus {
  profile: AIUserProfile
  total_active_notes: number
  digested_notes: number
  excluded_notes: number
  pending_recent: number
  pending_older: number
  locked_notes: number
  locked_skipped_last: number
  last_digest_run_at?: string
  last_digest_error?: string
  recent_digests: MemoryDigestView[]
}

export interface DigestRunResult {
  mode: string
  digested: number
  skipped_unchanged: number
  skipped_excluded: number
  locked_decrypted: number
  locked_skipped: number
  remaining: number
  profile_updated: boolean
  model?: string
}

export function localDateKey(d = new Date()): string {
  const y = d.getFullYear()
  const m = String(d.getMonth() + 1).padStart(2, '0')
  const day = String(d.getDate()).padStart(2, '0')
  return `${y}-${m}-${day}`
}

export const goalsApi = {
  list: () => api<{ goals: Goal[] }>('/api/schedule/goals').then((r) => r.goals),
  get: (id: string) => api<{ goal: Goal; todos: ScheduleTodo[] }>(`/api/schedule/goals/${id}`),
  create: (g: GoalInput) => api<Goal>('/api/schedule/goals', { method: 'POST', body: JSON.stringify(g) }),
  update: (id: string, patch: Partial<GoalInput>) =>
    api<Goal>(`/api/schedule/goals/${id}`, { method: 'PATCH', body: JSON.stringify(patch) }),
  remove: (id: string, cascade = false) =>
    api(`/api/schedule/goals/${id}${cascade ? '?cascade=1' : ''}`, { method: 'DELETE' }),
  breakdown: (id: string, mode: 'milestones' | 'todos' | 'both' = 'both') =>
    api<BreakdownResult>(`/api/schedule/goals/${id}/breakdown`, { method: 'POST', body: JSON.stringify({ mode }) }),
  applyBreakdown: (id: string, body: { milestones: BreakdownMilestone[]; todos: BreakdownTodo[] }) =>
    api<{ milestones: Goal[]; todos: ScheduleTodo[] }>(`/api/schedule/goals/${id}/breakdown/apply`, {
      method: 'POST',
      body: JSON.stringify(body),
    }),
}

export const plannerApi = {
  getPlan: (date = 'today') => api<{ plan: DailyPlan | null; date: string }>(`/api/schedule/planner/plans/${date}`),
  listPlans: (limit = 14) => api<{ plans: DailyPlan[] }>(`/api/schedule/planner/plans?limit=${limit}`).then((r) => r.plans),
  generate: (req: {
    date?: string
    sources_override?: PlannerSources
    focus_hint?: string
    replace_adopted?: boolean
    skip_note_digest?: boolean
  } = {}) =>
    api<{ plan: DailyPlan }>('/api/schedule/planner/generate', {
      method: 'POST',
      body: JSON.stringify(req),
    }).then((r) => r.plan),
  adopt: (date: string, body: { item_ids?: string[]; adopt_all?: boolean }) =>
    api<{ plan: DailyPlan }>(`/api/schedule/planner/plans/${date}/adopt`, {
      method: 'POST',
      body: JSON.stringify(body),
    }).then((r) => r.plan),
  dismiss: (date: string, body: { item_id?: string; suggestion_id?: string }) =>
    api<{ plan: DailyPlan }>(`/api/schedule/planner/plans/${date}/dismiss`, {
      method: 'POST',
      body: JSON.stringify(body),
    }).then((r) => r.plan),
  acceptGoalSuggestion: (date: string, suggestionId: string) =>
    api<{ goal: Goal; plan: DailyPlan }>(`/api/schedule/planner/plans/${date}/accept-goal-suggestion`, {
      method: 'POST',
      body: JSON.stringify({ suggestion_id: suggestionId }),
    }),
  scheduleItem: (date: string, itemId: string, startAt?: string, endAt?: string) =>
    api<{ event: ScheduleEvent; plan: DailyPlan }>(`/api/schedule/planner/plans/${date}/schedule-item`, {
      method: 'POST',
      body: JSON.stringify({ item_id: itemId, start_at: startAt, end_at: endAt }),
    }),
  whatNow: (req: {
    available_minutes: number
    energy: 'low' | 'medium' | 'high'
    mood_note?: string
    sources_override?: PlannerSources
  }) =>
    api<WhatNowResponse>('/api/schedule/planner/what-now', {
      method: 'POST',
      body: JSON.stringify(req),
    }),
  getSettings: () => api<PlannerSettingsResponse>('/api/schedule/planner/settings'),
  saveSettings: (body: {
    settings: PlannerSettings
    clear_note_password?: boolean
    auto_gen_on_this_device?: boolean
  }) =>
    api<{ settings: PlannerSettings; local: PlannerLocal }>('/api/schedule/planner/settings', {
      method: 'PUT',
      body: JSON.stringify(body),
    }),
  getMemory: () => api<MemoryStatus>('/api/schedule/planner/memory'),
  saveProfile: (content: string) =>
    api<AIUserProfile>('/api/schedule/planner/memory/profile', {
      method: 'PUT',
      body: JSON.stringify({ content }),
    }),
  runDigest: (mode: 'recent' | 'backfill' = 'recent') =>
    api<{ result: DigestRunResult; memory: MemoryStatus }>('/api/schedule/planner/memory/digest', {
      method: 'POST',
      body: JSON.stringify({ mode }),
    }),
  rebuildProfile: () =>
    api<AIUserProfile>('/api/schedule/planner/memory/rebuild-profile', { method: 'POST' }),
}

/** Empty form values for a new event. */
export function blankInput(start: Date, allDay = false, end?: Date): EventInput {
  return {
    title: '',
    description: '',
    start_at: start.toISOString(),
    end_at: (allDay ? addDays(startOfDay(start), 1) : end || addMinutes(start, 60)).toISOString(),
    all_day: allDay,
    location: '',
    remind_minutes: allDay ? NO_REMINDER : 10,
    repeat: 'none',
    repeat_until: null,
    note_id: '',
    project_id: '',
  }
}
