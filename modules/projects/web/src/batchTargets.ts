/** 项目列表和概览共用的目标选择规则，只生成不可变更业务记录的请求快照。 */
import type { HubProject } from './api'

export type BatchAction = 'archive' | 'unarchive' | 'pull_behind'

/**
 * 取可见项目与选择集的交集。shown 为 HubProject 数组，picked 为只读 ID 集。
 * 返回按展示顺序排列的 HubProject 数组，空选择返回空数组，不抛异常。
 */
export function visibleSelection(shown: HubProject[], picked: ReadonlySet<string>): HubProject[] {
  return shown.filter((project) => picked.has(project.id))
}

/**
 * 根据 p（HubProject）的本机缓存判断是否可预览仅快进拉取，返回 boolean，无异常。
 * 不将未核实、脏工作区、游离分支或有本地提交的仓库自动带入批量操作。
 */
export function canPull(p: HubProject): boolean {
  const g = p.git
  return !!(!p.archived && p.local_dir && g?.is_repo && !g.error && !g.detached &&
    g.branch && g.head_sha && g.upstream && g.behind > 0 && g.ahead === 0 &&
    g.changed === 0 && g.untracked === 0 && !g.conflicted)
}

/**
 * 根据 action（BatchAction）从 p（HubProject）提取项目版本与必要的 Git 位置，返回只含标量的请求对象，无异常。
 * 确认期间列表可能被实时刷新，不能到提交时再从列表读取目标或发送完整项目配置。
 */
export function batchTarget(action: BatchAction, p: HubProject): {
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
