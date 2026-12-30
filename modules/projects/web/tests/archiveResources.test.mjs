/** 归档摘要不依赖浏览器、宿主实现或真实设备。只核对进入人工草稿的文本范围。 */
import assert from 'node:assert/strict'
import test from 'node:test'
import { deploymentFact, resourceFact } from '../src/archiveResources.ts'

const observed = '2026-12-30T20:30:00+08:00'
const sample = { project: 'p', observed, commands: { scripts: 1, local_ci: 2, workflows: 3, delegated: 4, name: 'private' } }

/** 无参数或返回值。跨项目、混入另一类权限、丢失未知状态或附带私有文字即失败。 */
test('归档候选只采纳当前项目当前来源的明确统计', () => {
  const fact = resourceFact('p', 'active', sample)
  assert.match(fact, /12:30:00.000Z.*脚本 1.*CI 2.*工作流 3.*代执行的步骤 4/)
  assert.doesNotMatch(fact, /private/)
  assert.equal(resourceFact('other', 'active', sample), undefined)
  assert.equal(resourceFact('p', 'services', sample), undefined)
  assert.equal(resourceFact('p', 'active', { ...sample, observed: 'private' }), undefined)
  const services = { total: 3, running: 2, building: 2, unknown: 1 }
  assert.equal(resourceFact('p', 'active', { ...sample, services }), undefined)
  assert.match(resourceFact('p', 'services', { project: 'p', observed, services }), /状态未知 1.*重建中 2/)
  assert.equal(resourceFact('p', 'services', { project: 'p', observed, services: { ...services, total: 2 } }), undefined)
})

/** 无参数或返回值。旧插槽未给出可选统计时不能推断为零，收到损坏数据时不能生成候选。 */
test('部署状态保留缺失与零值的区别', () => {
  const at = Date.parse(observed)
  const stats = { total: 3, running: 1, bad: 2 }
  assert.match(deploymentFact(stats, at), /停止 未提供，未知 未提供/)
  assert.match(deploymentFact({ ...stats, stopped: 0, unknown: 2 }, at), /停止 0，未知 2/)
  assert.equal(deploymentFact(undefined, at), undefined)
  assert.equal(deploymentFact({ ...stats, bad: -1 }, at), undefined)
  assert.equal(deploymentFact({ ...stats, running: 4 }, at), undefined)
  assert.equal(deploymentFact(stats, Number.NaN), undefined)
})
