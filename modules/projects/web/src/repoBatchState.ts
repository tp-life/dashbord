/** 多仓库预览、确认范围与回执判断。只接收项目的轻量快照，避免回执保留整条项目配置。 */
import type { ProjectSummary } from './api'

export const repoActions = { fetch: '抓取', push: '推送', switch: '切换分支', test: '测试', build: '构建', open: '打开' } as const
export type RepoAction = keyof typeof repoActions
export type RepoTarget = Pick<ProjectSummary, 'id' | 'name' | 'updated_at' | 'local_dir'>
export type RepoPlan = {
  id: string; name: string; root: string; group: string; branch: string; head: string
  upstream: string; ahead: number; behind: number; changes: number; target: string
  to?: string; destination?: string; command: string; options?: { id: string; label: string }[]; reason?: string; ticket?: string
}
export type RepoResult = { id: string; outcome: 'success' | 'failed' | 'skipped' | 'unconfirmed' | 'running'; message?: string; run?: string }
export type RepoRow = { source: RepoTarget; plan?: RepoPlan; selected: boolean; result?: RepoResult; error?: string; wanted?: string }

/** 接收 row（原有预览行），返回当前是否可选。失效、未完成预览或已有回执的目标不可再次派发，无异常。 */
export function repoReady(row: RepoRow) {
  const plan = row.plan
  return !!(!row.result && !row.error && plan?.ticket && plan.id === row.source.id && plan.group && plan.root && plan.command && !plan.reason)
}

/** 接收 source（预览时的目标）和 current（当前可见项目），返回项目版本和路径是否仍一致，无错误。 */
export function repoVisible(source: RepoTarget, current: RepoTarget[]) {
  return current.some(p => p.id === source.id && p.updated_at === source.updated_at && p.local_dir === source.local_dir)
}

/** 接收 rows（本轮执行行）和 current（当前可见项目），返回允许重新预览的明确失败项。保留原选择，旧票据必须丢弃。 */
export function retryRepos(rows: RepoRow[], current: RepoTarget[]): RepoRow[] {
  return rows.filter(row => row.result?.outcome === 'failed' && row.result.id === row.source.id && repoVisible(row.source, current))
    .map(row => ({ source: row.source, selected: false, wanted: row.plan?.target }))
}
