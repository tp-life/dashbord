// Anchoring highlights in rendered HTML by their text: the passage with a little of what stands
// before and after it. Shared by the article reader and the 收藏 snapshot reader.

export interface TextAnchor {
  exact: string
  prefix?: string
  suffix?: string
}

const CONTEXT = 32
const norm = (s: string) => s.replace(/\s+/g, ' ')

/** Text nodes of root with a whitespace-collapsed index: norm[i] came from nodes[map[i].n] at map[i].o. */
export function textIndex(root: HTMLElement) {
  const nodes: Text[] = []
  const map: { n: number; o: number }[] = []
  let text = ''
  const walker = document.createTreeWalker(root, NodeFilter.SHOW_TEXT)
  let space = true
  for (let node = walker.nextNode() as Text | null; node; node = walker.nextNode() as Text | null) {
    const v = node.nodeValue || ''
    const ni = nodes.push(node) - 1
    for (let o = 0; o < v.length; o++) {
      const ws = /\s/.test(v[o])
      if (ws && space) continue
      text += ws ? ' ' : v[o]
      map.push({ n: ni, o })
      space = ws
    }
  }
  return { nodes, map, text }
}

export type TextIndex = ReturnType<typeof textIndex>

/** Finds an anchor in the text, choosing among repeats by prefix / suffix: [start, end) or null. */
export function locate(ix: TextIndex, h: TextAnchor): [number, number] | null {
  const exact = norm(h.exact).trim()
  if (!exact) return null
  let best = -1
  let bestScore = -1
  for (let i = ix.text.indexOf(exact); i >= 0; i = ix.text.indexOf(exact, i + 1)) {
    const before = ix.text.slice(Math.max(0, i - CONTEXT * 2), i)
    const after = ix.text.slice(i + exact.length, i + exact.length + CONTEXT * 2)
    let score = 0
    if (h.prefix && before.trimEnd().endsWith(norm(h.prefix).trim().slice(-12))) score += 2
    if (h.suffix && after.trimStart().startsWith(norm(h.suffix).trim().slice(0, 12))) score += 2
    if (score > bestScore) {
      best = i
      bestScore = score
    }
  }
  return best >= 0 ? [best, best + exact.length] : null
}

/** DOM range of a [start, end) slice of the index. */
export function rangeOf(ix: TextIndex, start: number, end: number): Range | null {
  const a = ix.map[start]
  const b = ix.map[end - 1]
  if (!a || !b) return null
  const r = document.createRange()
  r.setStart(ix.nodes[a.n], a.o)
  r.setEnd(ix.nodes[b.n], b.o + 1)
  return r
}

/** Anchor of a range (default: the current selection) inside root. */
export function selectionAnchor(root: HTMLElement, range?: Range, max = 2000): TextAnchor | null {
  if (!range) {
    const s = window.getSelection()
    if (!s || !s.rangeCount) return null
    range = s.getRangeAt(0)
  }
  if (!root.contains(range.commonAncestorContainer)) return null
  const exact = String(range).trim().slice(0, max)
  if (!exact) return null
  const pre = document.createRange()
  pre.selectNodeContents(root)
  pre.setEnd(range.startContainer, range.startOffset)
  const post = document.createRange()
  post.selectNodeContents(root)
  post.setStart(range.endContainer, range.endOffset)
  return { exact, prefix: norm(String(pre)).slice(-CONTEXT), suffix: norm(String(post)).slice(0, CONTEXT) }
}
