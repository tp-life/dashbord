import { useCapabilityAvailable } from '@workbench/shell'
import type { Repeat } from '@workbench/ui/datetime'
import { getNotesContext } from './runtime'

/*
 * Notes' link to 日程: events in note chips, the "@" menu and 转为日程 go through schedule's
 * frontend capabilities, never importing schedule's package or contract types. With schedule off
 * or missing the calls reject and the event entry points are hidden (useScheduleLinked); existing
 * chips keep their stored label.
 */

export interface NewEventDraft {
  title?: string
  start_at?: string
  end_at?: string
  all_day?: boolean
  note_id?: string
}

export interface ScheduleEventInfo {
  id: string
  title: string
  start_at: string
  end_at: string
  start?: string
  end?: string
  all_day: boolean
  repeat: Repeat
  repeat_interval?: number
  repeat_days?: number[]
  location?: string
  description?: string
}

export interface ScheduleOccurrenceInfo {
  id: string
  title: string
  start: string
  end: string
  all_day: boolean
  repeat?: Repeat
}

interface ScheduleCaps {
  'schedule.get_event.v1': { req: { id: string }; res: ScheduleEventInfo | null }
  'schedule.upcoming.v1': { req: { days?: number }; res: ScheduleOccurrenceInfo[] }
  'schedule.quick_create_event.v1': { req: { text: string; note_id?: string }; res: ScheduleEventInfo }
  'schedule.open_event_editor.v1': {
    req: { event_id?: string; draft?: NewEventDraft }
    res: { saved: boolean }
  }
}

function call<K extends keyof ScheduleCaps>(id: K, req: ScheduleCaps[K]['req']): Promise<ScheduleCaps[K]['res']> {
  const ctx = getNotesContext()
  if (!ctx) return Promise.reject(new Error('日程未开启'))
  return ctx.capabilities.call<ScheduleCaps[K]['req'], ScheduleCaps[K]['res']>(id, req)
}

export const scheduleLink = {
  getEvent: (id: string) => call('schedule.get_event.v1', { id }),
  upcoming: (days = 60) => call('schedule.upcoming.v1', { days }),
  /** Creates an event from a phrase ("明天 15:00 评审会") linked to the note. */
  quickCreate: (text: string, noteId: string) => call('schedule.quick_create_event.v1', { text, note_id: noteId }),
  openEditor: (eventId: string) => call('schedule.open_event_editor.v1', { event_id: eventId }),
  /** Opens the editor for a new event (e.g. on a date chip's day). */
  openNew: (draft: NewEventDraft) => call('schedule.open_event_editor.v1', { draft }),
}

/** Whether 日程 is there to create and show events (its capabilities are available). */
export function useScheduleLinked(): boolean {
  return useCapabilityAvailable('schedule.quick_create_event.v1')
}

/** The same, outside React (when a menu is built). */
export function scheduleLinked(): boolean {
  return !!getNotesContext()?.capabilities.isAvailable('schedule.quick_create_event.v1')
}
