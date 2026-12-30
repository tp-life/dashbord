#!/usr/bin/env node
/** Q22、Q26 使用临时工作台和两个独立浏览器窗口。只比较项目页面返回的计划及已安排时段，不读日程私有数据。 */
import { randomUUID } from 'node:crypto'
import { mkdtemp, rm } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { startChrome, startDashbord } from './lib/e2e-harness.mjs'
import { emptyWorkspace, fingerprint, request, stop } from './lib/project-sampling.mjs'

/** 无参数，返回当前处于早上八点的整点时区，无异常。只影响临时宿主，避免深夜运行时已经没有空档。
 * IANA 的 Etc/GMT 跟随 POSIX，正号表示西区。保持真实时钟，浏览器仍使用本机时区。 */
function morning() {
  const west = (new Date().getUTCHours() - 8 + 36) % 24 - 12
  return west === 0 ? 'UTC' : 'Etc/GMT' + (west > 0 ? '+' : '') + west
}

/** 接收 api（临时宿主请求函数），返回项目、任务及操作路径。已有数据或创建失败时中止。 */
async function prepare(api) {
  const root = await emptyWorkspace(api)
  const features = await request(api, 'GET', '/api/features')
  if (!features.some(row => row.id === 'schedule' && row.enabled)) {
    await request(api, 'PUT', '/api/features/schedule', { enabled: true })
  }
  const project = await request(api, 'POST', root + 'empty', { name: '计划核对', operation_id: randomUUID() })
  const path = root + encodeURIComponent(project.id) + '/'
  const task = await request(api, 'POST', path + 'tasks', {
    title: '改期样本', operation_id: randomUUID(), status: 'todo', remind_minutes: -1,
    work: { timing: { minutes: 30 } }, due_at: new Date(Date.now() + 48 * 3600_000).toISOString(),
  })
  return { project, task, path, today: root + 'tasks/' + encodeURIComponent(task.id) + '/today' }
}

/** 无参数或返回值。安装窗口内的计数器，延迟指定请求的真实回执。所有写入仍由原页面发送，不能模拟成功。 */
function install() {
  const p = window.timelineProbe = { approvals: 0, bookings: 0 }
  const send = window.fetch.bind(window)
  /** 接收 input（地址或请求）、init（请求配置），返回原响应。网络中断照常抛错，计数不保留请求体。 */
  window.fetch = async (input, init) => {
    const url = new URL(input instanceof Request ? input.url : input, location.href)
    const method = init?.method ?? input.method
    if (method !== 'POST' || url.origin !== location.origin || !/\/(today|plan\/timeline)$/.test(url.pathname)) return send(input, init)
    const body = JSON.parse(init?.body ?? await input.clone().text())
    if (body.confirm) p.approvals++
    if (body.selected) p.bookings++
    const response = await send(input, init)
    const stage = body.confirm ? 'approval' : body.selected ? 'booking' : 'preview'
    if (response.ok && stage === p.delay) {
      // 先收齐响应，确保断网时后端已经处理完请求。让旧回执在恢复后才进入页面的处理函数。
      await response.clone().arrayBuffer()
      p.gate = Promise.withResolvers()
      await p.gate.promise
      p.delay = ''
      p.gate = null
    }
    return response
  }
  /** 接收 text（按钮文字片段），返回匹配的可见按钮。缺失时返回未定义，不触发操作。 */
  p.button = text => [...document.querySelectorAll('button')].find(el => el.getClientRects().length && el.textContent.includes(text))
  /** 接收 text（按钮文字片段），返回是否已点击。选择空档时采用第一个可用时段，禁用按钮不会触发。 */
  p.click = text => {
    const el = p.button(text)
    if (!el || el.matches(':disabled')) return false
    el.click()
    return true
  }
  /** 无参数，尝试切换项目区域并返回是否已进入或已发出切换指令。控件未就绪时返回假。 */
  p.plan = () => {
    if (document.querySelector('[data-task-board]')) return true
    const select = [...document.querySelectorAll('select')].find(el => el.closest('label')?.textContent.includes('项目区域'))
    if (!select) return p.click('计划')
    select.value = 'plan'
    select.dispatchEvent(new Event('change', { bubbles: true }))
    return true
  }
}

/** 接收 app（临时宿主）、browser（浏览器）、data（样本）、checks（检查结果），返回完成信号。
 * 两个窗口分别通过真实按钮安排同一任务。任何检查超时或接口异常即停止，只向外输出固定步骤名和布尔值。 */
async function run(app, browser, data, checks) {
  const { project, task, path, today } = data
  const url = app.base + '/#projects/' + encodeURIComponent(project.id)
  const options = { wait: 0, before: '(' + install.toString() + ')()' }
  const peer = await browser.tab(url, { ...options, isolated: true })
  const tab = await browser.tab(url, options)
  /** 接收 name（步骤名）、expression（布尔表达式）、page（目标标签），无业务返回值，超时抛错。 */
  async function check(name, expression, page = tab) {
    checks[name] = await page.until('((p) => !!p && (' + expression + '))(window.timelineProbe)', 15000) === true
    if (!checks[name]) throw new Error(name)
  }
  /** 接收 name（步骤前缀）和 page（浏览器标签），打开今日预览并选择空档，返回完成信号。缺少空档即失败。 */
  async function choose(name, page = tab) {
    await check(name + 'Slot', 'p.click("＋ ")', page)
    await check(name + 'Ready', 'p.button("确认安排 30 分钟")?.disabled === false', page)
  }
  /** 接收 name（步骤前缀），使用真正的前台标签覆盖当前页面，返回恢复完成信号。未进入后台即失败。 */
  async function hide(name) {
    const other = await browser.tab('about:blank', { wait: 0 })
    try { await check(name + 'Hidden', 'document.hidden') } finally { await other.close() }
    await check(name + 'Visible', '!document.hidden')
  }
  /** 接收 name（步骤前缀）和 cleared（失效判据），返回重连完成信号。即使断言失败也恢复网络。 */
  async function reconnect(name, cleared) {
    await tab.offline(true)
    try { await check(name + 'Offline', '!navigator.onLine && ' + cleared) } finally { await tab.offline(false) }
    await check(name + 'Online', 'navigator.onLine && ' + cleared)
  }
  /** 接收 name（步骤前缀）和 delay（延后交付的阶段名），返回提交预览的完成信号。旧提案仍在时失败。 */
  async function edit(name, delay = '') {
    await check(name + 'Edit', 'p.click("改期样本 · 编辑")')
    await check(name + 'Preview', '(p.delay = ' + JSON.stringify(delay) + ', p.click("预览调整"))')
    if (delay !== 'preview') await check(name + 'Ready', 'p.button("批准 1 项调整")?.disabled === false')
  }
  const cleared = 'p.button("确认安排 0 分钟")?.disabled === true && !p.button("＋ ") && !p.bookings'
  const revoked = '!!p.button("关闭并刷新") && !p.button("批准 1 项调整") && p.button("预览调整")?.disabled === true'
  try {
    await check('plan', 'p.plan()')
    await check('open', 'p.click("加入今日")')
    await choose('first')
    await hide('today')
    await check('hiddenCleared', cleared)
    await check('retry', 'p.click("重新预览")')
    await choose('second')
    await reconnect('today', cleared)
    await check('readAgain', 'p.click("重新预览")')
    await choose('third')
    await request(app.api, 'PUT', '/api/features/schedule', { enabled: false })
    await check('disabled', cleared)
    const query = { project_id: project.id, expected_updated_at: task.updated_at }
    checks.unavailable = (await app.api('POST', today, query)).status === 503
    // 先读取停用状态，再等待恢复通知替换错误。仅等待开关接口返回会抢在窗口收到通知前发起预览。
    await check('disabledRead', 'p.click("重新预览")')
    await check('disabledNotice', cleared + ' && document.body.innerText.includes("日程暂不可用")')
    await request(app.api, 'PUT', '/api/features/schedule', { enabled: true })
    await check('enabled', cleared + ' && document.body.innerText.includes("日程可用性已变化") && p.click("重新预览")')
    await choose('fourth')
    await check('peerPlan', 'p.plan()', peer)
    await check('peerOpen', 'p.click("加入今日")', peer)
    await choose('peer', peer)
    await check('peerSubmit', 'p.click("确认安排 30 分钟")', peer)
    await check('peerSaved', 'p.bookings === 1 && document.body.innerText.includes("已加入今日")', peer)
    await check('peerRevoked', cleared + ' && document.body.innerText.includes("日程已变化")')
    await check('readBooking', 'p.click("重新预览")')
    await check('booked', 'document.body.innerText.includes("尚未安排 0 分钟") && p.click("关闭")')
    const before = await request(app.api, 'POST', today, query)

    await check('chart', 'p.click("计划甘特图")')
    await edit('read', 'preview')
    await check('delayed', '!!p.gate')
    await hide('chart')
    await check('release', revoked + ' && (p.gate.resolve(), true)')
    await check('lateIgnored', '!p.gate && !p.approvals && ' + revoked + ' && p.click("关闭并刷新")')
    await edit('review')
    await reconnect('review', revoked)
    await check('reviewDiscarded', '!p.approvals && p.click("关闭并刷新")')
    await edit('save', 'approval')
    const dates = await tab.eval('[...document.querySelectorAll(\'[role="dialog"] input[type="date"]\')].map(el => el.value)')
    await check('approve', 'p.click("批准 1 项调整")')
    await check('persisted', '!!p.gate && p.approvals === 1')
    await reconnect('save', revoked)
    await check('uncertain', 'document.body.innerText.includes("未确认本次改期结果") && (p.gate.resolve(), true)')
    await check('refresh', '!p.gate && ' + revoked + ' && p.click("关闭并刷新")')
    const plan = await request(app.api, 'GET', path + 'plan')
    const updated = plan.tasks.find(row => row.id === task.id)
    const span = updated.work.plan_span
    checks.changed = dates.length === 2 && span?.start === dates[0] && span.end === dates[1] &&
      updated.work.timing.minutes === 30 && Date.parse(updated.due_at) === Date.parse(task.due_at)
    checks.stale = (await app.api('POST', today, query)).status === 409
    const after = await request(app.api, 'POST', today, { ...query, expected_updated_at: updated.updated_at })
    // 不用总时长代替两个端点的逐项比对，避免把同一天内的平移判为成功。
    checks.preserved = before.existing.length === 1 && after.existing.length === 1 && after.remaining === 0 &&
      ['start', 'end'].every(key => Date.parse(before.existing[0][key]) === Date.parse(after.existing[0][key]))
    await check('noReplay', 'p.approvals === 1 && !p.bookings && !p.button("关闭并刷新")')
  } finally {
    await tab.close()
    await peer.close()
  }
}

const binary = resolve(process.argv[2] || 'bin/dashbord')
const build = await fingerprint(binary)
const dir = await mkdtemp(join(tmpdir(), 'projects-timeline-'))
const children = []
const checks = {}
let browser
try {
  const app = await startDashbord(binary, join(dir, 'data'), children, { TZ: morning() })
  const data = await prepare(app.api)
  browser = await startChrome(process.env.CHROME || 'google-chrome-stable', dir, children)
  await run(app, browser, data, checks)
} catch {
  checks.completed = false
} finally {
  browser?.close()
  await Promise.all(children.reverse().map(stop))
  await rm(dir, { recursive: true, force: true, maxRetries: 3 })
}
const passed = checks.noReplay === true && Object.values(checks).every(Boolean)
console.log(JSON.stringify({ version: 1, build, checks, passed }))
if (!passed) process.exitCode = 1
