/** 本机草稿只操作内存存储和浏览器标准加密接口，不依赖项目页面、真实用户或网络。 */
import assert from 'node:assert/strict'
import test from 'node:test'
import {
  confirmedIteration, confirmedRequirement, confirmedMilestone, confirmedPosition, confirmedProject, confirmedTask, dependsOn, draftAccess, forgetTaskDraft,
  persistTaskDraft, positionBody, projectBody, projectPatch, readTaskDrafts, waitingForMilestone,
} from '../src/taskDraftVault.ts'

/** 无参数，返回内存中的独立存储替身。空键与不存在的记录返回 null，无异常。 */
function memory() {
  const values = new Map()
  return {
    /** 无参数，返回保存数量。 */
    get length() { return values.size },
    /** 接收索引 i，返回存储键或 null。 */
    key(i) { return [...values.keys()][i] ?? null },
    /** 接收 name（字符串键），返回对应密文或 null。 */
    getItem(name) { return values.get(name) ?? null },
    /** 按字符串 name 写入密文 value，无返回值。 */
    setItem(name, value) { values.set(name, value) },
    /** 按字符串 name 删除指定记录，无返回值。 */
    removeItem(name) { values.delete(name) },
  }
}

/** 无参数，返回异步断言结果。隔离失效、草稿错位、跨项目确认或旧回执删除新内容时失败。 */
test('任务草稿隔离用户、原项目与原回执，密文损坏不自动丢弃', async () => {
  const storage = memory()
  const auth = { scope: 'a'.repeat(64), key: btoa('x'.repeat(32)) }
  const access = await draftAccess(auth)
  const draft = { scope: auth.scope, operation_id: 'op1', project_id: 'work', task_id: '', expected_updated_at: null,
    input: { title: '本机任务', due_at: '2030-01-02T00:00:00.000Z' } }
  const first = await persistTaskDraft(access, draft, storage)
  assert.ok(!atob(first.sealed).includes('2030-01-02'))
  assert.deepEqual((await readTaskDrafts(await draftAccess(auth), storage)).entries[0].draft, draft)
  const other = await draftAccess({ scope: 'b'.repeat(64), key: btoa('y'.repeat(32)) })
  assert.equal((await readTaskDrafts(other, storage)).entries.length, 0)
  await assert.rejects(persistTaskDraft(access, { ...draft, project_id: 'other' }, storage))
  const receipt = { scope: auth.scope, operation_id: 'op1', task: { id: 't', project_id: 'work', title: '本机任务', due_at: '2030-01-02T08:00:00+08:00' } }
  assert.equal(confirmedTask(draft, receipt).id, 't')
  assert.throws(() => confirmedTask(draft, { ...receipt, task: { ...receipt.task, title: '其他任务' } }))
  assert.throws(() => confirmedTask(draft, { ...receipt, task: { ...receipt.task, due_at: null } }))
  assert.throws(() => confirmedTask({ ...draft, project_id: 'other' }, receipt))
  storage.setItem(storage.key(0), 'broken')
  forgetTaskDraft(first, storage)
  assert.equal((await readTaskDrafts(access, storage)).unreadable, 1)
  assert.equal(storage.length, 1)
})

/** 无参数，返回异步断言结果。父项重名、跨项目误关联、先清子项或错认里程碑回执时失败。 */
test('里程碑按操作号解除任务等待，原有任务密文与新建里程碑共存', async () => {
  const storage = memory()
  const scope = 'c'.repeat(64)
  const access = await draftAccess({ scope, key: btoa('z'.repeat(32)) })
  const base = { scope, project_id: 'project', expected_updated_at: null }
  const child = { ...base, operation_id: 'child', task_id: '', milestone_operation_id: 'parent', input: { title: '任务', milestone_id: '' } }
  const parent = { ...base, operation_id: 'parent', milestone_id: '', input: { title: '第一期', done: false } }
  await persistTaskDraft(access, child, storage)
  const first = await persistTaskDraft(access, parent, storage)
  await persistTaskDraft(access, { ...parent, operation_id: 'another' }, storage)
  const { entries } = await readTaskDrafts(access, storage)
  assert.deepEqual(entries.at(-1).draft, child)
  assert.equal(entries.filter(row => dependsOn(child, row.draft)).length, 1)
  assert.equal(dependsOn(child, { ...parent, project_id: 'other' }), false)
  assert.equal(dependsOn(child, { ...parent, milestone_id: 'existing' }), false)
  assert.equal(waitingForMilestone(child, storage), true)
  const receipt = { scope, operation_id: 'parent', milestone: { project_id: 'project', id: 'saved', ...parent.input } }
  assert.throws(() => confirmedMilestone(parent, { ...receipt, milestone: { ...receipt.milestone, done: true } }))
  assert.throws(() => confirmedMilestone(parent, { ...receipt, operation_id: 'another' }))
  assert.throws(() => confirmedMilestone({ ...parent, milestone_id: 'other' }, receipt))
  assert.equal(confirmedMilestone(parent, receipt).id, 'saved')
  forgetTaskDraft(first, storage)
  assert.equal(waitingForMilestone(child, storage), false)
  assert.equal(storage.length, 2)
  assert.deepEqual((await readTaskDrafts(access, storage)).entries.at(-1).draft, child)
})

/** 无参数，返回异步断言结果。原任务或锚点版本丢失、本机展示字段进入移动协议、回执指向其他卡片时失败。 */
test('看板草稿固定版本和相对位置，重试只发送移动意图', async () => {
  const storage = memory()
  const scope = 'd'.repeat(64)
  const access = await draftAccess({ scope, key: btoa('p'.repeat(32)) })
  const position = { id: 'original', updated_at: '2030-01-02T00:00:00.123456789Z', from: 'todo', to: 'doing',
    anchor_id: 'anchor', anchor_version: '2030-01-01T00:00:00.000000001Z', after: true }
  const draft = { scope, project_id: 'p', operation_id: 'move', position, input: { title: '仅本机展示', number: 3, anchor_number: 1 } }
  await persistTaskDraft(access, draft, storage)
  const { entries } = await readTaskDrafts(access, storage)
  assert.deepEqual(positionBody(entries[0].draft), { scope, project_id: 'p', operation_id: 'move', position })
  const reply = { scope, project_id: 'p', operation_id: 'move', task_id: 'original', changed: 2 }
  assert.equal(confirmedPosition(draft, reply).changed, 2)
  assert.throws(() => confirmedPosition(draft, { ...reply, task_id: 'anchor' }))
  assert.throws(() => confirmedPosition(draft, { ...reply, changed: -1 }))
})

/** 无参数，返回异步断言结果。若资料快照泄漏、空值语义丢失或错误回执能清掉原操作则失败。 */
test('项目资料草稿仅保留变更字段，解除引用和取消置顶保留明确空值', async () => {
  const storage = memory()
  const scope = 'e'.repeat(64)
  const access = await draftAccess({ scope, key: btoa('r'.repeat(32)) })
  const original = { id: 'p', name: '项目', updated_at: '2030-03-01T00:00:00.000000001Z', git_account_id: 'orphan',
    local_dir: '/local-only', default_env_vars: [{ value: 'never-copy' }], note_id: 'note', pinned: true, tags: ['旧'] }
  const patch = projectPatch(original, { ...original, note_id: '', pinned: false, tags: [], links: [{ label: '', url: 'example.org' }] })
  assert.deepEqual(patch, { note_id: '', pinned: false, tags: [], links: [{ label: 'https://example.org', url: 'https://example.org' }] })
  assert.throws(() => projectPatch(original, { links: [{ label: '不保留', url: 'https://dummy:dummy@example.org/' }] }))
  const draft = { scope, operation_id: 'change', project_id: original.id, expected_updated_at: original.updated_at,
    patch, input: { title: original.name } }
  await persistTaskDraft(access, draft, storage)
  const { entries } = await readTaskDrafts(access, storage)
  assert.deepEqual(projectBody(entries[0].draft), { scope, operation_id: 'change', project_id: 'p', expected_updated_at: original.updated_at, patch })
  const reply = { scope, operation_id: 'change', project_id: 'p', updated_at: '2030-03-02T00:00:00Z', modified: true, patch }
  assert.equal(confirmedProject(draft, reply).modified, true)
  assert.throws(() => confirmedProject(draft, { ...reply, patch: { pinned: false } }))
  assert.throws(() => confirmedProject(draft, { ...reply, patch: { ...patch, local_dir: '/outside' } }))
  assert.equal(storage.length, 1)
})

/** 无参数，返回异步断言结果。迭代周期不能误识别成里程碑，任务回执未确认归属时必须保留原草稿。 */
test('迭代表单密文往返和任务归属回执', async () => {
  const storage = memory()
  const scope = 'e'.repeat(64)
  const access = await draftAccess({ scope, key: btoa('i'.repeat(32)) })
  const draft = { scope, project_id: 'p', iteration_id: '', expected_updated_at: null, operation_id: 'period',
    input: { title: '周计划', cadence: 'week', start: '2027-01-04', end: '' } }
  await persistTaskDraft(access, draft, storage)
  assert.deepEqual((await readTaskDrafts(access, storage)).entries[0].draft, draft)
  const task = { scope, project_id: 'p', operation_id: 'move', task_id: 't', input: { iteration_id: 'i' } }
  const receipt = { scope, operation_id: 'move', task: { project_id: 'p', id: 't', work: { iteration_id: 'other' } } }
  assert.throws(() => confirmedTask(task, receipt))
  receipt.task.work.iteration_id = 'i'
  assert.equal(confirmedTask(task, receipt).id, 't')
})

/** 无参数与返回值。闰月和跨年按自然日核对，不可用用户表单里未填写的结束日期判断固定周期。 */
test('固定周期也必须收到准确的末日', () => {
  const base = { scope: 'work', project_id: 'p', operation_id: 'op' }
  for (const [cadence, start, end] of [['month', '2028-02-01', '2028-02-29'], ['fortnight', '2027-12-28', '2028-01-10'],
    ['week', '2028-02-27', '2028-03-04'], ['custom', '2028-03-08', '2028-03-09']]) {
    const draft = { ...base, iteration_id: '', input: { cadence, start, end: cadence === 'custom' ? end : '', title: '迭代' } }
    const iteration = { ...draft.input, id: 'i', project_id: 'p', end, updated_at: '2027-01-01T00:00:00Z' }
    assert.equal(confirmedIteration(draft, { ...base, iteration }), iteration)
    assert.throws(() => confirmedIteration(draft, { ...base, iteration: { ...iteration, end: start } }))
  }
})

/** 无参数与返回值。历史移除不影响当前选择，遗漏、重复、串换关联、损坏版本与未保存的正文必须被发现。 */
test('需求回执按正文及可见任务集合确认', () => {
  const base = { scope: 'work', project_id: 'p', operation_id: 'op' }
  const text = { title: '需求', background: '', criteria: '核对', proposal: '草案', conclusion: '' }
  const draft = { ...base, requirement_id: 'r', input: { ...text, task_ids: ['b', 'a'] } }
  const requirement = { ...text, id: 'r', project_id: 'p', task_links: { a: 1, old: 2, b: 3 }, updated_at: '2027-01-01T00:00:00Z' }
  assert.equal(confirmedRequirement(draft, { ...base, requirement }), requirement)
  for (const patch of [{ criteria: '' }, { task_links: { a: 1, c: 1 } }, { task_links: { a: 1, b: 0 } },
    { task_links: { a: 1, b: 2 } }, { task_links: null }, { updated_at: '' }]) {
    assert.throws(() => confirmedRequirement(draft, { ...base, requirement: { ...requirement, ...patch } }))
  }
  assert.throws(() => confirmedRequirement({ ...draft, input: { ...text, task_ids: ['a', 'a', 'b'] } }, { ...base, requirement }))
})

/** 无参数、无返回值。忽略取消原因或零权重的旧回执不能删除浏览器草稿，误接受时失败。 */
test('任务取消与零权重按原意图核对回执', () => {
  const base = { scope: 'work', operation_id: 'op', project_id: 'p' }
  const task = { ...base, task_id: 't', input: { status: 'done', end_reason: 'cancelled' } }
  const reply = { ...base, task: { id: 't', project_id: 'p', status: 'done' } }
  assert.throws(() => confirmedTask(task, reply))
  reply.task.end_reason = 'cancelled'
  assert.equal(confirmedTask(task, reply).id, 't')
  const goal = { ...base, milestone_id: 'm', input: { weight: 0 } }
  const receipt = { ...base, milestone: { id: 'm', project_id: 'p' } }
  assert.throws(() => confirmedMilestone(goal, receipt))
  receipt.milestone.weight = 0
  assert.equal(confirmedMilestone(goal, receipt).weight, 0)
})

/** 无参数，返回同步断言结果。等价时区应通过，服务端漏存分钟或未执行清空时拒绝回执。 */
test('任务草稿按绝对时刻与分钟核对排程约束', () => {
  const timing = { minutes: 90, earliest: '2026-12-08T09:00:00+08:00' }
  const draft = { scope: 'device', operation_id: 'plan', project_id: 'p', input: { work: { timing } } }
  const receipt = { scope: 'device', operation_id: 'plan', task: { id: 't', project_id: 'p', work: { timing: { minutes: 90, earliest: '2026-12-08T01:00:00Z' } } } }
  assert.equal(confirmedTask(draft, receipt).id, 't')
  receipt.task.work.timing.minutes = 60
  assert.throws(() => confirmedTask(draft, receipt))
  draft.input.work.timing = {}
  assert.throws(() => confirmedTask(draft, receipt))
  receipt.task.work = {}
  assert.equal(confirmedTask(draft, receipt).id, 't')
})
