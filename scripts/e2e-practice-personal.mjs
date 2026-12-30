#!/usr/bin/env node
// 用一次性数据目录及浏览器验证个人数据分用途授权与面试卡片清理。仅操作临时实例，退出后清理本次测试的数据和进程。
import assert from 'node:assert/strict'
import { mkdtempSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { sleep, startChrome, startDashbord } from './lib/e2e-harness.mjs'

const root = mkdtempSync(join(tmpdir(), 'practice-personal-'))
const children = []

/** verify 无参数，返回异步验收任务。范围、明文下载、过滤或页面超时都会抛出断言错误。 */
async function verify() {
  const app = await startDashbord(resolve(process.argv[2] || 'bin/dashbord'), join(root, 'data'), children)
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
  const desktop = process.argv.includes('--desktop')
  // 在打开页面前写入样本，避免创建卡片的实时刷新与随后发起的导出请求交错。
  const settings = '/api/practice/settings'
  const local = (await app.api('GET', settings)).json.local
  const backup = { ...local, interview_backup: true }
  for (const [source_kind, front] of [['manual', '普通卡片示例'], ['interview', '面试私有示例']]) {
    const result = await app.api('POST', '/api/practice/cards', { front, source_kind, back: '测试答案' })
    assert.equal(result.status, 200)
  }
  let tab = await browser.tab(app.base + '/#practice/settings', {
    width: desktop ? 1440 : 390,
    height: desktop ? 960 : 844,
    wait: 1300,
  })

  /** toggle 接收复选框标签字符串，返回等待点击完成的异步任务。禁用或不在当前页时超时失败。 */
  async function toggle(label) {
    await check(`[...document.querySelectorAll('label')].some(l=>{const b=l.querySelector('input');if(!b||b.disabled||!l.innerText.includes(${JSON.stringify(label)}))return false;b.click();return true})`)
  }
  // 拦截浏览器构造的实际文件。隔离环境不把包含面试数据的副本下载到系统默认目录。
  await tab.eval(`(()=>{
    const create=URL.createObjectURL.bind(URL)
    URL.createObjectURL=blob=>{
      if(blob.type==='application/json')blob.text().then(text=>window.personal=JSON.parse(text))
      return create(blob)
    }
    const click=HTMLAnchorElement.prototype.click
    HTMLAnchorElement.prototype.click=function(){if(!this.download)return click.call(this)}
  })()`)
  await click('导出个人数据')
  await check("[...document.querySelectorAll('label')].filter(e=>e.innerText.includes('本次包含')&&e.querySelector('input')?.disabled).length===2")
  await click('核对导出范围')
  await check("[...document.querySelectorAll('button')].some(b=>b.innerText==='下载个人数据'&&b.disabled)")
  await toggle('确认保存明文副本')
  await click('下载个人数据')
  await check("window.personal?.format==='practice.personal.v1'")
  const ordinary = await tab.eval('JSON.stringify(window.personal)')
  assert.match(ordinary, /普通卡片示例/)
  assert.doesNotMatch(ordinary, /面试私有示例|go_binary_path|interview_backup/)
  assert.equal((await app.api('PUT', settings, { local_base:local, local:backup })).status, 200)
  await sleep(450)
  await click('导出个人数据')
  await toggle('本次包含面试')
  await click('核对导出范围')
  await toggle('确认保存明文副本')
  await click('下载个人数据')
  await check("window.personal.selected.interviews===true")
  assert.match(await tab.eval('JSON.stringify(window.personal)'), /面试私有示例/)
  assert.equal((await app.api('PUT', settings, {local_base:backup, local})).status, 200)
  // 新标签需要真实的用户手势，脚本直接调用元素点击会触发浏览器的弹窗拦截。
  const link = "document.querySelector('a[target=_blank][href=\"#practice/cards\"]')"
  await tab.eval(link + ".scrollIntoView({block:'center',behavior:'instant'})")
  await sleep(200)
  const point = await tab.eval(`(()=>{const b=${link}.getBoundingClientRect();return {x:b.x+b.width/2,y:b.y+b.height/2}})()`)
  await tab.click(point.x, point.y)
  // 确认宿主设置未遮住目标页。用同一浏览器的另一个受控标签复现实际打开的链接，不直接调用删除接口。
  const destination = app.base + '/#practice/cards'
  let opened
  for (let attempt = 0; attempt < 20 && !opened; attempt++) {
    opened = (await browser.targets()).find(item => item.type === 'page' && item.url === destination)
    if (!opened) await sleep(100)
  }
  assert.ok(opened, '应独立打开卡片页 ' + JSON.stringify((await browser.targets()).map(t=>t.url)))
  tab = await browser.tab(opened.url, { width: desktop ? 1440 : 390, height: desktop ? 960 : 844, wait: 900 })
  await check("location.hash==='#practice/cards'&&!document.body.innerText.includes('隐私与数据授权')")
  await check("document.body.innerText.includes('面试私有示例')&&document.body.innerText.includes('普通卡片示例')")
  await toggle('仅面试衍生卡片')
  await check("document.body.innerText.includes('面试私有示例')&&!document.body.innerText.includes('普通卡片示例')")
  await toggle('全选')
  await click('删除')
  await check("document.body.innerText.includes('保留面试原文')")
  await check("[...document.querySelectorAll('[role=alertdialog] button')].some(b=>{if(b.innerText.trim()!=='删除')return false;b.click();return true})")
  await check("!document.body.innerText.includes('面试私有示例')")
  const items = (await app.api('GET', '/api/practice/cards')).json.items
  assert.deepEqual(items.map(c=>c.front), ['普通卡片示例'])
  console.log('通过个人文件范围、明文下载核对与面试衍生卡片清理')
  browser.close()
}
try {
  await verify()
} finally {
  for (const child of children) child.kill()
  await sleep(400)
  rmSync(root, { recursive: true, force: true, maxRetries: 3 })
}
