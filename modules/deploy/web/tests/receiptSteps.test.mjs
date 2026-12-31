/** 本地回执展示样本，测试只消费固定字段，不连接真实主机。 */
import assert from 'node:assert/strict'
import test from 'node:test'
import { batchReceiptView, receiptView, restoreBatchStates } from '../src/receiptSteps.ts'

const receipt = { request_id: 'request', deployment_id: 'instance', status: 'failed' }

/** 无参数和返回值。旧版缺少步骤时只保留终态，失败后恢复各自展示，泄漏原始输出会导致断言失败。 */
test('区分旧回执、未确认步骤和独立恢复', () => {
  assert.deepEqual(receiptView(receipt, 'request', 'instance'), { status: '本次操作失败', steps: [] })
  const result = receiptView({ ...receipt, steps: [
    { step: 'configure', completed: true },
    { step: 'activate', completed: false, output: 'private' },
    { step: 'restore-config', completed: true },
  ] }, 'request', 'instance')
  assert.deepEqual(result.steps, [
    { label: '共享路径与配置', completed: true },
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
    { status: 'success', steps: [{ step: 'record', completed: true }] },
    { status: 'accepted', steps: [{ ...one, completed: false }, two] },
    { steps: [one, { step: 'restore-config', completed: true }] },
    { steps: [one, two, { step: 'restore-version', completed: false }] },
    { steps: [one, two, { step: 'restore-config', completed: false }, { step: 'restore-version', completed: true }] },
  ]) {
    assert.throws(() => receiptView({ ...receipt, ...change }, 'request', 'instance'), /目标回执无法核实/)
  }
})

/** 无参数与返回值。普通发布、配置同步与回滚的完整路径均能展示，遗漏必需前驱时断言失败。 */
test('目标回执只接受完整的成功路径', () => {
  for (const path of [
    ['prepare', 'configure', 'hook', 'switch', 'activate', 'proxy', 'record'],
    ['prepare', 'configure', 'activate', 'verify', 'record'],
    ['configure', 'switch', 'activate', 'verify', 'record'],
  ]) {
    // 接收 step（字符串），返回一个完整登记项，不访问外部资源，无异常。
    const steps = path.map(step => ({ step, completed: true }))
    const view = receiptView({ ...receipt, status: 'success', steps }, 'request', 'instance')
    assert.equal(view.steps.length, path.length)
  }
})

/** 无参数，无返回值。旧任务不生成位置，批内按确认顺序展示，未决任务的排队位置不可误称已取消。 */
test('按确认顺序显示首发、同批部分失败和未开始的位置', () => {
  assert.equal(batchReceiptView('single', 'success', undefined), undefined)
  assert.deepEqual(batchReceiptView('batch', 'success', undefined), [])
  assert.deepEqual(batchReceiptView('batch', 'error', [['success'], ['unverified', 'failed', 'success'], ['skipped']]), [
    [{ label: '成功', warn: false }],
    [{ label: '待核实', warn: true }, { label: '失败', warn: true }, { label: '成功', warn: false }],
    [{ label: '未开始', warn: false }],
  ])
  assert.equal(batchReceiptView('batch', 'unverified', [['unverified'], ['queued']])[1][0].label, '尚未登记启动')
})

/** 无参数，无返回值。异常协议、额外位置、未知状态或批次间矛盾未被拒绝时触发断言错误。 */
test('拒绝与范围及放量规则矛盾的本机回执', () => {
  for (const [kind, status, data] of [
    ['single', 'success', [['success']]], ['batch', 'success', [['unverified']]],
    ['batch', 'error', [['failed'], ['success']]], ['batch', 'cancelled', [['queued']]],
    ['batch', 'running', [['skipped']]], ['batch', 'error', [['private-log']]],
    ['batch', 'error', []], ['batch', 'error', [[]]], ['batch', 'error', [Array(5).fill('success')]],
  ]) {
    // 无参数，返回解析结果。每个样本均应抛出统一错误，不能继续展示部分信息。
    assert.throws(() => batchReceiptView(kind, status, data), /批次回执无法核实/)
  }
})

/** 无参数，无返回值。断线后只能用冻结的首发与批内顺序，未知位置、重复标识和旧服务不得沿用运行中状态。 */
test('从原确认页恢复每台实例的历史状态', () => {
  const groups = [['first'], ['b', 'a'], ['last']]
  const task = { kind: 'batch', status: 'unverified', batch_progress: [['success'], ['failed', 'success'], ['queued']] }
  const states = restoreBatchStates(groups, task)
  assert.equal(states.first.status, 'success')
  assert.equal(states.a.status, 'success')
  assert.equal(states.b.status, 'failed')
  assert.deepEqual(states.last, { status: 'unverified', message: '尚未登记启动' })
  assert.deepEqual(Object.keys(restoreBatchStates(groups, { kind: 'batch', status: 'error' })), [])
  for (const changed of [[['first']], [['first'], ['b', 'b'], ['last']], [['first'], ['a'], ['last']]]) {
    // 无参数，返回匹配的状态。错位样本均应抛错，不能只保留首批成功。
    assert.throws(() => restoreBatchStates(changed, task), /批次与原确认不符/)
  }
})

/** 无参数，无返回值。同任务号同实例切换项目、主机、版本或跳板后，旧回执被展示即失败。 */
test('目标机回执必须回显查询时的完整归属', () => {
  const target = { host_id: 'host', project_id: 'project', route_key: 'path', updated_at: 'version' }
  const response = { ...receipt, ...target }
  assert.equal(receiptView(response, 'request', 'instance', target).status, '本次操作失败')
  for (const field of Object.keys(target)) {
    assert.throws(() => receiptView({ ...response, [field]: 'other' }, 'request', 'instance', target))
  }
  assert.throws(() => receiptView(receipt, 'request', 'instance', target))
})
