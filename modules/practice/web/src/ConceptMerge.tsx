// 同义知识点合并与撤销使用同一个核对窗口。只提交操作号、关系版本、归属选择和确认摘要，所有原件留在学习模块原有位置。
import { useEffect, useState } from 'react'
import { api, Notice } from './runtime'
import { errText, newID } from './shared'
import type { Relation } from './KnowledgeRelations'

type Move = { goal: string; version: string; node: string; to: string }
type Preview = {
  confirm: string
  impact: {
    uses: { goal: string; version: string; node: string; title: string; step: string; source: string; concept: string }[]
    cards: { id: string; title: string }[]
    evidence: Record<string, number>
    related: Record<string, string[]>
  }
}

/** ConceptMerge 接收打开时的关系、名称解析函数与完成和关闭回调，返回影响预览。读取或写入失败时不自动重试，避免用户确认已过期的内容。 */
export function ConceptMerge({ relation, label, close, done }: {
  relation: Relation; label: (id: string) => string; close: () => void; done: () => void
}) {
  const last = relation.history[relation.history.length - 1]
  const { from, to } = last.value
  const [id] = useState(newID)
  const [retry, setRetry] = useState(0)
  const [preview, setPreview] = useState<Preview>()
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const merged = !last.merged
  const action = merged ? '合并' : '撤销合并'
  const request = JSON.stringify({ edge: relation.edge, parents: relation.heads, id, merged })
  const [moves, select] = useState<Move[]>([])
  const [checked, check] = useState<Preview>()
  const ready = moves.length ? checked : preview
  const impact = (ready ?? preview)?.impact

  /** verifyMoves 无参数，异步返回 Promise<void>。重新核对整组选项和目标版本，失败保留选择，不能用上次的空选择摘要确认。 */
  async function verifyMoves() {
    if (busy || !moves.length) return
    setBusy(true); setError('')
    try {
      check(await api<Preview>('/api/practice/knowledge/merge', {
        method: 'POST', body: JSON.stringify({ edge: relation.edge, parents: relation.heads, id, merged, moves }),
      }))
    } catch (e) { setError(errText(e, '改派核对失败')) }
    finally { setBusy(false) }
  }

  // 每轮重读只接收当前请求的结果。复用同一操作号，避免丢失回执后用户重按确认产生多次修订。
  useEffect(() => {
    let closed = false
    setError('')
    setPreview(undefined); check(undefined); select([])
    api<Preview>('/api/practice/knowledge/merge', { method: 'POST', body: request }).then(result => {
      if (!closed) setPreview(result)
    }).catch(e => {
      if (!closed) setError(errText(e, '暂时无法核对合并范围'))
    })
    return () => { closed = true }
  }, [request, retry])

  /** confirm 无参数，异步提交当前预览摘要，成功时刷新图谱。过期或网络失败显示原因，原预览保留供比较。 */
  async function confirm() {
    if (!ready || busy) return
    setBusy(true)
    try {
      await api('/api/practice/knowledge/merge', { method: 'POST', body: JSON.stringify({ edge: relation.edge, parents: relation.heads, id, merged, moves, confirm: ready.confirm }) })
      done()
    } catch (e) {
      setError(errText(e, '未能确认本次操作'))
    } finally { setBusy(false) }
  }

  return <div className="min-w-0 space-y-3 break-words text-sm">
    <p className="font-semibold">{merged ? '将' : '分开'} {label(from)} {merged ? '合并到' : '与'} {label(to)}</p>
    <p className="text-muted">{merged
      ? '原编号仍可跳转。图谱汇总两个知识点的引用，掌握度继续按原知识点和场景评估。'
      : '默认保留各步骤的原归属。勾选要改派的步骤后先核对，两边各保留至少一个步骤。历史评分、答题证据与其他关系保留原编号。'}</p>
    {impact && <>
      <p>{new Set(impact.uses.map(use => use.goal)).size} 个目标 · {impact.uses.filter(use => use.source).length} 处资料 · {impact.cards.length} 张关联卡片 · {Object.keys(impact.related).length} 条其他关系</p>
      <div className="max-h-[42vh] space-y-3 overflow-y-auto">
        {[from, to].map(key => <section key={key} className="space-y-2 rounded-lg border border-hairline p-3">
          <h4 className="font-medium">{label(key)} · {key.slice(0, 8)} · {impact.evidence[key] ?? 0} 条原始证据</h4>
          {impact.uses.filter(use => use.concept === key).map(use => <div key={JSON.stringify([use.goal, use.node])}>
            <p>{use.title} · {use.step}</p>
            {!merged && <label className="flex items-start gap-2 py-1 text-xs">
              <input type="checkbox" disabled={busy} checked={moves.some(m => m.goal === use.goal && m.node === use.node)}
                onChange={e => {
                  check(undefined); setError('')
                  select(e.target.checked
                    ? [...moves, { goal: use.goal, version: use.version, node: use.node, to: key === from ? to : from }]
                    : moves.filter(m => m.goal !== use.goal || m.node !== use.node))
                }} />
              改派到 {label(key === from ? to : from)} · {(key === from ? to : from).slice(0, 8)}
            </label>}
            {use.source && <p className="text-xs text-muted">{use.source}</p>}
          </div>)}
        </section>)}
        {impact.cards.map(card => <p key={card.id}>卡片 · {card.title}</p>)}
      </div>
      {moves.length > 0 && <p role="status" className="text-primary">{checked ? '已核对' : '待核对'} · {new Set(moves.map(m => m.goal)).size} 个目标的 {moves.length} 个步骤将改派</p>}
      <p className="text-xs text-muted">卡片按可用评分关联，证据按原始事件去重，含历史提交。复核不重复计数。{merged ? '合并后可随时撤销。' : '原同义关系将保留。'}</p>
    </>}
    {!preview && !error && <p role="status">正在核对影响范围…</p>}
    {error && <Notice tone="error">{error} <button className="underline" disabled={busy} onClick={() => setRetry(n => n + 1)}>重新预览</button></Notice>}
    <div className="flex flex-wrap justify-end gap-2">
      <button className="ui-btn" disabled={busy} onClick={close}>取消</button>
      {moves.length > 0 && !checked
        ? <button className="ui-btn ui-btn-primary" disabled={busy} onClick={verifyMoves}>核对改派</button>
        : <button className="ui-btn ui-btn-primary" disabled={!ready || busy} onClick={confirm}>确认{action}知识点</button>}
    </div>
  </div>
}
