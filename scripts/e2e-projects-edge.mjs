#!/usr/bin/env node
/** Q69 原生拖动验收。只在本轮临时工作台写入样本，鼠标轨迹和测量结果不进入同步或备份。
 * 用真实按键移动触发浏览器滚动，禁止脚本设置滚动位置，以免漏掉旧悬停标记引起的误写。 */
import { mkdtemp, rm } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { sleep, startChrome, startDashbord } from './lib/e2e-harness.mjs'
import { openBoard } from './lib/project-board-browser.mjs'
import { boardTaskFields } from './lib/project-board-fixture.mjs'
import { emptyWorkspace, fingerprint, request, stop } from './lib/project-sampling.mjs'

/** 接收 api（临时工作台请求函数），返回项目标识和计划地址。串行创建多段待办卡，编号或归属异常时立即停止。 */
async function seed(api) {
  const root = await emptyWorkspace(api)
  const project = await request(api, 'POST', root + 'empty', {
    name: '边缘滚动', operation_id: '00000069-0003-4000-8000-000000000000',
  })
  const path = root + encodeURIComponent(project.id)
  for (let n = 1; n <= 120; n++) {
    const task = await request(api, 'POST', path + '/tasks', {
      ...boardTaskFields(0, n), status: 'todo', operation_id: '00000069-0003-4000-8000-' + String(n).padStart(12, '0'),
    })
    if (task.project_id !== project.id || task.number !== n) throw new Error('样本创建失败')
  }
  return { project: project.id, plan: path + '/plan' }
}

/** 接收 api（请求函数）和 plan（字符串路径），返回全部待办按持久顺序排列的标识数组。丢卡、重复或跨列均抛错。 */
async function order(api, plan) {
  const { tasks } = await request(api, 'GET', plan)
  const ids = tasks.sort((a, b) => a.sort_order - b.sort_order || a.number - b.number).map(task => task.id)
  if (ids.length !== 120 || new Set(ids).size !== ids.length || tasks.some(task => task.column_id !== 'todo')) {
    throw new Error('回读任务集合不符')
  }
  return ids
}

/** 在页面内定位，无参数，返回鼠标起点、侧边空白和视口底边的坐标。卡片被遮挡或空白已被占用时拒绝输入。 */
function measure() {
  const lane = document.querySelector('[data-board-lane="todo"]')
  const first = lane.querySelector('[data-board-index="0"]')
  const box = first.querySelector('[draggable="true"]').getBoundingClientRect()
  const start = { x: Math.round(box.left + 7), y: Math.round(box.top + box.height * 0.45) }
  const empty = document.querySelector('[data-board-lane="doing"] [data-board-edge="tail"]').getBoundingClientRect()
  const hover = { x: Math.round(empty.left + 15), y: start.y }
  const side = { x: Math.round(lane.getBoundingClientRect().left + 3), y: start.y }
  if (!first.contains(document.elementFromPoint(start.x, start.y)) || document.elementFromPoint(side.x, side.y) !== lane) {
    throw new Error('鼠标起点或侧边被遮挡')
  }
  const top = first.getBoundingClientRect().top
  const middle = Math.round(innerHeight / 2)
  /** 无参数，返回初始卡片相对视口的位移（像素）。拖动源被卸载时停止，防止把占位段误判为滚动。 */
  window.edgeDistance = () => {
    if (!first.isConnected) throw new Error('拖动源已卸载')
    return Math.round(top - first.getBoundingClientRect().top)
  }
  /** 无参数，返回停止滚动后位于中央的卡片上半部及其原列下标。命中占位段或遮挡层时返回空值。 */
  window.edgeTarget = () => {
    const row = document.elementFromPoint(start.x, middle)?.closest('[data-board-index]')
    if (!row || !lane.contains(row)) return null
    const rect = row.getBoundingClientRect()
    return { x: start.x, y: Math.round(rect.top + rect.height / 4), index: Number(row.dataset.boardIndex) }
  }
  window.edgeDrags = 0
  lane.addEventListener('dragstart', () => { window.edgeDrags++ })
  return { start, hover, side, middle, bottom: innerHeight - 5 }
}

/** 接收 tab（浏览器标签）、points（视口几何对象）和 move（按住主键移动函数）。
 * 返回停止滚动后的位移和落点。首段包含 24 张卡，进入下一段才能证明浏览器真正跨过了虚拟列表边界。 */
async function crossSegment(tab, points, move) {
  const { start, bottom, middle } = points
  const deadline = performance.now() + 10000
  let distance = 0
  for (let i = 0; performance.now() < deadline; i++) {
    // 每次只在底边左右移动一像素，滚动速度由浏览器控制。位移使用页面实测值，不能由等待时间推算。
    await move({ x: start.x + i % 2, y: bottom })
    await sleep(60)
    distance = await tab.eval('window.edgeDistance()')
    if (!Number.isFinite(distance)) throw new Error('拖动源不可测量')
    if (await tab.eval('window.edgeTarget()?.index >= 24') === true) break
  }
  await move({ x: start.x, y: middle })
  await sleep(200)
  const target = await tab.eval('window.edgeTarget()')
  if (!(distance > middle * 2) || !Number.isInteger(target?.index) || target.index < 24) {
    throw new Error('浏览器未跨段滚动，位移 ' + distance + ' 像素')
  }
  return { distance, target }
}

/** 接收 tab（独立标签）、api（请求函数）和样本对象。返回脱敏断言数据，导航超时、无效落点写入或整列回读不符均抛错。 */
async function exercise(tab, api, { project, plan }) {
  const initial = await order(api, plan)
  if (await tab.until('(' + openBoard.toString() + ')(' + JSON.stringify(project) + ')', 20000) !== true) {
    throw new Error('无法进入计划')
  }
  // 等待路由入场动画结束，避免把卡片的入场平移计入边缘滚动距离。
  await sleep(400)
  const points = await tab.eval('(' + measure.toString() + ')()')
  if (!points?.start) throw new Error('看板起点不可用')
  // 先在空的进行中列上建立有效提示，再移向同列侧边。即使浏览器没有发出 drop，旧位置也不得残留。
  await tab.dragCard(points.start, async move => {
    await move(points.hover)
    await move({ x: points.hover.x + 1, y: points.hover.y })
    if (await tab.until(`!!document.querySelector('[data-board-lane="doing"] [data-drop]')`, 1000) !== true) {
      throw new Error('未建立悬停提示')
    }
    return points.side
  })
  const cleared = 'window.edgeDrags === 1 && !document.querySelector("[data-board-lane] [data-drop]")'
  if (await tab.until(cleared) !== true || (await order(api, plan)).join() !== initial.join()) throw new Error('侧边释放误写')
  let landing
  await tab.dragCard(points.start, async move => {
    landing = await crossSegment(tab, points, move)
    return { x: landing.target.x, y: landing.target.y }
  })
  // 首卡移到目标之前，移除自身后目标的原下标减一。先等确认，再核对全部卡片，排除仅有乐观绘制的情况。
  const index = landing.target.index - 1
  const expected = initial.slice(1)
  expected.splice(index, 0, initial[0])
  const selector = '[data-task-board][aria-busy="false"] [data-board-column="todo"][data-board-index="' + index + '"] [data-task-return]'
  const key = JSON.stringify([project, initial[0]])
  const confirmed = 'window.edgeDrags === 2 && document.querySelector(' + JSON.stringify(selector) + ')?.dataset.taskReturn === ' + JSON.stringify(key)
  if (await tab.until(confirmed, 10000) !== true || (await order(api, plan)).join() !== expected.join()) throw new Error('跨段落点不符')
  return { cards: initial.length, sideRejected: true, pixels: landing.distance, position: index + 1 }
}

const binary = resolve(process.argv[2] || 'bin/dashbord')
const build = await fingerprint(binary)
const root = await mkdtemp(join(tmpdir(), 'projects-edge-'))
const children = []
let browser
try {
  const app = await startDashbord(binary, join(root, 'data'), children)
  const sample = await seed(app.api)
  browser = await startChrome(process.env.CHROME || 'google-chrome-stable', root, children)
  const tab = await browser.tab(app.base + '/#projects/' + encodeURIComponent(sample.project), { isolated: true, wait: 0 })
  const result = await exercise(tab, app.api, sample)
  if (browser.errors.length) throw new Error('页面报告异常')
  console.log(JSON.stringify({ version: 1, build, ...result, passed: true }))
} finally {
  browser?.close()
  await Promise.all(children.reverse().map(stop))
  await rm(root, { recursive: true, force: true, maxRetries: 3 })
}
