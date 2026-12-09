import { useEffect, useRef } from 'react'
import { Bookmark, CheckCheck, Headphones, Loader2, RefreshCw, Search, Star, Video, Volume2, X } from 'lucide-react'
import { useAudioPlayer } from '../../shell/audio'
import { useViewLater } from '../../shell/later'
import { useFeatures } from '../../shell/features'
import { CollectedMark } from '../collect/Button'
import { useVideoPlayer } from '../../shell/video'
import { fmtAgo } from '../../workbench/shared'
import { articleTitle, type Article } from './api'

export interface ListState {
  items: Article[] | null
  next: string
  loading: boolean
  error?: string
}

/** Middle column: the articles of the current selection, newest first, loading more on scroll. */
export function ArticleList({
  title,
  state,
  activeId,
  unreadOnly,
  showUnreadToggle,
  q,
  hasNew,
  refreshing,
  onQ,
  onUnreadOnly,
  onOpen,
  onMore,
  onMarkAll,
  onRefresh,
  onShowNew,
}: {
  title: string
  state: ListState
  activeId: string
  unreadOnly: boolean
  showUnreadToggle: boolean
  q: string
  hasNew: boolean
  refreshing: boolean
  onQ: (v: string) => void
  onUnreadOnly: (v: boolean) => void
  onOpen: (a: Article) => void
  onMore: () => void
  onMarkAll: () => void
  onRefresh: () => void
  onShowNew: () => void
}) {
  const scroller = useRef<HTMLDivElement | null>(null)
  const sentinel = useRef<HTMLDivElement | null>(null)
  const { track, status } = useAudioPlayer()
  const { track: videoTrack, mode: videoMode, isPlaying: videoPlaying } = useVideoPlayer()
  const { isLater } = useViewLater()
  const collectOn = useFeatures().enabled('collect')

  // Infinite scroll: load the next page when the sentinel comes into view.
  useEffect(() => {
    const el = sentinel.current
    if (!el || !state.next) return
    const io = new IntersectionObserver((e) => e[0].isIntersecting && onMore(), { root: scroller.current, rootMargin: '400px' })
    io.observe(el)
    return () => io.disconnect()
  }, [state.next, onMore])

  // Keep the active row visible (keyboard navigation).
  useEffect(() => {
    scroller.current?.querySelector<HTMLElement>(`[data-id="${activeId}"]`)?.scrollIntoView({ block: 'nearest' })
  }, [activeId])

  return (
    <section aria-label="文章列表" className="flex h-full min-w-0 flex-col border-r border-hairline bg-canvas">
      <header className="shrink-0 space-y-2 border-b border-hairline px-3 pb-2.5 pt-3">
        <div className="flex items-center gap-1">
          <h2 className="min-w-0 flex-1 truncate text-[15px] font-semibold text-ink" title={title}>
            {title}
          </h2>
          <button type="button" className="ui-icon-btn" title="全部标为已读" aria-label="全部标为已读" onClick={onMarkAll}>
            <CheckCheck className="h-4 w-4" />
          </button>
          <button type="button" className="ui-icon-btn" title="立即刷新 (r)" aria-label="立即刷新" onClick={onRefresh} disabled={refreshing}>
            <RefreshCw className={`h-4 w-4 ${refreshing ? 'animate-spin' : ''}`} />
          </button>
        </div>
        <div className="flex items-center gap-2">
          <label className="relative block min-w-0 flex-1">
            <Search className="pointer-events-none absolute left-2.5 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-muted-soft" />
            <input id="rss-search" value={q} onChange={(e) => onQ(e.target.value)} placeholder="搜索标题、摘要、作者  /" className="ui-input ui-input-sm h-8 pl-7 pr-7" aria-label="搜索文章" />
            {q && (
              <button type="button" aria-label="清除搜索" onClick={() => onQ('')} className="absolute right-2 top-1/2 -translate-y-1/2 text-muted-soft hover:text-ink">
                <X className="h-3.5 w-3.5" />
              </button>
            )}
          </label>
          {showUnreadToggle && (
            <div className="inline-flex h-8 shrink-0 items-center rounded-md border border-hairline bg-surface-sunken p-0.5 text-[12px]" role="tablist">
              {[
                [true, '未读'],
                [false, '全部'],
              ].map(([v, label]) => (
                <button
                  key={String(v)}
                  type="button"
                  role="tab"
                  aria-selected={unreadOnly === v}
                  onClick={() => onUnreadOnly(v as boolean)}
                  className={`h-full rounded-[5px] px-2 ${unreadOnly === v ? 'bg-canvas font-medium text-ink shadow-sm' : 'text-muted hover:text-ink'}`}
                >
                  {label as string}
                </button>
              ))}
            </div>
          )}
        </div>
      </header>
      {hasNew && (
        <button type="button" onClick={onShowNew} className="shrink-0 border-b border-hairline bg-primary-soft py-1.5 text-[12px] font-medium text-primary-ink hover:underline">
          有新文章，点击查看
        </button>
      )}
      <div ref={scroller} className="min-h-0 flex-1 overflow-y-auto">
        {state.items === null ? (
          <div className="space-y-4 p-4" aria-busy="true">
            {Array.from({ length: 6 }, (_, i) => (
              <div key={i} className="space-y-2">
                <div className="ui-skeleton h-4 w-5/6" />
                <div className="ui-skeleton h-3 w-2/3" />
              </div>
            ))}
          </div>
        ) : state.error && state.items.length === 0 ? (
          <div className="px-4 py-10 text-center text-[12px] text-tone-error">{state.error}</div>
        ) : state.items.length === 0 ? (
          <div className="px-4 py-12 text-center text-[13px] text-muted">{q ? '没有匹配的文章' : unreadOnly || title === '未读' ? '没有未读文章 🎉' : '这里还没有文章'}</div>
        ) : (
          <ul>
            {state.items.map((a) => {
              const active = a.id === activeId
              const isAudioTrack = track?.articleId === a.id
              const isPlaying = isAudioTrack && status === 'playing'
              const isVideoTrack = videoTrack?.articleId === a.id
              const isVideoFloating = isVideoTrack && videoMode !== 'inline'
              return (
                <li key={a.id} data-id={a.id}>
                  <button
                    type="button"
                    onClick={() => onOpen(a)}
                    aria-current={active ? 'true' : undefined}
                    className={`relative flex w-full gap-3 border-b border-hairline-soft px-4 py-3 text-left ${active ? 'bg-primary-soft' : 'hover:bg-surface'}`}
                  >
                    {!a.read && <span aria-label="未读" className="absolute left-1.5 top-[18px] h-1.5 w-1.5 rounded-full bg-primary" />}
                    <div className="min-w-0 flex-1">
                      <div className={`line-clamp-2 text-[13.5px] leading-snug ${a.read ? 'text-muted' : 'font-medium text-ink'}`}>{articleTitle(a)}</div>
                      {a.summary && <p className="mt-1 line-clamp-2 text-[12px] leading-relaxed text-muted">{a.summary}</p>}
                      <div className="mt-1.5 flex items-center gap-1.5 text-[11px] text-muted-soft">
                        <span className="truncate">{a.feed_title}</span>
                        <span>·</span>
                        <span className="shrink-0">{fmtAgo(a.published_at || a.sort_at)}</span>
                        {isAudioTrack ? (
                          <span
                            className={`inline-flex shrink-0 items-center gap-1 rounded-sm px-1 text-[10.5px] font-medium ${
                              isPlaying ? 'bg-primary-soft text-primary-ink' : 'bg-surface-strong text-muted'
                            }`}
                          >
                            <Volume2 className={`h-2.5 w-2.5 ${isPlaying ? 'animate-pulse' : ''}`} />
                            {isPlaying ? '播放中' : '已暂停'}
                          </span>
                        ) : a.audio ? (
                          <Headphones className="h-3 w-3 shrink-0 text-muted" aria-label="含播客音频" />
                        ) : isVideoTrack ? (
                          <span
                            className={`inline-flex shrink-0 items-center gap-1 rounded-sm px-1 text-[10.5px] font-medium ${
                              videoPlaying || isVideoFloating ? 'bg-primary-soft text-primary-ink' : 'bg-surface-strong text-muted'
                            }`}
                          >
                            <Video className="h-2.5 w-2.5" />
                            {isVideoFloating ? '小屏中' : videoPlaying ? '播放中' : '已打开'}
                          </span>
                        ) : a.media_kind === 'video' ? (
                          <Video className="h-3 w-3 shrink-0 text-muted" aria-label="视频" />
                        ) : null}
                        {isLater(a.id) && <Bookmark className="h-3 w-3 shrink-0 fill-current text-primary" aria-label="稍后查看" />}
                        {collectOn ? <CollectedMark rssArticleId={a.id} /> : a.starred && <Star className="h-3 w-3 shrink-0 fill-current text-tone-warn" aria-label="已收藏" />}
                      </div>
                    </div>
                    {a.image && (
                      <img src={a.image} alt="" loading="lazy" referrerPolicy="no-referrer" className="mt-0.5 h-14 w-14 shrink-0 rounded object-cover" onError={(e) => (e.currentTarget.style.display = 'none')} />
                    )}
                  </button>
                </li>
              )
            })}
          </ul>
        )}
        <div ref={sentinel} className="flex h-12 items-center justify-center text-[12px] text-muted-soft">
          {state.loading && state.items !== null && <Loader2 className="h-4 w-4 animate-spin" />}
          {!state.next && state.items && state.items.length > 0 && '没有更多了'}
        </div>
      </div>
    </section>
  )
}
