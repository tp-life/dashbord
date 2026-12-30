/** 项目失败诊断只展示本次已确认请求的增量，不持久化日志或模型结果。 */
import { useResourceSuspension } from './useResourceVisibility'
import { AIReviewButton, useAIInvalidation } from './AIReview'
import { useEffect, useRef, useState } from 'react'
import { Loader2, Sparkles, X } from 'lucide-react'
import { streamSSE } from './runtime'
import { projectAiApi } from './api'

/** 无参数，返回本机模型是否就绪（boolean）。查询失败时隐藏入口。 */
export function useAIReady(): boolean {
  const [ready, setReady] = useState(false)
  useEffect(() => {
    projectAiApi.status().then((r) => setReady(r.configured), () => setReady(false))
  }, [])
  return ready
}

/** 用项目 ID、作业标识、启动回调和忙碌标记返回诊断入口。预览失败时不会传送客户端日志。 */
export function AIDiagnoseTrigger({
  projectId,
  payload,
  onStart,
  busy,
}: {
  projectId: string
  payload: { source: 'script'; run_id: string } | {
    source: 'ci-lines'; job_id: number; log_source: string; log_revision: string; lines: { from: number; to: number }
  }
  onStart: (url: string, body: unknown) => void
  busy: boolean
}) {
  const ready = useAIReady()
  if (!ready) return null
  return (
    <AIReviewButton
      type="button"
      className={payload.source === 'ci-lines' ? 'ui-btn min-h-11' : 'ui-btn h-7 px-2 text-[12px]'}
      disabled={busy}
      url={projectAiApi.diagnoseUrl(projectId)}
      input={payload}
      onSend={(approval) => onStart(projectAiApi.diagnoseUrl(projectId), { ...payload, ...approval })}
      title="用 AI 分析失败日志并给出排查与修复建议"
    >
      {busy ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Sparkles className="h-3.5 w-3.5 text-primary" />}
      {payload.source === 'ci-lines' ? '预览选段诊断' : 'AI 诊断'}
    </AIReviewButton>
  )
}

/** 无参数，返回诊断面板状态及启动、关闭操作。网络异常仅展示在仍有效的会话中。 */
export function useAIDiagnose() {
  const [open, setOpen] = useState(false)
  const [busy, setBusy] = useState(false)
  const [text, setText] = useState('')
  const [err, setErr] = useState('')
  const abortRef = useRef<AbortController | null>(null)

  useEffect(() => () => abortRef.current?.abort(), [])

  /** 接收 url（诊断接口）和 body（已确认的选择），返回 Promise<void>。新请求替换旧请求，迟到结果直接丢弃。 */
  const start = async (url: string, body: unknown) => {
    abortRef.current?.abort()
    const ctrl = new AbortController()
    abortRef.current = ctrl
    setOpen(true)
    setBusy(true)
    setText('')
    setErr('')
    let acc = ''
    try {
      await streamSSE(
        url,
        body,
        (delta) => {
          if (ctrl.signal.aborted) return
          acc += delta
          setText(acc)
        },
        ctrl.signal,
      )
    } catch (e: any) {
      if (!ctrl.signal.aborted && e.name !== 'AbortError') setErr(e.message || '诊断失败')
    } finally {
      if (abortRef.current === ctrl && !ctrl.signal.aborted) {
        abortRef.current = null
        setBusy(false)
      }
    }
  }

  /** 无参数或返回值。关闭或撤权后同步中止增量接收，清除未保存的诊断与异常。 */
  const close = () => {
    abortRef.current?.abort()
    abortRef.current = null
    setText('')
    setErr('')
    setOpen(false)
    setBusy(false)
  }

  useAIInvalidation(close)
  useResourceSuspension(close)
  return { open, busy, text, err, start, close }
}

/** 接收显示状态与忙碌标记（布尔）、内容与错误（字符串）、关闭回调，返回诊断面板或空值，无异常。 */
export function AIDiagnosePanel({
  open,
  busy,
  text,
  err,
  onClose,
}: {
  open: boolean
  busy: boolean
  text: string
  err: string
  onClose: () => void
}) {
  if (!open) return null
  return (
    <div className="rounded-lg border border-tone-info-line bg-tone-info-soft/30 p-3 text-[12.5px]">
      <div className="mb-1.5 flex items-center justify-between gap-2">
        <span className="inline-flex items-center gap-1.5 font-medium text-ink">
          {busy ? <Loader2 className="h-3.5 w-3.5 animate-spin text-primary" /> : <Sparkles className="h-3.5 w-3.5 text-primary" />}
          AI 失败日志诊断
        </span>
        <button type="button" className="rounded p-0.5 text-muted hover:text-ink" onClick={onClose} aria-label="关闭诊断">
          <X className="h-3.5 w-3.5" />
        </button>
      </div>
      {err ? (
        <div className="text-tone-error">{err}</div>
      ) : (
        <pre className="max-h-56 overflow-y-auto whitespace-pre-wrap font-sans leading-relaxed text-body">
          {text || (busy ? '正在分析失败原因…' : '')}
        </pre>
      )}
    </div>
  )
}
