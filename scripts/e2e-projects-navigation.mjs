#!/usr/bin/env node
/** Q8、Q12、Q75 旧地址与任务提醒联验。仅访问本次启动的临时工作台，使用宿主公开地址和事件。
 * 默认要求运维页面实际挂载。对同时裁掉部署和本机服务的发行版传 --without-operations，改验降级入口。
 * 报告仅保留构建指纹、检查名和数量，项目标识、任务文案及工作台数据均不外传。 */
import { randomUUID } from 'node:crypto'
import { mkdtemp, rm } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { startChrome, startDashbord } from './lib/e2e-harness.mjs'
import { emptyWorkspace, fingerprint, request, stop } from './lib/project-sampling.mjs'

/** 无参数和返回值。在首个页面脚本运行前按路径累计项目详情请求，不读取请求或响应正文。
 * 只观测同一临时宿主。即使错误的详情读取在扩展挂载后立即取消，也必须计入。 */
function observe() {
  const send = window.fetch.bind(window)
  window.detailReads = 0
  /** 接收 input（请求或地址）与 init（可选请求配置），返回原始响应 Promise，网络失败透传。 */
  window.fetch = (input, init) => {
    const url = new URL(input instanceof Request ? input.url : input, location.href)
    if (url.origin === location.origin && /^\/api\/projects-hub\/[^/]+\/detail$/.test(url.pathname)) window.detailReads++
    return send(input, init)
  }
}

/** 接收 api（请求函数）、root（项目接口前缀）与 label（测试名称），返回轻量项目及唯一任务。
 * 两个项目的任务编号相同，只有项目和任务标识同时吻合才可定位。创建失败由调用方清理工作台。 */
async function seed(api, root, label) {
  const project = await request(api, 'POST', root + 'empty', { name: label, operation_id: randomUUID() })
  const task = await request(api, 'POST', root + encodeURIComponent(project.id) + '/tasks', {
    title: label + '的任务', status: 'todo', remind_minutes: -1, operation_id: randomUUID(),
  })
  return { project, task }
}

/** 接收 tab（独立浏览器标签）、first 与 second（项目样本）以及 report（脱敏报告）。
 * 逐项确认地址与实际页面。任一前提不成立即停止，避免后续导航掩盖失败或把临时占位误判为已挂载。 */
async function exercise(tab, first, second, report) {
  const q = JSON.stringify
  /** 接收 name（检查名）与 expression（页面判断表达式），无返回值。协议异常和超时均不能算作通过。 */
  async function check(name, expression) {
    report.checks[name] = await tab.until(expression, 12000) === true
    if (!report.checks[name]) throw new Error(name)
  }
  /** 接收 hash（目标地址），返回导航 Promise。协议未接受新地址时直接中止本轮。 */
  async function navigate(hash) {
    if (await tab.eval('location.hash = ' + q(hash)) !== hash) throw new Error('address')
  }
  // 冷启动验证本机服务书签。旧服务库应保留服务筛选列表，不能退回研发概览或打开名为 services 的项目。
  const bookmarks = [
    ['#local/services', 'local-services'], ['#local/settings', 'local-settings'], ['#local', 'local'],
    ['#deploy/overview', 'overview'], ['#deploy/hosts', 'hosts'], ['#deploy/deployments', 'deployments'],
    ['#deploy/init', 'init'], ['#deploy/cloudflare', 'cloudflare'], ['#deploy/projects', 'services'],
  ]
  for (const [hash, key] of bookmarks) {
    if (hash !== bookmarks[0][0]) await navigate(hash)
    const canonical = 'location.hash === ' + q('#projects/' + key)
    const mounted = 'document.querySelector("[data-project-extension-page]")?.dataset.projectExtensionPage === ' + q(key)
    const missing = 'document.body.innerText.includes(' + q(key.startsWith('local') ? '本机服务页面暂不可用' : '部署页面暂不可用') + ')'
    const fallback = `[...document.querySelectorAll('[aria-label="同时满足以下条件"] button[aria-pressed=true]')].some(el => el.textContent.trim() === '部署项目')`
    const content = key === 'services' ? (report.withoutOperations ? fallback : '(' + mounted + ' || ' + fallback + ')')
      : report.withoutOperations ? missing : mounted
    await check(key, canonical + ' && (' + content + ') && !document.querySelector("[data-project-detail]")')
  }
  await navigate('#projects/development')
  await check('overviewReturn', 'document.body.innerText.includes("回到上次查看的位置") && !document.querySelector("[data-project-extension-page]")')
  const bookmarkReads = await tab.eval('window.detailReads')
  if (!Number.isSafeInteger(bookmarkReads)) throw new Error('observer')
  report.bookmarkReads = bookmarkReads
  if (report.bookmarkReads !== 0) throw new Error('bookmarkReads')

  /** 接收 row（当前项目和任务），返回模拟宿主派发公开定位事件的脚本，不发起额外地址变更。 */
  function deliver(row) {
    const detail = { module: 'projects', tab: row.project.id, ref: 'task:' + row.task.id }
    return 'window.dispatchEvent(new CustomEvent("dashbord:open-ref", { detail: ' + q(detail) + ' }))'
  }
  /** 接收 row（当前项目样本），返回匹配实际标题和该项目看板的表达式，杜绝复用旧页面导致误判。 */
  function ready(row) {
    return 'document.querySelector("[data-project-detail]")?.dataset.projectDetail === ' + q(row.project.id) +
      ' && document.querySelector("[data-task-return]")?.textContent.trim() === ' + q(row.task.title)
  }
  await navigate('#projects/' + first.project.id)
  await check('first', ready(first))
  await navigate('#projects/' + second.project.id)
  await check('second', ready(second))
  // 主动在新页面就绪后投递旧事件，跨越独立渲染周期再检查。记录请求计数，避免仅依赖地址未变。
  const reads = await tab.eval('window.detailReads')
  if (!Number.isSafeInteger(reads) || reads < 2) throw new Error('observer')
  if (await tab.eval(deliver(first)) !== true) throw new Error('dispatch')
  await check('paint', 'new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(() => resolve(true))))')
  await check('lateReference', ready(second) + ' && !document.querySelector("[role=dialog]") && window.detailReads === ' + reads)
  if (await tab.eval(deliver(second)) !== true) throw new Error('dispatch')
  await check('matchingReference', ready(second) + ' && document.querySelector("[role=dialog] input[data-autofocus]")?.value === ' + q(second.task.title))
}

const binary = resolve(process.argv[2] || 'bin/dashbord')
const report = { version: 1, build: await fingerprint(binary), withoutOperations: process.argv.includes('--without-operations'), checks: {} }
const dir = await mkdtemp(join(tmpdir(), 'projects-navigation-'))
const children = []
let browser
try {
  const app = await startDashbord(binary, join(dir, 'data'), children)
  const root = await emptyWorkspace(app.api)
  const first = await seed(app.api, root, '第一个项目')
  const second = await seed(app.api, root, '第二个项目')
  browser = await startChrome(process.env.CHROME || 'google-chrome-stable', dir, children)
  const tab = await browser.tab(app.base + '/#local/services', { wait: 0, isolated: true, before: '(' + observe.toString() + ')()' })
  try {
    await exercise(tab, first, second, report)
    report.passed = true
  } catch (error) {
    report.failure = Object.hasOwn(report.checks, error.message) || ['bookmarkReads', 'observer', 'address', 'dispatch'].includes(error.message)
      ? error.message : 'unexpected'
    report.passed = false
    process.exitCode = 1
  } finally {
    await tab.close()
  }
  console.log(JSON.stringify(report))
} finally {
  browser?.close()
  await Promise.all(children.reverse().map(stop))
  await rm(dir, { recursive: true, force: true, maxRetries: 3 })
}
