#!/usr/bin/env node
// 独立工作区核对旧安排恢复和跨设备更新。使用真实 HTTP 保存及浏览器界面，确保关闭预览和带入草案均不提前写入。
import { randomUUID } from 'node:crypto'
import assert from 'node:assert/strict'
import { mkdtempSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { sleep, startChrome, startDashbord } from './lib/e2e-harness.mjs'

const root = mkdtempSync(join(tmpdir(), 'practice-plan-review-'))
const children = []
const path = '/api/practice/study-day'

/** task 接收字符串任务名和布尔锁定标志，返回未分配服务端标识的任务。随机号生成失败时抛错。 */
function task(title, locked = false) {
  return { id: '', kind: 'manual', ref: randomUUID(), title, minutes: 5, reason: '自由学习', locked }
}

/** verify 无参数，返回异步验收结果。接口或页面状态不符时抛错，最外层统一清理临时实例。 */
async function verify() {
  const app = await startDashbord(resolve(process.argv[2] || 'bin/dashbord'), join(root, 'data'), children)
  const browser = await startChrome(process.env.CHROME || 'google-chrome-stable', root, children)
  const feature = (await app.api('GET', '/api/features')).json.find(f => f.id === 'practice')
  if (!feature.enabled) assert.equal((await app.api('PUT', '/api/features/practice', { enabled: true })).status, 200)
  /** read 无参数，通过服务端核对规划日和工作区，返回异步响应数据，失败抛错。 */
  async function read() {
    const r = await app.api('GET', path + '?protect=1&device_zone=Asia%2FShanghai')
    assert.equal(r.status, 200)
    return r.json
  }
  /** save 接收规划日快照和新版计划对象，模拟另一设备的提交。返回新版本，版本冲突即失败。 */
  async function save(a, plan) {
    const r = await app.api('POST', path, { id: randomUUID(), day: a.day, plan: { ...plan, parent: a.version } })
    assert.equal(r.status, 200, JSON.stringify(r.json))
    return (await read()).agenda
  }
  const initial = await read()
  const one = await save(initial.agenda, { reason: '早晨安排', budget: 45, items: [task('阅读章节')], allow_over: false })
  const two = await save(one, { reason: '下午调整', budget: 30, dispatch: { mode: 'manual' }, items: [task('锁定练习', true), task('可移出任务')] })
  const request = { day: two.day, version: two.version, revision: one.history[0].id }
  const headers = initial.access ? { 'X-Practice-Scope': initial.access.scope } : {}
  assert.equal((await app.api('POST', path + '/compare', request, { 'X-Practice-Scope': 'wrong' })).status, 403)
  assert.equal((await app.api('POST', path + '/compare', { ...request, version: one.version }, headers)).status, 409)
  assert.equal((await app.api('POST', path + '/compare', request, headers)).status, 200)
  const tab = await browser.tab(app.base + '/#practice/today', { width: 390, height: 844, wait: 1500 })
  /** check 接收浏览器断言表达式字符串，短时等待页面异步渲染完成，无返回数据，超时附带测试页上下文。 */
  async function check(expr) {
    assert.equal(await tab.until(expr, 8000), true, expr + ' ' + await tab.eval('document.body.innerText.slice(-1000)'))
  }
  /** click 接收控件文字字符串及可选元素选择器，等待可见且可用后单次点击，控件不可用时超时失败。 */
  async function click(text, tag = 'button') {
    await check(`(()=>{const el=[...document.querySelectorAll('${tag}')].find(x=>x.getClientRects().length && !x.disabled && x.textContent.trim().startsWith('${text}'));if(!el)return false;el.click();return true})()`)
  }
  await click('调整历史', 'summary')
  await click('预览恢复')
  await check("document.body.innerText.includes('当前已锁定') && document.body.innerText.includes('移出 · 可移出任务')")
  await check('document.documentElement.scrollWidth <= window.innerWidth')
  assert.equal((await read()).agenda.version, two.version)
  await click('带入草案')
  await check("document.body.innerText.includes('确认调整')")
  assert.equal((await read()).agenda.version, two.version)
  await click('确认调整')
  await check("document.body.innerText.includes('调整计划') && document.body.innerText.includes('阅读章节')")
  const restored = (await read()).agenda
  assert.equal(restored.history.length, 3)
  assert.equal(restored.plan.dispatch.mode, 'manual')
  assert.deepEqual(restored.plan.items.map(t => t.title), ['锁定练习', '阅读章节'])

  await click('调整计划')
  await tab.eval(`(()=>{const el=document.querySelector('[aria-label="自由学习内容"]');Object.getOwnPropertyDescriptor(HTMLInputElement.prototype,'value').set.call(el,'本机手稿');el.dispatchEvent(new Event('input',{bubbles:true}))})()`)
  await click('加入计划')
  await check("document.body.innerText.includes('本机手稿')")
  const remote = await save(restored, { ...restored.plan, budget: 90, items: [restored.plan.items[0], task('其他设备新增内容')] })
  await click('合并本机草案')
  await check("document.body.innerText.includes('其他设备已移出') && document.body.innerText.includes('本次保留最新预算')")
  await click('返回', '[role="dialog"] button')
  await check("document.body.innerText.includes('本机手稿') && !document.querySelector('[role=dialog]')")
  await click('合并本机草案')
  await click('带入草案')
  assert.equal((await read()).agenda.version, remote.version)
  await click('确认调整')
  await check("document.body.innerText.includes('调整计划') && document.body.innerText.includes('本机手稿')")
  const merged = (await read()).agenda
  assert.equal(merged.history.length, 5)
  assert.equal(merged.plan.budget, 90)
  assert.deepEqual(merged.plan.items.map(t => t.title), ['锁定练习', '其他设备新增内容', '本机手稿'])
  browser.close()
  console.log('通过工作区与版本校验、手机视口恢复、预览只读、取消保留和跨端草案合并')
}

try { await verify() }
finally {
  // 只清理本脚本创建的浏览器及临时工作区，等待子进程释放文件句柄。
  for (const child of children) child.kill()
  await sleep(450)
  rmSync(root, { recursive: true, force: true, maxRetries: 3 })
}
