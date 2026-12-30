// 旧练习入口只能在用户看过确切内容与服务商后重交同一请求。拒绝、超时或切换页面均不重试。
import { useEffect, useState } from 'react'
import { api, Dialog } from './runtime'
import { QuoteLine, type Quote } from './TutorBudget'

type Ticket = {
  id: string; expires: number; quote: Quote
  route: { model: string; provider: string; site: string; proxy: boolean }
  prompt: { user: string; system: string; limit: number }
}
type Request = { ticket: Ticket; decide: (allow: boolean) => void }
let receive: ((req: Request) => void) | undefined

/** confirmedPost 接收模块相对路径 path（string）与可选请求 body（unknown），返回最终业务响应。预览不执行写入，确认后仅发送一次，网络错误直接交给原页面。 */
export async function confirmedPost<T>(path: string, body?: unknown): Promise<T> {
  const options = { method: 'POST', body: body === undefined ? undefined : JSON.stringify(body) } as const
  const value = await api<T | { practice_tutor_preview: Ticket }>('/api' + path, options)
  if (!value || typeof value !== 'object' || !('practice_tutor_preview' in value)) return value as T
  const ticket = value.practice_tutor_preview as Ticket
  const accepted = await new Promise<boolean>(decide => receive ? receive({ ticket, decide }) : decide(false))
  if (!accepted || Date.now() >= ticket.expires * 1000) {
    void api('/api/practice/tutor', { method: 'POST', body: JSON.stringify({ action: 'stop', id: ticket.id }) }).catch(() => undefined)
    throw new Error('未授权本次导师调用，未发送。')
  }
  return api<T>('/api' + path, { ...options, timeoutMs: 100000, headers: { 'X-Practice-Ticket': ticket.id } })
}

/** TutorConsent 无参数，返回当前模块内唯一的请求核对窗口。卸载时拒绝未决授权，并发预览不会覆盖先前的选择。 */
export function TutorConsent() {
  const [request, setRequest] = useState<Request>()
  useEffect(() => {
    let active: Request | undefined
    // 页面没有核对窗口时默认拒绝。主动关闭或倒计时到期后释放本轮占位。
    receive = req => {
      if (active) { req.decide(false); return }
      active = req
      setRequest({ ticket: req.ticket, decide: allow => {
        if (active !== req) return
        active = undefined
        setRequest(undefined)
        req.decide(allow)
      } })
    }
    return () => { receive = undefined; active?.decide(false); active = undefined }
  }, [])
  useEffect(() => {
    if (!request) return
    const timer = window.setTimeout(() => request.decide(false), Math.max(0, request.ticket.expires * 1000 - Date.now()))
    return () => window.clearTimeout(timer)
  }, [request])
  if (!request) return null
  const { ticket: { route, quote, prompt }, decide } = request
  return <Dialog open title="核对导师调用" onClose={() => decide(false)}>
    <div className="space-y-3 text-sm">
      <p>{route.provider} · {route.model} · {route.site} · {route.proxy ? '经代理' : '直连'}</p>
      <details><summary>系统指令</summary><p className="whitespace-pre-wrap break-words">{prompt.system}</p></details>
      <p className="max-h-56 overflow-auto whitespace-pre-wrap break-words">{prompt.user}</p>
      <QuoteLine quote={quote} limit={prompt.limit} />
      <p>请检查代码和对话中的隐私。仅授权这一次，发送后可能产生费用。</p>
      <button className="ui-btn ui-btn-primary" onClick={() => decide(true)}>确认发送一次</button>
      <button className="ui-btn ml-2" onClick={() => decide(false)}>取消</button>
    </div>
  </Dialog>
}
