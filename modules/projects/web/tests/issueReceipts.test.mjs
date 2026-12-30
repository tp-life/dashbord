/** 离线方向按用户选中的密文记录隔离。只使用本地对象模拟同一议题的多次比较。 */
import assert from 'node:assert/strict'
import test from 'node:test'
import { selectedIntent, verifyIssuePreview, verifyIssueReceipt } from '../src/issueReceipts.ts'

/** 无参数或返回值。普通列表带入任一草稿、两个窗口的同源方向串用时断言失败。 */
test('同源议题只恢复用户明确选择的那份方向', () => {
  const target = { import_id: 'fixture', number: 12 }
  const left = { target: { ...target }, choices: { title: 'push' } }
  const right = { target: { ...target }, choices: { title: 'pull' } }
  const entries = [left, right]
  assert.equal(selectedIntent(entries, target), undefined)
  assert.equal(selectedIntent(entries, right.target), right)
  assert.equal(selectedIntent([left], right.target), undefined)
})

/** 无参数或返回值。来源变化、缺字段、重复导入和写回结果不一致时仍删除本机选择则断言失败。 */
test('双方离线修改同一字段后按本次方向核对实际回执', () => {
  const target = { import_id: 'fixture', number: 12 }
  const view = {
    token: 'a'.repeat(64), import_id: target.import_id, issue_number: 12, task_number: 5, writable: true,
    local: { title: '本地', body: '本机说明', labels: ['a'], state: 'open' },
    remote: { title: '平台', body: '平台说明', labels: [], state: 'closed' },
    changes: { title: 'both', body: 'unknown', labels: 'local', state: 'remote' },
  }
  verifyIssuePreview(target, view)
  for (const change of [{ issue_number: 123 }, { import_id: 'clone' }, { task_number: 0 },
    { remote: { ...view.remote, body: undefined } }, { changes: { title: 'both' } }]) {
    assert.throws(() => verifyIssuePreview(target, { ...view, ...change }))
  }
  const task = { project_id: 'p', id: target.import_id, number: 5, title: '本地', description: '未选说明', status: 'doing',
    work: { issue: { key: target.import_id, number: 12 }, issue_labels: ['a'] } }
  const result = { task, existed: false }
  verifyIssueReceipt('p', view, { title: 'push' }, result)
  assert.throws(() => verifyIssueReceipt('p', view, { title: 'pull' }, result), /标题/)
  assert.throws(() => verifyIssueReceipt('p', view, { labels: 'pull' }, result), /标签/)
  assert.throws(() => verifyIssueReceipt('p', view, { state: 'pull' }, result), /状态/)
  assert.throws(() => verifyIssueReceipt('p', view, { title: 'push' }, { task, existed: true }), /已有任务/)
  assert.throws(() => verifyIssueReceipt('p', view, { title: 'push' }, { ...result, task: { ...task, number: 6 } }), /匹配/)
  assert.throws(() => verifyIssueReceipt('p', view, { title: 'push' }, { ...result, task: { ...task, work: {} } }), /来源/)
  verifyIssueReceipt('p', view, { title: 'pull', labels: 'pull', state: 'pull' },
    { ...result, task: { ...task, title: '平台', status: 'done', work: { issue: task.work.issue } } })
})
