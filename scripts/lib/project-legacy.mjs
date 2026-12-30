/** Q71–Q73 真实跨版本联验。两个版本先在各自的临时库运行，旧版退出后新版接管原设备。
 * 只经公开接口操作合成项目和回环对象服务。临时口令、设备身份和正文不得进入报告、用户同步或备份。 */
import assert from 'node:assert/strict'
import { randomUUID } from 'node:crypto'
import { request } from './project-sampling.mjs'

const title = '新版计划'
const other = '旧端离线改名'
const work = { estimate: 5, acceptance: '核对升级后的计划' }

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
  assert.ok(task.title === expected && task.status === 'todo' && !task.done_at &&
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
  assert.ok(original.title === oldTask.title && original.status === 'todo', '旧版基线未被新版完整读取')

  // 先发布新版独有的估算和验收文字。旧端仍只看得到原始记录，它的下一次写入没有这些字段。
  await edit(current, original, { title, work })
  await verify(current, sample, title)
  assert.equal((await run(current, 'current-work')).pushed, 1)
  await edit(old, oldTask, { title: other, status: 'done' })
  const changed = await run(old, 'legacy-edit')
  assert.ok(changed.pushed === 1 && changed.pulled === 0, '旧端意外收到了新版命名空间的记录')
  const offline = await readTask(old, sample)
  assert.ok(offline.title === other && offline.status === 'done' && !offline.work, '旧版离线编辑未生效')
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
  return { log, legacy: { previousBuild: sample.previous, disputed, reviewed: upgradedHistory + coldHistory,
    devices: 3, idleUploadBytes: 0 } }
}
