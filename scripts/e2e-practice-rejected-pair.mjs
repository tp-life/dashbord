#!/usr/bin/env node
// 在隔离的学习工作区核对中英文译本。拒绝、撤销和改版只使用合成书目，不访问原书或外部来源。
import { randomUUID } from 'node:crypto'
import { mkdtempSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import assert from 'node:assert/strict'
import { sleep, startChrome, startDashbord } from './lib/e2e-harness.mjs'

const root = mkdtempSync(join(tmpdir(), 'practice-pair-'))
const children = []

/** verify 无参数，返回浏览器核对任务。版本误删、重复提示或过期判断沿用均报告断言错误。 */
async function verify() {
  const app = await startDashbord(resolve(process.argv[2]), join(root, 'data'), children)
  const browser = await startChrome(process.env.CHROME || 'google-chrome-stable', root, children)
  assert.equal((await app.api('PUT', '/api/features/practice', { enabled: true })).status, 200)
  for (const title of ['算法导论', 'Introduction to Algorithms']) {
    const id = randomUUID()
    const result = await app.api('POST', '/api/practice/materials', {
      id,
      material: id,
      value: {
        title,
        source: { format: 'book', edition: '3' },
        progress: { state: 'new' },
      },
    })
    assert.equal(result.status, 200, result.text)
  }
  const desktop = process.argv.includes('--desktop')
  const tab = await browser.tab(app.base + '/#practice/materials', {
    width: desktop ? 1440 : 390,
    height: desktop ? 960 : 844,
    wait: 1200,
  })
  /** check 接收页面断言字符串 expr，异步检查，超时返回可见内容以便定位错误。 */
  async function check(expr) {
    assert.ok(await tab.until(expr, 8000), expr + '\\n' + (await tab.eval('document.body.innerText.slice(-800)')))
  }
  /** click 接收按钮文字 label（字符串），等待可见并点击，超时由断言报告失败。 */
  async function click(label) {
    await check(
      `[...document.querySelectorAll('button')].some(b=>{if(b.disabled||!b.getClientRects().length||b.innerText.trim()!==${JSON.stringify(label)})return false;b.click();return true})`,
    )
    await sleep(140)
  }
  /** decline 无参数，异步验证译本保护并拒绝候选。出现移除入口或移动端横向溢出时报错。 */
  async function decline() {
    await click('资料查重')
    await click('对照这两份')
    await check("document.body.innerText.includes('可能是译本') && !document.body.innerText.includes('将另一份移至')")
    await check('document.documentElement.scrollWidth<=window.innerWidth')
    await click('拒绝这对候选')
    await check("document.body.innerText.includes('已拒绝候选')")
  }
  await decline()
  await tab.eval('location.reload()')
  await sleep(1000)
  await click('资料查重')
  await check("document.body.innerText.includes('相似线索 · 0')")
  await click('整理记录')
  await click('撤销整理')
  await click('确认撤销整理')
  await check("document.body.innerText.includes('已撤销资料整理')")
  await tab.eval('location.reload()')
  await sleep(1000)
  await decline()
  const shelf = (await app.api('GET', '/api/practice/materials')).json
  assert.deepEqual(
    shelf.items.map((v) => v.status),
    ['active', 'active'],
  )
  const item = shelf.items[1]
  item.value.source.edition = '4'
  const result = await app.api('POST', '/api/practice/materials', {
    id: randomUUID(),
    material: item.material,
    parents: item.heads,
    value: item.value,
  })
  assert.equal(result.status, 200, result.text)
  await tab.eval('location.reload()')
  await sleep(1000)
  await click('资料查重')
  await click('对照这两份')
  await check("document.body.innerText.includes('版次不同')")
  console.log('通过译本保护、拒绝后刷新、撤销、双份保留与改版重新核对')
  browser.close()
}
try {
  await verify()
} finally {
  for (const child of children) if (child.exitCode === null && child.signalCode === null) child.kill()
  await sleep(400)
  rmSync(root, { recursive: true, force: true, maxRetries: 3 })
}
