#!/usr/bin/env node
/** Q9、Q10 目录往返联验。仅用临时工作台及独立浏览器上下文，访问流水和焦点不参与同步或备份。
 * 项目创建与置顶由公开接口负责事务及同步登记。报告只含构建指纹、统计与检查结果，不输出标识和本机访问记录。 */
import { randomUUID } from 'node:crypto'
import { mkdtemp, rm } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { startChrome, startDashbord } from './lib/e2e-harness.mjs'
import { emptyWorkspace, fingerprint, request, stop } from './lib/project-sampling.mjs'

/** 接收 api（临时工作台请求函数），返回按序号排列的合成项目。回执缺项、重号或置顶失败时中止。
 * 前 120 个项目跨越五个虚拟片段，另设六个不匹配的项目，确保返回后清空筛选会被检出。 */
async function seed(api) {
  const base = await emptyWorkspace(api)
  const items = []
  const ids = new Set()
  for (let i = 0; i < 126; i++) {
    const name = (i < 120 ? 'return-' : 'extra-') + String(i).padStart(3, '0')
    const row = await request(api, 'POST', base + 'empty', { name, operation_id: randomUUID() })
    if (!row.id || ids.has(row.id) || row.name !== name) throw new Error('目录样本回执异常')
    ids.add(row.id)
    items.push({ name, id: row.id })
  }
  const pinned = await request(api, 'PUT', base + encodeURIComponent(items[0].id) + '/meta', { pinned: true })
  if (!pinned.pinned || pinned.id !== items[0].id) throw new Error('置顶项目不符')
  return items
}

/** 接收 items（合成项目身份数组），在临时页面加载前安装观察器，无返回值。脚本异常由外层检查报告。
 * 仅延迟本次返回的活动索引应答，不替换正文、不触发重试。等待上限小于页面的请求超时，避免卡住后续检查。 */
function observe(items) {
  const send = window.fetch.bind(window)
  const probe = window.returnProbe = { items, reads: 0, releases: 0, hold: false }
  /** 接收 input（请求对象或地址）和 init（可选请求配置），返回原始响应。网络异常原样传递给页面。 */
  window.fetch = async (input, init) => {
    const url = new URL(input instanceof Request ? input.url : input, location.href)
    const response = await send(input, init)
    if (url.origin !== location.origin) return response
    if (!response.ok) {
      if (['/api/projects-hub/list-page', '/api/projects-hub/list-activity'].includes(url.pathname)) probe.failed = true
      return response
    }
    if (url.pathname === '/api/projects-hub/list-page') probe.reads++
    if (url.pathname === '/api/projects-hub/list-activity') {
      if (probe.hold) {
        probe.hold = false
        // 保留真实响应直到测试发送输入。超时释放也标为失败，不能把未控制住的时序当作有效证据。
        await new Promise(resolve => {
          const timeout = setTimeout(() => { probe.expired = true; resolve() }, 3500)
          /** 无参数和返回值。仅首次调用可解除本轮等待，迟到的回调不会影响后续请求。 */
          probe.resume = () => {
            clearTimeout(timeout)
            delete probe.resume
            resolve()
          }
        })
      }
      probe.releases++
    }
    return response
  }

  /** 接收 selector（选择器字符串），返回有布局的节点列表，忽略隐藏的窄屏副本。无匹配返回空数组。 */
  function visible(selector) {
    return Array.from(document.querySelectorAll(selector)).filter(node => node.getClientRects().length)
  }
  /** 接收 name（分区名称），返回侧栏的折叠按钮，分区缺失则返回未定义。 */
  probe.section = name => visible('button[aria-expanded]').find(node => node.querySelector('span')?.textContent === name)
  /** 接收 name（分区名称）与 expected（项目序号列表），按真实显示顺序核对每个入口，缺失或重复均返回假。 */
  probe.matches = (name, expected) => {
    const section = probe.section(name)
    if (section?.getAttribute('aria-expanded') !== 'true') return false
    const rows = Array.from(section.parentElement.querySelectorAll('button,a')).filter(node => node !== section)
    return rows.length === expected.length && rows.every((node, index) => node.textContent.trim() === items[expected[index]].name)
  }
  /** 无参数，返回当前筛选输入框。页面未挂载时返回空值。 */
  probe.search = () => document.querySelector('[data-project-search] input')
  /** 接收 count（预期结果数），返回活动索引与结果是否就绪。失败提示或仍在等待时不能算作就绪。 */
  probe.ready = count => document.querySelector('[data-project-count]')?.dataset.projectCount === String(count) &&
    !document.body.innerText.includes('正在读取进行中任务') && !probe.expired && !probe.failed && !!probe.releases
  /** 无参数，返回可操作的目录返回按钮。缺失时由外部判为失败。 */
  probe.back = () => visible('button').find(node => node.textContent.replace(/\s/g, '') === '返回全部项目')
  /** 无参数，定位末段中部项目并记住紧邻行。末段未真实挂载或相邻标识不可用时抛错，禁止改选其他行。 */
  probe.position = () => {
    const rows = visible('[data-project-results] > div > div:last-child button[data-project-row]')
    const target = rows.at(-12)
    if (rows.length !== 24 || !probe.ready(120) || target.dataset.projectRow === items[0].id) throw new Error('末段不符')
    probe.neighbor = rows.at(-11).dataset.projectRow
    if (!probe.neighbor || probe.neighbor === target.dataset.projectRow) throw new Error('相邻项目不符')
    target.scrollIntoView({ block: 'center', behavior: 'instant' })
    target.focus({ preventScroll: true })
    probe.id = target.dataset.projectRow
  }
  /** 接收 id（预期项目标识，默认原目标），返回焦点是否位于该项目可点击区域。用实际命中排除遮挡和虚拟占位。 */
  probe.focused = (id = probe.id) => {
    const node = document.activeElement
    if (!id || node?.dataset.projectRow !== id) return false
    const box = node.getBoundingClientRect()
    return node.contains(document.elementFromPoint(box.left + box.width / 2, box.top + box.height / 2))
  }
  /** 无参数，返回目录祖先上的有限动画是否已经结束。只核对该区域，页面其他位置的循环动画不能阻塞验收。 */
  probe.stable = () => {
    const root = document.querySelector('[data-project-results]')
    if (!root) return false
    for (let node = root; node; node = node.parentElement) {
      if (node.getAnimations().some(animation => animation.playState === 'running' &&
          Number.isFinite(animation.effect?.getComputedTiming().endTime))) return false
    }
    return true
  }
}

/** 接收 tab（隔离标签页）、report（脱敏结果对象）和 archive（只可归档本轮项目的函数），异步完成侧栏、列表与相邻项联验。
 * 各步骤先等待目标页面，写入和导航只执行一次。失败只报告预定义步骤名称，禁止输出页面内容。 */
async function exercise(tab, report, archive) {
  /** 接收 name（步骤名）和 expression（无副作用的条件），验证成功后返回完成信号。超时或脚本异常均中止。 */
  async function check(name, expression) {
    report.checks[name] = await tab.until('((p) => (' + expression + '))(window.returnProbe)', 5000) === true
    if (!report.checks[name]) throw new Error(name)
  }
  /** 接收 name（操作名称）和 code（单次页面操作），无业务返回值。节点缺失或脚本异常立即中止。 */
  async function act(name, code) {
    const done = await tab.eval('((p) => { ' + code + '; return true })(window.returnProbe)')
    if (done !== true) { report.checks[name] = false; throw new Error(name) }
  }

  await check('directory', 'p.ready(126) && p.matches("置顶项目", [0]) && !p.section("最近项目")')
  // 通过真实项目地址进入六个非置顶项目和一个置顶项目。重复打开应移至首位且不重复，置顶不能占用最近五个名额。
  let recent = []
  for (const [index, number] of [1, 2, 3, 4, 5, 6, 3, 0].entries()) {
    await act('open', 'location.hash = "#projects/" + p.items[' + number + '].id')
    if (number) recent = [number, ...recent.filter(id => id !== number)].slice(0, 5)
    await check('visit' + index, 'document.querySelector("[data-project-detail]")?.dataset.projectDetail === p.items[' + number +
      '].id && p.matches("最近项目", ' + JSON.stringify(recent) + ') && p.matches("置顶项目", [0])')
  }
  await act('collapse', 'p.section("最近项目").click()')
  await check('collapsed', 'p.section("最近项目")?.getAttribute("aria-expanded") === "false" && p.section("最近项目").parentElement.querySelectorAll("button,a").length === 1')
  await act('refresh', 'p.before = p.reads; window.dispatchEvent(new Event("online"))')
  await check('refreshed', 'p.reads > p.before && p.section("最近项目")?.getAttribute("aria-expanded") === "false"')
  await act('expand', 'p.section("最近项目").click()')
  await check('order', 'p.matches("最近项目", ' + JSON.stringify(recent) + ')')
  await act('all', 'location.hash = "#projects/all"')
  await check('all', 'p.ready(126) && !!p.search()')
  // 在目录刷新整个页面。只核对界面恢复结果，避免读取或修改工作台私有存储。
  await act('reload', 'p.oldPage = true')
  await tab.reload(0)
  await check('reloaded', '!p.oldPage && p.ready(126) && p.matches("最近项目", ' + JSON.stringify(recent) + ') && p.matches("置顶项目", [0])')
  await act('search', 'p.search().focus()')
  await tab.type('return-')
  await check('filtered', 'p.ready(120) && p.search().value === "return-"')
  await act('first', 'document.querySelector("button[data-project-row]").focus()')
  await tab.key('End', 50)
  await check('last', 'document.activeElement === document.querySelector("[data-project-results] > div > div:last-child button:last-child")')
  await act('position', 'p.position()')
  await check('settled', 'p.stable() && p.focused() && document.querySelectorAll("button[data-project-row]").length < 120')
  await act('remember', 'p.top = document.activeElement.getBoundingClientRect().top')
  for (const mode of ['restore', 'cancel', 'archive']) {
    if (mode === 'archive') {
      await act('startAgain', 'document.querySelector("button[data-project-row]").focus()')
      await tab.key('End', 50)
      await check('lastAgain', 'document.activeElement === document.querySelector("[data-project-results] > div > div:last-child button:last-child")')
      await act('locateAgain', 'p.position()')
      await check('visibleAgain', 'p.focused()')
    }
    await tab.key('Enter', 30)
    await check(mode + 'Detail', 'document.querySelector("[data-project-detail]")?.dataset.projectDetail === p.id && !!p.back()')
    if (mode === 'archive') {
      // 只在目标详情可见时从第二个请求方归档。等页面读取新版本后再返回，验证定位依据确实已从结果移除。
      await archive(await tab.eval('window.returnProbe.id'))
      await act('refreshArchive', 'window.dispatchEvent(new Event("online"))')
      await check('archiveVisible', 'document.querySelector("[data-project-detail]")?.parentElement.textContent.includes("已归档")')
    }
    // 普通返回直接使用真实响应，让定位覆盖页面仍在入场的时间段。仅在主动取消场景控制响应先后。
    await act(mode + 'Back', 'p.before = p.releases; p.hold = ' + (mode === 'cancel') + '; p.back().click()')
    if (mode === 'cancel') {
      await check('cancelPending', '!!p.resume && p.search()?.value === "return-"')
      // Home 不更改查询，不触发筛选重置。若旧定位没有取消，迟到的索引将把焦点从输入框抢走。
      await act('takeFocus', 'p.search().focus()')
      await tab.key('Home', 30)
      await act('cancelResume', 'p.resume()')
    }
    const count = mode === 'archive' ? 119 : 120
    await check(mode + 'Ready', 'p.releases > p.before && p.ready(' + count + ') && p.stable() && p.search().value === "return-"')
    await check(mode + 'Paint', 'new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(() => resolve(true))))')
    if (mode === 'restore') {
      await check('target', 'p.focused()')
      report.offset = await tab.eval('Math.abs(document.activeElement.getBoundingClientRect().top - window.returnProbe.top)')
      report.checks.restore = Number.isFinite(report.offset) && report.offset <= 2
    } else if (mode === 'cancel') {
      await check('cancel', 'document.activeElement === p.search() && !p.expired')
    } else {
      await check('neighbor', 'p.focused(p.neighbor) && !Array.from(document.querySelectorAll("[data-project-row]")).some(node => node.dataset.projectRow === p.id)')
    }
  }
}

const binary = resolve(process.argv[2] || 'bin/dashbord')
const report = { version: 1, build: await fingerprint(binary), checks: {} }
const work = await mkdtemp(join(tmpdir(), 'projects-return-'))
const children = []
let browser
try {
  const app = await startDashbord(binary, join(work, 'data'), children)
  const items = await seed(app.api)
  browser = await startChrome(process.env.CHROME || 'google-chrome-stable', work, children)
  const tab = await browser.tab(app.base + '/#projects/all', { wait: 0, isolated: true,
    before: '(' + observe.toString() + ')(' + JSON.stringify(items) + ')' })
  try {
    /** 接收 id（当前目录选择的项目标识），返回单次归档完成信号。未知标识、置顶项或回执不符时拒绝继续。 */
    async function archive(id) {
      if (!items.slice(1, 120).some(item => item.id === id)) throw new Error('归档目标越界')
      const saved = await request(app.api, 'PUT', '/api/projects-hub/' + encodeURIComponent(id) + '/meta', { archived: true })
      if (saved.id !== id || !saved.archived) throw new Error('归档回执不符')
    }
    await exercise(tab, report, archive)
  } catch (error) {
    report.failure = Object.hasOwn(report.checks, error.message) ? error.message : 'unexpected'
  } finally {
    await tab.close()
  }
  report.browserErrors = browser.errors.length
  report.passed = !report.failure && Object.values(report.checks).every(Boolean) && report.browserErrors === 0
  console.log(JSON.stringify(report))
  if (!report.passed) process.exitCode = 1
} finally {
  browser?.close()
  await Promise.all(children.reverse().map(stop))
  await rm(work, { recursive: true, force: true, maxRetries: 3 })
}
