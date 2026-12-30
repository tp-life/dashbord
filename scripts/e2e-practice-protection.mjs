#!/usr/bin/env node
// 在独立 Chrome 配置和临时数据目录中复现断网关闭题目。检查密文、手动选择和服务端回执，不在用户配置中写入数据。
import assert from 'node:assert/strict'
import { mkdtempSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { sleep, startChrome, startDashbord } from './lib/e2e-harness.mjs'

const root = mkdtempSync(join(tmpdir(), 'practice-protection-'))
const children = []

/** verify 无参数，异步执行断网与恢复流程。页面加载、密文或回执不符合预期时抛出断言错误。 */
async function verify() {
  const app = await startDashbord(resolve(process.argv[2] || 'bin/dashbord'), join(root, 'data'), children)
  const browser = await startChrome(process.env.CHROME || 'google-chrome-stable', root, children)
  const feature = (await app.api('GET', '/api/features')).json.find(f => f.id === 'practice')
  if (!feature.enabled) assert.equal((await app.api('PUT', '/api/features/practice', { enabled: true })).status, 200)
  const url = app.base + '/#practice/problem:two-sum'
  const endpoint = '/api/practice/problems/two-sum'
  const editor = "document.querySelector('.practice-code-view textarea')"
  const pending = "Object.keys(localStorage).filter(k=>k.startsWith('practice.unsent.v1.'))"
  let tab = await browser.tab(url, {width: 1440, height: 960, wait: 1400})
  /** check 接收页面判断表达式 expr（字符串），等待条件成立，无返回值。超时只打印临时测试实例的末尾提示。 */
  async function check(expr) {
    assert.ok(await tab.until(expr, 10000), expr + '\n' + await tab.eval('document.body.innerText.slice(-600)'))
  }
  await check('!!' + editor)
  await tab.offline(true)
  await tab.eval(editor + '.select()')
  const code = 'protect-offline-417'
  await tab.type(code)
  await check(pending + ".length===1 && document.body.innerText.includes('草稿尚未提交')")
  assert.ok(await tab.eval(pending + ".every(k=>!localStorage[k].includes('protect-offline-417'))"))
  await tab.close()
  assert.notEqual((await app.api('GET', endpoint)).json.draft_code, code)

  // 新标签重新联网不能替用户覆盖服务端，必须先展示差异，再按用户选择保存并清理本次密文。
  tab = await browser.tab(url, {width: 1440, height: 960, wait: 1200})
  await check(editor + "?.value==='protect-offline-417' && document.body.innerText.includes('已找回本机草稿')")
  assert.notEqual((await app.api('GET', endpoint)).json.draft_code, code)
  await tab.eval("[...document.querySelectorAll('button')].find(b=>b.innerText.trim()==='使用编辑器版本').click()")
  await check(pending + ".length===0 && document.body.innerText.includes('草稿已保存到服务端')")
  assert.equal((await app.api('GET', endpoint)).json.draft_code, code)
  browser.close()
  console.log('通过旧题目链接、断网关闭、加密找回、手动选择、服务端保存和副本清理')
}

try { await verify() }
finally {
  for (const child of children) child.kill()
  await sleep(400)
  rmSync(root, { recursive: true, force: true, maxRetries: 3 })
}
