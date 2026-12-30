/** 受工作区保护的变式发布。只在内存中保留待确认命令及重试号，未发布题目、试答和私人定位不进入离线队列。 */
import { useEffect, useRef, useState } from 'react'
import type { Save } from './ExerciseFields'
import { api } from './runtime'
import { errText, newID } from './shared'

export type PublicationWorkspace = { scope: string; lock: () => void }
export type TopicSource = { kind: 'topic' | 'interview_weak' | 'goal_step'; goal_node?: string; id: string; heads: string[]; weak_point?: number; self_topic?: boolean }

/** useVariationPublication 接收原身份 workspace、当前是否可发布 ready、可选的本机来源 source 和成功回调 saved。
 * 返回表单的保存函数、错误与进度，错误只提示并保留输入，不自动重发。调用页面按工作区和来源重建。
 */
export function useVariationPublication(workspace: PublicationWorkspace, ready: boolean, source?: TopicSource, saved?: (id: string) => void) {
  const [error, report] = useState('')
  const [count, published] = useState(0)
  const [busy, wait] = useState(false)
  const writing = useRef<AbortController | null>(null)
  // 页面关闭、切换范围或来源撤权后，停止等待旧回执。已提交事务不能由浏览器撤销，重新打开题库可核对结果。
  useEffect(() => () => writing.current?.abort(), [])
  const pending = useRef<{ id: string; body: string } | undefined>(undefined)
  /** save 接收确认后的训练命令，返回题目号，断网、版本冲突或撤权时返回空值并提示。
   * 同一次提交在获得回执前不能并发发起。超时后手动重试原内容复用编号，服务端先做幂等判断再核对书目。
   */
  const save: Save = async command => {
    if (writing.current || !ready) return
    if (!navigator.onLine) { report('请联网后再次确认发布。'); return }
    const controller = new AbortController()
    writing.current = controller; wait(true); report('')
    try {
      // 独立发布授权与题目分开传递。这里不能展开页面选段或导师输入，否则会把私人文字放进请求。
      const payload = source ? { ...command, publication: { source, confirm: true } } : command
      const body = JSON.stringify(payload)
      if (pending.current?.body !== body) pending.current = { id: newID(), body }
      const { id } = await api<{ id: string }>('/api/practice/training', {
        method: 'POST', signal: controller.signal, headers: { 'X-Practice-Scope': workspace.scope }, timeoutMs: 12000,
        body: JSON.stringify({ ...payload, id: pending.current.id }),
      })
      if (controller.signal.aborted) return
      pending.current = undefined
      published(n => n + 1)
      saved?.(id)
      return id
    } catch (e) {
      if (controller.signal.aborted) return
      const status = (e as { status?: number })?.status
      if (status === 401 || status === 403) workspace.lock()
      else report(errText(e, '未收到发布确认，请核对题库或重试原内容。'))
    } finally { writing.current = null; if (!controller.signal.aborted) wait(false) }
  }

  return { save, count, error, report, busy }
}
