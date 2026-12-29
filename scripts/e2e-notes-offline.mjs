#!/usr/bin/env node
/**
 * 真实停服、关闭已打开的工作台，再冷启动已准备的笔记页面。
 * 使用独立数据目录和浏览器，参数由 DASHBORD_BIN、CHROME 环境变量指定，断言失败退出非零。
 */
import assert from 'node:assert/strict'
import { once } from 'node:events'
import { mkdtempSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { sleep, startChrome, startDashbord } from './lib/e2e-harness.mjs'

const work = mkdtempSync(join(tmpdir(),'notes-offline-'))
const children = []
const bin = resolve(process.env.DASHBORD_BIN || 'bin/dashbord')
const browser = process.env.CHROME || (process.platform === 'darwin' ? '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome' : 'google-chrome-stable')
let chrome, tab

/** 等待页面表达式 expr 成立。返回完成信号，失败时输出当前界面及错误便于定位。 */
async function check(expr) {
  const value = await tab.until(expr,10000)
  assert.equal(value,true,expr + ' ' + JSON.stringify(value) + '\n' + await tab.eval('document.body.innerText.slice(-1200)') + '\n' + chrome.errors.slice(-3).join('\n'))
}

/** 按完整文字 title 选择按钮，返回点击完成信号，找不到可用按钮时断言失败。 */
async function click(title) {
  const selector = `[...document.querySelectorAll('button')].find(b => b.textContent.trim() === ${JSON.stringify(title)} && !b.disabled)`
  await check(`!!(${selector})`)
  await tab.eval(`(${selector}).click()`)
  await sleep(120)
}

/** 输入控件 selector 和目标字符串 text，返回受控输入完成信号，找不到控件则断言失败。 */
async function setField(selector,text) {
  const result = await tab.eval(`(() => {
    const el = document.querySelector(${JSON.stringify(selector)})
    if (!el) return false
    Object.getOwnPropertyDescriptor(Object.getPrototypeOf(el),'value').set.call(el,${JSON.stringify(text)})
    el.dispatchEvent(new Event('input',{bubbles:true}))
    return true
  })()`)
  assert.equal(result,true,selector)
}

try {
  let server = await startDashbord(bin,work,children)
  const port = Number(new URL(server.base).port)
  const root = (await server.api('POST','/api/notes',{title:'测试目录',content:'目录正文'})).json
  const child = (await server.api('POST','/api/notes',{parent_id:root.id,title:'待编辑页面',content:'原始内容'})).json
  const other = (await server.api('POST','/api/notes',{title:'范围外页面',content:'不能覆盖'})).json
  const secret = (await server.api('POST','/api/notes',{title:'受保护页面',content:'保护数据'})).json
  assert.equal((await server.api('POST','/api/notes/'+secret.id+'/lock',{password:'private-pass'})).status,200)
  const capture = (await server.api('POST','/api/notes/captures',{mode:'manual',note_id:child.id})).json
  chrome = await startChrome(browser,work,children)
  tab = await chrome.tab(server.base+'/#notes/'+root.id)
  await check('!!navigator.serviceWorker.controller')
  await click('离线')
  await click('指定目录')
  await check(`!![...document.querySelectorAll('fieldset label')].find(el=>el.textContent.includes('测试目录'))`)
  await tab.eval(`[...document.querySelectorAll('fieldset label')].find(el=>el.textContent.includes('测试目录')).click()`)
  await click('立即更新离线缓存')
  await check('document.body.innerText.includes("上次范围 2 篇")')
  await click('完整普通库')
  await click('立即更新离线缓存')
  await check('document.body.innerText.includes("上次范围 3 篇") && document.body.innerText.includes("已核验离线启动资源")')
  await tab.close()
  const stopped = once(children[0],'exit')
  children[0].kill()
  await stopped
  console.log('已停服并关闭工作台，验证新标签页离线启动')
  tab = await chrome.tab(server.base+'/#notes')
  await check('!!document.querySelector("[data-notes-offline]") && document.body.innerText.includes("待编辑页面") && !document.body.innerText.includes("受保护页面")')
  await setField('input[placeholder="在离线范围搜索"]','原始内容')
  await check('document.body.innerText.includes("匹配 1 / 3")')
  await click('待编辑页面')
  await setField('input[placeholder="标题"]','断网修改标题')
  await setField('input[placeholder^="标签"]','离线,标签')
  await setField('textarea','断网修改正文')
  await tab.eval(`(() => { const data = new DataTransfer();data.items.add(new File(['local-file'],'离线.txt',{type:'text/plain'}));const el = document.querySelector('input[type=file]');el.files = data.files;el.dispatchEvent(new Event('change',{bubbles:true})) })()`)
  await check('document.querySelector("textarea").value.includes("notes-local:")')
  await click('保存到本机')
  await click('新建笔记')
  await setField('input[placeholder="标题"]','冷启动新建')
  await setField('textarea','本机持久化正文')
  await tab.eval(`(() => { const data = new DataTransfer();data.items.add(new File(['new-file'],'新建附件.txt',{type:'text/plain'}));const el = document.querySelector('input[type=file]');el.files = data.files;el.dispatchEvent(new Event('change',{bubbles:true})) })()`)
  await check('document.querySelector("textarea").value.includes("notes-local:")')
  await click('保存到本机')
  await click('每日闪记')
  await setField('textarea','离线闪记只出现一次')
  await click('保存到本机')
  await click('归档')
  await setField('input[placeholder="在离线范围搜索"]','')
  await click('范围外页面')
  await setField('textarea','保留离线冲突')
  await click('保存到本机')
  await tab.reload(1000)
  await check('document.body.innerText.includes("本机待交 5 项")')
  // 检查仓库中的待交记录确实只存密文，文件名、正文与二进制原件都不在明文清单里。
  const encrypted = await tab.eval(`new Promise(resolve => {
    const scope = localStorage.getItem('dashbord:notes:active-workspace:v1')
    const db = indexedDB.open('dashbord:notes:offline:v1:'+scope)
    db.onsuccess = () => {
      const tx = db.result.transaction('outbox')
      const rows = tx.objectStore('outbox').getAll()
      rows.onsuccess = () => {
        const valid = rows.result.length === 5 && rows.result.every(op => op.body.cipher.byteLength > 0 && !op.payload && op.files.every(f => f.cipher.byteLength > 0))
        db.result.close()
        resolve(valid)
      }
    }
  })`)
  assert.equal(encrypted,true)
  await tab.eval('window.dispatchEvent(new Event("dashbord:logout"))')
  await check('document.body.innerText.includes("离线工作区已锁定") && !document.body.innerText.includes("待编辑页面")')
  // 服务地址不变，先切换到另一数据目录。原工作区的队列和普通副本不应展示或补交。
  const otherServer = await startDashbord(bin,join(work,'different-library'),children,{},port)
  await tab.navigate(otherServer.base+'/?notes-offline=1#notes',1000)
  await check('document.body.innerText.includes("本机待交 0 项") && !document.body.innerText.includes("待编辑页面")')
  await click('立即补交')
  assert.equal(((await otherServer.api('GET','/api/notes')).json.notes || []).length,0)
  const alternate = children.at(-1)
  const exited = once(alternate,'exit')
  alternate.kill()
  await exited
  server = await startDashbord(bin,work,children,{},port)
  assert.equal((await server.api('PUT','/api/notes/'+other.id,{content:'并发的在线正文'})).status,200)
  await tab.navigate(server.base+'/?notes-offline=1&return=1#notes',1000)
  await check('document.body.innerText.includes("本机待交 5 项")')
  await click('立即补交')
  await check('document.body.innerText.includes("本机待交 1 项")')
  await tab.eval('document.querySelector("details").open=true')
  await click('将该页最新编辑另存为副本')
  await click('立即补交')
  await check('document.body.innerText.includes("本机待交 0 项")')
  await click('立即补交')
  const updated = (await server.api('GET','/api/notes/'+child.id)).json
  assert.equal(updated.title,'断网修改标题')
  assert.deepEqual(updated.tags.sort(),['标签','离线'].sort())
  assert.ok(updated.content.includes('断网修改正文') && !updated.content.includes('notes-local:'))
  const asset = updated.content.match(/\/api\/notes\/assets\/[^)]+/)[0]
  assert.equal((await server.api('GET',asset)).text,'local-file')
  assert.equal((await server.api('GET','/api/notes/'+other.id)).json.content,'并发的在线正文')
  const notes = (await server.api('GET','/api/notes')).json.notes
  assert.equal(notes.filter(n => n.title === '冷启动新建').length,1)
  const created = (await server.api('GET','/api/notes/'+notes.find(n => n.title === '冷启动新建').id)).json
  const createdAsset = created.content.match(/\/api\/notes\/assets\/[^)]+/)[0]
  assert.equal((await server.api('GET',createdAsset)).text,'new-file')
  assert.equal(notes.filter(n => n.title === '范围外页面（离线副本）').length,1)
  const inbox = (await server.api('GET','/api/notes/captures?status=archived&source=all')).json.items
  assert.ok(inbox.some(row => row.id === capture.id))
  const pending = (await server.api('GET','/api/notes/captures?status=pending&source=all')).json.items
  assert.equal(pending.length,1)
  const daily = (await server.api('GET','/api/notes/'+pending[0].note_id)).json
  assert.equal(daily.content.split('离线闪记只出现一次').length,2)
  console.log('离线启动、范围、附件、收件箱、身份锁定、冲突和重连幂等验收通过')
} finally {
  chrome?.close()
  for (const child of children) child.kill()
  await sleep(500)
  rmSync(work,{recursive:true,force:true})
}
