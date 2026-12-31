#!/usr/bin/env node
// 启动独立工作区，验证复习日历读取真实评分、切换范围、筛选与撤销。不修改开发者日常资料或浏览器配置。
import assert from 'node:assert/strict'
import { mkdtempSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { sleep, startChrome, startDashbord } from './lib/e2e-harness.mjs'

const root = mkdtempSync(join(tmpdir(), 'practice-calendar-'))
const children = []

/** verify 无参数，返回异步完成信号。使用两个视口核对真实接口与可见页面，任一条件不符即抛错。 */
async function verify() {
  const app = await startDashbord(resolve(process.argv[2] || 'bin/dashbord'), join(root, 'data'), children)
  const browser = await startChrome(process.env.CHROME || 'google-chrome-stable', root, children)
  const feature = (await app.api('GET', '/api/features')).json.find(f => f.id === 'practice')
  if (!feature.enabled) assert.equal((await app.api('PUT', '/api/features/practice', { enabled: true })).status, 200)
  const path = '/api/practice'
  const card = await app.api('POST', path + '/cards', { front: '{{c1::日历隐私甲}} {{c2::日历隐私乙}}', back: '仅翻面可见', kind: 'cloze', status: 'active' })
  assert.ok(card.status < 300, card.text)
  /** rate 接收独立挖空的数字编号，异步创建一条正式评分并返回操作号，接口错误时停止验收。 */
  async function rate(cloze) {
    const r = await app.api('POST', path + '/cards/' + card.json.id + '/review', { cloze, grade: 'good' })
    assert.equal(r.status, 200, r.text)
    return r.json.review.id
  }
  await rate(1)
  const outlook = await app.api('GET', path + '/review/outlook')
  assert.equal(outlook.status, 200, outlook.text)
  assert.ok(!outlook.text.includes('日历隐私') && !outlook.text.includes(card.json.id))
  assert.equal(outlook.json.policy.algorithm, 'fsrs')
  const date = outlook.json.days.find(d => d.due.cards === 1).date
  for (const width of [390, 1440]) {
    const tab = await browser.tab(app.base + '/#practice/review', { width, height: 844, wait: 1400 })
    /** check 接收页面表达式字符串，等待渲染完成并断言。超时只输出临时数据的可见文本。 */
    async function check(expr) {
      assert.equal(await tab.until(expr, 8000), true, expr + ' ' + await tab.eval('document.body.innerText.slice(-1000)'))
    }
    /** click 接收标题和可选元素选择器，在可见范围内触发一次交互，未找到元素时抛错。 */
    async function click(title, selector = 'button') {
      await check(`(()=>{const el=[...document.querySelectorAll('${selector}')].find(x=>x.getClientRects().length && !x.disabled && x.textContent.trim().startsWith('${title}'));if(!el)return false;el.click();return true})()`)
    }
    const grid = '[aria-label="分日复习量"]'
    await click('复习日历', 'summary')
    await check("document.body.innerText.includes('7 天内到期 1 项')")
    await click('30 天')
    await check(`document.querySelectorAll('${grid} button').length===30`)
    await check(`(()=>{const d=document.querySelector('${grid} button[aria-label^="${date}"]');if(!d)return false;d.click();return true})()`)
    await check(`document.body.innerText.includes('${date} · 当天到期') && document.body.innerText.includes('1 个卡片单元')`)
    await click('查看错峰建议', 'label')
    await check("document.body.innerText.includes('建议预留')")
    await click('90 天')
    await check(`document.querySelectorAll('${grid} button').length===90 && document.documentElement.scrollWidth<=innerWidth`)
    await click('算法题')
    await check("document.body.innerText.includes('90 天内到期 0 项')")
    await click('知识卡片')
    await check("document.body.innerText.includes('90 天内到期 1 项')")
    if (width === 1440) {
      // 从独立请求写入第二个挖空，等待订阅事件刷新。第一项的排期必须保留，日历只增加一个单元。
      const second = await rate(2)
      await check(`document.body.innerText.includes('90 天内到期 2 项') && document.body.innerText.includes('${date} · 当天到期') && document.body.innerText.includes('建议预留')`)
      const undo = await app.api('DELETE', path + '/card-reviews/' + second)
      assert.equal(undo.status, 200, undo.text)
      await check(`document.body.innerText.includes('90 天内到期 1 项') && document.body.innerText.includes('${date} · 当天到期') && document.body.innerText.includes('建议预留')`)
    }
  }
  browser.close()
  console.log('通过复习日历双视口、独立挖空、范围、筛选、错峰、跨端刷新与隐私检查')
}

try { await verify() }
finally {
  // 仅回收本次启动的进程与临时目录，等待浏览器释放文件句柄。
  for (const child of children) child.kill()
  await sleep(450)
  rmSync(root, { recursive: true, force: true, maxRetries: 3 })
}
