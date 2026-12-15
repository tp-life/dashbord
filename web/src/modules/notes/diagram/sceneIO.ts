import { exportToSvg, serializeAsJSON } from '@excalidraw/excalidraw'
import type { NonDeletedExcalidrawElement } from '@excalidraw/excalidraw/element/types'
import type { AppState, BinaryFileData, BinaryFiles } from '@excalidraw/excalidraw/types'
import { compressDiagramImage, estimateDataUrlBytes, MAX_DIAGRAM_IMAGE_BYTES } from './imageCompress'

const MAX_PREVIEW_CHARS = 1000 * 1024 // the server refuses previews over 1 MiB

const RASTER = /^data:image\/(png|jpeg|webp);base64,/

async function shrink(file: BinaryFileData, total: number): Promise<BinaryFileData> {
  if (RASTER.test(file.dataURL) && estimateDataUrlBytes(file.dataURL) <= MAX_DIAGRAM_IMAGE_BYTES) return file
  // Also rasterizes SVG and GIF images, which the published preview does not allow.
  const blob = await (await fetch(file.dataURL)).blob()
  const out = await compressDiagramImage(blob, total)
  const mimeType = out.dataUrl.slice(5, out.dataUrl.indexOf(';'))
  return { ...file, dataURL: out.dataUrl, mimeType } as BinaryFileData
}

/** The images the elements use, compressed so the board fits the database and sync limits. */
export async function usedFiles(elements: readonly NonDeletedExcalidrawElement[], files: BinaryFiles): Promise<BinaryFiles> {
  const out: BinaryFiles = {}
  let total = 0
  for (const el of elements) {
    if (el.type !== 'image' || !el.fileId || out[el.fileId] || !files[el.fileId]) continue
    const f = await shrink(files[el.fileId], total)
    total += estimateDataUrlBytes(f.dataURL)
    out[el.fileId] = f
  }
  return out
}

export function sceneJSON(elements: readonly NonDeletedExcalidrawElement[], appState: AppState, files: BinaryFiles): string {
  const doc = JSON.parse(serializeAsJSON(elements, appState, files, 'local'))
  doc.source = 'dashbord' // not this machine's address
  return JSON.stringify(doc)
}

async function downscale(files: BinaryFiles, max: number): Promise<BinaryFiles> {
  const out: BinaryFiles = {}
  for (const [id, f] of Object.entries(files)) {
    const img = new Image()
    img.src = f.dataURL
    await img.decode()
    const k = Math.min(1, max / Math.max(img.naturalWidth, img.naturalHeight))
    const canvas = document.createElement('canvas')
    canvas.width = Math.max(1, Math.round(img.naturalWidth * k))
    canvas.height = Math.max(1, Math.round(img.naturalHeight * k))
    canvas.getContext('2d')!.drawImage(img, 0, 0, canvas.width, canvas.height)
    out[id] = { ...f, dataURL: canvas.toDataURL('image/webp', 0.6) } as BinaryFileData
  }
  return out
}

/** Static SVG shown in the note and published pages; always light, the note inverts it in dark themes. */
export async function previewSVG(
  elements: readonly NonDeletedExcalidrawElement[],
  appState: AppState,
  files: BinaryFiles,
): Promise<{ svg: string; width: number; height: number }> {
  if (!elements.length) return { svg: '', width: 0, height: 0 }
  const bg = appState.viewBackgroundColor
  const render = (f: BinaryFiles, skipInliningFonts?: true) =>
    exportToSvg({
      elements,
      appState: { exportBackground: !!bg && bg !== '#ffffff' && bg !== 'transparent', viewBackgroundColor: bg, exportWithDarkMode: false },
      files: f,
      exportPadding: 16,
      skipInliningFonts,
    })
  let node = await render(files)
  let svg = node.outerHTML
  for (const max of [900, 480, 240]) {
    if (svg.length <= MAX_PREVIEW_CHARS || !Object.keys(files).length) break
    node = await render(await downscale(files, max))
    svg = node.outerHTML
  }
  if (svg.length > MAX_PREVIEW_CHARS) svg = (await render({}, true)).outerHTML
  return { svg, width: Math.round(Number(node.getAttribute('width')) || 0), height: Math.round(Number(node.getAttribute('height')) || 0) }
}
