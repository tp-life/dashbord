#!/usr/bin/env node
// 用一次性数据目录及浏览器验证错题归集、关联与开卷保护。仅操作临时实例，退出后清理本次测试的数据和进程。
import { randomUUID } from 'node:crypto'
import assert from 'node:assert/strict'
import { mkdtempSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { sleep, startChrome, startDashbord } from './lib/e2e-harness.mjs'

const root = mkdtempSync(join(tmpdir(), 'practice-mistakes-'))
const children = []

/** verify 无参数，返回异步验收任务。关联误写、原始数据泄露、定位错误或页面超时都会抛出断言错误。 */
async function verify() {
  const app = await startDashbord(resolve(process.argv[2] || 'bin/dashbord'), join(root, 'data'), children)
  const browser = await startChrome(process.env.CHROME || 'google-chrome-stable', root, children)
  const feature = (await app.api('GET', '/api/features')).json.find(f => f.id === 'practice')
  if (!feature.enabled) assert.equal((await app.api('PUT', '/api/features/practice', { enabled: true })).status, 200)

  /** check 接收浏览器表达式字符串，等待条件成立。超时显示末尾页面文本，便于复核异步加载问题。 */
  async function check(expr) {
    assert.equal(await tab.until(expr, 6500), true, expr + '\n' + await tab.eval(`JSON.stringify([...document.querySelectorAll('[data-study-return]')].map(el => [el.getAttribute('href'),el.getBoundingClientRect().top])) + document.body.innerText.slice(-1000)`))
  }
  /** click 接收按钮文字，返回点击完成的异步任务。仅使用可见且可用的按钮，缺失时超时失败。 */
  async function click(label) {
    await check(`[...document.querySelectorAll('button,a')].some(b=>{if(!b.getClientRects().length||b.disabled||b.innerText.trim()!==${JSON.stringify(label)})return false;b.click();return true})`)
    await sleep(160)
  }
  /** post 接收模块路径和请求对象，返回临时实例的 JSON 回执。非成功状态立即中止，不能在真实数据目录运行。 */
  async function post(path, body) {
    const res = await app.api('POST', '/api/practice/' + path, body)
    assert.ok(res.status >= 200 && res.status < 300, path + ' ' + JSON.stringify(res.json))
    return res.json
  }
  const concept = randomUUID(), goal = randomUUID()
  await post('goals', { id: goal, operation: goal, goal: { title: '并发练习', subject: 'Go', minutes: 25, criteria: '通过独立复测',
    status: 'active', accepted: [], nodes: [{ id: randomUUID(), title: '理解通道', concept_id: concept, concept: '通道', minutes: 10, requires: [] }] } })
  const attempt = await post('problems/two-sum/attempts', { grade: 'hard', code: 'private-source', notes: 'private-note' })
  await post('problems/hidden/attempts', { mode: 'interview', grade: 'again' })
  const items = (await app.api('GET', '/api/practice/training')).json.starter.slice(0, 2)
  const set = { title: '通道考查', mode: 'strict', scene: 'Go', concept, items }
  const base = await post('training', { action: 'start', id: randomUUID(), set })
  const first = await post('training', { action: 'submit', id: randomUUID(), base: base.id, answer: 'A', raw: 'good' })
  /** read 无参数，获取当前分组快照。意外出现未交卷题、原答案或用户代码时抛出断言错误。 */
  async function read() {
    const res = await app.api('GET', '/api/practice/mistakes?groups=1')
    assert.equal(res.status, 200)
    assert.doesNotMatch(JSON.stringify(res.json), /private-|hidden|关闭后仍可接收|nil 通道永远无法就绪/)
    return res.json.index
  }
  assert.equal(Object.keys((await read()).entries).length, 1)
  assert.equal((await app.api('GET', '/api/practice/training?weak=' + first.id)).json.weak, undefined)
  const second = await post('training', { action: 'submit', id: randomUUID(), base: first.id, answer: '对', raw: 'good' })
  const heads = []
  for (const entry of [first, second]) heads.push(await post('training', { id: randomUUID(), action: 'cause', base: entry.id, cause: '边界' }))
  assert.equal((await app.api('PUT', '/api/practice/attempts/' + attempt.id + '/cause', { operation: randomUUID(), kind: '边界', heads: [] })).status, 200)
  const tab = await browser.tab(app.base + '/#practice/mistakes', { width: 390, height: 844, wait: 1500 })
  await click('跨题补弱')
  await check("document.body.innerText.includes('未关联知识点') && document.body.innerText.includes('2 题 · 2 次困难')")
  await tab.eval("document.querySelectorAll('details').forEach(d=>d.open=true)")
  await check("!!document.querySelector('[aria-label=关联知识点]')")
  await tab.eval("(()=>{const s=document.querySelector('[aria-label=关联知识点]');s.selectedIndex=1;s.dispatchEvent(new Event('change',{bubbles:true}))})()")
  await click('确认关联证据')
  await check("document.body.innerText.includes('3 题 · 3 次困难')")
  assert.equal((await read()).groups.length, 1)
  await check('document.documentElement.scrollWidth <= innerWidth')
  console.log('通过交卷限制、隐私字段隔离、手机关联算法错题与跨题归集')
  // 先定位用户从今日学习点开的那一次困难，再允许加入其他同类题。退出核对不应留下试卷。
  const advice = 'a[href^="#practice/weak:"]'
  // 模拟一次只影响建议的请求失败。今日学习的其他入口仍可用，手动重试后重新核对权限。
  await tab.eval(`(()=>{
    const original=window.fetch
    window.fetch=function(...args) {
      if (String(args[0]).includes('/tutor/advice?place=home')) {
        window.fetch=original
        return Promise.resolve(new Response('{}',{status:503}))
      }
      return original.apply(this,args)
    }
    location.hash='#practice/today'
  })()`)
  await click('重试建议')
  // 学习变更推送可能在两次浏览器指令之间卸载建议。用同一次 DOM 读取记录位置并打开对应建议。
  const original = await tab.until(`(()=>{
    const a=document.querySelector('${advice}')
    if(!a) return false
    a.scrollIntoView({block:'center'})
    const position={url:a.hash,y:a.getBoundingClientRect().top}
    a.click()
    return position
  })()`, 6500)
  assert.ok(original?.url, JSON.stringify(original))
  await check("document.body.innerText.includes('开始本组复测 · 1 题') && document.querySelector('[aria-label=按补弱场景筛选]')?.value==='Go'")
  await check(`[...document.querySelectorAll('button')].some(b=>b.innerText.includes('仅原题') && b.getBoundingClientRect().top>0 && b.getBoundingClientRect().bottom<innerHeight)`)
  assert.ok([first.id, second.id].includes(original.url.split(':')[1]))
  await click('含同类题 · 2 题')
  await check("document.body.innerText.includes('开始本组复测 · 2 题')")
  await check('document.documentElement.scrollWidth <= innerWidth')
  await click('返回今日学习')
  await sleep(1400)
  await check(`Math.abs(document.querySelector('a[href="${original.url}"]')?.getBoundingClientRect().top - ${original.y}) < 6`)
  assert.equal((await app.api('GET', '/api/practice/training')).json.sessions.length, 1)
  console.log('通过今日建议定位、同类题预选、返回位置与只读预览')
  await tab.eval("location.hash='#practice/mistakes:groups'")
  // 刷新后仍定位跨题视图。反馈页应能直接返回错题本，不能意外切到目标页。
  await check("location.hash==='#practice/mistakes:groups'")
  await tab.reload(900)
  await check("document.body.innerText.includes('3 题 · 3 次困难')")
  await tab.eval("document.querySelectorAll('details').forEach(d=>d.open=true)")
  // 以真实按钮的屏幕坐标检查嵌套滚动区。展开历史后应回到同一条记录。
  const action = 'button[data-study-return$=":' + first.id + '"]'
  await tab.eval(`(()=>{for(const [key,value] of [['按知识点筛选','${concept}'],['按场景筛选','Go'],['按每次错因筛选','边界']]){
    const select=document.querySelector('[aria-label="'+key+'"]'); select.value=value; select.dispatchEvent(new Event('change',{bubbles:true}))}})()`)
  const position = await tab.eval(`(()=>{const a=document.querySelector('${action}');a.scrollIntoView({block:'center'});return a.getBoundingClientRect().top})()`)
  await tab.eval(`document.querySelector('${action}').click()`)

  await check("document.body.innerText.includes('关联的专项作答')")
  await click('返回错题本')
  await check(`document.querySelector('[aria-label=按知识点筛选]')?.value==='${concept}' && document.querySelector('[aria-label=按场景筛选]')?.value==='Go' && document.querySelector('[aria-label=按每次错因筛选]')?.value==='边界'`)
  await check(`document.querySelector('${action}')?.closest('details').open && Math.abs(document.querySelector('${action}').getBoundingClientRect().top - ${position}) < 6`)
  console.log('通过跨题筛选、展开状态与作答位置恢复')
  await click('核对专项复测 · 2 题')
  await check("document.body.innerText.includes('核对错题复测')")
  await click('开始本组复测 · 2 题')
  await check("document.body.innerText.includes('1 / 2')")
  const training = (await app.api('GET', '/api/practice/training')).json
  const opened = training.sessions.find(s => s.set.mode === 'retest')
  assert.deepEqual([...opened.set.retry].sort(), [first.id, second.id].sort())
  const receipt = { action: 'start', id: opened.session, set: opened.set, check_cause: '边界' }
  assert.equal((await post('training', receipt)).id, opened.session)
  // 已开卷的来源不能被另一端重复选入。完成后，各组按当前错因更新。
  assert.equal((await app.api('POST', '/api/practice/training', { ...receipt, id: randomUUID() })).status, 409)
  await tab.eval(`location.hash='${original.url}'`)
  await check("document.body.innerText.includes('继续复测') && !document.body.innerText.includes('开始本组复测')")
  await click('继续复测')
  await check("document.body.innerText.includes('1 / 2')")
  let head = opened.head
  for (const item of opened.set.items) {
    head = (await post('training', { action: 'submit', id: randomUUID(), base: head, answer: item === items[0] ? 'B' : '错', raw: 'good' })).id
  }
  await tab.reload(850)
  await check("document.body.innerText.includes('这次困难已解决')")
  assert.equal((await read()).groups[0].open, 1)
  await post('training', { action: 'cause', id: randomUUID(), base: heads[0].id, cause: '思路' })
  const result = await read()
  assert.equal(result.groups.length, 2)
  assert.equal(result.groups.find(g => g.cause === '思路').open, 0)
  console.log('通过核对后开卷、同号重试、重复组卷拦截、逐项解除和历史改因')
  browser.close()
}

try { await verify() }
finally {
  for (const child of children) child.kill()
  await sleep(400)
  rmSync(root, { recursive: true, force: true, maxRetries: 3 })
}
