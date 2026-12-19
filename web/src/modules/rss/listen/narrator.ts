import { useSyncExternalStore } from 'react'
import { claimMediaPlayback, onOtherMediaPlay, reportVoiceActive } from '../../../shell/mediaBus'
import { aiApi } from '../../ai/api'
import { rssApi } from '../api'
import { detectLang, type Lang } from './text'

// 听书 player: one narrator for the whole app, fed by a SpeechSource (an article, an EPUB, a PDF).
//
// Voices: the configured natural voice (OpenAI-compatible /audio/speech through /api/ai/speech)
// when set up, otherwise the best voice the browser has. Clips are fetched a few chunks ahead so
// sentences follow each other without gaps; pauses between paragraphs and after headings are
// added here, scaled by the speed, so it breathes like a person reading.
//
// Like a podcast, reading outlives its page: when the reader is closed or hidden the source stops
// following the page (follow(false)) and carries on from the text alone, controlled by the
// floating ListenDock. When that work is opened again, the reader offers a fresh source at the
// sentence being read (attach) and the highlight and page-following come back.

/** Where an utterance sits in its work, enough for a reopened reader to find it again. */
export interface SpeechAnchor {
  /** EPUB CFI / PDF locator / article block index. */
  locator: string
  /** The text as it stands in the work (before it was made speakable). */
  text: string
}

export interface Utterance {
  /** What is said. */
  text: string
  /** Silence after it, ms at 1×. */
  pauseAfter: number
  lang?: Lang
  /** Where in the work (chapter / page), shown in the player. */
  where?: string
  /**
   * Called as it starts: highlight it and bring it into view. Returning false means the page
   * it belongs to is gone (the reader moved elsewhere): the narrator re-reads from the source.
   */
  enter?: () => boolean | void
  leave?: () => void
  at?: () => SpeechAnchor | null
  /**
   * A step instead of speech (turning to the next chapter): run only when reading reaches it,
   * never while prefetching, so the page doesn't move before the voice gets there.
   */
  action?: () => Promise<void>
  /** Set once the action ran. */
  done?: boolean
}

export interface SpeechSource {
  /** Identifies the work (an article / book id), so a reader can tell if it is the one playing. */
  key: string
  title: string
  /** The next utterances in reading order; [] at the end. */
  next(): Promise<Utterance[]>
  /** Forget the position; the next call to next() starts from where the reader is now. */
  reset?(): void
  /** false: the page is closed or hidden — keep reading without touching it. */
  follow?(on: boolean): void
  dispose?(): void
}

/** Makes a source for the open page that starts at `at`; null when it is not ready yet. */
export type AttachSource = (at: SpeechAnchor) => SpeechSource | null

export type NarratorStatus = 'idle' | 'loading' | 'playing' | 'paused'
export type VoiceMode = 'cloud' | 'browser'

export interface NarratorState {
  status: NarratorStatus
  key: string
  title: string
  current: Utterance | null
  rate: number
  mode: VoiceMode
  /** Cloud voice configured (switching to it is possible). */
  cloudReady: boolean
  cloudVoice: string
  browserVoice: string
  /** A non-fatal notice (fell back to the browser voice, reached the end, …). */
  notice: string
  /** Epoch ms when the sleep timer pauses playback (0 = off). */
  sleepAt: number
  /** The reader is closed or hidden: ListenDock shows the controls instead. */
  background: boolean
}

const BROWSER_VOICE_KEY = 'dashbord_listen_browser_voice' // per device: voice lists differ by machine
const MODE_KEY = 'dashbord_listen_mode' // per device: 'browser' to prefer the local voice
export const LISTEN_RATES = [0.8, 0.9, 1, 1.1, 1.25, 1.5, 1.75, 2] as const

class Aborted extends Error {}

// ---------------------------------------------------------------- browser voices

function browserVoices(): SpeechSynthesisVoice[] {
  return typeof speechSynthesis === 'undefined' ? [] : speechSynthesis.getVoices()
}

/** Network / neural voices first: they are the ones that do not sound like a 1990s robot. */
function voiceScore(v: SpeechSynthesisVoice, lang: Lang): number {
  const l = v.lang.toLowerCase().replace('_', '-')
  let s = 0
  if (lang === 'zh') s += l === 'zh-cn' ? 30 : l.startsWith('zh') && !l.includes('hk') ? 24 : l.startsWith('zh') ? 18 : -100
  else s += l === 'en-us' ? 30 : l.startsWith('en') ? 24 : -100
  const n = v.name.toLowerCase()
  if (/natural|neural|online/.test(n)) s += 12
  if (/premium|enhanced|siri/.test(n)) s += 10
  if (/google/.test(n)) s += 6
  if (/espeak|robot|compact/.test(n)) s -= 15
  if (!v.localService) s += 2
  return s
}

export function bestBrowserVoice(lang: Lang, preferred = ''): SpeechSynthesisVoice | null {
  const all = browserVoices()
  if (preferred) {
    const p = all.find((v) => v.voiceURI === preferred)
    if (p && voiceScore(p, lang) > 0) return p
  }
  let best: SpeechSynthesisVoice | null = null
  let bs = 0
  for (const v of all) {
    const s = voiceScore(v, lang)
    if (s > bs) {
      best = v
      bs = s
    }
  }
  return best
}

/** Voices worth offering in the menu (Chinese and English), best first. */
export function listBrowserVoices(): SpeechSynthesisVoice[] {
  return browserVoices()
    .filter((v) => /^(zh|en)/i.test(v.lang))
    .sort((a, b) => Math.max(voiceScore(b, 'zh'), voiceScore(b, 'en')) - Math.max(voiceScore(a, 'zh'), voiceScore(a, 'en')))
}

/** Browser voices arrive asynchronously in Chromium. */
export function onBrowserVoicesChanged(fn: () => void): () => void {
  if (typeof speechSynthesis === 'undefined') return () => {}
  speechSynthesis.addEventListener('voiceschanged', fn)
  return () => speechSynthesis.removeEventListener('voiceschanged', fn)
}

// ---------------------------------------------------------------- cloud clips

async function fetchClip(text: string, signal?: AbortSignal): Promise<Blob> {
  const res = await fetch('/api/ai/speech', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ text }),
    signal,
    credentials: 'same-origin',
  })
  if (!res.ok) {
    let msg = `HTTP ${res.status}`
    try {
      const j = await res.json()
      msg = j.error || msg
    } catch {
      // not JSON
    }
    const err = new Error(msg) as Error & { status?: number }
    err.status = res.status
    throw err
  }
  return res.blob()
}

// ---------------------------------------------------------------- narrator

class Narrator {
  private st: NarratorState = {
    status: 'idle',
    key: '',
    title: '',
    current: null,
    rate: 1,
    mode: 'cloud',
    cloudReady: false,
    cloudVoice: '',
    browserVoice: localStorage.getItem(BROWSER_VOICE_KEY) || '',
    notice: '',
    sleepAt: 0,
    background: false,
  }
  private subs = new Set<() => void>()
  private source: SpeechSource | null = null
  private queue: Utterance[] = []
  private idx = 0
  private ended = false
  private pulling: Promise<void> | null = null
  private token = 0
  private clips = new Map<Utterance, Promise<string>>()
  private clipAbort = new AbortController()
  private audio: HTMLAudioElement | null = null
  private paused = false
  private resumeWaiters: (() => void)[] = []
  private sleepTimer = 0
  private rateSave = 0
  private browserPausedText = false
  /** The source reads without its page. */
  private detached = false
  private attach: AttachSource | null = null
  private attaching = false
  /** Another player took the system media controls; they are ours again on resume. */
  private yielded = false

  constructor() {
    onOtherMediaPlay('listen', () => {
      this.yielded = this.st.status !== 'idle'
      if (this.st.status === 'playing' || this.st.status === 'loading') this.pause()
    })
    window.addEventListener('pagehide', () => this.stop())
  }

  // -------- store

  getState = () => this.st
  subscribe = (fn: () => void) => {
    this.subs.add(fn)
    return () => this.subs.delete(fn)
  }
  private set(patch: Partial<NarratorState>) {
    this.st = { ...this.st, ...patch }
    reportVoiceActive('listen', this.st.status === 'playing')
    for (const f of this.subs) f()
    this.updateMediaSession()
  }

  // -------- control

  /** Starts reading source from its current position (replacing whatever was playing). */
  async start(source: SpeechSource) {
    this.stop()
    const token = ++this.token
    this.source = source
    this.queue = []
    this.idx = 0
    this.ended = false
    this.paused = false
    this.detached = false
    this.attach = null
    this.takeMediaSession()
    this.set({ status: 'loading', key: source.key, title: source.title, current: null, notice: '', background: false })
    claimMediaPlayback('listen')
    // Voice and speed: the AI settings decide whether a natural cloud voice is available.
    const [ai, rss] = await Promise.all([aiApi.settings().catch(() => null), rssApi.settings().catch(() => null)])
    if (token !== this.token) return
    const cloudReady = !!(ai?.tts_base_url && ai.tts_model && ai.tts_voice)
    const mode: VoiceMode = cloudReady && localStorage.getItem(MODE_KEY) !== 'browser' ? 'cloud' : 'browser'
    if (mode === 'browser' && typeof speechSynthesis === 'undefined') {
      this.set({ status: 'idle', notice: '这个浏览器不支持朗读，请在「面板设置 → AI 模型」里配置朗读声音' })
      return
    }
    this.set({
      mode,
      cloudReady,
      cloudVoice: ai?.tts_voice?.split(':').pop() || '',
      rate: rss?.listen_rate || 1,
      notice: !cloudReady && !localStorage.getItem('dashbord_listen_hint') ? 'hint' : '',
    })
    void this.run(token)
  }

  stop() {
    this.token++
    this.halt()
    this.st.current?.leave?.()
    this.source?.dispose?.()
    this.source = null
    this.attach = null
    this.detached = false
    this.queue = []
    this.clearSleep()
    this.paused = false
    this.wakeResume()
    if (this.st.status !== 'idle' || this.st.key) this.set({ status: 'idle', key: '', title: '', current: null, notice: '', background: false })
  }

  /** The reader of key is on screen; attach gives it the voice back if it went on without it. */
  show(key: string, attach: AttachSource) {
    if (this.st.key !== key) return
    this.attach = attach
    if (this.st.background) this.set({ background: false })
    void this.tryAttach()
  }

  /** The reader of key was closed or hidden: keep reading in the background. */
  hide(key: string) {
    if (this.st.key !== key) return
    this.attach = null
    if (!this.source) return this.stop() // only a notice was left
    this.detached = true
    this.source.follow?.(false)
    if (!this.st.background) this.set({ background: true })
  }

  /**
   * Swaps the detached source for one tied to the reopened page, without interrupting the
   * sentence being said. When the sentence is not found there (another version of the article is
   * shown, the page is still loading) reading just goes on; the next sentence tries again.
   */
  private async tryAttach() {
    const old = this.source
    const at = this.st.current?.at?.()
    if (!this.detached || !this.attach || this.attaching || !old || !at) return
    this.attaching = true
    let next: SpeechSource | null = null
    try {
      next = this.attach(at)
      if (!next) return
      const list = await next.next()
      const now = this.queue[this.idx]
      // Between two sentences idx has already moved on: leave the swap to the next one.
      if (this.source !== old || !this.detached || !this.attach || !now || now !== this.st.current) return
      const k = list.findIndex((u) => !u.action && u.text === now.text)
      if (k < 0) return
      const clips = new Map<Utterance, Promise<string>>()
      for (const [u, p] of this.clips) {
        const same = u === now ? list[k] : list.find((x, i) => i > k && x.text === u.text && !clips.has(x))
        if (same) clips.set(same, p)
        else void p.then((url) => URL.revokeObjectURL(url), () => {})
      }
      this.clips = clips
      old.dispose?.()
      this.source = next
      next = null
      this.queue = list
      this.idx = k
      this.ended = false
      this.detached = false
      this.set({ current: list[k] })
      list[k].enter?.()
      this.prefetch(k + 1)
    } catch (e) {
      console.error('听书接回阅读器失败', e)
    } finally {
      next?.dispose?.()
      this.attaching = false
    }
  }

  pause() {
    if (this.st.status === 'idle') return
    this.paused = true
    this.audio?.pause()
    if (this.st.mode === 'browser' && typeof speechSynthesis !== 'undefined' && speechSynthesis.speaking) {
      // pause()/resume() is unreliable on Linux and Android: cancel and say the chunk again.
      this.browserPausedText = true
      speechSynthesis.cancel()
    }
    this.set({ status: 'paused' })
  }

  resume() {
    if (this.st.status !== 'paused') return
    claimMediaPlayback('listen')
    this.takeMediaSession()
    this.paused = false
    this.set({ status: 'playing' })
    if (this.audio && this.audio.src && !this.audio.ended) void this.audio.play().catch(() => {})
    this.wakeResume()
  }

  toggle() {
    if (this.st.status === 'paused') this.resume()
    else if (this.st.status === 'playing' || this.st.status === 'loading') this.pause()
  }

  /** Jumps n chunks forward / back. */
  skip(n: number) {
    if (!this.source) return
    const target = Math.max(0, this.idx + n)
    this.token++
    this.halt()
    this.st.current?.leave?.()
    this.idx = target
    this.paused = false
    this.wakeResume()
    this.set({ status: 'loading' })
    void this.run(this.token)
  }

  setRate(rate: number) {
    this.set({ rate })
    if (this.audio) this.audio.playbackRate = rate
    window.clearTimeout(this.rateSave)
    this.rateSave = window.setTimeout(async () => {
      try {
        const cur = await rssApi.settings()
        await rssApi.saveSettings({ ...cur, listen_rate: rate })
      } catch {
        // keep playing at the chosen speed even if it could not be saved
      }
    }, 800)
  }

  setMode(mode: VoiceMode) {
    if (mode === this.st.mode) return
    localStorage.setItem(MODE_KEY, mode)
    this.set({ mode, notice: '' })
    this.restartCurrent()
  }

  setBrowserVoice(uri: string) {
    localStorage.setItem(BROWSER_VOICE_KEY, uri)
    this.set({ browserVoice: uri })
    if (this.st.mode === 'browser') this.restartCurrent()
  }

  dismissNotice() {
    if (this.st.notice === 'hint') localStorage.setItem('dashbord_listen_hint', '1')
    this.set({ notice: '' })
  }

  /** Pauses after `minutes` (0 = off), fading out the last few seconds. */
  setSleep(minutes: number) {
    this.clearSleep()
    if (!minutes) return this.set({ sleepAt: 0 })
    const at = Date.now() + minutes * 60_000
    this.sleepTimer = window.setTimeout(() => void this.fadeOutAndPause(), minutes * 60_000)
    this.set({ sleepAt: at })
  }

  private clearSleep() {
    window.clearTimeout(this.sleepTimer)
    this.sleepTimer = 0
    if (this.st.sleepAt) this.set({ sleepAt: 0 })
  }

  private async fadeOutAndPause() {
    const a = this.audio
    if (a && !a.paused) {
      for (let v = 1; v > 0.05; v -= 0.1) {
        a.volume = v
        await new Promise((r) => setTimeout(r, 250))
      }
    }
    this.pause()
    if (a) a.volume = 1
    this.set({ sleepAt: 0, notice: '定时结束，已暂停' })
  }

  private restartCurrent() {
    if (this.st.status === 'idle') return
    const wasPaused = this.st.status === 'paused'
    this.skip(0)
    if (wasPaused) this.pause()
  }

  // -------- internals

  /** Stops sound and pending clip requests (not the position). */
  private halt() {
    this.clipAbort.abort()
    this.clipAbort = new AbortController()
    for (const p of this.clips.values()) void p.then((u) => URL.revokeObjectURL(u), () => {})
    this.clips.clear()
    if (this.audio) {
      this.audio.onended = null
      this.audio.onerror = null
      this.audio.pause()
      this.audio.removeAttribute('src')
    }
    if (typeof speechSynthesis !== 'undefined') speechSynthesis.cancel()
  }

  private wakeResume() {
    const w = this.resumeWaiters
    this.resumeWaiters = []
    for (const f of w) f()
  }

  private waitResume(token: number) {
    if (!this.paused) return Promise.resolve()
    return new Promise<void>((res, rej) => {
      this.resumeWaiters.push(() => (token === this.token ? res() : rej(new Aborted())))
    })
  }

  private async pull() {
    if (this.ended || !this.source) return
    if (!this.pulling) {
      const src = this.source
      this.pulling = src
        .next()
        .then((list) => {
          if (src !== this.source) return
          if (!list.length) this.ended = true
          this.queue.push(...list)
        })
        .finally(() => {
          this.pulling = null
        })
    }
    await this.pulling
  }

  private async at(i: number): Promise<Utterance | null> {
    while (i >= this.queue.length && !this.ended) {
      // Past a step that has not run yet: nothing to look ahead at (prefetch stops here).
      const last = this.queue[this.queue.length - 1]
      if (last?.action && !last.done) return null
      await this.pull()
    }
    return this.queue[i] || null
  }

  private clip(u: Utterance): Promise<string> {
    let p = this.clips.get(u)
    if (!p) {
      p = fetchClip(u.text, this.clipAbort.signal).then((b) => URL.createObjectURL(b))
      p.catch(() => {})
      this.clips.set(u, p)
    }
    return p
  }

  /** Requests the next few clips while the current one plays. */
  private prefetch(from: number) {
    if (this.st.mode !== 'cloud') return
    void (async () => {
      for (let i = from; i < from + 3; i++) {
        const u = await this.at(i).catch(() => null)
        if (!u || u.action || this.st.mode !== 'cloud') return
        void this.clip(u)
      }
    })()
    // Drop clips well behind us.
    for (const [u, p] of this.clips) {
      const k = this.queue.indexOf(u)
      if (k >= 0 && k < this.idx - 4) {
        this.clips.delete(u)
        void p.then((url) => URL.revokeObjectURL(url), () => {})
      }
    }
  }

  private async run(token: number) {
    try {
      for (;;) {
        await this.waitResume(token)
        const u = await this.at(this.idx)
        if (token !== this.token) return
        if (!u) {
          if (this.st.background) return this.stop() // no reader to show the notice in
          this.st.current?.leave?.()
          this.set({ status: 'idle', current: null, notice: '已经读完了' })
          this.source?.dispose?.()
          this.source = null
          return
        }
        if (this.st.current && this.st.current !== u) this.st.current.leave?.()
        if (u.action) {
          if (!u.done) {
            this.set({ status: this.paused ? 'paused' : 'loading' })
            await u.action()
            u.done = true
          }
          if (token !== this.token) return
          this.idx++
          continue
        }
        if (u.enter?.() === false) {
          // The page this belonged to is gone: re-read from where the reader is now.
          this.queue.length = this.idx
          this.ended = false
          this.source?.reset?.()
          continue
        }
        this.set({ current: u, status: this.paused ? 'paused' : this.st.status === 'loading' ? 'loading' : 'playing' })
        if (this.detached && this.attach) void this.tryAttach()
        if (this.st.mode === 'cloud') {
          this.prefetch(this.idx + 1)
          await this.playCloud(u, token)
        } else {
          await this.playBrowser(u, token)
        }
        if (token !== this.token) return
        const pause = u.pauseAfter / Math.max(0.5, this.st.rate)
        if (pause > 0) await new Promise((r) => setTimeout(r, pause))
        if (token !== this.token) return
        this.idx++
        // Keep a bounded history for 上一句.
        if (this.idx > 400) {
          this.queue.splice(0, 200)
          this.idx -= 200
        }
      }
    } catch (e) {
      if (e instanceof Aborted || token !== this.token) return
      console.error('听书失败', e)
      this.set({ status: 'paused', notice: '朗读失败：' + ((e as Error)?.message || String(e)) })
      this.paused = true
    }
  }

  private async playCloud(u: Utterance, token: number) {
    let url: string
    try {
      url = await this.clip(u)
    } catch (e: any) {
      if (token !== this.token || e?.name === 'AbortError') throw new Aborted()
      // The natural voice is unavailable: keep reading with the browser's rather than stopping.
      if (typeof speechSynthesis === 'undefined') throw e
      this.set({ mode: 'browser', notice: `朗读声音暂时不可用（${e.message}），已改用浏览器声音` })
      return this.playBrowser(u, token)
    }
    if (token !== this.token) throw new Aborted()
    const a = (this.audio ||= new Audio())
    a.preservesPitch = true
    await new Promise<void>((res, rej) => {
      a.onended = () => res()
      a.onerror = () => rej(new Error('音频无法播放'))
      a.src = url
      a.playbackRate = this.st.rate
      if (this.paused) return
      a.play().then(
        () => {
          if (token === this.token && this.st.status !== 'paused') this.set({ status: 'playing' })
        },
        (err) => {
          // Autoplay refused (no user gesture yet): wait for the play button.
          if (err?.name === 'NotAllowedError') {
            this.paused = true
            this.set({ status: 'paused' })
          } else rej(err)
        },
      )
    })
  }

  private async playBrowser(u: Utterance, token: number) {
    const lang = u.lang || detectLang(u.text)
    for (;;) {
      await this.waitResume(token)
      if (token !== this.token) throw new Aborted()
      this.browserPausedText = false
      const voice = bestBrowserVoice(lang, this.st.browserVoice)
      const ut = new SpeechSynthesisUtterance(u.text)
      if (voice) {
        ut.voice = voice
        ut.lang = voice.lang
      } else ut.lang = lang === 'zh' ? 'zh-CN' : 'en-US'
      ut.rate = this.st.rate
      ut.pitch = 1
      if (this.st.status !== 'playing') this.set({ status: 'playing' })
      await new Promise<void>((res) => {
        ut.onend = () => res()
        ut.onerror = () => res()
        speechSynthesis.speak(ut)
      })
      if (token !== this.token) throw new Aborted()
      // Cancelled by pause(): wait, then say this chunk again from its start.
      if (this.browserPausedText || this.paused) continue
      return
    }
  }

  private takeMediaSession() {
    this.yielded = false
    this.mediaOn = false // register the handlers again: another player may have replaced them
  }

  private updateMediaSession() {
    if (!('mediaSession' in navigator) || this.yielded) return
    const ms = navigator.mediaSession
    const on = this.st.status !== 'idle'
    const set = (a: MediaSessionAction, fn: MediaSessionActionHandler | null) => {
      try {
        ms.setActionHandler(a, fn)
      } catch {
        // unsupported
      }
    }
    if (!on) {
      if (this.mediaOn) {
        this.mediaOn = false
        ms.metadata = null
        for (const a of ['play', 'pause', 'previoustrack', 'nexttrack', 'stop'] as MediaSessionAction[]) set(a, null)
      }
      return
    }
    if (!this.mediaOn || this.mediaTitle !== this.st.title + this.st.current?.where) {
      this.mediaTitle = this.st.title + this.st.current?.where
      try {
        ms.metadata = new MediaMetadata({ title: this.st.title, artist: this.st.current?.where || '听书', album: '听书' })
      } catch {
        // ignore
      }
    }
    if (!this.mediaOn) {
      this.mediaOn = true
      set('play', () => this.resume())
      set('pause', () => this.pause())
      set('previoustrack', () => this.skip(-1))
      set('nexttrack', () => this.skip(1))
      set('stop', () => this.stop())
    }
    ms.playbackState = this.st.status === 'paused' ? 'paused' : 'playing'
  }
  private mediaOn = false
  private mediaTitle = ''
}

export const narrator = new Narrator()

// 听书 from outside a reader (a shelf card): the reader starts reading once it has opened.
let pendingListen = ''

/** Asks the reader that opens next for key (e.g. book:<id>) to start 听书 right away. */
export function requestListen(key: string) {
  pendingListen = key
}

/** True once for the reader that was asked to start (the request expires otherwise). */
export function takeListenRequest(key: string): boolean {
  if (pendingListen !== key) return false
  pendingListen = ''
  return true
}

export function useNarrator(): NarratorState {
  return useSyncExternalStore(narrator.subscribe, narrator.getState)
}

/** Settings preview: say one sentence with the saved cloud voice. */
export const previewVoice = (() => {
  let audio: HTMLAudioElement | null = null
  let url = ''
  return {
    async play(text: string, onStart?: () => void) {
      this.stop()
      const blob = await fetchClip(text)
      url = URL.createObjectURL(blob)
      audio = new Audio(url)
      claimMediaPlayback('listen')
      await audio.play()
      onStart?.()
      await new Promise<void>((res) => {
        audio!.onended = () => res()
        audio!.onpause = () => res()
      })
      this.stop()
    },
    stop() {
      audio?.pause()
      audio = null
      if (url) URL.revokeObjectURL(url)
      url = ''
    },
  }
})()
