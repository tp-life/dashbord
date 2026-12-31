#!/usr/bin/env node
// 在临时工作区验收手动知识关系、修订、循环路径和冲突裁决。只访问本次启动的服务，结束时清理浏览器和工作区。
import { randomUUID } from 'node:crypto'
import assert from 'node:assert/strict'
import { mkdtempSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { sleep, startChrome, startDashbord } from './lib/e2e-harness.mjs'

const root = mkdtempSync(join(tmpdir(), 'practice-relations-'))
const children = []

/** verify 无参数，异步核对关系编辑与历史恢复。路由、按钮、保存或响应式布局不符时报告失败。 */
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
  await create('并发原理', 'Go', [a, b])
  let tab = await browser.tab(app.base + '/#practice/knowledge', { wait: 1200 })
  /** check 接收浏览器断言字符串，返回异步等待任务。超时附上可见文字，避免把脚本异常当作成功。 */
  async function check(expr) {
    assert.equal(await tab.until(expr, 5500), true, expr + '\n' + await tab.eval('document.body.innerText.slice(0,700)'))
  }
  /** click 接收按钮文字或无障碍名称以及可选容器表达式，只点击可见按钮。超时抛出错误，无业务返回值。 */
  async function click(label, container = 'document') {
    await check(`[...${container}.querySelectorAll('button')].some(b=>{if(!b.getClientRects().length||b.disabled||![b.ariaLabel,b.innerText.trim()].includes(${JSON.stringify(label)}))return false;b.click();return true})`)
    await sleep(160)
  }
  /** choose 接收选择框的无障碍名称和目标值，通过真实变化事件更新表单，无匹配项时报告错误。 */
  async function choose(label, value) {
    const selector = JSON.stringify('[aria-label="' + label + '"]')
    await check(`!!document.querySelector(${selector})`)
    await tab.eval(`(()=>{const el=document.querySelector(${selector});el.value=${JSON.stringify(value)};el.dispatchEvent(new Event('change',{bubbles:true}))})()`)
    await sleep(130)
  }
  /** read 无参数，返回第一条关系的最新投影。服务端失败或缺少预期记录时中止测试。 */
  async function read() {
    const output = await app.api('GET', '/api/practice/knowledge')
    assert.equal(output.status, 200)
    assert.equal(output.json.relations.length, 1)
    return output.json.relations[0]
  }
  await click('新增关系')
  await choose('起点知识', a.concept_id)
  await choose('关联知识', b.concept_id)
  await click('交换方向')
  await click('保存关系')
  await check("document.body.innerText.includes('前置关系会形成循环') && document.body.innerText.includes('取消信号 → 通道 → 取消信号')")
  await choose('关系类型', 'conflict')
  await tab.eval("document.querySelector('[aria-label=关系适用范围]').focus()")
  await tab.type('Go 1.23')
  await tab.eval("document.querySelector('[aria-label=关系出处]').focus()")
  await tab.type('课程 15:30')
  // 临时断网会同时影响保存和错误后的重新读取。当前页必须保留输入，恢复网络后只创建一条关系。
  await tab.offline(true)
  await click('保存关系')
  await check("document.body.innerText.includes('重试') && document.querySelector('[aria-label=关系出处]')?.value==='课程 15:30'")
  await tab.offline(false)
  await click('保存关系')
  await check("document.body.innerText.includes('出处 · 课程 15:30') && document.body.innerText.includes('适用范围 · Go 1.23')")
  const base = await read()
  assert.equal(base.status, 'active')
  assert.equal(base.history[0].value.kind, 'conflict')
  await click('编辑关系')
  await choose('关系类型', 'implementation')
  await click('保存关系')
  await check("document.body.innerText.includes('实现 · 已生效')")
  await click('编辑关系')
  await tab.eval("document.querySelector('details summary').click()")
  await check("document.body.innerText.includes('采用此版内容')")
  await tab.eval("[...document.querySelectorAll('button')].filter(el=>el.innerText==='采用此版内容').at(-1).click()")
  await click('保存关系')
  await check("document.body.innerText.includes('冲突 · 已生效')")
  await click('编辑关系')
  // 另一端在当前编辑器打开期间写入明确的新版本，旧输入应保留，但不能静默覆盖最新修改。
  const latest = await read()
  assert.equal(latest.history.length, 3)
  const value = { ...latest.history.at(-1).value, note: '新版本已核对' }
  const change = await app.api('POST', '/api/practice/knowledge/relations', {
    id: randomUUID(), edge: latest.edge, parents: latest.heads, removed: false, value,
  })
  assert.equal(change.status, 200)
  await check("document.body.innerText.includes('关系已在别处修改')")
  await click('取消')
  await click('编辑关系')
  await click('移除关系')
  await click('确认移除')
  await check("document.body.innerText.includes('这里暂时没有记录')")
  assert.equal((await read()).status, 'removed')
  tab = await browser.tab(app.base + '/#practice/knowledge', { width: 390, height: 844, wait: 1200 })
  await choose('显示知识关系', 'removed')
  await click('查看与恢复')
  await check("document.querySelector('[aria-label=关系说明]').value==='新版本已核对' && document.documentElement.scrollWidth<=390")
  await click('恢复关系')
  await check("document.body.innerText.includes('冲突 · 已生效')")
  await tab.reload(1100)
  await check("document.body.innerText.includes('新版本已核对') && document.documentElement.scrollWidth<=390")
  const restored = await read()
  assert.equal(restored.history.length, 6)
  assert.equal(restored.status, 'active')
  // 第二个目标使用不同编号。先确认同义，再核对合并范围，旧入口刷新后仍须定位到同一组。
  const alias = { ...a, id: randomUUID(), concept_id: randomUUID(), title: '核对管道语义', concept: '管道', source: '教材 第三节' }
  await create('消息传递', '系统设计', [alias])
  await check("document.body.innerText.includes('知识点 · 3')")
  await click('新增关系')
  await choose('起点知识', alias.concept_id)
  await choose('关联知识', a.concept_id)
  await choose('关系类型', 'synonym')
  await click('保存关系')
  await click('预览合并')
  await check("document.body.innerText.includes('2 个目标 · 2 处资料') && document.body.innerText.includes('教材 第三节')")
  await click('确认合并知识点')
  await check("document.body.innerText.includes('知识点 · 2') && document.body.innerText.includes('通道 / 管道')")
  await tab.navigate(app.base + '/#practice/materials', 1000)
  await click('管道')
  await check("document.querySelector('button[aria-pressed=true]')?.innerText.includes('通道 / 管道') && document.body.innerText.includes('原知识点 · 管道')")
  await tab.reload(1200)
  await check("document.body.innerText.includes('通道 / 管道')")
  await choose('显示知识关系', 'all')
  await click('撤销合并')
  await click('确认撤销合并知识点')
  await check("document.body.innerText.includes('知识点 · 3') && !document.body.innerText.includes('通道 / 管道') && document.documentElement.scrollWidth<=390")
  console.log('通过同义合并预览、撤销、断网保留输入、前置闭环拒绝、冲突观点出处、编辑和版本恢复、实时更新防覆盖、移除及手机恢复')
  browser.close()
}
try { await verify() }
finally {
  for (const child of children) child.kill()
  await sleep(400)
  rmSync(root, { recursive: true, force: true, maxRetries: 3 })
}
