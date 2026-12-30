/** 设备辅助输入和回听。图片、声音及待核对的转写仅在当前组件存活期间使用，不写入同步、离线队列或备份。 */
import { useEffect, useRef, useState } from 'react'

/** 只使用浏览器明确支持的本地识别子集。旧实现会忽略陌生属性，必须先判断属性存在再设置。 */
type Dictation = {
  processLocally: boolean; lang: string; start(): void; abort(): void
  onresult: (e: { results: ArrayLike<ArrayLike<{ transcript: string }>> }) => void
  onerror: () => void; onend: () => void
}
type DictationAPI = new () => Dictation

/** FocusInput 接收是否可用、确认追加文字的回调及可选图片入口，返回辅助输入区。权限拒绝和设备不支持均保留手动输入。 */
export function FocusInput({ disabled, append, photo }: {
  disabled: boolean; append: (text: string) => boolean; photo?: boolean
}) {
  const active = useRef<Dictation | null>(null)
  const [listening, listen] = useState(false)
  const [draft, write] = useState('')
  const [message, say] = useState('')
  const [url, show] = useState('')
  useEffect(() => () => { if (url) URL.revokeObjectURL(url) }, [url])
  useEffect(() => () => {
    const current = active.current
    active.current = null
    current?.abort()
  }, [])
  useEffect(() => {
    if (disabled && active.current) stop()
  }, [disabled])

  /** stop 无参数，放弃当前识别，无返回值。先解除会话绑定，拒绝取消后迟到的识别结果。 */
  function stop() {
    const current = active.current
    active.current = null
    current?.abort()
    listen(false)
  }

  /** start 无参数，在用户点击后请求一次本机语音识别，无返回值。缺少本地语言包时不回退到云服务。 */
  function start() {
    if (active.current || disabled) return
    const env = window as Window & { SpeechRecognition?: DictationAPI; webkitSpeechRecognition?: DictationAPI }
    const Engine = env.SpeechRecognition ?? env.webkitSpeechRecognition
    say('')
    try {
      const engine = Engine && new Engine()
      if (!engine || !('processLocally' in engine)) {
        say('此浏览器不支持本机识别，可用系统键盘听写或手动输入。')
        return
      }
      engine.processLocally = true
      engine.lang = 'zh-CN'
      engine.onresult = e => {
        if (active.current !== engine) return
        const text = e.results[0]?.[0]?.transcript?.trim()
        if (text) write(v => [v, text].filter(Boolean).join('\n'))
      }
      engine.onerror = () => {
        if (active.current === engine) { stop(); say('无法识别，请检查麦克风权限及本地中文语言包，也可手动输入。') }
      }
      engine.onend = () => {
        if (active.current === engine) { active.current = null; listen(false) }
      }
      active.current = engine
      listen(true)
      engine.start()
    } catch { stop(); say('麦克风暂不可用，请手动输入。') }
  }

  return <div className="space-y-2 text-xs text-muted">
    <div className="flex flex-wrap items-center gap-2">
      <button className="ui-btn ui-btn-sm" disabled={disabled} onClick={listening ? stop : start}>{listening ? '取消听写' : '本机语音输入'}</button>
      {photo && <label className="ui-btn ui-btn-sm relative cursor-pointer focus-within:ring-2">拍照对照
        <input aria-label="拍照对照笔记" type="file" accept="image/jpeg,image/png,image/webp" capture="environment" disabled={disabled}
          className="absolute inset-0 w-full cursor-pointer opacity-0" onChange={e => {
            const file = e.target.files?.[0]
            e.target.value = ''
            if (!file) return
            if (!['image/jpeg','image/png','image/webp'].includes(file.type) || file.size > 16 * 1024 * 1024) {
              say('请选择不超过 16 MB 的 JPEG、PNG 或 WebP 图片。')
              return
            }
            show(URL.createObjectURL(file))
            say('')
          }} />
      </label>}
    </div>
    {message && <p role="status">{message}</p>}
    {!!url && <div>
      <img className="max-h-80 max-w-full rounded-lg object-contain" src={url} alt="当前笔记对照图" onError={() => { show(''); say('图片读取失败，可继续手动输入。') }} />
      仅本页对照，不上传照片。<button className="underline" onClick={() => show('')}>移除图片</button>
    </div>}
    {!!draft && <div>
      <textarea className="ui-textarea w-full" aria-label="核对语音文字" value={draft} onChange={e => write(e.target.value)} />
      <button className="ui-btn ui-btn-sm" disabled={disabled || listening || !draft.trim()} onClick={() => {
        if (append(draft.trim())) { write(''); say('') } else say('无法追加，请检查字数或稍后重试。')
      }}>确认追加文字</button>
      <button className="ui-btn ui-btn-sm" onClick={() => write('')}>丢弃</button>
    </div>}
  </div>
}

/** SpeakReply 接收待朗读的导师回答字符串，返回本地回听按钮。没有本机声音或朗读队列被占用时只展示文字。 */
export function SpeakReply({ text }: { text: string }) {
  const [message, say] = useState('')
  const [playing, play] = useState(false)
  const own = useRef<SpeechSynthesisUtterance | null>(null)
  useEffect(() => () => {
    if (own.current) { own.current = null; window.speechSynthesis.cancel() }
  }, [text])

  /** toggle 无参数，切换当前回答的朗读，无返回值。开始前检查浏览器共享队列，避免打断其他页面的声音。 */
  function toggle() {
    const synth = window.speechSynthesis
    if (own.current) { own.current = null; synth.cancel(); play(false); return }
    const voice = synth?.getVoices().find(v => v.localService && /^zh/i.test(v.lang))
    if (!voice || synth.speaking || synth.pending) { say('本机中文朗读不可用或正在使用，请稍后重试。'); return }
    const line = new SpeechSynthesisUtterance(text)
    line.voice = voice
    line.lang = voice.lang
    line.onend = line.onerror = () => {
      if (own.current === line) { own.current = null; play(false) }
    }
    own.current = line
    say('')
    play(true)
    synth.speak(line)
  }

  return <div><button className="ui-btn ui-btn-sm" onClick={toggle}>{playing ? '停止朗读' : '本机朗读回答'}</button>
    {message && <span role="status" className="text-xs text-muted">{message}</span>}</div>
}
