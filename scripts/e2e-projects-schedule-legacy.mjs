#!/usr/bin/env node
/** Q22、Q72、Q73 两代宿主交替编辑。只操作合成工作台、项目公开入口和日程页面。
 * 同步对象只留在回环服务内存中。输出程序摘要、步骤判据和收发计数，不导出身份、内容、口令或私有数据。 */
import { randomUUID } from 'node:crypto'
import { mkdtemp, rm } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { startChrome, startDashbord } from './lib/e2e-harness.mjs'
import { openObjectStore } from './lib/e2e-object-store.mjs'
import { connect, editSampleTask } from './lib/project-recovery.mjs'
import { emptyWorkspace, fingerprint, morning, request, stop } from './lib/project-sampling.mjs'

const [currentPath, legacyPath, mode] = process.argv.slice(2)
if (!currentPath || !legacyPath || (mode && mode !== '--queued')) throw new Error('请提供当前宿主和日程 v4 宿主，可选 --queued')
const current = resolve(currentPath)
const legacy = resolve(legacyPath)
const report = { build: await fingerprint(current), previous: await fingerprint(legacy), queued: mode === '--queued', checks: {}, rounds: [] }
// 多端启动时间不同，必须避开自动日计划生成窗口，保证首次发布只包含三个手动时间块。
const env = { TZ: morning(7) }
const children = []
const root = await mkdtemp(join(tmpdir(), 'projects-schedule-legacy-'))
let store, browser

/** 接收 name（固定步骤名）及 ok（布尔结果），无返回值。失败即抛错，不能靠重复写入消除冲突。 */
function check(name, ok) {
  report.checks[name] = ok === true
  if (!report.checks[name]) throw new Error(name)
}

/** 接收 app（独立工作台）、stage（阶段名）、module（通道名）及 idle（是否必须空轮）。
 * 返回通道统计。每轮独占对象服务，出现跳过、警告、冲突或非预期上传时中止。 */
async function sync(app, stage, module = 'schedule', idle = false) {
  const before = store.stats()
  const res = await request(app.api, 'POST', '/api/sync/run', { modules: [module] })
  const row = res.modules?.[module]
  const after = store.stats()
  const entry = { stage, module, pushed: row?.pushed, pulled: row?.pulled, conflicts: row?.conflicts,
    puts: after.puts - before.puts, bytes: after.bytes - before.bytes }
  report.rounds.push(entry)
  check(stage, !!row && !res.error && !res.warnings?.length && !row.error && !row.skipped?.length && row.conflicts === 0)
  if (idle) check(stage + 'Idle', entry.pushed === 0 && entry.pulled === 0 && entry.puts === 0 && entry.bytes === 0)
  return entry
}

/** 接收 app（空白工作台）与 password（随机口令），返回设备标识。已含真实项目或设置不符时拒绝连接。 */
async function setup(app, password) {
  await emptyWorkspace(app.api)
  const features = await request(app.api, 'GET', '/api/features')
  if (!features.some(item => item.id === 'schedule' && item.enabled)) {
    await request(app.api, 'PUT', '/api/features/schedule', { enabled: true })
  }
  return connect(app.api, store.endpoint, password, ['schedule', 'projects'])
}

/** 接收 api（新版工作台请求函数）、project（项目对象）、title（样本标题）、size（段数）与 after（最早可用毫秒数）。
 * 返回原任务、确认输入、回执与预览路径。仅从空档选择未来时段，每段半小时，空档不足直接失败。 */
async function arrange(api, project, title, size, after = 0) {
  const task = await request(api, 'POST', '/api/projects-hub/' + encodeURIComponent(project.id) + '/tasks', {
    title, status: 'todo', operation_id: randomUUID(), remind_minutes: -1, work: { timing: { minutes: size * 30 } },
  })
  const path = '/api/projects-hub/tasks/' + encodeURIComponent(task.id) + '/today'
  const query = { project_id: project.id, expected_updated_at: task.updated_at }
  const day = await request(api, 'POST', path, query)
  const selected = []
  for (const slot of day.free) {
    // 单段必须排在双段之后。否则刚好半小时的空档会让按时间排序的第二个移除按钮指向另一任务。
    for (let t = Math.max(after, Date.parse(slot.start)); t + 1800000 <= Date.parse(slot.end) && selected.length < size; t += 3600000) {
      selected.push({ start: new Date(t).toISOString(), end: new Date(t + 1800000).toISOString() })
    }
  }
  check('room' + size, selected.length === size && Date.parse(selected[0].start) > Date.now())
  const booking = { ...query, operation: day.operation, selected }
  const saved = await request(api, 'POST', path, booking)
  check('booked' + size, saved.saved && saved.ref === task.id && saved.existing?.length === size && saved.remaining === 0)
  return { task, path, booking, saved }
}

/** 接收 app（浏览器目标工作台）、stage（步骤名）、date（规划日期）和 actions（每次点击前后的锁定数、块数及按钮）。
 * 返回完成信号。只通过真实页面编辑；每个动作等待界面回读，不能把上一窗口的本地状态当作同步成功。 */
async function editDay(app, stage, date, actions) {
  const page = await browser.tab(app.base + '/#schedule/today', { wait: 0 })
  try {
    check(stage + 'Page', await page.until('!!document.querySelector("button[aria-label=前一天]")', 10000))
    const shown = await page.eval('document.querySelector("button[aria-label=前一天]").nextElementSibling.textContent')
    if (shown !== date) await page.eval('document.querySelector("button[aria-label=' + (shown < date ? '后一天' : '前一天') + ']").click()')
    for (const [i, [count, locked, title, index]] of actions.entries()) {
      const expected = 'document.querySelectorAll("button[title=复制时间块]").length === ' + count +
        ' && document.querySelectorAll("button[title=解锁时间块]").length === ' + locked
      check(stage + 'View' + i, await page.until(expected, 7000))
      if (title) await page.eval('document.querySelectorAll(' + JSON.stringify('button[title="' + title + '"]') + ')[' + index + '].click()')
    }
  } finally {
    await page.close()
  }
}

/** 无参数，依次运行两端交错写入、旧库原地升级与第三端冷启动。无业务返回值，任一检查失败立即抛错，不切换到外部服务。 */
async function run() {
  check('different', report.build !== report.previous)
  const password = randomUUID()
  store = await openObjectStore()
  const a = await startDashbord(current, join(root, 'a'), children, env)
  const oldDir = join(root, 'b')
  const oldIndex = children.length
  const b = await startDashbord(legacy, oldDir, children, env)
  const first = await setup(a, password)
  const second = await setup(b, password)
  check('devices', !!first && !!second && first !== second)
  const project = await request(a.api, 'POST', '/api/projects-hub/empty', { name: '混合版本核对', operation_id: randomUUID() })
  const pair = await arrange(a.api, project, '段数核对', 2)
  const single = await arrange(a.api, project, '来源核对', 1, Date.parse(pair.saved.existing[1].end))
  const date = pair.saved.date
  check('sameDay', date === single.saved.date && Date.parse(pair.saved.existing[1].end) <= Date.parse(single.saved.existing[0].start))
  check('published', (await sync(a, 'publish')).pushed === 3)
  const imported = await sync(b, 'legacyRead')
  check('legacyProjection', imported.pulled === 3 && imported.pushed === 3)
  const echoed = await sync(a, 'firstEcho')
  check('echoStops', echoed.pushed === 0 && echoed.bytes === 0)
  browser = await startChrome(process.env.CHROME || 'google-chrome-stable', root, children)
  // 旧端解锁首段和单段。两个目标都必须发生业务修改，避免只验证旧格式原样回传。
  await editDay(b, 'old', date, [[3, 3, '解锁时间块', 0], [3, 2, '解锁时间块', 1], [3, 1]])
  check('legacyEdits', (await sync(b, 'legacyWrite')).pushed === 2)
  if (report.queued) {
    // 旧端把首段重新锁定，发布第二批日志后新端才上线。中间版本不能抢占第二批的时钟。
    await editDay(b, 'relockOld', date, [[3, 1, '锁定时间块', 0], [3, 2]])
    check('queuedLock', (await sync(b, 'legacyRelock')).pushed === 1)
  }
  const merged = await sync(a, 'preserve')
  check('enriched', merged.pulled === (report.queued ? 3 : 2) && merged.pushed === 2)
  await sync(b, 'legacyAck')
  await sync(a, 'lastEcho')
  await sync(b, 'oldQuiet', 'schedule', true)
  await sync(a, 'newQuiet', 'schedule', true)

  // 先验证两个原始回执仍可补发，再分别只改变任务版本和段数。两个拒绝条件不能互相掩盖。
  for (const [i, item] of [pair, single].entries()) {
    const replay = await request(a.api, 'POST', item.path, item.booking)
    check('unchanged' + i, replay.saved && replay.existing.length === item.saved.existing.length &&
      replay.existing.every((slot, n) => slot.id === item.saved.existing[n].id))
  }
  const updated = await editSampleTask(a.api, single.task, { title: '来源核对改名' })
  const revision = { project_id: project.id, expected_updated_at: updated.updated_at }
  const updatedDay = await request(a.api, 'POST', single.path, revision)
  check('newRevision', updated.updated_at !== single.task.updated_at && updatedDay.existing?.length === 1 &&
    updatedDay.existing[0].id === single.saved.existing[0].id)
  const changed = { ...single.booking, ...revision }
  check('version', (await a.api('POST', single.path, changed)).status === 409)
  if (report.queued) {
    // 旧端先解锁两段，再移除尾段。新端一次拉取两批，只有仍存在的首段应补发确认信息。
    await editDay(a, 'seenRelock', date, [[3, 2]])
    await editDay(b, 'unlockPair', date, [[3, 2, '解锁时间块', 0], [3, 1, '解锁时间块', 0], [3, 0]])
    check('twoUnlocks', (await sync(b, 'legacyUnlockPair')).pushed === 2)
    await editDay(b, 'removeTail', date, [[3, 0, '移除时间块', 1], [2, 0]])
    check('oneRemoval', (await sync(b, 'legacyRemove')).pushed === 1)
    const removal = await sync(a, 'receiveRemoval')
    check('noRevival', removal.pulled === 3 && removal.pushed === 1)
    await editDay(a, 'afterRemoval', date, [[2, 0]])
  } else {
    await editDay(a, 'new', date, [[3, 1, '移除时间块', 1], [2, 0]])
  }
  const partial = { ...pair.booking, selected: pair.booking.selected.slice(0, 1) }
  check('size', (await a.api('POST', pair.path, partial)).status === 409)
  const day = await request(a.api, 'POST', pair.path, { project_id: project.id, expected_updated_at: pair.task.updated_at })
  check('keptFirst', day.existing.length === 1 && day.existing[0].id === pair.saved.existing[0].id && day.remaining === 30)

  // 升级前关闭旧进程。新端发送的后续锁定动作应携带完整关联，升级端与新工作台均不得回传旧投影。
  await stop(children[oldIndex])
  const upgraded = await startDashbord(current, oldDir, children, env)
  check('sameDevice', (await request(upgraded.api, 'GET', '/api/sync/status')).device_id === second)
  await editDay(a, 'lock', date, [[2, 0, '锁定时间块', 0], [2, 1, '锁定时间块', 0], [2, 2]])
  check('relocked', (await sync(a, 'publishAfterUpgrade')).pushed === (report.queued ? 2 : 3))
  await sync(a, 'publishProjects', 'projects')
  const cold = await startDashbord(current, join(root, 'cold'), children, env)
  const third = await setup(cold, password)
  check('coldIdentity', !!third && third !== second && third !== first)
  for (const [app, stage] of [[upgraded, 'upgrade'], [cold, 'cold']]) {
    const result = await sync(app, stage + 'Blocks')
    check(stage + 'Silent', result.pulled >= 2 && result.pushed === 0 && result.bytes === 0)
    await sync(app, stage + 'Tasks', 'projects')
    await editDay(app, stage, date, [[2, 2]])
    const plan = await request(app.api, 'GET', '/api/projects-hub/' + encodeURIComponent(project.id) + '/plan')
    for (const [i, item] of [pair, single].entries()) {
      const task = plan.tasks.find(row => row.id === item.task.id)
      const query = { project_id: project.id, expected_updated_at: task.updated_at }
      const preview = await request(app.api, 'POST', item.path, query)
      check(stage + 'Link' + i, preview.existing.length === 1 && preview.existing[0].id === item.saved.existing[0].id)
      const retry = await app.api('POST', item.path, { ...(i === 0 ? partial : changed), ...query })
      check(stage + 'Reject' + i, retry.status === 409)
    }
  }
  for (const [app, stage] of [[a, 'a'], [upgraded, 'b'], [cold, 'c']]) {
    await sync(app, stage + 'Final', 'schedule', true)
    await sync(app, stage + 'PlanFinal', 'projects', true)
  }
}

try {
  await run()
  report.passed = true
} catch {
  report.passed = false
} finally {
  report.browserErrors = browser?.errors.length
  browser?.close()
  await Promise.all(children.reverse().map(stop))
  await store?.close()
  await rm(root, { recursive: true, force: true, maxRetries: 3 })
}
report.passed &&= report.browserErrors === 0
console.log(JSON.stringify(report))
if (!report.passed) process.exitCode = 1
