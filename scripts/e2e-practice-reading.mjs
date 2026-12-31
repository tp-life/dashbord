#!/usr/bin/env node
// 使用临时学习库和浏览器验证授权选段、断网停点、冲突核对与清理，不读真实资料文件。
import { createServer } from 'node:http'
import { randomUUID } from 'node:crypto'
import assert from 'node:assert/strict'
import { mkdtempSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { sleep, startChrome, startDashbord } from './lib/e2e-harness.mjs'

const root = mkdtempSync(join(tmpdir(), 'practice-reading-'))
const children = []
const prompts = []
/** respond 接收回环服务的请求和响应流，只记录一次性工作区发给替身的实际提示。错误请求令验收失败，不访问外部模型。 */
async function respond(req,res) {
  let raw = ''
  for await (const chunk of req) raw += chunk
  prompts.push(JSON.parse(raw).messages)
  const reply = process.argv.includes('--quiz') ? { items:[{ kind:'single',prompt:'一条无缓冲通道需要谁接收？',options:['另一协程','没有接收者'],key:'A',reason:'需要收发配对。',hint:'画出收发顺序。' }] } : { answer:'试画一条通道的状态变化。', basis:'原文定位段', inference:'还需核对边界', next:'用空通道举例' }
  res.setHeader('content-type','application/json')
  res.end(JSON.stringify({ choices:[{finish_reason:'stop',message:{content:JSON.stringify(reply)}}],usage:{prompt_tokens:100,completion_tokens:30} }))
}
const model = createServer(respond)
const binary = resolve(process.argv[2] || 'bin/dashbord')

/** verify 无参数，异步核对阅读器在停服前后的行为。任一接口、状态、隐私或回执不符时终止测试并报告当前页面。 */
async function verify() {
  let app = await startDashbord(binary, join(root,'data'),children)
  const browser = await startChrome(process.env.CHROME || 'google-chrome-stable',root,children)
  const feature = (await app.api('GET','/api/features')).json.find(f => f.id === 'practice')
  if (!feature.enabled) assert.equal((await app.api('PUT','/api/features/practice',{ enabled:true })).status,200)
  const path = '/api/practice/materials'
  const id = randomUUID()
  const value = { title:'本机手册',subject:'Go',source:{ format:'markdown',edition:'初版' },progress:{ state:'new' } }
  const byGoal = process.argv.includes('--goal')
  const goal = randomUUID(), node = randomUUID(), other = randomUUID(), extra = randomUUID()
  if (byGoal) {
    // 故意使一本书归两个目标，另一本只属当前目标。无关书目不得出现在按目标选择器中。
    for (const key of [goal,other]) {
      assert.equal((await app.api('POST','/api/practice/goals',{ id:key,operation:key,goal:{
        title:key===goal?'选段路线':'共享路线',subject:'Go',status:'active',minutes:45,criteria:'理解并发',
        nodes:[{id:key===goal?node:randomUUID(),title:'阅读第一章',minutes:10}]
      } })).status,200)
    }
    value.links = [{goal,node},{goal:other,node:''}]
    const unrelated = randomUUID()
    for (const key of [extra,unrelated]) {
      assert.equal((await app.api('POST',path,{ id:key,material:key,
        value:{ ...value,title:key===extra?'附加材料':'无关手册',links:[{goal:key===extra?goal:other,node:''}] }
      })).status,200)
    }
  }
  const notes = process.argv.includes('--note')
  const switching = process.argv.includes('--route')
  const tutor = process.argv.includes('--tutor')
  const quiz = process.argv.includes('--quiz')
  const focus = quiz || tutor || switching || notes || process.argv.includes('--focus')
  if (notes && !(await app.api('GET','/api/features')).json.find(f => f.id === 'notes').enabled) {
    assert.equal((await app.api('PUT','/api/features/notes',{enabled:true})).status,200)
  }
  const dayPath = '/api/practice/study-day'
  if (focus) {
    // 目标和步骤均取真实服务分配的任务。资料标题不含目标名称，匹配必须依赖目标和步骤编号。
    const goal = randomUUID(), node = randomUUID()
    assert.equal((await app.api('POST','/api/practice/goals',{ id:goal,operation:goal,goal:{
      title:'阅读路线',subject:'Go',status:'active',minutes:45,criteria:'理解并发',nodes:[{id:node,title:'第一步',minutes:10}]
    } })).status,200)
    const snapshot = (await app.api('GET',dayPath+'?device_zone=Asia%2FShanghai&budget=45')).json
    const route = snapshot.proposal.plan.items.find(item => item.kind==='route' && item.ref===node)
    assert.ok(route)
    const items = [route]
    if (switching) items.push({ id:'',kind:'manual',ref:randomUUID(),title:'回忆自测',minutes:5,reason:'核对切换',locked:false })
    assert.equal((await app.api('POST',dayPath,{ id:randomUUID(),day:snapshot.agenda.day,
      plan:{budget:45,reason:'专注阅读',items,allow_over:false} })).status,200)
    value.links = [{goal,node}]
  }
  assert.equal((await app.api('POST',path,{ id,material:id,value })).status,200)
  // 仅记录测试资料接口的 JSON 请求。校验文本没有通过保存进度或制卡过程提交到工作台。
  const before = `window.readingBodies=[];const originalFetch=window.fetch;window.fetch=function(input,options){
    if(String(input).includes('/practice/') && options?.body) window.readingBodies.push(options.body)
    return originalFetch.call(this,input,options)
  }`
  const desktop = process.argv.includes('--desktop')
  const t = await browser.tab(app.base + '/#practice/today',{ width:desktop ? 1366 : 390,height:844,wait:1400,before })
  /** check 接收布尔表达式，等待浏览器渲染，失败附上可见文本。 */
  async function check(expr) {
    assert.equal(await t.until(expr,7000),true,expr+' '+await t.eval('document.body.innerText.slice(-1100)'))
  }
  /** click 接收可见按钮名称，异步点击一次，超时由 check 报告。 */
  async function click(label) {
    await check(`[...document.querySelectorAll('button')].some(b=>{if(!b.getClientRects().length||b.disabled||![b.ariaLabel,b.innerText.trim()].includes(${JSON.stringify(label)}))return false;b.click();return true})`)
    await sleep(210)
  }
  /** fill 接收无障碍名称和新文字，异步替换对应输入，找不到控件时报错。 */
  async function fill(label,text) {
    const el = 'document.querySelector('+JSON.stringify('[aria-label="'+label+'"]')+')'
    await check('!!'+el)
    await t.eval(el+'.focus();'+el+'.select()')
    await t.type(text)
  }
  /** expand 接收摘要文字开头，展开指定区域，未出现则失败。 */
  async function expand(label) {
    await check(`[...document.querySelectorAll('summary')].some(s=>{if(!s.textContent.startsWith(${JSON.stringify(label)}))return false;s.parentElement.open=true;return true})`)
  }
  const password = randomUUID()
  await check('!!navigator.serviceWorker.controller')
  await expand('离线启动')
  await fill('设置离线口令', password)
  await fill('确认离线口令', password)
  await click('开启离线启动')
  await check("document.body.innerText.includes('已准备好')")
  if (byGoal) {
    const books = "Object.keys(localStorage).filter(k=>k.startsWith('practice.reading.v1.'))"
    /** choose 接收控件名称字符串和选项值字符串，异步更新当前下拉框。缺失选项或页面未加载由验证断言报告。 */
    async function choose(name,option) {
      await t.eval(`{const field=document.querySelector('[aria-label="${name}"]');field.value='${option}';field.dispatchEvent(new Event('change',{bubbles:true}))}`)
    }
    /** toggle 接收复选框的无障碍名称字符串，异步点击一次。不存在或禁用时报错。 */
    async function toggle(label) {
      await check(`!!document.querySelector('[aria-label="${label}"]:enabled')`)
      await t.eval(`document.querySelector('[aria-label="${label}"]').click()`)
    }
    await t.eval("location.hash='#practice/goals'")
    await expand('离线路线')
    await choose('选择离线目标',goal)
    await click('下载路线')
    await click('按目标准备资料')
    await check("document.body.innerText.includes('2 份关联资料') && !document.querySelector('[aria-label=\"选择资料 · 无关手册\"]')")
    await toggle('选择资料 · 本机手册')
    await fill('资料正文 · 本机手册','未授权开头\n原文绝密样本\n原文定位段\n未授权结尾')
    await fill('起始行 · 本机手册','2')
    await fill('结束行 · 本机手册','3')
    await toggle('选择资料 · 附加材料')
    await fill('资料正文 · 附加材料','附加私有段落'+'甲'.repeat(18000))
    await choose('目标资料总上限','128')
    await click('预览下载 · 2 份')
    await check("document.body.innerText.includes('超过资料总上限') && "+books+".length===0")
    await choose('目标资料总上限','512')
    await check("[...document.querySelectorAll('button')].some(b=>b.innerText==='加密保存所选资料'&&b.disabled)")
    await toggle('授权本机保存所选资料')
    // 在确认前让另一个设备换版。即使推送还没到达，最终复核也必须阻止旧版本写入。
    const old = (await app.api('GET',path)).json.items.find(item => item.material===extra)
    assert.equal((await app.api('POST',path,{id:randomUUID(),material:extra,parents:old.heads,
      value:{...old.value,source:{...old.value.source,edition:'第二版'}}})).status,200)
    await t.eval("[...document.querySelectorAll('button')].find(b=>b.innerText==='加密保存所选资料')?.click()")
    await check("document.body.innerText.includes('第二版') && "+books+".length===0")
    await toggle('选择资料 · 附加材料')
    await toggle('选择资料 · 附加材料')
    await fill('资料正文 · 附加材料','附加私有段落')
    await click('预览下载 · 2 份')
    await toggle('授权本机保存所选资料')
    // 第二份写入失败时，前一份不能残留。模拟失败只限本测试页的阅读缓存，随后恢复浏览器原始接口。
    await t.eval(`{const original=Storage.prototype.setItem;let count=0;Storage.prototype.setItem=function(key,value){
      if(key.startsWith('practice.reading.v1.')&&++count===2){Storage.prototype.setItem=original;throw new Error('模拟站点空间不足')}
      return original.call(this,key,value)
    }}`)
    await click('加密保存所选资料')
    await check("document.body.innerText.includes('本次更改已撤销') && "+books+".length===0")
    await click('预览下载 · 2 份')
    await toggle('授权本机保存所选资料')
    await click('加密保存所选资料')
    await check("document.body.innerText.includes('已保存 2 份离线选段') && "+books+".length===2")
    await check("!JSON.stringify([window.readingBodies,localStorage]).match(/原文绝密样本|附加私有段落|未授权开头/)")
    await click('关闭资料准备')
    await choose('选择离线目标',other)
    await click('下载路线')
    await check("document.body.innerText.includes('离线路线 · 2 份')")
    await t.offline(true)
    const stopped = new Promise(resolve => children[0].once('exit',resolve))
    children[0].kill()
    await stopped
    await t.reload(900)
    await check("document.body.innerText.includes('解锁本机副本') && !document.body.innerText.includes('本机手册')")
    await fill('离线口令',password)
    await click('解锁学习内容')
    await click('阅读路线资料')
    await check("document.body.innerText.includes('路线资料 · 共享路线') && document.body.innerText.includes('本机手册') && !document.body.innerText.includes('附加材料')")
    await click('阅读本机选段')
    await check("document.body.innerText.includes('原文绝密样本') && !document.body.innerText.includes('未授权')")
    await click('选中第 3 行')
    await click('保存阅读位置')
    await click('关闭阅读')
    await t.eval('window.confirm=msg=>{window.warning=msg;return true}')
    await click('清理本机选段')
    await check("window.warning.includes('2 个目标共用') && window.warning.includes('1 条待交') && document.body.innerText.includes('选段已清理')")
    await click('查看全部离线资料')
    await check("document.body.innerText.includes('附加材料')")
    app = await startDashbord(binary,join(root,'data'),children,{},Number(new URL(app.base).port))
    await t.offline(false)
    await check("document.body.innerText.includes('原工作区已核对') && "+books+".length===1")
    const result = (await app.api('GET',path)).json
    assert.equal(result.items.find(item=>item.material===id).value.progress.resume,'输入第 3 行')
    assert.doesNotMatch(JSON.stringify(result),/原文绝密样本|未授权开头|附加私有段落/)
    console.log('通过按目标选段、限额、换版、回退、加密重开、共享清理和停点补交')
    browser.close()
    return
  }
  await t.eval("location.hash='#practice/materials'")
  await click('准备离线阅读')
  await fill('离线阅读文本','未授权开头\n原文绝密样本\n原文定位段\n未授权结尾')
  await fill('起始行','2')
  await fill('结束行','3')
  await check("[...document.querySelectorAll('button')].some(b=>b.innerText==='加密保存选段'&&b.disabled)")
  await t.eval("document.querySelector('[aria-label=允许本机保存选段]').click()")
  await click('加密保存选段')
  if (quiz) {
    // 在资料库验证无模型制题。手写试答与编辑均应留在页面内，关闭时不能写入题库或带出选段。
    await click('离线阅读')
    await click('从选段出题')
    await click('准备出题')
    await click('手写一道数据变式')
    for (const [name,text] of Object.entries({prompt:'手写临时问题',key:'本人答案',hint:'本人提示',reason:'核对手册'})) {
      await t.eval(`document.querySelector('form [name="${name}"]').focus()`)
      await t.type(text)
    }
    // 模拟提示输入框回车触发的默认提交，只有确认发布按钮才允许写入题库。
    await t.eval("document.querySelector('form [name=hint]').form.requestSubmit()")
    await fill('我的回答','试做记录')
    await click('核对试答')
    await check("document.body.innerText.includes('本人答案')")
    await click('编辑并核对发布')
    await check("document.querySelector('form [name=prompt]').value==='手写临时问题'")
    await click('仅在本页试做')
    await check("document.querySelector('[aria-label=我的回答]')?.value===''")
    assert.ok(!(await app.api('GET','/api/practice/training')).json.catalog.some(q=>q.prompt==='手写临时问题'))
    await click('关闭变式编辑')
    await click('关闭阅读')
    await check("!JSON.stringify(window.readingBodies).match(/手写临时问题|原文绝密样本|试做记录/)")
    assert.equal(prompts.length,0)
  }
  if (focus) {
    await t.eval("location.hash='#practice/today'")
    await click('开始学习')
    await click('阅读资料')
    await check("document.querySelector('[aria-label=专注阅读]')?.innerText.includes('本步骤')")
    /** openText 无参数，从本次专注中的书目展开唯一副本。异步等待加载，不可见时报告页面状态。 */
    async function openText() {
      await check(`[...document.querySelectorAll('[aria-label=专注阅读] button')].some(b=>{
        if(!b.innerText.includes('本机手册'))return false;b.click();return true
      })`)
      await check("document.body.innerText.includes('原文绝密样本') && !document.body.innerText.includes('未授权开头')")
    }
    await openText()
    await click('选中第 3 行')
    await click('沉浸学习')
    await check("document.querySelector('[aria-label=专注学习]').matches(':popover-open') && document.querySelector('[aria-label=专注学习]').scrollWidth<=innerWidth")
    // 阅读排版只影响当前选段。桌面拖宽资料栏不会丢失旁边的笔记，手机使用纵向排列。
    await expand('本次阅读排版')
    await t.eval(`(()=>{const size=document.querySelector('[aria-label=阅读字号]');Object.getOwnPropertyDescriptor(HTMLInputElement.prototype,'value').set.call(size,22);size.dispatchEvent(new Event('input',{bubbles:true}))})()`)
    await check("getComputedStyle(document.querySelector('[aria-label=离线正文]')).fontSize==='22px'")
    if (desktop) {
      await check("document.querySelector('[aria-label=资料面板宽度]').getClientRects().length>0")
      await check("document.querySelector('[aria-label=专注阅读]').getBoundingClientRect().right <= document.querySelector('textarea[placeholder*=读到]').getBoundingClientRect().left")
    }
    await click('遮住原文自测')
    await check("!document.body.innerText.includes('原文绝密样本') && document.body.innerText.includes('试着用自己的话')")
    await click('显示原文')
    await click('收起笔记')
    await click('标疑到停点笔记')
    const note = "document.querySelector('textarea[placeholder*=读到]')"
    await check(note+".value.includes('【待核对】本机手册 · 第 3 行') && "+note+"===document.activeElement")
    await t.type('要核对边界')
    if (quiz) {
      // 浏览器先在内存中构建临时题，预览和试答都不能改变正式题数。回环模型接收到的内容应严格限制在第三行。
      const training = '/api/practice/training'
      const initial = (await app.api('GET', training)).json.catalog.length
      await new Promise(resolve=>model.listen(0,'127.0.0.1',resolve))
      assert.equal((await app.api('PUT','/api/ai/settings',{provider:'openai',model:'local-focus',api_key:'local-test',
        base_url:'http://127.0.0.1:'+model.address().port+'/v1'})).status,200)
      await click('从选段出题')
      await click('准备出题')
      await check(`[...document.querySelectorAll('select')].some(s=>{
        if(![...s.options].some(o=>o.value==='single'))return false
        s.value='single';s.dispatchEvent(new Event('change',{bubbles:true}));return true
      })`)
      await click('导师出变式题')
      await check("document.querySelector('[aria-label=本次出题材料]')?.value==='原文定位段'")
      await click('预览出题内容')
      await check("document.body.innerText.includes('同意仅本次发给 local-focus')")
      assert.equal(prompts.length,0)
      const preview = await t.eval("window.readingBodies.map(v=>JSON.parse(v)).find(v=>v.input?.source?.kind==='reading')")
      assert.equal((await app.api('POST','/api/practice/tutor',preview,{'X-Practice-Scope':'wrong'})).status,403)
      await t.eval("[...document.querySelectorAll('label')].find(l=>l.innerText.includes('同意仅本次发给')).querySelector('input').click()")
      await click('确认发送出题')
      await check("document.body.innerText.includes('一条无缓冲通道需要谁接收？')")
      assert.equal(prompts.length,1)
      assert.match(prompts[0][1].content,/原文定位段/)
      assert.doesNotMatch(JSON.stringify(prompts),/原文绝密样本|本机手册|要核对边界|未授权/)
      assert.ok(!JSON.stringify(prompts).includes(id))
      await t.eval("[...document.querySelectorAll('label')].find(l=>l.innerText.includes('另一协程')).querySelector('input').click()")
      await click('核对试答')
      await check("document.body.innerText.includes('需要收发配对。')")
      await click('编辑并核对发布')
      await check("document.querySelector('[aria-label=专注学习]').scrollWidth<=innerWidth")
      assert.equal((await app.api('GET',training)).json.catalog.length, initial)
      await click('确认发布变式')
      await check("document.body.innerText.includes('已发布 1 题') && "+note+".value.includes('要核对边界')")
      const board = (await app.api('GET',training)).json
      assert.equal(board.catalog.length,initial+1)
      const q = board.catalog.find(v=>v.variation?.origin===id)
      assert.deepEqual(q.variation.reading,{from:3,to:3})
      assert.equal(board.reading_refs[q.id].status,'current')
      assert.ok(!board.incomplete && !q.key && !JSON.stringify(board).includes('原文定位段'))
      await click('关闭变式编辑')
      await click('退出沉浸')
      await t.eval("location.hash='#practice/training'")
      await check(`[...document.querySelectorAll('select')].some(s=>{
        if(![...s.options].some(o=>o.value==='${id}'))return false
        s.value='${id}';s.dispatchEvent(new Event('change',{bubbles:true}));return true
      })`)
      await click('仅选本资料 1 题')
      await click('开始训练 · 1 题')
      await check("document.body.innerText.includes('另一协程') && !document.body.innerText.includes('需要收发配对。')")
      console.log('通过阅读选段授权、临时试做、确认发布和按资料组卷')
      browser.close()
      return
    }
    if (tutor) {
      // 未配置时应保留原问题，配置本机模型后只重试本地预览，不应调用服务商。
      const section = "document.querySelector('[aria-label=专注导师]')"
      const agree = "document.querySelector('[aria-label=同意本次专注提问]')"
      const question = "document.querySelector('[aria-label=专注提问]')"
      // 延长窄屏阅读区模拟长文，打开后导师入口应滚入可见范围，无需用户翻到底部找输入位置。
      if (!desktop) await t.eval("document.querySelector('[aria-label=专注阅读]').style.minHeight='150vh'")
      await click('请教导师')
      await check(section+".getBoundingClientRect().top<innerHeight && "+section+".getBoundingClientRect().bottom>0")
      await fill('专注提问','能否给一个提示')
      await click('预览提问内容')
      await check(section+".innerText.includes('可以继续手动学习') && "+question+".value==='能否给一个提示'")
      await new Promise(resolve=>model.listen(0,'127.0.0.1',resolve))
      assert.equal((await app.api('PUT','/api/ai/settings',{provider:'openai',model:'local-focus',api_key:'local-test',
        base_url:'http://127.0.0.1:'+model.address().port+'/v1'})).status,200)
      await click('预览提问内容')
      await check(agree+" && !"+agree+".checked && !"+section+".innerText.includes('要核对边界') && !"+section+".innerText.includes('本机手册')")
      assert.equal(prompts.length,0)
      await click('返回修改')
      // 单独同意当前目标只展开三项摘要。预览后返回草稿并撤回，本轮模型不得收到摘要。
      const summary = "document.querySelector('[aria-label=附上当前目标摘要]')"
      await check(summary+" && !"+summary+".checked")
      await t.eval(summary+'.click()')
      await click('预览提问内容')
      await check(agree+" && "+section+".innerText.includes('理解并发') && !"+section+".innerText.includes('第一步')")
      await click('返回修改')
      await t.eval(summary+'.click()')
      await click('收起导师')
      await click('摘录选中行')
      await click('仅带入导师草稿')
      await check(question+".value==='能否给一个提示' && "+section+".innerText.includes('原文定位段') && !"+note+".value.includes('原文定位段')")
      assert.doesNotMatch(await t.eval('JSON.stringify(window.readingBodies)'),/原文定位段|原文绝密样本/)
      await t.eval(note+".setSelectionRange("+note+".value.indexOf('要核对边界'),"+note+".value.length)")
      await click('引用停点选中文字')
      await click('预览提问内容')
      await check(agree+" && !"+agree+".checked && "+section+".innerText.includes('要核对边界') && "+section+".innerText.includes('原文定位段') && "+section+".innerText.includes('local-focus')")
      const prepared = await t.eval("window.readingBodies.map(v=>JSON.parse(v)).filter(v=>v.input?.focus).at(-1)")
      assert.equal((await app.api('POST','/api/practice/tutor',prepared,{'X-Practice-Scope':'wrong'})).status,403)
      assert.equal(prompts.length,0)
      await t.eval(agree+'.click()')
      await click('确认发送一次')
      await check(section+".innerText.includes('试画一条通道的状态变化') && document.querySelector('[aria-label=专注学习]').scrollWidth<=innerWidth")
      assert.equal(prompts.length,1)
      assert.match(prompts[0][1].content,/原文定位段/)
      assert.match(prompts[0][1].content,/要核对边界/)
      assert.doesNotMatch(JSON.stringify(prompts),/本机手册|原文绝密样本|第一步|阅读路线|理解并发|未授权|待核对】/)
      await click('追问或更正')
      await fill('专注提问','再给个反例')
      await click('预览提问内容')
      await check(agree+" && !"+agree+".checked && "+section+".innerText.includes('上轮对话摘录')")
      await t.eval(agree+'.click()')
      await click('确认发送一次')
      await click('将回答加入停点')
      await check(note+".value.includes('【导师回答 · 待核对】') && !"+note+".value.includes('原文定位段') && !"+note+".value.includes('再给个反例')")
      assert.equal(prompts.length,2)
      await click('结束并清除辅导')
      await click('请教导师')
      await check(question+".value==='' && !"+section+".innerText.includes('原文定位段')")
      // 只缩短下一次预览返回给浏览器的显示期限，服务端仍按真实期限裁决。前端到期应撤销旧票据并保留问题。
      if (desktop) {
        await t.eval(`(()=>{const prior=window.fetch; window.fetch=async function once(input,options){
          const response=await prior.call(this,input,options)
          if(!String(input).includes('/practice/tutor')||!options?.body||JSON.parse(options.body).action!=='preview')return response
          window.fetch=prior
          const value=await response.json()
          value.expires=Math.floor(Date.now()/1000)+2
          return new Response(JSON.stringify(value),{headers:{'Content-Type':'application/json'}})
        }})()`)
        await fill('专注提问','过期保留')
        await click('预览提问内容')
        await check("!!"+agree)
        await check(section+".innerText.includes('预览已过期') && "+question+".value==='过期保留'")
        assert.equal(prompts.length,2)
      }
      await fill('专注提问','断线后不得自动提交')
      await click('预览提问内容')
      await check("!!"+agree)
      await t.offline(true)
      await check("!"+agree+" && "+question+".value==='断线后不得自动提交'")
      await t.offline(false)
      await sleep(700)
      assert.equal(prompts.length,2)
      assert.doesNotMatch(await t.eval('JSON.stringify(localStorage)'),/原文定位段|原文绝密样本|断线后不得自动提交/)
      console.log('通过导师缺失降级、草稿隔离、两次授权、引用范围、追问、保存回答及断网撤销')
      browser.close()
      return
    }
    if (switching) {
      // 预选不能提前建会话。切换时原停点先确认，回退复用同一会话，不能继承另一个任务的笔记或计时。
      await click('任务路线 · 1/2')
      const rail = "document.querySelector('[aria-label=专注任务路线]')"
      const article = "document.querySelector('[aria-label=专注阅读]')"
      if (desktop) {
        // 同一棵阅读器与笔记树在改宽和还原后都需要保留原行号与草稿。
        await check(rail+".getBoundingClientRect().right<="+article+".getBoundingClientRect().left && "+article+".getBoundingClientRect().right<="+note+".getBoundingClientRect().left")
        await t.eval(`(()=>{const size=document.querySelector('[aria-label=路线面板宽度]');Object.getOwnPropertyDescriptor(HTMLInputElement.prototype,'value').set.call(size,304);size.dispatchEvent(new Event('input',{bubbles:true}))})()`)
        await check(rail+".offsetWidth===304 && "+note+".value.includes('要核对边界')")
        await click('恢复路线宽度')
        await check(rail+".offsetWidth===232")
      } else {
        await check(rail+".getBoundingClientRect().bottom<="+article+".getBoundingClientRect().top && document.querySelector('[aria-label=专注学习]').scrollWidth<=innerWidth")
      }
      // 编辑时方向键只移动光标。回到专注区以后，第一次按键只能预选，取消不应退出沉浸。
      await t.eval(note+'.focus()')
      await t.key('ArrowRight')
      await check("!document.body.innerText.includes('切换到「回忆自测」')")
      await t.eval("document.querySelector('[aria-label=专注学习]').focus()")
      await t.key('ArrowRight')
      await check("document.body.innerText.includes('切换到「回忆自测」') && document.activeElement.innerText==='取消切换'")
      await t.key('Escape')
      await check("!document.body.innerText.includes('切换到「回忆自测」') && document.querySelector('[aria-label=专注学习]').matches(':popover-open')")
      await check("document.activeElement.innerText.includes('收起路线')")
      await t.key('ArrowRight')
      await check("document.body.innerText.includes('切换到「回忆自测」')")
      await click('取消切换')
      assert.equal((await app.api('GET',dayPath)).json.agenda.sessions.length,1)
      await click('下一步')
      await click('保存停点并切换')
      await check("document.body.innerText.includes('任务路线 · 2/2') && document.querySelector('[aria-label=专注学习]').matches(':popover-open') && "+note+".value===''")
      await t.eval(note+'.focus()')
      await t.type('第二步独立想法')
      await click('上一步')
      await click('保存停点并切换')
      await check(note+".value.includes('要核对边界') && !"+note+".value.includes('第二步独立想法')")
      const agenda = (await app.api('GET',dayPath)).json.agenda
      assert.equal(agenda.sessions.length,2)
      assert.equal(agenda.sessions.filter(item=>item.done).length,0)
      assert.equal(agenda.sessions.find(item=>item.task.title==='回忆自测').note,'第二步独立想法')
      // 模拟另一设备已完成下一步。选中的目标已失效时，原停点必须保持可见且不再启动计时。
      await click('下一步')
      const second = agenda.sessions.find(item=>item.task.title==='回忆自测')
      assert.equal((await app.api('POST',dayPath,{id:randomUUID(),day:agenda.day,point:{session:second.id,done:true,spans:[]}})).status,200)
      await click('保存停点并切换')
      await check("document.body.innerText.includes('目标已完成或计划已变化') && "+note+".value.includes('要核对边界')")
      assert.equal((await app.api('GET',dayPath)).json.agenda.sessions.length,2)
      console.log('通过路线预选、双向切换、停点隔离、原会话恢复和远端完成后的拦截')
      browser.close()
      return
    }
    if (notes) {
      // 未确认摘录不得出现在请求中，遮住原文应销毁待确认的正文。改动范围必须重新勾选授权。
      await click('选中第 2 行')
      await click('摘录选中行')
      await t.eval("document.querySelector('[aria-label=同意摘录随停点保存和同步]').click()")
      await fill('摘录结束行','3')
      await check("!document.querySelector('[aria-label=同意摘录随停点保存和同步]').checked && document.querySelector('[aria-label=核对摘录]').innerText.includes('第 2 至 3 行')")
      await click('遮住原文自测')
      await check("!document.querySelector('[aria-label=核对摘录]') && !document.body.innerText.includes('原文绝密样本')")
      await click('显示原文')
      await click('选中第 3 行')
      await click('摘录选中行')
      await check("!JSON.stringify(window.readingBodies).includes('原文定位段') && !JSON.stringify(window.readingBodies).includes('原文绝密样本')")
      await t.eval("document.querySelector('[aria-label=同意摘录随停点保存和同步]').click()")
      await click('确认加入停点')
      await check(note+".value.endsWith('原文定位段') && "+note+".value.includes('初版 · 第 3 行') && "+note+".value.includes('要核对边界')")
      const preview = "document.querySelector('[aria-label=核对专注笔记]')"
      await click('另存为笔记')
      await check(preview+".innerText.includes('全部停点')")
      await click('取消另存')
      await t.eval(note+".setSelectionRange("+note+".value.indexOf('【摘录】'),"+note+".value.length)")
      await click('另存为笔记')
      await check(preview+".innerText.includes('仅选中文字') && !"+preview+".innerText.includes('要核对边界')")
      await fill('专注笔记标题','专注选段验收')
      await click('核对停点并预览')
      await check(preview+".innerText.includes('确认新建笔记') && document.querySelector('[aria-label=专注学习]').scrollWidth<=innerWidth")
      const access = (await app.api('GET',dayPath+'?protect=1')).json.access
      const url = dayPath+'/note'
      const headers = { 'X-Practice-Scope': access.scope }
      const prepared = await t.eval("window.readingBodies.map(v=>JSON.parse(v)).find(v=>v.action==='preview' && v.title==='专注选段验收')")
      assert.ok(prepared.text.includes('原文定位段') && !prepared.text.includes('要核对边界'))
      assert.equal((await app.api('POST',url,prepared,{'X-Practice-Scope':'wrong'})).status,403)
      assert.equal((await app.api('POST',url,{...prepared,action:'create'},headers)).status,400)
      const permit = (await app.api('POST',url,prepared,headers)).json.token
      assert.ok(permit)
      assert.equal((await app.api('POST',url,{...prepared,action:'create',token:permit,title:'其他标题'},headers)).status,409)
      assert.equal((await app.api('POST',url,{...prepared,action:'create',token:permit,text:'原文定位段'},headers)).status,409)
      await click('确认新建笔记')
      await check("document.body.innerText.includes('已另存为笔记') && "+note+".value.includes('要核对边界')")
      const request = await t.eval("window.readingBodies.map(v=>JSON.parse(v)).find(v=>v.action==='create' && v.title==='专注选段验收')")
      assert.equal((await app.api('POST',url,request,headers)).status,409)
      assert.doesNotMatch(await t.eval('JSON.stringify(window.readingBodies)'),/原文绝密样本/)
      console.log('通过摘录授权、遮挡与取消、停点选段、身份核对、内容绑定和单次确认')
      if (desktop) {
        // 用真实的笔记公开能力创建第二份内容，再让浏览器丢失成功回执。重连和等待都不应自动重发。
        await t.eval(note+".setSelectionRange(0,5)")
        await click('另存为笔记')
        await click('核对停点并预览')
        await t.eval(`window.writes=0;window.realFetch=window.fetch;window.fetch=async function(input,opts){
          const result=await window.realFetch.call(this,input,opts)
          if (String(input).includes('/study-day/note') && JSON.parse(opts.body).action==='create' && result.ok) {
            window.writes++;throw new Error('模拟笔记回执丢失')
          }
          return result
        }`)
        await click('确认新建笔记')
        await check("document.body.innerText.includes('未收到写入回执')")
        await sleep(1200)
        assert.equal(await t.eval('window.writes'),1)
        await t.eval('window.fetch=window.realFetch')
        await click('我已核对')
        console.log('通过回执不明提示与禁止自动重试')
      }
      await click('保存停点并查看笔记')
      // 移动布局默认打开编辑器，输入框的内容不在可见文本里，统一切换到阅读视图核对渲染结果。
      await check("location.hash.startsWith('#notes/') && document.body.innerText.includes('专注选段验收')")
      await check(`[...document.querySelectorAll('button')].some(b=>{
        if(!b.getClientRects().length || b.innerText.trim()!=='阅读' || !b.parentElement.innerText.includes('Markdown'))return false
        b.click();return true
      })`)
      await check("document.body.innerText.includes('原文定位段') && !document.body.innerText.includes('要核对边界')")
      console.log('通过保存退出后回访新建笔记，未带入未选中的停点文字')
      browser.close()
      return
    }
    // 模拟服务端已经写入但浏览器收不到成功响应。原请求必须能从本机恢复，不能换操作号再创建一次。
    await click('从此行制卡')
    await check("document.querySelector('[aria-label=资料卡问题]')?.value.includes('第 3 行') && document.querySelector('[aria-label=资料卡答案]')?.value===''")
    await fill('资料卡答案','手写边界条件')
    const copies = "Object.keys(localStorage).filter(k=>k.startsWith('practice.reading-card.v1.')).length"
    await check(copies+"===1 && !JSON.stringify(localStorage).includes('手写边界条件') && document.querySelector('[aria-label=专注学习]').scrollWidth<=innerWidth")
    await t.eval(`window.dropReceipt=true;window.sendReading=window.fetch;window.fetch=async function(input,options){
      const response=await window.sendReading.call(this,input,options)
      if(window.dropReceipt && String(input).includes('/materials/card') && response.ok) {
        window.dropReceipt=false
        throw new Error('测试丢失回执')
      }
      return response
    }`)
    await click('保存卡片与出处')
    await check("document.body.innerText.includes('回执待确认') && document.querySelector('[aria-label=资料卡答案]').matches(':disabled')")
    await click('保留草稿并收起')
    await click('继续制卡')
    await click('重试原提交')
    await check("document.body.innerText.includes('问答卡与第 3 行的出处已保存') && "+copies+"===0 && "+note+".value.includes('要核对边界')")
    const bodies = await t.eval("window.readingBodies.map(v=>JSON.parse(v)).filter(body=>body.back==='手写边界条件')")
    assert.equal(bodies.length,2)
    assert.deepEqual(bodies[0],bodies[1])
    assert.equal(bodies[0].section,'输入第 3 行')
    assert.equal((await app.api('GET','/api/practice/cards')).json.items.length,1)
    console.log('通过沉浸制卡、回执丢失后原号重试和手写问答隔离')
    await click('收起资料')
    await click('阅读资料')
    await check(`document.querySelector('[aria-label="选中第 3 行"]')?.getAttribute('aria-pressed')==='true'`)
    await click('快捷键 ?')
    await t.eval("document.querySelector('[aria-label=专注学习]').focus()")
    await t.key('Escape')
    await check("document.body.innerText.includes('退出沉浸') && !document.body.innerText.includes('Esc 依次关闭')")
    await t.key('Escape')
    await check("document.body.innerText.includes('沉浸学习') && "+note+".value.includes('要核对边界')")
    await click('保存阅读位置')
    await check("document.body.innerText.includes('上次保存第 3 行') && document.body.innerText.includes('待交 0 条')")
    await click('保存并退出')
    await check("document.body.innerText.includes('要核对边界') && !JSON.stringify(window.readingBodies).includes('原文绝密样本')")
    await check("!Object.keys(localStorage).some(k=>k.startsWith('practice.point.v1.'))")
    console.log('通过步骤关联、沉浸切换、标疑、自测、行号与正文隔离')
    // 服务完全停止后只允许加密副本提供专注阅读，联网验证两条不同的补交通道。
    await t.offline(true)
    const stopped = new Promise(resolve => children[0].once('exit',resolve))
    children[0].kill()
    await stopped
    await t.reload(950)
    await fill('离线口令', password)
    await click('解锁学习内容')
    await click('离线继续学习')
    await click('阅读资料')
    await openText()
    await check(`document.querySelector('[aria-label="选中第 3 行"]')?.getAttribute('aria-pressed')==='true' && ${note}.value.includes('要核对边界')`)
    await click('选中第 2 行')
    await click('保存阅读位置')
    await check("document.body.innerText.includes('待交 1 条')")
    await click('标疑到停点笔记')
    await click('从此行制卡')
    await fill('资料卡答案','离线手写答案')
    await check("document.querySelector('[aria-label=专注制卡]').innerText.includes('已加密保存在本机') && "+copies+"===1 && !JSON.stringify(localStorage).includes('离线手写答案')")
    await click('保存并锁定')
    await check("document.body.innerText.includes('解锁本机副本') && !document.body.innerText.includes('原文绝密样本') && !JSON.stringify(localStorage).includes('要核对边界')")
    await fill('离线口令',password)
    await click('解锁学习内容')
    await click('继续制卡')
    await check("document.querySelector('[aria-label=资料卡答案]').value==='离线手写答案' && document.querySelector('[aria-label=专注制卡]').innerText.includes('正在离线编辑')")
    app = await startDashbord(binary,join(root,'data'),children,{},Number(new URL(app.base).port))
    await t.offline(false)
    await check("document.body.innerText.includes('原工作区已核对') && !Object.keys(localStorage).some(k=>k.startsWith('practice.point.v1.')) && document.body.innerText.includes('待交 0 条')")
    // 恢复联网目录后，阅读管理区默认收起。先展开再核对已确认行号，随后还要核对服务端的实际修订。
    await expand('离线阅读')
    await check("document.body.innerText.includes('停在第 2 行')")
    const [session] = (await app.api('GET',dayPath)).json.agenda.sessions
    assert.ok(session.note.includes('要核对边界') && session.note.includes('本机手册 · 第 2 行') && !session.done)
    const book = (await app.api('GET',path)).json.items[0]
    assert.equal(book.value.progress.resume,'输入第 2 行')
    assert.doesNotMatch(JSON.stringify([session,book]),/原文绝密样本|原文定位段/)
    console.log('通过断网重开、专注续读、双通道补交与锁定')
    // 阅读位置已经生成新版本。离线编辑的问答须在目录刷新后手动核对，恢复联网不能自行入库。
    await check("document.body.innerText.includes('已核对，使用最新资料') && [...document.querySelectorAll('button')].some(b=>b.innerText==='保存卡片与出处'&&b.disabled)")
    assert.equal((await app.api('GET','/api/practice/cards')).json.items.length,1)
    // 桌面同时用另一个标签在资料库打开同一份问答。删除本机选段不能连带删除草稿，也不能影响已确认的行号。
    let peer
    if (desktop) {
      await t.eval('window.confirm=()=>true')
      await click('清理本机选段')
      await check("!Object.keys(localStorage).some(k=>k.startsWith('practice.reading.v1.')) && "+copies+"===1")
      peer = await browser.tab(app.base+'/#practice/materials',{wait:1250})
      assert.equal(await peer.until("[...document.querySelectorAll('button')].some(b=>{if(b.innerText!=='继续制卡')return false;b.click();return true})"),true)
      assert.equal(await peer.until("document.querySelector('[aria-label=资料卡答案]')?.value==='离线手写答案'"),true)
    }
    await click('已核对，使用最新资料')
    await click('保存卡片与出处')
    await check("document.body.innerText.includes('问答卡与第 2 行的出处已保存') && "+copies+"===0")
    if (peer) {
      // 第一页已确认并删除本机副本。旧标签再写时必须保留当前输入并报冲突，不能重新生成待提交副本。
      await peer.eval("document.querySelector('[aria-label=资料卡答案]').select()")
      await peer.type('第二标签未提交')
      assert.equal(await peer.until("document.body.innerText.includes('其他页面已更改') && document.querySelector('[aria-label=资料卡答案]').value==='第二标签未提交' && "+copies+"===0"),true)
      console.log('通过清理选段保留问答、跨标签恢复与过期写入拦截')
    }
    const cards = (await app.api('GET','/api/practice/cards')).json.items
    const history = (await app.api('GET',path)).json.items[0].history
    assert.equal(cards.length,2)
    const second = cards.find(c => c.back==='离线手写答案')
    assert.ok(second && history.some(h => h.citation?.card===second.id && h.citation.section==='输入第 2 行'))
    assert.doesNotMatch(JSON.stringify([history,cards,await t.eval('window.readingBodies')]),/原文绝密样本|原文定位段/)
    console.log('通过离线制卡、密文恢复、联网核对和原始行号引用')
    browser.close()
    return
  }
  await click('离线阅读')
  await check("document.body.innerText.includes('原文绝密样本') && !document.body.innerText.includes('未授权')")
  await check("document.documentElement.scrollWidth<=391 && !JSON.stringify(localStorage).includes('原文绝密样本')")
  await click('从此行制卡')
  await check("document.querySelector('[aria-label=资料卡问题]')?.value.includes('第 2 行') && document.querySelector('[aria-label=资料卡答案]')?.value===''")
  await fill('资料卡答案','自己编写的理解')
  await click('保存卡片与出处')
  await click('返回资料')
  await check("window.readingBodies.some(v=>v.includes('自己编写的理解')) && !JSON.stringify(window.readingBodies).includes('原文绝密样本')")
  await click('离线阅读')
  await click('保存阅读位置')
  await check("document.body.innerText.includes('上次保存第 2 行') && document.body.innerText.includes('待交 0 条')")
  await check("window.readingBodies.some(v=>JSON.parse(v).line===2) && !JSON.stringify(window.readingBodies).includes('原文绝密样本')")
  console.log('通过选段授权、加密、行号制卡和正文隔离')
  await t.offline(true)
  const stopped = new Promise(resolve => children[0].once('exit',resolve))
  children[0].kill()
  await stopped
  /** unlock 无参数，断网重开并检验口令保护，异步打开阅读器。锁屏可见原文或解锁失败均报错。 */
  async function unlock() {
    await t.reload(900)
    await check("document.body.innerText.includes('解锁本机副本') && !document.body.innerText.includes('本机手册')")
    await fill('离线口令', password)
    await click('解锁学习内容')
    await click('阅读本机选段')
  }
  await unlock()
  await fill('选段内搜索','定位段')
  await click('下一个 · 1 行')
  await click('保存阅读位置')
  await check("document.body.innerText.includes('上次保存第 3 行') && document.body.innerText.includes('待交 1 条')")
  await unlock()
  await check(`document.querySelector('[aria-label="选中第 3 行"]')?.getAttribute('aria-pressed')==='true'`)
  await click('关闭阅读')
  await t.eval('window.confirm=()=>true')
  await click('清理本机选段')
  await check("document.body.innerText.includes('选段已清理')&&document.body.innerText.includes('待交 1 条')")
  app = await startDashbord(binary,join(root,'data'),children,{},Number(new URL(app.base).port))
  await t.offline(false)
  await check("document.body.innerText.includes('原工作区已核对') && !Object.keys(localStorage).some(k=>k.startsWith('practice.reading.v1.'))")
  const item = (await app.api('GET',path)).json.items[0]
  assert.equal(item.value.progress.resume,'输入第 3 行')
  assert.equal(item.history.length,4)
  assert.equal(item.history.find(r=>r.citation).citation.section,'输入第 2 行')
  assert.equal(JSON.stringify(item).includes('原文绝密样本'),false)
  console.log('通过停服重开、选段内搜索、二次解锁恢复行号和清理后补交')
  // 重开工作台后，模拟第二个设备先更新同一份资料。过期停点不得覆盖新值，明确核对后才允许重新登记。
  await click('返回在线工作台')
  await check("!!document.querySelector('[aria-label=按离线可用性筛选]')")
  await click('准备离线阅读')
  await fill('离线阅读文本','更新正文\n定位第二行')
  await t.eval("document.querySelector('[aria-label=允许本机保存选段]').click()")
  await click('加密保存选段')
  await click('离线阅读')
  // 原来的第三行不在新选段中。先拒绝替换，验证不会在用户核对前改动旧进度或排入补交队列。
  await check("document.body.innerText.includes('上次保存的位置在本机选段之外')")
  await t.offline(true)
  await click('选中第 2 行')
  await t.eval("window.confirm=message=>{window.confirmedLine=message;return false}")
  await click('保存阅读位置')
  await check("window.confirmedLine?.includes('输入第 3 行') && document.body.innerText.includes('待交 0 条')")
  await t.eval('window.confirm=()=>true')
  await click('保存阅读位置')
  await check("document.body.innerText.includes('待交 1 条')")
  await click('关闭阅读')
  const remote = { ...item.value, progress: {state:'reading',resume:'另一端手写定位'} }
  assert.equal((await app.api('POST',path,{ id:randomUUID(), material:id, parents:item.heads, value:remote })).status,200)
  await t.offline(false)
  await expand('离线阅读')
  await check("document.body.innerText.includes('本机待交行号 2')")
  assert.equal((await app.api('GET',path)).json.items[0].value.progress.resume,'另一端手写定位')
  await check("document.body.innerText.includes('另一端手写定位')")
  await t.eval('window.confirm=()=>true')
  await click('核对后提交最后位置')
  await check("document.body.innerText.includes('续学位置 · 输入第 2 行')")
  assert.equal((await app.api('GET',path)).json.items[0].history.length,6)
  // 即使恢复网络后曾浏览过旧资料，核对到新来源后也不能在下一次断网时重新冒充当前版本。
  const latest = (await app.api('GET',path)).json.items[0]
  const revised = { ...latest.value, source: { ...latest.value.source, edition: '修订版' } }
  assert.equal((await app.api('POST',path,{ id:randomUUID(),material:id,parents:latest.heads,value:revised })).status,200)
  await t.reload(900)
  await check("document.body.innerText.includes('选段版本已变化')")
  await t.offline(true)
  const stopAgain = new Promise(resolve => children.at(-1).once('exit',resolve))
  children.at(-1).kill()
  await stopAgain
  await t.reload(900)
  await fill('离线口令',password)
  await click('解锁学习内容')
  await check("document.body.innerText.includes('旧版选段暂停展示') && !document.body.innerText.includes('阅读本机选段')")
  await t.eval("window.dispatchEvent(new Event('dashbord:logout'))")
  await check("!document.body.innerText.includes('本机手册')")
  console.log('通过跨端位置冲突、确认后重新提交和退出授权')
  browser.close()
}

try { await verify() }
finally {
  // 只清理此脚本创建的临时服务、浏览器和数据目录。
  if (model.listening) model.close()
  for (const child of children) child.kill()
  await sleep(450)
  rmSync(root,{recursive:true,force:true})
}
