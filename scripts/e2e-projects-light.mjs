#!/usr/bin/env node
/** Phase 9 轻量项目联验。只经本次临时宿主的公开接口创建合成数据，不绑定仓库和部署。
 * 项目及计划仍走原有同步登记。临时目录和脱敏报告属于本机验收记录，不加入用户同步或备份。 */
import assert from 'node:assert/strict'
import { mkdtemp, rm } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { startDashbord } from './lib/e2e-harness.mjs'
import { emptyWorkspace, fingerprint, request, stop } from './lib/project-sampling.mjs'

/** 接收 api（临时宿主请求函数）、base（项目公开前缀）、id（项目标识）和 visible（预期可见性布尔值）。
 * 返回回收中的批次标识或空串。目录、跨项目任务和回收站必须相互一致，任一视图丢失、重复或泄露任务都中止。 */
async function checkVisibility(api, base, id, visible) {
  const page = await request(api, 'GET', base + 'list-page?view=summary')
  const all = await request(api, 'GET', base + 'tasks?status=all')
  const bin = await request(api, 'GET', base + 'recycled-projects')
  assert.ok(!page.next && !bin.more, '独立工作台不应出现第二页')
  assert.equal(page.items.length, visible ? 1 : 0)
  assert.equal(all.tasks.length, visible ? 2 : 0)
  assert.equal(bin.items.length, visible ? 0 : 1)
  if (visible) {
    const item = page.items[0]
    assert.ok(item.id === id && !item.local_dir && !item.repo_remote && !item.github_repo, '项目标识或仓库绑定发生变化')
    assert.ok(all.tasks.every(task => task.project_id === id), '任务归属发生变化')
    assert.equal(new Set(all.tasks.map(task => task.id)).size, 2)
    return ''
  }
  const row = bin.items[0]
  assert.ok(row.id === id && row.batch, '回收站批次不完整')
  assert.equal(Date.parse(row.expires_at) - Date.parse(row.recycled_at), 30 * 86400000)
  return row.batch
}

/** 接收 api（临时宿主请求函数）及 base（项目公开前缀字符串）。无返回值。
 * 已禁用时读写都必须由宿主拒绝。仅检查 409 可能把业务版本冲突误判为禁用保护，因此同时核对模块和错误代码。 */
async function checkDisabled(api, base) {
  const create = { name: '停用期间禁止创建', operation_id: '00000071-0001-4000-8000-000000000002' }
  for (const response of [await api('GET', base + 'recycled-projects'), await api('POST', base + 'empty', create)]) {
    assert.equal(response.status, 409)
    assert.ok(response.json?.error === 'module_disabled' && response.json.module === 'projects', '项目停用未拦截请求')
  }
}

/** 接收 api（请求函数）、path（当前项目路径字符串）、id（本轮项目标识）与 batch（预期批次，首次为空串）。
 * 返回经范围校验的确认参数。每次重新预览，禁止拿过期令牌尝试其他目标，登记未完成也不能视为成功。 */
async function changeBatch(api, path, id, batch) {
  const preview = await request(api, 'GET', path + 'recycle/preview')
  assert.ok(preview.token && preview.id === id && (preview.batch ?? '') === batch, '预览与目标批次不一致')
  assert.ok(preview.tasks === 2 && preview.milestones === 1 && !preview.changed && !preview.active, '回收范围发生变化')
  // 宿主可以不提供部署摘要。此时只测项目本身的可逆操作，不推断外部实例状态，也不执行永久清理。
  if (preview.deployment) assert.equal(preview.deployment.instances, 0)
  const input = { action: batch ? 'restore' : 'recycle', token: preview.token, batch }
  const receipt = await request(api, 'POST', path + 'recycle/project', input)
  assert.ok(receipt.ok && !receipt.warning && !receipt.sync_pending, '回收或恢复未完成登记')
  return input
}

/** 接收 binary（本次验收程序的绝对路径字符串）、dir（独立数据目录字符串）和 children（待清理进程数组）。
 * 返回只含计数和状态的报告。操作号重放、过期预览、重启持久化或恢复后的关联不一致时抛错，由入口回收进程。 */
async function exercise(binary, dir, children) {
  const { api } = await startDashbord(binary, dir, children)
  const base = await emptyWorkspace(api)
  const input = { name: '轻量项目联验', operation_id: '00000071-0001-4000-8000-000000000001' }
  const project = await request(api, 'POST', base + 'empty', input)
  const replay = await request(api, 'POST', base + 'empty', input)
  assert.ok(project.id && project.id === replay.id && project.name === input.name, '重复创建未返回同一项目')
  const path = base + encodeURIComponent(project.id) + '/'
  const milestone = await request(api, 'POST', path + 'milestones', { title: '首期交付', remind_minutes: -1 })
  assert.ok(milestone.id && milestone.project_id === project.id, '里程碑未归属本项目')
  const task = { title: '准备材料', milestone_id: milestone.id, status: 'todo', remind_minutes: -1,
    operation_id: '00000071-0002-4000-8000-000000000001' }
  const parent = await request(api, 'POST', path + 'tasks', task)
  const retry = await request(api, 'POST', path + 'tasks', task)
  assert.ok(parent.id && parent.id === retry.id && parent.number === 1, '任务重试未复用首条记录')
  const stale = await request(api, 'GET', path + 'recycle/preview')
  assert.ok(stale.id === project.id && stale.token && stale.tasks === 1 && !stale.batch, '初次预览范围错误')
  const child = await request(api, 'POST', path + 'tasks', { ...task, title: '核对清单',
    work: { parent_task_id: parent.id }, operation_id: '00000071-0002-4000-8000-000000000002' })
  assert.ok(child.id && child.number === 2 && child.work?.parent_task_id === parent.id, '创建子任务失败')

  // 模拟预览后其他窗口补入任务。范围扩大必须重新确认，旧令牌不能带走新成员。
  const rejected = await api('POST', path + 'recycle/project', { action: 'recycle', token: stale.token, batch: '' })
  assert.equal(rejected.status, 409)
  await checkVisibility(api, base, project.id, true)
  await changeBatch(api, path, project.id, '')
  const batch = await checkVisibility(api, base, project.id, false)
  await request(api, 'PUT', '/api/features/projects', { enabled: false })
  await checkDisabled(api, base)

  // 旧进程完全退出才可在同一临时目录启动新进程，避免双写或从内存读到上次的预览。
  await stop(children[0])
  const { api: fresh } = await startDashbord(binary, dir, children)
  await checkDisabled(fresh, base)
  await request(fresh, 'PUT', '/api/features/projects', { enabled: true })
  assert.ok(await checkVisibility(fresh, base, project.id, false) === batch, '重启后回收批次已变化')
  const restored = await changeBatch(fresh, path, project.id, batch)
  const duplicate = await fresh('POST', path + 'recycle/project', restored)
  assert.equal(duplicate.status, 409)
  await checkVisibility(fresh, base, project.id, true)
  const plan = await request(fresh, 'GET', path + 'plan')
  assert.ok(plan.milestones.length === 1 && plan.milestones[0].id === milestone.id &&
    plan.milestones[0].title === milestone.title, '里程碑未完整恢复')
  assert.equal(plan.tasks.length, 2)
  for (const expected of [parent, child]) {
    const row = plan.tasks.find(item => item.id === expected.id)
    assert.ok(row && row.project_id === project.id && row.milestone_id === milestone.id &&
      row.number === expected.number && row.title === expected.title && row.status === expected.status &&
      row.work?.parent_task_id === expected.work?.parent_task_id, '恢复后任务内容或关联不一致')
  }
  return { tasks: plan.tasks.length, milestones: plan.milestones.length, retentionDays: 30,
    stalePreview: rejected.status, repeatedRestore: duplicate.status, disabledBeforeAndAfterRestart: true }
}

const binary = resolve(process.argv[2] || 'bin/dashbord')
const build = await fingerprint(binary)
const dir = await mkdtemp(join(tmpdir(), 'projects-light-'))
const children = []
try {
  const result = await exercise(binary, dir, children)
  console.log(JSON.stringify({ version: 1, build, ...result, passed: true }))
} finally {
  await Promise.all(children.map(stop))
  await rm(dir, { recursive: true, force: true, maxRetries: 3 })
}
