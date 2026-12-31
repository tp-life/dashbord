#!/usr/bin/env node
// 在临时工作区验收资料登记、引用复用、停点、版本确认与恢复。只访问本次启动的服务，结束时清理浏览器和工作区。
import { randomUUID } from 'node:crypto'
import assert from 'node:assert/strict'
import { mkdtempSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { sleep, startChrome, startDashbord } from './lib/e2e-harness.mjs'

const root = mkdtempSync(join(tmpdir(), 'practice-materials-'))
const children = []

/** verify 无参数，异步核对资料管理与跨路线关联。路由、按钮、保存或响应式布局不符时报告失败。 */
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
  const first = await create('并发原理', 'Go', [a, b])
  const second = await create('分布式计算', '架构', [{ ...a, id: randomUUID(), title: '消息传递', source: '' }])
  let tab = await browser.tab(app.base + '/#practice/materials', { wait: 1200 })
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
  /** fill 接收标签和输入内容，模拟真实输入替换已有值，无业务返回，控件缺失时报错。 */
  async function fill(label, value) {
    const selector = JSON.stringify('[aria-label="' + label + '"]')
    await check(`!!document.querySelector(${selector})`)
    await tab.eval(`(()=>{const el=document.querySelector(${selector});el.focus();el.select()})()`)
    await tab.type(value)
  }
  /** read 无参数，返回独立目录中唯一一份资料。重试产生重复资料或读取失败时终止。 */
  async function read() {
    const res = await app.api('GET', '/api/practice/materials')
    assert.equal(res.status, 200)
    assert.equal(res.json.items.length, 1)
    return res.json.items[0]
  }
  await click('加入资料库', "[...document.querySelectorAll('article')].find(el=>el.innerText.includes('检查发送方'))")
  await check("document.querySelector('[aria-label=章节或定位符]').value==='并发手册 第七章'")
  await fill('资料名称', 'Go 并发手册')
  await fill('资料标签', '实战，基础')
  await choose('资料类型', 'pdf')
  await fill('文档页码', '42')
  await fill('版本或提交号', '第 2 版')
  await fill('公开链接', 'https://example.org/book.pdf')
  await choose('资料关联目标', second)
  await click('添加关联')
  await choose('个人进度', 'reading')
  await fill('个人续学位置', '回读第 12 页')
  await tab.offline(true)
  await click('保存资料')
  await check("document.body.innerText.includes('重试读取资料') && document.querySelector('[aria-label=资料名称]')?.value==='Go 并发手册'")
  await tab.offline(false)
  await click('保存资料')
  await check(`document.body.innerText.includes('续学位置 · 回读第 12 页') && !!document.querySelector('a[href="https://example.org/book.pdf#page=42"]')`)
  const item = await read()
  assert.equal(item.value.links.length, 2)
  assert.equal(item.value.links.find(l => l.goal===first).node, a.id)
  await fill('检索资料库', '实战 42')
  await choose('按资料目标筛选', second)
  await click('分布式计算 · 整个目标')
  await check(`location.hash === '#practice/goals:${second}' && document.body.innerText.includes('本目标的资料') && document.body.innerText.includes('Go 并发手册')`)
  await click('编辑资料')
  await fill('版本或提交号', '第 3 版')
  await check("[...document.querySelectorAll('button')].some(el=>el.innerText==='保存资料' && el.disabled)")
  await tab.eval("document.querySelector('[role=dialog] input[type=checkbox]').click()")
  await click('保存资料')
  await check("document.body.innerText.includes('第 3 版')")
  tab = await browser.tab(app.base + '/#practice/materials', { width: 390, height: 844, wait: 1000 })
  await click('编辑资料')
  await check("[...document.querySelectorAll('[role=dialog] input,[role=dialog] select')].every(e=>e.getBoundingClientRect().right<=390)")
  await click('取消关联')
  await click('保存资料')
  await check("!document.querySelector('[aria-label=资料名称]') && document.body.innerText.includes('Go 并发手册')")
  assert.equal((await read()).value.links.length, 1)
  await click('编辑资料')
  await click('移除资料')
  await click('确认移除资料')
  await check("document.body.innerText.includes('0 份资料')")
  assert.equal((await read()).status, 'removed')
  await choose('资料范围', 'removed')
  await click('查看与恢复资料')
  await click('恢复资料')
  await tab.reload(1200)
  await check("document.body.innerText.includes('第 3 版') && document.documentElement.scrollWidth<=390")
  assert.equal((await read()).history.length, 5)
  const goals = (await app.api('GET', '/api/practice/goals')).json.items
  assert.equal(goals.find(g=>g.id===first).goal.nodes[0].source, a.source)
  // 草案阶段不能写目标或添加关联。确认后按步骤号绑定原资料，用户的回读位置不改变。
  await tab.eval("document.querySelector('[aria-label=\"加入路线 Go 并发手册\"]').click()")
  await click('从资料创建目标')
  await check("document.body.innerText.includes('解除草案关联') && document.body.innerText.includes('确认创建')")
  assert.equal((await read()).value.links.length, 1)
  await click('确认创建')
  await check("!document.body.innerText.includes('确认创建') && document.body.innerText.includes('资料研习 · Go 并发手册')")
  const created = (await app.api('GET', '/api/practice/goals')).json.items.find(g => g.goal.title.startsWith('资料研习'))
  const linked = await read()
  assert.equal(linked.value.links.length, 2)
  assert.equal(linked.value.links.find(l => l.goal === created.id).node, created.goal.nodes[0].id)
  assert.equal(linked.value.progress.resume, '回读第 12 页')
  // 资料入口和复习入口共用同一份出处。先确认两处，再修改其中一处，防止定位改变后依旧无提示跳转。
  const card = await app.api('POST', '/api/practice/cards', { front: '引用卡面', back: '引用卡背', kind: 'qa', status: 'active' })
  assert.ok(card.status < 300, card.text)
  const media = randomUUID()
  const body = { ...linked.value, title: '并发课程', links: [], source: { ...linked.value.source, format: 'video', url: 'https://example.org/play.mp4', page: 0, start_ms: 1500, end_ms: 5400 } }
  assert.equal((await app.api('POST', '/api/practice/materials', { id: media, material: media, value: body })).status, 200)
  tab = await browser.tab(app.base + '/#practice/cards', { width: 390, height: 844, wait: 950 })
  await click('关联资料')
  await choose('选择卡片出处', linked.material)
  await click('引用此位置')
  await check("document.body.innerText.includes('已引用 · 1')")
  await choose('选择卡片出处', media)
  await click('引用此位置')
  await check(`document.body.innerText.includes('已引用 · 2') && !!document.querySelector('a[href="https://example.org/play.mp4#t=1.5,5.4"]')`)
  await check("document.querySelector('[role=dialog]').getBoundingClientRect().right<=390")
  await click('关闭出处')
  const pdf = (await app.api('GET','/api/practice/materials')).json.items.find(i => i.material === linked.material)
  pdf.value.source.page = 65
  const moved = await app.api('POST','/api/practice/materials',{id:randomUUID(),material:pdf.material,parents:pdf.heads,value:pdf.value})
  assert.equal(moved.status, 200, moved.text)
  await tab.reload(1000)
  await click('关联资料')
  await check(`document.body.innerText.includes('资料定位已变化') && document.body.innerText.includes('第 42 页') && document.body.innerText.includes('第 65 页') && !document.querySelector('a[href*="book.pdf"]')`)
  await click('已核对，改用当前位置')
  await check(`!!document.querySelector('a[href="https://example.org/book.pdf#page=65"]')`)
  await click('解除此引用', "[...document.querySelectorAll('[role=dialog] section')].find(el=>el.innerText.includes('并发课程'))")
  await check("document.body.innerText.includes('已引用 · 1') && !document.querySelector('a[href*=play]')")
  await click('关闭出处')
  tab = await browser.tab(app.base + '/#practice/review:cards', { wait: 1150 })
  await check("document.body.innerText.includes('引用卡面') && !document.body.innerText.includes('查看资料出处') && !document.body.innerText.includes('引用卡背')")
  await click('显示答案（空格）')
  await click('查看资料出处')
  await check(`!!document.querySelector('a[href="https://example.org/book.pdf#page=65"]') && !document.body.innerText.includes('解除此引用')`)
  // 资料制卡需要手动填写问题、答案并选择牌组，打开或取消弹窗均不得提前写卡。
  tab = await browser.tab(app.base + '/#practice/materials', { width: 390, height: 844, wait: 1100 })
  const article = "[...document.querySelectorAll('article')].find(el=>el.innerText.includes('Go 并发手册'))"
  await click('从资料制卡', article)
  await check("document.querySelector('[aria-label=资料卡问题]').value==='' && document.querySelector('[aria-label=资料卡答案]').value===''")
  await click('取消', "document.querySelector('[role=dialog]')")
  assert.equal((await app.api('GET','/api/practice/cards')).json.items.length, 1)
  await click('从资料制卡', article)
  await fill('资料卡问题','谁负责停止发送？')
  await fill('资料卡答案','由拥有发送端的一方协调。')
  await fill('资料卡标签','通道，手写')
  await click('保存卡片与出处')
  await check("document.body.innerText.includes('已保存问答卡和引用位置')")
  const list = (await app.api('GET','/api/practice/cards')).json.items
  assert.equal(list.length, 2)
  const made = list.find(c => c.front==='谁负责停止发送？')
  assert.deepEqual(made.tags, ['通道','手写'])
  assert.equal(made.deck_id, 'default')
  await tab.eval("document.querySelector('[role=dialog] a').click()")
  await check(`location.hash==='#practice/cards:${made.id}' && !document.body.innerText.includes('由拥有发送端的一方协调。')`)
  await click('查看背面')
  await click('查看资料出处')
  await check(`!!document.querySelector('a[href="https://example.org/book.pdf#page=65"]')`)
  console.log('通过移动端从资料手写制卡、取消不落库、牌组标签、原卡回看和定位')
  console.log('通过单卡多来源、音视频时间、换页暂停、核对定位、单独解绑、翻面后只读回跳')
  console.log('通过资料草案确认关联、路线转登记、资料复用、断网重试、筛选回跳、换版核对、手机解绑和移除恢复')
  browser.close()
}
try { await verify() }
finally {
  for (const child of children) child.kill()
  await sleep(400)
  rmSync(root, { recursive: true, force: true, maxRetries: 3 })
}
