/** Projects V2 的恢复演练仅面向合成工作台。所有标识、确认令牌和保护副本均留在本次临时环境，报告只保留计数。 */
import assert from 'node:assert/strict'
import { randomUUID } from 'node:crypto'
import { request } from './project-sampling.mjs'

const sync = '/api/sync/'

/** 接收 api（已核对范围的临时工作台请求函数）、endpoint（回环对象服务地址）、passphrase（临时口令）和 modules（所需通道的字符串数组）。
 * 默认仅打开项目通道，文档演练同时打开笔记。返回设备标识，设置失败、设备身份缺失或已有后台同步时中止。 */
export async function connect(api, endpoint, passphrase, modules = ['projects']) {
  const settings = await request(api, 'GET', sync + 'settings')
  assert.ok(settings.modules && modules.every(id => Object.hasOwn(settings.modules, id)), '宿主未登记所需同步通道')
  for (const id of Object.keys(settings.modules)) settings.modules[id] = modules.includes(id)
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

/** 接收 api（设备请求函数）、task（本端当前任务对象）和 patch（任务字段变更对象）。
 * 返回保存后的任务，版本过期立即失败。只回传允许编辑的业务字段，避免把派生状态写回任务。 */
export async function editSampleTask(api, task, patch) {
  const { title, priority, status, milestone_id, remind_minutes, updated_at } = task
  return request(api, 'PUT', '/api/projects-hub/tasks/' + encodeURIComponent(task.id), {
    project_id: task.project_id, title, priority, status, milestone_id, remind_minutes, expected_updated_at: updated_at, ...patch,
  })
}

/** 接收 api（设备请求函数）、input（已选来源）、label（候选标签前缀字符串），返回唯一候选的恢复请求。
 * 仅允许在本用例的四条记录中选择，缺项或出现同名候选时拒绝自动选择。 */
async function select(api, input, label) {
  const page = await request(api, 'POST', sync + 'restore/selection/options', input)
  const options = page.items.filter(item => item.label.startsWith(label))
  assert.ok(!page.more && options.length === 1 && options[0].ref, '无法唯一确定恢复对象')
  return { ...input, choice: options[0].ref }
}

/** 接收 api（乙端临时请求函数）、input（来源与选择）、preview 和 apply（路由字符串）、stats（对象请求计数函数）。
 * 返回空。切换目录后若旧令牌仍可用、请求了新目录或切回后能重放，立即中止。设置由临时工作台保管，报告不输出配置。 */
async function rejectMovedSource(api, input, preview, apply, stats) {
  const { preview_token } = await request(api, 'POST', sync + preview, input)
  assert.ok(preview_token, '未取得切换目录前的预览确认')
  const confirmed = { ...input, preview_token }
  const cfg = await request(api, 'GET', sync + 'settings')
  assert.ok(!cfg.enabled && cfg.prefix === 'project-test', '仅允许切换临时演练目录')
  try {
    await request(api, 'PUT', sync + 'settings', { ...cfg, prefix: cfg.prefix + '-moved' })
    const before = stats().requests
    assert.equal((await api('POST', sync + apply, confirmed)).status, 409, '切换目录后仍接受旧预览')
    assert.equal(stats().requests, before, '使用旧确认访问了新的存储位置')
  } finally {
    await request(api, 'PUT', sync + 'settings', cfg)
  }
  assert.equal((await api('POST', sync + apply, confirmed)).status, 409, '恢复原目录后旧确认仍能重放')
}

/** 接收 api（设备请求函数）、input（来源与选择）、scope（恢复粒度字符串）、count（预期记录数）及 stats（对象请求计数函数）。
 * change（预期差异类型字符串）默认要求存在替换，空工作台恢复不可变历史时要求新增。
 * 返回已还原记录数。先验证缺少确认会拒绝，再检查实际差异、一次性确认及重放保护。失败不尝试扩大范围。 */
export async function restore(api, input, scope, count, stats, change = 'replace') {
  const local = scope === 'local'
  const full = scope === 'device'
  const partial = !!input.choice
  const preview = partial ? 'restore/selection/preview' : local ? 'restore/local/preview' : 'restore/preview'
  const apply = partial ? 'restore/selection/apply' : local ? 'restore/local/apply'
    : full ? 'backups/restore' : 'snapshots/restore'
  assert.equal((await api('POST', sync + apply, input)).status, 428, scope + ' 缺少确认时应拒绝')
  if (!local) await rejectMovedSource(api, input, preview, apply, stats)
  const report = await request(api, 'POST', sync + preview, input)
  const item = report.modules[0]
  assert.ok(report.preview_token && report.modules.length === 1 && item.id === 'projects' &&
    !item.missing && item.records === count && item.detail && !item.detail.blockers?.length &&
    item.detail.rows.some(row => row[change] > 0), scope + ' 预览范围或差异不符')
  const confirmed = { ...input, preview_token: report.preview_token }
  const reply = await request(api, 'POST', sync + apply, confirmed)
  if (full) assert.ok(reply.ok && Object.keys(reply.results).length === 1, '整机恢复范围超出选择')
  const result = full ? reply.results.projects : reply
  assert.ok(result.Restored === count && !result.Skipped && !result.Warnings?.length, scope + ' 存在缺项')
  assert.equal((await api('POST', sync + apply, confirmed)).status, 409, scope + ' 重复确认未被拒绝')
  return result.Restored
}

/** 接收 api（乙端请求函数）、sample（初始快照期望值）、final（确认冲突后的期望值）、verify（计划回读函数）、
 * edit（任务写入函数）和 stats（对象请求计数函数）。返回时间点、本机保护副本与局部恢复的记录数。任何越界、无效来源或关联丢失均抛错。 */
export async function recoverPlans(api, sample, final, verify, edit, stats) {
  const { path } = sample
  const { snapshots } = await request(api, 'GET', sync + 'snapshots?module=projects')
  assert.ok(snapshots.length === 1 && snapshots[0].module === 'projects' && snapshots[0].key, '初次同步未生成唯一时间点')
  const point = { key: snapshots[0].key, module: 'projects' }
  // 取得预览之后另一个编辑先落库。拒绝旧确认时必须保留该编辑，随后生成的保护副本也必须包含它。
  const preview = await request(api, 'POST', sync + 'restore/preview', point)
  assert.ok(preview.preview_token, '未发放预览确认')
  const edited = { ...final, title: '预览后改动' }
  await edit(api, await verify(api, path, final), { title: edited.title })
  const stale = await api('POST', sync + 'snapshots/restore', { ...point, preview_token: preview.preview_token })
  assert.equal(stale.status, 409, '恢复未识别预览后的编辑')
  await verify(api, path, edited)
  const snapshot = await restore(api, point, 'snapshot', 4, stats)
  await verify(api, path, sample)

  // 第一次回退前只有一份本机现场。先核对所属模块和数量，不能用当前时间猜测应该恢复哪份。
  const before = stats()
  const catalog = await request(api, 'GET', sync + 'restore/local?list=1')
  const entry = catalog.entries[0]
  assert.ok(!catalog.paused && !catalog.invalid && !catalog.next && catalog.entries.length === 1 &&
    entry.id && entry.module === 'projects' && !entry.pending && entry.count === 4, '本机安全副本不完整')
  const local = await restore(api, { key: entry.id, module: 'projects' }, 'local', 4, stats)
  await verify(api, path, edited)
  const localRequests = stats().requests - before.requests
  assert.equal(localRequests, 0, '本机保护副本恢复不应依赖对象存储')

  // 新增可区分的本机状态。单项恢复只替换父任务，项目恢复需要同时替换里程碑下的另一条任务。
  const plan = await request(api, 'GET', path + 'plan')
  const child = plan.tasks.find(item => item.id === sample.child)
  await edit(api, child, { priority: 2 })
  const single = await restore(api, await select(api, point, '任务 #1 · 初稿'), 'task', 1, stats)
  await verify(api, path, { ...sample, childPriority: 2 })
  const project = await restore(api, await select(api, point, '项目 · 双端联验'), 'project', 4, stats)
  await verify(api, path, sample)
  return { snapshot, local, single, project, staleStatus: stale.status, localRequests }
}

/** 接收 a（甲端请求函数）、b（乙端请求函数）、final（确认后的计划快照）、verify（计划回读函数）和 stats（对象请求计数函数）。
 * 返回从甲端整机备份恢复到乙端的项目记录数。只勾选项目，不能替换接收方的其它模块或设备授权。 */
export async function recoverDevice(a, b, final, verify, stats) {
  const backup = await request(a, 'POST', sync + 'backups', { force: true })
  assert.ok(backup.ok && backup.key && !backup.skipped, '未生成新的整机备份')
  const count = await restore(b, { key: backup.key, modules: ['projects'] }, 'device', 4, stats)
  await verify(b, final.path, final)
  return count
}
