import { useEffect, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import { Download, Minus, Plus, RotateCcw, Sun, Moon, X } from 'lucide-react'

export interface LightboxViewerProps {
  title: string
  svg: string
  darkMode: boolean
  onClose: () => void
  onDownloadSvg?: () => void
  onDownloadPng?: () => void
}

/** Zero-dependency desktop & mobile SVG lightbox with wheel zoom, pinch-to-zoom, drag pan, and double-tap reset. */
export function LightboxViewer({ title, svg, darkMode, onClose, onDownloadSvg, onDownloadPng }: LightboxViewerProps) {
  const [scale, setScale] = useState(1)
  const [offset, setOffset] = useState({ x: 0, y: 0 })
  const [invertDark, setInvertDark] = useState(darkMode)
  const dragRef = useRef<{ x: number; y: number; ox: number; oy: number } | null>(null)
  const pinchRef = useRef<{ dist: number; scale: number } | null>(null)
  const lastTapRef = useRef(0)

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') onClose()
      if (e.key === '+' || e.key === '=') setScale((s) => Math.min(5, +(s * 1.2).toFixed(2)))
      if (e.key === '-') setScale((s) => Math.max(0.25, +(s / 1.2).toFixed(2)))
      if (e.key === '0') {
        setScale(1)
        setOffset({ x: 0, y: 0 })
      }
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [onClose])

  const reset = () => {
    setScale(1)
    setOffset({ x: 0, y: 0 })
  }

  return createPortal(
    <div
      className="fixed inset-0 z-[1200] flex flex-col bg-black/75 backdrop-blur-xs"
      onClick={(e) => {
        if (e.target === e.currentTarget) onClose()
      }}
    >
      <div className="flex items-center justify-between gap-2 border-b border-white/10 bg-zinc-900/90 px-4 py-2.5 text-white">
        <div className="truncate text-sm font-medium">{title || '图表预览'}</div>
        <div className="flex items-center gap-1.5">
          <button
            type="button"
            title="缩小"
            onClick={() => setScale((s) => Math.max(0.25, +(s / 1.25).toFixed(2)))}
            className="flex h-7 w-7 items-center justify-center rounded hover:bg-white/10"
          >
            <Minus className="h-3.5 w-3.5" />
          </button>
          <span className="min-w-12 text-center text-xs tabular-nums text-white/80">{Math.round(scale * 100)}%</span>
          <button
            type="button"
            title="放大"
            onClick={() => setScale((s) => Math.min(5, +(s * 1.25).toFixed(2)))}
            className="flex h-7 w-7 items-center justify-center rounded hover:bg-white/10"
          >
            <Plus className="h-3.5 w-3.5" />
          </button>
          <button type="button" title="重置视图" onClick={reset} className="flex h-7 w-7 items-center justify-center rounded hover:bg-white/10">
            <RotateCcw className="h-3.5 w-3.5" />
          </button>
          <button
            type="button"
            title={invertDark ? '切换浅色画底' : '切换暗色画底'}
            onClick={() => setInvertDark((v) => !v)}
            className="flex h-7 w-7 items-center justify-center rounded hover:bg-white/10"
          >
            {invertDark ? <Sun className="h-3.5 w-3.5" /> : <Moon className="h-3.5 w-3.5" />}
          </button>
          {onDownloadSvg && (
            <button
              type="button"
              onClick={onDownloadSvg}
              className="flex h-7 items-center gap-1 rounded px-2 text-xs hover:bg-white/10"
            >
              <Download className="h-3.5 w-3.5" />
              SVG
            </button>
          )}
          {onDownloadPng && (
            <button
              type="button"
              onClick={onDownloadPng}
              className="flex h-7 items-center gap-1 rounded px-2 text-xs hover:bg-white/10"
            >
              <Download className="h-3.5 w-3.5" />
              PNG
            </button>
          )}
          <button type="button" title="关闭" onClick={onClose} className="ml-1 flex h-7 w-7 items-center justify-center rounded hover:bg-white/15">
            <X className="h-4 w-4" />
          </button>
        </div>
      </div>

      <div
        className={`relative flex flex-1 touch-none items-center justify-center overflow-hidden ${invertDark ? 'bg-[#16181d]' : 'bg-[#f8fafc]'}`}
        onWheel={(e) => {
          e.preventDefault()
          const factor = e.deltaY < 0 ? 1.12 : 1 / 1.12
          setScale((s) => Math.max(0.25, Math.min(5, +(s * factor).toFixed(3))))
        }}
        onPointerDown={(e) => {
          if (e.pointerType === 'touch') return
          dragRef.current = { x: e.clientX, y: e.clientY, ox: offset.x, oy: offset.y }
          ;(e.currentTarget as HTMLElement).setPointerCapture(e.pointerId)
        }}
        onPointerMove={(e) => {
          if (!dragRef.current) return
          setOffset({
            x: dragRef.current.ox + (e.clientX - dragRef.current.x),
            y: dragRef.current.oy + (e.clientY - dragRef.current.y),
          })
        }}
        onPointerUp={() => {
          dragRef.current = null
        }}
        onTouchStart={(e) => {
          if (e.touches.length === 2) {
            const dx = e.touches[0].clientX - e.touches[1].clientX
            const dy = e.touches[0].clientY - e.touches[1].clientY
            pinchRef.current = { dist: Math.hypot(dx, dy), scale }
            dragRef.current = null
          } else if (e.touches.length === 1) {
            const now = Date.now()
            if (now - lastTapRef.current < 280) {
              reset()
              lastTapRef.current = 0
              return
            }
            lastTapRef.current = now
            dragRef.current = { x: e.touches[0].clientX, y: e.touches[0].clientY, ox: offset.x, oy: offset.y }
          }
        }}
        onTouchMove={(e) => {
          if (e.touches.length === 2 && pinchRef.current) {
            const dx = e.touches[0].clientX - e.touches[1].clientX
            const dy = e.touches[0].clientY - e.touches[1].clientY
            const dist = Math.hypot(dx, dy)
            if (pinchRef.current.dist > 0) {
              const next = pinchRef.current.scale * (dist / pinchRef.current.dist)
              setScale(Math.max(0.25, Math.min(5, +next.toFixed(3))))
            }
          } else if (e.touches.length === 1 && dragRef.current) {
            setOffset({
              x: dragRef.current.ox + (e.touches[0].clientX - dragRef.current.x),
              y: dragRef.current.oy + (e.touches[0].clientY - dragRef.current.y),
            })
          }
        }}
        onTouchEnd={() => {
          pinchRef.current = null
          dragRef.current = null
        }}
      >
        <div
          className="cursor-grab select-none active:cursor-grabbing"
          style={{
            transform: `translate(${offset.x}px, ${offset.y}px) scale(${scale})`,
            transformOrigin: 'center center',
            filter: invertDark ? 'invert(0.92) hue-rotate(180deg)' : undefined,
          }}
          dangerouslySetInnerHTML={{ __html: svg }}
        />
      </div>
    </div>,
    document.body,
  )
}
