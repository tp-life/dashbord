/** 远端运行比较只读取同一来源的当前页。界面不持久化运行快照或推断其它提交的通过状态。 */
import type { CIAction, CIApproval, CIDispatch, CIDispatchPreview, CIRunPage, CISelection, Job, WorkflowRun } from './api'

/** 接收 page（平台响应页）、source 与 provider（当前来源和平台标识）、selection（可选发布计划提交）。
 * 返回同一来源的可展示页。归属不明、重复编号或混入其他提交时抛错，不能继续使用旧行的日志和确认。 */
export function checkRunPage(page: CIRunPage, source: string, provider: string, selection?: CISelection): CIRunPage {
  if (!Array.isArray(page?.runs) || (page.source ?? '') !== source || page.provider !== provider) {
    throw new Error('CI 来源与当前仓库不一致，请刷新项目')
  }
  const seen = new Set<string>()
  for (const row of page.runs) {
    // 服务端的十进制原文可区分相邻的大编号。超出安全整数时仅允许从原文定位，不能以舍入后的数字操作。
    const id = row?.task_object_id ?? String(row?.id)
    if (typeof id !== 'string' || !/^[1-9]\d{0,18}$/.test(id) || Number(id) !== row?.id ||
        (!row.task_object_id && !Number.isSafeInteger(row.id)) || seen.has(id)) {
      throw new Error('运行编号无效或重复，请刷新后再核对')
    }
    if (typeof row.head_sha !== 'string' || (selection && row.head_sha !== selection.sha)) {
      throw new Error('运行的提交信息无效或与计划不一致，请重新核对')
    }
    seen.add(id)
  }
  return page
}

/** 接收 plan（CIApproval，预览）、source（来源摘要）、run（选定尝试）、action（确认操作）与 repository（当前仓库网址）。
 * 返回票据是否可展示。同号运行可能出现在不同仓库或不同尝试，来源摘要和可见的仓库地址都须一致，无异常。 */
export function matchesApproval(plan: CIApproval, source: string, run: WorkflowRun, action: CIAction, repository?: string): boolean {
  return typeof plan?.approval === 'string' && !!plan.approval.trim() && !!source && plan.source === source && exactRun(run) &&
    !!repository && plan.repository === repository &&
    !!run.revision && plan.revision === run.revision && plan.action === action && plan.run_id === run.id &&
    plan.sha === run.head_sha && plan.branch === run.head_branch && plan.attempt === run.run_attempt
}

/** 接收 plan（CIDispatchPreview）、input（本次手动触发参数）、provider 与 repository（页面所见平台和仓库）。
 * 返回是否可以进入确认，缺失或错位时返回假。变量值只由服务端按票据核对，不回显到预览中。 */
export function matchesDispatch(plan: CIDispatchPreview, input: CIDispatch, provider: string, repository: string): boolean {
  return typeof plan?.approval === 'string' && !!plan.approval.trim() && !!input.source && plan.source === input.source &&
    plan.provider === provider && plan.repository === repository && plan.workflow === input.workflow && plan.ref === input.ref
}

/** 接收 run（平台运行），返回数字身份能否精确用于作业查询和控制请求。旧端没有十进制原文时仍必须满足安全整数范围。 */
export function exactRun(run: WorkflowRun): boolean {
  return Number.isSafeInteger(run.id) && run.id > 0 && (run.task_object_id === undefined || run.task_object_id === String(run.id))
}

/** 接收 rows（最新运行列表）和 chosen（预览时所选运行），返回原尝试是否仍唯一且版本相同。列表刷新或撤权后缺少证据即失效。 */
export function sameAttempt(rows: WorkflowRun[] | null, chosen: WorkflowRun): boolean {
  if (!rows || !exactRun(chosen) || !chosen.revision) return false
  const matches = rows.filter(row => row.id === chosen.id)
  return matches.length === 1 && exactRun(matches[0]) && matches[0].revision === chosen.revision &&
    matches[0].run_attempt === chosen.run_attempt && matches[0].head_sha === chosen.head_sha &&
    matches[0].head_branch === chosen.head_branch && matches[0].workflow_id === chosen.workflow_id &&
    matches[0].status === chosen.status && matches[0].conclusion === chosen.conclusion && matches[0].updated_at === chosen.updated_at
}

/** 接收按平台顺序排列的运行、当前运行和平台标识，返回同分支同工作流的前一次运行，证据不足时返回空值。 */
export function previousRun(rows: WorkflowRun[], current: WorkflowRun, provider: string): WorkflowRun | undefined {
  const index = rows.findIndex(row => row.id === current.id)
  if (index < 0 || !sameAttempt(rows, current) || !current.head_branch ||
      (provider === 'gitlab' ? !current.event : provider !== 'github' || !Number.isSafeInteger(current.workflow_id) || current.workflow_id < 1)) return
  const prior = rows.slice(index + 1).find(row => row.id !== current.id && row.head_branch === current.head_branch &&
    (provider === 'gitlab' ? row.event === current.event : row.workflow_id === current.workflow_id) &&
    Date.parse(row.created_at) <= Date.parse(current.created_at))
  // 上一条身份不精确时不向更早的记录回退，否则会把非相邻运行标为前后两次。
  return prior && sameAttempt(rows, prior) ? prior : undefined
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
  if (typeof run.revision !== 'string' || !run.revision || typeof run.head_sha !== 'string' || !/^(?:[a-f0-9]{40}|[a-f0-9]{64})$/.test(run.head_sha) ||
      !exactRun(run) || !['github', 'gitlab'].includes(provider) ||
      (provider === 'github' && (!Number.isSafeInteger(run.workflow_id) || run.workflow_id < 1 ||
        !Number.isSafeInteger(run.run_attempt) || run.run_attempt < 1))) return []
  if (['queued', 'pending', 'in_progress', 'waiting', 'requested'].includes(run.status)) return ['cancel']
  if (run.status !== 'completed') return []
  const failed = ['failure', 'timed_out', 'startup_failure'].includes(run.conclusion ?? '')
  if (provider === 'gitlab') return failed ? ['rerun-failed'] : []
  return failed ? ['rerun', 'rerun-failed'] : ['success', 'cancelled'].includes(run.conclusion ?? '') ? ['rerun'] : []
}
