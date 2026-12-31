#!/usr/bin/env node
// 临时工作区验收卡片交换。只使用人工构造的文本与本次创建的资料，结束后关闭进程并清理任务和浏览器配置。
import assert from 'node:assert/strict'
import { mkdtempSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { sleep, startChrome, startDashbord } from './lib/e2e-harness.mjs'

const root = mkdtempSync(join(tmpdir(), 'practice-card-exchange-'))
const children = []
/** verify 无参数，异步验证卡包预览、列映射、合并与撤销。任意接口、可见操作或内容隔离断言失败则抛错。 */
async function verify() {
  const app = await startDashbord(resolve(process.argv[2] || 'bin/dashbord'), join(root, 'data'), children)
  const browser = await startChrome(process.env.CHROME || 'google-chrome-stable', root, children)
  const feature = (await app.api('GET', '/api/features')).json.find((f) => f.id === 'practice')
  if (!feature.enabled) assert.equal((await app.api('PUT', '/api/features/practice', { enabled: true })).status, 200)
  const tab = await browser.tab(app.base + '/#practice/cards', { width: 390, height: 844, wait: 1200 })
  /** check 接收浏览器表达式，返回异步等待结果。失败附上临时页面文字，便于定位不可用的控件。 */
  async function check(expr) {
    assert.equal(await tab.until(expr, 9000), true, expr + '\n' + (await tab.eval('document.body.innerText.slice(-1300)')))
  }
  /** click 接收按钮文本，异步点击首个可见且可用的匹配项。找不到控件时报错。 */
  async function click(label) {
    await check(
      `[...document.querySelectorAll('button')].some(b=>{if(!b.getClientRects().length||b.disabled||b.innerText.trim()!==${JSON.stringify(label)})return false;b.click();return true})`,
    )
    await sleep(140)
  }
  /** fill 接收控件名称与新值，返回异步输入任务，持续使用浏览器输入事件，控件未渲染时失败。 */
  async function fill(name, value) {
    const selector = JSON.stringify('[aria-label="' + name + '"]')
    await check(`!!document.querySelector(${selector})`)
    await tab.eval(`(()=>{const el=document.querySelector(${selector});el.focus();el.select()})()`)
    await tab.type(value)
  }

  /** choose 接收选择框可访问名称与选项值，异步提交真实变更。找不到控件时抛出浏览器错误。 */
  async function choose(name, value) {
    await tab.eval(
      `(()=>{const s=document.querySelector('[aria-label="'+${JSON.stringify(name)}+'"]');s.value=${JSON.stringify(value)};s.dispatchEvent(new Event('change',{bubbles:true}))})()`,
    )
  }
  await click('导入')
  await fill('卡片文本', '第一问\t第一答\t算法\n{{c1::通道}}和{{c2::锁}}\t同步工具\t并发\n第一问\t第一答\t算法\n错误行')
  await click('预检卡片')
  await check(
    "document.body.innerText.includes('确认导入 2 条') && document.body.innerText.includes('无法映射 1') && document.body.innerText.includes('已导入或重复 1')",
  )
  await check('document.documentElement.scrollWidth<=390')
  await click('确认导入 2 条')
  await click('查看本批卡片')
  await check("document.body.innerText.includes('当前 2 张') && document.body.innerText.includes('第一答')")
  // 从当前批次打开真实菜单，检查下载前展示的内容范围，不向操作系统实际写入下载文件。
  await check("(()=>{const b=document.querySelector('button[aria-label=导出筛选结果],button[title=导出筛选结果]');if(!b)return false;b.click();return true})()")
  await check("[...document.querySelectorAll('button,[role=menuitem]')].some(b=>{if(b.innerText.trim()!=='导出 Anki 卡包')return false;b.click();return true})")
  await click('预览导出')
  await check("document.body.innerText.includes('下载 Anki 卡包') && document.body.innerText.includes('将导出 2 张普通卡片')")
  await tab.reload(850)
  const cards = (await app.api('GET', '/api/practice/cards')).json.items
  assert.equal(cards.length, 2)
  const id = cards.find((c) => c.front === '第一问').id
  const archive = await app.api('POST', '/api/practice/cards/exchange', {
    action: 'export',
    ids: cards.map((c) => c.id),
    format: 'apkg',
  })
  assert.equal(archive.status, 200)
  await click('导入')
  // 模拟浏览器文件选择，校验下载文件重新上传时的字节一致性与去重。
  await tab.eval(`(()=>{
    const input=document.querySelector('[aria-label=选择卡片文件]')
    const files=new DataTransfer()
    files.items.add(new File([Uint8Array.from(atob(${JSON.stringify(archive.json.document)}), c=>c.charCodeAt(0))],'cards.apkg'))
    input.files=files.files;input.dispatchEvent(new Event('change',{bubbles:true}))
  })()`)
  await check("document.body.innerText.includes('已选择 Anki 卡包')")
  await click('预检卡片')
  await check("document.body.innerText.includes('已导入或重复 2') && document.body.innerText.includes('确认导入 0 条')")
  await tab.reload(850)
  await click('导入')
  await fill('卡片文本', '第一问\t第一答\t新标签')
  await click('预检卡片')
  await check("document.body.innerText.includes('相同问答 1')")
  await choose('第 1 条卡片处理方式', id)
  await click('确认导入 1 条')
  await click('查看导入记录')
  await click('撤销这批卡片')
  await click('确认撤销')
  await check("document.body.innerText.includes('已撤销导入')")
  await click('撤销这批卡片')
  await click('确认撤销')
  await check("document.body.innerText.split('已撤销导入').length===3")
  await tab.reload(850)
  await click('已收回')
  await check("document.body.innerText.includes('第一答') && !document.body.innerText.includes('新标签')")
  await click('确认加入复习')
  await check("!document.body.innerText.includes('第一答') || !document.body.innerText.includes('同步工具')")
  assert.equal((await app.api('GET', '/api/practice/cards')).json.items.length, 1)
  console.log('通过手机卡片预检、无效项、重复项、批次定位、卡包回读、标签合并、撤销及找回')
  browser.close()
}
try {
  await verify()
} finally {
  for (const child of children) child.kill()
  await sleep(400)
  rmSync(root, { recursive: true, force: true, maxRetries: 3 })
}
