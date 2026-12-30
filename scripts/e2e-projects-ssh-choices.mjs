#!/usr/bin/env node
/** Q7 在隔离工作台核对 SSH 克隆入口。仅当真实接口返回空列表时才注入合成选项，阻止克隆及旧路由请求。
 * 仅输出检查结果和构建摘要。临时目录和浏览器状态不进入偏好、同步或备份。 */
import { mkdir, mkdtemp, rm } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { startChrome, startDashbord } from './lib/e2e-harness.mjs'
import { emptyWorkspace, fingerprint, request, stop } from './lib/project-sampling.mjs'

/** 无参数，在单个标签内安装探针，无返回值。真实响应异常时标记失败，不能由合成数据掩盖。 */
function install() {
  const p = window.choiceProbe = { reads: 0, unexpected: false, result: 'sample' }
  /** 接收 label（文案字符串），返回可见按钮或未定义。保留禁用状态以核对失效选择。 */
  p.button = label => [...document.querySelectorAll('button')].find(b => b.getClientRects().length && b.innerText.trim() === label)
  /** 无参数，返回当前选择框或空值，避免引用弹窗重绘前的控件。 */
  p.select = () => document.querySelector('select[aria-label="托管 SSH 密钥"]')
  /** 无参数，返回仅登记引用的复选框，尚未打开导入面板时返回未定义。 */
  p.reference = () => [...document.querySelectorAll('label')].find(el => el.innerText.includes('仅登记远程引用'))?.querySelector('input')
  const send = window.fetch.bind(window)
  /** 接收 input（请求或地址）与 init（请求配置），返回响应。请求取消照常传递，异常写请求只在标签内拒绝。 */
  window.fetch = async (input, init) => {
    const url = new URL(input instanceof Request ? input.url : input, location.href)
    if (url.origin !== location.origin) return send(input, init)
    if (url.pathname === '/api/deploy/ssh-keys' || /\/projects-hub\/(remote\/import|[^/]+\/clone)$/.test(url.pathname)) {
      p.unexpected = true
      return Response.json({}, { status: 403 })
    }
    if (url.pathname !== '/api/projects-hub/ssh-key-choices/v1') return send(input, init)
    p.reads++
    const result = await send(input, init)
    if (!result.ok || (await result.clone().text()).trim() !== '[]') {
      p.unexpected = true
      return result
    }
    if (p.result === 'error') return Response.json({ error: '样本故障' }, { status: 503 })
    if (p.result === 'empty') return result
    return Response.json([{ id: 'sample', name: '本机样本' }])
  }
}

/** 接收 tab（浏览器标签）、mode（导入、详情或账号设置）、checks（结果字典），返回演练完成信号。仅等待只读条件，动作不重放。 */
async function exercise(tab, mode, checks) {
  /** 接收 expr（页面表达式字符串），返回注入探针作用域后的表达式，错误留给浏览器执行时处理。 */
  const scoped = expr => '((p) => (' + expr + '))(window.choiceProbe)'
  /** 接收 step（步骤名称）、expr（检查条件），返回完成信号。超时或探针异常时中断。 */
  async function check(step, expr) {
    const key = mode + '.' + step
    checks[key] = await tab.until(scoped('p && !p.unexpected && !!(' + expr + ')'), 8000) === true
    if (!checks[key]) throw new Error(key)
  }
  /** 接收 label（可见按钮文案），返回点击完成信号，找不到按钮则中断。 */
  async function click(label) {
    const target = 'p.button(' + JSON.stringify(label) + ')'
    await check(label, target + '?.disabled === false')
    await tab.eval(scoped(target + '.click()'))
  }
  const submit = mode === 'import' ? 'p.button("克隆并纳管")' : 'p.button("开始克隆")'
  if (mode === 'settings') {
    await click('导入项目')
    await click('Git URL')
    await click('管理平台账号')
    await check('lazy', 'p.button("添加平台账号") && !p.reads')
    await click('添加平台账号')
    await check('candidate', 'p.reads && [...document.querySelectorAll("select option")].some(o => o.value === "sample" && o.innerText === "本机样本")')
    await click('返回列表')
    await check('closed', `p.button("添加平台账号") && !document.querySelector('option[value="sample"]')`)
    return
  }
  if (mode === 'import') {
    await click('导入项目')
    await click('Git URL')
    await check('lazy', 'p.reference() && !p.reads')
    await tab.eval(scoped('p.reference().click()'))
    await check('reference', 'p.reference().checked')
    await tab.eval(`document.querySelector('input[placeholder*="git@git.example.com"]').focus()`)
    await tab.type('git@example.invalid:team/import.git')
    await check('noRead', 'p.button("登记远程引用")?.disabled === false && !p.reads && !p.select()')
    await tab.eval(scoped('p.reference().click()'))
  } else {
    await click('一键克隆到本地')
  }
  await check('candidate', 'p.reads && p.select()?.innerText.includes("本机样本") && !' + submit + '?.disabled')
  await tab.eval(scoped('(p.select().value = "sample", p.select().dispatchEvent(new Event("change", { bubbles: true })))'))
  await check('chosen', 'p.select()?.value === "sample" && ' + submit + '?.disabled === false')
  await tab.eval(scoped('(p.result = "empty", window.dispatchEvent(new Event("focus")))'))
  await check('removed', 'p.select()?.value === "sample" && document.body.innerText.includes("原密钥在本机不可用") && ' + submit + '?.disabled')
  await tab.eval(scoped('p.result = "error"'))
  await click('重试读取')
  await check('error', 'document.body.innerText.includes("无法读取托管密钥") && ' + submit + '?.disabled')
  await tab.eval(scoped('p.result = "sample"'))
  await click('重试读取')
  await check('restored', 'p.select()?.value === "sample" && p.select()?.innerText.includes("本机样本") && ' + submit + '?.disabled === false')
}

const binary = resolve(process.argv[2] || 'bin/dashbord')
const report = { build: await fingerprint(binary), checks: {} }
const root = await mkdtemp(join(tmpdir(), 'projects-ssh-choices-'))
const children = []
let browser
try {
  const home = join(root, 'home')
  await mkdir(home)
  const app = await startDashbord(binary, join(root, 'data'), children, { HOME: home, GIT_ALLOW_PROTOCOL: '' })
  const base = await emptyWorkspace(app.api)
  const refs = await request(app.api, 'POST', base + 'remote/import', {
    items: [{ name: '远端样本', repo_url: 'git@example.invalid:team/demo.git' }], mode: 'reference',
  })
  const id = refs.results[0]?.project?.id
  if (!id) throw new Error('远端引用初始化失败')
  browser = await startChrome(process.env.CHROME || 'google-chrome-stable', root, children)
  for (const mode of ['import', 'detail', 'settings']) {
    const tab = await browser.tab(app.base + '/#projects' + (mode === 'detail' ? '/' + id : ''), {
      wait: 0, isolated: true, before: '(' + install.toString() + ')()',
    })
    try {
      await exercise(tab, mode, report.checks)
    } finally {
      await tab.close()
    }
  }
  report.browserErrors = browser.errors.length
  report.passed = !report.browserErrors && Object.values(report.checks).every(Boolean)
} catch (error) {
  report.passed = false
  report.failure = Object.hasOwn(report.checks, error.message) ? error.message : 'unexpected'
} finally {
  browser?.close()
  await Promise.all(children.reverse().map(stop))
  await rm(root, { recursive: true, force: true, maxRetries: 3 })
}
console.log(JSON.stringify(report))
if (!report.passed) process.exitCode = 1
