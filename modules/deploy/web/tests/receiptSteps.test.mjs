/** 本地回执展示样本，测试只消费固定字段，不连接真实主机。 */
import assert from 'node:assert/strict'
import test from 'node:test'
import { receiptView } from '../src/receiptSteps.ts'

const receipt = { request_id: 'request', deployment_id: 'instance', status: 'failed' }

/** 无参数和返回值。旧版缺少步骤时只保留终态，失败后恢复各自展示，泄漏原始输出会导致断言失败。 */
test('区分旧回执、未确认步骤和独立恢复', () => {
  assert.deepEqual(receiptView(receipt, 'request', 'instance'), { status: '本次操作失败', steps: [] })
  const result = receiptView({ ...receipt, steps: [
    { step: 'activate', completed: false, output: 'private' },
    { step: 'restore-config', completed: true },
  ] }, 'request', 'instance')
  assert.deepEqual(result.steps, [
    { label: '激活服务', completed: false },
    { label: '还原配置文件', completed: true },
  ])
})

/** 无参数和返回值。身份不匹配、未知步骤、重复、逆序或冲突终态都必须整份拒绝，否则断言失败。 */
test('拒绝错误实例和不可信的步骤', () => {
  const one = { step: 'configure', completed: true }
  const two = { step: 'activate', completed: false }
  for (const change of [
    { request_id: 'other' }, { deployment_id: 'other' }, { status: 'constructor' },
    { steps: null }, { steps: [one, one] }, { steps: [two, one] }, { steps: [{ step: 'secret', completed: true }] },
    { steps: [{ ...one, completed: 'true' }] }, { status: 'success', steps: [one, two] },
    { status: 'success', steps: [{ step: 'restore-config', completed: true }] },
  ]) {
    assert.throws(() => receiptView({ ...receipt, ...change }, 'request', 'instance'), /目标回执无法核实/)
  }
})
