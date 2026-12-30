#!/usr/bin/env node
/** 在临时工作区核对同一草稿的四种起点路径和跨学科组卷。模型只访问回环替身，任何失败均回收本次进程。 */
import assert from 'node:assert/strict'
import { randomUUID } from 'node:crypto'
import { createServer } from 'node:http'
import { mkdtempSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { sleep, startChrome, startDashbord } from './lib/e2e-harness.mjs'

const root = mkdtempSync(join(tmpdir(), 'practice-placement-'))
const children = []
const calls = []

/** respond 接收本机请求和响应对象，返回模拟提问或建议。请求格式异常时直接中止，绝不向真实服务转发。 */
async function respond(req, res) {
  let body = ''
  for await (const chunk of req) body += chunk
  calls.push(JSON.parse(body).messages[1].content)
  const answer = calls.length === 1 ? '请描述关闭通道后的接收行为。' : '建议从基础开始。'
  const content = JSON.stringify({ answer, basis: '', inference: '', next: '试一题' })
  res.setHeader('content-type', 'application/json')
  res.end(
    JSON.stringify({
      choices: [{ finish_reason: 'stop', message: { content } }],
      usage: { prompt_tokens: 75, completion_tokens: 32 },
    }),
  )
}
const model = createServer(respond)

/** verify 无参数，返回端到端验收任务。未经授权发送、泄露其他内容、生成虚假成绩或错误归属均抛出断言错误。 */
async function verify() {
  await new Promise((resolve) => model.listen(0, '127.0.0.1', resolve))
  const app = await startDashbord(resolve(process.argv[2] || 'bin/dashbord'), join(root, 'data'), children)
  const browser = await startChrome(process.env.CHROME || 'google-chrome-stable', root, children)
  if (!(await app.api('GET', '/api/features')).json.find((f) => f.id === 'practice').enabled) {
    assert.equal((await app.api('PUT', '/api/features/practice', { enabled: true })).status, 200)
  }
  const ai = {
    provider: 'openai',
    model: 'local-tutor',
    api_key: 'local-test',
    base_url: 'http://127.0.0.1:' + model.address().port + '/v1',
  }
  assert.equal((await app.api('PUT', '/api/ai/settings', ai)).status, 200)
  const training = '/api/practice/training'
  /** send 接收训练命令对象，异步返回事件号，服务拒绝时附带消息。 */
  async function send(cmd) {
    const res = await app.api('POST', training, { id: randomUUID(), ...cmd })
    assert.equal(res.status, 200, res.text)
    return res.json.id
  }
  const tab = await browser.tab(app.base + '/#practice/goals:start', { width: 390, height: 844, wait: 1400 })
  /** check 接收浏览器断言表达式字符串，等待渲染。超时报告页面文字，无业务返回。 */
  async function check(expr) {
    assert.ok(await tab.until(expr, 8000), expr + '\n' + (await tab.eval('document.body.innerText.slice(-1100)')))
  }
  /** click 接收可见按钮文字字符串，返回单次操作任务。按钮不可用时等待，超时失败。 */
  async function click(label) {
    await check(
      `[...document.querySelectorAll('button')].some(b=>{if(!b.getClientRects().length||b.disabled||b.innerText.trim()!==${JSON.stringify(label)})return false;b.click();return true})`,
    )
    await sleep(180)
  }
  /** select 接收选择框定位表达式和选项值字符串，异步更改选择。元素缺失或选项无效时失败。 */
  async function select(expr, value) {
    await check(`!!(${expr})`)
    await tab.eval(
      `(()=>{const el=${expr};el.value=${JSON.stringify(value)};el.dispatchEvent(new Event('change',{bubbles:true}))})()`,
    )
    await check(`(${expr}).value===${JSON.stringify(value)}`)
  }
  /** answer 接收填写框定位表达式及回答字符串，返回键入任务；未进入答题状态时超时。 */
  async function answer(expr, value) {
    await check(`!!(${expr})`)
    await tab.eval(`(${expr}).focus()`)
    await tab.type(value)
  }
  /** confirmTurn 接收模型调用数 before（数字）。验证每轮均要先预览再授权，返回回复到达任务，重复发送时失败。 */
  async function confirmTurn(before) {
    await click('预览发送内容')
    await check("document.body.innerText.includes('同意仅本次')")
    assert.equal(calls.length, before)
    await tab.eval(
      "[...document.querySelectorAll('label')].find(el=>el.innerText.includes('同意仅本次')).querySelector('input').click()",
    )
    await click('确认发送一次')
    await check("document.body.innerText.includes('继续回答')")
    assert.equal(calls.length, before + 1)
  }

  const start = "document.querySelector('[aria-label=当前基础]')"
  await check(start + ".value===''")
  await select(start, 'experienced')
  await click('参考起点诊断')
  assert.equal(await tab.eval('document.querySelector(\'a[href="#practice/diagnosis"]\')?.target'), '_blank')
  const starter = (await app.api('GET', training)).json.starter
  const base = await send({ action: 'start', set: { title: '基础小测', scene: 'Go 编程', mode: 'diagnose', items: [starter[0]] } })
  await send({ action: 'submit', base, answer: 'B', raw: 'good' })
  await click('刷新诊断')
  await click('采纳建议 · 了解基础')
  await check(start + ".value==='familiar'")
  await click('下一步')
  await click('下一步')
  await click('进入目标编辑器')
  await click('参考起点诊断')
  await click('在此对话诊断')
  await click('开启本次辅导')
  await confirmTurn(0)
  assert.match(calls[0], /Go 编程/)
  assert.doesNotMatch(calls[0], /协程池|基础小测|验收|goroutine/)
  await click('继续回答')
  await answer("[...document.querySelectorAll('[aria-label=起点诊断建议] textarea')].at(-1)", '会先排空缓冲区')
  await confirmTurn(1)
  assert.match(calls[1], /会先排空缓冲区/)
  await check("document.body.innerText.includes('建议从基础开始') && document.documentElement.scrollWidth<=390")
  const assessment = "[...document.querySelectorAll('select')].find(el=>el.querySelector('option[value=familiar]'))"
  await check('(' + assessment + ").value==='familiar'")
  await click('选择刚入门')
  await check('(' + assessment + ").value==='beginner'")
  assert.equal((await app.api('GET', '/api/practice/goals')).json.items.length, 0)
  await select(assessment, '')
  await click('确认创建')
  await check("location.hash==='#practice/today'")
  const goal = (await app.api('GET', '/api/practice/goals')).json.items[0].goal
  assert.equal(goal.assessment, '')
  const mastery = (await app.api('GET', '/api/practice/mastery?concept=' + goal.nodes[1].concept_id)).json.result
  assert.equal(mastery.level, 0)
  assert.deepEqual(mastery.cases, [])
  for (const method of ['GET', 'POST']) {
    const result = await app.api(
      method,
      '/api/practice/tutor',
      method === 'POST' ? { action: 'preview', input: { purpose: 'diagnose', text: '旧身份' } } : undefined,
      { 'X-Practice-Scope': 'other' },
    )
    assert.equal(result.status, 403)
  }
  assert.equal(calls.length, 2)
  console.log('同一目标自评、测试、两轮授权对话与跳过通过，切换身份被拒，掌握度为零')

  const math = await send({
    action: 'exercise',
    exercise: { kind: 'blank', subject: '数学', prompt: '六除以二', key: '3', hint: '二乘几等于六', reason: '三乘二等于六' },
  })
  const english = await send({
    action: 'exercise',
    exercise: { kind: 'blank', subject: '英语', prompt: '苹果的英文', key: 'apple', hint: '以 a 开头', reason: '名词 apple' },
  })
  const practical = await send({
    action: 'exercise',
    exercise: {
      kind: 'short',
      subject: 'Go 实战',
      prompt: '复核代码 close(ch); ch <- 1 并说明修复方法',
      key: '在所有发送结束后关闭通道',
      hint: '考虑通道所有权',
      reason: '向已关闭的通道发送会 panic',
    },
  })
  await tab.eval("location.hash='#practice/training'")
  const subject = "document.querySelector('[aria-label=按学科选题]')"
  await select("document.querySelector('[aria-label=按题型选题]')", 'blank')
  for (const key of ['英语', '数学']) {
    await select(subject, 'name:' + key)
    await check("document.body.innerText.includes('匹配 1 题')")
    await tab.eval(
      "[...document.querySelectorAll('label')].find(el=>el.innerText.includes(" +
        JSON.stringify(key + ' · 填空') +
        ")).querySelector('input').click()",
    )
  }
  await check("document.body.innerText.includes('已选 2 / 50 题')")
  await tab.eval('document.querySelector(\'[aria-label="上移第 2 题"]\').click()')
  await check(
    "document.querySelector('[aria-label=本卷题序] li').innerText.includes('数学') && document.documentElement.scrollWidth<=390",
  )
  await select("document.querySelector('[aria-label=按题型选题]')", 'short')
  await select(subject, 'name:Go 实战')
  await check("document.body.innerText.includes('匹配 1 题')")
  await tab.eval(
    "[...document.querySelectorAll('label')].find(el=>el.innerText.includes('Go 实战 · 简答')).querySelector('input').click()",
  )
  await click('开始训练 · 3 题')
  const field = "document.querySelector('[aria-label=我的回答]')"
  await answer(field, '3')
  await click('轻松')
  await click('提交回答')
  await check("document.body.innerText.includes('2 / 3')")
  await answer(field, 'apple')
  await click('看提示')
  await check("document.body.innerText.includes('以 a 开头')")
  await click('轻松')
  await click('提交回答')
  await check("document.body.innerText.includes('3 / 3')")
  await answer(field, '发送者应在发送结束后关闭通道，避免再次发送导致 panic。')
  await click('轻松')
  await click('提交回答')
  await check("document.body.innerText.includes('看过提示') && document.body.innerText.includes('待复核')")
  const board = (await app.api('GET', training)).json
  const session = board.sessions.find((s) => s.set.mode === 'strict')
  assert.deepEqual(session.set.items, [math, english, practical])
  assert.deepEqual(
    session.results.map((id) => {
      const a = board.attempts[id]
      return [a.question.subject, a.status, a.help]
    }),
    [
      ['数学', 'passed', 0],
      ['英语', 'assisted', 1],
      ['Go 实战', 'pending', 0],
    ],
  )
  console.log('通过按学科和题型联合筛选、跨学科重排、窄屏独立作答、提示降级和代码纠错待复核')
  browser.close()
}
try {
  await verify()
} finally {
  model.closeAllConnections()
  model.close()
  for (const child of children) child.kill()
  await sleep(400)
  rmSync(root, { recursive: true, force: true, maxRetries: 3 })
}
