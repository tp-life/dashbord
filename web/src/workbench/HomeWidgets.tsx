import { useCallback, useEffect, useLayoutEffect, useRef, useState, type ReactNode } from 'react'
import { ArrowUpRight, CalendarDays, FileText, Flame, GitFork, NotebookPen, Pin, RefreshCw, Rss, Star } from 'lucide-react'
import { api } from '../api'
import { useLiveEvent } from '../shell/live'
import { ENTER_Y, useEnterOnChange } from '../shell/motion'
import { openOccurrence, scheduleApi, type EventInput, type Occurrence, type ScheduleEvent } from '../modules/schedule/api'
import { EventDialog } from '../modules/schedule/EventDialog'
import { QuickAdd } from '../modules/schedule/QuickAdd'
import { OccurrenceRow } from '../modules/schedule/views'
import { notesApi, noteTitle, type Note } from '../modules/notes/api'
import { QuickNote } from '../modules/notes/QuickNote'
import { fmtAgo } from './shared'
import { articleTitle, rssApi, type Article } from '../modules/rss/api'

/** Modules rendered as rich interactive widgets on the home page rather than summary metric cards. */
export const WIDGET_MODULES = new Set(['schedule', 'notes', 'rss', 'market'])

export function Widget({
  title,
  icon: Icon,
  iconTone = 'text-muted bg-surface border-hairline-soft',
  href,
  external,
  linkLabel = '全部',
  meta,
  actions,
  children,
}: {
  title: string
  icon: any
  iconTone?: string
  href?: string
  external?: boolean
  linkLabel?: string
  meta?: ReactNode
  actions?: ReactNode
  children: ReactNode
}) {
  return (
    <section className="ui-card @container flex h-full min-w-0 flex-col overflow-hidden">
      <div className="flex min-h-11 shrink-0 flex-wrap items-center justify-between gap-2 border-b border-hairline-soft bg-surface/50 px-4 py-1.5">
        <h3 className="flex min-w-0 items-center gap-2 text-[13px]">
          <span className={`flex h-6 w-6 shrink-0 items-center justify-center rounded-md border ${iconTone}`}>
            <Icon className="h-3.5 w-3.5" strokeWidth={1.9} />
          </span>
          <span className="truncate">{title}</span>
          {meta}
        </h3>
        <div className="flex shrink-0 items-center gap-1.5">
          {actions}
          {href && (
            <a
              href={href}
              target={external ? '_blank' : undefined}
              rel={external ? 'noopener noreferrer' : undefined}
              className="group inline-flex items-center gap-0.5 rounded-md px-1.5 py-0.5 text-[12px] text-muted hover:bg-surface-strong/75 hover:text-ink"
            >
              {linkLabel}{' '}
              <ArrowUpRight className="h-3 w-3 transition-transform duration-[var(--duration-base)] ease-[var(--ease-spring-snappy)] group-hover:-translate-y-px group-hover:translate-x-px" />
            </a>
          )}
        </div>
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
      <div className="max-h-[300px] flex-1 overflow-y-auto p-1">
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
      <div className="max-h-[300px] flex-1 overflow-y-auto p-1">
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
      <div className="max-h-[320px] flex-1 overflow-y-auto p-1">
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
          <div className="grid @[620px]:grid-cols-2">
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

// ---------- GitHub Trending ----------

export type TrendingSince = 'daily' | 'weekly' | 'monthly'

export interface TrendingRepo {
  author: string
  name: string
  full_name: string
  url: string
  description: string
  language?: string
  language_color?: string
  stars: number
  forks: number
  period_stars: number
}

interface TrendingResponse {
  since: TrendingSince
  language?: string
  items: TrendingRepo[]
  fetched_at: string
  stale?: boolean
  warning?: string
}

const TRENDING_SINCE_KEY = 'dashbord_trending_since'

const SINCE_OPTIONS: { value: TrendingSince; label: string }[] = [
  { value: 'daily', label: '今日' },
  { value: 'weekly', label: '本周' },
  { value: 'monthly', label: '本月' },
]

function readSavedSince(): TrendingSince {
  try {
    const v = localStorage.getItem(TRENDING_SINCE_KEY)
    if (v === 'daily' || v === 'weekly' || v === 'monthly') return v
  } catch {
    // ignore storage failures
  }
  return 'daily'
}

function fmtCount(n: number): string {
  if (n >= 100_000) return `${Math.round(n / 1000)}k`
  if (n >= 10_000) return `${(n / 1000).toFixed(1).replace(/\.0$/, '')}k`
  return n.toLocaleString('en-US')
}

function CompactRangeTabs({ value, onChange }: { value: TrendingSince; onChange: (v: TrendingSince) => void }) {
  return <CompactTabs options={SINCE_OPTIONS} value={value} onChange={onChange} label="Trending 时间范围" />
}

/** Small segmented switch for widget headers. */
export function CompactTabs<T extends string>({
  options,
  value,
  onChange,
  label,
}: {
  options: { value: T; label: string }[]
  value: T
  onChange: (v: T) => void
  label: string
}) {
  const wrap = useRef<HTMLDivElement | null>(null)
  const ind = useRef<HTMLDivElement | null>(null)
  const placed = useRef(false)

  useLayoutEffect(() => {
    const c = wrap.current
    const i = ind.current
    const el = c?.querySelector<HTMLElement>('[data-active="true"]')
    if (!c || !i || !el) return
    if (!placed.current) i.style.transition = 'none'
    i.style.transform = `translateX(${el.offsetLeft}px)`
    i.style.width = `${el.offsetWidth}px`
    i.style.opacity = '1'
    if (!placed.current) {
      void i.offsetWidth
      i.style.transition = ''
      placed.current = true
    }
  }, [value, options.length])

  return (
    <div
      ref={wrap}
      role="tablist"
      aria-label={label}
      className="relative inline-flex h-7 items-center rounded-md border border-hairline bg-surface-sunken p-0.5"
    >
      <div
        ref={ind}
        aria-hidden
        style={{ boxShadow: 'var(--shadow-indicator)' }}
        className="absolute bottom-0.5 left-0 top-0.5 rounded-[5px] border border-hairline-soft bg-canvas opacity-0 transition-[transform,width] duration-[var(--duration-slow)] ease-[var(--ease-spring)]"
      />
      {options.map((o) => {
        const on = o.value === value
        return (
          <button
            key={o.value}
            type="button"
            role="tab"
            aria-selected={on}
            data-active={on}
            onClick={() => onChange(o.value)}
            className={`relative z-10 inline-flex h-full items-center rounded-[5px] px-2 text-[12px] transition-colors duration-[var(--duration-fast)] active:scale-[0.97] ${
              on ? 'font-medium text-ink' : 'text-muted hover:text-ink'
            }`}
          >
            {o.label}
          </button>
        )
      })}
    </div>
  )
}

/** GitHub Trending repositories with daily / weekly / monthly switcher. */
export function GitHubTrendingWidget({ active }: { active: boolean }) {
  const [since, setSince] = useState<TrendingSince>(readSavedSince)
  const [cache, setCache] = useState<Partial<Record<TrendingSince, TrendingResponse>>>({})
  const [errors, setErrors] = useState<Partial<Record<TrendingSince, string>>>({})
  const [loading, setLoading] = useState(false)
  const listRef = useRef<HTMLDivElement | null>(null)

  const current = cache[since]
  const errMsg = errors[since]
  const periodLabel = SINCE_OPTIONS.find((o) => o.value === since)?.label || '今日'

  useEnterOnChange(listRef, since, ENTER_Y, 180)

  const fetchSince = useCallback(async (target: TrendingSince, fresh = false) => {
    setLoading(true)
    try {
      const qs = new URLSearchParams({ since: target })
      if (fresh) qs.set('fresh', '1')
      const res = await api<TrendingResponse>(`/api/workspace/github-trending?${qs.toString()}`)
      setCache((prev) => ({ ...prev, [target]: res }))
      setErrors((prev) => ({ ...prev, [target]: undefined }))
    } catch (e: any) {
      setErrors((prev) => ({ ...prev, [target]: e?.message || '请求失败' }))
    } finally {
      setLoading(false)
    }
  }, [])

  useEffect(() => {
    if (!active) return
    if (!cache[since]) {
      fetchSince(since, false)
    }
  }, [active, since, cache, fetchSince])

  const selectSince = (next: TrendingSince) => {
    setSince(next)
    try {
      localStorage.setItem(TRENDING_SINCE_KEY, next)
    } catch {
      // ignore
    }
  }

  return (
    <Widget
      title="GitHub Trending"
      icon={Flame}
      iconTone="bg-violet-500/10 text-violet-400 border-violet-500/20"
      href={`https://github.com/trending?since=${since}`}
      external
      linkLabel="GitHub"
      meta={
        current?.stale ? (
          <span className="rounded bg-tone-warn-soft px-1.5 py-px text-[11px] font-normal text-tone-warn" title={current.warning || '展示上次缓存结果'}>
            缓存
          </span>
        ) : current ? (
          <span className="hidden font-mono text-[11px] font-normal text-muted-soft @[460px]:inline">{fmtAgo(current.fetched_at)}</span>
        ) : null
      }
      actions={
        <>
          <CompactRangeTabs value={since} onChange={selectSince} />
          <button
            type="button"
            onClick={() => fetchSince(since, true)}
            disabled={loading}
            title="刷新热门仓库"
            aria-label="刷新热门仓库"
            className="ui-icon-btn h-7 w-7"
          >
            <RefreshCw className={`h-3.5 w-3.5 ${loading ? 'animate-spin text-primary' : ''}`} />
          </button>
        </>
      }
    >
      <div className="max-h-[320px] flex-1 overflow-y-auto p-1.5">
        {!current && loading ? (
          <div className="space-y-2.5 p-2.5" aria-busy="true">
            {Array.from({ length: 5 }, (_, i) => (
              <div key={i} className="space-y-1.5">
                <div className="flex items-center justify-between gap-4">
                  <div className="ui-skeleton h-3.5 w-2/5" />
                  <div className="ui-skeleton h-3.5 w-14" />
                </div>
                <div className="ui-skeleton h-2.5 w-4/5" />
              </div>
            ))}
          </div>
        ) : !current && errMsg ? (
          <div className="flex flex-col items-center justify-center gap-2 px-4 py-8 text-center">
            <div className="text-[13px] font-medium text-body">暂时无法获取 GitHub Trending</div>
            <div className="max-w-sm text-[12px] text-muted">{errMsg}</div>
            <button type="button" onClick={() => fetchSince(since, true)} className="ui-btn mt-1 h-7 text-[12px]">
              <RefreshCw className="h-3 w-3" /> 重试
            </button>
          </div>
        ) : !current || current.items.length === 0 ? (
          <div className="px-3 py-8 text-center text-[12px] text-muted">暂无 {periodLabel} 热门仓库数据</div>
        ) : (
          <div ref={listRef} className="grid gap-0.5 @[620px]:grid-cols-2">
            {current.items.slice(0, 12).map((repo, i) => (
              <a
                key={repo.full_name}
                href={repo.url}
                target="_blank"
                rel="noopener noreferrer"
                className="ui-row-hover group flex min-w-0 items-start gap-2.5 rounded-lg px-2.5 py-2"
              >
                <span
                  className={`w-4 shrink-0 pt-0.5 text-right font-mono text-[11px] tabular-nums ${
                    i < 3 ? 'font-semibold text-primary' : 'text-muted-soft'
                  }`}
                >
                  {i + 1}
                </span>
                <span className="min-w-0 flex-1">
                  <span className="flex items-center justify-between gap-2">
                    <span className="min-w-0 truncate text-[13px] text-muted">
                      {repo.author}
                      <span className="mx-0.5 text-muted-soft">/</span>
                      <span className="font-semibold text-ink transition-colors duration-[var(--duration-fast)] group-hover:text-primary">{repo.name}</span>
                    </span>
                    {repo.period_stars > 0 && (
                      <span
                        className="inline-flex shrink-0 items-center gap-1 rounded bg-tone-warn-soft/75 px-1.5 py-px font-mono text-[11px] font-medium tabular-nums text-tone-warn"
                        title={`${periodLabel}新增 ${repo.period_stars.toLocaleString('en-US')} Star`}
                      >
                        <Star className="h-2.5 w-2.5 fill-current" />+{fmtCount(repo.period_stars)}
                      </span>
                    )}
                  </span>
                  {repo.description && <span className="mt-0.5 block truncate text-[12px] text-muted">{repo.description}</span>}
                  <span className="mt-1 flex flex-wrap items-center gap-x-3 gap-y-0.5 text-[11px] text-muted-soft">
                    {repo.language && (
                      <span className="inline-flex items-center gap-1.5 truncate">
                        <span
                          className="h-2 w-2 shrink-0 rounded-full"
                          style={{ backgroundColor: repo.language_color || 'var(--color-tone-muted)' }}
                        />
                        {repo.language}
                      </span>
                    )}
                    <span className="inline-flex items-center gap-1 font-mono tabular-nums">
                      <Star className="h-3 w-3" />
                      {fmtCount(repo.stars)}
                    </span>
                    {repo.forks > 0 && (
                      <span className="inline-flex items-center gap-1 font-mono tabular-nums">
                        <GitFork className="h-3 w-3" />
                        {fmtCount(repo.forks)}
                      </span>
                    )}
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
