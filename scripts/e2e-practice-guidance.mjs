#!/usr/bin/env node
// 在隔离工作区使用本机回环替身。只检查实际发送的材料、按次授权与辅助记录，不接触用户的模型服务。
import assert from 'node:assert/strict'
import { randomUUID } from 'node:crypto'
import { mkdtempSync, rmSync } from 'node:fs'
import { createServer } from 'node:http'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { sleep, startChrome, startDashbord } from './lib/e2e-harness.mjs'

const root = mkdtempSync(join(tmpdir(), 'practice-guidance-'))
const children = []
const calls = []
/** respond 接收本机 HTTP 请求 req 和响应 res，异步返回一段固定讲解。缺失必要消息或请求结构异常时验收失败。 */
async function respond(req, res) {
  let raw = ''
  for await (const chunk of req) raw += chunk
  calls.push(JSON.parse(raw).messages)
  res.setHeader('content-type', 'application/json')
  const content = JSON.stringify({ answer: '先读取缓冲区，然后再判断关闭状态。', basis: '', inference: '', next: '请举例' })
  res.end(
    JSON.stringify({
      choices: [{ finish_reason: 'stop', message: { content } }],
      usage: { prompt_tokens: 50, completion_tokens: 20 },
    }),
  )
}
const model = createServer(respond)
try {
  await new Promise((resolve) => model.listen(0, '127.0.0.1', resolve))
  const app = await startDashbord(resolve(process.argv[2] || 'bin/dashbord'), join(root, 'data'), children)
  const browser = await startChrome(process.env.CHROME || 'google-chrome-stable', root, children)
  const feature = (await app.api('GET', '/api/features')).json.find((f) => f.id === 'practice')
  if (!feature.enabled) assert.equal((await app.api('PUT', '/api/features/practice', { enabled: true })).status, 200)
  const config = {
    provider: 'openai',
    model: 'local-guidance',
    api_key: 'local-test',
    base_url: 'http://127.0.0.1:' + model.address().port + '/v1',
  }
  assert.equal((await app.api('PUT', '/api/ai/settings', config)).status, 200)
  const path = '/api/practice/training'
  /** train 接收训练意图 body（对象），异步返回操作号；提交被拒绝时停止，不自动重试。 */
  async function train(body) {
    const res = await app.api('POST', path, { id: randomUUID(), ...body })
    assert.equal(res.status, 200, res.text)
    return res.json.id
  }
  const items = (await app.api('GET', path)).json.starter.slice(0, 1)
  const session = await train({ action: 'start', set: { items, scene: 'Go', mode: 'strict', title: '核对同题讲解' } })
  const hint = await train({ action: 'hint', base: session, answer: 'A' })
  const head = await train({ action: 'reveal', base: hint, answer: 'A' })
  const tab = await browser.tab(app.base + '/#practice/paper:' + session, { width: 390, height: 844, wait: 1200 })
  /** check 接收浏览器表达式字符串，异步等候可见状态，失败附上模拟页文字。 */
  async function check(expr) {
    assert.ok(await tab.until(expr, 6500), expr + '\n' + (await tab.eval('document.body.innerText.slice(-700)')))
  }
  /** click 接收按钮标题字符串，异步点击一次；未找到可点击项时超时失败。 */
  async function click(title) {
    await check(
      `[...document.querySelectorAll('button')].some(b=>{if(b.disabled||b.innerText.trim()!==${JSON.stringify(title)})return false;b.click();return true})`,
    )
    await sleep(100)
  }
  /** edit 接收控件标签 label 与值 value（字符串），返回异步输入任务。使用实际事件更新受控表单，失败抛错。 */
  async function edit(label, value) {
    await check(
      `(()=>{const el=document.querySelector('[aria-label="${label}"]');if(!el)return false;Object.getOwnPropertyDescriptor(Object.getPrototypeOf(el),'value').set.call(el,${JSON.stringify(value)});el.dispatchEvent(new Event(el.tagName==='SELECT'?'change':'input',{bubbles:true}));return true})()`,
    )
    await sleep(100)
  }
  /** consent 无参数，异步确认本次单独授权，已被勾选或找不到确认框时失败。 */
  async function consent() {
    await check(
      `[...document.querySelectorAll('label')].some(l=>{if(!l.innerText.includes('同意仅本次'))return false;const box=l.querySelector('input');if(box.checked)return false;box.click();return true})`,
    )
  }
  await click('导师训练讲解')
  await edit('本题讲解方式', 'quick')
  await click('预览讲解内容')
  await consent()
  assert.equal(calls.length, 0)
  await click('确认发送讲解')
  await click('追问或更正')
  assert.equal(calls.length, 1)
  assert.ok(calls[0][0].content.includes('快速解答'))
  await edit('本轮追问或更正', '若缓冲区已空呢')
  await edit('上轮讲解摘录', '错误引文')
  await check(
    "document.body.innerText.includes('连续原文') && [...document.querySelectorAll('button')].some(b=>b.innerText==='预览讲解内容'&&b.disabled)",
  )
  await edit('上轮讲解摘录', '先读取缓冲区')
  await click('预览讲解内容')
  await consent()
  await click('确认发送讲解')
  await check("document.body.innerText.includes('追问或更正')")
  assert.equal(calls.length, 2)
  const prompt = calls[1][1].content
  assert.ok(
    prompt.includes('若缓冲区已空呢') &&
      prompt.includes('先读取缓冲区') &&
      !prompt.includes('关闭状态') &&
      !prompt.includes('参考答案'),
  )
  await click('追问或更正')
  await edit('本轮追问或更正', '请给出一个问题')
  await click('预览讲解内容')
  await consent()
  await edit('本题讲解方式', 'socratic')
  await check(
    "!document.querySelector('[aria-label=上轮讲解摘录]') && document.querySelector('[aria-label=本次点评材料]')?.value==='请给出一个问题'",
  )
  await click('预览讲解内容')
  await consent()
  await click('确认发送讲解')
  await check("document.body.innerText.includes('追问或更正') && document.documentElement.scrollWidth<=390")
  assert.equal(calls.length, 3)
  assert.equal(calls[2][1].content, '请给出一个问题')
  assert.ok(calls[2][0].content.includes('苏格拉底'))
  const id = await train({ action: 'submit', base: head, answer: 'B', raw: 'easy' })
  const row = (await app.api('GET', path)).json.attempts[id]
  assert.deepEqual([row.status, row.help, row.grade], ['assisted', 2, 'again'])
  browser.close()
  console.log('通过同题追问、摘录范围、切换教学方式重新授权与辅助评分检查')
} finally {
  model.closeAllConnections()
  model.close()
  for (const child of children) child.kill()
  await sleep(400)
  rmSync(root, { recursive: true, force: true, maxRetries: 3 })
}
