import { useMemo, useState } from 'react'

const DAYS = 90
const WEEKDAYS = ['一', '', '三', '', '五', '', '日']

const level = (n: number) => (n === 0 ? 0 : n < 3 ? 1 : n < 6 ? 2 : n < 12 ? 3 : 4)
const LEVEL_TEXT = ['0', '1–2', '3–5', '6–11', '12+']

const keyOf = (d: Date) => `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, '0')}-${String(d.getDate()).padStart(2, '0')}`

/** Learning activity of the last 90 days: one column per week, Monday on top. */
export function ActivityHeatmap({ data }: { data: Record<string, number> }) {
  const [picked, setPicked] = useState('')
  const { weeks, total, active } = useMemo(() => {
    const today = new Date()
    const start = new Date(today.getFullYear(), today.getMonth(), today.getDate() - DAYS + 1)
    const lead = (start.getDay() + 6) % 7 // blank cells before the first day
    const cells: ({ key: string; month: number; day: number; n: number } | null)[] = Array.from({ length: lead }, () => null)
    for (let i = 0; i < DAYS; i++) {
      const d = new Date(start.getFullYear(), start.getMonth(), start.getDate() + i)
      cells.push({ key: keyOf(d), month: d.getMonth() + 1, day: d.getDate(), n: data[keyOf(d)] || 0 })
    }
    const weeks = []
    for (let i = 0; i < cells.length; i += 7) weeks.push(cells.slice(i, i + 7))
    const days = cells.filter((c) => c !== null)
    return { weeks, total: days.reduce((s, c) => s + c.n, 0), active: days.filter((c) => c.n > 0).length }
  }, [data])

  const shown = weeks.flat().find((c) => c?.key === picked)
  return (
    <div className="ui-heat">
      <div className="overflow-x-auto pb-1">
        <div className="flex w-max gap-[3px]" onPointerLeave={() => setPicked('')}>
          <div className="mr-1 grid grid-rows-[16px_repeat(7,14px)] gap-[3px] text-[11px] leading-[14px] text-muted" aria-hidden>
            <span />
            {WEEKDAYS.map((w, i) => (
              <span key={i}>{w}</span>
            ))}
          </div>
          {weeks.map((week, i) => {
            const first = week.find((c) => c && c.day <= 7) // the week a month starts in carries its name
            return (
              <div key={i} className="grid w-[14px] grid-rows-[16px_repeat(7,14px)] gap-[3px]">
                <span className="whitespace-nowrap text-[11px] leading-[14px] text-muted" aria-hidden>
                  {first && week.some((c) => c?.day === 1) ? `${first.month}月` : ''}
                </span>
                {week.map((c, j) =>
                  c ? (
                    <span
                      key={c.key}
                      role="img"
                      aria-label={`${c.key}：${c.n} 次`}
                      onPointerEnter={() => setPicked(c.key)}
                      onPointerDown={() => setPicked(c.key)}
                      className={`h-[14px] w-[14px] rounded-[3px] ${picked === c.key ? 'ring-2 ring-ink/60' : ''}`}
                      style={{ background: `var(--heat-${level(c.n)})` }}
                    />
                  ) : (
                    <span key={j} />
                  ),
                )}
              </div>
            )
          })}
        </div>
      </div>
      <div className="mt-3 flex flex-wrap items-center justify-between gap-2 text-[12px] text-muted">
        <span className="tabular-nums" aria-live="polite">
          {shown ? `${shown.month}月${shown.day}日：${shown.n ? `${shown.n} 次` : '没有记录'}` : `${active} 天有学习记录，共 ${total} 次`}
        </span>
        <span className="flex items-center gap-1.5">
          每天次数
          {LEVEL_TEXT.map((t, i) => (
            <span key={t} className="flex items-center gap-1">
              <span className="h-[10px] w-[10px] rounded-[2px]" style={{ background: `var(--heat-${i})` }} />
              {t}
            </span>
          ))}
        </span>
      </div>
    </div>
  )
}
