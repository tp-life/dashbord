#!/usr/bin/env node
// 在一次性工作台与回环模型替身中检查辅导授权、生成目标和练习。不读取用户配置或访问外部模型。
import { randomUUID } from 'node:crypto'
import assert from 'node:assert/strict'
import { createServer } from 'node:http'
import { mkdtempSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { sleep, startChrome, startDashbord } from './lib/e2e-harness.mjs'

const root = mkdtempSync(join(tmpdir(), 'practice-tutor-'))
const children = []
const calls = []
const chrome = process.env.CHROME || 'google-chrome-stable'
const binary = resolve(process.argv[2] || 'bin/dashbord')

/** respond 接收测试 HTTP 请求 req 和响应 res，记录发给替身的内容并返回确定的 JSON。解码失败由测试中止。 */
async function respond(req, res) {
  let raw = ''
  for await (const chunk of req) raw += chunk
  const body = JSON.parse(raw)
  calls.push(body)
  // 故障响应只能留下待核对记录。客户端不应自动调用一次备用模型或重复发送。
  if (body.messages[1].content === '模拟服务中断') {
    res.writeHead(503)
    res.end('本机故障替身')
    return
  }
  const system = body.messages[0].content
  const answer = system.includes('每个层次一题')
    ? { items: [{ kind: 'blank', prompt: '容量为 5 的通道已存 3 项，还能缓冲几项？', key: '2', reason: '容量减去已用数', hint: '关注剩余空间' }] }
    : system.includes('可能错因')
    ? { causes: ['边界', '概念'], basis: '容量', doubt: '需核对关闭前后的状态', next: '用空通道复测' }
    : system.includes('按顺序逐项评价')
    ? { basis: '容量', doubt: '未给运行记录', next: '独立复核', points: ['原理', '完整性', '边界', '表达'].map(dimension => ({
      dimension, verdict: '部分正确', strength: '涉及容量', gap: '缺少例外', question: '何时关闭', answer: '发送完成时', next: '补反例',
    })) }
    : system.includes('可编辑目标')
    ? { title: '完成一个并发示例', subject: 'Go', minutes: 25, deadline: '', criteria: ['可重复运行'], steps: [
      { title: '设计退出', concept: '取消信号', minutes: 15, requires: [] },
      { title: '编写测试', concept: '测试', minutes: 10, requires: [1] },
    ] }
    : system.includes('独立练习')
      ? { kind: 'judge', prompt: '关闭后还能接收缓冲区内的值。', key: '对', hint: '考虑缓冲区', reason: '先排空已有值' }
      : { answer: '请描述取消路径。', basis: '不存在的引用', inference: '', next: '再试一次' }
  res.setHeader('content-type', 'application/json')
  res.end(JSON.stringify({ choices: [{ finish_reason: 'stop', message: { content: JSON.stringify(answer) } }], usage: { prompt_tokens: 94, completion_tokens: 42 } }))
}

const model = createServer(respond)

/** verify 无参数，返回页面验证的异步任务。授权前出现请求、结果提前入库或正式创建失败均抛错。 */
async function verify() {
  await new Promise(resolve => model.listen(0, '127.0.0.1', resolve))
  const app = await startDashbord(binary, join(root, 'data'), children)
  const browser = await startChrome(chrome, root, children)
  const feature = (await app.api('GET', '/api/features')).json.find(f => f.id === 'practice')
  if (!feature.enabled) assert.equal((await app.api('PUT', '/api/features/practice', { enabled: true })).status, 200)
  const tab = await browser.tab(app.base + '/#practice/tutor:route', { wait: 1700 })
  /** check 接收页面表达式 expr，等待异步页面就绪；超时返回可见文本便于定位。 */
  async function check(expr) {
    if (process.env.PRACTICE_TRACE) console.log(new Date().toISOString(),expr.slice(0,150))
    const ok = await tab.until(expr, 6500)
    assert.equal(ok, true, expr + '\n' + await tab.eval('document.body.innerText.slice(-900)'))
  }
  /** click 接收可见标题 title，点击对应按钮并等待过渡，找不到可用按钮则抛错。 */
  async function click(title) {
    await check(`[...document.querySelectorAll('button')].some(b=>{if(b.disabled||b.innerText.trim()!==${JSON.stringify(title)})return false;b.click();return true})`)
    // 下一步已有可用状态检查。只给当前点击保留渲染间隔，避免长流程依赖浏览器保持空闲几十秒。
    await sleep(120)
  }
  /** generate 接收需求、预期按钮与原请求数，检查预览和确认严格分离。页面或请求数不符则失败。 */
  async function generate(text, expected, before) {
    await click('开启本次辅导')
    await check("!!document.querySelector('textarea')")
    await tab.eval(`(()=>{const el=document.querySelector('textarea');Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype,'value').set.call(el,${JSON.stringify(text)});el.dispatchEvent(new Event('input',{bubbles:true}))})()`)
    await click('预览发送内容')
    await check("document.body.innerText.includes('确认发送一次')")
    assert.equal(calls.length, before)
    await tab.eval(`[...document.querySelectorAll('label')].find(el=>el.innerText.includes('同意仅本次')).querySelector('input').click()`)
    await click('确认发送一次')
    await check(`document.body.innerText.includes(${JSON.stringify(expected)})`)
    assert.equal(calls.length, before + 1)
    assert.equal(calls.at(-1).messages[1].content, text)
  }

  await check("document.body.innerText.includes('请在「设置')")
  const config = { provider: 'openai', model: 'local-tutor', api_key: 'local-test', base_url: 'http://127.0.0.1:' + model.address().port + '/v1' }
  assert.equal((await app.api('PUT', '/api/ai/settings', config)).status, 200)
  await click('刷新配置与记录')
  await generate('设计一个 Go 并发目标', '带入目标编辑器', 0)
  await click('带入目标编辑器')
  await check("document.body.innerText.includes('共 25 分钟')")
  assert.equal((await app.api('GET', '/api/practice/goals')).json.items.length, 0)
  await click('确认创建')
  await check("document.body.innerText.includes('完成一个并发示例')")
  const items = (await app.api('GET', '/api/practice/goals')).json.items
  assert.equal(items.length, 1)
  assert.deepEqual(items[0].goal.nodes[1].requires, [items[0].goal.nodes[0].id])

  await tab.eval("location.hash='practice/tutor:exercise'")
  await generate('请出一道判断题', '试做临时题', 1)
  await click('核对答案与依据')
  await click('带入题目编辑器')
  await check("document.body.innerText.includes('核对导师生成的临时题')")
  const count = (await app.api('GET', '/api/practice/training')).json.catalog.length
  assert.equal(count, 4)
  await click('发布并选中')
  await check("document.body.innerText.includes('开始训练 · 1 题')")
  assert.equal((await app.api('GET', '/api/practice/training')).json.catalog.length, count + 1)
  await tab.eval("location.hash='practice/tutor'")
  await generate('请检查我的理解', '待核对，原文未匹配', 2)
  await click('关闭并撤销本次授权')
  await check("!document.body.innerText.includes('请描述取消路径')")
  assert.equal(calls.length, 3)
  await tab.eval("location.hash='practice/tutor:diagnose'")
  await generate('希望独立写出并发程序', '继续回答', 3)
  await click('继续回答')
  await check("document.querySelectorAll('textarea').length === 2")
  await tab.eval(`(()=>{const el=document.querySelectorAll('textarea')[1];Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype,'value').set.call(el,'先停止接收新请求');el.dispatchEvent(new Event('input',{bubbles:true}))})()`)
  await click('预览发送内容')
  assert.equal(calls.length, 4)
  await tab.eval(`[...document.querySelectorAll('label')].find(el=>el.innerText.includes('同意仅本次')).querySelector('input').click()`)
  await click('确认发送一次')
  await check("document.body.innerText.includes('继续回答')")
  assert.match(calls.at(-1).messages[1].content, /先停止接收新请求.*请描述取消路径/s)
  await click('带入知识卡片编辑器')
  await check("document.body.innerText.includes('新建知识卡片')")
  assert.equal((await app.api('GET', '/api/practice/cards')).json.items.length, 0)
  await click('保存')
  await check("!document.body.innerText.includes('新建知识卡片')")
  const cards = (await app.api('GET', '/api/practice/cards')).json.items
  assert.equal(cards.length, 1)
  assert.equal(cards[0].front, '先停止接收新请求')
  assert.equal(cards[0].back, '请描述取消路径。')
  assert.equal(calls.length, 5)
  await tab.eval("location.hash='practice/tutor'")
  await generate('模拟服务中断', '费用待核对', 5)
  await tab.eval(`[...document.querySelectorAll('summary')].find(el=>el.innerText.includes('本机调用记录')).click()`)
  await click('只看待核对记录')
  await click('核对账单')
  await click('确认未计费')
  await check("document.body.innerText.includes('暂无记录')")
  await click('显示所有记录')
  await check("document.body.innerText.includes('回执未知 · 已核对未计费')")
  assert.equal(calls.length, 6)
  const info = (await app.api('GET', '/api/practice/tutor')).json
  assert.equal(info.totals.month.input, 470)
  assert.equal(info.totals.month.missing, 1)
  assert.equal(JSON.stringify(info).includes('模拟服务中断'), false)
  // 本机授权不应自动选择条目。先核对使用记录，再禁止同一内容，保证删除操作不会触发任何模型请求。
  await tab.eval("location.hash='practice/memories'")
  await check("document.body.innerText.includes('本机记忆已关闭')")
  /** tick 接收标签的一段可见文字，选中对应复选框并等待重新渲染。未找到标签时抛错。 */
  async function tick(label) {
    await check(`[...document.querySelectorAll('label')].some(el=>{if(!el.innerText.includes(${JSON.stringify(label)}))return false;el.querySelector('input').click();return true})`)
    await sleep(95)
  }
  /** fill 接收文本框下标和字符串值，派发 React 输入事件。没有对应输入控件时测试失败。 */
  async function fill(index, text) {
    await tab.eval(`(()=>{const el=document.querySelectorAll('textarea')[${index}];Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype,'value').set.call(el,${JSON.stringify(text)});el.dispatchEvent(new Event('input',{bubbles:true}))})()`)
    await sleep(85)
  }
  await tick('允许在本机保存和选择长期记忆')
  await check("document.body.innerText.includes('新增许可 · 本机保存和选择')")
  await click('确认本机权限')
  await click('新建记忆')
  await fill(0,'喜欢从最小例子开始')
  await fill(1,'只用于核对的私人来源')
  await click('确认保存记忆')
  await check("document.body.innerText.includes('已保存 · 1 条')")
  await tab.eval("location.hash='practice/tutor'")
  await click('开启本次辅导')
  await click('选择本次使用的记忆')
  await tick('喜欢从最小例子开始')
  await fill(0,'怎么理解阻塞？')
  await click('预览发送内容')
  await check("document.body.innerText.includes('本人确认：喜欢从最小例子开始')")
  assert.equal(calls.length,6)
  await tick('同意仅本次')
  await click('确认发送一次')
  await check("document.body.innerText.includes('追问或更正')")
  assert.equal(calls.length,7)
  assert.match(calls.at(-1).messages[1].content,/喜欢从最小例子开始/)
  assert.doesNotMatch(JSON.stringify(calls),/私人来源/)
  await tab.eval("location.hash='practice/memories'")
  await check("document.body.innerText.includes('本机使用记录 · 最近 1 次')")
  await click('删除或禁止')
  await click('删除并禁止再次记忆')
  await check("document.body.innerText.includes('已保存 · 0 条')")
  await click('新建记忆')
  await fill(0,'喜欢从 最小例子开始')
  await fill(1,'复查')
  await click('确认保存记忆')
  await check("document.body.innerText.includes('已禁止再次记忆这段内容')")
  assert.equal(calls.length,7)
  console.log('通过长期记忆许可、引用、使用记录、禁止重建、中断核对、用量汇总、未配置降级、授权预览、目标确认、临时试做、正式发布、引用校对、对话诊断和确认转卡')
  /** train 接收本次训练操作，写入临时库并返回操作号。非法题目或写入失败时中止。 */
  async function train(cmd) {
    const id = randomUUID()
    const res = await app.api('POST', '/api/practice/training', { id, ...cmd })
    assert.equal(res.status, 200, JSON.stringify(res.json))
    return id
  }
  const a = await train({action:'exercise', exercise:{kind:'blank',prompt:'无缓冲通道容量是多少？',key:'0',reason:'未缓冲',hint:'通道'}})
  const b = await train({action:'exercise', exercise:{kind:'short',prompt:'解释缓冲容量的作用',key:'最多缓冲的元素数',reason:'满时阻塞',hint:'发送'}})
  const base = await train({action:'start',set:{title:'容量复盘',scene:'Go',mode:'strict',items:[a,b]}})
  const first = await train({action:'submit',base,answer:'1',raw:'good'})
  const second = await train({action:'submit',base:first,answer:'容量限制了存储',raw:'good'})
  await tab.eval("location.hash='practice/training'")
  await check("[...document.querySelectorAll('button')].some(b=>{if(!b.innerText.includes('容量复盘'))return false;b.click();return true})")
  await click('导师错因建议')
  await click('预览点评内容')
  assert.equal(calls.length,7)
  await tick('同意仅本次')
  await click('确认发送点评')
  await check("document.body.innerText.includes('确认错因「边界」')")
  assert.equal(calls.length,8)
  assert.doesNotMatch(JSON.stringify(calls.at(-1)),/喜欢从最小|容量限制了存储/)
  /** attempts 无参数，返回最新训练投影，未取得合法响应时后续断言失败。 */
  async function attempts() { return (await app.api('GET','/api/practice/training')).json.attempts }
  assert.ok(!(await attempts())[first].cause)
  // 选择多项时，编辑本身不应落库。确认后同一份作答同时出现在两个错因组，合并时原有失败和成绩保持不变。
  await click('合并建议并编辑')
  assert.ok(!(await attempts())[first].cause)
  await click('确认保存错因')
  const split = (await attempts())[first]
  assert.deepEqual(split.attribution.kinds,['边界','概念'])
  assert.equal(split.cause_history.length,1)
  const grouped = (await app.api('GET','/api/practice/training')).json.weaknesses.filter(w=>w.sample===first)
  assert.deepEqual(grouped.map(w=>w.cause).sort(),['概念','边界'].sort())
  await click('拆分或合并错因')
  await tick('概念')
  await click('确认保存错因')
  const merged = (await attempts())[first]
  assert.deepEqual(merged.attribution.kinds,['边界'])
  assert.equal(merged.cause_history.length,2)
  assert.equal(merged.grade,split.grade)
  assert.equal(merged.status,split.status)
  assert.equal(merged.cause,'边界')
  await click('导师讲解点评')
  await click('预览点评内容')
  await tick('同意仅本次')
  await click('确认发送点评')
  await check("document.body.innerText.includes('原理 · 部分正确')")
  assert.equal((await attempts())[second].status,'pending')
  assert.equal(calls.length,9)
  console.log('通过错因候选拆分合并、主观点评与人工成绩隔离')
  // 讲解前核对辅助事件，未揭晓答案时即使手工构造预览也不能通过。讲解后答对仍按原规则计分。
  const session = await train({action:'start',set:{title:'辅助复核',scene:'Go',mode:'strict',items:[a]}})
  const hint = await train({action:'hint',base:session,answer:'1',raw:'good'})
  const premature = await app.api('POST','/api/practice/tutor',{action:'preview',input:{
    source:{kind:'revealed',id:session,heads:[hint]},purpose:'guidance',mode:'quick',text:'直接讲解',
  }})
  assert.equal(premature.status,409)
  const revealed = await train({action:'reveal',base:hint,answer:'1',raw:'good'})
  await click('返回训练列表')
  await check("[...document.querySelectorAll('button')].some(b=>{if(!b.innerText.includes('辅助复核'))return false;b.click();return true})")
  await click('导师训练讲解')
  await click('预览讲解内容')
  assert.equal(calls.length,9)
  await tick('同意仅本次')
  await click('确认发送讲解')
  await check("document.body.innerText.includes('请描述取消路径')")
  assert.equal(calls.length,10)
  const assisted = await train({action:'submit',base:revealed,answer:'0',raw:'easy'})
  const last = (await attempts())[assisted]
  assert.equal(last.help,2)
  assert.equal(last.status,'assisted')
  assert.equal(last.grade,'again')
  console.log('通过训练讲解时机、授权与辅助计分')
  // 在第一道错题上操作，检查原回答、参考答案和授权记忆没有混入新用途。
  await click('返回训练列表')
  await check("[...document.querySelectorAll('button')].some(b=>{if(!b.innerText.includes('容量复盘'))return false;b.click();return true})")
  await check("[...document.querySelectorAll('article')].some(el=>{if(!el.innerText.includes('无缓冲通道容量'))return false;const b=[...el.querySelectorAll('button')].find(x=>x.innerText==='从此题出变式');if(!b)return false;b.click();return true})")
  await click('导师出变式题')
  await click('预览出题内容')
  assert.equal(calls.length,10)
  await tick('同意仅本次')
  await click('确认发送出题')
  await check("document.body.innerText.includes('还能缓冲几项')")
  assert.equal(calls.length,11)
  assert.match(calls.at(-1).messages[1].content,/无缓冲通道容量.*边界/s)
  assert.doesNotMatch(calls.at(-1).messages[1].content,/我的回答|参考答案|未缓冲|喜欢从最小|容量限制了存储/)
  /** board 无参数，返回训练快照。接口故障时后续题目和作答断言会失败。 */
  const board = async () => (await app.api('GET','/api/practice/training')).json
  const before = await board()
  assert.equal(before.variations.length,0)
  await fill(0,'2')
  await click('核对试答')
  await check("document.body.innerText.includes('容量减去已用数')")
  await click('重新试做')
  await click('编辑并核对发布')
  assert.deepEqual(await board(),before)
  await click('确认发布变式')
  await check("document.body.innerText.includes('变式已发布')")
  const published = await board()
  assert.equal(published.variations[0].cause,'边界')
  const version = published.variations[0].items[0]
  const item = published.catalog.find(q=>q.id===version)
  assert.equal(item.variation.origin,first)
  assert.equal(item.key,undefined)
  await click('返回训练列表')
  await click('开始变式专项')
  await fill(0,'2')
  await click('基本掌握')
  await click('提交回答')
  await check("document.body.innerText.includes('本版首练按已看答案记录')")
  await click('返回训练列表')
  await click('独立复测变式')
  await fill(0,'2')
  await click('基本掌握')
  await click('提交回答')
  await check("document.body.innerText.includes('独立通过')")
  const done = await board()
  assert.equal(done.variations.length,0)
  assert.equal(done.attempts[first].resolved,false)
  assert.equal(calls.length,11)
  // 不经过导师，利用刚复测的题目手写下一道题。填写提示及答案后确认，只允许增加一条正式题目。
  await click('原题已过，练变式')
  await click('手写一道数据变式')
  await fill(0,'通道容量为 7，已有 3 项，还能写入几项？')
  await fill(1,'4')
  await fill(2,'7 减 3 等于 4')
  await tab.eval(`(()=>{const el=document.querySelector('input[name=hint]');Object.getOwnPropertyDescriptor(HTMLInputElement.prototype,'value').set.call(el,'计算剩余容量');el.dispatchEvent(new Event('input',{bubbles:true}))})()`)
  await click('确认发布变式')
  await click('返回训练列表')
  const manual = await board()
  assert.equal(manual.catalog.length,done.catalog.length+1)
  assert.equal(manual.variations[0].ready,true)
  await click('限时练习')
  await check("document.body.innerText.includes('暂停不延长截止时间')")
  await fill(0,'4')
  await click('基本掌握')
  await click('提交回答')
  await check("document.body.innerText.includes('本版首练按已看答案记录')")
  assert.equal(calls.length,11)
  console.log('通过变式授权、临时试做、确认发布、专项训练、复测隔离、手写与限时首练')
  // 只有独立复测通过的变式允许抽查。刷新后仍固定同一题序，再次失败应移出抽查并返回补弱。
  await click('返回训练列表')
  const eligible = (await board()).spot_pools
  assert.deepEqual(eligible,[{concept:'',scene:'Go',items:[version]}])
  await click('开始随机抽查')
  const active = (await board()).sessions.find(s=>s.current && s.set.spot)
  assert.deepEqual(active.set.items,[version])
  assert.equal(active.current.key,undefined)
  await tab.eval('location.reload()')
  await check("[...document.querySelectorAll('button')].some(b=>{if(!b.innerText.includes('随机抽查 · 0/1'))return false;b.click();return true})")
  await check("document.body.innerText.includes('还能缓冲几项')")
  await fill(0,'1')
  await click('基本掌握')
  await click('提交回答')
  await check("document.body.innerText.includes('未通过')")
  const reopened = await board()
  assert.equal(reopened.spot_pools.length,0)
  assert.deepEqual(reopened.variations.find(g=>g.items.includes(version)).items,[version])
  const stale = await app.api('POST','/api/practice/training',{id:randomUUID(),action:'start',set:active.set})
  assert.equal(stale.status,409)
  console.log('通过随机抽查、刷新接续、失败重开与过期抽查拒绝')
  // 关联两份训练作答。模型预览只能出现统计和手写内容，撤回一份后重新计算，全部撤回后停止召回。
  const beforeSources = calls.length
  await tab.eval("location.hash='practice/memories'")
  await click('新建记忆')
  await fill(0,'先练习边界再复盘')
  await fill(1,'自己挑选的两份训练')
  await click('从学习记录选择依据')
  await tick('无缓冲通道容量是多少？')
  await tick('解释缓冲容量的作用')
  await click('关联所选依据（2）')
  await tick('允许本机统计第 1 条')
  await tick('允许本机统计第 2 条')
  await check("document.body.innerText.includes('新增许可 · 第 1 条依据、第 2 条依据')")
  await click('确认保存记忆')
  await check("document.body.innerText.includes('本机有效依据 · 2 / 2')")
  const selectPath = '/api/practice/tutor/memories?select=coach'
  const linked = (await app.api('GET',selectPath)).json.items[0]
  assert.match(linked.insight,/2 次有效评级/)
  assert.ok(!linked.heads[0].records && !linked.heads[0].source)
  await tab.eval("location.hash='practice/tutor'")
  await click('开启本次辅导')
  await click('选择本次使用的记忆')
  await tick('先练习边界再复盘')
  await fill(0,'请给我下一步建议')
  await click('预览发送内容')
  await check("document.body.innerText.includes('学习记录推断（不确定）：')")
  await tab.eval("location.hash='practice/memories'")
  await click('撤回本机依据许可')
  await check("document.body.innerText.includes('本机有效依据 · 1 / 2')")
  const partial = (await app.api('GET',selectPath)).json.items[0]
  assert.match(partial.insight,/1 次有效评级/)
  assert.notEqual(partial.version,linked.version)
  await click('撤回本机依据许可')
  await check("document.body.innerText.includes('暂无可用依据')")
  assert.equal((await app.api('GET',selectPath)).json.items.length,0)
  assert.ok(await tab.eval("document.body.innerText.includes('先练习边界再复盘')"))
  await click('核对原记录')
  await click('确认允许本机统计这一条')
  await check("document.body.innerText.includes('本机有效依据 · 1 / 2')")
  assert.equal(calls.length,beforeSources)
  console.log('通过多来源关联、逐条授权、统计推断、撤回重建和手写内容保留')
  // 等待最后一次授权请求的页面刷新完成，随后进入单独的预算流程。
  await check("document.body.innerText.includes('本机依据许可已更新')")
  // 设置页只读取当前账户的许可摘要，不能为了展示授权范围而附带原文或依据标识。
  const summary = (await app.api('GET','/api/practice/tutor/memories?permissions=1')).json
  assert.equal(summary.grants,1)
  assert.equal(summary.latest.state,'done')
  assert.deepEqual(Object.keys(summary).sort(),['access','grants','latest'])
  assert.ok(!JSON.stringify(summary).includes('先练习边界再复盘'))
  await tab.eval("location.hash='practice/settings'")
  await check("document.body.innerText.includes('已授予 1 条依据许可') && document.body.innerText.includes('最近使用记忆')")
  assert.ok(!await tab.eval("document.body.innerText.includes('先练习边界再复盘')"))
  // 先按已确认的历史用量分配最后一次，核实跨入口累计。预览未占额度，回执只按实际 tokens 结算。
  await tab.eval("location.hash='practice/tutor'")
  await check("[...document.querySelectorAll('summary')].some(el=>{if(!el.innerText.includes('导师预算'))return false;el.click();return true})")
  const beforeBudget = (await app.api('GET','/api/practice/tutor?budget=1')).json
  const available = beforeBudget.today.calls + 1
  await tab.eval(`(()=>{const el=document.querySelector('select[aria-label=导师预算方式]');el.value='limited';el.dispatchEvent(new Event('change',{bubbles:true}))})()`)
  await check("!!document.querySelector('input[name=day_calls]')")
  for (const [name,value] of [['day_calls',available],['input_rate',1],['output_rate',2]]) {
    await tab.eval(`(()=>{const el=document.querySelector('input[name=${name}]');Object.getOwnPropertyDescriptor(HTMLInputElement.prototype,'value').set.call(el,'${value}');el.dispatchEvent(new Event('input',{bubbles:true}))})()`)
  }
  await click('确认保存导师预算')
  await check("document.body.innerText.includes('导师预算 · 启用共享预算')")
  const used = calls.length
  await generate('验证最后一笔预算','导师回应',used)
  const after = (await app.api('GET','/api/practice/tutor?budget=1')).json
  assert.equal(after.today.calls,available)
  assert.equal(after.today.tokens-beforeBudget.today.tokens,136)
  assert.equal(after.today.micros-beforeBudget.today.micros,178)
  await click('丢弃结果，修改原需求')
  await click('预览发送内容')
  await check("document.body.innerText.includes('今日导师额度不足')")
  assert.equal(calls.length,used+1)
  console.log('通过预算保存、预留结算、单价估算与超限拒绝')
  browser.close()
}

try { await verify() }
finally {
  model.closeAllConnections()
  model.close()
  for (const child of children) child.kill()
  await sleep(400)
  rmSync(root, { recursive: true, force: true, maxRetries: 3 })
}
