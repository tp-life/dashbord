/** Q62、Q64 在两个独立工作台核对时间线与风险。任务走 projects 同步，设备事件与延后提醒属于本机流水，
 * 不进入同步和备份。只在临时工作台创建合成任务，不访问数据库或浏览器私有存储。 */
import assert from 'node:assert/strict'
import { randomUUID } from 'node:crypto'
import { startChrome } from './e2e-harness.mjs'
import { editSampleTask, restore } from './project-recovery.mjs'
import { request } from './project-sampling.mjs'

/** 无参数，在开发概览注入只读定位方法，无返回值。未加载完成、缺卡片或读取失败时不能把空页面当作风险解除。 */
function observeRisk() {
  const p = window.riskProbe = {}
  /** 接收 label（按钮文案字符串），返回可点击的可见按钮，未找到时为空。 */
  p.button = label => [...document.querySelectorAll('section button')].find(node =>
    !node.disabled && node.getClientRects().length && node.innerText.trim() === label)
  /** 接收 state（当前、延后或解除状态字符串），返回卡片计数和操作按钮是否同时符合预期。 */
  p.matches = state => {
    const card = p.button('重读计划与 CI 缓存')?.closest('section')
    if (!card?.innerText.includes('本机汇总于') || card.innerText.includes('读取失败')) return false
    const item = [...card.querySelectorAll('button[data-project-key-item]')].some(node =>
      node.getClientRects().length && node.innerText.includes('任务逾期') && node.innerText.includes('核实本机提醒'))
    const later = !!p.button('稍后提醒 (1)')
    if (state === 'active') return item && !later && !!p.button('1 小时后提醒')
    return !item && card.innerText.includes('当前 0 项') && later === (state === 'later')
  }
}

/** 接收 api（单端请求函数）、task（当前任务）、count（本机事件数）、local（最新版本是否在此端产生）。
 * 返回事件标识集合。分别查询任务和本机来源，避免把数据缺失误判成合并去重。请求失败或项目不符时中止。 */
async function timeline(api, task, count, local) {
  const path = '/api/projects-hub/' + encodeURIComponent(task.project_id) + '/activity/query'
  /** 接收 source（来源字符串）和 merged（是否统一时间线），返回本页条目，样本不足以翻页，出现游标即报错。 */
  async function read(source, merged) {
    const page = await request(api, 'POST', path, { source, scope: 'project', query: '', merged })
    assert.ok(Array.isArray(page.items) && !page.next && page.items.every(row => row.project === task.project_id),
      '时间线范围或页数不符')
    return page.items
  }
  const events = await read('plan', true)
  const ids = new Set(events.map(row => row.id))
  assert.ok(events.length === count && ids.size === count && events.every(row =>
    row.id && row.id !== task.id && row.task === task.id && row.title.includes(task.title)), '本机计划事件重复、丢失或跨端出现')
  const rows = await read('task', false)
  assert.ok(rows.length === 1 && rows[0].id === task.id && rows[0].title.includes(task.title), '单独检索没有返回当前任务')
  // 远端只收到任务事实，本机没有同一时刻的操作。只有产生该操作的一端需要去掉统一时间线中的重复任务行。
  const merged = await read('task', true)
  assert.ok(local ? merged.length === 0 && events.some(row => row.at === rows[0].at) :
    merged.length === 1 && merged[0].id === task.id && merged[0].at === rows[0].at, '时间线未按本机事件去重')
  return ids
}

/** 接收 a、b（两个工作台请求函数）、run（手动同步函数）、上下文（临时目录、宿主地址、子进程列表、
 * 新建工作台函数 cold、对象服务计数函数 stats）。
 * 返回脱敏布尔检查表。任何同步、页面或投影偏差均中止，由外层回收临时进程与目录。 */
export async function exerciseActivitySync(a, b, run, { root, base, peer, children, cold, stats }) {
  const project = await request(a, 'POST', '/api/projects-hub/empty', { name: '活动核对', operation_id: randomUUID() })
  const path = '/api/projects-hub/' + encodeURIComponent(project.id) + '/'
  // 使用当地中午，留足两个自然日，避免午夜或夏令时边界让样本变为今天截止。
  const due = new Date()
  due.setHours(12, 0, 0, 0)
  due.setDate(due.getDate() - 2)
  const dates = { due_at: due.toISOString(), all_day: true }
  const input = { ...dates, title: '核实本机提醒', status: 'todo', priority: 1, remind_minutes: -1, operation_id: randomUUID() }
  const task = await request(a, 'POST', path + 'tasks', input)
  const retry = await request(a, 'POST', path + 'tasks', input)
  assert.ok(task.id && retry.id === task.id, '同一操作重放产生了第二个任务')
  const created = await timeline(a, task, 1, true)
  const checks = { replay: true }
  /** 接收 api（设备请求函数）和 status（预期状态字符串），返回带最新版本的任务。条数或归属错误则停止写入。 */
  async function current(api, status) {
    const { tasks } = await request(api, 'GET', path + 'plan')
    assert.ok(tasks.length === 1 && tasks[0].id === task.id && tasks[0].status === status &&
      Date.parse(tasks[0].due_at) === due.getTime(), '同步后任务、状态或截止时间异常')
    return tasks[0]
  }
  const browser = await startChrome(process.env.CHROME || 'google-chrome-stable', root, children)
  const tabs = []
  try {
    /** 接收 host（临时工作台地址），返回独立浏览器标签。失败由外层关闭已打开的标签。 */
    async function open(host) {
      const tab = await browser.tab(host + '/#projects/development', {
        wait: 0, isolated: true, before: '(' + observeRisk.toString() + ')()',
      })
      tabs.push(tab)
      return tab
    }
    /** 接收 tab（浏览器标签）、key（检查名）、state（目标状态），返回完成信号。只等待页面自然刷新，不重试操作。 */
    async function check(tab, key, state) {
      checks[key] = await tab.until('window.riskProbe?.matches(' + JSON.stringify(state) + ')', 8000) === true
      assert.ok(checks[key], key)
    }
    const left = await open(base)
    await check(left, 'activeA', 'active')
    assert.equal(await left.eval('window.riskProbe.button("1 小时后提醒").click(); true'), true)
    await check(left, 'laterA', 'later')
    assert.equal((await run(a, 'create-a')).pushed, 2)
    assert.equal((await run(b, 'initial-b')).pulled, 2)
    const first = await current(b, 'todo')
    await timeline(b, first, 0, false)
    checks.noRemoteCreation = true
    const right = await open(peer)
    await check(right, 'independentB', 'active')
    await check(left, 'stillLaterA', 'later')
    // 此时甲端既有创建记录也有延后提醒。保留这一刻的备份，等两端都修改过任务后再恢复到独立设备。
    const backup = await request(a, 'POST', '/api/sync/backups', { force: true })
    assert.ok(backup.ok && backup.key && !backup.skipped, '未生成甲端的整机备份')

    // 乙完成后先观察甲仍然延后，再手动交换。两端均已解除才能重新打开，防止旧提醒跨过证据变化继续生效。
    const done = await editSampleTask(b, first, { ...dates, status: 'done' })
    const closed = await timeline(b, done, 1, true)
    await check(right, 'closedB', 'clear')
    await check(left, 'offlineA', 'later')
    assert.equal((await run(b, 'close-b')).pushed, 1)
    assert.equal((await run(a, 'closed-a')).pulled, 1)
    const received = await current(a, 'done')
    const afterClose = await timeline(a, received, 1, false)
    assert.ok([...created].every(id => afterClose.has(id)), '乙端完成任务后甲端创建事件发生变化')
    checks.noRemoteClose = true
    await check(left, 'closedA', 'clear')
    // 合入和恢复都生成本机 updated_at。用便携的优先级区分两次待办状态，不能比较设备时钟。
    const reopened = await editSampleTask(a, received, { ...dates, status: 'todo', priority: 3 })
    const updated = await timeline(a, reopened, 2, true)
    assert.ok([...created].every(id => updated.has(id)) && [...closed].every(id => !updated.has(id)), '两端活动身份混用')
    await check(left, 'reopenedA', 'active')
    assert.equal((await run(a, 'reopen-a')).pushed, 1)
    assert.equal((await run(b, 'reopened-b')).pulled, 1)
    const latest = await current(b, 'todo')
    assert.ok(reopened.priority === 3 && latest.priority === 3, '重开任务的优先级未传递')
    const afterReopen = await timeline(b, latest, 1, false)
    assert.ok([...closed].every(id => afterReopen.has(id)), '甲端重开任务后乙端完成事件发生变化')
    checks.noRemoteReopen = true
    await check(right, 'reopenedB', 'active')
    for (const [api, stage] of [[a, 'idle-a'], [b, 'idle-b']]) {
      const row = await run(api, stage)
      assert.ok(row.pushed === 0 && row.pulled === 0 && row.puts === 0 && row.bytes === 0, '收敛后仍有活动写入或同步')
    }
    checks.idle = true
    // 不向第三端执行同步。任务必须来自所选的备份版本，不能被重开后的当前状态掩盖。
    const restored = await cold()
    await restore(restored, { key: backup.key, modules: ['projects'] }, 'device', 2, stats, 'add')
    const original = await current(restored, 'todo')
    assert.ok(original.priority === input.priority && original.priority === first.priority, '恢复版本不符')
    await timeline(restored, original, 0, false)
    checks.backupWithoutEvents = true
    assert.equal(browser.errors.length, 0, '浏览器出现异常')
    return { checks, browserErrors: browser.errors.length }
  } finally {
    await Promise.all(tabs.map(tab => tab.close()))
    browser.close()
  }
}
