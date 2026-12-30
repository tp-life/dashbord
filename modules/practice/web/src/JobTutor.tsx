// 面试分析只在本页保留。每次请求绑定一个已选摘录或当前问题与回答，修改材料、计时到期或离开时撤销。
import { useEffect, useRef, useState } from 'react'
import { api, Notice } from './runtime'
import { QuoteLine, type Quote } from './TutorBudget'
import { errText } from './shared'
import type { JobConfig } from './jobModel'

type Props = {
  scope: string; config: JobConfig; source: string; text: string
  round?: { session: string; turn: number; prompt: string }
  allowed?: () => boolean; useQuestion: (value: string) => void
}
type Ticket = { id: string; expires: number; route: { site: string; provider: string; model: string; proxy: boolean }; quote: Quote; prompt: { system: string; user: string; limit: number } }
type Reply = { answer: string; basis: string; inference: string; next: string }
const path = '/api/practice/tutor'

/** JobTutor 接收岗位配置、单份许可内容、可选轮次与采用回调。返回本轮预览控件，内容变更时连同旧请求一起卸载，避免陈旧答案。 */
export function JobTutor({ scope, config, source, text, round, allowed, useQuestion }: Props) {
  const { role, level, style } = config
  // 只显式复制允许传递的岗位字段。运行中的场次对象还带有整套未答题目，不得直接展开。
  const input = { purpose: round ? 'job_follow' : 'job_focus', text, job: { role, level, style, source, ...round } }
  if (!text.trim() || !role.trim()) return null
  if (Array.from(text).length > 4000) return <p>如需模型分析，请将本次摘录缩短到 4000 字以内。</p>
  return <JobRequest key={JSON.stringify(input)} scope={scope} input={input} allowed={allowed} useQuestion={useQuestion} />
}

/** JobRequest 接收固定身份、输入及采用回调。返回手动发送与审阅控件。超时或取消不重发，未采用时不写入任何会话。 */
function JobRequest({ scope, input, allowed, useQuestion }: Pick<Props, 'scope' | 'allowed' | 'useQuestion'> & { input: { purpose: string; text: string } }) {
  const [ticket, preview] = useState<Ticket>()
  const [reply, display] = useState<Reply>()
  const [error, report] = useState('')
  const [busy, wait] = useState(false)
  const active = useRef<AbortController | null>(null)
  const id = useRef('')
  /** stop 无参数，撤回尚未交付的票据，无返回值。即使撤销接口失败，也放弃已取消的响应。 */
  function stop() {
    active.current?.abort()
    active.current = null
    if (id.current) void api(path, { method: 'POST', body: JSON.stringify({ action: 'stop', id: id.current }) }).catch(() => undefined)
    id.current = ''
  }
  useEffect(() => stop, [])
  useEffect(() => {
    if (!ticket) return
    const timeout = window.setTimeout(() => {
      stop(); preview(undefined); wait(false); report('许可到期，请核对用量后再操作。')
    }, Math.max(0, ticket.expires * 1000 - Date.now()))
    return () => window.clearTimeout(timeout)
  }, [ticket])
  /** submit 无参数，异步核对或执行本次授权。只在用户第二次点击后访问模型，失败保留手动训练入口。 */
  async function submit() {
    if (active.current || (allowed && !allowed())) return
    const ctl = new AbortController()
    active.current = ctl
    const options = { method: 'POST', cache: 'no-store', signal: ctl.signal, headers: { 'X-Practice-Scope': scope } } as const
    wait(true); report('')
    try {
      if (!ticket) {
        const data = await api<Ticket>(path, { ...options, body: JSON.stringify({ action: 'preview', input }) })
        if (ctl.signal.aborted) {
          void api(path, { method: 'POST', body: JSON.stringify({ action: 'stop', id: data.id }) }).catch(() => undefined)
          return
        }
        id.current = data.id
        preview(data)
      } else {
        const result = await api<{ reply: Reply }>(path, { ...options, timeoutMs: 100000, body: JSON.stringify({ action: 'run', input, id: ticket.id, confirm: true }) })
        if (!ctl.signal.aborted && (!allowed || allowed())) { id.current = ''; display(result.reply); preview(undefined) }
      }
    } catch (e) {
      if (!ctl.signal.aborted) { stop(); wait(false); preview(undefined); report(errText(e, '请核对账单，也可继续手动训练。')) }
    } finally { if (active.current === ctl) { active.current = null; wait(false) } }
  }
  return <section className="space-y-2 text-sm">
    {error && <Notice tone="warn">{error}</Notice>}
    {ticket && <>
      <p>{ticket.route.provider} · {ticket.route.model} · {ticket.route.site} · {ticket.route.proxy ? '经代理' : '直连'}</p>
      <p className="max-h-40 overflow-auto whitespace-pre-wrap break-words">{ticket.prompt.user}</p>
      <details><summary>查看指令</summary>{ticket.prompt.system}</details>
      <QuoteLine quote={ticket.quote} limit={ticket.prompt.limit} />
    </>}
    {reply ? <>
      <p>摘录依据 · {reply.basis}</p><p>待核实推断 · {reply.inference}</p>
      <p>自查建议 · {reply.next}</p>
      <label>候选问题，可删去私密内容<textarea className="ui-textarea w-full" value={reply.answer} maxLength={600} onChange={e => display({ ...reply, answer: e.target.value })} /></label>
      <button type="button" className="ui-btn" disabled={!reply.answer.trim()} onClick={() => { useQuestion(reply.answer.trim()); display(undefined) }}>{input.purpose === 'job_follow' ? '提交回答并采用追问' : '带入指定首题'}</button>
    </> : <button type="button" className="ui-btn" disabled={busy} onClick={submit}>{ticket ? '仅授权本次发送' : input.purpose === 'job_follow' ? '预览模型追问范围' : '预览单份材料分析'}</button>}
    {(busy || ticket || reply) && <button className="ui-btn ml-2" type="button" onClick={() => { stop(); wait(false); preview(undefined); display(undefined); report('已清除，已发送的请求仍可能计费。') }}>停止并清除</button>}
  </section>
}
