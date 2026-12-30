/** Q6 离线分组演练。两个空工作台只经公开接口和手动同步交换，浏览器观测甲端。临时样本和页面状态不纳入备份。 */
import assert from 'node:assert/strict'
import { randomUUID } from 'node:crypto'
import { startChrome } from './e2e-harness.mjs'
import { request } from './project-sampling.mjs'

const hub = '/api/projects-hub/'
const path = hub + 'groups'

/** 接收 api（设备请求函数）、project（项目标识）、id（目标组标识或空串），返回基于单一目录快照的改组命令。
 * 缺少目标或原成员时失败，不能以更新后的版本替换旧命令。 */
async function move(api, project, id) {
  const { groups, members } = await request(api, 'GET', path)
  const item = members.find(row => row.project_id === project)
  const target = groups.find(group => group.id === id)
  assert.ok(item && (!id || target), '成员或目标不存在')
  return { action: 'assign', project_id: project, previous: item.group_id, expected: item.updated_at,
    id, target_version: target?.updated_at }
}

/** 无参数，在独立页面定位可见的成员行及按钮，无返回值。仅统计分组写请求的状态码，网络错误原样传递。 */
function install() {
  const ui = window.groupProbe = { writes: [] }
  /** 接收 name（样本名称），返回对应选择框。页面尚未挂载时返回空值。 */
  ui.select = name => document.querySelector('select[aria-label="' + name + ' 的项目组"]')
  /** 接收 label（按钮文案）和 parent（可选行元素），返回可用按钮，找不到时返回未定义。 */
  ui.button = (label, parent = document) => [...parent.querySelectorAll('button')].find(item =>
    !item.disabled && item.getClientRects().length && item.innerText.trim() === label)
  const send = window.fetch.bind(window)
  /** 接收 input（地址或请求）和 init（可选请求配置），返回原始响应。只核对当前标签发出的改组写入。 */
  window.fetch = async (input, init) => {
    const result = await send(input, init)
    // 只暂扣真实摘要回执。分组目录和 SSE 正常送达，模拟两份独立读取之间存在可操作的时间差。
    if (ui.gate && new URL(result.url).pathname === '/api/projects-hub/list-page') {
      ui.held = true
      await ui.gate.promise
    }
    if (new URL(result.url).pathname === '/api/projects-hub/groups' && (init?.method || input.method) === 'POST') {
      ui.writes.push(result.status)
    }
    return result
  }
}

/** 接收 a、b（独立设备请求函数）、run（同步函数）及 root、base、children（隔离浏览器上下文）。
 * 返回脱敏演练统计。保留原组、改入另一组、主动解绑三种情况并行出现，任一丢失、回环或重复写入均失败。 */
export async function exerciseGroupSync(a, b, run, { root, base, children }) {
  const old = await request(a, 'POST', path, { action: 'create', name: '原组' })
  const next = await request(a, 'POST', path, { action: 'create', name: '新组' })
  const projects = []
  for (const name of ['移组样本', '解绑样本', '保留样本']) {
    const project = await request(a, 'POST', hub + 'empty', { name, operation_id: randomUUID() })
    await request(a, 'POST', path, await move(a, project.id, old.id))
    projects.push(project.id)
  }
  const [moved, removed] = projects
  await run(a, 'seed-a')
  await run(b, 'initial-b')
  const stale = await move(a, moved, '')
  const original = (await request(a, 'GET', path)).groups.find(group => group.id === old.id)
  // 甲只解散组，乙在同一旧基线修改两个项目，未改组的第三个项目用于核对恢复范围。
  await request(a, 'POST', path, { action: 'dissolve', id: old.id, expected: original.updated_at })
  await request(b, 'POST', path, await move(b, moved, next.id))
  await request(b, 'POST', path, await move(b, removed, ''))
  const browser = await startChrome(process.env.CHROME || 'google-chrome-stable', root, children)
  try {
    const tab = await browser.tab(base + '/#projects/all', { wait: 0, isolated: true, before: '(' + install.toString() + ')()' })
    try {
      /** 接收 expr（只读页面条件）、step（失败描述），返回等待任务。同期只执行一次写动作，超时不能重放。 */
      async function check(expr, step) {
        assert.equal(await tab.until('((p) => !!p && !!(' + expr + '))(window.groupProbe)', 12000), true, step)
      }
      /** 接收 expr（页面动作），返回完成信号。定位或点击失败时中止，避免掩盖重复提交。 */
      async function act(expr) {
        assert.equal(await tab.eval('((p) => { ' + expr + '; return true })(window.groupProbe)'), true)
      }
      await check('p.button("项目组")', '未找到项目组入口')
      await act('p.button("项目组").click()')
      await check('p.select("移组样本")?.selectedOptions[0]?.text.includes("已解散") && !p.select("移组样本").disabled', '未显示解散组原关联')
      await act('p.select("移组样本").focus()')
      await run(a, 'dissolve-a')
      await run(b, 'move-b')
      await act('p.gate = Promise.withResolvers()')
      await run(a, 'merged-a')
      await check('p.held && p.select("移组样本")?.disabled && p.select("解绑样本")?.disabled && !p.select("保留样本")?.disabled && ' +
        'document.body.innerText.includes("项目与分组尚未核实") && !p.writes.length', '列表延迟时未隔离错版成员')
      await act('p.gate.resolve(); p.gate = null')
      await check('p.select("移组样本")?.disabled && p.select("解绑样本")?.disabled && !p.select("保留样本")?.disabled && ' +
        'document.body.innerText.includes("现为「新组」") && document.body.innerText.includes("现为「未分组」") && !p.writes.length',
        '未提示改组及解绑，或擅自修改归属')
      // 筛选暂时移除该行，再改为全部命中的词。不能以重新挂载为由替用户接受新归属。
      await act('p.search = document.querySelector(\'input[aria-label="查找项目"]\'); p.search.focus()')
      await tab.type('保留')
      await check('!p.select("移组样本") && p.select("保留样本")', '筛选未隐藏目标成员')
      await act('p.search.select()')
      await tab.type('样本')
      await check('p.search.value === "样本" && p.select("移组样本")', '未恢复样本搜索范围')
      await check('p.select("移组样本")?.disabled && document.body.innerText.includes("现为「新组」")', '筛选抹去了待核对归属')
      assert.equal((await a('POST', path, stale)).status, 409, '旧窗口覆盖了后续改组')
      const dissolved = (await request(b, 'GET', path)).groups.find(group => group.id === old.id)
      assert.ok(dissolved.lifecycle?.recycled_at && dissolved.lifecycle.batch, '乙端未收到解散批次')
      await request(b, 'POST', path, { action: 'restore', id: old.id, expected: dissolved.updated_at, batch: dissolved.lifecycle.batch })
      await run(b, 'restore-b')
      await run(a, 'restored-a')
      await check('p.select("保留样本")?.disabled && document.body.innerText.includes("现为「原组」") && !p.writes.length', '恢复提示缺失')
      for (const api of [a, b]) {
        const state = await request(api, 'GET', path)
        assert.ok(state.groups.length === 2 && state.groups.every(group => !group.lifecycle?.recycled_at), '恢复的组数量或批次错误')
        assert.equal(state.members.length, 3)
        const ids = projects.map(id => state.members.find(item => item.project_id === id)?.group_id)
        assert.ok(ids[0] === next.id && ids[1] === '' && ids[2] === old.id, '恢复覆盖了改组或解除关联')
      }
      await act('p.button("已核对", p.select("移组样本").parentElement.parentElement).click()')
      await check('!p.select("移组样本").disabled && p.select("解绑样本").disabled && !p.writes.length', '核对一项误解锁其他项目或写入数据')
      await act('const field = p.select("移组样本"); field.value = ""; field.dispatchEvent(new Event("change", { bubbles: true }))')
      await check('p.writes.join() === "200" && p.select("移组样本")?.value === "" && !p.select("移组样本").disabled', '本机明确解除后仍显示过期归属')
      await run(a, 'unlink-a')
      await run(b, 'unlinked-b')
      for (const [api, stage] of [[a, 'idle-a'], [b, 'idle-b']]) {
        const state = await request(api, 'GET', path)
        assert.equal(state.members.find(item => item.project_id === moved)?.group_id, '', '本机解除未同步')
        const row = await run(api, stage)
        assert.ok(!row.pushed && !row.pulled && !row.puts && !row.bytes, '收敛后仍有读写或对象上传')
      }
      await check('p.writes.join() === "200"', '后续刷新误重放改组')
      assert.equal(browser.errors.length, 0, '浏览器出现异常')
      return { projects: projects.length, delayedList: true, filtered: true, staleStatus: 409, browserWrites: 1, idleDevices: 2 }
    } finally {
      await tab.close()
    }
  } finally {
    browser.close()
  }
}
