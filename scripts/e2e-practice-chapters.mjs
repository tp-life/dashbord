#!/usr/bin/env node
// 临时工作区验收拆解任务。只使用人工构造的文本与本次创建的资料，结束后关闭进程并清理任务和浏览器配置。
import { randomUUID } from 'node:crypto'
import assert from 'node:assert/strict'
import { mkdtempSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { sleep, startChrome, startDashbord } from './lib/e2e-harness.mjs'

const root = mkdtempSync(join(tmpdir(), 'practice-chapters-'))
const children = []
/** verify 无参数，异步验证章节预览、排队与人工确认前后的真实存储。任意接口、可见操作或内容隔离断言失败则抛错。 */
async function verify() {
  const app = await startDashbord(resolve(process.argv[2] || 'bin/dashbord'), join(root, 'data'), children)
  const browser = await startChrome(process.env.CHROME || 'google-chrome-stable', root, children)
  const feature = (await app.api('GET', '/api/features')).json.find(f => f.id === 'practice')
  if (!feature.enabled) assert.equal((await app.api('PUT', '/api/features/practice', { enabled: true })).status, 200)
  const id = randomUUID()
  const created = await app.api('POST', '/api/practice/materials', { id, material:id, value: { title:'并发参考', subject:'Go', source:{format:'markdown',edition:'初版'}, progress:{state:'new'} } })
  assert.equal(created.status,200,created.text)
  const tab = await browser.tab(app.base + '/#practice/materials', { width:390,height:844,wait:1200 })
  /** check 接收浏览器表达式，返回异步等待结果。失败附上临时页面文字，便于定位不可用的控件。 */
  async function check(expr) {
    assert.equal(await tab.until(expr,9000),true,expr + '\n' + await tab.eval('document.body.innerText.slice(-1300)'))
  }
  /** click 接收按钮文本，异步点击首个可见且可用的匹配项。找不到控件时报错。 */
  async function click(label) {
    await check(`[...document.querySelectorAll('button')].some(b=>{if(!b.getClientRects().length||b.disabled||b.innerText.trim()!==${JSON.stringify(label)})return false;b.click();return true})`)
    await sleep(140)
  }
  /** fill 接收控件名称与新值，返回异步输入任务，持续使用浏览器输入事件，控件未渲染时失败。 */
  async function fill(name, value) {
    const selector = JSON.stringify('[aria-label="' + name + '"]')
    await check(`!!document.querySelector(${selector})`)
    await tab.eval(`(()=>{const el=document.querySelector(${selector});el.focus();el.select()})()`)
    await tab.type(value)
  }
  const text = Array.from({length:10},(_,i)=>'# 主题'+i+'\n概念'+i+'是指示例。前提是有输入。因为有约束，所以要核对。然而存在局限。仅本机内容'+i).join('\n')
  await click('拆解资料')
  await tab.eval("(()=>{const s=document.querySelector('[aria-label=拆解档位]');s.value='deep';s.dispatchEvent(new Event('change',{bubbles:true}))})()")
  await fill('拆解正文',text)
  await check("[...document.querySelectorAll('button')].some(b=>b.innerText==='预览章节' && b.disabled)")
  await tab.eval("document.querySelector('[aria-label=允许工作台处理文本]').click()")
  await click('预览章节')
  await check("document.body.innerText.includes('10 / 10') && document.body.innerText.includes('0 元')")
  await tab.eval("document.querySelector('[aria-label=\"处理章节 主题9\"]').click()")
  await click('确认开始拆解')
  await click('暂停拆解')
  await tab.reload(1000)
  await check("document.body.innerText.includes('已暂停') && document.body.innerText.includes('/ 9 章')")
  await click('优先拆解')
  await click('继续拆解')
  await click('核对章节')
  await check("document.body.innerText.includes('原理线索') && document.body.innerText.includes('然而存在局限') && !document.body.innerText.includes('仅本机内容9')")
  await fill('章节标题 1','我的版本')
  await click('重做本章')
  await check("document.querySelector('[aria-label=\"章节标题 1\"]')?.value==='我的版本' && !document.querySelector('[aria-label=\"章节标题 1\"]').matches(':disabled')")
  await click('编辑候选卡片')
  await check("document.querySelector('[aria-label=资料卡问题]').value.includes('概念0') && !document.querySelector('[aria-label=资料卡答案]').value")
  await fill('资料卡答案','我的独立回答')
  await click('保存卡片与出处')
  await click('返回资料')
  await check("document.body.innerText.includes('卡片引用 · 1')")
  assert.equal(((await app.api('GET','/api/practice/goals')).json.items ?? []).length,0)
  await click('选择全部候选')
  await click('撤销批量选择')
  await check("document.body.innerText.includes('已选 0 章')")
  await tab.eval("document.querySelector('[aria-label=\"采纳章节 主题0\"]').click();document.querySelector('[aria-label=\"采纳章节 主题2\"]').click()")
  await check("document.body.innerText.includes('已选 2 章') && document.documentElement.scrollWidth<=390")
  await click('用所选章节编辑目标')
  await click('确认创建')
  await check("document.body.innerText.includes('分章研习 · 并发参考') && !document.body.innerText.includes('确认创建')")
  const goals = (await app.api('GET','/api/practice/goals')).json.items
  assert.equal(goals.length,1)
  assert.deepEqual(goals[0].goal.chapters.map(c=>c.title),['我的版本','主题2'])
  assert.equal(JSON.stringify(goals).includes('仅本机内容'),false)
  const material = (await app.api('GET','/api/practice/materials')).json.items[0]
  assert.deepEqual(material.value.links.map(l=>l.node).sort(),goals[0].goal.nodes.map(n=>n.id).sort())
  assert.equal(material.history.find(r=>r.citation).citation.section,'主题0 · 输入第 1 行')
  // 预览和放弃都不修改目标。确认后验证保留单独保存的卡片，恢复目标不会自动重建已解除的关联。
  await click('撤销资料目标批次')
  await click('保留目标和关联')
  assert.equal((await app.api('GET','/api/practice/materials')).json.items[0].value.links.length,2)
  await click('撤销资料目标批次')
  await click('确认撤销批次')
  await check("document.body.innerText.includes('资料目标批次已撤销')")
  const withdrawn = (await app.api('GET','/api/practice/materials')).json.items[0]
  assert.equal(withdrawn.value.links.length,0)
  assert.equal(withdrawn.citations.length,1)
  assert.equal((await app.api('GET','/api/practice/goals')).json.items[0].goal.status,'trashed')
  await click('恢复目标')
  await check("document.body.innerText.includes('编辑路线')")
  assert.equal((await app.api('GET','/api/practice/materials')).json.items[0].value.links.length,0)
  // 同一用户在另一个窗口清理已展开的任务，回到当前窗口时必须收起正文。
  await tab.eval("location.hash='#practice/materials'")
  await click('核对章节')
  await check("!!document.querySelector('[aria-label=\"章节标题 1\"]')")
  const cleared = await tab.eval(`(async()=>{const path='/api/practice/materials/chapters';const {jobs}=await (await fetch(path)).json();const {id,control}=jobs[0];return (await fetch(path,{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify({action:'clear',id,control,confirm:true})})).status})()`)
  assert.equal(cleared,200)
  await tab.eval("window.dispatchEvent(new Event('focus'))")
  await check("!document.body.innerText.includes('核对本章原文') && document.body.innerText.includes('资料拆解任务 · 0')")
  console.log('通过手机视口预览、暂停刷新、重做保留修改、候选制卡、部分采纳、同来源多步骤、批次撤销与跨窗口清理')
  browser.close()
}
try { await verify() } finally {
  for (const child of children) child.kill()
  await sleep(400)
  rmSync(root,{recursive:true,force:true,maxRetries:3})
}
