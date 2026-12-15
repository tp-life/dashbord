import { NO_REMINDER, todoApi, type ScheduleTodo, type TodoPatch } from './api'
import { addDays, fromInputs, startOfDay, toDateInput, toTimeInput } from './dates'

/** The fields a batch edit may change, as they are now: sending this back undoes the edit. */
export function todoSnapshot(t: ScheduleTodo): TodoPatch {
  return {
    id: t.id,
    due_at: t.due_at || null,
    all_day: t.all_day,
    remind_minutes: t.remind_minutes,
    priority: t.priority,
    list_id: t.list_id,
    repeat_days: t.repeat_days || [],
  }
}

/** Patch moving t to a day, keeping its time of day. A time that is already over becomes all-day. */
export function moveToDay(t: ScheduleTodo, day: Date, now = new Date()): TodoPatch {
  if (t.due_at && !t.all_day) {
    const at = fromInputs(toDateInput(day), toTimeInput(new Date(t.due_at)))!
    if (at > now) return { id: t.id, due_at: at.toISOString() }
  }
  const remind = t.remind_minutes > 0 && t.remind_minutes < 1440 ? NO_REMINDER : t.remind_minutes // minutes make no sense for a day
  return { id: t.id, due_at: startOfDay(day).toISOString(), all_day: true, remind_minutes: remind }
}

export const tomorrow = () => addDays(startOfDay(new Date()), 1)

/** Applies patches made from todos; returns how to undo them. */
export async function patchTodos(todos: ScheduleTodo[], patch: (t: ScheduleTodo) => TodoPatch): Promise<() => Promise<unknown>> {
  const before = todos.map(todoSnapshot)
  await todoApi.batchSet(todos.map(patch))
  return () => todoApi.batchSet(before)
}
