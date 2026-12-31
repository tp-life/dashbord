#!/usr/bin/env node
// 在临时数据目录运行工作台与 Chrome，验证学习重练在离线、刷新与跨页面接续时只计一次正式成绩。
import assert from 'node:assert/strict'
import { mkdtempSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { sleep, startChrome, startDashbord } from './lib/e2e-harness.mjs'

const root = mkdtempSync(join(tmpdir(), 'practice-relearn-'))
const children = []
const chrome = process.env.CHROME || 'google-chrome-stable'
const binary = resolve(process.argv[2] || 'bin/dashbord')
const pending = "Object.keys(localStorage).filter(k=>k.startsWith('practice.rating.v1.'))"

/** verify 无参数，在一次性实例中创建一张卡，按实际页面操作并读取服务端布局。异步完成，任一断言失败即抛错。 */
async function verify() {
  const app = await startDashbord(binary, join(root, 'data'), children)
  const browser = await startChrome(chrome, root, children)
  const feature = (await app.api('GET', '/api/features')).json.find(f => f.id === 'practice')
  if (!feature.enabled) assert.equal((await app.api('PUT', '/api/features/practice', { enabled: true })).status, 200)
  for (const front of ['验证卡甲']) {
    const result = await app.api('POST', '/api/practice/cards', { front, back: '离线答案', kind: 'qa', status: 'active' })
    assert.ok(result.status < 300, result.text)
  }
  const t = await browser.tab(app.base + '/#home', { wait: 1800 })
  /** check 接收浏览器表达式 expr，等待页面完成异步刷新，返回真值。超时仅输出本次模拟页的可见文字。 */
  async function check(expr) {
    if (process.env.PRACTICE_TRACE) console.log(new Date().toISOString(), expr.slice(0,150))
    const result = await t.until(expr, 7000)
    assert.equal(result, true, expr + ' ' + (await t.eval('document.body.innerText.slice(-900)')))
  }
  /** click 接收按钮标题 text，按可见文本触发一次点击并等待过渡。不存在时失败，避免误以为已保存。 */
  async function click(text) {
    const value = JSON.stringify(text)
    await check(`(()=>{const b=[...document.querySelectorAll('button')].find(x=>x.textContent.trim()===${value} && !x.disabled);if(!b)return false;b.click();return true})()`)
    await sleep(400)
  }
  /** verifyCount 接收预期重练数 n 和正式评分数 total，读取独立服务端投影。未确认或重复计分时失败。 */
  async function verifyCount(n, total = 1) {
    await check(pending + '.length===0')
    const queue = (await app.api('GET', '/api/practice/review')).json
    assert.equal(queue.relearn.length, n)
    assert.equal((await app.api('GET','/api/practice/stats')).json.total_card_revs, total)
    if (n) assert.equal(queue.relearn[0].schedule.total_count, 1)
  }
  try {
    // 首页按可视区域挂载组件，首次加载和刷新后都需滚到卡片，才能验证实际评分操作。
    await t.eval(`document.querySelector('[aria-label="正在加载快速复习"]')?.scrollIntoView({block:'center'})`)
    await click('显示答案')
    await t.offline(true)
    await click('忘了')
    await check("document.body.innerText.includes('第 1 次重练')")
    await click('显示答案')
    await click('还没记住')
    await check(pending + ".length===2 && " + pending + ".every(k=>!localStorage[k].includes('repeat')&&!localStorage[k].includes('离线答案'))")
    await t.offline(false)
    await verifyCount(1)
    await t.reload(900)
    await t.eval(`document.querySelector('[aria-label="正在加载快速复习"]')?.scrollIntoView({block:'center'})`)
    await check("document.body.innerText.includes('第 2 次重练')")
    await t.navigate(app.base + '/#practice/review:cards', 1100)
    await check("document.body.innerText.includes('第 2 次重练') && !document.body.innerText.includes('离线答案')")
    await click('显示答案（空格）')
    await click('2记住了')
    await verifyCount(0)
    await click('撤销')
    await verifyCount(1)
    await t.reload(900)
    await check("document.body.innerText.includes('第 2 次重练')")
    await click('显示答案（空格）')
    await t.offline(true)
    await click('2记住了')
    await check(pending + '.length===1')
    // 直接关闭页面，另开首页。必须还原之前的完成操作，不能靠新标签的内存状态通过。
    await t.close()
    const home = await browser.tab(app.base + '/#home', { wait: 1500 })
    await home.eval(`document.querySelector('[aria-label="正在加载快速复习"]')?.scrollIntoView({block:'center'})`)
    assert.equal(await home.until(pending + ".length===0 && document.body.innerText.includes('暂无待复习卡片')", 7000), true)
    assert.equal((await app.api('GET','/api/practice/review')).json.relearn.length, 0)
    assert.equal((await app.api('GET','/api/practice/stats')).json.total_card_revs, 1)
    console.log('重练离线补交、刷新、跨页接续、撤销及正式次数验证通过')
  } finally { browser.close() }
}

try { await verify() }
finally {
  // 只结束本脚本启动的进程，不接触用户工作台或默认 Chrome 配置。
  for (const child of children) child.kill()
  await sleep(450)
  rmSync(root, { recursive: true, force: true, maxRetries: 3 })
}
