#!/usr/bin/env node
// 使用临时服务和独立浏览器验证诊断建议的读取范围、引导采纳与跳过。测试结束后回收本次实例和私有数据。
import { randomUUID } from 'node:crypto'
import assert from 'node:assert/strict'
import { mkdtempSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { sleep, startChrome, startDashbord } from './lib/e2e-harness.mjs'

const root = mkdtempSync(join(tmpdir(), 'practice-diagnosis-'))
const children = []

/** verify 无参数，返回浏览器验收任务。误写目标、生成掌握度记录、泄露答案或操作超时均抛出断言错误。 */
async function verify() {
  const app = await startDashbord(resolve(process.argv[2] || 'bin/dashbord'), join(root, 'data'), children)
  const browser = await startChrome(process.env.CHROME || 'google-chrome-stable', root, children)
  const feature = (await app.api('GET', '/api/features')).json.find(f => f.id === 'practice')
  if (!feature.enabled) assert.equal((await app.api('PUT', '/api/features/practice', { enabled: true })).status, 200)
  const path = '/api/practice/training'
  /** send 接收训练命令对象，异步返回命令回执号。服务拒绝写入时立即失败。 */
  async function send(body) {
    const result = await app.api('POST', path, { ...body, id: randomUUID() })
    assert.equal(result.status, 200, result.text)
    return result.json.id
  }
  const items = (await app.api('GET', path)).json.starter
  const base = await send({ action: 'start', set: { title: '并发基础', mode: 'diagnose', scene: 'Go 并发', items: [items[0], items[3]] } })
  const partial = await send({ action: 'submit', base, answer: 'B', raw: 'good' })
  const tab = await browser.tab(app.base + '/#practice/goals:start', { width: 390, height: 844, wait: 1200 })
  /** check 接收页面断言表达式字符串，等待渲染完成。超时附上当前页面文字，无业务返回。 */
  async function check(expr) {
    assert.ok(await tab.until(expr, 6500), expr + '\n' + await tab.eval('document.body.innerText.slice(-1000)'))
  }
  /** click 接收按钮文字字符串，返回点击并等待渲染的任务。只点击可见的可用按钮，找不到时失败。 */
  async function click(label) {
    await check(`[...document.querySelectorAll('button')].some(b=>{if(!b.getClientRects().length||b.disabled||b.innerText.trim()!==${JSON.stringify(label)})return false;b.click();return true})`)
    await sleep(120)
  }
  await click('参考起点诊断')
  await check("document.body.innerText.includes('还没有已交卷的起点测试')")
  await send({ action: 'submit', base: partial, answer: '私人讲解样本', raw: 'easy' })
  const summary = await app.api('GET', path + '?starting_points=1')
  assert.deepEqual(Object.keys(summary.json), ['starting_points'])
  assert.ok(!/私人讲解样本|关闭前还剩|WaitGroup|answer|attempts/.test(JSON.stringify(summary.json)))
  await check("document.body.innerText.includes('独立答对 1 / 1 · 主观题 1') && document.documentElement.scrollWidth<=390")
  assert.equal(await tab.eval("document.querySelector('[aria-label=当前基础]').value"), '')
  await click('采纳建议 · 了解基础')
  await check("document.querySelector('[aria-label=当前基础]').value==='familiar'")
  await click('下一步')
  await click('下一步')
  await click('进入目标编辑器')
  await click('参考起点诊断')
  await check("document.body.innerText.includes('当前起点 · 了解基础')")
  assert.equal((await app.api('GET', '/api/practice/goals')).json.items.length, 0)
  // 在编辑器里撤销采纳并选跳过，最终写入必须忠实于最后的选择，不能随摘要刷新重新带入建议。
  await tab.eval("(()=>{const s=[...document.querySelectorAll('select')].find(s=>s.getClientRects().length&&s.value==='familiar');s.value='';s.dispatchEvent(new Event('change',{bubbles:true}))})()")
  await click('刷新诊断')
  await check("document.body.innerText.includes('采纳建议 · 了解基础')")
  await click('确认创建')
  await check("location.hash==='#practice/today'")
  const goal = (await app.api('GET', '/api/practice/goals')).json.items[0].goal
  assert.equal(goal.assessment, '')
  const mastery = (await app.api('GET', '/api/practice/mastery?concept=' + goal.nodes[1].concept_id)).json
  assert.equal(mastery.result.level, 0)
  assert.deepEqual(mastery.result.cases, [])
  console.log('通过未交卷隐藏、摘要范围、提交后刷新、起点采纳与跳过、诊断不产生正式证据')
  browser.close()
}
try { await verify() }
finally {
  for (const child of children) child.kill()
  await sleep(400)
  rmSync(root, { recursive: true, force: true, maxRetries: 3 })
}
