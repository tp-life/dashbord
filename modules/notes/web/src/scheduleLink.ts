import { useCapabilityAvailable } from '@workbench/shell'
import type { NewEventDraft, ScheduleFrontendCapabilities as Caps, ScheduleEventInfo, ScheduleOccurrenceInfo } from '@workbench-modules/schedule/contract'
import { getNotesContext } from './runtime'

/*
 * Notes' link to 日程 (Phase 3C): events in note chips, the "@" menu and 转为日程 go through schedule's
 * frontend capabilities, never its code. With schedule off or missing the calls reject and the event
 * entry points are hidden (useScheduleLinked); existing chips keep their stored label.
 */

export type { ScheduleEventInfo, ScheduleOccurrenceInfo }

function call<K extends keyof Caps>(id: K, req: Caps[K]['req']): Promise<Caps[K]['res']> {
  const ctx = getNotesContext()
  if (!ctx) return Promise.reject(new Error('日程未开启'))
  return ctx.capabilities.call<Caps[K]['req'], Caps[K]['res']>(id, req)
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
