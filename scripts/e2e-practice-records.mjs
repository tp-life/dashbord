#!/usr/bin/env node
// 用一次性数据目录及浏览器验证历史记录关联与失效保护。仅操作临时实例，退出后清理本次测试的数据和进程。
import { randomUUID } from 'node:crypto'
import assert from 'node:assert/strict'
import { mkdtempSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { sleep, startChrome, startDashbord } from './lib/e2e-harness.mjs'

const root = mkdtempSync(join(tmpdir(), 'practice-records-'))
const children = []

/** verify 无参数，返回异步验收任务。关联误写、原始数据泄露、定位错误或页面超时都会抛出断言错误。 */
async function verify() {
  const app = await startDashbord(resolve(process.argv[2] || 'bin/dashbord'), join(root, 'data'), children)
  const browser = await startChrome(process.env.CHROME || 'google-chrome-stable', root, children)
  const feature = (await app.api('GET', '/api/features')).json.find(f => f.id === 'practice')
  if (!feature.enabled) assert.equal((await app.api('PUT', '/api/features/practice', { enabled: true })).status, 200)

  /** check 接收浏览器表达式字符串，等待条件成立。超时显示末尾页面文本，便于复核异步加载问题。 */
  async function check(expr) {
    assert.equal(await tab.until(expr, 6500), true, expr + '\n' + await tab.eval('document.body.innerText.slice(-1000)'))
  }
  /** click 接收按钮文字，返回点击完成的异步任务。仅使用可见且可用的按钮，缺失时超时失败。 */
  async function click(label) {
    await check(`[...document.querySelectorAll('button,a')].some(b=>{if(!b.getClientRects().length||b.disabled||b.innerText.trim()!==${JSON.stringify(label)})return false;b.click();return true})`)
    await sleep(160)
  }
  /** post 接收模块路径和请求对象，返回临时实例的 JSON 回执。非成功状态立即中止，不能在真实数据目录运行。 */
  async function post(path, body) {
    const res = await app.api('POST', '/api/practice/' + path, body)
    assert.ok(res.status >= 200 && res.status < 300, path + ' ' + JSON.stringify(res.json))
    return res.json
  }
  /** goals 无参数，返回所有已保存目标。接口异常交给断言处理。 */
  async function goals() { return (await app.api('GET', '/api/practice/goals')).json.items }
  const attempt = await post('problems/two-sum/attempts', { grade: 'hard', code: 'private-source', notes: 'private-note' })
  await post('problems/not-listed/attempts', { mode: 'interview', grade: 'good' })
  const card = await post('cards', { front: '内部 {{c1::不可提前展示}}', back: '原卡背面', kind: 'cloze', status: 'active' })
  const { review } = await post('cards/' + card.id + '/review', { operation: randomUUID(), cloze: 1, grade: 'good' })
  const starter = (await app.api('GET', '/api/practice/training')).json.starter
  const base = await post('training', { action: 'start', id: randomUUID(), set: { title: '容量复盘', mode: 'strict', scene: 'Go', items: [starter[0], starter[1]] } })
  const first = await post('training', { id: randomUUID(), base: base.id, action: 'submit', answer: 'B', raw: 'good' })
  assert.equal((await post('goals/records', { kind: 'submission' })).total, 0)
  await post('training', { id: randomUUID(), base: first.id, action: 'submit', answer: '错', raw: 'good' })
  const available = await post('goals/records', {})
  assert.equal(available.total, 4)
  assert.doesNotMatch(JSON.stringify(available), /private-|not-listed|不可提前展示|原卡背面/)
  assert.equal((await post('goals/records', { search: 'TWO-SUM' })).total, 1)
  const tab = await browser.tab(app.base + '/#practice/goals', { width: 390, height: 844, wait: 1500 })
  await click('整理历史记录')
  await check("document.body.innerText.includes('共 4 条')")
  // 先选一条专项作答，确保今日预算即使只排一步也能核对原题。
  await tab.eval("[...document.querySelectorAll('label input[type=checkbox]')].sort((a,b)=>Number(b.closest('label').innerText.includes('专项训练'))-Number(a.closest('label').innerText.includes('专项训练'))).forEach(c=>c.click())")
  await click('预览路线（4）')
  await check("document.body.innerText.includes('确认创建')")
  assert.deepEqual(await goals(), [])
  await click('确认创建')
  await check("document.body.innerText.includes('已完成 0/4 步')")
  // 方向键只作用于当前目标的路线步骤，不能改变进度或进入编辑器。
  await tab.eval("document.querySelector('[aria-keyshortcuts~=ArrowRight]').focus()")
  await tab.key('ArrowRight')
  await check("document.activeElement === document.querySelectorAll('[aria-keyshortcuts~=ArrowRight]')[1]")
  await tab.key('ArrowLeft')
  await check("document.activeElement === document.querySelector('[aria-keyshortcuts~=ArrowRight]')")
  const [g] = await goals()
  assert.equal(g.goal.nodes.length, 4)
  assert.deepEqual(g.goal.nodes.find(n=>n.record.kind==='attempt').record, { kind:'attempt', id:attempt.id })
  assert.doesNotMatch(JSON.stringify(g), /private-|不可提前展示|原卡背面|two-sum|make\(chan/)
  await click('查看原卡')
  await check("document.body.innerText.includes('内部 ［…］') && !document.body.innerText.includes('不可提前展示')")
  await click('查看背面')
  await check("document.body.innerText.includes('不可提前展示') && document.body.innerText.includes('原卡背面')")
  await click('返回目标')
  await click('查看作答')
  await check("document.body.innerText.includes('关联的专项作答') && document.body.innerText.includes('独立通过')")
  await click('返回目标')
  await click('编辑路线')
  await click('从历史追加步骤')
  await check("document.body.innerText.includes('已关联') && [...document.querySelectorAll('label input[type=checkbox]')].filter(i=>i.checked && i.disabled).length===4")
  await tab.key('Escape')
  await click('取消')
  assert.equal((await post('goals/records', {})).total, 4)
  // 学习评分从另一请求撤回。目标保留弱引用，客户端应通过实时事件更新失效状态，继续改名、暂停不受影响。
  await app.api('DELETE', '/api/practice/card-reviews/' + review.id)
  await check("document.body.innerText.includes('记录已撤回')")
  await click('暂停')
  await check("document.body.innerText.includes('恢复目标')")
  assert.equal((await goals())[0].goal.nodes.length, 4)
  await click('恢复目标')
  await click('编辑路线')
  await check("document.body.innerText.includes('记录已撤回')")
  await tab.eval("[...document.querySelectorAll('button')].find(b=>b.innerText==='解除关联'&&b.parentElement.parentElement.innerText.includes('记录已撤回')).click()")
  await click('保存修订')
  await check("document.body.innerText.includes('编辑路线')")
  assert.equal((await goals())[0].goal.nodes.filter(n=>n.record).length, 3)
  assert.equal((await post('goals/records', {})).total, 3)
  // 路线重新排课后仍要指向同一来源。选择已交卷任务，避免测试依赖网络题库或同秒排序。
  await tab.eval("location.hash='#practice/today'")
  await click('采纳计划')
  await check("document.body.innerText.includes('打开关联记录')")
  const agenda = (await app.api('GET','/api/practice/study-day?device_zone=UTC')).json
  const original = agenda.agenda.plan.items.find(t=>agenda.records[t.id]?.kind==='submission')
  assert.ok(original,JSON.stringify([agenda.agenda.plan,agenda.records]))
  await check("[...document.querySelectorAll('li')].some(t=>t.innerText.includes('重做专项练习') && [...t.querySelectorAll('button')].some(b=>{if(b.innerText!=='开始')return false;b.click();return true}))")
  await click('保存并打开练习')
  await check("location.hash.startsWith('#practice/feedback:') && document.body.innerText.includes('关联的专项作答')")
  const [focus] = (await post('goals/records',{kind:'session'})).items
  assert.ok(focus.title.includes('重做专项练习'))
  await click('返回目标')
  await click('编辑路线')
  await click('从历史追加步骤')
  await check("document.body.innerText.includes('专注会话 · ')")
  await tab.eval("[...document.querySelectorAll('label')].find(l=>l.innerText.includes('专注会话 · ')).querySelector('input').click()")
  await click('加入草案（1）')
  await click('保存修订')
  await click('会话报告')
  await check("location.hash === '#practice/reports:" + focus.id + "' && document.body.innerText.includes('会话')")
  assert.equal((await goals())[0].goal.nodes.length,5)
  console.log('通过原记录隐私、交卷限制、草案、卡片遮挡、专项作答定位、撤回刷新、悬空引用、解除关联、今日专注和会话报告')
  browser.close()
}

try { await verify() }
finally {
  for (const child of children) child.kill()
  await sleep(400)
  rmSync(root, { recursive: true, force: true, maxRetries: 3 })
}
