import { useCallback, useEffect, useSyncExternalStore } from 'react'
import { api, useLiveEvent } from './runtime'

/** Calendar preferences shared by all devices (synced with 全局偏好). */
export interface ScheduleSettings {
  /** Minute of the day at which all-day items remind. */
  all_day_remind_minute: number
  show_lunar: boolean
  show_holidays: boolean
}

let current: ScheduleSettings = { all_day_remind_minute: 540, show_lunar: true, show_holidays: true }
let loaded = false
const listeners = new Set<() => void>()

function set(next: ScheduleSettings) {
  loaded = true
  current = next
  listeners.forEach((fn) => fn())
}

const subscribe = (fn: () => void) => {
  listeners.add(fn)
  return () => void listeners.delete(fn)
}

const load = () => api<ScheduleSettings>('/api/schedule/settings').then(set, () => {})

/** Loads the settings once (callers outside React, e.g. the reminder_options capability). */
export function loadScheduleSettings(): Promise<void> {
  return loaded ? Promise.resolve() : load()
}

export async function saveScheduleSettings(patch: Partial<ScheduleSettings>) {
  set(await api<ScheduleSettings>('/api/schedule/settings', { method: 'PUT', body: JSON.stringify(patch) }))
}

/** Current settings; loads them once and follows changes made elsewhere. */
export function useScheduleSettings(): ScheduleSettings {
  const value = useSyncExternalStore(
    subscribe,
    useCallback(() => current, []),
  )
  useEffect(() => {
    if (!loaded) void load()
  }, [])
  useLiveEvent((m) => {
    if (m.type === 'preferences.changed' || m.type === 'reset') void load()
  })
  return value
}

/** "09:00" — when all-day items remind. Components showing it call useScheduleSettings to stay current. */
export function allDayRemindTime(): string {
  const m = current.all_day_remind_minute
  return `${String(Math.floor(m / 60)).padStart(2, '0')}:${String(m % 60).padStart(2, '0')}`
}
