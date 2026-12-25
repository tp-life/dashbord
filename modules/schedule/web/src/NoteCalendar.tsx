import { useCallback, useEffect, useMemo, useState, type ReactNode } from 'react'
import { CalendarDays, ChevronLeft, ChevronRight, Plus, Trash2 } from 'lucide-react'
import type { BlockRenderProps } from '@workbench/sdk'
import { addDays, fmtTime, isPastDay, sameDay, startOfDay, startOfWeek, toDateInput, WEEKDAY, whenLabel } from '@workbench/ui/datetime'
import { useLiveEvent } from './runtime'
import { openOccurrence, scheduleApi, type EventInput, type Occurrence, type ScheduleEvent } from './api'
import { EventDialog } from './EventDialog'

/*
 * 日程's calendar block in notes (`<div data-calendar="week|month|upcoming"></div>`, notes.content.block,
 * Phase 3C): a live view of the calendar inside a note. Moved here from notes' editor.
 */

export type CalendarView = 'week' | 'month' | 'upcoming'
const VIEW_LABEL: Record<CalendarView, string> = { week: '本周', month: '本月', upcoming: '未来 7 天' }

function viewRange(view: CalendarView, offset: number): { from: Date; to: Date; anchor: Date; title: string } {
  const now = new Date()
  if (view === 'month') {
    const anchor = new Date(now.getFullYear(), now.getMonth() + offset, 1)
    const from = startOfWeek(anchor)
    return { from, to: addDays(from, 42), anchor, title: `${anchor.getFullYear()}年${anchor.getMonth() + 1}月` }
  }
  if (view === 'week') {
    const from = addDays(startOfWeek(now), offset * 7)
    const last = addDays(from, 6)
    const name = offset === 0 ? '本周' : offset === 1 ? '下周' : offset === -1 ? '上周' : ''
    return { from, to: addDays(from, 7), anchor: from, title: `${name ? name + ' · ' : ''}${from.getMonth() + 1}月${from.getDate()}日 – ${last.getMonth() + 1}月${last.getDate()}日` }
  }
  const from = addDays(startOfDay(now), offset * 7)
  return { from, to: addDays(from, 7), anchor: from, title: offset === 0 ? '未来 7 天' : `${from.getMonth() + 1}月${from.getDate()}日起 7 天` }
}

function occByDay(items: Occurrence[], from: Date, to: Date): Map<string, Occurrence[]> {
  const map = new Map<string, Occurrence[]>()
  for (const o of items) {
    const s = new Date(o.start)
    const e = new Date(o.end)
    for (let d = startOfDay(s); d < to && (d < e || sameDay(d, s)); d = addDays(d, 1)) {
      if (d >= from) {
        const k = toDateInput(d)
        map.set(k, [...(map.get(k) || []), o])
      }
      if (!o.all_day) break
    }
  }
  return map
}

/** Live schedule calendar, shared by the editor block and the preview (which passes no edit handlers). */
export function CalendarCard({ view, noteId, onView, onDelete }: { view: CalendarView; noteId: string; onView?: (v: CalendarView) => void; onDelete?: () => void }) {
  const [offset, setOffset] = useState(0)
  const [items, setItems] = useState<Occurrence[] | null>(null)
  const [dialog, setDialog] = useState<{ event?: ScheduleEvent; initial?: EventInput } | null>(null)
  const { from, to, anchor, title } = useMemo(() => viewRange(view, offset), [view, offset])
  const load = useCallback(() => {
    scheduleApi.occurrences(from, to).then(setItems, () => setItems([]))
  }, [from, to])
  useEffect(load, [load])
  useLiveEvent((m) => {
    if (m.type === 'schedule.changed') load()
  })
  const byDay = useMemo(() => occByDay(items || [], from, to), [items, from, to])
  const today = new Date()
  const newAt = (d: Date) => {
    if (isPastDay(d)) return
    const s = new Date(d.getFullYear(), d.getMonth(), d.getDate(), sameDay(d, today) ? Math.min(23, today.getHours() + 1) : 9)
    setDialog({
      initial: {
        title: '',
        description: '',
        start_at: s.toISOString(),
        end_at: new Date(s.getTime() + 3600_000).toISOString(),
        all_day: false,
        location: '',
        remind_minutes: 10,
        repeat: 'none',
        repeat_until: null,
        note_id: noteId,
        project_id: '',
      },
    })
  }
  const item = (o: Occurrence, compact?: boolean) => (
    <button
      key={o.id + o.start}
      type="button"
      title={`${o.title} · ${whenLabel(new Date(o.start), new Date(o.end), o.all_day)}`}
      onClick={(e) => {
        e.stopPropagation()
        openOccurrence(o, (ev) => setDialog({ event: ev }))
      }}
      className={`flex w-full min-w-0 items-baseline gap-1.5 rounded px-1 text-left hover:bg-[var(--np-soft,var(--color-surface))] ${compact ? 'text-[11.5px] leading-[1.6]' : 'py-0.5 text-[13.5px]'}`}
    >
      <span className="shrink-0 tabular-nums text-[var(--np-muted,var(--color-muted))]">{o.all_day ? '全天' : fmtTime(new Date(o.start))}</span>
      <span className="truncate">{o.title}</span>
    </button>
  )

  let body: ReactNode
  if (items === null) body = <div className="ui-skeleton h-20" />
  else if (view === 'month') {
    const days = Array.from({ length: 42 }, (_, i) => addDays(from, i))
    body = (
      <div className="grid grid-cols-7 overflow-hidden rounded-md border border-[var(--np-line,var(--color-hairline))]">
        {['一', '二', '三', '四', '五', '六', '日'].map((w) => (
          <div key={w} className="border-b border-[var(--np-line,var(--color-hairline))] py-1 text-center text-[11px] text-[var(--np-muted,var(--color-muted))]">
            {w}
          </div>
        ))}
        {days.map((d, i) => {
          const list = byDay.get(toDateInput(d)) || []
          const out = d.getMonth() !== anchor.getMonth()
          return (
            <div
              key={i}
              onDoubleClick={() => newAt(d)}
              className={`group/day min-h-[76px] min-w-0 p-1 ${i % 7 ? 'border-l' : ''} ${i >= 7 ? 'border-t' : ''} border-[var(--np-line,var(--color-hairline))] ${out ? 'opacity-45' : ''}`}
            >
              <div className="flex items-center justify-between">
                <span className={`inline-flex h-5 min-w-5 items-center justify-center rounded-full px-1 text-[11.5px] ${sameDay(d, today) ? 'bg-primary font-semibold text-white' : ''}`}>
                  {d.getDate()}
                </span>
                <button
                  type="button"
                  aria-label="在这天新建日程"
                  onClick={() => newAt(d)}
                  className={`hidden h-4 w-4 items-center justify-center rounded text-[var(--np-muted,var(--color-muted))] hover:bg-[var(--np-soft,var(--color-surface))] ${isPastDay(d) ? '' : 'group-hover/day:flex'}`}
                >
                  <Plus className="h-3 w-3" />
                </button>
              </div>
              {list.slice(0, 3).map((o) => item(o, true))}
              {list.length > 3 && <div className="px-1 text-[11px] text-[var(--np-muted,var(--color-muted))]">还有 {list.length - 3} 项</div>}
            </div>
          )
        })}
      </div>
    )
  } else {
    const days = Array.from({ length: 7 }, (_, i) => addDays(from, i))
    const shown = view === 'upcoming' ? days.filter((d) => byDay.get(toDateInput(d))?.length) : days
    body =
      shown.length === 0 ? (
        <div className="py-2 text-[13px] text-[var(--np-muted,var(--color-muted))]">这段时间没有安排</div>
      ) : (
        <div>
          {shown.map((d, i) => {
            const list = byDay.get(toDateInput(d)) || []
            const isToday = sameDay(d, today)
            return (
              <div key={i} className={`group/day flex gap-3 py-1.5 ${i ? 'border-t border-[var(--np-line,var(--color-hairline))]' : ''}`}>
                <div className={`w-[7.5em] shrink-0 pt-0.5 text-[13px] ${isToday ? 'font-semibold text-[var(--np-link,var(--color-primary))]' : 'text-[var(--np-muted,var(--color-muted))]'}`}>
                  {d.getMonth() + 1}月{d.getDate()}日 周{WEEKDAY[d.getDay()]}
                </div>
                <div className="min-w-0 flex-1">{list.length ? list.map((o) => item(o)) : <div className="py-0.5 text-[13px] text-[var(--np-muted,var(--color-muted))] opacity-70">无安排</div>}</div>
                <button
                  type="button"
                  aria-label="在这天新建日程"
                  onClick={() => newAt(d)}
                  className={`invisible mt-0.5 flex h-6 w-6 shrink-0 items-center justify-center rounded text-[var(--np-muted,var(--color-muted))] hover:bg-[var(--np-soft,var(--color-surface))] ${isPastDay(d) ? '' : 'group-hover/day:visible'}`}
                >
                  <Plus className="h-3.5 w-3.5" />
                </button>
              </div>
            )
          })}
        </div>
      )
  }

  return (
    <>
      <div contentEditable={false} className="select-none">
        <div className="mb-2 flex flex-wrap items-center gap-2">
          <span className="flex items-center gap-1.5 text-[14px] font-semibold">
            <CalendarDays className="h-4 w-4 text-[var(--np-link,var(--color-primary))]" /> {title}
          </span>
          <span className="flex items-center">
            <button type="button" aria-label="上一段" className="ui-icon-btn h-6 w-6" onClick={() => setOffset((o) => o - 1)}>
              <ChevronLeft className="h-3.5 w-3.5" />
            </button>
            {offset !== 0 && (
              <button type="button" className="rounded px-1.5 text-[12px] text-muted hover:bg-surface-strong" onClick={() => setOffset(0)}>
                回到今天
              </button>
            )}
            <button type="button" aria-label="下一段" className="ui-icon-btn h-6 w-6" onClick={() => setOffset((o) => o + 1)}>
              <ChevronRight className="h-3.5 w-3.5" />
            </button>
          </span>
          <span className="ml-auto flex items-center gap-1">
            {onView && (
              <span className="flex rounded-md border border-[var(--np-line,var(--color-hairline))] p-0.5">
                {(Object.keys(VIEW_LABEL) as CalendarView[]).map((v) => (
                  <button
                    key={v}
                    type="button"
                    onClick={() => {
                      setOffset(0)
                      onView(v)
                    }}
                    className={`rounded px-1.5 py-0.5 text-[12px] ${v === view ? 'bg-[var(--np-soft,var(--color-surface-strong))] font-medium text-[var(--np-fg,var(--color-ink))]' : 'text-[var(--np-muted,var(--color-muted))] hover:text-[var(--np-fg,var(--color-ink))]'}`}
                  >
                    {VIEW_LABEL[v]}
                  </button>
                ))}
              </span>
            )}
            <button
              type="button"
              aria-label="新建日程"
              title="新建日程"
              className="ui-icon-btn h-7 w-7"
              onClick={() => newAt(view === 'upcoming' || offset === 0 || isPastDay(anchor) ? today : anchor)}
            >
              <Plus className="h-3.5 w-3.5" />
            </button>
            {onDelete && (
              <button type="button" aria-label="删除日历块" title="删除日历块" className="ui-icon-btn h-7 w-7" onClick={onDelete}>
                <Trash2 className="h-3.5 w-3.5" />
              </button>
            )}
          </span>
        </div>
        {body}
      </div>
      {dialog && (
        <EventDialog
          event={dialog.event}
          initial={dialog.initial}
          onClose={() => setDialog(null)}
          onSaved={() => {
            setDialog(null)
            load()
          }}
        />
      )}
    </>
  )
}

/** The block renderer (editor and preview); the view switch and delete only when editable. */
export function CalendarNoteBlock({ attrs, editable, meta, onUpdateAttrs, onRemove }: BlockRenderProps<{ view: CalendarView }>) {
  return (
    <div className="note-cal-block">
      <CalendarCard
        view={attrs.view}
        noteId={String(meta?.noteId || '')}
        onView={editable && onUpdateAttrs ? (view) => onUpdateAttrs({ view }) : undefined}
        onDelete={editable ? onRemove : undefined}
      />
    </div>
  )
}
