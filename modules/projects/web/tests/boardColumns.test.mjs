/** 使用协议样本核对列顺序、失效引用、工作流状态和拖动请求，不依赖页面环境。 */
import test from 'node:test'
import assert from 'node:assert/strict'
import { boardRows, columnStatus, legacyColumns, reopenColumn, visibleColumn } from '../src/boardColumns.ts'
import { boardGap, moveOptions, positionForDrop, projectMove } from '../src/taskPosition.ts'

/** 无参数和返回值。旧状态卡片与同状态不同列必须分开展示，具体列移动不能被旧状态的相等判断吞掉。 */
test('列显示与兼容状态独立', () => {
  const ready = { id: 'ready', name: '本周', semantic: 'ready' }
  const layout = [ready, ...legacyColumns]
  const a = { id: 'a', status: 'todo', number: 1, sort_order: 10 }
  const b = { ...a, id: 'b', number: 2, column_id: 'ready' }
  const rows = boardRows(layout, [b, a])
  assert.deepEqual(rows.todo, [a])
  assert.deepEqual(rows.ready, [b])
  assert.equal(visibleColumn(legacyColumns, b).id, 'todo')
  assert.equal(reopenColumn(layout, { return_column_id: 'old', return_semantic: 'ready' }).id, 'ready')
  const request = positionForDrop(a, columnStatus(ready), rows.ready, 0, { from_column: 'todo', to_column: 'ready' })
  assert.equal(request.to, 'todo')
  assert.equal(request.to_column, 'ready')
  assert.equal(request.anchor_id, 'b')
})

/** 无参数或返回值。只有一个工作列时保留历史状态，完成任务不能混入工作列。 */
test('合并工作列仍可定位旧任务', () => {
  const short = [legacyColumns[0], legacyColumns[2]]
  const old = { id: 'old', column_id: 'doing', status: 'doing', number: 3, sort_order: 2 }
  const done = { ...old, id: 'done', status: 'done' }
  const rows = boardRows(short, [done, old])
  assert.deepEqual(rows.todo, [old])
  assert.deepEqual(rows.done, [done])
  assert.equal(old.status, 'doing')
})

/** 接收 number（样本序号），返回不可变任务快照。固定相同标题以验证位置匹配仅依赖标识和版本，无异常。 */
function card(number) {
  return Object.freeze({
    id: 'task-' + number, project_id: 'p', updated_at: 'v' + number, number, title: '同名任务',
    sort_order: number * 10, column_id: 'todo', status: 'todo',
  })
}

/** 无参数或返回值。遍历小列全部间隙，用直接剪切插入作为参照，向下偏移、末尾或原地判断错误时断言失败。 */
test('同列的相对锚点和临时位置与直接移动一致', () => {
  const todo = Object.freeze([1, 2, 3, 4, 5].map(card))
  const columns = Object.freeze({ todo })
  const route = { from_column: 'todo', to_column: 'todo' }
  for (const [index, task] of todo.entries()) {
    for (let gap = 0; gap <= todo.length; gap++) {
      const request = positionForDrop(task, 'todo', todo, gap, route)
      if (gap === index || gap === index + 1) {
        assert.equal(request, null)
        continue
      }
      const expected = todo.slice()
      expected.splice(index, 1)
      expected.splice(gap > index ? gap - 1 : gap, 0, task)
      assert.deepEqual(projectMove(columns, 'p', request).rows.todo, expected)
    }
  }
  assert.equal(positionForDrop(todo[0], 'todo', todo, NaN, route), null)
})

/** 无参数和返回值。万卡位置搜索不可截断实际移动顺序，临时排序不应更改状态、旧快照或无关列，违反时断言失败。 */
test('万卡列可通过精确编号定位末段，并保留原任务和未参与的列', () => {
  const todo = Object.freeze(Array.from({ length: 10000 }, (_, i) => card(i + 1)))
  const ready = Object.freeze([card(10001)])
  const base = Object.freeze({ ready, todo, done: [] })
  const first = moveOptions(todo, todo[0].id, '同名')
  assert.equal(first.options.length, 100)
  assert.equal(first.options[0], todo[1])
  assert.equal(first.truncated, true)
  assert.deepEqual(moveOptions(todo, todo[0].id, '#1').options, [])
  assert.deepEqual(moveOptions(todo, ready[0].id, ' #10000 '), { options: [todo[9999]], truncated: false })
  const request = positionForDrop(ready[0], 'todo', todo, 9999, { from_column: 'ready', to_column: 'todo' })
  const view = projectMove(base, 'p', request)
  assert.equal(view.base, base)
  assert.equal(view.rows.done, base.done)
  assert.deepEqual(view.rows.ready, [])
  assert.equal(view.rows.todo[9999], ready[0])
  assert.equal(view.rows.todo[10000], todo[9999])
  const end = positionForDrop(todo[0], 'done', [], 0, { from_column: 'todo', to_column: 'done' })
  const pending = projectMove(base, 'p', end)
  assert.equal(pending.rows.done[0], todo[0])
  assert.equal(pending.rows.done[0].status, 'todo')
  assert.equal(base.done.length, 0)
})

/** 无参数与返回值。模拟移动菜单打开后的同步合入。失效锚点、版本冲突、错误项目或空目标变化被采纳时断言失败。 */
test('跨列预览拒绝失效任务和不再成立的可见间隙', () => {
  const task = card(1)
  const anchor = card(2)
  const route = { from_column: 'todo', to_column: 'ready' }
  const base = { todo: [task], ready: [anchor] }
  const request = positionForDrop(task, 'todo', base.ready, 1, route)
  assert.deepEqual(projectMove(base, 'p', request).rows.ready, [anchor, task])
  for (const patch of [
    { ready: [] }, { ready: [task, anchor] }, { ready: [{ ...anchor, updated_at: 'new' }] },
    { ready: [{ ...anchor, project_id: 'other' }] }, { todo: [] }, { todo: [{ ...task, updated_at: 'new' }] },
  ]) assert.equal(projectMove({ ...base, ...patch }, 'p', request), undefined)
  assert.equal(projectMove(base, 'other', request), undefined)
  assert.equal(projectMove(base, 'p', { ...request, to_column: 'constructor' }), undefined)
  assert.equal(projectMove(base, 'p', positionForDrop(task, 'todo', [], 0, route)), undefined)
})

/** 无参数及返回值。模拟滚动前后的矩形，防止同一视口坐标落到虚拟占位或侧边时仍按旧卡片移动。 */
test('拖动按当前矩形命中，列边必须有明确标识', () => {
  const point = { clientX: 110, clientY: 150 }
  const rect = { left: 100, right: 300, top: 100, bottom: 200 }
  const row = { boardIndex: '23' }
  assert.deepEqual(boardGap(point, rect, row, 10000), { gap: 24, side: 'after' })
  assert.deepEqual(boardGap({ ...point, clientY: 149.5 }, rect, row, 10000), { gap: 23, side: 'before' })
  assert.deepEqual(boardGap(point, rect, { boardEdge: 'head' }, 10000), { gap: 0, side: 'after' })
  assert.deepEqual(boardGap(point, rect, { boardEdge: 'tail' }, 10000), { gap: 10000, side: 'before' })
  for (const zone of [{}, { boardIndex: '' }, { boardIndex: '10000' }, { boardEdge: 'side' }]) {
    assert.equal(boardGap(point, rect, zone, 10000), undefined)
  }
  assert.equal(boardGap(point, { ...rect, top: 50, bottom: 150 }, row, 10000), undefined)
  assert.equal(boardGap({ ...point, clientX: 300 }, rect, row, 10000), undefined)
})
