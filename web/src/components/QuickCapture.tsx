/** 浏览器、移动端与桌面浮窗共用同一快捷录入表单（A12：接入统一快捷解析预览）。 */
import { useEffect, useMemo, useRef, useState } from 'react'
import { Mic, X } from 'lucide-react'
import { api } from '../api'
import {
  discardFailedCapture,
  flushOfflineQueue,
  makeCapture,
  submitCapture,
  type CaptureKind,
  type QuickParseDraft,
} from '../shell/offlineQueue'

const labels = { note: '闪记', todo: '待办', collect: '收藏' }
const prioLabels = ['', '低优', '中优', '高优']

function localDateKey(d = new Date()): string {
  return [d.getFullYear(), d.getMonth() + 1, d.getDate()].map((n) => String(n).padStart(2, '0')).join('-')
}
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
  const [parsed, setParsed] = useState<QuickParseDraft | null>(null)
  const [forceTodo, setForceTodo] = useState(false)
  const [tagOverride, setTagOverride] = useState(false)
  const speech = useRef<SpeechInput | null>(null)
  const [listening, setListening] = useState(false)
  const dialog = useRef<HTMLDialogElement>(null)

  const firstLine = useMemo(() => {
    const trimmed = value.trim()
    const nl = trimmed.indexOf('\n')
    return nl < 0 ? trimmed : trimmed.slice(0, nl).trim()
  }, [value])

  // A12：待办模式下防抖调用统一后端解析接口，提供可点击纠正的实时预览，离线时自动跳过不阻塞提交。
  useEffect(() => {
    if (!open || kind !== 'todo' || !firstLine || !navigator.onLine) {
      setParsed(null)
      return
    }
    setForceTodo(false)
    setTagOverride(false)
    let cancelled = false
    const timer = window.setTimeout(async () => {
      try {
        const tz = Intl.DateTimeFormat().resolvedOptions().timeZone || 'Asia/Shanghai'
        const res = await api<QuickParseDraft>('/api/schedule/quick-parse', {
          method: 'POST',
          body: JSON.stringify({
            text: firstLine,
            reference_date: localDateKey(),
            timezone: tz,
          }),
          timeoutMs: 4000,
        })
        if (!cancelled) setParsed(res)
      } catch {
        if (!cancelled) setParsed(null)
      }
    }, 200)
    return () => {
      cancelled = true
      window.clearTimeout(timer)
    }
  }, [open, kind, firstLine])

  const effectiveParsed = useMemo<QuickParseDraft | null>(() => {
    if (!parsed) return null
    let next: QuickParseDraft = { ...parsed, tags: [...(parsed.tags || [])] }
    if (forceTodo && next.kind === 'event') {
      next = {
        ...next,
        kind: 'todo',
        due_at: next.start_at || null,
        start_at: null,
        end_at: null,
      }
    }
    if (tagOverride && next.ambiguous_tag) {
      next = {
        ...next,
        list_id: '',
        list_name: '',
        tags: next.tags?.includes(next.ambiguous_tag) ? next.tags : [...(next.tags || []), next.ambiguous_tag],
      }
    }
    return next
  }, [parsed, forceTodo, tagOverride])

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
      const item = makeCapture(kind, value, new Date(), kind === 'todo' ? effectiveParsed : null)
      const count = await submitCapture(item)
      setValue('')
      setParsed(null)
      setPending(count)
      const savedLabel = item.kind === 'event' ? '日程' : labels[kind]
      setStatus(count ? '已存本机，等待发送' : '已保存' + savedLabel)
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
        placeholder={
          kind === 'note'
            ? '追加到今日笔记…'
            : kind === 'todo'
              ? '如「周五前完成报告 预计2小时 !高 #工作」或「明天下午三点开会 1小时」…'
              : '粘贴网页地址 https://…'
        }
        value={value}
        onChange={(e) => setValue(e.target.value)}
        onKeyDown={(e) => {
          if (e.key === 'Enter' && (e.ctrlKey || e.metaKey)) void save()
        }}
      />
      {kind === 'todo' && effectiveParsed && (
        <div className="mt-2 flex flex-wrap items-center gap-1.5 rounded-lg border border-hairline bg-canvas px-2.5 py-1.5 text-[11px] text-muted">
          <button
            type="button"
            className="rounded bg-primary-soft px-1.5 py-0.5 font-medium text-primary-ink"
            title={parsed?.kind === 'event' ? '点击切换为待办或日程' : undefined}
            onClick={() => parsed?.kind === 'event' && setForceTodo((v) => !v)}
          >
            {effectiveParsed.kind === 'event' ? '定时日程（点此转待办）' : '待办'}
          </button>
          <span className="max-w-[180px] truncate font-medium text-ink">{effectiveParsed.title}</span>
          {effectiveParsed.planned_date && (
            <span className="rounded bg-surface-strong px-1.5 py-0.5">计划 {effectiveParsed.planned_date}</span>
          )}
          {effectiveParsed.due_at && (
            <span className="rounded bg-surface-strong px-1.5 py-0.5">
              截止 {new Date(effectiveParsed.due_at).toLocaleDateString('zh-CN', { month: 'numeric', day: 'numeric' })}
            </span>
          )}
          {effectiveParsed.kind === 'event' && effectiveParsed.start_at && (
            <span className="rounded bg-surface-strong px-1.5 py-0.5">
              {new Date(effectiveParsed.start_at).toLocaleString('zh-CN', {
                month: 'numeric',
                day: 'numeric',
                hour: '2-digit',
                minute: '2-digit',
              })}
            </span>
          )}
          {(effectiveParsed.priority || 0) > 0 && (
            <span className="rounded bg-surface-strong px-1.5 py-0.5 text-tone-warn">
              {prioLabels[effectiveParsed.priority || 0]}
            </span>
          )}
          {(effectiveParsed.est_minutes || 0) > 0 && (
            <span className="rounded bg-surface-strong px-1.5 py-0.5">预计 {effectiveParsed.est_minutes} 分钟</span>
          )}
          {effectiveParsed.list_name && (
            <button
              type="button"
              className="rounded bg-surface-strong px-1.5 py-0.5 text-ink"
              title={effectiveParsed.ambiguous_tag ? '同名清单，点此改为普通标签' : undefined}
              onClick={() => effectiveParsed.ambiguous_tag && setTagOverride((v) => !v)}
            >
              清单:{effectiveParsed.list_name}
              {effectiveParsed.ambiguous_tag ? ' ⇄' : ''}
            </button>
          )}
          {(effectiveParsed.tags || []).map((tg) => (
            <span key={tg} className="rounded bg-surface-sunken px-1.5 py-0.5">
              #{tg}
            </span>
          ))}
        </div>
      )}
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
