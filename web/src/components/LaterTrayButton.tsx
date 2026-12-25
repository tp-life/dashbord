import { Bookmark } from 'lucide-react'
import { useAudioPlayer, useFeatures, useVideoPlayer } from '@workbench/shell'
import { useViewLater } from '../shell/later'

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
