/** 项目列表和概览共用的目标选择规则，只生成不可变更业务记录的请求快照。 */
import type { ProjectSummary } from './api'

export type BatchAction = 'archive' | 'unarchive' | 'pull_behind'

/**
 * 取可见项目与选择集的交集。shown 为 ProjectSummary 数组，picked 为只读 ID 集。
 * 返回按展示顺序排列的 ProjectSummary 数组，空选择返回空数组，不抛异常。
 */
export function visibleSelection(shown: ProjectSummary[], picked: ReadonlySet<string>): ProjectSummary[] {
  return shown.filter((project) => picked.has(project.id))
}

/**
 * 根据 p（ProjectSummary）的本机缓存判断是否可预览仅快进拉取，返回 boolean，无异常。
 * 不将未核实、脏工作区、游离分支或有本地提交的仓库自动带入批量操作。
 */
export function canPull(p: ProjectSummary): boolean {
  const g = p.git
  return !!(!p.archived && p.local_dir && g?.is_repo && !g.error && !g.detached &&
    g.branch && g.head_sha && g.upstream && g.behind > 0 && g.ahead === 0 &&
    g.changed === 0 && g.untracked === 0 && !g.conflicted)
}

/**
 * 根据 action（BatchAction）从 p（ProjectSummary）提取项目版本与必要的 Git 位置，返回只含标量的请求对象，无异常。
 * 确认期间列表可能被实时刷新，不能到提交时再从列表读取目标或发送完整项目配置。
 */
export function batchTarget(action: BatchAction, p: ProjectSummary): {
  id: string
  updated_at: string
  branch?: string
  upstream?: string
  head_sha?: string
  behind?: number
} {
  const version = { id: p.id, updated_at: p.updated_at }
  if (action !== 'pull_behind') return version
  return {
    ...version,
    branch: p.git?.branch,
    upstream: p.git?.upstream,
    head_sha: p.git?.head_sha,
    behind: p.git?.behind,
  }
}

/**
 * 校验 targets（目标标识数组）与 items（回执标识数组）的数量、顺序和归属。
 * 返回 boolean，不抛异常。避免在缺项或乱序时把项目名与另一仓库的分支拼到一起。
 */
export function sameTargets(targets: { id: string }[], items: { id: string }[]): boolean {
  return targets.length > 0 && items.length === targets.length && items.every((item, i) => item.id === targets[i].id)
}

/** 接收 action（批量操作）、frozen（预览时的请求快照）和 current（当前有效目标）。
 * 返回是否仍可按原顺序提交。版本或任一 Git 位置变化均作废整份预览，不能静默删减或加入项目，无异常。
 */
export function previewStillCurrent(action: BatchAction, frozen: ReturnType<typeof batchTarget>[], current: ProjectSummary[]): boolean {
  if (!sameTargets(frozen, current)) return false
  return current.every((project, index) => {
    const original = frozen[index]
    const now = batchTarget(action, project)
    if (original.updated_at !== now.updated_at) return false
    if (action !== 'pull_behind') return project.archived === (action === 'unarchive')
    return canPull(project) && now.branch === original.branch && now.head_sha === original.head_sha &&
      now.upstream === original.upstream && now.behind === original.behind
  })
}

/** 本机操作回执只服务于当前页面。保留预览版本用于二次核对，不把整个项目、命令输出或确认凭据放入历史。 */
export type BatchOutcome = 'success' | 'skipped' | 'failed' | 'pending_sync' | 'unconfirmed'
export type BatchEntry = {
  target: ReturnType<typeof batchTarget>
  /** 只保留在当前页面，防止重试时换绑路径或与失联的同仓操作重叠。 */
  directory?: string
  group?: string
  name: string
  outcome: BatchOutcome
  reason?: string
}
export type BatchReport = { action: BatchAction; entries: BatchEntry[] }
export const batchLabels = { archive: '归档', unarchive: '取消归档', pull_behind: '快进拉取' }
export const outcomeLabels = {
  success: '成功', skipped: '跳过', failed: '失败', pending_sync: '待同步登记', unconfirmed: '待核对',
}

/** 接收 item（服务端逐项回执），返回可展示的执行状态。旧端未说明失败阶段或回执自相矛盾时，不允许当成明确失败自动纳入重试。 */
export function batchOutcome(item: { ok: boolean; outcome?: BatchOutcome }): BatchOutcome {
  if (item.ok && (!item.outcome || item.outcome === 'success')) return 'success'
  if (item.ok === false && (item.outcome === 'failed' || item.outcome === 'skipped' || item.outcome === 'pending_sync')) return item.outcome
  return 'unconfirmed'
}

/** 接收 entries（已核对顺序的回执），返回各状态数量与简短说明。大批次通知只显示计数，具体原因留在页内查看，无异常。 */
export function batchCounts(entries: BatchEntry[]) {
  const counts = { success: 0, skipped: 0, failed: 0, pending_sync: 0, unconfirmed: 0 }
  for (const entry of entries) counts[entry.outcome]++
  const states = (Object.keys(counts) as BatchOutcome[]).filter(key => counts[key] > 0)
  return { counts, summary: states.map(key => outcomeLabels[key] + ' ' + counts[key]).join(' · ') }
}

/** 接收 report（上次操作回执）与 visible（此刻可操作的范围），返回仍匹配原仓库和分支基线的失败项。
 * 归档是项目整体事务，待同步只需要补登记。快进重试必须重新预览，不得把已成功、跳过、结果未知或重新绑定的目标带入。 */
export function retryPulls(report: BatchReport, visible: ProjectSummary[]): ProjectSummary[] {
  if (report.action !== 'pull_behind') return []
  const unknown = new Set(report.entries.filter(entry => entry.outcome === 'unconfirmed').map(entry => entry.group))
  const failed = new Map(report.entries.filter(entry => entry.outcome === 'failed' && entry.group && !unknown.has(entry.group))
    .map(entry => [entry.target.id, entry]))
  return visible.filter(project => {
    const entry = failed.get(project.id)
    return !!entry && entry.directory === project.local_dir && previewStillCurrent('pull_behind', [entry.target], [project])
  })
}

/** 接收 previous（可选的原回执）及 entries（本轮已勾选的快进结果），返回按原项目顺序合并的报告。
 * 重新确认只覆盖曾经失败的条目。取消预览、未再勾选、已完成及状态未知的项目仍可逐项核查，无异常。 */
export function pullReport(previous: BatchReport | undefined, entries: BatchEntry[]): BatchReport {
  if (previous?.action !== 'pull_behind') return { action: 'pull_behind', entries }
  const updates = new Map(entries.map(entry => [entry.target.id, entry]))
  return { action: previous.action, entries: previous.entries.map(entry =>
    entry.outcome === 'failed' ? updates.get(entry.target.id) ?? entry : entry) }
}
