/** 浏览器验收共用独立工作台与无头浏览器。通过 Node.js 22 的原生网络接口和 Chrome 调试协议驱动真实页面。 */

import { spawn } from 'node:child_process'
import { createServer as netServer } from 'node:net'
import { join } from 'node:path'

/** 接收 ms（等待毫秒数），返回到期后完成的承诺，无业务返回值，定时器创建失败时拒绝。 */
export const sleep = (ms) => new Promise((r) => setTimeout(r, ms))

/** 无参数，返回本机临时监听端口号。释放后端口可能被并发进程占用，启动方仍需确认进程存活。 */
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
  /** 接收 method（方法）、path（相对路径）、body（可选请求体）和 headers（可选头），返回状态与正文，网络错误直接抛出。 */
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

/** 接收 chrome（可执行文件）、work（临时目录）、children（子进程集合）和 extraArgs（附加参数）。
 * 返回浏览器标签与调试接口，启动失败或连接异常时抛错，由调用方回收本轮进程。 */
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
  /** 接收 e（调试协议消息），按请求编号交付响应并收集页面错误，无返回值。非法消息使本轮失败。 */
  ws.onmessage = (e) => {
    const m = JSON.parse(e.data)
    if (m.id && pending.has(m.id)) {
      pending.get(m.id)(m)
      pending.delete(m.id)
    }
    if (m.method === 'Runtime.exceptionThrown') errors.push(m.params.exceptionDetails.exception?.description || m.params.exceptionDetails.text)
    if (m.method === 'Runtime.consoleAPICalled' && m.params.type === 'error') errors.push(m.params.args.map((a) => a.value ?? a.description).join(' '))
  }
  /** 接收 method（协议方法）、params（参数对象）和 sessionId（可选标签会话），返回响应，三十秒未应答则拒绝。 */
  const send = (method, params = {}, sessionId) =>
    new Promise((r, rej) => {
      const i = ++id
      const t = setTimeout(() => rej(new Error(`CDP timeout: ${method}`)), 30000)
      pending.set(i, (m) => (clearTimeout(t), r(m)))
      ws.send(JSON.stringify({ id: i, method, params, sessionId }))
    })
  /** 接收 url（临时宿主地址）和视口、等待时长、预载脚本、独立存储和触控模拟选项，返回标签操作对象。
   * 独立上下文用来隔离失败草稿与浏览器缓存。创建失败时拒绝回落到共享身份，协议错误向调用方抛出。 */
  async function tab(url, { width = 1440, height = 900, wait = 3500, before, isolated = false, touch = false } = {}) {
    const browserContextId = isolated
      ? (await send('Target.createBrowserContext', { disposeOnDetach: true })).result?.browserContextId
      : undefined
    if (isolated && !browserContextId) throw new Error('无法隔离浏览器存储')
    const { result } = await send('Target.createTarget', { url: 'about:blank', browserContextId })
    const { result: a } = await send('Target.attachToTarget', { targetId: result.targetId, flatten: true })
    const sid = a.sessionId
    await send('Runtime.enable', {}, sid)
    await send('Page.enable', {}, sid)
    const metrics = await send('Emulation.setDeviceMetricsOverride', { width, height, deviceScaleFactor: 1, mobile: touch }, sid)
    if (metrics.error) throw new Error('无法设置测试视口')
    if (touch) {
      const response = await send('Emulation.setTouchEmulationEnabled', { enabled: true, maxTouchPoints: 1 }, sid)
      if (response.error) throw new Error('无法开启单点触控')
    }
    if (before) await send('Page.addScriptToEvaluateOnNewDocument', { source: before }, sid)
    await send('Page.navigate', { url }, sid)
    await sleep(wait)
    const t = {
      /** 无参数，返回本轮浏览器工作目录下的下载目录路径。调用者负责创建和回收目录。
       * 只在显式请求下载的用例中放行。调试协议不支持时立即失败，避免写入用户的默认下载目录。 */
      async allowDownloads() {
        const downloadPath = join(work, 'downloads')
        const reply = await send('Browser.setDownloadBehavior', { behavior: 'allow', downloadPath, browserContextId })
        if (reply.error) throw new Error('无法指定临时下载目录')
        return downloadPath
      },
      /** 接收 selector（文件输入框选择器）和 name（临时工作目录内的样本文件名），返回选择完成信号。
       * 由浏览器读取本机样本，拒绝外部路径、多个目标或缺失的输入框。页面仍须独立处理文件读取错误。 */
      async selectSample(selector, name) {
        if (!/^[a-zA-Z0-9_-]+\.[a-zA-Z0-9]+$/.test(name)) throw new Error('样本文件名不合法')
        const doc = await send('DOM.getDocument', {}, sid)
        const root = doc.result?.root.nodeId
        if (!root) throw new Error('无法定位测试文档')
        const nodes = await send('DOM.querySelectorAll', { nodeId: root, selector }, sid)
        const ids = nodes.result?.nodeIds
        if (ids?.length !== 1) throw new Error('请定位唯一的文件输入框')
        const reply = await send('DOM.setFileInputFiles', { nodeId: ids[0], files: [join(work, name)] }, sid)
        if (reply.error) throw new Error('浏览器未能选择样本文件')
      },
      /** 接收 expression（触发动作的脚本）、message（完整确认文案）和 accept（是否确认），返回完成信号。
       * 原生确认会阻塞页面脚本，须先监听当前标签再触发。其他类型、错误文案或重复弹窗一律取消并判失败。 */
      async confirmAction(expression, message, accept) {
        const replies = []
        /** 接收 event（协议消息），只应答本标签的弹窗，无返回值。保存异步回执以便和触发动作一起核对。 */
        function handle(event) {
          const packet = JSON.parse(event.data)
          if (packet.sessionId !== sid || packet.method !== 'Page.javascriptDialogOpening') return
          const expected = !replies.length && packet.params.type === 'confirm' && packet.params.message === message
          replies.push(send('Page.handleJavaScriptDialog', { accept: expected && accept === true }, sid)
            .then(reply => expected && !reply.error, () => false))
        }
        ws.addEventListener('message', handle)
        try {
          const result = await t.eval(expression)
          if (result?.__error || replies.length !== 1 || !await replies[0]) throw new Error('未按预期处理确认框')
        } finally {
          ws.removeEventListener('message', handle)
        }
      },
      /** 接收 x、y（视口内的像素坐标），返回轻触完成信号，未启用触控或协议失败时抛错。
       * 真实命中由浏览器决定，不能直接调用元素的点击回调绕开遮挡或禁用状态。 */
      async tap(x, y) {
        if (!touch) throw new Error('当前标签未启用触控')
        const start = await send('Input.dispatchTouchEvent', { type: 'touchStart', touchPoints: [{ x, y }] }, sid)
        if (start.error) throw new Error('浏览器拒绝触控按下')
        const end = await send('Input.dispatchTouchEvent', { type: 'touchEnd', touchPoints: [] }, sid)
        if (end.error) throw new Error('浏览器拒绝触控抬起')
      },
      /** 切换当前标签的网络状态。offline 为布尔值，返回异步完成信号，协议错误使测试失败。 */
      async offline(offline) {
        await send('Network.enable', {}, sid)
        const response = await send('Network.emulateNetworkConditions', {
          offline, latency: 0, downloadThroughput: -1, uploadThroughput: -1,
        }, sid)
        if (response.error) throw new Error(response.error.message)
      },
      /** 接收 expr（页面表达式），返回序列化结果或异常信息，协议超时抛错。 */
      eval: async (expr) => {
        const r = await send('Runtime.evaluate', { expression: expr, awaitPromise: true, returnByValue: true }, sid)
        if (r.result?.exceptionDetails) return { __error: r.result.exceptionDetails.exception?.description || r.result.exceptionDetails.text }
        return r.result?.result?.value
      },
      /** 接收 expr（表达式）和 ms（等待毫秒数），返回首个有效值或最后一次结果，协议异常抛错。 */
      until: async (expr, ms = 5000) => {
        let v
        for (let waited = 0; waited <= ms; waited += 150) {
          v = await t.eval(expr)
          if (v && !v.__error) return v
          await sleep(150)
        }
        return v
      },
      /** 接收 ms（刷新后等待毫秒数），返回完成信号，协议超时抛错。 */
      reload: async (ms = 3500) => (await send('Page.reload', {}, sid), sleep(ms)),
      /** 接收 u（页面地址）和 ms（等待毫秒数），返回完成信号，协议超时抛错。 */
      navigate: async (u, ms = 3500) => (await send('Page.navigate', { url: u }, sid), sleep(ms)),
      /** 接收 text（输入文字），返回输入完成信号，协议超时抛错。 */
      type: async (text) => (await send('Input.insertText', { text }, sid), sleep(500)),
      /** 接收 key（键名）和 ms（等待毫秒数），返回按键完成信号，协议超时抛错。 */
      key: async (key, ms = 500) => {
        // 原生按钮依赖回车字符触发默认激活。仅发送键码会收到按下和抬起事件，却无法从焦点进入详情。
        for (const type of ['keyDown', 'keyUp']) {
          const reply = await send('Input.dispatchKeyEvent', {
            type, key, code: key, windowsVirtualKeyCode: key === 'Enter' ? 13 : key === 'Escape' ? 27 : 0,
            text: key === 'Enter' && type === 'keyDown' ? '\r' : undefined,
          }, sid)
          if (reply.error) throw new Error('浏览器未接受按键')
        }
        await sleep(ms)
      },
      /** 接收 key（键名）、modifiers（修饰键掩码，2 为 Ctrl，4 为 Meta）及 ms（等待毫秒数），返回完成信号，协议超时抛错。 */
      combo: async (key, modifiers, ms = 600) => {
        for (const type of ['keyDown', 'keyUp']) await send('Input.dispatchKeyEvent', { type, key, code: `Key${key.toUpperCase()}`, modifiers, windowsVirtualKeyCode: key.toUpperCase().charCodeAt(0) }, sid)
        await sleep(ms)
      },
      /** 接收 x、y（视口像素）及 ms（等待毫秒数），返回点击完成信号，协议超时抛错。 */
      click: async (x, y, ms = 400) => {
        await send('Input.dispatchMouseEvent', { type: 'mouseMoved', x, y }, sid)
        await send('Input.dispatchMouseEvent', { type: 'mousePressed', x, y, button: 'left', buttons: 1, clickCount: 1 }, sid)
        await send('Input.dispatchMouseEvent', { type: 'mouseReleased', x, y, button: 'left', buttons: 0, clickCount: 1 }, sid)
        await sleep(ms)
      },
      /** drag 接收视口内起止坐标（四个像素数值），异步派发浏览器真实拖动，无业务返回值。协议异常中止用例，始终释放主键。 */
      async drag(x, y, endX, endY) {
        await send('Input.dispatchMouseEvent', { type: 'mousePressed', x, y, button: 'left', buttons: 1, clickCount: 1 }, sid)
        try {
          await send('Input.dispatchMouseEvent', { type: 'mouseMoved', x: endX, y: endY, button: 'left', buttons: 1 }, sid)
        } finally {
          await send('Input.dispatchMouseEvent', { type: 'mouseReleased', x: endX, y: endY, button: 'left', buttons: 0, clickCount: 1 }, sid)
        }
      },
      /** 接收 start（起点像素坐标）与 end（终点像素坐标或拖起后异步定位函数），返回拖动完成信号。
       * 越过拖动阈值再定位，允许虚拟列表在按住期间滚动。协议或定位失败时在页面外释放，避免误放到旧位置。 */
      async dragCard(start, end) {
        /** 接收 type（鼠标事件类型）、point（视口坐标）和 buttons（按键掩码），无业务返回值，协议拒绝直接抛错。 */
        async function mouse(type, point, buttons) {
          const reply = await send('Input.dispatchMouseEvent', {
            type, ...point, button: 'left', buttons, clickCount: type === 'mouseMoved' ? 0 : 1,
          }, sid)
          if (reply.error) throw new Error('浏览器未接受拖动输入')
        }
        await mouse('mouseMoved', start, 0)
        await mouse('mousePressed', start, 1)
        let release = { x: -1, y: -1 }
        try {
          await mouse('mouseMoved', { x: start.x + 10, y: start.y }, 1)
          // 延迟定位依赖真实拖起事件。越过阈值后再移动一次，让浏览器先处理起点附近的悬停。
          if (typeof end === 'function') await mouse('mouseMoved', { x: start.x + 14, y: start.y }, 1)
          /** 接收 next（视口像素坐标对象），返回按住主键移动的完成信号，坐标无效或协议失败时抛错。
           * 让定位函数在松手前驱动原生边缘滚动。失败时仍由外层在页面外释放，避免提交旧的悬停位置。 */
          async function moveHeld(next) {
            if (!Number.isFinite(next?.x) || !Number.isFinite(next?.y)) throw new Error('拖动路径坐标不可用')
            await mouse('mouseMoved', { x: next.x, y: next.y }, 1)
          }
          const point = typeof end === 'function' ? await end(moveHeld) : end
          if (!Number.isFinite(point?.x) || !Number.isFinite(point?.y)) throw new Error('拖动落点不可用')
          await mouse('mouseMoved', { x: point.x, y: point.y - 1 }, 1)
          await mouse('mouseMoved', point, 1)
          release = point
        } finally {
          await mouse('mouseReleased', release, 0)
        }
      },
      /** 无参数，返回当前视口的 PNG 编码，截图或协议失败时抛错。 */
      shot: async () => (await send('Page.captureScreenshot', { format: 'png' }, sid)).result.data,
      /** 无参数，返回关闭回执。独立上下文必须连同其中的标签和存储一起释放，失败中止后续轮次。 */
      async close() {
        if (!browserContextId) return send('Target.closeTarget', { targetId: result.targetId })
        const reply = await send('Target.disposeBrowserContext', { browserContextId })
        if (reply.error) throw new Error('无法释放独立浏览器上下文')
        return reply
      },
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
