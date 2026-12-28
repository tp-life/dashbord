/** 浏览器、移动端与桌面浮窗共用同一快捷录入表单。 */
import { useEffect, useRef, useState } from 'react'
import { Mic, X } from 'lucide-react'
import { discardFailedCapture, flushOfflineQueue, makeCapture, submitCapture, type CaptureKind } from '../shell/offlineQueue'

const labels = { note: '闪记', todo: '待办', collect: '收藏' }
interface SpeechInput {
  lang: string
  onresult: (e: { results: { transcript: string }[][] }) => void
  onerror: () => void
  onend: () => void
  start(): void
  abort(): void
}
type SpeechFactory = new () => SpeechInput
const browser = window as Window & { SpeechRecognition?: SpeechFactory; webkitSpeechRecognition?: SpeechFactory }
const Recognizer = browser.SpeechRecognition || browser.webkitSpeechRecognition

/** 挂载快速捕手。standalone 表示独立入口，返回表单或空节点。存储、语音和请求错误原地展示。 */
export function QuickCapture({ standalone = false }: { standalone?: boolean }) {
  const [open, setOpen] = useState(standalone)
  const [kind, setKind] = useState<CaptureKind>('note')
  const [value, setValue] = useState('')
  const [busy, setBusy] = useState(false)
  const [status, setStatus] = useState('')
  const [blocked, setBlocked] = useState('')
  const [pending, setPending] = useState(0)
  const speech = useRef<SpeechInput | null>(null)
  const [listening, setListening] = useState(false)
  const dialog = useRef<HTMLDialogElement>(null)

  /** 恢复网络或手动重试时刷新待发数。无参数，返回异步完成信号，失败显示原因。 */
  async function retry() {
    try {
      const result = await flushOfflineQueue()
      setPending(result.count)
      setBlocked(result.blocked)
      setStatus(result.error || (result.count ? '等待联网后发送' : ''))
    } catch (err) {
      setStatus((err as Error).message)
    }
  }

  /** 登录后的主窗口可明确丢弃失败队头。无参数，返回异步完成信号，存储失败时原地提示。 */
  async function discard() {
    if (!blocked || !window.confirm('永久丢弃最早的一条失败记录？该操作无法撤销。')) return
    try {
      await discardFailedCapture(blocked)
      await retry()
    } catch (err) {
      setStatus((err as Error).message)
    }
  }

  /** 停止当前语音识别。无参数、无返回值。先解绑会话，避免关闭后迟到的结果修改草稿或误报权限错误。 */
  function stopDictation() {
    const active = speech.current
    speech.current = null
    setListening(false)
    active?.abort()
  }

  useEffect(() => {
    /** 打开捕手并复核待发状态。无参数与返回值，异常在重试函数内展示。 */
    function show() {
      setOpen(true)
      void retry()
    }
    window.addEventListener('dashbord:capture', show)
    window.addEventListener('online', retry)
    void retry()
    return () => {
      window.removeEventListener('dashbord:capture', show)
      window.removeEventListener('online', retry)
      stopDictation()
    }
  }, [])
  useEffect(() => {
    if (open) dialog.current?.showModal()
    else stopDictation()
  }, [open])

  /** 仅在用户点击时调用浏览器语音识别。无参数与返回值，权限拒绝时保留原文。 */
  function dictate() {
    if (!Recognizer) return
    if (speech.current) {
      stopDictation()
      return
    }
    const failure = '语音识别失败，请检查麦克风权限或改用键盘'
    try {
      const input = new Recognizer()
      speech.current = input
      input.lang = 'zh-CN'
      setStatus('')
      input.onresult = (event) => {
        const text = event.results[0]?.[0]?.transcript
        if (speech.current === input && text) setValue((v) => v + text)
      }
      input.onerror = () => {
        if (speech.current !== input) return
        setStatus(failure)
        input.onend()
      }
      input.onend = () => {
        if (speech.current !== input) return
        speech.current = null
        setListening(false)
      }
      setListening(true)
      input.start()
    } catch {
      speech.current = null
      setListening(false)
      setStatus(failure)
    }
  }

  /** 提交当前草稿。无参数，返回异步完成信号。只有远端确认或本机事务提交后才清空输入。 */
  async function save() {
    if (busy || listening) return
    setBusy(true)
    try {
      const count = await submitCapture(makeCapture(kind, value))
      setValue('')
      setPending(count)
      setStatus(count ? '已存本机，等待发送' : '已保存' + labels[kind])
      if (count && navigator.onLine && !blocked) void retry()
    } catch (err) {
      setStatus((err as Error).message)
    } finally {
      setBusy(false)
    }
  }

  if (!open) return null
  return (
    <dialog
      ref={dialog}
      aria-label="快速捕手"
      className="m-auto w-[min(94vw,460px)] rounded-2xl border border-hairline bg-surface p-4 text-ink shadow-xl backdrop:bg-black/30"
      onCancel={(e) => {
        if (standalone) e.preventDefault()
      }}
      onClose={() => setOpen(false)}
    >
      <div className="mb-3 flex items-center gap-1">
        {(Object.keys(labels) as CaptureKind[]).map((key) => (
          <button
            key={key}
            className={`rounded-lg px-3 py-1.5 text-sm ${key === kind ? 'bg-primary text-on-primary' : 'text-muted hover:bg-surface-strong'}`}
            aria-pressed={key === kind}
            disabled={busy || listening}
            onClick={() => setKind(key)}
          >
            {labels[key]}
          </button>
        ))}
        {standalone ? (
          <a className="ml-auto text-xs text-muted" href="/">
            工作台
          </a>
        ) : (
          <button className="ui-icon-btn ml-auto" aria-label="关闭" onClick={() => dialog.current?.close()}>
            <X size={16} />
          </button>
        )}
      </div>
      <textarea
        autoFocus
        disabled={busy}
        aria-label={labels[kind]}
        className="w-full resize-none rounded-xl border border-hairline bg-canvas p-3 text-base outline-none focus:border-primary"
        rows={4}
        placeholder={kind === 'note' ? '追加到今日笔记…' : kind === 'todo' ? '加入待办收件箱…' : '粘贴网页地址 https://…'}
        value={value}
        onChange={(e) => setValue(e.target.value)}
        onKeyDown={(e) => {
          if (e.key === 'Enter' && (e.ctrlKey || e.metaKey)) void save()
        }}
      />
      {blocked && !standalone && (
        <button type="button" className="text-xs text-muted underline" onClick={discard}>
          丢弃首条失败记录
        </button>
      )}
      <div className="mt-3 flex flex-wrap items-center gap-2">
        {Recognizer && kind !== 'collect' && (
          <button
            type="button"
            disabled={busy}
            className="ui-btn"
            onClick={dictate}
            title="使用浏览器语音识别，可能由浏览器联网处理"
          >
            <Mic size={15} />
            {listening ? '停止' : '语音'}
          </button>
        )}
        <span role="status" className="min-w-0 flex-1 text-xs text-muted">
          {status}
        </span>
        {pending > 0 && (
          <button type="button" className="ui-btn ui-btn-sm" onClick={retry}>
            重试 · {pending}
          </button>
        )}
        <button className="ui-btn ui-btn-primary" onClick={save} disabled={busy || listening || !value.trim()}>
          {busy ? '提交中…' : '保存'}
        </button>
      </div>
    </dialog>
  )
}
