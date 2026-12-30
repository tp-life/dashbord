#!/usr/bin/env node
/** Q27 在临时仓库执行 Git 写入。仅延迟真实响应，逐次核对本机结果，禁止向外发送仓库内容。 */
import { mkdtemp, rm } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { startChrome, startDashbord } from './lib/e2e-harness.mjs'
import { createDeliveryRepository, prepareAccessChanges, verifyAccessWrite } from './lib/project-delivery.mjs'
import { emptyWorkspace, fingerprint, request, stop } from './lib/project-sampling.mjs'

/** 接收 id（临时项目键），安装当前页面的请求计数与延迟控制，无返回值。只观察合成仓库，失败原样交还应用。 */
function install(id) {
  const p = window.gitProbe = { index: 0, discard: 0, branch: 0 }
  const prefix = '/api/projects-hub/' + id + '/git/'
  const send = window.fetch.bind(window)
  /** 接收 input（请求或地址）、init（可选配置），返回原响应。先让宿主完成写入，才能模拟成功回执晚到。 */
  window.fetch = async (input, init) => {
    const url = new URL(input.url || input, location.href)
    if (url.origin !== location.origin || !url.pathname.startsWith(prefix) ||
      (init?.method || input.method) !== 'POST') return send(input, init)
    const action = url.pathname.slice(prefix.length)
    const body = JSON.parse(init?.body ?? await input.clone().text())
    const kind = action === 'partial' ? (body.confirm ? 'index' : body.lines ? 'preview' : 'read')
      : action === 'branch' && !body.token ? 'branchPreview' : action
    if (['index', 'discard', 'branch'].includes(kind)) p[kind]++
    const response = await send(input, init)
    if (p.delay === kind && response.ok) {
      await response.clone().arrayBuffer()
      p.delay = ''
      p.gate = Promise.withResolvers()
      await p.gate.promise
      p.gate = null
    }
    return response
  }
  /** 接收 label（可见按钮名），返回可操作按钮，找不到返回空值。 */
  p.button = label => Array.from(document.querySelectorAll('button')).find(node =>
    node.getClientRects().length && !node.matches(':disabled') && node.innerText.trim() === label)
  /** 接收 node（候选控件），仅成功点击后返回真，等待时不得重复提交。 */
  p.click = node => {
    if (!node || node.matches(':disabled') || !node.getClientRects().length) return false
    node.click()
    return true
  }
  /** 接收 name（页签字符串），详情就绪后通过公开引用导航，返回是否已投递。 */
  p.open = name => {
    if (document.querySelector('[data-project-detail]')?.dataset.projectDetail !== id) return false
    window.dispatchEvent(new CustomEvent('dashbord:open-ref', { detail: { module: 'projects', tab: id, ref: 'tab:' + name } }))
    return true
  }
  /** 无参数，返回同一文件在暂存和工作区的可见按钮数组，加载前返回空数组。 */
  p.files = () => Array.from(document.querySelectorAll('button')).filter(node =>
    node.getClientRects().length && node.querySelector('[title="delivery.txt"]'))
  /** 接收 value（提示片段字符串），返回正文中是否已出现该提示。 */
  p.has = value => document.body.innerText.includes(value)
}

/** 接收隔离宿主、浏览器、临时项目键、仓库对象、基线检查函数和布尔报告。返回完成信号，超时仅记录步骤名。 */
async function run(app, browser, id, sample, unchanged, checks) {
  const page = await browser.tab(app.base + '/#projects/' + id, { wait: 0, before: '(' + install.toString() + ')(' + JSON.stringify(id) + ')' })
  /** 接收 name（步骤名）和 expression（页面条件字符串），返回异步完成信号。只有明确为真才继续。 */
  async function check(name, expression) {
    checks[name] = await page.until('((p) => !!p && (' + expression + '))(window.gitProbe)', 12000) === true
    if (!checks[name]) throw new Error(name)
  }
  /** 接收 name（步骤名），返回一次离线再联网的完成信号，失败时也恢复浏览器网络。 */
  async function reconnect(name) {
    await page.offline(true)
    try { await check(name + 'Offline', '!navigator.onLine') } finally { await page.offline(false) }
    await check(name + 'Online', 'navigator.onLine')
  }
  /** 接收 name（步骤前缀）和 delay（是否暂扣预览），返回单行选择完成信号。只选择新增行，旧行须留在索引。 */
  async function select(name, delay = false) {
    await check(name + 'Working', 'p.files().length === 2 && p.click(p.files()[1])')
    await check(name + 'Open', 'p.click(p.button("按块或行暂存"))')
    await check(name + 'Pick', 'p.click(document.querySelector(\'input[aria-label^="新增行 "]\'))')
    if (delay) await check(name + 'Delay', '(p.delay = "preview", true)')
    await check(name + 'Preview', 'p.click(p.button("预览补丁 · 1 行"))')
    await check(name + 'Ready', delay ? '!!p.gate' : '!!p.button("确认暂存 · 1 行")')
  }
  /** 接收 name（步骤前缀），返回放行迟到回包的完成信号。未发生延迟时直接超时，避免空跑。 */
  async function release(name) {
    await check(name + 'Release', '!!p.gate && (p.gate.resolve(), true)')
    await check(name + 'Delivered', 'p.gate === null')
  }
  try {
    await check('changes', 'p.open("changes")')
    await select('cancel', true)
    await check('cancelPreview', 'p.click(p.button("取消"))')
    await release('cancel')
    await check('closed', '!p.has("暂存选中改动") && !p.has("Git 写入结果待核对") && !p.index')
    await select('hide')
    const other = await browser.tab('about:blank', { wait: 0 })
    try { await check('hidden', 'document.hidden && !p.has("暂存选中改动")') } finally { await other.close() }
    await check('visible', '!document.hidden && !p.button("确认暂存 · 1 行") && !p.index')
    // 独立窗口改动真实项目，主窗口保持可见。这样能区分宿主推送归档和浏览器隐藏事件。
    const admin = await browser.tab(app.base + '/#projects/' + id, { wait: 0, isolated: true })
    try {
      /** 接收 archived（布尔值），通过第二个窗口的公开接口归档或恢复样本。仅返回回执是否匹配。 */
      async function archive(archived) {
        const url = '/api/projects-hub/' + encodeURIComponent(id) + '/meta'
        const init = { method: 'PUT', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ archived }) }
        return await admin.eval('fetch(' + JSON.stringify(url) + ',' + JSON.stringify(init) +
          ').then(async r => r.ok && (await r.json()).archived === ' + archived + ')') === true
      }
      await select('archive')
      await check('foreground', '!document.hidden && !!p.button("确认暂存 · 1 行")')
      checks.archived = await archive(true)
      await check('readOnly', '!document.hidden && p.has("当前工作树为只读") && !p.has("暂存选中改动") && !p.index')
      checks.restored = await archive(false)
      await check('newApproval', '!!p.button("全暂存") && !p.has("暂存选中改动") && !p.index')
    } finally {
      await admin.close()
    }
    const discard = 'p.click(document.querySelector(\'button[title="丢弃改动"]\'))'
    await check('discardPreview', discard)
    await check('discardDialog', '!!p.button("还原工作区文件")')
    await reconnect('discard')
    await check('discardExpired', 'p.click(p.button("还原工作区文件"))')
    await check('discardClosed', '!p.button("还原工作区文件") && !p.discard')
    checks.unchanged = await unchanged()
    await select('write')
    await check('indexWrite', '(p.delay = "index", p.click(p.button("确认暂存 · 1 行")))')
    await check('indexHeld', '!!p.gate && p.index === 1')
    await reconnect('index')
    await check('indexWarning', 'p.has("核对已暂存和未暂存") && !p.has("暂存选中改动")')
    await release('index')
    checks.index = await verifyAccessWrite(sample, 'index')
    await check('indexRefresh', 'p.click(p.button("刷新仓库"))')
    await check('indexReview', 'p.index === 1 && p.click(p.button("已核对"))')
    await check('discardAgain', discard)
    await check('discardWrite', '(p.delay = "discard", p.click(p.button("还原工作区文件")))')
    await check('discardHeld', '!!p.gate && p.discard === 1')
    await reconnect('original')
    await check('discardWarning', 'p.has("恢复列表」核对原件")')
    await release('original')
    checks.original = await verifyAccessWrite(sample, 'discard')
    await check('discardRefresh', 'p.click(p.button("刷新仓库"))')
    await check('discardState', 'p.files().length === 1 && !document.querySelector(\'button[title="丢弃改动"]\')')
    await check('recoveries', 'p.click(p.button("本机恢复列表"))')
    await check('recoveryListed', 'p.has("本工作树保留的原件") && p.has("移出原件") && p.click(p.button("已核对"))')
    await check('branches', 'p.open("branches")')
    await check('switch', 'p.has("access-spare") && p.click(p.button("切换"))')
    await check('branchWrite', '(p.delay = "branch", p.click(p.button("确认切换")))')
    await check('branchHeld', '!!p.gate && p.branch === 1')
    await check('leave', 'p.open("changes")')
    await check('branchWarning', 'p.has("切换前可能已自动储藏")')
    await release('branch')
    checks.branch = await verifyAccessWrite(sample, 'branch')
    await check('quiet', 'p.index === 1 && p.discard === 1 && p.branch === 1 && p.has("切换前可能已自动储藏")')
  } finally {
    await page.close()
  }
}

const binary = resolve(process.argv[2] || 'bin/dashbord')
const build = await fingerprint(binary)
const dir = await mkdtemp(join(tmpdir(), 'projects-partial-'))
const children = []
const checks = {}
let browser
try {
  const sample = await createDeliveryRepository(dir)
  const unchanged = await prepareAccessChanges(sample)
  const app = await startDashbord(binary, join(dir, 'data'), children, { ...sample.env, DASHBORD_PROFILE: 'desktop' })
  const root = await emptyWorkspace(app.api)
  const [item] = await request(app.api, 'POST', root + 'import', { dirs: [sample.repo] })
  if (!item.project?.id || item.project.local_dir !== sample.repo) throw new Error('临时项目未导入')
  browser = await startChrome(process.env.CHROME || 'google-chrome-stable', dir, children)
  await run(app, browser, item.project.id, sample, unchanged, checks)
} catch {
  checks.completed = false
} finally {
  browser?.close()
  await Promise.all(children.reverse().map(stop))
  await rm(dir, { recursive: true, force: true, maxRetries: 3 })
}
const passed = checks.quiet === true && Object.values(checks).every(Boolean)
console.log(JSON.stringify({ version: 1, build, checks, passed }))
if (!passed) process.exitCode = 1
