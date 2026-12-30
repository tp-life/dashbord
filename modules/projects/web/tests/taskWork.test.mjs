/** 任务明细的草稿回执必须和已确认的工作内容一致，版本与移除历史由宿主管理。 */
import test from 'node:test'
import assert from 'node:assert/strict'
import { confirmedTask, workMatches } from '../src/taskDraftVault.ts'

/** 无参数或返回值。旧协议漏掉已有明细或把任务挂到另一个父级时必须拒绝回执。 */
test('草稿核对父任务、估算、验收结果和检查项', () => {
  const work = { parent_task_id: 'p', estimate: 2, acceptance: '已核对', checklist: { a: { text: '导出', done: false, position: 0 } } }
  const draft = { operation_id: 'op', scope: 'scope', project_id: 'project', task_id: 't', input: { work } }
  const task = { id: 't', project_id: 'project' }
  const receipt = { operation_id: 'op', scope: 'scope', task }
  assert.throws(() => confirmedTask(draft, receipt))
  const saved = { ...work, checklist: { a: { text: '导出', revision: 3 }, old: { deleted: true, revision: 2 } } }
  assert.equal(confirmedTask(draft, { ...receipt, task: { ...task, work: saved } }).id, 't')
  assert.equal(workMatches(work, { ...saved, parent_task_id: 'other' }), false)
  assert.equal(workMatches(work, { ...saved, checklist: {} }), false)
  assert.equal(workMatches(undefined, saved), true)
})

/** 无参数和返回值。排序和已解除历史可以不同，服务端遗漏依赖、等待或阻塞标记时必须保留原草稿。 */
test('任务回执按当前有效边和两个独立标记核对', () => {
  const edit = { task_ids: ['b', 'a'], blocked: true, waiting: false }
  const saved = { dependencies: { a: 3, b: 1, removed: 2 }, blocked: true }
  assert.equal(workMatches(undefined, saved, edit), true)
  assert.equal(workMatches(undefined, { ...saved, waiting: true }, edit), false)
  assert.equal(workMatches(undefined, { ...saved, blocked: false }, edit), false)
  assert.equal(workMatches(undefined, { ...saved, dependencies: { a: 3, b: 2 } }, edit), false)
  assert.equal(workMatches(undefined, undefined, edit), false)
})
