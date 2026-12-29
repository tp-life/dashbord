import { useSyncExternalStore } from 'react'
import { claimMediaPlayback, onOtherMediaPlay, reportVoiceActive } from '../runtime'
import { aiApi } from '../runtime'
import { rssApi } from '../api'
import { detectLang, type Lang } from './text'

/**
 * 文章和书籍共用的听书控制器。页面关闭后继续按文本朗读，重新进入时恢复定位。
 * 当前句先于预取提交，切换来源、禁用模型或更改声音时旧请求失效。本机推理失败须暂停，防止正文意外外发。
 */

/** 语句在原作品中的位置，用于重开阅读器时定位。 */
export interface SpeechAnchor {
  /** 电子书、文档定位符或文章段落序号。 */
  locator: string
  /** 朗读规范化之前的原文。 */
  text: string
}

export interface Utterance {
  /** 实际朗读的正文。 */
  text: string
  /** 正常倍速下的句后停顿毫秒数。 */
  pauseAfter: number
  lang?: Lang
  /** 播放器展示的章节或页码。 */
  where?: string
  /** 开始朗读时定位并高亮。返回假表示页面已切换，需从当前阅读位置重新取句。 */
  enter?: () => boolean | void
  leave?: () => void
  at?: () => SpeechAnchor | null
  /** 只在实际读到本句时执行翻章等动作，预取不能提前改变阅读位置。 */
  action?: () => Promise<void>
  /** 翻章等动作执行后置为真。 */
  done?: boolean
}

export interface SpeechSource {
  /** 区分当前正在播放的书籍或文章。 */
  key: string
  title: string
  /** 无参数，按阅读顺序异步返回下一批语句，空数组表示结束，读取失败抛出异常。 */
  next(): Promise<Utterance[]>
  /** 无参数或返回值，清除旧位置，下次从当前阅读位置开始。 */
  reset?(): void
  /** 布尔参数为假时停止页面跟随，保留后台朗读，无返回值。 */
  follow?(on: boolean): void
  dispose?(): void
}

/** 按定位对象重建阅读源，尚未就绪时返回空。 */
export type AttachSource = (at: SpeechAnchor) => SpeechSource | null

export type NarratorStatus = 'idle' | 'loading' | 'playing' | 'paused'
export type VoiceMode = 'local' | 'cloud' | 'browser'

export interface LocalTTSVoice {
  id: string
  name: string
  language: string
  description?: string
}

interface LocalTTSStatusResp {
  model_id: string
  model_name: string
  supported: boolean
  reason?: string
  can_install: boolean
  installed: boolean
  enabled: boolean
  ready: boolean
  state: string
  voice: string
  voice_name: string
  voices: LocalTTSVoice[]
  approx_size_mb: number
  detected_hf_cache?: string
  task?: {
    active: boolean
    stage?: string
    message?: string
    percent: number
    error?: string
  }
}

export interface NarratorState {
  status: NarratorStatus
  key: string
  title: string
  current: Utterance | null
  rate: number
  mode: VoiceMode
  /** 本机模型已获授权且可立即合成或按需启动。 */
  localReady: boolean
  localSupported: boolean
  localCanInstall: boolean
  localInstalled: boolean
  localVoice: string
  localVoiceName: string
  localVoices: LocalTTSVoice[]
  localDetectedCache: boolean
  localInstalling: boolean
  localInstallPercent: number
  localInstallMessage: string
  /** 云端朗读配置完整，可以主动切换。 */
  cloudReady: boolean
  cloudVoice: string
  browserVoice: string
  /** 播放器操作提示、故障原因或结束说明。 */
  notice: string
  /** 自动暂停时间的毫秒时间戳，零表示关闭。 */
  sleepAt: number
  /** 阅读页不可见时由浮动控制条接管。 */
  background: boolean
}

const BROWSER_VOICE_KEY = 'dashbord_listen_browser_voice' // 声音列表随操作系统不同，浏览器音色仅留在当前设备。
const MODE_KEY = 'dashbord_listen_mode' // 模式依赖本机安装与授权状态，不跨设备同步。
export const LISTEN_RATES = [0.8, 0.9, 1, 1.1, 1.25, 1.5, 1.75, 2] as const

/** 用于识别切换语句或模式导致的正常取消。 */
class Aborted extends Error {}

// 浏览器声音选择。

/** 无参数，返回当前浏览器声音，不支持语音时返回空数组。 */
function browserVoices(): SpeechSynthesisVoice[] {
  return typeof speechSynthesis === 'undefined' ? [] : speechSynthesis.getVoices()
}

/** 按声音对象 v 和语言 lang 返回排序分数，匹配语言后优先自然音色，不抛出错误。 */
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

/** 根据语言和首选声音标识字符串匹配声音，返回最佳候选，无匹配时返回空。 */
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

/** 无参数，返回按匹配分数排序的中英文声音列表，不支持语音时返回空数组。 */
export function listBrowserVoices(): SpeechSynthesisVoice[] {
  return browserVoices()
    .filter((v) => /^(zh|en)/i.test(v.lang))
    .sort((a, b) => Math.max(voiceScore(b, 'zh'), voiceScore(b, 'en')) - Math.max(voiceScore(a, 'zh'), voiceScore(a, 'en')))
}

/** 注册声音列表变化回调 fn，返回取消订阅函数，不支持时为空操作。 */
export function onBrowserVoicesChanged(fn: () => void): () => void {
  if (typeof speechSynthesis === 'undefined') return () => {}
  speechSynthesis.addEventListener('voiceschanged', fn)
  return () => speechSynthesis.removeEventListener('voiceschanged', fn)
}

// 本地与云端使用不同的公开接口，只共享音频传输逻辑。

/** 无参数，返回本机模型状态。未安装此宿主能力返回 undefined，临时故障返回 null，避免混淆首次选择与故障。 */
async function fetchLocalTTSStatus(): Promise<LocalTTSStatusResp | null | undefined> {
  try {
    const res = await fetch('/api/local-models/tts/status', { credentials: 'same-origin' })
    if (res.status === 404) return undefined
    if (!res.ok) return null
    return (await res.json()) as LocalTTSStatusResp
  } catch {
    return null
  }
}

/** 接收端点字符串、请求对象和可选取消信号，返回音频对象，非成功响应保留状态码并抛出异常。 */
async function fetchSpeechClip(endpoint: string, body: Record<string, unknown>, signal?: AbortSignal): Promise<Blob> {
  const res = await fetch(endpoint, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(body),
    signal,
    credentials: 'same-origin',
  })
  if (!res.ok) {
    let msg = `HTTP ${res.status}`
    try {
      const j = await res.json()
      msg = j.error || msg
    } catch {
      // 非结构化响应保留原始状态码。
    }
    const err = new Error(msg) as Error & { status?: number }
    err.status = res.status
    throw err
  }
  return res.blob()
}

/** 将用户选择的云端朗读正文字符串与可选取消信号交给宿主，返回音频或请求异常。 */
async function fetchClip(text: string, signal?: AbortSignal): Promise<Blob> {
  return fetchSpeechClip('/api/ai/speech', { text }, signal)
}

/** 按正文、音色、优先级字符串和可选取消信号请求本机推理，返回音频或请求异常。 */
async function fetchLocalClip(text: string, voice: string, priority: 'high' | 'prefetch', signal?: AbortSignal): Promise<Blob> {
  return fetchSpeechClip('/api/local-models/tts/speech', { text, voice: voice || undefined, priority }, signal)
}

// 应用级播放控制器，统一维护阅读位置、播放请求与设备媒体按键。

/** 全局听书会话。播放代号在切换来源或撤销许可时失效，避免旧音频串入新会话。 */
class Narrator {
  private st: NarratorState = {
    status: 'idle',
    key: '',
    title: '',
    current: null,
    rate: 1,
    mode: 'local',
    localReady: false,
    localSupported: false,
    localCanInstall: false,
    localInstalled: false,
    localVoice: '',
    localVoiceName: '',
    localVoices: [],
    localDetectedCache: false,
    localInstalling: false,
    localInstallPercent: 0,
    localInstallMessage: '',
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
  private retryCurrent = false
  private resumeWaiters: (() => void)[] = []
  private sleepTimer = 0
  private rateSave = 0
  private browserPausedText = false
  /** 当前阅读源已脱离页面，可独立朗读。 */
  private detached = false
  private attach: AttachSource | null = null
  private attaching = false
  /** 其他播放器接管媒体键，恢复听书时重新注册。 */
  private yielded = false

  /** 无参数，注册媒体接管和页面离开回调，无返回值或外抛错误。 */
  constructor() {
    onOtherMediaPlay('listen', () => {
      this.yielded = this.st.status !== 'idle'
      if (this.st.status === 'playing' || this.st.status === 'loading') this.pause()
    })
    window.addEventListener('pagehide', () => this.stop())
  }

  // 状态订阅。

  /** 无参数，返回最新播放器快照，无错误。 */
  getState = () => this.st
  /** 注册回调 fn 并返回取消订阅函数，无错误。 */
  subscribe = (fn: () => void) => {
    this.subs.add(fn)
    return () => this.subs.delete(fn)
  }
  /** 合并局部状态对象 patch 并通知订阅者，无返回值或外抛错误。 */
  private set(patch: Partial<NarratorState>) {
    this.st = { ...this.st, ...patch }
    reportVoiceActive('listen', this.st.status === 'playing')
    for (const f of this.subs) f()
    this.updateMediaSession()
  }

  // 播放控制。

  /** 从阅读源 source 的当前位置开始朗读，返回异步完成信号，能力缺失时暂停并提示。 */
  async start(source: SpeechSource) {
    this.stop()
    this.statusRequest++
    const token = ++this.token
    this.source = source
    this.retryCurrent = false
    this.queue = []
    this.idx = 0
    this.ended = false
    this.paused = false
    this.detached = false
    this.attach = null
    this.takeMediaSession()
    this.set({ status: 'loading', key: source.key, title: source.title, current: null, notice: '', background: false })
    claimMediaPlayback('listen')
    // 先读取用户的声音选择。主动选过本机时，即使设备离线也不能默认切换到云端。
    const [ai, rss, local] = await Promise.all([
      aiApi.settings().catch(() => null),
      rssApi.settings().catch(() => null),
      fetchLocalTTSStatus(),
    ])
    if (token !== this.token) return
    const localReady = !!local?.ready
    const cloudReady = !!(ai?.tts_base_url && ai.tts_model && ai.tts_voice)
    const savedMode = localStorage.getItem(MODE_KEY)
    let mode: VoiceMode = 'browser'
    if (savedMode === 'browser') {
      mode = 'browser'
    } else if (savedMode === 'cloud' && cloudReady) {
      mode = 'cloud'
    } else if (savedMode === 'local' || local?.enabled || (local === null && !savedMode)) {
      mode = 'local'
    } else if (localReady) {
      mode = 'local'
    } else if (cloudReady) {
      mode = 'cloud'
    }
    if (mode === 'browser' && typeof speechSynthesis === 'undefined') {
      this.set({ status: 'idle', notice: '这个浏览器不支持朗读，请在「面板设置 → AI 模型」里启用本地模型或配置朗读声音' })
      return
    }
    this.set({
      mode,
      localReady,
      localSupported: !!local?.supported,
      localCanInstall: !!local?.can_install,
      localInstalled: !!local?.installed,
      localVoice: local?.voice || '',
      localVoiceName: local?.voice_name || local?.voice || '',
      localVoices: local?.voices || [],
      localDetectedCache: !!local?.detected_hf_cache,
      localInstalling: !!local?.task?.active,
      localInstallPercent: local?.task?.percent || 0,
      localInstallMessage: local?.task?.message || '',
      cloudReady,
      cloudVoice: ai?.tts_voice?.split(':').pop() || '',
      rate: rss?.listen_rate || 1,
      notice: !localReady && !cloudReady && !localStorage.getItem('dashbord_listen_hint') ? 'hint' : '',
    })
    // 用户已选本机时，状态读取失败也不能视为允许把正文交给另一服务。
    if (mode === 'local' && !localReady) {
      this.retryCurrent = true
      this.paused = true
      this.set({ status: 'paused', notice: '本地朗读暂不可用。请检查模型后重试，或在声音菜单中选择其他服务。' })
      return
    }
    void this.run(token)
  }

  /** 停止整个会话并释放阅读源，无参数或返回值，重复停止安全。 */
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

  /** 输入作品标识字符串 key 及定位回调 attach，页面可见时恢复跟随，无返回值，其他作品忽略。 */
  show(key: string, attach: AttachSource) {
    if (this.st.key !== key) return
    this.attach = attach
    if (this.st.background) this.set({ background: false })
    void this.tryAttach()
  }

  /** 输入作品标识字符串 key，页面关闭后继续后台朗读，无返回值，其他作品忽略。 */
  hide(key: string) {
    if (this.st.key !== key) return
    this.attach = null
    if (!this.source) return this.stop() // 当前只剩通知，无需保留后台会话。
    this.detached = true
    this.source.follow?.(false)
    if (!this.st.background) this.set({ background: true })
  }

  /** 尝试将后台阅读源交还当前页面。无参数，异步完成，暂时无法定位时留待下一句重试。 */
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
      // 若句间索引已经前移，延后到下一句再替换阅读源。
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

  /** 无参数，暂停当前音频，保留进度，无返回值，非播放状态忽略。 */
  pause() {
    if (this.st.status === 'idle') return
    this.paused = true
    this.audio?.pause()
    if (this.st.mode === 'browser' && typeof speechSynthesis !== 'undefined' && speechSynthesis.speaking) {
      // 部分系统无法可靠暂停浏览器合成，取消后恢复时重读本句。
      this.browserPausedText = true
      speechSynthesis.cancel()
    }
    this.set({ status: 'paused' })
  }

  /** 无参数，恢复音频或重试失败的句子，无返回值，播放错误由会话显示。 */
  resume() {
    if (this.st.status !== 'paused') return
    claimMediaPlayback('listen')
    this.takeMediaSession()
    this.paused = false
    // 上一次合成失败后播放循环已经退出，必须重新提交当前句，不能直接播放上一个音频。
    if (this.retryCurrent) {
      this.set({ notice: '' })
      this.skip(0)
      return
    }
    this.set({ status: 'playing' })
    if (this.audio && this.audio.src && !this.audio.ended) void this.audio.play().catch(() => {})
    this.wakeResume()
  }

  /** 按当前状态切换暂停与恢复，无参数、返回值或外抛错误。 */
  toggle() {
    if (this.st.status === 'paused') this.resume()
    else if (this.st.status === 'playing' || this.st.status === 'loading') this.pause()
  }

  /** 按整数 n 向前或向后跳句，无返回值，越过起点时定位到首句。 */
  skip(n: number) {
    if (!this.source) return
    const target = Math.max(0, this.idx + n)
    this.token++
    this.halt()
    this.st.current?.leave?.()
    this.retryCurrent = false
    this.idx = target
    this.paused = false
    this.wakeResume()
    this.set({ status: 'loading' })
    void this.run(this.token)
  }

  /** 按数字 rate 设置倍速并延迟保存，无返回值，保存失败不打断朗读。 */
  setRate(rate: number) {
    this.set({ rate })
    if (this.audio) this.audio.playbackRate = rate
    window.clearTimeout(this.rateSave)
    this.rateSave = window.setTimeout(async () => {
      try {
        const cur = await rssApi.settings()
        await rssApi.saveSettings({ ...cur, listen_rate: rate })
      } catch {
        // 保存失败不影响当前播放速度。
      }
    }, 800)
  }

  /** 接收目标朗读模式 mode，无返回值。离开本机模式时先说明联网风险，取消后保持原声音。 */
  setMode(mode: VoiceMode) {
    if (mode === this.st.mode) return
    if (mode === 'cloud' && this.st.mode === 'local' && !window.confirm('切换后，当前和后续朗读正文将发送到已配置的云端语音服务。继续吗？')) return
    if (mode === 'browser' && this.st.mode === 'local' && !window.confirm('部分浏览器声音会联网处理正文。确认切换到浏览器朗读吗？')) return
    localStorage.setItem(MODE_KEY, mode)
    this.set({ mode, notice: '' })
    this.restartCurrent()
  }

  private statusRequest = 0

  /** 读取同步后的音色和设备状态，无参数，返回异步完成信号；请求失败保留原状态。 */
  async refreshLocalStatus() {
    const key = this.st.key
    const request = ++this.statusRequest
    const st = await fetchLocalTTSStatus()
    if (!st || this.st.key !== key || request !== this.statusRequest) return
    // 仅在确实禁用、卸载或撤权时撤销本地音频。正常冷启动和候选版本自检也会暂时未就绪。
    const localSession = this.st.mode === 'local' && this.st.status !== 'idle'
    const unavailable = !st.enabled || !st.installed || st.can_install === false
    const changedVoice = this.st.localVoice !== st.voice
    if (localSession && unavailable) {
      this.token++
      this.halt()
      this.wakeResume()
      this.paused = true
      this.retryCurrent = true
      this.set({ status: 'paused', notice: '本地模型已停用或无执行权限，朗读已暂停。' })
    }
    this.set({
      localReady: st.ready, localInstalled: st.installed, localVoice: st.voice, localVoiceName: st.voice_name || st.voice,
      localCanInstall: st.can_install, localSupported: st.supported,
      localVoices: st.voices || [], localInstalling: !!st.task?.active, localInstallPercent: st.task?.percent || 0,
      localInstallMessage: st.task?.message || '', localDetectedCache: !!st.detected_hf_cache,
    })
    // 设置页、同步和播放器都可能触发刷新，仅在音色实际改变时让已预取的旧音频失效。
    if (localSession && changedVoice && st.ready && !unavailable) this.restartCurrent()
  }

  /** 保存字符串音色标识 voiceId。返回异步完成信号，失败时保留当前音色并提示。 */
  async setLocalVoice(voiceId: string) {
    try {
      const response = await fetch('/api/local-models/neutts-mini-1/config', {
        method: 'PUT', headers: { 'Content-Type': 'application/json' }, credentials: 'same-origin',
        body: JSON.stringify({ voice: voiceId }),
      })
      if (!response.ok) throw new Error(`HTTP ${response.status}`)
      await this.refreshLocalStatus()
    } catch {
      this.set({ notice: '音色保存失败，请检查本机模型状态后重试。' })
    }
  }

  /** 从本机缓存安装。无参数，返回异步完成信号，取消、失败和等待超时均显示明确提示。 */
  async quickInstallLocalFromCache() {
    if (this.st.localInstalling) return
    this.set({ localInstalling: true, localInstallPercent: 2, localInstallMessage: '正在准备安装 NeuTTS Mini 1…', notice: '' })
    try {
      const res = await fetch('/api/local-models/neutts-mini-1/install', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        credentials: 'same-origin',
        body: JSON.stringify({ use_local_cache: true, enable_after_install: true }),
      })
      if (!res.ok) {
        const j = await res.json().catch(() => ({}))
        throw new Error(j.error || `HTTP ${res.status}`)
      }
      for (let i = 0; i < 180; i++) {
        await new Promise((r) => setTimeout(r, 1000))
        const st = await fetchLocalTTSStatus()
        if (!st) continue
        this.set({
          localReady: st.ready,
          localInstalled: st.installed,
          localVoice: st.voice || this.st.localVoice,
          localVoiceName: st.voice_name || st.voice || this.st.localVoiceName,
          localVoices: st.voices || this.st.localVoices,
          localInstalling: !!st.task?.active,
          localInstallPercent: st.task?.percent || 0,
          localInstallMessage: st.task?.message || '',
        })
        if (!st.task?.active) {
          if (st.task?.stage === 'done' && st.ready) {
            localStorage.setItem(MODE_KEY, 'local')
            this.set({ mode: 'local', notice: '已启用本地 AI 朗读（NeuTTS Mini 1）' })
            if (this.st.status !== 'idle') this.restartCurrent()
          } else {
            this.set({ notice: st.task?.error || st.task?.message || '本地模型尚未就绪，请检查设置。' })
          }
          return
        }
      }
      this.set({ localInstalling: false, notice: '等待安装超时，请前往 AI 模型设置查看后台进度。' })
    } catch (e: any) {
      this.set({ localInstalling: false, notice: `启动安装失败：${e?.message || String(e)}` })
    }
  }

  /** 按字符串 uri 选择本机浏览器声音，无返回值，未使用浏览器模式时只更新选择。 */
  setBrowserVoice(uri: string) {
    localStorage.setItem(BROWSER_VOICE_KEY, uri)
    this.set({ browserVoice: uri })
    if (this.st.mode === 'browser') this.restartCurrent()
  }

  /** 无参数，关闭通知并记住首次提示已读状态，无返回值。 */
  dismissNotice() {
    if (this.st.notice === 'hint') localStorage.setItem('dashbord_listen_hint', '1')
    this.set({ notice: '' })
  }

  /** 按数字 minutes 设定自动暂停，零为关闭，无返回值或外抛错误。 */
  setSleep(minutes: number) {
    this.clearSleep()
    if (!minutes) return this.set({ sleepAt: 0 })
    const at = Date.now() + minutes * 60_000
    this.sleepTimer = window.setTimeout(() => void this.fadeOutAndPause(), minutes * 60_000)
    this.set({ sleepAt: at })
  }

  /** 无参数，撤销定时暂停，无返回值，未设置时为空操作。 */
  private clearSleep() {
    window.clearTimeout(this.sleepTimer)
    this.sleepTimer = 0
    if (this.st.sleepAt) this.set({ sleepAt: 0 })
  }

  /** 无参数，异步降低音量后暂停并恢复音量，未创建音频时直接暂停。 */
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

  /** 无参数，以新设置重读本句并保留暂停状态，无返回值，空闲时不执行。 */
  private restartCurrent() {
    if (this.st.status === 'idle') return
    const wasPaused = this.st.status === 'paused'
    this.skip(0)
    if (wasPaused) this.pause()
  }

  // 内部播放队列与资源回收。

  /** 停止声音并取消所有在途请求，保留当前位置，无参数、返回值或外抛错误。 */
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

  /** 无参数，释放所有等待继续播放的请求，无返回值，过期请求由自身检查代号。 */
  private wakeResume() {
    const w = this.resumeWaiters
    this.resumeWaiters = []
    for (const f of w) f()
  }

  /** 按数字会话代号 token 等待继续播放，返回异步完成信号，过期时抛出取消异常。 */
  private waitResume(token: number) {
    if (!this.paused) return Promise.resolve()
    return new Promise<void>((res, rej) => {
      this.resumeWaiters.push(() => (token === this.token ? res() : rej(new Aborted())))
    })
  }

  /** 无参数，异步取下一批语句，同时只保留一个读取任务，读取错误交给播放循环。 */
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

  /** 按整数下标 i 异步取得语句，越过末尾或遇到翻章返回空，读取失败抛出异常。 */
  private async at(i: number): Promise<Utterance | null> {
    while (i >= this.queue.length && !this.ended) {
      // 遇到未执行的翻章动作后停止预取，防止翻页早于声音。
      const last = this.queue[this.queue.length - 1]
      if (last?.action && !last.done) return null
      await this.pull()
    }
    return this.queue[i] || null
  }

  /** 以语句对象 u 和优先级请求音频，返回临时地址，失败由当前句处理，预取不触发未处理异常。 */
  private clip(u: Utterance, priority: 'high' | 'prefetch' = 'high'): Promise<string> {
    let p = this.clips.get(u)
    if (!p) {
      const fetchFn =
        this.st.mode === 'local'
          ? fetchLocalClip(u.text, this.st.localVoice, priority, this.clipAbort.signal)
          : fetchClip(u.text, this.clipAbort.signal)
      p = fetchFn.then((b) => URL.createObjectURL(b))
      p.catch(() => {})
      this.clips.set(u, p)
    }
    return p
  }

  /** 从数字下标 from 开始预取后续三段，无返回值，失败由播放循环处理。 */
  private prefetch(from: number) {
    if (this.st.mode !== 'cloud' && this.st.mode !== 'local') return
    const mode = this.st.mode
    const signal = this.clipAbort.signal
    void (async () => {
      for (let i = from; i < from + 3; i++) {
        const u = await this.at(i).catch(() => null)
        if (signal.aborted || !u || u.action || this.st.mode !== mode) return
        void this.clip(u, 'prefetch')
      }
    })()
    // 释放远离当前位置的旧音频，避免长时间听书占用过多内存。
    for (const [u, p] of this.clips) {
      const k = this.queue.indexOf(u)
      if (k >= 0 && k < this.idx - 4) {
        this.clips.delete(u)
        void p.then((url) => URL.revokeObjectURL(url), () => {})
      }
    }
  }

  /** 按数字代号 token 驱动当前播放循环，返回异步完成信号，失败时暂停并保留当前句。 */
  private async run(token: number) {
    try {
      for (;;) {
        await this.waitResume(token)
        const u = await this.at(this.idx)
        if (token !== this.token) return
        if (!u) {
          if (this.st.background) return this.stop() // 后台没有页面显示结束提示。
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
          // 原页面已离开，从当前阅读位置重新取句。
          this.queue.length = this.idx
          this.ended = false
          this.source?.reset?.()
          continue
        }
        this.set({ current: u, status: this.paused ? 'paused' : this.st.status === 'loading' ? 'loading' : 'playing' })
        if (this.detached && this.attach) void this.tryAttach()
        if (this.st.mode === 'local' || this.st.mode === 'cloud') {
          await this.playClipAudio(u, token)
        } else {
          await this.playBrowser(u, token)
        }
        if (token !== this.token) return
        const pause = u.pauseAfter / Math.max(0.5, this.st.rate)
        if (pause > 0) await new Promise((r) => setTimeout(r, pause))
        if (token !== this.token) return
        this.idx++
        // 仅保留有限条回退记录，支持切换到上一句。
        if (this.idx > 400) {
          this.queue.splice(0, 200)
          this.idx -= 200
        }
      }
    } catch (e) {
      if (e instanceof Aborted || token !== this.token) return
      console.error('听书失败', e)
      this.paused = true
      this.retryCurrent = true
      this.set({ status: 'paused', notice: '朗读失败：' + ((e as Error)?.message || String(e)) })
    }
  }

  /** 播放当前语句对象 u，数字 token 用于隔离已取消的会话。返回播放完成信号，取消或本机合成失败时抛出异常。 */
  private async playClipAudio(u: Utterance, token: number): Promise<void> {
    const activeMode = this.st.mode
    let url: string
    try {
      // 先合成当前句再预取，防止单实例引擎被后续句子占用。
      url = await this.clip(u, 'high')
    } catch (e: any) {
      if (token !== this.token || e?.name === 'AbortError') throw new Aborted()
      // 正文与预取内容共用用户明确选择的通道。本地故障交给外层暂停，绝不偷偷改用联网声音。
      if (activeMode === 'local') {
        this.halt()
        throw new Error(`本地引擎不可用（${e.message}）。可重试或手动切换声音。`)
      }
      // 用户选择云端声音时沿用原有的浏览器回退策略。
      if (typeof speechSynthesis === 'undefined') throw e
      this.set({ mode: 'browser', notice: `朗读声音暂时不可用（${e.message}），已改用浏览器声音` })
      return this.playBrowser(u, token)
    }
    if (token !== this.token) throw new Aborted()
    // 当前音频已就绪，可在播放时预取后续内容。
    this.prefetch(this.idx + 1)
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
          // 浏览器拦截自动播放时等待用户手动继续。
          if (err?.name === 'NotAllowedError') {
            this.paused = true
            this.set({ status: 'paused' })
          } else rej(err)
        },
      )
    })
  }

  /** 使用浏览器朗读语句 u，按数字代号 token 判断是否取消，异步返回，合成失败抛出异常。 */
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
      // 暂停曾取消浏览器合成，恢复后需从本句开头重读。
      if (this.browserPausedText || this.paused) continue
      return
    }
  }

  /** 无参数，申请接管系统媒体控制，无返回值，不支持时沿用页面控制。 */
  private takeMediaSession() {
    this.yielded = false
    this.mediaOn = false // 其他播放器可能已替换媒体键回调，需要重新注册。
  }

  /** 无参数，同步系统媒体信息和按键，无返回值，忽略浏览器不支持的功能。 */
  private updateMediaSession() {
    if (!('mediaSession' in navigator) || this.yielded) return
    const ms = navigator.mediaSession
    const on = this.st.status !== 'idle'
    const set = (a: MediaSessionAction, fn: MediaSessionActionHandler | null) => {
      try {
        ms.setActionHandler(a, fn)
      } catch {
        // 浏览器不支持该媒体操作，保留页面按钮。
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
        // 部分系统不提供媒体元数据，不影响播放。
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

// 书架发起的待播请求由阅读页打开后领取。
let pendingListen = ''

/** 登记待朗读作品字符串 key，无返回值，新请求覆盖旧请求。 */
export function requestListen(key: string) {
  pendingListen = key
}

/** 按作品字符串 key 取出一次性朗读请求，返回是否匹配，未命中时保留请求。 */
export function takeListenRequest(key: string): boolean {
  if (pendingListen !== key) return false
  pendingListen = ''
  return true
}

/** 无参数，订阅并返回当前播放器状态，取消订阅由组件生命周期管理。 */
export function useNarrator(): NarratorState {
  return useSyncExternalStore(narrator.subscribe, narrator.getState)
}
