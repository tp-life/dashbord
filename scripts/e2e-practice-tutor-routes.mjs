#!/usr/bin/env node
// 使用独立数据目录和回环模型服务，覆盖六类报告的真实生成、追问授权、用途模型、预算失效和失败停止。
import assert from 'node:assert/strict'
import { randomUUID } from 'node:crypto'
import { mkdtempSync, rmSync } from 'node:fs'
import { createServer } from 'node:http'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { sleep, startChrome, startDashbord } from './lib/e2e-harness.mjs'

const root = mkdtempSync(join(tmpdir(), 'practice-tutor-routes-'))
const children = []
const calls = []

/** respond 接收模拟请求 req 和响应 res，按模型名返回成功或不可用。正文格式异常会使测试失败。 */
async function respond(req, res) {
  let raw = ''
  for await (const chunk of req) raw += chunk
  const input = JSON.parse(raw)
  calls.push(input)
  if (input.model === 'missing') {
    res.writeHead(503)
    res.end()
    return
  }
  const content = JSON.stringify({ answer: '核对边界。', basis: '', inference: '', next: '再独立尝试一次。' })
  res.setHeader('content-type', 'application/json')
  res.end(
    JSON.stringify({
      choices: [{ finish_reason: 'stop', message: { content } }],
      usage: { prompt_tokens: 75, completion_tokens: 32 },
    }),
  )
}
const model = createServer(respond)

/** verify 无参数，异步验证从目标到报告与单次授权的完整流程。身份、价格、次数或正文范围不一致即失败。 */
async function verify() {
  await new Promise((resolve) => model.listen(0, '127.0.0.1', resolve))
  const app = await startDashbord(resolve(process.argv[2] || 'bin/dashbord'), join(root, 'data'), children)
  for (const feature of ['practice', 'notes']) {
    if (!(await app.api('GET', '/api/features')).json.find((f) => f.id === feature).enabled)
      assert.equal((await app.api('PUT', '/api/features/' + feature, { enabled: true })).status, 200)
  }
  const ai = {
    provider: 'openai',
    model: 'normal',
    api_key: 'local-test',
    base_url: 'http://127.0.0.1:' + model.address().port + '/v1',
  }
  const headers = { 'X-Practice-Scope': (await app.api('GET', '/api/practice/tutor')).json.scope }
  /** request 接收相对路径字符串、可选命令对象和是否预期拒绝，返回解析结果。HTTP 状态与预期不一致时抛错。 */
  async function request(path, body, reject = false) {
    const res = await app.api(body ? 'POST' : 'GET', '/api/practice/' + path, body, headers)
    if (reject) assert.ok([400, 403, 409, 422, 502, 503].includes(res.status), path + ' ' + res.status + ' ' + res.text)
    else assert.equal(res.status, 200, path + ' ' + res.text)
    return res.json
  }
  const goal = randomUUID(),
    node = randomUUID(),
    criteria = '通过边界检查'
  const draft = {
    title: '队列训练',
    subject: '编程',
    criteria,
    accepted: [],
    status: 'active',
    minutes: 20,
    nodes: [{ id: node, title: '检查边界', minutes: 10, requires: [] }],
  }
  await request('goals', { operation: goal, id: goal, goal: draft })
  const version = (await request('goals')).items[0].version
  await request('goals', {
    id: goal,
    operation: randomUUID(),
    version,
    goal: { ...draft, status: 'completed', accepted: [criteria] },
  })
  const item = randomUUID(),
    start = randomUUID(),
    drill = randomUUID()
  await request('training', {
    id: item,
    action: 'exercise',
    exercise: { kind: 'blank', prompt: '队列初始长度', key: '98213', reason: '不允许带出的答案', hint: '数字' },
  })
  await request('training', {
    id: start,
    action: 'start',
    set: { title: '队列练习', mode: 'strict', scene: '编程', items: [item] },
  })
  await request('training', { id: drill, action: 'submit', base: start, answer: '98213', raw: 'good' })
  const path = 'reports?zone=UTC'
  const { day } = await request(path)
  const ids = []
  for (const select of [
    { kind: 'session', drill },
    { kind: 'daily' },
    { kind: 'weekly' },
    { kind: 'monthly' },
    { kind: 'stage', goal, node },
    { kind: 'goal', goal },
  ]) {
    const { report } = await request(path, { action: 'preview', scope: { day, ...select } })
    assert.equal(report.scope.kind, select.kind)
    const id = report.id
    await request(path, { action: 'save', id, scope: report.scope })
    const { markdown } = await request(path, { action: 'markdown', id })
    assert.ok(markdown.includes(report.title))
    assert.ok(!markdown.includes('98213'))
    ids.push(id)
  }
  assert.equal(new Set(ids).size, 6)
  assert.equal((await request(path)).reports.length, 6)
  // 增加同类不同会话。以两个明确的编号核对交换顺序，避免只验证目录中出现了两段标题。
  const second = randomUUID()
  await request('training', {
    id: second,
    action: 'start',
    set: { title: '复核队列', mode: 'strict', scene: '编程', items: [item] },
  })
  const next = randomUUID()
  await request('training', { id: next, action: 'submit', base: second, answer: '1', raw: 'again' })
  const { report: other } = await request(path, { action: 'preview', scope: { day, kind: 'session', drill: next } })
  await request(path, { action: 'save', id: other.id, scope: other.scope })
  const browser = await startChrome(process.env.CHROME || 'google-chrome-stable', root, children)
  const tab = await browser.tab(app.base + '/#practice/reports', { wait: 1100 })
  /** click 接收按钮文字和可选报告号，异步触发唯一目标按钮。按钮不可用或未出现时抛错。 */
  async function click(label, id = '') {
    assert.ok(
      await tab.until(
        `[...document.querySelectorAll('button')].some(b=>{if(b.innerText.trim()!==${JSON.stringify(label)}||b.disabled||!b.parentElement.innerText.includes('${id.slice(0, 10)}'))return false;b.click();return true})`,
        6000,
      ),
    )
  }
  await click('选作基准', ids[0])
  await click('与基准对照', other.id)
  const compare = "document.querySelector('[aria-label=存档对照]')"
  assert.ok(
    await tab.until(compare + `?.querySelector('caption') && ${compare}.innerText.includes('${ids[0].slice(0, 10)}')`, 6000),
  )
  await click('交换顺序')
  assert.ok(
    await tab.until(
      compare + `?.querySelector('caption') && ${compare}.querySelector('strong').innerText.includes('${other.id.slice(0, 10)}')`,
      6000,
    ),
  )
  // 先关闭对照页，再配置替身。宿主启动时的其他可选服务不能混入本次统计。
  await tab.close()
  browser.close()
  assert.equal((await app.api('PUT', '/api/ai/settings', ai)).status, 200)
  const id = ids[0]
  for (const value of ['daily', 'weekly', 'monthly', 'off']) {
    const parents = (await request(path)).schedule.heads
    await request(path, { action: 'edit', edit: { field: 'schedule', value, parents, since: day } })
    assert.equal((await request(path)).schedule.choices[0].value, value)
  }
  await request(path, { action: 'edit', edit: { report: id, field: 'memo', value: '私人批注', parents: [] } })
  const { token, markdown } = await request(path, { action: 'prepare_note', id })
  const question = await request(path, { action: 'follow', id })
  assert.equal(question.scope, headers['X-Practice-Scope'])
  assert.ok(!markdown.includes('私人批注') && !question.text.includes('私人批注'))
  assert.equal(calls.length, 0)
  const budget = 'tutor?budget=1'
  /** save 接收用途模型名和单价数字，异步按所见版本保存限额。配置过期或价格越权会失败。 */
  async function save(code_model, input_rate) {
    const { policy, route } = await request(budget)
    await request(budget, {
      id: randomUUID(),
      confirm: true,
      route,
      parents: policy.heads,
      limits: {
        mode: 'limited',
        day_calls: 50,
        local_only: true,
        code_model,
        light_model: 'fast',
        reason_model: 'reason',
        input_rate,
        output_rate: 2000,
      },
    })
  }
  await save('code', 1000)
  const plain = { purpose: 'coach', mode: 'quick', text: '演示边界' }
  const input = { ...plain, text: question.text, report: question.report }
  const preview = await request('tutor', { action: 'preview', input })
  assert.ok(preview.quote.micros > 0)
  await request('tutor/queue', { action: 'add', confirm: true, id: preview.id, input }, true)
  for (const value of ['trash', 'restore']) {
    const parents = (await request(path)).reports.find((row) => row.id === id).heads
    await request(path, { action: 'edit', edit: { field: 'visibility', value, parents, report: id } })
    await request('tutor', { action: 'preview', input }, true)
  }
  await request(path, { action: 'note', id, token }, true)
  await request('tutor', { action: 'run', id: preview.id, confirm: true, input }, true)
  assert.equal(calls.length, 0)
  const fresh = await request(path, { action: 'follow', id })
  input.report = fresh.report
  input.text = '只讨论队列'
  const allowed = await request('tutor', { action: 'preview', input })
  await request('tutor', { action: 'run', id: allowed.id, confirm: true, input })
  assert.ok(calls[0].messages[1].content.includes(input.text))
  assert.ok(!JSON.stringify(calls[0]).includes('队列练习'))
  console.log('通过六类报告存档、导出、周期修改、批注隔离、回收再恢复和删减后重新授权')
  const source = { ...plain, mode: 'source' }
  const old = await request('tutor', { action: 'preview', input: source })
  assert.equal(old.route.model, 'code')
  assert.equal(old.quote.micros, 0)
  await request('tutor/queue', { action: 'add', id: old.id, input: source, confirm: true }, true)
  await save('code', 1500)
  await request('tutor', { action: 'run', id: old.id, input: source, confirm: true }, true)
  for (const [mode, want] of [
    ['source', 'code'],
    ['principles', 'reason'],
  ]) {
    const input = { ...plain, mode }
    const ticket = await request('tutor', { action: 'preview', input })
    assert.equal(ticket.route.model, want)
    assert.equal(ticket.route.base_model, 'normal')
    await request('tutor', { action: 'run', id: ticket.id, input, confirm: true })
  }
  assert.equal((await request(budget)).today.unpriced, 2)
  await save('missing', 1500)
  const missing = await request('tutor', { action: 'preview', input: source })
  await request('tutor', { action: 'run', id: missing.id, input: source, confirm: true }, true)
  assert.deepEqual(
    calls.map((c) => c.model),
    ['normal', 'code', 'reason', 'missing'],
  )
  assert.equal((await app.api('PUT', '/api/ai/settings', { ...ai, model: 'changed' })).status, 200)
  await request('tutor', { action: 'preview', input: source }, true)
  assert.equal(calls.length, 4)
  console.log('通过实际用途选路、变价撤权、未计价任务拒绝排队和不可用模型停止')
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
