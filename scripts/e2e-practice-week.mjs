#!/usr/bin/env node
// 独立临时工作台验证今日趋势，使用实际训练事件触发更新，不向个人学习库写入任何记录。
import { randomUUID } from 'node:crypto'
import assert from 'node:assert/strict'
import { mkdtempSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { sleep, startChrome, startDashbord } from './lib/e2e-harness.mjs'

const root = mkdtempSync(join(tmpdir(), 'practice-week-'))
const children = []

/** verify 无参数，异步核对小样本、实时更新、按日浏览、考试暂停与原作答回访。响应、界面或隔离不符时抛出断言错误。 */
async function verify() {
  const app = await startDashbord(resolve(process.argv[2] || 'bin/dashbord'), join(root, 'data'), children)
  const browser = await startChrome(process.env.CHROME || 'google-chrome-stable', root, children)
  const feature = (await app.api('GET', '/api/features')).json.find(f => f.id === 'practice')
  if (!feature.enabled) assert.equal((await app.api('PUT', '/api/features/practice', { enabled: true })).status, 200)
  /** send 接收专项命令 command，返回本次操作号。通过正式 HTTP 入口提交，失败时显示服务端校验结果。 */
  async function send(command) {
    const id = randomUUID()
    const response = await app.api('POST', '/api/practice/training', { id, ...command })
    assert.equal(response.status, 200, response.text)
    return id
  }
  const item = await send({ action: 'exercise', exercise: { kind: 'blank', prompt: '统计验收练习', key: '271828', reason: '私有参考依据', hint: '数字' } })
  const set = { title: '一题练习', mode: 'strict', scene: '计数', items: [item] }
  /** answer 接收答题字符串 value，异步开卷并交卷。返回作答号，失败向上传播。 */
  async function answer(value) {
    const base = await send({ action: 'start', set })
    return send({ action: 'submit', base, answer: value, raw: 'good' })
  }
  for (let i = 0; i < 4; i++) await answer(i ? '271828' : '错误样本')
  const path = '/api/practice/study-week?device_zone=Asia%2FShanghai'
  const before = await app.api('GET', path)
  assert.equal(before.json.today.zone, 'Asia/Shanghai')
  assert.equal(before.json.weeks[1].verified, 4)
  assert.doesNotMatch(before.text, /271828|私有参考依据|错误样本|统计验收练习/)
  const desktop = process.argv.includes('--desktop')
  const t = await browser.tab(app.base + '/#practice/today', { width: desktop ? 1366 : 390, height: 844, wait: 1400 })
  /** check 接收布尔表达式 expr，异步等待页面刷新。超时保护只输出临时页面，避免无限轮询。 */
  async function check(expr) {
    assert.equal(await t.until(expr, 9000), true, expr + ' ' + (await t.eval('document.body.innerText.slice(-1200)')))
  }
  /** click 接收按钮标题 text，异步触发一次可见按钮。不存在或被禁用时抛出断言错误。 */
  async function click(text) {
    await check(`[...document.querySelectorAll('button')].some(b=>{if(!b.getClientRects().length||b.disabled||b.innerText.trim()!==${JSON.stringify(text)})return false;b.click();return true})`)
    await sleep(180)
  }
  await check("document.body.innerText.includes('样本不足') && document.body.innerText.includes('独立通过 3 / 已核验 4')")
  await check("document.querySelectorAll('[aria-label=每日学习趋势] button').length===7 && document.documentElement.scrollWidth<=innerWidth+1")
  // 两处偏好使用同一份修订历史，整理今日页和恢复默认均不能清除已置顶的入口。
  const navPath = '/api/practice/navigation'
  assert.equal((await app.api('POST', navPath, { id: randomUUID(), changes: { 'entry.goals': { value: 'pinned' } } })).status, 200)
  await click('整理布局')
  await check("document.querySelector('[aria-label=上移学习趋势与成果]')!==null")
  await t.eval("document.querySelector('[aria-label=上移学习趋势与成果]').click()")
  await check("[...document.querySelectorAll('label')].some(l=>{if(l.innerText.trim()!=='今日推荐')return false;l.click();return true})")
  await click('保存布局')
  await check("document.body.innerText.includes('每日趋势') && !document.body.innerText.includes('今日推荐（')")
  await t.reload(1100)
  await check("document.body.innerText.includes('今日题目进度') && document.body.innerText.includes('每日趋势') && document.body.innerText.indexOf('每日趋势')<document.body.innerText.indexOf('今日题目进度') && !document.body.innerText.includes('今日推荐（')")
  const fields = (await app.api('GET', navPath)).json.fields
  assert.equal(fields['today.problems'].value, 'hidden')
  assert.equal(fields['today.order'].value, 'advice,week,progress,pending,problems,reading')
  await click('整理布局')
  await click('恢复默认')
  await click('取消')
  assert.equal((await app.api('GET', navPath)).json.fields['today.problems'].value, 'hidden')
  await click('整理布局')
  await click('恢复默认')
  await click('保存布局')
  await check("document.body.innerText.includes('今日推荐（')")
  await t.reload(1000)
  await check("document.body.innerText.includes('今日推荐（') && document.body.innerText.indexOf('每日趋势')>document.body.innerText.indexOf('今日题目进度')")
  assert.equal((await app.api('GET', navPath)).json.fields['entry.goals'].value, 'pinned')
  // 模拟另一个窗口同时调整排序。当前编辑器保留草稿，不能无提示覆盖别处提交的版本。
  await click('整理布局')
  await t.eval("document.querySelector('[aria-label=上移学习趋势与成果]').click()")
  const previous = (await app.api('GET', navPath)).json.fields['today.order'].base
  assert.equal((await app.api('POST', navPath, { id: randomUUID(), changes: { 'today.order': { base: previous, value: 'problems,week' } } })).status, 200)
  await check("document.body.innerText.includes('其他页面已调整布局')")
  await click('保存布局')
  await check("document.body.innerText.includes('布局未保存') || document.body.innerText.includes('已在别处修改')")
  assert.equal((await app.api('GET', navPath)).json.fields['today.order'].value, 'problems,week')
  await click('放弃调整，载入最新')
  await check("document.querySelector('[aria-label=上移今日推荐]')?.disabled && !document.body.innerText.includes('放弃调整，载入最新')")
  await click('恢复默认')
  await click('保存布局')
  await check("!document.body.innerText.includes('整理今日学习')")
  console.log('通过排序、显隐、取消、刷新、并发版本核对和恢复默认，侧栏偏好未改变')
  const settings = (await app.api('GET','/api/practice/settings')).json.settings
  assert.equal((await app.api('PUT','/api/practice/settings',{ settings: { ...settings, density: 'compact' } })).status, 200)
  await check("!document.querySelector('[aria-label=每日学习趋势]') && !document.body.innerText.includes('今日推荐（')")
  assert.equal((await app.api('PUT','/api/practice/settings',{ settings })).status, 200)
  await check("document.querySelector('[aria-label=每日学习趋势]')!==null")
  // 仅让最新的趋势刷新失败。读失败应明确标出旧数据的时间，重试后才能显示新比率。
  await t.eval("(()=>{const original=window.fetch;window.fetch=(input,...args)=>String(input?.url??input).includes('/study-week')?Promise.resolve(new Response('{}',{status:503})):original.call(window,input,...args);window.restoreWeek=()=>{window.fetch=original}})()")
  await answer('271828')
  await check("document.body.innerText.includes('上次更新') && document.body.innerText.includes('独立通过 3 / 已核验 4')")
  await t.eval("window.restoreWeek()")
  await click('重新读取趋势')
  await check("document.body.innerText.includes('80.0%') && document.body.innerText.includes('独立通过 4 / 已核验 5')")
  await t.eval("(()=>{const e=document.querySelector('[aria-label=趋势指标]');e.value='passed';e.dispatchEvent(new Event('change',{bubbles:true}))})()")
  await check("[...document.querySelectorAll('[aria-label=每日学习趋势] button')].some(b=>{if(!b.ariaLabel.includes('独立通过 4 次'))return false;b.click();return true})")
  await check("document.body.innerText.includes('当日成果') && document.body.innerText.includes('统计验收练习')")
  await click('查看整周')
  await click('上周')
  await check("document.body.innerText.includes('上周全周') && !document.body.innerText.includes('80.0%')")
  await click('本周')
  await check("document.body.innerText.includes('80.0%')")
  console.log('通过小样本保护、实时刷新、双周切换和日期明细')
  const exam = await send({ action: 'start', set: { ...set, mode: 'exam', minutes: 5 } })
  const held = (await app.api('GET', path)).json
  assert.ok(held.hold && !held.weeks)
  await check("document.body.innerText.includes('交卷后可查看学习趋势') && !document.querySelector('[aria-label=每日学习趋势]') && !document.body.innerText.includes('80.0%')")
  await send({ action: 'submit', base: exam, answer: '271828', raw: 'easy' })
  await check("document.body.innerText.includes('83.3%') && [...document.querySelectorAll('a')].some(a=>{if(!a.hash.startsWith('#practice/feedback:'))return false;a.click();return true})")
  await check("document.body.innerText.includes('关联的专项作答') && document.body.innerText.includes('统计验收练习')")
  assert.equal((await app.api('GET','/api/practice/reports')).json.reports.length,0)
  console.log('通过考试暂停展示、交卷后恢复及成果回访，未自动生成报告')
  const id = randomUUID()
  const goal = { title: '目标进度回访', subject: '数学', minutes: 15, status: 'active', criteria: '能闭卷完成',
    nodes: [{ id: randomUUID(), title: '独立解答', minutes: 10 }] }
  assert.equal((await app.api('POST', '/api/practice/goals', { id, operation: id, goal })).status, 200)
  await t.navigate(app.base + '/#practice/today', 1000)
  await check("[...document.querySelectorAll('summary')].some(b=>{if(!b.innerText.includes('目标进度'))return false;b.click();return true})")
  await check("[...document.querySelectorAll('a')].some(a=>{if(a.innerText!=='目标进度回访'||!a.getClientRects().length)return false;a.click();return true})")
  await check(`location.hash==='#practice/goals:${id}' && document.body.innerText.includes('查看全部目标') && document.body.innerText.includes('目标进度回访')`)
  console.log('通过从今日进度打开指定目标')
  browser.close()
}

try { await verify() }
finally {
  // 只回收本脚本创建的临时工作台和浏览器，等待进程释放目录后再清理。
  for (const child of children) child.kill()
  await sleep(450)
  rmSync(root, { recursive: true, force: true, maxRetries: 3 })
}
