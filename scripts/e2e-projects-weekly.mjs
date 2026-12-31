#!/usr/bin/env node
/** Q13 在独立工作台经项目页面和宿主周报核对完成量。只归档检查结果，不访问日程私有接口或数据库。 */
import { randomUUID } from 'node:crypto'
import { mkdtemp, rm } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { startDashbord } from './lib/e2e-harness.mjs'
import { emptyWorkspace, fingerprint, morning, request, stop } from './lib/project-sampling.mjs'

/** 接收 name（步骤名字符串）和 ok（布尔断言），无返回值。失败即停止，防止在错误版本上继续写入。 */
function record(name, ok) {
  checks[name] = ok === true
  if (!checks[name]) throw new Error(name)
}

/** 接收 api（宿主请求函数）、day（规划日期字符串）和 count（预期完成任务数），返回周报是否符合预期。
 * 读取错误直接抛出。缺失、重复或失败的来源都不能按零计，防止日程未启用时误判通过。 */
async function matchesWeekly(api, day, count) {
  const report = await request(api, 'GET', '/api/workspace/weekly/current')
  if (!(report.from <= day && day <= report.to)) return false
  for (const [id, expected] of [
    ['projects', { 新建任务: 2, 完成任务: count }],
    ['schedule', { 完成待办: 0, 日程活动: 0 }],
  ]) {
    const sections = report.sections.filter(row => row.module === id)
    if (sections.length !== 1 || sections[0].error) return false
    for (const [label, value] of Object.entries(expected)) {
      const metrics = sections[0].metrics.filter(row => row.label === label)
      if (metrics.length !== 1 || metrics[0].current !== value) return false
    }
  }
  return true
}

/** 无参数，返回完成信号。使用真实时间和同一临时库，排程失败、版本冲突或统计偏差均中断。 */
async function run() {
  const env = { TZ: morning() }
  let { api } = await startDashbord(binary, dir, children, env)
  const root = await emptyWorkspace(api)
  const features = await request(api, 'GET', '/api/features')
  if (!features.some(row => row.id === 'schedule' && row.enabled)) {
    await request(api, 'PUT', '/api/features/schedule', { enabled: true })
  }
  const project = await request(api, 'POST', root + 'empty', { name: '周报核对', operation_id: randomUUID() })
  const tasks = []
  // 用同名任务排除按标题合并的错误。只有第一项分段安排，第二项独立完成。
  for (let i = 0; i < 2; i++) {
    tasks.push(await request(api, 'POST', root + encodeURIComponent(project.id) + '/tasks', {
      title: '同名交付', status: 'todo', remind_minutes: -1, operation_id: randomUUID(), work: { timing: { minutes: 90 } },
    }))
  }
  record('distinct', tasks.every(row => !!row.id && !!row.updated_at) && tasks[0].id !== tasks[1].id)
  const path = root + 'tasks/' + encodeURIComponent(tasks[0].id) + '/today'
  const query = { project_id: project.id, expected_updated_at: tasks[0].updated_at }
  const preview = await request(api, 'POST', path, query)
  // 从公开空档起点按一小时间隔取三段，留足默认缓冲。绝对毫秒可避免宿主和脚本时区不同造成跨日。
  const starts = []
  for (const slot of preview.free) {
    for (let t = Date.parse(slot.start); t + 1800_000 <= Date.parse(slot.end) && starts.length < 3; t += 3600_000) {
      starts.push(t)
    }
  }
  record('preview', !!preview.operation && preview.remaining === 90 && preview.capacity >= 90 && starts.length === 3)
  const selected = starts.map(t => ({ start: new Date(t).toISOString(), end: new Date(t + 1800_000).toISOString() }))
  const booking = { ...query, operation: preview.operation, selected: selected.reverse() }
  for (const [step, body] of [['booked', booking], ['replayed', booking], ['readBack', query]]) {
    const reply = await request(api, 'POST', path, body)
    record(step, reply.ref === tasks[0].id && reply.saved === (body === booking) && reply.remaining === 0 &&
      reply.existing?.length === 3 && reply.existing.every((slot, i) =>
        Date.parse(slot.start) === starts[i] && Date.parse(slot.end) === starts[i] + 1800_000))
  }
  record('planned', await matchesWeekly(api, preview.date, 0))
  // 每次改变状态后用原库启动新进程，避免首页周报的短期缓存污染下一次统计。每步只写一次，不重试冲突。
  for (const [name, index, status, count] of [['finished', 0, 'done', 1], ['sameTitle', 1, 'done', 2], ['reopened', 0, 'todo', 1]]) {
    const task = tasks[index]
    const changed = await request(api, 'PUT', root + 'tasks/' + encodeURIComponent(task.id), {
      project_id: project.id, expected_updated_at: task.updated_at, title: task.title, status, remind_minutes: -1,
    })
    record(name + 'Saved', changed.id === task.id && changed.status === status && !!changed.updated_at)
    tasks[index] = changed
    await stop(children.at(-1))
    api = (await startDashbord(binary, dir, children, env)).api
    record(name, await matchesWeekly(api, preview.date, count))
  }
}

const binary = resolve(process.argv[2] || 'bin/dashbord')
const build = await fingerprint(binary)
const dir = await mkdtemp(join(tmpdir(), 'projects-weekly-'))
const children = []
const checks = {}
try {
  await run()
} catch {
  checks.completed = false
} finally {
  await Promise.all(children.map(stop))
  await rm(dir, { recursive: true, force: true, maxRetries: 3 })
}
const passed = checks.reopened === true && Object.values(checks).every(Boolean)
console.log(JSON.stringify({ version: 1, build, checks, passed }))
if (!passed) process.exitCode = 1
