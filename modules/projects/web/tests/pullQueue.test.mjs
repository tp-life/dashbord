/** 快进调度用例只发送模拟回执，不启动 Git 或真实网络请求。 */
import assert from 'node:assert/strict'
import test from 'node:test'
import { canApprove, runPullQueue } from '../src/pullQueue.ts'

/** 接收 id、group（项目与仓库标识字符串），返回独立预览数据，无错误。 */
function item(id, group) {
  return {
    target: { id, updated_at: 'v1' },
    preview: { id, name: id, updated_at: 'v1', ok: true, pull: { group, root: '/' + id, to: 'next', proof: 'round.' + id } },
  }
}

/** 接收 row（预览行）和 outcome（终态字符串），返回与批准对应的写入回执，无外部副作用。 */
function receipt(row, outcome = 'success') {
  const { id, name, updated_at, pull } = row.preview
  return { id, name, updated_at, ok: outcome === 'success', outcome, pull_proof: pull.proof }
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
    return receipt(row)
  }
  const results = await runPullQueue(rows, new AbortController().signal, send, () => {}, () => true)
  assert.deepEqual(results, rows.map(row => receipt(row)))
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
    if (row.target.id === '3') return receipt(row, 'failed')
    return receipt(row)
  }
  const result = await runPullQueue(rows, ctl.signal, send, value => progress.push(value), () => true)
  assert.deepEqual(sent, ['0', '1', '3'])
  assert.deepEqual(result.map(row => row.outcome), ['success', 'unconfirmed', 'skipped', 'failed', 'skipped'])
  assert.equal(progress.at(-1).stopping, true)
  assert.deepEqual(progress.at(-1).running, [])
})

/** 无参异步用例。返回缺少预览和回执错位的拒绝结果，旧协议被放行或错误归为成功时失败。 */
test('不执行旧预览，不借用其他项目的成功回执', async () => {
  const legacy = item('old', 'one')
  legacy.preview.pull.proof = 'a'.repeat(64)
  assert.equal(canApprove(legacy), false)
  delete legacy.preview.pull
  assert.equal(canApprove(legacy), false)
  const sent = []
  const results = await runPullQueue([legacy, item('new', 'two')], new AbortController().signal, async row => {
    sent.push(row.target.id)
    return legacy.preview
  }, () => {}, () => true)
  assert.deepEqual(sent, ['new'])
  assert.deepEqual(results.map(row => row.outcome), ['skipped', 'unconfirmed'])
})

/** 无参数。返回队列结束通知，同一项目的旧回执、过期授权或重复工作树导致多派发时失败。 */
test('逐项检查可见性，旧回执只阻断同仓，重复工作树只派发一次', async () => {
  const rows = ['a', 'a', 'b', 'b', 'c', 'd'].map((group, i) => item(String(i), group))
  rows[3].preview.pull.root = rows[2].preview.pull.root
  rows[5].preview.updated_at = 'v0'
  assert.equal(canApprove(rows[5]), false)
  for (const patch of [{ pull_proof: 'old' }, { updated_at: 'v0' }, { ok: false }, { outcome: undefined }]) {
    const sent = []
    const results = await runPullQueue(rows, new AbortController().signal, async row => {
      sent.push(row.target.id)
      return row === rows[0] ? { ...receipt(row), ...patch } : receipt(row)
    }, () => {}, row => row !== rows[4])
    assert.deepEqual(sent, ['0', '2'])
    assert.deepEqual(results.map(row => row.outcome), ['unconfirmed', 'skipped', 'success', 'skipped', 'skipped', 'skipped'])
  }
})

/** 无参数。返回取消后的所有回执，进度通知中发起取消仍有请求发出时失败。 */
test('首个进度事件同步取消后不派发', async () => {
  const ctl = new AbortController()
  const sent = []
  const results = await runPullQueue([item('a', 'one')], ctl.signal, async row => {
    sent.push(row.target.id)
    return receipt(row)
  }, () => ctl.abort(), () => true)
  assert.deepEqual(sent, [])
  assert.equal(results[0].outcome, 'skipped')
})
