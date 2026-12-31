#!/usr/bin/env node
// 用一次性数据目录及浏览器验证手机首访引导、目标偏好和接续学习。仅操作临时实例，退出后清理本次测试的数据和进程。
import assert from 'node:assert/strict'
import { mkdtempSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { sleep, startChrome, startDashbord } from './lib/e2e-harness.mjs'

const root = mkdtempSync(join(tmpdir(), 'practice-start-'))
const children = []

/** verify 无参数，返回异步验收任务。引导误写、专注设置错误、主操作异常或页面超时都会抛出断言错误。 */
async function verify() {
  const app = await startDashbord(resolve(process.argv[2] || 'bin/dashbord'), join(root, 'data'), children)
  const browser = await startChrome(process.env.CHROME || 'google-chrome-stable', root, children)
  const feature = (await app.api('GET', '/api/features')).json.find(f => f.id === 'practice')
  if (!feature.enabled) assert.equal((await app.api('PUT', '/api/features/practice', { enabled: true })).status, 200)
  const tab = await browser.tab(app.base + '/#practice/today', { width: 390, height: 844, wait: 1500 })
  /** check 接收浏览器表达式字符串，等待条件成立。超时显示末尾页面文本，便于复核异步加载问题。 */
  async function check(expr) {
    assert.ok(await tab.until(expr, 6500), expr + '\n' + await tab.eval('document.body.innerText.slice(-1000)'))
  }
  /** click 接收按钮文字，返回点击完成的异步任务。仅使用可见且可用的按钮，缺失时超时失败。 */
  async function click(label) {
    await check(`[...document.querySelectorAll('button,a')].some(b=>{if(!b.getClientRects().length||b.disabled||b.innerText.trim()!==${JSON.stringify(label)})return false;b.click();return true})`)
    await sleep(160)
  }
  /** choose 接收选择器字符串、选项下标和可选行号，触发真实表单的变更事件。无对应元素时抛出页面错误。 */
  async function choose(selector, index, row = 0) {
    await tab.eval(`(()=>{const el=document.querySelectorAll(${JSON.stringify(selector)})[${row}];el.selectedIndex=${index};el.dispatchEvent(new Event('change',{bubbles:true}))})()`)
    await sleep(150)
  }
  /** day 无参数，返回当前日计划。接口不可用时拒绝继续操作本轮临时实例。 */
  async function day() {
    const result = await app.api('GET', '/api/practice/study-day?device_zone=UTC')
    assert.equal(result.status, 200)
    return result.json
  }
  assert.equal((await day()).action.kind, 'start')
  await click('5 分钟练习')
  await check("document.body.innerText.includes('自由练习 · 写下一个问题并尝试回答') || document.body.innerText.includes('预计共 5 分钟')")
  await click('取消预览')
  assert.equal((await day()).agenda.plan, null)
  await click('创建首个目标')
  await click('下一步')
  await click('退出引导')
  await click('创建首个目标')
  await click('跳过引导，自由练习')
  await check("location.hash === '#practice/training'")
  // 核对真实点击命中，避免程序触发 click 绕过宿主浮窗遮挡或切页动画带来的错位。
  const more = await tab.eval(`(() => {
    const btn=document.querySelector('nav[aria-label="学习快捷导航"] button:last-child')
    const r=btn.getBoundingClientRect()
    return {x:r.left+r.width/2,y:r.top+r.height/2,hit:document.elementFromPoint(r.left+r.width/2,r.top+r.height/2)===btn}
  })()`)
  assert.equal(more.hit, true)
  await tab.click(more.x, more.y)
  await check("document.body.innerText.includes('更多学习入口')")
  await tab.key('Escape')
  await click('今日')
  await click('创建首个目标')
  await choose('[aria-label="当前基础"]', 2)
  await click('下一步')
  await click('5 分钟')
  await choose('[aria-label="偏好的专注方式"]', 3)
  await click('下一步')
  await click('手动规划')
  await click('进入目标编辑器')
  await click('取消')
  await click('使用示例模板')
  await click('进入目标编辑器')
  assert.equal((await day()).action.kind, 'start')
  await click('确认创建')
  await check("location.hash === '#practice/today' && document.body.innerText.includes('采纳计划')")
  const first = await day()
  assert.equal(first.agenda.plan, null)
  assert.equal(first.proposal.plan.budget, 5)
  assert.equal(first.goals[0].focus_mode, 'deep')
  assert.equal(first.proposal.plan.items[0].kind, 'route')
  assert.equal((await app.api('GET', '/api/practice/goals')).json.items[0].goal.assessment, 'familiar')
  await click('5 分钟练习')
  await click('采纳计划')
  await click('开始学习')
  await check("document.body.innerText.includes('保存并退出')")
  const session = (await day()).agenda.sessions[0]
  assert.equal(session.mode, 'deep')
  assert.equal(session.work, 5)
  await click('保存并退出')
  await check("document.body.innerText.includes('继续学习')")
  await tab.reload(1300)
  await click('继续学习')
  await click('完成任务')
  await check("document.body.innerText.includes('查看今日总结')")
  assert.equal((await day()).action.kind, 'summary')
  assert.equal((await day()).goals[0].done, 1)
  assert.equal(await tab.eval("document.body.innerText.includes('创建首个目标')"), false)
  console.log('通过手机引导退出、跳过、草案往返、五分钟首日预算、深度学习、刷新接续及完成总结')
  browser.close()
}

try { await verify() }
finally {
  for (const child of children) child.kill()
  await sleep(400)
  rmSync(root, { recursive: true, force: true, maxRetries: 3 })
}
