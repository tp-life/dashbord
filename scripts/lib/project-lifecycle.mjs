/** 回收、并发编辑与永久清理联验。只在合成工作台操作，使用公开项目和同步接口。
 * 所有业务记录沿用 projects 通道。设备确认、清理凭证及临时口令不进入报告或用户备份。 */
import assert from 'node:assert/strict'
import { request } from './project-sampling.mjs'

/** 接收 api（工作台请求函数）、sample（项目样本）、kind（实体类型）、id（原始标识）。
 * 返回当前任务或里程碑。必须从当前可见的项目中按原标识唯一定位，缺失或重复时中止。 */
async function current(api, sample, kind, id) {
  const plan = await request(api, 'GET', sample.path + 'plan')
  const matches = plan[kind + 's'].filter(row => row.id === id && row.project_id === sample.project)
  assert.equal(matches.length, 1, '计划成员缺失或重复')
  return matches[0]
}

/** 接收 api（工作台请求函数）、sample（项目样本）、kind（实体类型）和 id（标识字符串）。
 * 回收指定版本并检查原请求重放，无返回值。跳过登记、回执丢失或重放成功时抛错。 */
async function recycle(api, sample, kind, id) {
  const row = await current(api, sample, kind, id)
  const params = new URLSearchParams({ project_id: sample.project, expected_updated_at: row.updated_at })
  const path = '/api/projects-hub/' + kind + 's/' + encodeURIComponent(id) + '/recycle?' + params
  const result = await request(api, 'POST', path)
  assert.ok(result.ok && !result.sync_pending && !result.warning, '单项回收未完成登记')
  assert.equal((await api('POST', path)).status, 409, '旧回收请求未失效')
}

/** 接收 api（工作台请求函数）、sample（项目样本）和 id（目标字符串）。
 * 返回本端唯一的回收项。回收后仍出现在计划、没有批次或回收站有其他记录时失败。 */
async function hidden(api, sample, id) {
  const bin = await request(api, 'GET', sample.path + 'recycle')
  assert.ok(!bin.more && bin.items.length === 1 && bin.items[0].id === id, '回收项缺失或超出范围')
  const item = bin.items[0]
  const plan = await request(api, 'GET', sample.path + 'plan')
  assert.ok(item.lifecycle.batch && !plan[item.kind + 's'].some(row => row.id === id), '回收项仍可见')
  return item
}

/** 接收 api（工作台请求函数）、sample（项目样本）和 item（本端回收项）。
 * 恢复本轮回收项，无返回值。遇到未登记或服务错误时中止。 */
async function restore(api, sample, item) {
  const body = { kind: item.kind, id: item.id, batch: item.lifecycle.batch, expected_updated_at: item.updated_at }
  const result = await request(api, 'POST', sample.path + 'recycle/restore', body)
  assert.ok(result.ok && !result.sync_pending && !result.warning, '单项恢复未完成登记')
}

/** 接收 api（临时工作台请求函数）、sample（上游项目样本）、id（任务标识）及 inspect（回收期间异步检查函数）。
 * 返回恢复完成信号。只恢复本次回收的批次，检查失败或版本不符时中止，本轮临时目录由调用方清理。 */
export async function cyclePrerequisite(api, sample, id, inspect) {
  await recycle(api, sample, 'task', id)
  const item = await hidden(api, sample, id)
  await inspect()
  await restore(api, sample, item)
}

/** 接收 a、b（甲乙请求函数）、sample（样本）、run（交换函数）及 edit（任务编辑函数）。
 * 返回两轮编辑保留情况。两端只执行手动同步，交换首个发布者以覆盖先收到正文和先收到回收两种顺序。 */
async function mergeRecycles(a, b, sample, run, edit) {
  let previous
  for (const first of ['edit', 'recycle']) {
    const title = first === 'edit' ? '编辑先到' : '回收先到'
    await edit(a, await current(a, sample, 'task', sample.child), { title })
    await recycle(b, sample, 'task', sample.child)
    const start = await hidden(b, sample, sample.child)
    if (previous) {
      assert.ok(start.lifecycle.batch !== previous.batch && start.lifecycle.revision === 3, '复用了首次回收的批次')
      assert.equal((await b('POST', sample.path + 'recycle/restore', previous)).status, 409, '旧批次恢复覆盖了新回收')
    }
    const [left, right] = first === 'edit' ? [a, b] : [b, a]
    await run(left, first + '-first')
    await run(right, first + '-merge')
    await run(left, first + '-read')
    for (const api of [a, b]) {
      const item = await hidden(api, sample, sample.child)
      assert.ok(item.lifecycle.batch === start.lifecycle.batch && item.number === 2, '合并改变了回收身份')
      assert.equal(item.title, title, first + ' 顺序丢失了并发编辑')
    }
    // 由收到回收记录的一端恢复，不能依赖原发起者仍持有编辑前的临时状态。
    previous = { kind: start.kind, id: start.id, batch: start.lifecycle.batch, expected_updated_at: start.updated_at }
    await restore(a, sample, await hidden(a, sample, sample.child))
    await run(a, first + '-restore')
    await run(b, first + '-visible')
    for (const api of [a, b]) {
      const task = await current(api, sample, 'task', sample.child)
      assert.ok(task.title === title && task.number === 2 && task.work?.parent_task_id === sample.parent &&
        task.milestone_id === sample.milestone, '恢复后未保留并发标题或原关联')
    }
  }
  return 2
}

/** 接收 api（设备请求函数），为临时设备打开已配置的项目通道，无返回值。
 * 交换前才开启设备回执。不能连带打开凭据、自动整机备份或其他模块，配置不符直接终止。 */
async function enableReceipts(api) {
  const path = '/api/sync/settings'
  const settings = await request(api, 'GET', path)
  assert.ok(!settings.sync_credentials && !settings.auto_backup_enabled && settings.modules.projects &&
    !Object.entries(settings.modules).some(([id, on]) => id !== 'projects' && on), '临时同步范围被改变')
  await request(api, 'PUT', path, { ...settings, enabled: true })
  const status = await request(api, 'GET', '/api/sync/status')
  assert.ok(status.enabled && !status.running, '无法启用设备回执')
}

/** 接收 api（设备请求函数）和 sample（样本），核对已永久清理的里程碑、任务和回收站，无返回值。
 * 旧快照不能复活里程碑，解绑不得删除子项、修改标题或改变父子关系。任一不符时失败。 */
async function detached(api, sample) {
  const plan = await request(api, 'GET', sample.path + 'plan')
  const bin = await request(api, 'GET', sample.path + 'recycle')
  assert.ok(!bin.more && bin.items.length === 0 && plan.milestones.length === 0, '清理后里程碑重新出现')
  const child = plan.tasks.find(row => row.id === sample.child)
  assert.ok(plan.tasks.length === 2 && plan.tasks.every(row => !row.milestone_id && row.project_id === sample.project) &&
    plan.tasks.some(row => row.id === sample.parent && row.title === sample.title && row.number === 1) &&
    child?.title === '回收先到' && child.number === 2 && child.work?.parent_task_id === sample.parent, '清理改变了无关任务')
}

/** 接收 a、b（甲乙请求函数）、sample（项目样本）、run（同步函数）、edit（编辑函数）和 cold（新设备启动函数）。
 * 返回脱敏计数。先让已知设备落后，再核对两端同意后解绑里程碑，最后用全新设备读取历史数据。 */
export async function exerciseLifecycle(a, b, sample, run, edit, cold) {
  const orders = await mergeRecycles(a, b, sample, run, edit)
  await recycle(a, sample, 'milestone', sample.milestone)
  const entry = await hidden(a, sample, sample.milestone)
  const target = { kind: entry.kind, id: entry.id, batch: entry.lifecycle.batch }
  const path = sample.path + 'recycle/cleanup'
  const preview = path + '?' + new URLSearchParams(target)
  // 乙尚未拉取最后的回收。两端在前面的轮次都发布过修改，因此日志足以证明还存在另一台设备。
  await enableReceipts(a)
  await enableReceipts(b)
  await run(a, 'milestone-a')
  const blocked = await request(a, 'GET', preview)
  assert.ok(!blocked.confirmation && blocked.peers.known === 2 && blocked.peers.missing === 1 &&
    blocked.blockers.includes('upgrade'), '缺少设备确认时仍可清理')
  await run(b, 'milestone-b')
  await run(a, 'receipt-a')
  await run(b, 'receipt-b')
  const other = await hidden(b, sample, sample.milestone)
  assert.ok(other.lifecycle.batch === target.batch, '另一端回收批次不同')
  const ready = await request(a, 'GET', preview)
  assert.ok(ready.confirmation && !ready.blockers.length && ready.peers.verified && ready.peers.known === 2 &&
    ready.detach === 2 && ready.affected === 3, '里程碑清理范围或设备回执不符')
  const body = { ...target, confirmation: ready.confirmation }
  assert.equal((await a('POST', path, target)).status, 400, '缺少二次确认时清理成功')
  const result = await request(a, 'POST', path, body)
  assert.ok(result.ok && !result.warning, '清理未完成登记')
  assert.equal((await a('POST', path, body)).status, 409, '同一清理被重复执行')
  await detached(a, sample)
  assert.equal((await run(a, 'purge-a')).pushed, 3)
  assert.equal((await run(b, 'purge-b')).pulled, 3)
  await detached(b, sample)
  // 新设备没有本机删除历史。必须先取得清理基线，才能安全应用含原里程碑的旧快照及后续日志。
  const c = await cold()
  // 新工作台仍关闭自动同步。手动触发不得跳过删除基线；先验证没有写入，再由临时设备显式开启。
  const failed = await request(c, 'POST', '/api/sync/run', { modules: ['projects'] })
  const denied = failed.modules.projects
  assert.ok(denied.error?.includes('删除基线') && denied.error.includes('启用多端同步') &&
    !denied.error.includes('本机内容') && denied.pushed === 0 && denied.pulled === 0, '未授权设备读入旧记录或误报清理冲突')
  await absent(c)
  await enableReceipts(c)
  const snapshot = await rejectHistory(c)
  await absent(c)
  await run(c, 'cold-c')
  await detached(c, sample)
  for (const [api, stage] of [[a, 'settled-a'], [b, 'settled-b'], [c, 'settled-c']]) {
    await run(api, stage)
    await detached(api, sample)
    const row = await run(api, stage + '-idle')
    assert.ok(!row.pushed && !row.pulled && !row.puts && !row.bytes, '清理后仍有同步写入')
  }
  const whole = await purgeProject(a, b, c, sample, run, cold, snapshot)
  return { orders, known: ready.peers.known, missing: blocked.peers.missing, detached: ready.detach, devices: 4, whole }
}

/** 接收 api（临时工作台请求函数），核对项目、任务与整批回收站均为空，无返回值。
 * 适用于从未写入项目的冷启动设备与清理后的工作台。分页或发现任何残留记录时抛错。 */
async function absent(api) {
  const base = '/api/projects-hub/'
  const list = await request(api, 'GET', base + 'list-page?view=summary')
  const bin = await request(api, 'GET', base + 'recycled-projects')
  const tasks = await request(api, 'GET', base + 'tasks?status=all')
  assert.ok(!list.items.length && !list.next && !bin.items.length && !bin.more && !tasks.tasks.length, '清理后的项目或任务重新出现')
}

/** 接收 api（新设备请求函数）及 snapshot（可选的原始模块时间点对象），返回本次核对的时间点。
 * 未拉取业务数据时就须通过远端基线阻止恢复。缺少明确原因或仍发放确认令牌均中止。 */
async function rejectHistory(api, snapshot) {
  if (!snapshot) {
    const page = await request(api, 'GET', '/api/sync/snapshots?module=projects')
    assert.ok(page.snapshots.length === 1 && page.snapshots[0].key, '无法定位初始时间点')
    snapshot = { module: 'projects', key: page.snapshots[0].key }
  }
  const review = await request(api, 'POST', '/api/sync/restore/preview', snapshot)
  const row = review.modules[0]
  assert.ok(!review.preview_token && row.id === 'projects' && row.records === 4 &&
    row.detail.blockers.some(reason => reason.includes('删除基线')), '旧时间点可以绕过删除基线')
  return snapshot
}

/** 接收 a、b、c（三个工作台请求函数）、sample（样本）、run（交换函数）、cold（新设备函数）、snapshot（清理前的时间点）。
 * 返回整批清理数量及落后设备数。三方未明确确认前拒绝清理，第四台全新设备不得重建已清理的项目或子项。 */
async function purgeProject(a, b, c, sample, run, cold, snapshot) {
  const path = sample.path + 'recycle/'
  // 只在乙的临时库登记一个虚拟本机实例。它不会通过项目通道传到甲，因此必须依赖乙的设备回执。
  const deployment = await request(b, 'POST', '/api/deployments', {
    project_id: sample.project, host_id: '__local__', instance_name: '回收联验', auto_start: false,
  })
  assert.ok(deployment.id && deployment.updated_at && deployment.project_id === sample.project &&
    deployment.host_id === '__local__' && !deployment.auto_start && !deployment.sync_pending, '临时本机关联不符')
  const impact = await request(a, 'GET', path + 'preview')
  assert.ok(impact.token && !impact.batch && impact.tasks === 2 && !impact.milestones &&
    !impact.active && impact.deployment?.instances === 0 && !impact.deployment.jobs, '项目清理范围未核实')
  const changed = await request(a, 'POST', path + 'project', { action: 'recycle', token: impact.token })
  assert.ok(changed.ok && !changed.warning && !changed.sync_pending, '整批回收登记未完成')
  assert.equal((await run(a, 'project-a')).pushed, 1)
  const bin = await request(a, 'GET', path + 'preview')
  assert.ok(bin.batch && bin.id === sample.project, '整批回收没有生成批次')
  const target = { kind: 'project', id: sample.project, batch: bin.batch }
  const query = path + 'cleanup?' + new URLSearchParams(target)
  // 丙已有上一轮有效回执，但尚未看见这次整批回收。旧回执不等于对新范围的同意。
  await run(b, 'project-b')
  await run(b, 'project-receipt-b')
  const lag = await request(a, 'GET', query)
  assert.ok(!lag.confirmation && lag.peers.known === 3 && lag.peers.behind === 1 &&
    lag.blockers.includes('lag'), '落后设备没有阻止整批清理')
  await run(c, 'project-c')
  await run(c, 'project-receipt-c')
  await run(a, 'project-receipt-a')
  const blocked = await request(a, 'GET', query)
  assert.ok(!blocked.confirmation && blocked.peers.known === 3 && !blocked.peers.behind &&
    blocked.peers.unsafe === 1 && blocked.blockers.includes('peer_deployment'), '乙端部署未阻止甲清理')
  const local = await request(b, 'GET', query)
  assert.ok(!local.confirmation && local.blockers.includes('deployment_bound') && local.deployment.instances === 1,
    '回收后丢失了乙端的本机部署关联')
  // 仅撤销本轮登记的实例，按原项目、设备与版本条件删除。没有服务、文件或站点清理操作。
  const expected = new URLSearchParams({
    expected_updated_at: deployment.updated_at, expected_project_id: sample.project, expected_host_id: deployment.host_id,
    cleanup_files: '0', cleanup_service: '0', cleanup_caddy: '0',
  })
  const removed = await request(b, 'DELETE', '/api/deployments/' + encodeURIComponent(deployment.id) + '?' + expected)
  assert.ok(removed.deleted && !removed.sync_pending && !removed.cleanup_warn && !removed.logs?.length, '虚拟实例未安全撤销')
  const stale = await request(a, 'GET', query)
  assert.ok(!stale.confirmation && stale.blockers.includes('peer_deployment'), '未收到新回执却允许清理')
  await run(b, 'unbound-b')
  const ready = await request(a, 'GET', query)
  assert.ok(ready.confirmation && ready.peers.verified && ready.peers.known === 3 && !ready.blockers.length &&
    ready.affected === 3 && ready.tasks === 2 && !ready.milestones, '三端项目范围不一致')
  const body = { ...target, confirmation: ready.confirmation }
  const receipt = await request(a, 'POST', path + 'cleanup', body)
  assert.ok(receipt.ok && !receipt.warning, '项目清理未完成登记')
  assert.equal((await a('POST', path + 'cleanup', body)).status, 409, '项目清理被重复执行')
  assert.equal((await run(a, 'project-purge-a')).pushed, 3)
  await run(b, 'project-purge-b')
  await run(c, 'project-purge-c')

  const d = await cold()
  await enableReceipts(d)
  await rejectHistory(d, snapshot)
  await absent(d)
  await run(d, 'cold-d')
  for (const [api, id] of [[a, 'a'], [b, 'b'], [c, 'c'], [d, 'd']]) {
    await absent(api)
    await run(api, 'final-' + id)
    const idle = await run(api, 'final-idle-' + id)
    assert.ok(!idle.pushed && !idle.pulled && !idle.puts && !idle.bytes, '整批清理后未收敛')
    await absent(api)
  }
  return { affected: ready.affected, behind: lag.peers.behind, bound: blocked.peers.unsafe, known: ready.peers.known }
}

/** 接收 api（临时设备请求函数），返回项目通道尚未送出的条数。设备未启用、正在交换或没有队列信息时中止。 */
async function pendingCount(api) {
  const status = await request(api, 'GET', '/api/sync/status')
  const row = status.modules.find(item => item.module === 'projects')
  assert.ok(status.enabled && !status.running && row?.enabled && Number.isInteger(row.pending_count), '无法确认本机待同步范围')
  return row.pending_count
}

/** 接收 a、b（临时宿主请求函数）、sample（固定样本）、kind（回收类别字符串）及 tools（联验函数集合）。
 * 返回脱敏的离线异议结果。先让甲取得可执行的清理确认，再让乙在不交换日志的情况下恢复或编辑。
 * 甲看不到乙尚未发布的操作。乙重入时必须保留本机原件及待办，不能覆盖甲、复活原身份或静默推进进度。
 * 清理范围、保护结果或提示与预期不符时抛出断言错误。 */
export async function exerciseObjection(a, b, sample, kind, { run, edit, changeProject, stats }) {
  const base = sample.path + 'recycle/'
  const id = kind === 'task' ? sample.child : sample[kind]
  // 乙先贡献一条独立变更，令已知设备数不依赖仅拉取过数据的设备是否已经发布回执。
  await edit(b, await current(b, sample, 'task', sample.parent), { priority: 2 })
  await run(b, 'before-b')
  await run(a, 'before-a')
  await enableReceipts(a)
  await enableReceipts(b)
  if (kind === 'project') await changeProject(a, sample, '')
  else await recycle(a, sample, kind, id)
  await run(a, 'recycled-a')
  await run(b, 'received-b')
  await run(a, 'receipt-a')
  await run(b, 'receipt-b')
  const item = kind === 'project' ? await request(b, 'GET', base + 'preview') : await hidden(b, sample, id)
  const batch = kind === 'project' ? item.batch : item.lifecycle.batch
  const target = { kind, id, batch }
  const query = base + 'cleanup?' + new URLSearchParams(target)
  const ready = await request(a, 'GET', query)
  const affected = { task: 1, milestone: 3, project: 4 }[kind]
  assert.ok(batch && ready.confirmation && ready.peers.known === 2 && ready.peers.verified &&
    !ready.blockers.length && ready.affected === affected, '异议前没有收齐清理许可或范围异常')
  assert.equal(await pendingCount(b), 0, '乙在发布回执时尚有待办')

  // 单任务恢复后继续修改，整批恢复后编辑成员，里程碑则保留回收状态，仅修改即将解绑的任务。
  // 这三个分支分别保护原身份、聚合成员以及清理事务的间接写入。
  const before = stats()
  if (kind === 'project') await changeProject(b, sample, batch)
  if (kind === 'task') await restore(b, sample, item)
  const taskID = kind === 'task' ? sample.child : sample.parent
  const task = await current(b, sample, 'task', taskID)
  const original = await edit(b, task, { title: '回执后离线修改', work: task.work })
  const pending = await pendingCount(b)
  // 任务恢复及编辑按同一身份合并。整批恢复另有一条项目待办，缺少其中任一条都不能继续验证清理。
  assert.ok(pending === (kind === 'project' ? 2 : 1) && original.id === taskID && original.updated_at &&
    original.title === '回执后离线修改' && stats().puts === before.puts, '未能隔离乙端离线修改')
  const result = await request(a, 'POST', base + 'cleanup', { ...target, confirmation: ready.confirmation })
  assert.ok(result.ok && !result.warning, '甲未完成已确认批次的清理')
  assert.equal((await run(a, 'purge-a')).pushed, affected, '甲的墓碑或解绑更新数不符')

  const attempts = []
  for (let n = 0; n < 2; n++) {
    const start = stats()
    const response = await request(b, 'POST', '/api/sync/run', { modules: ['projects'] })
    const row = response.modules?.projects
    const end = stats()
    assert.ok(row?.error?.includes('删除基线') && row.pulled === 0 && row.pushed === 0 && row.conflicts === 0 &&
      end.puts === start.puts && end.bytes === start.bytes, '删除基线未拦截离线异议或仍向云端发布数据')
    assert.equal(await pendingCount(b), pending, '受阻后丢失或重复登记了原待办')
    const local = await current(b, sample, 'task', taskID)
    assert.ok(local.updated_at === original.updated_at && local.title === original.title &&
      local.number === task.number && local.milestone_id === task.milestone_id, '受阻后任务正文、版本或里程碑变化')
    const child = await current(b, sample, 'task', sample.child)
    assert.ok(child.work?.parent_task_id === sample.parent && (kind === 'milestone' ? !child.milestone_id : child.milestone_id === sample.milestone),
      '本机父子关系或里程碑可见性发生变化')
    if (kind === 'milestone') assert.ok((await hidden(b, sample, id)).lifecycle.batch === batch, '原回收批次丢失')
    else await current(b, sample, 'milestone', sample.milestone)
    // 报告只记录计数和分类。原始同步错误可能含对象键，禁止在失败现场直接输出。
    attempts.push({
      puts: end.puts - start.puts, bytes: end.bytes - start.bytes, pending,
      pulled: row.pulled, pushed: row.pushed, conflicts: row.conflicts,
      specific: row.error.includes('本机内容已保留') && row.error.includes('另存离线修改'),
    })
  }
  // 回收期间活动列表刻意隐藏里程碑，即使底层已错误解绑，列表也会显示空值。
  // 在两次失败均已核对后，只在乙恢复原始批次，再核实两条真实关联和离线正文，不向甲同步这次操作。
  if (kind === 'milestone') {
    await restore(b, sample, item)
    const local = await current(b, sample, 'task', sample.parent)
    const child = await current(b, sample, 'task', sample.child)
    assert.ok(local.milestone_id === sample.milestone && child.milestone_id === sample.milestone &&
      local.title === original.title && child.work?.parent_task_id === sample.parent, '恢复原批次后丢失任务关联或离线修改')
  }
  const idle = await run(a, 'unchanged-a')
  assert.ok(!idle.pushed && !idle.pulled && !idle.puts && !idle.bytes, '乙受阻后甲出现额外变更')
  if (kind === 'project') await absent(a)
  else {
    const plan = await request(a, 'GET', sample.path + 'plan')
    if (kind === 'task') assert.ok(plan.tasks.length === 1 && plan.tasks[0].id === sample.parent, '已清理任务复活')
    else assert.ok(!plan.milestones.length && plan.tasks.length === 2 && plan.tasks.every(row => !row.milestone_id), '已清理里程碑复活')
  }
  assert.ok(attempts.every(row => row.specific), '离线异议被混报为连接或版本错误')
  return { kind, affected, pending, attempts }
}
