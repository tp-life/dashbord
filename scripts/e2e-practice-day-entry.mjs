#!/usr/bin/env node
/** 在单独工作区检查跳过引导、恢复已有学习记录、建议显隐和空计划。全程不请求外部模型或仓库。 */
import assert from 'node:assert/strict'
import { randomUUID } from 'node:crypto'
import { mkdtempSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { sleep, startChrome, startDashbord } from './lib/e2e-harness.mjs'

const root = mkdtempSync(join(tmpdir(), 'practice-day-entry-'))
const children = []

/** verify 无参数。异步返回验收结果。写入被拒、焦点丢失、误建计划或超时时抛错。 */
async function verify() {
  const app = await startDashbord(resolve(process.argv[2] || 'bin/dashbord'), join(root, 'data'), children)
  const browser = await startChrome(process.env.CHROME || 'google-chrome-stable', root, children)
  const feature = (await app.api('GET', '/api/features')).json.find((f) => f.id === 'practice')
  if (!feature.enabled) assert.equal((await app.api('PUT', '/api/features/practice', { enabled: true })).status, 200)
  const tab = await browser.tab(app.base + '/#practice/today', { width: 1366, height: 900, wait: 1200 })

  /** wait 接收浏览器表达式 expr（字符串），返回等待任务。超时抛出当前页面诊断。 */
  async function wait(expr) {
    assert.ok(await tab.until(expr, 8500), expr + '\n' + (await tab.eval('document.body.innerText.slice(-1000)')))
  }
  /** click 接收按钮或链接文字 label（字符串），异步触发一次可见操作。找不到控件时抛错。 */
  async function click(label) {
    await wait(
      `[...document.querySelectorAll('button,a')].some(el=>{if(!el.getClientRects().length||el.disabled||el.innerText.trim()!==${JSON.stringify(label)})return false;el.click();return true})`,
    )
    await sleep(130)
  }
  /** request 接收学习接口路径 path（字符串）及可选参数 body（对象）。返回响应对象，拒绝请求时抛错。 */
  async function request(path, body) {
    const res = await app.api(body ? 'POST' : 'GET', '/api/practice/' + path, body)
    assert.equal(res.status, 200, res.text)
    return res.json
  }
  await click('创建首个目标')
  await click('跳过引导，自由练习')
  await wait("location.hash==='#practice/training'")
  assert.equal((await request('goals')).items.length, 0)
  // 在输入法组合态下，方向键只供选词。普通输入则可通过方向键和回车进入结果。
  const search = "document.querySelector('[data-study-nav=sidebar] [aria-label=搜索学习入口]')"
  await tab.eval(search + '.focus()')
  await tab.type('源码研究')
  await wait("document.body.innerText.includes('回车打开')")
  await tab.eval(
    "document.activeElement.dispatchEvent(new KeyboardEvent('keydown',{key:'ArrowDown',bubbles:true,isComposing:true}))",
  )
  await wait('document.activeElement===' + search)
  await tab.key('ArrowDown', 120)
  await wait("document.activeElement.innerText.includes('源码研究')")
  await tab.key('Escape', 120)
  await wait('document.activeElement===' + search)
  await tab.key('ArrowUp', 120)
  await tab.key('Enter', 200)
  await click('新建研究任务')
  await click('填入 Redis SET 手写示例')
  await click('保存研究任务')
  await wait("document.body.innerText.includes('setGenericCommand')")
  await tab.eval("location.hash='practice/today'")
  await tab.reload(1200)
  await wait("document.body.innerText.includes('采纳计划')&&!document.body.innerText.includes('创建首个目标')")
  const today = 'study-day?device_zone=UTC'
  assert.notEqual((await request(today)).action.kind, 'start')
  assert.equal((await request('goals')).items.length, 0)

  // 让真实的错题触发本地建议，隐藏后刷新检查。不能用测试替身直接修改界面状态。
  const items = (await request('training')).starter.slice(0, 1)
  const base = await request('training', {
    id: randomUUID(),
    action: 'start',
    set: { title: '独立训练', mode: 'strict', scene: '基础', items },
  })
  await request('training', { id: randomUUID(), action: 'submit', base: base.id, answer: 'A', raw: 'good' })
  await tab.reload(1100)
  await wait("document.querySelector('[data-study-fallback=today]')?.innerText.includes('核对错因后再独立复测')")
  await click('整理布局')
  await wait("[...document.querySelectorAll('label')].some(l=>{if(l.innerText.trim()!=='学习建议')return false;l.click();return true})")
  await click('保存布局')
  await wait("!document.querySelector('[data-study-fallback=today]')")
  await tab.reload(1100)
  await wait("document.body.innerText.includes('采纳计划')&&!document.querySelector('[data-study-fallback=today]')")
  // 休假不阻止手动安排。五分钟提议与自由输入均应先预览，取消后仍然没有正式计划。
  await request('review/break', { id: randomUUID(), mode: 'pause', zone: 'UTC', parents: [], cards: 2, problems: 1 })
  await tab.reload(1200)
  await wait("document.body.innerText.includes('休假期间不自动派题')")
  assert.equal((await request(today)).empty_source, 'paused')
  await click('安排自由学习')
  await wait("document.activeElement.ariaLabel==='自由学习内容'")
  await tab.type('独立复盘')
  await click('加入计划')
  await click('取消预览')
  await click('5 分钟练习')
  await wait("document.body.innerText.includes('短时自测') || document.body.innerText.includes('写下一个问题并尝试回答')")
  await click('取消预览')
  assert.equal((await request(today)).agenda.plan, null)
  browser.close()
  console.log('通过首访跳过、组合输入、方向键与回车、研究记录重开、建议显隐、休假自由学习和五分钟预览')
}
try {
  await verify()
} finally {
  for (const child of children) child.kill()
  await sleep(400)
  rmSync(root, { recursive: true, force: true, maxRetries: 3 })
}
