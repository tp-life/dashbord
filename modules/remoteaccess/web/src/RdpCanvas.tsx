/// <reference path="./vendor-types.d.ts" />
import { forwardRef, useEffect, useImperativeHandle, useRef, useState } from 'react'
import Guacamole from 'guacamole-common-js'
import { raApi } from './api'
import { wsUrl } from './runtime'
import type { DesktopPreferences, RemoteSession } from './types'
import type { DesktopCanvasHandle } from './VncCanvas'

interface RdpCanvasProps {
  session: RemoteSession
  prefs: DesktopPreferences
  active: boolean
  onStateChange: (state: 'connecting' | 'connected' | 'disconnected', msg?: string) => void
  onClipboardReceived?: (text: string) => void
  onClipboardImageReceived?: (dataUrl: string) => void
}

/**
 * 基于官方 Apache Guacamole JS 客户端（guacamole-common-js）的内嵌 RDP 画布：
 * - 完整支持多图层合成绘制（img/copy/rect/cfill/cursor/move/dispose）、Web Audio 声音输出（支持运行中静音）、
 *   滚轮/右键/键盘、动态窗口缩放（sendSize）、双向文本与图片剪贴板及只读实时控制
 * - 凭据、目标地址与隔离虚拟盘完全由后端协商，浏览器不接触 RDP 密码
 */
export const RdpCanvas = forwardRef<DesktopCanvasHandle, RdpCanvasProps>(function RdpCanvas(
  { session, prefs, active, onStateChange, onClipboardReceived, onClipboardImageReceived },
  ref,
) {
  const wrapRef = useRef<HTMLDivElement | null>(null)
  const displayHostRef = useRef<HTMLDivElement | null>(null)
  const clientRef = useRef<Guacamole.Client | null>(null)
  const audioPlayersRef = useRef<Set<any>>(new Set())
  const readOnlyRef = useRef(session.read_only)
  const soundEnabledRef = useRef(prefs.soundEnabled)
  const current = useRef({ prefs, onClipboardReceived, onClipboardImageReceived })
  current.current = { prefs, onClipboardReceived, onClipboardImageReceived }
  const activeRef = useRef(active)
  const [reconnectSeq, setReconnectSeq] = useState(0)
  const [zoom, setZoom] = useState(1)
  const [pan, setPan] = useState({ x: 0, y: 0 })
  const pinchRef = useRef<{ dist: number; zoom: number } | null>(null)
  const lastTouchRef = useRef<{ x: number; y: number; startX: number; startY: number; moved: boolean } | null>(null)
  const cursorRef = useRef<{ x: number; y: number }>({ x: 0, y: 0 })

  readOnlyRef.current = session.read_only
  soundEnabledRef.current = prefs.soundEnabled
  activeRef.current = active

  // 运行中切换静音实时控制所有已创建的 Web Audio 播放流。
  useEffect(() => {
    for (const player of audioPlayersRef.current) {
      try {
        const ctx: AudioContext | undefined = player?.context || player?._context
        if (ctx && typeof ctx.suspend === 'function' && typeof ctx.resume === 'function') {
          if (prefs.soundEnabled) void ctx.resume()
          else void ctx.suspend()
        }
      } catch {
        // ignore
      }
    }
  }, [prefs.soundEnabled])

  // 切回活动标签时触发一次分辨率同步以请求完整重绘（方案 §4.1）。
  useEffect(() => {
    if (!active) return
    const client = clientRef.current
    const wrap = wrapRef.current
    if (!client || !wrap || readOnlyRef.current || prefs.resolution !== 'auto') return
    if (wrap.clientWidth > 200 && wrap.clientHeight > 200) {
      try {
        client.sendSize(Math.round(wrap.clientWidth), Math.round(wrap.clientHeight))
      } catch {
        // ignore
      }
    }
  }, [active])

  useImperativeHandle(ref, () => ({
    screenshot() {
      const client = clientRef.current
      if (!client) return
      const disp = client.getDisplay()
      const canvas = disp.getDefaultLayer()?.getCanvas()
      if (!canvas) return
      const a = document.createElement('a')
      a.download = `${session.device_name || 'rdp'}-${Date.now()}.png`
      a.href = canvas.toDataURL('image/png')
      a.click()
    },
    sendKeyCombo(keys: number[]) {
      const client = clientRef.current
      if (!client || readOnlyRef.current) return
      for (const k of keys) client.sendKeyEvent(1, k)
      for (let i = keys.length - 1; i >= 0; i--) client.sendKeyEvent(0, keys[i])
    },
    sendText(text: string) {
      const client = clientRef.current
      if (!client || readOnlyRef.current || !text) return
      for (const ch of text) {
        const cp = ch.codePointAt(0) || 0
        if (!cp) continue
        const ks = cp <= 0xff ? cp : 0x01000000 | cp
        client.sendKeyEvent(1, ks)
        client.sendKeyEvent(0, ks)
      }
    },
    sendClipboard(text: string) {
      const client = clientRef.current
      if (!client || readOnlyRef.current) return
      const stream = client.createClipboardStream('text/plain')
      const writer = new Guacamole.StringWriter(stream)
      writer.sendText(text)
      writer.sendEnd()
    },
    sendClipboardImage(blob: Blob) {
      const client = clientRef.current
      if (!client || readOnlyRef.current) return
      const reader = new FileReader()
      reader.onload = () => {
        const res = String(reader.result || '')
        const idx = res.indexOf(',')
        if (idx < 0) return
        const b64 = res.slice(idx + 1)
        const stream = client.createClipboardStream(blob.type || 'image/png')
        const chunkSize = 6000
        for (let i = 0; i < b64.length; i += chunkSize) {
          stream.sendBlob(b64.slice(i, i + chunkSize))
        }
        stream.sendEnd()
      }
      reader.readAsDataURL(blob)
    },
    sendMouseClick(button: 'left' | 'right') {
      const client = clientRef.current
      if (!client || readOnlyRef.current) return
      const { x, y } = cursorRef.current
      client.sendMouseState(new Guacamole.Mouse.State(x, y, button === 'left', false, button === 'right', false, false), true)
      client.sendMouseState(new Guacamole.Mouse.State(x, y, false, false, false, false, false), true)
    },
    submitCredentials() {
      // RDP 凭据在后端连接 guacd 时协商
    },
    reconnect() {
      setZoom(1)
      setPan({ x: 0, y: 0 })
      setReconnectSeq((v) => v + 1)
    },
  }))

  // 响应缩放模式（自适应 vs 原始尺寸）与容器尺寸变化
  useEffect(() => {
    const applyScale = () => {
      const client = clientRef.current
      const wrap = wrapRef.current
      if (!client || !wrap) return
      const disp = client.getDisplay()
      const dw = disp.getWidth()
      const dh = disp.getHeight()
      if (!dw || !dh || !wrap.clientWidth || !wrap.clientHeight) return
      if (current.current.prefs.scaleMode === 'fit') {
        const scale = Math.min(wrap.clientWidth / dw, wrap.clientHeight / dh)
        disp.scale(scale)
      } else {
        disp.scale(1)
      }
    }
    applyScale()
    const el = wrapRef.current
    if (!el) return
    let resizeTimer = 0
    const ro = new ResizeObserver(() => {
      applyScale()
      window.clearTimeout(resizeTimer)
      resizeTimer = window.setTimeout(() => {
        const client = clientRef.current
        if (!client || readOnlyRef.current || !activeRef.current || current.current.prefs.resolution !== 'auto') return
        if (el.clientWidth > 200 && el.clientHeight > 200) {
          client.sendSize(Math.round(el.clientWidth), Math.round(el.clientHeight))
        }
      }, 350)
    })
    ro.observe(el)
    return () => {
      window.clearTimeout(resizeTimer)
      ro.disconnect()
    }
  }, [prefs.scaleMode])

  useEffect(() => {
    const wrap = wrapRef.current
    const host = displayHostRef.current
    if (!wrap || !host) return
    let disposed = false
    onStateChange('connecting')

    // 结合用户分辨率偏好与画质档位计算真实初始化分辨率和 DPI（不再被 wrap.clientWidth 盖住）。
    const parseRes = (r: DesktopPreferences['resolution']): [number, number] | null => {
      if (r === '1280x800') return [1280, 800]
      if (r === '1920x1080') return [1920, 1080]
      if (r === '2560x1440') return [2560, 1440]
      return null
    }
    const fixedRes = parseRes(prefs.resolution)
    const qualityFactor = prefs.quality === 'smooth' ? 0.8 : prefs.quality === 'hd' ? 1.0 : 0.95
    const baseW = fixedRes ? fixedRes[0] : Math.max(800, wrap.clientWidth || 1280)
    const baseH = fixedRes ? fixedRes[1] : Math.max(600, wrap.clientHeight || 800)
    const initW = Math.max(800, Math.round(baseW * (fixedRes ? 1 : qualityFactor)))
    const initH = Math.max(600, Math.round(baseH * (fixedRes ? 1 : qualityFactor)))
    const initDpi = prefs.quality === 'hd' ? 120 : 96

    let keyboard: Guacamole.Keyboard | null = null

    raApi
      .attachSession(session.id, 0)
      .then((att) => {
        if (disposed) return
        const tunnel = new Guacamole.WebSocketTunnel(wsUrl(att.stream_path))
        const client = new Guacamole.Client(tunnel)
        clientRef.current = client

        const disp = client.getDisplay()
        host.innerHTML = ''
        const dispEl = disp.getElement()
        host.appendChild(dispEl)

        const rescale = () => {
          const dw = disp.getWidth()
          const dh = disp.getHeight()
          if (!dw || !dh || !wrapRef.current?.clientWidth || !wrapRef.current.clientHeight) return
          if (current.current.prefs.scaleMode === 'fit') {
            disp.scale(Math.min(wrapRef.current.clientWidth / dw, wrapRef.current.clientHeight / dh))
          } else {
            disp.scale(1)
          }
        }
        disp.onresize = rescale

        // 断开事件常紧跟网关错误，保留首个具体原因便于定位证书或路由故障。
        let failure = ''
        client.onstatechange = (st) => {
          if (disposed) return
          // Guacamole.Client.State: 3 = CONNECTED, 5 = DISCONNECTED
          if (st === 3) {
            onStateChange('connected')
            rescale()
          } else if (st === 5) {
            onStateChange('disconnected', failure || 'RDP 会话已断开')
          }
        }
        client.onerror = (status) => {
          failure ||= status?.message || `RDP 网关错误 (${status?.code ?? 'unknown'})`
          if (!disposed) onStateChange('disconnected', failure)
        }
        tunnel.onerror = (status) => {
          failure ||= status?.message || `RDP 隧道中断 (${status?.code ?? 'unknown'})`
          if (!disposed) onStateChange('disconnected', failure)
        }
        client.onclipboard = (stream, mimetype) => {
          if (mimetype.startsWith('text/')) {
            const reader = new Guacamole.StringReader(stream)
            let acc = ''
            reader.ontext = (t) => {
              acc += t
            }
            reader.onend = () => {
              if (!disposed && activeRef.current) current.current.onClipboardReceived?.(acc)
            }
            return
          }
          if (mimetype.startsWith('image/')) {
            const chunks: string[] = []
            stream.onblob = (b64) => {
              if (chunks.length < 512) chunks.push(b64)
            }
            stream.onend = () => {
              if (!disposed && chunks.length > 0) {
                if (activeRef.current) current.current.onClipboardImageReceived?.(`data:${mimetype};base64,${chunks.join('')}`)
              }
            }
          }
        }
        // 根据前端静音按钮与策略按需启用官方 AudioPlayer 播放 RDP 音频流，并登记以便运行中实时静音。
        client.onaudio = (stream, mimetype) => {
          if (!soundEnabledRef.current) return null
          const player = Guacamole.AudioPlayer.getInstance(stream, mimetype)
          if (player) audioPlayersRef.current.add(player)
          return player
        }

        const mouse = new Guacamole.Mouse(dispEl)
        const forwardMouse = (state: Guacamole.Mouse.State) => {
          if (readOnlyRef.current || !activeRef.current) return
          cursorRef.current = { x: state.x, y: state.y }
          client.sendMouseState(state, true)
        }
        mouse.onmousedown = forwardMouse
        mouse.onmouseup = forwardMouse
        mouse.onmousemove = forwardMouse

        keyboard = new Guacamole.Keyboard(wrap)
        keyboard.onkeydown = (keysym) => {
          if (readOnlyRef.current || !activeRef.current) return false
          client.sendKeyEvent(1, keysym)
          return true
        }
        keyboard.onkeyup = (keysym) => {
          if (readOnlyRef.current || !activeRef.current) return
          client.sendKeyEvent(0, keysym)
        }

        client.connect(`width=${initW}&height=${initH}&dpi=${initDpi}`)
      })
      .catch((e: any) => {
        if (!disposed) onStateChange('disconnected', e.message || 'RDP 附着失败')
      })

    return () => {
      disposed = true
      audioPlayersRef.current.clear()
      if (keyboard) keyboard.reset()
      if (clientRef.current) {
        try {
          clientRef.current.disconnect()
        } catch {
          // ignore
        }
        clientRef.current = null
      }
      host.innerHTML = ''
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [session.id, prefs.resolution, reconnectSeq])

  const sendTouchPointer = (x: number, y: number, left: boolean) => {
    const client = clientRef.current
    if (!client || readOnlyRef.current) return
    cursorRef.current = { x, y }
    client.sendMouseState(new Guacamole.Mouse.State(x, y, left, false, false, false, false), true)
  }

  return (
    <div
      ref={wrapRef}
      tabIndex={0}
      className="relative flex h-full w-full items-center justify-center overflow-auto bg-[#0b0e14] select-none outline-none"
      onContextMenu={(e) => e.preventDefault()}
      onTouchStart={(e) => {
        if (e.touches.length === 2) {
          // 切换到双指缩放前取消任何未完成的单指状态，绝不向远端误发点击。
          e.preventDefault()
          lastTouchRef.current = null
          const dx = e.touches[0].clientX - e.touches[1].clientX
          const dy = e.touches[0].clientY - e.touches[1].clientY
          pinchRef.current = { dist: Math.hypot(dx, dy), zoom }
        } else if (e.touches.length === 1) {
          lastTouchRef.current = {
            x: e.touches[0].clientX,
            y: e.touches[0].clientY,
            startX: e.touches[0].clientX,
            startY: e.touches[0].clientY,
            moved: false,
          }
        }
      }}
      onTouchMove={(e) => {
        if (e.touches.length === 2 && pinchRef.current) {
          e.preventDefault()
          const dx = e.touches[0].clientX - e.touches[1].clientX
          const dy = e.touches[0].clientY - e.touches[1].clientY
          const ratio = Math.hypot(dx, dy) / Math.max(1, pinchRef.current.dist)
          setZoom(Math.max(0.5, Math.min(3, pinchRef.current.zoom * ratio)))
        } else if (e.touches.length === 1 && lastTouchRef.current) {
          const dx = e.touches[0].clientX - lastTouchRef.current.x
          const dy = e.touches[0].clientY - lastTouchRef.current.y
          if (Math.hypot(e.touches[0].clientX - lastTouchRef.current.startX, e.touches[0].clientY - lastTouchRef.current.startY) > 6) {
            lastTouchRef.current.moved = true
          }
          lastTouchRef.current.x = e.touches[0].clientX
          lastTouchRef.current.y = e.touches[0].clientY
          if (prefs.touchMode === 'trackpad') {
            sendTouchPointer(cursorRef.current.x + dx * 1.4, cursorRef.current.y + dy * 1.4, false)
          } else if (zoom > 1.02) {
            e.preventDefault()
            setPan((p) => ({ x: p.x + dx, y: p.y + dy }))
          } else if (lastTouchRef.current.moved) {
            const rect = displayHostRef.current?.getBoundingClientRect()
            if (rect) sendTouchPointer(e.touches[0].clientX - rect.left, e.touches[0].clientY - rect.top, true)
          }
        }
      }}
      onTouchEnd={() => {
        const lt = lastTouchRef.current
        const wasPinch = pinchRef.current !== null
        pinchRef.current = null
        lastTouchRef.current = null
        if (wasPinch || !lt) return
        if (prefs.touchMode === 'direct' && zoom <= 1.02) {
          const rect = displayHostRef.current?.getBoundingClientRect()
          if (rect) {
            const tx = lt.x - rect.left
            const ty = lt.y - rect.top
            if (!lt.moved) {
              // 轻点动作在抬手时原子派发一次左键点击，彻底杜绝双指缩放前误触发点击。
              sendTouchPointer(tx, ty, true)
              sendTouchPointer(tx, ty, false)
            } else {
              sendTouchPointer(tx, ty, false)
            }
          }
        }
      }}
    >
      <div
        ref={displayHostRef}
        style={{
          transform: zoom === 1 && pan.x === 0 && pan.y === 0 ? undefined : `translate(${pan.x}px, ${pan.y}px) scale(${zoom})`,
          transformOrigin: 'center center',
        }}
      />
    </div>
  )
})
