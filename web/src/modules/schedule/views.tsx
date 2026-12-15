import { useEffect, useLayoutEffect, useMemo, useRef, useState, type PointerEvent as ReactPointerEvent } from 'react'
import { Bell, CalendarDays, CandlestickChart, CheckCircle2, CheckSquare, Circle, FileText, Flag, MapPin, Puzzle, Repeat2 } from 'lucide-react'
import { Dialog } from '../../ui/forms'
import { EmptyState } from '../../ui/kit'
import { projectColor } from '../projects/visual'
import { openNote } from '../notes/api'
import { repeatText, type Occurrence } from './api'
import { addDays, addMinutes, fmtDay, fmtTime, sameDay, startOfDay, startOfMonth, startOfWeek, toDateInput, fromInputs, WEEKDAY, isPastDay } from './dates'
import { useDrag } from './drag'
import { HolidayBadge, LunarText, useDayInfo } from './holidays'

export interface ViewProps {
  anchor: Date
  items: Occurrence[]
  onOpen: (o: Occurrence) => void
  /** 'time': at that exact time; 'day': on that day at the default time; 'allDay': an all-day event. */
  onCreateAt: (start: Date, kind: 'time' | 'day' | 'allDay', end?: Date) => void
  /** An item was dragged to a new time; unset = the view is read-only. */
  onMove?: (o: Occurrence, start: Date, end: Date) => void
  onToggleTodo?: (o: Occurrence) => void
}

const occStart = (o: Occurrence) => new Date(o.start)
const occEnd = (o: Occurrence) => new Date(o.end)

/** Only events and open personal todos can be dragged; the rest is edited in its own module. */
const canDrag = (o: Occurrence) => !o.source || (o.source === 'todo' && !o.done)

/** o moved by whole days, keeping its wall-clock times. */
function movedDays(o: Occurrence, days: number): [Date, Date] {
  return [addDays(occStart(o), days), addDays(occEnd(o), days)]
}

const dayDiff = (a: Date, b: Date) => Math.round((startOfDay(b).getTime() - startOfDay(a).getTime()) / 86400000)

interface DayDrag {
  o: Occurrence
  /** Where it was grabbed and where it hovers ("2006-01-02"). */
  from: string
  to: string
  x: number
  y: number
}

/** Dragging chips between day cells (elements with data-day): month view and the all-day row. */
function useDayDrag(onMove: ViewProps['onMove']) {
  const [drag, start] = useDrag<DayDrag>()
  const dayAt = (x: number, y: number) =>
    document
      .elementsFromPoint(x, y)
      .map((el) => (el as HTMLElement).closest<HTMLElement>('[data-day]')?.dataset.day)
      .find(Boolean)
  const begin = (e: ReactPointerEvent, o: Occurrence) => {
    if (!onMove || !canDrag(o)) return
    const from = dayAt(e.clientX, e.clientY)
    if (!from) return
    let to = from
    start(
      e,
      (x, y) => {
        to = dayAt(x, y) || to
        return { o, from, to, x, y }
      },
      (d) => {
        const days = dayDiff(fromInputs(d.from)!, fromInputs(d.to)!)
        if (days) onMove(d.o, ...movedDays(d.o, days))
      },
    )
  }
  const ghost = drag && (
    <div
      className={`pointer-events-none fixed z-50 max-w-48 truncate rounded-sm px-2 text-[12px] leading-6 shadow-md ${KIND_COLOR[kindOf(drag.o)].soft} ${KIND_COLOR[kindOf(drag.o)].ink}`}
      style={{ left: drag.x + 10, top: drag.y + 8 }}
    >
      {drag.o.title}
    </div>
  )
  return { drag, begin, ghost }
}

/** Occurrences touching the local day d. */
function onDay(items: Occurrence[], d: Date): Occurrence[] {
  const s = startOfDay(d).getTime()
  const e = addDays(startOfDay(d), 1).getTime()
  return items.filter((o) => {
    const a = occStart(o).getTime()
    const b = occEnd(o).getTime()
    return a < e && (b > s || (b === a && a >= s))
  })
}

/**
 * Highlight colour by kind: plain events blue, project tasks violet, milestones orange, 行情 dates teal.
 * `soft` fills chips / blocks, `ink` is text on it, `solid` marks dots, edges and icons.
 */
export const KIND_COLOR = {
  event: {
    soft: 'bg-[var(--cal-event-soft)]',
    ink: 'text-[var(--cal-event-ink)]',
    solid: 'bg-[var(--cal-event-solid)]',
    edge: 'border-[var(--cal-event-solid)]',
    icon: 'text-[var(--cal-event-solid)]',
  },
  todo: {
    soft: 'bg-[var(--cal-todo-soft)]',
    ink: 'text-[var(--cal-todo-ink)]',
    solid: 'bg-[var(--cal-todo-solid)]',
    edge: 'border-[var(--cal-todo-solid)]',
    icon: 'text-[var(--cal-todo-solid)]',
  },
  task: {
    soft: 'bg-[var(--cal-task-soft)]',
    ink: 'text-[var(--cal-task-ink)]',
    solid: 'bg-[var(--cal-task-solid)]',
    edge: 'border-[var(--cal-task-solid)]',
    icon: 'text-[var(--cal-task-solid)]',
  },
  milestone: {
    soft: 'bg-[var(--cal-milestone-soft)]',
    ink: 'text-[var(--cal-milestone-ink)]',
    solid: 'bg-[var(--cal-milestone-solid)]',
    edge: 'border-[var(--cal-milestone-solid)]',
    icon: 'text-[var(--cal-milestone-solid)]',
  },
  market: {
    soft: 'bg-[var(--cal-market-soft)]',
    ink: 'text-[var(--cal-market-ink)]',
    solid: 'bg-[var(--cal-market-solid)]',
    edge: 'border-[var(--cal-market-solid)]',
    icon: 'text-[var(--cal-market-solid)]',
  },
  plugin: {
    soft: 'bg-primary-soft',
    ink: 'text-primary-ink',
    solid: 'bg-primary',
    edge: 'border-primary',
    icon: 'text-primary',
  },
}
export const KIND_LABEL = { event: '日程', todo: '待办', task: '任务', milestone: '里程碑', market: '行情', plugin: '插件' }
export function kindOf(o: Pick<Occurrence, 'source'>): keyof typeof KIND_COLOR {
  return o.source || 'event'
}

/** Task / milestone / todo marker for items on the calendar. */
export function SourceIcon({ o }: { o: Occurrence }) {
  if (o.source === 'todo') {
    return o.done ? (
      <CheckCircle2 className={`h-3 w-3 shrink-0 ${KIND_COLOR.todo.icon}`} aria-label="已完成待办" />
    ) : (
      <Circle className={`h-3 w-3 shrink-0 ${KIND_COLOR.todo.icon}`} aria-label="待办" />
    )
  }
  if (o.source === 'task') return <CheckSquare className={`h-3 w-3 shrink-0 ${KIND_COLOR.task.icon}`} aria-label="任务" />
  if (o.source === 'milestone') return <Flag className={`h-3 w-3 shrink-0 ${KIND_COLOR.milestone.icon}`} aria-label="里程碑" />
  if (o.source === 'market') return <CandlestickChart className={`h-3 w-3 shrink-0 ${KIND_COLOR.market.icon}`} aria-label="行情" />
  if (o.source === 'plugin') return <Puzzle className={`h-3 w-3 shrink-0 ${KIND_COLOR.plugin.icon}`} aria-label="插件" />
  return null
}

/** Project name chip in the project's identity colour. */
export function ProjectChip({ id, name }: { id?: string; name: string }) {
  const c = projectColor(id || name)
  return (
    <span className="shrink-0 rounded-sm px-1.5 text-[11px] font-medium" style={{ background: c.bg, color: c.fg }}>
      {name}
    </span>
  )
}

function EventChip({
  o,
  onOpen,
  onToggleTodo,
  compact,
  onGrab,
  dragged,
}: {
  o: Occurrence
  onOpen: () => void
  onToggleTodo?: (o: Occurrence) => void
  compact?: boolean
  onGrab?: (e: ReactPointerEvent, o: Occurrence) => void
  dragged?: boolean
}) {
  const past = occEnd(o) < new Date()
  const k = KIND_COLOR[kindOf(o)]
  return (
    <div
      role="button"
      tabIndex={0}
      onPointerDown={(e) => onGrab?.(e, o)}
      onClick={(e) => {
        e.stopPropagation()
        onOpen()
      }}
      onKeyDown={(e) => {
        if (e.key === 'Enter') {
          e.stopPropagation()
          onOpen()
        }
      }}
      title={`${o.title}${o.all_day ? '' : ' · ' + fmtTime(occStart(o))}${o.location ? ' · ' + o.location : ''}`}
      className={`flex w-full min-w-0 cursor-pointer items-center gap-1.5 rounded-sm px-1.5 text-left text-[12px] leading-5 ${
        o.all_day ? `${k.soft} ${k.ink} font-medium hover:brightness-[0.97]` : 'text-body hover:bg-surface-strong'
      } ${dragged ? 'opacity-40' : past ? 'opacity-55' : ''}`}
    >
      {!o.all_day && o.source !== 'todo' && <span className={`h-1.5 w-1.5 shrink-0 rounded-full ${k.solid}`} />}
      {!o.all_day && !compact && <span className="shrink-0 font-mono text-[11px] tabular-nums text-muted">{fmtTime(occStart(o))}</span>}
      {o.source === 'todo' && onToggleTodo ? (
        <button
          type="button"
          onClick={(e) => {
            e.stopPropagation()
            onToggleTodo(o)
          }}
          className="shrink-0 rounded-full p-0.5 hover:bg-black/10 dark:hover:bg-white/10"
          title={o.done ? '取消完成' : '勾选完成'}
          aria-label={o.done ? '取消完成' : '勾选完成'}
        >
          <SourceIcon o={o} />
        </button>
      ) : (
        <SourceIcon o={o} />
      )}
      <span className={`truncate ${o.done ? 'line-through opacity-70' : ''}`}>{o.title}</span>
    </div>
  )
}

// ---------------------------------------------------------------- month

export function MonthView({ anchor, items, onOpen, onCreateAt, onToggleTodo, onMove }: ViewProps) {
  const { drag, begin, ghost } = useDayDrag(onMove)
  const dayInfo = useDayInfo()
  const first = startOfWeek(startOfMonth(anchor))
  const days = Array.from({ length: 42 }, (_, i) => addDays(first, i))
  const today = new Date()
  const [dayOpen, setDayOpen] = useState<Date | null>(null)
  return (
    <div className="ui-card overflow-x-auto">
      <div className="min-w-[640px]">
      <div className="grid grid-cols-7 border-b border-hairline bg-surface text-center text-[12px] text-muted">
        {[1, 2, 3, 4, 5, 6, 0].map((d) => (
          <div key={d} className={`py-2 ${d === 0 || d === 6 ? 'text-[var(--cal-weekend-text)]' : ''}`}>
            周{WEEKDAY[d]}
          </div>
        ))}
      </div>
      <div className="grid grid-cols-7">
        {days.map((d, i) => {
          const list = onDay(items, d)
          const inMonth = d.getMonth() === anchor.getMonth()
          const isToday = sameDay(d, today)
          const { lunar, holiday } = dayInfo(d)
          return (
            <div
              key={i}
              data-day={toDateInput(d)}
              role="button"
              tabIndex={-1}
              onClick={() => onCreateAt(d, 'day')}
              className={`group min-h-[112px] cursor-pointer border-hairline-soft p-1 ${i % 7 ? 'border-l' : ''} ${i >= 7 ? 'border-t' : ''} ${
                isToday ? 'bg-primary-soft/60 shadow-[inset_0_2px_0_var(--color-primary)]' : !inMonth ? 'bg-surface/60' : i % 7 >= 5 ? 'bg-[var(--cal-weekend-bg)]' : ''
              } ${drag ? (drag.to === toDateInput(d) ? 'ring-2 ring-inset ring-primary' : '') : 'hover:bg-surface'}`}
            >
              <div className={`mb-0.5 flex items-center gap-1 px-1 ${inMonth ? '' : 'opacity-60'}`}>
                <span
                  className={`inline-flex h-6 min-w-6 items-center justify-center rounded-full px-1 font-mono text-[12px] tabular-nums ${
                    isToday ? 'bg-primary font-semibold text-on-primary' : inMonth ? 'text-ink' : 'text-muted-soft'
                  }`}
                >
                  {d.getDate()}
                </span>
                <LunarText lunar={lunar} />
                <HolidayBadge day={holiday} />
                {!isPastDay(d) && <span className="ml-auto text-[11px] text-muted-soft opacity-0 group-hover:opacity-100">＋</span>}
              </div>
              <div className="space-y-px">
                {list.slice(0, 3).map((o) => (
                  <EventChip key={o.id + o.start} o={o} onOpen={() => onOpen(o)} onToggleTodo={onToggleTodo} onGrab={begin} dragged={drag?.o === o} />
                ))}
                {list.length > 3 && (
                  <button
                    type="button"
                    onClick={(e) => {
                      e.stopPropagation()
                      setDayOpen(d)
                    }}
                    className="w-full rounded-sm px-1.5 text-left text-[11px] text-muted hover:bg-surface-strong hover:text-ink"
                  >
                    还有 {list.length - 3} 项
                  </button>
                )}
              </div>
            </div>
          )
        })}
      </div>
      </div>
      {ghost}
      {dayOpen && (
        <Dialog title={fmtDay(dayOpen)} description={`共 ${onDay(items, dayOpen).length} 项`} onClose={() => setDayOpen(null)}>
          <div className="-mx-2">
            {onDay(items, dayOpen).map((o) => (
              <OccurrenceRow
                key={o.id + o.start}
                o={o}
                onOpen={() => {
                  setDayOpen(null)
                  onOpen(o)
                }}
                onToggleTodo={onToggleTodo}
              />
            ))}
          </div>
        </Dialog>
      )}
    </div>
  )
}

// ---------------------------------------------------------------- week

const HOUR_PX = 44
const SNAP = 15

/** A time range being dragged in the week grid; o is unset while selecting a new event. */
interface TimeDrag {
  o?: Occurrence
  start: Date
  end: Date
}

interface Placed {
  o: Occurrence
  top: number
  height: number
  col: number
  cols: number
}

/** Lays out the timed occurrences of one day in side-by-side columns where they overlap. */
function layoutDay(list: Occurrence[], day: Date): Placed[] {
  const s = startOfDay(day).getTime()
  const e = addDays(startOfDay(day), 1).getTime()
  const rows = list
    .map((o) => {
      const a = Math.max(occStart(o).getTime(), s)
      const b = Math.min(Math.max(occEnd(o).getTime(), occStart(o).getTime() + 20 * 60000), e)
      return { o, a, b }
    })
    .sort((x, y) => x.a - y.a || y.b - x.b)
  const out: Placed[] = []
  let cluster: { a: number; b: number; col: number; o: Occurrence }[] = []
  let clusterEnd = 0
  const flush = () => {
    const cols = Math.max(1, ...cluster.map((c) => c.col + 1))
    for (const c of cluster) {
      out.push({ o: c.o, top: ((c.a - s) / 3600000) * HOUR_PX, height: Math.max(((c.b - c.a) / 3600000) * HOUR_PX, 18), col: c.col, cols })
    }
    cluster = []
  }
  for (const r of rows) {
    if (cluster.length && r.a >= clusterEnd) flush()
    const used = new Set(cluster.filter((c) => c.b > r.a).map((c) => c.col))
    let col = 0
    while (used.has(col)) col++
    cluster.push({ ...r, col })
    clusterEnd = Math.max(clusterEnd, r.b)
  }
  if (cluster.length) flush()
  return out
}

/** The dragged range as drawn in the column of one day. */
function DragGhost({ drag, day }: { drag: TimeDrag; day: Date }) {
  const a = Math.max(drag.start.getTime(), day.getTime())
  const b = Math.min(Math.max(drag.end.getTime(), drag.start.getTime() + 20 * 60000), addDays(day, 1).getTime())
  if (a >= b) return null
  const k = KIND_COLOR[drag.o ? kindOf(drag.o) : 'event']
  return (
    <div
      className={`pointer-events-none absolute inset-x-0.5 z-30 overflow-hidden rounded-[5px] border-2 ${k.edge} ${k.soft} ${k.ink} px-1.5 text-[12px] leading-[1.35] shadow-md`}
      style={{ top: ((a - day.getTime()) / 3600000) * HOUR_PX, height: Math.max(((b - a) / 3600000) * HOUR_PX, 18) }}
    >
      <div className="truncate font-mono text-[11px] tabular-nums">
        {fmtTime(drag.start)}
        {drag.o?.source !== 'todo' && `–${fmtTime(drag.end)}`}
      </div>
      {drag.o && <div className="truncate font-medium">{drag.o.title}</div>}
    </div>
  )
}

export function WeekView({ anchor, items, onOpen, onCreateAt, onToggleTodo, onMove }: ViewProps) {
  const first = startOfWeek(anchor)
  const days = Array.from({ length: 7 }, (_, i) => addDays(first, i))
  const { drag: dayDrag, begin: beginDay, ghost } = useDayDrag(onMove)
  const [drag, startDrag] = useDrag<TimeDrag>()
  const dayInfo = useDayInfo()
  const grid = useRef<HTMLDivElement | null>(null)

  /** Day column and minute of the day under the pointer. */
  const locate = (x: number, y: number): { day: number; min: number } => {
    const cols = [...(grid.current?.querySelectorAll<HTMLElement>('[data-col]') || [])].map((c) => c.getBoundingClientRect())
    let day = cols.findIndex((r) => x < r.right)
    if (day < 0) day = 6
    return { day, min: Math.min(1440, Math.max(0, ((y - cols[0].top) / HOUR_PX) * 60)) }
  }
  const at = (day: number, min: number) => new Date(days[day].getFullYear(), days[day].getMonth(), days[day].getDate(), 0, min)
  const snap = (min: number) => Math.round(min / SNAP) * SNAP

  const beginMove = (e: ReactPointerEvent, o: Occurrence) => {
    e.stopPropagation()
    if (!onMove || !canDrag(o)) return
    const s = occStart(o)
    const len = occEnd(o).getTime() - s.getTime()
    const g = locate(e.clientX, e.clientY)
    const sMin = s.getHours() * 60 + s.getMinutes()
    const sDay = dayDiff(days[0], s) // may lie before this week
    startDrag(
      e,
      (x, y) => {
        const p = locate(x, y)
        const delta = p.min - g.min
        // Moved only sideways: keep a time like 9:10 as it is.
        const min = Math.abs(delta) < SNAP / 2 ? sMin : Math.min(1440 - SNAP, Math.max(0, snap(sMin + delta)))
        const start = new Date(days[0].getFullYear(), days[0].getMonth(), days[0].getDate() + sDay + p.day - g.day, 0, min)
        return { o, start, end: new Date(start.getTime() + len) }
      },
      (d) => onMove(o, d.start, d.end),
      scroller.current,
    )
  }
  const beginResize = (e: ReactPointerEvent, o: Occurrence, day: number) => {
    e.stopPropagation()
    if (!onMove) return
    const start = occStart(o)
    startDrag(
      e,
      (x, y) => {
        const end = at(day, snap(locate(x, y).min))
        const min = addMinutes(start, SNAP)
        return { o, start, end: end < min ? min : end }
      },
      (d) => onMove(o, d.start, d.end),
      scroller.current,
    )
  }
  const beginCreate = (e: ReactPointerEvent, day: number) => {
    const from = Math.floor(locate(e.clientX, e.clientY).min / SNAP) * SNAP
    startDrag(
      e,
      (x, y) => {
        const to = snap(locate(x, y).min)
        return to < from ? { start: at(day, to), end: at(day, from) } : { start: at(day, from), end: at(day, Math.max(to, from + SNAP)) }
      },
      (d) => onCreateAt(d.start, 'time', d.end),
      scroller.current,
    )
  }
  const scroller = useRef<HTMLDivElement | null>(null)
  const [now, setNow] = useState(() => new Date())
  useEffect(() => {
    const t = setInterval(() => setNow(new Date()), 60000)
    return () => clearInterval(t)
  }, [])
  useLayoutEffect(() => {
    if (scroller.current) scroller.current.scrollTop = 7.5 * HOUR_PX
  }, [])
  const allDay = useMemo(() => days.map((d) => onDay(items, d).filter((o) => o.all_day)), [items, first.getTime()])
  const timed = useMemo(
    () =>
      days.map((d) =>
        layoutDay(
          onDay(items, d).filter((o) => !o.all_day),
          d,
        ),
      ),
    [items, first.getTime()],
  )

  return (
    <div className="ui-card overflow-x-auto">
      <div className="min-w-[680px]">
      <div className="grid grid-cols-[52px_repeat(7,minmax(0,1fr))] border-b border-hairline bg-surface">
        <div />
        {days.map((d, i) => {
          const isToday = sameDay(d, now)
          const { lunar, holiday } = dayInfo(d)
          return (
            <div key={i} className={`border-l border-hairline-soft px-2 py-2 text-center ${isToday ? 'bg-primary-soft/70' : ''}`}>
              <div className={`text-[11px] ${isToday ? 'font-medium text-primary-ink' : d.getDay() % 6 === 0 ? 'text-[var(--cal-weekend-text)]' : 'text-muted'}`}>周{WEEKDAY[d.getDay()]}</div>
              <div
                className={`mx-auto mt-0.5 inline-flex h-7 min-w-7 items-center justify-center rounded-full px-1 font-mono text-[14px] tabular-nums ${isToday ? 'bg-primary font-semibold text-on-primary' : 'text-ink'}`}
              >
                {d.getDate()}
              </div>
              {(lunar || holiday) && (
                <div className="flex items-center justify-center gap-1">
                  <LunarText lunar={lunar} />
                  <HolidayBadge day={holiday} />
                </div>
              )}
            </div>
          )
        })}
      </div>
      <div className="grid grid-cols-[52px_repeat(7,minmax(0,1fr))] border-b border-hairline">
          <div className="px-1.5 py-1.5 text-right text-[11px] text-muted">全天</div>
          {allDay.map((list, i) => (
            <div
              key={i}
              data-day={toDateInput(days[i])}
              className={`min-h-7 cursor-pointer space-y-px border-l border-hairline-soft p-1 ${dayDrag ? (dayDrag.to === toDateInput(days[i]) ? 'ring-2 ring-inset ring-primary' : '') : 'hover:bg-surface'}`}
              onClick={() => onCreateAt(days[i], 'allDay')}
            >
              {list.map((o) => (
                <EventChip key={o.id + o.start} o={o} onOpen={() => onOpen(o)} onToggleTodo={onToggleTodo} compact onGrab={beginDay} dragged={dayDrag?.o === o} />
              ))}
            </div>
          ))}
        </div>
      <div ref={scroller} className="max-h-[calc(100dvh-260px)] min-h-[420px] overflow-y-auto">
        <div ref={grid} className="relative grid grid-cols-[52px_repeat(7,minmax(0,1fr))]" style={{ height: 24 * HOUR_PX }}>
          <div className="relative">
            {Array.from({ length: 24 }, (_, h) => (
              <div key={h} className="absolute right-1.5 -translate-y-1/2 font-mono text-[11px] tabular-nums text-muted-soft" style={{ top: h * HOUR_PX }}>
                {h ? `${String(h).padStart(2, '0')}:00` : ''}
              </div>
            ))}
          </div>
          {days.map((d, i) => (
            <div
              key={i}
              data-col
              onPointerDown={(e) => beginCreate(e, i)}
              className={`relative border-l border-hairline-soft ${sameDay(d, now) ? 'bg-primary-soft/30' : ''}`}
              onClick={(e) => {
                const rect = (e.currentTarget as HTMLElement).getBoundingClientRect()
                const mins = Math.floor(((e.clientY - rect.top) / HOUR_PX) * 2) * 30
                const at = new Date(d.getFullYear(), d.getMonth(), d.getDate(), 0, mins)
                onCreateAt(at, 'time')
              }}
            >
              {Array.from({ length: 24 }, (_, h) => (
                <div key={h} className="absolute inset-x-0 border-t border-hairline-soft" style={{ top: h * HOUR_PX }} />
              ))}
              {sameDay(d, now) && (
                <div className="pointer-events-none absolute inset-x-0 z-20 border-t-2 border-primary" style={{ top: ((now.getHours() * 60 + now.getMinutes()) / 60) * HOUR_PX }}>
                  <span className="absolute -left-1 -top-[5px] h-2 w-2 rounded-full bg-primary" />
                </div>
              )}
              {timed[i].map((p) => {
                const past = occEnd(p.o) < now
                const k = KIND_COLOR[kindOf(p.o)]
                return (
                  <div
                    key={p.o.id + p.o.start}
                    role="button"
                    tabIndex={0}
                    onPointerDown={(e) => beginMove(e, p.o)}
                    onClick={(e) => {
                      e.stopPropagation()
                      onOpen(p.o)
                    }}
                    onKeyDown={(e) => {
                      if (e.key === 'Enter') {
                        e.stopPropagation()
                        onOpen(p.o)
                      }
                    }}
                    className={`absolute z-10 cursor-pointer overflow-hidden rounded-[5px] border-l-[3px] ${k.edge} ${k.soft} px-1.5 py-0.5 text-left text-[12px] leading-[1.35] ${k.ink} shadow-xs hover:brightness-[0.97] ${drag?.o === p.o ? 'opacity-40' : past ? 'opacity-60' : ''}`}
                    style={{ top: p.top + 1, height: p.height - 2, left: `calc(${(p.col / p.cols) * 100}% + 2px)`, width: `calc(${100 / p.cols}% - 4px)` }}
                    title={`${p.o.title} · ${fmtTime(occStart(p.o))}–${fmtTime(occEnd(p.o))}`}
                  >
                    <div className="flex items-center gap-1">
                      {p.o.source === 'todo' && onToggleTodo && (
                        <button
                          type="button"
                          onClick={(e) => {
                            e.stopPropagation()
                            onToggleTodo(p.o)
                          }}
                          className="shrink-0 rounded-full hover:bg-black/10 dark:hover:bg-white/10"
                          title={p.o.done ? '取消完成' : '勾选完成'}
                          aria-label={p.o.done ? '取消完成' : '勾选完成'}
                        >
                          <SourceIcon o={p.o} />
                        </button>
                      )}
                      <span className={`truncate font-medium ${p.o.done ? 'line-through opacity-70' : ''}`}>{p.o.title}</span>
                    </div>
                    {p.height > 34 && (
                      <div className="truncate font-mono text-[11px] tabular-nums opacity-80">
                        {fmtTime(occStart(p.o))}–{fmtTime(occEnd(p.o))}
                      </div>
                    )}
                    {onMove && !p.o.source && occEnd(p.o) <= addDays(d, 1) && (
                      <div
                        className="absolute inset-x-0 bottom-0 h-1.5 cursor-ns-resize"
                        onPointerDown={(e) => beginResize(e, p.o, i)}
                        onClick={(e) => e.stopPropagation()}
                      />
                    )}
                  </div>
                )
              })}
              {drag && <DragGhost drag={drag} day={d} />}
            </div>
          ))}
        </div>
      </div>
      </div>
      {ghost}
    </div>
  )
}

// ---------------------------------------------------------------- agenda

export function OccurrenceRow({ o, onOpen, onToggleTodo, showDay }: { o: Occurrence; onOpen: () => void; onToggleTodo?: (o: Occurrence) => void; showDay?: boolean }) {
  const s = occStart(o)
  const e = occEnd(o)
  const now = new Date()
  const running = s <= now && e > now
  const past = e <= now
  const k = KIND_COLOR[kindOf(o)]
  return (
    <div
      role="button"
      tabIndex={0}
      onClick={onOpen}
      onKeyDown={(ev) => ev.key === 'Enter' && onOpen()}
      className={`group flex w-full cursor-pointer items-start gap-2 rounded-md px-2.5 py-2 text-left hover:bg-surface sm:gap-3 sm:px-3 ${past ? 'opacity-60' : ''}`}
    >
      <div className="w-[70px] shrink-0 pt-px font-mono text-[11.5px] tabular-nums text-muted sm:w-[88px] sm:text-[12px]">
        {showDay && <div className="font-sans text-[11px] text-muted-soft">{fmtDay(s)}</div>}
        {o.all_day ? <span className="font-sans">全天</span> : `${fmtTime(s)}–${fmtTime(e)}`}
      </div>
      <div className="min-w-0 flex-1">
        <div className="flex flex-wrap items-center gap-x-1.5 gap-y-1 sm:gap-2">
          {o.source === 'todo' && onToggleTodo ? (
            <button
              type="button"
              onClick={(ev) => {
                ev.stopPropagation()
                onToggleTodo(o)
              }}
              className="shrink-0 rounded-full p-0.5 text-[var(--cal-todo-solid)] hover:bg-[var(--cal-todo-soft)]"
              title={o.done ? '取消完成' : '勾选完成'}
              aria-label={o.done ? '取消完成' : '勾选完成'}
            >
              {o.done ? <CheckCircle2 className="h-3.5 w-3.5" /> : <Circle className="h-3.5 w-3.5" />}
            </button>
          ) : (
            <>
              <span className={`h-2 w-2 shrink-0 rounded-full ${running ? 'ui-live-dot bg-tone-ok-bright' : k.solid}`} />
              <SourceIcon o={o} />
            </>
          )}
          <span className={`truncate text-[13px] font-medium text-ink ${o.done ? 'line-through opacity-60' : ''}`}>{o.title}</span>
          {o.source && <span className={`shrink-0 rounded-sm px-1.5 text-[11px] font-medium ${k.soft} ${k.ink}`}>{KIND_LABEL[o.source]}</span>}
          {o.project_name && <ProjectChip id={o.project_id} name={o.project_name} />}
          {running && <span className="shrink-0 rounded-sm bg-tone-ok-soft px-1.5 text-[11px] font-medium text-tone-ok">进行中</span>}
        </div>
        <div className="mt-0.5 flex flex-wrap items-center gap-x-3 gap-y-0.5 pl-3.5 text-[12px] text-muted">
          {o.repeat !== 'none' && (
            <span className="inline-flex items-center gap-1">
              <Repeat2 className="h-3 w-3" />
              {repeatText(o)}
            </span>
          )}
          {o.remind_minutes >= 0 && (
            <span className="inline-flex items-center gap-1">
              <Bell className="h-3 w-3" />
              {o.remind_minutes === 0
                ? '到点'
                : o.remind_minutes % 1440 === 0
                  ? `${o.remind_minutes / 1440} 天前`
                  : o.remind_minutes % 60 === 0
                    ? `${o.remind_minutes / 60} 小时前`
                    : `${o.remind_minutes} 分钟前`}
            </span>
          )}
          {o.location && (
            <span className="inline-flex min-w-0 items-center gap-1">
              <MapPin className="h-3 w-3 shrink-0" />
              <span className="truncate">{o.location}</span>
            </span>
          )}
        </div>
      </div>
      {o.note_id && (
        <button
          type="button"
          onClick={(ev) => {
            ev.stopPropagation()
            openNote(o.note_id)
          }}
          className="ui-btn h-7 shrink-0 px-2 text-[12px]"
          title="打开关联笔记"
        >
          <FileText className="h-3.5 w-3.5" /> 笔记
        </button>
      )}
    </div>
  )
}

export function AgendaView({ anchor, items, onOpen, onCreateAt, onToggleTodo }: ViewProps) {
  const dayInfo = useDayInfo()
  const groups = useMemo(() => {
    const map = new Map<string, { day: Date; list: Occurrence[] }>()
    const from = startOfDay(anchor)
    for (const o of items) {
      const d = startOfDay(new Date(Math.max(occStart(o).getTime(), from.getTime())))
      const k = d.toDateString()
      if (!map.has(k)) map.set(k, { day: d, list: [] })
      map.get(k)!.list.push(o)
    }
    return [...map.values()].sort((a, b) => a.day.getTime() - b.day.getTime())
  }, [items, anchor])
  if (groups.length === 0) {
    return (
      <EmptyState
        icon={CalendarDays}
        title="接下来 30 天没有日程"
        description="在上方输入「明天 15:00 周会」即可快速添加，或者切换到月视图点选日期。"
        action={
          <button type="button" className="ui-btn ui-btn-primary" onClick={() => onCreateAt(new Date(), 'time')}>
            新建日程
          </button>
        }
      />
    )
  }
  return (
    <div className="space-y-4">
      {groups.map((g) => (
        <section key={g.day.toDateString()} className={`ui-card overflow-hidden ${sameDay(g.day, new Date()) ? 'border-t-2 border-t-primary' : ''}`}>
          <div className={`flex items-baseline gap-2 border-b border-hairline-soft px-4 py-2.5 ${sameDay(g.day, new Date()) ? 'bg-primary-soft/60' : ''}`}>
            <h3 className={`text-[13px] ${sameDay(g.day, new Date()) ? 'text-primary-ink' : ''}`}>{fmtDay(g.day)}</h3>
            {fmtDay(g.day).length <= 2 && <span className="text-[12px] text-muted">{`${g.day.getMonth() + 1}月${g.day.getDate()}日 周${WEEKDAY[g.day.getDay()]}`}</span>}
            <LunarText lunar={dayInfo(g.day).lunar} />
            <HolidayBadge day={dayInfo(g.day).holiday} />
            <span className="ml-auto font-mono text-[12px] text-muted-soft">{g.list.length}</span>
          </div>
          <div className="p-1">
            {g.list.map((o) => (
              <OccurrenceRow key={o.id + o.start} o={o} onOpen={() => onOpen(o)} onToggleTodo={onToggleTodo} />
            ))}
          </div>
        </section>
      ))}
    </div>
  )
}
