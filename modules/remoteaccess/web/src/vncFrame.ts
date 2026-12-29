/** VNC 首帧恢复只使用当前会话的画布和已认证通道，不保存或上传画面，也不向目标模拟输入。 */
type Frame = 'empty' | 'black' | 'visible' | 'unknown'

/**
 * 从 canvas（当前 noVNC 画布）缩小采样，返回是否为空、近黑或已有内容。
 * 浏览器禁止像素读取时返回 unknown，避免误判导致正常会话反复请求整屏。
 */
function inspectFrame(canvas: HTMLCanvasElement): Frame {
  if (!canvas.width || !canvas.height) return 'empty'
  try {
    const sample = document.createElement('canvas')
    sample.width = 48
    sample.height = 27
    const ctx = sample.getContext('2d', { willReadFrequently: true })
    if (!ctx) return 'unknown'
    ctx.drawImage(canvas, 0, 0, sample.width, sample.height)
    const pixels = ctx.getImageData(0, 0, sample.width, sample.height).data
    let opaque = false
    for (let i = 0; i < pixels.length; i += 4) {
      if (!pixels[i + 3]) continue
      opaque = true
      if (pixels[i] > 4 || pixels[i + 1] > 4 || pixels[i + 2] > 4) return 'visible'
    }
    return opaque ? 'black' : 'empty'
  } catch {
    return 'unknown'
  }
}

/**
 * 在已握手的 socket（WebSocket）上按 canvas（远端像素尺寸）请求完整画面，无返回值。
 * compatible 为真时只协商基础图像编码和尺寸、光标等伪编码。通道已断开或尺寸无效时跳过。
 */
function requestScreen(socket: WebSocket, canvas: HTMLCanvasElement, compatible: boolean) {
  const { width, height } = canvas
  if (socket.readyState !== WebSocket.OPEN || !width || !height || width > 65535 || height > 65535) return
  if (compatible) {
    // Hextile、Raw、DesktopSize、LastRect、Cursor。仅本次连接生效，不修改系统分辨率或登录方式。
    const types = [5, 0, -223, -224, -239]
    const enc = new DataView(new ArrayBuffer(4 + types.length * 4))
    enc.setUint8(0, 2)
    enc.setUint16(2, types.length)
    types.forEach((type, i) => enc.setInt32(4 + i * 4, type))
    socket.send(enc.buffer)
  }
  // FramebufferUpdateRequest 的 incremental、x、y 均为零，使用大端序。CSS 缩放尺寸不能用于此处。
  const update = new DataView(new ArrayBuffer(10))
  update.setUint8(0, 3)
  update.setUint16(6, width)
  update.setUint16(8, height)
  socket.send(update.buffer)
}

/**
 * 在 noVNC 完成握手后监测首屏。socket 为本会话 WebSocket，canvas 为其画布，
 * report 接收等待说明，空参数表示可以展示。返回手动刷新和销毁方法，断线后停止所有恢复。
 * 黑色也可能是真实桌面，故只自动补两次，随后仅在收到新数据时复核，不强制断线或重登。
 */
export function watchVncFrame(socket: WebSocket, canvas: HTMLCanvasElement, report: (message?: string) => void) {
  let timer: number | undefined
  let stopped = false
  let attempt = 0
  let waiting = false
  let lastCheck = 0
  let nextRequest = 0

  /** 停止检测，无参数和返回值。可重复调用，防止切换会话后旧回调覆盖新状态。 */
  function stop() {
    stopped = true
    window.clearTimeout(timer)
    socket.removeEventListener('message', received)
  }

  /** 最后一次补帧仍黑屏时合并后续数据事件，无参数、无返回值。仅在有更新时复查。 */
  function received() {
    if (!waiting || timer !== undefined) return
    timer = window.setTimeout(check, Math.max(200, lastCheck + 2000 - performance.now()))
  }

  /** 逐步检查当前首屏，无参数和返回值。首屏正常后停止采样，异常时按阶段给出提示。 */
  function check() {
    timer = undefined
    if (stopped || socket.readyState !== WebSocket.OPEN) return
    const frame = inspectFrame(canvas)
    if (frame === 'visible' || frame === 'unknown') {
      waiting = false
      socket.removeEventListener('message', received)
      report()
      return
    }
    lastCheck = performance.now()
    if (waiting) return
    // 将本地检查频率和网络请求间隔分开，画面一旦到达就能及时清除提示，无需等到下一次重试。
    if (lastCheck < nextRequest) {
      timer = window.setTimeout(check, 400)
      return
    }
    if (attempt >= 2) {
      waiting = true
      socket.addEventListener('message', received)
      report(frame === 'black'
        ? '画面采样仍为黑色。请确认目标屏幕已唤醒，或用系统原生客户端对照检查。'
        : 'VNC 已完成握手，尚未绘出画面。请检查目标屏幕共享或尝试系统原生客户端。')
      return
    }
    const compatible = attempt === 1
    requestScreen(socket, canvas, compatible)
    report(compatible ? '正在用兼容编码刷新画面…' : '正在重新请求完整画面…')
    attempt++
    nextRequest = lastCheck + (compatible ? 4000 : 2800)
    timer = window.setTimeout(check, 400)
  }

  /** 手动用兼容编码补帧，无参数、无返回值。只刷新当前连接，不重发密码或恢复自动重试。 */
  function refresh() {
    if (stopped || socket.readyState !== WebSocket.OPEN) return
    window.clearTimeout(timer)
    waiting = false
    requestScreen(socket, canvas, true)
    report('正在用兼容编码刷新画面…')
    attempt = 2
    nextRequest = performance.now() + 1800
    timer = window.setTimeout(check, 400)
  }

  report('VNC 已完成握手，正在等待桌面画面…')
  nextRequest = performance.now() + 1300
  timer = window.setTimeout(check, 150)
  return { stop, refresh }
}
