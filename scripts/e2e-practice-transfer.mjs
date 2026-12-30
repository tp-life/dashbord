#!/usr/bin/env node
// 用一次性数据目录及浏览器验证从错题到陌生变式、口述追问及复盘保存。仅操作临时实例，退出后清理本次测试的数据和进程。
import assert from 'node:assert/strict'
import { mkdtempSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { sleep, startChrome, startDashbord } from './lib/e2e-harness.mjs'

const root = mkdtempSync(join(tmpdir(), 'practice-transfer-'))
const children = []

/** verify 无参数，返回异步验收任务。面试选题、追问、复盘或页面超时都会抛出断言错误。 */
async function verify() {
  const disabled = process.argv.includes('--no-job')
  const app = await startDashbord(resolve(process.argv[2] || 'bin/dashbord'), join(root, 'data'), children, {
    DASHBORD_PRACTICE_DISABLED: disabled ? 'job' : '',
  })
  const browser = await startChrome(process.env.CHROME || 'google-chrome-stable', root, children)
  const feature = (await app.api('GET', '/api/features')).json.find((f) => f.id === 'practice')
  if (!feature.enabled) assert.equal((await app.api('PUT', '/api/features/practice', { enabled: true })).status, 200)

  /** check 接收浏览器表达式字符串，等待条件成立。超时显示末尾页面文本，便于复核异步加载问题。 */
  async function check(expr) {
    assert.equal(await tab.until(expr, 6500), true, expr + '\n' + (await tab.eval(`document.body.innerText.slice(-1000)`)))
  }
  /** click 接收按钮文字，返回点击完成的异步任务。仅使用可见且可用的按钮，缺失时超时失败。 */
  async function click(label) {
    await check(
      `[...document.querySelectorAll('button,a')].some(b=>{if(!b.getClientRects().length||b.disabled||b.innerText.trim()!==${JSON.stringify(label)})return false;b.click();return true})`,
    )
    await sleep(160)
  }
  const path = '/api/practice/problems/trapping-rain-water'
  assert.equal((await app.api('GET', path)).status, 200)
  const wrong = await app.api('POST', path + '/attempts', {
    grade: 'again',
    code: 'sensitive-source',
    notes: '私人思路 · 枚举每个位置两侧最高点 O(n²)',
  })
  assert.ok(wrong.json.id, wrong.text)
  const revised = await app.api('POST', path + '/attempts', { grade: 'hard', code: 'updated-source', notes: '左右前缀最大值 O(n)' })
  assert.ok(revised.json.id, revised.text)
  const desktop = process.argv.includes('--desktop')
  const tab = await browser.tab(app.base + '/#practice/mistakes', {
    width: desktop ? 1440 : 390,
    height: desktop ? 960 : 844,
    wait: 1300,
  })
  /** fill 接收字段标签与内容，返回模拟真实输入的任务。控件缺失或不接受键入时失败。 */
  async function fill(label, value) {
    await tab.eval(`(()=>{const el=document.querySelector('[aria-label="${label}"]');el.focus();el.select()})()`)
    await tab.type(value)
  }
  /** pick 接收下拉框标签和序号，返回选择完成任务，控件缺失则报错。 */
  async function pick(label, index) {
    await tab.eval(
      `(()=>{const el=document.querySelector('[aria-label="${label}"]');el.selectedIndex=${index};el.dispatchEvent(new Event('change',{bubbles:true}))})()`,
    )
    await sleep(200)
  }
  await click('对比历史解法')
  await check("document.body.innerText.includes('O(n²)') && document.body.innerText.includes('左右前缀最大值 O(n)')")
  await tab.key('Escape')
  await check("!document.body.innerText.includes('私人思路')")
  await click('动态规划专题')
  await click('练一道未开卷题')
  await check("document.body.innerText.includes('巡检七个相邻站点')")
  await fill('我的回答', '19')
  await click('基本掌握')
  await click('提交回答')
  await check("document.body.innerText.includes('各前缀最大收益')")
  if (disabled) {
    assert.equal(await tab.eval("document.body.innerText.includes('用本专题练面试')"), false)
    // 停用只禁止新写入，保留身份核对与历史读取。必须检查具体拒绝原因，避免普通参数错误造成假通过。
    const endpoint = '/api/practice/interviews/job-review'
    assert.equal((await app.api('GET', endpoint)).status, 200)
    const blocked = await app.api('POST', endpoint, {})
    assert.equal(blocked.status, 409)
    assert.equal(blocked.json.code, 'practice_extension_disabled')
    console.log('岗位面试停用后仍可交卷，隐藏转入入口并拒绝新写入')
    browser.close()
    return
  }
  await check("document.body.innerText.includes('陌生变式首练独立通过')")
  const report = (await app.api('GET', '/api/practice/training')).json
  const dp = report.patterns.find((p) => p.key === 'dp')
  assert.equal(dp.independent, 1)
  assert.equal(dp.proofs.length, 1)
  assert.equal(report.attempts[dp.proofs[0]].answer, '19')
  // 宽屏从专题回查同一凭据，窄屏从刚交卷的反馈进入面试。两条路径均不允许夹带代码或原作答。
  if (desktop) {
    await click('返回训练列表')
    await click('核对首练依据 · 1')
    await check("location.hash==='#practice/feedback:" + dp.proofs[0] + "'")
  }
  await click('用本专题练面试')
  await check("document.body.innerText.includes('来自动态规划专题')")
  assert.equal(await tab.eval("document.querySelector('[aria-label=训练类型]').value"), '算法')
  assert.match(await tab.eval("document.querySelector('[aria-label=指定面试题]').value"), /环形排列/)
  assert.equal(await tab.eval('location.hash'), '#practice/interview')
  await check('document.documentElement.scrollWidth<=window.innerWidth')
  await click('开始岗位面试')
  await fill('岗位面试回答', '按首尾是否可选拆成两段')
  await click('提交并追问')
  await fill('岗位面试回答', '先单独讨论长度为一的输入')
  await click('立即停止并复盘')
  assert.equal((await app.api('GET', '/api/practice/interviews')).json.items.length, 0)
  await pick('表达结构', 3)
  await pick('技术深度', 4)
  await pick('证据与权衡', 2)
  await fill('待加强考点', '动态规划')
  await fill('下一次改进', '补充基线和最坏情况')
  await check('document.documentElement.scrollWidth<=window.innerWidth')
  await click('确认保存至面试历史')
  await check("document.body.innerText.includes('岗位自评') && document.body.innerText.includes('补充基线和最坏情况')")
  const iv = (await app.api('GET', '/api/practice/interviews')).json.items[0]
  const record = await app.api('GET', '/api/practice/interviews/' + iv.id)
  assert.equal(record.json.messages.length, 4)
  assert.match(record.text, /环形排列/)
  assert.match(record.text, /单独讨论/)
  assert.doesNotMatch(record.text, /sensitive-source|updated-source|私人思路|左右前缀最大值|巡检七个相邻站点|各前缀最大收益/)
  assert.ok(!record.text.includes(wrong.json.id) && !record.text.includes(dp.proofs[0]))
  console.log('通过错题、陌生变式、面试追问与复盘回读')
  browser.close()
}
try {
  await verify()
} finally {
  for (const child of children) child.kill()
  await sleep(400)
  rmSync(root, { recursive: true, force: true, maxRetries: 3 })
}
