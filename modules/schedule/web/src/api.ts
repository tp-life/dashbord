/** 日程模块的页面请求与本地消息类型。时间块的展示版本使用原始字符串，避免转换为毫秒后丢失精度。 */
import { api, pageNotificationsEnabled, openLink } from './runtime'
import { listProjectTasksViaBroker, openMarketDetail, type Task } from './bridges'
import { addDays, addMinutes, startOfDay } from './dates'
import { allDayRemindTime } from './settings'

export type Repeat = 'none' | 'daily' | 'weekdays' | 'workdays' | 'weekly' | 'monthly' | 'yearly'

export { REPEAT_LABEL, repeatText } from '@workbench/ui/datetime'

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

export type TodoSmartView = 'inbox' | 'today' | 'upcoming' | 'overdue' | 'waiting' | 'all' | 'done' | 'abandoned'
export type TodoStatus = 'todo' | 'in_progress' | 'waiting' | 'done' | 'abandoned'
export type RepeatMode = 'fixed' | 'after_completion' | 'independent'
export type InvalidDayPolicy = 'clamp' | 'skip' | 'rollover'

export interface ReminderRule {
  id?: string
  offset_minutes: number
  level?: 'normal' | 'important' | 'urgent'
}

export interface TimeBlock {
  id: string
  todo_id?: string
  subtask_id?: string
  external_source?: string
  external_ref?: string
  plan_date: string
  title: string
  start_at: string
  end_at: string
  locked: boolean
  managed_mode: 'manual' | 'suggested' | 'auto'
  busy: boolean
  status: 'planned' | 'completed' | 'released'
  created_at: string
  updated_at: string
}

export interface AvailabilityResponse {
  date: string
  is_workday: boolean
  windows: { start: string; end: string }[]
  policy: {
    UtilizationPct: number
    BufferMinutes: number
    MaxBlockMinutes: number
    MinBlockMinutes: number
    DefaultEstMin: number
    DailyBudgetMin: number
    SnapMinutes: number
  }
  availability: {
    free_slots: { start: string; end: string }[]
    total_free_minutes: number
    reserved_block_minutes: number
    auto_quota_minutes: number
    busy_union_minutes: number
  }
}

export interface ProposedBlock {
  task_id: string
  title: string
  start: string
  end: string
  reason: string
}

export interface RecycleBinItem {
  entity_type: 'todo' | 'event' | 'goal' | 'time_block'
  entity_id: string
  title: string
  delete_batch_id?: string
  deleted_at: string
  expires_at: string
  days_left: number
}

export interface DailyReviewMetrics {
  has_baseline: boolean
  baseline_total: number
  baseline_done: number
  baseline_completion_rate?: number | null
  focus_total: number
  focus_done: number
  total_completed_outcomes: number
  ad_hoc_completed_outcomes: number
  planned_union_minutes: number
  planned_by_category_minutes: Record<string, number>
  has_overlap: boolean
}

export interface DailyReviewRecord {
  status?: 'draft' | 'completed' | 'skipped'
  top_achievement?: string
  impact_factors?: string[]
  reflection?: string
  tomorrow_focus?: string[]
  exported_note_id?: string
  updated_at?: string
}

export interface MemoryEntry {
  id: string
  category: 'fixed_pref' | 'long_term' | 'habit_pattern' | 'recent_context' | 'temp_state'
  content: string
  source: string
  evidence?: string
  sensitivity?: string
  expires_at?: string | null
  pinned?: boolean
  no_learn?: boolean
  updated_at: string
}

export interface SourceGrant {
  source: string
  level: 'disabled' | 'local_only' | 'summary_only' | 'full_content' | 'ask_each_time'
  allow_locked?: boolean
  model_dest?: string
  confirmed_model?: string
  grant_version: number
  updated_at: string
}

export interface UnifiedSearchHit {
  type: 'event' | 'todo' | 'subtask' | 'goal' | 'time_block' | 'project_task'
  id: string
  parent_id?: string
  title: string
  snippet?: string
  status?: string
  priority?: number
  list_id?: string
  date?: string
  at?: string | null
  project_id?: string
  project_name?: string
}

export interface GoalRisk {
  goal_id: string
  goal_title: string
  kind: 'stalled' | 'deadline_risk' | 'no_actionable' | 'plan_drift'
  severity: 'info' | 'warn'
  evidence: string
  suggestion: string
}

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
  status?: TodoStatus
  due_at?: string | null
  planned_date?: string
  est_minutes?: number
  sort_order: number
  created_at: string
}

export interface PlanTarget {
  kind: 'practice' | 'codelab' | 'collect' | 'rss' | 'note' | 'weekly' | 'project_task' | 'project' | 'todo' | 'goal' | 'url' | string
  id: string
  label?: string
  meta?: string
  done?: boolean
}

export interface ScheduleTodo {
  id: string
  list_id: string
  title: string
  description: string
  done: boolean
  done_at?: string | null
  status?: TodoStatus
  planned_date?: string
  est_minutes?: number
  waiting_until?: string | null
  abandon_reason?: string
  priority: number // 0 none | 1 low | 2 medium | 3 high
  tags: string[]
  due_at?: string | null
  all_day: boolean
  remind_minutes: number
  reminders?: ReminderRule[]
  repeat: Repeat
  repeat_until?: string | null
  repeat_interval?: number
  repeat_days?: number[]
  repeat_mode?: RepeatMode
  invalid_day_policy?: InvalidDayPolicy
  repeat_paused?: boolean
  note_id: string
  project_id: string
  goal_id?: string
  project_name?: string
  overdue?: boolean
  targets?: PlanTarget[]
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
  status?: TodoStatus
  planned_date?: string
  est_minutes?: number
  waiting_until?: string | null
  abandon_reason?: string
  priority: number
  tags: string[]
  due_at: string | null
  all_day: boolean
  remind_minutes: number
  reminders?: ReminderRule[]
  repeat: Repeat
  repeat_until?: string | null
  repeat_interval?: number
  repeat_days?: number[]
  repeat_mode?: RepeatMode
  invalid_day_policy?: InvalidDayPolicy
  note_id: string
  project_id: string
  goal_id?: string
  targets?: PlanTarget[]
  subtasks?: { title: string; done?: boolean }[]
}

/** Shown when a completed repeating todo is reopened but its next cycle was already edited. */
export const NEXT_KEPT_MSG = '已重新打开；下一期待办已被修改过，予以保留'

export interface TodoCounts {
  inbox: number
  today: number
  today_planned?: number
  today_due?: number
  overdue: number
  waiting?: number
  abandoned?: number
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
  upcoming: (days = 7, signal?: AbortSignal) => api<{ occurrences: Occurrence[] }>(`/api/schedule/upcoming?days=${days}`, { signal }).then((r) => r.occurrences),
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
  lists: (signal?: AbortSignal) => api<{ lists: TodoList[]; counts: TodoCounts }>('/api/schedule/todo-lists', { signal }),
  createList: (l: Partial<TodoListInput> & { name: string }) => api<TodoList>('/api/schedule/todo-lists', { method: 'POST', body: JSON.stringify(l) }),
  updateList: (id: string, l: Partial<TodoListInput> & { name: string }) => api<TodoList>(`/api/schedule/todo-lists/${id}`, { method: 'PUT', body: JSON.stringify(l) }),
  removeList: (id: string) => api(`/api/schedule/todo-lists/${id}`, { method: 'DELETE' }),

  list: (params: { view?: TodoSmartView; list_id?: string; project_id?: string; goal_id?: string; tag?: string; priority?: number; q?: string; include_done?: boolean } = {}, signal?: AbortSignal) => {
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
    return api<{ todos: ScheduleTodo[] }>(`/api/schedule/todos${qs ? '?' + qs : ''}`, { signal }).then((r) => r.todos)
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

  projectTasks: (params: { status?: 'open' | 'done' | 'all'; project_id?: string } = {}): Promise<AggregatedProjectTask[]> =>
    listProjectTasksViaBroker(params),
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
export type GoalProgressMode = 'auto' | 'stage_weight' | 'numeric' | 'manual'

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
  weight?: number
  direct_weight?: number
  metric_unit?: string
  metric_target?: number
  metric_current?: number
  acceptance_criteria?: string
  needs_confirmation?: boolean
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

export type GoalInput = Partial<
  Pick<
    Goal,
    | 'parent_id'
    | 'title'
    | 'description'
    | 'horizon'
    | 'status'
    | 'priority'
    | 'target_date'
    | 'progress_mode'
    | 'manual_progress'
    | 'weight'
    | 'direct_weight'
    | 'metric_unit'
    | 'metric_target'
    | 'metric_current'
    | 'acceptance_criteria'
    | 'color'
    | 'project_id'
    | 'note_id'
    | 'sort_order'
  >
> & {
  title: string
}

export interface QuickParseResult {
  kind: 'todo' | 'event'
  title: string
  planned_date?: string
  due_at?: string | null
  all_day?: boolean
  start_at?: string | null
  end_at?: string | null
  priority?: number
  est_minutes?: number
  remind_minutes?: number
  repeat?: string
  list_id?: string
  list_name?: string
  tags?: string[]
  ambiguous_tag?: string
}

export interface DecomposeApplyRequest {
  stages?: {
    suggestion_id: string
    title: string
    description?: string
    horizon?: string
    weight?: number
    acceptance_criteria?: string
    tasks?: {
      suggestion_id: string
      title: string
      description?: string
      est_minutes?: number
      planned_date?: string
      priority?: number
    }[]
  }[]
  direct_tasks?: {
    suggestion_id: string
    title: string
    description?: string
    est_minutes?: number
    planned_date?: string
    priority?: number
  }[]
}

export interface DecomposeApplyResult {
  created_stages: number
  reused_stages: number
  created_todos: number
  reused_todos: number
  failed?: { suggestion_id: string; title: string; error: string }[]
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
  targets?: PlanTarget[]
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
  targets?: PlanTarget[]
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
  milestone_index?: number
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
  getPlan: (date = 'today', signal?: AbortSignal) => api<{ plan: DailyPlan | null; date: string }>(`/api/schedule/planner/plans/${date}`, { signal }),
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

/** Schedule V2 API 客户端（时间块、排程可用性、复盘、回收站、统一分页搜索、记忆中心与数据源授权）。 */
export const v2Api = {
  // 执行时间块
  listTimeBlocksByDate: (date: string) =>
    api<{ time_blocks: TimeBlock[] }>(`/api/schedule/time-blocks?date=${encodeURIComponent(date)}`).then((r) => r.time_blocks || []),
  listTimeBlocksRange: (from: Date, to: Date) =>
    api<{ time_blocks: TimeBlock[] }>(`/api/schedule/time-blocks?from=${encodeURIComponent(from.toISOString())}&to=${encodeURIComponent(to.toISOString())}`).then(
      (r) => r.time_blocks || [],
    ),
  createTimeBlock: (body: Partial<TimeBlock> & { start_at: string; end_at: string }) =>
    api<TimeBlock>('/api/schedule/time-blocks', { method: 'POST', body: JSON.stringify(body) }),
  updateTimeBlock: (id: string, body: Partial<TimeBlock>) =>
    api<TimeBlock>(`/api/schedule/time-blocks/${encodeURIComponent(id)}`, { method: 'PUT', body: JSON.stringify(body) }),
  /** 接收 id（字符串标识）与 expected（可选行版本字符串），返回移除结果。关联块版本缺失或失效时拒绝操作。 */
  deleteTimeBlock: (id: string, expected?: string) =>
    api<{ deleted: boolean }>(`/api/schedule/time-blocks/${encodeURIComponent(id)}${expected ? '?expected_updated_at=' + encodeURIComponent(expected) : ''}`, { method: 'DELETE' }),
  /** 接收 id（字符串标识）、gapMinutes（数值间隔分钟）及 expected（可选版本字符串），返回两段时间块，冲突时拒绝。 */
  splitTimeBlock: (id: string, gapMinutes = 10, expected?: string) =>
    api<{ first: TimeBlock; second: TimeBlock }>(`/api/schedule/time-blocks/${encodeURIComponent(id)}/split`, {
      method: 'POST',
      body: JSON.stringify({ gap_minutes: gapMinutes, expected_updated_at: expected }),
    }),
  /** 接收 id（字符串标识）及 expected（可选版本字符串），返回新增块，版本过期或目标不可用时拒绝。 */
  duplicateTimeBlock: (id: string, expected?: string) =>
    api<TimeBlock>(`/api/schedule/time-blocks/${encodeURIComponent(id)}/duplicate`, {
      method: 'POST',
      body: JSON.stringify({ expected_updated_at: expected }),
    }),
  mergeTimeBlocks: (blockIds: string[]) =>
    api<TimeBlock>('/api/schedule/time-blocks/merge', { method: 'POST', body: JSON.stringify({ block_ids: blockIds }) }),

  // 排程可用性与预览/提交
  availability: (date: string) =>
    api<AvailabilityResponse>(`/api/schedule/scheduling/availability?date=${encodeURIComponent(date)}`),
  planPreview: (date: string, allowSplit = true, todoIds?: string[]) =>
    api<{ date: string; result: { availability: AvailabilityResponse['availability']; proposed: ProposedBlock[]; unscheduled: { task_id: string; title: string; remaining_minutes: number; reason: string }[] } }>(
      '/api/schedule/scheduling/plan-preview',
      { method: 'POST', body: JSON.stringify({ date, allow_split: allowSplit, todo_ids: todoIds }) },
    ),
  planApply: (date: string, blocks: ProposedBlock[], opId?: string) =>
    api<{ created: TimeBlock[]; rejected: { task_id: string; reason: string }[] }>('/api/schedule/scheduling/plan-apply', {
      method: 'POST',
      body: JSON.stringify({ date, blocks, op_id: opId || `apply-${Date.now()}` }),
    }),

  // 任务状态、周期与结转
  setTodoStatus: (id: string, body: { status: TodoStatus; waiting_until?: string | null; abandon_reason?: string; confirm_parent?: boolean }) =>
    api<{ todo: ScheduleTodo; needs_subtask_confirm?: boolean; open_subtasks?: TodoSubtask[]; restored_blocks?: TimeBlock[]; block_conflicts?: TimeBlock[] }>(
      `/api/schedule/todos/${encodeURIComponent(id)}/status`,
      { method: 'POST', body: JSON.stringify(body) },
    ),
  repeatAction: (id: string, action: 'skip' | 'pause' | 'resume' | 'end') =>
    api<{ todo: ScheduleTodo }>(`/api/schedule/todos/${encodeURIComponent(id)}/repeat-action`, {
      method: 'POST',
      body: JSON.stringify({ action }),
    }),
  carryover: (decisions: { todo_id: string; action: 'continue_tomorrow' | 'set_planned_date' | 'move_to_pool' | 'set_waiting' | 'abandon'; planned_date?: string; waiting_until?: string | null; abandon_reason?: string }[]) =>
    api<{ succeeded: number; failed: number }>('/api/schedule/todos/carryover', {
      method: 'POST',
      body: JSON.stringify({ decisions }),
    }),

  // 统一游标分页搜索（A13/Q45）
  unifiedSearch: (params: { q: string; types?: string; cursor?: string; limit?: number }, signal?: AbortSignal) => {
    const qs = new URLSearchParams()
    if (params.q) qs.set('q', params.q)
    if (params.types) qs.set('types', params.types)
    if (params.cursor) qs.set('cursor', params.cursor)
    if (params.limit) qs.set('limit', String(params.limit))
    return api<{ items: UnifiedSearchHit[]; total: number; next_cursor: string; has_more: boolean; unavailable_sources?: string[] }>(
      `/api/schedule/search?${qs.toString()}`,
      { signal },
    )
  },

  // 30 天同步回收站（Q46）
  listRecycleBin: () => api<{ items: RecycleBinItem[]; retention_days: number }>('/api/schedule/recycle-bin'),
  softDelete: (body: { todo_ids?: string[]; event_ids?: string[] }) =>
    api<{ deleted: number; batch_id: string; retention_days: number }>('/api/schedule/recycle-bin/soft-delete', {
      method: 'POST',
      body: JSON.stringify(body),
    }),
  restoreRecycle: (body: { entity_type?: string; entity_id?: string; batch_id?: string }) =>
    api<{ restored: number }>('/api/schedule/recycle-bin/restore', { method: 'POST', body: JSON.stringify(body) }),
  purgeRecycle: (entityType: string, entityId: string) =>
    api<{ purged: boolean }>('/api/schedule/recycle-bin/purge', {
      method: 'POST',
      body: JSON.stringify({ entity_type: entityType, entity_id: entityId }),
    }),
  purgeExpired: () => api<{ purged: number }>('/api/schedule/recycle-bin/purge-expired', { method: 'POST' }),

  // 基线确认与每日复盘（Q25–Q26）
  confirmBaseline: (date: string, lockedFocusIds?: string[]) =>
    api<DailyPlan>(`/api/schedule/planner/plans/${encodeURIComponent(date)}/confirm`, {
      method: 'POST',
      body: JSON.stringify({ locked_focus_ids: lockedFocusIds, op_id: `confirm-${Date.now()}` }),
    }),
  getReview: (date: string) =>
    api<{ plan_date: string; metrics: DailyReviewMetrics; review?: DailyReviewRecord | null; completed: { task_id: string; title: string; completed_at: string }[]; unfinished: ScheduleTodo[] }>(
      `/api/schedule/planner/plans/${encodeURIComponent(date)}/review`,
    ),
  saveReview: (date: string, body: DailyReviewRecord & { export_to_note?: boolean }) =>
    api<{ review: DailyReviewRecord; note_warning?: string }>(`/api/schedule/planner/plans/${encodeURIComponent(date)}/review`, {
      method: 'PUT',
      body: JSON.stringify(body),
    }),

  // 统一快捷录入解析（A12）
  quickParse: (req: { text: string; reference_date?: string; timezone?: string; current_list_id?: string }) =>
    api<QuickParseResult>('/api/schedule/quick-parse', { method: 'POST', body: JSON.stringify(req) }),

  // 目标幂等拆解提交（A11）
  decomposeApply: (goalId: string, body: DecomposeApplyRequest) =>
    api<DecomposeApplyResult>(`/api/schedule/goals/${encodeURIComponent(goalId)}/decompose-apply`, {
      method: 'POST',
      body: JSON.stringify(body),
    }),

  // 目标验收与风险（Q29–Q30）
  confirmGoalComplete: (id: string) =>
    api<Goal>(`/api/schedule/goals/${encodeURIComponent(id)}/confirm-complete`, { method: 'POST' }),
  goalRisks: () => api<{ risks: GoalRisk[] }>('/api/schedule/goals/risks').then((r) => r.risks || []),

  // 记忆中心与数据源分级授权（Q32–Q33）
  listMemoryEntries: () => api<{ entries: MemoryEntry[] }>('/api/schedule/memory/entries').then((r) => r.entries || []),
  createMemoryEntry: (body: Partial<MemoryEntry> & { content: string }) =>
    api<MemoryEntry>('/api/schedule/memory/entries', { method: 'POST', body: JSON.stringify(body) }),
  updateMemoryEntry: (id: string, body: Partial<MemoryEntry>) =>
    api<MemoryEntry>(`/api/schedule/memory/entries/${encodeURIComponent(id)}`, { method: 'PUT', body: JSON.stringify(body) }),
  deleteMemoryEntry: (id: string) =>
    api<{ deleted: boolean }>(`/api/schedule/memory/entries/${encodeURIComponent(id)}`, { method: 'DELETE' }),
  getSourceGrants: () => api<{ grants: SourceGrant[] }>('/api/schedule/grants').then((r) => r.grants || []),
  saveSourceGrants: (grants: SourceGrant[]) =>
    api<{ grants: SourceGrant[] }>('/api/schedule/grants', { method: 'PUT', body: JSON.stringify({ grants }) }).then((r) => r.grants || []),
  revokeSourceGrant: (source: string) =>
    api<{ source: string; revoked: boolean; removed_memory: number; removed_digests: number; note: string }>(
      `/api/schedule/grants/${encodeURIComponent(source)}/revoke`,
      { method: 'POST' },
    ),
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
