#!/usr/bin/env node
/** 项目资料联验。只在临时工作台使用公开页面、项目接口和宿主功能设置，报告不记录笔记、请求体或浏览器身份。 */
import { randomUUID } from 'node:crypto'
import { mkdtemp, rm } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { startChrome, startDashbord } from './lib/e2e-harness.mjs'
import { emptyWorkspace, fingerprint, request, stop } from './lib/project-sampling.mjs'

/** 接收 id（合成项目标识字符串），在页面启动前安装观察器，无返回值。只延后一次真实回执，不改动服务端响应。 */
function observe(id) {
  const p = window.knowledgeProbe = { reads: 0, writes: 0, title: '权限样本手册' }
  const base = '/api/projects-hub/' + encodeURIComponent(id)
  const send = window.fetch.bind(window)
  /** 接收 input（请求或地址）及 init（可选请求参数），返回原响应。宿主错误直接传播，页面关闭时放弃等待。 */
  window.fetch = async (input, init) => {
    const url = new URL(input instanceof Request ? input.url : input, location.href)
    const method = init?.method || input.method || 'GET'
    if (url.origin === location.origin && url.pathname === base + '/note-tree' && method === 'GET') p.reads++
    if (url.origin !== location.origin || url.pathname !== base + '/knowledge/create' || method !== 'POST') return send(input, init)
    p.writes++
    const result = await send(input, init)
    if (result.ok && p.writes === 1) {
      // 服务端先完成创建，浏览器随后切网并重新核对同一个根。控制端最后放行回执以验证不会自动导航。
      await result.clone().arrayBuffer()
      await new Promise(resolve => { p.release = resolve })
    }
    return result
  }
  /** 接收 label（按钮标题字符串），返回可操作的同名按钮，找不到时返回未定义。 */
  p.button = label => Array.from(document.querySelectorAll('button')).find(node =>
    node.getClientRects().length && !node.matches(':disabled') && node.innerText.trim() === label)
  /** 接收 label（输入框名称字符串），返回对应元素或空值。 */
  p.input = label => document.querySelector('input[aria-label="' + label + '"]')
  /** 接收 label、value（输入框名称及合成文本），通过原生输入事件填写受控表单，无返回值。缺少控件时抛错。 */
  p.fill = (label, value) => {
    const node = p.input(label)
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value').set.call(node, value)
    node.dispatchEvent(new Event('input', { bubbles: true }))
  }
  /** 无参数，返回同时命中样本标题的可见按钮数。目录和检索结果各自需要一个独立入口。 */
  p.matches = () => Array.from(document.querySelectorAll('button')).filter(node =>
    node.getClientRects().length && node.innerText.includes(p.title)).length
  /** 无参数，返回带笔记来源和时间的检索项是否可见。不能将目录或通知中的重复标题视为检索命中。 */
  p.noteResult = () => Array.from(document.querySelectorAll('button time')).some(time => {
    const row = time.closest('button')
    return row.getClientRects().length && row.innerText.trim().startsWith('笔记') && row.innerText.includes(p.title)
  })
  /** 无参数，返回是否仍在原项目且可见页面已撤下目录和检索标题，防止整个页面退出导致假通过。 */
  p.cleared = () => location.hash === '#projects/' + id && !!p.input('检索词') &&
    !document.body.innerText.includes(p.title) && !document.body.innerText.includes('资料核验 · 项目文档')
}

/** 接收 tab（隔离标签）、api（控制端请求函数）、path（项目路径字符串）和 checks（布尔结果表），返回完成信号。
 * 每个写入只发起一次。等待期间只检查页面状态，不重试写入或使用私有存储判断权限。 */
async function exercise(tab, api, path, checks) {
  /** 接收 name（检查名）与 expression（只读表达式字符串），返回完成信号。超时或异常以检查名中止。 */
  async function check(name, expression) {
    checks[name] = await tab.until('((p) => !!p && !!(' + expression + '))(window.knowledgeProbe)', 8000) === true
    if (!checks[name]) throw new Error(name)
  }
  /** 接收 code（页面操作字符串），返回完成信号。动作抛错后停止，避免重复创建。 */
  async function act(code) {
    if (await tab.eval('((p) => { ' + code + '; return true })(window.knowledgeProbe)') !== true) throw new Error('action')
  }
  /** 接收 name（场景名称字符串），按默认全部来源搜索，返回完成信号。只命中目录时判为失败。 */
  async function search(name) {
    await act('p.fill("检索词", "权限样本")')
    await check(name + 'Ready', 'p.button("检索") && document.querySelector(\'select[aria-label="来源"]\').value === "all"')
    await act('p.input("检索词").form.requestSubmit()')
    await check(name, 'p.matches() >= 2 && p.noteResult()')
  }
  await check('overview', 'p.button("查看资料")')
  await act('p.button("查看资料").click()')
  await check('unlinked', 'p.button("新建项目文档")')
  await act('p.button("新建项目文档").click()')
  await check('linked', 'p.button("新建子笔记") && p.input("资料标题") && p.input("检索词")')
  const initial = await request(api, 'GET', path + '/note-tree')
  checks.root = initial.status === 'linked' && !!initial.note_id && initial.note_id === initial.root?.id && !initial.children.length
  if (!checks.root) throw new Error('root')

  // 先只投递网络通知，临时宿主保持可达。主目录核权后应保留人工输入，且不自动提交。
  await act('p.fill("资料标题", p.title)')
  await check('draft', 'p.button("从模板新建")')
  await act('p.before = p.reads; window.dispatchEvent(new Event("offline"))')
  await check('local', 'p.reads > p.before && p.input("资料标题")?.value === p.title && !p.writes')
  await act('p.button("从模板新建").click()')
  await check('held', 'p.release && p.writes === 1')
  await act('p.before = p.reads; window.dispatchEvent(new Event("online"))')
  await check('rechecked', 'p.reads > p.before && p.matches() === 1 && p.input("资料标题")?.disabled')
  await act('p.release()')
  await check('noRedirect', 'p.input("资料标题")?.value === "" && !p.input("资料标题").disabled && p.matches() === 1')
  await search('combined')

  // 再切断标签网络，控制端不受影响。重连可能触发重新建立会话，因此显式重查后才停用提供方。
  await tab.offline(true)
  await check('offline', '!navigator.onLine && p.cleared() && document.body.innerText.includes("暂时无法核对笔记关联")')
  await tab.offline(false)
  await check('recovered', 'navigator.onLine && p.button("新建子笔记") && p.matches() >= 1')
  await search('beforeDisable')
  await request(api, 'PUT', '/api/features/notes', { enabled: false })
  await check('disabled', 'p.cleared() && document.body.innerText.includes("笔记模块未启用")')
  const unavailable = await request(api, 'GET', path + '/note-tree')
  // 能力未注册和显式拒绝都必须撤下全部标题，不能把停用误报为已删除或未关联。
  checks.hidden = unavailable.note_id === initial.note_id && ['unavailable', 'denied'].includes(unavailable.status) && !unavailable.root && !unavailable.children.length
  await request(api, 'PUT', '/api/features/notes', { enabled: true })
  await check('enabled', 'p.button("新建子笔记") && p.matches() === 1 && !p.input("检索词").value && p.writes === 1')
  const restored = await request(api, 'GET', path + '/note-tree')
  checks.preserved = restored.status === 'linked' && restored.root?.id === initial.note_id && restored.children.length === 1 &&
    restored.children[0].title === '权限样本手册'
}

const binary = resolve(process.argv[2] || 'bin/dashbord')
const report = { version: 1, build: await fingerprint(binary), checks: {} }
const dir = await mkdtemp(join(tmpdir(), 'projects-knowledge-'))
const children = []
let browser
try {
  const app = await startDashbord(binary, join(dir, 'data'), children)
  const base = await emptyWorkspace(app.api)
  const notes = (await request(app.api, 'GET', '/api/features')).find(item => item.id === 'notes')
  if (!notes?.enabled) await request(app.api, 'PUT', '/api/features/notes', { enabled: true })
  const project = await request(app.api, 'POST', base + 'empty', { name: '资料核验', operation_id: randomUUID() })
  browser = await startChrome(process.env.CHROME || 'google-chrome-stable', dir, children)
  const tab = await browser.tab(app.base + '/#projects/' + project.id, {
    wait: 0, isolated: true, before: '(' + observe.toString() + ')(' + JSON.stringify(project.id) + ')',
  })
  try {
    await exercise(tab, app.api, base + encodeURIComponent(project.id), report.checks)
  } catch (error) {
    report.failure = Object.hasOwn(report.checks, error.message) ? error.message : 'unexpected'
  } finally {
    await tab.close()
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
