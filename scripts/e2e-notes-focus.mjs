#!/usr/bin/env node
/** 使用隔离的工作台与浏览器检查专注写作。可用 DASHBORD_BIN 和 CHROME 指定构建产物和浏览器。 */
import assert from 'node:assert/strict'
import { mkdtempSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { sleep, startChrome, startDashbord } from './lib/e2e-harness.mjs'

const work = mkdtempSync(join(tmpdir(), 'notes-focus-'))
const children = []
const bin = resolve(process.env.DASHBORD_BIN || 'bin/dashbord')
const browser = process.env.CHROME || (process.platform === 'darwin' ? '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome' : 'google-chrome-stable')
let chrome
try {
  const server = await startDashbord(bin, work, children)
  chrome = await startChrome(browser, work, children)
  const content = '## 起点\n\n' + '段落内容，长文滚动测试。\n\n'.repeat(40) + '## 终点\n\n结尾'
  const note = (await server.api('POST', '/api/notes', { title: '专注写作', content })).json
  const other = (await server.api('POST', '/api/notes', { title: '另一篇', content: '对照内容' })).json
  const url = server.base + '/#notes/' + note.id
  const t = await chrome.tab(url)
  /** 等待 expr（string，页面断言）成立，返回 Promise<void>，超时或脚本错误以断言失败报告。 */
  async function check(expr) {
    assert.equal(await t.until(expr), true, expr)
    console.log('通过', expr)
  }
  /** 点击 selector（string，页面选择器）的中心点，返回 Promise<void>，找不到目标时立即失败。 */
  async function click(selector) {
    const pos = await t.eval(`(()=>{const r=document.querySelector(${JSON.stringify(selector)}).getBoundingClientRect(); return [r.x+r.width/2,r.y+r.height/2]})()`)
    assert.ok(Array.isArray(pos), JSON.stringify(pos))
    await t.click(...pos)
  }
  await check('!!document.querySelector(".ProseMirror p")')
  await t.eval(`window.editor=document.querySelector('.ProseMirror'); window.main=editor.closest('main'); editor.focus(); getSelection().collapse(editor.querySelectorAll('p')[15].firstChild, 3); main.scrollTop=540`)
  await sleep(250)
  await t.eval('window.originalTop=main.scrollTop')
  await click('[data-enter-writing]')
  await check('!!document.querySelector(".note-writing") && window.editor===document.querySelector(".ProseMirror") && getSelection().anchorOffset===3')
  await check('document.querySelector(".note-writing").getBoundingClientRect().width===innerWidth && document.querySelector(".note-writing").getBoundingClientRect().top===0')
  await check('document.querySelector("nav[aria-label=模块]").closest("[inert]")!==null && !document.querySelector(".note-toolbar").checkVisibility()')
  await click('[aria-label="专注设置"]')
  await check('!!document.querySelector("[role=dialog][aria-label=专注设置]")')
  await t.eval(`document.querySelectorAll('.note-writing input[type=checkbox]').forEach(el=>el.click())`)
  await check('!!document.querySelector(".writing-current") && document.querySelector(".writing-header").textContent.includes("分钟")')
  await t.key('Escape')
  await check('!document.querySelector("[role=dialog][aria-label=专注设置]") && !!document.querySelector(".note-writing")')
  // 桌面端需要从设置面板一步回到原来的输入位置；先修改字号，确认实时排版与后端一致。
  await click('[aria-label="专注设置"]')
  await t.eval(`const slider=document.querySelector('input[aria-label=字号]'); Object.getOwnPropertyDescriptor(HTMLInputElement.prototype,'value').set.call(slider,'19'); slider.dispatchEvent(new Event('input',{bubbles:true}))`)
  await check('getComputedStyle(editor).fontSize==="19px"')
  await click('[role=dialog][aria-label=专注设置] > button')
  await check('document.activeElement===editor && getSelection().anchorOffset===3')
  await t.type('新增')
  await check('editor.querySelector(".writing-current")?.textContent.includes("新增")===true && Math.abs(getSelection().getRangeAt(0).getBoundingClientRect().top-innerHeight/2)<30')
  await check('getComputedStyle(editor.querySelector("p:not(.writing-current)")).opacity<0.5')
  // 模拟快捷操作，关闭打字机时移除首尾留白，光标所在行不能跳出视口。
  await t.eval('document.querySelector("button[aria-label=打字机居中]").click()')
  await check('!document.querySelector("[data-typewriter]") && Math.abs(getSelection().getRangeAt(0).getBoundingClientRect().top-innerHeight/2)<30')
  await t.eval('document.querySelector("button[aria-label=打字机居中]").click()')
  await check('!!document.querySelector("[data-typewriter]") && Math.abs(getSelection().getRangeAt(0).getBoundingClientRect().top-innerHeight/2)<30')
  await click('button[aria-label="大纲"]')
  await check('!!document.querySelector(".note-writing nav[aria-label=大纲]")')
  await t.key('Escape')
  await check('!document.querySelector(".note-writing nav[aria-label=大纲]") && !!document.querySelector(".note-writing")')
  await click('button[aria-label="大纲"]')
  await click('button[title="终点"]')
  await check('!document.querySelector(".note-writing nav[aria-label=大纲]") && editor.querySelectorAll("h2")[1].getBoundingClientRect().top<innerHeight/2')
  await t.key('Escape')
  await check('!document.querySelector(".note-writing") && main.scrollTop===originalTop && editor===document.querySelector(".ProseMirror") && !document.querySelector("[data-writing-muted]")')
  await check('editor.textContent.includes("新增") && !editor.querySelector(".writing-current") && getSelection().anchorOffset===5')
  assert.ok((await server.api('GET', '/api/notes/'+note.id)).json.content.includes('新增'))
  assert.equal((await server.api('GET','/api/notes/settings/focus')).json.typewriter, 1)
  assert.equal((await server.api('PUT','/api/notes/settings/focus',{key:'size',value:1000})).status,400)
  assert.equal((await server.api('GET','/api/notes/settings/focus')).json.size,19)
  await t.eval('main.scrollTop=0')
  await click('[data-enter-writing]')
  // 选区工具条由原编辑器提供，验证可视区域实际能点到按钮。
  await t.eval(`const text=editor.querySelectorAll('p')[15].firstChild; editor.focus(); getSelection().setBaseAndExtent(text,0,text,3)`)
  await check(`[...document.querySelectorAll('button[aria-label^=加粗]')].some(b=>{const r=b.getBoundingClientRect();return r.width>0 && b.contains(document.elementFromPoint(r.x+r.width/2,r.y+r.height/2))})`)
  await t.combo('f',10)
  await check('!!document.querySelector("[role=dialog]")')
  await t.key('Escape')
  await check('!document.querySelector("[role=dialog]") && !!document.querySelector(".note-writing")')
  await t.key('Escape')
  await check('!document.querySelector(".note-writing")')
  // 同一篇笔记在源码和阅读模式进入专注，隐藏预览副本并保持源码选区。
  await click('[role=tablist][aria-label=编辑模式] [role=tab]:nth-child(2)')
  await check('!!document.querySelector(".note-source")')
  await t.eval('window.source=document.querySelector(".note-source"); source.focus(); source.setSelectionRange(8,12)')
  await click('[data-enter-writing]')
  await check('source===document.querySelector(".note-writing .note-source") && !document.querySelector(".note-preview-card") && source.selectionStart===8 && source.selectionEnd===12')
  await t.key('Escape')
  await check('source===document.querySelector(".note-source") && !!document.querySelector(".note-preview-card") && source.selectionEnd===12')
  await click('[role=tablist][aria-label=编辑模式] [role=tab]:nth-child(3)')
  await click('[data-enter-writing]')
  await check('document.querySelector(".note-writing .note-title")?.readOnly && !!document.querySelector(".note-writing .note-prose")')
  await t.key('Escape')
  await click('[role=tablist][aria-label=编辑模式] [role=tab]:first-child')
  await check('!!document.querySelector(".ProseMirror")')
  await t.eval('window.editor=document.querySelector(".ProseMirror")')
  await click('[title="开启双栏对照"]')
  await t.eval(`const select=document.querySelector('[aria-label=选择对照栏笔记]'); select.value=${JSON.stringify(other.id)}; select.dispatchEvent(new Event('change',{bubbles:true}))`)
  await check('document.querySelectorAll("[data-enter-writing]").length===2 && document.querySelectorAll(".ProseMirror")[1].textContent.includes("对照内容")')
  await t.eval('window.second=document.querySelectorAll(".ProseMirror")[1]; second.focus(); document.querySelectorAll("[data-enter-writing]")[1].click()')
  await check('document.querySelector(".note-writing .ProseMirror")===second && !!editor.closest("[inert]")')
  // 在对照栏触发候选菜单，第一次 Esc 只关闭菜单，正文仍可输入。
  await t.eval('second.focus();getSelection().collapse(second.querySelector("p").firstChild,0)')
  // 等待浏览器向 ProseMirror 派发选择变更。远程注入文本不会像真实按键一样自然跨过这一帧。
  await check('document.activeElement===second && getSelection().anchorNode===second.querySelector("p").firstChild && getSelection().anchorOffset===0')
  await t.eval('new Promise(resolve=>requestAnimationFrame(()=>requestAnimationFrame(()=>resolve(true))))')
  await t.type('/')
  await check('!!document.querySelector("[role=listbox][aria-label=插入块]")')
  await t.key('Escape')
  await check('!document.querySelector("[role=listbox][aria-label=插入块]") && !!document.querySelector(".note-writing")')
  // 断网时保留保存告警与草稿，退出后由同一个编辑会话在恢复网络时重试。
  await t.offline(true)
  await t.type('离线输入')
  await check('document.querySelector(".writing-header").textContent.includes("重试保存") && second.textContent.includes("离线输入")')
  await click('[data-exit-writing]')
  await check('!editor.closest("[inert]") && editor===document.querySelector(".ProseMirror") && second===document.querySelectorAll(".ProseMirror")[1]')
  await check('second.textContent.includes("离线输入") && document.body.textContent.includes("重试保存")')
  await t.offline(false)
  await check('!document.body.textContent.includes("重试保存")')
  assert.ok((await server.api('GET', '/api/notes/' + other.id)).json.content.includes('离线输入'))
  await t.close()
  const phone = await chrome.tab(url, {width:375,height:730})
  assert.equal(await phone.until('!!document.querySelector("[data-enter-writing]")'),true)
  // 手机已有笔记默认阅读。先明确进入编辑，再验证专注模式保留可写正文和输入法。
  assert.equal(await phone.until('document.querySelector(".note-title")?.readOnly'),true)
  await phone.eval('document.querySelector("[role=tablist][aria-label=编辑模式] [role=tab]:first-child").click()')
  assert.equal(await phone.until('!!document.querySelector(".ProseMirror")'),true)
  await phone.eval('document.querySelector("[data-enter-writing]").click()')
  assert.equal(await phone.until('document.querySelector(".note-writing")?.scrollWidth<=375 && document.querySelector("[data-exit-writing]").getBoundingClientRect().right<=375'),true)
  await phone.eval('document.querySelector(".note-writing .ProseMirror").focus()')
  // 候选插件仍在匹配但没有菜单可见时，Esc 应当直接退出。
  await phone.eval('const body=document.querySelector(".note-writing .ProseMirror");getSelection().collapse(body.querySelector("p").firstChild,0)')
  await phone.type('/zzzz-no-such-command')
  assert.equal(await phone.until('document.querySelector(".note-writing .ProseMirror").textContent.includes("zzzz-no-such-command") && !document.querySelector("[role=listbox]")'),true)
  await phone.key('Escape')
  assert.equal(await phone.until('!document.querySelector(".note-writing")'),true)
  await phone.close()
  assert.deepEqual(chrome.errors,[])
  console.log('专注写作回归通过')
} finally {
  chrome?.close()
  for (const child of children) child.kill()
  await sleep(500)
  rmSync(work,{recursive:true,force:true})
}
