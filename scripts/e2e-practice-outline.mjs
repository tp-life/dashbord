#!/usr/bin/env node
// 用一次性数据目录及浏览器验证路线编辑与分段报告。仅操作临时实例，退出后清理本次测试的数据和进程。
import assert from 'node:assert/strict'
import { mkdtempSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { sleep, startChrome, startDashbord } from './lib/e2e-harness.mjs'

const root = mkdtempSync(join(tmpdir(), 'practice-outline-'))
const children = []

/** verify 无参数，返回异步验收任务。结构丢失、跨视图步骤标识变化、范围错误或页面超时都会抛出断言错误。 */
async function verify() {
  const app = await startDashbord(resolve(process.argv[2] || 'bin/dashbord'), join(root, 'data'), children)
  const browser = await startChrome(process.env.CHROME || 'google-chrome-stable', root, children)
  const feature = (await app.api('GET', '/api/features')).json.find(f => f.id === 'practice')
  if (!feature.enabled) assert.equal((await app.api('PUT', '/api/features/practice', { enabled: true })).status, 200)
  const tab = await browser.tab(app.base + '/#practice/goals', { wait: 1500 })
  /** check 接收浏览器表达式字符串，等待条件成立。超时显示末尾页面文本，便于复核异步加载问题。 */
  async function check(expr) {
    assert.ok(await tab.until(expr, 6500), expr + '\n' + await tab.eval('document.body.innerText.slice(-1000)'))
  }
  /** click 接收按钮文字，返回点击完成的异步任务。仅使用可见且可用的按钮，缺失时超时失败。 */
  async function click(label) {
    await check(`[...document.querySelectorAll('button')].some(b=>{if(b.disabled||b.innerText.trim()!==${JSON.stringify(label)})return false;b.click();return true})`)
    await sleep(160)
  }
  /** choose 接收选择器字符串、选项下标和可选行号，触发真实表单的变更事件。无对应元素时抛出页面错误。 */
  async function choose(selector, index, row = 0) {
    await tab.eval(`(()=>{const el=document.querySelectorAll(${JSON.stringify(selector)})[${row}];el.selectedIndex=${index};el.dispatchEvent(new Event('change',{bubbles:true}))})()`)
    await sleep(150)
  }
  await click('掌握 Go 并发')
  await click('添加阶段')
  await click('添加章节')
  await choose('[aria-label="所属章节"]', 2)
  await choose('[aria-label="所属章节"]', 1, 1)
  await check(`document.querySelector('[aria-label="节点名称"]').value.includes("Channel")`)
  await tab.eval(`document.querySelector('[aria-label="上移章节"]:not(:disabled)').click()`)
  await check(`document.querySelector('[aria-label="节点名称"]').value.includes("goroutine")`)
  // 第一项添加反向边将与模板原有依赖构成回路，撤销后应恢复提交。
  await tab.eval(`document.querySelector('details input[type=checkbox]').click()`)
  await check(`document.body.innerText.includes('循环依赖') && [...document.querySelectorAll('button')].some(b=>b.innerText==='确认创建'&&b.disabled)`)
  await tab.eval(`document.querySelector('details input[type=checkbox]').click()`)
  await click('确认创建')
  await check("document.body.innerText.includes('编辑路线')")
  const before = (await app.api('GET', '/api/practice/goals')).json.items[0].goal
  assert.equal(before.chapters[0].id, before.nodes[0].chapter)
  assert.deepEqual(before.nodes[1].requires, [before.nodes[0].id])
  await tab.eval('location.reload()')
  await click('路线图')
  await check("document.body.innerText.includes('阶段 1 / 第 2 章')")
  await click('进度看板')
  await check("document.body.innerText.includes('待学习 · 4')")
  await click('练习 Channel 关闭规则')
  await check(`document.activeElement.value==='练习 Channel 关闭规则'`)
  await tab.eval(`document.querySelector('[aria-label="跳过此步"]').click()`)
  await check("document.body.innerText.includes('请为每个跳过的步骤填写原因')")
  await tab.eval(`(()=>{const el=document.querySelector('[aria-label="跳过原因"]');Object.getOwnPropertyDescriptor(HTMLInputElement.prototype,'value').set.call(el,'已在其他课程练过');el.dispatchEvent(new Event('input',{bubbles:true}))})()`)
  await click('保存修订')
  await click('进度看板')
  await check("document.body.innerText.includes('已跳过 · 1') && document.body.innerText.includes('已完成 0/4 步')")
  await click('梳理 goroutine 生命周期')
  await tab.eval(`document.querySelector('[aria-label="跳过此步"]').click()`)
  await click('保存修订')
  await check("document.body.innerText.includes('编辑路线') && !document.body.innerText.includes('跳过原因')")
  const restored = (await app.api('GET', '/api/practice/goals')).json.items[0].goal
  assert.deepEqual(restored, before)
  await tab.eval("location.hash='practice/reports'")
  await click('阶段')
  await click('生成预览')
  await check("document.body.innerText.includes('路线已完成 0 / 2 步')")
  await choose('select:has(option[value="' + before.chapters[0].id + '"])', 1)
  await click('生成预览')
  await check("document.body.innerText.includes('路线已完成 0 / 1 步')")
  await click('保存到报告历史')
  await check("document.body.innerText.includes('已保存到报告历史')")
  console.log('通过目录排序、跨章环路提示、刷新、路线图、看板定位、跳过恢复及阶段与章节报告存档')
  browser.close()
}

try { await verify() }
finally {
  for (const child of children) child.kill()
  await sleep(400)
  rmSync(root, { recursive: true, force: true, maxRetries: 3 })
}
