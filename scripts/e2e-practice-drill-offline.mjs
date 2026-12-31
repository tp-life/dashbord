#!/usr/bin/env node
// 在临时数据目录运行工作台与 Chrome，验证专项训练的离线补交、回执去重与冲突恢复。
import { randomUUID } from 'node:crypto'
import assert from 'node:assert/strict'
import { mkdtempSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { sleep, startChrome, startDashbord } from './lib/e2e-harness.mjs'

const root = mkdtempSync(join(tmpdir(), 'practice-drill-offline-'))
const children = []
const chrome = process.env.CHROME || 'google-chrome-stable'
const binary = resolve(process.argv[2] || 'bin/dashbord')

/** verify 无参数，在临时实例模拟浏览器丢失连接和回执，检查服务端与本机两份状态。异步完成，任一断言失败即抛错。 */
async function verify() {
  const app = await startDashbord(binary, join(root, 'data'), children)
  const browser = await startChrome(chrome, root, children)
  const feature = (await app.api('GET', '/api/features')).json.find(f => f.id === 'practice')
  if (!feature.enabled) assert.equal((await app.api('PUT', '/api/features/practice', { enabled: true })).status, 200)
  const path = '/api/practice/training'
  /** post 接收训练意图对象，返回写入标识字符串。服务器拒绝时立即失败。 */
  async function post(command) {
    const id = randomUUID()
    const reply = await app.api('POST', path, { id, ...command })
    assert.equal(reply.status, 200, JSON.stringify(reply.json))
    assert.equal(reply.json.id, id)
    return id
  }
  const q = await post({ action: 'exercise', exercise: { kind: 'blank', prompt: '无缓冲通道容量？', key: '0', hint: '没有缓冲区', reason: '无法预存值' } })
  /** start 接收唯一的训练名称字符串，异步返回会话版本号。写入异常由 post 报告。 */
  function start(title) {
    return post({ action: 'start', set: { title, scene: 'Go', mode: 'strict', items: [q] } })
  }
  await start('先存后交')
  const conflict = await start('异端修改')
  await start('丢失回执')
  await start('继续输入')
  const second = await post({ action: 'exercise', exercise: { kind: 'blank', prompt: '第二题的题面', key: '第二份回答', hint: '第二题提示', reason: '第二题解析' } })
  const paper = await post({ action: 'start', set: { title: '原页接续', scene: 'Go', mode: 'strict', items: [q, second] } })
  const pending = "Object.keys(localStorage).filter(k=>k.startsWith('practice.drill.v1.'))"
  let t = await browser.tab(app.base + '/#practice/training', { wait: 1800 })
  /** check 接收浏览器表达式 expr，等待页面完成异步刷新，返回真值。超时仅输出本次模拟页的可见文字。 */
  async function check(expr) {
    if (process.env.PRACTICE_TRACE) console.log(new Date().toISOString(), expr.slice(0,150))
    const result = await t.until(expr, 7000)
    assert.equal(result, true, expr + ' ' + (await t.eval('document.body.innerText.slice(-900)')))
  }
  /** click 接收按钮标题 text，按可见文本触发一次点击并等待过渡。不存在时失败，避免误以为已保存。 */
  async function click(text) {
    const value = JSON.stringify(text)
    await check(`(()=>{const b=[...document.querySelectorAll('button')].find(x=>x.textContent.trim()===${value} && !x.disabled);if(!b)return false;b.click();return true})()`)
    await sleep(400)
  }
  /** enter 接收标题字符串，异步进入同名训练并等待可编辑题面。找不到目标时使测试失败。 */
  async function enter(title) {
    await check(`[...document.querySelectorAll('button')].some(b=>{if(!b.textContent.includes(${JSON.stringify(title)}))return false;b.click();return true})`)
    await check("!!document.querySelector('[aria-label=我的回答]')")
  }
  /** fill 接收回答字符串并替换当前文本。焦点丢失或输入失败会由后续断言检出。 */
  async function fill(text) {
    await t.eval("document.querySelector('[aria-label=我的回答]').select()")
    await t.type(text)
  }
  await enter('先存后交')
  await t.offline(true)
  await fill('草稿只留本机')
  await click('保存进度')
  await check(pending + '.length===1')
  await fill('0')
  await click('基本掌握')
  await click('提交回答')
  await check(pending + '.length===2 && document.body.innerText.includes("本题操作已存本机")')
  await check(pending + ".every(k=>!localStorage[k].includes('草稿只留本机')&&!localStorage[k].includes('先存后交'))")
  assert.equal(Object.keys((await app.api('GET', path)).json.attempts).length, 0)
  await t.close()
  t = await browser.tab(app.base + '/#practice/training')
  await check(pending + '.length===0')
  await enterResult()
  /** enterResult 无参数，检查重开后服务端唯一成绩及页面反馈。重复答题或补交顺序错误时抛错。 */
  async function enterResult() {
    await check("[...document.querySelectorAll('button')].some(b=>{if(!b.textContent.includes('先存后交')||!b.textContent.includes('查看结果'))return false;b.click();return true})")
    await check("document.body.innerText.includes('独立通过')")
    const attempts = Object.values((await app.api('GET', path)).json.attempts)
    assert.equal(attempts.length, 1)
    assert.equal(attempts[0].answer, '0')
    await click('返回训练列表')
  }
  console.log('通过断网保存、修改交卷、关闭重开与顺序补交')

  // 回执被丢弃时，真实写入已经完成。两个标签都应重试同一操作号，最终只新增一条作答。
  await enter('丢失回执')
  await fill('0')
  await click('基本掌握')
  await t.eval(`(()=>{
    const send=window.fetch.bind(window)
    window.fetch=async (url,init)=>{
      const reply=await send(url,init)
      if(init?.method==='POST'&&String(url).endsWith('/training')&&reply.ok){
        window.lost=true
        throw new Error('测试丢失回执')
      }
      return reply
    }
  })()`)
  await click('提交回答')
  await check('window.lost===true && ' + pending + '.length===1')
  await t.close()
  const [first, other] = await Promise.all([browser.tab(app.base + '/#practice/training'), browser.tab(app.base + '/#practice/training')])
  t = first
  await check(pending + '.length===0')
  assert.equal(Object.keys((await app.api('GET', path)).json.attempts).length, 2)
  await other.close()
  console.log('通过丢失回执后的双标签重放')

  // 服务端在离线期间有了新进度。冲突只能由用户带回原题确认，禁止替换已经保存的回答。
  await enter('异端修改')
  await t.offline(true)
  await fill('保留旧稿')
  await click('基本掌握')
  await click('提交回答')
  await check(pending + '.length===1')
  const newer = await post({ action: 'draft', base: conflict, answer: '另一端进度' })
  await t.offline(false)
  await check("document.body.innerText.includes('补交未通过')&&document.body.innerText.includes('另一端进度')")
  assert.ok((await app.api('GET', path)).json.sessions.some(s => s.head === newer && s.answer === '另一端进度'))
  await t.eval('window.confirm=()=>true')
  await click('带回原题编辑')
  await check("document.querySelector('[aria-label=我的回答]')?.value==='保留旧稿'")
  await fill('0')
  await click('提交回答')
  await check("document.body.innerText.includes('独立通过')")
  await click('删除本机副本')
  await check(pending + '.length===0')
  assert.equal(Object.keys((await app.api('GET', path)).json.attempts).length, 3)
  console.log('通过并发冲突对照、核对后提交与清理')
  // 不能让后台草稿回执重新挂载编辑器，否则恢复联网时会静默清除用户刚刚修改的内容。
  await click('返回训练列表')
  await enter('继续输入')
  await t.offline(true)
  await fill('已排队草稿')
  await click('保存进度')
  await fill('尚未保存的更新')
  await t.offline(false)
  await check(pending + '.length===0')
  await sleep(750)
  await check("document.querySelector('[aria-label=我的回答]')?.value==='尚未保存的更新'")
  await click('保存并暂停')
  await check("document.body.innerText.includes('已暂停')")
  assert.ok((await app.api('GET', path)).json.sessions.some(s => s.paused && s.answer === '尚未保存的更新'))
  console.log('通过重连时保留新输入与保存暂停')
  // 留在打开的工作台断网，继续本机第二题。收到首题回执时必须保留当前输入，不能自动切回在线页面。
  await enter('原页接续')
  await check("!!document.querySelector('[aria-label=下载题数]')")
  await t.eval("const count=document.querySelector('[aria-label=下载题数]');count.closest('details').open=true;count.value='2';count.dispatchEvent(new Event('change',{bubbles:true}))")
  await click('下载这 2 题')
  await check("document.body.innerText.includes('已加密下载 2 题')")
  await t.offline(true)
  await fill('0')
  await click('基本掌握')
  await click('提交回答')
  await click('继续已下载的试卷')
  await check("document.body.innerText.includes('第二题的题面') && document.querySelector('[aria-label=我的回答]')?.value===''")
  await fill('第二份回答')
  await t.offline(false)
  await check(pending + '.length===0')
  await sleep(700)
  await check("document.querySelector('[aria-label=我的回答]')?.value==='第二份回答'")
  await click('基本掌握')
  await click('提交回答')
  await check(pending + ".length===0 && !Object.keys(localStorage).some(k=>k.startsWith('practice.question.v1.'))")
  const state = (await app.api('GET', path)).json
  const results = state.sessions.find(s => s.session === paper).results
  assert.deepEqual(results.map(id => state.attempts[id].answer), ['0', '第二份回答'])
  console.log('通过原页断网续做与首题回执到达时保留次题输入')
  browser.close()
}

try { await verify() }
finally {
  // 只结束本脚本启动的进程，不接触用户工作台或默认 Chrome 配置。
  for (const child of children) child.kill()
  await sleep(450)
  rmSync(root, { recursive: true, force: true, maxRetries: 3 })
}
