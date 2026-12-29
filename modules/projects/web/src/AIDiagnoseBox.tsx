import { AIReviewButton } from './AIReview'
import { useEffect, useRef, useState } from 'react'
import { Loader2, Sparkles, X } from 'lucide-react'
import { streamSSE } from './runtime'
import { projectAiApi } from './api'

/**
 * Reusable AI failure-log diagnosis button + streaming markdown/text panel.
 * Automatically stays hidden when AI is not configured.
 */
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
  payload: { source: 'ci' | 'script'; run_id?: string; job_id?: number }
  onStart: (url: string, body: unknown) => void
  busy: boolean
}) {
  const ready = useAIReady()
  if (!ready) return null
  return (
    <AIReviewButton
      type="button"
      className="ui-btn h-7 px-2 text-[12px]"
      disabled={busy}
      url={projectAiApi.diagnoseUrl(projectId)}
      input={payload}
      onSend={(approval) => onStart(projectAiApi.diagnoseUrl(projectId), { ...payload, ...approval })}
      title="用 AI 分析失败日志并给出排查与修复建议"
    >
      {busy ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Sparkles className="h-3.5 w-3.5 text-primary" />}
      AI 诊断
    </AIReviewButton>
  )
}

export function useAIDiagnose() {
  const [open, setOpen] = useState(false)
  const [busy, setBusy] = useState(false)
  const [text, setText] = useState('')
  const [err, setErr] = useState('')
  const abortRef = useRef<AbortController | null>(null)

  useEffect(() => () => abortRef.current?.abort(), [])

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
          acc += delta
          setText(acc)
        },
        ctrl.signal,
      )
    } catch (e: any) {
      if (e.name !== 'AbortError') setErr(e.message || '诊断失败')
    } finally {
      setBusy(false)
    }
  }

  const close = () => {
    abortRef.current?.abort()
    setOpen(false)
    setBusy(false)
  }

  return { open, busy, text, err, start, close }
}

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
