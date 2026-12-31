#!/usr/bin/env node
// 在临时工作区验收学习导航。只访问本次启动的服务，结束时清理浏览器和工作区。
import assert from 'node:assert/strict'
import { mkdtempSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { sleep, startChrome, startDashbord } from './lib/e2e-harness.mjs'

const root = mkdtempSync(join(tmpdir(), 'practice-nav-'))
const children = []

/** verify 无参数，异步核对桌面与手机导航。路由、按钮、保存或响应式布局不符时报告失败。 */
async function verify() {
  const app = await startDashbord(resolve(process.argv[2] || 'bin/dashbord'), join(root, 'data'), children)
  const browser = await startChrome(process.env.CHROME || 'google-chrome-stable', root, children)
  const feature = (await app.api('GET', '/api/features')).json.find(f => f.id === 'practice')
  if (!feature.enabled) assert.equal((await app.api('PUT', '/api/features/practice', { enabled: true })).status, 200)
  let tab = await browser.tab(app.base + '/#practice/today', { wait: 1200 })
  const sidebar = 'document.querySelector("[data-study-nav=sidebar]")'
  const more = 'document.querySelector("[data-study-nav=more]")'
  /** check 接收浏览器断言字符串，返回异步等待任务。超时附上可见文字，避免把脚本异常当作成功。 */
  async function check(expr) {
    assert.equal(await tab.until(expr, 5500), true, expr + '\n' + await tab.eval('document.body.innerText.slice(0,700)'))
  }
  /** click 接收按钮文字或无障碍名称以及可选容器表达式，只点击可见按钮。超时抛出错误，无业务返回值。 */
  async function click(label, container = 'document') {
    await check(`[...${container}.querySelectorAll('button')].some(b=>{if(!b.getClientRects().length||b.disabled||![b.ariaLabel,b.innerText.trim()].includes(${JSON.stringify(label)}))return false;b.click();return true})`)
    await sleep(160)
  }
  await check(`${sidebar}.innerText.includes('专项训练') && !${sidebar}.innerText.includes('知识卡片')`)
  await click('知识', sidebar)
  await click('整理导航', sidebar)
  await click('置顶知识卡片')
  await click('隐藏题库')
  await click('上移学习目标')
  await click('保存导航')
  await check(`${sidebar}.innerText.startsWith('置顶') && !${sidebar}.innerText.includes('题库')`)
  await tab.reload(1100)
  await check(`${sidebar}.innerText.includes('知识点掌握度') && ${sidebar}.innerText.indexOf('学习目标') < ${sidebar}.innerText.indexOf('今日计划')`)
  await tab.eval(`${sidebar}.querySelector('input').focus()`)
  await tab.type('题库')
  await check(`${sidebar}.innerText.includes('隐藏')`)
  await tab.key('Enter', 100)
  await tab.eval(`${sidebar}.querySelector('nav button').click()`)
  await check("location.hash === '#practice/problems'")
  await tab.reload(1000)
  await check(`location.hash === '#practice/problems' && !${sidebar}.innerText.includes('题库')`)
  tab = await browser.tab(app.base + '/#practice/today', { width: 390, height: 844, wait: 1200 })
  await click('更多', 'document.querySelector("nav[aria-label=学习快捷导航]")')
  await check(`${more}.innerText.includes('知识卡片') && !${more}.innerText.includes('题库')`)
  await click('整理导航', more)
  await check("document.querySelector('[aria-label=显示题库]') !== null && document.documentElement.scrollWidth <= 390")
  await click('恢复默认')
  await click('保存导航')
  await check(`${more}.innerText.includes('题库') && !${more}.innerText.includes('知识卡片')`)
  await click('题库', more)
  await check("location.hash === '#practice/problems' && !document.querySelector('[data-study-nav=more]')")
  const saved = (await app.api('GET', '/api/practice/navigation')).json
  assert.ok(Object.values(saved.fields).every(field => field.value === ''))
  console.log('通过桌面分组、置顶、隐藏、排序、刷新、搜索、旧书签及手机恢复默认与跳转')
  browser.close()
}
try { await verify() }
finally {
  for (const child of children) child.kill()
  await sleep(400)
  rmSync(root, { recursive: true, force: true, maxRetries: 3 })
}
