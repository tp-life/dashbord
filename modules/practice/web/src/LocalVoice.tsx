/** 本机英语朗读只消费当前文本。进度、语速和目录绑定本次设备会话，不同步、不备份。 */
import { useEffect, useRef, useState } from 'react'
import { englishSpeech, synthesizeEnglish, type EnglishSpeech } from './englishSpeech'

/** LocalVoice 接收单词或句子 text（string）、可选文章句子和起始序号，返回使用 NeuTTS 或系统本地英语语音的试听控件。无本地语音时不回退到远程合成，切换或离开立即停止重复。 */
export function LocalVoice({ text, article, index = 0 }: { text: string; article?: string[]; index?: number }) {
  const synth = window.speechSynthesis
  const [voices, set] = useState<SpeechSynthesisVoice[]>([])
  const [model, setModel] = useState<EnglishSpeech>()
  const [revision, refresh] = useState(0)
  const [choice, pick] = useState('')
  const [status, report] = useState('')
  // 手选优先。模型稍后就绪时，不能在系统朗读的句间擅自更换引擎。
  const voice = choice || (model?.voices.length ? 'neu:' + model.voices[0].id : voices.length ? 'system:' + voices[0].voiceURI : '')
  const [rate, speed] = useState(0.85)
  const [times, repeat] = useState(1)
  const [error, warn] = useState('')
  const [gap, pause] = useState(1)
  const [position, show] = useState<number>()
  const timer = useRef<number | undefined>(undefined)
  const current = useRef<SpeechSynthesisUtterance | null>(null)
  const systemQueue = useRef(false)
  const request = useRef<AbortController | null>(null)
  const player = useRef<HTMLAudioElement | null>(null)

  /** release 无参数，停止合成并释放本句的临时地址，无返回值。取消前先解绑事件，避免迟到的回调续播。 */
  function release() {
    request.current?.abort()
    request.current = null
    const audio = player.current
    if (!audio) return
    player.current = null
    audio.onended = audio.onerror = null
    audio.pause()
    URL.revokeObjectURL(audio.src)
  }

  /** stop 无参数，取消当前队列，无返回值。只有本组件正在使用系统语音时才调用系统取消，避免打断其他面板。 */
  function stop() {
    window.clearTimeout(timer.current)
    timer.current = undefined
    release()
    systemQueue.current = false
    report('')
    show(undefined)
    if (current.current) { current.current = null; synth?.cancel() }
  }

  // 编辑原句不需要重新探测模型。切页或重新检查时忽略旧应答，宿主缺失也保留系统语音。
  useEffect(() => {
    const controller = new AbortController()
    const { signal } = controller
    englishSpeech(signal).then(result => {
      if (!signal.aborted) setModel(result)
    }).catch(() => {
      if (!signal.aborted) setModel({ voices: [], hint: '无法读取 NeuTTS 状态' })
    })
    return () => controller.abort()
  }, [revision])

  useEffect(() => {
    /** load 无参数，刷新本机语音清单，无返回值。语音被移除或服务不再可用时立即停止，不能交给默认远程语音。 */
    function load() {
      const available = localVoices()
      const speaking = current.current?.voice
      // 句间等待时没有正在播放的对象。目录变化后停止待播队列，防止浏览器自动改用另一种声音。
      if (systemQueue.current && (timer.current !== undefined || speaking && !available.some(v => v.voiceURI === speaking.voiceURI))) stop()
      set(available)
      pick(old => old.startsWith('system:') && !available.some(v => 'system:' + v.voiceURI === old) ? '' : old)
    }
    /** hide 无参数，页面转入后台时中止重复朗读，无返回值。回到页面后需用户主动重播。 */
    function hide() { if (document.hidden) stop() }
    load()
    window.addEventListener('practice:voice-input',stop)
    synth?.addEventListener('voiceschanged',load)
    document.addEventListener('visibilitychange',hide)
    window.addEventListener('pagehide',stop)
    return () => {
      window.removeEventListener('practice:voice-input',stop)
      synth?.removeEventListener('voiceschanged',load)
      document.removeEventListener('visibilitychange',hide)
      window.removeEventListener('pagehide',stop)
      stop()
    }
  },[synth,text,article,index])
  /** localVoices 无参数，返回系统声明为本地服务的英文语音。浏览器拒绝访问时返回空列表，不尝试网络服务。 */
  function localVoices() {
    try {
      if (!synth || typeof SpeechSynthesisUtterance === 'undefined') return []
      return synth.getVoices().filter(v => v.localService && /^en(?:-|$)/i.test(v.lang))
    } catch { return [] }
  }
  /** play 接收本句剩余遍数 left 和连续精听的可选句子下标 at（number），返回 Promise<void>。
   * 两种声音共用同一个播放队列。只有当前句确实播完才安排下一次，合成失败或用户取消时结束队列。
   */
  async function play(left: number, at?: number) {
    const line = at === undefined || at === index ? text : article?.[at]
    if (document.hidden || !line?.trim()) { stop(); return }
    show(at)
    /** advance 无参数，安排复读或下一句，无返回值。复读复用音频，切句立刻释放，避免长文章占用过多内存。 */
    function advance() {
      const next = at !== undefined && left === 1 ? at + 1 : at
      if (left === 1) {
        release()
        if (next === undefined || !article?.[next]) { stop(); return }
      }
      report('等待下一次朗读…')
      timer.current = window.setTimeout(() => {
        timer.current = undefined
        void play(left > 1 ? left - 1 : times, next)
      }, gap * 1000)
    }
    if (voice.startsWith('neu:')) {
      const controller = request.current ?? new AbortController()
      request.current = controller
      /** failed 无参数，仅在本轮仍然有效时报告播放失败。无返回值，不自动改用其他声音。 */
      function failed() {
        if (controller.signal.aborted) return
        stop()
        warn('NeuTTS 朗读失败，请检查本机模型和浏览器播放权限，或选择系统英语语音。')
      }
      try {
        if (!player.current) {
          report('NeuTTS 正在合成语音…')
          const blob = await synthesizeEnglish(line, voice.slice(4), controller.signal)
          if (controller.signal.aborted) return
          const audio = new Audio()
          player.current = audio
          audio.src = URL.createObjectURL(blob)
          audio.defaultPlaybackRate = audio.playbackRate = rate
          audio.onerror = failed
        }
        const audio = player.current
        audio.onended = () => { if (player.current === audio) advance() }
        report('NeuTTS 正在朗读…')
        await audio.play()
      } catch { failed() }
      return
    }

    // 每次播报前重新核对本地属性。系统移除音色时不能将文本传给默认网络语音。
    const selected = localVoices().find(v => 'system:' + v.voiceURI === voice)
    if (!selected || !synth) { stop(); warn('所选本机语音已不可用，请重新选择。'); return }
    try {
      const u = new SpeechSynthesisUtterance(line)
      systemQueue.current = true
      current.current = u
      u.lang = selected.lang; u.voice = selected; u.rate = rate
      u.onend = () => {
        if (current.current !== u) return
        current.current = null
        advance()
      }
      u.onerror = () => { if (current.current === u) { stop(); warn('本机朗读失败，可改用文字核对。') } }
      report('系统正在朗读…')
      synth.speak(u)
    } catch {
      stop()
      warn('本机朗读失败，可改用文字核对。')
    }
  }

  /** retry 无参数，停止旧播放并重新探测宿主，无返回值。探测失败时仍可手动选用本地系统语音。 */
  function retry() {
    stop(); warn(''); pick(''); setModel(undefined); refresh(n => n + 1)
  }
  return <div className="flex min-w-0 flex-wrap items-center gap-2">
    {!model && <p role="status" className="text-xs text-muted">正在检查 NeuTTS…</p>}
    {model?.hint && <p className="w-full text-xs leading-5 text-muted">
      {!voices.length && '未找到本地英语语音。'}{model.hint}。可在设置的「AI → 朗读声音 → 本机 NeuTTS」中检查安装和启用状态。
      <button type="button" className="ml-1 text-primary underline" onClick={retry}>重新检查</button>
    </p>}
    {voice && <>
      <select aria-label="本机英语语音" className="ui-select max-w-full" value={voice} onChange={e => { stop(); warn(''); pick(e.target.value) }}>
        {model?.voices.map(v => <option key={v.id} value={'neu:' + v.id}>NeuTTS · {v.name}</option>)}
        {voices.map(v => <option value={'system:' + v.voiceURI} key={v.voiceURI}>系统 · {v.name} · {v.lang}</option>)}
      </select>
      <select aria-label="朗读速度" className="ui-select" value={rate} onChange={e => { stop(); speed(Number(e.target.value)) }}>{[0.65,0.85,1,1.2].map(n => <option key={n} value={n}>{n} 倍速</option>)}</select>
      <select aria-label="重复次数" className="ui-select" value={times} onChange={e => { stop(); repeat(Number(e.target.value)) }}>{[1,2,3,5].map(n => <option key={n} value={n}>{n} 遍</option>)}</select>
      {(article || times > 1) && <label>间隔 <select aria-label="朗读间隔" className="ui-select w-auto" value={gap} onChange={e => { stop(); pause(Number(e.target.value)) }}>
        {[0, 1, 2, 4].map(n => <option key={n} value={n}>{n} 秒</option>)}</select></label>}
      <button type="button" className="ui-btn" disabled={!text.trim()} onClick={() => { stop(); warn(''); pick(voice); void play(times) }}>本机朗读</button>
      {article && index + 1 < article.length && <button type="button" className="ui-btn" disabled={!text.trim()}
        onClick={() => { stop(); warn(''); pick(voice); void play(times, index) }}>从本句连续精听</button>}
      <button type="button" className="ui-btn" disabled={!status} onClick={stop}>停止朗读</button>
      {status && <span role="status" className="text-xs text-muted">{status}</span>}
    </>}
    {article && position !== undefined && <p role="status" className="w-full break-words">
      第 {position + 1} / {article.length} 句 · <span lang="en">{position === index ? text : article[position]}</span>
    </p>}
    {error && <p role="alert">{error} <button type="button" className="text-primary underline" onClick={retry}>重新检查</button></p>}
  </div>
}
