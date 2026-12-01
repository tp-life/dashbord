import { useMemo, useState } from 'react'
import { CalendarPlus, CornerDownLeft, Loader2, Repeat2, SlidersHorizontal } from 'lucide-react'
import { useShell } from '../../shell/context'
import { askNotificationPermission, REPEAT_LABEL, reminderLabel, scheduleApi, type EventInput } from './api'
import { fmtDay, fmtTime, isPastDay, PAST_DAY_MSG, sameDay } from './dates'
import { parseQuick, type QuickEvent } from './quickParse'

export function quickToInput(q: QuickEvent): EventInput {
  return {
    title: q.title,
    description: '',
    start_at: q.start.toISOString(),
    end_at: q.end.toISOString(),
    all_day: q.allDay,
    location: '',
    remind_minutes: q.remind,
    repeat: q.repeat,
    repeat_until: null,
    note_id: '',
    project_id: '',
  }
}

/** "明天 15:00–16:00" for a parsed or stored event. */
export function whenLabel(start: Date, end: Date, allDay: boolean, now = new Date()): string {
  if (allDay) {
    const last = new Date(end.getTime() - 1)
    return sameDay(start, last) ? `${fmtDay(start, now)} 全天` : `${fmtDay(start, now)} – ${fmtDay(last, now)}`
  }
  if (sameDay(start, end) || end.getTime() === start.getTime()) return `${fmtDay(start, now)} ${fmtTime(start)}${end > start ? '–' + fmtTime(end) : ''}`
  return `${fmtDay(start, now)} ${fmtTime(start)} – ${fmtDay(end, now)} ${fmtTime(end)}`
}

/**
 * One-line natural-language event entry with a live preview of what will be created.
 * Enter creates the event; the sliders button opens the full form prefilled.
 */
export function QuickAdd({ onCreated, onDetail, autoFocus, placeholder }: { onCreated?: () => void; onDetail?: (input: EventInput) => void; autoFocus?: boolean; placeholder?: string }) {
  const { notify } = useShell()
  const [text, setText] = useState('')
  const [busy, setBusy] = useState(false)
  const parsed = useMemo(() => (text.trim() ? parseQuick(text) : null), [text])
  const past = !!parsed && isPastDay(parsed.start)

  const submit = async () => {
    if (!parsed || busy) return
    if (past) return notify(PAST_DAY_MSG, true)
    setBusy(true)
    try {
      if (parsed.remind >= 0) askNotificationPermission()
      await scheduleApi.create(quickToInput(parsed))
      notify(`已添加日程：${parsed.title}（${whenLabel(parsed.start, parsed.end, parsed.allDay)}）`)
      setText('')
      onCreated?.()
    } catch (e: any) {
      notify('添加日程失败：' + e.message, true)
    } finally {
      setBusy(false)
    }
  }

  return (
    <div>
      <div className="relative flex items-center gap-1.5">
        <CalendarPlus className="pointer-events-none absolute left-2.5 h-4 w-4 text-muted-soft" />
        <input
          value={text}
          autoFocus={autoFocus}
          onChange={(e) => setText(e.target.value)}
          onKeyDown={(e) => {
            if (e.key === 'Enter' && !e.nativeEvent.isComposing) {
              e.preventDefault()
              void submit()
            }
          }}
          placeholder={placeholder || '快速添加：明天 15:00 周会 / 每周一 10点 例会'}
          aria-label="快速添加日程"
          className="ui-input pl-8 pr-9"
        />
        <span className="pointer-events-none absolute right-2.5 text-muted-soft">{busy ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <CornerDownLeft className="h-3.5 w-3.5" />}</span>
        {onDetail && (
          <button
            type="button"
            className="ui-icon-btn shrink-0"
            aria-label="填写完整日程"
            title="填写完整日程"
            onClick={() => {
              const base = parsed ? quickToInput(parsed) : undefined
              onDetail(base || quickToInput({ title: '', start: nextHalfHour(), end: new Date(nextHalfHour().getTime() + 3600000), allDay: false, repeat: 'none', remind: 10, matched: [] }))
              setText('')
            }}
          >
            <SlidersHorizontal className="h-4 w-4" />
          </button>
        )}
      </div>
      <div className="mt-1.5 flex min-h-[18px] flex-wrap items-center gap-x-2 gap-y-1 text-[12px] text-muted" aria-live="polite">
        {parsed ? (
          <>
            <span className="font-medium text-ink">{parsed.title}</span>
            <span className={past ? 'text-tone-error' : ''}>{whenLabel(parsed.start, parsed.end, parsed.allDay)}</span>
            {past && <span className="text-tone-error">· 不能添加过去的日期</span>}
            {parsed.repeat !== 'none' && (
              <span className="inline-flex items-center gap-1">
                <Repeat2 className="h-3 w-3" />
                {REPEAT_LABEL[parsed.repeat]}
              </span>
            )}
            <span className="text-muted-soft">{reminderLabel(parsed.remind, parsed.allDay)}</span>
          </>
        ) : text.trim() ? (
          <span className="text-tone-warn">还缺标题，例如「明天 15:00 周会」</span>
        ) : (
          <span className="text-muted-soft">支持「今天/明天/周五/12月3日」「下午3点半」「1小时」「每周一」「提前10分钟」</span>
        )}
      </div>
    </div>
  )
}

export function nextHalfHour(from = new Date()): Date {
  const d = new Date(from)
  d.setSeconds(0, 0)
  d.setMinutes(d.getMinutes() < 30 ? 30 : 60)
  return d
}
