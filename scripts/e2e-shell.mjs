#!/usr/bin/env node
// End-to-end regression baseline for the frontend shell (docs/plans/shell-convergence.md §6 C0).
// Starts a fresh Dashbord instance and drives headless Chrome over CDP through the shell surface
// the convergence must keep: routing and aliases, sidebar groups / order, ⌘K, home layout save +
// reload, settings tabs, the < 1024px and 375px layouts, toast links, media resume, the terminal and
// media docks (C7), and the localStorage key list. Exits non-zero on failure.
//
//   node scripts/e2e-shell.mjs [--bin bin/dashbord] [--chrome google-chrome-stable] [--update-keys]
//
// --update-keys rewrites scripts/e2e-shell-keys.json (the expected localStorage key list) from this
// run; without it the run is compared against that file.

import { mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync, existsSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { dirname, join, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import { createServer } from 'node:http'
import { sleep, startChrome, startDashbord } from './lib/e2e-harness.mjs'

const arg = (name, def) => {
  const i = process.argv.indexOf(`--${name}`)
  return i > 0 ? process.argv[i + 1] : def
}
const BIN = resolve(arg('bin', 'bin/dashbord'))
const CHROME = arg('chrome', process.env.CHROME || 'google-chrome-stable')
const UPDATE_KEYS = process.argv.includes('--update-keys')
const KEYS_FILE = join(dirname(fileURLToPath(import.meta.url)), 'e2e-shell-keys.json')
const work = mkdtempSync(join(tmpdir(), 'dashbord-e2e-shell-'))
const children = []
let failures = 0
const results = []

function check(section, name, ok, got) {
  results.push({ section, name, ok })
  if (!ok) failures++
  console.log(`${ok ? 'PASS' : 'FAIL'}  [${section}] ${name}${ok ? '' : `  => ${JSON.stringify(got)}`}`)
}
const same = (a, b) => JSON.stringify(a) === JSON.stringify(b)

// Page helpers evaluated inside the browser.
const ACTIVE = `(document.querySelector('nav[aria-label=模块] [aria-current=page]')?.getAttribute('aria-label')?.split(' · ')[0] ?? null)`
const CRUMB = `document.querySelector('nav[aria-label=位置]')?.textContent ?? ''`
// Rendered, non-empty and at least partly inside the viewport (off-canvas drawers do not count).
const visible = (sel) => `(()=>{const e=document.querySelector(${JSON.stringify(sel)}); if(!e || !e.checkVisibility()) return false; const r=e.getBoundingClientRect(); return r.width>0 && r.right>1 && r.left<innerWidth-1})()`
const PALETTE = '[aria-label=快捷搜索与跳转]'
const OPTIONS = `[...document.querySelectorAll('${PALETTE} [role=option]')].map(o=>o.textContent)`
const clickOption = (text) => `(()=>{const o=[...document.querySelectorAll('${PALETTE} [role=option]')].find(o=>o.textContent.includes(${JSON.stringify(text)})); if(!o) return false; o.click(); return true})()`
const clickButton = (label) => `(()=>{const b=document.querySelector('button[aria-label="${label}"]'); if(!b) return false; b.click(); return true})()`
const clickText = (text) => `(()=>{const b=[...document.querySelectorAll('button')].find(b=>b.textContent.trim()===${JSON.stringify(text)}); if(!b) return false; b.click(); return true})()`
const RAIL_ORDER = `[...document.querySelectorAll('nav[aria-label=模块] button[data-tip]')].map(b=>b.getAttribute('aria-label').split(' · ')[0]).filter(l=>!['更多应用与侧栏管理','面板设置','锁定面板','展开导航面板','收起导航面板'].includes(l) && !l.startsWith('更多应用'))`

/** A 10 s silent 8 kHz / 8-bit mono WAV as a data: URL (the media dock needs a seekable source). */
function silentWav(seconds = 10) {
  const rate = 8000
  const n = rate * seconds
  const b = Buffer.alloc(44 + n, 0x80)
  b.write('RIFF', 0)
  b.writeUInt32LE(36 + n, 4)
  b.write('WAVEfmt ', 8)
  b.writeUInt32LE(16, 16)
  b.writeUInt16LE(1, 20)
  b.writeUInt16LE(1, 22)
  b.writeUInt32LE(rate, 24)
  b.writeUInt32LE(rate, 28)
  b.writeUInt16LE(1, 32)
  b.writeUInt16LE(8, 34)
  b.write('data', 36)
  b.writeUInt32LE(n, 40)
  return 'data:audio/wav;base64,' + b.toString('base64')
}

// A dev-linked plugin whose command raises a toast linking back into its own page (shell toast links).
function writeToastFixture() {
  const fx = join(work, 'fixture-toast')
  mkdirSync(fx, { recursive: true })
  writeFileSync(
    join(fx, 'manifest.json'),
    JSON.stringify({ manifest_version: 1, id: 'e2e-shell', name: 'E2E 壳层', version: '0.1.0', entry: 'index.js', permissions: ['notify'], host_permissions: [], settings_schema: [{ key: 'greeting', type: 'text', label: 'E2E 问候语', default: '你好' }], contributes: { page: { title: 'E2E 壳层', icon: 'box', sub: '壳层回归' }, slots: [{ target: 'notes.toolbar.actions', id: 'e2e-act', label: 'E2E 插槽动作', kind: 'action' }, { target: 'rss.article.inspector', id: 'e2e-card', label: 'E2E 插槽卡片', kind: 'card' }] } }),
  )
  writeFileSync(
    join(fx, 'index.js'),
    `export function activate(ctx) {
  ctx.registerPage(({ container, data }) => { container.textContent = 'e2e-shell page ' + (data?.tab || ''); return () => {} })
  ctx.registerCommands([{ id: 'toast', title: 'E2E：弹出带链接的提示', run: () => ctx.ui.toast({ message: 'E2E 链接提示', tab: 'linked', actionLabel: '前往' }) }])
  ctx.slots.contributeAction({ target: 'notes.toolbar.actions', id: 'e2e-act', label: 'E2E 插槽动作', icon: 'sparkles', run: (p) => ctx.ui.toast({ message: 'E2E 插槽动作 ' + p.noteId }) })
  ctx.slots.contributeCard({ target: 'rss.article.inspector', id: 'e2e-card', title: 'E2E 插槽卡片', mount: ({ container, data }) => { container.textContent = 'e2e-card ' + (data && data.articleId); return () => {} } })
}
`,
  )
  return fx
}

async function main() {
  const A = await startDashbord(BIN, join(work, 'A'), children)
  const chrome = await startChrome(CHROME, work, children, ['--autoplay-policy=no-user-gesture-required'])
  const keys = new Set()
  const collectKeys = async (t) => {
    for (const k of (await t.eval('Object.keys(localStorage)')) || []) keys.add(k.replace(/:[0-9a-f-]{8,}$/i, ':<id>'))
  }
  try {
    // Every module on, so routing and grouping see the whole default set (codelab/devtools/assets are off by default).
    for (const f of (await A.api('GET', '/api/features')).json) if (!f.enabled && !f.locked) await A.api('PUT', `/api/features/${f.id}`, { enabled: true })
    // ---------------------------------------------------------------- routing
    const t = await chrome.tab(`${A.base}/#notes`)
    check('route', 'cold #notes opens 笔记', (await t.until(`${ACTIVE}==='笔记'`)) === true, await t.eval(ACTIVE))
    const routes = [
      ['#schedule', '日程', '#schedule'],
      ['#rss', '阅读', '#rss'],
      ['#projects', '项目', '#projects'],
      // Merged / legacy module IDs resolve to the module that hosts them.
      ['#deploy', '项目', null],
      ['#local/services', '项目', null],
      ['#tailscale', '组网', null],
      ['#codelab', '学习', null],
      ['#devtools/github', 'GitHub', null],
      ['#home', '工作台', '#home'],
    ]
    for (const [hash, label] of routes) {
      await t.eval(`location.hash=${JSON.stringify(hash)}`)
      const ok = await t.until(`${ACTIVE}===${JSON.stringify(label)}`, 4000)
      check('route', `${hash} → ${label}`, ok === true, { active: await t.eval(ACTIVE), hash: await t.eval('location.hash') })
    }
    await t.eval(`location.hash='#no-such-module-x'`)
    check('route', 'unknown module falls back to 工作台', (await t.until(`${ACTIVE}==='工作台'`, 5000)) === true, await t.eval(ACTIVE))
    // Deep link with a tab: the module reads it and the address keeps it.
    await t.navigate(`${A.base}/#schedule/week`)
    check('route', 'cold #schedule/week keeps its tab', (await t.until(`${ACTIVE}==='日程' && location.hash.startsWith('#schedule/week')`)) === true, await t.eval('location.hash'))
    // 必须通过侧栏激活素材，直接设置地址会掩盖“页面已切换但地址仍属于上一模块”的问题。
    // 只在临时工作台固定入口位置，避免窗口高度和默认排序影响点击目标。
    await A.api('PUT', '/api/workspace/sidebar', { order: ['schedule', 'assets'], hidden: [] })
    const nav = await chrome.tab(`${A.base}/#schedule/week`, { wait: 0 })
    const assetsReady = `${ACTIVE}==='素材' && ['#assets', '#assets/'].includes(location.hash) && document.body.innerText.includes('上传素材')`
    await nav.until(`${ACTIVE}==='日程' && !!document.querySelector('nav[aria-label=模块] button[aria-label="素材"]')`)
    await nav.eval(clickButton('素材'))
    check('route', '从日程切到素材时更新地址', (await nav.until(assetsReady)) === true, await nav.eval('location.hash'))
    await nav.reload(500)
    check('route', '刷新后仍显示素材中心', (await nav.until(assetsReady)) === true, await nav.eval('location.hash'))
    await nav.close()
    await A.api('PUT', '/api/workspace/sidebar', { order: [], hidden: [] })
    /*
     * 路由更新和侧栏标题都可能早于详情请求完成。等待编辑器显示本篇正文，
     * 才能捕获加载占位切换到详情时因 Hook 调用顺序变化而整页崩溃的回归。
     */
    const note = (await A.api('POST', '/api/notes', { title: 'e2e 壳层搜索目标', content: '详情正文校验' })).json
    const noteReady = `location.hash === '#notes/${note.id}' &&
      document.querySelector('.note-sheet .note-title')?.value === 'e2e 壳层搜索目标' &&
      document.querySelector('.note-sheet .ProseMirror')?.textContent.includes('详情正文校验')`
    await t.navigate(`${A.base}/#notes/${note.id}`, 4500)
    check('route', '直接打开笔记后显示标题和正文', (await t.until(noteReady)) === true, await t.eval('location.hash'))
    await collectKeys(t)

    // ---------------------------------------------------------------- sidebar
    await t.navigate(`${A.base}/#home`)
    const rail0 = await t.eval(RAIL_ORDER)
    check('sidebar', 'rail lists 工作台 first, then pinned modules', Array.isArray(rail0) && rail0[0] === '工作台' && rail0.length >= 6, rail0)
    await t.eval(clickButton('更多应用与侧栏管理'))
    await sleep(600)
    await t.eval(`[...document.querySelectorAll('[role=tablist][aria-label=视图筛选] [role=tab]')][1]?.click()`)
    await sleep(400)
    const groups = await t.eval(`[...document.querySelectorAll('[role=dialog][aria-label=更多应用与侧栏管理] .ui-eyebrow')].map(e=>e.textContent.trim())`)
    check('sidebar', '更多 popover groups modules (工作/效率/信息/学习)', Array.isArray(groups) && ['工作', '效率', '信息', '学习'].every((g) => groups.includes(g)), groups)
    await t.key('Escape', 400)
    // Move the second pinned module down through its context menu; the order is saved server-side.
    const second = rail0[2]
    await t.eval(`(()=>{const b=[...document.querySelectorAll('nav[aria-label=模块] button[data-tip]')].find(b=>b.getAttribute('aria-label').split(' · ')[0]===${JSON.stringify(second)}); const r=b.getBoundingClientRect(); b.dispatchEvent(new MouseEvent('contextmenu',{bubbles:true,clientX:r.x+5,clientY:r.y+5}))})()`)
    await sleep(400)
    check('sidebar', 'rail context menu offers 下移', (await t.eval(clickText('下移'))) === true)
    await sleep(1200)
    const rail1 = await t.eval(RAIL_ORDER)
    check('sidebar', 'moving down swaps it with the next module', rail1[2] === rail0[3] && rail1[3] === second, { rail0, rail1 })
    const saved = (await A.api('GET', '/api/workspace/sidebar')).json
    check('sidebar', 'order saved to /api/workspace/sidebar', Array.isArray(saved?.order) && saved.order.length > 0, saved)
    await t.reload()
    check('sidebar', 'order survives a reload', same(await t.eval(RAIL_ORDER), rail1), await t.eval(RAIL_ORDER))
    await A.api('PUT', '/api/workspace/sidebar', { order: [], hidden: [] })

    // ---------------------------------------------------------------- ⌘K
    await t.navigate(`${A.base}/#home`)
    const palette = async (query) => {
      await t.combo('k', 2)
      await t.eval(`(()=>{const i=document.querySelector('${PALETTE} input'); i?.focus(); return !!i})()`)
      await t.type(query)
      await sleep(900)
      return t.eval(OPTIONS)
    }
    const o1 = await palette('笔记')
    check('⌘K', 'Ctrl+K opens the palette and lists the 笔记 module', Array.isArray(o1) && o1.some((o) => o.includes('笔记')), o1)
    await t.key('Escape', 400)
    const o2 = await palette('壳层搜索目标')
    check('⌘K', 'search providers find a note by title', Array.isArray(o2) && o2.some((o) => o.includes('e2e 壳层搜索目标')), o2)
    await t.eval(clickOption('e2e 壳层搜索目标'))
    check('⌘K', '点击搜索结果后显示笔记标题和正文', (await t.until(noteReady)) === true, await t.eval('location.hash'))
    const o3 = await palette('同步')
    check('⌘K', 'menu keywords reach shell commands (同步设置)', Array.isArray(o3) && o3.some((o) => o.includes('同步')), o3)
    await t.key('Escape', 400)

    // ---------------------------------------------------------------- home layout
    await t.navigate(`${A.base}/#home`, 4500)
    check('home', '编辑布局 enters edit mode', (await t.eval(clickText('编辑布局'))) === true)
    await sleep(800)
    const layout0 = (await A.api('GET', '/api/workspace/layout')).json
    const mainIds = layout0.order.filter((id) => !layout0.side.includes(id))
    const blockTitle = async (id) => t.eval(`(()=>{const e=document.querySelector('[data-flip-id="${id}"]'); return e?.getAttribute('aria-label')?.split('，')[0] ?? null})()`)
    // Pick two blocks shown in the main zone on a fresh install.
    const shown = []
    for (const id of mainIds) {
      const title = await blockTitle(id)
      if (title) shown.push([id, title])
      if (shown.length === 3) break
    }
    const [[moveId, moveTitle], [hideId, hideTitle]] = [shown[1], shown[2]]
    check('home', 'move a block to the side rail', (await t.eval(clickButton(`将 ${moveTitle} 移至右侧栏`))) === true, moveTitle)
    await sleep(500)
    check('home', 'hide another block', (await t.eval(clickButton(`隐藏 ${hideTitle}`))) === true, hideTitle)
    await sleep(500)
    check('home', '保存布局', (await t.eval(clickText('保存布局'))) === true)
    await sleep(1500)
    const layout1 = (await A.api('GET', '/api/workspace/layout')).json
    check('home', 'saved layout has the block on the side and the other hidden', layout1.side.includes(moveId) && layout1.hidden.includes(hideId), layout1)
    await t.reload(4500)
    await t.eval(clickText('编辑布局'))
    await sleep(800)
    const zone = await t.eval(`document.querySelector('[data-flip-id="${moveId}"]')?.getAttribute('aria-label') ?? ''`)
    check('home', 'after reload the moved block is still in 右侧栏', zone.includes('右侧栏'), zone)
    // AGENTS.md §2.3: width, reorder and restoring a hidden block also survive save + reload.
    const [widthId, widthTitle] = shown[0]
    const spanPick = await t.eval(`(()=>{const g=document.querySelector('[aria-label="${widthTitle} 宽度"]'); const b=g&&[...g.querySelectorAll('button')].find(b=>!b.className.includes('bg-primary')); if(!b) return null; b.click(); return b.title})()`)
    await sleep(400)
    const mainBefore = (await A.api('GET', '/api/workspace/layout')).json.order.filter((id) => !layout1.side.includes(id) && !layout1.hidden.includes(id))
    const reordered = (await t.eval(clickButton(`向后移动 ${widthTitle}`))) === true
    await sleep(400)
    const restored = await t.eval(`(()=>{const b=[...document.querySelectorAll('button')].find(b=>b.textContent.trim()===${JSON.stringify(hideTitle)} && b.closest('div.rounded-xl')?.textContent.includes('已隐藏组件')); if(!b) return false; b.click(); return true})()`)
    await sleep(400)
    check('home', 'width, reorder and restore controls respond', Boolean(spanPick) && reordered && restored === true, { spanPick, reordered, restored })
    await t.eval(clickText('保存布局'))
    await sleep(1500)
    await t.reload(4500)
    const layout2 = (await A.api('GET', '/api/workspace/layout')).json
    const main2 = layout2.order.filter((id) => !layout2.side.includes(id) && !layout2.hidden.includes(id))
    const next = mainBefore[mainBefore.indexOf(widthId) + 1]
    check(
      'home',
      'after reload: width changed, block moved back one place, hidden block restored',
      (layout2.spans || {})[widthId] !== (layout1.spans || {})[widthId] && main2.indexOf(widthId) > main2.indexOf(next) && !layout2.hidden.includes(hideId),
      { spans: [(layout1.spans || {})[widthId], (layout2.spans || {})[widthId]], order: [mainBefore.slice(0, 5), main2.slice(0, 5)], hidden: layout2.hidden },
    )
    await t.eval(clickText('编辑布局'))
    await sleep(800)
    const activeSpan = await t.eval(`(()=>{const g=document.querySelector('[aria-label="${widthTitle} 宽度"]'); return g ? [...g.querySelectorAll('button')].find(b=>b.className.includes('bg-primary'))?.title ?? null : null})()`)
    check('home', 'after reload the width picker shows the saved width', activeSpan === spanPick, { activeSpan, spanPick })
    await t.eval(clickText('取消'))
    await A.api('PUT', '/api/workspace/layout', { order: [] })

    // ---------------------------------------------------------------- settings
    // C6: every tab opens from its address "#settings/<tab>" over the current module; the address
    // follows the open tab and closing restores the module's address.
    const SETTINGS = '[role=dialog][aria-label=面板设置]'
    const paneTitle = `document.querySelector('${SETTINGS} h2')?.textContent`
    const closeSettings = `document.querySelector('${SETTINGS} button[aria-label=关闭]')?.click()`
    const tabs = [
      ['general', '常规与本机设置'],
      ['features', '功能模块开关'],
      ['sync', '同步与备份'],
      ['ai', 'AI 模型配置'],
      ['git', 'GitHub 与 Git 平台账号'],
      ['ssh-keys', '托管 SSH 密钥库'],
      ['cloudflare', 'Cloudflare DNS 配置'],
      ['tokens', '接入令牌'],
      ['data-collections', '结构化模块数据底座（Tier 2）'],
      ['module:notes', '笔记设置'],
      ['module:schedule', '日程设置'],
      ['module:rss', '阅读设置'],
    ]
    await t.eval(`location.hash='#notes'`)
    await sleep(800)
    for (const [tab, title] of tabs) {
      await t.eval(`location.hash=${JSON.stringify('#settings/' + tab)}`)
      const ok = await t.until(`${paneTitle}===${JSON.stringify(title)} && location.hash===${JSON.stringify('#settings/' + tab)} && ${ACTIVE}==='笔记'`, 5000)
      check('settings', `#settings/${tab} opens 「${title}」 over the current module`, ok === true, { title: await t.eval(paneTitle), hash: await t.eval('location.hash') })
      await t.eval(closeSettings)
      await sleep(500)
    }
    check('settings', 'closing restores the module address', (await t.eval(`location.hash==='#notes' && !document.querySelector('${SETTINGS}')`)) === true, await t.eval('location.hash'))
    await t.eval(`window.dispatchEvent(new CustomEvent('dashbord:open-panel',{detail:{kind:'settings',tab:'cloudflare'}}))`)
    check('settings', 'an open-panel link opens the tab and writes its address', (await t.until(`${paneTitle}==='Cloudflare DNS 配置' && location.hash==='#settings/cloudflare'`)) === true, await t.eval('location.hash'))
    await t.eval(`[...document.querySelectorAll('${SETTINGS} aside button')].find(b=>b.textContent.trim()==='SSH 密钥库')?.click()`)
    check('settings', 'switching tabs keeps the address in step', (await t.until(`location.hash==='#settings/ssh-keys'`)) === true, await t.eval('location.hash'))
    await t.key('Escape', 600)
    check('settings', 'Esc closes and restores the address', (await t.eval(`location.hash==='#notes' && !document.querySelector('${SETTINGS}')`)) === true, await t.eval('location.hash'))
    await t.eval(`location.hash='#settings/no-such-tab'`)
    check('settings', 'an unknown tab falls back to 常规与本机', (await t.until(`${paneTitle}==='常规与本机设置' && location.hash==='#settings/general'`)) === true, await t.eval('location.hash'))
    await t.eval(closeSettings)
    await sleep(500)
    {
      const c = await chrome.tab(`${A.base}/#settings/general/panel-password`, { wait: 4500 })
      check('settings', 'cold #settings/general/panel-password focuses the password field', (await c.until(`${paneTitle}==='常规与本机设置' && document.activeElement?.type==='password'`)) === true)
      check('settings', 'focus segment is dropped from the address once handled', (await c.until(`location.hash==='#settings/general'`)) === true, await c.eval('location.hash'))
      await c.eval(closeSettings)
      check('settings', 'closing a cold-opened center returns to the saved module', (await c.until(`!document.querySelector('${SETTINGS}') && !location.hash.startsWith('#settings')`)) === true, await c.eval('location.hash'))
      await c.close()
    }
    await t.eval(clickButton('面板设置'))
    check('settings', 'rail 面板设置 button opens the settings center', (await t.until(visible('[role=dialog][aria-label=面板设置]'))) === true)
    const navLabels = await t.eval(`[...document.querySelectorAll('[role=dialog][aria-label=面板设置] aside button')].map(b=>b.textContent.trim()).filter(Boolean)`)
    check('settings', 'settings center lists the shell and 模块设置 tabs', Array.isArray(navLabels) && ['常规与本机', '同步与备份', 'AI 模型', '接入令牌', '笔记'].every((l) => navLabels.some((n) => n.includes(l))), navLabels)
    await t.key('Escape', 500)
    // Shell-local UI state: the collapsed navigation panel and the theme preference persist per device.
    await t.eval(clickButton('收起导航面板'))
    await sleep(500)
    check('layout', '收起导航面板 persists across a reload', (await t.reload(), await t.until(`!!document.querySelector('button[aria-label=展开导航面板]')`)) === true)
    await t.eval(clickButton('展开导航面板'))
    await sleep(400)
    await t.eval(`document.querySelector('button[aria-label^="外观："]')?.click()`)
    await sleep(500)
    await t.eval(`[...document.querySelectorAll('[role=menu][aria-label=外观主题] [role=menuitemradio]')].find(b=>b.getAttribute('aria-checked')==='false')?.click()`)
    await sleep(500)
    check('layout', 'theme menu switches the theme preference', !!(await t.eval(`localStorage.getItem('dashbord_theme')`)))
    // ---------------------------------------------------------------- dialogs: form guard + Esc stack (@workbench/ui)
    await t.navigate(`${A.base}/#schedule/week`, 4000)
    await t.eval(`[...document.querySelectorAll('button')].find(b=>b.textContent.trim()==='完整表单')?.click()`)
    const dlg = `document.querySelector('.ui-overlay [role=dialog]')`
    check('ui', 'schedule 完整表单 opens a dialog', (await t.until(`!!${dlg}`)) === true)
    await t.eval(`(()=>{const i=${dlg}.querySelector('input:not([type=checkbox]),textarea'); i.focus(); return !!i})()`)
    await t.type('e2e 未保存')
    await t.key('Escape', 700)
    const asked = await t.eval(`document.body.innerText.includes('放弃未保存的内容？')`)
    check('ui', 'Esc on a dirty form asks before discarding (shell confirm)', asked === true)
    await t.key('Escape', 700)
    check('ui', 'Esc closes only the topmost layer (confirm), the form stays', (await t.eval(`!document.body.innerText.includes('放弃未保存的内容？') && !!${dlg}`)) === true)
    await t.key('Escape', 700)
    await t.eval(`[...document.querySelectorAll('button')].find(b=>b.textContent.trim()==='放弃并关闭')?.click()`)
    check('ui', 'confirming discards and closes the dialog', (await t.until(`!${dlg}`, 3000)) === true)

    await collectKeys(t)
    await t.close()

    // ---------------------------------------------------------------- narrow + phone layouts
    const n = await chrome.tab(`${A.base}/#notes`, { width: 900, height: 800 })
    check('layout', '900px: rail visible, no bottom nav', same(await n.eval(`[${visible('nav[aria-label=模块]')}, ${visible('nav[aria-label=移动端主导航]')}]`), [true, false]), await n.eval(`[${visible('nav[aria-label=模块]')}, ${visible('nav[aria-label=移动端主导航]')}]`))
    await n.close()
    const p = await chrome.tab(`${A.base}/#home`, { width: 375, height: 812, wait: 4000 })
    check('layout', '375px: bottom nav shown, rail hidden', same(await p.eval(`[${visible('nav[aria-label=移动端主导航]')}, ${visible('nav[aria-label=模块]')}]`), [true, false]), await p.eval(`[${visible('nav[aria-label=移动端主导航]')}, ${visible('nav[aria-label=模块]')}]`))
    const mainW = await p.eval(`Math.round(document.querySelector('main').getBoundingClientRect().width)`)
    check('layout', '375px: content uses the full width', mainW === 375, mainW)
    const noOverflow = await p.eval(`document.documentElement.scrollWidth <= innerWidth`)
    check('layout', '375px: no horizontal overflow on 工作台', noOverflow === true)
    const quick = await p.eval(`[...document.querySelectorAll('nav[aria-label=移动端主导航] button')].map(b=>b.textContent.trim())`)
    check('layout', '375px: bottom nav = 4 quick modules + 更多', Array.isArray(quick) && quick.length === 5 && quick[4] === '更多', quick)
    await p.eval(`[...document.querySelectorAll('nav[aria-label=移动端主导航] button')].find(b=>b.textContent.trim()==='笔记')?.click()`)
    check('layout', '375px: bottom nav switches modules', (await p.until(`location.hash.startsWith('#notes')`)) === true, await p.eval('location.hash'))
    await p.eval(clickButton('更多模块与侧栏'))
    check('layout', '375px: 更多 opens the drawer with the module rail', (await p.until(visible('nav[aria-label=模块]'))) === true)
    await p.eval(`[...document.querySelectorAll('nav[aria-label=模块] button[data-tip]')].find(b=>b.getAttribute('aria-label').startsWith('日程'))?.click()`)
    check('layout', '375px: picking a module in the drawer navigates', (await p.until(`location.hash.startsWith('#schedule')`)) === true, await p.eval('location.hash'))
    for (const [hash, text] of [['#notes', '笔记'], ['#schedule', '日程'], ['#rss', '阅读']]) {
      await p.eval(`location.hash=${JSON.stringify(hash)}`)
      await sleep(1500)
      const ok = await p.eval(`document.documentElement.scrollWidth <= innerWidth && document.querySelector('main')?.innerText.length > 0`)
      check('layout', `375px: ${text} renders without horizontal overflow`, ok === true)
    }
    await collectKeys(p)
    await p.close()

    // ---------------------------------------------------------------- toast link (plugin ctx.ui.toast → shell toast)
    const linked = await A.api('POST', '/api/plugins/dev/link', { path: writeToastFixture() })
    check('toast', 'fixture plugin linked', linked.status === 200, linked.status)
    const tt = await chrome.tab(`${A.base}/#home`, { wait: 4500 })
    await tt.combo('k', 2)
    await tt.eval(`document.querySelector('${PALETTE} input')?.focus()`)
    await tt.type('E2E：弹出')
    await sleep(900)
    await tt.eval(clickOption('E2E：弹出带链接的提示'))
    const toast = await tt.until(`(()=>{const e=[...document.querySelectorAll('[role=status],[role=alert],button,div')].reverse().find(e=>e.textContent.includes('E2E 链接提示') && e.textContent.includes('前往') && e.children.length<8); return e ? e.tagName : null})()`, 4000)
    check('toast', 'toast shows the message and its action label', !!toast && !toast.__error, toast)
    await tt.eval(`(()=>{const e=[...document.querySelectorAll('button,[role=button]')].find(e=>e.textContent.includes('E2E 链接提示')) || [...document.querySelectorAll('button')].find(b=>b.textContent.trim()==='前往'); e?.click()})()`)
    check('toast', 'clicking the toast follows its link', (await tt.until(`location.hash==='#e2e-shell/linked'`)) === true, await tt.eval('location.hash'))
    // The plugin declares a setting, so it has a page under 扩展与连接器设置 ("#settings/ext:<id>").
    await tt.eval(`location.hash='#settings/ext:e2e-shell'`)
    check('settings', '#settings/ext:<plugin> opens the plugin settings', (await tt.until(`document.querySelector('[role=dialog][aria-label=面板设置] h2')?.textContent==='E2E 壳层设置' && document.body.innerText.includes('E2E 问候语')`, 6000)) === true)
    await tt.key('Escape', 600)
    await tt.close()

    // ---------------------------------------------------------------- C8: kernel slot hosts (plugin action + card)
    const st = await chrome.tab(`${A.base}/#notes/${note.id}`, { wait: 4500 })
    const actBtn = await st.until(`[...document.querySelectorAll('button')].some(b=>b.textContent.trim()==='E2E 插槽动作')`, 6000)
    check('slots', 'plugin action rendered in notes.toolbar.actions', actBtn === true)
    await st.eval(`[...document.querySelectorAll('button')].find(b=>b.textContent.trim()==='E2E 插槽动作')?.click()`)
    check('slots', 'the action runs with the slot payload', (await st.until(`document.body.innerText.includes('E2E 插槽动作 ${note.id}')`, 4000)) === true)
    await st.close()
    // A local feed with one article, so the reader's inspector slot has an article to show.
    const feedSrv = createServer((req, res) => {
      res.writeHead(200, { 'Content-Type': 'application/rss+xml; charset=utf-8' })
      res.end(`<?xml version="1.0"?><rss version="2.0"><channel><title>E2E 源</title><link>http://127.0.0.1/</link><description>e2e</description><item><title>E2E 插槽文章</title><link>http://127.0.0.1/e2e-slot</link><guid>e2e-slot-1</guid><description>正文</description><pubDate>Tue, 22 Dec 2026 08:00:00 GMT</pubDate></item></channel></rss>`)
    })
    await new Promise((r) => feedSrv.listen(0, '127.0.0.1', r))
    const sub = await A.api('POST', '/api/rss/feeds', { url: `http://127.0.0.1:${feedSrv.address().port}/feed.xml` })
    const art = ((await A.api('GET', '/api/rss/articles?view=all&limit=5')).json.articles || []).find((a) => a.title === 'E2E 插槽文章')
    check('slots', 'seeded a feed article', sub.status === 200 && !!art, { status: sub.status, art: !!art })
    if (art) {
      const rt = await chrome.tab(`${A.base}/#rss/all/${art.id}`, { wait: 5000 })
      const card = await rt.until(`(()=>{const s=[...document.querySelectorAll('section')].find(e=>e.textContent.includes('E2E 插槽卡片')); return !!s && s.textContent.includes('E2E 壳层') && (s.shadowRoot || s.querySelector('*'))!=null})()`, 8000)
      check('slots', 'plugin card mounted in rss.article.inspector (titled, plugin badge)', card === true)
      const body = await rt.eval(`(()=>{const s=[...document.querySelectorAll('section')].find(e=>e.textContent.includes('E2E 插槽卡片')); const hosts=[...(s?.querySelectorAll('*')||[])].filter(e=>e.shadowRoot); return hosts.map(h=>h.shadowRoot.textContent).join(' ')})()`)
      check('slots', 'the card mounts with the slot payload', String(body).includes(`e2e-card ${art.id}`), body)
      await rt.close()
    }
    feedSrv.close()

    // ---------------------------------------------------------------- media dock resume
    const track = { articleId: 'e2e-track', audioUrl: silentWav(), title: 'E2E 音轨', feedTitle: 'e2e', generic: true }
    const seed = `localStorage.setItem('dashbord_audio_last', ${JSON.stringify(JSON.stringify(track))}); localStorage.setItem('dashbord_audio_positions', JSON.stringify({'e2e-track':{time:4,duration:10,updatedAt:Date.now()}}))`
    const m = await chrome.tab(`${A.base}/#home`, { wait: 4500, before: `if(!sessionStorage.getItem('seeded')){${seed}; sessionStorage.setItem('seeded','1')}` })
    check('media', 'last track restored in the dock (paused)', (await m.until(`document.body.innerText.includes('E2E 音轨') && !!document.querySelector('button[aria-label=播放]')`)) === true)
    await m.eval(clickButton('播放'))
    const at = await m.until(`(()=>{const a=[...document.querySelectorAll('audio')].find(a=>a.src.startsWith('data:audio/wav')); return a && !a.paused && a.currentTime>=4 ? a.currentTime : 0})()`, 5000)
    check('media', 'playback resumes from the saved position (≥ 4 s)', typeof at === 'number' && at >= 4, at)
    await m.eval(clickButton('暂停'))
    await collectKeys(m)
    await m.close()

    // ---------------------------------------------------------------- C7: overlays (terminal dock, media docks)
    // An article track (not generic) gets the distribution's 稍后看 and 收藏 buttons in the kernel's audio dock.
    const artTrack = { articleId: 'e2e-article', audioUrl: silentWav(), title: 'E2E 播客', feedTitle: 'e2e feed' }
    const artSeed = `localStorage.setItem('dashbord_audio_last', ${JSON.stringify(JSON.stringify(artTrack))})`
    const md = await chrome.tab(`${A.base}/#home`, { wait: 4500, before: `if(!sessionStorage.getItem('seeded')){${artSeed}; sessionStorage.setItem('seeded','1')}` })
    check('C7', 'audio dock shows 稍后看 on an article track (configureMediaDocks)', (await md.until(`document.body.innerText.includes('E2E 播客') && !!document.querySelector('section[aria-label=后台媒体播放器] button[aria-label=加入稍后播放]')`)) === true)
    await md.eval(clickButton('关闭播放器'))
    check('C7', 'closing the player removes the dock', (await md.until(`!document.querySelector('section[aria-label=后台媒体播放器]')`)) === true)
    await md.close()

    // SSH terminals live in the flagship's corner-dock overlay: switching modules must not remount
    // them (same xterm element, no second WebSocket). The host is unreachable, so the session shows
    // the connect error, which must still be in the buffer afterwards.
    const host = (await A.api('POST', '/api/hosts', { name: 'e2e-box', host: '127.0.0.1', port: 1, username: 'e2e', auth_type: 'password', password: 'x' })).json
    const countWs = `window.__sshWs=0; { const W=window.WebSocket; window.WebSocket=class extends W { constructor(u,p){ super(u,p); if(String(u).includes('/ws/ssh')) window.__sshWs++ } } }`
    const tm = await chrome.tab(`${A.base}/#deploy/hosts`, { wait: 4000, before: countWs })
    await tm.combo('k', 2, 800)
    await tm.type('打开终端 · e2e-box')
    await tm.until(`${OPTIONS}.some(o=>o.includes('打开终端 · e2e-box'))`, 4000)
    await tm.eval(clickOption('打开终端 · e2e-box'))
    const XTERM_TEXT = `(document.querySelector('.xterm-rows')?.textContent || '')`
    check('C7', '⌘K 打开终端 opens the terminal window', (await tm.until(`!!document.querySelector('.xterm') && ${XTERM_TEXT}.includes('SSH 连接失败')`, 8000)) === true, await tm.eval(XTERM_TEXT))
    await tm.eval(`document.querySelector('.xterm').__e2e='kept'`)
    await tm.eval(clickButton('最小化'))
    const CHIP = `[...document.querySelectorAll('button[title=唤醒终端]')].some(b=>b.textContent.includes('e2e-box'))`
    check('C7', 'minimize leaves a chip in the corner dock', (await tm.until(CHIP)) === true)
    let chipKept = true
    for (const h of ['#notes', '#schedule', '#home', '#rss']) {
      await tm.eval(`location.hash=${JSON.stringify(h)}`)
      await sleep(900)
      if ((await tm.eval(CHIP)) !== true) chipKept = false
    }
    check('C7', 'the chip stays across module switches', chipKept === true)
    await tm.eval(`document.querySelector('button[title=唤醒终端]').click()`)
    await tm.until(`!!document.querySelector('.xterm')?.checkVisibility()`, 3000)
    const kept = await tm.eval(`({ same: document.querySelector('.xterm')?.__e2e === 'kept', ws: window.__sshWs, text: ${XTERM_TEXT}.includes('SSH 连接失败') })`)
    check('C7', 'waking it shows the same session (same xterm, one WebSocket, buffer kept)', same(kept, { same: true, ws: 1, text: true }), kept)
    // The terminal window's own 关闭 (the one whose window holds the xterm).
    await tm.eval(`[...document.querySelectorAll('button[aria-label=关闭]')].find(b=>{for(let e=b;e;e=e.parentElement) if(e.querySelector('.xterm')) return true; return false})?.click()`)
    check('C7', 'closing ends the session', (await tm.until(`!document.querySelector('.xterm') && !(${CHIP})`)) === true)
    await A.api('DELETE', `/api/hosts/${host.id}`)
    await tm.close()

    // The desktop bridge overlay, with the Tauri internals stubbed (a real window is checked by hand):
    // tray / shortcut → ⌘K, notification click → openLink, the attached-backend takeover banner.
    const tauri = `new MutationObserver((_, o) => { if (document.documentElement) { document.documentElement.dataset.desktop='linux'; o.disconnect() } }).observe(document, { childList: true }); window.__desktopCalls=[]; window.__TAURI_INTERNALS__={ invoke: async (cmd) => { window.__desktopCalls.push(cmd); if (cmd==='desktop_get_info') return { platform:'linux', wayland:true, version:'e2e', mode:'attached', addr:'127.0.0.1:1', backend_version:null, log_path:'', data_dir:'', shortcut:{ backend:'off', accelerator:'' }, events:{ connected:false, needs_auth:false, down_secs:45 }, update:null, autostart:false, headless_service:null }; return null } }`
    const dk = await chrome.tab(`${A.base}/#home`, { wait: 4000, before: tauri })
    check('C7', 'desktop bridge mounts and reports ready', (await dk.until(`window.__desktopCalls.includes('desktop_bridge_ready')`)) === true, await dk.eval('window.__desktopCalls'))
    check('C7', 'attached backend down ≥ 30 s shows the takeover banner', (await dk.until(`[...document.querySelectorAll('button')].some(b=>b.textContent.includes('由桌面端接管启动'))`)) === true)
    check('C7', 'no palette before the desktop command', (await dk.eval(`${OPTIONS}.length`)) === 0)
    await dk.eval(`window.dispatchEvent(new CustomEvent('dashbord-desktop:command'))`)
    check('C7', 'desktop command event opens ⌘K', (await dk.until(`${OPTIONS}.length > 0`)) === true)
    await dk.key('Escape', 600)
    await dk.eval(`window.dispatchEvent(new CustomEvent('dashbord-desktop:open-link', { detail: { module: 'notes' } }))`)
    check('C7', 'desktop open-link event navigates (notification click)', (await dk.until(`location.hash.startsWith('#notes') && ${ACTIVE}==='笔记'`)) === true, await dk.eval('location.hash'))
    await dk.close()

    // ---------------------------------------------------------------- C1: legacy "#m/..." addresses
    const legacy = [
      ['#m', '#home'],
      ['#m/notes', '#notes'],
      [`#m/notes/${note.id}`, `#notes/${note.id}`],
      ['#m/agenda', '#schedule'],
      ['#m/read', '#rss'],
      ['#m/read/market', '#market'],
      ['#m/read/a/abc123', '#rss/all/abc123'],
    ]
    const lr = await chrome.tab(`${A.base}/#home`, { wait: 3000 })
    for (const [from, to] of legacy) {
      // Cold load and in-app hashchange both land on the main-shell page, without a history entry.
      await lr.navigate(`${A.base}/${from}`, 2500)
      const cold = await lr.until(`location.hash.startsWith(${JSON.stringify(to)})`, 4000)
      // The redirect adds no history entry of its own: same growth as opening the target directly.
      const grow = async (h) => {
        await lr.eval(`location.hash='#projects'`)
        await sleep(600)
        const n0 = await lr.eval('history.length')
        await lr.eval(`location.hash=${JSON.stringify(h)}`)
        const ok = await lr.until(`location.hash.startsWith(${JSON.stringify(to)})`, 4000)
        await sleep(600)
        return [ok, (await lr.eval('history.length')) - n0]
      }
      const [warm, viaOld] = await grow(from)
      const [, direct] = await grow(to)
      check('C1', `${from} → ${to} (cold + hashchange)`, cold === true && warm === true && viaOld === direct, { hash: await lr.eval('location.hash'), viaOld, direct })
    }
    await lr.navigate(`${A.base}/#m/notes/${note.id}`, 4000)
    check('C1', '#m/notes/<id> opens the note in the main shell', (await lr.until(`document.body.innerText.includes('e2e 壳层搜索目标')`)) === true)
    await lr.close()

    // ---------------------------------------------------------------- localStorage keys
    const got = [...keys].filter((k) => k !== 'seeded').sort()
    if (UPDATE_KEYS || !existsSync(KEYS_FILE)) {
      writeFileSync(KEYS_FILE, JSON.stringify(got, null, 2) + '\n')
      console.log(`wrote ${got.length} keys to ${KEYS_FILE}`)
    } else {
      const want = JSON.parse(readFileSync(KEYS_FILE, 'utf8'))
      const missing = want.filter((k) => !got.includes(k))
      const extra = got.filter((k) => !want.includes(k))
      check('keys', `localStorage keys match the snapshot (${want.length})`, missing.length === 0 && extra.length === 0, { missing, extra })
    }

    check('all', 'no console errors or uncaught exceptions', chrome.errors.length === 0, chrome.errors)
  } finally {
    chrome.close()
  }
}

main()
  .catch((e) => {
    failures++
    console.error('FAIL  run aborted:', e)
  })
  .finally(() => {
    for (const c of children) c.kill()
    setTimeout(() => {
      rmSync(work, { recursive: true, force: true })
      const bySection = {}
      for (const r of results) bySection[r.section] = (bySection[r.section] || 0) + 1
      console.log(`\n${results.length - failures}/${results.length} checks passed`, bySection)
      process.exit(failures ? 1 : 0)
    }, 500)
  })
