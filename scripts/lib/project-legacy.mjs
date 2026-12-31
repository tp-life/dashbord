/** Q16、Q71–Q73 真实跨版本联验。两个版本先在各自的临时库运行，旧版退出后新版接管原设备。
 * 只经公开接口操作合成项目和回环对象服务。临时口令、设备身份和正文不得进入报告、用户同步或备份。 */
import assert from 'node:assert/strict'
import { randomUUID } from 'node:crypto'
import { request } from './project-sampling.mjs'

const title = '新版计划'
const other = '旧端离线改名'
const work = { estimate: 5, acceptance: '核对升级后的计划' }
const taskTypes = ['general', 'feature', 'bug', 'improvement', 'refactor', 'research', 'docs', 'ops']

/** 接收 api（工作台请求函数）、sample（导入的项目与计划身份），返回唯一任务。
 * 核对项目、里程碑、编号与稳定标识，避免把另一条同名任务或重复导入误判为合并成功。 */
async function readTask(api, sample) {
  const plan = await request(api, 'GET', sample.path + 'plan')
  assert.ok(plan.milestones?.length === 1 && plan.milestones[0].id === sample.milestone &&
    plan.tasks?.length === 1, '跨版本计划范围不符')
  const task = plan.tasks[0]
  assert.ok(task.id === sample.original.id && task.project_id === sample.project &&
    task.milestone_id === sample.milestone && task.number === sample.original.number, '跨版本任务身份发生变化')
  return task
}

/** 接收 api（新版请求函数）、sample（原计划身份）和 expected（预期标题字符串），无业务返回值。
 * 缺少新版字段、旧版静默关闭任务或错误套用标题均中止，错误消息不带任务正文。 */
async function verify(api, sample, expected) {
  const task = await readTask(api, sample)
  assert.ok(task.title === expected && task.status === 'todo' && !task.done_at && task.task_type === 'bug' &&
    task.work?.estimate === work.estimate && task.work?.acceptance === work.acceptance, '新版任务内容被旧记录覆盖')
}

/** 接收 api（新版请求函数）和 conflicts（冲突列表读取函数），返回明确处理的字段组数。
 * 对同一条任务采用旧端标题和新版工作流。核对候选来源、拒绝重复提交，避免一次决议清除其他字段。 */
async function reviewLegacy(api, conflicts) {
  const list = await conflicts(api)
  assert.ok(list.length === 1 && list[0].kind === 'task', '旧端写入未形成唯一任务冲突')
  const path = '/api/projects-hub/field-conflicts/' + encodeURIComponent(list[0].id)
  const review = await request(api, 'GET', path)
  const fields = new Map()
  for (const row of review.rows) fields.set(row.key, row)
  const names = fields.get('title')
  const state = fields.get('workflow')
  assert.ok(review.id === list[0].id && review.token && review.rows.length === 2 && names?.local?.title === title && names.remote?.title === other &&
    state?.local?.status === 'todo' && state.remote?.status === 'done', '旧端争议字段或候选值不符')
  const body = { token: review.token, choices: { title: { source: 'remote' }, workflow: { source: 'local' } } }
  const receipt = await request(api, 'POST', path, body)
  assert.ok(receipt.id === review.id && receipt.ok === true && !receipt.warning, '旧端冲突决议未登记')
  assert.equal((await api('POST', path, body)).status, 409)
  assert.equal((await conflicts(api)).length, 0)
  return fields.size
}

/** 接收 api（重放设备请求函数）、sample（导入样本）、kind（预期冲突类型字符串）。
 * 仅在当前正文已是人工决议且旧候选逐一吻合时模拟用户关闭历史提示。返回确认条数，回写或误关联均中止。 */
async function acknowledgeHistory(api, sample, kind) {
  await verify(api, sample, other)
  const path = '/api/sync/conflicts'
  const list = await request(api, 'GET', path + '?module=projects')
  assert.equal(list.conflicts?.length, 1, '历史竞争应保留唯一核对记录')
  const url = path + '/' + encodeURIComponent(list.conflicts[0].id)
  const detail = await request(api, 'GET', url)
  assert.ok(!detail.resolved && detail.module === 'projects' && detail.entity_type === 'task' &&
    detail.entity_id === sample.original.id && detail.kind === kind, '历史冲突对象不符')
  // 升级端曾保留旧任务，冷端从新版计划开始接收旧补丁，所以两台设备的候选方向相反。
  const older = kind === 'edit_conflict' ? detail.local_preview : detail.remote_preview
  const newer = kind === 'edit_conflict' ? detail.remote_preview : detail.local_preview
  const now = detail.current_preview
  assert.ok(older?.title === other && older.status === 'done' && older.done_at &&
    newer?.title === title && newer.status === 'todo' && newer.estimate === work.estimate &&
    now?.title === other && now.status === 'todo' && now.acceptance === work.acceptance, '历史候选与人工决议不符')
  const result = await request(api, 'POST', url + '/resolve', { action: 'dismiss' })
  assert.ok(result.ok && result.id === detail.id && result.action === 'dismiss' && result.mutated === false,
    '关闭历史提示时意外改写正文')
  return list.conflicts.length
}

/** 接收 api（工作台请求函数）、sample（原项目和里程碑）及 expected（按标识索引的预期任务表）。
 * 返回实际任务表。按分类独立查询并核对归属和工作明细，避免只核对总数而漏掉同名任务串类或重复。 */
async function readTypes(api, sample, expected) {
  const actual = new Map()
  const path = '/api/projects-hub/tasks?status=all&project_id=' + encodeURIComponent(sample.project)
  const all = await request(api, 'GET', path)
  assert.equal(all.tasks.length, expected.size, '项目任务总数异常')
  for (const kind of taskTypes) {
    const { tasks } = await request(api, 'GET', path + '&task_type=' + kind)
    for (const task of tasks) {
      const want = expected.get(task.id)
      assert.ok(want && !actual.has(task.id) && task.project_id === sample.project && task.milestone_id === sample.milestone &&
        task.task_type === kind && kind === want.task_type && task.number === want.number && task.title === want.title &&
        task.status === want.status && !!task.done_at === (want.status === 'done') &&
        task.work?.estimate === want.work.estimate && task.work?.acceptance === want.work.acceptance,
        '分类筛选、旧表单编辑或同步后任务信息不符')
      actual.set(task.id, task)
    }
  }
  assert.equal(actual.size, expected.size, '分类筛选遗漏任务')
  return actual
}

/** 接收三个已收敛的工作台请求函数 upgraded、current、cold，sample（旧项目）、run（单轮同步）和 edit（任务保存）。
 * 返回核对的分类数量。任一旧表单写入丢失分类、显式改回通用未传播或空轮仍在上传时抛错。 */
async function exerciseTaskTypes(upgraded, current, cold, sample, run, edit) {
  const original = await readTask(upgraded, sample)
  const expected = new Map([[original.id, original]])
  // 在升级后的库补齐其余七类。标题相同、明细不同，防止仅按标题或分类数目误认原任务。
  for (const kind of taskTypes) {
    if (kind === original.task_type) continue
    const input = { title: other, task_type: kind, status: 'todo', milestone_id: sample.milestone, remind_minutes: -1,
      operation_id: randomUUID(), work: { estimate: expected.size + 1, acceptance: '验收 ' + kind } }
    const task = await request(upgraded, 'POST', sample.path + 'tasks', input)
    assert.ok(task.id && !expected.has(task.id) && task.number === expected.size + 1, '升级后编号或标识冲突')
    expected.set(task.id, { ...input, number: task.number })
  }
  assert.equal((await run(upgraded, 'types-create')).pushed, 7)
  for (const [api, stage] of [[current, 'types-current'], [cold, 'types-cold']]) {
    const row = await run(api, stage)
    assert.ok(row.pulled === 7 && !row.pushed, '新增分类没有完整到达')
  }
  // 编辑函数只传旧版表单认识的字段和版本令牌，不能把任务对象原样展开掩盖缺字段的行为。
  const tasks = await readTypes(cold, sample, expected)
  for (const [id, task] of tasks) {
    const patch = { title: '旧表单编辑 ' + task.number, status: 'done' }
    const result = await edit(cold, task, patch)
    const before = expected.get(id)
    assert.ok(result.task_type === before.task_type && result.work?.acceptance === before.work.acceptance && result.done_at,
      '旧表单完成任务时丢失分类或明细')
    expected.set(id, { ...before, ...patch })
  }
  assert.equal((await run(cold, 'types-omit')).pushed, expected.size)
  await run(upgraded, 'types-receive')
  await run(current, 'types-verify')
  const left = await readTypes(upgraded, sample, expected)
  const right = await readTypes(current, sample, expected)
  // 两端从同一版离线修改原任务。新版主动设置通用，旧表单只改标题。通用在便携正文中
  // 会被省略，必须靠字段版本与“未编辑分类”区分，不能回退为缺陷或覆盖另一端标题。
  const renamed = '旧表单再次改名'
  const reset = await edit(upgraded, left.get(original.id), { task_type: 'general' })
  const kept = await edit(current, right.get(original.id), { title: renamed })
  assert.ok(reset.task_type === 'general' && kept.task_type === 'bug', '省略分类与显式改回通用未区分')
  expected.set(original.id, { ...expected.get(original.id), title: renamed, task_type: 'general' })
  assert.equal((await run(upgraded, 'types-reset')).pushed, 1)
  assert.equal((await run(current, 'types-merge')).pushed, 1)
  await run(upgraded, 'types-confirm')
  await run(cold, 'types-replay')
  for (const [api, stage] of [[upgraded, 'types-idle-upgraded'], [current, 'types-idle-current'], [cold, 'types-idle-cold']]) {
    await readTypes(api, sample, expected)
    const idle = await run(api, stage)
    assert.ok(!idle.pulled && !idle.pushed && !idle.puts && !idle.bytes, stage + ' 分类同步未收敛')
  }
  return expected.size
}

/** 接收 old、current（旧版和新版请求函数）、sample（导入样本）、store（临时对象服务）及 tools（同步和重启操作）。
 * 返回各轮脱敏计数及版本结论。旧端可见新版写入、升级更换设备身份、冷启动丢字段或收敛后重发均中止。 */
export async function exerciseLegacy(old, current, sample, store, tools) {
  const { upgrade, startCold, connect, configure, exchange, edit, conflicts } = tools
  const log = []
  /** 接收 api（当前设备请求函数）、stage（阶段名称）及 expected（预期冲突数），返回本轮收发计数或同步错误。 */
  const run = (api, stage, expected = 0) => exchange(api, store, stage, log, expected)
  const passphrase = randomUUID()
  const oldTask = await readTask(old, sample)
  const left = await connect(old, store.endpoint, passphrase)
  const right = await configure(current, store.endpoint, passphrase)
  assert.ok(left !== right, '新旧客户端复用设备身份')
  assert.equal((await run(old, 'legacy-seed')).pushed, 3)
  assert.equal((await run(current, 'current-import')).pulled, 3)
  const original = await readTask(current, sample)
  assert.ok(original.title === oldTask.title && original.status === 'todo' && original.task_type === 'general' &&
    !Object.hasOwn(oldTask, 'task_type'), '旧版无分类的任务未读为通用项')

  // 先发布新版独有的估算和验收文字。旧端仍只看得到原始记录，它的下一次写入没有这些字段。
  await edit(current, original, { title, work, task_type: 'bug' })
  await verify(current, sample, title)
  assert.equal((await run(current, 'current-work')).pushed, 1)
  await edit(old, oldTask, { title: other, status: 'done' })
  const changed = await run(old, 'legacy-edit')
  assert.ok(changed.pushed === 1 && changed.pulled === 0, '旧端意外收到了新版命名空间的记录')
  const offline = await readTask(old, sample)
  assert.ok(offline.title === other && offline.status === 'done' && !offline.work && !Object.hasOwn(offline, 'task_type'),
    '旧版离线编辑未生效或旧端意外拥有新版字段')
  await run(current, 'current-review', 1)
  await verify(current, sample, title)
  const disputed = await reviewLegacy(current, conflicts)
  await verify(current, sample, other)
  assert.equal((await run(current, 'current-resolution')).pushed, 1)

  // 不重新配置已升级的工作台。原身份、口令、游标和未拉取的新版历史必须同时保留。
  const upgraded = await upgrade()
  const status = await request(upgraded, 'GET', '/api/sync/status')
  assert.ok(status.device_id === left && !status.enabled && !status.running, '升级未保留设备身份或手动同步模式')
  assert.equal((await run(upgraded, 'upgraded', 1)).pushed, 0, '升级后回发了旧版内容')
  const upgradedHistory = await acknowledgeHistory(upgraded, sample, 'edit_conflict')
  await run(current, 'current-recheck')

  // 冷设备没有旧游标，必须从远端快照和日志独立还原。逐端验证，不只检查最终一轮的汇总计数。
  const cold = await startCold(2)
  const third = await configure(cold, store.endpoint, passphrase)
  assert.ok(third !== left && third !== right, '冷设备身份重复')
  assert.equal((await run(cold, 'cold-import', 1)).pushed, 0, '空白设备重放历史时产生了新写入')
  const coldHistory = await acknowledgeHistory(cold, sample, 'field_conflict')
  for (const [api, stage] of [[upgraded, 'idle-upgraded'], [current, 'idle-current'], [cold, 'idle-cold']]) {
    await verify(api, sample, other)
    assert.equal((await conflicts(api)).length, 0)
    const idle = await run(api, stage)
    assert.ok(!idle.pulled && !idle.pushed && !idle.puts && !idle.bytes, stage + ' 收敛后仍有收发')
  }
  const count = await exerciseTaskTypes(upgraded, current, cold, sample, run, edit)
  return { log, legacy: { previousBuild: sample.previous, taskTypes: count, disputed, reviewed: upgradedHistory + coldHistory,
    devices: 3, idleUploadBytes: 0 } }
}
