#!/usr/bin/env node
// 一次性浏览器和工作台验证复盘与自选考察点的外发、试做和独立发布，不访问真实模型或个人数据。
import assert from 'node:assert/strict'
import { randomUUID } from 'node:crypto'
import { createServer } from 'node:http'
import { mkdtempSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { sleep, startChrome, startDashbord } from './lib/e2e-harness.mjs'

const root = mkdtempSync(join(tmpdir(), 'practice-topic-'))
const children = []
const calls = []

/** respond 接收回环服务请求和响应，返回模拟面试流式报告或导师出题结果。无效请求直接令验收失败。 */
async function respond(req,res) {
  let raw = ''
  for await (const chunk of req) raw += chunk
  const request = JSON.parse(raw)
  const report = request.messages[0].content.includes('面试评估')
  if (!report) calls.push(request.messages)
  const content = JSON.stringify(report
    ? { scores:{表达:2},weak_tags:['私人标签甲','私人标签乙'],report_md:'私有复盘全文',cards:[] }
    : request.messages[1]?.content === '分片存储'
    ? { items:[{kind:'short',prompt:'如何避免分片倾斜？',key:'重选分片键',hint:'关注访问分布',reason:'均衡热点需要结合请求频率。'}] }
    : { items:[{kind:'short',prompt:'如何保护热点缓存？',key:'请求合并',hint:'考虑并发访问',reason:'相同键的加载只执行一次。'}] })
  if (request.stream) {
    res.writeHead(200,{'Content-Type':'text/event-stream'})
    res.write('data: '+JSON.stringify({choices:[{index:0,delta:{content}}]})+'\n\n')
    res.end('data: [DONE]\n\n')
  } else {
    res.setHeader('content-type','application/json')
    res.end(JSON.stringify({choices:[{finish_reason:'stop',message:{content}}],usage:{prompt_tokens:90,completion_tokens:30}}))
  }
}
const model = createServer(respond)

/** verify 无参数，异步检查真实界面的许可变化和提交结果，授权外内容出现、丢失编辑或未确认入库均抛错。 */
async function verify() {
  await new Promise(resolve => model.listen(0,'127.0.0.1',resolve))
  const app = await startDashbord(resolve(process.argv[2] || 'bin/dashbord'),join(root,'data'),children)
  if (!(await app.api('GET','/api/features')).json.find(f=>f.id==='practice').enabled)
    assert.equal((await app.api('PUT','/api/features/practice',{enabled:true})).status,200)
  const interviews = '/api/practice/interviews'
  const training = '/api/practice/training'
  // 先在没有模型的工作区结束一场面试，复盘没有标签时仍要能手填并试做。
  const manual = (await app.api('POST',interviews,{kind:'design',topic:'自评面试示例'})).json
  const local = await app.api('POST',interviews+'/'+manual.id+'/finish',{})
  assert.equal(local.status,200)
  assert.equal(local.json.interview.weak_tags?.length ?? 0,0)
  assert.equal((await app.api('PUT','/api/ai/settings',{provider:'openai',model:'local-topic',api_key:'local-test',
    base_url:'http://127.0.0.1:'+model.address().port+'/v1'})).status,200)
  const iv = (await app.api('POST',interviews,{kind:'design',topic:'私有系统设计题'})).json
  // 评分也需要独立的一次性授权。先检查工作台准备的发送内容，再绑定同一面试确认，拒绝将预览当成完成结果。
  const finish = interviews+'/'+iv.id+'/finish'
  const preview = await app.api('POST',finish,{})
  const ticket = preview.json.practice_tutor_preview
  assert.equal(ticket.route.model,'local-topic')
  assert.match(ticket.prompt.user,/私有系统设计题/)
  assert.equal(calls.length,0)
  const done = await app.api('POST',finish,{}, {'X-Practice-Ticket':ticket.id})
  assert.equal(done.json.interview?.weak_tags?.length,2,JSON.stringify(done.json))
  const initial = (await app.api('GET',training)).json.catalog.length
  const browser = await startChrome(process.env.CHROME || 'google-chrome-stable',root,children)
  const width = process.argv.includes('--desktop') ? 1366 : 390
  const tab = await browser.tab(app.base+'/#practice/interview',{width,height:844,wait:1400})
  /** check 接收页面表达式，等待条件成立，无返回值，失败时附带当前页面文字。 */
  async function check(expr) {
    assert.equal(await tab.until(expr,7000),true,expr+' '+await tab.eval('document.body.innerText.slice(-1000)'))
  }
  /** click 接收按钮名，异步点击可用按钮，无返回值。超时由 check 报错。 */
  async function click(text) {
    await check(`[...document.querySelectorAll('button')].some(b=>{if(!b.getClientRects().length||b.disabled||b.innerText.trim()!==${JSON.stringify(text)})return false;b.click();return true})`)
    await sleep(150)
  }
  /** fill 接收输入选择器和新文本，模拟真实编辑。找不到控件时中止，无返回值。 */
  async function fill(selector,value) {
    await tab.eval(`(()=>{const el=document.querySelector('${selector}');el.focus();el.select()})()`)
    await tab.type(value)
  }
  await check("[...document.querySelectorAll('button')].some(b=>{if(!b.innerText.includes('自评面试示例'))return false;b.click();return true})")
  await click('从薄弱项出题')
  await check("!!document.querySelector('[aria-label=选择复盘薄弱项]')")
  await tab.eval("(()=>{const s=document.querySelector('[aria-label=选择复盘薄弱项]');s.value='-1';s.dispatchEvent(new Event('change',{bubbles:true}))})()")
  await fill('[aria-label=考察点与约束]','手填缓存边界')
  await click('准备出题')
  await click('手写一道数据变式')
  for(const [field,text] of Object.entries({prompt:'如何处理空缓存？',key:'先加载',hint:'首次访问',reason:'初始值不存在'}))
    await fill('[name='+field+']',text)
  await click('仅在本页试做')
  await check("document.body.innerText.includes('如何处理空缓存？')")
  await click('关闭变式编辑')
  assert.equal(calls.length,0)
  await check("[...document.querySelectorAll('button')].some(b=>{if(!b.innerText.includes('私有系统设计题'))return false;b.click();return true})")
  // 切换面试是异步操作。等待新报告出现，避免点到上场面试中同名的出题入口。
  await check("document.body.innerText.includes('私有复盘全文')")
  await click('从薄弱项出题')
  await check("document.querySelector('[aria-label=考察点与约束]')?.disabled===true")
  await tab.eval("(()=>{const s=document.querySelector('[aria-label=选择复盘薄弱项]');s.value='2';s.dispatchEvent(new Event('change',{bubbles:true}))})()")
  await check("document.querySelector('[aria-label=考察点与约束]').value==='私人标签乙'")
  await fill('[aria-label=考察点与约束]','热点缓存')
  await click('准备出题')
  await click('导师出变式题')
  await click('预览出题内容')
  await check("document.body.innerText.includes('同意仅本次发给 local-topic')")
  assert.equal(calls.length,0)
  await tab.eval("[...document.querySelectorAll('label')].find(l=>l.innerText.includes('同意仅本次')).querySelector('input').click()")
  await click('确认发送出题')
  await check("document.body.innerText.includes('如何保护热点缓存？')")
  assert.equal(calls.length,1)
  assert.equal(calls[0][1].content,'热点缓存')
  assert.doesNotMatch(JSON.stringify(calls),/私人标签|私有系统|私有复盘|面试/)
  assert.ok(!JSON.stringify(calls).includes(iv.id))
  await fill('[aria-label=我的回答]','临时试答')
  await click('核对试答')
  await click('编辑并核对发布')
  const publish = "document.querySelector('button[value=publish]')"
  await check(publish+'.disabled')
  await tab.eval("document.querySelector('[name=publishConsent]').click()")
  await check('!'+publish+'.disabled')
  await fill('[name=hint]','关注同一键')
  await check(publish+'.disabled')
  assert.equal((await app.api('GET',training)).json.catalog.length,initial)
  await tab.eval("document.querySelector('[name=publishConsent]').click()")
  await click('确认发布变式')
  await check("document.body.innerText.includes('已发布 1 道独立变式')")
  const bank = (await app.api('GET',training)).json
  assert.equal(bank.catalog.length,initial+1)
  assert.deepEqual(bank.catalog.find(q=>q.variation?.detached).variation,{detached:true,step:'数据',difficulty:'进阶',minutes:5})
  assert.doesNotMatch(JSON.stringify(bank),/私人标签|私有系统|私有复盘|临时试答|interview_weak/)
  assert.ok(!JSON.stringify(bank).includes(iv.id))
  await tab.eval("location.hash='#practice/training'")
  await click('自定考察点出题')
  await fill('[aria-label=考察点与约束]','取消传播')
  await click('准备出题')
  await click('手写一道数据变式')
  for(const [field,text] of Object.entries({prompt:'怎样释放计时器？',key:'调用取消函数',hint:'查看上下文',reason:'释放关联的计时资源'}))
    await fill('[name='+field+']',text)
  await click('仅在本页试做')
  await click('编辑并核对发布')
  await tab.eval("document.querySelector('[name=publishConsent]').click()")
  await click('确认发布变式')
  await check("document.body.innerText.includes('变式已发布')")
  await click('关闭变式编辑')
  await check("document.body.innerText.includes('开始训练 · 1 题')")
  await tab.eval("(()=>{const s=document.querySelector('option[value=independent]').parentElement;s.value='independent';s.dispatchEvent(new Event('change',{bubbles:true}))})()")
  await click('仅选独立命题 2 题')
  await check("document.body.innerText.includes('开始训练 · 2 题')")
  assert.equal(calls.length,1)
  assert.equal((await app.api('GET',training)).json.catalog.length,initial+2)
  // 给步骤配置不可外发的出处和同名相邻项。只允许选中本人确认的单一步骤，自动排除已跳过的节点。
  const id = randomUUID(), step = randomUUID()
  const goal = {title:'私人目标标题',subject:'架构',criteria:'私人验收条件',minutes:45,status:'active',nodes:[
    {id:randomUUID(),title:'跳过的步骤',minutes:5,skip_reason:'已熟悉'},
    {id:randomUUID(),title:'阅读存储',concept:'相邻知识',minutes:15},
    {id:step,title:'阅读存储',concept:'路由分布',minutes:15,source:'私人仓库地址'},
  ]}
  assert.equal((await app.api('POST','/api/practice/goals',{id,operation:id,goal})).status,200)
  await tab.eval("location.hash='#practice/goals'")
  await click('从路线步骤出题')
  const selectStep = "document.querySelector('[aria-label=选择出题步骤]')"
  assert.equal(await tab.eval(selectStep+'.options.length'),3)
  await tab.eval("(()=>{const s="+selectStep+";s.value='2';s.dispatchEvent(new Event('change',{bubbles:true}))})()")
  await check("document.querySelector('[aria-label=考察点与约束]').value==='阅读存储 · 路由分布'")
  await fill('[aria-label=考察点与约束]','分片存储')
  await click('准备出题')
  await click('导师出变式题')
  await click('预览出题内容')
  await check("document.body.innerText.includes('同意仅本次发给 local-topic')")
  await tab.eval("[...document.querySelectorAll('label')].find(l=>l.innerText.includes('同意仅本次')).querySelector('input').click()")
  await click('确认发送出题')
  await check("document.body.innerText.includes('如何避免分片倾斜？')")
  assert.equal(calls.length,2)
  assert.equal(calls[1][1].content,'分片存储')
  assert.doesNotMatch(JSON.stringify(calls[1]),/私人|相邻知识|阅读存储|路由分布|跳过的步骤/)
  await click('编辑并核对发布')
  await tab.eval("document.querySelector('[name=publishConsent]').click()")
  await click('确认发布变式')
  await check("document.body.innerText.includes('已发布 1 道独立变式')")
  const bank3 = (await app.api('GET',training)).json
  assert.equal(bank3.catalog.length,initial+3)
  for(const hidden of [step,id,'goal_node','goal_step','私人','路由分布'])
    assert.ok(!JSON.stringify(bank3.catalog).includes(hidden))
  browser.close()
  console.log('通过复盘单选、删改外发、逐题授权失效、独立组卷与目标步骤授权出题',width)
}
try { await verify() }
finally {
  model.close()
  for(const child of children) child.kill()
  await sleep(450)
  rmSync(root,{recursive:true,force:true})
}
