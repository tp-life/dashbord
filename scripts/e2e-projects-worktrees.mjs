#!/usr/bin/env node
/** Q28 在临时仓库的两个工作树运行同一命令。只监听回环，报告不记录端口、路径、运行标识和原始响应。 */
import { randomInt } from 'node:crypto'
import { createServer } from 'node:net'
import { mkdtemp, rm, writeFile } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { sleep, startChrome, startDashbord } from './lib/e2e-harness.mjs'
import { createDeliveryRepository } from './lib/project-delivery.mjs'
import { emptyWorkspace, fingerprint, request, stop } from './lib/project-sampling.mjs'

/** 接收 start（候选区间起点整数），返回本机试绑成功的端口。连续占用最多换八个候选，其他异常立即退出。
 * 避开本机浏览器大量短连接使用的动态源端口，两棵树使用不同区间。释放后仍以宿主每次操作的试绑为准。 */
async function samplePort(start) {
  for (let n = 0; n < 8; n++) {
    const port = randomInt(start, start + 4000)
    const server = createServer()
    try {
      await new Promise((resolve, reject) => {
        server.once('error', reject)
        server.listen(port, '127.0.0.1', resolve)
      })
    } catch (error) {
      if (error.code === 'EADDRINUSE') continue
      throw error
    }
    await new Promise(resolve => server.close(resolve))
    return port
  }
  throw new Error('找不到空闲的本机端口')
}

/** 接收 port（本机端口号）和 name（预期目录名，空串表示应拒绝连接），返回服务是否符合预期。
 * 等待启动或取消进程组最多八秒，超时和错误响应均不能作为已停止的证据。 */
async function service(port, name) {
  const until = Date.now() + 8000
  do {
    try {
      const r = await fetch('http://127.0.0.1:' + port, {
        redirect: 'error', headers: { Connection: 'close' }, signal: AbortSignal.timeout(800),
      })
      if (name && r.ok && await r.text() === name + ':' + port) return true
    } catch (error) {
      if (!name && error.cause?.code === 'ECONNREFUSED') return true
    }
    await sleep(120)
  } while (Date.now() < until)
  return false
}

/** 接收 id（项目标识）和 ports（两个本机端口号），安装页面探针，无返回值。
 * 只在指定预览注入一次错误端口，实际启动与停止始终由宿主执行。暂扣成功回包模拟面板先被关闭。 */
function install(id, ports) {
  const p = window.treeProbe = { starts: 0, stops: 0, changes: 0, ports }
  const root = '/api/projects-hub/' + id
  const send = window.fetch.bind(window)
  /** 接收 input（地址或请求）和 init（请求配置），返回宿主响应，网络错误原样交给产品代码。 */
  window.fetch = async (input, init) => {
    const url = new URL(input.url || input, location.href)
    if (url.origin !== location.origin || (init?.method || input.method) !== 'POST') return send(input, init)
    const start = url.pathname === root + '/scripts/run'
    if (start) p.starts++
    if (url.pathname === root + '/git/worktrees') p.changes++
    if (url.pathname.endsWith('/stop') && url.searchParams.get('project') === id) p.stops++
    const response = await send(input, init)
    if (p.wrong && response.ok && url.pathname === root + '/git/worktrees/preview') {
      p.wrong = false
      return Response.json({ ...await response.json(), port: ports[1] })
    }
    if (start && p.hold && response.ok) {
      p.hold = false
      await response.clone().arrayBuffer()
      p.gate = Promise.withResolvers()
      await p.gate.promise
      p.gate = null
    }
    return response
  }
  /** 接收 name（按钮文本）和 scope（可选容器），返回可见按钮或空值，禁用状态由点击函数判断。 */
  p.button = (name, scope = document) => Array.from(scope?.querySelectorAll('button') || []).find(node =>
    node.getClientRects().length && node.innerText.trim().startsWith(name))
  /** 接收 node（候选按钮），成功点击才返回真，轮询不得重复发起写入。 */
  p.click = node => {
    if (!node || node.matches(':disabled') || !node.getClientRects().length) return false
    node.click()
    return true
  }
  /** 接收 i（端口序号），按端口和分支定位独立清单行，加载中返回空值。 */
  p.row = i => Array.from(document.querySelectorAll('article')).find(node => node.getClientRects().length &&
    node.querySelector('strong')?.textContent === ['main', 'parallel'][i] && node.innerText.includes('PORT=' + ports[i]))
  /** 接收 i（端口序号），选中同一个根目录命令，找不到目标或清单更新时返回假。 */
  p.pick = i => {
    const input = p.row(i)?.querySelector('select[aria-label="根目录命令"]')
    if (!input || input.matches(':disabled')) return false
    input.value = 'make:serve'
    input.dispatchEvent(new Event('change', { bubbles: true }))
    return input.value === 'make:serve'
  }
  /** 无参数，向已打开项目投递分支页导航，返回是否成功投递。 */
  p.open = () => {
    if (document.querySelector('[data-project-detail]')?.dataset.projectDetail !== id) return false
    window.dispatchEvent(new CustomEvent('dashbord:open-ref', { detail: { module: 'projects', tab: id, ref: 'tab:branches' } }))
    return true
  }
}

/** 接收 app（临时宿主）、browser（独立浏览器）、id（项目标识）、ports（端口数组）和 checks（布尔记录）。
 * 返回完成信号，步骤失败时中止后续写入，清理由外层负责。 */
async function exercise(app, browser, id, ports, checks) {
  const page = await browser.tab(app.base + '/#projects/' + id, {
    wait: 0, before: '(' + install.toString() + ')(' + JSON.stringify(id) + ',' + JSON.stringify(ports) + ')',
  })
  /** 接收 name（步骤名）及 expression（观察条件字符串），返回完成信号，超时只记录步骤名。 */
  async function check(name, expression) {
    checks[name] = await page.until('((p) => !!p && (' + expression + '))(window.treeProbe)', 12000) === true
    if (!checks[name]) throw new Error(name)
  }
  /** 接收 name（步骤前缀）、i（工作树序号），返回打开命令预览的完成信号，按钮必须属于对应行。 */
  async function preview(name, i) {
    await check(name + 'Pick', 'p.pick(' + i + ')')
    await check(name + 'Preview', 'p.click(p.button("预览运行", p.row(' + i + ')))')
  }
  /** 接收 name（步骤前缀），使用真实项目归档再恢复，返回完成信号。复核页面在授权变化后销毁旧清单。 */
  async function revoke(name) {
    const path = '/api/projects-hub/' + id + '/meta'
    await request(app.api, 'PUT', path, { archived: true })
    await check(name + 'Archived', '!p.button("本机工作树") && document.body.innerText.includes("当前环境只能查看分支")')
    await request(app.api, 'PUT', path, { archived: false })
    await check(name + 'Restored', 'p.button("本机工作树")?.getAttribute("aria-expanded") === "false"')
  }
  const expand = 'p.click(p.button("本机工作树"))'
  const confirm = 'p.click(p.button("确认运行命令"))'
  try {
    await check('branches', 'p.open()')
    await check('trees', expand)
    await check('ports', '!!p.row(0) && !!p.row(1) && (p.wrong = true)')
    await preview('wrong', 0)
    await check('wrongPortRejected', 'document.body.innerText.includes("工作树预览与当前选择不符") && !p.button("确认运行命令")')
    await preview('prior', 0)
    await check('priorReady', '!!p.button("确认运行命令")')
    await revoke('run')
    await check('priorGone', '!p.starts && !p.button("确认运行命令") && ' + expand)
    await preview('main', 0)
    await check('mainStart', confirm)
    await check('mainActive', 'p.starts === 1 && !!p.button("停止 serve", p.row(0)) && !p.button("停止 serve", p.row(1))')
    checks.firstResponds = await service(ports[0], 'sample-repo')
    await preview('second', 1)
    await check('secondStart', '(p.hold = true, ' + confirm + ')')
    await check('collapse', '!!p.gate && p.starts === 2 && ' + expand)
    await check('warning', 'document.body.innerText.includes("工作树操作结果待核对") && (p.gate.resolve(), true)')
    await check('resume', 'p.gate === null && ' + expand)
    const active = '!!p.button("停止 serve", p.row(0)) && !!p.button("停止 serve", p.row(1))'
    await check('bothActive', active + ' && p.button("预览移除", p.row(1))?.matches(":disabled")')
    const path = '/api/projects-hub/' + id
    const { runs } = await request(app.api, 'GET', path + '/console')
    checks.independent = runs.length === 2 && runs[0].id !== runs[1].id && ports.every(port =>
      runs.some(run => run.port === port && run.project_id === id && run.status === 'running' && run.script_id === 'make:serve'))
    checks.bothRespond = await service(ports[1], 'parallel') && await service(ports[0], 'sample-repo')
    await check('ack', 'p.click(p.button("已核对"))')
    await check('oldStop', 'p.click(p.button("停止 serve", p.row(0)))')
    await check('stopReady', '!!p.button("停止命令") && document.body.innerText.includes("sample-repo · PORT=" + p.ports[0])')
    await revoke('stop')
    await check('expired', 'p.click(p.button("停止命令"))')
    await check('resumeStop', '!p.button("停止命令") && !p.stops && ' + expand)
    await check('stillActive', active + ' && !p.stops')
    await check('stopMain', 'p.click(p.button("停止 serve", p.row(0)))')
    await check('confirmMain', 'p.click(p.button("停止命令"))')
    await check('onlySecond', 'p.stops === 1 && !!p.row(0) && !p.button("停止 serve", p.row(0)) && !!p.button("停止 serve", p.row(1))')
    checks.onlySecondResponds = await service(ports[0], '') && await service(ports[1], 'parallel')
    await check('stopSecond', 'p.click(p.button("停止 serve", p.row(1)))')
    await check('confirmSecond', 'p.click(p.button("停止命令"))')
    checks.bothStopped = await service(ports[1], '') && await service(ports[0], '')
    await check('removePreview', 'p.stops === 2 && p.click(p.button("预览移除", p.row(1)))')
    await check('removeReady', '!!p.button("确认移除工作树")')
    await revoke('remove')
    await check('expiredRemove', '!p.button("确认移除工作树") && ' + expand)
    await check('intact', '!!p.row(1) && !p.changes && p.starts === 2 && p.stops === 2')
  } finally {
    await page.close()
  }
}

/** 接收 api（临时宿主请求函数）、id（项目标识）、repo（独立目录）、ports（临时端口数组）和 checks（结果表）。
 * 返回准备完成信号。每次写入都由同一公开接口重新预览，不直接更改工作树元数据。 */
async function prepare(api, id, repo, ports, checks) {
  const path = '/api/projects-hub/' + id + '/git/worktrees'
  /** 接收 body（工作树请求），返回完成信号。缺少批准或执行回执时中止，不自动重试。 */
  async function apply(body) {
    const plan = await request(api, 'POST', path + '/preview', body)
    if (!plan.token || plan.port !== body.port || !(await request(api, 'POST', path, { ...body, token: plan.token })).ok) {
      throw new Error('工作树未就绪')
    }
  }
  const initial = await request(api, 'GET', path)
  if (initial.base.root !== repo || initial.rows.length !== 1) throw new Error('样本目录不符')
  const tree = { path: repo, head: initial.base.head, branch: 'main' }
  await apply({ action: 'port', base: initial.base, tree, port: ports[0] })
  const { base } = await request(api, 'GET', path)
  const create = { action: 'worktree', base, name: 'parallel', directory: 'parallel', start: '', start_head: base.head }
  const conflict = await api('POST', path + '/preview', { ...create, port: ports[0] })
  checks.duplicate = conflict.status === 409 && conflict.text.includes('其他工作树')
  await apply({ ...create, port: ports[1] })
  const sibling = join(repo, '..', 'parallel')
  const dirty = join(sibling, 'local.txt')
  await writeFile(dirty, 'local', { flag: 'wx' })
  const catalog = await request(api, 'GET', path)
  const row = catalog.rows.find(item => item.path === sibling)
  const removal = await api('POST', path + '/preview', { action: 'remove', base: catalog.base,
    tree: { path: sibling, branch: 'parallel', head: base.head } })
  checks.dirtyBlocked = row?.untracked === 1 && row.blockers.length > 0 && removal.status === 409
  await rm(dirty)
}

/** 接收 api（独立宿主请求函数）和 id（临时项目标识）。异常时只停止本轮登记的测试命令，不向外部进程发信号。 */
async function cleanup(api, id) {
  const { runs } = await request(api, 'GET', '/api/projects-hub/' + id + '/console')
  for (const run of runs || []) {
    if (run.status === 'running' && run.project_id === id && run.script_id === 'make:serve') {
      await request(api, 'POST', '/api/projects-hub/script-runs/' + encodeURIComponent(run.id) + '/stop?project=' + encodeURIComponent(id))
    }
  }
}

const binary = resolve(process.argv[2] || 'bin/dashbord')
const build = await fingerprint(binary)
const dir = await mkdtemp(join(tmpdir(), 'projects-worktrees-'))
const children = []
const checks = {}
let browser
try {
  const sample = await createDeliveryRepository(dir, { treeService: true })
  const app = await startDashbord(binary, join(dir, 'data'), children, { ...sample.env, DASHBORD_PROFILE: 'desktop' })
  const root = await emptyWorkspace(app.api)
  const [item] = await request(app.api, 'POST', root + 'import', { dirs: [sample.repo] })
  if (!item.project?.id || item.project.local_dir !== sample.repo) throw new Error('临时项目未导入')
  const ports = await Promise.all([samplePort(16000), samplePort(21000)])
  await prepare(app.api, item.project.id, sample.repo, ports, checks)
  browser = await startChrome(process.env.CHROME || 'google-chrome-stable', dir, children)
  try {
    await exercise(app, browser, item.project.id, ports, checks)
  } finally {
    await cleanup(app.api, item.project.id)
  }
} catch {
  checks.completed = false
} finally {
  browser?.close()
  await Promise.all(children.reverse().map(stop))
  await rm(dir, { recursive: true, force: true, maxRetries: 3 })
}
const passed = checks.intact === true && Object.values(checks).every(Boolean)
console.log(JSON.stringify({ version: 1, build, checks, passed }))
if (!passed) process.exitCode = 1
