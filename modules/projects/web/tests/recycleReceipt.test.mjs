/** 核对项目与计划共用的回收回执，区分已提交待登记和结果未知。 */
import assert from 'node:assert/strict'
import test from 'node:test'
import { checkedCleanup, checkedProjectImpact, recycleWarning } from '../src/recycleReceipt.ts'

/** 无参数和返回值。成功误报、遗漏待登记提示或接受畸形回执时断言失败。 */
test('回收操作必须明确确认，登记待补时保留提示', () => {
  assert.equal(recycleWarning({ ok: true }), '')
  assert.match(recycleWarning({ ok: true, sync_pending: true }), /等待同步登记/)
  assert.equal(recycleWarning({ ok: true, warning: '待补登' }), '待补登')
  for (const bad of [null, {}, { ok: false }, { ok: 'true' }, { ok: true, warning: 1 }, { ok: true, sync_pending: 1 }]) {
    assert.throws(() => recycleWarning(bad))
  }
})

/** 无参数或返回值。缺少项目计数、部署任务未知被当作零、使用旧批次或误拦明确的部署缺席时断言失败。 */
test('回收项目预览完整且对应原选择', () => {
  const value = { id: 'p', name: '项目', token: 'version', archived: false, tasks: 1, iterations: 0,
    requirements: 0, milestones: 0, workflows: 0, profiles: 0, plans: 0, scripts: 0, pending: 0,
    conflicts: 0, independent: 0, changed: 0, active: 0, deployment: null }
  assert.equal(checkedProjectImpact(value, 'p'), value)
  const deployment = { version: 1, instances: 3, running: 1, unknown: 2, jobs: 1 }
  assert.equal(checkedProjectImpact({ ...value, deployment, batch: 'a' }, 'p', 'a').deployment.jobs, 1)
  for (const patch of [{ id: 'q' }, { batch: 'old' }, { token: ' ' }, { workflows: undefined },
    { pending: -1 }, { active: null }, { deployment: undefined }, { deployment: { ...deployment, jobs: null } },
    { deployment: { ...deployment, running: 2 } }]) {
    assert.throws(() => checkedProjectImpact({ ...value, ...patch }, 'p'))
  }
})

/** 无参数或返回值。预检缺计数、带阻断原因或设备未确认时均不能把摘要交给永久清理按钮。 */
test('清理确认必须有完整且一致的设备证据', () => {
  const peers = { verified: true, known: 1, missing: 0, behind: 0, incompatible: 0, different: 0, unsafe: 0 }
  const report = { expired: true, affected: 1, detach: 0, tasks: 1, iterations: 0, requirements: 0, milestones: 0,
    workflows: 0, profiles: 0, plans: 0, scripts: 0, pending: 0, conflicts: 0, unconfirmed: 0, active: 0,
    changed: 0, independent: 0, peers, blockers: [], confirmation: 'a'.repeat(64) }
  assert.equal(checkedCleanup(report), report)
  for (const patch of [{ tasks: null }, { workflows: -1 }, { pending: 1 }, { blockers: ['busy'] }, { confirmation: true },
    { peers: { ...peers, verified: false } }, { peers: { ...peers, missing: 1 } }]) {
    assert.throws(() => checkedCleanup({ ...report, ...patch }))
  }
  const waiting = { ...report, confirmation: undefined, blockers: ['upgrade'], peers: { ...peers, missing: 1 } }
  assert.equal(checkedCleanup(waiting), waiting)
})
