/** 多来源分页只用事件投影和不透明位置，独立于浏览器、持久存储及服务端。 */
import assert from 'node:assert/strict'
import test from 'node:test'
import { checkedActivityPage, orderedActivity, timelinePage } from '../src/activityTimeline.ts'

/** 无参数和返回值。跨项目命中、重复游标和末项游标不一致必须拒绝，不得通过计数或前几条泄露部分回执。 */
test('单来源只接收范围相符且能继续前进的页面', () => {
  const item = { id: 'a', title: '任务', project: 'p', at: '2026-12-30T10:00:00Z' }
  const page = { items: [item, { ...item, id: 'b' }], next: 'last', after: ['first', 'last'] }
  assert.equal(checkedActivityPage(page, 'task', 'p', 'project', 'start'), page)
  assert.equal(checkedActivityPage(page, 'task', 'other', 'group', 'start'), page)
  assert.equal(checkedActivityPage(page, 'task', 'other', 'project', 'start'), null)
  assert.equal(checkedActivityPage(page, 'note', 'p', 'project', 'start'), null)
  for (const invalid of [
    { next: 'start' }, { next: 'other' }, { after: ['last', 'last'] }, { after: ['start', 'last'] },
    { items: [item, { ...item, at: 'invalid' }] }, { items: [item, { ...item, project: 'q' }] },
  ]) assert.equal(checkedActivityPage({ ...page, ...invalid }, 'task', 'p', 'project', 'start'), null)
})

/** 接收 prefix（来源代号）与 start（纳秒偏移），返回按时间倒序的二十项及其模拟位置。无外部错误。 */
function sample(prefix, start) {
  const items = Array.from({ length: 20 }, (_, i) => ({
    id: prefix + i, title: prefix, at: '2026-12-30T10:00:00.' + String(start - 2 * i).padStart(9, '0') + 'Z',
  }))
  return { items, after: items.map(item => 'after-' + item.id) }
}

/** 无参数及返回值。两来源在同一毫秒交错，若任一来源跨过尚未展示的行则断言失败。 */
test('混合页只推进实际展示的来源前缀', () => {
  const task = sample('T', 100)
  const note = sample('N', 99)
  const receipt = sample('R', 50)
  const sources = ['task', 'note', 'receipt']
  const first = timelinePage(sources, { task: '', note: '', receipt: '' }, { task, note, receipt })
  assert.equal(first.rows.length, 20)
  assert.deepEqual(first.next, { task: 'after-T9', note: 'after-N9', receipt: '' })
  const second = timelinePage(sources, first.next, {
    task: { items: task.items.slice(10) }, note: { items: note.items.slice(10) }, receipt,
  })
  assert.deepEqual(second.next, { receipt: '' })
  assert.equal(new Set([...first.rows, ...second.rows].map(([key]) => key)).size, 40)
  const third = timelinePage(sources, second.next, { receipt })
  assert.equal(third.next, undefined)
  assert.equal(third.rows[0][1].item.id, 'R0')
})

/** 无参数及返回值。迟到或失败的来源不得挤掉可用结果，缺失行游标时不得用整页末项冒充。 */
test('未完成查询、失败来源和旧服务的位置分别处理', () => {
  const sources = ['task', 'note']
  const positions = { task: '', note: '' }
  const task = { ...sample('T', 100), next: 'full' }
  assert.equal(timelinePage(sources, positions, { task }).next, undefined)
  const failed = timelinePage(sources, positions, { task, note: null })
  assert.deepEqual(failed.failed, ['note'])
  assert.deepEqual(failed.next, { task: 'full' })
  const older = timelinePage(sources, positions, { task: { ...task, after: undefined }, note: sample('N', 99) })
  assert.equal(older.unsupported, true)
  assert.equal(older.next, undefined)
})

/** 无参数及返回值。重复通知只展示一次，同一提交在不同项目分别可见，同时刻的顺序遵从服务端。 */
test('去重保留项目归属和稳定顺序', () => {
  const item = sample('A', 100).items[0]
  const other = { ...item, project: 'second' }
  const result = orderedActivity(['commit'], { commit: { items: [other, other, item] } })
  assert.deepEqual(result.map(([, entry]) => entry.item), [other, item])
})


/** 无参数、无返回值。同一任务的多个关联独立出现，重复的同一条关联不应重复占用时间线位置。 */
test('研发时间线按来源和事件身份去重', () => {
  const item = { project: 'p', task: 't', title: '确认', at: '2026-12-30T10:00:00Z' }
  const branch = { ...item, id: 't:branch:' + 'a'.repeat(64) }
  const run = { ...item, id: 't:ci:' + 'b'.repeat(64) }
  const review = { ...item, id: 't:review:' + 'c'.repeat(64) }
  const rows = orderedActivity(['development', 'review'], {
    development: { items: [branch, run, branch] }, review: { items: [review] },
  })
  assert.deepEqual(rows.map(([, selection]) => selection.item.id), [branch.id, run.id, review.id])
})

/** 无参数或返回值。同毫秒乱序、重复命中或右端点混入都会令归并后的页尾位置失真，出现时断言失败。 */
test('来源时间按纳秒降序并且符合左闭右开区间', () => {
  const a = { id: 'a', project: 'p', title: '先展示', at: '2026-12-30T10:00:00.000000002Z' }
  const b = { ...a, id: 'b', at: '2026-12-30T10:00:00.000000001Z' }
  const range = { from: b.at, to: '2026-12-30T10:00:00.000000003Z' }
  const page = { items: [a, b] }
  assert.equal(checkedActivityPage(page, 'task', 'p', 'project', '', range), page)
  for (const items of [[b, a], [a, a], [{ ...a, at: range.to }], [{ ...b, at: '2026-12-30T10:00:00Z' }]]) {
    assert.equal(checkedActivityPage({ items }, 'task', 'p', 'project', '', range), null)
  }
})

/** 无参数或返回值。复盘和决策任务应拒绝其他项目、来源、范围或前一轮查询的空响应。 */
test('空结果也要匹配项目和当次请求', () => {
  const page = { items: [], request_id: 'read', scope: 'project', project_id: 'p', source: 'script' }
  const args = ['script', 'p', 'project', '', { from: '2026-12-30T00:00:00Z', to: '2026-12-31T00:00:00Z' }, 'read']
  assert.equal(checkedActivityPage(page, ...args), page)
  for (const patch of [{ request_id: 'old' }, { source: 'task' }, { project_id: 'q' }, { scope: 'all' }, { items: null },
    { items: [{ id: 'r', title: '越界运行', project: 'p', at: args[4].to }] }]) {
    assert.equal(checkedActivityPage({ ...page, ...patch }, ...args), null)
  }
})
