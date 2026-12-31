#!/usr/bin/env node
// 用一次性数据目录及浏览器验证命令面板、番茄钟和快捷制卡。仅操作临时实例，退出后清理本次测试的数据和进程。
import assert from 'node:assert/strict'
import { mkdtempSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { sleep, startChrome, startDashbord } from './lib/e2e-harness.mjs'

const root = mkdtempSync(join(tmpdir(), 'practice-shortcuts-'))
const children = []

/** verify 无参数，返回异步验收任务。命令缺失、专注设置错误、草案误写或页面超时都会抛出断言错误。 */
async function verify() {
  const app = await startDashbord(resolve(process.argv[2] || 'bin/dashbord'), join(root, 'data'), children)
  const browser = await startChrome(process.env.CHROME || 'google-chrome-stable', root, children)
  const feature = (await app.api('GET', '/api/features')).json.find(f => f.id === 'practice')
  if (!feature.enabled) assert.equal((await app.api('PUT', '/api/features/practice', { enabled: true })).status, 200)
  const tab = await browser.tab(app.base + '/#practice/today', { width: 1240, height: 840, wait: 1500 })
  /** check 接收浏览器表达式字符串，等待条件成立。超时显示末尾页面文本，便于复核异步加载问题。 */
  async function check(expr) {
    assert.equal(await tab.until(expr, 6500), true, expr + '\n' + await tab.eval('document.body.innerText.slice(-1000)'))
  }
  /** click 接收按钮文字，返回点击完成的异步任务。仅使用可见且可用的按钮，缺失时超时失败。 */
  async function click(label) {
    await check(`[...document.querySelectorAll('button,a')].some(b=>{if(!b.getClientRects().length||b.disabled||b.innerText.trim()!==${JSON.stringify(label)})return false;b.click();return true})`)
    await sleep(160)
  }
  /** command 接收命令名称，返回选择命令的异步任务。仅通过可见面板执行，无匹配项或面板未打开则失败。 */
  async function command(name) {
    await tab.combo('k', 2)
    await check("!!document.querySelector('[aria-label=快捷搜索与跳转] input')")
    await tab.eval("document.querySelector('[aria-label=快捷搜索与跳转] input').focus()")
    await tab.type(name)
    await check(`[...document.querySelectorAll('[aria-label=快捷搜索与跳转] [role=option]')].some(o=>{if(!o.textContent.includes(${JSON.stringify(name)}))return false;o.click();return true})`)
    await sleep(300)
  }
  /** day 无参数，读取临时工作台的当前安排和会话，返回投影对象。服务不可用时测试失败。 */
  async function day() { return (await app.api('GET', '/api/practice/study-day?device_zone=UTC')).json.agenda }
  // 专业入口只导航，不自动开场、启动运行器或访问仓库内容。
  await command('定制岗位面试')
  await check(`!!document.querySelector('[aria-label="面试岗位"]') && document.body.innerText.includes('开始岗位面试')`)
  await command('编程实验室')
  await check("location.hash==='#practice/lab' && document.body.innerText.includes('main.go')")
  await command('源码研究')
  await check("location.hash==='#practice/research' && document.body.innerText.includes('新建研究任务')")
  await command('快速制卡')
  await check("document.body.innerText.includes('新建知识卡片') && !!document.querySelector('textarea')")
  await click('取消')
  await command('随机题')
  await check("location.hash==='#practice/problems' && (document.body.innerText.includes('随机一题') || document.body.innerText.includes('题库是空的'))")
  await tab.eval("location.hash='#practice/goals'")
  await click('掌握 Go 并发')
  await click('确认创建')
  await check("document.body.innerText.includes('已完成 0/4 步')")
  await command('知识检索')
  await check("!!document.querySelector('[aria-label=检索知识点]')")
  await tab.eval("document.querySelector('[aria-label=检索知识点]').focus()")
  await tab.type('go CHANNEL')
  await check("document.body.innerText.includes('找到 1 个知识点')")
  await check("[...document.querySelectorAll('[role=dialog] button')].some(b=>{if(!b.innerText.includes('Channel 关闭规则'))return false;b.click();return true})")
  await check("document.body.innerText.includes('查看掌握度与依据')")
  await command('25 分钟专注')
  await click('添加 25 分钟自由专注到草案')
  assert.equal((await day()).plan, null)
  // 每日推荐与自由专注可能合计超过初始预算，不能因命令面板添加而自动授权超时。
  if (await tab.eval("document.body.innerText.includes('允许本次超时')")) {
    assert.ok(await tab.eval("[...document.querySelectorAll('button')].some(b=>b.innerText==='采纳计划'&&b.disabled)"))
    await click('90 分')
  }
  await click('采纳计划')
  await check("document.body.innerText.includes('开始 25 分钟自由专注')")
  assert.equal((await day()).sessions.length,0)
  await command('25 分钟专注')
  await check("[...document.querySelectorAll('button')].some(b=>{if(b.innerText!=='开始专注'||!b.parentElement.innerText.includes('自由专注'))return false;b.click();return true})")
  await check("document.body.innerText.includes('正在专注')")
  const [session] = (await day()).sessions
  assert.deepEqual([session.mode,session.work,session.rest],['pomodoro',25,5])
  await click('暂停')
  await click('休息 5 分钟')
  await check("document.body.innerText.includes('正在休息')")
  await click('保存并退出')
  await check("document.body.innerText.includes('累计学习') && document.body.innerText.includes('本次会话报告')")
  await click('25 分钟专注')
  await check("document.body.innerText.includes('已有停点沿用原计时方式') && ![...document.querySelectorAll('button')].some(b=>b.innerText==='开始专注'&&b.parentElement.innerText.includes('自由专注'))")
  await click('取消')
  await click('继续学习')
  await click('完成任务')
  await check("document.body.innerText.includes('已完成 · 自由专注') && document.body.innerText.includes('累计学习')")
  assert.equal((await day()).sessions.length,1)
  console.log('通过命令面板制卡、随机题入口、知识检索、专注草案、暂停休息、摘要和会话接续')
  browser.close()
}

try { await verify() }
finally {
  for (const child of children) child.kill()
  await sleep(400)
  rmSync(root, { recursive: true, force: true, maxRetries: 3 })
}
