/** 交付确认的影响范围只来自本次冻结的请求和服务端预览。相同名称不代表同一台主机。 */
import type { ReviewPlan } from './components/DeliveryReview'
import type { Artifact, Deployment } from './hostTypes'

/** 接收 plan（服务端预览）、instances（点击时选中的实例）和 archive（可选的原归档）。
 * 返回预览与页面选择是否相符，无异常。实例版本不覆盖独立同步的环境更名，包体摘要也不能证明构建来源一致。
 * 核对仅在本机进行，不把实例的配置、归档路径或清单写入预览请求、同步或备份。
 */
export function matchesSelection(plan: ReviewPlan, instances: readonly Deployment[], archive?: Artifact): boolean {
  const remaining = new Map(instances.map(item => [item.id, item]))
  if (!remaining.size || remaining.size !== instances.length || remaining.size !== plan.targets.length) return false
  for (const target of plan.targets) {
    const item = remaining.get(target.id)
    if (!item || item.host_missing || item.project_id !== plan.project_id || !item.host_id || target.host_id !== item.host_id ||
        (target.environment_id ?? '') !== (item.environment_id ?? '') || target.risk !== (item.environment_risk ?? '')) return false
    // 未分配和悬空引用均只允许人工核对。预览不得把缺失定义补成一个已知风险。
    const name = item.environment_id ? item.environment_name || '环境待核对' : '未分配'
    if (target.environment !== name || ((!item.environment_id || !item.environment_name) && target.risk)) return false
    remaining.delete(target.id)
  }
  if (!archive) return !plan.artifact_id && !plan.artifact_version && !plan.artifact_arch && !plan.artifact_commit
  return archive.project_id === plan.project_id && archive.id === plan.artifact_id && archive.sha256 === plan.sha256 &&
    !!archive.version && archive.version === plan.artifact_version && !!archive.arch && archive.arch === plan.artifact_arch &&
    (archive.git_commit ?? '') === (plan.artifact_commit ?? '') && (archive.build_digest ?? '') === (plan.build_digest ?? '')
}

/** 接收 project（项目编号）和 rows（归档列表），归属和编号唯一时返回原数组，否则抛错。
 * 不过滤异常条目再默认选首项，以免用户无意中改用另一个版本。摘要在选中后独立核对。
 */
export function checkedArtifacts(project: string, rows: Artifact[]): Artifact[] {
  const ids = new Set<string>()
  for (const row of rows) {
    if (!project || row.project_id !== project || typeof row.id !== 'string' || !row.id || ids.has(row.id)) {
      throw new Error('归档列表与项目不匹配或编号重复，请刷新后核对')
    }
    ids.add(row.id)
  }
  return rows
}

/** 接收 plan（预览）与 body（冻结的选包请求），返回是否属于同一项目和归档。
 * 已登记归档必须回显原编号及列表中的内容摘要。即时构建只能展示输入文件摘要，不能以它冒充最终包体。
 */
export function matchesSource(plan: ReviewPlan, body: Record<string, unknown>): boolean {
  const hash = /^[0-9a-f]{64}$/i
  if (typeof plan.project_id !== 'string' || !plan.project_id || plan.project_id !== body.project_id) return false
  if (!body.artifact_id) return !plan.artifact_id && !plan.sha256 && !plan.build_digest && !body.artifact_sha256 &&
    (!plan.input_sha256 || (plan.action === 'deploy' && hash.test(plan.input_sha256)))
  return plan.action === 'deploy' && !plan.input_sha256 && !body.build_now && !body.override_path &&
    typeof plan.artifact_id === 'string' && plan.artifact_id === body.artifact_id && typeof plan.sha256 === 'string' && hash.test(plan.sha256) && plan.sha256 === body.artifact_sha256 &&
    (!plan.build_digest || hash.test(plan.build_digest))
}

/** 接收 plan（ReviewPlan，服务端本次预览），返回是否能完整展示授权依据。缺失字段或未知等级返回 false。
 * 计划级警告始终需要人工核对。实例级警告禁止定时授权，不能按普通文字提示展示后继续。
 */
export function readablePreflight(plan: ReviewPlan): boolean {
  if (!plan || typeof plan.device !== 'string' || !plan.device.trim() ||
      typeof plan.confirmation !== 'string' || !plan.confirmation.trim() ||
      typeof plan.expires_at !== 'string' || !Number.isFinite(Date.parse(plan.expires_at)) ||
      !Array.isArray(plan.targets) || !plan.targets.length) return false

  /** 接收 items（分级结论列表）、allowWarning（boolean，是否允许人工处理警告），返回每条结论是否可用，无异常。 */
  function valid(items: ReviewPlan['findings'], allowWarning: boolean): boolean {
    if (!Array.isArray(items) || !items.length) return false
    for (const item of items) {
      if (!item || typeof item.message !== 'string' || !item.message.trim() ||
          (item.level !== 'info' && !(allowWarning && item.level === 'warning'))) return false
    }
    return true
  }

  if (!valid(plan.findings, true)) return false
  for (const target of plan.targets) {
    if (!target || !valid(target.findings, plan.level !== 'L3')) return false
  }
  return true
}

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
  if (body.level !== 'L3') return (body.level === 'L1' || body.level === 'L2') && plan.level === body.level &&
    (body.level !== 'L1' || body.kind === 'single') && !plan.schedule && !body.start_at
  // 与服务器单次授权的范围保持一致。覆盖、重置和分批操作均需另行人工预览。
  if (body.skip_build || body.build_now || body.override_path || body.target_version || body.strategy || body.rollout || body.stop_on_error) return false
  for (const list of [body.deployment_ids, body.override_configs, body.fill_missing_paths, body.reinit_paths]) {
    if (list !== undefined && (!Array.isArray(list) || list.length !== 0)) return false
  }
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

/** 接收 plan（服务端预览）和 body（本次请求），返回批次是否逐位匹配，非法输入直接返回 false。
 * 允许把指定的金丝雀单独提前，其他实例仍须按原序分组。即使目标集合未变，也不能悄悄扩大首批或取消观察。 */
export function matchesWaves(plan: ReviewPlan, body: Record<string, unknown>): boolean {
  if (body.kind !== 'batch') return !plan.waves
  const waves = plan.waves
  const ids = body.deployment_ids
  const policy = body.rollout as Record<string, unknown> | undefined
  const strategy = body.strategy ?? 'rolling'
  if (!waves || !Array.isArray(waves.batches) || !Array.isArray(ids) || !ids.length ||
      !ids.every(id => typeof id === 'string' && id.length > 0) || new Set(ids).size !== ids.length ||
      typeof strategy !== 'string' || !['serial', 'rolling', 'parallel', 'canary'].includes(strategy)) return false
  const specified = policy?.max_unavailable ?? 0
  const limit = specified === 0 ? (strategy === 'parallel' ? 4 : 1) : specified
  const seconds = policy?.observe_seconds ?? 0
  const canary = strategy === 'canary'
  if (typeof limit !== 'number' || !Number.isInteger(limit) || limit < 1 || limit > 4 || (strategy === 'serial' && limit !== 1) ||
      typeof seconds !== 'number' || !Number.isInteger(seconds) || seconds < (canary ? 5 : 0) || seconds > 600 ||
      waves.observe_seconds !== seconds || waves.limit !== Math.min(ids.length, limit) || waves.failure_threshold !== 1) return false
  const first = policy?.canary_id
  const lead = waves.batches[0]
  if (canary && (ids.length < 2 || !ids.includes(first) || !Array.isArray(lead) || lead.length !== 1 || lead[0] !== first)) return false
  if (!canary && first) return false
  const rest = canary ? ids.filter(id => id !== first) : ids
  const offset = canary ? 1 : 0
  if (waves.batches.length !== offset + Math.ceil(rest.length / limit)) return false
  for (let i = 0; i < rest.length; i += limit) {
    const group = waves.batches[offset + i / limit]
    if (!Array.isArray(group) || group.length !== Math.min(limit, rest.length - i) ||
        group.some((id, index) => id !== rest[i + index])) return false
  }
  return true
}

/** 接收 plan（服务端预览）和 body（原始提交快照），返回按主机标识去重的影响数、风险分布和范围错误。
 * 分批执行允许调整先后顺序，不能多发、漏发或重复执行任何实例。目标缺失或旧端缺少标识时禁止确认，无外部请求。
 */
export function deliveryImpact(plan: ReviewPlan, body: Record<string, unknown>) {
  const batch = body.kind === 'batch'
  const requested = batch && Array.isArray(body.deployment_ids) ? body.deployment_ids : [body.deployment_id]
  const expected = new Set(requested)
  const ids = plan.targets.map(target => target.id)
  const validWaves = matchesWaves(plan, body)
  const groups = validWaves ? plan.waves?.batches ?? [ids] : []
  const action = body.mode === 'rollback' ? 'rollback' : body.action || 'deploy'
  const mismatch = !validWaves || !matchesSource(plan, body) || !matchesWindow(plan, body) || !matchesRun(plan, body) || !ids.length || !['single', 'batch'].includes(String(body.kind)) ||
    batch !== !!plan.waves || action !== plan.action || plan.level !== body.level ||
    (action === 'rollback' && (!plan.target_version || plan.target_version !== body.target_version)) ||
    expected.size !== requested.length || expected.size !== ids.length || new Set(ids).size !== ids.length ||
    plan.targets.some(row => !row.host_id || !row.id || !expected.has(row.id))
  const counts = { production: 0, staging: 0, other: 0, unknown: 0 }
  for (const target of plan.targets) {
    if (!target.environment || !target.risk) counts.unknown++
    else if (target.risk === 'production' || target.risk === 'staging') counts[target.risk]++
    else if (target.risk === 'test' || target.risk === 'development') counts.other++
    else counts.unknown++
  }
  return { mismatch, groups, counts, hosts: new Set(plan.targets.map(target => target.host_id)).size }
}

/** 接收 id（实例编号）、version（页面所见配置版本）和 data（未知清单响应），返回未经改名的候选目录。
 * 来源、版本或任一目录不可信时抛错，避免错误响应被当成空清单，也不通过修剪或去重改变回滚目标。
 */
export function checkedRollbackVersions(id: string, version: string, data: unknown): string[] {
  const list = data as { deployment_id?: unknown; updated_at?: unknown; versions?: unknown } | null
  if (!id || !version || list?.deployment_id !== id || list.updated_at !== version || !Array.isArray(list.versions)) {
    throw new Error('回滚清单与实例不匹配')
  }
  const names = new Set<string>()
  for (const name of list.versions) {
    if (typeof name !== 'string' || !name || name !== name.trim() || name === '.' || name === '..' ||
        /[\/\\\p{Cc}]/u.test(name) || names.has(name)) throw new Error('回滚清单包含无效或重复目录')
    names.add(name)
  }
  return [...names]
}
