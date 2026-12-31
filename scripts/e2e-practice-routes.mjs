#!/usr/bin/env node
// 用一次性数据目录及浏览器验证路线包导出、预检、导入及撤销。仅操作临时实例，退出后清理本次测试的数据和进程。
import assert from 'node:assert/strict'
import { mkdtempSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { sleep, startChrome, startDashbord } from './lib/e2e-harness.mjs'

const root = mkdtempSync(join(tmpdir(), 'practice-routes-'))
const children = []

/** verify 无参数，返回异步验收任务。公开字段、步骤引用、导入保护或页面超时都会抛出断言错误。 */
async function verify() {
  const app = await startDashbord(resolve(process.argv[2] || 'bin/dashbord'), join(root, 'data'), children)
  const browser = await startChrome(process.env.CHROME || 'google-chrome-stable', root, children)
  const feature = (await app.api('GET', '/api/features')).json.find(f => f.id === 'practice')
  if (!feature.enabled) assert.equal((await app.api('PUT', '/api/features/practice', { enabled: true })).status, 200)

  /** check 接收浏览器表达式字符串，等待条件成立。超时显示末尾页面文本，便于复核异步加载问题。 */
  async function check(expr) {
    assert.equal(await tab.until(expr, 6500), true, expr + '\n' + await tab.eval(`document.body.innerText.slice(-1000)`))
  }
  /** click 接收按钮文字，返回点击完成的异步任务。仅使用可见且可用的按钮，缺失时超时失败。 */
  async function click(label) {
    await check(`[...document.querySelectorAll('button,a')].some(b=>{if(!b.getClientRects().length||b.disabled||b.innerText.trim()!==${JSON.stringify(label)})return false;b.click();return true})`)
    await sleep(160)
  }
  const desktop = process.argv.includes('--desktop')
  const tab = await browser.tab(app.base + '/#practice/goals', { width: desktop ? 1440 : 390, height: desktop ? 960 : 844, wait: 1300 })
  /** fill 接收字段标签与内容，返回模拟真实输入的任务。控件缺失或不接受键入时失败。 */
  async function fill(label, value) {
    await tab.eval(`(()=>{const el=document.querySelector('[aria-label="${label}"]');el.focus();el.select()})()`)
    await tab.type(value)
  }
  /** pick 接收下拉框标签和序号，返回选择完成任务，控件缺失则报错。 */
  async function pick(label, index) {
    await tab.eval(`(()=>{const el=document.querySelector('[aria-label="${label}"]');el.selectedIndex=${index};el.dispatchEvent(new Event('change',{bubbles:true}))})()`)
    await sleep(200)
  }
  await click('掌握 Go 并发')
  await click('确认创建')
  await check("document.body.innerText.includes('编辑路线')")
  const before = (await app.api('GET','/api/practice/goals')).json.items[0]
  await click('路线包')
  await click('导出路线')
  /** tick 接收勾选说明，异步等待可见控件并点击一次。没有匹配项时由页面断言报告问题。 */
  async function tick(text) {
    await check(`[...document.querySelectorAll('label')].some(el=>{if(!el.getClientRects().length||!el.innerText.includes(${JSON.stringify(text)})||!el.querySelector('input[type=checkbox]'))return false;el.querySelector('input').click();return true})`)
    await sleep(100)
  }
  await tick(before.goal.title)
  await click('预览公开内容')
  await check("document.body.innerText.includes('已校验 1 条路线')")
  await tick('有权分享')
  // 截取实际交给浏览器下载的 Blob，避免把临时测试文件写入用户的下载目录。
  await tab.eval("window.originalClick=HTMLAnchorElement.prototype.click;HTMLAnchorElement.prototype.click=function(){fetch(this.href).then(r=>r.text()).then(t=>window.routeText=t)}")
  await click('下载 JSON')
  await check("!!window.routeText")
  const raw = await tab.eval('window.routeText')
  assert.ok(!raw.includes(before.id) && !raw.includes(before.goal.nodes[0].id))
  assert.deepEqual(JSON.parse(raw).items[0].steps[1].requires,['n1'])
  await click('导入路线')
  await fill('路线包内容',raw)
  await click('预检路线包')
  await check("document.body.innerText.includes('内容相同或已有导入记录')")
  assert.equal(await tab.eval(`document.querySelector('[aria-label="第 1 条路线处理方式"]').value`),'skip')
  await pick('第 1 条路线处理方式',1)
  await fill('第 1 条副本标题','可独立编辑的课程')
  await tick('我已核对所选路线')
  await check("document.documentElement.scrollWidth<=window.innerWidth")
  await click('确认导入 1 条')
  await check("document.body.innerText.includes('已导入 1 条路线')")
  const after = (await app.api('GET','/api/practice/goals')).json.items
  assert.equal(after.length,2)
  const copy = after.find(g=>g.id!==before.id)
  assert.equal(copy.goal.title,'可独立编辑的课程')
  assert.notEqual(copy.goal.nodes[0].id,before.goal.nodes[0].id)
  assert.deepEqual(copy.goal.nodes[1].requires,[copy.goal.nodes[0].id])
  await click('导入记录')
  await click('撤销导入')
  await click('确认撤销导入')
  await check("document.body.innerText.includes('已撤销')")
  const end = (await app.api('GET','/api/practice/goals')).json.items
  assert.equal(end.find(g=>g.id===copy.id).goal.status,'trashed')
  assert.deepEqual(end.find(g=>g.id===before.id),before)
  console.log('通过' + (desktop ? '桌面' : '手机') + '路线包下载、去重预检、独立副本、依赖重建与撤销')
  browser.close()
}

try { await verify() }
finally {
  for (const child of children) child.kill()
  await sleep(400)
  rmSync(root, { recursive: true, force: true, maxRetries: 3 })
}
