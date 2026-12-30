#!/usr/bin/env node
// 只在临时工作台使用合成静音和回环模型，演练整轨任务的中断、恢复与清理。不会访问正式账号、麦克风或外部服务。
import { randomUUID } from 'node:crypto'
import { createServer } from 'node:http'
import { mkdtempSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import assert from 'node:assert/strict'
import { sleep, startChrome, startDashbord } from './lib/e2e-harness.mjs'

const root = mkdtempSync(join(tmpdir(), 'practice-media-resume-'))
const children = []
const calls = []
let pending
let loseSecond = false

/** respond 接收回环请求与响应，返回异步任务。首片等待显式放行，保证浏览器可稳定请求暂停。 */
async function respond(req, res) {
  const buffers = []
  for await (const part of req) buffers.push(part)
  const speech = req.url.includes('transcriptions')
  const lines = speech ? [] : JSON.parse(JSON.parse(Buffer.concat(buffers)).messages[1].content)
  calls.push(speech ? '转写' : lines[0].text)
  if (calls.length === 1)
    await new Promise((resolve) => {
      pending = resolve
    })
  // 收到第二片后模拟服务失败。工作台只能先记为未知，不能把异常应答当成未受理。
  if (loseSecond && lines[0]?.text === '原句31') {
    res.writeHead(500)
    res.end()
    return
  }
  res.setHeader('Content-Type', 'application/json')
  const result = { lines: lines.map(({ index }) => ({ index, text: '本机候选' + index })) }
  res.end(
    JSON.stringify(
      speech
        ? { segments: [{ start: 0, end: 0.7, text: '本机转写' }] }
        : {
            choices: [{ finish_reason: 'stop', message: { content: JSON.stringify(result) } }],
            usage: { prompt_tokens: 120, completion_tokens: 80 },
          },
    ),
  )
}
const service = createServer(respond)

/** verify 无参数，返回完整浏览器验证任务。失败保留断言和页面文字，退出清理全部临时进程。 */
async function verify() {
  await new Promise((resolve) => service.listen(0, '127.0.0.1', resolve))
  const app = await startDashbord(resolve(process.argv[2]), join(root, 'data'), children)
  const browser = await startChrome(process.env.CHROME || 'google-chrome-stable', root, children)
  const base = 'http://127.0.0.1:' + service.address().port + '/v1'
  const cfg = {
    provider: 'openai',
    model: '本机示例',
    api_key: 'example',
    base_url: base,
    asr_model: 'test-asr',
    asr_base_url: base,
  }
  for (const [path, body] of [
    ['/api/features/practice', { enabled: true }],
    ['/api/ai/settings', cfg],
  ]) {
    const res = await app.api('PUT', path, body)
    assert.equal(res.status, 200, res.text)
  }
  const budget = await app.api('POST', '/api/practice/tutor?budget=1', {
    id: randomUUID(),
    parents: [],
    limits: { mode: 'limited', day_calls: 30 },
    confirm: true,
  })
  assert.equal(budget.status, 200, budget.text)
  let tab = await browser.tab(app.base + '/#practice/materials', { width: 390, height: 844, wait: 1100 })
  /** check 接收页面表达式 expr（字符串），返回异步断言任务。超时输出可见的错误提示。 */
  async function check(expr) {
    assert.ok(await tab.until(expr, 8500), expr + '\n' + (await tab.eval('document.body.innerText.slice(-1200)')))
  }
  /** click 接收可见控件文本 label（字符串），返回点击完成信号。隐藏、禁用或不存在时超时报错。 */
  async function click(label) {
    await check(
      `[...document.querySelectorAll('button,summary,label')].some(b=>{if(!b.getClientRects().length||b.disabled||!b.innerText.trim().startsWith(${JSON.stringify(label)}))return false;b.click();return true})`,
    )
    await sleep(100)
  }
  /** choose 接收选择框中文标签和下拉值，返回异步任务。选项不可用时抛错。 */
  async function choose(label, value) {
    const el = `document.querySelector('[aria-label="${label}"]')`
    await check(`!!${el}?.querySelector('option[value="${value}"]')`)
    await tab.eval(`(()=>{const e=${el};e.value='${value}';e.dispatchEvent(new Event('change',{bubbles:true}))})()`)
    await sleep(140)
  }
  /** open 接收是否替换字幕 changed，返回打开同一个媒体并重新授权读取原件的任务。使用纯静音，原始文件不写入站点存储。 */
  async function open(changed = false) {
    await click('音视频学习')
    await check("!!document.querySelector('[aria-label=本机音视频]')")
    await tab.eval(`(()=>{
      const size=8000*100*2, bytes=new Uint8Array(size+44), view=new DataView(bytes.buffer)
      // 构造一百秒的单声道静音，分成两个独立的转写片段。
      for(const [at,text] of [[0,'RIFF'],[8,'WAVEfmt '],[36,'data']])bytes.set(new TextEncoder().encode(text),at)
      for(const [at,value] of [[4,size+36],[16,16],[24,8000],[28,16000],[40,size]])view.setUint32(at,value,true)
      for(const [at,value] of [[20,1],[22,1],[32,2],[34,16]])view.setUint16(at,value,true)
      const el=document.querySelector('[aria-label=本机音视频]'),dt=new DataTransfer()
      dt.items.add(new File([bytes],'sample.wav',{type:'audio/wav'}))
      el.files=dt.files;el.dispatchEvent(new Event('change',{bubbles:true}))
    })()`)
    await check("!!document.querySelector('[aria-label=原文字幕]')")
    await tab.eval(`(()=>{
      const el=document.querySelector('[aria-label=原文字幕]'),dt=new DataTransfer()
      const stamp=n=>'00:00:'+String(n).padStart(2,'0')+'.000'
      const text=Array.from({length:45},(_,i)=>stamp(i)+' --> '+stamp(i+1)+'\\n原句'+(i+1)).join('\\n\\n')
      dt.items.add(new File(['WEBVTT\\n\\n'+text+'${changed ? '改版' : ''}'],'sample.vtt',{type:'text/vtt'}))
      el.files=dt.files;el.dispatchEvent(new Event('change',{bubbles:true}))
    })()`)
    await click('本机整轨转写与自动翻译')
    await choose('整轨任务', 'en')
  }
  /** reopen 接收是否改版的标志，返回重载后的播放器。不沿用旧页面授权和内存数据。 */
  async function reopen(changed = false) {
    await tab.eval('location.reload()')
    await sleep(1050)
    await open(changed)
  }
  /** start 接收是否首次开启本机续作，返回用户重新核对并发起本次执行的任务。 */
  async function start(fresh) {
    await click('核对本机服务与范围')
    if (fresh) await click('在本机加密保留')
    await click('我确认此服务不计费')
    await click('开始或从检查点继续')
  }
  await click('登记资料')
  await tab.eval("document.querySelector('[aria-label=资料名称]').focus()")
  await tab.type('本机恢复课程')
  await choose('资料类型', 'audio')
  await click('保存资料')
  await open()
  await start(true)
  for (let n = 0; n < 75 && !pending; n++) await sleep(90)
  assert.ok(pending, await tab.eval('document.body.innerText.slice(-700)'))
  await click('当前片后暂停')
  pending()
  await check("document.body.innerText.includes('已暂停 · 1/2')")
  await reopen(true)
  await check("document.body.innerText.includes('核对本机服务与范围')")
  assert.ok(!(await tab.eval("document.body.innerText.includes('已暂停 · 1/2')")))
  await reopen()
  await check("document.body.innerText.includes('已暂停 · 1/2')")
  assert.deepEqual(calls, ['原句1'])
  // 保持两个相同版本的页面同时打开。另一页先完成后，旧页既不能再次发送，也不能清除新一轮结果。
  const stale = tab
  tab = await browser.tab(app.base + '/#practice/materials', { width: 1200, height: 900, wait: 1100 })
  await open()
  await check("document.body.innerText.includes('已暂停 · 1/2')")
  await start(false)
  await check("document.body.innerText.includes('已生成草稿 · 2/2')")
  assert.deepEqual(calls, ['原句1', '原句31'])
  const current = tab
  tab = stale
  await start(false)
  await check("document.body.innerText.includes('其他页面已更新续作进度')")
  await click('取消并清除')
  await check("document.body.innerText.includes('未能清除本机进度')")
  assert.deepEqual(calls, ['原句1', '原句31'])
  await stale.close()
  tab = current
  await reopen()
  await check("document.body.innerText.includes('已生成草稿 · 2/2')")
  await click('采用已完成片段并替换对照轨')
  await choose('整轨任务', '')
  await start(true)
  await check("document.body.innerText.includes('已生成草稿 · 2/2')")
  await reopen()
  await choose('整轨任务', '')
  await check("document.body.innerText.includes('已生成草稿 · 2/2')")
  assert.deepEqual(calls, ['原句1', '原句31', '转写', '转写'])
  await tab.eval("location.hash='practice/reports'")
  await sleep(520)
  await tab.eval('location.reload()')
  await sleep(950)
  await click('查看导师任务与费用')
  await click('查看本机媒体续作')
  await click('清除此进度和草稿')
  await check("document.body.innerText.includes('没有其他可恢复的本机进度')")
  console.log('通过双片翻译暂停、字幕改版隔离、刷新恢复、逐次授权、双片转写和任务中心清理')
  await tab.eval("location.hash='practice/materials'")
  await open()
  loseSecond = true
  await start(true)
  await check("document.body.innerText.includes('待核对 · 1/2')")
  // 核实目录和正文均未明文保存。单笔核账不能通过日期、最近列表顺序或正文匹配。
  const stored = await tab.eval(`(async()=>{
    const db=await new Promise(resolve=>{const r=indexedDB.open('practice-media-checkpoints');r.onsuccess=()=>resolve(r.result)})
    const records=await Promise.all(['heads','pieces'].map(n=>new Promise(resolve=>{
      const q=db.transaction(n).objectStore(n).getAll();q.onsuccess=()=>resolve(q.result)
    })))
    db.close()
    return records
  })()`)
  assert.deepEqual(
    stored.map((rows) => rows.length),
    [1, 1],
  )
  assert.doesNotMatch(JSON.stringify(stored), /本机候选|原句|本机示例|sample.wav/)
  await reopen()
  await check("document.body.innerText.includes('待核对 · 1/2')")
  await click('核对本机服务与范围')
  await check("document.body.innerText.includes('请先在后台任务中心核对')")
  assert.equal(calls.length, 6)
  const ledger = await app.api('GET', '/api/practice/tutor?pending=1')
  assert.equal(ledger.json.calls.length, 1)
  const id = ledger.json.calls[0].id
  assert.equal((await app.api('POST', '/api/practice/tutor', { action: 'free', confirm: true, id })).status, 200)
  assert.equal((await app.api('PUT', '/api/ai/settings', { ...cfg, model: '另一模型' })).status, 200)
  await click('核对本机服务与范围')
  await check("document.body.innerText.includes('本机模型已变更')")
  assert.equal(calls.length, 6)
  loseSecond = false
  assert.equal((await app.api('PUT', '/api/ai/settings', cfg)).status, 200)
  await click('核对本机服务与范围')
  await click('我确认此服务不计费')
  await check("[...document.querySelectorAll('button')].some(b=>b.innerText==='开始或从检查点继续' && b.disabled)")
  await click('已核对本机记录')
  await click('开始或从检查点继续')
  await check("document.body.innerText.includes('已生成草稿 · 2/2')")
  assert.deepEqual(calls.slice(4), ['原句1', '原句31', '原句31'])
  await click('取消并清除')
  await reopen()
  await check("document.body.innerText.includes('核对本机服务与范围')")
  assert.ok(!(await tab.eval("document.body.innerText.includes('已生成草稿 · 2/2')")))
  console.log('通过未结算拦截、模型变更拦截、明确重做失败片、密文检查与取消清理')
  // 工作台已经结算，但浏览器在核验分片前丢失响应。刷新只能展示核对入口，不能自动重发。
  await tab.eval(`(()=>{
    const request = window.fetch.bind(window)
    window.fetch=async(url,opts)=>{
      const res=await request(url,opts)
      if(String(url).includes('/api/practice/tutor') && opts?.body && JSON.parse(opts.body).action==='run' && res.ok) {
        window.lost=true
        return new Promise(()=>{})
      }
      return res
    }
  })()`)
  await start(true)
  await check('!!window.lost')
  await reopen()
  await check("document.body.innerText.includes('待核对 · 0/2')")
  await click('核对本机服务与范围')
  await check("document.body.innerText.includes('本机已有结算记录')")
  assert.equal(calls.length, 8)
  await click('取消并清除')
  console.log('通过跨标签并发保留和已结算应答丢失拦截')
  browser.close()
}
try {
  await verify()
} finally {
  pending?.()
  service.closeAllConnections()
  service.close()
  for (const child of children) if (child.exitCode === null && child.signalCode === null) child.kill()
  await sleep(380)
  rmSync(root, { recursive: true, force: true, maxRetries: 3 })
}
