#!/usr/bin/env node
// End-to-end check of the frontend plugin system against the plan
// (docs/plans/Dashbord 插件系统架构设计方案.md). Starts two fresh Dashbord instances that sync
// through an in-process S3 stand-in, installs the demo plugin on both and drives headless Chrome
// over CDP. Every check is labelled with the plan section it covers. Exits non-zero on failure.
//
//   make e2e-plugins                       (builds bin/dashbord and the demo zip first)
//   node scripts/e2e-plugins.mjs [--bin bin/dashbord] [--bin-b <device B binary>] [--zip dist/pomodoro-player.zip] [--chrome google-chrome-stable]
//
// Needs Node >= 22 (global fetch / WebSocket) and a Chrome/Chromium binary. No npm dependencies.

import { spawn } from 'node:child_process'
import { createHash } from 'node:crypto'
import { mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs'
import { createServer } from 'node:http'
import { createServer as netServer } from 'node:net'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'

const arg = (name, def) => {
  const i = process.argv.indexOf(`--${name}`)
  return i > 0 ? process.argv[i + 1] : def
}
const BIN = resolve(arg('bin', 'bin/dashbord'))
// --bin-b runs device B on another build (old ↔ new binary sync compatibility).
const BIN_B = resolve(arg('bin-b', arg('bin', 'bin/dashbord')))
const ZIP = resolve(arg('zip', 'dist/pomodoro-player.zip'))
const CHROME = arg('chrome', process.env.CHROME || 'google-chrome-stable')
const PLUGIN = 'pomodoro-player'
const sleep = (ms) => new Promise((r) => setTimeout(r, ms))
const work = mkdtempSync(join(tmpdir(), 'dashbord-e2e-'))
const children = []
let failures = 0
const results = []

function check(section, name, ok, got) {
  results.push({ section, name, ok })
  if (!ok) failures++
  console.log(`${ok ? 'PASS' : 'FAIL'}  [${section}] ${name}${ok ? '' : `  => ${JSON.stringify(got)}`}`)
}
const same = (a, b) => JSON.stringify(a) === JSON.stringify(b)

function freePort() {
  return new Promise((res) => {
    const s = netServer().listen(0, '127.0.0.1', () => {
      const { port } = s.address()
      s.close(() => res(port))
    })
  })
}

// ------------------------------------------------------------------ S3 stand-in (path style)
function startS3(port) {
  const objs = new Map()
  const srv = createServer(async (req, res) => {
    const u = new URL(req.url, 'http://x')
    const [, , ...rest] = u.pathname.split('/') // "/bucket/key..."
    const key = decodeURIComponent(rest.join('/'))
    const body = await new Promise((r) => {
      const chunks = []
      req.on('data', (c) => chunks.push(c))
      req.on('end', () => r(Buffer.concat(chunks)))
    })
    if (!key && req.method === 'GET') {
      const prefix = u.searchParams.get('prefix') || ''
      const after = u.searchParams.get('start-after') || ''
      const items = [...objs.entries()].filter(([k]) => k.startsWith(prefix) && k > after).sort(([a], [b]) => (a < b ? -1 : 1))
      const xml = items.map(([k, o]) => `<Contents><Key>${k.replace(/&/g, '&amp;').replace(/</g, '&lt;')}</Key><LastModified>${o.mod}</LastModified><ETag>"${o.etag}"</ETag><Size>${o.data.length}</Size></Contents>`).join('')
      res.writeHead(200, { 'Content-Type': 'application/xml' })
      return res.end(`<ListBucketResult><IsTruncated>false</IsTruncated>${xml}</ListBucketResult>`)
    }
    if (req.method === 'PUT') {
      const etag = createHash('md5').update(body).digest('hex')
      objs.set(key, { data: body, etag, mod: new Date().toISOString() })
      res.writeHead(200, { ETag: `"${etag}"` })
      return res.end()
    }
    if (req.method === 'GET' || req.method === 'HEAD') {
      const o = objs.get(key)
      if (!o) {
        res.writeHead(404)
        return res.end('<Error><Code>NoSuchKey</Code></Error>')
      }
      res.writeHead(200, { ETag: `"${o.etag}"`, 'Content-Length': o.data.length, 'Last-Modified': new Date(o.mod).toUTCString() })
      return res.end(req.method === 'GET' ? o.data : undefined)
    }
    if (req.method === 'DELETE') {
      objs.delete(key)
      res.writeHead(204)
      return res.end()
    }
    res.writeHead(405)
    res.end()
  })
  return new Promise((r) => srv.listen(port, '127.0.0.1', () => r(srv)))
}

// ------------------------------------------------------------------ Dashbord instances
async function startDashbord(name) {
  const port = await freePort()
  const dir = join(work, name)
  const p = spawn(name === 'B' ? BIN_B : BIN, [], {
    env: { ...process.env, DASHBORD_DATA_DIR: dir, DASHBORD_ADDR: `127.0.0.1:${port}`, DASHBORD_PROXYD_CONSOLE_ADDR: 'off' },
    stdio: 'ignore',
  })
  children.push(p)
  const base = `http://127.0.0.1:${port}`
  for (let i = 0; i < 100; i++) {
    try {
      if ((await fetch(base + '/')).ok) break
    } catch {
      await sleep(100)
    }
  }
  const api = async (method, path, body, headers = {}) => {
    const init = { method, headers: { ...headers } }
    if (body instanceof Uint8Array) init.body = body
    else if (body !== undefined) {
      init.body = JSON.stringify(body)
      init.headers['Content-Type'] = 'application/json'
    }
    const r = await fetch(base + path, init)
    const text = await r.text()
    let json = null
    try {
      json = JSON.parse(text)
    } catch {}
    return { status: r.status, json, text }
  }
  return { name, base, api }
}

async function installZip(d) {
  const pv = await d.api('POST', '/api/plugins/preview/zip', new Uint8Array(readFileSync(ZIP)), { 'Content-Type': 'application/zip' })
  const r = await d.api('POST', '/api/plugins/install', { install_token: pv.json?.install_token })
  return r.status
}

async function configureSync(d, s3port) {
  const cur = (await d.api('GET', '/api/sync/settings')).json
  const s = cur.settings || cur
  Object.assign(s, { enabled: true, provider: 'custom', endpoint: `http://127.0.0.1:${s3port}`, bucket: 'b', prefix: 'e2e', access_key: 'x', secret_key: 'y', path_style: true, interval_minutes: 0 })
  for (const k of Object.keys(s.modules)) s.modules[k] = true
  await d.api('PUT', '/api/sync/settings', s)
  await d.api('POST', '/api/sync/init-passphrase', { passphrase: 'e2e-passphrase-123' })
}
const syncPlugins = async (d) => (await d.api('POST', '/api/sync/run', { modules: ['plugins'] })).json?.modules?.plugins

// ------------------------------------------------------------------ Chrome over CDP
async function startChrome() {
  const port = await freePort()
  const p = spawn(CHROME, ['--headless=new', `--remote-debugging-port=${port}`, `--user-data-dir=${join(work, 'chrome')}`, '--window-size=1440,900', '--no-first-run', '--no-default-browser-check', 'about:blank'], { stdio: 'ignore' })
  children.push(p)
  let ver
  for (let i = 0; i < 100 && !ver; i++) {
    try {
      ver = await (await fetch(`http://127.0.0.1:${port}/json/version`)).json()
    } catch {
      await sleep(100)
    }
  }
  const ws = new WebSocket(ver.webSocketDebuggerUrl)
  await new Promise((r) => (ws.onopen = r))
  let id = 0
  const pending = new Map()
  const errors = []
  ws.onmessage = (e) => {
    const m = JSON.parse(e.data)
    if (m.id && pending.has(m.id)) {
      pending.get(m.id)(m)
      pending.delete(m.id)
    }
    if (m.method === 'Runtime.exceptionThrown') errors.push(m.params.exceptionDetails.exception?.description || m.params.exceptionDetails.text)
    if (m.method === 'Runtime.consoleAPICalled' && m.params.type === 'error') errors.push(m.params.args.map((a) => a.value ?? a.description).join(' '))
  }
  const send = (method, params = {}, sessionId) =>
    new Promise((r, rej) => {
      const i = ++id
      const t = setTimeout(() => rej(new Error(`CDP timeout: ${method}`)), 30000)
      pending.set(i, (m) => (clearTimeout(t), r(m)))
      ws.send(JSON.stringify({ id: i, method, params, sessionId }))
    })
  async function tab(url, { width = 1440, height = 900, wait = 3500, before } = {}) {
    const { result } = await send('Target.createTarget', { url: 'about:blank' })
    const { result: a } = await send('Target.attachToTarget', { targetId: result.targetId, flatten: true })
    const sid = a.sessionId
    await send('Runtime.enable', {}, sid)
    await send('Page.enable', {}, sid)
    await send('Emulation.setDeviceMetricsOverride', { width, height, deviceScaleFactor: 1, mobile: false }, sid)
    if (before) await send('Page.addScriptToEvaluateOnNewDocument', { source: before }, sid)
    await send('Page.navigate', { url }, sid)
    await sleep(wait)
    const t = {
      eval: async (expr) => {
        const r = await send('Runtime.evaluate', { expression: expr, awaitPromise: true, returnByValue: true }, sid)
        if (r.result?.exceptionDetails) return { __error: r.result.exceptionDetails.exception?.description || r.result.exceptionDetails.text }
        return r.result?.result?.value
      },
      type: async (text) => (await send('Input.insertText', { text }, sid), sleep(500)),
      key: async (key, ms = 500) => {
        for (const type of ['keyDown', 'keyUp']) await send('Input.dispatchKeyEvent', { type, key, code: key, windowsVirtualKeyCode: key === 'Enter' ? 13 : 0 }, sid)
        await sleep(ms)
      },
      // Modifier bits: 2 = Ctrl, 4 = Meta.
      combo: async (key, modifiers, ms = 600) => {
        for (const type of ['keyDown', 'keyUp']) await send('Input.dispatchKeyEvent', { type, key, code: `Key${key.toUpperCase()}`, modifiers, windowsVirtualKeyCode: key.toUpperCase().charCodeAt(0) }, sid)
        await sleep(ms)
      },
      drag: async (x, y, dx) => {
        await send('Input.dispatchMouseEvent', { type: 'mouseMoved', x, y }, sid)
        await send('Input.dispatchMouseEvent', { type: 'mousePressed', x, y, button: 'left', buttons: 1, clickCount: 1 }, sid)
        for (let i = 1; i <= 10; i++) await send('Input.dispatchMouseEvent', { type: 'mouseMoved', x: x + (dx * i) / 10, y, button: 'left', buttons: 1 }, sid)
        await send('Input.dispatchMouseEvent', { type: 'mouseReleased', x: x + dx, y, button: 'left', buttons: 0, clickCount: 1 }, sid)
        await sleep(500)
      },
      close: () => send('Target.closeTarget', { targetId: result.targetId }),
    }
    return t
  }
  return { tab, errors, close: () => ws.close() }
}

// Page helpers evaluated inside the browser.
const SHADOW_TEXT = `[...document.querySelectorAll('[data-plugin-host]')].map(h=>h.shadowRoot?.textContent||'').join('|')`
const DOCK = `document.querySelector('aside[aria-label=插件侧边面板]')`
const DOCK_ROOT = `${DOCK}.querySelector('[data-plugin-host]').shadowRoot.querySelector('.db-root')`
const DOCK_W = `parseInt(getComputedStyle(document.documentElement).getPropertyValue('--right-dock-w'))`
const SESSIONS = `(${SHADOW_TEXT}).match(/(\\d+)累计番茄/)?.[1]`
const dockPref = (mode, width) => `localStorage.setItem('dashbord_right_dock', JSON.stringify({mode:'${mode}',active:'${PLUGIN}',widths:{'${PLUGIN}':${width}}}))`
const decodeSnap = (s) => JSON.parse(Buffer.from(s.replace(/-/g, '+').replace(/_/g, '/'), 'base64').toString('utf8'))

// ------------------------------------------------------------------ the run
async function main() {
  const s3port = await freePort()
  const s3 = await startS3(s3port)
  const A = await startDashbord('A')
  const B = await startDashbord('B')
  const chrome = await startChrome()
  try {
    // §3.1 local zip install on both devices; §5.1 list
    check('§3.1', 'zip install on device A', (await installZip(A)) === 200)
    check('§3.1', 'zip install on device B', (await installZip(B)) === 200)
    const listed = (await A.api('GET', '/api/plugins')).json.plugins.find((p) => p.id === PLUGIN)
    check('§4.1', 'install_state ready, enabled', listed?.install_state === 'ready' && listed?.enabled === true, listed?.install_state)

    // §3.3 static hosting requires auth headers and sends nosniff
    const asset = await fetch(`${A.base}/plugins/${PLUGIN}/${listed.version}/index.js`)
    check('§3.3', 'plugin asset served with nosniff', asset.ok && asset.headers.get('x-content-type-options') === 'nosniff', asset.status)

    // §6.4 cold deep link + rail + setPageNav; §6.3 Shadow DOM
    const p1 = await chrome.tab(`${A.base}/#${PLUGIN}/stats`)
    check('§6.4', 'cold deep link #pomodoro-player/stats stays on the plugin page', await p1.eval(`location.hash==='#${PLUGIN}/stats' && /累计番茄/.test(${SHADOW_TEXT})`), await p1.eval('location.hash'))
    check('§6.4', 'setPageNav entries in the secondary sidebar', await p1.eval(`['专注','统计'].every(t=>document.body.innerText.includes(t))`))
    check('§6.3', 'page mounted in an open ShadowRoot with host tokens', await p1.eval(`(()=>{const h=document.querySelector('[data-plugin-host]'); const r=h.shadowRoot.querySelector('.db-root'); return !!r && getComputedStyle(r).getPropertyValue('--color-primary').trim()!==''})()`))

    // §6.4 keep-alive across module switch
    await p1.eval(`document.querySelector('[data-plugin-host]').shadowRoot.querySelector('.db-root').dataset.e2e='kept'`)
    await p1.eval(`location.hash='#notes'`)
    await sleep(1200)
    await p1.eval(`location.hash='#${PLUGIN}/stats'`)
    await sleep(1200)
    check('§6.4', 'plugin page kept alive across a module switch', (await p1.eval(`[...document.querySelectorAll('[data-plugin-host]')].some(h=>h.shadowRoot?.querySelector('.db-root')?.dataset.e2e==='kept')`)) === true)

    // §6.2 storage.onChange: another writer changes KV, the open page refreshes without reload
    const before = await p1.eval(SESSIONS)
    await A.api('PUT', `/api/plugin-host/v1/${PLUGIN}/kv/log`, { value: [{ at: Date.now() - 3600e3, minutes: 25 }] })
    await sleep(1500)
    check('§6.2', 'storage.onChange refreshes an open page (0 → 1)', before === '0' && (await p1.eval(SESSIONS)) === '1', [before, await p1.eval(SESSIONS)])

    // §6.4 ⌘K: plugin commands and the open-page entry, run from the palette
    const palette = async (t, query) => {
      await t.combo('k', 2)
      await t.eval(`(()=>{const i=document.querySelector('[aria-label=快捷搜索与跳转] input'); i.focus(); return !!i})()`)
      await t.type(query)
      await sleep(600)
      return t.eval(`[...document.querySelectorAll('[aria-label=快捷搜索与跳转] [role=option]')].map(o=>o.textContent)`)
    }
    await p1.eval(`location.hash='#${PLUGIN}/focus'`)
    await sleep(1000)
    // §6.4 the page is alive on "stats"; a later URL tab must switch it through setPageNav.onSelect
    check('§6.4', 'URL tab change switches a live plugin page (stats → focus)', /pp-clock/.test(await p1.eval(`[...document.querySelectorAll('[data-plugin-host]')].map(h=>h.shadowRoot?.innerHTML||'').join('')`)) && (await p1.eval('location.hash')) === `#${PLUGIN}/focus`)
    const opts = await palette(p1, '番茄钟')
    check('§6.4', '⌘K lists the plugin commands', Array.isArray(opts) && opts.some((o) => o.includes('番茄钟：开始 / 暂停')) && opts.some((o) => o.includes('番茄钟：重置')), opts)
    const timerState = () => p1.eval(`[...document.querySelectorAll('[data-plugin-host]')].map(h=>h.shadowRoot?.querySelector('.pp-mode')?.textContent).filter(Boolean).join('|')`)
    const stateBefore = await timerState()
    await p1.eval(`[...document.querySelectorAll('[aria-label=快捷搜索与跳转] [role=option]')].find(o=>o.textContent.includes('番茄钟：开始 / 暂停')).click()`)
    await sleep(1500)
    const stateAfter = await timerState()
    check('§6.4', '⌘K command runs inside the plugin (timer starts)', stateBefore.includes('已暂停') && !!stateAfter && !stateAfter.includes('已暂停'), { stateBefore, stateAfter })
    await palette(p1, '番茄钟：重置')
    await p1.eval(`[...document.querySelectorAll('[aria-label=快捷搜索与跳转] [role=option]')].find(o=>o.textContent.includes('番茄钟：重置')).click()`)
    await sleep(800)
    // Plugin pages are listed in the palette as 菜单栏 entries (like built-in modules), since 027c32d.
    await p1.eval(`location.hash='#home'`)
    await sleep(800)
    const pageOpts = await palette(p1, '番茄钟与白噪音')
    const opened = await p1.eval(`(()=>{const o=[...document.querySelectorAll('[aria-label=快捷搜索与跳转] [role=option]')].find(o=>o.textContent.includes('专注') && o.textContent.includes('番茄钟与白噪音')); if(!o) return false; o.click(); return true})()`)
    await sleep(1000)
    const shown = await p1.eval(`[...document.querySelectorAll('[data-plugin-host]')].some(h=>h.checkVisibility() && /pp-clock|累计番茄/.test(h.shadowRoot?.innerHTML||''))`)
    check('§6.4', '⌘K offers the plugin page and opens it', opened === true && shown === true, { pageOpts, opened, shown })
    // The shell switches modules without touching the URL: the page claims it (kernel v0.3.1), with
    // its live sub-view, so a reload comes back here instead of "#home".
    const claimed = await p1.eval('location.hash')
    check('§6.4', 'opening a plugin page from ⌘K writes its URL (keeps the live tab)', claimed === `#${PLUGIN}/focus`, claimed)
    await p1.key('Escape', 400)

    // §2.2 settings_schema form + §6.2 registerSettings + §3.3 allow_local_network, via 扩展中心
    await palette(p1, '管理前端插件')
    await p1.eval(`[...document.querySelectorAll('[aria-label=快捷搜索与跳转] [role=option]')].find(o=>o.textContent.includes('管理前端插件')).click()`)
    await sleep(1500)
    const clickText = (text, scope = 'document') => p1.eval(`(()=>{const el=[...${scope}.querySelectorAll('button,a,[role=tab],[role=button],li,div')].reverse().find(e=>e.textContent.trim()===${JSON.stringify(text)} || (e.tagName!=='DIV' && e.textContent.includes(${JSON.stringify(text)}))); if(!el) return false; el.click(); return true})()`)
    check('§6.4', 'extension center opens on 前端插件 and lists the plugin', (await clickText('番茄专注')) === true)
    await sleep(1000)
    await clickText('设置')
    await sleep(1200)
    const form = await p1.eval(`(()=>{const lab=[...document.querySelectorAll('label,div')].find(e=>e.children.length<6 && e.textContent.includes('专注时长（分钟）') && e.querySelector('input')); const i=lab?.querySelector('input'); return i ? {type:i.type, value:i.value} : null})()`)
    check('§2.2', 'settings_schema renders a number field with its default', form?.type === 'number' && form?.value === '25', form)
    await p1.eval(`(()=>{const lab=[...document.querySelectorAll('label,div')].find(e=>e.children.length<6 && e.textContent.includes('专注时长（分钟）') && e.querySelector('input')); const i=lab.querySelector('input'); const set=Object.getOwnPropertyDescriptor(HTMLInputElement.prototype,'value').set; set.call(i,'30'); i.dispatchEvent(new Event('input',{bubbles:true}))})()`)
    await clickText('保存设置')
    await sleep(1000)
    const savedSettings = (await A.api('GET', `/api/plugins/${PLUGIN}/settings`)).json.values
    check('§2.2', 'saving the form persists the value', savedSettings?.focus_minutes === 30, savedSettings)
    const customText = `[...document.querySelectorAll('[aria-label="番茄专注 设置"] [data-plugin-host]')].map(h=>h.shadowRoot?.textContent||'').join('')`
    check('§6.2', 'registerSettings section renders in the extension center', /已记录\s*1\s*个番茄/.test(await p1.eval(customText)), await p1.eval(customText))
    await p1.eval(`document.querySelector('[aria-label="番茄专注 设置"] [data-plugin-host]').shadowRoot.querySelector('[data-act=clear-log]').click()`)
    await sleep(1200)
    const logAfter = (await A.api('GET', `/api/plugin-host/v1/${PLUGIN}/kv/log`)).json
    check('§6.2', 'custom settings button acts through ctx.storage', Array.isArray(logAfter?.value) && logAfter.value.length === 0 && /已记录\s*0\s*个番茄/.test(await p1.eval(customText)), logAfter)
    await p1.key('Escape', 600)
    const fx = join(work, 'fixture-net')
    mkdirSync(fx, { recursive: true })
    writeFileSync(join(fx, 'manifest.json'), JSON.stringify({ manifest_version: 1, id: 'e2e-net', name: 'E2E 网络', version: '0.1.0', entry: 'index.js', permissions: [], host_permissions: ['https://api.example.com/*'], contributes: {} }))
    writeFileSync(join(fx, 'index.js'), 'export function activate() {}\n')
    const linked = await A.api('POST', '/api/plugins/dev/link', { path: fx })
    check('§3.1', 'dev directory link registers a plugin', linked.status === 200 && linked.json?.source === 'dev', linked.status)
    await sleep(800)
    await palette(p1, '管理前端插件')
    await p1.eval(`[...document.querySelectorAll('[aria-label=快捷搜索与跳转] [role=option]')].find(o=>o.textContent.includes('管理前端插件')).click()`)
    await sleep(1500)
    await clickText('E2E 网络')
    await sleep(1000)
    await clickText('权限')
    await sleep(1000)
    const lan = `document.querySelector('[role=switch][aria-label=允许访问本机与局域网地址]')`
    const lanBefore = await p1.eval(`${lan}?.getAttribute('aria-checked')`)
    await p1.eval(`${lan}.click()`)
    await sleep(1000)
    const lanOn = (await A.api('GET', '/api/plugins')).json.plugins.find((p) => p.id === 'e2e-net').allow_local_network
    await p1.eval(`${lan}.click()`)
    await sleep(1000)
    const lanOff = (await A.api('GET', '/api/plugins')).json.plugins.find((p) => p.id === 'e2e-net').allow_local_network
    check('§3.3', 'allow_local_network switch grants and revokes', lanBefore === 'false' && lanOn === true && lanOff === false, { lanBefore, lanOn, lanOff })
    await p1.key('Escape', 600)

    // §5.1/§2.2 safe mode
    const safe = await chrome.tab(`${A.base}/?safe_mode=1#${PLUGIN}`)
    check('§1.1', '?safe_mode=1 loads no plugin code', (await safe.eval(`performance.getEntriesByType('resource').some(e=>e.name.includes('/plugins/${PLUGIN}/'))`)) === false)
    await safe.close()

    // §6.5 right dock: open, live data on drag / collapse, no remount
    await p1.eval(`location.hash='#home'`)
    await sleep(800)
    await p1.eval(`${DOCK}.querySelector('button[aria-label=专注]').click()`)
    await sleep(800)
    const w0 = await p1.eval(DOCK_W)
    await p1.eval(`window.__dockNode=${DOCK_ROOT}`)
    // Read the handle position before every drag: it moves with the panel edge.
    const handle = () => p1.eval(`(()=>{const r=document.querySelector('[aria-label=调整面板宽度]').getBoundingClientRect(); return [r.x+r.width/2, r.y+200]})()`)
    let sep = await handle()
    await p1.drag(sep[0], sep[1], -100)
    const w1 = await p1.eval(DOCK_W)
    const savedW = await p1.eval(`JSON.parse(localStorage.getItem('dashbord_right_dock')).widths['${PLUGIN}']`)
    // Pointer moves are sampled, so allow a few pixels of slack on the drag distance.
    check('§6.5', 'drag widens the dock and the saved width matches', w1 - w0 >= 80 && w1 - w0 <= 100 && savedW === w1 - 44, { w0, w1, savedW })
    sep = await handle()
    await p1.drag(sep[0], sep[1], 400)
    check('§6.5', 'dock width clamps at 260px (+44 strip)', (await p1.eval(DOCK_W)) === 304, await p1.eval(DOCK_W))
    await p1.eval(`document.querySelector('[aria-label=收起面板]').click()`)
    await sleep(500)
    check('§6.2', 'collapse: collapsed=true live, same mount, --right-dock-w 44', same(await p1.eval(`[${DOCK_ROOT}===window.__dockNode, ${DOCK_ROOT}.dataset.collapsed, ${DOCK_W}]`), [true, 'true', 44]), await p1.eval(`[${DOCK_ROOT}===window.__dockNode, ${DOCK_ROOT}.dataset.collapsed, ${DOCK_W}]`))
    await p1.eval(`${DOCK}.querySelector('button[aria-label=专注]').click()`)
    await sleep(500)
    check('§6.2', 'reopen: collapsed=false, same mount', same(await p1.eval(`[${DOCK_ROOT}===window.__dockNode, ${DOCK_ROOT}.dataset.collapsed]`), [true, 'false']))

    // §6.5 width sweep with an explicit preference (open, 320px), read back from localStorage
    for (const width of [600, 768, 900, 1023, 1024, 1025, 1280, 1440, 1920]) {
      const t = await chrome.tab(`${A.base}/#home`, { width, before: dockPref('open', 320), wait: 3000 })
      const got = await t.eval(`(()=>{const a=${DOCK}; const m=document.querySelector('main').getBoundingClientRect(); return {overlay:a.className.includes('z-[45]'), dw:${DOCK_W}, saved:JSON.parse(localStorage.getItem('dashbord_right_dock')).widths['${PLUGIN}'], panel:Math.round(a.getBoundingClientRect().right)<=innerWidth, main:m.right<=innerWidth-${DOCK_W}+1}})()`)
      // < 768px is the phone layout: the open dock is an overlay and reserves no width at all.
      const narrow = width < 1024
      const phone = width < 768
      const dw = phone ? 0 : narrow ? 44 : 364
      check('§6.5', `${width}px: ${phone ? 'phone overlay, occupies 0px' : narrow ? 'overlay drawer, occupies 44px' : 'inline, occupies 320+44px'}`, got.overlay === narrow && got.dw === dw && got.saved === 320 && got.panel && got.main, got)
      await t.close()
    }

    // §6.6 notes: slash insert a block, snapshot refreshed before publish, safe static rendering
    const note = (await A.api('POST', '/api/notes', { title: 'e2e 笔记' })).json
    await A.api('PUT', `/api/notes/${note.id}`, { content: '第一行\n' })
    const n = await chrome.tab(`${A.base}/#notes/${note.id}`, { wait: 5000 })
    await n.eval(`(()=>{const pm=document.querySelector('.ProseMirror'); pm.focus(); const r=document.createRange(); r.selectNodeContents(pm); r.collapse(false); getSelection().removeAllRanges(); getSelection().addRange(r)})()`)
    await n.key('Enter')
    await n.type('/')
    await n.type('专注记录')
    await sleep(500)
    await n.key('Enter', 1200)
    await n.key('Enter', 1500)
    check('§6.6', 'slash menu inserts a plugin block', (await n.eval(`document.querySelectorAll('.note-plugin-block').length`)) === 1)
    await sleep(3000)
    const saved = (await A.api('GET', `/api/notes/${note.id}`)).json.content
    const m1 = saved.match(/data-snapshot="([A-Za-z0-9_-]+)"/)
    check('§6.6', 'saved as single-line block with base64url snapshot ≤ 16 KB', !!m1 && m1[1].length <= 16384 && /<div data-plugin-block="pomodoro-player:session" data-ref="\d{4}-\d{2}-\d{2}" data-snapshot=/.test(saved), saved)
    const t0 = m1 ? decodeSnap(m1[1]).card?.updatedAt : ''
    const host = (await A.api('POST', '/api/hosts', { name: 'unreachable', host: '127.0.0.1', port: 1, username: 'nobody', auth_type: 'password', password: 'x' })).json
    await A.api('POST', `/api/notes/${note.id}/targets`, { host_id: host.id, remote_path: '/tmp/e2e.html', format: 'html' })
    await sleep(1100) // updatedAt has second resolution
    await n.eval(`(async()=>{[...document.querySelectorAll('button')].find(b=>b.textContent.trim()==='发布').click(); await new Promise(r=>setTimeout(r,1500)); document.querySelectorAll('input[type=checkbox]').forEach(c=>{if(!c.checked)c.click()}); await new Promise(r=>setTimeout(r,300)); const b=[...document.querySelectorAll('button.ui-btn-primary')].filter(b=>b.textContent.includes('发布')); b[b.length-1].click(); await new Promise(r=>setTimeout(r,5000))})()`)
    const m2 = (await A.api('GET', `/api/notes/${note.id}`)).json.content.match(/data-snapshot="([A-Za-z0-9_-]+)"/)
    const t1 = m2 ? decodeSnap(m2[1]).card?.updatedAt : ''
    check('§6.6', 'clicking 发布 refreshes the snapshot first', !!t0 && !!t1 && t0 !== t1, { t0, t1 })
    const html = (await A.api('GET', `/api/notes/${note.id}/render`)).text
    check('§6.6', 'published HTML: .note-plugin-card + server SVG, no data-snapshot', html.includes('note-plugin-card') && html.includes('<polyline') && !html.includes('data-snapshot'))

    // §7 / §8 two devices through S3: data, permissions, enable state, local_only, convergence
    await configureSync(A, s3port)
    await configureSync(B, s3port)
    await A.api('PUT', `/api/plugin-host/v1/${PLUGIN}/kv/volume`, { value: 0.3, local_only: true })
    await syncPlugins(A)
    await syncPlugins(B)
    await syncPlugins(A)
    const b1 = await chrome.tab(`${B.base}/#${PLUGIN}/stats`)
    const bBefore = await b1.eval(SESSIONS)
    await A.api('PUT', `/api/plugin-host/v1/${PLUGIN}/kv/log`, { value: [1, 2, 3].map((i) => ({ at: Date.now() - i * 3600e3, minutes: 25 })) })
    await A.api('PUT', `/api/plugins/${PLUGIN}/permissions`, { granted_perms: ['storage', 'notify', 'schedule:write'] })
    await syncPlugins(A)
    await syncPlugins(B)
    await sleep(2500)
    check('§7.1-7', 'device B open page updates live from sync (storage.onChange source=sync)', (await b1.eval(SESSIONS)) === '3', [bBefore, await b1.eval(SESSIONS)])
    const bPlugin = (await B.api('GET', '/api/plugins')).json.plugins.find((p) => p.id === PLUGIN)
    check('§7', 'revoked permission reaches device B', same([...bPlugin.granted_perms].sort(), ['notify', 'schedule:write', 'storage']), bPlugin.granted_perms)
    const bKeys = (await B.api('GET', `/api/plugin-host/v1/${PLUGIN}/kv`)).json.items.map((i) => i.key)
    check('§7', 'local_only KV stays on device A', !bKeys.includes('volume') && bKeys.includes('log'), bKeys)
    const a1 = await chrome.tab(`${A.base}/#${PLUGIN}/focus`)
    await B.api('POST', `/api/plugins/${PLUGIN}/toggle`, { enabled: false })
    await syncPlugins(B)
    await syncPlugins(A)
    await sleep(2500)
    check('§7', 'disable on B unmounts the open page on A', (await a1.eval(`/白噪音/.test(${SHADOW_TEXT})`)) === false)
    const ca = await syncPlugins(A)
    const cb = await syncPlugins(B)
    check('§7.1-2', 'second sync moves nothing (0 pushed / 0 pulled)', [ca, cb].every((r) => r && r.pushed === 0 && r.pulled === 0), [ca, cb])

    check('all', 'no console errors or uncaught exceptions', chrome.errors.length === 0, chrome.errors)
  } finally {
    chrome.close()
    s3.close()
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
