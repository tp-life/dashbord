import { useCallback, useEffect, useSyncExternalStore } from 'react'
import { api } from '../../api'
import { useLiveEvent } from '../../shell/live'
import { lunarLabel } from './lunar'
import { useScheduleSettings } from './settings'
import { holidayOf, setHolidayDays, type HolidayDay } from './workdays'

export interface HolidayInfo {
  days: Record<string, HolidayDay>
  /** Years whose arrangement is known. */
  years: number[]
  /** When updates were last looked for. */
  checked_at?: string
}

let info: HolidayInfo | null = null
let pending: Promise<void> | null = null
const listeners = new Set<() => void>()

function set(next: HolidayInfo) {
  info = next
  setHolidayDays(next.days)
  listeners.forEach((fn) => fn())
}

const subscribe = (fn: () => void) => {
  listeners.add(fn)
  return () => void listeners.delete(fn)
}

const load = () =>
  (pending ??= api<HolidayInfo>('/api/schedule/holidays')
    .then(set, () => {})
    .finally(() => (pending = null)))

export async function refreshHolidays() {
  set(await api<HolidayInfo>('/api/schedule/holidays/refresh', { method: 'POST' }))
}

/** Holiday data, loaded once; re-renders when an update arrives. */
export function useHolidays(): HolidayInfo | null {
  const value = useSyncExternalStore(
    subscribe,
    useCallback(() => info, []),
  )
  useEffect(() => {
    if (!info) void load()
  }, [])
  useLiveEvent((m) => {
    if (m.type === 'holidays.changed' || m.type === 'reset') void load()
  })
  return value
}

export interface DayInfo {
  lunar: { text: string; festival: boolean } | null
  holiday?: HolidayDay
}

/** What to mark on calendar days, following the display settings. */
export function useDayInfo(): (d: Date) => DayInfo {
  const cfg = useScheduleSettings()
  useHolidays()
  return (d) => ({ lunar: cfg.show_lunar ? lunarLabel(d) : null, holiday: cfg.show_holidays ? holidayOf(d) : undefined })
}

/** 休 / 班 badge. */
export function HolidayBadge({ day }: { day?: HolidayDay }) {
  if (!day) return null
  return (
    <span
      title={day.off ? `${day.name}放假` : `${day.name}调休上班`}
      className={`shrink-0 rounded-sm px-1 text-[10.5px] font-medium leading-4 ${day.off ? 'bg-tone-error-soft text-tone-error' : 'bg-surface-strong text-body'}`}
    >
      {day.off ? '休' : '班'}
    </span>
  )
}

export function LunarText({ lunar }: { lunar: DayInfo['lunar'] }) {
  if (!lunar) return null
  return <span className={`truncate text-[11px] leading-4 ${lunar.festival ? 'font-medium text-tone-error' : 'text-muted'}`}>{lunar.text}</span>
}
