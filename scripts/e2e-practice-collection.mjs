#!/usr/bin/env node
// 用一次性数据目录及浏览器验证收藏快照与划线逐次授权、定位与版本失效。仅操作临时实例，退出后清理本次测试的数据和进程。
import assert from 'node:assert/strict'
import { mkdtempSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { sleep, startChrome, startDashbord } from './lib/e2e-harness.mjs'

const root = mkdtempSync(join(tmpdir(), 'practice-collection-'))
const children = []

/** verify 无参数，返回异步验收任务。原件关联、脱敏、复核或页面超时都会抛出断言错误。 */
async function verify() {
  const app = await startDashbord(resolve(process.argv[2] || 'bin/dashbord'), join(root, 'data'), children)
  const browser = await startChrome(process.env.CHROME || 'google-chrome-stable', root, children)
  for (const f of (await app.api('GET','/api/features')).json) {
    if (['practice','collect','rss'].includes(f.id) && !f.enabled) assert.equal((await app.api('PUT','/api/features/'+f.id,{enabled:true})).status,200)
  }
  const desktop = process.argv.includes('--desktop')
  const url='https://example.invalid/material'
  const exact='仅供临时预览的选文'
  const title='快照测试标题'
  const html='<p>其他上下文'+exact+'错误段落</p>'+'<p>阅读示例</p>'.repeat(95)+'<p>唯一上下文'+exact+'正确段落</p>'+'<p>后续段落</p>'.repeat(25)
  /** create 接收收藏请求对象，返回已创建的条目。测试只传入本地正文，不访问外站。创建或快照失败立即报错。 */
  async function create(body) {
    const result=await app.api('POST','/api/collect/items',{url,source:'manual',...body})
    assert.ok(result.json?.item && !result.json.snapshot_error, result.text)
    return result.json.item
  }
  const page=await create({kind:'link',title,snapshot:true,extracted_html:html})
  assert.ok(page.has_snapshot)
  const mark=await create({kind:'text',content:exact,note:'只有收藏能读到的批注',meta:{highlight:{exact,prefix:'唯一上下文',suffix:'正确段落'}}})
  const ambiguous=await create({kind:'text',content:exact,meta:{highlight:{exact}}})
  const route='/api/practice/materials/original'
  const scope=(await app.api('GET','/api/practice/materials?protect=1')).json.access.scope
  const header={'X-Practice-Scope':scope}
  const query={format:'bookmark',action:'find',query:'测试标题'}
  assert.equal((await app.api('POST',route,query)).status,403)
  const reply=await app.api('POST',route,query,header)
  assert.equal(reply.status,200,reply.text)
  assert.deepEqual(reply.json.items.map(o=>o.mark).sort(),[mark.id,ambiguous.id,page.id].sort())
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
  await choose('标记来源','bookmark')
  await click('查询标记')
  await click('快照测试标题 · 快照划线 · '+mark.id.slice(0,8))
  await check("!document.body.innerText.includes('临时预览的选文')")
  await click('仅本次预览划线（最多 500 字）')
  await check("document.body.innerText.includes('临时预览的选文') && !document.body.innerText.includes('只有收藏能读到')")
  await check('document.documentElement.scrollWidth<=window.innerWidth')
  await click('确认使用此标记')
  await click('保存资料')
  await check("document.body.innerText.includes('核对并打开原件')")
  const result=await app.api('GET','/api/practice/materials')
  assert.doesNotMatch(result.text,/example.invalid|快照测试标题|临时预览|只有收藏能读到/)
  const item=result.json.items[0]
  assert.equal(item.value.source.mark,mark.id)
  assert.equal(item.value.source.stamp.length,64)
  await click('从资料制卡')
  await fill('资料卡问题','独立思考的问题')
  await fill('资料卡答案','独立作答')
  await click('保存卡片与出处')
  await check("document.body.innerText.includes('已保存问答卡和引用位置')")
  await tab.eval("document.querySelector('[role=dialog] a').click()")
  await click('查看背面')
  await click('查看资料出处')
  await click('核对并打开原件', "document.querySelector('[role=dialog]')")
  // 重复选文必须依靠上下文匹配到正确段落，且完成滚动。仅打开整页不能算作通过。
  await check(`location.hash==='#collect/all' && [...document.querySelectorAll('mark[data-hl]')].some(m=>m.dataset.hl==='${mark.id}' && m.parentElement.textContent.includes('正确段落') && m.getBoundingClientRect().top>0 && m.getBoundingClientRect().bottom<innerHeight)`)
  await check("document.documentElement.scrollWidth<=innerWidth")
  const changed=await app.api('POST','/api/collect/items/'+page.id+'/snapshot',{extracted_html:html+'<p>修订版</p>'})
  assert.equal(changed.status,200,changed.text)
  await check("document.body.innerText.includes('无法核对收藏快照') && !document.querySelector('[aria-label=沉浸阅读]')")
  await click('返回收藏')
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
  // 停用阅读后仍可选择收藏，同批保存整页与没有上下文的摘录。无法判定位置时必须显示明确提示。
  assert.equal((await app.api('PUT','/api/features/rss',{enabled:false})).status,200)
  await tab.eval('location.reload()')
  await click('批量登记标记')
  await check("document.querySelector('[aria-label=批量标记来源]').value==='bookmark'")
  await click('查询标记')
  /** pick 接收标记标识，点击对应的可用候选，无返回值。无匹配项时由浏览器断言中止。 */
  async function pick(id) {
    await check(`[...document.querySelectorAll('[role=dialog] button')].some(b=>{if(b.matches(':disabled')||!b.innerText.includes('${id.slice(0,8)}')||!b.innerText.includes('选择'))return false;b.click();return true})`)
    await sleep(330)
  }
  // 核对每次预览只展示一处。预览期间改版必须重新查询，不能把未看过的新版直接加入清单。
  await click('预览划线 '+ambiguous.id.slice(0,8))
  await check("document.querySelector('blockquote')?.innerText.includes('临时预览')")
  await click('预览划线 '+mark.id.slice(0,8))
  await check("document.querySelectorAll('blockquote').length===1")
  await click('收起划线 '+mark.id.slice(0,8))
  await check("!document.querySelector('blockquote')")
  await click('预览划线 '+ambiguous.id.slice(0,8))
  // 阅读停用后，收藏无法使用旧的网页提取服务新建快照。在原快照内修改收藏划线，独立验证锚点版本变化。
  const replace = await app.api('PATCH','/api/collect/items/'+ambiguous.id,{meta:{highlight:{exact:'临时预览的选文'}}})
  assert.equal(replace.status,200,replace.text)
  await pick(ambiguous.id)
  await check("document.body.innerText.includes('预览后原件已变化') && !document.querySelector('blockquote')")
  await click('查询标记')
  await pick(page.id)
  await fill('第 1 项资料名称','整页资料')
  await pick(ambiguous.id)
  await fill('第 2 项资料名称','歧义选段')
  await check('document.documentElement.scrollWidth<=innerWidth')
  await click('确认登记 2 项')
  await check("!document.querySelector('[role=dialog]') && document.body.innerText.includes('整页资料')")
  const entries=(await app.api('GET','/api/practice/materials')).json.items
  assert.equal(entries.length,3)
  for (const id of [page.id,ambiguous.id]) {
    const {stamp} = entries.find(i=>i.value.source.mark===id).value.source
    await tab.eval(`location.hash='#collect/snapshot/${id}/${stamp}'`)
    await check("document.querySelector('[aria-label=沉浸阅读]')?.innerText.includes('修订版')")
    if(id===ambiguous.id) {
      await check("document.body.innerText.includes('未能唯一定位这处划线')")
      await check(`!document.querySelector('mark[data-hl="${id}"]')`)
    }
    await click('退出沉浸阅读')
    await tab.eval("location.hash='#practice/materials'")
    await check("document.body.innerText.includes('整页资料')")
  }
  await app.api('DELETE','/api/collect/items/'+page.id)
  for (const entry of entries) {
    const {format,mark,stamp} = entry.value.source
    const res=await app.api('POST',route,{format,mark,stamp,action:'open'},header)
    assert.equal(res.status,409,res.text)
    assert.doesNotMatch(res.text,/快照测试标题|临时预览|target/)
  }
  await app.api('PUT','/api/features/collect',{enabled:false})
  await tab.eval('location.reload()')
  await check("document.body.innerText.includes('收藏已停用') && document.body.innerText.includes('整页资料')")
  console.log('通过'+(desktop?'桌面':'手机')+'收藏快照关联、跨段定位、改版复核、批量登记、重复文字降级与回收停用')
  browser.close()
}

try { await verify() }
finally {
  for (const child of children) child.kill()
  await sleep(400)
  rmSync(root, {recursive:true,force:true,maxRetries:3})
}
