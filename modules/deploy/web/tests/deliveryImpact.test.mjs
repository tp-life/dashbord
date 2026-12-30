/** 发布确认仅基于本模块构造的原始请求与预览，无网络、凭据或真实主机。 */
import assert from 'node:assert/strict'
import test from 'node:test'
import { deliveryImpact } from '../src/deliveryImpact.ts'

const body = { kind: 'batch', level: 'L2', deployment_ids: ['a', 'b', 'c'], strategy: 'canary',
  rollout: { max_unavailable: 2, observe_seconds: 10, canary_id: 'b' } }
const plan = {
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
  const request = { kind: 'single', mode: 'rollback', target_version: 'v1', deployment_id: 'a', level: 'L1' }
  const preview = { action: 'rollback', target_version: 'v1', targets: [plan.targets[0]], level: 'L1' }
  assert.equal(deliveryImpact(preview, request).mismatch, false)
  assert.ok(deliveryImpact({ ...preview, target_version: 'v2' }, request).mismatch)
})

/** 无参数、无返回值。旧服务忽略运行号、混合使用归档和镜像、长编号变形或重试误认同包时断言失败。 */
test('指定 CI 运行必须覆盖同包的每个目标', () => {
  const commit = 'a'.repeat(40)
  const request = { ...body, artifact_id: 'one', ci_run: '9007199254740993' }
  const ci = { provider: 'github', run: request.ci_run, workflow: '12', attempt: 1, branch: 'main', commit, updated: '2026-12-30T00:00:00Z', matched: true }
  const result = { ...plan, ci, sha256: 'b'.repeat(64), targets: plan.targets.map(item => ({ ...item, destination: commit })) }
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
  const request = { kind: 'single', mode: 'deploy', action: 'deploy', level: 'L3', deployment_id: 'a', artifact_id: 'archive', ci_run: '123', incremental: false, start_at: from }
  const ci = { provider: 'github', run: '123', attempt: 1, workflow: '22', branch: 'main', commit: 'a'.repeat(40), updated: from, matched: true, branch_head: true }
  const target = { ...plan.targets[0], risk: 'test', destination: ci.commit }
  const preview = {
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
  assert.ok(deliveryImpact(preview, { ...request, start_at: undefined }).mismatch)
  assert.ok(deliveryImpact(preview, { ...request, level: 'L2' }).mismatch)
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
