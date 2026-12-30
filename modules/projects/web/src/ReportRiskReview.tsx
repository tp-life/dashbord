/** 月报与迭代报告的本机风险核对。明细只用于当前页面，用户可以选择采纳不含标题和标识的整期计数。 */
import { useEffect, useRef, useState } from 'react'
import { api, openLink } from './runtime'

const states = {
  closed: '已关闭', both: '阻塞且等待', blocked: '阻塞', waiting: '等待', unmarked: '当前未标记',
}
type Movement = { id: string; number: number; title: string; entered: number; exited: number; state: keyof typeof states }
export type RiskReview = {
  revision: string
  totals: { affected: number; active: number; repeated: number; closed: number; entered: number; exited: number }
  candidate?: string
  matched: number
  items: Movement[]
  next?: string
}
export type RiskRange = { project: string; kind: 'month' | 'iteration'; zone: string; day: string; iteration: string }
type Position = { filter: string; anchors: string[] }

/** 接收 range（项目及期间）、revision（原预览版本）、filter（分类）、after（上一页末项）和可选 signal（取消信号）。
 * 返回重新核对的页面。范围变化或缺少版本时统一作为过期处理，调用者不能继续展示旧页或采纳摘要。
 */
export async function readRiskReview(range: RiskRange, revision: string, filter: string, after: string, signal?: AbortSignal) {
  const { project, kind, zone, day, iteration } = range
  const result = await api<RiskReview>('/api/projects-hub/' + encodeURIComponent(project) + '/reports/risks', {
    method: 'POST', cache: 'no-store', timeoutMs: 4500, signal,
    body: JSON.stringify({ kind, zone, revision, filter, after, ...(kind === 'month' ? { day } : { iteration }) }),
  })
  if (!revision || result?.revision !== revision) throw Object.assign(new Error('报告风险来源已变化'), { status: 409 })
  return result
}

/** 接收 range（当前报告范围）、initial（预览首屏）、adopted（摘要采纳状态）、adopt（重读并采纳）和 expired（撤销过期预览）。
 * 返回整期统计和单页定位列表。筛选仅影响明细，加载失败可原位重试，撤权与范围漂移不能保留旧标题。
 */
export function ReportRiskReview({ range, initial, adopted, adopt, expired }: {
  range: RiskRange; initial: RiskReview; adopted: 'none' | 'current' | 'stale'; adopt: () => void; expired: () => void
}) {
  const [position, setPosition] = useState<Position>({ filter: '', anchors: [''] })
  const [page, setPage] = useState<RiskReview | null | undefined>(initial)
  const pending = useRef<AbortController | null>(null)
  const { filter, anchors } = position
  const totals = initial.totals
  const saved = adopted === 'current'
  useEffect(() => () => pending.current?.abort(), [])

  /** 接收 next（当前分类及目标页的游标栈），返回本次请求的 Promise。切页或卸载时放弃迟到的结果，无自动重试。 */
  async function load(next: Position) {
    pending.current?.abort()
    const current = new AbortController()
    pending.current = current
    setPosition(next)
    setPage(undefined)
    try {
      const result = await readRiskReview(range, initial.revision, next.filter, next.anchors[next.anchors.length - 1], current.signal)
      if (!current.signal.aborted) setPage(result)
    } catch (error) {
      if (current.signal.aborted) return
      if ([401, 403, 409].includes((error as { status?: number })?.status ?? 0)) expired()
      else setPage(null)
    }
  }

  /** 接收 id（项目内任务标识），仅打开通过校验的任务，无返回值。无效标识不作为其他导航指令解释。 */
  function inspect(id: string) {
    if (/^[a-zA-Z0-9_.-]{1,128}$/.test(id)) openLink({ module: 'projects', tab: range.project, ref: 'task:' + id })
  }

  if (!totals.affected) return <p className="text-muted">本机没有可见的期间进出记录，无法判断历史风险是否变化。</p>
  return <details className="space-y-2 rounded-md border border-hairline-soft p-3">
    <summary className="cursor-pointer font-medium">阻塞与等待变化 · 涉及 {totals.affected} 项任务，当前仍需跟进 {totals.active} 项</summary>
    <p className="text-muted">只统计本机记录的状态变化，跨设备操作可能缺失。标题和处理状态取当前值。
      {range.kind === 'iteration' && '操作前或操作后属于本迭代的任务都会纳入。'}</p>
    {initial.candidate && <div className="space-y-2 rounded-md bg-surface p-2">
      <p>{initial.candidate}</p>
      <button className="ui-btn ui-btn-sm" type="button" disabled={!page || saved} onClick={adopt}>
        {saved ? '整期摘要已加入草稿' : adopted === 'stale' ? '重新核对并替换旧摘要' : '将整期摘要加入「风险变化及处置」'}
      </button>
    </div>}
    <label className="flex flex-wrap items-center gap-2">筛选明细
      <select className="ui-select max-w-full" value={filter}
        onChange={event => void load({ filter: event.target.value, anchors: [''] })}>
        <option value="">全部（{totals.affected}）</option>
        <option value="active">仍需跟进（{totals.active}）</option>
        <option value="repeated">反复进入（{totals.repeated}）</option>
        <option value="closed">已关闭（{totals.closed}）</option>
        <option value="unmarked">当前未标记（{totals.affected - totals.active - totals.closed}）</option>
      </select>
    </label>
    {page === undefined ? <p role="status">正在核对期间记录…</p> : !page ?
      <button type="button" className="ui-btn ui-btn-sm" onClick={() => void load(position)}>读取失败，重试</button> : <>
      <ul className="max-h-72 divide-y divide-hairline-soft overflow-auto">
        {page.items.map(item => <li key={item.id}>
          <button type="button" className="w-full break-words py-2 text-left hover:underline" onClick={() => inspect(item.id)}>
            <span className="font-medium">#{item.number} {item.title}</span>
            <span className="block text-muted">期间进入 {item.entered} 次，退出 {item.exited} 次 · {states[item.state]}</span>
          </button>
        </li>)}
      </ul>
      <div className="flex flex-wrap items-center gap-2">
        <span className="mr-auto text-muted" role="status">{page.matched ? '第 ' + anchors.length + ' 页，共 ' + page.matched + ' 项' : '没有符合条件的记录'}</span>
        {anchors.length > 1 && <button type="button" className="ui-btn ui-btn-sm" onClick={() => void load({ filter, anchors: anchors.slice(0, -1) })}>上一页</button>}
        {page.next && <button type="button" className="ui-btn ui-btn-sm" onClick={() => void load({ filter, anchors: [...anchors, page.next!] })}>下一页</button>}
      </div>
    </>}
  </details>
}
