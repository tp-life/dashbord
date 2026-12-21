import { useMemo, useRef, useState } from 'react'
import {
  Bookmark,
  BookmarkCheck,
  BookOpen,
  Check,
  FileText,
  Headphones,
  Loader2,
  Maximize2,
  NotebookPen,
  Pause,
  PictureInPicture2,
  Play,
  RefreshCw,
  Video,
  X,
} from 'lucide-react'
import { useEscape } from '../hooks/useEscape'
import { articleTitle, openArticle, type Article } from '@workbench-modules/rss/api'
import { useAudioPlayer, type AudioTrack } from '../shell/audio'
import { useFeatures } from '../shell/features'
import { CollectButton } from '@workbench-modules/collect/Button'
import { useViewLater } from '../shell/later'
import { usePresence } from '../shell/motion'
import { useVideoPlayer, type VideoPlatform, type VideoTrack } from '../shell/video'
import { EmptyState, Segmented } from '../ui/kit'
import { fmtAgo } from '../workbench/shared'

type LaterFilter = 'all' | 'video' | 'audio' | 'article'

function classifyItem(a: Article): 'video' | 'audio' | 'article' {
  if (a.media_kind === 'video' && a.video_id) return 'video'
  if (a.audio) return 'audio'
  return 'article'
}

function parseVideoTrack(a: Article): VideoTrack | null {
  const raw = a.video_id || ''
  const idx = raw.indexOf(':')
  if (idx <= 0) return null
  const platform = raw.slice(0, idx)
  const videoId = raw.slice(idx + 1)
  if ((platform !== 'youtube' && platform !== 'bilibili') || !videoId) return null
  return {
    articleId: a.id,
    platform: platform as VideoPlatform,
    videoId,
    title: articleTitle(a),
    feedTitle: a.feed_title,
    articleUrl: a.url,
    image: a.image,
  }
}

function parseAudioTrack(a: Article): AudioTrack | null {
  if (!a.audio) return null
  return {
    articleId: a.id,
    audioUrl: a.audio,
    title: articleTitle(a),
    feedTitle: a.feed_title,
    feedId: a.feed_id,
    author: a.author,
    image: a.image,
    articleUrl: a.url,
  }
}

/** Top-bar button opening the global unified "稍后查看" drawer from any page. */
export function LaterTrayButton() {
  const { enabled } = useFeatures()
  const { count, open, toggleOpen } = useViewLater()
  const { track: audioTrack, status: audioStatus } = useAudioPlayer()
  const { track: videoTrack, isPlaying: videoPlaying } = useVideoPlayer()

  if (!enabled('rss')) return null

  const activeMedia = Boolean(audioTrack || videoTrack)
  const isPlayingNow = audioStatus === 'playing' || videoPlaying

  return (
    <button
      type="button"
      onClick={toggleOpen}
      aria-label={`稍后查看${count > 0 ? `（${count} 项）` : ''}`}
      aria-expanded={open}
      title={`稍后查看${count > 0 ? ` · ${count} 项待看/待听` : ''}`}
      className={`ui-icon-btn relative ${open ? 'bg-surface-strong text-ink' : ''}`}
    >
      <Bookmark className="h-4 w-4" strokeWidth={1.85} />
      {count > 0 ? (
        <span className="pointer-events-none absolute -right-0.5 -top-0.5 flex h-4 min-w-[16px] items-center justify-center rounded-full bg-primary px-1 font-mono text-[10px] font-semibold leading-none text-white ring-2 ring-canvas">
          {count > 99 ? '99+' : count}
        </span>
      ) : activeMedia ? (
        <span
          aria-hidden
          className={`pointer-events-none absolute right-1.5 top-1.5 h-2 w-2 rounded-full ring-2 ring-canvas ${
            isPlayingNow ? 'ui-live-dot bg-primary text-primary' : 'bg-muted-soft'
          }`}
        />
      ) : null}
    </button>
  )
}

/**
 * Global right-side slide-over drawer showing:
 * 1. Currently playing / paused media (podcast & video) with one-click save to "稍后查看" & controls
 * 2. Synced unified "稍后查看" queue across videos, podcasts, and articles
 */
export function LaterDrawer() {
  const { enabled } = useFeatures()
  const { items, loading, open, setOpen, isLater, setLater, toggleLater, refresh } = useViewLater()
  const audio = useAudioPlayer()
  const video = useVideoPlayer()
  const [filter, setFilter] = useState<LaterFilter>('all')
  const layerRef = useRef<HTMLDivElement | null>(null)
  const presence = usePresence(open, 180)

  useEscape(open, () => setOpen(false))

  const counts = useMemo(() => {
    let videoN = 0
    let audioN = 0
    let articleN = 0
    for (const it of items) {
      const k = classifyItem(it)
      if (k === 'video') videoN++
      else if (k === 'audio') audioN++
      else articleN++
    }
    return { all: items.length, video: videoN, audio: audioN, article: articleN }
  }, [items])

  const filtered = useMemo(() => {
    if (filter === 'all') return items
    return items.filter((a) => classifyItem(a) === filter)
  }, [items, filter])

  if (!enabled('rss') || !presence.mounted) return null

  const hasNowPlaying = Boolean(audio.track || video.track)

  return (
    <div
      ref={layerRef}
      data-state={presence.state}
      className="ui-overlay ui-overlay-drawer fixed inset-0 z-[60] flex justify-end"
      onMouseDown={(e) => {
        if (e.target === e.currentTarget) setOpen(false)
      }}
    >
      <aside
        role="dialog"
        aria-modal="true"
        aria-label="稍后查看"
        data-state={presence.state}
        className="ui-drawer flex h-full w-full max-w-[420px] flex-col border-l border-hairline bg-canvas shadow-2xl"
      >
        <header className="flex h-12 shrink-0 items-center justify-between gap-2 border-b border-hairline px-4">
          <div className="flex items-center gap-2">
            <Bookmark className="h-4 w-4 text-primary" />
            <h2 className="text-[14px] font-semibold text-ink">稍后查看</h2>
            <span className="rounded-full bg-surface-strong px-2 py-0.5 font-mono text-[11px] tabular-nums text-muted">
              {items.length}
            </span>
          </div>
          <div className="flex items-center gap-1">
            <button
              type="button"
              onClick={() => void refresh()}
              disabled={loading}
              title="刷新列表"
              aria-label="刷新列表"
              className="ui-icon-btn h-7 w-7"
            >
              <RefreshCw className={`h-3.5 w-3.5 ${loading ? 'animate-spin' : ''}`} />
            </button>
            <button
              type="button"
              onClick={() => setOpen(false)}
              title="关闭"
              aria-label="关闭"
              className="ui-icon-btn h-7 w-7"
            >
              <X className="h-4 w-4" />
            </button>
          </div>
        </header>

        <div className="min-h-0 flex-1 overflow-y-auto">
          {/* Currently Playing / Paused media pinned at top */}
          {hasNowPlaying && (
            <section className="border-b border-hairline bg-surface/60 px-4 py-3">
              <div className="ui-eyebrow mb-2">正在播放 / 暂停中</div>
              <div className="space-y-2">
                {video.track && (
                  <div className="flex items-center gap-2.5 rounded-xl border border-hairline bg-canvas p-2.5 shadow-xs">
                    <div className="relative flex h-10 w-14 shrink-0 items-center justify-center overflow-hidden rounded-md bg-black text-white">
                      {video.track.image ? (
                        <img src={video.track.image} alt="" referrerPolicy="no-referrer" className="h-full w-full object-cover" />
                      ) : (
                        <Video className="h-4 w-4" />
                      )}
                      <span className="absolute bottom-0.5 left-0.5 rounded bg-black/75 px-1 text-[9.5px] text-white">视频</span>
                    </div>
                    <div className="min-w-0 flex-1">
                      <div className="truncate text-[12.5px] font-medium text-ink" title={video.track.title}>
                        {video.track.title}
                      </div>
                      <div className="mt-0.5 flex items-center gap-1.5 text-[11px] text-muted">
                        <span className="truncate">{video.track.feedTitle || '视频'}</span>
                        <span>·</span>
                        <span className={video.isPlaying ? 'text-primary-ink font-medium' : ''}>
                          {video.suspended ? '已暂停' : video.isPlaying ? '播放中' : '已加载'}
                        </span>
                      </div>
                    </div>
                    <div className="flex shrink-0 items-center gap-0.5">
                      <button
                        type="button"
                        onClick={() => {
                          video.toMini(true)
                          if (video.suspended) video.resume()
                          setOpen(false)
                        }}
                        title="小屏播放"
                        aria-label="小屏播放"
                        className="ui-icon-btn h-7 w-7"
                      >
                        <PictureInPicture2 className="h-3.5 w-3.5" />
                      </button>
                      <button
                        type="button"
                        onClick={() => {
                          video.toExpanded()
                          if (video.suspended) video.resume()
                          setOpen(false)
                        }}
                        title="当前页放大播放"
                        aria-label="当前页放大播放"
                        className="ui-icon-btn h-7 w-7 hover:!text-primary"
                      >
                        <Maximize2 className="h-3.5 w-3.5" />
                      </button>
                      <button
                        type="button"
                        onClick={() => void toggleLater(video.track!.articleId, '稍后播放')}
                        title={isLater(video.track.articleId) ? '已在稍后查看中（点击移出）' : '加入稍后播放（多端同步）'}
                        aria-label={isLater(video.track.articleId) ? '移出稍后查看' : '加入稍后播放'}
                        className={`ui-icon-btn h-7 w-7 ${isLater(video.track.articleId) ? '!text-primary' : ''}`}
                      >
                        {isLater(video.track.articleId) ? <BookmarkCheck className="h-3.5 w-3.5" /> : <Bookmark className="h-3.5 w-3.5" />}
                      </button>
                    </div>
                  </div>
                )}

                {audio.track && (
                  <div className="flex items-center gap-2.5 rounded-xl border border-hairline bg-canvas p-2.5 shadow-xs">
                    <div className="relative flex h-10 w-10 shrink-0 items-center justify-center overflow-hidden rounded-lg bg-primary-soft text-primary">
                      {audio.track.image ? (
                        <img src={audio.track.image} alt="" referrerPolicy="no-referrer" className="h-full w-full object-cover" />
                      ) : (
                        <Headphones className="h-4 w-4" />
                      )}
                    </div>
                    <div className="min-w-0 flex-1">
                      <div className="truncate text-[12.5px] font-medium text-ink" title={audio.track.title}>
                        {audio.track.title}
                      </div>
                      <div className="mt-0.5 flex items-center gap-1.5 text-[11px] text-muted">
                        <span className="truncate">{audio.track.feedTitle || '播客'}</span>
                        <span>·</span>
                        <span className={audio.status === 'playing' ? 'text-primary-ink font-medium' : ''}>
                          {audio.status === 'playing' ? '播放中' : audio.status === 'loading' ? '加载中' : '已暂停'}
                        </span>
                      </div>
                    </div>
                    <div className="flex shrink-0 items-center gap-0.5">
                      <button
                        type="button"
                        onClick={audio.toggle}
                        title={audio.status === 'playing' ? '暂停播客' : '继续播放播客'}
                        aria-label={audio.status === 'playing' ? '暂停播客' : '继续播放播客'}
                        className="ui-icon-btn h-7 w-7 !text-primary"
                      >
                        {audio.status === 'loading' ? (
                          <Loader2 className="h-3.5 w-3.5 animate-spin" />
                        ) : audio.status === 'playing' ? (
                          <Pause className="h-3.5 w-3.5" />
                        ) : (
                          <Play className="h-3.5 w-3.5" />
                        )}
                      </button>
                      <button
                        type="button"
                        onClick={() => void toggleLater(audio.track!.articleId, '稍后播放')}
                        title={isLater(audio.track.articleId) ? '已在稍后查看中（点击移出）' : '加入稍后播放（多端同步）'}
                        aria-label={isLater(audio.track.articleId) ? '移出稍后查看' : '加入稍后播放'}
                        className={`ui-icon-btn h-7 w-7 ${isLater(audio.track.articleId) ? '!text-primary' : ''}`}
                      >
                        {isLater(audio.track.articleId) ? <BookmarkCheck className="h-3.5 w-3.5" /> : <Bookmark className="h-3.5 w-3.5" />}
                      </button>
                    </div>
                  </div>
                )}
              </div>
            </section>
          )}

          {/* Filter Tabs */}
          <div className="sticky top-0 z-10 border-b border-hairline bg-canvas/95 px-4 py-2.5 backdrop-blur-xs">
            <Segmented
              value={filter}
              onChange={setFilter}
              options={[
                { value: 'all', label: '全部', count: counts.all },
                { value: 'video', label: '视频', count: counts.video },
                { value: 'audio', label: '播客', count: counts.audio },
                { value: 'article', label: '文章', count: counts.article },
              ]}
            />
          </div>

          {/* Unified Synced Queue */}
          {filtered.length === 0 ? (
            <div className="px-4 py-12">
              <EmptyState
                icon={Bookmark}
                title={filter === 'all' ? '稍后查看队列为空' : '该分类下暂无条目'}
                description="在文章、播客或视频中点击「稍后查看 / 稍后播放」按钮即可加入此处，并自动随阅读模块多端同步。"
              />
            </div>
          ) : (
            <ul className="divide-y divide-hairline-soft">
              {filtered.map((a) => {
                const kind = classifyItem(a)
                const isActiveAudio = audio.track?.articleId === a.id
                const isActiveAudioPlaying = isActiveAudio && audio.status === 'playing'
                const isActiveVideo = video.track?.articleId === a.id
                const vTrack = kind === 'video' ? parseVideoTrack(a) : null
                const aTrack = kind === 'audio' ? parseAudioTrack(a) : null

                const handlePrimaryAction = () => {
                  if (vTrack) {
                    video.playVideo(vTrack, 'mini')
                    setOpen(false)
                  } else if (aTrack) {
                    audio.playTrack(aTrack)
                  } else {
                    openArticle(a.id, 'later')
                    setOpen(false)
                  }
                }

                return (
                  <li key={a.id} className="group flex items-start gap-3 px-4 py-3 hover:bg-surface/70">
                    <button
                      type="button"
                      onClick={handlePrimaryAction}
                      className="flex min-w-0 flex-1 items-start gap-2.5 text-left"
                      title={
                        kind === 'video'
                          ? '点击小屏播放'
                          : kind === 'audio'
                            ? '点击后台播放'
                            : '点击前往阅读'
                      }
                    >
                      <div className="relative mt-0.5 flex h-11 w-14 shrink-0 items-center justify-center overflow-hidden rounded-lg border border-hairline-soft bg-surface-strong text-muted">
                        {a.image ? (
                          <img src={a.image} alt="" loading="lazy" referrerPolicy="no-referrer" className="h-full w-full object-cover" />
                        ) : kind === 'video' ? (
                          <Video className="h-4 w-4 text-primary" />
                        ) : kind === 'audio' ? (
                          <Headphones className="h-4 w-4 text-primary" />
                        ) : (
                          <FileText className="h-4 w-4" />
                        )}
                        <span className="absolute bottom-0.5 right-0.5 flex h-4 w-4 items-center justify-center rounded bg-black/70 text-white">
                          {kind === 'video' ? (
                            <Video className="h-2.5 w-2.5" />
                          ) : kind === 'audio' ? (
                            <Headphones className="h-2.5 w-2.5" />
                          ) : (
                            <FileText className="h-2.5 w-2.5" />
                          )}
                        </span>
                      </div>
                      <div className="min-w-0 flex-1">
                        <div className="line-clamp-2 text-[13px] font-medium leading-snug text-ink group-hover:text-primary">
                          {articleTitle(a)}
                        </div>
                        <div className="mt-1 flex items-center gap-1.5 text-[11px] text-muted-soft">
                          <span className="truncate">{a.feed_title}</span>
                          <span>·</span>
                          <span className="shrink-0">{fmtAgo(a.later_at || a.published_at || a.sort_at)}</span>
                          {(isActiveVideo || isActiveAudio) && (
                            <span className="shrink-0 rounded bg-primary-soft px-1 text-[10px] font-medium text-primary-ink">
                              {isActiveAudioPlaying || (isActiveVideo && video.isPlaying) ? '播放中' : '当前'}
                            </span>
                          )}
                        </div>
                      </div>
                    </button>

                    <div className="flex shrink-0 items-center gap-0.5 pt-0.5">
                      {vTrack && (
                        <>
                          <button
                            type="button"
                            onClick={() => {
                              video.playVideo(vTrack, 'mini')
                              setOpen(false)
                            }}
                            title="小屏播放"
                            aria-label="小屏播放"
                            className="ui-icon-btn h-7 w-7"
                          >
                            <PictureInPicture2 className="h-3.5 w-3.5" />
                          </button>
                          <button
                            type="button"
                            onClick={() => {
                              video.playVideo(vTrack, 'expanded')
                              setOpen(false)
                            }}
                            title="当前页放大播放"
                            aria-label="当前页放大播放"
                            className="ui-icon-btn h-7 w-7 hover:!text-primary"
                          >
                            <Maximize2 className="h-3.5 w-3.5" />
                          </button>
                          <button
                            type="button"
                            onClick={() => {
                              openArticle(a.id, 'later')
                              setOpen(false)
                            }}
                            title="查看视频字幕与笔记"
                            aria-label="查看视频字幕与笔记"
                            className="ui-icon-btn h-7 w-7"
                          >
                            <NotebookPen className="h-3.5 w-3.5" />
                          </button>
                        </>
                      )}
                      {aTrack && (
                        <>
                          <button
                            type="button"
                            onClick={() => {
                              if (isActiveAudio) audio.toggle()
                              else audio.playTrack(aTrack)
                            }}
                            title={isActiveAudioPlaying ? '暂停' : '后台播放'}
                            aria-label={isActiveAudioPlaying ? '暂停' : '后台播放'}
                            className="ui-icon-btn h-7 w-7 !text-primary"
                          >
                            {isActiveAudioPlaying ? <Pause className="h-3.5 w-3.5" /> : <Play className="h-3.5 w-3.5" />}
                          </button>
                          <button
                            type="button"
                            onClick={() => {
                              openArticle(a.id, 'later')
                              setOpen(false)
                            }}
                            title="查看单集详情"
                            aria-label="查看单集详情"
                            className="ui-icon-btn h-7 w-7"
                          >
                            <BookOpen className="h-3.5 w-3.5" />
                          </button>
                        </>
                      )}
                      <CollectButton rssArticleId={a.id} removeLater className="ui-icon-btn h-7 w-7" iconClass="h-3.5 w-3.5" />
                      <button
                        type="button"
                        onClick={() => void setLater(a.id, false)}
                        title="已完成，移出稍后查看"
                        aria-label="移出稍后查看"
                        className="ui-icon-btn h-7 w-7 hover:!text-tone-ok"
                      >
                        <Check className="h-3.5 w-3.5" />
                      </button>
                    </div>
                  </li>
                )
              })}
            </ul>
          )}
        </div>
      </aside>
    </div>
  )
}
