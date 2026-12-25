/*
 * 日程's frontend contract (docs/plans/service-registry-architecture.md Phase 3C): the capability IDs
 * other modules call instead of importing schedule's code, with their payload types. Types only:
 * other modules import it with `import type … from '@workbench-modules/schedule/contract'`.
 * `.v1` payloads only ever gain optional fields.
 */

export type ScheduleRepeat = 'none' | 'daily' | 'weekdays' | 'workdays' | 'weekly' | 'monthly' | 'yearly'

/** A calendar event as other modules see it (a subset of schedule's own event JSON). */
export interface ScheduleEventInfo {
  id: string
  title: string
  description: string
  /** Stored start / exclusive end (ISO). */
  start_at: string
  end_at: string
  all_day: boolean
  location: string
  repeat: ScheduleRepeat
  repeat_interval?: number
  repeat_days?: number[]
  note_id?: string
  project_id?: string
  /** Current or next occurrence of a repeating event (when schedule computed one). */
  start?: string
  end?: string
}

/** One occurrence on the calendar: an event, a todo, a project task or milestone, or an extension item. */
export interface ScheduleOccurrenceInfo {
  id: string
  /** 'event' | 'todo' | 'task' | 'milestone' | contributed sources. */
  source: string
  /** The todo / task ID behind a non-event occurrence. */
  ref?: string
  title: string
  start: string
  end: string
  all_day: boolean
  done?: boolean
  project_id?: string
}

/** A reminder choice (minutes before; -1 = none) with its label in words. */
export interface ReminderOption {
  minutes: number
  label: string
}

/** Fields an editor opened for a new event starts with. */
export interface NewEventDraft {
  title?: string
  description?: string
  start_at?: string
  end_at?: string
  all_day?: boolean
  note_id?: string
  project_id?: string
}

/** Frontend capabilities schedule provides (ctx.capabilities.call). */
export interface ScheduleFrontendCapabilities {
  /** One event by ID (null when it was deleted). */
  'schedule.get_event.v1': { req: { id: string }; res: ScheduleEventInfo | null }
  /** Occurrences of the next `days` days (default 60), earliest first. */
  'schedule.upcoming.v1': { req: { days?: number }; res: ScheduleOccurrenceInfo[] }
  /**
   * Creates an event from a natural-language phrase ("明天 15:00 评审会"), optionally linked to a note.
   * Rejects with a message when the phrase has no time or title, or names a past day.
   */
  'schedule.quick_create_event.v1': { req: { text: string; note_id?: string }; res: ScheduleEventInfo }
  /** Opens schedule's event editor for an event (event_id) or a new one (draft). */
  'schedule.open_event_editor.v1': { req: { event_id?: string; draft?: NewEventDraft }; res: { saved: boolean } }
  /** Opens what an occurrence stands for: the event editor, the todo editor, or the item's own page. */
  'schedule.open_occurrence.v1': { req: { occurrence: ScheduleOccurrenceInfo }; res: { saved: boolean } }
  /** Opens schedule's todo editor. */
  'schedule.open_todo_editor.v1': { req: { todo_id: string }; res: { saved: boolean } }
  /** Opens the dialog turning a personal todo into a project task. */
  'schedule.promote_todo.v1': { req: { todo_id: string }; res: { promoted: boolean } }
  /** The reminder choices for timed and all-day items, labelled with schedule's settings (e.g. 当天 · 09:00). */
  'schedule.reminder_options.v1': { req: Record<string, never>; res: { timed: ReminderOption[]; all_day: ReminderOption[] } }
}

export type ScheduleFrontendCapabilityId = keyof ScheduleFrontendCapabilities
