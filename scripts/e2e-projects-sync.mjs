#!/usr/bin/env node
/** Phase 9 多工作台联验。--delivery=旧版程序路径 验证升级交付，--legacy=旧版程序路径 验证新旧客户端交错写入。
 * 默认验证双端恢复，追加 --lifecycle 验证四端清理，--objection=类型 验证回执后的离线异议，--workflows 验证执行定义与设备隔离。
 * --groups 在两个工作台之间验证离线改组、解散恢复及浏览器归属核对。
 * --windows 在两个独立工作台之间传递版本，核对浏览器中的运行输入和批准。
 * 使用公开协议，独立进程各自维护数据库、设备身份和同步账本。
 * 便携内容沿用 projects 通道。临时凭据和模拟对象存储随用例销毁，脱敏计数只作本机证据，不加入同步和备份。 */
import assert from 'node:assert/strict'
import { randomUUID } from 'node:crypto'
import { mkdtemp, rm } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { delimiter, dirname, join, resolve } from 'node:path'
import { startDashbord } from './lib/e2e-harness.mjs'
import { importDelivery, exerciseDelivery } from './lib/project-delivery.mjs'
import { exerciseLegacy } from './lib/project-legacy.mjs'
import { exerciseLifecycle, exerciseObjection } from './lib/project-lifecycle.mjs'
import { recoverDevice, recoverPlans } from './lib/project-recovery.mjs'
import { exerciseGroupSync } from './lib/project-group-sync.mjs'
import { exerciseRunWindows } from './lib/project-run-windows.mjs'
import { exerciseWorkflowSync } from './lib/project-workflow-sync.mjs'
import { openObjectStore } from './lib/e2e-object-store.mjs'
import { emptyWorkspace, fingerprint, request, stop } from './lib/project-sampling.mjs'

const hub = '/api/projects-hub/'
const sync = '/api/sync/'

/** 接收 api（临时宿主请求函数）、endpoint（本机对象服务地址字符串）、passphrase（本轮随机口令）和 imported（可选的旧版项目标识字符串）。
 * 返回设备标识供内存内比对。工作台内容不符、口令校验失败或开启自动同步时中止，避免定时器提前交换离线改动。 */
async function configure(api, endpoint, passphrase, imported) {
  // 升级路径仅允许本轮旧进程创建的一个项目，其他场景仍要求空库。
  if (imported) {
    const page = await request(api, 'GET', hub + 'list-page?view=summary')
    assert.ok(!page.next && page.items.length === 1 && page.items[0].id === imported, '升级后目录与旧项目不符')
  } else {
    await emptyWorkspace(api)
  }
  return connect(api, endpoint, passphrase)
}

/** 接收 api（已核对范围的临时工作台请求函数）、endpoint（回环对象服务地址）和 passphrase（临时口令）。
 * 新旧两代复用项目专用的手动同步设置。返回设备标识，设置失败、设备身份缺失或已有后台同步时中止。 */
async function connect(api, endpoint, passphrase) {
  const settings = await request(api, 'GET', sync + 'settings')
  assert.ok(settings.modules && Object.hasOwn(settings.modules, 'projects'), '宿主未登记项目通道')
  for (const id of Object.keys(settings.modules)) settings.modules[id] = id === 'projects'
  await request(api, 'PUT', sync + 'settings', {
    ...settings, enabled: false, auto_backup_enabled: false, sync_credentials: false, interval_minutes: 0,
    provider: 'custom', endpoint, bucket: 'sample', prefix: 'project-test', path_style: true,
    access_key: 'sample', secret_key: randomUUID(),
  })
  await request(api, 'POST', sync + 'init-passphrase', { passphrase })
  const status = await request(api, 'GET', sync + 'status')
  assert.ok(status.device_id && !status.enabled && !status.running, '设备身份或手动同步模式异常')
  return status.device_id
}

/** 接收 api（设备请求函数）、store（对象服务）、stage（阶段字符串）、log（本轮计数数组）和 expected（预期冲突数）。
 * 返回本次项目收发统计。同步必须独占本次对象流量，逐次测量 PUT 正文字节，跳过记录或部分失败均中止。 */
async function exchange(api, store, stage, log, expected = 0) {
  const before = store.stats()
  const report = await request(api, 'POST', sync + 'run', { modules: ['projects'] })
  const row = report.modules?.projects
  assert.ok(row && !report.error && !report.warnings?.length && !row.error && !row.skipped?.length, stage + ' 同步不完整')
  const { pushed, pulled, conflicts } = row
  assert.equal(conflicts, expected, stage + ' 意外的冲突数')
  const after = store.stats()
  const entry = { stage, pushed, pulled, conflicts, puts: after.puts - before.puts, bytes: after.bytes - before.bytes }
  log.push(entry)
  return entry
}

/** 接收 api（设备请求函数）、path（项目路径字符串）和 sample（期望的项目、里程碑、任务及字段值）。
 * 返回当前父任务。必须同时核对两条记录和关联，防止只凭收发计数漏掉重复创建、子项丢失或跨项目串联。 */
async function verify(api, path, sample) {
  const { project, milestone, parent, child, title, priority } = sample
  const plan = await request(api, 'GET', path + 'plan')
  assert.ok(plan.milestones.length === 1 && plan.milestones[0].id === milestone, '里程碑丢失或重复')
  assert.equal(plan.tasks.length, 2)
  const first = plan.tasks.find(t => t.id === parent)
  const second = plan.tasks.find(t => t.id === child)
  assert.ok(first?.number === 1 && second?.number === 2 && second.work?.parent_task_id === parent, '父子关系或编号异常')
  assert.ok(plan.tasks.every(t => t.project_id === project && t.milestone_id === milestone), '计划归属发生变化')
  assert.equal(second.title, '复核')
  assert.equal(second.priority, sample.childPriority ?? 1)
  assert.equal(first.title, title)
  assert.equal(first.priority, priority)
  return first
}

/** 接收 api（设备请求函数）、task（本端当前任务对象）和 patch（任务字段变更对象）。
 * 返回保存后的任务，版本过期立即失败。只回传允许编辑的业务字段，避免把派生状态写回任务。 */
async function edit(api, task, patch) {
  const { title, priority, status, milestone_id, remind_minutes, updated_at } = task
  return request(api, 'PUT', hub + 'tasks/' + encodeURIComponent(task.id), {
    project_id: task.project_id, title, priority, status, milestone_id, remind_minutes, expected_updated_at: updated_at, ...patch,
  })
}

/** 接收 api（初始设备请求函数），返回两端核对所需的合成标识和原始字段。创建失败中止，不读取用户数据。 */
async function seed(api) {
  const project = await request(api, 'POST', hub + 'empty', { name: '双端联验', operation_id: randomUUID() })
  const path = hub + encodeURIComponent(project.id) + '/'
  const milestone = await request(api, 'POST', path + 'milestones', { title: '一期', remind_minutes: -1 })
  const task = { status: 'todo', milestone_id: milestone.id, remind_minutes: -1, priority: 1 }
  const parent = await request(api, 'POST', path + 'tasks', { ...task, title: '初稿', operation_id: randomUUID() })
  const child = await request(api, 'POST', path + 'tasks', {
    ...task, title: '复核', operation_id: randomUUID(), work: { parent_task_id: parent.id },
  })
  return { path, project: project.id, milestone: milestone.id, parent: parent.id, child: child.id, title: '初稿', priority: 1 }
}

/** 接收 api（设备请求函数），返回该设备完整的项目字段冲突列表。存在分页或非字段冲突时不得误判为已解决。 */
async function conflicts(api) {
  const list = await request(api, 'GET', hub + 'field-conflicts')
  assert.ok(!list.limited && !list.next && !list.other && list.total === list.items.length, '存在未核对的冲突')
  return list.items
}

/** 接收 api（乙端请求函数），只处理本次标题冲突，返回确认后的标题。错误候选、缺少确认或重复决议均中止。 */
async function resolveTitle(api) {
  const list = await conflicts(api)
  assert.ok(list.length === 1 && list[0].kind === 'task', '期望出现一条任务冲突')
  const path = hub + 'field-conflicts/' + encodeURIComponent(list[0].id)
  const review = await request(api, 'GET', path)
  const row = review.rows[0]
  assert.ok(review.id === list[0].id && review.token && review.rows.length === 1 && row.key === 'title' && row.editable &&
    row.local?.title === '乙稿' && row.remote?.title === '甲稿', '争议字段或两端标题不匹配')
  const title = '核对后定稿'
  const body = { token: review.token, choices: { title: { source: 'edit', text: title } } }
  const receipt = await request(api, 'POST', path, body)
  assert.ok(receipt.id === review.id && receipt.ok === true && !receipt.warning, '决议未登记')
  assert.equal((await api('POST', path, body)).status, 409)
  assert.equal((await conflicts(api)).length, 0)
  return title
}

/** 接收 api（设备请求函数）、sample（样本范围）和 batch（回收时为空串，恢复时为原批次标识）。
 * 无业务返回值。仅允许处理当前项目及其完整计划，范围不符、外部作业在运行或登记待补偿时拒绝继续。 */
async function changeProject(api, sample, batch) {
  const path = sample.path + 'recycle/'
  const preview = await request(api, 'GET', path + 'preview')
  assert.ok(preview.id === sample.project && preview.token && (preview.batch ?? '') === batch &&
    preview.tasks === 2 && preview.milestones === 1 && preview.plans === (sample.plan ? 1 : 0) && !preview.changed && !preview.active &&
    !preview.deployment?.jobs, '双端回收范围不一致')
  const receipt = await request(api, 'POST', path + 'project', {
    action: batch ? 'restore' : 'recycle', token: preview.token, batch,
  })
  assert.ok(receipt.ok && !receipt.sync_pending && !receipt.warning, '回收或恢复未完成登记')
}

/** 接收 api（设备请求函数）与 project（项目标识字符串），返回被回收的批次标识。项目或任务仍可见时中止。 */
async function recycled(api, project) {
  const bin = await request(api, 'GET', hub + 'recycled-projects')
  assert.ok(!bin.more && bin.items.length === 1 && bin.items[0].id === project && bin.items[0].batch, '回收批次不唯一')
  const page = await request(api, 'GET', hub + 'list-page?view=summary')
  const all = await request(api, 'GET', hub + 'tasks?status=all')
  assert.ok(!page.items.length && !page.next && !all.tasks.length, '回收后仍有可见成员')
  return bin.items[0].batch
}

/** 接收 a、b（两个独立宿主的请求函数）、store（临时对象服务）、可选 startCold（新设备启动函数）、
 * objection（可选异议类型）、delivery（可选旧版导入样本对象）和 scenario（可选分组或工作流的临时目录与浏览器上下文）。
 * 返回分轮统计。任何不满足预期的合并都中止。 */
async function exercise(a, b, store, startCold, objection, delivery, scenario) {
  const passphrase = randomUUID()
  const left = await configure(a, store.endpoint, passphrase, delivery?.project)
  const right = await configure(b, store.endpoint, passphrase)
  assert.ok(left !== right, '两个工作台复用了设备标识')
  const log = []
  /** 接收 api（设备请求函数）、stage（阶段字符串）和 expected（可选预期冲突数），返回本轮统计，错误交由外层统一回收。 */
  const run = (api, stage, expected) => exchange(api, store, stage, log, expected)
  if (delivery) {
    const result = await exerciseDelivery(a, b, delivery, { run, changeProject, recycled, edit })
    return { log, delivery: result }
  }
  const identities = new Set([left, right])
  /** 无参数，返回同一同步集合中的新工作台请求函数，身份复用或初始化失败时拒绝继续。 */
  async function cold() {
    const api = await startCold(identities.size)
    const id = await configure(api, store.endpoint, passphrase)
    assert.ok(!identities.has(id), '冷启动设备复用了已有身份')
    identities.add(id)
    return api
  }
  if (scenario?.groups) return { log, groups: await exerciseGroupSync(a, b, run, scenario) }
  if (scenario?.base) return { log, windows: await exerciseRunWindows(a, b, run, scenario) }
  if (scenario) {
    const workflows = await exerciseWorkflowSync(a, b, scenario.root, { run, cold, stats: store.stats })
    return { log, workflows }
  }
  const sample = await seed(a)
  const { path } = sample
  assert.equal((await run(a, 'seed-a')).pushed, 4)
  assert.equal((await run(b, 'initial-b')).pulled, 4)
  if (objection) {
    const result = await exerciseObjection(a, b, sample, objection, { run, edit, changeProject, stats: store.stats })
    return { log, objection: result }
  }
  if (startCold) {
    return { log, lifecycle: await exerciseLifecycle(a, b, sample, run, edit, cold) }
  }
  const originalA = await verify(a, path, sample)
  const originalB = await verify(b, path, sample)
  // 两端都依据同一基线编辑，没有后台同步。乙先发布优先级，甲合入时应保留尚未推送的标题。
  await edit(a, originalA, { title: '修订' })
  await edit(b, originalB, { priority: 3 })
  await run(b, 'priority-b')
  await run(a, 'merge-a')
  await run(b, 'merged-b')
  const merged = { ...sample, title: '修订', priority: 3 }
  const currentA = await verify(a, path, merged)
  const currentB = await verify(b, path, merged)
  await edit(a, currentA, { title: '甲稿' })
  await edit(b, currentB, { title: '乙稿' })
  await run(a, 'title-a')
  await run(b, 'conflict-b', 1)
  const final = { ...merged, title: await resolveTitle(b) }
  await run(b, 'resolution-b')
  await run(a, 'resolved-a')
  for (const api of [a, b]) {
    await verify(api, path, final)
    assert.equal((await conflicts(api)).length, 0)
  }

  // 回收由乙发起，甲依据同步过来的批次执行恢复。父项是唯一变更，恢复不应复制子记录。
  await changeProject(b, final, '')
  const batch = await recycled(b, final.project)
  assert.equal((await run(b, 'recycle-b')).pushed, 1)
  await run(a, 'hidden-a')
  assert.ok(await recycled(a, final.project) === batch, '另一端收到不同批次')
  await changeProject(a, final, batch)
  assert.equal((await run(a, 'restore-a')).pushed, 1)
  await run(b, 'visible-b')
  for (const [api, stage] of [[a, 'idle-a'], [b, 'idle-b']]) {
    await verify(api, path, final)
    const row = await run(api, stage)
    assert.ok(row.pushed === 0 && row.pulled === 0 && row.conflicts === 0 &&
      row.puts === 0 && row.bytes === 0, '收敛后仍有收发或对象写入')
  }
  const restored = await recoverPlans(b, sample, final, verify, edit, store.stats)
  restored.device = await recoverDevice(a, b, final, verify, store.stats)
  return { log, restored }
}

const binary = resolve(process.argv[2] || 'bin/dashbord')
const lifecycle = process.argv[3] === '--lifecycle'
const groups = process.argv[3] === '--groups'
const windows = process.argv[3] === '--windows'
const workflows = windows || process.argv[3] === '--workflows'
const objection = /^--objection=(task|milestone|project)$/.exec(process.argv[3] ?? '')?.[1]
const legacy = /^--delivery=(.+)$/.exec(process.argv[3] ?? '')?.[1]
const mixed = /^--legacy=(.+)$/.exec(process.argv[3] ?? '')?.[1]
assert.ok(process.argv.length <= 4 && (!process.argv[3] || lifecycle || objection || legacy || mixed || workflows || groups), '未知联验选项')
const build = await fingerprint(binary)
const root = await mkdtemp(join(tmpdir(), 'projects-sync-'))
const children = []
let store
try {
  const left = join(root, 'left')
  // 旧程序只处理临时仓库和空库，完全退出后才允许新程序升级同一目录。
  const previous = legacy || mixed
  const delivery = previous ? await importDelivery(resolve(previous), build, root, left, children) : undefined
  store = await openObjectStore()
  const first = children.length
  // 工作流只运行本轮 Node 样本，屏蔽调用方的程序注入参数和同名变量，避免本地环境掩盖缺失输入。
  const env = workflows ? { PATH: dirname(process.execPath) + delimiter + process.env.PATH,
    NODE_OPTIONS: undefined, NODE_PATH: undefined, SYNC_SAMPLE_INPUT: undefined, SYNC_SAMPLE_SOURCE: undefined } : delivery?.env
  const a = await startDashbord(mixed ? resolve(mixed) : binary, left, children, env)
  const b = await startDashbord(binary, join(root, 'right'), children, env)
  /** 接收 index（设备序号），返回独立空目录中新进程的请求函数。失败由外层统一清理进程和目录。 */
  const startCold = async index => (await startDashbord(binary, join(root, 'cold-' + index), children, env)).api
  /** 无参数。旧程序完全退出后才让新版接管原库，返回请求函数。停机或启动失败均中断升级。 */
  async function upgrade() {
    await stop(children[first])
    return (await startDashbord(binary, left, children, delivery.env)).api
  }
  const scenario = windows || groups ? { root, base: a.base, children, groups } : workflows ? { root } : undefined
  const result = mixed
    ? await exerciseLegacy(a.api, b.api, delivery, store, { upgrade, startCold, connect, configure, exchange, edit, conflicts })
    : await exercise(a.api, b.api, store, lifecycle || workflows ? startCold : undefined, objection, delivery, scenario)
  console.log(JSON.stringify({ version: 1, build, ...result }))
} finally {
  await Promise.all(children.map(stop))
  await store?.close()
  await rm(root, { recursive: true, force: true, maxRetries: 3 })
}
