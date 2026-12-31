#!/usr/bin/env node
/** 项目助手双窗口联验。仅使用临时宿主、合成项目及公开接口，不配置模型或发送资料，报告不含账号和会话版本。 */
import { randomUUID } from 'node:crypto'
import { mkdtemp, rm } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { startChrome, startDashbord } from './lib/e2e-harness.mjs'
import { emptyWorkspace, fingerprint, request, stop } from './lib/project-sampling.mjs'

/** 接收 path（项目助手路径字符串），在页面初始化前登记网络观察器，无返回值。
 * 只允许按需丢弃项目变更通知或延迟已完成的读取，所有授权请求和回执均由真实宿主处理。 */
function observe(path) {
  const probe = window.assistantProbe = { reads: 0, writes: [], stops: 0, other: 0, dropped: 0 }
  /** 接收 event（服务器事件），只模拟本标签漏收项目通知，无返回值。其他业务事件不处理。 */
  function skip(event) {
    if (probe.miss && JSON.parse(event.data)?.type === 'projects.changed') {
      probe.dropped++
      event.stopImmediatePropagation()
    }
  }
  /** 为真实事件流注册优先监听器，不伪造连接或消息。 */
  window.EventSource = class extends EventSource {
    /** 接收 url（事件地址）和 options（浏览器连接选项），返回原生连接，创建错误由浏览器抛出。 */
    constructor(url, options) {
      super(url, options)
      if (new URL(url, location.href).pathname === '/api/events/stream') this.addEventListener('message', skip)
    }
  }
  const send = window.fetch.bind(window)
  /** 接收 input（地址或请求）及 init（选项），返回原始响应，网络错误原样传播。
   * 在请求发出时计数，确保被中止的自动重读同样会使验收失败。 */
  window.fetch = async (input, init) => {
    const url = new URL(input instanceof Request ? input.url : input, location.href)
    if (url.origin !== location.origin || !url.pathname.startsWith(path + '/')) return send(input, init)
    const action = url.pathname.slice(path.length + 1)
    if (action === 'context') {
      probe.reads++
      const response = await send(input, init)
      if (probe.hold && response.ok) {
        probe.hold = false
        await response.clone().arrayBuffer()
        // 已经完整收到的响应可以在另一窗口撤权后交给页面。不能靠网络中断代替前端的过期校验。
        await new Promise(resolve => { probe.release = resolve })
        probe.delivered = true
      }
      return response
    }
    if (action === 'stop') probe.stops++
    else if (action !== 'policy') probe.other++
    const response = await send(input, init)
    if (action === 'policy' && (init?.method ?? input.method) === 'POST') probe.writes.push(response.status)
    return response
  }
  /** 接收 label（按钮标题字符串），返回唯一可用的可见按钮。歧义或禁用时返回空值，不能误点背景控件。 */
  probe.button = label => {
    const nodes = [...document.querySelectorAll('button')].filter(el =>
      el.getClientRects().length && !el.matches(':disabled') && el.innerText.trim() === label)
    return nodes.length === 1 ? nodes[0] : null
  }
  /** 无参数，展开当前会话的停止说明，无返回值。入口不存在时由操作端中止演练。 */
  probe.expand = () => [...document.querySelectorAll('summary')].find(el =>
    el.getClientRects().length && el.innerText.includes('停止本机项目 AI')).click()
}

/** 接收 app（独立宿主）、browser（浏览器）、project（合成项目标识）及 checks（结果表）。
 * 返回完成信号。每个动作只执行一次，超时、响应不符或窗口间状态串用时立即终止。 */
async function exercise(app, browser, project, checks) {
  const path = '/api/projects-hub/' + encodeURIComponent(project) + '/ai'
  const before = '(' + observe.toString() + ')(' + JSON.stringify(path) + ')'
  const url = app.base + '/#projects/' + encodeURIComponent(project)
  /** 接收 tab（标签）、name（固定检查名）、expression（只读条件），返回完成信号。协议异常不可当作真值。 */
  async function check(tab, name, expression) {
    checks[name] = await tab.until('((p) => !!p && !!(' + expression + '))(window.assistantProbe)', 10000) === true
    if (!checks[name]) throw new Error(name)
  }
  /** 接收 tab（标签）、code（本机操作字符串），返回完成信号。异常不重复执行，避免重放写入。 */
  async function act(tab, code) {
    if (await tab.eval('((p) => { ' + code + '; return true })(window.assistantProbe)') !== true) throw new Error('action')
  }
  /** 接收 tab（标签）和 label（固定按钮名），返回单次点击完成信号。不存在时抛错。 */
  async function click(tab, label) {
    await act(tab, 'p.button(' + JSON.stringify(label) + ').click()')
  }
  const active = 'p.button("禁止此项目使用 AI")'
  const disabled = 'p.button("恢复逐次确认")'
  const paused = 'p.button("重新核对资料") && !p.button("确认更改") && !p.button("禁止此项目使用 AI") && !p.button("恢复逐次确认")'
  /** 接收 name（窗口代号），返回已打开的独立标签，加载失败时中止。 */
  async function open(name) {
    const tab = await browser.tab(url, { before, wait: 0, isolated: true })
    await check(tab, name + 'Entry', 'p.button("项目助手")')
    await click(tab, '项目助手')
    await check(tab, name + 'Ready', active)
    await act(tab, 'p.initial = p.reads')
    return tab
  }
  const first = await open('first')
  const peer = await open('peer')
  // 第一轮正常接收通知。两个窗口都要撤下原资料，禁止背景自动查询主笔记。
  await click(first, '禁止此项目使用 AI')
  await check(first, 'disablePrompt', 'p.button("确认更改")')
  await click(first, '确认更改')
  await check(first, 'disabledHere', paused + ' && p.reads === p.initial')
  await check(peer, 'disabledThere', paused + ' && p.reads === p.initial')
  await click(first, '重新核对资料')
  await click(peer, '重新核对资料')
  await check(first, 'firstDisabled', disabled + ' && p.reads === p.initial + 1')
  await check(peer, 'peerDisabled', disabled + ' && p.reads === p.initial + 1')

  // 第二轮只让旧标签漏收停止通知。保留它已打开的确认框，要求宿主独立拒绝原版本。
  await act(peer, 'p.miss = true')
  await click(peer, '恢复逐次确认')
  await check(peer, 'restorePrompt', 'p.button("确认更改")')
  await act(first, 'p.expand()')
  await check(first, 'stopWhileDisabled', 'p.button("确认停止并撤销")')
  await click(first, '确认停止并撤销')
  await check(first, 'stopReceipt', 'p.stops === 1 && document.body.innerText.includes("已停止本机项目 AI")')
  await check(peer, 'missedNotice', 'p.dropped > 0 && p.button("确认更改")')
  await click(peer, '确认更改')
  await check(peer, 'refused', 'p.writes.length === 1 && p.writes[0] === 409 && ' + paused)
  const restricted = await request(app.api, 'GET', path + '/policy')
  checks.stillDisabled = restricted.policy === 'disabled'
  if (!checks.stillDisabled) throw new Error('stillDisabled')
  await check(peer, 'noAutomaticRead', 'p.reads === p.initial + 1 && !p.button("重新读取")')
  await act(peer, 'p.miss = false')
  await click(peer, '重新核对资料')
  await check(peer, 'reread', disabled + ' && p.reads === p.initial + 2')
  await click(peer, '恢复逐次确认')
  await check(peer, 'freshPrompt', 'p.button("确认更改")')
  await click(peer, '确认更改')
  await check(peer, 'restored', paused + ' && p.reads === p.initial + 2')
  const restored = await request(app.api, 'GET', path + '/policy')
  checks.review = restored.policy === 'review'
  if (!checks.review) throw new Error('review')

  // 第三轮延迟成功的资料响应。收到另一窗口的撤销通知后，再放行已在途的旧资料。
  await click(first, '重新核对资料')
  await check(first, 'firstActive', active + ' && p.reads === p.initial + 2')
  await act(peer, 'p.hold = true')
  await click(peer, '重新核对资料')
  await check(peer, 'held', 'p.release && p.reads === p.initial + 3')
  await act(first, 'p.expand()')
  await check(first, 'stopWhileActive', 'p.button("确认停止并撤销")')
  await click(first, '确认停止并撤销')
  await check(first, 'secondReceipt', 'p.stops === 2 && document.body.innerText.includes("已停止本机项目 AI")')
  await check(peer, 'peerPaused', paused)
  await act(peer, 'p.release()')
  await check(peer, 'lateIgnored', 'p.delivered && p.reads === p.initial + 3 && ' + paused)
  await click(peer, '重新核对资料')
  await check(peer, 'manualResume', active + ' && p.reads === p.initial + 4')
  await act(peer, 'window.dispatchEvent(new PageTransitionEvent("pageshow", { persisted: true }))')
  await check(peer, 'historyCleared', paused + ' && p.reads === p.initial + 4 && !p.other')
  await check(first, 'noReplay', 'p.reads === p.initial + 2 && !p.other && p.stops === 2')
}

const binary = resolve(process.argv[2] || 'bin/dashbord')
const report = { version: 1, build: await fingerprint(binary), checks: {} }
const dir = await mkdtemp(join(tmpdir(), 'projects-assistant-'))
const children = []
let browser
try {
  const app = await startDashbord(binary, join(dir, 'data'), children)
  const base = await emptyWorkspace(app.api)
  const project = await request(app.api, 'POST', base + 'empty', { name: '窗口核对', operation_id: randomUUID() })
  browser = await startChrome(process.env.CHROME || 'google-chrome-stable', dir, children)
  try {
    await exercise(app, browser, project.id, report.checks)
  } catch (error) {
    report.failure = Object.hasOwn(report.checks, error.message) ? error.message : 'unexpected'
  }
  report.browserErrors = browser.errors.length
  report.passed = !report.failure && !report.browserErrors && Object.values(report.checks).every(Boolean)
  console.log(JSON.stringify(report))
  if (!report.passed) process.exitCode = 1
} finally {
  browser?.close()
  await Promise.all(children.reverse().map(stop))
  await rm(dir, { recursive: true, force: true, maxRetries: 3 })
}
