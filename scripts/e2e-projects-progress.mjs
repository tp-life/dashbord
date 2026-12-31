#!/usr/bin/env node
/** Q21、Q26 万任务进度与甘特图核对。仅在临时工作台通过公开接口创建合成数据，页面使用独立浏览器配置。
 * 进度是项目数据的只读投影。报告只留样本规模、聚合数及检查结果，不写入同步或备份。 */
import assert from 'node:assert/strict'
import { randomUUID } from 'node:crypto'
import { mkdtemp, rm } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { startChrome, startDashbord } from './lib/e2e-harness.mjs'
import { openBoard } from './lib/project-board-browser.mjs'
import { emptyWorkspace, fingerprint, request, stop } from './lib/project-sampling.mjs'

/** 接收 api（独立工作台请求函数）及 timeline（是否核对跨段依赖的布尔值），返回项目身份和样本规模。每组先写父项再逐项写入，
 * 防止并行创建改变父子归属。任一回执、正式计划中的身份或分布不符即停止，不对失败请求盲重试。 */
async function seed(api, timeline) {
  const base = await emptyWorkspace(api)
  const { id } = await request(api, 'POST', base + 'empty', { name: '万任务进度', operation_id: randomUUID() })
  const path = base + encodeURIComponent(id) + '/'
  const goals = []
  for (const [title, weight, done] of [['基础版本', 3, false], ['联合验证', undefined, false],
    ['仅展示', 0, false], ['空项验收', 1000000, true]]) {
    const goal = await request(api, 'POST', path + 'milestones', { title, weight, done, remind_minutes: -1 })
    assert.ok(goal.id && goal.project_id === id && goal.weight === weight && goal.done === done, '里程碑样本不完整')
    goals.push(goal.id)
  }
  // 每十张中，首张是次张的跨目标父项，第五张已取消。只有这两张退出整板统计，
  // 但单筛首个里程碑时父项要重新计入。最后两张未归属，零估算与零权重分别核对。
  const group = [
    [0, 'todo', 20, 'feature', 3], [1, 'done', 3, 'bug', 3],
    [0, 'done', 5, 'bug', 3], [0, 'doing', 0, 'feature', 3],
    [0, 'done', 7, 'bug', 3, 'cancelled'], [1, 'done', 2, 'feature', 1],
    [1, 'todo', 6, 'bug', 1], [2, 'done', 4, 'bug', 3],
    [null, 'todo', 1, 'feature', 1], [null, 'done', 0, 'feature', 1],
  ]
  const tasks = new Map()
  let prerequisite
  for (let batch = 0; batch < 1000; batch++) {
    let parent
    for (const [index, [goal, status, estimate, task_type, priority, end_reason]] of group.entries()) {
      const number = tasks.size + 1
      const title = (batch === 999 ? '抽样' : '常规') + number
      const body = { title, milestone_id: goal === null ? '' : goals[goal], status, task_type, priority, end_reason,
        operation_id: randomUUID(), remind_minutes: -1, work: { estimate, parent_task_id: index === 1 ? parent : undefined } }
      // 只在甘特图联验时加一条跨段依赖。前置未计划，隐藏前置行也应保留原警告。
      if (timeline && number === 5009) body.dependency_edit = { task_ids: [prerequisite], blocked: false, waiting: false }
      const row = await request(api, 'POST', path + 'tasks', body)
      assert.ok(row.id && !tasks.has(row.id) && row.number === number, '创建任务发生编号或标识冲突')
      if (number === 4) prerequisite = row.id
      if (!index) parent = row.id
      tasks.set(row.id, body)
    }
  }
  const plan = await request(api, 'GET', path + 'plan')
  assert.equal(plan.milestones.length, 4)
  assert.equal(plan.tasks.length, 10000)
  for (const row of plan.tasks) {
    const expected = tasks.get(row.id)
    // 先核对计划中确有这条生效的依赖，避免把样本创建失败误判为筛选丢失前置项。
    if (expected?.dependency_edit) assert.equal(row.work?.dependencies?.[prerequisite] % 2, 1, '跨段依赖未生效')
    assert.ok(expected && row.project_id === id && row.status === expected.status && row.title === expected.title &&
      row.priority === expected.priority && row.task_type === expected.task_type && row.end_reason === expected.end_reason &&
      row.milestone_id === expected.milestone_id && (row.work?.estimate ?? 0) === expected.work.estimate &&
      row.work?.parent_task_id === expected.work.parent_task_id && !row.parent_unavailable, '任务回读与样本不符')
    tasks.delete(row.id)
  }
  assert.equal(tasks.size, 0)
  return { id, cards: plan.tasks.length, goals: plan.milestones.length }
}

/** 在浏览器中安装只读观测和筛选操作，无参数、无返回值。找不到唯一控件时返回失败，不从应用内部状态读取答案。 */
function install() {
  const panel = window.progressProbe = {}
  /** 接收 label（里程碑名称与总卡数），返回页面中唯一匹配的按钮，歧义或不可见时返回空值。 */
  panel.button = label => {
    const buttons = [...document.querySelectorAll('button')].filter(el => el.getClientRects().length && el.textContent.trim() === label)
    return buttons.length === 1 ? buttons[0] : null
  }
  /** 接收 filter（筛选名字符串）和 value（目标值字符串），返回是否已发出一次选择或输入，控件未就绪时返回假。 */
  panel.apply = (filter, value) => {
    if (filter === 'goal') {
      const button = panel.button(value)
      if (!button || button.disabled) return false
      button.click()
      return true
    }
    if (filter === 'query' || filter === 'timeline') {
      const field = document.querySelector(filter === 'timeline' ? 'input[aria-label="筛选甘特图任务"]' : 'input[placeholder="搜索看板任务或 #编号"]')
      if (!field || field.disabled) return false
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value').set.call(field, value)
      field.dispatchEvent(new Event('input', { bubbles: true }))
      return true
    }
    const menu = document.querySelector('select[aria-label="' + filter + '"]')
    if (!menu || menu.disabled || ![...menu.options].some(o => !o.disabled && o.value === value)) return false
    menu.value = value
    menu.dispatchEvent(new Event('change', { bubbles: true }))
    return true
  }
  /** 无参数，返回屏幕显示的指标、分子分母和覆盖说明。筛选期间仍须保持全项目卡片数与里程碑进度。 */
  panel.read = () => {
    const section = document.querySelector('section[aria-label="当前筛选范围的项目进度"]')
    const counts = ['全部 10000', '基础版本 4000', '联合验证 3000', '仅展示 1000', '空项验收 0', '未分配 2000']
    if (!section || !counts.every(label => panel.button(label))) return null
    const goal = [...document.querySelectorAll('button')].find(el => el.textContent.includes('基础版本') && el.textContent.includes('权重 3'))
    if (!goal?.textContent.includes('1000/2000 项完成')) return null
    return [...section.querySelectorAll('dd,p')].map(node => node.textContent.trim())
  }
}

/** 接收 tab（隔离标签对象）和 id（项目标识字符串），返回实际完成核对的筛选次数。
 * 以下值按每十张样本独立计算，不借用业务模块统计函数。任一筛选超时、分母、比率或全项目卡片数错误均中止。 */
async function verify(tab, id) {
  assert.equal(await tab.until('(' + openBoard.toString() + ')(' + JSON.stringify(id) + ')', 25000), true, '计划未打开')
  await tab.eval('(' + install.toString() + ')()')
  let checks = 0
  /** 接收 action（可选的控件和值数组）与 expected（按页面顺序排列的文字数组）。仅重读，不重复发送事件，无返回值。 */
  async function check(action, expected) {
    if (action) assert.equal(await tab.eval('progressProbe.apply(...' + JSON.stringify(action) + ')'), true, '筛选控件不可用')
    const ready = await tab.until('JSON.stringify(progressProbe.read()) === ' + JSON.stringify(JSON.stringify(expected)), 5000)
    if (ready !== true) assert.deepEqual(await tab.eval('progressProbe.read()'), expected, '进度范围 ' + (checks + 1))
    checks++
  }
  const empty = '当前范围没有有效任务的目标 · 空项验收'
  const zero = '权重为零的目标 · 仅展示'
  const all = ['62.5%', '5000 / 8000 项完成', '66.7%', '14000 / 21000 点', '54.2%', '有效权重合计 4',
    '1 / 4', '已验收里程碑', '未估算 2000 项 · 估算覆盖率 75% · 未归属里程碑 2000 项', empty, zero]
  await check(null, all)
  await check(['筛选任务优先级', '3'], ['75%', '3000 / 4000 项完成', '100%', '12000 / 12000 点', '62.5%', '有效权重合计 4',
    '1 / 4', '已验收里程碑', '未估算 1000 项 · 估算覆盖率 75% · 未归属里程碑 0 项', empty, zero])
  await check(['按任务类型筛选', 'bug'], ['100%', '3000 / 3000 项完成', '100%', '12000 / 12000 点', '100%', '有效权重合计 4',
    '1 / 4', '已验收里程碑', '未估算 0 项 · 估算覆盖率 100% · 未归属里程碑 0 项', empty, zero])
  await check(['query', '抽样'], ['100%', '3 / 3 项完成', '100%', '12 / 12 点', '100%', '有效权重合计 4',
    '1 / 4', '已验收里程碑', '未估算 0 项 · 估算覆盖率 100% · 未归属里程碑 0 项', empty, zero])
  await check(['goal', '基础版本 4000'], ['100%', '1 / 1 项完成', '100%', '5 / 5 点', '100%', '有效权重合计 3',
    '0 / 1', '已验收里程碑', '未估算 0 项 · 估算覆盖率 100% · 未归属里程碑 0 项'])
  await check(['按任务类型筛选', ''], ['33.3%', '1 / 3 项完成', '20%', '5 / 25 点', '33.3%', '有效权重合计 3',
    '0 / 1', '已验收里程碑', '未估算 1 项 · 估算覆盖率 66.7% · 未归属里程碑 0 项'])
  await check(['query', ''], ['33.3%', '1000 / 3000 项完成', '20%', '5000 / 25000 点', '33.3%', '有效权重合计 3',
    '0 / 1', '已验收里程碑', '未估算 1000 项 · 估算覆盖率 66.7% · 未归属里程碑 0 项'])
  await check(['goal', '仅展示 1000'], ['100%', '1000 / 1000 项完成', '100%', '4000 / 4000 点', '暂无有效权重', '有效权重合计 0',
    '0 / 1', '已验收里程碑', '未估算 0 项 · 估算覆盖率 100% · 未归属里程碑 0 项', zero])
  const accepted = ['暂无任务', '0 / 0 项完成', '暂无估算', '0 / 0 点', '暂无有效权重', '有效权重合计 0',
    '1 / 1', '已验收里程碑', '未估算 0 项 · 未归属里程碑 0 项', empty]
  await check(['goal', '空项验收 0'], accepted)
  await check(['筛选任务优先级', '-1'], accepted)
  await check(['goal', '未分配 2000'], ['50%', '1000 / 2000 项完成', '0%', '0 / 1000 点', '暂无有效权重', '有效权重合计 0',
    '0 / 0', '已验收里程碑', '未估算 1000 项 · 估算覆盖率 50% · 未归属里程碑 2000 项'])
  await check(['goal', '全部 10000'], all)
  return checks
}

/** 接收 tab（已经打开计划的浏览器标签），返回初始挂载行数及跨段检查结果。
 * 只观察甘特图独立滚动区。无法按编号定位、依赖被截断或筛选后打开了其他任务时中止，不发起改期写入。 */
async function verifyTimeline(tab) {
  const viewport = 'document.querySelector("[data-task-scroll]")'
  const count = 'document.querySelectorAll("[data-timeline-row]").length'
  assert.equal(await tab.eval(`(() => {
    const button = [...document.querySelectorAll('button[aria-expanded]')].find(el => el.textContent.startsWith('计划甘特图'))
    if (!button || button.ariaExpanded !== 'false') return false
    button.click()
    return true
  })()`), true)
  assert.equal(await tab.until(`!!${viewport} && ${count} > 0`, 20000), true, '甘特图未显示任务')
  const mounted = await tab.eval(count)
  assert.ok(mounted < 10000, '甘特图一次挂载了全部任务')
  // 中段不能通过固定挂载的首尾段伪造。先验证实际滚动带来的内容变化，再用精确检索回到开头。
  await tab.eval(`(() => { const view = ${viewport}; view.scrollTop = view.scrollHeight / 2 })()`)
  assert.equal(await tab.until(`[...${viewport}.querySelectorAll('[data-timeline-row]')].some(row => {
    const rect = row.getBoundingClientRect()
    const view = ${viewport}.getBoundingClientRect()
    return row.dataset.timelineRow > 4000 && row.dataset.timelineRow < 6000 && rect.top >= view.top && rect.bottom <= view.bottom
  })`), true, '滚动到中段后没有显示对应任务')
  /** 接收 text（检索字符串）及 expected（期望挂载行数），无返回值。只输入一次，等待页面刷新；失败抛错。 */
  async function search(text, expected) {
    assert.equal(await tab.eval('progressProbe.apply("timeline",' + JSON.stringify(text) + ')'), true)
    assert.equal(await tab.until(`${count} === ${expected} && ${viewport}.scrollTop === 0`), true, '甘特图筛选未更新')
  }
  await search('抽样', 10)
  await search('#500', 1)
  assert.equal(await tab.eval('document.querySelector("[data-timeline-row]").dataset.timelineRow'), '500')
  await search('#10001', 0)
  await search('#5009', 1)
  assert.equal(await tab.eval(`(() => {
    const row = document.querySelector('[data-timeline-row="5009"]')
    if (!row?.textContent.includes('前置 #4') || !row.textContent.includes('前置项未计划')) return false
    row.querySelector('button').click()
    return true
  })()`), true, '隐藏前置行后丢失依赖')
  const dialog = 'document.querySelector("[role=dialog]")'
  assert.equal(await tab.until(`${dialog}?.textContent.includes('调整计划 · #5009')`), true)
  // 预览按完整计划回读。只点一次预览，等到待批准项与警告同时出现就取消，绝不点击批准。
  const buttons = `[...${dialog}.querySelectorAll('button')]`
  assert.equal(await tab.eval(`${buttons}.some(button => {
    if (button.disabled || button.textContent !== '预览调整') return false
    button.click()
    return true
  })`), true, '改期预览不可用')
  assert.equal(await tab.until(`${dialog}?.textContent.includes('#5009 常规5009') &&
    ${dialog}.textContent.includes('前置项未计划') &&
    ${buttons}.some(button => !button.disabled && button.textContent === '批准 1 项调整')`, 30000), true, '改期预览遗漏前置警告')
  await tab.eval(`${buttons}.find(button => button.textContent === '取消').click()`)
  assert.equal(await tab.until(`!${dialog} && ${count} === 1 && !!${viewport}.querySelector('[data-timeline-row="5009"]')`), true)
  return { mounted, middle: true, dependency: true, preview: true }
}

const binary = resolve(process.argv[2] || 'bin/dashbord')
const timeline = process.argv[3] === '--timeline'
assert.ok(process.argv.length <= 4 && (!process.argv[3] || timeline), '未知进度联验选项')
const build = await fingerprint(binary)
const root = await mkdtemp(join(tmpdir(), 'project-progress-'))
const children = []
let browser
try {
  const app = await startDashbord(binary, join(root, 'data'), children)
  const { id, cards, goals } = await seed(app.api, timeline)
  browser = await startChrome(process.env.CHROME || 'google-chrome-stable', root, children)
  const tab = await browser.tab(app.base + '/#projects/' + encodeURIComponent(id), { isolated: true, wait: 0 })
  const checks = await verify(tab, id)
  const chart = timeline ? await verifyTimeline(tab) : undefined
  assert.equal(browser.errors.length, 0, '看板页面出现异常')
  console.log(JSON.stringify({ version: 1, build, cards, goals, checks, chart, pageErrors: browser.errors.length }))
} finally {
  browser?.close()
  await Promise.all(children.map(stop))
  await rm(root, { recursive: true, force: true, maxRetries: 3 })
}
