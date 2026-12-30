/** 项目计划的实时摘要只读当前看板结果。读屏使用礼貌通知，刷新不会抢走筛选框焦点。 */
import { useMemo } from 'react'
import type { Milestone, Task } from './api'
import { planProgress, progressPercent } from './progressMetrics'

/** 接收 tasks（本次筛选任务）和 milestones（选中目标范围），返回进度摘要，无外部写入或异常。
 * 交付始终单列，未估算、未归属和目标无可计算任务时给出说明，避免展示误导性的零进度。 */
export function PlanProgress({ tasks, milestones }: { tasks: Task[]; milestones: Milestone[] }) {
  const p = useMemo(() => planProgress(tasks, milestones), [tasks, milestones])
  const coverage = progressPercent(p.estimated, p.total)
  const fields = [
    ['按件数', progressPercent(p.done, p.total) ?? '暂无任务', p.done + ' / ' + p.total + ' 项完成'],
    ['按估算', progressPercent(p.donePoints, p.points) ?? '暂无估算', p.donePoints + ' / ' + p.points + ' 点'],
    ['按里程碑权重', progressPercent(p.weighted, p.weights) ?? '暂无有效权重', '有效权重合计 ' + p.weights],
    ['交付验收', p.delivered + ' / ' + p.goals.size, '已验收里程碑'],
  ]
  return <section aria-label="当前筛选范围的项目进度" className="ui-card space-y-2 p-3">
    <div className="flex flex-wrap items-center justify-between gap-2 text-[12px] text-muted">
      <strong className="text-ink">当前筛选进度</strong>
      <span>有有效子任务时只计子任务，取消项和检查项不计入</span>
    </div>
    <dl aria-live="polite" className="grid grid-cols-2 gap-3 text-[12px] text-muted lg:grid-cols-4">
      {fields.map(([name, value, detail]) => <div key={name}>
        <dt>{name}</dt>
        <dd className="text-base font-semibold tabular-nums text-ink">{value}</dd>
        <dd>{detail}</dd>
      </div>)}
    </dl>
    <div className="space-y-1 break-words text-[12px] text-muted">
      <p>未估算 {p.total - p.estimated} 项{coverage && ' · 估算覆盖率 ' + coverage} · 未归属里程碑 {p.unassigned} 项</p>
      {!!p.empty.length && <p>当前范围没有有效任务的目标 · {p.empty.join('、')}</p>}
      {!!p.excluded.length && <p>权重为零的目标 · {p.excluded.join('、')}</p>}
    </div>
  </section>
}
