export const MAX_DIAGRAM_IMAGE_BYTES = 300 * 1024 // 300 KB per embedded image node
export const MAX_DIAGRAM_TOTAL_IMAGE_BYTES = 1500 * 1024 // 1.5 MB total embedded images per diagram
const MAX_DIMENSION = 1600

export interface CompressedImageResult {
  dataUrl: string
  width: number
  height: number
  bytes: number
}

export function estimateDataUrlBytes(dataUrl: string): number {
  const comma = dataUrl.indexOf(',')
  if (comma < 0) return dataUrl.length
  const b64 = dataUrl.slice(comma + 1)
  return Math.floor((b64.length * 3) / 4)
}

function loadImage(src: string): Promise<HTMLImageElement> {
  return new Promise((resolve, reject) => {
    const img = new Image()
    img.onload = () => resolve(img)
    img.onerror = () => reject(new Error('图片解码失败'))
    img.src = src
  })
}

/** Compresses a pasted/picked raster image into lightweight WebP within quota so diagrams sync cleanly. */
export async function compressDiagramImage(file: Blob, existingTotalBytes = 0): Promise<CompressedImageResult> {
  const srcUrl = URL.createObjectURL(file)
  try {
    const img = await loadImage(srcUrl)
    let w = img.naturalWidth || 320
    let h = img.naturalHeight || 200
    const scale = Math.min(1, MAX_DIMENSION / Math.max(w, h))
    w = Math.max(16, Math.round(w * scale))
    h = Math.max(16, Math.round(h * scale))

    const canvas = document.createElement('canvas')
    const ctx = canvas.getContext('2d')
    if (!ctx) throw new Error('浏览器不支持 Canvas 压缩')

    const qualities = [0.82, 0.68, 0.54, 0.42]
    let curW = w
    let curH = h
    for (let attempt = 0; attempt < 2; attempt++) {
      canvas.width = curW
      canvas.height = curH
      ctx.clearRect(0, 0, curW, curH)
      ctx.drawImage(img, 0, 0, curW, curH)
      for (const q of qualities) {
        let dataUrl = canvas.toDataURL('image/webp', q)
        if (!dataUrl.startsWith('data:image/webp')) {
          dataUrl = canvas.toDataURL('image/jpeg', q)
        }
        const bytes = estimateDataUrlBytes(dataUrl)
        if (bytes <= MAX_DIAGRAM_IMAGE_BYTES) {
          if (existingTotalBytes + bytes > MAX_DIAGRAM_TOTAL_IMAGE_BYTES) {
            throw new Error(`画板内贴图总大小超过 ${(MAX_DIAGRAM_TOTAL_IMAGE_BYTES / 1024 / 1024).toFixed(1)} MB 上限，请改用笔记正文图片块`)
          }
          return { dataUrl, width: curW, height: curH, bytes }
        }
      }
      curW = Math.max(120, Math.round(curW * 0.65))
      curH = Math.max(80, Math.round(curH * 0.65))
    }
    throw new Error(`图片压缩后仍超过 ${Math.round(MAX_DIAGRAM_IMAGE_BYTES / 1024)} KB，请裁剪后重试或改用正文图片块`)
  } finally {
    URL.revokeObjectURL(srcUrl)
  }
}
