/** 项目看板交互回归。内存替身仅接收模拟任务，不调用模型、宿主和网络。 */
import assert from 'node:assert/strict'
import test from 'node:test'
import { changeSession, taskKey, taskReturnKey } from '../src/taskSessions.ts'
import { acceptCandidates, candidate } from '../src/taskRequests.ts'
import { availableTabs, detailAreas, readVisits, recordVisit, referenceTab } from '../src/projectVisits.ts'
import { verifyTimelineReceipt } from '../src/timelineReceipt.ts'
import { verifyDeliveryPreview, verifyDeliveryReceipt } from '../src/deliveryReceipt.ts'
import { positionForDrop } from '../src/taskPosition.ts'

/** 接收 id（string）并返回独立模拟任务，版本用于核对锚点，无异常。 */
function task(id) {
  return { id, project_id: 'p', status: 'todo', updated_at: 'version-' + id }
}

/** 无参数与返回值。同号项目串用、错误列、缺少验收及提交与分支不符时仍提示成功则断言失败。 */
test('交付预览和回执必须对应选中的任务、仓库、动作和提交', () => {
  const row = { ...task('one'), number: 1, work: { acceptance: '已复核' } }
  const sha = 'a'.repeat(40)
  const proof = {
    task_id: row.id, number: 1, project_id: row.project_id, task_version: row.updated_at, project_version: 'p1',
    workspace_version: 'b'.repeat(64), sha, head: 'c'.repeat(40), choice: { intent: 'closes', branch: 'main' },
    column: { id: 'complete', name: '完成', semantic: 'done' },
  }
  verifyDeliveryPreview(row, sha, proof)
  for (const change of [{ number: 2 }, { project_id: 'clone' }, { workspace_version: '' }, { head: 'short' },
    { column: { ...proof.column, semantic: 'verify' } }]) {
    assert.throws(() => verifyDeliveryPreview(row, sha, { ...proof, ...change }), /交付依据/)
  }
  assert.throws(() => verifyDeliveryPreview({ ...row, work: {} }, sha, proof), /交付依据/)
  const saved = { ...row, status: 'done', column_id: 'complete', closed_by_commit: sha, work: { deliveries: { [sha]: proof.choice } } }
  verifyDeliveryReceipt(proof, saved)
  for (const change of [{ project_id: 'clone' }, { number: 2 }, { status: 'doing' }, { closed_by_commit: proof.head },
    { work: { deliveries: { [sha]: { ...proof.choice, branch: 'topic' } } } }]) {
    assert.throws(() => verifyDeliveryReceipt(proof, { ...saved, ...change }), /交付回执/)
  }
  // 待验证允许尚未填写验收结果，但不能带出任何关闭依据。
  const fix = { ...proof, choice: { intent: 'fixes', branch: 'main' }, column: { id: 'qa', name: '待验证', semantic: 'verify' } }
  const waiting = { ...row, status: 'doing', column_id: 'qa', work: { deliveries: { [sha]: fix.choice } } }
  verifyDeliveryPreview({ ...row, work: {} }, sha, fix)
  verifyDeliveryReceipt(fix, waiting)
  assert.throws(() => verifyDeliveryReceipt(fix, { ...waiting, closed_by_commit: sha }), /交付回执/)
})

/** 无参数与返回值。取消切换改变原窗口、草稿实例被复用或迟到回执关闭其他窗口时断言失败。 */
test('提醒切换允许取消、保留和恢复，迟到回执只移除对应会话', () => {
  const a = { projectId: 'p', revision: 'first', task: task('a') }
  const b = { projectId: 'p', revision: 'second', task: task('b') }
  const requested = changeSession({ current: a, kept: [] }, { type: 'open', target: b })
  assert.equal(requested.current, a)
  assert.equal(changeSession(requested, { type: 'cancel' }).current, a)
  const switched = changeSession(requested, { type: 'keep', source: a })
  assert.equal(switched.current, b)
  assert.equal(switched.kept[0], a)
  const resume = changeSession(switched, { type: 'open', target: { projectId: 'p', revision: 'again', task: task('a') } })
  assert.equal(changeSession(resume, { type: 'close', source: b }).current, a)
  const late = changeSession(switched, { type: 'close', source: a })
  assert.equal(late.current, b)
  assert.deepEqual(late.kept, [])
  const reopened = { projectId: 'p', revision: 'reopen', task: task('a') }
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

/** 无参数与返回值。验证真实访问顺序、计划项保留与损坏历史隔离，任何命令被保留为可恢复目标时断言失败。 */
test('最近访问只恢复真实页签与计划项，切换页签不丢任务', () => {
  const rows = readVisits(JSON.stringify([
    { id: 'a', tab: 'plan', ref: 'task:t1', at: 4 },
    { id: 'a', tab: 'scripts', ref: 'task:old', at: 3 },
    { id: 'b', tab: 'scripts', ref: 'script:deploy', at: 2 },
    { id: 'c', tab: 'unknown', at: 1 },
  ]))
  assert.deepEqual(rows.map(row => row.id), ['a', 'b'])
  assert.equal(rows[1].ref, undefined)
  const next = recordVisit(rows, { id: 'b', tab: 'plan', ref: 'milestone:m1', at: 5 })
  const last = recordVisit(next, { id: 'a', tab: 'changes', at: 6 })
  assert.deepEqual(last.map(row => row.ref), ['task:t1', 'milestone:m1'])
  assert.equal(last[0].tab, 'changes')
  assert.deepEqual(readVisits('broken'), [])
})

/** 无参数与返回值。空项目无部署仍可做计划，远端引用不显示工作树，伪造的页签回到计划，否则断言失败。 */
test('空项目和仅远端仓库按当前能力限制历史位置', () => {
  const empty = { git: false, platform: false, deploy: false, services: false }
  assert.deepEqual(availableTabs(empty), ['overview', 'plan', 'scripts', 'release', 'resources', 'settings'])
  const remote = availableTabs({ ...empty, platform: true })
  assert.ok(remote.includes('collab'))
  assert.ok(!remote.includes('changes'))
  assert.equal(referenceTab('tab:deploy:run'), 'plan')
  assert.equal(referenceTab('task:t1'), 'plan')
  assert.equal(referenceTab('tab:changes'), 'changes')
})

/** 无参数与返回值。验证八区顺序、旧书签、模块撤回与非 Git 能力，任何隐藏页签重现时断言失败。 */
test('完整项目显示八个区域，撤销部署后保留代码和版本入口', () => {
  const all = { git: true, platform: true, deploy: true, services: true }
  const areas = detailAreas(availableTabs(all))
  assert.deepEqual(areas.map(area => area.label), ['概览', '计划', '代码', '协作', '运行', '发布', '资料', '设置'])
  assert.deepEqual(areas[2].items.map(item => item.value), ['changes', 'commits', 'branches'])
  assert.deepEqual(areas[5].items.map(item => item.value), ['release', 'ci', 'deploy'])
  assert.equal(referenceTab('release'), 'release')
  assert.equal(referenceTab('deploy:instance'), 'deploy')
  assert.equal(referenceTab('run:2026'), 'ci')
  assert.equal(referenceTab('script:build'), 'scripts')
  const withoutDeploy = availableTabs({ ...all, deploy: false })
  assert.ok(withoutDeploy.includes('release') && !withoutDeploy.includes('deploy'))
  const plain = availableTabs({ ...all, platform: false, git: false })
  assert.ok(plain.includes('services') && !plain.includes('changes') && plain.includes('release'))
})

/** 无参数和返回值。跨项目同号任务混用草稿、重开时改变原始基线或撤权后恢复旧会话均导致断言失败。 */
test('跨项目抽屉按归属和草稿实例隔离，恢复后仍以原版本提交', () => {
  const a = { projectId: 'p', revision: 'a', task: task('same') }
  const b = { projectId: 'q', revision: 'b', task: { ...task('same'), project_id: 'q' } }
  const pending = changeSession({ current: a, kept: [] }, { type: 'open', target: b })
  assert.equal(pending.pending, b)
  const active = changeSession(pending, { type: 'keep', source: a })
  assert.equal(active.current, b)
  assert.equal(changeSession(active, { type: 'keep', source: a }), active)
  const next = { ...a, revision: 'new', task: { ...a.task, updated_at: 'changed' } }
  const returning = changeSession(active, { type: 'open', target: next })
  assert.equal(returning.pending, a)
  const resumed = changeSession(returning, { type: 'close', source: b })
  assert.equal(resumed.current, a)
  assert.equal(resumed.current.task.updated_at, 'version-same')
  const reset = changeSession(returning, { type: 'reset' })
  assert.deepEqual(reset, { kept: [] })
  assert.equal(changeSession(reset, { type: 'close', source: b }), reset)
})

/** 无参数、无返回值。仅保留当前表单不应要求存在切换目标，也不能清除其他项目的新建输入。 */
test('关闭时可以只保留草稿，另一个项目的新建输入独立', () => {
  const a = { projectId: 'p', revision: 'first', initial: { title: '未提交' } }
  const b = { ...a, projectId: 'q', revision: 'other' }
  const kept = changeSession({ current: a, kept: [] }, { type: 'keep', source: a })
  assert.equal(kept.current, undefined)
  const other = changeSession(kept, { type: 'open', target: b })
  assert.equal(other.current, b)
  assert.deepEqual(other.kept, [a])
})

/** 无参数和返回值。删除后的定位只能落在原可见范围内，等距时优先下一项，不能误选刷新后插入的同号任务。 */
test('抽屉关闭后按显示顺序恢复焦点，连续删除时寻找仍可见的邻居', () => {
  const order = ['a', 'b', 'c', 'd'].map(id => taskKey(task(id)))
  const inserted = taskKey({ ...task('b'), project_id: 'other' })
  assert.equal(taskReturnKey(order, 1, new Set(order)), order[1])
  assert.equal(taskReturnKey(order, 1, new Set([inserted, order[0], order[2]])), order[2])
  assert.equal(taskReturnKey(order, 1, new Set([order[0], order[3]])), order[0])
  assert.equal(taskReturnKey(order, 1, new Set([order[3]])), order[3])
  assert.equal(taskReturnKey(order, 1, new Set([inserted])), undefined)
  assert.equal(taskReturnKey(order, -1, new Set(order)), undefined)
})

/** 无参数和返回值。清空扩大范围、批准时替换顺延日期、重复任务或已关闭任务被接受时断言失败。 */
test('甘特图批准只能使用已展示的完整改期清单', () => {
  const before = { start: '2027-01-01', end: '2027-01-02' }
  const after = { start: '2027-01-03', end: '2027-01-04' }
  const rows = new Map([['a', { closed: false, span: null }], ['b', { closed: false, span: before }]])
  const first = { id: 'a', before: null, after: before }
  const next = { id: 'b', before, after }
  const proposal = { token: 'v1', changes: [first, next] }
  verifyTimelineReceipt(proposal, rows, 'a', before, true)
  verifyTimelineReceipt(structuredClone(proposal), rows, 'a', before, true, proposal)
  assert.throws(() => verifyTimelineReceipt(proposal, rows, 'a', before, false))
  assert.throws(() => verifyTimelineReceipt({ token: 'v1', changes: [first, first] }, rows, 'a', before, true))
  assert.throws(() => verifyTimelineReceipt({ token: '', changes: [first] }, rows, 'a', before, false))
  assert.throws(() => verifyTimelineReceipt({ token: 'v1', changes: [first, { ...next, after: before }] }, rows, 'a', before, true, proposal))
  const clear = { token: 'v2', changes: [{ id: 'b', before, after: null }] }
  verifyTimelineReceipt(clear, rows, 'b', null, false)
  assert.throws(() => verifyTimelineReceipt({ ...clear, changes: [...clear.changes, first] }, rows, 'b', null, true))
  rows.get('b').closed = true
  assert.throws(() => verifyTimelineReceipt(proposal, rows, 'a', before, true))
})
