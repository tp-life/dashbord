#!/usr/bin/env node
// 在临时数据目录运行工作台与 Chrome，验证今日计划的离线续学、停点回执与身份撤销。
import { randomUUID } from 'node:crypto'
import assert from 'node:assert/strict'
import { mkdtempSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { sleep, startChrome, startDashbord } from './lib/e2e-harness.mjs'

const root = mkdtempSync(join(tmpdir(), 'practice-study-offline-'))
const children = []
const chrome = process.env.CHROME || 'google-chrome-stable'
const binary = resolve(process.argv[2] || 'bin/dashbord')

/** verify 无参数，在临时实例模拟浏览器丢失连接和回执，检查服务端与本机两份状态。异步完成，任一断言失败即抛错。 */
async function verify() {
  const app = await startDashbord(binary, join(root, 'data'), children)
  const browser = await startChrome(chrome, root, children)
  const feature = (await app.api('GET', '/api/features')).json.find(f => f.id === 'practice')
  if (!feature.enabled) assert.equal((await app.api('PUT', '/api/features/practice', { enabled: true })).status, 200)

  const path = '/api/practice/study-day'
  /** read 无参数，独立于浏览器读取临时库的已提交状态。异常响应直接失败。 */
  async function read() {
    const r = await app.api('GET', path + '?device_zone=UTC')
    assert.equal(r.status, 200)
    return r.json.agenda
  }
  // 用真实目标的建议任务核对下载范围，手工任务仍由在线规划器分配稳定标识。
  const id = randomUUID()
  const goal = { title: '独立下载目标', subject: '并发', minutes: 45, status: 'active', criteria: '能独立完成',
    nodes: [{ id: randomUUID(), title: '仅目标可见的路线内容', minutes: 10 }] }
  const created = await app.api('POST', '/api/practice/goals', { id, operation: id, goal })
  assert.equal(created.status, 200, JSON.stringify(created.json))
  const { day } = await read()
  const suggestion = await app.api('GET', path + '?device_zone=UTC&budget=45')
  const route = suggestion.json.proposal.plan.items.find(item => item.goal === id)
  assert.ok(route)
  const title = '停点恢复专用任务'
  const task = { id: '', kind: 'manual', ref: randomUUID(), title, minutes: 10, reason: '练习', locked: false }
  const plan = { budget: 45, reason: '验证续学', items: [task,
    { ...task, ref: randomUUID(), title: '待核对会话' },
    { ...task, ref: randomUUID(), title: '独立会话', source: '练习资料章节摘要。'.repeat(250) }, route], allow_over: false }
  const result = await app.api('POST', path, { id: randomUUID(), day, plan })
  assert.equal(result.status, 200, JSON.stringify(result.json))
  const pending = "Object.keys(localStorage).filter(k=>k.startsWith('practice.point.v1.'))"
  const days = "Object.keys(localStorage).filter(k=>k.startsWith('practice.day.v1.'))"
  const t = await browser.tab(app.base + '/#practice/today', { wait: 1800 })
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

  const note = "document.querySelector('textarea[placeholder*=读到]')"
  /** replace 接收测试笔记字符串，替换专注面板中的内容。输入未生效时超时失败。 */
  async function replace(text) {
    await check('!!' + note + ' && !' + note + '.disabled')
    await t.eval(note + '.select()')
    await t.type(text)
    await check(note + '?.value===' + JSON.stringify(text))
  }
  const downloads = "[...document.querySelectorAll('summary')].find(x=>x.textContent.includes('离线计划'))"
  await check('!!' + downloads + " && " + days + ".length===1")
  await t.eval(downloads + ".parentElement.open=true")
  // 人为缩小容量，验证超限时不覆盖原有密文。恢复到足够的上限后再只选自由任务。
  const previous = await t.eval('localStorage[' + days + '[0]]')
  /** capacity 接收容量 KiB，触发真实选择框变更。找不到控件时由后续下载结果断言报错。 */
  async function capacity(kib) {
    await t.eval(`(()=>{const el=${downloads}.parentElement.querySelector('select');el.value='${kib}';el.dispatchEvent(new Event('change',{bubbles:true}))})()`)
  }
  await capacity(16)
  await click('更新离线计划')
  await check("document.body.innerText.includes('超过上限')")
  assert.equal(await t.eval('localStorage[' + days + '[0]]'), previous)
  await capacity(1024)
  await t.eval("[...document.querySelectorAll('label')].find(x=>x.innerText.includes('独立下载目标')).querySelector('input').click()")
  await click('更新离线计划')
  await check("document.body.innerText.includes('已更新本机计划')")
  await click('开始学习')
  await check(days + ".length===1 && " + days + ".every(k=>!localStorage[k].includes('停点恢复专用任务'))")
  await t.offline(true)
  await click('暂停')
  await replace('暂停时写下的第一份笔记')
  await check("document.body.innerText.includes('条停点已加密')")
  await click('保存并退出')
  await check("document.body.innerText.includes('离线继续学习') && document.body.innerText.includes('暂停时写下的第一份笔记')")
  await check(pending + ".length>0 && " + pending + ".every(k=>!localStorage[k].includes('暂停时写下的第一份笔记'))")
  assert.equal((await read()).sessions[0].note, '')
  await t.eval("location.hash='#practice/goals'")
  await check("!document.body.innerText.includes('离线继续学习')")
  await t.eval("location.hash='#practice/today'")
  await check("document.body.innerText.includes('已按本机下载范围筛选') && !document.body.innerText.includes('仅目标可见的路线内容')")
  await click('离线继续学习')
  await check(note + "?.value==='暂停时写下的第一份笔记'")
  await replace('重新进入后修改笔记')
  await click('完成任务')
  await check("document.body.innerText.includes('完成待确认') && !document.body.innerText.includes('离线继续学习')")
  assert.equal((await read()).sessions[0].done, false)
  console.log('通过断网暂停、笔记加密、跨页续学与待确认状态')

  // 让服务端正常提交，只让客户端第一次丢失回执，验证下一次仍提交原操作号和原时间段。
  await t.eval(`(()=>{
    const send=window.fetch.bind(window)
    window.sent=[]
    window.fetch=async (url,init)=>{
      const reply=await send(url,init)
      if(init?.method==='POST'&&String(url).endsWith('/study-day')&&reply.ok){
        window.sent.push(init.body)
        if(window.sent.length===1)throw new Error('模拟回执丢失')
      }
      return reply
    }
  })()`)
  await t.offline(false)
  await check(pending + '.length===0 && window.sent.length>=3')
  const sent = await t.eval('window.sent')
  assert.equal(sent[0], sent[1])
  const saved = (await read()).sessions[0]
  assert.equal(saved.note, '重新进入后修改笔记')
  assert.equal(saved.done, true)
  assert.equal(saved.notes.filter(n => n === '暂停时写下的第一份笔记').length, 1)
  console.log('通过重连顺序补交、回执丢失重试和完成确认')
  await check("document.body.innerText.includes('今日计划')")
  // 为两项任务分别取得服务端开始时间。第一次故意拒绝其中一项，确保其他会话仍可补交。
  const agenda = await read()
  for (const item of agenda.plan.items.filter(item => item.title !== title && !item.goal)) {
    const r = await app.api('POST', path, { id: randomUUID(), day, focus: { task: item, mode: 'free', work: 10, rest: 5, started: 0 } })
    assert.equal(r.status, 200)
  }
  await t.reload(1300)
  await check("document.body.innerText.includes('继续学习')")
  await t.offline(true)
  /** resume 接收任务名，进入该任务对应的离线会话。未加载出对应任务时超时失败。 */
  async function resume(name) {
    await check(`(()=>{const b=[...document.querySelectorAll('button')].find(x=>x.textContent==='离线继续学习' && x.parentElement.innerText.includes(${JSON.stringify(name)}));if(!b)return false;b.click();return true})()`)
  }
  await resume('待核对会话')
  await replace('请核对内容')
  await click('保存并退出')
  await resume('独立会话')
  await replace('其他会话照常保存')
  await click('保存并退出')
  await t.eval(`(()=>{
    const send=window.fetch.bind(window)
    window.fetch=async (url,init)=>{
      if(init?.method==='POST'&&String(url).endsWith('/study-day')){
        const op=JSON.parse(init.body)
        if(op.point?.note==='请核对内容'){
          window.rejectedID=op.id
          return new Response(JSON.stringify({error:'模拟校验失败'}),{status:409,headers:{'Content-Type':'application/json'}})
        }
        if(op.point?.note==='已更正笔记')window.correctedID=op.id
      }
      return send(url,init)
    }
  })()`)
  await t.offline(false)
  await check(pending + ".length===1 && !!document.querySelector('textarea[aria-label=待核对笔记]')")
  const before = (await read()).sessions
  assert.equal(before.find(s=>s.task.title==='待核对会话').note, '')
  assert.equal(before.find(s=>s.task.title==='独立会话').note, '其他会话照常保存')
  // 清理已采纳内容时，只有计划副本失效。待核对笔记和操作号仍可恢复，联网刷新不得自行重新下载。
  await check('!!' + downloads)
  await t.eval(downloads + ".parentElement.open=true")
  await t.eval("window.confirm=msg=>{window.promptText=msg;return true}")
  await click('清理本机计划')
  await check("window.promptText.includes('1 条未确认停点') && " + pending + ".length===1 && document.body.innerText.includes('已暂停')")
  await t.eval("location.hash='#practice/goals'")
  await check("!" + downloads)
  await t.eval("location.hash='#practice/today'")
  await check(downloads + "?.textContent.includes('已暂停') && " + pending + ".length===1")
  await t.offline(true)
  await check("document.body.innerText.includes('暂停当天缓存') && !document.body.innerText.includes('独立会话')")
  await t.offline(false)
  await check('!!' + downloads)
  await t.eval(downloads + ".parentElement.open=true")
  await t.eval(downloads + ".parentElement.querySelector('input[type=checkbox]').click()")
  await click('更新离线计划')
  await check("document.body.innerText.includes('已更新本机计划') && " + pending + ".length===1")
  console.log('通过清理前数量提示、清理后暂停缓存、跨页恢复与保留待交笔记')
  const rejected = "document.querySelector('textarea[aria-label=待核对笔记]')"
  await t.eval(rejected + ".closest('details').open=true")
  await check(rejected + ".value==='请核对内容'")
  await t.eval(rejected + '.select()')
  await t.type('已更正笔记')
  await click('确认修改并补交')
  await check(pending + '.length===0 && !!window.correctedID && window.rejectedID!==window.correctedID')
  assert.equal((await read()).sessions.find(s=>s.task.title==='待核对会话').note, '已更正笔记')
  console.log('通过拒绝隔离、人工更正与新操作号确认')
  await t.offline(true)
  await check("document.body.innerText.includes('停点恢复专用任务') && document.body.innerText.includes('仅目标可见的路线内容')")
  await t.eval("window.dispatchEvent(new Event('dashbord:logout'))")
  await check("!document.body.innerText.includes('停点恢复专用任务') && !" + note)
  console.log('通过离线注销后清除页面明文')
  browser.close()
}

try { await verify() }
finally {
  // 只结束本脚本启动的进程，不接触用户工作台或默认 Chrome 配置。
  for (const child of children) child.kill()
  await sleep(450)
  rmSync(root, { recursive: true, force: true, maxRetries: 3 })
}
