#!/usr/bin/env node
// 用一次性数据目录及浏览器验证私人文件的按次核对和下载。仅操作临时实例，退出后清理本次测试的数据和进程。
import assert from 'node:assert/strict'
import { mkdtempSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { sleep, startChrome, startDashbord } from './lib/e2e-harness.mjs'

const root = mkdtempSync(join(tmpdir(), 'practice-download-'))
const children = []

/** verify 无参数，返回异步验收任务。版本核对、保存、拦截未授权下载或页面超时都会抛出断言错误。 */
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
  const tab = await browser.tab(app.base + '/#practice/library', {
    width: desktop ? 1440 : 390,
    height: desktop ? 960 : 844,
    wait: 1300,
  })
  /** fill 接收字段标签与内容，返回模拟真实输入的任务。控件缺失或不接受键入时失败。 */
  async function fill(label, value) {
    await tab.eval(`(()=>{const el=document.querySelector('[aria-label="${label}"]');el.focus();el.select()})()`)
    await tab.type(value)
  }
  await check("document.querySelector('[aria-label=新内容类型]')?.options.length===10")
  await tab.eval(
    `(()=>{const el=document.querySelector('[aria-label=新内容类型]');el.value='design';el.dispatchEvent(new Event('change',{bubbles:true}))})()`,
  )
  await click('手动新建')
  await fill('内容标题', '设计对照')
  await fill('内容标签', '仅个人可见')
  await fill('回忆问题', '如何估算？')
  await fill('参考内容', '列出请求量')
  await click('确认存入内容库')
  // 截获一次性浏览器对象地址，在内存检查实际下载文件。没有替换工作区接口或伪造权限。
  await tab.eval(`(()=>{
    const create=URL.createObjectURL.bind(URL)
    URL.createObjectURL=blob=>{
      if(blob.type==='application/json')blob.text().then(text=>window.localPackage=JSON.parse(text))
      return create(blob)
    }
    const click=HTMLAnchorElement.prototype.click
    HTMLAnchorElement.prototype.click=function(){if(!this.download)return click.call(this)}
  })()`)
  await click('检查导出内容')
  await check("!!document.querySelector('[aria-label=内容文件预览]')")
  const preview = JSON.parse(await tab.eval("document.querySelector('[aria-label=内容文件预览]').textContent"))
  assert.equal(preview.format, '')
  const state = (await app.api('GET', '/api/practice/library')).json
  const body = { id: state.records[0].id, checksum: preview.checksum, reviewed: true, private: false }
  // 浏览器内用当前工作区做一次反向请求，证明即使绕过禁用的控件也不能取得完整的私人交换包。
  const code = await tab.eval(
    `fetch('/api/practice/library?op=download',{method:'POST',headers:{'content-type':'application/json','X-Practice-Scope':${JSON.stringify(state.scope)}},body:${JSON.stringify(JSON.stringify(body))}}).then(r=>r.status)`,
  )
  assert.equal(code, 409)
  await tab.eval(
    "[...document.querySelectorAll('label')].find(e=>e.innerText.includes('已检查全部正文')).querySelector('input').click()",
  )
  await check("[...document.querySelectorAll('button')].some(b=>b.innerText==='下载内容文件'&&b.disabled)")
  await tab.eval(
    "[...document.querySelectorAll('label')].find(e=>e.innerText.includes('单独允许本次')).querySelector('input').click()",
  )
  await click('下载内容文件')
  await check("window.localPackage?.format==='practice.library.v1'")
  const result = await tab.eval('window.localPackage')
  assert.deepEqual(result.content, preview.content)
  assert.equal(result.checksum, preview.checksum)
  assert.doesNotMatch(JSON.stringify(result), /仅个人可见|private|parent|favorite/)
  await click('检查导出内容')
  await check(
    "[...document.querySelectorAll('label')].some(e=>e.innerText.includes('单独允许本次')&&!e.querySelector('input').checked)",
  )
  console.log('通过私有设计文件下载、未授权请求拦截、标签隔离和按次许可')
  browser.close()
}
try {
  await verify()
} finally {
  for (const child of children) child.kill()
  await sleep(400)
  rmSync(root, { recursive: true, force: true, maxRetries: 3 })
}
