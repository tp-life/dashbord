/** 交付确认的影响范围只来自本次冻结的请求和服务端预览。相同名称不代表同一台主机。 */
import type { ReviewPlan } from './components/DeliveryReview'

/** 接收 plan（交付预览）和 body（原请求），返回运行及归档是否一致，无错误。
 * 旧服务可能忽略运行号，缺少同号回执时禁止继续。运行号始终保持字符串，避免长整数丢失精度。 */
export function matchesRun(plan: ReviewPlan, body: Record<string, unknown>): boolean {
  const run = plan.ci
  if (body.ci_run === undefined) return !run
  if (!run || !body.artifact_id || plan.action !== 'deploy' || typeof body.ci_run !== 'string' ||
      !/^[1-9]\d{0,18}$/.test(body.ci_run) || body.ci_run !== run.run || !/^[0-9a-f]{64}$/.test(plan.sha256 ?? '') ||
      !/^(?:[0-9a-f]{40}|[0-9a-f]{64})$/.test(run.commit) || typeof run.branch !== 'string' || !run.branch ||
      !Number.isFinite(Date.parse(run.updated)) || typeof run.matched !== 'boolean' ||
      plan.targets.some(item => item.destination !== run.commit)) return false
  if (run.provider === 'gitlab') return run.workflow === '0' && run.attempt === 0 && !run.matched
  return run.provider === 'github' && typeof run.workflow === 'string' && /^[1-9]\d*$/.test(run.workflow) &&
    Number.isSafeInteger(run.attempt) && run.attempt > 0 && (!run.matched || run.attempt === 1)
}

/** 接收 plan（预览）和 body（原请求），返回是否与用户明确选择的时段及单实例一致，无错误。
 * 旧服务若漏回定时信息，绝不退回立即发布。时间以同一 UTC 瞬间核对，展示层再换算当地时间。 */
export function matchesWindow(plan: ReviewPlan, body: Record<string, unknown>): boolean {
  if (body.level !== 'L3') return plan.level !== 'L3' && !plan.schedule && !body.start_at
  const target = plan.targets[0]
  if (body.kind !== 'single' || body.mode !== 'deploy' || body.action !== 'deploy' || !body.artifact_id || !body.ci_run || body.incremental !== false || plan.level !== 'L3' || plan.action !== 'deploy' ||
      !plan.schedule || plan.targets.length !== 1 || target?.id !== body.deployment_id || !target?.environment ||
      !['development', 'test'].includes(target.risk) || plan.ci?.provider !== 'github' || !plan.ci.matched ||
      plan.ci.attempt !== 1 || plan.ci.branch_head !== true || typeof body.start_at !== 'string' ||
      !/^[0-9a-f]{8}-[0-9a-f]{4}-8[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/.test(plan.request_id)) return false
  const from = Date.parse(plan.schedule.from)
  return from === Date.parse(body.start_at) && Date.parse(plan.schedule.until) - from === 300000 &&
    Date.parse(plan.expires_at) <= from
}

/** 接收 plan（服务端预览）和 body（原始提交快照），返回按主机标识去重的影响数、风险分布和范围错误。
 * 分批执行允许调整先后顺序，不能多发、漏发或重复执行任何实例。目标缺失或旧端缺少标识时禁止确认，无外部请求。
 */
export function deliveryImpact(plan: ReviewPlan, body: Record<string, unknown>) {
  const batch = body.kind === 'batch'
  const requested = batch && Array.isArray(body.deployment_ids) ? body.deployment_ids : [body.deployment_id]
  const expected = new Set(requested)
  const ids = plan.targets.map(target => target.id)
  const groups = plan.waves?.batches ?? [ids]
  const scheduled = groups.flat()
  const action = body.mode === 'rollback' ? 'rollback' : body.action || 'deploy'
  const mismatch = !matchesWindow(plan, body) || !matchesRun(plan, body) || !ids.length || !['single', 'batch'].includes(String(body.kind)) ||
    batch !== !!plan.waves || action !== plan.action || plan.level !== body.level ||
    (action === 'rollback' && (!plan.target_version || plan.target_version !== body.target_version)) ||
    expected.size !== requested.length || expected.size !== ids.length || new Set(ids).size !== ids.length ||
    plan.targets.some(row => !row.host_id || !row.id || !expected.has(row.id)) ||
    groups.some(group => !group.length) || scheduled.length !== ids.length ||
    new Set(scheduled).size !== ids.length || scheduled.some(id => !expected.has(id))
  const counts = { production: 0, staging: 0, other: 0, unknown: 0 }
  for (const target of plan.targets) {
    if (!target.environment || !target.risk) counts.unknown++
    else if (target.risk === 'production' || target.risk === 'staging') counts[target.risk]++
    else if (target.risk === 'test' || target.risk === 'development') counts.other++
    else counts.unknown++
  }
  return { mismatch, groups, counts, hosts: new Set(plan.targets.map(target => target.host_id)).size }
}
