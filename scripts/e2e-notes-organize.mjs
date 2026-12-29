#!/usr/bin/env node
/** 隔离浏览器回归。验证收件箱批量处理、附件管理和知识库迁移。 */
import assert from 'node:assert/strict'
import { mkdtempSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { startDashbord, startChrome, sleep } from './lib/e2e-harness.mjs'

const dir = mkdtempSync(join(tmpdir(), 'notes-organize-'))
const children = []
const browser = process.env.CHROME || (process.platform === 'darwin' ? '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome' : 'google-chrome-stable')
let chrome
try {
  const server = await startDashbord(resolve(process.env.DASHBORD_BIN || 'bin/dashbord'), dir, children)
  chrome = await startChrome(browser, dir, children)
  const url = server.base + '/#notes/'
  let tab = await chrome.tab(url)
  /** 等待 expr（string，页面条件）满足，返回 Promise<void>，超时打印控件文本，避免用固定延迟判断网络响应。 */
  async function check(expr) {
    const result = await tab.until(expr)
    if (result !== true) console.error(await tab.eval('document.body.innerText.slice(-650)'), chrome.errors)
    assert.equal(result, true, expr)
  }
  /** 点击 label（string，对应按钮文字）匹配的可用按钮，返回 Promise<void>，找不到时报错。 */
  async function click(label) {
    const button = `[...document.querySelectorAll('button')].filter(b=>b.textContent.trim()===${JSON.stringify(label)} && !b.disabled && b.checkVisibility()).at(-1)`
    await check('!!' + button)
    await tab.eval(button + '.click()')
  }
  /** 切换表单 label（string，无障碍名称）到 value（string，选项值），返回 Promise<void>，控件缺失即失败。 */
  async function choose(label, value) {
    assert.equal(await tab.eval(`(()=>{const el=document.querySelector('select[aria-label="${label}"]'); el.value=${JSON.stringify(value)};el.dispatchEvent(new Event('change',{bubbles:true}));return el.value})()`), value)
  }
  await click('收件箱')
  for (const phrase of ['整理甲', '整理乙']) {
    await check('!!document.querySelector("input[aria-label=闪记内容]:enabled")')
    await tab.eval('document.querySelector("input[aria-label=闪记内容]").focus()')
    await tab.type(phrase)
    await click('记闪记')
    await check('document.body.innerText.includes(' + JSON.stringify(phrase) + ')')
  }
  await tab.eval(`[...document.querySelectorAll('label')].find(l=>l.innerText.includes('全选本页')).querySelector('input').click()`)
  await check('document.body.innerText.includes("已选 2")')
  await choose('整理操作', 'done')
  await click('执行整理')
  await check('document.body.innerText.includes("已选 0")')
  const done = await server.api('GET', '/api/notes/captures?status=done&source=all')
  assert.equal(done.json?.items?.length, 2, done.text)
  // 真实上传一份合成文件，核对清单是否按正文引用定位到所属页面。
  const file = await tab.eval(`(async()=>{
    const body = new FormData()
    body.append('file',new File(['fixture'], 'proof.txt',{type:'text/plain'}))
    return (await fetch('/api/notes/files',{method:'POST',body})).json()
  })()`)
  assert.ok(file.url, JSON.stringify(file))
  const page = await server.api('POST','/api/notes',{title:'清单样本',content:'[文件]('+file.url+')'})
  assert.ok(page.json?.id, page.text)
  await tab.navigate(url + page.json.id)
  await check('!!document.querySelector("button[aria-label=附件管理]")')
  await tab.eval('document.querySelector("button[aria-label=附件管理]").click()')
  await click('查引用')
  await check('document.body.innerText.includes("当前页面 1 篇")')
  await click('全选当前结果')
  await check('document.body.innerText.includes("已选 1 项")')
  await tab.eval(`[...document.querySelectorAll('button')].find(b=>b.textContent==='固定'&&!b.disabled).click()`)
  await check('document.body.innerText.includes("已固定")')
  const audit = await server.api('GET','/api/notes/attachments/manage?kind=all')
  assert.ok(audit.json?.items?.find(a=>file.url.endsWith('/'+a.filename))?.offline_pinned, audit.text)
  const bundle = (await server.api('GET','/api/notes/export/kb-package')).json
  const endpoint = '/api/notes/import/kb-package/'
  const preview = await server.api('POST',endpoint+'preview',bundle)
  assert.ok(preview.json?.valid,preview.text)
  assert.equal(preview.json.asset_blob_count,1)
  // 分别删去记录、篡改附件，确认两个校验独立生效。
  const damaged = structuredClone(bundle)
  damaged.records.pop()
  assert.equal((await server.api('POST',endpoint+'preview',damaged)).json.valid,false)
  damaged.records = bundle.records
  damaged.assets[0].data = Buffer.from('altered').toString('base64')
  assert.equal((await server.api('POST',endpoint+'preview',damaged)).json.valid,false)
  // 模拟用户看过预览后另一个窗口继续输入。旧确认失效，重新预览后可以下载导入前的保护副本。
  const added = await server.api('POST','/api/notes',{title:'预检后的新增页'})
  assert.ok(added.json?.id,added.text)
  const stale = await server.api('POST',endpoint+'apply',{bundle,review_token:preview.json.review_token})
  assert.equal(stale.status,400,stale.text)
  assert.equal((await server.api('GET','/api/notes/'+added.json.id)).status,200)
  const fresh = await server.api('POST',endpoint+'preview',bundle)
  const applied = await server.api('POST',endpoint+'apply',{bundle,review_token:fresh.json.review_token})
  assert.ok(applied.json?.restored>0,applied.text)
  const guard = await server.api('GET','/api/notes/export/before-import')
  assert.ok(guard.json?.records?.length && guard.text.includes(added.json.id),guard.text.slice(0,160))
  const prior = await server.api('POST',endpoint+'preview',guard.json)
  assert.ok(prior.json?.valid,prior.text)
  const rollback = await server.api('POST',endpoint+'apply',{bundle:guard.json,review_token:prior.json.review_token})
  assert.ok(rollback.json?.restored>0,rollback.text)
  assert.equal((await server.api('GET','/api/notes/'+added.json.id)).status,200)
  console.log('收件箱整理、附件管理、知识库预检、保护副本回退通过')
  await tab.close()
  assert.deepEqual(chrome.errors, [])
} finally {
  chrome?.close()
  for (const child of children) child.kill()
  await sleep(500)
  rmSync(dir, { recursive: true, force: true })
}
