import { useCallback, useEffect, useRef, useState } from 'react'
import { Crop, Loader2, ShieldCheck, Sliders, Upload, Wand2 } from 'lucide-react'
import { formatBytes } from '../../api'
import { Dialog, Field } from '../../ui/forms'

export type StudioFormat = 'keep' | 'webp' | 'jpeg'
export type StudioAspect = 'original' | '16:9' | '9:16' | '3:4' | '1:1'
export type WatermarkPos = 'br' | 'bl' | 'tile'

export interface ImageStudioPrefs {
  format: StudioFormat
  quality: number // 0.60 - 0.95
  maxWidth: number // 0 = original
  aspect: StudioAspect
  watermarkText: string
  watermarkPos: WatermarkPos
  watermarkOpacity: number // 0.1 - 0.8
}

// Local-only UX preference (excluded from multi-device sync per AGENTS.md 1.1-3).
const PREFS_KEY = 'dashbord_assets_studio_prefs'
const ENABLED_KEY = 'dashbord_assets_studio_enabled'

const DEFAULT_PREFS: ImageStudioPrefs = {
  format: 'webp',
  quality: 0.85,
  maxWidth: 0,
  aspect: 'original',
  watermarkText: '',
  watermarkPos: 'br',
  watermarkOpacity: 0.35,
}

export function loadStudioEnabled(): boolean {
  try {
    return localStorage.getItem(ENABLED_KEY) === '1'
  } catch {
    return false
  }
}

export function saveStudioEnabled(v: boolean) {
  try {
    localStorage.setItem(ENABLED_KEY, v ? '1' : '0')
  } catch {
    // ignore
  }
}

function loadPrefs(): ImageStudioPrefs {
  try {
    const raw = localStorage.getItem(PREFS_KEY)
    if (!raw) return DEFAULT_PREFS
    return { ...DEFAULT_PREFS, ...JSON.parse(raw) }
  } catch {
    return DEFAULT_PREFS
  }
}

function savePrefs(p: ImageStudioPrefs) {
  try {
    localStorage.setItem(PREFS_KEY, JSON.stringify(p))
  } catch {
    // ignore
  }
}

function aspectRatioValue(a: StudioAspect): number | null {
  switch (a) {
    case '16:9':
      return 16 / 9
    case '9:16':
      return 9 / 16
    case '3:4':
      return 3 / 4
    case '1:1':
      return 1
    default:
      return null
  }
}

function loadImageElement(file: File): Promise<HTMLImageElement> {
  return new Promise((resolve, reject) => {
    const url = URL.createObjectURL(file)
    const img = new Image()
    img.onload = () => {
      URL.revokeObjectURL(url)
      resolve(img)
    }
    img.onerror = (err) => {
      URL.revokeObjectURL(url)
      reject(err)
    }
    img.src = url
  })
}

async function processImageFile(
  file: File,
  prefs: ImageStudioPrefs,
  focusX: number,
  focusY: number,
): Promise<{ file: File; width: number; height: number; previewUrl: string }> {
  const img = await loadImageElement(file)
  const srcW = img.naturalWidth
  const srcH = img.naturalHeight

  // 1. Compute crop box for target aspect ratio
  let sx = 0
  let sy = 0
  let sw = srcW
  let sh = srcH
  const targetRatio = aspectRatioValue(prefs.aspect)
  if (targetRatio && srcW > 0 && srcH > 0) {
    const curRatio = srcW / srcH
    if (curRatio > targetRatio) {
      sw = Math.round(srcH * targetRatio)
      sx = Math.round((srcW - sw) * focusX)
    } else if (curRatio < targetRatio) {
      sh = Math.round(srcW / targetRatio)
      sy = Math.round((srcH - sh) * focusY)
    }
  }

  // 2. Compute output dimensions respecting maxWidth
  let dstW = sw
  let dstH = sh
  if (prefs.maxWidth > 0 && dstW > prefs.maxWidth) {
    const scale = prefs.maxWidth / dstW
    dstW = prefs.maxWidth
    dstH = Math.max(1, Math.round(dstH * scale))
  }

  const canvas = document.createElement('canvas')
  canvas.width = dstW
  canvas.height = dstH
  const ctx = canvas.getContext('2d')
  if (!ctx) throw new Error('浏览器不支持 Canvas 图像处理')

  // Choose output MIME
  let outMime = file.type || 'image/jpeg'
  if (prefs.format === 'webp') outMime = 'image/webp'
  else if (prefs.format === 'jpeg') outMime = 'image/jpeg'
  if (outMime === 'image/jpeg') {
    ctx.fillStyle = '#ffffff'
    ctx.fillRect(0, 0, dstW, dstH)
  }

  // Drawing to canvas strips all EXIF metadata (GPS, camera serial, etc.)
  ctx.drawImage(img, sx, sy, sw, sh, 0, 0, dstW, dstH)

  // 3. Optional watermark
  const wm = prefs.watermarkText.trim()
  if (wm) {
    ctx.save()
    const fontSize = Math.max(14, Math.round(Math.min(dstW, dstH) * 0.036))
    ctx.font = `600 ${fontSize}px system-ui, -apple-system, sans-serif`
    ctx.fillStyle = `rgba(255, 255, 255, ${prefs.watermarkOpacity})`
    ctx.shadowColor = `rgba(0, 0, 0, ${Math.min(0.65, prefs.watermarkOpacity + 0.15)})`
    ctx.shadowBlur = 4
    ctx.shadowOffsetX = 1
    ctx.shadowOffsetY = 1
    const pad = Math.round(fontSize * 0.9)
    if (prefs.watermarkPos === 'br') {
      ctx.textAlign = 'right'
      ctx.textBaseline = 'bottom'
      ctx.fillText(wm, dstW - pad, dstH - pad)
    } else if (prefs.watermarkPos === 'bl') {
      ctx.textAlign = 'left'
      ctx.textBaseline = 'bottom'
      ctx.fillText(wm, pad, dstH - pad)
    } else {
      // Diagonal tiled watermark
      ctx.textAlign = 'center'
      ctx.textBaseline = 'middle'
      const stepX = Math.max(200, Math.round(ctx.measureText(wm).width * 1.9))
      const stepY = Math.max(120, Math.round(fontSize * 4.2))
      ctx.translate(dstW / 2, dstH / 2)
      ctx.rotate(-Math.PI / 6)
      for (let y = -dstH; y <= dstH; y += stepY) {
        for (let x = -dstW; x <= dstW; x += stepX) {
          ctx.fillText(wm, x, y)
        }
      }
    }
    ctx.restore()
  }

  const blob: Blob = await new Promise((resolve, reject) => {
    canvas.toBlob(
      (b) => (b ? resolve(b) : reject(new Error('图片导出失败'))),
      outMime,
      outMime === 'image/png' ? undefined : prefs.quality,
    )
  })

  const extMap: Record<string, string> = {
    'image/webp': '.webp',
    'image/jpeg': '.jpg',
    'image/png': '.png',
  }
  const nextExt = extMap[outMime] || ''
  const nextName = nextExt ? file.name.replace(/\.[^.]+$/, '') + nextExt : file.name
  const outFile = new File([blob], nextName, { type: outMime, lastModified: Date.now() })
  return {
    file: outFile,
    width: dstW,
    height: dstH,
    previewUrl: URL.createObjectURL(blob),
  }
}

interface Props {
  files: File[] | null
  onClose: () => void
  onUploadProcessed: (files: File[]) => void
}

export function ImageStudioModal({ files, onClose, onUploadProcessed }: Props) {
  const [prefs, setPrefs] = useState<ImageStudioPrefs>(() => loadPrefs())
  const [activeIdx, setActiveIdx] = useState(0)
  const [focusX, setFocusX] = useState(0.5)
  const [focusY, setFocusY] = useState(0.5)
  const [preview, setPreview] = useState<{ url: string; size: number; width: number; height: number } | null>(null)
  const [rendering, setRendering] = useState(false)
  const [exporting, setExporting] = useState(false)
  const prevUrlRef = useRef<string | null>(null)

  const imageFiles = (files || []).filter((f) => f.type.startsWith('image/') && f.type !== 'image/gif' && f.type !== 'image/svg+xml')
  const passthroughFiles = (files || []).filter((f) => !imageFiles.includes(f))
  const currentFile = imageFiles[activeIdx] || imageFiles[0] || null

  const updatePrefs = (patch: Partial<ImageStudioPrefs>) => {
    setPrefs((cur) => {
      const next = { ...cur, ...patch }
      savePrefs(next)
      return next
    })
  }

  const refreshPreview = useCallback(async () => {
    if (!currentFile) return
    setRendering(true)
    try {
      const res = await processImageFile(currentFile, prefs, focusX, focusY)
      if (prevUrlRef.current) URL.revokeObjectURL(prevUrlRef.current)
      prevUrlRef.current = res.previewUrl
      setPreview({
        url: res.previewUrl,
        size: res.file.size,
        width: res.width,
        height: res.height,
      })
    } catch {
      setPreview(null)
    } finally {
      setRendering(false)
    }
  }, [currentFile, prefs, focusX, focusY])

  useEffect(() => {
    if (!files) return
    setActiveIdx(0)
    setFocusX(0.5)
    setFocusY(0.5)
  }, [files])

  useEffect(() => {
    if (!files || !currentFile) return
    const t = setTimeout(() => void refreshPreview(), 120)
    return () => clearTimeout(t)
  }, [files, currentFile, refreshPreview])

  useEffect(() => {
    return () => {
      if (prevUrlRef.current) URL.revokeObjectURL(prevUrlRef.current)
    }
  }, [])

  const handleConfirm = async () => {
    if (!files || files.length === 0) return
    setExporting(true)
    try {
      const processed: File[] = [...passthroughFiles]
      for (const f of imageFiles) {
        const res = await processImageFile(f, prefs, focusX, focusY)
        URL.revokeObjectURL(res.previewUrl)
        processed.push(res.file)
      }
      onUploadProcessed(processed)
      onClose()
    } finally {
      setExporting(false)
    }
  }

  const savingsPct =
    currentFile && preview && currentFile.size > 0
      ? Math.round(((currentFile.size - preview.size) / currentFile.size) * 100)
      : 0

  return (
    <Dialog
      open={Boolean(files && files.length > 0)}
      onClose={onClose}
      wide
      title={`上传前图片轻处理工作台（${imageFiles.length} 张图片${passthroughFiles.length ? ` + ${passthroughFiles.length} 个其他文件` : ''}）`}
      description="在浏览器本地完成压缩、转 WebP、封面画幅裁剪、水印与 EXIF 隐私抹除后再上传。"
      footer={
        <div className="flex w-full items-center justify-between gap-2">
          <button
            type="button"
            className="ui-btn text-xs"
            disabled={exporting}
            onClick={() => {
              if (files) onUploadProcessed(files)
              onClose()
            }}
          >
            跳过处理，直接传原图
          </button>
          <div className="flex items-center gap-2">
            <button type="button" className="ui-btn" onClick={onClose}>
              取消
            </button>
            <button
              type="button"
              className="ui-btn ui-btn-primary"
              disabled={exporting || rendering}
              onClick={() => void handleConfirm()}
            >
              {exporting ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Upload className="h-3.5 w-3.5" />}
              {exporting ? '处理中…' : `处理并上传 (${files?.length || 0})`}
            </button>
          </div>
        </div>
      }
    >
      <div className="grid grid-cols-1 gap-4 md:grid-cols-12">
        {/* Left: live canvas preview */}
        <div className="space-y-2.5 md:col-span-7">
          <div className="relative flex aspect-[16/10] w-full items-center justify-center overflow-hidden rounded-xl border border-hairline-soft bg-surface-strong">
            {preview ? (
              <img src={preview.url} alt={currentFile?.name || ''} className="max-h-full max-w-full object-contain" />
            ) : (
              <Loader2 className="h-5 w-5 animate-spin text-muted" />
            )}
            {rendering && (
              <span className="absolute right-2 top-2 rounded bg-black/65 px-2 py-0.5 text-[10px] text-white">实时预览…</span>
            )}
          </div>

          {currentFile && preview && (
            <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-hairline-soft bg-surface px-3 py-2 text-xs">
              <div className="flex items-center gap-2">
                <span className="font-mono text-muted">{formatBytes(currentFile.size)}</span>
                <span>→</span>
                <span className="font-mono font-semibold text-ink">{formatBytes(preview.size)}</span>
                <span
                  className={`rounded px-1.5 py-0.5 text-[10.5px] font-medium ${
                    savingsPct >= 0 ? 'bg-emerald-500/15 text-emerald-600' : 'bg-amber-500/15 text-amber-600'
                  }`}
                >
                  {savingsPct >= 0 ? `节省 ${savingsPct}%` : `增大 ${Math.abs(savingsPct)}%`}
                </span>
              </div>
              <div className="flex items-center gap-2 text-[11px] text-muted">
                <span>
                  {preview.width} × {preview.height}
                </span>
                <span className="flex items-center gap-1 text-emerald-600">
                  <ShieldCheck className="h-3.5 w-3.5" /> 已抹除 EXIF
                </span>
              </div>
            </div>
          )}

          {imageFiles.length > 1 && (
            <div className="flex items-center gap-1.5 overflow-x-auto pb-1">
              {imageFiles.map((f, idx) => (
                <button
                  key={f.name + idx}
                  type="button"
                  onClick={() => setActiveIdx(idx)}
                  className={`shrink-0 rounded-md border px-2 py-1 text-[11px] ${
                    idx === activeIdx ? 'border-primary bg-primary-soft text-primary font-medium' : 'border-hairline-soft bg-surface text-muted'
                  }`}
                >
                  {idx + 1}. {f.name.slice(0, 18)}
                </button>
              ))}
            </div>
          )}
        </div>

        {/* Right: controls */}
        <div className="space-y-3 md:col-span-5">
          <Field label="输出格式与压缩">
            <div className="grid grid-cols-3 gap-1.5">
              {(
                [
                  ['webp', 'WebP'],
                  ['jpeg', 'JPEG'],
                  ['keep', '保持原格式'],
                ] as const
              ).map(([id, label]) => (
                <button
                  key={id}
                  type="button"
                  onClick={() => updatePrefs({ format: id })}
                  className={`rounded-md border px-2 py-1.5 text-xs ${
                    prefs.format === id ? 'border-primary bg-primary-soft font-medium text-primary' : 'border-hairline-soft text-body'
                  }`}
                >
                  {label}
                </button>
              ))}
            </div>
            <div className="mt-2 flex items-center gap-2 text-xs">
              <Sliders className="h-3.5 w-3.5 shrink-0 text-muted" />
              <span className="shrink-0 text-muted">质量</span>
              <input
                type="range"
                min={60}
                max={95}
                step={1}
                value={Math.round(prefs.quality * 100)}
                onChange={(e) => updatePrefs({ quality: Number(e.target.value) / 100 })}
                className="flex-1"
              />
              <span className="w-9 text-right font-mono text-ink">{Math.round(prefs.quality * 100)}%</span>
            </div>
          </Field>

          <Field label="封面画幅裁剪">
            <div className="flex flex-wrap gap-1.5">
              {(
                [
                  ['original', '原比例'],
                  ['16:9', '16:9 横封面'],
                  ['9:16', '9:16 竖屏'],
                  ['3:4', '3:4 小红书'],
                  ['1:1', '1:1 方图'],
                ] as const
              ).map(([id, label]) => (
                <button
                  key={id}
                  type="button"
                  onClick={() => updatePrefs({ aspect: id })}
                  className={`flex items-center gap-1 rounded-md border px-2 py-1 text-[11.5px] ${
                    prefs.aspect === id ? 'border-primary bg-primary-soft font-medium text-primary' : 'border-hairline-soft text-body'
                  }`}
                >
                  {id !== 'original' && <Crop className="h-3 w-3" />}
                  {label}
                </button>
              ))}
            </div>
            {prefs.aspect !== 'original' && (
              <div className="mt-2 grid grid-cols-2 gap-2 text-[11px] text-muted">
                <label className="flex items-center gap-1.5">
                  水平
                  <input type="range" min={0} max={100} value={Math.round(focusX * 100)} onChange={(e) => setFocusX(Number(e.target.value) / 100)} className="w-full" />
                </label>
                <label className="flex items-center gap-1.5">
                  垂直
                  <input type="range" min={0} max={100} value={Math.round(focusY * 100)} onChange={(e) => setFocusY(Number(e.target.value) / 100)} className="w-full" />
                </label>
              </div>
            )}
          </Field>

          <Field label="最大宽度限制">
            <select
              className="ui-input text-xs"
              value={prefs.maxWidth}
              onChange={(e) => updatePrefs({ maxWidth: Number(e.target.value) })}
            >
              <option value={0}>保持原始分辨率</option>
              <option value={2560}>不超过 2560 px (2K)</option>
              <option value={1920}>不超过 1920 px (1080p)</option>
              <option value={1280}>不超过 1280 px (720p)</option>
            </select>
          </Field>

          <Field label="文字水印（可选）">
            <div className="space-y-2">
              <div className="relative">
                <Wand2 className="pointer-events-none absolute left-2.5 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-muted" />
                <input
                  className="ui-input pl-8 text-xs"
                  value={prefs.watermarkText}
                  onChange={(e) => updatePrefs({ watermarkText: e.target.value })}
                  placeholder="留空不加水印，如 @MyChannel"
                />
              </div>
              {prefs.watermarkText.trim() && (
                <div className="flex items-center gap-2 text-xs">
                  <select
                    className="ui-input w-24 text-xs"
                    value={prefs.watermarkPos}
                    onChange={(e) => updatePrefs({ watermarkPos: e.target.value as WatermarkPos })}
                  >
                    <option value="br">右下角</option>
                    <option value="bl">左下角</option>
                    <option value="tile">斜向平铺</option>
                  </select>
                  <input
                    type="range"
                    min={10}
                    max={80}
                    value={Math.round(prefs.watermarkOpacity * 100)}
                    onChange={(e) => updatePrefs({ watermarkOpacity: Number(e.target.value) / 100 })}
                    className="flex-1"
                  />
                  <span className="w-8 text-right font-mono text-[11px] text-muted">{Math.round(prefs.watermarkOpacity * 100)}%</span>
                </div>
              )}
            </div>
          </Field>
        </div>
      </div>
    </Dialog>
  )
}
