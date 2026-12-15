import { convertToExcalidrawElements, exportToCanvas, restoreElements } from '@excalidraw/excalidraw'
import type { ExcalidrawElementSkeleton } from '@excalidraw/excalidraw/data/transform'
import type { ExcalidrawElement } from '@excalidraw/excalidraw/element/types'

/** Loads the glyphs of text in the hand-drawn font. Exporting is the public API that waits for fonts. */
async function loadGlyphs(text: string): Promise<void> {
  const probe = { type: 'text', id: 'probe', x: 0, y: 0, width: 10, height: 10, text, originalText: text, fontSize: 18, fontFamily: 5 }
  const elements = restoreElements([probe] as unknown as ExcalidrawElement[], null)
  await exportToCanvas({ elements: elements as any, files: null, maxWidthOrHeight: 16 }).catch(() => undefined)
}

/** convertToExcalidrawElements measures text right away, so the font must be there first or boxes and
 *  text come out with the fallback font's width. */
export async function convertSkeletons(groups: ExcalidrawElementSkeleton[][]): Promise<ExcalidrawElement[][]> {
  const chars = new Set<string>()
  for (const el of groups.flat() as any[]) for (const ch of `${el.text || ''}${el.label?.text || ''}`) if (ch.trim()) chars.add(ch)
  if (chars.size) await loadGlyphs([...chars].join(''))
  return groups.map((g) => convertToExcalidrawElements(g) as unknown as ExcalidrawElement[])
}
