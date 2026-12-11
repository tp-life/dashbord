import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import {
  ChevronLeft,
  ChevronRight,
  Copy,
  Download,
  Loader2,
  Maximize,
  RotateCw,
  Star,
  X,
  ZoomIn,
  ZoomOut,
} from 'lucide-react'
import { formatBytes } from '../../api'
import { copyText, COPY_FAILED } from '../../ui/clipboard'
import { assetsApi, type AssetView } from './api'

interface Props {
  items: AssetView[]
  assetId: string | null
  fallbackItem?: AssetView | null
  initialPlayUrl?: string
  onClose: () => void
  onSelect: (id: string) => void
  onRate: (id: string, rating: number) => Promise<void>
  onNotify: (msg: string, isError?: boolean) => void
}

export function parseRatingDigitKey(e: KeyboardEvent): number | null {
  if (e.metaKey || e.ctrlKey || e.altKey) return null
  if (e.key >= '0' && e.key <= '5') return Number(e.key)
  if (/^Digit[0-5]$/.test(e.code)) return Number(e.code.slice(5))
  if (/^Numpad[0-5]$/.test(e.code)) return Number(e.code.slice(6))
  return null
}

export function isTypingTarget(target: EventTarget | null): boolean {
  const el = target as HTMLElement | null
  if (!el) return false
  return (
    el.tagName === 'INPUT' ||
    el.tagName === 'TEXTAREA' ||
    el.tagName === 'SELECT' ||
    el.isContentEditable
  )
}

export function ImageLightbox({
  items,
  assetId,
  fallbackItem,
  initialPlayUrl,
  onClose,
  onSelect,
  onRate,
  onNotify,
}: Props) {
  const imageItems = useMemo(() => items.filter((it) => it.kind === 'image'), [items])
  const curIdx = useMemo(
    () => (assetId ? imageItems.findIndex((it) => it.id === assetId) : -1),
    [assetId, imageItems],
  )
  const item: AssetView | null = useMemo(() => {
    if (!assetId) return null
    if (curIdx >= 0) return imageItems[curIdx]
    if (fallbackItem && fallbackItem.id === assetId && fallbackItem.kind === 'image') return fallbackItem
    return null
  }, [assetId, curIdx, imageItems, fallbackItem])

  // Cache resolved high-res URLs across ←/→ navigation during the session
  const urlCacheRef = useRef<Map<string, string>>(new Map())
  const [resolvedUrl, setResolvedUrl] = useState('')
  const [loadingHiRes, setLoadingHiRes] = useState(false)

  // Viewport transform state
  const [scale, setScale] = useState(1)
  const [rotation, setRotation] = useState(0)
  const [offset, setOffset] = useState({ x: 0, y: 0 })
  const [dragging, setDragging] = useState(false)
  const dragStartRef = useRef<{ x: number; y: number; ox: number; oy: number } | null>(null)

  // Optimistic rating + floating feedback badge
  const [localRating, setLocalRating] = useState<number>(0)
  const [hoverStar, setHoverStar] = useState<number | null>(null)
  const [ratingFlash, setRatingFlash] = useState<number | null>(null)
  const flashTimerRef = useRef<number | null>(null)

  useEffect(() => {
    if (!item) return
    setLocalRating(item.rating || 0)
  }, [item?.id, item?.rating])

  // Reset transform when switching images
  useEffect(() => {
    setScale(1)
    setRotation(0)
    setOffset({ x: 0, y: 0 })
    setDragging(false)
  }, [item?.id])

  // Resolve full-resolution URL (for TIFF/HEIC etc., use server-transcoded preview_url directly)
  useEffect(() => {
    if (!item) {
      setResolvedUrl('')
      return
    }
    if (item.preview_url) {
      urlCacheRef.current.set(item.id, item.preview_url)
      setResolvedUrl(item.preview_url)
      setLoadingHiRes(false)
      return
    }
    const cached = urlCacheRef.current.get(item.id)
    if (cached) {
      setResolvedUrl(cached)
      setLoadingHiRes(false)
      return
    }
    if (initialPlayUrl && fallbackItem?.id === item.id) {
      urlCacheRef.current.set(item.id, initialPlayUrl)
      setResolvedUrl(initialPlayUrl)
      setLoadingHiRes(false)
      return
    }
    setResolvedUrl(item.public_url || item.thumb_url || '')
    let cancelled = false
    setLoadingHiRes(true)
    assetsApi
      .playURL(item.id, { expires_seconds: 1800 })
      .then((res) => {
        if (cancelled) return
        if (res.url) {
          urlCacheRef.current.set(item.id, res.url)
          setResolvedUrl(res.url)
        }
      })
      .catch(() => {
        // Fallback to public_url/thumb_url already set above
      })
      .finally(() => {
        if (!cancelled) setLoadingHiRes(false)
      })
    return () => {
      cancelled = true
    }
  }, [item?.id, item?.preview_url, item?.public_url, item?.thumb_url, initialPlayUrl, fallbackItem?.id])

  useEffect(() => {
    return () => {
      if (flashTimerRef.current) window.clearTimeout(flashTimerRef.current)
    }
  }, [])

  const applyRating = useCallback(
    async (score: number) => {
      if (!item) return
      const clamped = Math.max(0, Math.min(5, score))
      setLocalRating(clamped)
      setRatingFlash(clamped)
      if (flashTimerRef.current) window.clearTimeout(flashTimerRef.current)
      flashTimerRef.current = window.setTimeout(() => setRatingFlash(null), 1100)
      try {
        await onRate(item.id, clamped)
      } catch {
        setLocalRating(item.rating || 0)
      }
    },
    [item, onRate],
  )

  const goPrev = useCallback(() => {
    if (curIdx > 0) onSelect(imageItems[curIdx - 1].id)
  }, [curIdx, imageItems, onSelect])

  const goNext = useCallback(() => {
    if (curIdx >= 0 && curIdx < imageItems.length - 1) onSelect(imageItems[curIdx + 1].id)
  }, [curIdx, imageItems, onSelect])

  const zoomBy = useCallback((delta: number) => {
    setScale((prev) => {
      const next = Math.max(0.5, Math.min(5, Number((prev + delta).toFixed(2))))
      if (next <= 1) setOffset({ x: 0, y: 0 })
      return next
    })
  }, [])

  const resetView = useCallback(() => {
    setScale(1)
    setRotation(0)
    setOffset({ x: 0, y: 0 })
  }, [])

  // Keyboard shortcuts while lightbox is open
  useEffect(() => {
    if (!item) return
    const onKeyDown = (e: KeyboardEvent) => {
      if (isTypingTarget(e.target)) return
      if (e.key === 'Escape') {
        e.preventDefault()
        e.stopImmediatePropagation()
        onClose()
        return
      }
      const digit = parseRatingDigitKey(e)
      if (digit !== null) {
        e.preventDefault()
        e.stopImmediatePropagation()
        void applyRating(digit)
        return
      }
      if (e.metaKey || e.ctrlKey || e.altKey) return
      if (e.key === 'ArrowLeft') {
        e.preventDefault()
        e.stopImmediatePropagation()
        goPrev()
      } else if (e.key === 'ArrowRight') {
        e.preventDefault()
        e.stopImmediatePropagation()
        goNext()
      } else if (e.key === '+' || e.key === '=') {
        e.preventDefault()
        zoomBy(0.25)
      } else if (e.key === '-' || e.key === '_') {
        e.preventDefault()
        zoomBy(-0.25)
      } else if (e.key.toLowerCase() === 'f') {
        e.preventDefault()
        resetView()
      } else if (e.key.toLowerCase() === 'r') {
        e.preventDefault()
        setRotation((r) => (r + 90) % 360)
      }
    }
    window.addEventListener('keydown', onKeyDown, true)
    return () => window.removeEventListener('keydown', onKeyDown, true)
  }, [item, onClose, applyRating, goPrev, goNext, zoomBy, resetView])

  if (!item) return null

  const canPrev = curIdx > 0
  const canNext = curIdx >= 0 && curIdx < imageItems.length - 1
  const displayStars = hoverStar !== null ? hoverStar : localRating
  const copyLink = item.public_url || (item.preview_url ? '' : resolvedUrl)

  const handleWheel = (e: React.WheelEvent<HTMLDivElement>) => {
    e.preventDefault()
    zoomBy(e.deltaY < 0 ? 0.2 : -0.2)
  }

  const handlePointerDown = (e: React.PointerEvent<HTMLImageElement>) => {
    if (scale <= 1) return
    e.preventDefault()
    e.currentTarget.setPointerCapture(e.pointerId)
    setDragging(true)
    dragStartRef.current = { x: e.clientX, y: e.clientY, ox: offset.x, oy: offset.y }
  }

  const handlePointerMove = (e: React.PointerEvent<HTMLImageElement>) => {
    if (!dragging || !dragStartRef.current) return
    setOffset({
      x: dragStartRef.current.ox + (e.clientX - dragStartRef.current.x),
      y: dragStartRef.current.oy + (e.clientY - dragStartRef.current.y),
    })
  }

  const handlePointerUp = () => {
    setDragging(false)
    dragStartRef.current = null
  }

  const handleDownload = async () => {
    try {
      const res = await assetsApi.playURL(item.id, { expires_seconds: 600, download: true })
      window.open(res.url, '_blank', 'noopener')
    } catch (e) {
      onNotify(e instanceof Error ? e.message : String(e), true)
    }
  }

  return (
    <div
      className="fixed inset-0 z-50 flex flex-col bg-black/92 text-white backdrop-blur-sm select-none"
      role="dialog"
      aria-modal="true"
      aria-label={`图片预览：${item.title}`}
    >
      {/* Top Toolbar */}
      <div className="flex items-center justify-between gap-3 border-b border-white/10 bg-black/50 px-4 py-2.5 text-xs">
        <div className="flex min-w-0 items-center gap-2.5">
          {curIdx >= 0 && (
            <span className="shrink-0 rounded bg-white/10 px-2 py-0.5 font-mono text-[11px] text-white/80">
              {curIdx + 1} / {imageItems.length}
            </span>
          )}
          <span className="truncate text-sm font-medium text-white" title={item.title}>
            {item.title}
          </span>
          {item.preview_url && (
            <span
              className="shrink-0 rounded bg-amber-500/20 px-1.5 py-0.5 text-[10px] text-amber-300"
              title="原文件为 TIFF/HEIC 等格式，此处已自动转码为高清 JPEG 预览，下载仍为原图"
            >
              转码预览
            </span>
          )}
          {item.width > 0 && (
            <span className="hidden shrink-0 font-mono text-[11px] text-white/60 sm:inline">
              {item.width} × {item.height}
            </span>
          )}
          <span className="hidden shrink-0 text-[11px] text-white/60 md:inline">
            {formatBytes(item.size_bytes)}
          </span>
          {loadingHiRes && <Loader2 className="h-3.5 w-3.5 shrink-0 animate-spin text-white/60" />}
        </div>

        <div className="flex shrink-0 items-center gap-1">
          <button
            type="button"
            className="rounded-lg p-1.5 text-white/80 transition hover:bg-white/15 hover:text-white"
            title="缩小 (-)"
            onClick={() => zoomBy(-0.25)}
          >
            <ZoomOut className="h-4 w-4" />
          </button>
          <span className="w-11 text-center font-mono text-[11px] text-white/80">
            {Math.round(scale * 100)}%
          </span>
          <button
            type="button"
            className="rounded-lg p-1.5 text-white/80 transition hover:bg-white/15 hover:text-white"
            title="放大 (+)"
            onClick={() => zoomBy(0.25)}
          >
            <ZoomIn className="h-4 w-4" />
          </button>
          <button
            type="button"
            className="rounded-lg p-1.5 text-white/80 transition hover:bg-white/15 hover:text-white"
            title="适应屏幕 (F)"
            onClick={resetView}
          >
            <Maximize className="h-4 w-4" />
          </button>
          <button
            type="button"
            className="rounded-lg p-1.5 text-white/80 transition hover:bg-white/15 hover:text-white"
            title="顺时针旋转 90° (R)"
            onClick={() => setRotation((r) => (r + 90) % 360)}
          >
            <RotateCw className="h-4 w-4" />
          </button>

          <div className="mx-1 h-4 w-px bg-white/15" />

          {copyLink && (
            <button
              type="button"
              className="rounded-lg p-1.5 text-white/80 transition hover:bg-white/15 hover:text-white"
              title="复制链接"
              onClick={async () => {
                const ok = await copyText(copyLink)
                onNotify(ok ? '已复制图片链接' : COPY_FAILED, !ok)
              }}
            >
              <Copy className="h-4 w-4" />
            </button>
          )}
          <button
            type="button"
            className="rounded-lg p-1.5 text-white/80 transition hover:bg-white/15 hover:text-white"
            title="下载原图"
            onClick={() => void handleDownload()}
          >
            <Download className="h-4 w-4" />
          </button>
          <button
            type="button"
            className="ml-1 rounded-lg bg-white/10 p-1.5 text-white transition hover:bg-white/20"
            title="关闭 (Esc)"
            onClick={onClose}
          >
            <X className="h-4 w-4" />
          </button>
        </div>
      </div>

      {/* Main Image Stage */}
      <div
        className="relative flex flex-1 items-center justify-center overflow-hidden p-6"
        onWheel={handleWheel}
        onClick={(e) => {
          if (e.target === e.currentTarget) onClose()
        }}
      >
        {canPrev && (
          <button
            type="button"
            className="absolute left-4 top-1/2 z-20 -translate-y-1/2 rounded-full bg-black/55 p-2.5 text-white/85 backdrop-blur-sm transition hover:bg-white/20 hover:text-white"
            title="上一张 (←)"
            onClick={(e) => {
              e.stopPropagation()
              goPrev()
            }}
          >
            <ChevronLeft className="h-6 w-6" />
          </button>
        )}

        <img
          src={resolvedUrl || item.thumb_url}
          alt={item.title}
          draggable={false}
          onDoubleClick={(e) => {
            e.stopPropagation()
            if (scale === 1) {
              setScale(2)
            } else {
              resetView()
            }
          }}
          onPointerDown={handlePointerDown}
          onPointerMove={handlePointerMove}
          onPointerUp={handlePointerUp}
          onPointerCancel={handlePointerUp}
          className={`max-h-full max-w-full rounded object-contain shadow-2xl ${
            dragging ? 'cursor-grabbing' : scale > 1 ? 'cursor-grab' : 'cursor-zoom-in'
          } ${dragging ? '' : 'transition-transform duration-150'}`}
          style={{
            transform: `translate(${offset.x}px, ${offset.y}px) scale(${scale}) rotate(${rotation}deg)`,
          }}
        />

        {canNext && (
          <button
            type="button"
            className="absolute right-4 top-1/2 z-20 -translate-y-1/2 rounded-full bg-black/55 p-2.5 text-white/85 backdrop-blur-sm transition hover:bg-white/20 hover:text-white"
            title="下一张 (→)"
            onClick={(e) => {
              e.stopPropagation()
              goNext()
            }}
          >
            <ChevronRight className="h-6 w-6" />
          </button>
        )}

        {/* Transient numeric rating HUD badge */}
        {ratingFlash !== null && (
          <div className="pointer-events-none absolute bottom-6 left-1/2 z-30 flex -translate-x-1/2 items-center gap-2 rounded-full border border-white/15 bg-black/80 px-4 py-2 text-sm font-medium text-white shadow-xl backdrop-blur-md">
            {ratingFlash > 0 ? (
              <>
                <span className="flex items-center gap-0.5 text-amber-400">
                  {[1, 2, 3, 4, 5].map((r) => (
                    <Star key={r} className="h-4 w-4" fill={r <= ratingFlash ? 'currentColor' : 'none'} />
                  ))}
                </span>
                <span>{ratingFlash} 星</span>
              </>
            ) : (
              <span className="text-white/80">已清除星级评分</span>
            )}
          </div>
        )}
      </div>

      {/* Bottom Rating & Shortcut Bar */}
      <div className="flex flex-wrap items-center justify-between gap-3 border-t border-white/10 bg-black/55 px-4 py-2.5 text-xs">
        <div
          className="flex items-center gap-2"
          onMouseLeave={() => setHoverStar(null)}
        >
          <span className="text-white/70">星级评分：</span>
          <div className="flex items-center gap-1">
            {[1, 2, 3, 4, 5].map((r) => (
              <button
                key={r}
                type="button"
                onMouseEnter={() => setHoverStar(r)}
                onClick={() => void applyRating(r === localRating ? 0 : r)}
                title={`设为 ${r} 星（快捷键 ${r}）`}
                className={`rounded p-1 transition ${
                  r <= displayStars ? 'text-amber-400 hover:scale-110' : 'text-white/30 hover:text-amber-300'
                }`}
              >
                <Star className="h-4 w-4" fill={r <= displayStars ? 'currentColor' : 'none'} />
              </button>
            ))}
          </div>
          <span className="min-w-[3.5rem] font-mono text-[11px] text-white/70">
            {localRating > 0 ? `${localRating} / 5 星` : '未评分'}
          </span>
          {localRating > 0 && (
            <button
              type="button"
              onClick={() => void applyRating(0)}
              className="rounded border border-white/15 px-1.5 py-0.5 text-[11px] text-white/70 hover:bg-white/10 hover:text-white"
              title="清除评分（快捷键 0）"
            >
              清零 (0)
            </button>
          )}
        </div>

        <div className="flex flex-wrap items-center gap-2 text-[11px] text-white/55">
          <span>
            <kbd className="rounded border border-white/20 bg-white/10 px-1 font-mono text-white/85">0-5</kbd> 快捷评分
          </span>
          <span>·</span>
          <span>
            <kbd className="rounded border border-white/20 bg-white/10 px-1 font-mono text-white/85">←/→</kbd> 切换图片
          </span>
          <span>·</span>
          <span>
            <kbd className="rounded border border-white/20 bg-white/10 px-1 font-mono text-white/85">滚轮 / +/-</kbd> 缩放
          </span>
          <span>·</span>
          <span>
            <kbd className="rounded border border-white/20 bg-white/10 px-1 font-mono text-white/85">F</kbd> 适应
          </span>
          <span>·</span>
          <span>
            <kbd className="rounded border border-white/20 bg-white/10 px-1 font-mono text-white/85">Esc</kbd> 关闭
          </span>
        </div>
      </div>
    </div>
  )
}
