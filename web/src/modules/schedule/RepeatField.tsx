import { Field } from '../../ui/forms'
import { REPEAT_LABEL, type Repeat } from './api'
import { fromInputs } from './dates'
import { useHolidays } from './holidays'

/** Repeat part of the event and todo forms. */
export interface RepeatForm {
  repeat: Repeat
  interval: number
  /** Weekly: ISO weekdays (1 = Monday); empty = the start's weekday. */
  days: number[]
  until: string
}

const UNIT: Partial<Record<Repeat, string>> = { daily: '天', weekly: '周', monthly: '个月', yearly: '年' }
const DAY_NAMES = ['一', '二', '三', '四', '五', '六', '日']

export function isoWeekday(d: Date): number {
  return ((d.getDay() + 6) % 7) + 1
}

/** Selected weekdays after the start moved from one date to another: its own weekday moves along. */
export function shiftDays(days: number[], from: Date | null, to: Date | null): number[] {
  if (!days.length || !from || !to) return days
  const a = isoWeekday(from)
  const b = isoWeekday(to)
  if (a === b || !days.includes(a)) return days
  return [...new Set(days.map((d) => (d === a ? b : d)))].sort((x, y) => x - y)
}

export function RepeatSelect({ value, onChange }: { value: RepeatForm; onChange: (patch: Partial<RepeatForm>) => void }) {
  return (
    <Field label="重复">
      <select value={value.repeat} onChange={(e) => onChange({ repeat: e.target.value as Repeat, interval: 1, days: [] })} className="ui-select">
        {(Object.keys(REPEAT_LABEL) as Repeat[]).map((r) => (
          <option key={r} value={r}>
            {REPEAT_LABEL[r]}
          </option>
        ))}
      </select>
    </Field>
  )
}

/** Explains the legal-workday rule and names the years it knows. */
function WorkdaysHint() {
  const years = useHolidays()?.years
  return (
    <p className="text-[12px] leading-relaxed text-muted">
      法定节假日跳过，调休上班的周末照常。{!!years?.length && `已有 ${years[0]}–${years[years.length - 1]} 年的放假安排，其他年份按周一至周五计算。`}
    </p>
  )
}

/** Interval, weekdays and end date; renders nothing when the item does not repeat. */
export function RepeatDetails({ value, start, untilHint, onChange }: { value: RepeatForm; start: string; untilHint: string; onChange: (patch: Partial<RepeatForm>) => void }) {
  if (value.repeat === 'none') return null
  const unit = UNIT[value.repeat]
  const startDay = fromInputs(start)
  const own = startDay ? isoWeekday(startDay) : 1
  const days = value.days.length ? value.days : [own]
  const toggleDay = (d: number) => {
    const next = days.includes(d) ? days.filter((x) => x !== d) : [...days, d].sort((a, b) => a - b)
    if (next.length) onChange({ days: next.length === 1 && next[0] === own ? [] : next })
  }
  return (
    <div className="space-y-3">
      {value.repeat === 'workdays' && <WorkdaysHint />}
      {unit && (
        <div className="flex flex-wrap items-center gap-x-4 gap-y-2.5">
          <label className="flex items-center gap-2 text-[13px] text-ink">
            每
            <input
              type="number"
              min={1}
              max={99}
              value={value.interval || ''}
              onChange={(e) => onChange({ interval: Math.min(99, Math.max(0, Math.floor(+e.target.value) || 0)) })}
              onBlur={() => !value.interval && onChange({ interval: 1 })}
              className="ui-input w-16 text-center"
              aria-label="重复间隔"
            />
            {unit}一次
          </label>
          {value.repeat === 'weekly' && (
            <div className="flex gap-1" role="group" aria-label="在星期几重复">
              {DAY_NAMES.map((n, i) => {
                const on = days.includes(i + 1)
                return (
                  <button
                    key={n}
                    type="button"
                    aria-pressed={on}
                    aria-label={`周${n}`}
                    onClick={() => toggleDay(i + 1)}
                    className={`h-8 w-8 rounded-full border text-[12.5px] ${on ? 'border-transparent bg-primary text-on-primary' : 'border-hairline text-muted hover:text-ink'}`}
                  >
                    {n}
                  </button>
                )
              })}
            </div>
          )}
        </div>
      )}
      <Field label="重复截止（可选）" hint={untilHint}>
        <input type="date" value={value.until} min={start} onChange={(e) => onChange({ until: e.target.value })} className="ui-input w-full sm:w-48" />
      </Field>
    </div>
  )
}
