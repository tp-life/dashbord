/** 项目看板交互回归。内存替身仅接收模拟任务，不调用模型、宿主和网络。 */
import assert from 'node:assert/strict'
import test from 'node:test'
import { changeSession } from '../src/taskSessions.ts'
import { acceptCandidates, candidate } from '../src/taskRequests.ts'
import { positionForDrop } from '../src/taskPosition.ts'

/** 接收 id（string）并返回独立模拟任务，版本用于核对锚点，无异常。 */
function task(id) {
  return { id, project_id: 'p', status: 'todo', updated_at: 'version-' + id }
}

/** 无参数与返回值。取消切换改变原窗口、草稿实例被复用或迟到回执关闭其他窗口时断言失败。 */
test('提醒切换允许取消、保留和恢复，迟到回执只移除对应会话', () => {
  const a = { task: task('a') }
  const b = { task: task('b') }
  const requested = changeSession({ current: a, kept: [] }, { type: 'open', target: b })
  assert.equal(requested.current, a)
  assert.equal(changeSession(requested, { type: 'cancel' }).current, a)
  const switched = changeSession(requested, { type: 'keep', source: a })
  assert.equal(switched.current, b)
  assert.equal(switched.kept[0], a)
  const resume = changeSession(switched, { type: 'open', target: { task: task('a') } })
  assert.equal(changeSession(resume, { type: 'close', source: b }).current, a)
  const late = changeSession(switched, { type: 'close', source: a })
  assert.equal(late.current, b)
  assert.deepEqual(late.kept, [])
  const reopened = { task: task('a') }
  assert.equal(changeSession({ current: reopened, kept: [] }, { type: 'close', source: a }).current, reopened)
})

/** 无参数，返回 Promise<void>。第三项失败后若重新提交已确认项、丢失未确认标识或跳过后续项则失败。 */
test('同名候选独立，第三项断网后只续办第三、四项', async () => {
  let pending = Array.from({ length: 4 }, () => candidate({ title: '同名', description: '', priority: 1 }))
  const ids = pending.map((t) => t.operation)
  assert.equal(new Set(ids).size, 4)
  const calls = []
  /** 按 operation（string）确认一项，无返回值，无异常。 */
  const ack = (operation) => { pending = pending.filter((t) => t.operation !== operation) }
  /** 提交模拟候选 item（Candidate），返回 Promise<void>，仅首次第三项注入断网错误。 */
  const create = async (item) => {
    calls.push(item.operation)
    if (calls.length === 3) throw new Error('offline')
  }
  await assert.rejects(acceptCandidates(pending, create, ack), /offline/)
  assert.deepEqual(pending.map((t) => t.operation), ids.slice(2))
  await acceptCandidates(pending, create, ack)
  assert.deepEqual(calls, [...ids.slice(0, 3), ...ids.slice(2)])
  assert.deepEqual(pending, [])
})

/** 无参数与返回值。锚点偏移、发送整列或原地落下仍发起移动时断言失败。 */
test('向下拖动扣除原卡，过滤后只提交移动项与邻居版本', () => {
  const [a, b, c] = ['a', 'b', 'c'].map(task)
  const list = [a, b, c]
  assert.equal(positionForDrop(a, 'todo', list, 1), null)
  assert.deepEqual(positionForDrop(a, 'todo', list, 2), {
    id: 'a', from: 'todo', to: 'todo', updated_at: 'version-a', anchor_id: 'c', anchor_version: 'version-c', after: false,
  })
  assert.equal(positionForDrop(a, 'todo', list, 3).after, true)
  assert.equal(positionForDrop(c, 'todo', [a, c], 0).anchor_id, 'a')
  assert.equal(positionForDrop(c, 'doing', [], 0).anchor_id, undefined)
})
