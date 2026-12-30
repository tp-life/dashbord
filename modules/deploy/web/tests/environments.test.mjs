/** 纯数据模拟旧实例和异步到达的定义，不连接主机或共享其他模块的测试夹具。 */
import assert from 'node:assert/strict'
import test from 'node:test'
import { checkedEnvironments, environmentLabel, needsEnvironmentReview, sameAssignment, sameDefinition, sameEnvironment } from '../src/environments.ts'

const rows = ['development', 'test', 'staging', 'production'].map(risk => ({
  id: 'env-' + risk, project_id: 'p', name: '测试', builtin: risk, risk,
}))

/** 无参数和返回值。缺失内置项、重复标识、项目串用或篡改内置风险时必须拒绝整份清单。 */
test('环境完整性由归属、编号与固定风险决定', () => {
  const extra = { project_id: 'p', id: 'extra', name: '测试', risk: 'production' }
  assert.deepEqual(checkedEnvironments('p', [...rows, extra]), [...rows, extra])
  assert.throws(() => checkedEnvironments('p', rows.slice(1)))
  assert.throws(() => checkedEnvironments('p', [...rows, extra, extra]))
  assert.throws(() => checkedEnvironments('p', [...rows, { ...extra, project_id: 'other' }]))
  assert.throws(() => checkedEnvironments('p', [...rows, { ...extra, builtin: 'test' }]))
  assert.throws(() => checkedEnvironments('p', [...rows, { ...extra, builtin: 'production' }]))
  for (const change of [{ risk: ['test'] }, { name: '空白 ' }, { name: '生产\n测试' }, { name: '名'.repeat(49) }, { id: ' ' }]) {
    assert.throws(() => checkedEnvironments('p', [...rows, { ...extra, ...change }]))
  }
})

/** 无参数和返回值。同步可能只改实例或只改环境，两端任一变化都不得复用先前确认；旧实例仍可主动分配。 */
test('恢复弹窗时同时校验实例版本、环境清单与更名目标', () => {
  const old = { id: 'd', project_id: 'p', host_id: 'h', updated_at: 'v1' }
  assert.ok(sameAssignment(old, { ...old }, rows))
  const initial = { ...old, environment_id: rows[1].id, environment_name: rows[1].name, environment_risk: rows[1].risk }
  assert.ok(sameAssignment(initial, { ...initial }, rows))
  for (const change of [{ id: 'other' }, { project_id: 'q' }, { host_id: 'another' }, { updated_at: 'v2' },
    { environment_id: 'pending' }, { environment_name: '另一个测试' }, { environment_risk: 'production' }]) {
    assert.equal(sameAssignment(initial, { ...initial, ...change }, rows), false)
  }
  const renamed = rows.map(row => ({ ...row, name: '重新命名' }))
  assert.equal(sameAssignment(initial, initial, renamed), false)
  assert.equal(sameDefinition(rows[1], renamed[1]), false)
  assert.equal(sameDefinition(rows[1], { ...rows[1], builtin: undefined }), false)
  assert.equal(sameDefinition(rows[1], { ...rows[1] }), true)
  assert.ok(needsEnvironmentReview({ ...initial, environment_name: '  ' }))
  assert.equal(environmentLabel({ ...initial, environment_risk: ['test'] }), '环境待核对 · 人工确认')
})

/** 无参数和返回值。只允许按同一份原定义操作，定义延迟到达和生产改名都必须重新核对。 */
test('悬空引用不可沿用后来到达的环境，生产改名不降低风险', () => {
  const production = rows[3]
  const unresolved = { project_id: 'p', environment_id: production.id }
  assert.ok(sameEnvironment(unresolved))
  assert.ok(needsEnvironmentReview(unresolved))
  assert.equal(sameEnvironment(unresolved, production), false)
  const current = { ...unresolved, environment_name: production.name, environment_risk: production.risk }
  assert.ok(sameEnvironment(current, production))
  assert.ok(needsEnvironmentReview(current))
  assert.equal(environmentLabel(current), '测试 · 生产风险')
  assert.equal(sameEnvironment(current, { ...production, name: '主站' }), false)
  assert.equal(sameEnvironment(current, { ...production, risk: 'test' }), false)
  assert.equal(sameEnvironment(current, { ...production, project_id: 'other' }), false)
  assert.equal(sameEnvironment(current), false)
})
