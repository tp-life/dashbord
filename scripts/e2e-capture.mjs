#!/usr/bin/env node
/** 在临时工作台及独立 Chromium 配置中验证 PWA 离线加载、重放及 MV3 扩展，不访问日常浏览器数据。 */
import assert from 'node:assert/strict'
import { once } from 'node:events'
import { mkdtempSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { sleep, startChrome, startDashbord } from './lib/e2e-harness.mjs'

const work = mkdtempSync(join(tmpdir(), 'dashbord-capture-'))
const children = []
const bin = resolve('bin/dashbord')
const dir = join(work, 'host')
const extension = resolve('extension')

/** 等待页面断言。tab 为测试标签，expr 为布尔表达式，返回异步完成信号，超时附带当前界面文字。 */
async function expectPage(tab, expr) {
  const result = await tab.until(expr, 8000)
  if (result !== true) assert.fail(expr + ' => ' + JSON.stringify(result) + ' ' + await tab.eval('document.body.innerText.slice(0,250)'))
}

/** 在宿主完全退出时重新打开捕手。browser 为调试连接，host 为临时工作台，返回异步完成信号，异常向上抛出。 */
async function capture(browser, host) {
  const url = host.base + '/?capture=1'
  const tab = await browser.tab(url, { width: 375, height: 680, wait: 300 })
  const ready = '!!document.querySelector("dialog[open] textarea")'
  await expectPage(tab, ready)
  await expectPage(tab, '!!navigator.serviceWorker.controller')
  await expectPage(tab, 'document.documentElement.scrollWidth <= innerWidth')
  // 禁用标签网络并真正停止后端，防止工作线程仍有网络或 HTTP 缓存命中而掩盖安装缺陷。
  const proc = children[0]
  const stopped = once(proc, 'exit')
  proc.kill('SIGTERM')
  await stopped
  await tab.offline(true)
  await tab.navigate('about:blank', 100)
  await tab.navigate(url + '&offline=1', 350)
  await tab.offline(true)
  await expectPage(tab, ready + ' && !navigator.onLine')
  await tab.eval('[...document.querySelectorAll("button")].find(b => b.textContent==="待办").click();document.querySelector("textarea").focus()')
  await tab.type('离线捕手回归')
  await tab.eval('[...document.querySelectorAll("button")].find(b => b.textContent==="保存").click()')
  await expectPage(tab, 'document.body.innerText.includes("重试 · 1")')
  await tab.reload(300)
  await tab.offline(true)
  await expectPage(tab, '!navigator.onLine')
  await expectPage(tab, 'document.body.innerText.includes("重试 · 1")')
  const restarted = await startDashbord(bin, dir, children, {}, Number(new URL(host.base).port))
  assert.equal((await restarted.api('GET', '/api/health')).status, 200)
  await tab.offline(false)
  await expectPage(tab, ready + ' && !document.body.innerText.includes("重试") && navigator.onLine')
  await tab.reload(350)
  await expectPage(tab, ready)
  const { json } = await restarted.api('GET', '/api/schedule/todos')
  assert.equal(json.todos.filter(t => t.title === '离线捕手回归').length, 1)
  await expectPage(tab, '(async()=>!(await caches.match("/api/schedule/todos")))()')
  await tab.close()
  console.log('通过  离线冷启动、刷新保留、联网单次写入及 API 缓存隔离')
}

/** 查找本次浏览器加载的 MV3 服务。browser 是调试连接，返回扩展根地址，启动超时则拒绝。 */
async function extensionURL(browser) {
  for (let i = 0; i < 60; i++) {
    const target = (await browser.targets()).find(t => /^chrome-extension:\/\/[a-p]{32}\/(background\.js|options\.html)$/.test(t.url))
    if (target) return new URL('/', target.url).href
    await sleep(100)
  }
  throw new Error('请使用支持 --load-extension 的 Chrome for Testing 或 Chromium')
}

/**
 * 使用临时令牌和真实扩展存储重放剪藏，不授予所有站点访问权限。
 * options 为扩展设置标签，host 为工作台实例。异步完成，预检失败、误报成功或跨连接重放时抛错。
 */
async function clips(options, host) {
  const result = await host.api('POST', '/api/api-tokens', { name: '测试剪藏', scopes: ['collect:write'] })
  assert.equal(result.status, 200)
  const cfg = { base: host.base, token: result.json.secret }
  assert.ok(cfg.token)
  await options.eval('chrome.storage.local.set(' + JSON.stringify(cfg) + ')')
  const save = `(async()=>{
    const lib=await import('./lib.js')
    try {
      const r=await lib.saveClip({kind:'text',url:'https://example.invalid/clip',content:'剪藏回归',note:'待发备注'})
      return r.queued ? '待发' : '已发送'
    } catch (e) { return e.message }
  })()`
  // 停用模块与重复链接都会返回 409，预检失败则表现为离线。这里必须观察到明确的模块提示。
  assert.equal(await options.eval(save), '请先在工作台启用「收藏」模块')
  assert.equal((await host.api('PUT', '/api/features/collect', { enabled: true })).status, 200)
  await options.offline(true)
  assert.equal(await options.eval(save), '待发')
  await expectPage(options, 'document.getElementById("pending-clips").innerText.includes("待发备注")')
  await options.offline(false)
  await options.eval('chrome.storage.local.set({token:"dbt_test_replaced"})')
  await expectPage(options, 'document.getElementById("pending-clips").children.length===0')
  assert.equal(await options.eval('import("./lib.js").then(lib=>lib.retryClips())'), 0)
  assert.equal((await host.api('GET', '/api/collect/items')).json.items.length, 0)
  await options.eval('chrome.storage.local.set(' + JSON.stringify(cfg) + ')')
  await expectPage(options, '!document.getElementById("retry-clips").disabled')
  await options.eval('document.getElementById("retry-clips").click()')
  await expectPage(options, 'document.getElementById("pending-clips").children.length===0')
  const { json } = await host.api('GET', '/api/collect/items')
  assert.equal(json.items.length, 1)
  assert.equal(json.items[0].note, '待发备注')
  await options.offline(true)
  assert.equal(await options.eval(save), '待发')
  await expectPage(options, '!!document.querySelector("#pending-clips button")')
  await options.eval('window.confirm=()=>false;document.querySelector("#pending-clips button").click()')
  assert.equal(await options.eval('document.getElementById("pending-clips").children.length'), 1)
  await options.eval('window.confirm=()=>true;document.querySelector("#pending-clips button").click()')
  await expectPage(options, 'document.getElementById("pending-clips").children.length===0')
  await options.offline(false)
  console.log('通过  扩展预检、模块停用、离线暂存、凭据隔离、补发及丢弃确认')
}

/**
 * 使用真实扩展侧栏页面，模拟当前网页和 AI 的响应，避免读取用户标签或产生推理费用。
 * browser 为浏览器连接，base 为扩展根地址。返回完成信号，草稿、附件或答案串页时抛出断言错误。
 */
async function sidePanel(browser, base) {
  const before = `
    // 仅在本测试页替换标签回调。侧栏脚本、渲染逻辑和本地存储继续使用扩展实现。
    window.fixture = { id: 12, url: 'https://example.invalid/a', title: '示例 A' }
    chrome.tabs.query = async () => [structuredClone(fixture)]
    chrome.scripting.executeScript = async () => [{ result: true }]
    chrome.tabs.sendMessage = async () => ({...fixture, content: fixture.title, site: '示例'})
    window.turn = url => {
      fixture.url = url
      document.getElementById('refresh').click()
    }
    window.sent = []
    window.fetch = async (path, init) => {
      if (path.endsWith('/token/self')) return Response.json({scopes:['ai:companion', 'collect:write']})
      if (path.endsWith('/ai/status')) return Response.json({configured:true})
      if (path.endsWith('/ai/chat')) {
        sent.push(JSON.parse(init.body))
        return new Response('data: {"delta":"仅在 A 页显示的回答"}\\n\\n')
      }
      return Response.json({items:[]})
    }
  `
  const tab = await browser.tab(base + 'sidepanel.html', { before, wait: 250, width: 380 })
  await expectPage(tab, 'document.getElementById("page-title").textContent === "示例 A"')
  await tab.eval('document.getElementById("q").value="问题 A";document.getElementById("ask").requestSubmit()')
  await expectPage(tab, 'document.getElementById("thread").innerText.includes("仅在 A 页显示的回答")')
  // 在当前页生成真实的小图片，经过原压缩逻辑。切页后不应在新页出现或随文本会话恢复。
  await tab.eval(`(async()=>{
    const canvas = new OffscreenCanvas(2,2)
    canvas.getContext('2d').fillRect(0,0,2,2)
    const image = await canvas.convertToBlob()
    const q = document.getElementById('q')
    q.value = '草稿 A'
    q.onpaste({preventDefault(){},clipboardData:{items:[{kind:'file',type:'image/png',getAsFile:()=>image}]}})
  })()`)
  await expectPage(tab, '!!document.querySelector("#attach img")')
  // 模拟 SPA 先变更 URL、浏览器尚未发出切页通知时按下发送键。
  await tab.eval('fixture.url="https://example.invalid/b"; document.getElementById("ask").requestSubmit()')
  await expectPage(tab, 'document.getElementById("toast").innerText.includes("页面已切换")')
  assert.equal(await tab.eval('sent.length'), 1)
  await expectPage(tab, '!document.querySelector("#attach img") && !document.querySelector("#thread .msg") && !document.getElementById("q").value')
  await tab.eval('turn("https://example.invalid/a")')
  await expectPage(tab, 'document.getElementById("q").value==="草稿 A" && document.getElementById("thread").innerText.includes("仅在 A 页显示的回答") && !document.querySelector("#attach img")')
  await tab.close()
  console.log('通过  侧栏草稿、图片和回答切页隔离及恢复（模拟网页与 AI 响应）')
}

/** 验证麦克风拒绝和转写成功两条路径。browser 为浏览器连接，host 为临时工作台。异步完成，草稿丢失或自动提交时报错。 */
async function dictation(browser, host) {
  const tab = await browser.tab(host.base + '/?capture=1', {
    width: 375, wait: 300,
    before: `
      // 在浏览器 API 边界模拟两种识别结果，不使用实际麦克风或联网转写。
      window.SpeechRecognition = class {
        start() { window.recognition = this }
        abort() { this.onend() }
      }
    `,
  })
  await expectPage(tab, '!!document.querySelector("dialog[open] textarea")')
  await tab.eval('document.querySelector("textarea").focus()')
  await tab.type('已有草稿')
  const speak = '[...document.querySelectorAll("button")].find(b=>b.textContent==="语音").click()'
  await tab.eval(speak)
  await tab.eval('window.previous=recognition; recognition.onerror()')
  await expectPage(tab, 'document.body.innerText.includes("麦克风权限") && document.querySelector("textarea").value==="已有草稿"')
  await tab.eval(speak)
  // 上一轮迟到的结束事件、识别结果不能终止新会话或改动输入。
  await tab.eval('previous.onend(); previous.onresult({results:[[{transcript:"过期结果"}]]})')
  await tab.eval('recognition.onresult({results:[[{transcript:"追加转写"}]]}); recognition.onend()')
  await expectPage(tab, 'document.querySelector("textarea").value==="已有草稿追加转写" && !document.body.innerText.includes("麦克风权限")')
  await tab.close()
  console.log('通过  麦克风拒绝保留草稿、转写成功等待确认（模拟语音 API）')
}

let browser
try {
  const host = await startDashbord(bin, dir, children)
  browser = await startChrome(process.env.CHROME || 'google-chrome-stable', work, children,
    ['--disable-extensions-except=' + extension, '--load-extension=' + extension, '--disable-background-networking'])
  const base = await extensionURL(browser)
  const options = await browser.tab(base + 'options.html', { wait: 300 })
  await expectPage(options, 'chrome.runtime.getManifest().name === "Dashbord"')
  console.log('通过  MV3 扩展加载')
  await clips(options, host)
  await sidePanel(browser, base)
  await dictation(browser, host)
  await capture(browser, host)
  // 令牌只用于临时实例，断言权限和返回格式，不向终端或截图输出明文。
  const mcp = await browser.tab(host.base + '/#settings/mcp', { wait: 600 })
  await expectPage(mcp, 'document.body.innerText.includes("生成只读令牌")')
  await mcp.eval('[...document.querySelectorAll("button")].find(b=>b.textContent.includes("生成只读令牌")).click()')
  assert.equal(await mcp.until('document.body.innerText.includes("已签发新 MCP 令牌") && /dbt_[a-zA-Z0-9_-]{20,}/.test(document.body.innerText)'), true)
  const entries = (await host.api('GET', '/api/api-tokens')).json.tokens
  assert.deepEqual(entries.find(t => t.name === 'MCP 只读令牌')?.scopes, ['mcp:read'])
  await mcp.close()
  console.log('通过  MCP 设置页签发只读令牌')
} finally {
  browser?.close()
  for (const proc of children) {
    if (proc.exitCode !== null || proc.signalCode !== null) continue
    const done = once(proc, 'exit')
    proc.kill('SIGTERM')
    await done
  }
  rmSync(work, { recursive: true, force: true })
}
