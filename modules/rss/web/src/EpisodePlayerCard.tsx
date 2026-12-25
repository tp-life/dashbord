import { useEffect, useRef } from 'react'
import { AlertCircle, Bookmark, BookmarkCheck, ExternalLink, Loader2, Pause, Play, RotateCcw, RotateCw } from 'lucide-react'
import {
  AudioActiveProgress,
  AudioVolumeControl,
  MediaCoverThumb,
  formatAudioTime,
  getSavedAudioPosition,
  useAudioPlayer,
  type AudioTrack,
} from '@workbench/shell'
import { articleTitle, type ArticleDetail } from './api'
import { useViewLater } from './runtime'

/**
 * In-article podcast player card (replaces native <audio> in RSS Reader).
 * Binds live to the global audio engine and reports viewport visibility so the floating corner dock
 * stays hidden while this card is already visible on screen.
 */
export function EpisodePlayerCard({ article }: { article: ArticleDetail }) {
  const {
    track,
    status,
    error,
    playbackRate,
    volume,
    muted,
    playTrack,
    toggle,
    skip,
    cycleRate,
    setVolume,
    toggleMute,
    retry,
    reportInlineVisible,
  } = useAudioPlayer()
  const { isLater, toggleLater } = useViewLater()
  const cardRef = useRef<HTMLDivElement | null>(null)
  const inLater = isLater(article.id)
  const isCurrent = track?.articleId === article.id
  const playing = isCurrent && status === 'playing'
  const loading = isCurrent && status === 'loading'
  const hasError = isCurrent && status === 'error'
  const saved = isCurrent ? null : getSavedAudioPosition(article.id)

  useEffect(() => {
    const el = cardRef.current
    if (!el || !article.audio) return
    if (typeof IntersectionObserver === 'undefined') {
      reportInlineVisible(article.id, true)
      return () => reportInlineVisible(article.id, false)
    }
    const io = new IntersectionObserver(
      (entries) => {
        reportInlineVisible(article.id, Boolean(entries[0]?.isIntersecting))
      },
      { threshold: 0.15 },
    )
    io.observe(el)
    return () => {
      io.disconnect()
      reportInlineVisible(article.id, false)
    }
  }, [article.id, article.audio, reportInlineVisible])

  if (!article.audio) return null

  const startThis = () => {
    const next: AudioTrack = {
      articleId: article.id,
      audioUrl: article.audio!,
      title: articleTitle(article),
      feedTitle: article.feed_title,
      feedId: article.feed_id,
      author: article.author,
      image: article.image,
      articleUrl: article.url,
      sourceHref: `#rss/all/${article.id}`,
    }
    if (isCurrent) toggle()
    else playTrack(next)
  }

  return (
    <div
      ref={cardRef}
      className="mt-5 rounded-xl border border-hairline bg-surface/90 p-3.5 shadow-xs"
    >
      <div className="flex flex-wrap items-center gap-3">
        <MediaCoverThumb image={article.image} playing={playing} size="lg" />
        <div className="min-w-0 flex-1 basis-[160px]">
          <div className="flex items-center gap-2">
            <span className="truncate text-[13.5px] font-medium text-ink">{articleTitle(article)}</span>
            {playing && (
              <span className="shrink-0 rounded-sm bg-primary-soft px-1.5 py-0.5 text-[10.5px] font-medium text-primary-ink">
                播放中
              </span>
            )}
          </div>
          <div className="mt-0.5 flex flex-wrap items-center gap-x-2 text-[12px] text-muted">
            <span className="truncate">{article.feed_title}</span>
            {!isCurrent && saved && (
              <span className="font-mono tabular-nums text-primary-ink">
                · 上次听到 {formatAudioTime(saved.time)}
                {saved.duration > 0 ? ` / ${formatAudioTime(saved.duration)}` : ''}
              </span>
            )}
            {!isCurrent && !saved && <span>· 支持切换页面后台播放</span>}
          </div>
        </div>
        <div className="flex shrink-0 items-center gap-1">
          {isCurrent && (
            <>
              <button type="button" onClick={() => skip(-15)} title="快退 15 秒" aria-label="快退 15 秒" className="ui-icon-btn h-8 w-8">
                <RotateCcw className="h-3.5 w-3.5" />
              </button>
              <button
                type="button"
                onClick={startThis}
                title={playing ? '暂停' : '播放'}
                aria-label={playing ? '暂停' : '播放'}
                className="ui-btn ui-btn-primary h-8 w-8 rounded-full !p-0"
              >
                {loading ? <Loader2 className="h-4 w-4 animate-spin" /> : playing ? <Pause className="h-4 w-4" /> : <Play className="h-4 w-4 translate-x-[0.5px]" />}
              </button>
              <button type="button" onClick={() => skip(30)} title="快进 30 秒" aria-label="快进 30 秒" className="ui-icon-btn h-8 w-8">
                <RotateCw className="h-3.5 w-3.5" />
              </button>
              <button
                type="button"
                onClick={cycleRate}
                title="切换播放倍速"
                aria-label={`播放倍速 ${playbackRate}x`}
                className="ui-btn h-7 px-2 font-mono text-[11.5px] tabular-nums"
              >
                {playbackRate}x
              </button>
              <AudioVolumeControl volume={volume} muted={muted} onVolume={setVolume} onToggleMute={toggleMute} />
            </>
          )}
          {!isCurrent && (
            <button type="button" onClick={startThis} className="ui-btn ui-btn-primary h-8 px-3">
              <Play className="h-3.5 w-3.5" />
              {saved ? '继续播放' : '播放音频'}
            </button>
          )}
          <button
            type="button"
            onClick={() => void toggleLater(article.id, '稍后播放')}
            title={inLater ? '已在稍后查看（点击移出）' : '加入稍后播放（多端同步）'}
            aria-label={inLater ? '移出稍后查看' : '加入稍后播放'}
            className={`ui-icon-btn h-8 w-8 ${inLater ? '!text-primary bg-primary-soft' : ''}`}
          >
            {inLater ? <BookmarkCheck className="h-4 w-4" /> : <Bookmark className="h-4 w-4" />}
          </button>
        </div>
      </div>

      {isCurrent && (
        <div className="mt-3">
          <AudioActiveProgress />
        </div>
      )}

      {hasError && (
        <div className="mt-2.5 flex flex-wrap items-center gap-2 rounded-lg bg-tone-error-soft px-3 py-2 text-[12px] text-tone-error">
          <AlertCircle className="h-3.5 w-3.5 shrink-0" />
          <span className="min-w-0 flex-1">{error || '音频加载失败'}</span>
          <button type="button" onClick={retry} className="font-medium underline">
            重试
          </button>
          {article.url && (
            <a href={article.url} target="_blank" rel="noopener noreferrer" className="inline-flex items-center gap-0.5 underline">
              打开原文 <ExternalLink className="h-3 w-3" />
            </a>
          )}
        </div>
      )}
    </div>
  )
}