#!/usr/bin/env node
// 用一次性数据目录及浏览器验证资料跨来源核对与撤销。仅操作临时实例，退出后清理本次测试的数据和进程。
import assert from 'node:assert/strict'
import { mkdtempSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { sleep, startChrome, startDashbord } from './lib/e2e-harness.mjs'

const root = mkdtempSync(join(tmpdir(), 'practice-match-'))
const children = []

/** verify 无参数，返回异步验收任务。相似线索、版本保护、整理结果或页面超时都会抛出断言错误。 */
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
  const desktop = process.argv.includes('--desktop')
  // 两份不同格式和标题的资料指向相同公开内容。只允许复制字段，定位须保留各自的页码。
  for (const [n, title] of ['原始公告', '课程订阅'].entries()) {
    const id = '00000000-0000-4000-8000-00000000000' + (n + 1)
    const res = await app.api('POST','/api/practice/materials',{ id, material:id, value:{
      title, tags:n ? ['并发'] : ['起步'], subject:n ? 'Go' : '', progress:{state:'new'},
      source:{format:n ? 'rss':'web', url:n ? 'https://example.org/course?id=20#page=6':'https://EXAMPLE.org:443/course?id=20#page=1'},
    }})
    assert.equal(res.status,200,res.text)
  }
  const tab = await browser.tab(app.base + '/#practice/materials' , { width: desktop ? 1440 : 390, height: desktop ? 960 : 844, wait: 1300 })
  /** tick 接收勾选说明，异步等待可见控件并点击一次。没有匹配项时由页面断言报告问题。 */
  async function tick(text) {
    await check(`[...document.querySelectorAll('label')].some(el=>{if(!el.getClientRects().length||!el.innerText.includes(${JSON.stringify(text)})||!el.querySelector('input[type=checkbox]'))return false;el.querySelector('input').click();return true})`)
    await sleep(100)
  }
  await click('资料查重')
  await check("document.body.innerText.includes('公开链接相同')")
  await click('对照这两份')
  await tick('补齐学科')
  await tick('补齐标签')
  await tick('将另一份移至')
  await check("document.documentElement.scrollWidth<=window.innerWidth")
  await click('确认整理')
  await check("document.body.innerText.includes('已保存整理结果')")
  const merged = (await app.api('GET','/api/practice/materials')).json
  assert.equal(merged.items[1].status,'removed')
  assert.equal(merged.items[0].value.subject,'Go')
  assert.deepEqual(merged.items[0].value.tags,['并发','起步'])
  assert.ok(merged.items[0].value.source.url.endsWith('page=1'))
  await tab.eval('location.reload()')
  await click('资料查重')
  await click('整理记录')
  await click('撤销整理')
  await click('确认撤销整理')
  await check("document.body.innerText.includes('已撤销资料整理')")
  const restored = (await app.api('GET','/api/practice/materials')).json
  assert.equal(restored.items[1].status,'active')
  assert.deepEqual(restored.items[0].value.tags,['起步'])
  assert.ok(restored.items[1].value.source.url.endsWith('page=6'))
  console.log('通过' + (desktop ? '桌面' : '手机') + '跨来源对照、学科标签补齐、重复项移除与刷新后撤销')
  browser.close()
}

try { await verify() }
finally {
  for (const child of children) child.kill()
  await sleep(400)
  rmSync(root, { recursive: true, force: true, maxRetries: 3 })
}
