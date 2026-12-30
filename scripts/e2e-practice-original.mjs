#!/usr/bin/env node
// 用一次性数据目录及浏览器验证阅读标记逐次授权、定位与版本失效。仅操作临时实例，退出后清理本次测试的数据和进程。
import assert from 'node:assert/strict'
import { createServer } from 'node:http'
import { mkdtempSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { sleep, startChrome, startDashbord } from './lib/e2e-harness.mjs'

const root = mkdtempSync(join(tmpdir(), 'practice-original-'))
const children = []
const requests = []
/** reply 接收本机模型请求 req 和响应 res，返回异步应答。只记录临时工作区的实际发送内容，异常由验收进程报告。 */
async function reply(req, res) {
  let body = ''
  for await (const chunk of req) body += chunk
  requests.push(JSON.parse(body).messages)
  const content = JSON.stringify({ items: [{ kind:'short', prompt:'如何避免缓存击穿？', key:'请求合并', reason:'相同键只需加载一次。', hint:'考虑并发访问' }] })
  res.setHeader('content-type','application/json')
  res.end(JSON.stringify({choices:[{finish_reason:'stop',message:{content}}],usage:{prompt_tokens:60,completion_tokens:30}}))
}
const model = createServer(reply)

/** sampleBook 无参数，返回本次验收动态创建的三页 PDF。使用独立页和标准交叉引用表，能检测误跳到首页，不依赖外部文件。 */
function sampleBook() {
  const parts=['<< /Type /Catalog /Pages 2 0 R >>','<< /Type /Pages /Count 3 /Kids [3 0 R 4 0 R 5 0 R] >>']
  for (let n=0;n<3;n++) parts.push('<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Resources << >> /Contents 6 0 R >>')
  parts.push('<< /Length 0 >>\nstream\nendstream')
  let body='%PDF-1.4\n'
  const offsets=[]
  for (const [i,part] of parts.entries()) {
    offsets.push(String(body.length).padStart(10,'0')+' 00000 n \n')
    body+=(i+1)+' 0 obj\n'+part+'\nendobj\n'
  }
  const start=body.length
  body+='xref\n0 7\n0000000000 65535 f \n'+offsets.join('')+'trailer\n<< /Size 7 /Root 1 0 R >>\nstartxref\n'+start+'\n%%EOF\n'
  return new Blob([body],{type:'application/pdf'})
}

/** verify 无参数，返回异步验收任务。原件关联、脱敏、复核或页面超时都会抛出断言错误。 */
async function verify() {
  const app = await startDashbord(resolve(process.argv[2] || 'bin/dashbord'), join(root, 'data'), children)
  const browser = await startChrome(process.env.CHROME || 'google-chrome-stable', root, children)
  for (const f of (await app.api('GET','/api/features')).json) {
    if (['practice','rss'].includes(f.id) && !f.enabled) assert.equal((await app.api('PUT','/api/features/'+f.id,{enabled:true})).status,200)
  }
  const desktop = process.argv.includes('--desktop')
  const feed = await app.api('POST','/api/rss/feeds',{ kind:'push', url:'reading-marks', title:'临时订阅' })
  assert.equal(feed.status,200,feed.text)
  const { secret } = (await app.api('POST','/api/api-tokens',{name:'阅读回跳',scopes:['inbound:reading-marks']})).json
  /** push 接收版次文本，返回临时文章编号。只在临时实例写入测试文章，不访问外站，失败时终止。 */
  async function push(version) {
    const res = await app.api('POST','/api/inbound/v1/feeds/reading-marks/items',{ external_id:'example', title:'原件测试标题', content:'仅供临时预览的选文。'+version },{Authorization:'Bearer '+secret})
    assert.equal(res.status,200,res.text)
    return res.json.results[0].id
  }
  const article = await push('初版')
  const mark = await app.api('POST','/api/rss/articles/'+article+'/annotations',{version:'original',exact:'仅供临时预览的选文',note:'只有阅读器能看到这条批注'})
  assert.equal(mark.status,201,mark.text)
  const route='/api/practice/materials/original'
  const scope=(await app.api('GET','/api/practice/materials?protect=1')).json.access.scope
  const header={'X-Practice-Scope':scope}
  const query={format:'rss',action:'find',query:'测试标题'}
  assert.equal((await app.api('POST',route,query)).status,403)
  const reply=await app.api('POST',route,query,header)
  assert.equal(reply.status,200,reply.text)
  assert.equal(reply.json.items[0].mark,mark.json.id)
  assert.doesNotMatch(reply.text,/批注|临时预览|target|stamp/)
  const tab = await browser.tab(app.base + '/#practice/materials' , { width: desktop ? 1440 : 390, height: desktop ? 960 : 844, wait: 1300 })
  /** tick 接收勾选说明，异步等待可见控件并点击一次。没有匹配项时由页面断言报告问题。 */
  async function tick(text) {
    await check(`[...document.querySelectorAll('label')].some(el=>{if(!el.getClientRects().length||!el.innerText.includes(${JSON.stringify(text)})||!el.querySelector('input[type=checkbox]'))return false;el.querySelector('input').click();return true})`)
    await sleep(100)
  }
  /** check 接收浏览器断言字符串，返回异步等待任务。超时附上可见文字，避免把脚本异常当作成功。 */
  async function check(expr) {
    assert.equal(await tab.until(expr, 5500), true, expr + '\n' + await tab.eval('document.body.innerText.slice(-1300)'))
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
  await click('登记资料')
  await fill('资料名称','我的资料别名')
  await click('关联书签或划线')
  await click('查询标记')
  await click('原件测试标题 · 划线 · 临时订阅 · '+mark.json.id.slice(0,8))
  await check("!document.body.innerText.includes('临时预览的选文')")
  await click('仅本次预览划线（最多 500 字）')
  await check("document.body.innerText.includes('临时预览的选文') && !document.body.innerText.includes('只有阅读器能看到')")
  await check('document.documentElement.scrollWidth<=window.innerWidth')
  await click('确认使用此标记')
  await click('保存资料')
  await check("document.body.innerText.includes('核对并打开原件')")
  const result=await app.api('GET','/api/practice/materials')
  assert.doesNotMatch(result.text,/临时订阅|原件测试标题|临时预览|只有阅读器能看到/)
  const item=result.json.items[0]
  assert.equal(item.value.source.mark,mark.json.id)
  assert.equal(item.value.source.stamp.length,64)
  // 先核对来源所见的用途和最小返回值，再从真实页面进入临时试题。全程不接外部模型。
  const passage={purpose:'variation',material:item.material,heads:item.heads,source:item.value.source}
  const passageRoute='/api/practice/materials/tutor-passage'
  const granted=await app.api('POST',passageRoute,{passage,allow:true},header)
  assert.equal(granted.status,200,granted.text)
  assert.equal(granted.json.text,'仅供临时预览的选文')
  assert.doesNotMatch(granted.text,/只有阅读器能看到|临时订阅|原件测试标题/)
  assert.equal((await app.api('POST',passageRoute,{passage,allow:false},header)).status,400)
  assert.equal((await app.api('POST',passageRoute,{passage:{...passage,purpose:'other'},allow:true},header)).status,409)
  await new Promise(resolve=>model.listen(0,'127.0.0.1',resolve))
  assert.equal((await app.api('PUT','/api/ai/settings',{provider:'openai',model:'local-passage',api_key:'local-test',
    base_url:'http://127.0.0.1:'+model.address().port+'/v1'})).status,200)
  const training='/api/practice/training'
  const initial=(await app.api('GET',training)).json.catalog.length
  await click('请导师讲解划线或出题')
  await check(`[...document.querySelectorAll('select')].some(el=>{if(!el.querySelector('option[value="variation"]'))return false;el.value='variation';el.dispatchEvent(new Event('change',{bubbles:true}));return true})`)
  await click('允许本次读取选段')
  await check("document.body.innerText.includes('待发送选段') && document.body.innerText.includes('围绕考察点出变式')")
  await click('导师出变式题')
  await click('预览出题内容')
  await tick('同意仅本次发给 local-passage')
  assert.equal(requests.length,0)
  await click('确认发送出题')
  await check("document.body.innerText.includes('如何避免缓存击穿？')")
  assert.equal(requests.length,1)
  assert.match(requests[0][1].content,/仅供临时预览的选文/)
  assert.doesNotMatch(JSON.stringify(requests),/临时订阅|原件测试标题|只有阅读器能看到|我的资料别名/)
  assert.ok(!JSON.stringify(requests).includes(mark.json.id))
  await fill('我的回答','本次临时试答')
  await click('核对试答')
  await click('编辑并核对发布')
  assert.equal((await app.api('GET',training)).json.catalog.length,initial)
  await tab.eval("document.querySelector('[name=publishConsent]').click()")
  await click('确认发布变式')
  await check("document.body.innerText.includes('已发布 1 道独立练习')")
  const bank=(await app.api('GET',training)).json
  assert.equal(bank.catalog.length,initial+1)
  assert.ok(bank.catalog.some(q=>q.variation?.detached))
  assert.doesNotMatch(JSON.stringify(bank),/临时预览|本次临时试答|原件测试标题/)
  assert.ok(!JSON.stringify(bank).includes(mark.json.id))
  await click('关闭变式编辑')
  await check("!document.body.innerText.includes('待发送选段')")
  await click('从资料制卡')
  await fill('资料卡问题','独立思考的问题')
  await fill('资料卡答案','独立作答')
  await click('保存卡片与出处')
  await check("document.body.innerText.includes('已保存问答卡和引用位置')")
  await tab.eval("document.querySelector('[role=dialog] a').click()")
  await click('查看背面')
  await click('查看资料出处')
  await click('核对并打开原件', "document.querySelector('[role=dialog]')")
  await check(`location.hash==='#rss/all/${article}' && document.body.innerText.includes('仅供临时预览的选文')`)
  // 断言阅读器实际找到了原划线范围。仅切换路由或显示整篇文章都不足以证明定位成功。
  await check("Array.from(CSS.highlights.get('dashbord-mark-flash') || []).some(range=>range.toString()==='仅供临时预览的选文')")
  assert.equal(await push('修订版'),article)
  // 外部文章修订和本地书目重绑是两个独立时刻。书目仍旧时不能继续用历史版本读取原件。
  assert.equal((await app.api('POST',passageRoute,{passage,allow:true},header)).status,409)
  await tab.eval("location.hash='#practice/materials'")
  await click('核对并打开原件')
  await check("document.body.innerText.includes('原件版本已变化')")
  await click('编辑资料')
  await click('重新关联阅读标记')
  await click('核对当前标记')
  await click('确认使用此标记')
  await tick('来源已变更')
  await click('保存资料')
  await check("!document.querySelector('[role=dialog]')")
  const revised=(await app.api('GET','/api/practice/materials')).json.items[0]
  assert.notEqual(revised.value.source.stamp,item.value.source.stamp)
  assert.equal(revised.history.find(r=>r.citation).value.source.stamp,item.value.source.stamp)
  await app.api('DELETE','/api/rss/annotations/'+mark.json.id)
  await click('核对并打开原件')
  await check("document.body.innerText.includes('标记已失效')")
  await click('编辑资料')
  await click('解除原件关联')
  await click('保存资料')
  await check("!document.body.innerText.includes('核对并打开原件')")
  console.log('通过'+(desktop?'桌面':'手机')+'阅读授权、受限预览、卡片回跳、改版重绑、删除失效和解绑')
  // 用阅读器自己的导入与书签操作建立原件。导航必须抵达第三页，首页加载成功本身不足以证明定位正确。
  const form=new FormData()
  form.append('file',sampleBook(),'ReadingMark.pdf')
  const uploaded=await (await fetch(app.base+'/api/books/import',{method:'POST',body:form})).json()
  const book=uploaded.results?.[0]?.book
  assert.ok(book?.id,JSON.stringify(uploaded))
  const bookmark=await app.api('POST','/api/books/'+book.id+'/annotations',{kind:'bookmark',page_label:'3',locator:'{"page":3,"y":0}',pos:0.67})
  assert.equal(bookmark.status,200,bookmark.text)
  await click('编辑资料')
  await click('关联书签或划线')
  await choose('标记来源','book')
  await click('查询标记')
  await click(book.title+' · 书签 · 3 · '+bookmark.json.id.slice(0,8))
  await check("!document.body.innerText.includes('仅本次预览划线')")
  await click('确认使用此标记')
  await tick('来源已变更')
  await click('保存资料')
  await check("!document.querySelector('[role=dialog]')")
  await click('核对并打开原件')
  await check(`location.hash==='#rss/books/${book.id}' && /3 ?[/] ?3 页|第 3 页/.test(document.body.innerText)`)
  console.log('通过书签关联和 PDF 第三页回跳')
  // 在混选后删除第二项。整批保存应失败且第一项未落库，移除失效项并重新选择后允许再次确认。
  await tab.eval("location.hash='#practice/materials'")
  const bookMark=await app.api('POST','/api/books/'+book.id+'/annotations',{kind:'bookmark',page_label:'2',locator:'{"page":2,"y":0}',pos:0.34})
  const articleMark=await app.api('POST','/api/rss/articles/'+article+'/annotations',{version:'original',exact:'临时预览的选文'})
  await click('批量登记标记')
  await click('查询标记')
  /** pick 接收标记标识，点击对应的可用候选，无返回值。无匹配项时由浏览器断言中止。 */
  async function pick(id) {
    await check(`[...document.querySelectorAll('[role=dialog] button')].some(b=>{if(b.matches(':disabled')||!b.innerText.includes('${id.slice(0,8)}')||!b.innerText.includes('选择'))return false;b.click();return true})`)
    await sleep(330)
  }
  await pick(articleMark.json.id)
  await fill('第 1 项资料名称','批量文章')
  await choose('批量标记来源','book')
  await click('查询标记')
  await pick(bookMark.json.id)
  await fill('第 2 项资料名称','批量书签')
  await check('document.documentElement.scrollWidth<=window.innerWidth')
  await app.api('DELETE','/api/books/annotations/'+bookMark.json.id)
  await click('确认登记 2 项')
  await check("document.body.innerText.includes('第 2 项已改版')")
  assert.equal((await app.api('GET','/api/practice/materials')).json.items.length,1)
  await click('移除第 2 项')
  const updated=await app.api('POST','/api/books/'+book.id+'/annotations',{kind:'bookmark',page_label:'1',locator:'{"page":1,"y":0}',pos:0})
  await click('查询标记')
  await pick(updated.json.id)
  await fill('第 2 项资料名称','批量书签')
  await click('确认登记 2 项')
  await check("!document.querySelector('[role=dialog]') && document.body.innerText.includes('批量文章') && document.body.innerText.includes('批量书签')")
  const batch=(await app.api('GET','/api/practice/materials')).json.items.filter(row=>row.value.title.startsWith('批量'))
  assert.equal(batch.length,2)
  const items=batch.map(row=>({id:row.material,title:row.value.title,source:row.value.source}))
  assert.deepEqual(items.map(row=>row.source.format).sort(),['book','rss'])
  assert.equal((await app.api('POST','/api/practice/materials/marks',{confirm:true,items},header)).status,200)
  assert.equal((await app.api('GET','/api/practice/materials')).json.items.length,3)
  assert.equal((await app.api('POST','/api/practice/materials/marks',{confirm:true,items:[items[0],items[0]]},header)).status,400)
  console.log('通过混合来源登记、整批失效保护、重选、幂等重试和重复项拦截')
  // 关闭阅读后总线必须拒绝两个来源，学习资料的历史和自填别名仍然保留。
  const disabled = await app.api('PUT','/api/features/rss',{enabled:false})
  assert.equal(disabled.status,200,disabled.text)
  for (const entry of items) {
    const { format, mark, stamp } = entry.source
    const denied = await app.api('POST',route,{action:'open',format,mark,stamp},header)
    assert.equal(denied.status,409,denied.text)
    assert.doesNotMatch(denied.text,/原件测试标题|ReadingMark|target/)
  }
  await tab.eval('location.reload()')
  await check("document.body.innerText.includes('阅读已停用') && document.body.innerText.includes('批量文章')")
  console.log('通过阅读停用后的原件隔离与历史保留')
  browser.close()
}

try { await verify() }
finally {
  model.close()
  for (const child of children) child.kill()
  await sleep(400)
  rmSync(root, {recursive:true,force:true,maxRetries:3})
}
