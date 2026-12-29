#!/usr/bin/env node
/** 通过独立工作台和两份浏览器配置，验证续读、改键和加锁草稿。测试数据仅写入临时目录。 */
import assert from 'node:assert/strict'
import { mkdtempSync, mkdirSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { sleep, startChrome, startDashbord } from './lib/e2e-harness.mjs'

const work = mkdtempSync(join(tmpdir(), 'notes-reading-'))
const children = []
const bin = resolve(process.env.DASHBORD_BIN || 'bin/dashbord')
const browser = process.env.CHROME || (process.platform === 'darwin' ? '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome' : 'google-chrome-stable')
let chrome, phone
try {
  const server = await startDashbord(bin, work, children)
  const second = join(work,'other-profile')
  mkdirSync(second)
  chrome = await startChrome(browser, work, children)
  phone = await startChrome(browser, second, children)
  const content = '## 开始\n\n' + '段落内容。\n\n'.repeat(135) + '## 结束\n\n最后一行'
  const page = (await server.api('POST','/api/notes',{title:'阅读页',content})).json
  const url = server.base + '/#notes/' + page.id
  let t = await chrome.tab(url, {wait:1200})
  /** 等待指定 tab（浏览器页）的 expr（字符串断言）成立。返回 Promise<void>，超时时附加可见状态。 */
  async function check(tab,expr) {
    const result = await tab.until(expr)
    if (result!==true) console.log(await tab.eval('document.body.innerText.slice(0,320)'),chrome.errors,phone.errors)
    assert.equal(result,true,expr)
    console.log('通过',expr)
  }
  await check(t,'!!document.querySelector(".ProseMirror p")')
  await t.eval('window.area=document.querySelector(".ProseMirror");area.focus();getSelection().collapse(area.querySelectorAll("p")[21].firstChild,2);area.closest("main").scrollTop=810')
  await sleep(750)
  const first = await t.eval('localStorage.getItem("dashbord_notes_v2_client_id")')
  const progress = '/api/notes/'+page.id+'/progress?client_id='+first
  const firstView = (await server.api('GET',progress)).json
  assert.ok(firstView.self?.scroll_ratio > 0.08,JSON.stringify(firstView))
  const other = await phone.tab(url,{width:375,height:730,wait:1300})
  await check(other,'document.querySelector(".note-title")?.readOnly && document.querySelector(".note-title").closest("main").scrollTop > 200')
  await other.eval('document.querySelector(".note-title").closest("main").scrollTop=1450')
  await sleep(700)
  const secondView = (await server.api('GET',progress)).json
  assert.equal(secondView.self.visit_count,1)
  assert.equal(secondView.self.scroll_ratio,firstView.self.scroll_ratio)
  assert.ok(secondView.others[0].scroll_ratio > firstView.self.scroll_ratio)
  assert.equal((await server.api('GET','/api/notes/'+page.id)).json.updated_at,page.updated_at)
  await t.reload(1200)
  await check(t,'Math.abs(document.querySelector(".note-title").closest("main").scrollTop-810)<70 && document.body.innerText.includes("跳转到")')
  await check(t,'document.querySelector(".ProseMirror")?.editor.state.selection.from > 50')
  await t.eval('document.querySelector("[aria-label=编辑模式] [role=tab]:nth-child(2)").click()')
  await check(t,'!!document.querySelector(".note-source")')
  await t.eval('const s=document.querySelector(".note-source");s.focus();s.setSelectionRange(17,24)')
  await sleep(550)
  await t.reload(1200)
  await check(t,'document.querySelector(".note-source")?.selectionStart===17 && document.querySelector(".note-source").selectionEnd===24')
  await t.eval('document.querySelector("[aria-label=笔记快捷键]").click()')
  await check(t,'!!document.querySelector("[aria-label=设置立即保存当前笔记快捷键]")')
  const mod = await t.eval('/Mac/i.test(navigator.platform) ? 4 : 2')
  const record = 'const el=document.querySelector("[aria-label=设置立即保存当前笔记快捷键]");el.focus();el.click()'
  await t.eval('(()=>{'+record+'})()')
  await t.combo('f',mod,100)
  await check(t,'document.body.innerText.includes("快捷键冲突")')
  await t.eval('(()=>{'+record+'})()')
  await t.combo('s',mod+1,100)
  await t.eval('[...document.querySelectorAll("button")].find(b=>b.innerText==="保存快捷键").click()')
  await check(t,'!document.querySelector("[aria-label=设置立即保存当前笔记快捷键]")')
  assert.equal((await server.api('GET','/api/notes/settings/shortcuts?platform='+(mod===4?'mac':process.platform==='win32'?'windows':'linux'))).json.save,'Mod+Alt+S')
  await t.eval('document.querySelector("[aria-label=笔记快捷键]").click()')
  await t.eval('[...document.querySelectorAll("button")].find(b=>b.innerText==="恢复默认").click()')
  await check(t,'!document.querySelector("[aria-label=设置立即保存当前笔记快捷键]")')
  await t.eval('[...document.querySelectorAll("button")].find(b=>b.innerText.trim()==="视图").click()')
  await check(t,'document.body.innerText.includes("继续阅读")')
  await t.eval('[...document.querySelectorAll("button")].find(b=>b.innerText.includes("清空记录")).click()')
  await check(t,'!Object.keys(localStorage).some(k=>k.includes("notes_v2_cursor:"))')
  await sleep(350)
  assert.equal((await server.api('GET',progress)).json.self,undefined)
  await other.close()
  await t.close()
  // 用户点选确认前，对方可能再次写入。第一次确认必须被拒绝，重新比较后再允许保留两者。
  const shared = (await server.api('POST','/api/notes',{title:'冲突验证',content:'同一个段落'})).json
  const sharedApi = '/api/notes/'+shared.id
  t = await chrome.tab(server.base+'/#notes/'+shared.id,{wait:1100})
  await check(t,'!!document.querySelector(".note-source")')
  await t.offline(true)
  await t.eval('const s=document.querySelector(".note-source");s.focus();s.setSelectionRange(0,s.value.length)')
  await t.type('本机版本甲')
  await check(t,'document.body.innerText.includes("已暂存本机")')
  assert.equal((await server.api('PUT',sharedApi,{content:'远端版本乙'})).status,200)
  await t.offline(false)
  await check(t,'document.body.innerText.includes("逐段合并")')
  assert.equal((await server.api('PUT',sharedApi,{content:'远端版本丙'})).status,200)
  /** 触发 label（string）对应的可见按钮，返回 Promise<void>，目标缺失时报错。 */
  async function click(label) {
    await t.eval('[...document.querySelectorAll("button")].find(b=>b.innerText.trim()==='+JSON.stringify(label)+').click()')
  }
  await click('保留我的')
  await check(t,'document.body.innerText.includes("对方再次更新")')
  await check(t,'document.body.innerText.includes("逐段合并")')
  assert.equal((await server.api('GET',sharedApi)).json.content,'远端版本丙')
  await click('逐段合并')
  await check(t,'document.body.innerText.includes("远端版本丙")')
  await click('保留两者')
  await click('应用合并结果并保存')
  await check(t,'!document.body.innerText.includes("自动保存已暂停") && document.querySelector(".note-source")?.value.includes("远端版本丙")')
  const merged = (await server.api('GET',sharedApi)).json.content
  assert.ok(merged.includes('本机版本甲') && merged.includes('远端版本丙') && !merged.includes('远端版本乙'))
  await t.close()
  // 同时改两段，只恢复第一段，并核验改过的标题和第二段没有被原版本重置。
  const previous = (await server.api('POST','/api/notes',{title:'旧标题',content:'原段落一\n\n保留区\n\n原段落二'})).json
  const historyURL='/api/notes/'+previous.id
  const history=(await server.api('POST',historyURL+'/revisions',{label:'验证逐段恢复'})).json
  const changed=(await server.api('PUT',historyURL,{title:'当前标题',content:'新段落一\n\n保留区\n\n新段落二'})).json
  assert.equal((await server.api('POST',historyURL+'/revisions/'+history.id+'/restore',{base_updated_at:previous.updated_at,content:'过时的恢复'})).status,409)
  t=await chrome.tab(server.base+'/#notes/'+previous.id,{wait:1050})
  await check(t,'!!document.querySelector("[aria-label=笔记操作]")')
  await t.eval('document.querySelector("[aria-label=笔记操作]").click()')
  await check(t,'document.body.innerText.includes("历史版本")')
  await t.eval('[...document.querySelectorAll("button,[role=menuitem]")].find(b=>b.innerText.trim()==="历史版本").click()')
  await check(t,'document.body.innerText.includes("逐段恢复")')
  await click('逐段恢复')
  await check(t,'document.body.innerText.includes("恢复第 1 段")')
  await t.eval('[...document.querySelectorAll("label")].find(b=>b.innerText.includes("恢复第 1 段")).querySelector("input").click()')
  await click('恢复所选段落（1）')
  await check(t,'document.body.innerText.includes("确认恢复所选段落")')
  await click('确认恢复所选段落')
  await check(t,'document.querySelector(".note-source")?.value.includes("原段落一")')
  const restored=(await server.api('GET',historyURL)).json
  assert.equal(restored.title,changed.title)
  assert.equal(restored.content,'原段落一\n\n保留区\n\n新段落二')
  const revisions=(await server.api('GET',historyURL+'/revisions')).json.revisions
  const backup=revisions.find(item=>item.kind==='restore')
  assert.equal((await server.api('GET',historyURL+'/revisions/'+backup.id)).json.content,changed.content)
  await t.close()
  // UTF-8 字节多于 4 MiB，服务端必须拒绝。关闭原标签后重新打开，仍可从大草稿表找回全部未提交内容。
  const oversize = (await server.api('POST','/api/notes',{title:'容量回归',content:'已确认的原稿'})).json
  const largeUrl = server.base+'/#notes/'+oversize.id
  t = await chrome.tab(largeUrl,{wait:1100})
  await check(t,'!!document.querySelector(".note-source")')
  /** 将 value（要执行的测试正文表达式）写入受控输入，返回完成信号，找不到控件时测试终止。 */
  async function replaceSource(value) {
    const result = await t.eval(`(()=>{
      const el=document.querySelector('.note-source')
      Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype,'value').set.call(el,${value})
      el.dispatchEvent(new Event('input',{bubbles:true}))
      return true
    })()`)
    assert.equal(result, true)
  }
  await replaceSource('"测".repeat(1398102)')
  await check(t,'document.body.innerText.includes("重试保存") && Object.values(localStorage).some(v=>v.startsWith("@notes-draft:"))')
  assert.equal((await server.api('GET','/api/notes/'+oversize.id)).json.content,'已确认的原稿')
  await t.close()
  t = await chrome.tab(largeUrl,{wait:1200})
  await check(t,'document.querySelector(".note-source")?.value.length===1398102')
  await replaceSource('"精简后保留"')
  // 缩短草稿会先将内容切回小稿存储。只有服务确认后才会清除这个页面的整个待交键。
  await check(t,`!Object.keys(localStorage).some(k=>k.startsWith("dashbord_notes_v2_draft:")&&k.endsWith("${oversize.id}")) && document.body.innerText.includes("最后编辑")`)
  assert.equal((await server.api('GET','/api/notes/'+oversize.id)).json.content,'精简后保留')
  await t.close()
  const encrypted = (await server.api('POST','/api/notes',{title:'密文测试',content:'最初内容'})).json
  const password = 'test-only-phrase'
  const lockURL = '/api/notes/'+encrypted.id
  assert.equal((await server.api('POST',lockURL+'/lock',{password})).status,200)
  const noteURL = server.base+'/#notes/'+encrypted.id
  /** 使用当前 t 的解锁页，不读取会话密钥。无参数，返回 Promise<void>，编辑器不可用时失败。 */
  async function unlock() {
    await check(t,'!!document.querySelector("input[type=password]") && !document.querySelector(".note-source")')
    await t.eval('document.querySelector("input[type=password]").focus()')
    await t.type(password)
    await t.eval('document.querySelector("input[type=password]").form.requestSubmit()')
    await check(t,'!!document.querySelector(".note-source")')
  }
  t = await chrome.tab(noteURL,{wait:1100})
  await unlock()
  await t.offline(true)
  await t.eval('const el=document.querySelector(".note-source");el.focus();el.setSelectionRange(0,el.value.length)')
  await t.type('仅本机的密文修改')
  await check(t,'document.body.innerText.includes("已暂存本机") && Object.keys(localStorage).some(k=>k.includes("sealed_draft:"))')
  await check(t,'!JSON.stringify(localStorage).includes("仅本机的密文修改") && !JSON.stringify(localStorage).includes("最初内容")')
  await t.close()
  // 关闭整份浏览器配置，随后在同一站点、同一磁盘配置重新启动，验证未提交输入只依赖密文和重新解锁。
  chrome.close()
  const proc = children[1]
  proc.kill()
  await new Promise(resolve => proc.once('exit',resolve))
  chrome = await startChrome(browser,work,children)
  t = await chrome.tab(noteURL,{wait:1100})
  await unlock()
  await check(t,'document.querySelector(".note-source").value.includes("仅本机的密文修改") && !Object.keys(localStorage).some(k=>k.includes("sealed_draft:"))')
  assert.ok((await server.api('POST',lockURL+'/unlock',{password})).json.note.content.includes('仅本机的密文修改'))
  await t.close()
  assert.deepEqual(chrome.errors,[])
  assert.deepEqual(phone.errors,[])
  console.log('双端续读、快捷键与加密草稿恢复回归通过')
} finally {
  chrome?.close()
  phone?.close()
  for (const child of children) child.kill()
  await sleep(500)
  rmSync(work,{recursive:true,force:true})
}
