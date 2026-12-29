#!/usr/bin/env node
/** 隔离浏览器回归。只操作本次临时库，验证批量管理筛选、跨页全选、回收确认、撤销和窄屏。 */
import assert from 'node:assert/strict'
import { mkdtempSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { startDashbord, startChrome, sleep } from './lib/e2e-harness.mjs'

const dir = mkdtempSync(join(tmpdir(), 'notes-batch-'))
const children = []
const browser = process.env.CHROME || (process.platform === 'darwin' ? '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome' : 'google-chrome-stable')
let chrome
try {
  const server = await startDashbord(resolve(process.env.DASHBORD_BIN || 'bin/dashbord'), dir, children)
  chrome = await startChrome(browser, dir, children)
  /** 创建 title（string）与 parent_id（string，可选）指定的页面，返回页面对象，写入失败终止。 */
  async function create(title, parent_id = '') {
    const r = await server.api('POST', '/api/notes', { title, parent_id })
    assert.ok(r.json?.id, r.text)
    return r.json
  }
  const folder = await create('资料目录')
  await create('随目录移动', folder.id)
  for (let i = 1; i <= 51; i++) await create('归档文档' + i)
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
  await click('批量管理')
  await check('!!document.querySelector("input[aria-label=筛选笔记]")')
  await tab.eval('document.querySelector("input[aria-label=筛选笔记]").focus()')
  await tab.type('归档文档')
  await check('document.body.innerText.includes("全选筛选结果（51）")')
  await tab.eval('document.querySelector("fieldset input[type=checkbox]").click()')
  await check('document.body.innerText.includes("已选 51 篇")')
  await choose('批量操作', 'add_tags')
  await tab.eval('document.querySelector("input[aria-label=批量标签]").focus()')
  await tab.type('资料,归档')
  await click('添加标签')
  await check('!document.querySelector("input[aria-label=筛选笔记]")')
  const list = (await server.api('GET', '/api/notes')).json.notes
  assert.equal(list.filter((n) => n.tags.includes('资料') && n.tags.includes('归档')).length, 51)
  // 用标签筛选再次定位全部笔记，只移除指定标签，避免批量写入覆盖其他标签。
  await click('批量管理')
  await check('!!document.querySelector("select[aria-label=筛选标签]")')
  await choose('筛选标签', '归档')
  await check('document.body.innerText.includes("全选筛选结果（51）")')
  await tab.eval('document.querySelector("fieldset input[type=checkbox]").click()')
  await choose('批量操作', 'remove_tags')
  await tab.eval('document.querySelector("input[aria-label=批量标签]").focus()')
  await tab.type('归档')
  await click('移除标签')
  await check('!document.querySelector("input[aria-label=筛选笔记]")')
  const after = (await server.api('GET', '/api/notes')).json.notes
  assert.equal(after.filter((n) => n.tags.includes('资料') && !n.tags.includes('归档')).length, 51)
  await tab.reload(900)
  await click('批量管理')
  await check('!!document.querySelector("input[aria-label=筛选笔记]")')
  await tab.eval('document.querySelector("input[aria-label=筛选笔记]").focus()')
  await tab.type('资料目录')
  await check('!!document.querySelector("input[aria-label=资料目录]")')
  await tab.eval('document.querySelector("input[aria-label=资料目录]").click()')
  await choose('批量操作', 'trash')
  await check('document.body.innerText.includes("另含 1 篇子页面")')
  await click('移入回收站')
  await check('document.body.innerText.includes("将 2 篇笔记移入回收站")')
  assert.equal((await server.api('GET', '/api/notes/trash')).json.count, 0)
  await click('返回修改')
  await click('移入回收站')
  await click('确认移入回收站')
  await check('document.body.innerText.includes("已将 2 篇笔记移入回收站")')
  assert.equal((await server.api('GET', '/api/notes/trash')).json.count, 2)
  // 外壳为整条通知赋予按钮语义，撤销文字本身是通知内的提示。
  await check('!!document.querySelector(".ui-toast[role=button]")')
  await tab.eval('document.querySelector(".ui-toast[role=button]").click()')
  await check('document.body.innerText.includes("已恢复 2 篇笔记")')
  // 移动目录时子页面随父页面移动，不能将它扁平化为同级页面。
  await click('批量管理')
  await check('!!document.querySelector("input[aria-label=筛选笔记]")')
  await tab.eval('document.querySelector("input[aria-label=筛选笔记]").focus()')
  await tab.type('资料目录')
  await tab.eval('document.querySelector("input[aria-label=资料目录]").click()')
  const target = list.find((n) => n.title === '归档文档1')
  await choose('移动目标', target.id)
  await click('确认移动')
  await check('!document.querySelector("input[aria-label=筛选笔记]")')
  const moved = (await server.api('GET', '/api/notes')).json.notes
  assert.equal(moved.find((n) => n.id === folder.id).parent_id, target.id)
  assert.equal(moved.find((n) => n.title === '随目录移动').parent_id, folder.id)
  await tab.close()
  tab = await chrome.tab(url, { width: 390, height: 760 })
  await click('批量管理')
  await check('!!document.querySelector("input[aria-label=筛选笔记]")')
  await tab.eval('document.querySelector("input[aria-label=筛选笔记]").focus()')
  await tab.type('资料目录')
  await check('!!document.querySelector("input[aria-label=资料目录]")')
  await check('[...document.querySelectorAll("fieldset,fieldset select")].every(el=>el.getBoundingClientRect().right<=innerWidth && el.getBoundingClientRect().left>=0)')
  await tab.eval('document.querySelector("input[aria-label=资料目录]").click()')
  await choose('批量操作', 'pin')
  await click('置顶')
  await check('!document.querySelector("input[aria-label=筛选笔记]")')
  assert.equal((await server.api('GET', '/api/notes/' + folder.id)).json.pinned, true)
  await tab.close()
  assert.deepEqual(chrome.errors, [])
  console.log('笔记批量管理桌面与窄屏回归通过')
} finally {
  chrome?.close()
  for (const child of children) child.kill()
  await sleep(500)
  rmSync(dir, { recursive: true, force: true })
}
