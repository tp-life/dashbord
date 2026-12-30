// 单次划线讲解独立于原件预览和本地自测。授权、文字与回答仅在对话框内存中保留，离线不排队、不自动重发。
import { useEffect, useRef, useState } from 'react'
import { modes } from './Advice'
import type { Item } from './materials'
import { QuoteLine, type Quote } from './TutorBudget'
import { api, Dialog, Notice, useLiveEvent } from './runtime'
import { errText } from './shared'

type Props = { scope: string; item: Item; close: () => void }
type Selection = { material: string; heads: string[]; source: Pick<Item['value']['source'], 'format' | 'mark' | 'stamp'>; text: string }
type Question = { purpose: 'coach'; text: string; mode: string; passage: Selection }
type Ticket = {
  id: string; expires: number; quote?: Quote
  route: { provider: string; site: string; model: string; proxy: boolean }
  prompt: { user: string; system: string; limit: number }
}
type Reply = { answer: string; basis: string; inference: string; next: string }
const path = '/api/practice/tutor'

/** revoke 接收本次预览编号，异步停止请求并释放服务端凭据。无编号时直接结束，失败不重试，已发送请求可能产生费用。 */
async function revoke(id: string) {
  if (id) await api(path, { method: 'POST', body: JSON.stringify({ action: 'stop', id }), timeoutMs: 8000 })
}

/** PassageTutor 接收当前资料、工作区与关闭回调，返回只读授权、选段、本次模型核对与回答。版本失效或未配置模型时保留手写问题供复制。 */
export function PassageTutor({ item, scope, close }: Props) {
  const [excerpt, showExcerpt] = useState('')
  const [selected, choose] = useState('')
  const [question, ask] = useState('')
  const [mode, teach] = useState('socratic')
  const [preview, showPreview] = useState<{ ticket: Ticket; input: Question }>()
  const [reply, answer] = useState<Reply>()
  const [error, report] = useState('')
  const [busy, wait] = useState(false)
  const selection = useRef<HTMLTextAreaElement>(null)
  const active = useRef<AbortController | null>(null)
  const ticketID = useRef('')

  // 同一来源发生变更时清掉临时文字，避免已撤销的原件和推断仍显示在旧页面。不主动读取新版本。
  useLiveEvent(event => {
    const topic = item.value.source.format === 'book' ? 'books.changed' : item.value.source.format === 'bookmark' ? 'collect.changed' : 'rss.changed'
    if (event.type === 'reset' || event.type === topic) {
      discard()
      showExcerpt(''); choose('')
      report('来源发生变化，请重新核对划线。已发送的内容无法撤回。')
    }
  })

  /** discard 无参数，撤销本次发送许可，清除预览和结果。停止失败时提示核账，迟到响应不会覆盖新操作。 */
  function discard() {
    active.current?.abort()
    active.current = null
    const id = ticketID.current
    ticketID.current = ''
    wait(false); showPreview(undefined); answer(undefined)
    if (id) void revoke(id).catch(() => report('未能确认停止，请在私人导师中核对用量。'))
  }

  useEffect(() => {
    /** hide 无参数，页面隐藏即关闭选段，避免切换工作区后继续展示。无返回值或错误。 */
    function hide() { if (document.hidden) close() }
    document.addEventListener('visibilitychange', hide)
    // 卸载后清除在途请求和未用授权。原页面已关闭，停止失败由导师调用记录保留待核账状态。
    return () => {
      document.removeEventListener('visibilitychange', hide)
      active.current?.abort()
      void revoke(ticketID.current).catch(() => {})
    }
  }, [close])
  useEffect(() => {
    if (!preview) return
    // 终端计时只限制页面按钮，授权最终以服务端时钟为准。
    const timer = window.setTimeout(() => {
      discard(); report('预览已过期，请重新核对选文与模型。')
    }, Math.max(0, preview.ticket.expires * 1000 - Date.now()))
    return () => window.clearTimeout(timer)
  }, [preview])

  /** narrow 无参数，读取本人在只读框内的选区，返回前更新待发送文字。空选区不会回退到全文，提示重新选择。 */
  function narrow() {
    const box = selection.current
    const text = box?.value.slice(box.selectionStart, box.selectionEnd)
    if (!text?.trim()) { report('请先在上方划线中选中连续文字。'); return }
    choose(text); report('')
  }

  /** perform 接收读取、预览或发送动作，返回异步任务。逐步授权，确认仅重用冻结输入，超时或失败不重发。 */
  async function perform(action: 'read' | 'preview' | 'run') {
    if (!scope || active.current || (action === 'run' && !preview)) return
    const controller = new AbortController()
    active.current = controller
    wait(true); report('')
    // 仅向工作台提供核对所需的弱引用，不提交整份书目、其他来源、历史版本或个人进度。
    const { format, mark, stamp } = item.value.source
    const passage = { material: item.material, heads: item.heads, source: { format, mark, stamp } }
    const options = { method: 'POST', cache: 'no-store', headers: { 'X-Practice-Scope': scope }, signal: controller.signal } as const
    try {
      if (action === 'read') {
        const result = await api<{ text: string }>('/api/practice/materials/tutor-passage', {
          ...options, body: JSON.stringify({ passage, allow: true }),
        })
        if (!controller.signal.aborted) { showExcerpt(result.text); choose(result.text) }
      } else if (action === 'preview') {
        const input: Question = { purpose: 'coach', mode, text: question, passage: { ...passage, text: selected } }
        const ticket = await api<Ticket>(path, { ...options, body: JSON.stringify({ action, input }) })
        if (controller.signal.aborted) { void revoke(ticket.id).catch(() => {}); return }
        ticketID.current = ticket.id
        showPreview({ ticket, input })
      } else if (preview) {
        const result = await api<{ reply: Reply }>(path, { ...options, timeoutMs: 105000,
          body: JSON.stringify({ action, id: preview.ticket.id, input: preview.input, confirm: true }) })
        if (controller.signal.aborted) return
        ticketID.current = ''
        showPreview(undefined); answer(result.reply)
      }
    } catch (e) {
      if (!controller.signal.aborted) {
        discard()
        report(errText(e, '请求未完成，请核对原件与导师设置。也可以继续本地自测。'))
      }
    } finally {
      if (active.current === controller) { active.current = null; wait(false) }
    }
  }

  return <Dialog open title="请导师讲解划线" onClose={close}>
    <div className="space-y-3 text-sm">
      {error && <Notice tone="warn">{error}</Notice>}
      {!excerpt ? <>
        <p>只读取当前划线的前 500 字。可缩小选段，核对问题、模型与费用后再决定是否发送。书签和整页快照没有划线文字。</p>
        <button type="button" className="ui-btn" disabled={busy} onClick={() => void perform('read')}>允许本次读取划线</button>
      </> : reply ? <>
        <p className="whitespace-pre-wrap">{reply.answer}</p>
        {reply.basis && <p>引用依据 · {reply.basis}</p>}
        {reply.inference && <p>待核对推断 · {reply.inference}</p>}
        {reply.next && <p>练习建议 · {reply.next}</p>}
        <p className="text-muted">关闭后清除本轮内容，不进入长期记忆。</p>
      </> : preview ? <>
        <p>{preview.ticket.route.provider} · {preview.ticket.route.model} · {preview.ticket.route.site}{preview.ticket.route.proxy ? ' · 经代理' : ' · 直连'}</p>
        <p className="max-h-56 overflow-auto whitespace-pre-wrap break-words">{preview.ticket.prompt.user}</p>
        <details><summary>查看完整系统指令</summary>{preview.ticket.prompt.system}</details>
        <QuoteLine quote={preview.ticket.quote} limit={preview.ticket.prompt.limit} />
        <p>请确认有权将所选内容发给上述模型。已经发送的文字和费用无法撤回。</p>
        <button className="ui-btn ui-btn-primary" type="button" disabled={busy} onClick={() => void perform('run')}>仅授权本次发送</button>
        {!busy && <button className="ui-btn ml-2" type="button" onClick={discard}>返回修改</button>}
      </> : <fieldset className="min-w-0 space-y-2" disabled={busy}>
        <textarea className="ui-textarea w-full" aria-label="原划线" readOnly rows={4} ref={selection} value={excerpt} />
        <div className="flex flex-wrap gap-2">
          <button type="button" className="ui-btn" onClick={narrow}>仅使用选中文字</button>
          <button type="button" className="ui-btn" onClick={() => choose(excerpt)}>使用整段</button>
        </div>
        <p className="whitespace-pre-wrap break-words text-muted">待发送选段 · {selected}</p>
        <select className="ui-select" aria-label="教学方式" value={mode} onChange={e => teach(e.target.value)}>
          {Object.entries(modes).map(([value, label]) => <option key={value} value={value}>{label}</option>)}
        </select>
        <textarea className="ui-textarea w-full" aria-label="本次问题" rows={3} value={question} maxLength={4000}
          placeholder="这段话中，哪个前提最容易被忽略？" onChange={e => ask(e.target.value)} />
        <button className="ui-btn" type="button" disabled={!question.trim() || !selected.trim()} onClick={() => void perform('preview')}>核对本次发送范围</button>
      </fieldset>}
      {busy && <button type="button" className="ui-btn" onClick={discard}>停止本次请求</button>}
      <button type="button" className="ui-btn" onClick={close}>关闭并清除</button>
    </div>
  </Dialog>
}
