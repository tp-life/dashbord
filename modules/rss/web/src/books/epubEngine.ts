import type { BookAnnotation } from './api'
import { blockAt, blockUtterances, clearListenHighlight, collectBlocks, showListenHighlight, type DomBlock } from '../listen/dom'
import type { SpeechAnchor, SpeechSource, Utterance } from '../listen/narrator'
import { annColor } from './api'
import { prefersReducedMotion, rangeContext, sanitizeBookDocument, THEMES, type EngineEvents, type Loc, type OpenedBook, type ReaderEngine, type SearchHit, type SelInfo, type TocItem, type Typography } from './engine'
import type { RemoteFile } from './remoteFile'
import { TapTurner } from './tap'

/** The EPUB engine (vendored foliate-js, books/vendor/foliate-js), loaded with the first EPUB. */
async function loadFoliate(): Promise<{ makeBook: any; Overlayer: any }> {
  // view.js defines <foliate-view> when it is evaluated.
  const { makeBook } = await import('./vendor/foliate-js/view.js')
  const { Overlayer } = await import('./vendor/foliate-js/overlayer.js')
  return { makeBook, Overlayer }
}
type FoliateBook = any
type FoliateTocItem = { label?: string; href: string; subitems?: FoliateTocItem[] }
type View = any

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

const FONT_STACK: Record<Typography['font'], string> = {
  default: '',
  serif: '"Noto Serif SC", "Source Han Serif SC", "Songti SC", "STSong", Georgia, "Times New Roman", serif',
  sans: '"Inter", -apple-system, BlinkMacSystemFont, "PingFang SC", "Hiragino Sans GB", "Noto Sans SC", "Microsoft YaHei", sans-serif',
}

const bookCSS = (t: Typography) => {
  const th = THEMES[t.theme]
  const fontRule = FONT_STACK[t.font] ? `font-family: ${FONT_STACK[t.font]} !important;` : ''
  return `
    @namespace epub "http://www.idpf.org/2007/ops";
    html {
      color-scheme: ${t.theme === 'dark' ? 'dark' : 'light'};
      background: ${th.bg} !important;
      color: ${th.fg} !important;
      font-size: ${t.fontSize}% !important;
      -webkit-font-smoothing: antialiased;
      -moz-osx-font-smoothing: grayscale;
      text-rendering: optimizeLegibility;
      ${fontRule}
    }
    body { background: transparent !important; color: inherit !important; ${fontRule} }
    p, li, blockquote, dd, div { line-height: ${t.lineHeight} !important; }
    p, li, blockquote, dd { text-align: justify; hanging-punctuation: allow-end last; widows: 2; orphans: 2; }
    p { margin-top: 0; margin-bottom: 0.72em; }
    h1, h2, h3, h4, h5, h6 { color: inherit !important; letter-spacing: -0.012em; line-height: 1.35 !important; break-after: avoid; page-break-after: avoid; }
    blockquote {
      margin: 1em 0;
      padding: 0.55em 1em;
      border-left: 3px solid ${th.quoteBorder};
      background: ${th.quoteBg};
      border-radius: 0 6px 6px 0;
      color: inherit;
    }
    hr { border: 0; border-top: 1px solid ${th.border}; margin: 1.5em auto; width: 42%; }
    [align="left"] { text-align: left; } [align="right"] { text-align: right; } [align="center"] { text-align: center; }
    pre {
      white-space: pre-wrap !important;
      background: ${th.quoteBg} !important;
      border: 1px solid ${th.border};
      border-radius: 8px;
      padding: 0.75em 1em;
      font-size: 0.88em;
      line-height: 1.55 !important;
    }
    code {
      font-family: "JetBrains Mono", "SF Mono", ui-monospace, Menlo, monospace;
      font-size: 0.88em;
    }
    a:link { color: ${th.link}; text-decoration-color: color-mix(in srgb, ${th.link} 40%, transparent); text-underline-offset: 2px; }
    img, svg { max-width: 100%; height: auto; border-radius: 4px; }
    ${t.theme === 'dark' ? 'img { filter: brightness(.88) contrast(1.04); }' : ''}
    table { border-collapse: collapse; max-width: 100%; }
    th, td { border-color: ${th.border}; }
    aside[epub|type~="footnote"], aside[epub|type~="endnote"], aside[epub|type~="note"], aside[epub|type~="rearnote"] { display: none; }
    ::selection { background: ${th.selection}; }
  `
}

export class EpubEngine implements ReaderEngine {
  private view: View | null = null
  private book: FoliateBook | null = null
  private anns = new Map<string, BookAnnotation>() // by CFI
  private last: Loc | null = null
  private lastRange: Range | null = null
  private lastIndex = 0
  /** The last text selection (for 从这里听). */
  private selRange: Range | null = null
  private typo: Typography | null = null
  private ro: ResizeObserver | null = null
  private compact = false
  private taps: TapTurner
  private turning = false
  /** One page turn asked for while another is running (the paginator drops those itself). */
  private queued: 'next' | 'prev' | null = null
  /** 听书 sources in use: they go on reading the book's text after the page is closed. */
  private speeches = new Set<SpeechSource>()

  constructor(
    private host: HTMLElement,
    private ev: EngineEvents,
  ) {
    this.taps = new TapTurner(host, {
      enabled: () => this.typo?.tapTurn !== false,
      busy: () => !!this.ev.isBusy?.(),
      onTap: (side) => this.view && this.ev.onTap?.(side),
    })
    // Page margins lie outside the chapter's iframe, whose own clicks never reach the host.
    this.taps.attach(host)
  }

  async open(file: RemoteFile, _name: string, initial?: string): Promise<OpenedBook> {
    const { makeBook, Overlayer } = await loadFoliate()
    const book = await makeBook(file as unknown as File) // reads only size / name / type / slice().arrayBuffer()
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
      if (a) this.taps.cancel()
      if (a && range) this.ev.onAnnotationClick(a.id, this.clientRect(range))
    })
    view.addEventListener('external-link', (e: Event) => {
      // Open http(s) links in a new tab, never anything else.
      e.preventDefault()
      const href = String((e as CustomEvent).detail?.href_ || '')
      if (/^https?:\/\//i.test(href)) window.open(href, '_blank', 'noopener,noreferrer')
    })
    if (this.typo) this.setTypography(this.typo)
    this.compact = this.host.clientWidth > 0 && this.host.clientWidth < 640
    this.ro = new ResizeObserver(() => {
      const next = this.host.clientWidth > 0 && this.host.clientWidth < 640
      if (next !== this.compact) {
        this.compact = next
        if (this.typo) this.applyLayoutAttrs(this.typo)
      }
    })
    this.ro.observe(this.host)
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
        this.selRange = range.cloneRange()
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
    this.taps.attach(doc, () => this.frameOffset(doc))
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
    // The paginator slides within a chapter but swaps chapters at once: fade the new one in.
    if (this.turning && this.animated()) this.view?.animate([{ opacity: 0 }, { opacity: 1 }], { duration: 260, easing: 'ease-out' })
  }

  private animated() {
    return this.typo?.turnMotion !== false && !prefersReducedMotion()
  }

  destroy() {
    this.taps.cancel()
    this.ro?.disconnect()
    this.ro = null
    for (const s of this.speeches) s.follow?.(false)
    try {
      // close() also drops the view's chapter / progress tables, which 听书 still needs.
      if (this.speeches.size) (this.view?.renderer as unknown as { destroy?: () => void } | undefined)?.destroy?.()
      else this.view?.close()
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
    await this.turn('next')
  }
  async prev() {
    await this.turn('prev')
  }

  private async turn(dir: 'next' | 'prev') {
    if (this.turning) {
      this.queued = dir
      return
    }
    const view = this.view
    if (!view) return
    const where = () => `${view.renderer.getContents()[0]?.index}:${Math.round((view.renderer as unknown as { start: number }).start)}`
    this.turning = true
    try {
      for (let d: 'next' | 'prev' | null = dir; d && this.view === view; d = this.queued) {
        this.queued = null
        const before = where()
        await (d === 'next' ? view.goRight() : view.goLeft())
        if (this.view === view && where() === before) this.ev.onEdge?.((d === 'next') === (this.book?.dir !== 'rtl') ? 'end' : 'start')
      }
    } finally {
      this.turning = false
      this.queued = null
    }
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

  private applyLayoutAttrs(t: Typography) {
    const r = this.view?.renderer
    if (!r) return
    const narrow = this.host.clientWidth > 0 && this.host.clientWidth < 640
    const dual = t.width >= 900 && t.flow === 'paginated' && !narrow
    r.setAttribute('flow', t.flow)
    r.toggleAttribute('animated', this.animated())
    // In paginated 2-column mode, max-inline-size is the width of ONE column (foliate multiplies by column count).
    r.setAttribute('max-inline-size', `${dual ? 540 : t.flow === 'scrolled' ? Math.min(t.width, 820) : t.width}px`)
    r.setAttribute('gap', narrow ? '5%' : dual ? '7%' : '6%')
    r.setAttribute('margin', narrow ? '18px' : '32px')
    r.setAttribute('max-column-count', dual ? '2' : '1')
  }

  setTypography(t: Typography) {
    this.typo = t
    const r = this.view?.renderer
    if (!r) return
    this.applyLayoutAttrs(t)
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
  // ---------------------------------------------------------------- 听书

  /** Whether range is on the page(s) currently shown. */
  private rangeVisible(range: Range) {
    const r = this.clientRect(range)
    const h = this.host.getBoundingClientRect()
    return r.top >= h.top - 2 && r.bottom <= h.bottom + 2 && r.left >= h.left - 2 && r.left + r.width <= h.right + 2
  }

  speech(meta: { key: string; title: string }, from?: SelInfo): SpeechSource {
    return this.speechFrom(meta, from ? this.selRange : null)
  }
  resumeSpeech(meta: { key: string; title: string }, at: SpeechAnchor): SpeechSource {
    return this.speechFrom(meta, null, at.locator)
  }

  /** A section's text without showing it, cleaned the same way so CFIs match the page's. */
  private async sectionDoc(book: FoliateBook, index: number): Promise<Document | null> {
    const doc = await book.sections[index]?.createDocument?.()
    if (!doc) return null
    const type = doc.contentType === 'text/html' ? 'text/html' : 'application/xhtml+xml'
    const clean = new DOMParser().parseFromString(sanitizeBookDocument(new XMLSerializer().serializeToString(doc), type), type)
    return clean.body && !clean.querySelector('parsererror') ? clean : doc
  }

  private speechFrom(meta: { key: string; title: string }, startAt: Range | null, resume = ''): SpeechSource {
    type Renderer = { getContents(): { index: number; doc: Document }[]; nextSection(): Promise<void>; scrollToAnchor?(r: Range): Promise<void> }
    // Kept for reading on after destroy().
    const view = this.view
    const book = this.book
    let doc: Document | null = null
    let blocks: DomBlock[] = []
    let i = -1
    /** Section the blocks come from. */
    let index = -1
    let fromStart = false
    let atEnd = false
    let following = true
    let chapter = ''
    let letGo = () => {}
    const gone = new Promise<void>((res) => (letGo = res))
    const renderer = () => this.view?.renderer as unknown as Renderer | undefined
    const shown = () => (following ? renderer()?.getContents()[0] : undefined)
    const hooks = {
      enter: (range: Range | null, block: Element) => {
        if (!following) {
          // No page to show it on: still keep the reading position where the voice is.
          if (!view || !range) return
          const fr = view.getSectionFractions()
          const a = fr[index] ?? 0
          const k = Math.max(0, blocks.findIndex((b) => b.el === block))
          this.ev.onRelocate({ locator: view.getCFI(index, range), percent: Math.min(1, a + ((fr[index + 1] ?? 1) - a) * (k / Math.max(1, blocks.length))), chapter, pageLabel: '' })
          return
        }
        const cur = shown()
        if (!cur || cur.doc !== doc) return false
        showListenHighlight(range)
        if (range && !this.rangeVisible(range)) void renderer()?.scrollToAnchor?.(range)
      },
      leave: () => clearListenHighlight(doc),
      where: () => (following ? this.last?.chapter || '' : chapter),
      at: (range: Range | null, _: Element, text: string) => (view && range ? { locator: view.getCFI(index, range), text } : null),
    }
    /** Takes the section on the page and finds the paragraph to begin with. */
    const begin = () => {
      const c = shown()
      if (!c?.doc?.body) return false
      doc = c.doc
      index = c.index
      chapter = this.last?.chapter || ''
      blocks = collectBlocks(c.doc.body)
      i = 0
      // 从这里听: the selected sentence; otherwise the paragraph the page begins with.
      if (startAt && startAt.startContainer.ownerDocument === doc) {
        const k = blockAt(blocks, startAt)
        if (k >= 0) {
          i = k
          fromStart = false
          return true
        }
      }
      startAt = null
      const at = this.lastRange
      if (!fromStart && at && at.startContainer.ownerDocument === doc) {
        const k = blockAt(blocks, at)
        if (k > 0) i = k
      }
      fromStart = false
      return true
    }
    /** Goes on with the next section straight from the book file. */
    const beginUnseen = async () => {
      let n = index + 1
      while (book && n < book.sections.length && (book.sections[n].linear === 'no' || !book.sections[n].createDocument)) n++
      const d = book && n < book.sections.length ? await this.sectionDoc(book, n) : null
      if (!d?.body) {
        atEnd = true
        return
      }
      doc = d
      index = n
      const all = d.createRange()
      all.selectNodeContents(d.body)
      chapter = view?.getProgressOf(n, all).tocItem?.label?.trim() || chapter
      blocks = collectBlocks(d.body)
      i = 0
    }
    const source: SpeechSource = {
      key: meta.key,
      title: meta.title,
      next: async () => {
        if (atEnd) return []
        if (resume) {
          const cfi = resume
          resume = ''
          await view?.goTo(cfi)
          const c = shown()
          const to = (view as unknown as { resolveCFI(cfi: string): { index: number; anchor: (d: Document) => Range | null } } | null)?.resolveCFI(cfi)
          if (!c || !to || c.index !== to.index) return []
          startAt = to.anchor(c.doc)
        }
        if (i < 0 && !begin()) return []
        const out: Utterance[] = []
        if (startAt && i < blocks.length) out.push(...blockUtterances(blocks[i++], hooks, undefined, startAt))
        startAt = null
        while (i < blocks.length && out.length < 6) out.push(...blockUtterances(blocks[i++], hooks))
        if (out.length) return out
        // End of this section: turn to the next one only when the voice gets here.
        return [
          {
            text: '',
            pauseAfter: 0,
            action: async () => {
              clearListenHighlight(doc)
              const r = renderer()
              if (following && r) {
                const before = r.getContents()[0]?.index ?? -1
                // The page may be closed while it turns; then go on without it.
                await Promise.race([r.nextSection(), gone])
                for (let t = 0; t < 40 && following && shown()?.index === before; t++) await new Promise((res) => setTimeout(res, 50))
                if (following) {
                  if ((shown()?.index ?? -1) === before) {
                    atEnd = true // last section: the book is finished
                    return
                  }
                  i = -1
                  fromStart = true
                  return
                }
              }
              await beginUnseen()
            },
          },
        ]
      },
      reset: () => {
        i = -1
        atEnd = false
        startAt = null
      },
      follow: (on) => {
        following = on
        if (on) return
        letGo()
        clearListenHighlight(doc)
      },
      dispose: () => {
        clearListenHighlight(doc)
        this.speeches.delete(source)
      },
    }
    this.speeches.add(source)
    if (!resume) begin() // now, so reading can start even if the page is closed right away
    return source
  }
}

export { SEARCH_PREFIX }
