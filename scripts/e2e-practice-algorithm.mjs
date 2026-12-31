#!/usr/bin/env node
// 用一次性数据目录及浏览器验证算法回放、历史对照与初次开卷。仅操作临时实例，退出后清理本次测试的数据和进程。
import { randomUUID } from 'node:crypto'
import assert from 'node:assert/strict'
import { mkdtempSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { sleep, startChrome, startDashbord } from './lib/e2e-harness.mjs'

const root = mkdtempSync(join(tmpdir(), 'practice-algorithm-'))
const children = []

/** verify 无参数，返回异步验收任务。演算错误、解法泄露、开卷冲突或页面超时都会抛出断言错误。 */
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
  /** post 接收模块路径和请求对象，返回临时实例的 JSON 回执。非成功状态立即中止，不能在真实数据目录运行。 */
  async function post(path, body) {
    const res = await app.api('POST', '/api/practice/' + path, body)
    assert.ok(res.status >= 200 && res.status < 300, path + ' ' + JSON.stringify(res.json))
    return res.json
  }

  const path = 'problems/trapping-rain-water'
  // 使用内置题库中的多标签题，必须按真实的动态规划标签推荐，而不是依赖手动选择的默认值。
  assert.equal((await app.api('GET', '/api/practice/' + path)).status, 200)
  const a = await post(path + '/attempts', { grade: 'again', code: 'begin\nfirst-private', notes: '首次尝试' })
  const b = await post(path + '/attempts', { grade: 'hard', code: 'begin\nsecond-private', notes: '改进记录' })
  const hidden = await post(path + '/attempts', { mode: 'interview', grade: 'again', code: 'secret-interview' })
  const results = '/api/practice/' + path + '/solutions'
  const index = (await app.api('GET', results)).json
  assert.equal(index.items.length, 2)
  assert.doesNotMatch(JSON.stringify(index), /private|secret-interview|首次尝试|改进记录/)
  const headers = { 'X-Practice-Scope': index.scope }
  assert.equal((await app.api('GET', results + '?left=' + a.id + '&right=' + b.id, undefined, { 'X-Practice-Scope': 'expired' })).status, 403)
  assert.equal((await app.api('GET', results + '?left=' + a.id + '&right=' + hidden.id, undefined, headers)).status, 409)
  assert.equal((await app.api('GET', results + '?left=' + b.id + '&right=' + b.id, undefined, headers)).status, 400)
  const desktop = process.argv.includes('--desktop')
  const tab = await browser.tab(app.base + '/#practice/mistakes', { width: desktop ? 1440 : 390, height: desktop ? 960 : 844, wait: 1450 })
  await click('对比历史解法')
  await check("document.body.innerText.includes('新增 1 行 · 移除 1 行') && document.body.innerText.includes('改进记录')")
  await check("!document.body.innerText.includes('secret-interview')")
  await click('并排查看原文')
  await check("document.body.innerText.includes('first-private') && document.body.innerText.includes('second-private')")
  await tab.key('Escape')
  await check("!document.body.innerText.includes('first-private')")
  await click('动态规划专题')
  // 同一组用户输入，两个算法必须给出相同结果，切换时第一步不保留上一个答案。
  for (const [name, result] of [['动态规划','最大收益 14'],['二分查找','首个满足位置 1'],['滑动窗口','最大连续和 -5'],['插入排序','升序 1，2，2，4，5'],['图的广度优先搜索','最少边数 3'],['链表双指针','中点 #3 · 值 3'],['二叉树路径','根到叶最大和 12']]) {
    await click(name)
    for (const kind of ['朴素解法','优化解法']) {
      await click(kind)
      await check('!document.body.innerText.includes(' + JSON.stringify(result) + ')')
      await click('看结果')
      await check('document.body.innerText.includes(' + JSON.stringify(result) + ')')
    }
    await check('document.documentElement.scrollWidth <= innerWidth')
  }
  await click('动态规划')
  await click('练一道未开卷题')
  await check("document.body.innerText.includes('巡检七个相邻站点') && !!document.querySelector('[aria-label=我的回答]')")
  const board = (await app.api('GET', '/api/practice/training')).json
  assert.equal(board.patterns.find(p => p.key === 'dp').fresh.length, 2)
  assert.doesNotMatch(JSON.stringify(board), /各前缀最大收益|比较选末站/)
  await tab.eval("document.querySelector('[aria-label=我的回答]').focus()")
  await tab.type('19')
  await click('基本掌握')
  await click('提交回答')
  await check("document.body.innerText.includes('各前缀最大收益')")
  await check('document.documentElement.scrollWidth <= innerWidth')
  const done = (await app.api('GET', '/api/practice/training')).json.patterns.find(p => p.key === 'dp')
  assert.equal(done.independent, 1)
  assert.equal(done.completed, 1)
  await click('返回训练列表')
  await click('随机抽三题')
  await click('开始混合练习')
  await check("document.body.innerText.includes('跨专题随机练习 · 1 / 3')")
  await click('保存并暂停')
  await click('开始本周挑战 · 10 分钟')
  await check("document.body.innerText.includes('限时考试') && document.body.innerText.includes('1 / 4')")
  await check("![...document.querySelectorAll('button')].some(b=>b.innerText==='看答案'||b.innerText==='看提示')")
  const current = (await app.api('GET', '/api/practice/training')).json
  assert.equal(current.patterns, null)
  assert.equal(current.weekly, undefined)
  assert.equal((await app.api('GET', results)).status, 409)
  assert.equal((await app.api('GET', results + '?left=' + a.id + '&right=' + b.id, undefined, headers)).status, 409)
  await click('保存并暂停')
  assert.equal((await app.api('GET', results)).status, 409)
  console.log('通过' + (desktop ? '桌面' : '手机') + '历史解法隔离、七种算法双解回放、未开卷题提交与解析、随机练习和周赛限制')
  browser.close()
}

try { await verify() }
finally {
  for (const child of children) child.kill()
  await sleep(400)
  rmSync(root, { recursive: true, force: true, maxRetries: 3 })
}
