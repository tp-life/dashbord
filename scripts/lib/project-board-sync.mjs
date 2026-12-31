/** Q18 三端看板联验。通过项目公开接口提交与卡片拖动相同的定位意图。
 * 列与任务分别走 projects 同步，所有测试数据均位于一次性的独立工作台，报告只记录计数。 */
import assert from 'node:assert/strict'
import { randomUUID } from 'node:crypto'
import { sleep, startChrome } from './e2e-harness.mjs'
import { openBoard } from './project-board-browser.mjs'
import { request } from './project-sampling.mjs'

const hub = '/api/projects-hub/'

/** 接收 api（工作台请求函数）和 sample（项目、路径与两张卡片的身份对象），返回同一快照中的列和任务。
 * 两张卡片刻意同名。缺少原标识、重复创建、错用编号或跨项目关联时立即停止。 */
async function snapshot(api, sample) {
  const { columns, tasks } = await request(api, 'GET', sample.path + 'plan')
  const first = tasks.find(row => row.id === sample.first.id)
  const second = tasks.find(row => row.id === sample.second.id)
  assert.ok(tasks.length === 2 && first && second && first.id !== second.id &&
    first.number === sample.first.number && second.number === sample.second.number &&
    first.project_id === sample.project && second.project_id === sample.project, '看板任务身份发生变化')
  return { columns, first, second }
}

/** 接收 task（拖动开始时的任务对象）、to（兼容状态字符串）和 column（目标列标识字符串）。
 * 返回追加到目标列尾部的请求体，不发起写入，无异常。保留原版本以便模拟迟到的拖动。 */
function position(task, to, column) {
  return { id: task.id, updated_at: task.updated_at, from: task.status, from_column: task.column_id, to, to_column: column }
}

/** 接收 api（工作台请求函数）、path（列接口路径）、cmd（目标布局与迁移映射）和 counts（按列标识统计的预期迁移数）。
 * 返回绑定当前预览的确认命令，预览已写入、漏卡或额外迁移均中止。 */
async function preview(api, path, cmd, counts) {
  const row = await request(api, 'POST', path, cmd)
  assert.ok(!row.saved && row.token, '调整列未生成独立预览')
  assert.deepEqual(row.counts, counts)
  return { ...cmd, confirm: row.token }
}

/** 接收 key（要移动的任务键字符串）与 after（布尔值，是否放至另一张卡之后）。
 * 在浏览器中返回原生拖动的两个坐标。已删除的列仍存在、卡片未正确回退或位置被遮挡时抛错。 */
function measure(key, after) {
  const lane = document.querySelector('[data-board-lane="doing"]')
  const cards = lane?.querySelectorAll('[data-board-index] [draggable="true"]')
  if (document.querySelector('[data-board-lane="inspection"]') || cards?.length !== 2) throw new Error('移除列后应有两张进行中卡片')
  const source = cards[after ? 0 : 1]
  const anchor = cards[after ? 1 : 0]
  if (source.querySelector('[data-task-return]')?.dataset.taskReturn !== key) throw new Error('同名任务的显示顺序错误')
  /** 接收 card（卡片元素）和 ratio（高度比例），返回可见卡片内部的鼠标坐标，命中其他元素时中止。 */
  function point(card, ratio) {
    const box = card.getBoundingClientRect()
    const x = Math.round(box.left + 7)
    const y = Math.round(box.top + box.height * ratio)
    if (!card.contains(document.elementFromPoint(x, y))) throw new Error('拖动位置被遮挡')
    return { x, y }
  }
  return { start: point(source, 0.45), end: point(anchor, after ? 0.8 : 0.2) }
}

/** 接收 scenario（乙端地址、临时目录与进程集合）、sample（项目与任务身份）及 after（是否移至末尾）。
 * 返回页面异常计数。找不到看板、拖动未确认或页面异常均失败，确保只在本轮隔离浏览器中操作。 */
async function dragFallback({ peer, root, children }, sample, after) {
  const browser = await startChrome(process.env.CHROME || 'google-chrome-stable', root, children)
  try {
    const tab = await browser.tab(peer + '/#projects/' + encodeURIComponent(sample.project), { isolated: true, wait: 0 })
    try {
      assert.equal(await tab.until('(' + openBoard.toString() + ')(' + JSON.stringify(sample.project) + ')', 20000), true)
      // 入场动画会平移卡片，等布局稳定后才按鼠标坐标操作。使用稳定键区分两张同名卡片。
      await sleep(400)
      const key = JSON.stringify(JSON.stringify([sample.project, sample.second.id]))
      const points = await tab.eval('(' + measure.toString() + ')(' + key + ',' + after + ')')
      await tab.dragCard(points.start, points.end)
      const selector = '[data-task-board][aria-busy="false"] [data-board-column="doing"][data-board-index="' + Number(after) + '"] [data-task-return]'
      assert.equal(await tab.until('document.querySelector(' + JSON.stringify(selector) + ')?.dataset.taskReturn === ' + key, 10000),
        true, '回退列中的拖动未得到确认')
      assert.equal(browser.errors.length, 0, '看板页面出现异常')
      return browser.errors.length
    } finally {
      await tab.close()
    }
  } finally {
    browser.close()
  }
}

/** 接收 a、b、c（三台工作台请求函数）、sample（任务身份对象）、columns（当前列数组）和 tools（同步、冲突查询和浏览器参数）。
 * 返回布局决议字段数与页面错误数。并发删列与改名必须保留双方候选，拒绝过期的精确定位，同时允许从实际显示列继续拖动。 */
async function chooseLayout(a, b, c, sample, columns, { run, conflicts, scenario }) {
  const layout = sample.path + 'plan/columns'
  const move = sample.path + 'tasks/position'
  const removed = columns.filter(col => col.id !== 'inspection')
  const renamed = columns.map(col => col.id === 'inspection' ? { ...col, name: '再次核验' } : col)
  const deletion = await preview(a, layout, {
    expected: columns, columns: removed, mapping: { inspection: 'doing' },
  }, { inspection: 1 })
  assert.ok((await request(a, 'POST', layout, deletion)).saved)
  assert.equal((await run(a, 'layout-remove')).pushed, 2)

  // 乙仍在原布局上改名，再把第二张卡拖入该列。甲的移除预览没有见过这张卡，
  // 因此它的原标识要保留，不能伪造第二次迁列或反过来撤销甲已确认的第一张卡迁移。
  const rename = await preview(b, layout, { expected: columns, columns: renamed }, {})
  assert.ok((await request(b, 'POST', layout, rename)).saved)
  const source = (await snapshot(b, sample)).second
  assert.equal((await request(b, 'POST', move, position(source, 'doing', 'inspection'))).changed, 1)
  const stale = position((await snapshot(b, sample)).second, 'todo', 'ready')
  await run(b, 'layout-dispute', 1)
  const items = await conflicts(b)
  assert.ok(items.length === 1 && items[0].kind === 'project', '改名与删列未生成唯一项目冲突')
  const path = hub + 'field-conflicts/' + encodeURIComponent(items[0].id)
  const review = await request(b, 'GET', path)
  const row = review.rows[0]
  assert.ok(review.token && review.rows.length === 1 && row.key === 'columns', '布局冲突包含无关字段')
  assert.deepEqual(row.local.columns, renamed)
  assert.deepEqual(row.remote.columns, removed)
  const body = { token: review.token, choices: { columns: { source: 'remote' } } }
  const saved = await request(b, 'POST', path, body)
  assert.ok(saved.ok && saved.id === review.id && !saved.warning, '删列决议未登记')
  assert.equal((await b('POST', path, body)).status, 409)
  assert.equal((await b('POST', move, stale)).status, 409)
  await run(b, 'layout-choice')
  await run(a, 'layout-confirm')
  await run(c, 'layout-replay')
  for (const api of [a, b, c]) {
    const board = await snapshot(api, sample)
    assert.deepEqual(board.columns, removed)
    assert.ok(board.first.column_id === 'doing' && board.second.column_id === 'inspection' &&
      board.first.status === 'doing' && board.second.status === 'doing', '列冲突改写了任务引用或工作流')
  }

  // 乙在实际显示的进行中列通过锚点排序。两列合并后位置可能相同，按编号决定当前先后再反向拖动。
  const { first, second } = await snapshot(b, sample)
  assert.equal((await b('POST', move, position(first, 'doing', 'inspection'))).status, 409)
  const after = (second.sort_order - first.sort_order || second.number - first.number) < 0
  const pageErrors = await dragFallback(scenario, sample, after)
  await run(b, 'layout-sort')
  await run(a, 'layout-sort-a')
  await run(c, 'layout-sort-c')
  for (const api of [a, b, c]) {
    const board = await snapshot(api, sample)
    assert.deepEqual(board.columns, removed)
    assert.ok(board.first.column_id === 'doing' && board.second.column_id === 'doing' &&
      board.first.status === 'doing' && board.second.status === 'doing' &&
      (after ? board.second.sort_order > board.first.sort_order : board.second.sort_order < board.first.sort_order),
      '按显示列排序后卡片或位置不同步')
  }
  return { layoutChoices: review.rows.length, pageErrors }
}

/** 接收 api（工作台请求函数）、conflicts（读取项目冲突的函数）和 done（原地完成时的卡片对象）。
 * 仅选择人工完成这一侧的完整工作流。无返回值，误合并、丢失重开依据或重复提交成功均中止。 */
async function chooseCompletion(api, conflicts, done) {
  const items = await conflicts(api)
  assert.ok(items.length === 1 && items[0].kind === 'task', '没有唯一的迁列和完成竞争记录')
  const path = hub + 'field-conflicts/' + encodeURIComponent(items[0].id)
  const review = await request(api, 'GET', path)
  const row = review.rows[0]
  assert.ok(review.token && review.rows.length === 1 && row.key === 'workflow' &&
    row.local?.status === 'done' && row.local.column_id === 'done' && row.local.done_at === done.done_at &&
    row.local.return_column_id === 'verify' && row.local.return_semantic === 'verify' &&
    row.remote?.status === 'doing' && row.remote.column_id === 'doing' && !row.remote.done_at, '工作流冲突候选不完整')
  const body = { token: review.token, choices: { workflow: { source: 'local' } } }
  const result = await request(api, 'POST', path, body)
  assert.ok(result.ok && !result.warning && result.id === review.id, '工作流决议未登记')
  assert.equal((await api('POST', path, body)).status, 409)
  assert.equal((await conflicts(api)).length, 0)
}

/** 接收 a、b（两台独立工作台的请求函数）与 tools（手动同步、冷启动、普通编辑、冲突查询函数及浏览器配置）。
 * 返回设备数和迁移计数。双端离线修改互相覆盖、冷端重放不一致或收敛后仍有写入时抛错。 */
export async function exerciseBoardSync(a, b, { run, cold, edit, conflicts, scenario }) {
  const project = await request(a, 'POST', hub + 'empty', { name: '看板联验', operation_id: randomUUID() })
  const path = hub + encodeURIComponent(project.id) + '/'
  const layout = path + 'plan/columns'
  const move = path + 'tasks/position'
  const input = { title: '同名任务', status: 'doing', remind_minutes: -1 }
  const first = await request(a, 'POST', path + 'tasks', { ...input, operation_id: randomUUID() })
  const second = await request(a, 'POST', path + 'tasks', { ...input, operation_id: randomUUID() })
  const sample = { project: project.id, path, first, second }
  assert.equal((await run(a, 'columns-seed')).pushed, 3)
  assert.equal((await run(b, 'columns-import')).pulled, 3)

  // 甲在旧布局中移动，乙离线更名、换位并增加同语义列。重放应按稳定标识找到原目标。
  const initial = await snapshot(b, sample)
  assert.deepEqual(initial.columns.map(col => col.id), ['todo', 'ready', 'doing', 'verify', 'done'])
  const [todo, ready, doing, verify, done] = initial.columns
  const alternate = { id: 'inspection', name: '核验', semantic: 'verify' }
  const renamed = [todo, ready, { ...verify, name: '复核' }, doing, alternate, done]
  const rename = await preview(b, layout, { expected: initial.columns, columns: renamed }, {})
  assert.equal((await request(a, 'POST', move, position(first, 'doing', 'verify'))).changed, 1)
  assert.ok((await request(b, 'POST', layout, rename)).saved)
  assert.equal((await run(b, 'columns-rename')).pushed, 1)
  assert.equal((await run(a, 'columns-drag')).pushed, 1)
  await run(b, 'columns-locate')
  for (const api of [a, b]) {
    const board = await snapshot(api, sample)
    assert.deepEqual(board.columns, renamed)
    assert.ok(board.first.column_id === 'verify' && board.second.column_id === 'doing', '改名后卡片落入错误列')
  }

  // 预览之后另一端又移入一张卡片。原确认必须无副作用地失败，二次预览覆盖两张卡。
  const columns = [todo, ready, doing, alternate, done]
  const remove = { expected: renamed, columns, mapping: { verify: 'doing' } }
  const stale = await preview(b, layout, remove, { verify: 1 })
  const other = (await snapshot(a, sample)).second
  assert.equal((await request(a, 'POST', move, position(other, 'doing', 'verify'))).changed, 1)
  await run(a, 'columns-arrival')
  await run(b, 'columns-invalidate')
  assert.equal((await b('POST', layout, stale)).status, 409)
  const fresh = await preview(b, layout, remove, { verify: 2 })
  const prior = await snapshot(a, sample)
  const late = position(prior.second, 'done', 'done')
  const transfer = await request(b, 'POST', layout, fresh)
  assert.ok(transfer.saved && transfer.counts.verify === 2, '删列未迁移两张卡片')
  assert.equal((await run(b, 'columns-transfer')).pushed, 3)

  // 甲尚未拉取迁列，在原列完成首卡。只为首卡产生冲突，次卡的迁移仍然生效。
  assert.equal((await request(a, 'POST', move, position(prior.first, 'done', 'done'))).changed, 1)
  const completed = (await snapshot(a, sample)).first
  assert.ok(completed.done_at && completed.return_column_id === 'verify', '完成时遗漏原列')
  await run(a, 'columns-dispute', 1)
  assert.equal((await a('POST', move, late)).status, 409)
  await chooseCompletion(a, conflicts, completed)
  await run(a, 'columns-choice')
  await run(b, 'columns-chosen')
  const c = await cold()
  assert.equal((await run(c, 'columns-replay')).pushed, 0)
  const peers = [[a, 'a'], [b, 'b'], [c, 'c']]
  for (const [api] of peers) {
    const board = await snapshot(api, sample)
    assert.deepEqual(board.columns, columns)
    assert.ok(board.first.status === 'done' && board.first.column_id === 'done' && board.first.done_at === completed.done_at &&
      board.first.return_column_id === 'verify' && board.first.return_semantic === 'verify' &&
      board.second.status === 'doing' && board.second.column_id === 'doing' && !board.second.done_at, '决议或迁列重放不符')
  }

  // 原工作列已消失。第三端只改状态，要求按上次语义找回替代列，不能按同一兼容状态回默认列。
  const reopened = await edit(c, (await snapshot(c, sample)).first, { status: 'doing' })
  assert.equal(reopened.column_id, alternate.id)
  assert.equal((await run(c, 'columns-reopen')).pushed, 1)
  await run(a, 'columns-return-a')
  await run(b, 'columns-return-b')
  for (const [api] of peers) {
    const board = await snapshot(api, sample)
    assert.deepEqual(board.columns, columns)
    assert.ok(board.first.column_id === alternate.id && board.first.status === 'doing' && !board.first.done_at &&
      !board.first.return_column_id && !board.first.return_semantic && board.second.column_id === 'doing' &&
      board.second.status === 'doing' && !board.second.done_at, '重开后两卡归属不符')
  }
  const layoutResult = await chooseLayout(a, b, c, sample, columns, { run, conflicts, scenario })
  for (const [api, id] of peers) {
    assert.equal((await conflicts(api)).length, 0)
    const idle = await run(api, 'columns-idle-' + id)
    assert.ok(!idle.pushed && !idle.pulled && !idle.puts && !idle.bytes, '看板收敛后仍在收发')
  }
  return { devices: peers.length, transferred: transfer.counts.verify, workflowChoices: 1, ...layoutResult, idleUploadBytes: 0 }
}
