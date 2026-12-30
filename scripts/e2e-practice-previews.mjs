#!/usr/bin/env node
// 在同一临时工作区验证后台预检，包含跨页、刷新、手动接管、换版、取消和旧身份拒绝。数据与浏览器随用例销毁。
import assert from 'node:assert/strict'
import { randomUUID } from 'node:crypto'
import { mkdtempSync, rmSync, writeFileSync } from 'node:fs'
import { execFileSync } from 'node:child_process'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { sleep, startChrome, startDashbord } from './lib/e2e-harness.mjs'

const root = mkdtempSync(join(tmpdir(),'practice-previews-'))
const children = []
try {
  // 只有临时服务使用本机仓库映射。禁用远程协议和个人 Git 配置，防止测试读取或修改用户的仓库。
  const repo=mkdtempSync(join(root,'fixture-'))
  const conf=join(root,'gitconfig')
  const remote='https://example.test/preview/fixture.git'
  writeFileSync(conf,'[url "'+repo+'"]\n  insteadOf = '+remote+'\n')
  const env={ GIT_CONFIG_GLOBAL:conf,GIT_CONFIG_NOSYSTEM:'1',GIT_ALLOW_PROTOCOL:'file' }
  /** fixture 接收 Git 字符串参数，返回临时库命令输出。命令失败时抛错，中止本次验证。 */
  function fixture(...args) {
    return execFileSync('git',['-c','user.name=Preview','-c','user.email=preview@example.test',...args],{
      cwd:repo,env:{ PATH:process.env.PATH,...env },encoding:'utf8',
    })
  }
  fixture('init','-q')
  for(const fn of ['prepare','finish']) {
    writeFileSync(join(repo,'step.c'),'void '+fn+'(void) {}\nvoid enter(void) { '+fn+'(); }\n')
    fixture('add','step.c')
    fixture('commit','-qm',fn)
  }
  const app = await startDashbord(resolve(process.argv[2] || 'bin/dashbord'),join(root,'data'),children,env)
  const browser = await startChrome(process.env.CHROME || 'google-chrome-stable',root,children)
  assert.equal((await app.api('PUT','/api/features/practice',{enabled:true})).status,200)
  const path = '/api/practice/materials'
  const old = { 'X-Practice-Scope':'other' }
  for (const endpoint of ['/preview-access','/cards/exchange','/review-policy/preview','/review-policy/confirm']) {
    const get = endpoint === '/preview-access'
    assert.equal((await app.api(get ? 'GET':'POST','/api/practice'+endpoint,get ? undefined : {},old)).status,403)
  }
  const material=randomUUID()
  const value={title:'临时参考',subject:'Go',source:{format:'markdown',edition:'第一版'},progress:{state:'reading',resume:'第九页'}}
  assert.equal((await app.api('POST',path,{id:material,material,value})).status,200)
  const size = process.argv.includes('--desktop') ? {width:1440,height:900} : {width:390,height:844}
  let tab = await browser.tab(app.base+'/#practice/materials',{...size,wait:1200})

  /** check 接收浏览器表达式 expr（字符串），异步等待可见结果，失败附临时页面摘要。 */
  async function check(expr) {
    assert.equal(await tab.until(expr,7000),true,expr+'\n'+await tab.eval('document.body.innerText.slice(-1500)'))
  }
  /** click 接收控件文字 text（字符串），只点已显示且可操作的按钮或折叠标题一次，缺失时超时失败。 */
  async function click(text) {
    await check(`[...document.querySelectorAll('button,summary')].some(el=>{
      if(!el.getClientRects().length || el.matches(':disabled') || el.innerText.trim().split(' · ')[0]!==${JSON.stringify(text.split(' · ')[0])})return false
      if(el.tagName==='SUMMARY'){el.parentElement.open=true;return true}
      if(el.innerText.trim()!==${JSON.stringify(text)})return false
      el.click();return true
    })`)
  }
  /** waitFor 接收预期文字 text，等待异步页面切换或状态推进，无返回值。超时由页面断言处理。 */
  async function waitFor(text) { await check('document.body.innerText.includes('+JSON.stringify(text)+')') }
  /** take 无参数，确认将候选交给原始编辑器。未出现确认按钮时失败。 */
  async function take() { await click('交回编辑器核对'); await click('确认替换当前预览') }

  await check(`!!document.querySelector('[aria-label="加入路线 临时参考"]')`)
  await tab.eval(`document.querySelector('[aria-label="加入路线 临时参考"]').click()`)
  await click('后台预检与接续')
  await click('加密排队 · 路线生成')
  await click('暂停预检')
  await waitFor('路线生成 · 已暂停')
  await tab.reload(850)
  await click('后台预检与接续')
  await click('读取本机任务')
  await waitFor('路线生成 · 已暂停')
  await click('继续预检')
  await waitFor('路线生成 · 等待核对')
  await tab.eval("location.hash='#practice/reports'")
  await click('本机预检任务')
  await waitFor('请到资料库')
  await tab.eval("location.hash='#practice/materials'")
  await click('后台预检与接续')
  await take()
  await waitFor('确认创建')
  await check("!document.body.innerText.includes('解除草案关联')")
  await click('确认创建')
  await waitFor('资料研习 · 临时参考')
  await check("!document.body.innerText.includes('确认创建')")
  assert.equal((await app.api('GET',path)).json.items[0].value.links.length,0)
  console.log('通过暂停、刷新、手动继续、跨页核对与无关联的路线创建')

  await tab.eval("location.hash='#practice/materials'")
  await check(`!!document.querySelector('[aria-label="加入路线 临时参考"]')`)
  await tab.eval(`document.querySelector('[aria-label="加入路线 临时参考"]').click()`)
  await click('后台预检与接续')
  await click('加密排队 · 批量关联')
  await waitFor('批量关联 · 等待核对')
  await click('加密排队 · 批量关联')
  await waitFor('相同输入已有任务')
  const revised = { ...value,source:{...value.source,edition:'第二版'} }
  assert.equal((await app.api('POST',path,{id:randomUUID(),material,parents:[material],value:revised})).status,200)
  await take()
  await waitFor('批量关联 · 版本已变化')
  await click('取消并清理输入')
  await waitFor('批量关联 · 已取消')
  await tab.reload(900)
  await check(`!!document.querySelector('[aria-label="加入路线 临时参考"]')`)
  await tab.eval(`document.querySelector('[aria-label="加入路线 临时参考"]').click()`)
  await click('后台预检与接续')
  await click('加密排队 · 批量关联')
  await waitFor('批量关联 · 等待核对')
  await take()
  await waitFor('解除草案关联')
  assert.equal((await app.api('GET',path)).json.items[0].value.links.length,0)
  await click('确认创建')
  await check("!document.body.innerText.includes('确认创建')")
  const book = (await app.api('GET',path)).json.items[0].value
  assert.equal(book.links.length,1)
  assert.equal(book.progress.resume,'第九页')
  console.log('通过相同输入去重、资料换版阻止接收、取消与确认关联')

  await tab.eval("location.hash='#practice/settings'")
  await waitFor('选择策略')
  await check(`[...document.querySelectorAll('select')].some(el=>{
    if(![...el.options].some(opt=>opt.value==='fixed'))return false
    el.value='fixed';el.dispatchEvent(new Event('change',{bubbles:true}));return true
  })`)
  await click('后台预检与接续')
  await click('加密排队 · 排期重算')
  await waitFor('排期重算 · 等待核对')
  await take()
  await waitFor('确认应用策略')
  const policy = '/api/practice/review-policy'
  assert.notEqual((await app.api('GET',policy)).json.head.policy.algorithm,'fixed')
  await click('确认应用策略')
  await waitFor('当前使用 固定周期')
  assert.equal((await app.api('GET',policy)).json.head.policy.algorithm,'fixed')
  console.log('通过排期后台比较和手动确认')
  // 在另一标签页完成取消后再放行只读回执。即使原页面还保留结果也不能复活任务或生成正式卡片。
  const entry = await browser.tab(app.base+'/#practice/cards',{...size,wait:1000})
  tab=entry
  await click('导入')
  await check("!!document.querySelector('[aria-label=卡片文本]')")
  await tab.eval("document.querySelector('[aria-label=卡片文本]').focus()")
  await tab.type('临时问句\t受保护答案')
  await click('后台预检与接续')
  // 回环拦截只延迟当前浏览器第一次预检响应，不连接外部服务、不伪造服务器授权。
  await tab.eval(`(()=>{
    const send=window.fetch.bind(window)
    window.fetch=async(url,opts)=>{
      const r=await send(url,opts)
      if(String(url?.url||url).includes('/cards/exchange')&&!window.releasePreview){
        await new Promise(resolve=>window.releasePreview=resolve)
      }
      return r
    }
  })()`)
  await click('加密排队 · 卡包导入')
  await check("!!window.releasePreview")
  /** pendingInputs 无参数，返回本机暂存的原始输入列表。只检查隔离浏览器的任务库，打开或读取失败时报错。 */
  async function pendingInputs() {
    return tab.eval(`new Promise((resolve,reject)=>{
      const req=indexedDB.open('practice-preview-queue')
      req.onerror=()=>reject(req.error)
      req.onsuccess=()=>{
        const db=req.result
        const read=db.transaction('inputs').objectStore('inputs').getAll()
        read.onsuccess=()=>{db.close();resolve(read.result)}
        read.onerror=()=>{db.close();reject(read.error)}
      }
    })`)
  }
  const sealed=await pendingInputs()
  assert.equal(sealed.length,1)
  assert.equal(Buffer.from(sealed[0],'base64').toString().includes('受保护答案'),false)
  tab=await browser.tab(app.base+'/#practice/reports',{...size,wait:900})
  await click('本机预检任务')
  await click('读取本机任务')
  await waitFor('卡包导入 · 本页未授权')
  await click('取消并清理输入')
  await waitFor('卡包导入 · 已取消')
  tab=entry
  await tab.eval('window.releasePreview()')
  await waitFor('卡包导入 · 已取消')
  await check("!document.body.innerText.includes('卡包导入 · 等待核对')")
  assert.equal((await app.api('GET','/api/practice/cards')).json.items?.length??0,0)
  assert.deepEqual(await pendingInputs(),[])
  await click('清理记录')
  await waitFor('暂无对应任务')
  await click('加密排队 · 卡包导入')
  await waitFor('卡包导入 · 等待核对')
  // 模拟核对期间继续编辑。只有重新确认才能覆盖这次输入。
  await tab.eval("window.releasePreview=undefined")
  await take()
  await check('!!window.releasePreview')
  await tab.eval("document.querySelector('[aria-label=卡片文本]').focus()")
  await tab.type('补充说明')
  await tab.eval('window.releasePreview()')
  await waitFor('编辑器已关闭或输入已变')
  await check("document.querySelector('[aria-label=卡片文本]').value.includes('补充说明')")
  await take()
  await waitFor('确认导入 1 条')
  assert.equal((await app.api('GET','/api/practice/cards')).json.items?.length??0,0)
  await click('确认导入 1 条')
  await waitFor('查看本批卡片')
  assert.equal((await app.api('GET','/api/practice/cards')).json.items.length,1)
  console.log('通过跨标签取消、迟到回执拦截与卡包手动确认')
  assert.deepEqual(await pendingInputs(),[])
  // 通过宿主的开关和公开导航选择源码。故意令第二个函数的预检失败，确认重试不会重发第一个函数。
  assert.equal((await app.api('PUT','/api/features/codelab',{enabled:true})).status,200)
  tab=await browser.tab(app.base+'/#practice/repos',{...size,wait:1100})
  await click('添加源码仓库')
  await check(`!!document.querySelector('input[placeholder^="https://github.com/"]')`)
  await tab.eval(`document.querySelector('input[placeholder^="https://github.com/"]').focus()`)
  await tab.type(remote)
  await click('克隆并添加')
  await waitFor('已就绪')
  await tab.eval("location.hash='#practice/research'")
  await click('新建研究任务')
  /** selectSecond 接收下拉框名称 label，等待第二个选项加载后选中。无返回值，加载失败时超时报错。 */
  async function selectSecond(label) {
    await check(`(()=>{
      const el=document.querySelector('[aria-label="${label}"]')
      if(!el?.options[1]||el.matches(':disabled'))return false
      el.selectedIndex=1;el.dispatchEvent(new Event('change',{bubbles:true}));return true
    })()`)
    await sleep(180)
  }
  await selectSecond('路径来源')
  await click('读取本机版本')
  await selectSecond('比较基线')
  for(const [label,text] of [['相对文件 1','step.c'],['函数名 1','enter']]) {
    await tab.eval(`document.querySelector('[aria-label="${label}"]').focus()`)
    await tab.type(text)
  }
  await click('核对调用与版本')
  await click('静态调用候选')
  await click('finish')
  await click('后台预检与接续')
  await tab.eval(`(()=>{
    window.calls=[]
    const send=window.fetch.bind(window)
    window.fetch=async(url,opts)=>{
      if(String(url?.url||url).includes('/research/trace')){
        window.calls.push(JSON.parse(opts.body).steps.map(s=>s.symbol))
        if(window.calls.length===2)return new Response('{}',{status:503})
      }
      return send(url,opts)
    }
  })()`)
  await click('加密排队 · 仓库分析')
  await waitFor('仓库分析 · 处理失败 · 1 / 2')
  await click('重试未完成部分')
  await waitFor('仓库分析 · 等待核对 · 2 / 2')
  assert.deepEqual(await tab.eval('window.calls'),[['enter'],['finish'],['finish']])
  await take()
  await waitFor('仓库分析 · 已交给编辑器')
  assert.deepEqual(await tab.eval('window.calls.at(-1)'),['enter','finish'])
  assert.deepEqual(await pendingInputs(),[])
  console.log('通过仓库分析分段失败、只重试未完成部分及交付前整组复核')
  browser.close()
} finally {
  for (const child of children) child.kill()
  await sleep(400)
  rmSync(root,{recursive:true,force:true,maxRetries:3})
}
