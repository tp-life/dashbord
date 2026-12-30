/** 快进调度用例只发送模拟回执，不启动 Git 或真实网络请求。 */
import assert from 'node:assert/strict'
import test from 'node:test'
import { canApprove, runPullQueue } from '../src/pullQueue.ts'

/** 接收 id、group（项目与仓库标识字符串），返回独立预览数据，无错误。 */
function item(id, group) {
  return {
    target: { id, updated_at: 'v1' },
    preview: { id, name: id, updated_at: 'v1', ok: true, pull: { group, root: '/' + id, to: 'next', proof: id } },
  }
}

/** 无参异步用例。返回所有回执完成通知，超过三个并发、同仓同时执行或回执错位时失败。 */
test('按公共仓库串行并保留项目原顺序', async () => {
  const rows = ['a', 'b', 'a', 'c', 'd', 'b'].map((group, i) => item(String(i), group))
  const active = new Set()
  let peak = 0
  const order = []
  /** 接收 row（本轮预览），返回异步成功回执。同一仓库未释放时再次派发将使断言失败。 */
  async function send(row) {
    const group = row.preview.pull.group
    assert.equal(active.has(group), false)
    active.add(group)
    peak = Math.max(peak, active.size)
    order.push(row.target.id)
    await Promise.resolve()
    active.delete(group)
    return row.preview
  }
  const results = await runPullQueue(rows, new AbortController().signal, send, () => {})
  assert.deepEqual(results, rows.map(row => row.preview))
  assert.equal(peak, 3)
  assert.ok(order.indexOf('0') < order.indexOf('2'))
  assert.ok(order.indexOf('1') < order.indexOf('5'))
})

/** 无参异步用例。取消后返回已发出的回执和未发出的跳过结果。丢失成功项或继续派发时失败。 */
test('取消保留在途结果并隔离单仓回执丢失', async () => {
  const ctl = new AbortController()
  const sent = []
  const rows = ['a', 'b', 'a', 'c', 'd'].map((group, i) => item(String(i), group))
  const progress = []
  /** 接收预览行，返回成功、明确失败或模拟断线。三个协程首轮都派发后再取消。 */
  async function send(row) {
    sent.push(row.target.id)
    await Promise.resolve()
    ctl.abort()
    if (row.target.id === '1') throw new Error('回执丢失')
    if (row.target.id === '3') return { ...row.preview, ok: false, outcome: 'failed' }
    return { ...row.preview, outcome: 'success' }
  }
  const result = await runPullQueue(rows, ctl.signal, send, value => progress.push(value))
  assert.deepEqual(sent, ['0', '1', '3'])
  assert.deepEqual(result.map(row => row.outcome), ['success', 'unconfirmed', 'skipped', 'failed', 'skipped'])
  assert.equal(progress.at(-1).stopping, true)
  assert.deepEqual(progress.at(-1).running, [])
})

/** 无参异步用例。返回缺少预览和回执错位的拒绝结果，旧协议被放行或错误归为成功时失败。 */
test('不执行旧预览，不借用其他项目的成功回执', async () => {
  const legacy = item('old', 'one')
  delete legacy.preview.pull
  assert.equal(canApprove(legacy), false)
  const sent = []
  const results = await runPullQueue([legacy, item('new', 'two')], new AbortController().signal, async row => {
    sent.push(row.target.id)
    return legacy.preview
  }, () => {})
  assert.deepEqual(sent, ['new'])
  assert.deepEqual(results.map(row => row.outcome), ['skipped', 'unconfirmed'])
})
