#!/usr/bin/env node
// 用临时工作区核对同一作答的多次归因、部分交卷和复测凭据。测试结束时关闭浏览器并清理隔离目录。
import assert from 'node:assert/strict'
import { randomUUID } from 'node:crypto'
import { mkdtempSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { sleep, startChrome, startDashbord } from './lib/e2e-harness.mjs'

const root = mkdtempSync(join(tmpdir(), 'practice-retest-'))
const children = []
try {
  const app = await startDashbord(resolve(process.argv[2] || 'bin/dashbord'), join(root, 'data'), children)
  const browser = await startChrome(process.env.CHROME || 'google-chrome-stable', root, children)
  const feature = (await app.api('GET', '/api/features')).json.find((f) => f.id === 'practice')
  if (!feature.enabled) assert.equal((await app.api('PUT', '/api/features/practice', { enabled: true })).status, 200)
  const path = '/api/practice/training'
  /** read 无参数，返回训练看板的异步快照。服务异常时给出原始错误，避免把失败响应当成空看板。 */
  async function read() {
    const res = await app.api('GET', path)
    assert.equal(res.status, 200, res.text)
    return res.json
  }
  /** send 接收命令对象 cmd 和预期状态码数字 status，异步返回本次操作号。保存或冲突行为不符时抛错。 */
  async function send(cmd, status = 200) {
    const res = await app.api('POST', path, { id: randomUUID(), ...cmd })
    assert.equal(res.status, status, res.text)
    return res.json.id
  }
  const items = (await read()).starter.slice(0, 2)
  const set = { title: '双题复测', scene: 'Go', mode: 'exam', minutes: 20, items }
  const start = await send({ action: 'start', set })
  const first = await send({ action: 'submit', base: start, answer: 'A', raw: 'good' })
  const pending = await read()
  assert.equal(pending.attempts[first].status, 'pending')
  assert.ok(!pending.attempts[first].question.key && !pending.attempts[first].answer && !pending.attempts[first].check)
  assert.equal(pending.weaknesses.length, 0)
  await send({ action: 'cause', base: first, cause: '边界' }, 409)
  const second = await send({ action: 'submit', base: first, answer: '对', raw: 'good' })
  const cause = await send({ action: 'cause', base: first, cause: '概念', more: ['思路'] })
  await send({ action: 'cause', base: cause, cause: '边界', more: ['表达'] })
  await send({ action: 'cause', base: second, cause: '边界' })
  const corrected = await read()
  assert.deepEqual(corrected.attempts[first].attribution.kinds, ['边界', '表达'])
  assert.equal(corrected.attempts[first].cause_history.length, 2)
  assert.ok(!corrected.weaknesses.some((w) => w.cause === '概念' || w.cause === '思路'))
  const retest = { title: set.title, scene: set.scene, items, mode: 'retest', retry: [first, second] }
  const open = { action: 'start', id: randomUUID(), set: retest, check_cause: '边界' }
  await send({ ...open, check_cause: '概念' }, 409)
  const head = await send(open)
  const proof = await send({ action: 'submit', base: head, answer: 'B', raw: 'easy' })
  const mid = await read()
  assert.equal(mid.attempts[proof].status, 'pending')
  assert.ok(!mid.attempts[first].resolved)
  assert.equal(await send(open), head)
  await send({ action: 'start', set: { ...retest, items: [items[0]], retry: [first] } }, 409)
  const url = app.base + '/#practice/feedback:' + first
  const page = await browser.tab(url, { wait: 1000 })
  assert.ok(await page.until("document.body.innerText.includes('继续已有复测')"))
  // 第二题经尝试、提示和参考答案后答对，不能顺带消除第二条困难，也不能影响首题独立通过的结论。
  const hint = await send({ action: 'hint', base: proof, answer: '对' })
  const reveal = await send({ action: 'reveal', base: hint, answer: '对' })
  const assisted = await send({ action: 'submit', base: reveal, answer: '错', raw: 'easy' })
  const done = await read()
  assert.equal(done.attempts[first].resolution, proof)
  assert.ok(done.attempts[first].resolved_at >= done.attempts[assisted].at)
  assert.ok(!done.attempts[second].resolved)
  assert.equal(done.attempts[assisted].status, 'assisted')
  assert.equal(done.attempts[assisted].help, 2)
  const phone = await browser.tab(url, { width: 390, height: 844, wait: 1000 })
  assert.ok(await phone.until("document.body.innerText.includes('查看复测依据')"))
  await phone.eval(`document.querySelector('a[href="#practice/feedback:${proof}"]').click()`)
  assert.ok(
    await phone.until(
      `location.hash==='#practice/feedback:${proof}' && !!document.querySelector('a[href="#practice/feedback:${first}"]')`,
    ),
  )
  assert.ok(await phone.eval('document.documentElement.scrollWidth <= 390'))
  browser.close()
  console.log('通过错因更正、复测防重、交卷边界、辅助限制和原题双向跳转检查')
} finally {
  for (const child of children) child.kill()
  await sleep(400)
  rmSync(root, { recursive: true, force: true, maxRetries: 3 })
}
