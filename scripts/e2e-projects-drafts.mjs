#!/usr/bin/env node
/** Phase 9 项目草稿联验。临时工作台与独立浏览器只使用合成记录。
 * 已确认任务仍由项目通道负责。草稿、内存密钥和本轮故障计数不上传，退出时清理浏览器及数据库。 */
import assert from 'node:assert/strict'
import { randomUUID } from 'node:crypto'
import { mkdtemp, rm } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { startChrome, startDashbord } from './lib/e2e-harness.mjs'
import { emptyWorkspace, fingerprint, request, stop } from './lib/project-sampling.mjs'

/** 接收 mode（初始故障名称），在临时页面安装一次观察器，无返回值。
 * 仅模拟本轮同源项目接口的故障和任务栏迟到回执，不记录正文、身份或密钥。其余请求沿用真实浏览器行为。 */
function observe(mode) {
  const original = window.fetch.bind(window)
  const root = '/api/projects-hub/'
  const info = window.__draft = { mode, writes: 0, committed: 0, checks: 0, failures: 0, denied: 0, locks: 0, logReads: 0 }
  /** 接收 event（存储变更事件），只统计到达的撤权通知，不读取范围或持久化内容，无返回值、无异常。 */
  window.addEventListener('storage', function countLock(event) {
    if (event.key === 'dashbord.projects.task-drafts.v1.lock' && event.newValue) info.locks++
  })
  /** 接收 input（请求或地址）和 init（可选参数），返回宿主响应或模拟错误。
   * 丢回执时先读完成功响应，确保断线发生在写入之后。身份不可用则不向工作台发送任何合成用户资料。 */
  window.fetch = async function fault(input, init) {
    const url = new URL(input instanceof Request ? input.url : input, location.href)
    if (url.origin !== location.origin || !url.pathname.startsWith(root)) return original(input, init)
    const path = url.pathname.slice(root.length)
    const method = init?.method || input.method || 'GET'
    // 页面和身份正常，只令计划读取中断。真实的成功响应用于确认网络恢复后重新读取了相同的项目。
    if (method === 'GET' && path.endsWith('/plan')) {
      if (info.mode === 'plan-down') {
        info.failures++
        throw new TypeError('临时计划不可达')
      }
      const result = await original(input, init)
      if (result.ok) info.planReady = true
      return result
    }
    // 只中断项目后端，保留宿主外壳及脚本加载。可达且没有数据的目录不应与这种冷启动故障混淆。
    if (info.mode === 'cold-projects' || (info.mode === 'cold-detail' && path.endsWith('/detail'))) {
      info.failures++
      throw new TypeError('项目宿主不可达')
    }
    if (path === 'clone-tasks/sample-delayed') {
      info.logReads++
      // 刻意不响应取消，让浏览器晚到的成功结果也必须经过页面的会话校验。
      /** 接收 resolve（完成回调），将放行函数交给测试步骤；不读真实仓库和日志。 */
      await new Promise(resolve => { info.releaseLog = resolve })
      return Response.json({ task: { id: 'sample-delayed', name: '迟到的克隆日志', status: 'success' }, output: '', next: 0 })
    }
    if (path.endsWith('/detail') && info.mode === 'deny-detail') {
      info.denied++
      return Response.json({ error: '项目访问被拒绝' }, { status: 403 })
    }
    if (path === 'list-page' && info.mode === 'deny') {
      info.denied++
      return Response.json({ error: '项目访问被拒绝' }, { status: 403 })
    }
    if (path === 'drafts/v1') {
      if (info.mode === 'unavailable') {
        info.failures++
        throw new TypeError('临时宿主不可达')
      }
      const response = await original(input, init)
      if (response.ok) info.checks++
      return response
    }
    if (method === 'GET') return original(input, init)
    info.writes++
    const response = await original(input, init)
    if (path === 'drafts/v1/tasks' && response.ok) {
      await response.clone().arrayBuffer()
      info.committed++
      if (info.mode === 'lost') {
        info.mode = 'online'
        throw new TypeError('临时丢弃已保存的回执')
      }
      if (info.mode === 'mismatch') {
        // 只变更返回浏览器的标题，保留真实操作号和项目身份，验证错误回执不会导致本机密文提前移除。
        const reply = await response.json()
        reply.task.title = '未确认的另一条任务'
        return Response.json(reply)
      }
    }
    return response
  }
  /** 接收 label（按钮文字）与 click（是否点击），返回能否唯一定位可用按钮。歧义时保持页面不变。 */
  info.button = (label, click = false) => {
    const matches = [...document.querySelectorAll('button')].filter(node =>
      node.getClientRects().length && !node.disabled && node.textContent.trim() === label)
    if (matches.length !== 1) return false
    if (click) matches[0].click()
    return true
  }
  /** 无参数，返回当前同源的草稿密文键集合，不含跨页锁信号。存储被禁用时由用例报告失败。 */
  info.keys = () => Object.keys(localStorage).filter(key => /^dashbord\.projects\.task-drafts\.v1\.[a-f0-9]{64}\./.test(key))
}

/** 接收 tab（临时标签）、expression（页面条件表达式）和 reason（固定错误描述）。
 * 等待渲染或存储事件完成，无业务返回值。超时、协议异常或未得到布尔真时中止，避免错误对象被误判成功。 */
async function ready(tab, expression, reason) {
  if (await tab.until(expression, 8000) !== true) throw new Error(reason)
}

/** 接收 browser（独立浏览器）、url（临时项目地址）和 mode（初始故障）。
 * 返回加载后标签。不同标签共享本轮站点存储，身份请求和手动重试相互独立。无法定位详情时中止。 */
async function open(browser, url, mode = 'online') {
  const tab = await browser.tab(url, { wait: 0, before: '(' + observe.toString() + ')(' + JSON.stringify(mode) + ')' })
  const checked = mode === 'unavailable' ? 'failures' : 'checks'
  await ready(tab, 'window.__draft?.' + checked + ' > 0 && !!document.querySelector("[data-project-detail]")', '未进入项目或未核对身份')
  return tab
}

/** 接收 tab（项目页面）与 title（本轮合成标题），通过快速输入提交一次，无返回值。任务界面未准备好时中止。 */
async function submit(tab, title) {
  const field = 'document.querySelector("[data-project-quick]")'
  await ready(tab, '!!' + field + ' || ["计划","查看项目计划","打开计划"].some(name => __draft.button(name,true))', '未找到计划入口')
  await ready(tab, '!!' + field, '未找到任务快速输入')
  await tab.eval(field + '.focus()')
  await tab.type(title)
  await ready(tab, '__draft.button("添加任务",true)', '无法提交快速输入')
  await ready(tab, '__draft.keys().length === 1 && __draft.button("核对草稿")', '没有保留待确认草稿')
  assert.equal(await tab.eval('!JSON.stringify(localStorage).includes(' + JSON.stringify(title) + ')'), true, '本机存储出现明文标题')
}

/** 接收 tab（待检查的标签）和 title（合成标题），打开草稿对话框核对内容与可操作性，无返回值。缺项时中止。 */
async function inspect(tab, title) {
  await ready(tab, '__draft.button("核对草稿",true)', '找不到草稿入口')
  await ready(tab, '__draft.button("重试提交") && document.body.innerText.includes(' + JSON.stringify(title) + ')', '待确认内容不可见')
}

/** 接收 browser（临时浏览器）及 url（项目详情深链），返回 Promise<void>。失败或重连时泄露记录、误锁或执行写入均中止。 */
async function coldProjects(browser, url) {
  const tab = await browser.tab(url, { wait: 0, before: '(' + observe.toString() + ')("cold-projects")' })
  try {
    await ready(tab, 'document.body.innerText.includes("尚未取得项目列表") && __draft.button("重试详情")',
      '项目接口均不可达时未同时说明目录和详情失败')
    assert.equal(await tab.eval('!document.querySelector("[data-project-detail]") && !__draft.button("核对草稿") && !__draft.writes'), true)
    // 先只恢复目录与身份，等到同一版本的目录已显示后再恢复详情，避免由目录版本变化掩盖重连遗漏。
    await tab.eval('__draft.mode="cold-detail";window.dispatchEvent(new Event("online"))')
    await ready(tab, '__draft.checks > 0 && !document.body.innerText.includes("尚未取得项目列表") && __draft.button("重试详情")',
      '目录恢复后未保留单项读取失败提示')
    await tab.eval('__draft.mode="online";window.dispatchEvent(new Event("online"))')
    await ready(tab, '__draft.checks > 0 && !!document.querySelector("[data-project-detail]") && !__draft.button("重试详情")',
      '重连后未恢复原详情')
    // 宿主仍在本地，浏览器的外网离线信号只能触发只读核对，不得把详情切成不可达或自动重试写入。
    const previous = await tab.eval('__draft.checks')
    await tab.eval('window.dispatchEvent(new Event("offline"));window.dispatchEvent(new Event("focus"))')
    await ready(tab, '__draft.checks > ' + previous + ' && !!document.querySelector("[data-project-detail]") && !__draft.writes',
      '外网断开信号阻止了本机宿主读取')
  } finally {
    await tab.close()
  }
}

/** 接收 browser（临时浏览器）及 url（已有项目深链），返回 Promise<void>。详情撤权后旧弹窗或克隆回执仍可见时失败。 */
async function deniedDetails(browser, url) {
  const tab = await open(browser, url)
  const task = 'window.dispatchEvent(new CustomEvent("dashbord:open-task",{detail:{module:"projects",kind:"clone",id:"sample-delayed"}}))'
  try {
    await tab.eval(task)
    await ready(tab, '__draft.logReads === 1 && !!__draft.releaseLog', '未接到模拟克隆日志请求')
    await ready(tab, '__draft.button("新建项目",true)', '无法打开项目新建窗口')
    await ready(tab, `!!document.querySelector('input[aria-label="项目名称"]')`, '新建表单未打开')
    await tab.eval('__draft.mode="deny-detail";location.hash="#projects/denied-sample"')
    await ready(tab, '__draft.denied > 0 && document.body.innerText.includes("项目访问已失效")', '详情拒绝未锁定会话')
    // 通知与恢复网络均不能唤醒旧的任务栏订阅。等待下一次绘制，覆盖回执在撤权之后才到达的顺序。
    const painted = await tab.eval(`__draft.releaseLog();${task};window.dispatchEvent(new Event("online"));
      new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(() => resolve(true))))`)
    assert.equal(painted, true, '未能放行旧日志回执并等待浏览器绘制')
    assert.equal(await tab.eval(`__draft.logReads === 1 && !__draft.writes && !__draft.button("新建项目") &&
      !document.querySelector('input[aria-label="项目名称"],[data-project-detail]') &&
      !document.body.innerText.includes("迟到的克隆日志") && document.body.innerText.includes("项目访问已失效")`), true,
      '撤权后仍能操作项目或打开旧任务日志')
  } finally {
    await tab.close()
  }
}

/** 无参数，在临时浏览器内检查缓存并移除入口脚本。返回是否确实移除了脚本。
 * 用真实页面提供的资源地址模拟浏览器回收，只操作本轮临时站点。发现接口缓存或无法读取存储时中止。 */
async function removeEntry() {
  const entry = document.querySelector('script[type="module"][src^="/assets/"]')?.src
  if (!entry) return false
  let removed = false
  for (const name of await caches.keys()) {
    const cache = await caches.open(name)
    if ((await cache.keys()).some(key => new URL(key.url).pathname.startsWith('/api/'))) {
      throw new Error('页面缓存中发现接口')
    }
    if (await cache.delete(entry)) removed = true
  }
  return removed && !(await caches.match(entry)) && !!(await caches.match('/'))
}

/** 接收 browser（临时浏览器）、url（原项目深链）、pending（合成草稿标题）和 host（临时进程控制器）。
 * 停机后分三次冷开页面，再从空缓存提示重启并手动连接。返回恢复成功信号，泄露、自动写入或丢失深链均中止。 */
async function coldHost(browser, url, pending, host) {
  const options = { wait: 0, width: 360, height: 740, before: '(' + observe.toString() + ')("online")' }
  const locked = `location.href === ${JSON.stringify(url)} && __draft.keys().length === 1 &&
    !__draft.writes && !__draft.checks && !__draft.button("核对草稿") &&
    !document.querySelector("[data-project-detail]") && !document.body.innerText.includes("还没有项目") &&
    !document.body.innerText.includes(${JSON.stringify(pending)})`
  // 原页面均已关闭。等待进程完全退出，工作线程也无法从网络取回 HTML、脚本或草稿密钥。
  await host.stop()
  const cached = await browser.tab(url, options)
  try {
    await ready(cached, '!!navigator.serviceWorker.controller && document.body.innerText.includes("尚未取得项目列表") && ' +
      'document.body.innerText.includes("本机草稿暂不可用")', '宿主停机后完整缓存未显示连接与身份状态')
    assert.equal(await cached.eval(locked), true, '冷启动时未锁定草稿或误判为空目录')
    assert.equal(await cached.eval('(' + removeEntry.toString() + ')()'), true, '未能单独移除启动脚本或发现了接口缓存')
  } finally {
    await cached.close()
  }
  // 保留已安装的工作线程和本机密文。第一次只缺脚本，第二次连入口文档都已被回收。
  for (const missing of ['脚本', '全部页面缓存']) {
    const tab = await browser.tab(url, options)
    try {
      await ready(tab, 'document.body.innerText.includes("无法连接工作台") && __draft.button("重新连接")',
        '缺少' + missing + '时未提供独立重试页')
      assert.equal(await tab.eval(locked + ' && document.documentElement.scrollWidth <= innerWidth && ' +
        'performance.getEntriesByType("navigation")[0].responseStatus === 503'), true, '重试页泄露数据、超宽或响应错误')
      if (missing === '脚本') {
        assert.equal(await tab.eval('caches.keys().then(async names => { for (const name of names) await caches.delete(name); return !(await caches.keys()).length })'),
          true, '临时工作台仍有页面缓存')
        continue
      }
      await host.start('data')
      await ready(tab, '__draft.button("重新连接",true)', '未能手动重新连接')
      await ready(tab, '__draft.checks > 0 && !!document.querySelector("[data-project-detail]")', '原宿主恢复后未核对身份与项目')
      await inspect(tab, pending)
      assert.equal(await tab.eval('location.href === ' + JSON.stringify(url) + ' && !__draft.writes && __draft.keys().length === 1'),
        true, '重启后丢失深链、草稿或自动重放写入')
    } finally {
      await tab.close()
    }
  }
  return true
}

/** 接收 app（独立宿主）、browser（专用浏览器）与 host（临时进程控制器），返回回执、重试及身份隔离的脱敏统计。
 * 宿主回读独立于页面。涉及失败、重连和跨页通知的场景都不能自动向宿主重放草稿。 */
async function exercise(app, browser, host) {
  const root = await emptyWorkspace(app.api)
  const project = await request(app.api, 'POST', root + 'empty', { name: '断线联验', operation_id: randomUUID() })
  const url = app.base + '/#projects/' + encodeURIComponent(project.id)
  /** 无参数，返回项目当前的任务数组。只用公开计划接口核对结果，网络或读取失败中止。 */
  const tasks = async () => (await request(app.api, 'GET', root + encodeURIComponent(project.id) + '/plan')).tasks
  await coldProjects(browser, url)
  await deniedDetails(browser, url)
  const disconnected = await open(browser, url, 'plan-down')
  try {
    await ready(disconnected, '__draft.failures > 0 || ["计划","查看项目计划","打开计划"].some(name => __draft.button(name,true))', '无法打开计划')
    await ready(disconnected, '__draft.failures > 0 && document.body.innerText.includes("无法连接工作台宿主")', '计划中断没有明确说明')
    await disconnected.eval('__draft.mode="online";window.dispatchEvent(new Event("online"))')
    await ready(disconnected, '__draft.planReady && !!document.querySelector("[data-project-quick]")', '计划未在重连后恢复')
    assert.equal(await disconnected.eval('__draft.writes'), 0, '计划重连触发了写入')
  } finally {
    await disconnected.close()
  }
  const title = '丢失回执的合成任务'
  const first = await open(browser, url, 'lost')
  await submit(first, title)
  const saved = await tasks()
  assert.ok(saved.length === 1 && saved[0].title === title && saved[0].updated_at, '预期先保存再丢失回执')
  assert.equal(await first.eval('__draft.committed === 1 && __draft.writes === 1'), true)

  // 冷启动时只让身份接口失联。页面资源可用并不代表可用上次会话的密钥解密。
  const cold = await open(browser, url, 'unavailable')
  await ready(cold, 'document.body.innerText.includes("本机草稿暂不可用")', '冷启动没有说明身份不可用')
  assert.equal(await cold.eval('__draft.keys().length === 1 && !__draft.button("核对草稿") && !__draft.writes'), true)
  await cold.eval('__draft.mode="online";window.dispatchEvent(new Event("online"))')
  await inspect(cold, title)
  assert.equal(await cold.eval('__draft.writes'), 0, '重新联网自动投递了草稿')
  await cold.eval('__draft.mode="mismatch"')
  await ready(cold, '__draft.button("重试提交",true)', '无法触发错位回执')
  await ready(cold, '__draft.committed === 1 && __draft.button("重试提交") && document.body.innerText.includes("无法核对任务回执")', '错误回执未被拒绝')
  assert.equal(await cold.eval('__draft.keys().length === 1 && __draft.writes === 1'), true, '内容不符时删除了密文或自动重发')
  await cold.eval('__draft.mode="online"')
  await ready(cold, '__draft.button("重试提交",true)', '手动重试不可用')
  await ready(cold, '__draft.committed === 2 && !__draft.keys().length && !__draft.button("重试提交")', '无法确认已提交任务')
  await ready(first, '!__draft.button("核对草稿")', '另一标签未移除已确认的草稿')
  const retried = await tasks()
  assert.ok(retried.length === 1 && retried[0].id === saved[0].id && retried[0].updated_at === saved[0].updated_at,
    '重试创建了第二条任务或改变了任务版本')
  await cold.close()
  await first.close()

  // 在已核对身份的标签实际断网，任务进入密文存储；另一已打开标签通过存储事件看见待办。
  const offline = await open(browser, url)
  const peer = await open(browser, url)
  const pending = '尚未送达的合成任务'
  await offline.offline(true)
  await submit(offline, pending)
  await inspect(peer, pending)
  await ready(peer, '!!navigator.serviceWorker.controller', '生产页面未安装工作线程，不能核对冷启动')
  assert.equal((await tasks()).length, 1, '断网期间产生了业务写入')
  await offline.offline(false)
  await inspect(offline, pending)
  await peer.eval('__draft.mode="deny";window.dispatchEvent(new Event("online"))')
  await ready(peer, '__draft.denied > 0 && document.body.innerText.includes("项目访问已失效")', '未识别目录拒绝访问')
  const checks = []
  for (const tab of [peer, offline]) {
    const locked = await tab.until('!__draft.button("重试提交") && !document.body.innerText.includes(' + JSON.stringify(pending) +
      ') && document.body.innerText.includes("项目访问已失效")', 2200)
    checks.push(locked === true)
    assert.equal(await tab.eval('__draft.keys().length === 1 && !__draft.writes'), true, '撤权时密文被删除或发送')
  }
  await peer.close()
  await offline.close()

  const hostRestart = await coldHost(browser, url, pending, host)
  const recovered = await tasks()
  assert.ok(recovered.length === 1 && recovered[0].id === saved[0].id && recovered[0].updated_at === saved[0].updated_at,
    '宿主重启后原任务被更改或出现了未确认的任务')

  // 恢复原权限后应能重新解密。旧页面在换库期间断网，确保新标签已取得新身份后才收到旧范围撤权通知。
  const former = await open(browser, url)
  await inspect(former, pending)
  await former.offline(true)
  await host.stop()
  const other = await host.start('replacement')
  await emptyWorkspace(other.api)
  const next = await request(other.api, 'POST', root + 'empty', { name: '另一工作区', operation_id: randomUUID() })
  const fresh = await open(browser, other.base + '/#projects/' + encodeURIComponent(next.id))
  await former.offline(false)
  await former.eval('window.dispatchEvent(new Event("focus"))')
  await ready(former, 'document.body.innerText.includes("项目访问已失效") && !document.body.innerText.includes(' +
    JSON.stringify(pending) + ') && !__draft.writes', '切库后旧页面没有停止访问')
  const delivered = await fresh.until('__draft.locks > 0', 2200)
  // 再次激活，等待新的身份请求完成。若错误锁住新标签，身份请求也不会发生。
  const previous = await fresh.eval('__draft.checks')
  assert.ok(Number.isInteger(previous) && previous > 0, '新工作区没有核对身份')
  await fresh.eval('window.dispatchEvent(new Event("focus"))')
  await ready(fresh, '__draft.checks > ' + previous + ' && !!document.querySelector("[data-project-detail]")', '新工作区被旧通知锁定')
  assert.equal(await fresh.eval('__draft.keys().length === 1 && !__draft.writes && !__draft.button("核对草稿") && ' +
    '!document.body.innerText.includes(' + JSON.stringify(pending) + ')'), true, '跨工作区读取、删除或发送了原草稿')
  assert.equal((await request(other.api, 'GET', root + encodeURIComponent(next.id) + '/plan')).tasks.length, 0, '旧任务进入了新库')
  return {
    receipt: true, cold: true, hostRestart, projectOutage: true, deniedDetails: true, retry: true, offline: true, deniedLocked: checks[0], peerLocked: checks[1],
    workspaceIsolation: true, scopedNotice: delivered === true, planReconnect: true, mismatchedReceipt: true,
  }
}

const binary = resolve(process.argv[2] || 'bin/dashbord')
const build = await fingerprint(binary)
const dir = await mkdtemp(join(tmpdir(), 'projects-drafts-'))
const children = []
let browser
try {
  const app = await startDashbord(binary, join(dir, 'data'), children)
  let current = children[0]
  browser = await startChrome(process.env.CHROME || 'google-chrome-stable', dir, children)
  const host = {
    /** 无参数，等待当前工作台完全退出。无业务返回值，停止异常向外传播，不能误停浏览器。 */
    stop: () => stop(current),
    /** 接收 folder（本轮临时库目录名字符串），返回同端口重启的工作台。启动失败中止，禁止改用其他来源。 */
    async start(folder) {
      const next = await startDashbord(binary, join(dir, folder), children, {}, Number(new URL(app.base).port))
      current = children.at(-1)
      return next
    },
  }
  const report = await exercise(app, browser, host)
  const passed = Object.values(report).every(value => value === true)
  console.log(JSON.stringify({ version: 1, build, ...report, passed }))
  if (!passed) process.exitCode = 1
} finally {
  browser?.close()
  await Promise.all(children.reverse().map(stop))
  await rm(dir, { recursive: true, force: true, maxRetries: 3 })
}
