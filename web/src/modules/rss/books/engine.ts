import type { BookAnnotation } from './api'
import type { RemoteFile } from './remoteFile'
import type { SpeechAnchor, SpeechSource } from '../listen/narrator'
import type { TapSide } from './tap'

// Shared contract between the book reader UI and the two rendering engines (EPUB via foliate-js,
// PDF via pdfjs-dist). Locators are opaque strings: an EPUB CFI, or JSON {page, y} / {page, rects}
// for PDFs. Every coordinate handed to the UI is in viewport (client) pixels.

export interface Loc {
  locator: string
  percent: number
  chapter: string
  pageLabel: string
}

export interface SelInfo {
  text: string
  locator: string
  pos: number
  chapter: string
  pageLabel: string
  prefix: string
  suffix: string
  rect: { left: number; top: number; bottom: number; width: number }
}

export interface TocItem {
  label: string
  target: string
  depth: number
}

export interface SearchHit {
  locator: string
  chapter: string
  pre: string
  match: string
  post: string
}

export type BookFont = 'default' | 'serif' | 'sans'

export interface Typography {
  fontSize: number // percent, 100 = book default
  lineHeight: number
  theme: 'light' | 'sepia' | 'dark'
  font: BookFont
  flow: 'paginated' | 'scrolled'
  width: number // max inline size in px (620 窄 / 760 中 / 1100 双栏)
  /** PDF zoom (1 = fit width). */
  zoom: number
  // Page-turn habits, kept with the rest of the typography in localStorage: per device and not synced
  // (a phone and a desktop want different settings).
  /** Clicking the left / right side of the page turns it. */
  tapTurn: boolean
  /** Slide between pages (off as well when the system asks for reduced motion). */
  turnMotion: boolean
}

export const prefersReducedMotion = () => window.matchMedia?.('(prefers-reduced-motion: reduce)').matches ?? false

export const DEFAULT_TYPOGRAPHY: Typography = { fontSize: 100, lineHeight: 1.7, theme: 'light', font: 'default', flow: 'paginated', width: 760, zoom: 1, tapTurn: true, turnMotion: true }

export interface BookThemeSpec {
  bg: string
  stage: string
  fg: string
  muted: string
  border: string
  chrome: string
  track: string
  accent: string
  pillBg: string
  link: string
  quoteBg: string
  quoteBorder: string
  selection: string
  shadow: string
  label: string
}

export const THEMES: Record<Typography['theme'], BookThemeSpec> = {
  light: {
    bg: '#ffffff',
    stage: '#f3f5f9',
    fg: '#1f2532',
    muted: '#64748b',
    border: 'rgba(15, 23, 42, 0.08)',
    chrome: 'rgba(255, 255, 255, 0.90)',
    track: 'rgba(15, 23, 42, 0.11)',
    accent: '#3b6cf6',
    pillBg: 'rgba(15, 23, 42, 0.055)',
    link: '#2563eb',
    quoteBg: 'rgba(15, 23, 42, 0.03)',
    quoteBorder: 'rgba(59, 108, 246, 0.36)',
    selection: 'rgba(59, 108, 246, 0.24)',
    shadow: '0 1px 2px rgba(15, 23, 42, 0.04), 0 12px 32px -12px rgba(15, 23, 42, 0.10)',
    label: '纸白',
  },
  sepia: {
    bg: '#f7f1e3',
    stage: '#ebe3d0',
    fg: '#3c3024',
    muted: '#7a6855',
    border: 'rgba(92, 69, 44, 0.14)',
    chrome: 'rgba(247, 241, 227, 0.92)',
    track: 'rgba(92, 69, 44, 0.15)',
    accent: '#b46927',
    pillBg: 'rgba(92, 69, 44, 0.075)',
    link: '#9a5216',
    quoteBg: 'rgba(92, 69, 44, 0.045)',
    quoteBorder: 'rgba(180, 105, 39, 0.42)',
    selection: 'rgba(180, 105, 39, 0.24)',
    shadow: '0 1px 2px rgba(60, 48, 36, 0.06), 0 12px 32px -12px rgba(60, 48, 36, 0.12)',
    label: '护眼',
  },
  dark: {
    bg: '#171a21',
    stage: '#0f1218',
    fg: '#d8dee9',
    muted: '#8491a6',
    border: 'rgba(255, 255, 255, 0.08)',
    chrome: 'rgba(23, 26, 33, 0.92)',
    track: 'rgba(255, 255, 255, 0.13)',
    accent: '#6b96ff',
    pillBg: 'rgba(255, 255, 255, 0.07)',
    link: '#8ab4f8',
    quoteBg: 'rgba(255, 255, 255, 0.04)',
    quoteBorder: 'rgba(107, 150, 255, 0.42)',
    selection: 'rgba(107, 150, 255, 0.28)',
    shadow: '0 1px 2px rgba(0, 0, 0, 0.35), 0 16px 40px -12px rgba(0, 0, 0, 0.55)',
    label: '夜间',
  },
}

export interface EngineEvents {
  onRelocate: (l: Loc) => void
  onSelect: (s: SelInfo | null) => void
  onAnnotationClick: (id: string, rect: SelInfo['rect']) => void
  /** Any page turn / scroll the user made (reading-time heartbeat). */
  onActivity: (pageTurn: boolean) => void
  onKey: (e: KeyboardEvent) => void
  /** A press inside the book frame (EPUB iframe): page-level listeners never see it, so popups close through this. */
  onDismiss?: () => void
  /** A click on the left / right side of the page that nothing else wanted. */
  onTap?: (side: TapSide) => void
  /** A selection, note box or menu is open: the next press only closes it. */
  isBusy?: () => boolean
  /** A page turn went nowhere: this is the first / last page. */
  onEdge?: (edge: 'start' | 'end') => void
  /** The table of contents, when it was not ready on opening (OpenedBook.tocPending). */
  onToc?: (toc: TocItem[]) => void
}

export interface OpenedBook {
  title: string
  author: string
  language: string
  publisher: string
  pages: number
  toc: TocItem[]
  /** toc is still being read; it arrives through EngineEvents.onToc. */
  tocPending?: boolean
}

export interface ReaderEngine {
  open(file: RemoteFile, name: string, initial?: string): Promise<OpenedBook>
  /** Closes the page. A speech source still in use keeps reading the book's text until disposed. */
  destroy(): void
  goTo(locator: string): Promise<void>
  goToFraction(f: number): Promise<void>
  next(): Promise<void>
  prev(): Promise<void>
  setAnnotations(list: BookAnnotation[]): void
  /** Briefly emphasise an annotation after jumping to it. */
  flash?(a: BookAnnotation): void
  search(q: string, onHit: (h: SearchHit) => void, signal: AbortSignal): Promise<void>
  clearSearch(): void
  /** Text near the reading position, for AI 伴读. */
  contextText(): Promise<{ chapter: string; text: string }>
  setTypography(t: Typography): void
  cover(): Promise<Blob | null>
  clearSelection(): void
  /** Locator of the current position (for bookmarks). */
  current(): Loc | null
  /** 听书: reads the book aloud from the current position (or from a selection), following page by page. */
  speech(meta: { key: string; title: string }, from?: SelInfo): SpeechSource
  /** The same, starting at a sentence read while the book was closed. */
  resumeSpeech(meta: { key: string; title: string }, at: SpeechAnchor): SpeechSource
}

/** Shrinks an image blob to a small JPEG data URL (≤ ~48 KB) for the synced cover. */
export async function coverDataURL(blob: Blob, maxW = 240): Promise<string> {
  const bmp = await createImageBitmap(blob)
  const scale = Math.min(1, maxW / bmp.width)
  const c = document.createElement('canvas')
  c.width = Math.max(1, Math.round(bmp.width * scale))
  c.height = Math.max(1, Math.round(bmp.height * scale))
  c.getContext('2d')!.drawImage(bmp, 0, 0, c.width, c.height)
  bmp.close()
  for (const q of [0.78, 0.6, 0.45, 0.3]) {
    const url = c.toDataURL('image/jpeg', q)
    if (url.length <= 60_000) return url
  }
  return ''
}

// ---------------------------------------------------------------- EPUB content sanitizer

const CSP = "script-src 'none'; object-src 'none'; frame-src 'none'; child-src 'none'; worker-src 'none'; base-uri 'none'; form-action 'none'"
const DROP = 'script,iframe,frame,frameset,object,embed,applet,base,noscript,portal'
const XHTML_NS = 'http://www.w3.org/1999/xhtml'

/**
 * Book sections are rendered in same-origin iframes (foliate-js needs allow-same-origin and
 * allow-scripts for events), so untrusted EPUB content must never run script: drop script-capable
 * elements, event handlers, javascript: / data:text URLs and meta refresh, and add a CSP meta tag
 * as a second line of defence.
 */
export function sanitizeBookDocument(data: string, type: string): string {
  const isHTML = type === 'text/html'
  const isXML = type === 'application/xhtml+xml' || type === 'image/svg+xml' || type.endsWith('+xml')
  if (!isHTML && !isXML) return data
  let doc = new DOMParser().parseFromString(data, (isHTML ? 'text/html' : type) as DOMParserSupportedType)
  let html = isHTML
  if (doc.querySelector('parsererror')) {
    doc = new DOMParser().parseFromString(data, 'text/html')
    html = true
  }
  for (const el of Array.from(doc.querySelectorAll(DROP))) el.remove()
  for (const el of Array.from(doc.getElementsByTagName('*'))) {
    const name = el.localName.toLowerCase()
    if (name === 'meta' && (el.getAttribute('http-equiv') || '').toLowerCase() === 'refresh') {
      el.remove()
      continue
    }
    if ((name === 'animate' || name === 'set' || name === 'animatetransform') && /href/i.test(el.getAttribute('attributeName') || '')) {
      el.remove()
      continue
    }
    for (const attr of Array.from(el.attributes)) {
      const n = attr.name.toLowerCase()
      const v = attr.value.replace(/[\s\u0000-\u001f]+/g, '').toLowerCase()
      if (n.startsWith('on') || n === 'formaction' || n === 'srcdoc') el.removeAttribute(attr.name)
      else if (/(^|:)(href|src|action|data|poster|background)$/.test(n) && (v.startsWith('javascript:') || v.startsWith('vbscript:') || v.startsWith('data:text/html') || v.startsWith('data:application/xhtml'))) {
        el.removeAttribute(attr.name)
      } else if (/(^|:)href$/.test(n) && name === 'a' && v.startsWith('data:')) {
        // A data: document opened from a link would run in a fresh context; images keep data: SVG.
        el.removeAttribute(attr.name)
      }
    }
  }
  const root = doc.documentElement
  if (root && root.localName.toLowerCase() === 'html') {
    let head = doc.querySelector('head')
    if (!head) {
      head = html ? doc.createElement('head') : doc.createElementNS(XHTML_NS, 'head')
      root.insertBefore(head, root.firstChild)
    }
    const meta = html ? doc.createElement('meta') : doc.createElementNS(XHTML_NS, 'meta')
    meta.setAttribute('http-equiv', 'Content-Security-Policy')
    meta.setAttribute('content', CSP)
    head.insertBefore(meta, head.firstChild)
  }
  if (html) return '<!DOCTYPE html>\n' + doc.documentElement.outerHTML
  return new XMLSerializer().serializeToString(doc)
}

/** Text context around a range inside its document (for the portable text-quote anchor). */
export function rangeContext(range: Range, n = 40): { prefix: string; suffix: string; offset: number; total: number } {
  const doc = range.startContainer.ownerDocument
  const body = doc?.body || doc?.documentElement
  if (!doc || !body) return { prefix: '', suffix: '', offset: 0, total: 1 }
  const before = doc.createRange()
  before.setStart(body, 0)
  before.setEnd(range.startContainer, range.startOffset)
  const after = doc.createRange()
  after.setStart(range.endContainer, range.endOffset)
  after.setEnd(body, body.childNodes.length)
  const pre = before.toString().replace(/\s+/g, ' ')
  const post = after.toString().replace(/\s+/g, ' ')
  return { prefix: pre.slice(-n), suffix: post.slice(0, n), offset: pre.length, total: Math.max(1, pre.length + range.toString().length + post.length) }
}
