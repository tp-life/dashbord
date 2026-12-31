#!/usr/bin/env node
// 在临时数据目录运行工作台与 Chrome，验证学习报告与独立授权。
import { randomUUID } from 'node:crypto'
import assert from 'node:assert/strict'
import { mkdtempSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { sleep, startChrome, startDashbord } from './lib/e2e-harness.mjs'

const root = mkdtempSync(join(tmpdir(), 'practice-reports-'))
const children = []
const chrome = process.env.CHROME || 'google-chrome-stable'
const binary = resolve(process.argv[2] || 'bin/dashbord')

/** verify 无参数，在一次性实例中验证报告预览、存档、笔记和追问。异步完成，任一断言失败即抛错。 */
async function verify() {
  const app = await startDashbord(binary, join(root, 'data'), children)
  const browser = await startChrome(chrome, root, children)
  const feature = (await app.api('GET', '/api/features')).json.find(f => f.id === 'practice')
  if (!feature.enabled) assert.equal((await app.api('PUT', '/api/features/practice', { enabled: true })).status, 200)
  const notes = (await app.api('GET', '/api/features')).json.find(f => f.id === 'notes')
  if (!notes.enabled) assert.equal((await app.api('PUT', '/api/features/notes', { enabled: true })).status, 200)
  /** exercise 接收临时训练命令，返回写入后的编号，失败时终止，不触碰正式数据。 */
  async function exercise(command) {
    const id = randomUUID()
    const result = await app.api('POST', '/api/practice/training', { id, ...command })
    assert.equal(result.status, 200, JSON.stringify(result.json))
    return id
  }
  const item = await exercise({ action: 'exercise', exercise: { kind: 'blank', prompt: '一个数字', key: '98213', reason: '不应出现在报告的参考答案', hint: '数字' } })
  const first = await exercise({ action: 'start', set: { title: '练习一', mode: 'strict', scene: '计数', items: [item] } })
  const head = await exercise({ action: 'submit', base: first, answer: '98213', raw: 'good' })
  const t = await browser.tab(app.base + '/#practice/reports:' + head, { wait: 1800 })
  /** check 接收浏览器表达式 expr，等待页面完成异步刷新，返回真值。超时仅输出本次模拟页的可见文字。 */
  async function check(expr) {
    if (process.env.PRACTICE_TRACE) console.log(new Date().toISOString(), expr.slice(0,150))
    const result = await t.until(expr, 7000)
    assert.equal(result, true, expr + ' ' + (await t.eval('document.body.innerText.slice(-900)')))
  }
  /** click 接收按钮标题 text，按可见文本触发一次点击并等待过渡。不存在时失败，避免误以为已保存。 */
  async function click(text) {
    // 打开历史报告时，外层表单仍可能在等待读取回执。检查继承的禁用状态，避免把浏览器忽略的点击当作已经提交。
    const value = JSON.stringify(text)
    await check(`(()=>{const b=[...document.querySelectorAll('button')].find(x=>x.textContent.trim()===${value} && !x.matches(':disabled'));if(!b)return false;b.click();return true})()`)
    await sleep(400)
  }


  await check("document.body.innerText.includes('会话报告 · 练习一')")
  await click('保存到报告历史')
  const catalog = (await app.api('GET','/api/practice/reports')).json
  assert.equal(catalog.reports.length,1)
  const id = catalog.reports[0].id
  const data = (await app.api('POST','/api/practice/reports',{ action:'markdown',id })).json.markdown
  assert.match(data,/独立通过 1 \/ 1/)
  assert.ok(!data.includes('98213'))
  await click('预览笔记')
  await check("document.querySelector('pre')?.innerText.includes('一个数字')")
  await click('确认保存这份笔记')
  await check("document.body.innerText.includes('报告已存为笔记')")
  await click('移入回收站')
  assert.equal((await app.api('POST','/api/practice/reports',{ action:'markdown',id })).status,409)
  await click('回收站')
  await click('恢复报告')
  await click('返回历史')
  await check("[...document.querySelectorAll('button')].some(x=>{if(x.matches(':disabled')||!x.textContent.includes('会话报告 · 练习一'))return false;x.click();return true})")
  // 完整历史期内没有测试数据。验证空周期也能逐期保存进度，切换优先级、刷新页面和取消不会创建空报告。
  await t.eval(`(()=>{const el=document.querySelector('input[aria-label=补齐期数]');Object.getOwnPropertyDescriptor(HTMLInputElement.prototype,'value').set.call(el,'31');el.dispatchEvent(new Event('input',{bubbles:true}))})()`)
  await click('确认补齐报告')
  await click('暂停任务')
  await check("document.body.innerText.includes('日报 · 已暂停')")
  const jobs = '/api/practice/reports?jobs=1'
  const frozen = (await app.api('GET',jobs)).json.jobs[0]
  assert.equal(frozen.state,'paused')
  await click('优先处理')
  await t.eval('location.reload()')
  await check("document.body.innerText.includes('日报 · 已暂停')")
  assert.equal((await app.api('GET',jobs)).json.jobs[0].done,frozen.done)
  await click('继续任务')
  await check("document.body.innerText.includes('日报 · 运行中')")
  await click('取消任务')
  await click('确认取消任务')
  await check("document.body.innerText.includes('日报 · 已取消')")
  const cancelled = (await app.api('GET',jobs)).json.jobs[0]
  assert.ok(cancelled.done>frozen.done && cancelled.done<31 && cancelled.priority)
  await click('确认补齐报告')
  await check("document.body.innerText.includes('日报 · 已完成 · 7 / 7')")
  assert.equal((await app.api('GET',jobs)).json.jobs[1].done,cancelled.done)
  assert.equal((await app.api('GET','/api/practice/reports')).json.reports.length,1)
  console.log('通过本机报告队列、暂停刷新、优先级、继续、取消与空周期跳过')
  await click('向导师追问')
  await check("document.querySelector('textarea[aria-label=报告追问草稿]')?.value.includes('一个数字')")
  assert.equal((await app.api('GET','/api/practice/tutor')).json.calls?.length ?? 0,0)
  console.log('通过会话报告预览、保存、授权写笔记、回收与恢复、生成本地追问草稿')
  browser.close()
  // 仅中断脚本自建的临时工作台进程。保留原数据目录，从另一端口启动，确认本机检查点不依赖浏览器状态或进程内存。
  const batchID = randomUUID()
  const started = await app.api('POST',jobs,{ id:batchID, action:'start', confirm:true, kind:'weekly', total:9, anchor:catalog.day })
  assert.equal(started.status,200)
  await sleep(850)
  const prior = (await app.api('GET',jobs)).json.jobs.find(j=>j.id===batchID)
  assert.ok(prior.done>0 && prior.done<9)
  const child = children[0]
  assert.equal(child.kill('SIGKILL'),true)
  for (let i=0;i<60 && child.exitCode===null && child.signalCode===null;i++) await sleep(50)
  assert.equal(child.signalCode,'SIGKILL')
  const restarted = await startDashbord(binary,join(root,'data'),children)
  let resumed
  for (let i=0;i<70;i++) {
    const rows = (await restarted.api('GET',jobs)).json.jobs
    assert.equal(rows.filter(j=>j.id===batchID).length,1)
    resumed = rows.find(j=>j.id===batchID)
    assert.ok(resumed.done>=prior.done)
    if (resumed.state==='done') break
    await sleep(150)
  }
  assert.equal(resumed.done,9)
  assert.equal(resumed.state,'done')
  assert.equal((await restarted.api('GET','/api/practice/reports')).json.reports.length,1)
  console.log('通过临时工作台进程中断与跨重启断点接续')
}

try { await verify() }
finally {
  // 只结束本脚本启动的进程，不接触用户工作台或默认 Chrome 配置。
  for (const child of children) child.kill()
  await sleep(450)
  rmSync(root, { recursive: true, force: true, maxRetries: 3 })
}
