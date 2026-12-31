#!/usr/bin/env node
/** Q30 只操作临时工作树和本地上游。浏览器保留原票据用于比对，最终报告不记录路径、命令、项目标识或票据。 */
import { mkdtemp, rm, writeFile } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { startChrome, startDashbord } from './lib/e2e-harness.mjs'
import { createBatchRepositories } from './lib/project-delivery.mjs'
import { emptyWorkspace, fingerprint, request, stop } from './lib/project-sampling.mjs'

/** 接收 shared（同一公共仓库的两个项目标识字符串），无返回值。只对本机同源的批量操作注入延迟或错位回执，失败由页面处理。 */
function install(shared) {
  const send = window.fetch.bind(window)
  const p = window.batchProbe = { writes: [], reads: [], pulls: 0, shared, previews: new Map() }
  /** 接收 input（地址或请求对象）和 init（请求选项），返回原响应或故障样本。拒绝重发写入，延迟点都在服务端响应之后。 */
  window.fetch = async (input, init) => {
    const url = new URL(input.url || input, location.href)
    const match = url.pathname.match(/^\/api\/projects-hub\/([^/]+)\/(batch\/preview|batch\/result|scripts\/run|batch\/apply|pull)$/)
    if (url.origin !== location.origin || !match || (init?.method || input.method) !== 'POST') return send(input, init)
    const [, id, path] = match
    const body = JSON.parse(init?.body ?? await input.clone().text())
    const ticket = body.batch_ticket || body.ticket
    const kind = path === 'pull' ? 'pull' : path === 'batch/preview' ? 'preview' : path === 'batch/result' ? 'read' : 'write'
    if (kind === 'pull' && !body.preview) p.pulls++
    if (kind === 'write') p.writes.push({ id, ticket })
    if (kind === 'read') p.reads.push(ticket)
    const response = await send(input, init)
    if (!response.ok) return response
    // 仅保存当前临时工作台最后一次有效预览的票据，以便停用后从第二个客户端尝试重放。
    if (kind === 'preview') {
      const plan = await response.clone().json()
      if (plan.id === id && plan.ticket) p.previews.set(id, plan.ticket)
    }
    if (p.hold === kind && (kind !== 'write' || shared.includes(id))) {
      p.hold = ''
      p.gate = Promise.withResolvers()
      await p.gate.promise
      p.gate = null
    }
    // 第一次写入成功送达后才替换票据。自动补查也返回错票据，必须由用户主动取回真实回执。
    if (p.mismatch && shared.includes(id) && (kind === 'write' || kind === 'read')) {
      if (kind === 'read') p.mismatch = false
      return Response.json({ ...await response.json(), outcome: 'success', ticket: 'wrong' })
    }
    if (p.replay && kind === 'preview') {
      p.replay = false
      return Response.json({ ...await response.json(), ticket: p.reads[0] })
    }
    return response
  }
  /** 无参数，返回多仓库区域或空值，避免命中页面上其他批量入口。 */
  p.panel = () => document.querySelector('section[aria-label="多仓库操作"]')
  /** 接收 label（按钮文字前缀字符串）和 scope（可选容器），返回可操作按钮或空值，不抛错。 */
  p.button = (label, scope = p.panel()) => Array.from(scope?.querySelectorAll('button') || []).find(node =>
    node.getClientRects().length && !node.matches(':disabled') && node.innerText.trim().startsWith(label))
  /** 接收 label（按钮前缀字符串）及 scope（可选容器）。成功点击后即返回真，防止轮询重复操作。 */
  p.click = (label, scope) => {
    const node = p.button(label, scope)
    if (!node) return false
    node.click()
    return true
  }
  /** 无参数，选择真实测试命令，返回选择是否生效。未挂载时返回假，交给外层限时重试。 */
  p.select = () => {
    const node = p.panel()?.querySelector('select[aria-label="仓库操作"]')
    if (!node) return false
    node.value = 'test'
    node.dispatchEvent(new Event('change', { bubbles: true }))
    return node.value === 'test'
  }
  /** 接收 value（筛选文本字符串），通过原生输入事件改变已显示的列表。找不到输入框时抛错，避免继续确认。 */
  p.filter = value => {
    const input = document.querySelector('[data-project-search] input')
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value').set.call(input, value)
    input.dispatchEvent(new Event('input', { bubbles: true }))
  }
  /** 无参数，返回同仓库的实际派发记录，用以区分独立任务和同仓后续任务，不抛错。 */
  p.common = () => p.writes.filter(item => shared.includes(item.id))
}

/** 接收 app（临时宿主）、browser（独立浏览器）、shared（两个项目标识字符串）、checks（布尔记录）和 dirs（工作树路径数组）。
 * 返回完成信号。所有等待均有上限，首个意外状态立即中止，避免错误范围继续执行。 */
async function exercise(app, browser, shared, checks, dirs) {
  const page = await browser.tab(app.base + '/#projects/all', {
    wait: 0, before: '(' + install.toString() + ')(' + JSON.stringify(shared) + ')',
  })
  /** 接收 name（步骤字符串）与 expression（页面断言字符串），返回完成信号，超时仅保留失败步骤名。 */
  async function check(name, expression) {
    checks[name] = await page.until('((p) => !!p && (' + expression + '))(window.batchProbe)', 12000) === true
    if (!checks[name]) throw new Error(name)
  }
  /** 接收 code（一次性操作字符串），返回浏览器执行结果，操作抛错时由外层终止。不在轮询中切换筛选或释放响应。 */
  async function act(code) {
    if (await page.eval('((p) => { ' + code + '; return true })(window.batchProbe)') !== true) throw new Error('页面操作未完成')
  }
  await check('ready', '!!p.button("预览抓取 · 3") && p.select()')
  await act('p.hold = "pull"')
  await check('pullPreview', 'p.click("拉取落后仓库", document)')
  await check('cancelPull', '!!p.gate && p.click("取消读取", document.querySelector("[aria-label=快进预检]"))')
  await act('p.gate.resolve()')
  await check('pullAgain', '!p.gate && p.click("拉取落后仓库", document)')
  await check('pullReview', '!!p.button("确认拉取 1", document)')
  await act('p.filter("workflow-tree")')
  await check('pullInvalid', '!!p.button("预览测试 · 1") && !p.button("确认拉取", document)')
  await act('p.filter("")')
  await check('pullReset', '!!p.button("预览测试 · 3") && !p.button("确认拉取", document) && !p.pulls')

  await act('p.hold = "preview"')
  await check('preview', 'p.click("预览测试 · 3")')
  await check('cancel', '!!p.gate && p.click("取消读取")')
  await check('earlyReset', '!!p.button("预览测试") && !!p.gate')
  await act('p.gate.resolve()')
  await check('again', '!p.gate && p.click("预览测试 · 3")')
  await check('review', '!!p.button("确认测试 · 3")')
  await act('p.filter("workflow-tree")')
  await check('filtered', '!!p.button("预览测试 · 1")')
  await act('p.filter("")')
  await check('reset', '!p.writes.length && p.click("预览测试 · 3")')
  await check('beforeHide', '!!p.button("确认测试 · 3")')
  const other = await browser.tab('about:blank', { wait: 0 })
  try { await check('hidden', 'document.hidden && !p.button("确认测试")') } finally { await other.close() }
  await check('visible', '!document.hidden && !p.writes.length && p.click("预览测试 · 3")')
  await check('beforeOffline', '!!p.button("确认测试 · 3")')
  await page.offline(true)
  try { await check('offline', '!navigator.onLine && !p.button("确认测试")') } finally { await page.offline(false) }
  await check('online', 'navigator.onLine && !p.writes.length && p.click("预览测试 · 3")')
  await check('beforeArchive', '!!p.button("确认测试 · 3")')
  // 从另一客户端改变原项目的可写状态，通过实时通知观察失效。恢复后仍需新的用户操作。
  const meta = '/api/projects-hub/' + encodeURIComponent(shared[0]) + '/meta'
  await request(app.api, 'PUT', meta, { archived: true })
  await check('archived', '!!p.button("预览测试 · 2") && !p.button("确认测试")')
  await request(app.api, 'PUT', meta, { archived: false })
  await check('unarchived', '!p.writes.length && p.click("预览测试 · 3")')

  // 同组第一条请求已有响应时暂停交付。此时独立仓库应已派发，同组第二条不能发出。
  await act('p.hold = "write"')
  await check('start', 'p.click("确认测试 · 3")')
  await check('cancelWaiting', '!!p.gate && p.writes.length === 2 && p.common().length === 1 && p.click("取消未开始项")')
  await act('p.gate.resolve()')
  await check('kept', 'p.writes.length === 2 && p.panel()?.innerText.includes("已取消") && p.click("关闭")')
  await check('newPreview', 'p.click("预览测试 · 3")')
  await act('p.mismatch = true')
  await check('send', 'p.click("确认测试 · 3")')
  await check('uncertain', 'p.writes.length === 4 && p.common().length === 2 && p.reads.length === 1 && p.panel()?.innerText.includes("待核对") && !p.button("重新预览") && !!p.button("查询回执")')
  await act('p.hold = "read"')
  await check('query', 'p.click("查询回执") && p.click("查询回执")')
  await check('oneQuery', '!!p.gate && p.reads.length === 2 && p.reads.every(t => t === p.common()[1].ticket)')
  await act('p.gate.resolve()')
  await check('failed', '!!p.button("重新预览失败项 · 1") && p.panel().innerText.includes("成功") && p.panel().innerText.includes("跳过")')
  await act('p.replay = true')
  await check('oldPreview', 'p.click("重新预览失败项")')
  await check('oldRejected', 'p.panel()?.innerText.includes("预览票据重复") && !p.button("确认测试") && p.click("关闭")')
  await check('retryPreview', 'p.click("重新预览失败项 · 1")')
  await check('closeRetry', '!!p.button("确认测试 · 1") && p.click("关闭")')
  await check('restored', 'p.writes.length === 4 && p.panel()?.innerText.includes("成功") && p.panel().innerText.includes("跳过") && !!p.button("重新预览失败项 · 1")')
  // 只修改真实失败工作树的输入。清单和 Git 提交保持不变，独立仓库与同仓跳过项不得重新执行。
  const index = await page.eval('window.batchProbe.shared.indexOf(window.batchProbe.common()[1].id)')
  if (index !== 0 && index !== 1) throw new Error('工作树不匹配')
  await writeFile(join(dirs[index], 'delivery.txt'), 'approved\n')
  await check('retry', 'p.click("重新预览失败项 · 1")')
  await check('confirmRetry', 'p.click("确认测试 · 1")')
  await check('complete', '!!p.button("关闭") && !p.button("重新预览") && p.panel()?.innerText.match(/成功/g)?.length === 2 && p.panel().innerText.includes("跳过") && p.writes.length === 5 && !p.pulls && p.common()[2]?.id === p.common()[1].id && new Set(p.writes.map(w => w.ticket)).size === 5')
  // 在同仓第一项的回执尚未交付时移除并恢复排队目标。仅检查派发瞬间的范围会错误地多发一次命令。
  await check('closeReport', 'p.click("关闭")')
  await check('queuePreview', 'p.click("预览测试 · 3")')
  await act('p.hold = "write"')
  await check('queueStart', 'p.click("确认测试 · 3")')
  await check('queueHeld', '!!p.gate && p.writes.length === 7 && p.common().length === 4')
  await act('p.filter("independent")')
  await check('queueFiltered', 'document.querySelector("[data-project-count]")?.dataset.projectCount === "1"')
  await act('p.filter("")')
  await check('queueRestored', 'document.querySelector("[data-project-count]")?.dataset.projectCount === "3"')
  await act('p.gate.resolve()')
  await check('queueSkipped', '!!p.button("关闭") && p.panel()?.innerText.includes("项目已不在确认范围内") && p.writes.length === 7 && p.common().length === 4 && !p.pulls')

  // 同一项目保留一条成功记录和一张未用票据。通过宿主真实开关停用再恢复，不能只凭页面按钮消失判定撤权。
  await check('closeBeforeDisable', 'p.click("关闭")')
  await act('p.previews.clear()')
  await check('accessPreview', 'p.click("预览测试 · 3")')
  await check('accessReady', 'p.previews.size === 3 && !!p.button("确认测试 · 3")')
  const prior = await page.eval('window.batchProbe.common()[2]')
  const pending = await page.eval('window.batchProbe.previews.get(window.batchProbe.common()[2].id)')
  if (!shared.includes(prior?.id) || !prior.ticket || !pending || pending === prior.ticket) throw new Error('票据基线不完整')
  const path = '/api/projects-hub/' + encodeURIComponent(prior.id) + '/'
  const previous = await request(app.api, 'POST', path + 'batch/result', { ticket: prior.ticket })
  if (previous.ticket !== prior.ticket || previous.outcome !== 'success' || !previous.run) throw new Error('缺少原成功回执')
  await request(app.api, 'PUT', '/api/features/projects', { enabled: false })
  try {
    const off = await app.api('POST', path + 'batch/result', { ticket: prior.ticket })
    checks.disabled = off.status === 409 && off.json?.error === 'module_disabled'
    await check('disabledPanel', '!p.panel() && p.writes.length === 7')
  } finally {
    await request(app.api, 'PUT', '/api/features/projects', { enabled: true })
  }
  // 只对临时仓库中的固定样本尝试一次旧确认。即使旧版本错误执行，也绝不补发。
  const stale = await app.api('POST', path + 'scripts/run', { batch_ticket: pending })
  // 宿主尚未恢复也会返回 409。只有明确拒绝原批准，才能证明票据本身已经失效。
  checks.expired = stale.status === 409 && !stale.json?.run && stale.json?.error?.includes('批准已失效') === true
  const restored = await request(app.api, 'POST', path + 'batch/result', { ticket: prior.ticket })
  checks.receiptRetained = restored.ticket === previous.ticket && restored.id === prior.id &&
    restored.outcome === previous.outcome && restored.run === previous.run
  await act('location.hash = "#projects/all"')
  await check('beforeReapprove', '!!p.panel() && !p.button("确认测试") && p.writes.length === 7 && p.select()')
  await act('p.previews.clear()')
  await check('reapprove', 'p.click("预览测试 · 3")')
  await check('freshApproval', 'p.previews.size === 3 && !!p.button("确认测试 · 3") && p.writes.length === 7 && !p.pulls')
  const fresh = await page.eval('window.batchProbe.previews.get(window.batchProbe.common()[2].id)')
  checks.newTicket = !!fresh && fresh !== pending && fresh !== prior.ticket
}

const binary = resolve(process.argv[2] || 'bin/dashbord')
const build = await fingerprint(binary)
const dir = await mkdtemp(join(tmpdir(), 'projects-batch-'))
const children = []
const checks = {}
let browser
try {
  const { dirs, env } = await createBatchRepositories(dir)
  const app = await startDashbord(binary, join(dir, 'data'), children, { ...env, DASHBORD_PROFILE: 'desktop' })
  const root = await emptyWorkspace(app.api)
  const imported = await request(app.api, 'POST', root + 'import', { dirs })
  const ids = dirs.map(path => imported.find(row => row.project?.local_dir === path)?.project.id)
  if (ids.some(id => !id) || new Set(ids).size !== dirs.length) throw new Error('临时项目导入不完整')
  await request(app.api, 'POST', root + ids[2] + '/refresh')
  browser = await startChrome(process.env.CHROME || 'google-chrome-stable', dir, children)
  await exercise(app, browser, ids.slice(0, 2), checks, dirs)
} catch {
  checks.completed = false
} finally {
  browser?.close()
  await Promise.all(children.reverse().map(stop))
  await rm(dir, { recursive: true, force: true, maxRetries: 3 })
}
const passed = checks.newTicket === true && Object.values(checks).every(Boolean)
console.log(JSON.stringify({ version: 1, build, checks, passed }))
if (!passed) process.exitCode = 1
