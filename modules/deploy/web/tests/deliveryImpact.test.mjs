/** 发布确认仅基于本模块构造的原始请求与预览，无网络、凭据或真实主机。 */
import assert from 'node:assert/strict'
import test from 'node:test'
import { checkedArtifacts, checkedRollbackVersions, deliveryImpact, matchesSelection, matchesSource, readablePreflight } from '../src/deliveryImpact.ts'

const body = { project_id: 'p', kind: 'batch', level: 'L2', deployment_ids: ['a', 'b', 'c'], strategy: 'canary',
  rollout: { max_unavailable: 2, observe_seconds: 10, canary_id: 'b' } }
const plan = {
  project_id: 'p',
  action: 'deploy', level: 'L2', waves: { batches: [['b'], ['a', 'c']], limit: 2, observe_seconds: 10, failure_threshold: 1 },
  targets: [
    { id: 'a', host_id: '1', host: '同名', environment: '测试', risk: 'production' },
    { id: 'b', host_id: '2', host: '同名', environment: '预发', risk: 'staging' },
    { id: 'c', host_id: '2', host: '同名', environment: '未分配', risk: '' },
  ],
}

/** 无参数、无返回值。主机名去重、按环境名称臆测风险或拒绝合法金丝雀重排时断言失败。 */
test('主机计数使用稳定标识，风险使用真实级别', () => {
  const result = deliveryImpact(plan, body)
  assert.equal(result.hosts, 2)
  assert.equal(result.mismatch, false)
  assert.deepEqual(result.counts, { production: 1, staging: 1, other: 0, unknown: 1 })
})

/** 无参数、无返回值。保留实例编号和包体，逐项替换主机、同名环境及归档来源，任何错配放行即失败。 */
test('只接受选中实例的原主机、环境和归档来源', () => {
  const targets = plan.targets.map(row => row.risk ? { ...row, environment_id: 'env-' + row.id } : row)
  const instances = targets.map(row => ({ id: row.id, host_id: row.host_id, project_id: 'p',
    environment_id: row.environment_id, environment_name: row.risk ? row.environment : '', environment_risk: row.risk }))
  const archive = { id: 'package', project_id: 'p', sha256: 'a'.repeat(64), version: 'v1', arch: 'any',
    build_digest: 'b'.repeat(64), git_commit: 'c'.repeat(40) }
  const preview = { ...plan, targets, artifact_id: archive.id, sha256: archive.sha256, artifact_version: archive.version,
    artifact_arch: archive.arch, build_digest: archive.build_digest, artifact_commit: archive.git_commit }
  assert.ok(matchesSelection(preview, [...instances].reverse(), archive))
  assert.ok(matchesSelection(preview, instances, { ...archive, pinned: true, notes: '补充说明' }))
  for (const change of [{ host_id: '2' }, { environment_id: undefined }, { environment_id: 'other' },
    { environment: '其他' }, { risk: 'test' }]) {
    assert.equal(matchesSelection({ ...preview, targets: [{ ...targets[0], ...change }, ...targets.slice(1)] }, instances, archive), false)
  }
  for (const change of [{ artifact_version: 'v2' }, { artifact_arch: 'amd64' }, { artifact_commit: undefined },
    { build_digest: 'd'.repeat(64) }]) assert.equal(matchesSelection({ ...preview, ...change }, instances, archive), false)
  assert.equal(matchesSelection(preview, instances), false)
  assert.equal(matchesSelection(preview, [instances[0], instances[1], instances[1]], archive), false)
})

/** 无参数、无返回值。分批目标、请求或授权不一致仍可确认时断言失败。 */
test('拒绝丢项、重复、异机替换和授权变化', () => {
  for (const batches of [[['a', 'a', 'c']], [['a', 'b']], [['x', 'b', 'c']], [[], ['a', 'b', 'c']]]) {
    assert.ok(deliveryImpact({ ...plan, waves: { ...plan.waves, batches } }, body).mismatch)
  }
  assert.ok(deliveryImpact(plan, { ...body, deployment_ids: ['a', 'b', 'x'] }).mismatch)
  assert.ok(deliveryImpact(plan, { ...body, level: 'L1' }).mismatch)
})

/** 无参数、无返回值。不能根据相同提交接受错误回滚目录，目标版本未核实时断言失败。 */
test('回滚确认要求精确目标版本', () => {
  const request = { project_id: 'p', kind: 'single', mode: 'rollback', target_version: 'v1', deployment_id: 'a', level: 'L1' }
  const preview = { project_id: 'p', action: 'rollback', target_version: 'v1', targets: [plan.targets[0]], level: 'L1' }
  assert.equal(deliveryImpact(preview, request).mismatch, false)
  assert.ok(deliveryImpact({ ...preview, target_version: 'v2' }, request).mismatch)
})

/** 无参数、无返回值。旧服务忽略运行号、混合使用归档和镜像、长编号变形或重试误认同包时断言失败。 */
test('指定 CI 运行必须覆盖同包的每个目标', () => {
  const commit = 'a'.repeat(40)
  const request = { ...body, artifact_id: 'one', artifact_sha256: 'b'.repeat(64), ci_run: '9007199254740993' }
  const ci = { provider: 'github', run: request.ci_run, workflow: '12', attempt: 1, branch: 'main', commit, updated: '2026-12-30T00:00:00Z', matched: true }
  const result = { ...plan, artifact_id: 'one', ci, sha256: 'b'.repeat(64), targets: plan.targets.map(item => ({ ...item, destination: commit })) }
  assert.equal(deliveryImpact(result, request).mismatch, false)
  assert.equal(deliveryImpact(plan, request).mismatch, true)
  assert.equal(deliveryImpact(result, body).mismatch, true)
  assert.equal(deliveryImpact({ ...result, targets: plan.targets }, request).mismatch, true)
  assert.equal(deliveryImpact({ ...result, ci: { ...ci, run: Number(ci.run) } }, request).mismatch, true)
  assert.equal(deliveryImpact({ ...result, ci: { ...ci, attempt: 2 } }, request).mismatch, true)
  assert.equal(deliveryImpact({ ...result, ci: { ...ci, provider: 'gitlab', attempt: 0, workflow: '0', matched: false } }, request).mismatch, false)
})

/** 无参数、无返回值。旧端遗漏时段、过期证据、风险升级或误用立即执行请求时必须拒绝确认，否则断言失败。 */
test('定时发布必须返回原时段、原目标与当前分支的同包证据', () => {
  const from = '2026-12-30T01:00:00.000Z'
  const request = { project_id: 'p', kind: 'single', mode: 'deploy', action: 'deploy', level: 'L3', deployment_id: 'a', artifact_id: 'archive',
    artifact_sha256: 'b'.repeat(64), ci_run: '123', incremental: false, start_at: from }
  const ci = { provider: 'github', run: '123', attempt: 1, workflow: '22', branch: 'main', commit: 'a'.repeat(40), updated: from, matched: true, branch_head: true }
  const target = { ...plan.targets[0], risk: 'test', destination: ci.commit }
  const preview = {
    project_id: 'p', artifact_id: 'archive',
    level: 'L3', action: 'deploy', request_id: '01234567-1234-8abc-9abc-0123456789ab', expires_at: from,
    schedule: { from: '2026-12-30T01:00:00Z', until: '2026-12-30T01:05:00Z' },
    targets: [target], sha256: 'b'.repeat(64), ci,
  }
  assert.equal(deliveryImpact(preview, request).mismatch, false)
  for (const changed of [
    { schedule: undefined }, { schedule: { from, until: '2026-12-30T01:06:00Z' } },
    { ci: { ...ci, branch_head: false } }, { ci: { ...ci, matched: false } },
    { targets: [{ ...target, risk: 'staging' }] }, { request_id: '' },
  ]) assert.ok(deliveryImpact({ ...preview, ...changed }, request).mismatch)
  assert.equal(deliveryImpact(preview, { ...request, override_configs: [] }).mismatch, false)
  for (const change of [
    { start_at: undefined }, { override_configs: ['file'] }, { reinit_paths: ['data'] }, { fill_missing_paths: ['a'] },
    { skip_build: true }, { target_version: 'v1' }, { deployment_ids: ['a'] }, { strategy: 'serial' },
  ]) assert.ok(deliveryImpact(preview, { ...request, ...change }).mismatch)
  assert.ok(deliveryImpact(preview, { ...request, level: 'L2' }).mismatch)
})

/** 无参数或返回值。归档跨项目、重复编号、摘要错配或把本机输入当作已封存包时断言失败。 */
test('预览绑定选包时的项目、编号和内容摘要', () => {
  const row = { project_id: 'p', id: 'one', sha256: 'b'.repeat(64) }
  assert.deepEqual(checkedArtifacts('p', [row]), [row])
  assert.throws(() => checkedArtifacts('other', [row]))
  assert.throws(() => checkedArtifacts('p', [row, row]))
  const request = { ...body, artifact_id: row.id, artifact_sha256: row.sha256 }
  const preview = { ...plan, artifact_id: row.id, sha256: row.sha256, build_digest: 'a'.repeat(64) }
  assert.equal(deliveryImpact(preview, request).mismatch, false)
  for (const changes of [
    { project_id: 'other' }, { artifact_id: 'two' }, { sha256: 'c'.repeat(64) },
    { build_digest: 'partial' }, { input_sha256: row.sha256 },
  ]) assert.ok(deliveryImpact({ ...preview, ...changes }, request).mismatch)
  assert.equal(matchesSource(preview, { ...request, artifact_sha256: undefined }), false)
  assert.equal(matchesSource(preview, { ...request, build_now: true }), false)
  assert.equal(matchesSource({ ...plan, input_sha256: row.sha256 }, body), true)
  assert.equal(matchesSource({ ...plan, sha256: row.sha256 }, body), false)
})

/** 无参数，无返回值。即使所有实例都在，首发替换、批内换位或观察条件变化也必须阻止确认。 */
test('核对金丝雀位置、观察时间、每批上限和停止条件', () => {
  for (const change of [
    { batches: [['a'], ['b', 'c']] }, { batches: [['b'], ['c', 'a']] }, { batches: [['b', 'a'], ['c']] },
    { batches: [['b'], ['a'], ['c']] }, { observe_seconds: 0 }, { failure_threshold: 2 }, { limit: 3 },
  ]) {
    assert.ok(deliveryImpact({ ...plan, waves: { ...plan.waves, ...change } }, body).mismatch)
  }
  const serial = { ...body, strategy: 'serial', rollout: { max_unavailable: 1, observe_seconds: 0 } }
  const waves = { batches: [['a'], ['b'], ['c']], limit: 1, failure_threshold: 1, observe_seconds: 0 }
  assert.equal(deliveryImpact({ ...plan, waves }, serial).mismatch, false)
  assert.equal(deliveryImpact({ ...plan, waves: { ...waves, limit: 3, batches: [['a', 'b', 'c']] } },
    { ...body, strategy: 'parallel', rollout: undefined }).mismatch, false)
})

/** 无参数、无返回值。人工警告应可核对，缺失结论、未知等级或带实例警告的定时许可不得进入确认页。 */
test('核对预检等级和授权范围', () => {
  const warning = { level: 'warning', message: '核对发布窗口' }
  const info = { level: 'info', message: '已有当前版本' }
  const review = { device: '设备', level: 'L2', confirmation: 'one', expires_at: '2026-12-31T01:00:00Z',
    findings: [warning], targets: [{ findings: [info, warning] }] }
  assert.ok(readablePreflight(review))
  assert.equal(readablePreflight({ ...review, level: 'L3' }), false)
  assert.ok(readablePreflight({ ...review, level: 'L3', targets: [{ findings: [info] }] }))
  for (const change of [
    { device: '' }, { confirmation: ' ' }, { expires_at: 'invalid' }, { findings: [] },
    { findings: [{ ...info, level: 'error' }] }, { targets: [{ findings: [info] }, { findings: [] }] },
    { targets: [{ findings: [null] }] }, { targets: [{ findings: [{ ...warning, message: ' ' }] }] },
  ]) assert.equal(readablePreflight({ ...review, ...change }), false)
  assert.ok(deliveryImpact({ ...plan, level: 'L1' }, { ...body, level: 'L1' }).mismatch)
})

/** 无参数、无返回值。实例更换、版本漂移、重复目录和缺失清单必须拒绝，合法的空目录可返回空数组。 */
test('回滚清单仅属于读取时的实例版本', () => {
  const list = { deployment_id: 'a', updated_at: 'v1', versions: ['正式 2', '正式 1'] }
  assert.deepEqual(checkedRollbackVersions('a', 'v1', list), list.versions)
  assert.deepEqual(checkedRollbackVersions('a', 'v1', { ...list, versions: [] }), [])
  for (const change of [{ deployment_id: 'b' }, { updated_at: 'v2' }, { versions: null },
    { versions: ['a', 'a'] }, { versions: ['a', '..'] }, { versions: [' a'] }, { versions: ['a\nb'] }]) {
    assert.throws(() => checkedRollbackVersions('a', 'v1', { ...list, ...change }))
  }
})
