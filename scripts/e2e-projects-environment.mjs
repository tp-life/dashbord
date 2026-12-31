#!/usr/bin/env node
/** Q34 用同源双窗口检查临时仓库。所有写入均在一次性目录，报告仅含宿主指纹和布尔结果。 */
import { mkdir, mkdtemp, readFile, readdir, rm, symlink, unlink, writeFile } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { startChrome, startDashbord } from './lib/e2e-harness.mjs'
import { createDeliveryRepository } from './lib/project-delivery.mjs'
import { emptyWorkspace, fingerprint, request, stop } from './lib/project-sampling.mjs'

/** 接收 win（同源测试窗口）、id（项目键字符串），返回按钮和延迟控制器。仅延迟已送达浏览器的真实响应，网络错误交给页面处理。 */
function observe(win, id) {
  const p = { reads: 0, writes: 0, status: 0 }
  const send = win.fetch.bind(win)
  /** 接收 input（请求或地址）、init（请求选项），返回宿主响应。仅针对当前项目计数，防止页面自行重发。 */
  win.fetch = async (input, init) => {
    const url = new URL(input.url || input, win.location.href)
    const prefix = '/api/projects-hub/' + encodeURIComponent(id) + '/environment/'
    if (url.origin !== win.location.origin || !url.pathname.startsWith(prefix)) return send(input, init)
    const path = url.pathname.slice(prefix.length)
    if (path === 'check') p.reads++
    if (path === 'venv') p.writes++
    const response = await send(input, init)
    if (path === 'venv') p.status = response.status
    if (response.ok && p.hold === path) {
      await response.clone().arrayBuffer()
      p.hold = ''
      p.gate = Promise.withResolvers()
      await p.gate.promise
      p.gate = null
    }
    return response
  }
  /** 无参数，返回是否已切换命令页，项目未挂载时允许重试。 */
  p.open = () => {
    if (win.document.querySelector('[data-project-detail]')?.dataset.projectDetail !== id) return false
    win.dispatchEvent(new win.CustomEvent('dashbord:open-ref', { detail: { module: 'projects', tab: id, ref: 'tab:scripts' } }))
    return true
  }
  /** 接收 label（按钮文字字符串），返回可用的可见按钮或空值，避开后台菜单。 */
  p.button = label => Array.from(win.document.querySelectorAll('button')).find(node =>
    node.getClientRects().length && !node.disabled && node.innerText.trim() === label)
  /** 接收 label（按钮文字字符串），返回是否已点击。成功后立即结束等待，避免反复点击。 */
  p.click = label => {
    const button = p.button(label)
    if (!button) return false
    button.click()
    return true
  }
  /** 接收 text（待查文字字符串），返回报告中是否含该提示，包含折叠工具行的详情。 */
  p.has = text => win.document.body.textContent.includes(text)
  /** 接收 label（工具名字符串），返回该工具自身的详情文字，防止别的缺失工具使检查误通过。 */
  p.tool = label => Array.from(win.document.querySelectorAll('details')).find(node =>
    node.querySelector('summary span')?.textContent === label)?.textContent || ''
  return p
}

/** 接收 app（临时工作台）、browser（浏览器）、id（项目键）、tools（路径集合）、checks（结果表）和 noChannel（是否禁用窗口广播）。
 * 返回演练完成信号。缺少双窗口或授权时立即中止，禁止改用伪造的可见性或创建结果。 */
async function exercise(app, browser, id, tools, checks, noChannel) {
  const tab = await browser.tab(app.base + '/#projects/' + id, { wait: 0 })
  /** 接收 name（步骤名字符串）及 expression（页面条件字符串），返回完成信号，超时时仅抛出步骤名。 */
  async function check(name, expression) {
    checks[name] = await tab.until('!!(' + expression + ')', 12000) === true
    if (!checks[name]) throw new Error(name)
  }
  const setup = '(' + observe.toString() + ')'
  const key = JSON.stringify(id)
  await check('ready', 'document.querySelector("[data-project-detail]")')
  // 仅在临时页面禁用消息通道，保留实际同源连接和页面可见性。必须先于打开弹窗，否则已有监听器仍会收到撤销消息。
  if (noChannel) await check('leftIsolated', 'Reflect.deleteProperty(window, "BroadcastChannel") && typeof BroadcastChannel === "undefined"')
  await check('left', '(window.leftProbe = ' + setup + '(window,' + key + '), leftProbe.open())')
  await check('leftIdle', 'leftProbe.click("环境")')
  await check('popup', '(window.peer = window.open(location.href, "_blank", "popup,width=1200,height=900"))')
  await check('visible', '!document.hidden && !peer.document.hidden && peer.document.querySelector("[data-project-detail]")')
  if (noChannel) await check('rightIsolated', 'Reflect.deleteProperty(peer, "BroadcastChannel") && typeof peer.BroadcastChannel === "undefined"')
  await check('right', '(window.rightProbe = ' + setup + '(peer,' + key + '), rightProbe.open())')
  await check('rightIdle', 'rightProbe.click("环境")')
  await check('manual', 'leftProbe.button("开始检查") && rightProbe.button("开始检查") && !leftProbe.reads && !rightProbe.reads')
  await check('read', 'leftProbe.click("开始检查")')
  await check('preview', 'leftProbe.button("确认创建并复检") && leftProbe.has("--without-pip") && leftProbe.tool("Node.js").includes("未执行该入口")')
  if (noChannel) {
    // 两个窗口使用完全相同的目录、解释器和清单。唯一差异是签发次序，旧批准必须由宿主独立拒绝。
    await check('secondRead', 'rightProbe.click("开始检查")')
    await check('bothVisible', 'leftProbe.button("确认创建并复检") && rightProbe.button("确认创建并复检")')
    await check('staleSubmit', 'leftProbe.click("确认创建并复检")')
    await check('staleRejected', 'leftProbe.status === 409 && leftProbe.has("请手动重新检查") && leftProbe.button("开始检查")')
    checks.untouched = !(await readdir(tools.repo)).includes('.venv')
    if (!checks.untouched) throw new Error('untouched')
    // 旧票据失败不能消耗新票据，旧窗口也不能借自动复检重新获得批准。只允许新窗口创建并复检一次。
    await check('newSubmit', 'rightProbe.click("确认创建并复检")')
    await check('newAccepted', 'rightProbe.status === 200 && rightProbe.button("重新检查") && rightProbe.has("已创建 .venv")')
    await check('singleCreate', 'leftProbe.reads === 1 && leftProbe.writes === 1 && rightProbe.reads === 2 && rightProbe.writes === 1 && !leftProbe.button("确认创建并复检") && !rightProbe.button("确认创建并复检")')
    await tab.eval('peer.close()')
    return
  }
  // 仅撤下临时搜索路径中的软链接。另一窗口不能继续用已经失效的解释器或令牌。
  await unlink(tools.link)
  await check('missing', 'rightProbe.click("开始检查")')
  await check('revoked', 'leftProbe.has("其他窗口已发起检查") && !leftProbe.button("确认创建并复检")')
  await check('unavailable', 'rightProbe.button("重新检查") && rightProbe.tool("Python").includes("PATH 中未找到") && !rightProbe.button("确认创建并复检")')
  await symlink(tools.python, tools.link)
  await check('hold', '(leftProbe.hold = "check", leftProbe.click("开始检查"))')
  await check('waiting', 'leftProbe.gate')
  await check('replace', 'rightProbe.click("重新检查")')
  await check('newest', 'rightProbe.button("确认创建并复检") && leftProbe.has("其他窗口已发起检查")')
  await tab.eval('leftProbe.gate.resolve()')
  await check('late', '!leftProbe.gate && !leftProbe.button("确认创建并复检") && leftProbe.button("开始检查")')
  // 预览后修改根清单，宿主必须拒绝旧票据。页面若偷偷复检，会多消耗一次检查并出现新的可用票据。
  await writeFile(join(tools.repo, 'requirements.txt'), '# 已变更，仍无依赖\n')
  await check('changed', 'rightProbe.click("确认创建并复检")')
  await check('rejected', 'rightProbe.has("请手动重新检查") && rightProbe.button("开始检查") && rightProbe.reads === 2 && rightProbe.writes === 1')
  checks.untouched = !(await readdir(tools.repo)).includes('.venv')
  await check('recheck', 'leftProbe.click("开始检查")')
  await check('exclusive', 'leftProbe.button("确认创建并复检") && !rightProbe.button("确认创建并复检") && rightProbe.writes === 1 && !leftProbe.writes')
  // 创建已在宿主完成，浏览器尚未读到回执。断线后只允许显式复查，不允许补发创建。
  await check('create', '(leftProbe.hold = "venv", leftProbe.click("确认创建并复检"))')
  await check('created', 'leftProbe.gate && leftProbe.writes === 1')
  await tab.offline(true)
  try {
    await check('offline', '!navigator.onLine && leftProbe.has("已停止等待创建结果")')
  } finally {
    await tab.offline(false)
    await tab.eval('leftProbe.gate?.resolve()')
  }
  await check('online', 'navigator.onLine && !leftProbe.gate && leftProbe.reads === 3 && leftProbe.writes === 1')
  await check('verify', 'leftProbe.click("开始检查")')
  await check('finished', 'leftProbe.button("重新检查") && !leftProbe.button("确认创建并复检") && leftProbe.reads === 4 && leftProbe.writes === 1 && rightProbe.writes === 1 && rightProbe.reads === 2')
  await tab.eval('peer.close()')
}

const binary = resolve(process.argv[2] || 'bin/dashbord')
const noChannel = process.argv[3] === '--no-channel'
if (process.argv.length > (noChannel ? 4 : 3)) throw new Error('环境演练仅支持可选参数 --no-channel')
const build = await fingerprint(binary)
const dir = await mkdtemp(join(tmpdir(), 'projects-environment-'))
const children = []
const checks = {}
let browser
try {
  const sample = await createDeliveryRepository(dir)
  const path = join(dir, 'tools')
  const python = process.env.PROJECTS_TEST_PYTHON || (process.platform === 'darwin' ? '/opt/homebrew/bin/python3' : '/usr/bin/python3')
  const link = join(path, 'python3')
  await mkdir(path)
  await symlink('/usr/bin/git', join(path, 'git'))
  await symlink(python, link)
  // 包装脚本即使有执行位也必须跳过。标记文件留在隔离目录，测试结束前核实未被写入。
  await writeFile(join(path, 'node'), '#!/bin/sh\n: > "$0.executed"\n', { mode: 0o700 })
  await writeFile(join(sample.repo, 'requirements.txt'), '# 无依赖\n')
  const app = await startDashbord(binary, join(dir, 'data'), children, {
    ...sample.env, PATH: path, DASHBORD_PROFILE: 'desktop',
  })
  const root = await emptyWorkspace(app.api)
  const [item] = await request(app.api, 'POST', root + 'import', { dirs: [sample.repo] })
  if (!item.project?.id || item.project.local_dir !== sample.repo) throw new Error('临时项目未导入')
  // 调试协议求值没有用户手势，仅在独立浏览器允许测试页打开第二个可见窗口。
  browser = await startChrome(process.env.CHROME || 'google-chrome-stable', dir, children, ['--disable-popup-blocking'])
  await exercise(app, browser, item.project.id, { python, link, repo: sample.repo }, checks, noChannel)
  const env = join(sample.repo, '.venv')
  checks.config = (await readFile(join(env, 'pyvenv.cfg'), 'utf8')).includes('home = ')
  checks.noPip = !(await readdir(join(env, 'bin'))).some(name => name.startsWith('pip'))
  checks.skipped = !(await readdir(path)).includes('node.executed')
} catch {
  checks.completed = false
} finally {
  browser?.close()
  await Promise.all(children.reverse().map(stop))
  await rm(dir, { recursive: true, force: true, maxRetries: 3 })
}
const passed = checks.config === true && Object.values(checks).every(Boolean)
console.log(JSON.stringify({ version: 1, build, noChannel, checks, passed }))
if (!passed) process.exitCode = 1
