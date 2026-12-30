/** 只使用项目自己的计划投影，覆盖选定范围、重复和取消，避免浏览器状态影响算例。 */
import assert from 'node:assert/strict'
import test from 'node:test'
import { effectiveTasks, planProgress, progressPercent } from '../src/progressMetrics.ts'

/** 接收 id、milestone_id（字符串标识）、estimate（点数）、status（工作状态）及 parent_task_id（父项），返回任务投影，无异常。 */
function item(id, milestone_id, estimate, status = 'todo', parent_task_id = '') {
  return { id, milestone_id, project_id: 'p', status, work: { estimate, parent_task_id, checklist: { x: { done: true } } } }
}

/** 无参数、无返回值。件数或点数重复计入父项、检查项和取消项，或自动验收时断言失败。 */
test('两个子任务完成一项，估算完成 2/8，交付仍未验收', () => {
  const parent = item('a', 'm', 30)
  const first = item('b', 'm', 2, 'done', 'a')
  const second = item('c', 'm', 6, 'doing', 'a')
  const cancelled = { ...item('d', 'm', 4, 'done', 'a'), end_reason: 'cancelled' }
  const result = planProgress([parent, first, second, first, cancelled], [{ id: 'm', project_id: 'p', done: false }])
  assert.deepEqual([result.done, result.total, result.donePoints, result.points, result.delivered], [1, 2, 2, 8, 0])
  assert.equal(progressPercent(result.weighted, result.weights), '50%')
  assert.equal(progressPercent(result.donePoints, result.points), '25%')
  assert.deepEqual(effectiveTasks([parent, cancelled]), [parent])
  assert.deepEqual(effectiveTasks([second]), [second])
})

/** 无参数、无返回值。未归属项、空目标、零权重或未估算项污染分母，或提前舍入时断言失败。 */
test('分组前跨目标去重，空目标仍独立验收，零权重只展示', () => {
  const rows = [item('a', 'x', 8), item('b', 'y', 3, 'done', 'a'), item('c', 'x', 0), item('d', 'x', 1, 'done'),
    item('e', '', 0), item('f', 'zero', 0), item('g', 'missing', 2)]
  const goals = [{ id: 'x', weight: 3 }, { id: 'y' }, { id: 'zero', title: '仅展示', weight: 0 },
    { id: 'empty', title: '线下验收', done: true, weight: 20 }].map(goal => ({ ...goal, project_id: 'p' }))
  const p = planProgress(rows, goals)
  assert.deepEqual([p.total, p.done, p.estimated, p.points, p.unassigned], [6, 2, 3, 6, 2])
  assert.deepEqual([p.delivered, p.weights, p.weighted], [1, 4, 2.5])
  assert.equal(progressPercent(p.weighted, p.weights), '62.5%')
  assert.deepEqual(p.empty, ['线下验收'])
  assert.deepEqual(p.excluded, ['仅展示'])
})

/** 无参数、无返回值。无估算、无有效权重或无任务时展示虚假百分比，或父引用失效导致项目消失时失败。 */
test('空分母与无效父级不制造进度', () => {
  const rows = [item('a', 'm', 0, 'done', 'b'), item('b', 'm', 0, 'doing', 'a')]
  const p = planProgress(rows, [{ id: 'm', project_id: 'p', weight: 0, done: true }])
  assert.equal(p.total, 2)
  assert.equal(progressPercent(p.donePoints, p.points), null)
  assert.equal(progressPercent(p.weighted, p.weights), null)
  assert.equal(progressPercent(0, 0), null)
  assert.equal(progressPercent(9999, 10000), '>99.9%')
})
