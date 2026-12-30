#!/usr/bin/env node
/** Q7 本机路径选择与重复占用。全程使用隔离的工作台和主目录，不保存真实路径、项目标识或浏览器内容。
 * 完整程序通过公开选择器确认目录，裁剪程序直接输入路径。两者均要求原计划不变，取消和重复提交无副作用。 */
import { randomUUID } from 'node:crypto'
import { mkdir, mkdtemp, realpath, rm } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { isDeepStrictEqual } from 'node:util'
import { startChrome, startDashbord } from './lib/e2e-harness.mjs'
import { emptyWorkspace, fingerprint, request, stop } from './lib/project-sampling.mjs'

/** 无参数，在独立标签登记可见按钮和绑定响应探针，无返回值。只记录状态码，不修改请求或响应。 */
function install() {
  const p = window.bindingProbe = { writes: [], previews: [] }
  /** 接收 label（按钮文案字符串），返回首个可用的可见按钮，缺失时返回未定义。 */
  p.button = label => [...document.querySelectorAll('button')].find(item =>
    !item.disabled && item.getClientRects().length && item.innerText.trim() === label)
  const send = window.fetch.bind(window)
  /** 接收 input（地址或请求对象）、init（请求选项），返回原始响应，网络失败原样传播。 */
  window.fetch = async (input, init) => {
    const url = new URL(input instanceof Request ? input.url : input, location.href)
    const result = await send(input, init)
    if (url.origin === location.origin && url.pathname.startsWith('/api/projects-hub/')) {
      if (url.pathname.endsWith('/bind-local')) p.writes.push(result.status)
      if (url.pathname.endsWith('/scan')) p.previews.push(result.status)
    }
    return result
  }
}

/** 接收 api（临时工作台请求函数）、root（公开项目前缀）和 name（合成名称），返回项目及绑定前计划。
 * 先有里程碑再创建关联任务，避免空计划相等造成误报。任一创建或回读失败均停止。 */
async function prepare(api, root, name) {
  const project = await request(api, 'POST', root + 'empty', { name, operation_id: randomUUID() })
  const base = root + encodeURIComponent(project.id) + '/'
  const goal = await request(api, 'POST', base + 'milestones', {
    title: '原里程碑', weight: 1, remind_minutes: -1, operation_id: randomUUID(),
  })
  const task = await request(api, 'POST', base + 'tasks', {
    title: '原任务', milestone_id: goal.id, status: 'todo', remind_minutes: -1, operation_id: randomUUID(),
  })
  const plan = await request(api, 'GET', base + 'plan')
  const before = await request(api, 'GET', base + 'detail')
  if (before.local_dir || !before.updated_at || plan.tasks[0]?.id !== task.id || plan.milestones[0]?.id !== goal.id ||
      plan.tasks[0].milestone_id !== goal.id) throw new Error('计划样本不完整')
  return { base, before, plan }
}

/** 接收 tab（浏览器标签）、dir（临时目录）、name（检查名称前缀）、report（脱敏报告），返回控件操作函数。
 * 等待只读条件成功后每个动作限执行一次，不重复触发绑定。控件失效或页面超时抛出步骤名。 */
function controls(tab, dir, name, report) {
  /** 接收 step（步骤字符串）和 expr（页面只读条件），返回完成信号，超时记录失败。 */
  async function check(step, expr) {
    const key = name + '.' + step
    report.checks[key] = await tab.until('((p) => !!p && !!(' + expr + '))(window.bindingProbe)', 8000) === true
    if (!report.checks[key]) throw new Error(key)
  }
  /** 接收 label（控件文案字符串），点击一次，无业务返回值。按钮缺席时中止。 */
  async function click(label) {
    const target = 'p.button(' + JSON.stringify(label) + ')'
    await check(label, target)
    if (await tab.eval('((p) => { ' + target + '.click(); return true })(window.bindingProbe)') !== true) throw new Error('点击失败')
  }
  /** 接收 cancel（布尔值，是否取消），返回选择完成信号。完整程序先等待初始目录，防止异步加载覆盖输入。 */
  async function choose(cancel) {
    await click('绑定本机路径')
    const manual = report.withoutOperations
    const field = manual ? 'input[aria-label="本机路径"]' : 'input[placeholder*="输入本机路径"]'
    const input = 'document.querySelector(' + JSON.stringify(field) + ')'
    await check('picker' + (cancel ? 'Cancel' : 'Confirm'), input + (manual ? '' : '?.value'))
    if (cancel) {
      await click('取消')
      await check('cancelled', '!' + input + ' && !p.writes.length')
      return
    }
    await tab.eval(input + '.select()')
    await tab.type(dir)
    await check('typed', input + '.value === ' + JSON.stringify(dir))
    if (!manual) {
      await click('跳转')
      await check('directory', 'document.body.innerText.includes(' + JSON.stringify('当前：' + dir) + ')')
    }
    await click(manual ? '使用此路径' : '选择当前目录')
  }
  return { check, click, choose }
}

const binary = resolve(process.argv[2] || 'bin/dashbord')
const report = { build: await fingerprint(binary), withoutOperations: process.argv.includes('--without-operations'), checks: {} }
const root = await realpath(await mkdtemp(join(tmpdir(), 'projects-binding-')))
const home = join(root, 'home')
const dir = join(home, 'fixture')
const children = []
let browser
try {
  await mkdir(dir, { recursive: true })
  const app = await startDashbord(binary, join(root, 'data'), children, { HOME: home, GIT_ALLOW_PROTOCOL: '' })
  const base = await emptyWorkspace(app.api)
  browser = await startChrome(process.env.CHROME || 'google-chrome-stable', root, children)
  for (const conflict of [false, true]) {
    const { before, plan, base: path } = await prepare(app.api, base, conflict ? '重复选择' : '原有项目')
    const tab = await browser.tab(app.base + '/#projects/' + before.id, {
      wait: 0, isolated: true, before: '(' + install.toString() + ')()',
    })
    const key = conflict ? 'conflict' : 'bind'
    const { check, choose, click } = controls(tab, dir, key, report)
    try {
      if (!conflict) await choose(true)
      await choose(false)
      await check('receipt', 'p.writes.join() === "' + (conflict ? 409 : 200) + '" && document.body.innerText.includes(' +
        JSON.stringify(conflict ? '该路径已被项目「原有项目」纳管' : '已绑定本地路径') + ')')
      const after = await request(app.api, 'GET', path + 'detail')
      const saved = await request(app.api, 'GET', path + 'plan')
      report.checks[key + '.preserved'] = after.id === before.id && isDeepStrictEqual(plan, saved) &&
        (conflict ? !after.local_dir && after.updated_at === before.updated_at : after.local_dir === dir)
      if (!report.checks[key + '.preserved']) throw new Error('绑定后的项目或计划不符')
      if (conflict) {
        await click('导入项目')
        const input = 'document.querySelector(\'input[placeholder*="my-binary"]\')'
        await check('import', input)
        await tab.eval(input + '.focus()')
        await tab.type(dir)
        await tab.key('Enter')
        await check('preview', 'p.previews.join() === "200" && !!document.querySelector(\'input[placeholder*="自动使用目录"]\')')
        await check('noRetry', 'p.writes.join() === "409"')
      }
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
