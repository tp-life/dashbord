/** 多仓库预览、确认范围与回执判断。只接收项目的轻量快照，避免回执保留整条项目配置。 */
import type { ProjectSummary } from './api'

export const repoActions = { fetch: '抓取', push: '推送', switch: '切换分支', test: '测试', build: '构建', open: '打开' } as const
export type RepoAction = keyof typeof repoActions
export type RepoTarget = Pick<ProjectSummary, 'id' | 'name' | 'updated_at' | 'local_dir'>
export type RepoPlan = {
  action: RepoAction; updated_at: string
  id: string; name: string; root: string; group: string; branch: string; head: string
  upstream: string; ahead: number; behind: number; changes: number; target: string
  to?: string; destination?: string; command: string; options?: { id: string; label: string }[]; reason?: string; ticket?: string
}
export type RepoResult = { id: string; ticket?: string; outcome: 'success' | 'failed' | 'skipped' | 'unconfirmed' | 'running'; message?: string; run?: string }
export type RepoRow = { source: RepoTarget; plan?: RepoPlan; selected: boolean; result?: RepoResult; error?: string; wanted?: string }

/** 接收 action（RepoAction，已选择的动作）、row（RepoRow，项目与可选目标）和 plan（RepoPlan，实际预览）。
 * 返回预览是否属于本轮操作，无异常。无法执行的行仍可展示服务端给出的阻断原因和替代选项。 */
export function repoPlanMatches(action: RepoAction, row: RepoRow, plan: RepoPlan) {
  return Object.prototype.hasOwnProperty.call(repoActions, action) && plan?.id === row.source.id && plan.action === action && plan.updated_at === row.source.updated_at &&
    (!row.wanted || plan.target === row.wanted)
}

/** 接收 plan（RepoPlan，已批准的预览）及 result（RepoResult，直接响应或查询结果），返回是否为同一请求。
 * 同一项目可连续运行相同命令，不能按项目编号或命令名认领其他票据的结果。缺项或未知状态均返回假。 */
export function repoReceiptMatches(plan: RepoPlan, result: RepoResult) {
  return !!plan.ticket && result?.id === plan.id && result.ticket === plan.ticket &&
    ['success', 'failed', 'skipped', 'running', 'unconfirmed'].includes(result.outcome)
}

/** 接收 row（原有预览行），返回当前是否可选。失效、未完成预览或已有回执的目标不可再次派发，无异常。 */
export function repoReady(row: RepoRow) {
  const plan = row.plan
  return !!(!row.result && !row.error && typeof plan?.ticket === 'string' && plan.ticket.trim() &&
    repoPlanMatches(plan.action, row, plan) && plan.target && plan.group && plan.root && plan.command && !plan.reason)
}

/** 接收 source（预览时的目标）和 current（当前可见项目），返回项目版本和路径是否仍一致，无错误。 */
export function repoVisible(source: RepoTarget, current: RepoTarget[]) {
  return current.some(p => p.id === source.id && p.updated_at === source.updated_at && p.local_dir === source.local_dir)
}

/** 接收 rows（本轮执行行）和 current（当前可见项目），返回允许重新预览的明确失败项。保留原选择，旧票据必须丢弃。 */
export function retryRepos(rows: RepoRow[], current: RepoTarget[]): RepoRow[] {
  // 同一公共仓库中可能还有失联的命令。先取回该回执，防止在状态未定时重新执行其他工作树的失败项。
  const pending = new Set(rows.filter(row => row.result?.outcome === 'running' || row.result?.outcome === 'unconfirmed')
    .map(row => row.plan?.group))
  return rows.filter(row => row.plan && row.result?.outcome === 'failed' && repoReceiptMatches(row.plan, row.result) &&
    !pending.has(row.plan.group) && repoVisible(row.source, current))
    .map(row => ({ source: row.source, selected: false, wanted: row.plan!.target }))
}

/** 接收 report（RepoRow[]，原回执）与 chosen（RepoRow[]，已确认的新预览），返回新一轮展示行。
 * 没有再次勾选的仓库保留原结果。首次执行时清除未勾选项的票据，重试界面不能复用这些旧批准。 */
export function repoReportRows(report: RepoRow[], chosen: RepoRow[]): RepoRow[] {
  const approved = new Map(chosen.map(row => [row.source.id, row]))
  return report.map(row => {
    const replacement = approved.get(row.source.id)
    if (replacement && (!row.result || row.result.outcome === 'failed')) return replacement
    if (row.result || !row.plan) return row
    return { ...row, selected: false, plan: { ...row.plan, ticket: undefined } }
  })
}
