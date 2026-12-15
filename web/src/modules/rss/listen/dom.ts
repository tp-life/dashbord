import type { SpeechAnchor, Utterance } from './narrator'
import { blockPause, CHUNK_PAUSE, chunkSpans, detectLang, hasWords, sentenceSpans, speakable, type Lang } from './text'

// Reading a rendered HTML document (an article body, an EPUB section) aloud: find its paragraphs
// in order, cut each into sentence chunks and keep a DOM Range per chunk for the highlight.

type BlockKind = 'heading' | 'para' | 'item' | 'quote'

export interface DomBlock {
  el: Element
  kind: BlockKind
}

const BLOCK_SEL = 'p,h1,h2,h3,h4,h5,h6,li,blockquote,dd,dt,figcaption,td,th,div,section,article,aside,header,footer,main'
const SKIP_SEL = 'pre,script,style,noscript,svg,math,nav,rt,rp,table caption,button,select,textarea,[aria-hidden="true"],[hidden]'
// Footnote references are not read: "这是一句话1" sounds broken.
const NOTE_SEL = 'sup,a[role="doc-noteref"],a[epub\\:type~="noteref"],.footnote-ref,.footnote-backref'

function kindOf(el: Element): BlockKind {
  const t = el.localName
  if (/^h[1-6]$/.test(t)) return 'heading'
  if (t === 'li' || t === 'dt' || t === 'dd' || t === 'td' || t === 'th') return 'item'
  if (el.closest('blockquote')) return 'quote'
  return 'para'
}

/** Leaf text blocks of root in document order (a blockquote's paragraphs, not the blockquote). */
export function collectBlocks(root: Element): DomBlock[] {
  const out: DomBlock[] = []
  for (const el of Array.from(root.querySelectorAll(BLOCK_SEL))) {
    if (el.closest(SKIP_SEL)) continue
    if (el.querySelector(BLOCK_SEL)) {
      // A container: only read if it also has loose text of its own (EPUB divs often do).
      const loose = Array.from(el.childNodes).some((n) => n.nodeType === Node.TEXT_NODE && (n.textContent || '').trim().length > 1)
      if (!loose) continue
    }
    if (!hasWords(el.textContent || '')) continue
    out.push({ el, kind: kindOf(el) })
  }
  return out
}

interface TextMap {
  text: string
  nodes: { node: Text; start: number }[]
}

function textMap(block: Element, nested: boolean): TextMap {
  const doc = block.ownerDocument
  const walker = doc.createTreeWalker(block, NodeFilter.SHOW_TEXT, {
    acceptNode(n) {
      const p = n.parentElement
      if (!p) return NodeFilter.FILTER_REJECT
      if (p.closest(SKIP_SEL) || p.closest(NOTE_SEL)) return NodeFilter.FILTER_REJECT
      // For a container block, only its own loose text (children blocks are read separately).
      if (nested) {
        const owner = p.closest(BLOCK_SEL)
        if (owner && owner !== block) return NodeFilter.FILTER_REJECT
      }
      return NodeFilter.FILTER_ACCEPT
    },
  })
  const nodes: TextMap['nodes'] = []
  let text = ''
  for (let n = walker.nextNode(); n; n = walker.nextNode()) {
    nodes.push({ node: n as Text, start: text.length })
    text += (n as Text).data
  }
  return { text, nodes }
}

function rangeFor(map: TextMap, start: number, end: number): Range | null {
  const loc = (off: number, isEnd: boolean) => {
    for (let i = map.nodes.length - 1; i >= 0; i--) {
      const { node, start: s } = map.nodes[i]
      if (off > s || (off === s && !isEnd) || (off === s && i === 0)) return { node, offset: Math.min(node.data.length, off - s) }
    }
    return null
  }
  // Trim surrounding whitespace so the highlight hugs the words.
  while (start < end && /\s/.test(map.text[start])) start++
  while (end > start && /\s/.test(map.text[end - 1])) end--
  const a = loc(start, false)
  const b = loc(end, true)
  if (!a || !b) return null
  const r = map.nodes[0].node.ownerDocument.createRange()
  try {
    r.setStart(a.node, a.offset)
    r.setEnd(b.node, b.offset)
  } catch {
    return null
  }
  return r
}

/** Character offset of range's start inside a block's text (0 when it lies before the block). */
function offsetIn(map: TextMap, range: Range): number {
  for (const { node, start } of map.nodes) {
    if (node === range.startContainer) return start + range.startOffset
    try {
      // The first text node at or after the selection start.
      if (range.comparePoint(node, 0) >= 0) return start
    } catch {
      return 0
    }
  }
  return map.text.length
}

/** Index of the block that contains (or first follows) range's start, -1 when none. */
export function blockAt(blocks: DomBlock[], range: Range): number {
  return blocks.findIndex((b) => {
    try {
      return range.comparePoint(b.el, b.el.childNodes.length) >= 0
    } catch {
      return false
    }
  })
}

export interface ChunkHooks {
  /** Shows / follows a chunk; return false when its document is no longer displayed. */
  enter: (range: Range | null, block: Element) => boolean | void
  leave: () => void
  where?: () => string
  /** Locates a chunk for a reader opened later; text is the chunk as written. */
  at?: (range: Range | null, block: Element, text: string) => SpeechAnchor | null
}

/** Utterances for one block, each knowing its Range. */
export function blockUtterances(b: DomBlock, hooks: ChunkHooks, fallbackLang?: Lang, startAt?: Range): Utterance[] {
  const map = textMap(b.el, !!b.el.querySelector(BLOCK_SEL))
  if (!map.nodes.length) return []
  const lang = detectLang(map.text) || fallbackLang
  // 从这里听: begin with the sentence the selection starts in.
  let from = 0
  if (startAt) {
    const off = offsetIn(map, startAt)
    if (off > 0) from = (sentenceSpans(map.text).find(([, e]) => e > off) || [0])[0]
  }
  const spans = chunkSpans(map.text.slice(from), lang).map(([s, e]) => [s + from, e + from] as [number, number])
  const out: Utterance[] = []
  spans.forEach(([s, e], i) => {
    const text = speakable(map.text.slice(s, e))
    if (!hasWords(text)) return
    let range: Range | null | undefined
    const rangeOf = () => (range === undefined ? (range = rangeFor(map, s, e)) : range)
    out.push({
      text,
      lang,
      pauseAfter: i === spans.length - 1 ? blockPause(b.kind) : CHUNK_PAUSE,
      where: hooks.where?.(),
      enter: () => hooks.enter(rangeOf(), b.el),
      leave: hooks.leave,
      at: () => hooks.at?.(rangeOf(), b.el, map.text.slice(s, e)) ?? null,
    })
  })
  // A heading read in the same breath as the text after it sounds hurried.
  if (b.kind === 'heading' && out.length) out[out.length - 1].pauseAfter = blockPause('heading')
  return out
}

// ---------------------------------------------------------------- highlight

const HL = 'dashbord-listen'
const STYLE_ID = 'dashbord-listen-style'

/** Marks range as being read (CSS Custom Highlight API; silently nothing where unsupported). */
export function showListenHighlight(range: Range | null, color = 'rgba(250, 204, 21, 0.32)') {
  if (!range) return
  const doc = range.startContainer.ownerDocument
  const win = doc?.defaultView as (Window & typeof globalThis) | null
  const reg = (win?.CSS as unknown as { highlights?: Map<string, unknown> } | undefined)?.highlights
  const H = (win as unknown as { Highlight?: new (...r: Range[]) => unknown } | null)?.Highlight
  if (!doc || !reg || !H) return
  if (!doc.getElementById(STYLE_ID)) {
    const st = doc.createElement('style')
    st.id = STYLE_ID
    st.textContent = `::highlight(${HL}) { background-color: ${color}; color: inherit; }`
    ;(doc.head || doc.documentElement).appendChild(st)
  }
  reg.set(HL, new H(range))
}

export function clearListenHighlight(doc: Document | null | undefined) {
  const reg = (doc?.defaultView?.CSS as unknown as { highlights?: Map<string, unknown> } | undefined)?.highlights
  reg?.delete(HL)
}

/** Index of the first block that ends below `y` (client px) — where the reader's eyes are. */
export function firstVisibleBlock(blocks: DomBlock[], top: number): number {
  for (let i = 0; i < blocks.length; i++) {
    const r = blocks[i].el.getBoundingClientRect()
    if (r.height === 0 && r.width === 0) continue
    if (r.bottom > top + 8) return i
  }
  return 0
}
