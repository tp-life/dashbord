/** 批量回执只保存在当前页面。仅对明确失败且仍处在可操作范围内的仓库展示重新预览入口。 */
import { canApprove, type PullReview } from './pullQueue'
import { useLayoutEffect, useState } from 'react'
import type { ProjectSummary } from './api'
import { batchCounts, batchLabels, outcomeLabels, retryPulls, type BatchReport } from './batchTargets'
import type { useProjectBatch } from './useProjectBatch'

/** 接收 batch（本次操作控制器）、visible（可拉取项）、current（确认时的可见范围）和 reload（列表刷新），返回本页最近一次回执。
 * 执行失败保留回执，未知结果只能人工核实，点击重试始终重新生成预览并再次要求确认。 */
export function ProjectBatchReceipt({ batch, visible, current, reload, disabled = false }: {
  disabled?: boolean
  batch: ReturnType<typeof useProjectBatch>
  visible: ProjectSummary[]
  current: () => ProjectSummary[]
  reload: () => Promise<void>
}) {
  // 只观察已提交的页面范围，渲染期间不能提前撤销正在使用的批准。归档没有快进目标，不受影响。
  useLayoutEffect(() => { batch.observePull(visible) }, [batch, visible])
  if (!batch.canPull && (batch.previewing || batch.review || batch.progress || batch.report?.action === 'pull_behind')) return null
  if (batch.previewing) return <section aria-label="快进预检" className="ui-card flex items-center gap-3 p-3 text-[13px]">
    <span role="status">正在核对工作树与上游…</span>
    <button type="button" className="ui-btn ui-btn-sm ml-auto" onClick={batch.cancelPreview}>取消读取</button>
  </section>
  if (batch.review) return <PullApproval review={batch.review} />
  if (batch.progress) {
    const { completed, total, running, stopping } = batch.progress
    return <section className="ui-card flex flex-wrap items-center gap-3 p-3 text-[13px]" aria-label="快进拉取进度">
      <span role="status">{stopping ? '已停止排队，等待在途回执' : '快进拉取'} · 已收回执 {completed}/{total}</span>
      <span className="break-all text-muted">{running.join('、')}</span>
      <button type="button" className="ui-btn ui-btn-sm ml-auto" disabled={stopping || completed + running.length >= total}
        onClick={batch.stopQueue}>取消未开始项</button>
    </section>
  }
  const report = batch.report
  if (!report) return null
  const { counts, summary } = batchCounts(report.entries)
  const retry = retryPulls(report, visible)

  /** 无参数，返回重新预览任务。只在同一回执的失败项中重新取交集，筛选和分支变化会令确认失效。 */
  const previewFailed = () => {
    return batch.run('pull_behind', retry, reload, () => retryPulls(report, current()),
      `原失败 ${counts.failed} 个 · 本次重试 ${retry.length} 个 · 排除 ${counts.failed - retry.length} 个`, report)
  }

  return (
    <section aria-label="最近一次批量操作" className="rounded-lg border border-hairline bg-surface px-3 py-2 text-[13px]">
      <div className="flex flex-wrap items-center gap-2">
        <span role="status" className="font-medium text-ink">{batchLabels[report.action]} · {summary}</span>
        {retry.length > 0 && <button type="button" className="ui-btn ui-btn-sm" disabled={batch.busy || disabled || !batch.canPull} onClick={previewFailed}>
          仅重试失败项（{retry.length}）
        </button>}
        <button type="button" className="ui-btn ui-btn-sm ml-auto" onClick={batch.dismiss}>收起回执</button>
      </div>
      {report.action === 'pull_behind' && counts.failed > retry.length && <p className="mt-1 text-[12px] text-muted">
        有 {counts.failed - retry.length} 个失败项已不可见、状态已变或同仓仍有待核对项，请重新核对。
      </p>}
      {!!counts.pending_sync && <p className="mt-1 text-[12px] text-tone-warn">本机写入已完成，等待补登记同步，无需重复提交。</p>}
      <ReceiptRows report={report} />
    </section>
  )
}

/** 接收 report（已核对目标与顺序的执行回执），返回按需展开的明细。非成功项优先，避免大范围全选时一次挂载全部内容，无异常。 */
function ReceiptRows({ report }: { report: BatchReport }) {
  const [limit, setLimit] = useState(12)
  const rows = [...report.entries.filter(entry => entry.outcome !== 'success'), ...report.entries.filter(entry => entry.outcome === 'success')]
  return <details className="mt-1">
    <summary className="cursor-pointer text-[12px] text-muted">查看 {rows.length} 个项目的结果</summary>
    <ul className="max-h-64 overflow-auto">
      {rows.slice(0, limit).map(row => <li key={row.target.id} className="flex flex-wrap gap-2 border-t border-hairline-soft py-2">
        <span className={row.outcome === 'success' ? 'text-muted' : 'text-tone-warn'}>{outcomeLabels[row.outcome]}</span>
        <span className="break-all text-ink">{row.name} · {row.target.id.slice(0, 8)}</span>
        {row.reason && <span className="break-words text-muted">{row.reason}</span>}
      </li>)}
    </ul>
    {limit < rows.length && <button type="button" className="ui-btn ui-btn-sm" onClick={() => setLimit(limit + 30)}>更多结果</button>}
  </details>
}

/** 接收 review（服务端预览与批准回调），返回逐仓确认面板。不可用的仓库仅展示原因，不能勾选或自动重试。 */
function PullApproval({ review }: { review: PullReview }) {
  const [selected, setSelected] = useState(() => new Set(review.items.filter(canApprove).map(item => item.target.id)))

  /** 接收 id（目标项目）及 checked（是否参与），无返回值。每次创建新选择，防止迟到的事件改变已提交范围。 */
  function toggle(id: string, checked: boolean) {
    setSelected(previous => {
      const next = new Set(previous)
      if (checked) next.add(id)
      else next.delete(id)
      return next
    })
  }

  return <section aria-label="确认快进拉取" className="ui-card space-y-2 p-3 text-[13px]">
    <h3 className="font-medium">核对工作树与上游 · 已选 {selected.size}/{review.items.length}</h3>
    <p className="text-xs text-muted">{review.scope}。仅快进到预览的提交，远端变化时停止合入。同一仓库依次处理，最多同时处理三个仓库。</p>
    <ul className="max-h-80 overflow-auto">
      {review.items.map(item => {
        const { target, preview } = item
        const allowed = canApprove(item)
        return <li key={target.id} className="border-t border-hairline-soft py-2">
          <label className="flex items-start gap-2">
            <input type="checkbox" disabled={!allowed} checked={selected.has(target.id)} onChange={e => toggle(target.id, e.target.checked)} />
            <span className="min-w-0 break-all">
              {preview.name} · {target.branch} ← {target.upstream} · 落后 {target.behind} 个提交
              {allowed && preview.pull ? <span className="block select-text font-mono text-xs text-muted">
                {preview.pull.root}<br />{target.head_sha} → {preview.pull.to}
              </span> : <span className="block text-xs text-tone-warn">{preview.error || '缺少工作树预览，无法执行'}</span>}
            </span>
          </label>
        </li>
      })}
    </ul>
    <div className="flex flex-wrap gap-2">
      <button type="button" className="ui-btn ui-btn-primary" disabled={!selected.size} onClick={() => void review.approve(selected)}>确认拉取 {selected.size} 个仓库</button>
      <button type="button" className="ui-btn ui-btn-ghost" onClick={review.close}>取消</button>
    </div>
  </section>
}
