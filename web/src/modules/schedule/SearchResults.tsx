import { SearchX } from 'lucide-react'
import { useCallback, useEffect, useState } from 'react'
import { useLiveEvent } from '../../shell/live'
import { EmptyState } from '../../ui/kit'
import { scheduleApi, type Occurrence, type ScheduleTodo } from './api'
import { fmtDay, fmtTime } from './dates'

/** Events and todos matching q, whatever date the calendar shows. */
export function SearchResults({ q, onOpenEvent, onOpenTodo }: { q: string; onOpenEvent: (o: Occurrence) => void; onOpenTodo: (t: ScheduleTodo) => void }) {
  const [res, setRes] = useState<{ events: Occurrence[]; todos: ScheduleTodo[] } | null>(null)
  const [err, setErr] = useState('')
  const load = useCallback(
    (signal?: AbortSignal) =>
      scheduleApi.search(q, signal).then(
        (r) => {
          setRes(r)
          setErr('')
        },
        (e: any) => !signal?.aborted && setErr(e.message),
      ),
    [q],
  )
  useEffect(() => {
    const ctrl = new AbortController()
    const t = setTimeout(() => void load(ctrl.signal), 200)
    return () => {
      clearTimeout(t)
      ctrl.abort()
    }
  }, [load])
  useLiveEvent((m) => {
    if (m.type === 'schedule.changed') void load()
  })

  if (err) return <div className="ui-card p-5 text-[13px] text-tone-error">搜索失败：{err}</div>
  if (!res) return <div className="ui-card p-5 text-[13px] text-muted">正在搜索…</div>
  if (!res.events.length && !res.todos.length) return <EmptyState icon={SearchX} title="没有匹配的日程或待办" description="会搜索标题、地点、说明和待办标签，包括过去的日程。" />

  const row = 'flex w-full items-baseline gap-3 rounded-lg px-2.5 py-2 text-left hover:bg-surface'
  const when = (iso: string, allDay: boolean) => {
    const d = new Date(iso)
    return `${fmtDay(d)}${allDay ? '' : ' ' + fmtTime(d)}`
  }
  return (
    <div className="space-y-4">
      {res.events.length > 0 && (
        <section className="ui-card p-1.5">
          <h3 className="px-2.5 py-1.5 text-[12px] font-medium text-muted">日程 · {res.events.length}</h3>
          {res.events.map((o) => (
            <button key={o.id} type="button" className={row} onClick={() => onOpenEvent(o)}>
              <span className={`w-48 shrink-0 font-mono text-[12px] tabular-nums ${new Date(o.end) < new Date() ? 'text-muted-soft' : 'text-muted'}`}>{when(o.start, o.all_day)}</span>
              <span className="min-w-0 flex-1 truncate text-[13.5px] text-ink">{o.title}</span>
              {o.location && <span className="max-w-[40%] truncate text-[12px] text-muted">{o.location}</span>}
            </button>
          ))}
        </section>
      )}
      {res.todos.length > 0 && (
        <section className="ui-card p-1.5">
          <h3 className="px-2.5 py-1.5 text-[12px] font-medium text-muted">待办 · {res.todos.length}</h3>
          {res.todos.map((t) => (
            <button key={t.id} type="button" className={row} onClick={() => onOpenTodo(t)}>
              <span className={`w-48 shrink-0 font-mono text-[12px] tabular-nums ${t.overdue ? 'text-tone-error' : 'text-muted'}`}>{t.due_at ? when(t.due_at, t.all_day) : '无日期'}</span>
              <span className={`min-w-0 flex-1 truncate text-[13.5px] ${t.done ? 'text-muted line-through' : 'text-ink'}`}>{t.title}</span>
              {t.tags.length > 0 && <span className="truncate text-[12px] text-muted">{t.tags.map((x) => '#' + x).join(' ')}</span>}
            </button>
          ))}
        </section>
      )}
    </div>
  )
}
