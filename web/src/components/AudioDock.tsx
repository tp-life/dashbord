import { useEffect, useRef, useState } from 'react'
import {
  AlertCircle,
  Bookmark,
  BookmarkCheck,
  ChevronUp,
  CloudRain,
  ExternalLink,
  Headphones,
  Loader2,
  Minus,
  Pause,
  Play,
  RotateCcw,
  RotateCw,
  Volume2,
  VolumeX,
  Waves,
  X,
} from 'lucide-react'
import { articleTitle, type ArticleDetail } from '@workbench-modules/rss/api'
import {
  canOpenAudioTrackSource,
  formatAudioTime,
  getSavedAudioPosition,
  openAudioTrackSource,
  useAudioPlayer,
  useAudioProgress,
  type AudioTrack,
} from '../shell/audio'
import { useViewLater } from '../shell/later'
import { usePresence } from '../shell/motion'
import { TrackCollectButton } from '@workbench-modules/collect/Button'

function CoverThumb({ image, playing, size = 'md' }: { image?: string; playing?: boolean; size?: 'sm' | 'md' | 'lg' }) {
  const [broken, setBroken] = useState(false)
  useEffect(() => setBroken(false), [image])
  const dim = size === 'sm' ? 'h-6 w-6 rounded-full' : size === 'lg' ? 'h-12 w-12 rounded-lg' : 'h-9 w-9 rounded-lg'
  const iconCls = size === 'sm' ? 'h-3 w-3' : size === 'lg' ? 'h-5 w-5' : 'h-4 w-4'
  return (
    <div className={`relative flex shrink-0 items-center justify-center overflow-hidden border border-hairline-soft bg-primary-soft text-primary ${dim}`}>
      {image && !broken ? (
        <img src={image} alt="" referrerPolicy="no-referrer" className="h-full w-full object-cover" onError={() => setBroken(true)} />
      ) : (
        <Headphones className={iconCls} strokeWidth={1.9} />
      )}
      {playing && (
        <span
          aria-hidden
          className="ui-live-dot absolute bottom-0.5 right-0.5 h-2 w-2 rounded-full bg-primary text-primary ring-2 ring-canvas"
        />
      )}
    </div>
  )
}

function ProgressScrubber({
  currentTime,
  duration,
  buffered,
  onSeek,
  compact,
}: {
  currentTime: number
  duration: number
  buffered: number
  onSeek: (sec: number) => void
  compact?: boolean
}) {
  const [dragging, setDragging] = useState<number | null>(null)
  const draggingRef = useRef<number | null>(null)
  const val = dragging ?? currentTime
  const max = duration > 0 ? duration : 0
  const pct = max > 0 ? Math.min(100, Math.max(0, (val / max) * 100)) : 0
  const bufPct = max > 0 ? Math.min(100, Math.max(0, (buffered / max) * 100)) : 0

  const commitSeek = (fallback?: number) => {
    const target = draggingRef.current ?? fallback
    if (target === undefined || target === null) return
    draggingRef.current = null
    setDragging(null)
    onSeek(target)
  }

  return (
    <div className="space-y-1">
      <div className="group relative flex h-4 items-center">
        <div className="relative h-1.5 w-full overflow-hidden rounded-full bg-surface-strong">
          {bufPct > 0 && <div className="absolute inset-y-0 left-0 bg-hairline-strong/75" style={{ width: `${bufPct}%` }} />}
          <div className="absolute inset-y-0 left-0 rounded-full bg-primary transition-[width] duration-75" style={{ width: `${pct}%` }} />
        </div>
        <span
          aria-hidden
          className="pointer-events-none absolute top-1/2 h-3 w-3 -translate-x-1/2 -translate-y-1/2 rounded-full border-2 border-canvas bg-primary opacity-0 shadow-sm transition-opacity group-hover:opacity-100 group-focus-within:opacity-100"
          style={{ left: `${pct}%` }}
        />
        <input
          type="range"
          aria-label="播放进度"
          min={0}
          max={max || 100}
          step={1}
          disabled={!max}
          value={max ? Math.min(val, max) : 0}
          onChange={(e) => {
            const v = Number(e.target.value)
            draggingRef.current = v
            setDragging(v)
          }}
          onPointerUp={(e) => commitSeek(Number((e.target as HTMLInputElement).value))}
          onKeyUp={(e) => commitSeek(Number((e.target as HTMLInputElement).value))}
          onBlur={() => commitSeek()}
          className="absolute inset-0 h-full w-full cursor-pointer opacity-0 disabled:cursor-default"
        />
      </div>
      <div className={`flex items-center justify-between font-mono tabular-nums text-muted-soft ${compact ? 'text-[10.5px]' : 'text-[11px]'}`}>
        <span>{formatAudioTime(val)}</span>
        <span>{max > 0 ? formatAudioTime(max) : '--:--'}</span>
      </div>
    </div>
  )
}

function VolumeControl({ volume, muted, onVolume, onToggleMute }: { volume: number; muted: boolean; onVolume: (v: number) => void; onToggleMute: () => void }) {
  const [open, setOpen] = useState(false)
  const effective = muted ? 0 : volume
  return (
    <div
      className="relative hidden items-center sm:flex"
      onMouseEnter={() => setOpen(true)}
      onMouseLeave={() => setOpen(false)}
    >
      <button
        type="button"
        onClick={onToggleMute}
        title={muted || volume === 0 ? '取消静音' : '静音'}
        aria-label={muted || volume === 0 ? '取消静音' : '静音'}
        className="ui-icon-btn h-7 w-7"
      >
        {muted || volume === 0 ? <VolumeX className="h-3.5 w-3.5" /> : <Volume2 className="h-3.5 w-3.5" />}
      </button>
      {open && (
        <div className="ui-glass-menu absolute bottom-full right-0 z-20 mb-1.5 flex items-center gap-2 rounded-lg border border-hairline px-2.5 py-2 shadow-lg">
          <input
            type="range"
            aria-label="音量"
            min={0}
            max={1}
            step={0.05}
            value={effective}
            onChange={(e) => onVolume(Number(e.target.value))}
            className="h-1.5 w-20 cursor-pointer accent-[var(--color-primary)]"
          />
          <span className="w-7 text-right font-mono text-[10.5px] tabular-nums text-muted">{Math.round(effective * 100)}%</span>
        </div>
      )}
    </div>
  )
}

function InlineActiveProgress() {
  const { seek } = useAudioPlayer()
  const { currentTime, duration, buffered } = useAudioProgress()
  return <ProgressScrubber currentTime={currentTime} duration={duration} buffered={buffered} onSeek={seek} />
}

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
        <CoverThumb image={article.image} playing={playing} size="lg" />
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
              <VolumeControl volume={volume} muted={muted} onVolume={setVolume} onToggleMute={toggleMute} />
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
          <InlineActiveProgress />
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

function FloatingCardProgress() {
  const { seek } = useAudioPlayer()
  const { currentTime, duration, buffered } = useAudioProgress()
  return <ProgressScrubber currentTime={currentTime} duration={duration} buffered={buffered} onSeek={seek} compact />
}

function PillProgressLine() {
  const { currentTime, duration } = useAudioProgress()
  const pct = duration > 0 ? Math.min(100, Math.max(0, (currentTime / duration) * 100)) : 0
  return (
    <span aria-hidden className="pointer-events-none absolute inset-x-3 bottom-0 h-[2px] overflow-hidden rounded-full bg-hairline-soft">
      <span className="block h-full bg-primary transition-[width] duration-150" style={{ width: `${pct}%` }} />
    </span>
  )
}

function FloatingSubtitle({ feedTitle, synthetic }: { feedTitle: string; synthetic?: boolean }) {
  const { currentTime, duration } = useAudioProgress()
  return (
    <div className="mt-0.5 flex items-center gap-1.5 text-[11.5px] text-muted">
      <span className="truncate">{feedTitle}</span>
      {!synthetic && (
        <>
          <span className="shrink-0 text-hairline-strong">·</span>
          <span className="shrink-0 font-mono tabular-nums">
            {formatAudioTime(currentTime)}
            {duration > 0 ? ` / ${formatAudioTime(duration)}` : ''}
          </span>
        </>
      )}
    </div>
  )
}

function AmbientSoundscapeStrip({ standalone }: { standalone?: boolean }) {
  const {
    ambientTrack,
    ambientPlaying,
    ambientVolume,
    autoDuck,
    ducked,
    toggleAmbient,
    stopAmbient,
    setAmbientVolume,
    setAutoDuck,
  } = useAudioPlayer()

  if (!ambientTrack) return null
  const Icon = ambientTrack.synthPreset === 'waves' ? Waves : CloudRain

  return (
    <div
      className={
        standalone
          ? 'flex flex-col gap-2'
          : 'mt-2.5 border-t border-hairline-soft pt-2.5'
      }
    >
      <div className="flex items-center gap-2">
        <span className="flex h-7 w-7 shrink-0 items-center justify-center rounded-lg bg-primary-soft text-primary">
          <Icon className="h-3.5 w-3.5" />
        </span>
        <div className="min-w-0 flex-1">
          <div className="flex items-center gap-1.5">
            <span className="truncate text-[12px] font-medium text-ink">{ambientTrack.title}</span>
            {ducked && (
              <span className="shrink-0 rounded-sm bg-primary-soft px-1.5 py-px font-mono text-[10px] font-medium text-primary-ink">
                闪避 28%
              </span>
            )}
          </div>
          <div className="truncate text-[11px] text-muted">
            {ambientTrack.subtitle || '环境白噪音轨'}
            {autoDuck ? (ducked ? ' · 主音轨发言中已自动压低' : ' · 自动闪避已开启') : ' · 固定音量'}
          </div>
        </div>
        <button
          type="button"
          onClick={() => setAutoDuck(!autoDuck)}
          title={autoDuck ? '点击关闭自动闪避（播客/听书时不再压低环境音）' : '点击开启自动闪避（播客/听书时自动压低至 28%）'}
          className={`rounded-md border px-1.5 py-0.5 text-[10.5px] font-medium transition-colors ${
            autoDuck ? 'border-primary/35 bg-primary-soft/65 text-primary-ink' : 'border-hairline text-muted hover:text-ink'
          }`}
        >
          闪避
        </button>
        <button
          type="button"
          onClick={toggleAmbient}
          title={ambientPlaying ? '暂停环境音' : '继续环境音'}
          aria-label={ambientPlaying ? '暂停环境音' : '继续环境音'}
          className="ui-icon-btn h-7 w-7 shrink-0 !text-primary"
        >
          {ambientPlaying ? <Pause className="h-3.5 w-3.5" /> : <Play className="h-3.5 w-3.5 translate-x-[0.5px]" />}
        </button>
        <button
          type="button"
          onClick={stopAmbient}
          title="关闭环境音"
          aria-label="关闭环境音"
          className="ui-icon-btn h-7 w-7 shrink-0 hover:!text-tone-error"
        >
          <X className="h-3.5 w-3.5" />
        </button>
      </div>
      <div className="flex items-center gap-2 pl-9">
        <Volume2 className="h-3 w-3 shrink-0 text-muted-soft" />
        <input
          type="range"
          aria-label="环境音音量"
          min={0}
          max={1}
          step={0.05}
          value={ambientVolume}
          onChange={(e) => setAmbientVolume(Number(e.target.value))}
          className="h-1 flex-1 cursor-pointer accent-[var(--color-primary)]"
        />
        <span className="w-8 text-right font-mono text-[10.5px] tabular-nums text-muted">
          {Math.round(ambientVolume * 100)}%
        </span>
      </div>
    </div>
  )
}

/**
 * Global bottom-right floating multi-track player (main stream + ambient soundscape).
 * Automatically hides the main card while the user is looking directly at the same episode's inline card,
 * while keeping ambient soundscape controls accessible whenever white noise is active.
 */
export function AudioFloatingDock() {
  const {
    track,
    status,
    error,
    playbackRate,
    volume,
    muted,
    collapsed,
    inlineVisible,
    ambientTrack,
    ambientPlaying,
    ducked,
    toggle,
    skip,
    cycleRate,
    setVolume,
    toggleMute,
    setCollapsed,
    retry,
    close,
    toggleAmbient,
    stopAmbient,
  } = useAudioPlayer()
  const { isLater, toggleLater } = useViewLater()

  const showMain = Boolean(track) && !inlineVisible
  const showAmbient = Boolean(ambientTrack)
  const visible = showMain || showAmbient
  const presence = usePresence(visible, 150)

  if (!presence.mounted || (!showMain && !showAmbient)) return null

  // Standalone ambient floating card when no main track is docked.
  if (!showMain && ambientTrack) {
    if (collapsed) {
      const Icon = ambientTrack.synthPreset === 'waves' ? Waves : CloudRain
      return (
        <div
          data-state={presence.state}
          className="ui-pop ui-glass-menu pointer-events-auto relative flex h-10 max-w-[268px] items-center gap-2 overflow-hidden rounded-full border border-hairline pl-2.5 pr-1.5 shadow-xl"
        >
          <Icon className="h-3.5 w-3.5 shrink-0 text-primary" />
          <span className="min-w-0 flex-1 truncate text-[12.5px] font-medium text-ink">
            {ambientTrack.title}
            {ducked ? ' · 28%' : ''}
          </span>
          <button
            type="button"
            onClick={toggleAmbient}
            title={ambientPlaying ? '暂停环境音' : '继续环境音'}
            aria-label={ambientPlaying ? '暂停环境音' : '继续环境音'}
            className="ui-icon-btn h-7 w-7 shrink-0 !text-primary"
          >
            {ambientPlaying ? <Pause className="h-3.5 w-3.5" /> : <Play className="h-3.5 w-3.5" />}
          </button>
          <button
            type="button"
            onClick={() => setCollapsed(false)}
            title="展开控制面板"
            aria-label="展开控制面板"
            className="ui-icon-btn h-7 w-7 shrink-0"
          >
            <ChevronUp className="h-3.5 w-3.5" />
          </button>
          <button
            type="button"
            onClick={stopAmbient}
            title="关闭环境音"
            aria-label="关闭环境音"
            className="ui-icon-btn h-7 w-7 shrink-0 hover:!text-tone-error"
          >
            <X className="h-3.5 w-3.5" />
          </button>
        </div>
      )
    }

    return (
      <section
        aria-label="后台环境白噪音播放器"
        data-state={presence.state}
        className="ui-pop ui-glass-menu pointer-events-auto w-[332px] max-w-[calc(100vw-2rem)] rounded-xl border border-hairline p-3 shadow-xl"
      >
        <div className="mb-1 flex items-center justify-between">
          <span className="ui-eyebrow">环境音轨</span>
          <button
            type="button"
            onClick={() => setCollapsed(true)}
            title="折叠为迷你胶囊"
            aria-label="折叠环境音面板"
            className="ui-icon-btn h-6 w-6"
          >
            <Minus className="h-3.5 w-3.5" />
          </button>
        </div>
        <AmbientSoundscapeStrip standalone />
      </section>
    )
  }

  if (!track) return null

  const playing = status === 'playing'
  const loading = status === 'loading'
  const hasError = status === 'error'
  const isRssEpisode = !track.generic
  const inLater = isRssEpisode ? isLater(track.articleId) : false
  const canOpen = canOpenAudioTrackSource(track)
  const jumpToSource = () => openAudioTrackSource(track)

  if (collapsed) {
    return (
      <div
        data-state={presence.state}
        className="ui-pop ui-glass-menu pointer-events-auto relative flex h-10 max-w-[280px] items-center gap-2 overflow-hidden rounded-full border border-hairline pl-2 pr-1.5 shadow-xl"
      >
        <button
          type="button"
          disabled={!canOpen}
          onClick={canOpen ? jumpToSource : undefined}
          title={canOpen ? `${track.title} — 点击回到来源` : track.title}
          className="flex min-w-0 flex-1 items-center gap-2 text-left disabled:cursor-default"
        >
          <CoverThumb image={track.image} playing={playing} size="sm" />
          <span className={`truncate text-[12.5px] font-medium text-ink ${canOpen ? 'hover:text-primary' : ''}`}>
            {track.title}
          </span>
        </button>
        {ambientTrack && (
          <span
            title={`环境音轨：${ambientTrack.title}${ducked ? '（自动闪避 28%）' : ''}`}
            className="flex h-5 w-5 shrink-0 items-center justify-center rounded-full bg-primary-soft text-primary"
          >
            <CloudRain className="h-3 w-3" />
          </span>
        )}
        <button
          type="button"
          onClick={toggle}
          title={playing ? '暂停' : '播放'}
          aria-label={playing ? '暂停' : '播放'}
          className="ui-icon-btn h-7 w-7 shrink-0 !text-primary"
        >
          {loading ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : playing ? <Pause className="h-3.5 w-3.5" /> : <Play className="h-3.5 w-3.5" />}
        </button>
        <button
          type="button"
          onClick={() => setCollapsed(false)}
          title="展开播放器"
          aria-label="展开播放器"
          className="ui-icon-btn h-7 w-7 shrink-0"
        >
          <ChevronUp className="h-3.5 w-3.5" />
        </button>
        <button
          type="button"
          onClick={close}
          title="关闭主音轨"
          aria-label="关闭播放器"
          className="ui-icon-btn h-7 w-7 shrink-0 hover:!text-tone-error"
        >
          <X className="h-3.5 w-3.5" />
        </button>
        {!track.synthPreset && <PillProgressLine />}
      </div>
    )
  }

  return (
    <section
      aria-label="后台媒体播放器"
      data-state={presence.state}
      className="ui-pop ui-glass-menu pointer-events-auto w-[332px] max-w-[calc(100vw-2rem)] rounded-xl border border-hairline p-3 shadow-xl"
    >
      <div className="flex items-start gap-2.5">
        <button
          type="button"
          disabled={!canOpen}
          onClick={canOpen ? jumpToSource : undefined}
          title={canOpen ? '回到当前音频来源' : track.title}
          className="shrink-0 transition-transform active:scale-[0.95] disabled:cursor-default"
        >
          <CoverThumb image={track.image} playing={playing} size="md" />
        </button>
        <button
          type="button"
          disabled={!canOpen}
          onClick={canOpen ? jumpToSource : undefined}
          title={canOpen ? `${track.title} — 点击回到来源` : track.title}
          className="group min-w-0 flex-1 text-left disabled:cursor-default"
        >
          <div className={`truncate text-[13px] font-medium leading-snug text-ink ${canOpen ? 'group-hover:text-primary' : ''}`}>
            {track.title}
          </div>
          <FloatingSubtitle feedTitle={track.feedTitle} synthetic={Boolean(track.synthPreset)} />
        </button>
        <div className="flex shrink-0 items-center gap-0.5">
          {isRssEpisode && (
            <>
              <button
                type="button"
                onClick={() => void toggleLater(track.articleId, '稍后播放')}
                title={inLater ? '已在稍后查看（点击移出）' : '加入稍后播放（多端同步）'}
                aria-label={inLater ? '移出稍后查看' : '加入稍后播放'}
                className={`ui-icon-btn h-6 w-6 ${inLater ? '!text-primary' : ''}`}
              >
                {inLater ? <BookmarkCheck className="h-3.5 w-3.5" /> : <Bookmark className="h-3.5 w-3.5" />}
              </button>
              <TrackCollectButton articleId={track.articleId} className="ui-icon-btn h-6 w-6" />
            </>
          )}
          <button
            type="button"
            onClick={() => setCollapsed(true)}
            title="折叠为迷你胶囊"
            aria-label="折叠播放器"
            className="ui-icon-btn h-6 w-6"
          >
            <Minus className="h-3.5 w-3.5" />
          </button>
          <button
            type="button"
            onClick={close}
            title="关闭并停止主音轨"
            aria-label="关闭播放器"
            className="ui-icon-btn h-6 w-6 hover:!text-tone-error"
          >
            <X className="h-3.5 w-3.5" />
          </button>
        </div>
      </div>

      {hasError ? (
        <div className="mt-2.5 flex items-center gap-2 rounded-lg bg-tone-error-soft px-2.5 py-1.5 text-[11.5px] text-tone-error">
          <AlertCircle className="h-3.5 w-3.5 shrink-0" />
          <span className="min-w-0 flex-1 truncate" title={error}>
            {error || '音频加载失败'}
          </span>
          <button type="button" onClick={retry} className="shrink-0 font-medium underline">
            重试
          </button>
          {track.articleUrl && (
            <a href={track.articleUrl} target="_blank" rel="noopener noreferrer" className="shrink-0 underline">
              原文
            </a>
          )}
        </div>
      ) : !track.synthPreset ? (
        <div className="mt-2">
          <FloatingCardProgress />
        </div>
      ) : null}

      <div className="mt-1.5 flex items-center justify-between">
        <div className="flex items-center gap-1">
          {!track.synthPreset && (
            <button type="button" onClick={() => skip(-15)} title="快退 15 秒" aria-label="快退 15 秒" className="ui-icon-btn h-7 w-7">
              <RotateCcw className="h-3.5 w-3.5" />
            </button>
          )}
          <button
            type="button"
            onClick={toggle}
            title={playing ? '暂停' : '播放'}
            aria-label={playing ? '暂停' : '播放'}
            className="ui-btn ui-btn-primary h-8 w-8 rounded-full !p-0"
          >
            {loading ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : playing ? <Pause className="h-3.5 w-3.5" /> : <Play className="h-3.5 w-3.5 translate-x-[0.5px]" />}
          </button>
          {!track.synthPreset && (
            <button type="button" onClick={() => skip(30)} title="快进 30 秒" aria-label="快进 30 秒" className="ui-icon-btn h-7 w-7">
              <RotateCw className="h-3.5 w-3.5" />
            </button>
          )}
        </div>

        <div className="flex items-center gap-1">
          {!track.synthPreset && (
            <button
              type="button"
              onClick={cycleRate}
              title="切换播放倍速"
              aria-label={`播放倍速 ${playbackRate}x`}
              className="ui-btn h-7 px-2 font-mono text-[11px] tabular-nums"
            >
              {playbackRate}x
            </button>
          )}
          <VolumeControl volume={volume} muted={muted} onVolume={setVolume} onToggleMute={toggleMute} />
        </div>
      </div>

      {ambientTrack && <AmbientSoundscapeStrip />}
    </section>
  )
}
