import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { ExternalLink, Headphones, Loader2, MoreHorizontal, Pin, Quote, RefreshCw, Search, Video, X } from 'lucide-react'
import { fmtAgo } from '@workbench/ui'
import { useLiveEvent, useShell } from './runtime'
import { collectApi, hostOf, itemTitle, openCollectItem, resolveRSSArticle, type CollectItem } from './api'
import { excerptPlain, TagChip, useCollectTags } from './tags'

function starredTitle(it: CollectItem): string {
  if (it.kind === 'text') {
    const t = it.title.trim()
    if (t) return t
    return excerptPlain(it) || '未命名摘抄'
  }
  return itemTitle(it)
}

function starredFeed(it: CollectItem): string {
  if (it.kind === 'text') {
    const site = typeof it.meta?.site === 'string' ? it.meta.site.trim() : ''
    if (site) return site
    const lbl = it.source_label.trim()
    const t = it.title.trim()
    if (lbl && t && lbl.startsWith(t + ' · ')) return lbl.slice(t.length + 3).trim()
    if (lbl && lbl !== t) return lbl
    return hostOf(it.url) || '阅读'
  }
  return it.source_label || (typeof it.meta?.site === 'string' ? it.meta.site : '') || hostOf(it.url) || '阅读'
}

/**
 * Middle column of 阅读 › 收藏 (#rss/starred, the reader's rss.collected.list slot): mirrors the
 * reader's article list so titles, excerpts, notes and tags read clearly in the narrow pane. An item
 * opens its local article in the reader, or its 收藏 detail when this device does not have it.
 */
export function StarredList({ activeArticleId, openArticle }: { activeArticleId: string; openArticle: (articleId: string, opts: { video: boolean }) => void }) {
  const { notify } = useShell()
  const [activeId, setActiveId] = useState('')
  // The item of the article the reader opened (also when it was opened from elsewhere).
  useEffect(() => {
    if (!activeArticleId) {
      setActiveId('')
      return
    }
    let live = true
    collectApi.lookupRSS([activeArticleId]).then(
      (r) => {
        const cid = r.found[activeArticleId]
        if (live && cid) setActiveId((cur) => cur || cid)
      },
      () => {},
    )
    return () => {
      live = false
    }
  }, [activeArticleId])
  const onOpen = useCallback(
    async (it: CollectItem) => {
      setActiveId(it.id)
      const aid = await resolveRSSArticle(it)
      if (!aid) {
        notify('本机阅读里没有这篇文章（未订阅该源或已被清理），已打开收藏详情')
        openCollectItem(it.id)
        return
      }
      openArticle(aid, { video: it.kind === 'video' })
    },
    [notify, openArticle],
  )
  const tags = useCollectTags()
  const tagMap = useMemo(() => new Map(tags.map((t) => [t.id, t])), [tags])
  const [q, setQ] = useState('')
  const [query, setQuery] = useState('')
  const [items, setItems] = useState<CollectItem[] | null>(null)
  const [next, setNext] = useState('')
  const [loading, setLoading] = useState(false)
  const [error, setError] = useState('')
  const seq = useRef(0)
  const scroller = useRef<HTMLDivElement | null>(null)
  const sentinel = useRef<HTMLDivElement | null>(null)

  useEffect(() => {
    const t = setTimeout(() => setQuery(q), 250)
    return () => clearTimeout(t)
  }, [q])

  const load = useCallback(async () => {
    const n = ++seq.current
    setLoading(true)
    setError('')
    try {
      const r = await collectApi.list({ source: 'rss', q: query.trim() || undefined, limit: 60 })
      if (n !== seq.current) return
      setItems(r.items)
      setNext(r.next)
    } catch (e: any) {
      if (n !== seq.current) return
      setItems((p) => p ?? [])
      setError(e.message || '加载失败')
    } finally {
      if (n === seq.current) setLoading(false)
    }
  }, [query])

  const loadMore = useCallback(async () => {
    if (loading || !next) return
    const n = seq.current
    setLoading(true)
    try {
      const r = await collectApi.list({ source: 'rss', q: query.trim() || undefined, limit: 60, cursor: next })
      if (n !== seq.current) return
      setItems((p) => [...(p || []), ...r.items.filter((x: CollectItem) => !p?.some((y) => y.id === x.id))])
      setNext(r.next)
    } catch (e: any) {
      if (n === seq.current) setError(e.message || '加载失败')
    } finally {
      if (n === seq.current) setLoading(false)
    }
  }, [loading, next, query])

  useEffect(() => {
    void load()
  }, [load])

  useLiveEvent((m) => {
    if (m.type === 'collect.changed' || m.type === 'reset') void load()
  })

  useEffect(() => {
    const el = sentinel.current
    if (!el || !next) return
    const io = new IntersectionObserver((e) => e[0].isIntersecting && void loadMore(), { root: scroller.current, rootMargin: '400px' })
    io.observe(el)
    return () => io.disconnect()
  }, [next, loadMore])

  useEffect(() => {
    if (!activeId) return
    scroller.current?.querySelector<HTMLElement>(`[data-id="${activeId}"]`)?.scrollIntoView({ block: 'nearest' })
  }, [activeId])

  return (
    <section aria-label="收藏列表" className="flex h-full min-w-0 flex-col border-r border-hairline bg-canvas">
      <header className="shrink-0 space-y-2 border-b border-hairline px-3 pb-2.5 pt-3">
        <div className="flex items-center gap-1">
          <h2 className="min-w-0 flex-1 truncate text-[15px] font-semibold text-ink">收藏</h2>
          <button
            type="button"
            className="ui-icon-btn"
            title="在「收藏」模块中管理"
            aria-label="在收藏模块中管理"
            onClick={() => (window.location.hash = '#collect/source:rss')}
          >
            <ExternalLink className="h-4 w-4" />
          </button>
          <button type="button" className="ui-icon-btn" title="刷新列表" aria-label="刷新列表" onClick={() => void load()} disabled={loading}>
            <RefreshCw className={`h-4 w-4 ${loading ? 'animate-spin' : ''}`} />
          </button>
        </div>
        <div className="flex items-center gap-2">
          <label className="relative block min-w-0 flex-1">
            <Search className="pointer-events-none absolute left-2.5 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-muted-soft" />
            <input
              id="rss-search"
              value={q}
              onChange={(e) => setQ(e.target.value)}
              placeholder="搜索标题、摘抄、备注、标签  /"
              className="ui-input ui-input-sm h-8 pl-7 pr-7"
              aria-label="搜索收藏"
            />
            {q && (
              <button type="button" aria-label="清除搜索" onClick={() => setQ('')} className="absolute right-2 top-1/2 -translate-y-1/2 text-muted-soft hover:text-ink">
                <X className="h-3.5 w-3.5" />
              </button>
            )}
          </label>
        </div>
      </header>

      <div ref={scroller} className="min-h-0 flex-1 overflow-y-auto">
        {items === null ? (
          <div className="space-y-4 p-4" aria-busy="true">
            {Array.from({ length: 6 }, (_, i) => (
              <div key={i} className="space-y-2">
                <div className="ui-skeleton h-4 w-5/6" />
                <div className="ui-skeleton h-3 w-2/3" />
              </div>
            ))}
          </div>
        ) : error && items.length === 0 ? (
          <div className="px-4 py-10 text-center text-[12px] text-tone-error">{error}</div>
        ) : items.length === 0 ? (
          <div className="px-4 py-12 text-center text-[13px] text-muted">{query.trim() ? '没有匹配的收藏' : '还没有从阅读收藏的文章或摘抄'}</div>
        ) : (
          <ul>
            {items.map((it) => {
              const active = it.id === activeId
              const isExcerpt = it.kind === 'text'
              const title = starredTitle(it)
              const excerpt = isExcerpt ? excerptPlain(it) : ''
              const feed = starredFeed(it)
              const cover = !isExcerpt && typeof it.meta?.cover === 'string' ? it.meta.cover : ''
              const itemTags = it.tag_ids.map((id) => tagMap.get(id)).filter((t): t is NonNullable<typeof t> => !!t)

              return (
                <li key={it.id} data-id={it.id}>
                  <div
                    role="button"
                    tabIndex={0}
                    onClick={() => onOpen(it)}
                    onKeyDown={(e) => {
                      if (e.key === 'Enter' || e.key === ' ') {
                        e.preventDefault()
                        onOpen(it)
                      }
                    }}
                    aria-current={active ? 'true' : undefined}
                    className={`group relative flex w-full cursor-pointer gap-3 border-b border-hairline-soft px-4 py-3 text-left transition-colors ${active ? 'bg-primary-soft' : 'hover:bg-surface'}`}
                  >
                    <div className="min-w-0 flex-1">
                      <div className="flex items-start gap-1.5">
                        {it.pinned && <Pin className="mt-1 h-3 w-3 shrink-0 fill-current text-tone-warn" aria-label="已置顶" />}
                        <div className="line-clamp-2 min-w-0 flex-1 text-[13.5px] font-medium leading-snug text-ink">{title}</div>
                      </div>

                      {isExcerpt && excerpt && excerpt !== title ? (
                        <p className="mt-1.5 line-clamp-2 border-l-2 border-hairline-strong pl-2 text-[12px] leading-relaxed text-muted">{excerpt}</p>
                      ) : !isExcerpt && it.content ? (
                        <p className="mt-1 line-clamp-2 text-[12px] leading-relaxed text-muted">{it.content}</p>
                      ) : null}

                      {it.note && <p className="mt-1 line-clamp-1 text-[12px] text-tone-info">“{it.note}”</p>}

                      {itemTags.length > 0 && (
                        <div className="mt-1.5 flex flex-wrap items-center gap-1" onClick={(e) => e.stopPropagation()}>
                          {itemTags.slice(0, 3).map((t) => (
                            <TagChip key={t.id} tag={t} onClick={() => (window.location.hash = '#collect/tag:' + t.id)} />
                          ))}
                          {itemTags.length > 3 && <span className="text-[11px] text-muted-soft">+{itemTags.length - 3}</span>}
                        </div>
                      )}

                      <div className="mt-1.5 flex items-center gap-1.5 text-[11px] text-muted-soft">
                        {isExcerpt && (
                          <span className="inline-flex shrink-0 items-center gap-0.5 rounded-sm bg-surface-strong px-1 py-px text-[10.5px] text-muted">
                            <Quote className="h-2.5 w-2.5" />
                            摘抄
                          </span>
                        )}
                        <span className="truncate">{feed}</span>
                        <span>·</span>
                        <span className="shrink-0">{fmtAgo(it.created_at)}</span>
                        {it.kind === 'video' && <Video className="h-3 w-3 shrink-0 text-muted" aria-label="视频" />}
                        {it.kind === 'audio' && <Headphones className="h-3 w-3 shrink-0 text-muted" aria-label="播客音频" />}
                        <button
                          type="button"
                          title="编辑收藏（标签、备注、详情）"
                          aria-label="编辑收藏"
                          onClick={(e) => {
                            e.stopPropagation()
                            openCollectItem(it.id)
                          }}
                          className="ml-auto inline-flex shrink-0 items-center rounded p-0.5 text-muted-soft opacity-70 transition-opacity hover:bg-surface-strong hover:text-ink focus-visible:opacity-100 sm:opacity-0 sm:group-hover:opacity-100"
                        >
                          <MoreHorizontal className="h-3.5 w-3.5" />
                        </button>
                      </div>
                    </div>

                    {cover && (
                      <img
                        src={cover}
                        alt=""
                        loading="lazy"
                        referrerPolicy="no-referrer"
                        className="mt-0.5 h-14 w-14 shrink-0 rounded object-cover"
                        onError={(e) => (e.currentTarget.style.display = 'none')}
                      />
                    )}
                  </div>
                </li>
              )
            })}
          </ul>
        )}

        <div ref={sentinel} className="flex h-12 items-center justify-center text-[12px] text-muted-soft">
          {loading && items !== null && <Loader2 className="h-4 w-4 animate-spin" />}
          {!next && items && items.length > 0 && '没有更多了'}
        </div>
      </div>
    </section>
  )
}
