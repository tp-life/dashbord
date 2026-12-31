#!/usr/bin/env node
/** Q22 在独立工作台用项目确认一段安排，再从两个日程窗口调整。只按界面操作，结果从项目预览回读。 */
import { randomUUID } from 'node:crypto'
import { mkdtemp, rm } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { startChrome, startDashbord } from './lib/e2e-harness.mjs'
import { emptyWorkspace, fingerprint, morning, request, stop } from './lib/project-sampling.mjs'

/** 无参数、无返回值。在标签内暂扣下一次时间块写入，原请求只发一次，不替换请求或响应，网络错误原样抛出。 */
function install() {
  const probe = window.blockProbe = { writes: [] }
  const send = window.fetch.bind(window)
  /** 接收 input（请求或地址）与 init（请求选项），返回真实网络响应。只记录状态码，不导出任何请求内容。 */
  window.fetch = async (input, init) => {
    const url = new URL(input instanceof Request ? input.url : input, location.href)
    const method = init?.method ?? input.method ?? 'GET'
    if (url.origin !== location.origin || method === 'GET' || !url.pathname.includes('/time-blocks/')) return send(input, init)
    if (probe.hold) {
      probe.hold = false
      probe.gate = Promise.withResolvers()
      await probe.gate.promise
      probe.gate = null
    }
    const response = await send(input, init)
    probe.writes.push(response.status)
    return response
  }
}

/** 接收 app（临时宿主）和 browser（浏览器会话），返回完成信号。每次只点击一次，版本失效或未刷新均中止。 */
async function exercise(app, browser) {
  const root = await emptyWorkspace(app.api)
  const features = await request(app.api, 'GET', '/api/features')
  if (!features.some(row => row.id === 'schedule' && row.enabled)) {
    await request(app.api, 'PUT', '/api/features/schedule', { enabled: true })
  }
  const project = await request(app.api, 'POST', root + 'empty', { name: '时间块核对', operation_id: randomUUID() })
  const task = await request(app.api, 'POST', root + encodeURIComponent(project.id) + '/tasks', {
    title: '双窗调整', status: 'todo', remind_minutes: -1, operation_id: randomUUID(), work: { timing: { minutes: 60 } },
  })
  const path = root + 'tasks/' + encodeURIComponent(task.id) + '/today'
  const query = { project_id: project.id, expected_updated_at: task.updated_at }
  const day = await request(app.api, 'POST', path, query)
  const start = Date.parse(day.free.find(s => Date.parse(s.end) - Date.parse(s.start) >= 130 * 60000)?.start)
  record('room', Number.isFinite(start) && start > Date.now())
  const saved = await request(app.api, 'POST', path, {
    ...query, operation: day.operation, selected: [{ start: new Date(start).toISOString(), end: new Date(start + 3600000).toISOString() }],
  })
  record('booked', saved.saved && saved.existing?.length === 1)
  /** 接收 page（标签）、title（按钮标题），返回按钮数量的求值结果，页面断开时抛错。 */
  async function count(page, title) {
    return page.eval('document.querySelectorAll(' + JSON.stringify('button[title="' + title + '"]') + ').length')
  }
  /** 接收 page（标签）、label（控件标题）与 hold（是否暂扣），返回点击完成信号。不存在按钮则失败，不重试点击。 */
  async function click(page, label, hold = false) {
    const selector = JSON.stringify('button[title="' + label + '"]')
    await page.eval('(blockProbe.hold = ' + hold + ', document.querySelector(' + selector + ').click())')
  }
  /** 接收 name（窗口编号），返回已显示目标安排的日程标签。临时宿主日界与浏览器相差一天时主动切换。 */
  async function open(name) {
    const page = await browser.tab(app.base + '/#schedule/today', { wait: 0, before: '(' + install.toString() + ')()' })
    record(name + 'Loaded', await page.until('!!document.querySelector("button[aria-label=前一天]")', 10000))
    const date = await page.eval('document.querySelector("button[aria-label=前一天]").nextElementSibling.textContent')
    if (date !== day.date) await page.eval('document.querySelector("button[aria-label=' + (date < day.date ? '后一天' : '前一天') + ']").click()')
    record(name + 'Ready', await page.until('document.body.innerText.includes("双窗调整") && !!document.querySelector("button[title=解锁时间块]")', 8000))
    return page
  }
  const a = await open('a')
  const b = await open('b')
  try {
    // 甲窗口准备复制时，乙先解锁。确认甲拿到真实冲突且页面刷新后才允许拆分。
    await click(a, '复制时间块', true)
    record('copyPending', await a.until('!!blockProbe.gate', 4000))
    await click(b, '解锁时间块')
    record('unlocked', await b.until('blockProbe.writes[0] === 200 && !!document.querySelector("button[title=拆分为两段]")', 5000))
    await a.eval('blockProbe.gate.resolve()')
    record('copyStale', await a.until('blockProbe.writes[0] === 409 && document.body.innerText.includes("重新复制")', 5000))
    record('oneLeft', await count(a, '复制时间块') === 1 && await count(a, '拆分为两段') === 1)
    await click(a, '拆分为两段')
    record('split', await a.until('blockProbe.writes[1] === 200 && document.querySelectorAll("button[title=复制时间块]").length === 2', 5000))
    record('peerUpdated', await b.until('document.querySelectorAll("button[title=锁定时间块]").length === 2', 5000))
    // 甲选中移除后，乙先改变原块版本。旧请求不能影响新版本，页面须提示冲突并显示最新锁定状态。
    await click(a, '移除时间块', true)
    record('removePending', await a.until('!!blockProbe.gate', 4000))
    await click(b, '锁定时间块')
    record('locked', await b.until('blockProbe.writes[1] === 200 && !!document.querySelector("button[title=解锁时间块]")', 5000))
    await a.eval('blockProbe.gate.resolve()')
    record('removeStale', await a.until('blockProbe.writes[2] === 409 && document.body.innerText.includes("重新移除")', 5000))
    record('refreshed', await count(a, '解锁时间块') === 1 && await count(a, '复制时间块') === 2)
    const after = await request(app.api, 'POST', path, query)
    record('intact', after.existing?.length === 2 && after.remaining === 10 &&
      after.existing[0].id === saved.existing[0].id && Date.parse(after.existing[0].start) === start &&
      Date.parse(after.existing[0].end) === start + 1800000 && Date.parse(after.existing[1].start) === start + 2400000 &&
      Date.parse(after.existing[1].end) === start + 3600000)
    // 必须由用户在刷新后再次操作。第一次拒绝不能自动重发，也不能误删保留的第二段。
    record('noReplay', await a.eval('blockProbe.writes.length === 3'))
    await click(a, '移除时间块')
    record('removed', await a.until('blockProbe.writes[3] === 200 && document.querySelectorAll("button[title=复制时间块]").length === 1', 5000))
    const remaining = await request(app.api, 'POST', path, query)
    record('retained', remaining.existing?.length === 1 && remaining.existing[0].id === after.existing[1].id && remaining.remaining === 40)
  } finally {
    await a.close()
    await b.close()
  }
}

/** 接收 name（步骤名）和 ok（布尔结果），只写脱敏判据。无返回值，任何失败立即中止后续操作。 */
function record(name, ok) {
  checks[name] = ok === true
  if (!checks[name]) throw new Error(name)
}

const binary = resolve(process.argv[2] || 'bin/dashbord')
const build = await fingerprint(binary)
const dir = await mkdtemp(join(tmpdir(), 'projects-blocks-'))
const children = []
const checks = {}
let browser
try {
  const app = await startDashbord(binary, join(dir, 'data'), children, { TZ: morning() })
  browser = await startChrome(process.env.CHROME || 'google-chrome-stable', dir, children)
  await exercise(app, browser)
} catch {
  checks.completed = false
} finally {
  browser?.close()
  await Promise.all(children.reverse().map(stop))
  await rm(dir, { recursive: true, force: true, maxRetries: 3 })
}
const browserErrors = browser?.errors.length
const passed = checks.retained === true && browserErrors === 0 && Object.values(checks).every(Boolean)
console.log(JSON.stringify({ version: 1, build, checks, browserErrors, passed }))
if (!passed) process.exitCode = 1
