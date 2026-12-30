/** 纯数据模拟旧实例和异步到达的定义，不连接主机或共享其他模块的测试夹具。 */
import assert from 'node:assert/strict'
import test from 'node:test'
import { checkedEnvironments, environmentLabel, needsEnvironmentReview, sameEnvironment } from '../src/environments.ts'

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
