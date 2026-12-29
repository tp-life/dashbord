#!/usr/bin/env node
/** 仅使用临时目录、合成笔记和回环模型替身，回归选区授权、拒绝、回看、逐段写入及撤销。 */
import assert from 'node:assert/strict'
import { mkdtempSync, rmSync } from 'node:fs'
import { createServer } from 'node:http'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { startDashbord, startChrome, sleep } from './lib/e2e-harness.mjs'

const dir = mkdtempSync(join(tmpdir(), 'notes-ai-'))
const children = []
const browser = process.env.CHROME || (process.platform === 'darwin' ? '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome' : 'google-chrome-stable')
const prompts = []
/** 处理本机模型请求 req 并向 res 写入两段合成流式答案。未知路径直接返回 404，测试不访问任何真实模型。 */
const model = createServer(async (req, res) => {
  if (req.url !== '/v1/chat/completions') return res.writeHead(404).end()
  let raw = ''
  for await (const chunk of req) raw += chunk
  prompts.push(raw)
  res.writeHead(200, { 'Content-Type': 'text/event-stream' })
  res.end('data: ' + JSON.stringify({ choices: [{ delta: { content: '本地建议甲 [ev-1]\n\n本地建议乙 [ev-1]' } }] }) + '\n\ndata: [DONE]\n\n')
})
let chrome
try {
  await new Promise(resolve => model.listen(0, '127.0.0.1', resolve))
  const server = await startDashbord(resolve(process.env.DASHBORD_BIN || 'bin/dashbord'), dir, children)
  const url = 'http://127.0.0.1:' + model.address().port + '/v1'
  const cfg = await server.api('PUT', '/api/ai/settings', { provider: 'openai', base_url: url, model: 'notes-local-test', api_key: 'mock-only' })
  assert.equal(cfg.json?.base_url, url, cfg.text)
  const original = '只发送这一句。\n\n禁止外发的其他段落'
  const created = await server.api('POST', '/api/notes', { title: '私有测试标题', content: original })
  const id = created.json?.id
  assert.ok(id, created.text)
  chrome = await startChrome(browser, dir, children)
  const tab = await chrome.tab(server.base + '/#notes/' + id)
  /** 等待 expr（页面条件字符串），返回完成承诺；超时时打印本机测试页面帮助定位错误。 */
  async function check(expr) {
    const result = await tab.until(expr)
    if (result !== true) console.error(await tab.eval('document.body.innerText.slice(-900)'), chrome.errors)
    assert.equal(result, true, expr)
  }
  /** 点击匹配 label（按钮文字字符串）的控件，返回完成承诺；不可见或禁用时超时失败。 */
  async function click(label) {
    const button = `[...document.querySelectorAll('button')].filter(b=>b.textContent.trim()===${JSON.stringify(label)} && !b.disabled && b.checkVisibility()).at(-1)`
    await check('!!' + button)
    await tab.eval(button + '.click()')
  }
  await check('!!document.querySelector("[data-note-pane]")')
  await tab.eval(`window.dispatchEvent(new CustomEvent('notes:ask-selection',{detail:{id:${JSON.stringify(id)},text:"只发送这一句。"}}))`)
  await check('document.querySelector("select[aria-label=资料范围]")?.options.length===7')
  await check('document.querySelector("select[aria-label=资料范围]").value==="selection"')
  await click('解释这段内容')
  await click('预览证据')
  await check('document.body.innerText.includes("notes-local-test")')
  await click('撤销授权')
  await check('document.body.innerText.includes("已撤销本次授权")')
  assert.equal(prompts.length, 0)
  await click('预览证据')
  await check('document.body.innerText.includes("允许向上述模型")')
  await tab.eval('document.querySelector("fieldset section input[type=checkbox]").click()')
  await click('发送')
  await check('document.body.innerText.includes("本地建议甲")')
  assert.equal(prompts.length, 1)
  assert.match(prompts[0], /只发送这一句/)
  assert.doesNotMatch(prompts[0], /私有测试标题|禁止外发/)
  await click('拒绝建议')
  assert.equal((await server.api('GET', '/api/notes/' + id)).json.content, original)
  await tab.eval('document.querySelector("fieldset details").open = true')
  await tab.eval('[...document.querySelectorAll("fieldset details button")].find(b=>b.textContent.includes("核验并回看")).click()')
  await check('document.body.innerText.includes("本地建议乙")')
  await tab.eval('document.querySelectorAll("fieldset section input[type=checkbox]")[1].click()')
  await tab.eval('(()=>{const el=document.querySelector("select[aria-label=写入方式]"); el.value="replace_selection";el.dispatchEvent(new Event("change",{bubbles:true}))})()')
  await click('预览差异')
  await click('接受所选建议并写入')
  await check('document.body.innerText.includes("撤销写入")')
  assert.equal((await server.api('GET', '/api/notes/' + id)).json.content, '本地建议甲 [ev-1]\n\n禁止外发的其他段落')
  await click('撤销写入')
  await check('!document.body.innerText.includes("撤销写入")')
  assert.equal((await server.api('GET', '/api/notes/' + id)).json.content, original)
  assert.equal(prompts.length, 1)
  await tab.close()
  assert.deepEqual(chrome.errors, [])
  console.log('知识库 AI 授权、回看、拒绝、选区替换及撤销通过，仅调用本地模型一次')
} finally {
  chrome?.close()
  for (const child of children) child.kill()
  model.close()
  await sleep(500)
  rmSync(dir, { recursive: true, force: true })
}
