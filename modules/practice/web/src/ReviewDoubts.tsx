/** 复习标疑在联网和离线模式下共用。每条疑问可单独解决，不覆盖并发设备在同一张卡上的其他疑问。 */
import { useRef, useState } from 'react'
import type { CardUnit, OpenDoubt, ReviewDoubt } from './api'
import type { DownloadUnit } from './reviewDownload'
import type { useReviewOutbox } from './reviewOutbox'

type Outbox = ReturnType<typeof useReviewOutbox>
export const doubtReasons = { explain: '还讲不清', answer: '答案存疑', source: '需要查证来源' }
type Reason = keyof typeof doubtReasons

/** DoubtButton 接收当前卡片单元、保存接口和已标原因，返回单手操作区。串行保存避免连点重复，存储错误留在原卡。 */
export function DoubtButton({ unit, mark, pending, open = [] }: {
  unit: CardUnit | DownloadUnit; mark: Outbox['mark']; pending: Outbox['pending']; open?: OpenDoubt[]
}) {
  const [reason, choose] = useState<Reason>('explain')
  const [busy, wait] = useState(false)
  const [message, report] = useState('')
  const lock = useRef(false)
  const marked = [...open, ...pending.entries.map(e => e.op.doubt)].some(d => d && !d.solved &&
    d.card_id === unit.card.id && d.cloze === unit.cloze && d.version === unit.version && d.reason === reason)

  /** save 无参数，异步写入本机后更新提示。异常时保留当前选择，等待手工重试。 */
  async function save() {
    if (lock.current || marked) return
    lock.current = true
    wait(true)
    try { await mark(unit, reason); report('已标疑，不影响评分') }
    catch (e) { report(e instanceof Error ? e.message : '标疑未能保存，请检查本机空间') }
    finally { lock.current = false; wait(false) }
  }
  return <div className="flex flex-wrap items-center gap-2 text-sm">
    <select aria-label="疑问原因" className="ui-select min-h-11 w-auto" disabled={busy} value={reason}
      onChange={e => { choose(e.target.value as Reason); report('') }}>
      {Object.entries(doubtReasons).map(([value, label]) => <option key={value} value={value}>{label}</option>)}
    </select>
    <button type="button" disabled={busy || marked} className="ui-btn min-h-11" onClick={save}>{marked ? '已标疑' : '标疑'}</button>
    <span role="status" className="text-xs text-muted">{message}</span>
  </div>
}

/** DoubtList 接收当前工作区、未解决列表、加密队列和解决接口，返回按原顺序排列的待核对入口。改版时明确区分原标记和当前卡面。 */
export function DoubtList({ items, scope, solve, pending }: {
  items: OpenDoubt[]; scope: string; solve: Outbox['solve']; pending: Outbox['pending']
}) {
  const [error, report] = useState('')
  const [busy, wait] = useState(false)
  const solving = new Set(pending.entries.filter(e => e.op.doubt?.solved).map(e => e.op.id))
  /** resolve 接收待处理的疑问 d，异步保存后由回执刷新。失败保留原链接和重试入口。 */
  async function resolve(d: ReviewDoubt) {
    wait(true); report('')
    try { await solve(d, scope) }
    catch { report('未能保存解决状态，请检查工作区和本机空间。') }
    finally { wait(false) }
  }
  if (!items.length) return null
  return <details className="rounded-xl border border-hairline p-3 text-sm">
    <summary className="cursor-pointer font-medium">复习疑问 · {items.length} 条待核对</summary>
    {error && <p role="alert">{error}</p>}
    <ul className="max-h-96 divide-y divide-hairline overflow-y-auto">{items.map(d =>
      <li key={d.id} className="flex flex-wrap items-center justify-between gap-2 py-2">
        <div className="min-w-0 flex-1 break-words">
          <a className="underline" href={'#practice/cards:' + encodeURIComponent(d.card_id)}>{d.title || '查看原卡'}{d.cloze > 0 && ' · 空 ' + d.cloze}</a>
          <p>{doubtReasons[d.reason]} · {new Date(d.order).toLocaleString()}</p>
          {d.changed && <p className="text-tone-warn">卡面已改版，打开后请核对当前内容。</p>}
        </div>
        <button type="button" className="ui-btn min-h-11" disabled={busy || solving.has(d.id)} onClick={() => void resolve(d)}>
          {solving.has(d.id) ? '等待确认' : '标为已解决'}
        </button>
      </li>)}</ul>
  </details>
}
