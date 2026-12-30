/** 远端运行比较只读取同一来源的当前页。界面不持久化运行快照或推断其它提交的通过状态。 */
import type { Job, WorkflowRun } from './api'

/** 接收按平台顺序排列的运行、当前运行和平台标识，返回同分支同工作流的前一次运行，证据不足时返回空值。 */
export function previousRun(rows: WorkflowRun[], current: WorkflowRun, provider: string): WorkflowRun | undefined {
  const index = rows.findIndex(row => row.id === current.id)
  if (index < 0 || !current.head_branch || (provider !== 'gitlab' && (provider !== 'github' || !current.workflow_id))) return
  return rows.slice(index + 1).find(row => row.id !== current.id && row.head_branch === current.head_branch &&
    (provider === 'gitlab' ? row.event === current.event : row.workflow_id === current.workflow_id) &&
    Date.parse(row.created_at) <= Date.parse(current.created_at))
}

/** 接收一批作业，根据同名分组返回映射。矩阵任务可能重名，不能覆盖或擅自逐个配对，无异常。 */
function byName(jobs: Job[]) {
  const map = new Map<string, Job[]>()
  for (const job of jobs) {
    const bucket = map.get(job.name) ?? []
    bucket.push(job)
    map.set(job.name, bucket)
  }
  return map
}

/** 接收前次和本次作业，返回新增、消失、重复以及一一对应的作业对。空列表无异常。 */
export function jobPairs(before: Job[], after: Job[]) {
  const old = byName(before)
  const next = byName(after)
  return Array.from(new Set([...old.keys(), ...next.keys()]), name => {
    const left = old.get(name) ?? []
    const right = next.get(name) ?? []
    return { name, left: left[0], right: right[0], ambiguous: left.length > 1 || right.length > 1 }
  })
}

/** 接收平台及运行，返回可见操作类型。仅供页面展示，执行前仍由服务端独立校验实际状态和权限，无异常。 */
export function runCommands(provider: string, run: WorkflowRun) {
  if (!run.revision || !/^(?:[a-f0-9]{40}|[a-f0-9]{64})$/.test(run.head_sha) ||
      !Number.isSafeInteger(run.id) || run.id < 1 || !['github', 'gitlab'].includes(provider) ||
      (provider === 'github' && (!run.workflow_id || !run.run_attempt))) return []
  if (['queued', 'pending', 'in_progress', 'waiting', 'requested'].includes(run.status)) return ['cancel']
  if (run.status !== 'completed') return []
  const failed = ['failure', 'timed_out', 'startup_failure'].includes(run.conclusion ?? '')
  if (provider === 'gitlab') return failed ? ['rerun-failed'] : []
  return failed ? ['rerun', 'rerun-failed'] : ['success', 'cancelled'].includes(run.conclusion ?? '') ? ['rerun'] : []
}
