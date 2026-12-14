import { createContext, useCallback, useContext, useEffect, useMemo, useRef, useState, useSyncExternalStore, type ReactNode } from 'react'
import { FastForward, Headphones, Pause, Play, Rewind, X } from 'lucide-react'
import { openArticle } from '../modules/rss/api'
import { useRegisterCommands, useShell, type CommandItem } from './context'
import { claimMediaPlayback, onOtherMediaPlay } from './mediaBus'

export interface AudioTrack {
  articleId: string
  audioUrl: string
  title: string
  feedTitle: string
  feedId?: string
  author?: string
  image?: string
  articleUrl?: string
}

export type AudioStatus = 'idle' | 'loading' | 'playing' | 'paused' | 'error'

export interface AudioProgress {
  currentTime: number
  duration: number
  buffered: number
}

export interface SavedAudioPosition {
  time: number
  duration: number
  updatedAt: number
}

export const PLAYBACK_RATES = [0.75, 1, 1.25, 1.5, 1.75, 2] as const

const POSITIONS_KEY = 'dashbord_audio_positions'
const LAST_TRACK_KEY = 'dashbord_audio_last'
const PREFS_KEY = 'dashbord_audio_prefs'
const MAX_POSITIONS = 100
const COMPLETED_TAIL_SEC = 10

interface AudioPrefs {
  rate: number
  volume: number
  muted: boolean
  collapsed: boolean
}

const DEFAULT_PREFS: AudioPrefs = { rate: 1, volume: 1, muted: false, collapsed: false }

function readJSON<T>(key: string, fallback: T): T {
  try {
    const raw = localStorage.getItem(key)
    if (!raw) return fallback
    return JSON.parse(raw) as T
  } catch {
    return fallback
  }
}

function writeJSON(key: string, val: unknown) {
  try {
    if (val === null || val === undefined) localStorage.removeItem(key)
    else localStorage.setItem(key, JSON.stringify(val))
  } catch {
    // ignore quota / privacy errors
  }
}

function readPositions(): Record<string, SavedAudioPosition> {
  const map = readJSON<Record<string, SavedAudioPosition>>(POSITIONS_KEY, {})
  return map && typeof map === 'object' ? map : {}
}

function savePosition(articleId: string, time: number, duration: number) {
  if (!articleId || !Number.isFinite(time) || time < 0) return
  const map = readPositions()
  if (duration > 0 && time >= Math.max(0, duration - COMPLETED_TAIL_SEC)) {
    delete map[articleId]
  } else if (time < 2) {
    delete map[articleId]
  } else {
    map[articleId] = { time, duration: Number.isFinite(duration) ? duration : 0, updatedAt: Date.now() }
    const entries = Object.entries(map)
    if (entries.length > MAX_POSITIONS) {
      entries.sort((a, b) => b[1].updatedAt - a[1].updatedAt)
      writeJSON(POSITIONS_KEY, Object.fromEntries(entries.slice(0, MAX_POSITIONS)))
      return
    }
  }
  writeJSON(POSITIONS_KEY, map)
}

export function getSavedAudioPosition(articleId: string): SavedAudioPosition | null {
  const p = readPositions()[articleId]
  return p && Number.isFinite(p.time) && p.time > 0 ? p : null
}

function readPrefs(): AudioPrefs {
  const raw = readJSON<Partial<AudioPrefs>>(PREFS_KEY, {})
  const rate = typeof raw.rate === 'number' && raw.rate >= 0.5 && raw.rate <= 3 ? raw.rate : DEFAULT_PREFS.rate
  const volume = typeof raw.volume === 'number' && raw.volume >= 0 && raw.volume <= 1 ? raw.volume : DEFAULT_PREFS.volume
  return {
    rate,
    volume,
    muted: Boolean(raw.muted),
    collapsed: Boolean(raw.collapsed),
  }
}

function readLastTrack(): AudioTrack | null {
  const t = readJSON<AudioTrack | null>(LAST_TRACK_KEY, null)
  if (!t || !t.articleId || !t.audioUrl) return null
  return t
}

export function formatAudioTime(sec: number): string {
  if (!Number.isFinite(sec) || sec < 0) return '00:00'
  const total = Math.floor(sec)
  const h = Math.floor(total / 3600)
  const m = Math.floor((total % 3600) / 60)
  const s = total % 60
  const pad = (n: number) => String(n).padStart(2, '0')
  return h > 0 ? `${h}:${pad(m)}:${pad(s)}` : `${pad(m)}:${pad(s)}`
}

/** Tiny external store isolating high-frequency playback time ticks from low-frequency React context. */
class ProgressStore {
  private snap: AudioProgress = { currentTime: 0, duration: 0, buffered: 0 }
  private listeners = new Set<() => void>()

  subscribe = (fn: () => void) => {
    this.listeners.add(fn)
    return () => {
      this.listeners.delete(fn)
    }
  }

  getSnapshot = () => this.snap

  set(next: Partial<AudioProgress>) {
    const currentTime = next.currentTime ?? this.snap.currentTime
    const duration = next.duration ?? this.snap.duration
    const buffered = next.buffered ?? this.snap.buffered
    if (
      Math.abs(currentTime - this.snap.currentTime) < 0.05 &&
      Math.abs(duration - this.snap.duration) < 0.05 &&
      Math.abs(buffered - this.snap.buffered) < 0.5
    ) {
      return
    }
    this.snap = { currentTime, duration, buffered }
    this.listeners.forEach((fn) => fn())
  }

  reset(time = 0, duration = 0) {
    this.snap = { currentTime: time, duration, buffered: 0 }
    this.listeners.forEach((fn) => fn())
  }
}

export interface AudioPlayerApi {
  track: AudioTrack | null
  status: AudioStatus
  error: string
  playbackRate: number
  volume: number
  muted: boolean
  collapsed: boolean
  /** True when the active track's inline player card in RSS Reader is currently visible on screen. */
  inlineVisible: boolean
  /** startAt (seconds) starts a new track at that point instead of the saved position. */
  playTrack: (track: AudioTrack, opts?: { fromStart?: boolean; startAt?: number }) => void
  toggle: () => void
  pause: () => void
  seek: (seconds: number) => void
  skip: (deltaSeconds: number) => void
  setRate: (rate: number) => void
  cycleRate: () => void
  setVolume: (volume: number) => void
  toggleMute: () => void
  setCollapsed: (collapsed: boolean) => void
  retry: () => void
  close: () => void
  reportInlineVisible: (articleId: string, visible: boolean) => void
  /** Internal progress store for useAudioProgress(). */
  _progress: ProgressStore
}

const AudioPlayerContext = createContext<AudioPlayerApi | null>(null)

export function useAudioPlayer(): AudioPlayerApi {
  const ctx = useContext(AudioPlayerContext)
  if (!ctx) throw new Error('useAudioPlayer must be used inside <AudioPlayerProvider>')
  return ctx
}

export function useAudioProgress(): AudioProgress {
  const { _progress } = useAudioPlayer()
  return useSyncExternalStore(_progress.subscribe, _progress.getSnapshot, _progress.getSnapshot)
}

function calcBuffered(el: HTMLAudioElement): number {
  try {
    if (el.buffered.length === 0) return 0
    return el.buffered.end(el.buffered.length - 1)
  } catch {
    return 0
  }
}

/**
 * Shell-level singleton audio player provider.
 * Keeps one <audio> element mounted across all module/article switches and restores unfinished episodes after reload.
 */
export function AudioPlayerProvider({ children }: { children: ReactNode }) {
  const { module } = useShell()
  const initialTrack = useMemo(() => readLastTrack(), [])
  const initialPrefs = useMemo(() => readPrefs(), [])

  const [track, setTrack] = useState<AudioTrack | null>(initialTrack)
  const [status, setStatus] = useState<AudioStatus>(initialTrack ? 'paused' : 'idle')
  const [error, setError] = useState('')
  const [playbackRate, setPlaybackRateState] = useState(initialPrefs.rate)
  const [volume, setVolumeState] = useState(initialPrefs.volume)
  const [muted, setMutedState] = useState(initialPrefs.muted)
  const [collapsed, setCollapsedState] = useState(initialPrefs.collapsed)
  const [inlineVisibleMap, setInlineVisibleMap] = useState<Record<string, boolean>>({})

  const progressRef = useRef<ProgressStore | null>(null)
  if (!progressRef.current) {
    const store = new ProgressStore()
    if (initialTrack) {
      const saved = getSavedAudioPosition(initialTrack.articleId)
      if (saved) store.reset(saved.time, saved.duration)
    }
    progressRef.current = store
  }
  const progress = progressRef.current

  const audioRef = useRef<HTMLAudioElement | null>(null)
  const trackRef = useRef<AudioTrack | null>(track)
  trackRef.current = track
  const pendingSeekRef = useRef<number | null>(initialTrack ? (getSavedAudioPosition(initialTrack.articleId)?.time ?? null) : null)
  const lastSavedAtRef = useRef(0)

  const persistPrefs = useCallback((patch: Partial<AudioPrefs>) => {
    const cur = readPrefs()
    writeJSON(PREFS_KEY, { ...cur, ...patch })
  }, [])

  const flushPosition = useCallback((force = false) => {
    const t = trackRef.current
    const el = audioRef.current
    if (!t || !el) return
    const now = Date.now()
    if (!force && now - lastSavedAtRef.current < 5000) return
    lastSavedAtRef.current = now
    const time = pendingSeekRef.current ?? el.currentTime
    const dur = Number.isFinite(el.duration) && el.duration > 0 ? el.duration : progress.getSnapshot().duration
    savePosition(t.articleId, time, dur)
  }, [progress])

  // Sync element volume/mute/rate whenever preferences change.
  useEffect(() => {
    const el = audioRef.current
    if (!el) return
    el.playbackRate = playbackRate
    el.volume = volume
    el.muted = muted
  }, [playbackRate, volume, muted, track?.audioUrl])

  // Persist current position on page unload.
  useEffect(() => {
    const onUnload = () => flushPosition(true)
    window.addEventListener('beforeunload', onUnload)
    window.addEventListener('pagehide', onUnload)
    return () => {
      window.removeEventListener('beforeunload', onUnload)
      window.removeEventListener('pagehide', onUnload)
    }
  }, [flushPosition])

  const updateMediaPosition = useCallback((el: HTMLAudioElement) => {
    try {
      if (!('mediaSession' in navigator) || !navigator.mediaSession.setPositionState) return
      if (!Number.isFinite(el.duration) || el.duration <= 0) return
      navigator.mediaSession.setPositionState({
        duration: el.duration,
        playbackRate: el.playbackRate || 1,
        position: Math.min(el.currentTime, el.duration),
      })
    } catch {
      // ignore unsupported browsers
    }
  }, [])

  // Pause podcast automatically when a video starts playing.
  useEffect(() => {
    return onOtherMediaPlay('audio', () => {
      const el = audioRef.current
      if (el && !el.paused) {
        el.pause()
      }
    })
  }, [])

  const startPlayback = useCallback(async (el: HTMLAudioElement) => {
    claimMediaPlayback('audio')
    setError('')
    setStatus('loading')
    try {
      if (pendingSeekRef.current !== null && el.readyState >= 1) {
        const target = pendingSeekRef.current
        pendingSeekRef.current = null
        el.currentTime = Number.isFinite(el.duration) && el.duration > 0 ? Math.min(target, Math.max(0, el.duration - 1)) : target
      }
      await el.play()
    } catch (e: any) {
      if (e?.name === 'AbortError') return
      setStatus('paused')
      if (e?.name === 'NotAllowedError') {
        setError('浏览器阻止了自动播放，请再次点击播放')
      } else {
        setError(e?.message || '音频无法播放')
      }
    }
  }, [])

  const playTrack = useCallback(
    (next: AudioTrack, opts?: { fromStart?: boolean; startAt?: number }) => {
      const el = audioRef.current
      const cur = trackRef.current
      if (cur && cur.articleId === next.articleId && cur.audioUrl === next.audioUrl && !opts?.fromStart && opts?.startAt === undefined) {
        if (!el) return
        if (el.paused) void startPlayback(el)
        else el.pause()
        return
      }
      flushPosition(true)
      const saved = opts?.fromStart || opts?.startAt !== undefined ? null : getSavedAudioPosition(next.articleId)
      const resumeAt = opts?.startAt !== undefined ? Math.max(0, opts.startAt) : saved ? saved.time : 0
      pendingSeekRef.current = resumeAt > 0 ? resumeAt : null
      progress.reset(resumeAt, saved?.duration ?? 0)
      setTrack(next)
      setError('')
      setStatus('loading')
      writeJSON(LAST_TRACK_KEY, next)
      if (!el) return
      el.src = next.audioUrl
      el.load()
      el.playbackRate = playbackRate
      el.volume = volume
      el.muted = muted
      void startPlayback(el)
    },
    [flushPosition, progress, playbackRate, volume, muted, startPlayback],
  )

  const toggle = useCallback(() => {
    const el = audioRef.current
    const cur = trackRef.current
    if (!el || !cur) return
    if (el.paused) {
      if (!el.getAttribute('src') || el.src !== cur.audioUrl) {
        el.src = cur.audioUrl
        el.load()
      }
      void startPlayback(el)
    } else {
      el.pause()
    }
  }, [startPlayback])

  const pause = useCallback(() => {
    audioRef.current?.pause()
  }, [])

  const seek = useCallback(
    (seconds: number) => {
      const el = audioRef.current
      if (!el || !trackRef.current) return
      const snap = progress.getSnapshot()
      const dur = Number.isFinite(el.duration) && el.duration > 0 ? el.duration : snap.duration
      const clamped = dur > 0 ? Math.min(Math.max(0, seconds), dur) : Math.max(0, seconds)
      if (el.readyState >= 1) {
        pendingSeekRef.current = null
        el.currentTime = clamped
      } else {
        pendingSeekRef.current = clamped
      }
      progress.set({ currentTime: clamped })
      flushPosition(true)
      updateMediaPosition(el)
    },
    [progress, flushPosition, updateMediaPosition],
  )

  const skip = useCallback(
    (delta: number) => {
      const snap = progress.getSnapshot()
      seek(snap.currentTime + delta)
    },
    [progress, seek],
  )

  const setRate = useCallback(
    (rate: number) => {
      setPlaybackRateState(rate)
      persistPrefs({ rate })
      if (audioRef.current) {
        audioRef.current.playbackRate = rate
        updateMediaPosition(audioRef.current)
      }
    },
    [persistPrefs, updateMediaPosition],
  )

  const cycleRate = useCallback(() => {
    const idx = PLAYBACK_RATES.findIndex((r) => Math.abs(r - playbackRate) < 0.01)
    const next = PLAYBACK_RATES[(idx + 1) % PLAYBACK_RATES.length]
    setRate(next)
  }, [playbackRate, setRate])

  const setVolume = useCallback(
    (v: number) => {
      const clamped = Math.min(1, Math.max(0, v))
      setVolumeState(clamped)
      if (clamped > 0 && muted) {
        setMutedState(false)
        persistPrefs({ volume: clamped, muted: false })
      } else {
        persistPrefs({ volume: clamped })
      }
    },
    [muted, persistPrefs],
  )

  const toggleMute = useCallback(() => {
    setMutedState((prev) => {
      const next = !prev
      persistPrefs({ muted: next })
      return next
    })
  }, [persistPrefs])

  const setCollapsed = useCallback(
    (next: boolean) => {
      setCollapsedState(next)
      persistPrefs({ collapsed: next })
    },
    [persistPrefs],
  )

  const retry = useCallback(() => {
    const el = audioRef.current
    const cur = trackRef.current
    if (!el || !cur) return
    const snap = progress.getSnapshot()
    if (snap.currentTime > 0) pendingSeekRef.current = snap.currentTime
    el.src = cur.audioUrl
    el.load()
    void startPlayback(el)
  }, [progress, startPlayback])

  const close = useCallback(() => {
    flushPosition(true)
    const el = audioRef.current
    if (el) {
      el.pause()
      el.removeAttribute('src')
      el.load()
    }
    pendingSeekRef.current = null
    setTrack(null)
    setStatus('idle')
    setError('')
    progress.reset(0, 0)
    writeJSON(LAST_TRACK_KEY, null)
  }, [flushPosition, progress])

  const reportInlineVisible = useCallback((articleId: string, visible: boolean) => {
    setInlineVisibleMap((prev) => {
      if (Boolean(prev[articleId]) === visible) return prev
      const next = { ...prev }
      if (visible) next[articleId] = true
      else delete next[articleId]
      return next
    })
  }, [])

  // Bind native <audio> DOM events once.
  useEffect(() => {
    const el = audioRef.current
    if (!el) return
    if (initialTrack) {
      el.src = initialTrack.audioUrl
      el.playbackRate = initialPrefs.rate
      el.volume = initialPrefs.volume
      el.muted = initialPrefs.muted
    }

    const onLoadedMetadata = () => {
      const dur = Number.isFinite(el.duration) ? el.duration : 0
      if (pendingSeekRef.current !== null) {
        const target = pendingSeekRef.current
        pendingSeekRef.current = null
        el.currentTime = dur > 0 ? Math.min(target, Math.max(0, dur - 1)) : target
      }
      progress.set({ currentTime: el.currentTime, duration: dur, buffered: calcBuffered(el) })
      updateMediaPosition(el)
    }
    const onTimeUpdate = () => {
      const dur = Number.isFinite(el.duration) && el.duration > 0 ? el.duration : progress.getSnapshot().duration
      progress.set({ currentTime: el.currentTime, duration: dur, buffered: calcBuffered(el) })
      flushPosition(false)
    }
    const onProgress = () => {
      progress.set({ buffered: calcBuffered(el) })
    }
    const onPlaying = () => {
      setError('')
      setStatus('playing')
      updateMediaPosition(el)
    }
    const onPause = () => {
      if (!el.ended) setStatus((s) => (s === 'idle' || s === 'error' ? s : 'paused'))
      flushPosition(true)
    }
    const onWaiting = () => {
      setStatus((s) => (s === 'idle' || s === 'error' ? s : 'loading'))
    }
    const onCanPlay = () => {
      setStatus((s) => (s === 'loading' ? (el.paused ? 'paused' : 'playing') : s))
    }
    const onEnded = () => {
      const cur = trackRef.current
      if (cur) {
        const dur = Number.isFinite(el.duration) ? el.duration : 0
        savePosition(cur.articleId, dur || 999999, dur || 999999)
      }
      writeJSON(LAST_TRACK_KEY, null)
      setStatus('paused')
      progress.set({ currentTime: Number.isFinite(el.duration) ? el.duration : progress.getSnapshot().duration })
    }
    const onError = () => {
      if (!trackRef.current) return
      const code = el.error?.code
      const msg =
        code === MediaError.MEDIA_ERR_NETWORK
          ? '音频网络加载中断'
          : code === MediaError.MEDIA_ERR_DECODE
            ? '音频解码失败'
            : code === MediaError.MEDIA_ERR_SRC_NOT_SUPPORTED
              ? '音频地址不可用或格式不受支持'
              : '音频加载失败'
      setError(msg)
      setStatus('error')
    }

    el.addEventListener('loadedmetadata', onLoadedMetadata)
    el.addEventListener('durationchange', onLoadedMetadata)
    el.addEventListener('timeupdate', onTimeUpdate)
    el.addEventListener('progress', onProgress)
    el.addEventListener('playing', onPlaying)
    el.addEventListener('pause', onPause)
    el.addEventListener('waiting', onWaiting)
    el.addEventListener('canplay', onCanPlay)
    el.addEventListener('ended', onEnded)
    el.addEventListener('error', onError)
    return () => {
      el.removeEventListener('loadedmetadata', onLoadedMetadata)
      el.removeEventListener('durationchange', onLoadedMetadata)
      el.removeEventListener('timeupdate', onTimeUpdate)
      el.removeEventListener('progress', onProgress)
      el.removeEventListener('playing', onPlaying)
      el.removeEventListener('pause', onPause)
      el.removeEventListener('waiting', onWaiting)
      el.removeEventListener('canplay', onCanPlay)
      el.removeEventListener('ended', onEnded)
      el.removeEventListener('error', onError)
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [])

  // Media Session API integration (macOS Now Playing / hardware media keys / AirPods).
  useEffect(() => {
    if (!('mediaSession' in navigator)) return
    const ms = navigator.mediaSession
    if (!track) {
      ms.metadata = null
      ms.playbackState = 'none'
      return
    }
    try {
      ms.metadata = new MediaMetadata({
        title: track.title,
        artist: track.author || track.feedTitle,
        album: track.feedTitle,
        artwork: track.image ? [{ src: track.image }] : [],
      })
    } catch {
      // ignore invalid artwork / unsupported metadata
    }
    ms.playbackState = status === 'playing' ? 'playing' : 'paused'
    const safeHandler = (action: MediaSessionAction, fn: MediaSessionActionHandler | null) => {
      try {
        ms.setActionHandler(action, fn)
      } catch {
        // unsupported action
      }
    }
    safeHandler('play', () => toggle())
    safeHandler('pause', () => pause())
    safeHandler('seekbackward', (d) => skip(-(d.seekOffset || 15)))
    safeHandler('seekforward', (d) => skip(d.seekOffset || 30))
    safeHandler('seekto', (d) => {
      if (typeof d.seekTime === 'number') seek(d.seekTime)
    })
    safeHandler('stop', () => close())
    return () => {
      safeHandler('play', null)
      safeHandler('pause', null)
      safeHandler('seekbackward', null)
      safeHandler('seekforward', null)
      safeHandler('seekto', null)
      safeHandler('stop', null)
    }
  }, [track, status, toggle, pause, skip, seek, close])

  // Global ⌘K palette commands when a podcast episode is loaded.
  const commands = useMemo<CommandItem[]>(() => {
    if (!track) return []
    const playing = status === 'playing'
    return [
      {
        id: 'audio.toggle',
        category: '播客播放',
        title: playing ? `暂停播客：${track.title}` : `继续播客：${track.title}`,
        sub: track.feedTitle,
        icon: playing ? Pause : Play,
        module,
        run: () => toggle(),
      },
      {
        id: 'audio.back',
        category: '播客播放',
        title: '播客快退 15 秒',
        sub: track.title,
        icon: Rewind,
        module,
        run: () => skip(-15),
      },
      {
        id: 'audio.forward',
        category: '播客播放',
        title: '播客快进 30 秒',
        sub: track.title,
        icon: FastForward,
        module,
        run: () => skip(30),
      },
      {
        id: 'audio.open',
        category: '播客播放',
        title: '回到正在听的播客单集',
        sub: `${track.feedTitle} · ${track.title}`,
        icon: Headphones,
        module: 'rss',
        run: () => openArticle(track.articleId, 'all'),
      },
      {
        id: 'audio.close',
        category: '播客播放',
        title: '关闭后台播客播放器',
        sub: track.title,
        icon: X,
        module,
        run: () => close(),
      },
    ]
  }, [track, status, module, toggle, skip, close])
  useRegisterCommands('audio', commands)

  const inlineVisible = Boolean(track && inlineVisibleMap[track.articleId])

  const value = useMemo<AudioPlayerApi>(
    () => ({
      track,
      status,
      error,
      playbackRate,
      volume,
      muted,
      collapsed,
      inlineVisible,
      playTrack,
      toggle,
      pause,
      seek,
      skip,
      setRate,
      cycleRate,
      setVolume,
      toggleMute,
      setCollapsed,
      retry,
      close,
      reportInlineVisible,
      _progress: progress,
    }),
    [
      track,
      status,
      error,
      playbackRate,
      volume,
      muted,
      collapsed,
      inlineVisible,
      playTrack,
      toggle,
      pause,
      seek,
      skip,
      setRate,
      cycleRate,
      setVolume,
      toggleMute,
      setCollapsed,
      retry,
      close,
      reportInlineVisible,
      progress,
    ],
  )

  return (
    <AudioPlayerContext.Provider value={value}>
      {/* Single persistent <audio> element; no crossOrigin so third-party podcast CDNs without CORS still play. */}
      <audio ref={audioRef} preload="metadata" className="hidden" />
      {children}
    </AudioPlayerContext.Provider>
  )
}
