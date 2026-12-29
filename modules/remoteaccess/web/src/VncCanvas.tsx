/// <reference path="./vendor-types.d.ts" />
import { forwardRef, useEffect, useImperativeHandle, useRef, useState } from 'react'
import RFB, { type RFBCredentials } from '@novnc/novnc'
import { raApi } from './api'
import { watchVncFrame } from './vncFrame'
import { wsUrl } from './runtime'
import type { DesktopPreferences, RemoteSession } from './types'

export interface DesktopCanvasHandle {
  screenshot: () => void
  sendKeyCombo: (keys: number[], isCtrlAltDel?: boolean) => void
  sendText: (text: string) => void
  sendClipboard: (text: string) => void
  sendClipboardImage?: (blob: Blob) => void
  sendMouseClick: (button: 'left' | 'right') => void
  submitCredentials: (creds: RFBCredentials) => void
  refreshFrame?: () => void
  reconnect: () => void
}

interface VncCanvasProps {
  session: RemoteSession
  prefs: DesktopPreferences
  password?: string
  active: boolean
  onStateChange: (state: 'connecting' | 'connected' | 'disconnected' | 'auth_needed' | 'waiting_frame', msg?: string) => void
  onClipboardReceived?: (text: string) => void
  onCredentialsRequired?: (types: string[]) => void
}

/**
 * 基于官方 @novnc/novnc 的内嵌 VNC 画布客户端：
 * - 完整支持 RFB 3.8、标准 VNC DES 密码认证、Tight/ZRLE/Hextile/Raw/CopyRect、ExtendedClipboard 与动态分辨率
 * - 动态响应只读开关（viewOnly 与后端 RFB 过滤双保险）、画质/压缩档位与缩放模式
 * - 移动端双指缩放与拖动仅在本地变换，不向远端误发手势
 */
export const VncCanvas = forwardRef<DesktopCanvasHandle, VncCanvasProps>(function VncCanvas(
  { session, prefs, password, active, onStateChange, onClipboardReceived, onCredentialsRequired },
  ref,
) {
  const current = useRef({ active, onClipboardReceived, prefs, session })
  current.current = { active, onClipboardReceived, prefs, session }
  const hostRef = useRef<HTMLDivElement | null>(null)
  const frameRef = useRef<ReturnType<typeof watchVncFrame> | null>(null)
  const rfbRef = useRef<RFB | null>(null)
  const [reconnectSeq, setReconnectSeq] = useState(0)
  const [zoom, setZoom] = useState(1)
  const [pan, setPan] = useState({ x: 0, y: 0 })
  const pinchRef = useRef<{ dist: number; zoom: number } | null>(null)
  const panTouchRef = useRef<{ x: number; y: number } | null>(null)
  const pointerRef = useRef<{ x: number; y: number } | null>(null)

  const qualityParams = (q: DesktopPreferences['quality']) => {
    if (q === 'hd') return { qualityLevel: 9, compressionLevel: 0 }
    if (q === 'smooth') return { qualityLevel: 3, compressionLevel: 6 }
    return { qualityLevel: 6, compressionLevel: 2 }
  }

  useImperativeHandle(ref, () => ({
    screenshot() {
      const canvas = hostRef.current?.querySelector('canvas')
      if (!canvas) return
      const a = document.createElement('a')
      a.download = `${session.device_name || 'vnc'}-${Date.now()}.png`
      a.href = canvas.toDataURL('image/png')
      a.click()
    },
    sendKeyCombo(keys: number[], isCtrlAltDel?: boolean) {
      const rfb = rfbRef.current
      if (!rfb || session.read_only) return
      if (isCtrlAltDel) {
        rfb.sendCtrlAltDel()
        return
      }
      for (const k of keys) rfb.sendKey(k, null, true)
      for (let i = keys.length - 1; i >= 0; i--) rfb.sendKey(keys[i], null, false)
    },
    sendText(text: string) {
      const rfb = rfbRef.current
      if (!rfb || session.read_only || !text) return
      for (const ch of text) {
        const cp = ch.codePointAt(0) || 0
        if (!cp) continue
        const ks = cp <= 0xff ? cp : 0x01000000 | cp
        rfb.sendKey(ks, null, true)
        rfb.sendKey(ks, null, false)
      }
    },
    sendClipboard(text: string) {
      const rfb = rfbRef.current
      if (!rfb || session.read_only) return
      rfb.clipboardPasteFrom(text)
    },
    sendMouseClick(button: 'left' | 'right') {
      if (session.read_only) return
      const canvas = hostRef.current?.querySelector('canvas')
      if (!canvas) return
      const rect = canvas.getBoundingClientRect()
      const cx = pointerRef.current ? pointerRef.current.x : rect.left + rect.width / 2
      const cy = pointerRef.current ? pointerRef.current.y : rect.top + rect.height / 2
      const btn = button === 'right' ? 2 : 0
      const mask = button === 'right' ? 2 : 1
      canvas.dispatchEvent(new MouseEvent('mousedown', { bubbles: true, cancelable: true, clientX: cx, clientY: cy, button: btn, buttons: mask }))
      canvas.dispatchEvent(new MouseEvent('mouseup', { bubbles: true, cancelable: true, clientX: cx, clientY: cy, button: btn, buttons: 0 }))
    },
    submitCredentials(creds: RFBCredentials) {
      rfbRef.current?.sendCredentials(creds)
    },
    /** 通过当前会话补帧，无参数或返回值。尚未握手时忽略，避免把控制消息发到认证阶段。 */
    refreshFrame() {
      frameRef.current?.refresh()
    },
    reconnect() {
      setZoom(1)
      setPan({ x: 0, y: 0 })
      setReconnectSeq((v) => v + 1)
    },
  }))

  // 动态同步只读、缩放与画质设置到运行中的 noVNC 实例，无需断开重连。
  useEffect(() => {
    const rfb = rfbRef.current
    if (!rfb) return
    const { qualityLevel, compressionLevel } = qualityParams(prefs.quality)
    rfb.viewOnly = !current.current.active || current.current.session.read_only
    rfb.scaleViewport = prefs.scaleMode === 'fit'
    rfb.resizeSession = false
    rfb.qualityLevel = qualityLevel
    rfb.compressionLevel = compressionLevel
  }, [active, session.read_only, prefs.scaleMode, prefs.quality])

  useEffect(() => {
    const rfb = rfbRef.current
    if (!rfb) return
    if (active) {
      rfb.focus()
      // 切回活动标签时重新计算本地视口。缩放本身不会发出远端整屏更新请求。
      const fit = prefs.scaleMode === 'fit'
      rfb.scaleViewport = !fit
      rfb.scaleViewport = fit
    } else {
      rfb.blur()
    }
  }, [active, prefs.scaleMode])

  useEffect(() => {
    const target = hostRef.current
    if (!target) return
    let disposed = false
    let authError = ''
    let channel: WebSocket | undefined
    onStateChange('connecting', '正在等待 VNC 服务返回画面…')

    raApi
      .attachSession(session.id, 0)
      .then((att) => {
        if (disposed) return
        target.innerHTML = ''
        // 使用 noVNC 公开支持的 WebSocket 通道，认证和普通输入仍由库处理。
        const socket = new WebSocket(wsUrl(att.stream_path))
        channel = socket
        const rfb = new RFB(target, socket, {
          shared: true,
          credentials: password ? { password, username: session.username || undefined } : undefined,
        })
        const { qualityLevel, compressionLevel } = qualityParams(prefs.quality)
        rfb.viewOnly = !current.current.active || current.current.session.read_only
        rfb.scaleViewport = prefs.scaleMode === 'fit'
        rfb.resizeSession = false
        rfb.background = '#0b0e14'
        rfb.qualityLevel = qualityLevel
        rfb.compressionLevel = compressionLevel
        rfb.focusOnClick = true
        rfbRef.current = rfb

        rfb.addEventListener('connect', () => {
          if (disposed) return
          // 首帧到达前容器尺寸可能为零，握手完成后按最新可用空间重新适配，不修改远端分辨率。
          rfb.scaleViewport = current.current.prefs.scaleMode === 'fit'
          if (current.current.active) rfb.focus()
          const canvas = target.querySelector('canvas')
          if (!canvas) {
            onStateChange('disconnected', '未找到 VNC 画布，请重新连接')
            return
          }
          frameRef.current = watchVncFrame(socket, canvas, (message) => {
            if (!disposed) onStateChange(message ? 'waiting_frame' : 'connected', message)
          })
        })
        rfb.addEventListener('disconnect', (ev: Event) => {
          if (disposed) return
          frameRef.current?.stop()
          frameRef.current = null
          const detail = (ev as CustomEvent<{ clean?: boolean }>).detail
          onStateChange('disconnected', authError || (detail?.clean ? 'VNC 会话已断开' : 'VNC 连接中断，请检查目标端口和屏幕共享设置后重连'))
        })
        rfb.addEventListener('credentialsrequired', (ev: Event) => {
          if (disposed) return
          const detail = (ev as CustomEvent<{ types?: string[] }>).detail
          onStateChange('auth_needed', '目标 VNC 服务需要认证凭据')
          onCredentialsRequired?.(detail?.types || ['password'])
        })
        rfb.addEventListener('securityfailure', (ev: Event) => {
          if (disposed) return
          const detail = (ev as CustomEvent<{ reason?: string }>).detail
          authError = detail?.reason || 'VNC 安全认证失败，请核对密码或认证方式'
          onStateChange('disconnected', authError)
        })
        rfb.addEventListener('clipboard', (ev: Event) => {
          if (disposed) return
          const detail = (ev as CustomEvent<{ text?: string }>).detail
          if (current.current.active && detail?.text !== undefined) current.current.onClipboardReceived?.(detail.text)
        })
      })
      .catch((e: any) => {
        channel?.close()
        if (!disposed) onStateChange('disconnected', e.message || 'VNC 附着失败')
      })

    return () => {
      disposed = true
      frameRef.current?.stop()
      frameRef.current = null
      if (rfbRef.current) {
        try {
          rfbRef.current.disconnect()
        } catch {
          // ignore
        }
        rfbRef.current = null
      }
      target.innerHTML = ''
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [session.id, reconnectSeq])

  return (
    <div
      className="relative h-full w-full overflow-auto bg-[#0b0e14] select-none"
      onMouseMoveCapture={(e) => {
        pointerRef.current = { x: e.clientX, y: e.clientY }
      }}
      onTouchStartCapture={(e) => {
        if (e.touches.length === 2) {
          // 双指缩放仅在本地执行，阻止传递给 noVNC 以防远端应用误响应
          e.preventDefault()
          e.stopPropagation()
          const dx = e.touches[0].clientX - e.touches[1].clientX
          const dy = e.touches[0].clientY - e.touches[1].clientY
          pinchRef.current = { dist: Math.hypot(dx, dy), zoom }
        } else if (e.touches.length === 1) {
          if (zoom > 1.02 || prefs.touchMode === 'trackpad') {
            e.preventDefault()
            e.stopPropagation()
            panTouchRef.current = { x: e.touches[0].clientX, y: e.touches[0].clientY }
          } else {
            pointerRef.current = { x: e.touches[0].clientX, y: e.touches[0].clientY }
          }
        }
      }}
      onTouchMoveCapture={(e) => {
        if (e.touches.length === 2 && pinchRef.current) {
          e.preventDefault()
          e.stopPropagation()
          const dx = e.touches[0].clientX - e.touches[1].clientX
          const dy = e.touches[0].clientY - e.touches[1].clientY
          const ratio = Math.hypot(dx, dy) / Math.max(1, pinchRef.current.dist)
          setZoom(Math.max(0.5, Math.min(3, pinchRef.current.zoom * ratio)))
        } else if (e.touches.length === 1 && panTouchRef.current) {
          e.preventDefault()
          e.stopPropagation()
          const dx = e.touches[0].clientX - panTouchRef.current.x
          const dy = e.touches[0].clientY - panTouchRef.current.y
          panTouchRef.current = { x: e.touches[0].clientX, y: e.touches[0].clientY }
          if (prefs.touchMode === 'trackpad') {
            const canvas = hostRef.current?.querySelector('canvas')
            if (canvas) {
              const rect = canvas.getBoundingClientRect()
              const base = pointerRef.current || { x: rect.left + rect.width / 2, y: rect.top + rect.height / 2 }
              const nx = Math.max(rect.left, Math.min(rect.right, base.x + dx * 1.4))
              const ny = Math.max(rect.top, Math.min(rect.bottom, base.y + dy * 1.4))
              pointerRef.current = { x: nx, y: ny }
              canvas.dispatchEvent(new MouseEvent('mousemove', { bubbles: true, cancelable: true, clientX: nx, clientY: ny }))
            }
          } else if (zoom > 1.02) {
            setPan((p) => ({ x: p.x + dx, y: p.y + dy }))
          }
        }
      }}
      onTouchEndCapture={(e) => {
        if (pinchRef.current || panTouchRef.current) {
          e.stopPropagation()
        }
        pinchRef.current = null
        panTouchRef.current = null
      }}
    >
      <div
        ref={hostRef}
        className="h-full w-full"
        style={{
          transform: zoom === 1 && pan.x === 0 && pan.y === 0 ? undefined : `translate(${pan.x}px, ${pan.y}px) scale(${zoom})`,
          transformOrigin: 'center center',
        }}
      />
    </div>
  )
})
