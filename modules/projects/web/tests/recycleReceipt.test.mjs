/** 核对项目与计划共用的回收回执，区分已提交待登记和结果未知。 */
import assert from 'node:assert/strict'
import test from 'node:test'
import { recycleWarning } from '../src/recycleReceipt.ts'

/** 无参数和返回值。成功误报、遗漏待登记提示或接受畸形回执时断言失败。 */
test('回收操作必须明确确认，登记待补时保留提示', () => {
  assert.equal(recycleWarning({ ok: true }), '')
  assert.match(recycleWarning({ ok: true, sync_pending: true }), /等待同步登记/)
  assert.equal(recycleWarning({ ok: true, warning: '待补登' }), '待补登')
  for (const bad of [null, {}, { ok: false }, { ok: 'true' }, { ok: true, warning: 1 }, { ok: true, sync_pending: 1 }]) {
    assert.throws(() => recycleWarning(bad))
  }
})
