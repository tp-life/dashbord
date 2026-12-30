/** 本机英语朗读只消费当前文本。进度、语速和目录绑定本次设备会话，不同步、不备份。 */
import { useEffect, useRef, useState } from 'react'
import { Notice } from './runtime'

/** LocalVoice 接收单词或句子 text（string）、可选文章句子和起始序号，返回只使用系统本地英语语音的试听控件。无本地语音时不回退到远程合成，切换或离开立即停止重复。 */
export function LocalVoice({ text, article, index = 0 }: { text: string; article?: string[]; index?: number }) {
  const synth = window.speechSynthesis
  const [voices, set] = useState<SpeechSynthesisVoice[]>([])
  const [voice, pick] = useState('')
  const [rate, speed] = useState(0.85)
  const [times, repeat] = useState(1)
  const [error, warn] = useState('')
  const [gap, pause] = useState(1)
  const [position, show] = useState<number>()
  const timer = useRef<number | undefined>(undefined)
  const current = useRef<SpeechSynthesisUtterance | null>(null)
  /** stop 无参数，解除本组件的播放回调，无返回值。不在从未播放时打断其他面板。 */
  function stop() {
    window.clearTimeout(timer.current)
    timer.current = undefined
    show(undefined)
    if (current.current) { current.current = null; synth?.cancel() }
  }
  useEffect(() => {
    /** load 无参数，刷新本机语音清单，无返回值。语音被移除或服务不再可用时立即停止，不能交给默认远程语音。 */
    function load() {
      const available = localVoices()
      const speaking = current.current?.voice
      // 句间等待时没有正在播放的对象。目录变化后停止待播队列，防止浏览器自动改用另一种声音。
      if (timer.current !== undefined || speaking && !available.some(v => v.voiceURI === speaking.voiceURI)) stop()
      set(available)
      pick(old => available.some(v => v.voiceURI === old) ? old : available[0]?.voiceURI || '')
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
  /** play 接收本句剩余次数 left 和可选的文章位置 at（number），无返回值。每次重新检查选中的语音，播放失败或停止后不继续排队。 */
  function play(left: number, at?: number) {
    const line = at === undefined || at === index ? text : article?.[at]
    if (document.hidden || !line?.trim()) { stop(); return }
    const selected = localVoices().find(v => v.voiceURI === voice)
    if (!selected || !synth) { stop(); warn('所选本机语音已不可用，请重新选择。'); return }
    try {
      const u = new SpeechSynthesisUtterance(line)
      show(at)
      current.current = u
      u.lang = selected.lang; u.voice = selected; u.rate = rate
      // 只在系统确认本句结束后安排下一次。取消后迟到的事件不能继续播放新文章，也不能覆盖取词区的手写释义。
      u.onend = () => {
        if (current.current !== u) return
        current.current = null
        const next = at !== undefined && left === 1 ? at + 1 : at
        if (left === 1 && (next === undefined || !article?.[next])) { show(undefined); return }
        timer.current = window.setTimeout(() => {
          timer.current = undefined
          play(left > 1 ? left - 1 : times, next)
        }, gap * 1000)
      }
      u.onerror = () => { if (current.current === u) { current.current = null; show(undefined); warn('本机朗读失败，可改用文字核对。') } }
      synth.speak(u)
    } catch {
      current.current = null
      show(undefined)
      warn('本机朗读失败，可改用文字核对。')
    }
  }
  if (!voices.length) return <Notice>未找到本地英语语音。可请他人朗读、凭记忆输入或自行核对原句。</Notice>
  return <div className="flex flex-wrap items-center gap-2">
    <select aria-label="本机英语语音" className="ui-select max-w-full" value={voice || voices[0].voiceURI} onChange={e => { stop(); pick(e.target.value) }}>
      {voices.map((v,i) => <option value={v.voiceURI} key={i}>{v.name} · {v.lang}</option>)}
    </select>
    <select aria-label="朗读速度" className="ui-select" value={rate} onChange={e => { stop(); speed(Number(e.target.value)) }}>{[0.65,0.85,1,1.2].map(n => <option key={n} value={n}>{n} 倍速</option>)}</select>
    <select aria-label="重复次数" className="ui-select" value={times} onChange={e => { stop(); repeat(Number(e.target.value)) }}>{[1,2,3,5].map(n => <option key={n} value={n}>{n} 遍</option>)}</select>
    {(article || times > 1) && <label>间隔 <select aria-label="朗读间隔" className="ui-select w-auto" value={gap} onChange={e => { stop(); pause(Number(e.target.value)) }}>
      {[0, 1, 2, 4].map(n => <option key={n} value={n}>{n} 秒</option>)}</select></label>}
    <button type="button" className="ui-btn" disabled={!text.trim()} onClick={() => { stop(); warn(''); play(times) }}>本机朗读</button>
    {article && index + 1 < article.length && <button type="button" className="ui-btn" disabled={!text.trim()}
      onClick={() => { stop(); warn(''); play(times, index) }}>从本句连续精听</button>}
    <button className="ui-btn" onClick={stop}>停止朗读</button>
    {article && position !== undefined && <p role="status" className="w-full break-words">
      第 {position + 1} / {article.length} 句 · <span lang="en">{position === index ? text : article[position]}</span>
    </p>}
    {error && <p>{error}</p>}
  </div>
}
