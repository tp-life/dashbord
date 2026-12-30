/** 复盘润色只处理用户选中的一段文字，核对结果时仍可继续手工编辑。模型候选不参加保存或导出。 */
import { useResourceSuspension } from './useResourceVisibility'
import { useEffect, useRef, useState } from 'react'
import { AIReviewButton, useAIInvalidation, type AIApproval } from './AIReview'
import { useHiddenFeatures } from './ProjectDisplaySettings'
import { api, Notice } from './runtime'

type Field = 'reflection' | 'next'
type Props = {
  project: string
  next: string
  reflection: string
  apply: (field: Field, text: string) => void
}

/** 接收 Props（项目、人工反思、下一步与单段采纳回调），返回可选的润色入口。隐藏助手时不创建预览请求。 */
export function ReportPolish({ project, next, reflection, apply }: Props) {
  const hidden = useHiddenFeatures()
  const [field, setField] = useState<Field>('reflection')
  const source = field === 'reflection' ? reflection : next
  if (hidden.has('assist')) return null
  return <section className="space-y-2 rounded-md border border-hairline-soft p-3">
    <p className="text-muted">可选 AI 润色 · 仅发送选中的文字。核对后可替换原文，其他栏目和本机证据不会附带发送。</p>
    <div className="flex flex-wrap items-center gap-2">
      <select className="ui-select" aria-label="润色栏目" value={field}
        onChange={event => setField(event.target.value === 'next' ? 'next' : 'reflection')}>
        <option value="reflection">人工反思</option>
        <option value="next">下一步</option>
      </select>
    </div>
    {source.trim() ? <Paragraph key={JSON.stringify([project, field, source])} project={project} field={field} source={source} apply={apply} />
      : <p>请先填写所选栏目。</p>}
  </section>
}

/** 接收 project（项目）、field（栏目）、source（原文）和 apply（替换回调），返回一次预览与对照区域。
 * 切换栏目、修改原文或退出预览时卸载，取消本次请求并丢弃迟到结果。失败不重放一次性确认。
 */
function Paragraph({ project, field, source, apply }: Pick<Props, 'project' | 'apply'> & { field: Field; source: string }) {
  const url = '/api/projects-hub/' + encodeURIComponent(project) + '/ai/report-polish'
  const input = { field, text: source }
  const [draft, setDraft] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const request = useRef<AbortController | null>(null)
  useEffect(() => () => request.current?.abort(), [])
  /** 无参数、无返回值或异常。只废弃待核对的输出，用户在复盘中编辑的原文仍由父组件保留。 */
  function discard() {
    request.current?.abort()
    request.current = null
    setDraft('')
    setBusy(false)
    setError('')
  }
  useAIInvalidation(discard)
  useResourceSuspension(discard)

  /** 接收 approval（仅一次有效的预览回执），返回请求完成的 Promise。用户停止后不接受部分或迟到的候选。 */
  async function send(approval: AIApproval) {
    if (request.current) return
    const controller = new AbortController()
    request.current = controller
    setBusy(true)
    setError('')
    try {
      const response = await api<{ text: string }>(url, {
        method: 'POST', signal: controller.signal, timeoutMs: 95000,
        body: JSON.stringify({ ...input, confirmation: approval.confirmation }),
      })
      if (!controller.signal.aborted) setDraft(response.text)
    } catch (cause) {
      if (!controller.signal.aborted) setError(cause instanceof Error ? cause.message : '本次润色失败，原文已保留')
    } finally {
      if (request.current === controller) {
        request.current = null
        if (!controller.signal.aborted) setBusy(false)
      }
    }
  }

  /** 无参数和返回值。只中止当前窗口这段文字的请求，避免影响同一项目的其他任务会话。 */
  function stop() {
    request.current?.abort()
    request.current = null
    setBusy(false)
    setError('已停止等待本次润色，已发送的内容无法撤回。')
  }

  return <div className="space-y-2">
    {error && <Notice tone="warn">{error}</Notice>}
    {busy ? <button type="button" className="ui-btn" onClick={stop}>停止本次润色</button> : draft ? <>
      <div className="grid gap-2 sm:grid-cols-2">
        <div><strong>原文</strong><p className="whitespace-pre-wrap break-words">{source}</p></div>
        <div><strong>候选 · 请核对事实和数字</strong><p className="whitespace-pre-wrap break-words">{draft}</p></div>
      </div>
      <div className="flex flex-wrap gap-2">
        <button type="button" className="ui-btn" onClick={() => setDraft('')}>保留原文</button>
        <button type="button" className="ui-btn" onClick={() => { apply(field, draft); setDraft('') }}>替换所选段落</button>
      </div>
    </> : <AIReviewButton className="ui-btn" url={url} input={input} onSend={send}>预览润色请求</AIReviewButton>}
  </div>
}

