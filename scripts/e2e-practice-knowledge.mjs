#!/usr/bin/env node
// 在临时工作区验收知识图谱、来源位置和目标回跳。只访问本次启动的服务，结束时清理浏览器和工作区。
import { randomUUID } from 'node:crypto'
import assert from 'node:assert/strict'
import { mkdtempSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { sleep, startChrome, startDashbord } from './lib/e2e-harness.mjs'

const root = mkdtempSync(join(tmpdir(), 'practice-graph-'))
const children = []

/** verify 无参数，异步核对真实目标和知识点关系。路由、按钮、保存或响应式布局不符时报告失败。 */
async function verify() {
  const app = await startDashbord(resolve(process.argv[2] || 'bin/dashbord'), join(root, 'data'), children)
  const browser = await startChrome(process.env.CHROME || 'google-chrome-stable', root, children)
  const feature = (await app.api('GET', '/api/features')).json.find(f => f.id === 'practice')
  if (!feature.enabled) assert.equal((await app.api('PUT', '/api/features/practice', { enabled: true })).status, 200)
  const point = randomUUID()
  /** create 接收标题、学科与步骤，异步返回用户确认的测试目标号。写入被拒绝时报告接口实际响应。 */
  async function create(title, subject, nodes) {
    const id = randomUUID()
    const result = await app.api('POST', '/api/practice/goals', { id, operation: id,
      goal: { title, subject, minutes: 25, criteria: '能独立完成练习', status: 'active', accepted: [], nodes } })
    assert.equal(result.status, 200, result.text)
    return id
  }
  const a = { id: randomUUID(), title: '检查发送方', concept_id: point, concept: '通道', minutes: 10, requires: [], source: '并发手册 第七章' }
  const b = { id: randomUUID(), title: '处理取消', concept_id: randomUUID(), concept: '取消信号', source: '手册 第八章', minutes: 15, requires: [a.id] }
  const primary = await create('并发原理', 'Go', [a, b])
  await create('分布式任务', '分布式', [{ ...a, title: '消息传递', source: '团队课程 03:30' },
    { id: randomUUID(), title: '核对例题', minutes: 5, requires: [], source: '附录第九页' }])
  const tab = await browser.tab(app.base + '/#practice/knowledge', { wait: 1200 })
  /** check 接收浏览器断言字符串，返回异步等待任务。超时附上可见文字，避免把脚本异常当作成功。 */
  async function check(expr) {
    assert.equal(await tab.until(expr, 5500), true, expr + '\n' + await tab.eval('document.body.innerText.slice(0,700)'))
  }
  /** click 接收按钮文字或无障碍名称以及可选容器表达式，只点击可见按钮。超时抛出错误，无业务返回值。 */
  async function click(label, container = 'document') {
    await check(`[...${container}.querySelectorAll('button')].some(b=>{if(!b.getClientRects().length||b.disabled||![b.ariaLabel,b.innerText.trim()].includes(${JSON.stringify(label)}))return false;b.click();return true})`)
    await sleep(160)
  }
  await check("document.body.innerText.includes('2 个目标') && document.body.innerText.includes('团队课程 03:30')")
  await click('取消信号')
  await check("document.body.innerText.includes('处理取消') && !document.body.innerText.includes('团队课程 03:30')")
  await click('通道')
  // 只按实际引用定位，列表顺序由目标号决定，不能假设随机生成的第一个目标总排在最前。
  const original = "[...document.querySelectorAll('article')].find(el=>el.innerText.includes('检查发送方'))"
  await click('查看路线', original)
  await check(`location.hash === '#practice/goals:${primary}' && document.body.innerText.includes('查看全部目标')`)
  await tab.reload(1000)
  await check("document.body.innerText.includes('并发原理') && !document.body.innerText.includes('分布式任务')")
  await click('查看全部目标')
  await check("document.body.innerText.includes('分布式任务')")
  await tab.navigate(app.base + '/#practice/materials', 600)
  await check("document.body.innerText.includes('附录第九页')")
  await tab.eval("document.querySelector('[aria-label=检索路线知识]').focus()")
  await tab.type('分布式 03:30')
  await check("!document.body.innerText.includes('附录第九页') && document.body.innerText.includes('消息传递')")
  await click('通道')
  // 深链需要保留知识点标识，否则刷新会退回首条结果。
  await check(`location.hash === '#practice/knowledge:${point}' && document.body.innerText.includes('并发手册 第七章')`)
  await click('未评估 · 查看依据', original)
  await check(`location.hash === '#practice/mastery:${point}' && document.body.innerText.includes('证据与复核')`)
  await tab.navigate(app.base + '/#practice/materials', 600)
  /** pick 接收步骤标题，异步勾选对应资料位置，找不到当前引用时抛出错误。 */
  async function pick(title) {
    await check(`document.querySelector('[aria-label="选择资料 ${title}"]') !== null`)
    await tab.eval(`document.querySelector('[aria-label="选择资料 ${title}"]').click()`)
    await sleep(120)
  }
  await pick('处理取消')
  await click('预览新路线')
  await check("document.body.innerText.includes('有 1 个前置步骤')")
  await pick('检查发送方')
  await click('预览新路线')
  await check("document.body.innerText.includes('编辑目标草案') && !document.body.innerText.includes('有 1 个前置步骤')")
  await click('编辑目标草案')
  await check("document.body.innerText.includes('确认创建')")
  assert.equal((await app.api('GET', '/api/practice/goals')).json.items.length, 2)
  await click('确认创建')
  await check("!document.body.innerText.includes('确认创建') && document.body.innerText.includes('资料研习')")
  const goals = (await app.api('GET', '/api/practice/goals')).json.items
  assert.equal(goals.length, 3)
  const steps = goals.find(item => item.goal.title.startsWith('资料研习')).goal.nodes
  assert.equal(steps.length, 2)
  assert.equal(steps[0].requires[0], steps[1].id)
  assert.notEqual(steps[1].id, a.id)
  assert.equal(steps[1].concept_id, point)
  const phone = await browser.tab(app.base + '/#practice/knowledge', { width: 390, height: 844, wait: 1000 })
  assert.equal(await phone.until("document.body.innerText.includes('后续知识') && document.documentElement.scrollWidth <= 390"), true)
  console.log('通过跨学科复用、关系探索、原目标回跳、资料位置检索、掌握度依据、草案确认与手机布局')
  browser.close()
}
try { await verify() }
finally {
  for (const child of children) child.kill()
  await sleep(400)
  rmSync(root, { recursive: true, force: true, maxRetries: 3 })
}
