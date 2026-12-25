import { useEffect, useState } from 'react'
import { useCapabilityAvailable } from '@workbench/shell'
import type { ReminderOption, ScheduleFrontendCapabilities } from '@workbench-modules/schedule/contract'
import { NO_REMINDER } from './api'
import { getProjectsContext } from './setup'
import { useLiveEvent } from './runtime'

/*
 * Reminder choices for task and milestone due dates. 日程 sends the reminders and labels all-day ones
 * with its configured time (schedule.reminder_options.v1); without it the same minutes show plain labels.
 */

type Options = { timed: ReminderOption[]; all_day: ReminderOption[] }

const TIMED = [NO_REMINDER, 0, 5, 10, 15, 30, 60, 120, 1440]
const ALL_DAY = [NO_REMINDER, 0, 1440, 2880, 10080]

function plainLabel(min: number, allDay: boolean): string {
  if (min < 0) return '不提醒'
  if (allDay && min % 1440 === 0) return min ? `提前 ${min / 1440} 天` : '当天'
  if (min === 0) return '开始时'
  if (min % 1440 === 0) return `提前 ${min / 1440} 天`
  if (min % 60 === 0) return `提前 ${min / 60} 小时`
  return `提前 ${min} 分钟`
}

const FALLBACK: Options = {
  timed: TIMED.map((m) => ({ minutes: m, label: plainLabel(m, false) })),
  all_day: ALL_DAY.map((m) => ({ minutes: m, label: plainLabel(m, true) })),
}

let cached: Options | null = null

/** The reminder choices, labelled by 日程 when it is on. */
export function useReminderOptions(): Options {
  const available = useCapabilityAvailable('schedule.reminder_options.v1')
  const [opts, setOpts] = useState<Options>(() => cached || FALLBACK)
  const [seq, setSeq] = useState(0)
  useEffect(() => {
    const ctx = getProjectsContext()
    if (!available || !ctx) {
      setOpts(FALLBACK)
      return
    }
    type C = ScheduleFrontendCapabilities['schedule.reminder_options.v1']
    let alive = true
    ctx.capabilities.call<C['req'], C['res']>('schedule.reminder_options.v1', {}).then(
      (r) => {
        cached = r
        if (alive) setOpts(r)
      },
      () => alive && setOpts(FALLBACK),
    )
    return () => {
      alive = false
    }
  }, [available, seq])
  useLiveEvent((m) => {
    if (m.type === 'preferences.changed' || m.type === 'reset') setSeq((n) => n + 1)
  })
  return opts
}
