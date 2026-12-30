// 学习模块内部的规划协议。浏览器加密保留最近一次已采纳的日计划与待交停点，正式进度以服务端确认的不可变事件为准。
import type { RecordRef } from './GoalRecords'
import { api } from './runtime'

/** 规划日使用显式时区，跨设备切换不跟随浏览器隐式移动日期。 */
export type Day = { date: string; zone: string }
/** 任务来源只携带稳定引用与采纳时的简短说明，打开题目时仍由训练入口解析。 */
export type Task = {
  id: string; kind: 'route' | 'recall' | 'problem' | 'review' | 'cards' | 'manual'
  goal?: string; ref: string; title: string; source?: string; minutes: number; reason: string; locked: boolean
}
/** 目标分配是当日授权，不修改目标原本的投入预算。 */
export type Allocation = { priority: number; weight: number; auto: boolean }
/** 计划省略调度配置时沿用半自动。 */
export type Dispatch = { mode: 'manual' | 'assist' | 'auto'; goals?: Record<string, Allocation> }
/** 父版本随计划提交，用来检测预览期间到达的远端调整。 */
export type Plan = { dispatch?: Dispatch; parent?: string; budget: number; reason: string; items: Task[]; allow_over: boolean }
/** 引导、目标编辑和日计划共用同一组专注类型。启用后端校验，缺省或旧目标沿用自由专注。 */
export const focusNames = { free: '自由专注', pomodoro: '番茄钟', timed: '限时训练', deep: '深度学习' }
/** 开始时刻由服务端决定，倒计时无法通过本地暂停延长。 */
export type Focus = { task: Task; mode: 'free' | 'pomodoro' | 'timed' | 'deep'; work: number; rest: number; started: number }
/** 专注定位只保存稳定资料号与已核对的修订。媒体第零毫秒在服务端序列化时可省略。 */
export type FocusBookmark = { material: string; revision: string } & (
  { line: number; version?: never; at_ms?: never } | { version: string; at_ms?: number; line?: never }
)
/** 只读区间来自受保护的今日视图，用于合并本机未确认停点。旧缓存不要求具有此字段。 */
export type SessionClock = { work: [number, number][]; counted: [number, number][]; visible: [number, number][] }
/** 同一任务可能有多处停点，保留独立会话号。 */
export type Session = Focus & {
  // 两端仅比较已确认的专注事件。普通请求和旧版副本没有该投影，不能推断另一端是否收到。
  resume_version?: string; previous_bookmarks?: FocusBookmark[]
  bookmark?: FocusBookmark; clock?: SessionClock; ink?: InkStroke[]; visible_seconds?: number; id: string; day: Day; note: string; notes?: string[]; done: boolean; seconds: number; break: number }
/** 笔划用停点操作号标识。固定坐标使不同尺寸的平板和桌面可以共用同一组数据。 */
export type InkStroke = { id: string; xy: number[] }
/** 时间段是半开区间，按服务端时间轴提交整数秒。 */
export type Span = { from: number; to: number; rest: boolean }
/** 操作号绑定一次保存的全部内容，网络重发时原样使用。 */
export type Change = { id: string; day: Day } & (
  { plan: Plan } | { focus: Focus } | { point: { session: string; bookmark?: FocusBookmark; spans: Span[]; visible?: Span; ink?: number[]; erase?: string; note?: string; done: boolean } }
)
/** 后端已将当天完成和跨日未完成的会话投影到当前视图。 */
export type StudyData = {
  records?: Record<string, RecordRef>
  // 仅用于解释本次空建议。离线副本或旧服务可以缺省，不能作为权限或评分依据。
  empty_source?: 'review_pending' | 'paused' | 'no_catalog' | 'paid_only' | 'unavailable' | 'empty'
  action: { kind: 'compare' | 'resume' | 'start' | 'return' | 'review' | 'begin' | 'summary' | 'choose'; previous?: string; review?: number; remaining?: number }
  now: number; end: number; calendar: boolean
  goals: { id: string; title: string; version?: string; minutes: number; done: number; total: number; focus_mode?: Focus['mode'] | '' }[]
  agenda: {
    day: Day; plan: Plan | null; version: string; history: { id: string; plan: Plan }[]
    sessions: Session[]; done: Record<string, boolean>; started: Record<string, boolean>; task_seconds: Record<string, number>
    seconds: number; break: number; merged: boolean
  }
  proposal: { plan: Plan; deferred: (Task & { can_add: boolean })[]; cost: number }
}

/** saveStudy 接收单次变更 change 和可选原工作区标识 scope，返回带权威开始时间的事件。网络或版本冲突交给发起方保留原稿。 */
export function saveStudy(change: Change, scope?: string): Promise<Change> {
  return api<Change>('/api/practice/study-day', { method: 'POST', timeoutMs: 12000, body: JSON.stringify(change),
    headers: scope ? { 'X-Practice-Scope': scope } : undefined })
}

/** clockText 接收非负秒数，返回可读的分钟和秒。计时刚结束时容忍小于零的时钟误差，无异常。 */
export function clockText(seconds: number): string {
  const value = Math.max(0, Math.floor(seconds))
  return String(Math.floor(value / 60)).padStart(2, '0') + ':' + String(value % 60).padStart(2, '0')
}
