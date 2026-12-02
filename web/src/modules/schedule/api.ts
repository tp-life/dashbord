import { api } from '../../api'
import { openLink } from '../../shell/live'
import { openMarketDetail } from '../market/api'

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
  /** Set for project tasks / milestones (edited in 项目) and 行情 report / dividend dates. */
  source?: 'task' | 'milestone' | 'market'
  ref?: string
  project_name?: string
  done?: boolean
}

/** Project tasks and milestones open in the 项目 module instead of the event dialog. */
export function isExternal(o: Occurrence): boolean {
  return !!o.source
}

export function openExternal(o: Occurrence) {
  if (o.source === 'market') {
    if (o.ref) openMarketDetail(o.ref, { name: o.title.split(' ')[0] })
    return
  }
  openLink({ module: 'projects', tab: o.project_id, ref: `${o.source}:${o.ref}` })
}

/** Opens an occurrence: project items jump to 项目, plain events use the given dialog opener. */
export function openOccurrence(o: Occurrence, openEvent: (o: Occurrence) => void) {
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

export function reminderLabel(min: number, allDay = false): string {
  if (min < 0) return '不提醒'
  if (min === 0) return allDay ? '当天 0 点提醒' : '开始时提醒'
  if (min % 1440 === 0) return `提前 ${min / 1440} 天提醒`
  if (min % 60 === 0) return `提前 ${min / 60} 小时提醒`
  return `提前 ${min} 分钟提醒`
}

/** Asks for browser notification permission once (call from a user gesture). */
export function askNotificationPermission() {
  try {
    if ('Notification' in window && Notification.permission === 'default') void Notification.requestPermission()
  } catch {
    // ignore (insecure context, unsupported browser)
  }
}
