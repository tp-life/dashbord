#!/usr/bin/env node
// 在隔离的临时工作区校验掌握度、申诉和场景复测。只通过真实接口生成学习事实，不依赖测试专用数据库字段。
import { randomUUID } from 'node:crypto'
import assert from 'node:assert/strict'
import { mkdtempSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { sleep, startChrome, startDashbord } from './lib/e2e-harness.mjs'

const root = mkdtempSync(join(tmpdir(), 'practice-mastery-'))
const children = []

/** verify 无参数，返回异步验收任务。接口拒绝写入、判据错位、丢失场景或出现横向滚动时抛出断言错误。 */
async function verify() {
  const app = await startDashbord(resolve(process.argv[2] || 'bin/dashbord'), join(root, 'data'), children)
  const browser = await startChrome(process.env.CHROME || 'google-chrome-stable', root, children)
  const feature = (await app.api('GET', '/api/features')).json.find(f => f.id === 'practice')
  if (!feature.enabled) assert.equal((await app.api('PUT', '/api/features/practice', { enabled: true })).status, 200)

  /** post 接收路径字符串和请求对象，返回成功写入的回执。断言失败附上测试服务响应，避免把空快照误当成未评估。 */
  async function post(path, body) {
    const res = await app.api('POST', '/api/practice/' + path, body)
    assert.equal(res.status, 200, res.text)
    return res.json
  }
  const concept = randomUUID(), goal = randomUUID(), scene = '运行排障'
  await post('goals', { id: goal, operation: goal, goal: { title: '并发练习', subject: 'Go', minutes: 25, criteria: '通过独立复测',
    status: 'active', accepted: [], nodes: [{ id: randomUUID(), title: '理解通道', concept_id: concept, concept: '通道', minutes: 10, requires: [] }] } })
  const explanation = randomUUID(), review = randomUUID()
  await post('mastery', { concept, scene, id: explanation, root: explanation, kind: 'explain', body: '由最后一个发送方关闭', shared: true })
  const feedback = { strength: '能说明关闭时机', gap: '多发送方', question: '如何等待', answer: '等待组', next: '改写示例' }
  await post('mastery', { concept, scene, id: review, root: explanation, kind: 'review', parents: [explanation],
    rubric: { reviewer: '同伴', reference: '运行示例', scores: [2, 2, 2, 2], feedback: Array(4).fill(feedback) } })
  const items = (await app.api('GET', '/api/practice/training')).json.starter.slice(0, 1)
  const base = await post('training', { action: 'start', id: randomUUID(), set: { title: '关闭检查', mode: 'strict', scene, concept, items } })
  const failed = await post('training', { action: 'submit', id: randomUUID(), base: base.id, answer: 'A', raw: 'good' })
  const path = '/api/practice/mastery?concept=' + concept
  const other = (await app.api('GET', path + '&scene=Go')).json
  assert.deepEqual(other.steps[1].roots, [explanation])
  assert.equal(other.result.cases.length, 1)
  const here = (await app.api('GET', path + '&scene=' + encodeURIComponent(scene))).json
  assert.equal(here.result.cases.find(row => row.entry.id === failed.id)?.retry_original, true)
  const url = app.base + '/#practice/mastery:' + concept
  const tab = await browser.tab(url, { wait: 1100 })
  /** check 接收浏览器断言表达式字符串，返回等待任务。事件推送或重绘超时后显示当前页面末尾便于定位。 */
  async function check(expr) {
    assert.equal(await tab.until(expr, 6500), true, expr + '\n' + await tab.eval('document.body.innerText.slice(-900)'))
  }
  /** click 接收可见文字字符串，点击匹配按钮，返回异步渲染等待任务。隐藏、禁用或找不到按钮时失败。 */
  async function click(label) {
    await check(`[...document.querySelectorAll('button')].some(b=>{if(!b.getClientRects().length||b.disabled||b.innerText.trim().split('\\n')[0]!==${JSON.stringify(label)})return false;b.click();return true})`)
    await sleep(100)
  }
  await check("document.body.innerText.includes('L2 理解 · 已满足')")
  await click('应用 · 0')
  await click('查看独立讲解 →')
  await check(`document.activeElement.id === 'practice-evidence-${explanation}'`)
  await click('L5 精通')
  await check("document.body.innerText.includes('方案取舍')")
  await click('关联算法题作答')
  await check("document.activeElement.value === 'code'")
  await click('取消')
  // 从另一客户端提出申诉。主页面应实时降级，原表单内容在临时切换筛选后仍然存在。
  await click('L2 理解')
  await post('mastery', { concept, scene, id: randomUUID(), kind: 'appeal', root: explanation, parents: [review], body: '遗漏多发送方的处理' })
  await check("document.body.innerText.includes('L2 理解 · 待验证') && document.body.innerText.includes('申诉待复核')")
  await click('待复核 · 1')
  await click('重新评分')
  await tab.eval("document.querySelector('input[name=reviewer]').value='保留草稿'")
  await click('应用 · 0')
  await click('待复核 · 1')
  await check("document.querySelector('input[name=reviewer]').value === '保留草稿'")
  await click('取消')
  await check("Array.from(document.querySelectorAll('select')).some(s=>[...s.options].some(o=>o.value==='运行排障'))")
  await tab.eval("(()=>{const s=[...document.querySelectorAll('select')].find(s=>[...s.options].some(o=>o.value==='运行排障'));s.value='运行排障';s.dispatchEvent(new Event('change',{bubbles:true}))})()")
  await check("[...document.querySelectorAll('summary')].some(el=>{if(!el.innerText.startsWith('核对客观判分 · 答案不符'))return false;el.click();return true})")
  await check("document.body.innerText.includes('应选但未选 · B') && document.body.innerText.includes('选中但不应选 · A')")
  await click('在此场景训练')
  await check("document.querySelector('select[aria-label=按补弱场景筛选]')?.value==='运行排障' && [...document.querySelectorAll('input')].some(i=>i.value==='运行排障')")
  assert.ok(!decodeURIComponent(await tab.eval('location.hash')).includes(scene))
  await click('返回掌握度 · 运行排障')
  await click('原题复测')
  await check("document.body.innerText.includes('核对错题复测') && document.body.innerText.includes('运行排障')")
  assert.equal((await app.api('GET', '/api/practice/training')).json.sessions.length, 1)
  await click('开始本组复测 · 1 题')
  await check("document.body.innerText.includes('返回训练列表')")
  const next = (await app.api('GET', '/api/practice/training')).json.sessions.find(s => s.set.mode === 'retest')
  assert.equal(next.set.concept, concept)
  assert.equal(next.set.scene, scene)
  assert.deepEqual(next.set.retry, [failed.id])
  // 另一端独立复测通过，前一条错误依然可核对，待复测数和原题入口必须同步消失。
  const solved = await post('training', { action: 'submit', id: randomUUID(), base: next.head, answer: 'B', raw: 'good' })
  const completed = (await app.api('GET', '/api/practice/training')).json
  assert.equal(completed.attempts[solved.id].check.matched, true)
  assert.deepEqual(completed.attempts[failed.id].check, here.result.cases.find(row => row.entry.id === failed.id).check)
  const updated = (await app.api('GET', path + '&scene=' + encodeURIComponent(scene))).json
  const previous = updated.result.cases.find(row => row.entry.id === failed.id)
  assert.ok(previous.resolved && !previous.retry_original && !previous.check.matched)
  await tab.eval(`location.hash='practice/mastery:${concept}'`)
  await check("document.body.innerText.includes('证据与复核')")
  await tab.eval("(()=>{const s=[...document.querySelectorAll('select')].find(s=>[...s.options].some(o=>o.value==='运行排障'));s.value='运行排障';s.dispatchEvent(new Event('change',{bubbles:true}))})()")
  await check("document.body.innerText.includes('已通过独立复测') && document.body.innerText.includes('需复测 · 0') && !document.body.innerText.includes('原题复测')")
  const phone = await browser.tab(url, { width: 390, height: 844, wait: 1000 })
  assert.equal(await phone.until("document.body.innerText.includes('证据与复核') && document.documentElement.scrollWidth <= 390"), true)
  console.log('通过逐级证据、共享边界、申诉刷新、复核草稿、场景核对、原题复测与手机宽度检查')
  browser.close()
}
try { await verify() }
finally {
  for (const child of children) child.kill()
  await sleep(400)
  rmSync(root, { recursive: true, force: true, maxRetries: 3 })
}
