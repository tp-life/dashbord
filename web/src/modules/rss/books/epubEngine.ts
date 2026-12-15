import type { BookAnnotation } from './api'
import { annColor } from './api'
import { rangeContext, sanitizeBookDocument, THEMES, type EngineEvents, type Loc, type OpenedBook, type ReaderEngine, type SearchHit, type TocItem, type Typography } from './engine'
import type { FoliateBook, FoliateTocItem, View } from '../../../vendor/foliate-js/view.js'

// EPUB (and other reflowable formats foliate-js reads) rendered by <foliate-view>.

const SEARCH_PREFIX = 'foliate-search:'

const str = (x: unknown): string => {
  if (!x) return ''
  if (typeof x === 'string') return x
  if (Array.isArray(x)) return x.map(str).filter(Boolean).join('、')
  if (typeof x === 'object') {
    const o = x as Record<string, unknown>
    if ('name' in o) return str(o.name)
    const v = Object.values(o)[0]
    return str(v)
  }
  return String(x)
}

function flattenToc(items: FoliateTocItem[] | undefined, depth = 0, out: TocItem[] = []): TocItem[] {
  for (const it of items || []) {
    out.push({ label: (it.label || '').trim() || '（无标题）', target: it.href, depth })
    if (it.subitems?.length) flattenToc(it.subitems, depth + 1, out)
  }
  return out
}

const bookCSS = (t: Typography) => {
  const th = THEMES[t.theme]
  return `
    @namespace epub "http://www.idpf.org/2007/ops";
    html { color-scheme: ${t.theme === 'dark' ? 'dark' : 'light'}; background: ${th.bg} !important; color: ${th.fg} !important; font-size: ${t.fontSize}% !important; }
    body { background: transparent !important; color: inherit !important; }
    p, li, blockquote, dd, div { line-height: ${t.lineHeight} !important; }
    p, li, blockquote, dd { text-align: justify; hanging-punctuation: allow-end last; widows: 2; }
    [align="left"] { text-align: left; } [align="right"] { text-align: right; } [align="center"] { text-align: center; }
    pre { white-space: pre-wrap !important; }
    a:link { color: ${t.theme === 'dark' ? '#8ab4f8' : '#2563eb'}; }
    img, svg { max-width: 100%; height: auto; }
    ${t.theme === 'dark' ? 'img { filter: brightness(.85); }' : ''}
    aside[epub|type~="footnote"], aside[epub|type~="endnote"], aside[epub|type~="note"], aside[epub|type~="rearnote"] { display: none; }
    ::selection { background: rgba(37, 99, 235, .28); }
  `
}

export class EpubEngine implements ReaderEngine {
  private view: View | null = null
  private book: FoliateBook | null = null
  private anns = new Map<string, BookAnnotation>() // by CFI
  private last: Loc | null = null
  private lastRange: Range | null = null
  private lastIndex = 0
  private typo: Typography | null = null

  constructor(
    private host: HTMLElement,
    private ev: EngineEvents,
  ) {}

  async open(file: Blob, name: string, initial?: string): Promise<OpenedBook> {
    await import('../../../vendor/foliate-js/view.js')
    const { makeBook } = await import('../../../vendor/foliate-js/view.js')
    const { Overlayer } = await import('../../../vendor/foliate-js/overlayer.js')
    const book = await makeBook(new File([file], name || 'book.epub', { type: file.type }))
    // Untrusted content: sanitize every document before foliate turns it into a blob: URL.
    book.transformTarget?.addEventListener('data', (e: Event) => {
      const d = (e as CustomEvent).detail as { data: unknown; type: string; name: string }
      d.data = Promise.resolve(d.data)
        .then(async (x) => {
          const type = await Promise.resolve(d.type)
          return typeof x === 'string' ? sanitizeBookDocument(x, String(type || '')) : x
        })
        .catch((err) => {
          console.error('书籍资源加载失败', d.name, err)
          return ''
        })
    })
    this.book = book
    const view = document.createElement('foliate-view') as View
    view.style.cssText = 'display:block;width:100%;height:100%'
    this.host.replaceChildren(view)
    this.view = view
    await view.open(book)

    view.addEventListener('load', (e: Event) => this.onLoad((e as CustomEvent).detail))
    view.addEventListener('relocate', (e: Event) => {
      const d = (e as CustomEvent).detail
      this.lastRange = d.range || null
      this.last = { locator: d.cfi || '', percent: typeof d.fraction === 'number' ? d.fraction : 0, chapter: d.tocItem?.label?.trim() || '', pageLabel: d.pageItem?.label || '' }
      this.ev.onRelocate(this.last)
      this.ev.onActivity(true)
    })
    view.addEventListener('create-overlay', () => {
      for (const cfi of this.anns.keys()) void view.addAnnotation({ value: cfi })
    })
    view.addEventListener('draw-annotation', (e: Event) => {
      const { draw, annotation } = (e as CustomEvent).detail
      const a = this.anns.get(annotation.value)
      if (!a) return
      const c = annColor(a.color)
      if (a.style === 'underline') draw(Overlayer.underline, { color: c.solid, width: 2 })
      else if (a.style === 'squiggly') draw(Overlayer.squiggly, { color: c.solid, width: 2 })
      else draw(Overlayer.highlight, { color: c.solid })
    })
    view.addEventListener('show-annotation', (e: Event) => {
      const { value, range } = (e as CustomEvent).detail
      const a = this.anns.get(value)
      if (a && range) this.ev.onAnnotationClick(a.id, this.clientRect(range))
    })
    view.addEventListener('external-link', (e: Event) => {
      // Open http(s) links in a new tab, never anything else.
      e.preventDefault()
      const href = String((e as CustomEvent).detail?.href_ || '')
      if (/^https?:\/\//i.test(href)) window.open(href, '_blank', 'noopener,noreferrer')
    })
    if (this.typo) this.setTypography(this.typo)
    await view.init({ lastLocation: initial || undefined, showTextStart: !initial })

    const md = book.metadata || {}
    const lang = Array.isArray(md.language) ? md.language[0] : md.language
    return {
      title: str(md.title),
      author: str(md.author),
      language: lang || '',
      publisher: str(md.publisher),
      pages: 0,
      toc: flattenToc(book.toc),
    }
  }

  private frameOffset(doc: Document): { x: number; y: number } {
    const fe = doc.defaultView?.frameElement as HTMLElement | null
    const r = fe?.getBoundingClientRect()
    return { x: r?.left || 0, y: r?.top || 0 }
  }

  private clientRect(range: Range) {
    const r = range.getBoundingClientRect()
    const o = this.frameOffset(range.startContainer.ownerDocument!)
    return { left: r.left + o.x, top: r.top + o.y, bottom: r.bottom + o.y, width: r.width }
  }

  private onLoad({ doc, index }: { doc: Document; index: number }) {
    const report = () => {
      setTimeout(() => {
        const sel = doc.getSelection()
        const text = sel?.toString().trim() || ''
        if (!sel || !text || sel.rangeCount === 0) return this.ev.onSelect(null)
        const range = sel.getRangeAt(0)
        const view = this.view
        if (!view) return
        let locator = ''
        try {
          locator = view.getCFI(index, range)
        } catch {
          return this.ev.onSelect(null)
        }
        const ctx = rangeContext(range)
        const fr = view.getSectionFractions()
        const start = fr[index] ?? 0
        const end = fr[index + 1] ?? 1
        const pos = Math.min(1, Math.max(0, start + (end - start) * (ctx.offset / ctx.total)))
        const prog = view.getProgressOf(index, range)
        this.ev.onSelect({
          text: text.slice(0, 4000),
          locator,
          pos,
          chapter: prog.tocItem?.label?.trim() || this.last?.chapter || '',
          pageLabel: prog.pageItem?.label || '',
          prefix: ctx.prefix,
          suffix: ctx.suffix,
          rect: this.clientRect(range),
        })
      }, 0)
    }
    doc.addEventListener('pointerup', report)
    doc.addEventListener('keyup', (e) => {
      if (e.shiftKey) report()
    })
    doc.addEventListener('pointerdown', () => {
      this.ev.onSelect(null)
      this.ev.onDismiss?.()
    })
    doc.addEventListener('keydown', (e) => this.ev.onKey(e))
    doc.addEventListener('wheel', () => this.ev.onActivity(false), { passive: true })
    this.lastIndex = index
  }

  destroy() {
    try {
      this.view?.close()
    } catch {
      // ignore
    }
    this.view?.remove()
    this.view = null
    this.book = null
  }

  async goTo(locator: string) {
    if (!this.view || !locator) return
    if (locator.startsWith('{')) return // a PDF locator (book changed format) — ignore
    await this.view.goTo(locator)
  }
  async goToFraction(f: number) {
    await this.view?.goToFraction(Math.min(1, Math.max(0, f)))
  }
  async next() {
    await this.view?.goRight()
  }
  async prev() {
    await this.view?.goLeft()
  }

  setAnnotations(list: BookAnnotation[]) {
    const view = this.view
    const next = new Map<string, BookAnnotation>()
    for (const a of list) if (a.kind === 'highlight' && a.locator.startsWith('epubcfi(')) next.set(a.locator, a)
    if (view) {
      for (const [cfi, a] of this.anns) {
        const n = next.get(cfi)
        if (!n || n.color !== a.color || n.style !== a.style) void view.deleteAnnotation({ value: cfi })
      }
    }
    const prev = this.anns
    this.anns = next
    if (view) {
      for (const [cfi, a] of next) {
        const p = prev.get(cfi)
        if (!p || p.color !== a.color || p.style !== a.style) void view.addAnnotation({ value: cfi })
      }
    }
  }

  async search(q: string, onHit: (h: SearchHit) => void, signal: AbortSignal) {
    const view = this.view
    if (!view) return
    for await (const r of view.search({ query: q })) {
      if (signal.aborted) break
      if (r === 'done') break
      if (r?.subitems) {
        for (const s of r.subitems) onHit({ locator: s.cfi, chapter: r.label || '', pre: s.excerpt?.pre || '', match: s.excerpt?.match || '', post: s.excerpt?.post || '' })
      }
    }
  }

  clearSearch() {
    this.view?.clearSearch()
  }

  async contextText() {
    const view = this.view
    const chapter = this.last?.chapter || ''
    if (!view) return { chapter, text: '' }
    const contents = view.renderer.getContents()
    const doc = contents[0]?.doc
    const body = doc?.body
    if (!body) return { chapter, text: '' }
    const text = (body.innerText || body.textContent || '').replace(/\n{3,}/g, '\n\n')
    // Centre a 30k-character window on the reading position.
    let at = 0
    if (this.lastRange && this.lastRange.startContainer.ownerDocument === doc) at = rangeContext(this.lastRange).offset
    const start = Math.max(0, Math.min(at - 10000, text.length - 30000))
    return { chapter, text: text.slice(start, start + 30000) }
  }

  setTypography(t: Typography) {
    this.typo = t
    const r = this.view?.renderer
    if (!r) return
    r.setAttribute('flow', t.flow)
    r.setAttribute('max-inline-size', `${t.width}px`)
    r.setAttribute('gap', '6%')
    r.setAttribute('margin', '40px')
    r.setAttribute('max-column-count', t.width >= 900 ? '2' : '1')
    r.setStyles?.(bookCSS(t))
    this.host.style.background = THEMES[t.theme].bg
  }

  async cover() {
    try {
      return (await this.book?.getCover?.()) || null
    } catch {
      return null
    }
  }

  clearSelection() {
    this.view?.deselect()
  }

  current() {
    return this.last
  }

  flash(a: BookAnnotation) {
    // Selecting the range shows where the annotation is after a jump.
    const view = this.view as unknown as { select?: (t: string) => Promise<void> } | null
    if (a.locator.startsWith('epubcfi(')) void view?.select?.(a.locator)
  }
}

export { SEARCH_PREFIX }
