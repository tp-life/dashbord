import { useCallback, useEffect, useMemo, useState } from 'react'
import { Loader2, RefreshCw, Star } from 'lucide-react'
import { useShell } from '../shell/context'
import { useLiveEvent } from '../shell/live'
import { Segmented } from '../ui/kit'
import { startPolling } from '../hooks/usePolling'
import { articleTitle, rssApi, type Article, type Selection } from '@workbench-modules/rss/api'
import { BOARD_SHORT, fmtPct, fmtPrice, marketApi, toneText, useStarred, type Quote, type Watch } from '@workbench-modules/market/api'
import { goMobile, type ReadTab } from './route'

type Filter = 'unread' | 'all' | 'starred'

const FILTER_KEY = 'dashbord_mobile_read_filter'

function relTime(iso: string): string {
  const d = new Date(iso)
  const mins = Math.floor((Date.now() - d.getTime()) / 60000)
  if (mins < 1) return '刚刚'
  if (mins < 60) return `${mins} 分钟前`
  if (mins < 24 * 60) return `${Math.floor(mins / 60)} 小时前`
  if (mins < 7 * 24 * 60) return `${Math.floor(mins / 1440)} 天前`
  return d.toLocaleDateString('zh-CN', { month: 'numeric', day: 'numeric' })
}

function loadFilter(): Filter {
  try {
    const v = localStorage.getItem(FILTER_KEY)
    if (v === 'all' || v === 'starred' || v === 'unread') return v
  } catch {
    // ignore
  }
  return 'unread'
}

/** 阅读: RSS articles and the 行情 watchlist. */
export function ReadPage({ tab }: { tab: ReadTab }) {
  return (
    <div className="flex flex-col gap-3">
      <div className="self-start">
        <Segmented<ReadTab>
          options={[
            { value: 'articles', label: '文章' },
            { value: 'market', label: '行情' },
          ]}
          value={tab}
          onChange={(t) => goMobile({ page: 'read', tab: t })}
        />
      </div>
      {tab === 'articles' ? <ArticleListView /> : <WatchlistView />}
    </div>
  )
}

function ArticleListView() {
  const { notify } = useShell()
  const [filter, setFilter] = useState<Filter>(loadFilter)
  const [items, setItems] = useState<Article[] | null>(null)
  const [next, setNext] = useState('')
  const [err, setErr] = useState('')
  const [more, setMore] = useState(false)
  const [refreshing, setRefreshing] = useState(false)

  const selection: Selection = useMemo(() => ({ kind: filter }), [filter])

  const load = useCallback(async () => {
    try {
      const r = await rssApi.articles({ selection, unreadOnly: false, q: '' }, undefined, 30)
      setItems(r.articles)
      setNext(r.next)
      setErr('')
    } catch (e: any) {
      setErr(e.message)
    }
  }, [selection])

  useEffect(() => {
    setItems(null)
    void load()
    try {
      localStorage.setItem(FILTER_KEY, filter)
    } catch {
      // ignore
    }
  }, [filter, load])

  useLiveEvent((m) => {
    // New articles land at the top; refresh only the first page so scrolling is not reset.
    if (m.type === 'rss.changed' && items && items.length <= 30) void load()
  })

  const loadMore = async () => {
    if (!next) return
    setMore(true)
    try {
      const r = await rssApi.articles({ selection, unreadOnly: false, q: '' }, next, 30)
      setItems((cur) => [...(cur || []), ...r.articles.filter((a) => !(cur || []).some((c) => c.id === a.id))])
      setNext(r.next)
    } catch (e: any) {
      notify(e.message || '加载失败', true)
    } finally {
      setMore(false)
    }
  }

  const refresh = async () => {
    setRefreshing(true)
    try {
      const r = await rssApi.refresh()
      notify(r.added ? `新增 ${r.added} 篇文章` : '没有新文章')
      await load()
    } catch (e: any) {
      notify(e.message || '刷新失败', true)
    } finally {
      setRefreshing(false)
    }
  }

  return (
    <>
      <div className="flex items-center justify-between gap-2">
        <Segmented<Filter>
          options={[
            { value: 'unread', label: '未读' },
            { value: 'all', label: '全部' },
            { value: 'starred', label: '星标' },
          ]}
          value={filter}
          onChange={setFilter}
        />
        <button type="button" onClick={refresh} disabled={refreshing} className="ui-btn h-9 px-3" aria-label="抓取新文章">
          <RefreshCw className={`h-4 w-4 ${refreshing ? 'animate-spin' : ''}`} />
        </button>
      </div>

      {err && !items ? (
        <div className="mt-10 text-center text-[14px] text-tone-error">{err}</div>
      ) : !items ? (
        <div className="mt-16 flex justify-center text-muted">
          <Loader2 className="h-5 w-5 animate-spin" />
        </div>
      ) : items.length === 0 ? (
        <div className="mt-12 text-center text-[14px] text-muted">{filter === 'unread' ? '全部读完了' : filter === 'starred' ? '还没有星标文章' : '还没有文章'}</div>
      ) : (
        <ul className="ui-card divide-y divide-hairline-soft overflow-hidden">
          {items.map((a) => (
            <li key={a.id}>
              <button type="button" onClick={() => goMobile({ page: 'article', id: a.id })} className="flex w-full gap-3 px-4 py-3 text-left active:bg-surface-strong">
                <div className="min-w-0 flex-1">
                  <div className={`line-clamp-2 text-[15px] leading-snug ${a.read ? 'text-muted' : 'font-medium text-ink'}`}>{articleTitle(a)}</div>
                  <div className="mt-1 flex items-center gap-1.5 text-[12px] text-muted">
                    {a.starred && <Star className="h-3 w-3 fill-current text-tone-warn" />}
                    <span className="truncate">{a.feed_title}</span>
                    <span className="shrink-0">· {relTime(a.published_at || a.sort_at)}</span>
                  </div>
                </div>
                {a.image && (
                  <img src={a.image} alt="" loading="lazy" referrerPolicy="no-referrer" className="h-16 w-16 shrink-0 rounded-lg bg-surface-strong object-cover" />
                )}
              </button>
            </li>
          ))}
        </ul>
      )}
      {items && next && (
        <button type="button" onClick={loadMore} disabled={more} className="ui-btn mx-auto">
          {more && <Loader2 className="h-4 w-4 animate-spin" />}
          加载更多
        </button>
      )}
    </>
  )
}

function WatchlistView() {
  const { items: watch } = useStarred()
  const [quotes, setQuotes] = useState<Record<string, Quote>>({})
  const [at, setAt] = useState<Date | null>(null)
  const [err, setErr] = useState('')
  const refs = useMemo(() => (watch || []).map((w) => w.ref), [watch])
  const key = refs.join(',')

  useEffect(() => {
    if (!key) return
    let alive = true
    const load = () =>
      marketApi.quotes(key.split(',')).then(
        (r) => {
          if (!alive) return
          setQuotes((cur) => {
            const n = { ...cur }
            for (const q of r.items) n[q.ref] = q
            return n
          })
          setAt(new Date())
          setErr(r.errors?.length && !r.items.length ? r.errors[0] : '')
        },
        (e) => alive && setErr(e.message),
      )
    const stop = startPolling(load, 15000)
    return () => {
      alive = false
      stop()
    }
  }, [key])

  if (!watch) {
    return (
      <div className="mt-16 flex justify-center text-muted">
        <Loader2 className="h-5 w-5 animate-spin" />
      </div>
    )
  }
  if (watch.length === 0) return <div className="mt-12 text-center text-[14px] text-muted">自选为空，请在桌面版「行情」中添加</div>

  const groups: { board: Watch['board']; items: Watch[] }[] = []
  for (const w of watch) {
    const g = groups.find((x) => x.board === w.board)
    if (g) g.items.push(w)
    else groups.push({ board: w.board, items: [w] })
  }

  return (
    <div className="flex flex-col gap-3">
      {err && <div className="rounded-lg bg-tone-error-soft px-3 py-2 text-[13px] text-tone-error">{err}</div>}
      {groups.map((g) => (
        <div key={g.board}>
          <div className="mb-1.5 px-1 text-[12px] font-medium text-muted">{BOARD_SHORT[g.board]}</div>
          <ul className="ui-card divide-y divide-hairline-soft overflow-hidden">
            {g.items.map((w) => {
              const q = quotes[w.ref]
              return (
                <li key={w.ref} className="flex items-center gap-3 px-4 py-3">
                  <div className="min-w-0 flex-1">
                    <div className="truncate text-[15px] text-ink">{q?.name || w.name}</div>
                    <div className="truncate font-mono text-[11.5px] text-muted">{q?.code || w.ref}</div>
                  </div>
                  <div className={`font-mono text-[15px] tabular-nums ${q ? toneText(q.change_pct) : 'text-muted'}`}>{q ? fmtPrice(q, q.price) : '—'}</div>
                  <div
                    className={`min-w-[76px] rounded-md px-2 py-1 text-right font-mono text-[13px] font-medium tabular-nums ${
                      !q || !q.price ? 'bg-surface-strong text-muted' : q.change_pct > 0 ? 'bg-rise text-on-primary' : q.change_pct < 0 ? 'bg-fall text-on-primary' : 'bg-surface-strong text-muted'
                    }`}
                  >
                    {q ? fmtPct(q.change_pct, q.price > 0) : '—'}
                  </div>
                </li>
              )
            })}
          </ul>
        </div>
      ))}
      {at && <div className="text-center text-[11.5px] text-muted">每 15 秒刷新 · 更新于 {at.toLocaleTimeString('zh-CN', { hour12: false })}</div>}
    </div>
  )
}
