// Shared harness for the browser e2e scripts: fresh Dashbord instances on free ports and headless
// Chrome driven over CDP (Node >= 22 global fetch / WebSocket, no npm dependencies).

import { spawn } from 'node:child_process'
import { createServer as netServer } from 'node:net'
import { join } from 'node:path'

export const sleep = (ms) => new Promise((r) => setTimeout(r, ms))

export function freePort() {
  return new Promise((res) => {
    const s = netServer().listen(0, '127.0.0.1', () => {
      const { port } = s.address()
      s.close(() => res(port))
    })
  })
}

/**
 * 在测试目录 dir 启动 bin 指定的工作台，children 数组收集子进程，env 对象附加环境变量。
 * 可选 reusePort 为重启前使用的端口号，保证站点存储归属相同。返回地址和请求方法，启动异常时抛错。
 */
export async function startDashbord(bin, dir, children, env = {}, reusePort) {
  const port = reusePort ?? await freePort()
  const p = spawn(bin, [], {
    env: { ...process.env, DASHBORD_DATA_DIR: dir, DASHBORD_ADDR: `127.0.0.1:${port}`, DASHBORD_PROXYD_CONSOLE_ADDR: 'off', ...env },
    stdio: 'ignore',
  })
  children.push(p)
  const base = `http://127.0.0.1:${port}`
  // 重启复用同一地址时要确认新进程存活。启动失败或超过 15 秒后停止，不让后续写请求误发给别的服务。
  const deadline = Date.now() + 15000
  for (;;) {
    if (p.exitCode !== null || p.signalCode !== null) throw new Error('工作台在就绪前已退出')
    if (Date.now() >= deadline) throw new Error('工作台启动超时 ' + base)
    try {
      const response = await fetch(base + '/api/health', { signal: AbortSignal.timeout(1000) })
      await response.body?.cancel()
      if (response.ok && p.exitCode === null && p.signalCode === null) break
    } catch {
      // 首次迁移时服务暂未监听，短暂等待后继续检查。
    }
    await sleep(100)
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
  return { base, api }
}

export async function startChrome(chrome, work, children, extraArgs = []) {
  const port = await freePort()
  const p = spawn(
    chrome,
    ['--headless=new', `--remote-debugging-port=${port}`, `--user-data-dir=${join(work, 'chrome')}`, '--window-size=1440,900', '--no-first-run', '--no-default-browser-check', ...extraArgs, 'about:blank'],
    { stdio: 'ignore' },
  )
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
      /** 切换当前标签的网络状态。offline 为布尔值，返回异步完成信号，协议错误使测试失败。 */
      async offline(offline) {
        await send('Network.enable', {}, sid)
        const response = await send('Network.emulateNetworkConditions', {
          offline, latency: 0, downloadThroughput: -1, uploadThroughput: -1,
        }, sid)
        if (response.error) throw new Error(response.error.message)
      },
      eval: async (expr) => {
        const r = await send('Runtime.evaluate', { expression: expr, awaitPromise: true, returnByValue: true }, sid)
        if (r.result?.exceptionDetails) return { __error: r.result.exceptionDetails.exception?.description || r.result.exceptionDetails.text }
        return r.result?.result?.value
      },
      /** Polls `expr` until it is truthy (or the timeout passes) and returns its last value. */
      until: async (expr, ms = 5000) => {
        let v
        for (let waited = 0; waited <= ms; waited += 150) {
          v = await t.eval(expr)
          if (v && !v.__error) return v
          await sleep(150)
        }
        return v
      },
      reload: async (ms = 3500) => (await send('Page.reload', {}, sid), sleep(ms)),
      navigate: async (u, ms = 3500) => (await send('Page.navigate', { url: u }, sid), sleep(ms)),
      type: async (text) => (await send('Input.insertText', { text }, sid), sleep(500)),
      key: async (key, ms = 500) => {
        for (const type of ['keyDown', 'keyUp']) await send('Input.dispatchKeyEvent', { type, key, code: key, windowsVirtualKeyCode: key === 'Enter' ? 13 : key === 'Escape' ? 27 : 0 }, sid)
        await sleep(ms)
      },
      // Modifier bits: 2 = Ctrl, 4 = Meta.
      combo: async (key, modifiers, ms = 600) => {
        for (const type of ['keyDown', 'keyUp']) await send('Input.dispatchKeyEvent', { type, key, code: `Key${key.toUpperCase()}`, modifiers, windowsVirtualKeyCode: key.toUpperCase().charCodeAt(0) }, sid)
        await sleep(ms)
      },
      click: async (x, y, ms = 400) => {
        await send('Input.dispatchMouseEvent', { type: 'mouseMoved', x, y }, sid)
        await send('Input.dispatchMouseEvent', { type: 'mousePressed', x, y, button: 'left', buttons: 1, clickCount: 1 }, sid)
        await send('Input.dispatchMouseEvent', { type: 'mouseReleased', x, y, button: 'left', buttons: 0, clickCount: 1 }, sid)
        await sleep(ms)
      },
      /** PNG screenshot of the viewport, base64. */
      shot: async () => (await send('Page.captureScreenshot', { format: 'png' }, sid)).result.data,
      close: () => send('Target.closeTarget', { targetId: result.targetId }),
    }
    return t
  }
  /** 获取当前测试浏览器的调试目标。无参数，返回页面与扩展进程列表，协议失败时抛错。 */
  async function targets() {
    const response = await send('Target.getTargets')
    if (response.error) throw new Error(response.error.message)
    return response.result.targetInfos
  }
  return { tab, targets, errors, close: () => ws.close() }
}
