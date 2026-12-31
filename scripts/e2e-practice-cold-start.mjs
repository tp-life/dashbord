#!/usr/bin/env node
// 在临时数据目录运行工作台与 Chrome，验证停止服务、重新载入、口令解锁及恢复联网后的提交。
import { randomUUID } from 'node:crypto'
import assert from 'node:assert/strict'
import { mkdtempSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { sleep, startChrome, startDashbord } from './lib/e2e-harness.mjs'

const root = mkdtempSync(join(tmpdir(), 'practice-cold-'))
const children = []
const chrome = process.env.CHROME || 'google-chrome-stable'
const binary = resolve(process.argv[2] || 'bin/dashbord')

/** verify 无参数，在临时实例模拟浏览器丢失连接和回执，检查服务端与本机两份状态。异步完成，任一断言失败即抛错。 */
async function verify() {
  let app = await startDashbord(binary, join(root, 'data'), children)
  const browser = await startChrome(chrome, root, children)
  const feature = (await app.api('GET', '/api/features')).json.find(f => f.id === 'practice')
  if (!feature.enabled) assert.equal((await app.api('PUT', '/api/features/practice', { enabled: true })).status, 200)

  const id = randomUUID()
  const goal = { title: '离线路线示例', subject: '并发', minutes: 25, status: 'active', criteria: '能复述',
    nodes: [{ id: randomUUID(), title: '离线阅读任务', minutes: 10 }] }
  const created = await app.api('POST', '/api/practice/goals', { id, operation: id, goal })
  assert.equal(created.status, 200)
  const path = '/api/practice/study-day'
  const day = (await app.api('GET', path + '?device_zone=UTC')).json
  const plan = day.proposal.plan
  assert.ok(plan.items.some(item => item.goal === id))
  const saved = await app.api('POST', path, { id: randomUUID(), day: day.agenda.day, plan })
  assert.equal(saved.status, 200, saved.text)
  const card = await app.api('POST', '/api/practice/cards', { front: '离线题面', back: '单独保留的答案', kind: 'qa', status: 'active' })
  assert.ok(card.status < 300, card.text)
  const training = '/api/practice/training'
  // 单题路径保留旧入口。多题路径额外检查连续作答、空白起答、刷新和回执顺序。
  const multi = process.argv.includes('--paper')
  const q = randomUUID()
  const exercise = { kind: 'blank', prompt: '离线专项填空', key: '专项参考答案', hint: '专项提示正文', reason: '专项判定依据' }
  assert.equal((await app.api('POST', training, { id: q, action: 'exercise', exercise })).status, 200)
  const set = { title: '本机练习试卷', scene: 'Go', mode: 'strict', items: [q] }
  if (multi) {
    for (const prompt of ['专项第二题', '专项第三题']) {
      const id = randomUUID()
      assert.equal((await app.api('POST', training, { id, action: 'exercise', exercise: { ...exercise, prompt } })).status, 200)
      set.items.push(id)
    }
  }
  assert.equal((await app.api('POST', training, { id: randomUUID(), action: 'start', set })).status, 200)
  const t = await browser.tab(app.base + '/#practice/goals', { width: 390, height: 844, wait: 1700 })
  /** check 接收浏览器表达式 expr，等待页面完成异步刷新，返回真值。超时仅输出本次模拟页的可见文字。 */
  async function check(expr) {
    if (process.env.PRACTICE_TRACE) console.log(new Date().toISOString(), expr.slice(0,150))
    const result = await t.until(expr, 7000)
    assert.equal(result, true, expr + ' ' + (await t.eval('document.body.innerText.slice(-900)')))
  }
  /** click 接收按钮标题 text，按可见文本触发一次点击并等待过渡。不存在时失败，避免误以为已保存。 */
  async function click(text) {
    const value = JSON.stringify(text)
    await check(`(()=>{const b=[...document.querySelectorAll('button')].find(x=>x.textContent.trim()===${value} && !x.disabled);if(!b)return false;b.click();return true})()`)
    await sleep(220)
  }

  /** input 接收元素选择器和内容，等待输入框可用后模拟真实输入，无法聚焦时抛错。 */
  async function input(selector, value) {
    const field = 'document.querySelector(' + JSON.stringify(selector) + ')'
    await check('!!' + field + ' && !' + field + '.disabled')
    await t.eval(field + '.select()')
    await t.type(value)
  }
  /** expand 接收区块开头文字，展开指定下载面板。找不到时以页面可见文字报告错误。 */
  async function expand(label) {
    await check(`(()=>{const item=[...document.querySelectorAll('summary')].find(s=>s.textContent.startsWith(${JSON.stringify(label)}));if(!item)return false;item.parentElement.open=true;return true})()`)
  }
  const password = randomUUID()
  const slot = "localStorage.getItem('practice.unlock.v1')"
  const pending = "Object.keys(localStorage).filter(k=>/^practice[.](point|rating|goal|drill)[.]v1[.]/.test(k))"
  await check('!!navigator.serviceWorker.controller')
  await expand('离线路线')
  await click('下载路线')
  await check("document.body.innerText.includes('打开离线路线')")
  await t.eval("location.hash='#practice/training'")
  await check("[...document.querySelectorAll('button')].some(b=>{if(!b.textContent.includes('本机练习试卷'))return false;b.click();return true})")
  await expand('离线专项题')
  if (multi) {
    await t.eval("const count=document.querySelector('[aria-label=下载题数]');count.value='3';count.dispatchEvent(new Event('change',{bubbles:true}))")
    await click('下载这 3 题')
    await check("document.body.innerText.includes('已加密下载 3 题')")
  } else {
    await click('下载当前题')
    await check("document.body.innerText.includes('已加密下载本题')")
  }
  await t.eval("location.hash='#practice/today'")
  await expand('离线复习卡')
  await click('下载复习卡')
  await check("document.body.innerText.includes('已加密下载 1 个复习单元')")
  await expand('离线启动')
  await input('input[aria-label=设置离线口令]', password)
  await input('input[aria-label=确认离线口令]', password)
  await click('开启离线启动')
  await check("!!" + slot + " && document.body.innerText.includes('已准备好')")
  const key = (await app.api('GET',path+'?protect=1')).json.access.key
  const raw = await t.eval("Object.keys(localStorage).filter(k=>k.startsWith('practice.')).map(k=>localStorage[k]).join(' ')")
  for (const secret of [key, password, '离线专项填空', '离线题面', '单独保留的答案', '离线阅读任务']) assert.equal(raw.includes(secret), false)
  await check("(async()=>{for(const name of await caches.keys()){const files=await (await caches.open(name)).keys();if(files.some(r=>r.url.includes('/api/')))return false}return true})()")
  await click('开始学习')
  await check("!!document.querySelector('textarea[placeholder*=读到]')")
  await t.offline(true)
  await input('textarea[placeholder*=读到]', '原始离线停点')
  await click('保存并退出')
  await check("document.body.innerText.includes('离线继续学习')")
  // 关闭测试实例，确保服务工作线程的导航请求也无法访问原站。只结束本脚本创建的进程。
  const service = children[0]
  const stopped = new Promise(resolve => service.once('exit', resolve))
  service.kill()
  await stopped
  await t.reload(1000)
  await check("document.body.innerText.includes('解锁本机副本') && !document.body.innerText.includes('原始离线停点')")
  await input('input[aria-label=离线口令]', '错误口令')
  await click('解锁学习内容')
  await check("document.body.innerText.includes('口令不正确') && !document.body.innerText.includes('离线题面')")
  await input('input[aria-label=离线口令]', password)
  await click('解锁学习内容')
  await check("document.body.innerText.includes('原始离线停点') && document.body.innerText.includes('离线题面') && !document.body.innerText.includes('单独保留的答案')")
  console.log('通过停服重载、独立口令解锁、缓存隔离与翻面前隐藏答案')
  // 不等待三秒自动保存，手动锁定必须先加密刚输入的最后一行。
  await click('离线继续学习')
  await input('textarea[placeholder*=读到]', '锁屏前的笔记')
  await click('保存并锁定')
  await check("document.body.innerText.includes('解锁本机副本') && !document.body.innerText.includes('锁屏前的笔记')")
  await input('input[aria-label=离线口令]', password)
  await click('解锁学习内容')
  await check("document.body.innerText.includes('锁屏前的笔记')")
  await click('显示答案')
  await check("document.body.innerText.includes('单独保留的答案')")
  // 模拟单指向左滑。原评分必须可撤销，再次翻面前按数字不能误交下一次评分。
  await t.eval(`(() => {
    const surface = document.querySelector('[aria-label=离线卡片] .font-medium')
    const touch = x => new Touch({ identifier: 1, target: surface, clientX: x, clientY: 80 })
    surface.dispatchEvent(new TouchEvent('touchstart', { bubbles: true, touches: [touch(190)] }))
    surface.dispatchEvent(new TouchEvent('touchend', { bubbles: true, changedTouches: [touch(40)] }))
  })()`)
  await check("document.body.innerText.includes('撤销上次评分')")
  await click('撤销上次评分')
  await check("document.body.innerText.includes('显示答案') && !document.body.innerText.includes('单独保留的答案')")
  await t.eval("document.querySelector('[aria-label=离线卡片]').focus()")
  await t.key('3', 75)
  await check("Object.keys(localStorage).filter(k=>k.startsWith('practice.rating.v1.')).length===2")
  await t.key('Space', 80)
  await check("document.body.innerText.includes('单独保留的答案')")
  await t.key('3', 100)
  await check("Object.keys(localStorage).filter(k=>k.startsWith('practice.rating.v1.')).length===3")
  console.log('通过离线滑动、撤销、翻面保护及键盘重新评分')
  await check("document.body.innerText.includes('离线专项填空') && !/专项参考答案|专项提示正文|专项判定依据/.test(document.body.innerText)")
  await input('[aria-label=我的回答]', '专项离线草稿')
  await click('保存进度')
  await check("document.body.innerText.includes('上次保存的回答待确认')")
  await click('打开离线路线')
  await input('input[placeholder*=工作汇报]', '断网修改的目标')
  await click('保存修订')
  await check("document.body.innerText.includes('等待确认回执')")
  await click('离线继续学习')
  await input('textarea[placeholder*=读到]', '重开后的笔记')
  await click('完成任务')
  await check(pending + ".length>=4 && document.body.innerText.includes('完成待确认')")
  await t.reload(800)
  await check("!document.body.innerText.includes('重开后的笔记') && document.body.innerText.includes('解锁本机副本')")
  await input('input[aria-label=离线口令]', password)
  await click('解锁学习内容')
  await check("document.body.innerText.includes('已练完本次下载') && document.body.innerText.includes('重开后的笔记') && document.body.innerText.includes('断网修改的目标')")
  await check("document.querySelector('[aria-label=我的回答]')?.value==='专项离线草稿'")
  await input('[aria-label=我的回答]', '专项参考答案')
  await click('基本掌握')
  await t.eval("document.querySelector('[aria-label=我的回答]').focus()")
  await t.eval("document.activeElement.dispatchEvent(new KeyboardEvent('keydown',{key:'Enter',ctrlKey:true,bubbles:true,isComposing:true}))")
  await check("Object.keys(localStorage).filter(k=>k.startsWith('practice.drill.v1.')).length===1")
  await t.eval("document.activeElement.dispatchEvent(new KeyboardEvent('keydown',{key:'Enter',ctrlKey:true,bubbles:true}))")
  if (multi) {
    await check("document.body.innerText.includes('专项第二题') && document.querySelector('[aria-label=我的回答]')?.value==='' && !document.body.innerText.includes('专项第三题')")
    // 第二题签发时间早于第一题时，本机排序仍必须保证按父项补交。刷新后恢复正常时钟。
    await t.eval("Date.now=()=>1000")
    await input('[aria-label=我的回答]', '第二次回答')
    await click('基本掌握')
    await click('提交回答')
    await check("document.body.innerText.includes('专项第三题') && document.querySelector('[aria-label=我的回答]')?.value===''")
    await t.reload(800)
    await check("document.body.innerText.includes('解锁本机副本') && !document.body.innerText.includes('专项第三题')")
    await input('input[aria-label=离线口令]', password)
    await click('解锁学习内容')
    await check("document.body.innerText.includes('专项第三题') && !document.body.innerText.includes('专项第二题')")
    await input('[aria-label=我的回答]', '第三次回答')
    await click('基本掌握')
    await click('提交回答')
    await check("Object.keys(localStorage).filter(k=>k.startsWith('practice.drill.v1.')).length===4")
    console.log('通过断网连续作答、设备时钟回拨和再次解锁接续')
  }
  await check("document.body.innerText.includes('本题操作等待确认')")
  console.log('通过二次冷启动恢复待交目标、笔记、完成标记、评分与专项作答')
  app = await startDashbord(binary, join(root,'data'), children, {}, Number(new URL(app.base).port))
  await t.offline(false)
  await check(pending + ".length===0 && document.body.innerText.includes('原工作区已核对')")
  await check("document.body.innerText.includes('已完成') && !document.body.innerText.includes('离线继续学习') && !Object.keys(localStorage).some(k=>k.startsWith('practice.deck.v1.'))")
  const attempts = Object.values((await app.api('GET', training)).json.attempts)
  assert.equal(attempts.length, set.items.length)
  const answers = ['专项参考答案', '第二次回答', '第三次回答']
  for (const [index, id] of set.items.entries()) {
    assert.equal(attempts.find(a => a.question.id === id)?.answer, answers[index])
  }
  await check("!Object.keys(localStorage).some(k=>k.startsWith('practice.question.v1.'))")
  const agenda = (await app.api('GET', path)).json.agenda
  assert.equal(agenda.sessions[0].note,'重开后的笔记')
  assert.equal(agenda.sessions[0].done,true)
  assert.equal((await app.api('GET','/api/practice/review')).json.cards.length,0)
  assert.equal((await app.api('GET','/api/practice/goals')).json.items[0].goal.title,'断网修改的目标')
  await t.eval("window.dispatchEvent(new Event('dashbord:logout'))")
  await check('!' + slot + " && !document.body.innerText.includes('离线阅读任务') && !document.body.innerText.includes('重开后的笔记')")
  console.log('通过原工作区重连核对、四类补交与注销撤销')
  browser.close()
}

try { await verify() }
finally {
  // 只结束本脚本启动的进程，不接触用户工作台或默认 Chrome 配置。
  for (const child of children) child.kill()
  await sleep(450)
  rmSync(root, { recursive: true, force: true, maxRetries: 3 })
}
