#!/usr/bin/env node
/** Q20、Q21 在临时工作台同时核对迭代结转、任务进度及独立验收。只记录检查结果，不输出正文或令牌。 */
import { randomUUID } from 'node:crypto'
import { mkdtemp, rm } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { startChrome, startDashbord } from './lib/e2e-harness.mjs'
import { emptyWorkspace, fingerprint, request, stop } from './lib/project-sampling.mjs'

/** 接收 api（隔离宿主的请求函数），返回一个含 31 个待决项的项目。任一创建失败立即停止。
 * 父项和已取消子项都有估算，误计任意一项都会改变件数和估算分母。两个里程碑权重不同且均未验收。 */
async function prepare(api) {
  const root = await emptyWorkspace(api)
  const project = await request(api, 'POST', root + 'empty', { name: '结转核对', operation_id: randomUUID() })
  const path = root + encodeURIComponent(project.id) + '/'
  const source = await request(api, 'POST', path + 'iterations', {
    title: '本期', cadence: 'week', start: '2027-01-01', operation_id: randomUUID(),
  })
  const goals = []
  for (const weight of [1, 3]) {
    goals.push(await request(api, 'POST', path + 'milestones', {
      title: '目标' + weight, weight, remind_minutes: -1, operation_id: randomUUID(),
    }))
  }
  const tasks = []
  /** 接收 title（标题）、estimate（点数）、goal（可选目标）、status（状态）、parent（可选父级）及 cancelled（取消标志）。
   * 返回服务端任务，创建失败抛错。所有任务的迭代独立于里程碑归属。 */
  async function add(title, estimate, goal, status = 'todo', parent, cancelled = false) {
    const row = await request(api, 'POST', path + 'tasks', {
      title, status, iteration_id: source.id, milestone_id: goal?.id, end_reason: cancelled ? 'cancelled' : undefined,
      work: { estimate, parent_task_id: parent?.id }, operation_id: randomUUID(), remind_minutes: -1,
    })
    tasks.push(row)
    return row
  }
  const parent = await add('保留父任务', 40, goals[0])
  await add('已完成的子任务', 2, goals[0], 'done', parent)
  const carry = await add('结转子任务', 6, goals[0], 'doing', parent)
  await add('取消项', 8, goals[0], 'done', parent, true)
  await add('另一目标', 5, goals[1], 'done')
  const backlog = await add('待规划任务', 0)
  for (let i = 1; i <= 28; i++) await add('保留项' + i, 0)
  return { root, path, project, source, tasks, carry, backlog, goals }
}

/** 接收 closePath（本轮迭代关闭路径），在页面安装观察器，无返回值。仅丢弃首次成功确认的回执，
 * 预览、失败和重试均使用原请求。超时由外层检查报告，测试页面不持久化请求。 */
function install(closePath) {
  const p = window.iterationProbe = { sends: 0, same: true }
  const send = window.fetch.bind(window)
  let original
  /** 接收 input（请求或地址）、init（配置），返回真实响应或模拟的回执丢失异常。 */
  window.fetch = async (input, init) => {
    const url = new URL(input instanceof Request ? input.url : input, location.href)
    if (url.origin !== location.origin || url.pathname !== closePath) return send(input, init)
    const body = init?.body ?? (input instanceof Request ? await input.clone().text() : '')
    if (!JSON.parse(body).confirm) return send(input, init)
    p.sends++
    original ??= body
    p.same &&= original === body
    const response = await send(input, init)
    if (response.ok && p.sends === 1) {
      await response.arrayBuffer()
      throw new TypeError('模拟确认回执丢失')
    }
    return response
  }
  /** 接收 text（按钮全文），返回唯一可见按钮，找不到或有歧义时返回空值。 */
  p.button = text => {
    const rows = [...document.querySelectorAll('button')].filter(el => el.getClientRects().length && el.textContent.trim() === text)
    return rows.length === 1 ? rows[0] : null
  }
  /** 接收 text（按钮全文），点击一次并返回是否触发，不可用时不模拟提交。 */
  p.click = text => {
    const el = p.button(text)
    if (!el || el.disabled) return false
    el.click()
    return true
  }
  /** 接收 select（下拉控件）与 value（目标值），返回是否成功选择。不绕过禁用状态。 */
  p.choose = (select, value) => {
    if (!select || select.matches(':disabled') || ![...select.options].some(o => !o.disabled && o.value === value)) return false
    if (select.value !== value) {
      select.value = value
      select.dispatchEvent(new Event('change', { bubbles: true }))
    }
    return true
  }
  /** 无参数，返回本页可见逐项选择控件，排除独立的后继迭代选择器。 */
  p.page = () => [...document.querySelectorAll('[role=dialog] select[aria-label^="任务 #"]')]
  /** 接收 values（件数、估算、权重、验收四个期望值），返回按页面顺序逐项比对结果。 */
  p.metrics = values => {
    const observed = [...document.querySelectorAll('section[aria-label="当前筛选范围的项目进度"] dt + dd')]
    return observed.length === values.length && observed.every((node, i) => node.textContent.trim() === values[i])
  }
}

/** 接收 app（临时宿主）、browser（浏览器）、data（样本）和 checks（布尔结果表），返回完成信号。
 * 服务端顺序由稳定标识决定。按控件上的真实编号选去向，不能假定第一页里必然有待结转项。 */
async function run(app, browser, data, checks) {
  const { path, root, source, project, tasks, carry, backlog, goals } = data
  const route = path + 'iterations/' + encodeURIComponent(source.id) + '/close'
  const tab = await browser.tab(app.base + '/#projects/' + encodeURIComponent(project.id), {
    wait: 0, isolated: true, before: '(' + install.toString() + ')(' + JSON.stringify(route) + ')',
  })
  /** 接收 name（固定检查名称）和 expression（布尔表达式），无返回值。只接受严格为真的结果，超时中止。 */
  async function check(name, expression) {
    checks[name] = await tab.until('((p) => !!p && (' + expression + '))(window.iterationProbe)', 10000) === true
    if (!checks[name]) throw new Error(name)
  }
  /** 接收 count（本页期望行数），逐个提交控件变更，返回完成信号。没有命中控件时停止，不把缺项当作保留。 */
  async function decide(count) {
    for (let i = 0; i < count; i++) {
      const ok = await tab.eval(`((p) => {
        const el = p.page()[${i}]
        const number = Number(el?.getAttribute('aria-label')?.match(/#([0-9]+)/)?.[1])
        return !!number && p.choose(el, number === ${carry.number} ? 'next' : number === ${backlog.number} ? 'backlog' : 'keep')
      })(iterationProbe)`)
      if (ok !== true) throw new Error('decisions')
    }
  }
  try {
    await check('plan', `!!document.querySelector('[data-task-board]') || p.click('计划') ||
      p.choose([...document.querySelectorAll('select')].find(el => el.closest('label')?.textContent.includes('项目区域')), 'plan')`)
    await check('filter', `p.choose(document.querySelector('select[aria-label="筛选迭代"]'), ${JSON.stringify(source.id)})`)
    await check('before', 'p.metrics(["6.3%","53.8%","87.5%","0 / 2"])')
    // 目标按钮包含父任务和取消项，进度分母则排除两者。核对筛选入口与三种统计各自的范围。
    await check('counts', `['目标1 4', '目标3 1', '未分配 29'].every(text => !!p.button(text))`)
    await check('open', 'p.click("结束迭代")')
    await check('firstPage', 'p.page().length === 30 && p.button("确认结束")?.disabled === true')
    await check('initialChoice', 'p.choose(p.page()[0], "keep")')
    await check('oneSelected', 'document.querySelector("[role=dialog]").innerText.includes("已选择 1 / 31 项")')
    // 只改已完成成员，未完成列表不会改变。客户端仍须按服务端摘要清空旧决定。
    const done = tasks.find(row => row.status === 'done' && !row.end_reason)
    await request(app.api, 'PUT', root + 'tasks/' + encodeURIComponent(done.id), {
      ...done, title: '已完成成员已复核', expected_updated_at: done.updated_at,
    })
    await check('invalidated', `document.querySelector('[role=dialog]').innerText.includes('请重新选择全部去向') &&
      p.page().length === 30 && p.page().every(el => !el.value)`)
    await decide(30)
    await check('stillMissing', 'p.button("确认结束")?.disabled === true && p.click("定位首个未选项")')
    await check('lastPage', 'p.page().length === 1 && document.activeElement === p.page()[0]')
    await decide(1)
    await check('target', `((s) => s?.options.length === 2 && p.choose(s,s.options[1].value))(document.querySelector('[aria-label="结转至下一期"]'))`)
    await check('confirm', 'p.click("确认结束")')
    await check('lost', 'p.sends === 1 && !p.page().length && !!p.button("重试原决定")')
    await check('retry', 'p.click("重试原决定")')
    await check('closed', 'p.sends === 2 && p.same && !document.querySelector("[role=dialog]") && p.metrics(["6.7%","100%","100%","0 / 2"])')
    await check('history', `((s) => { if (!s || !s.textContent.includes('31 项')) return false; s.open = true; return true })(
      document.querySelector('section[aria-label="迭代"] details'))`)
    // 只操作历史中的翻页控件，避免误点计划内其他列表。每页另有一行后继说明。
    await check('historyPage', `((s) => {
      const button = [...s.querySelectorAll('button')].find(el => el.textContent === '下一页')
      if (!button || button.disabled || s.querySelectorAll('p').length !== 31) return false
      button.click()
      return true
    })(document.querySelector('section[aria-label="迭代"] details'))`)
    await check('historyLastPage', `((s) => s.innerText.includes('31–31 / 31') && s.querySelectorAll('p').length === 2 &&
      [...s.querySelectorAll('button')].some(el => el.textContent === '下一页' && el.disabled))(
      document.querySelector('section[aria-label="迭代"] details'))`)
    const saved = await request(app.api, 'GET', path + 'plan')
    const ending = saved.iterations.find(row => row.id === source.id)?.ending
    const next = saved.iterations.find(row => row.id === ending?.next_id)
    checks.successor = saved.iterations.length === 2 && !!next && next.start === '2027-01-08' && next.end === '2027-01-14'
    checks.independent = saved.milestones.length === 2 && goals.every(goal =>
      saved.milestones.some(row => row.id === goal.id && !row.done && row.updated_at === goal.updated_at))
    checks.members = saved.tasks.length === tasks.length && !!ending && Object.keys(ending.decisions).length === 31 && tasks.every(task => {
      const row = saved.tasks.find(candidate => candidate.id === task.id)
      const expected = task.id === carry.id ? next?.id : task.id === backlog.id ? '' : source.id
      const choice = task.status === 'done' ? undefined : task.id === carry.id ? 'next' : task.id === backlog.id ? 'backlog' : 'keep'
      return !!row && row.status === task.status && row.end_reason === task.end_reason && row.milestone_id === task.milestone_id &&
        (row.work?.iteration_id ?? '') === expected && row.work?.parent_task_id === task.work?.parent_task_id &&
        ending.decisions[task.id] === choice
    })
  } finally { await tab.close() }
}

const binary = resolve(process.argv[2] || 'bin/dashbord')
const build = await fingerprint(binary)
const dir = await mkdtemp(join(tmpdir(), 'projects-iterations-'))
const children = []
const checks = {}
let browser
try {
  const app = await startDashbord(binary, join(dir, 'data'), children)
  const data = await prepare(app.api)
  browser = await startChrome(process.env.CHROME || 'google-chrome-stable', dir, children)
  await run(app, browser, data, checks)
} catch {
  checks.completed = false
} finally {
  browser?.close()
  await Promise.all(children.reverse().map(stop))
  await rm(dir, { recursive: true, force: true, maxRetries: 3 })
}
const passed = checks.members === true && Object.values(checks).every(Boolean)
console.log(JSON.stringify({ version: 1, build, checks, passed }))
if (!passed) process.exitCode = 1
