import { useCallback, useEffect, useRef, useState, type ReactNode } from 'react'
import { ArrowUpRight, CalendarDays, FileText, NotebookPen, Pin, Rss } from 'lucide-react'
import { useLiveEvent } from '../shell/live'
import { openOccurrence, scheduleApi, type EventInput, type Occurrence, type ScheduleEvent } from '../modules/schedule/api'
import { EventDialog } from '../modules/schedule/EventDialog'
import { QuickAdd } from '../modules/schedule/QuickAdd'
import { OccurrenceRow } from '../modules/schedule/views'
import { notesApi, noteTitle, type Note } from '../modules/notes/api'
import { QuickNote } from '../modules/notes/QuickNote'
import { fmtAgo } from './shared'
import { articleTitle, rssApi, type Article } from '../modules/rss/api'

/** Modules shown as dedicated widgets on the home page instead of summary cards. */
export const WIDGET_MODULES = new Set(['schedule', 'notes', 'rss'])

function Widget({ title, icon: Icon, iconTone = 'text-muted bg-surface border-hairline-soft', href, meta, children }: { title: string; icon: any; iconTone?: string; href: string; meta?: ReactNode; children: ReactNode }) {
  return (
    <section className="ui-card flex min-w-0 flex-col overflow-hidden">
      <div className="flex h-11 shrink-0 items-center justify-between border-b border-hairline-soft bg-surface/50 px-4">
        <h3 className="flex items-center gap-2 text-[13px]">
          <span className={`flex h-6 w-6 items-center justify-center rounded-md border ${iconTone}`}>
            <Icon className="h-3.5 w-3.5" strokeWidth={1.9} />
          </span>
          {title}
          {meta}
        </h3>
        <a href={href} className="group inline-flex items-center gap-0.5 rounded-md px-1.5 py-0.5 text-[12px] text-muted hover:bg-surface-strong/75 hover:text-ink">
          全部 <ArrowUpRight className="h-3 w-3 transition-transform duration-[var(--duration-base)] ease-[var(--ease-spring-snappy)] group-hover:-translate-y-px group-hover:translate-x-px" />
        </a>
      </div>
      {children}
    </section>
  )
}

/** Today and the next days, with natural-language quick add. */
export function AgendaWidget({ active }: { active: boolean }) {
  const [items, setItems] = useState<Occurrence[] | null>(null)
  const [dialog, setDialog] = useState<{ event?: ScheduleEvent; initial?: EventInput } | null>(null)
  const load = useCallback(() => {
    scheduleApi.upcoming(7).then(
      (list) => setItems(list.filter((o) => new Date(o.end) > new Date() || o.all_day)),
      () => setItems((p) => p ?? []),
    )
  }, [])
  useEffect(() => {
    if (!active) return
    load()
    const t = setInterval(load, 60000) // drop finished events as time passes
    return () => clearInterval(t)
  }, [active, load])
  useLiveEvent((m) => {
    if (m.type === 'schedule.changed' || m.type === 'reset') load()
  })
  const today = new Date().toDateString()
  const todayCount = items?.filter((o) => new Date(o.start).toDateString() === today || (o.all_day && new Date(o.start) <= new Date())).length ?? 0

  return (
    <Widget
      title="日程"
      icon={CalendarDays}
      iconTone="bg-primary-soft text-primary border-tone-info-line/70"
      href="#schedule/agenda"
      meta={items && <span className="font-mono text-[12px] font-normal text-muted">今天 {todayCount}</span>}
    >
      <div className="border-b border-hairline-soft px-4 pb-2 pt-3">
        <QuickAdd onCreated={load} onDetail={(initial) => setDialog({ initial })} placeholder="明天 15:00 周会 / 周五下午3点 发版" />
      </div>
      <div className="max-h-[300px] overflow-y-auto p-1">
        {items === null ? (
          <div className="space-y-2 p-3" aria-busy="true">
            <div className="ui-skeleton h-4 w-3/4" />
            <div className="ui-skeleton h-4 w-1/2" />
          </div>
        ) : items.length === 0 ? (
          <div className="px-3 py-7 text-center text-[12px] text-muted">接下来 7 天没有日程</div>
        ) : (
          items.slice(0, 8).map((o) => <OccurrenceRow key={o.id + o.start} o={o} showDay onOpen={() => openOccurrence(o, (e) => setDialog({ event: e }))} />)
        )}
      </div>
      {dialog && <EventDialog event={dialog.event} initial={dialog.initial} onClose={() => setDialog(null)} onSaved={load} />}
    </Widget>
  )
}

/** Quick capture plus pinned and recently edited notes. */
export function NotesWidget({ active }: { active: boolean }) {
  const [notes, setNotes] = useState<Note[] | null>(null)
  const load = useCallback(() => {
    notesApi.list().then(setNotes, () => setNotes((p) => p ?? []))
  }, [])
  useEffect(() => {
    if (active) load()
  }, [active, load])
  useLiveEvent((m) => {
    if (m.type === 'notes.changed' || m.type === 'reset') load()
  })
  const pinned = (notes || []).filter((n) => n.pinned)
  const recent = (notes || []).filter((n) => !n.pinned).slice(0, Math.max(0, 6 - pinned.length))
  const shown = [...pinned.slice(0, 6), ...recent]

  return (
    <Widget
      title="笔记"
      icon={NotebookPen}
      iconTone="bg-tone-warn-soft text-tone-warn border-tone-warn-line/70"
      href="#notes/"
      meta={notes && <span className="font-mono text-[12px] font-normal text-muted">{notes.length}</span>}
    >
      <div className="border-b border-hairline-soft px-4 py-3">
        <QuickNote onCreated={load} compact />
      </div>
      <div className="max-h-[300px] overflow-y-auto p-1">
        {notes === null ? (
          <div className="space-y-2 p-3" aria-busy="true">
            <div className="ui-skeleton h-4 w-3/4" />
            <div className="ui-skeleton h-4 w-1/2" />
          </div>
        ) : shown.length === 0 ? (
          <div className="px-3 py-7 text-center text-[12px] text-muted">还没有笔记，在上面随手记一笔</div>
        ) : (
          shown.map((n) => (
            <a key={n.id} href={`#notes/${n.id}`} className="ui-row-hover group flex items-start gap-3 rounded-lg px-3 py-2">
              {n.icon ? <span className="w-4 pt-px text-center text-[14px] leading-5">{n.icon}</span> : <FileText className="mt-0.5 h-4 w-4 shrink-0 text-muted" strokeWidth={1.8} />}
              <span className="min-w-0 flex-1">
                <span className="flex items-center gap-1.5">
                  <span className="truncate text-[13px] font-medium text-ink group-hover:text-primary">{noteTitle(n)}</span>
                  {n.pinned && <Pin className="h-3 w-3 shrink-0 text-muted-soft" />}
                </span>
                {n.locked ? <span className="block truncate text-[12px] text-muted">🔒 已加密</span> : n.excerpt && <span className="block truncate text-[12px] text-muted">{n.excerpt}</span>}
              </span>
              <span className="shrink-0 pt-0.5 text-[11px] text-muted-soft">{fmtAgo(n.updated_at)}</span>
            </a>
          ))
        )}
      </div>
    </Widget>
  )
}

/** Latest unread articles. */
export function RSSWidget({ active }: { active: boolean }) {
  const [items, setItems] = useState<Article[] | null>(null)
  const [unread, setUnread] = useState(0)
  const load = useCallback(() => {
    rssApi
      .articles({ selection: { kind: 'unread' }, unreadOnly: true, q: '' }, undefined, 8)
      .then((r) => setItems(r.articles), () => setItems((p) => p ?? []))
    rssApi.feeds().then((f) => setUnread(f.reduce((s, x) => s + x.unread, 0)), () => {})
  }, [])
  useEffect(() => {
    if (active) load()
  }, [active, load])
  const timer = useRef<ReturnType<typeof setTimeout> | null>(null)
  useLiveEvent((m) => {
    if (m.type !== 'rss.changed' && m.type !== 'reset') return
    if (timer.current) clearTimeout(timer.current)
    timer.current = setTimeout(load, 800)
  })

  return (
    <Widget
      title="阅读"
      icon={Rss}
      iconTone="bg-tone-ok-soft text-tone-ok border-tone-ok-line/70"
      href="#rss/unread"
      meta={items && <span className="font-mono text-[12px] font-normal text-muted">未读 {unread}</span>}
    >
      <div className="max-h-[300px] overflow-y-auto p-1">
        {items === null ? (
          <div className="space-y-2 p-3" aria-busy="true">
            <div className="ui-skeleton h-4 w-3/4" />
            <div className="ui-skeleton h-4 w-1/2" />
          </div>
        ) : items.length === 0 ? (
          <div className="px-3 py-7 text-center text-[12px] text-muted">
            没有未读文章 ·{' '}
            <a href="#rss/all" className="text-primary hover:underline">
              去订阅
            </a>
          </div>
        ) : (
          <div className="grid lg:grid-cols-2">
            {items.map((a) => (
              <a key={a.id} href={`#rss/unread/${a.id}`} className="ui-row-hover group flex min-w-0 items-start gap-3 rounded-lg px-3 py-2">
                <span className="mt-[7px] h-1.5 w-1.5 shrink-0 rounded-full bg-primary" aria-hidden />
                <span className="min-w-0 flex-1">
                  <span className="block truncate text-[13px] font-medium text-ink group-hover:text-primary">{articleTitle(a)}</span>
                  <span className="block truncate text-[12px] text-muted">
                    {a.feed_title} · {fmtAgo(a.published_at || a.sort_at)}
                  </span>
                </span>
              </a>
            ))}
          </div>
        )}
      </div>
    </Widget>
  )
}
