import './pdf.css'
import type { PDFDocumentProxy, PDFPageProxy, PageViewport } from 'pdfjs-dist'
import type { TextItem } from 'pdfjs-dist/types/src/display/api'
import { annColor, type BookAnnotation } from './api'
import type { RemoteFile } from './remoteFile'
import { TapTurner } from './tap'
import type { SpeechAnchor, SpeechSource, Utterance } from '../listen/narrator'
import { CHUNK_PAUSE, chunkSpans, detectLang, fixRadicals, hasWords, sentenceSpans, speakable } from '../listen/text'
import { prefersReducedMotion, THEMES, type EngineEvents, type Loc, type OpenedBook, type ReaderEngine, type SearchHit, type SelInfo, type TocItem, type Typography } from './engine'

// PDF rendered with pdfjs-dist: a continuous vertical page stack, lazily rendered (canvas + text
// layer for selection) with our own annotation overlay. Locators are JSON:
//   position:   {"page": 3, "y": 0.42}                       (1-based page, fraction down the page)
//   annotation: {"page": 3, "rects": [[3, x, y, w, h], ...]} (page + normalized 0–1 rects)

type Rect5 = [number, number, number, number, number]

interface PageSlot {
  n: number
  el: HTMLDivElement
  w: number // PDF units at scale 1
  h: number
  rendered: boolean
  rendering: Promise<void> | null
  task: { cancel: () => void } | null
  text?: string
}

let pdfjsP: Promise<typeof import('pdfjs-dist')> | null = null
function loadPdfjs() {
  pdfjsP ??= (async () => {
    const pdfjs = await import('pdfjs-dist')
    const worker = await import('pdfjs-dist/build/pdf.worker.min.mjs?url')
    pdfjs.GlobalWorkerOptions.workerSrc = worker.default
    return pdfjs
  })()
  return pdfjsP
}

export function parsePdfLocator(s: string): { page: number; y: number; rects: Rect5[] } | null {
  if (!s || !s.startsWith('{')) return null
  try {
    const o = JSON.parse(s)
    const page = Math.max(1, Math.floor(Number(o.page) || 1))
    const rects: Rect5[] = Array.isArray(o.rects)
      ? o.rects
          .map((r: number[]) => (r.length === 5 ? r : r.length === 4 ? [page, ...r] : null))
          .filter((r: number[] | null): r is Rect5 => !!r && r.every((x) => Number.isFinite(x)))
      : []
    const y = Number.isFinite(o.y) ? Number(o.y) : rects.length ? rects[0][2] : 0
    return { page, y: Math.min(1, Math.max(0, y)), rects }
  } catch {
    return null
  }
}

const round = (v: number) => Math.round(v * 10000) / 10000

/** Feeds pdf.js from a RemoteFile. failed rejects when a read fails before the document is open. */
function rangeTransport(pdfjs: typeof import('pdfjs-dist'), file: RemoteFile) {
  let closed = false
  let opened = false
  let fail: (e: unknown) => void = () => {}
  const failed = new Promise<never>((_, rej) => (fail = rej))
  failed.catch(() => {})
  class Transport extends pdfjs.PDFDataRangeTransport {
    requestDataRange(begin: number, end: number) {
      void (async () => {
        for (let wait = 2000; !closed; wait = Math.min(30_000, wait * 2)) {
          let buf: ArrayBuffer
          try {
            buf = await file.read(begin, end)
          } catch (e) {
            if (!opened) return fail(e)
            // pdf.js has no way to be told of a failed range: keep trying, the page fills in once back online.
            await new Promise((res) => setTimeout(res, wait))
            continue
          }
          if (!closed) this.onDataRange(begin, new Uint8Array(buf))
          return
        }
      })()
    }
    abort() {
      closed = true
      file.abort()
    }
  }
  return { range: new Transport(file.size, null), failed, opened: () => (opened = true) }
}

export class PdfEngine implements ReaderEngine {
  private doc: PDFDocumentProxy | null = null
  private loading: { destroy: () => Promise<void> } | null = null
  private pdfjs: typeof import('pdfjs-dist') | null = null
  private scroller: HTMLDivElement
  private stack: HTMLDivElement
  private pages: PageSlot[] = []
  private labels: string[] | null = null
  private outline: { label: string; page: number; depth: number }[] = []
  private anns: BookAnnotation[] = []
  private searchMarks: { page: number; rect: Rect5 }[] = []
  /** The sentence 听书 is reading. */
  private listenMarks: Rect5[] = []
  private io: IntersectionObserver | null = null
  private ro: ResizeObserver | null = null
  private typo: Typography | null = null
  private cssWidth = 0
  private last: Loc | null = null
  private scrollTimer = 0
  private lastPage = 0
  private destroyed = false
  private taps: TapTurner
  /** 听书 sources in use: they need the document after the page is closed. */
  private speeches = new Set<SpeechSource>()

  constructor(
    private host: HTMLElement,
    private ev: EngineEvents,
  ) {
    this.scroller = document.createElement('div')
    this.scroller.className = 'bk-pdf-scroll'
    this.stack = document.createElement('div')
    this.stack.className = 'bk-pdf-pages'
    this.scroller.append(this.stack)
    this.taps = new TapTurner(host, {
      enabled: () => this.typo?.tapTurn !== false,
      busy: () => !!this.ev.isBusy?.(),
      onTap: (side) => !this.destroyed && this.ev.onTap?.(side),
    })
    this.taps.attach(this.scroller)
  }

  async open(file: RemoteFile, _name: string, initial?: string): Promise<OpenedBook> {
    const pdfjs = await loadPdfjs()
    this.pdfjs = pdfjs
    const data = file.whole ? new Uint8Array(await file.whole.arrayBuffer()) : null
    if (this.destroyed) throw new Error('closed') // nothing would free a document opened now
    const remote = data ? null : rangeTransport(pdfjs, file)
    const task = pdfjs.getDocument({
      ...(remote
        ? { range: remote.range, rangeChunkSize: file.chunkSize, disableAutoFetch: true, disableStream: true }
        : { data: data! }),
      cMapUrl: '/pdfjs/cmaps/',
      cMapPacked: true,
      standardFontDataUrl: '/pdfjs/standard_fonts/',
      wasmUrl: '/pdfjs/wasm/',
      iccUrl: '/pdfjs/iccs/',
      enableXfa: false,
    })
    this.loading = task
    const ready = this.show(task.promise, initial)
    const opened = await (remote ? Promise.race([ready, remote.failed]) : ready)
    remote?.opened()
    return opened
  }

  private async show(loaded: Promise<PDFDocumentProxy>, initial?: string): Promise<OpenedBook> {
    const doc = await loaded
    if (this.destroyed) {
      throw new Error('closed')
    }
    this.doc = doc
    this.host.replaceChildren(this.scroller)
    if (getComputedStyle(this.host).position === 'static') this.host.style.position = 'relative'

    const first = await doc.getPage(1)
    const v1 = first.getViewport({ scale: 1 })
    for (let n = 1; n <= doc.numPages; n++) {
      const el = document.createElement('div')
      el.className = 'bk-pdf-page'
      el.dataset.page = String(n)
      this.stack.append(el)
      this.pages.push({ n, el, w: v1.width, h: v1.height, rendered: false, rendering: null, task: null })
    }
    this.labels = await doc.getPageLabels().catch(() => null)
    this.layout()

    this.io = new IntersectionObserver(
      (entries) => {
        for (const e of entries) {
          const slot = this.pages[Number((e.target as HTMLElement).dataset.page) - 1]
          if (!slot) continue
          if (e.isIntersecting) void this.renderPage(slot)
          else this.unrenderPage(slot)
        }
      },
      { root: this.scroller, rootMargin: '150% 0px' },
    )
    for (const p of this.pages) this.io.observe(p.el)
    this.ro = new ResizeObserver(() => {
      const w = this.fitWidth()
      if (Math.abs(w - this.cssWidth) > 4) this.relayout()
    })
    this.ro.observe(this.host)

    this.scroller.addEventListener('scroll', () => {
      this.ev.onActivity(false)
      window.clearTimeout(this.scrollTimer)
      this.scrollTimer = window.setTimeout(() => this.report(), 150)
    })
    this.scroller.addEventListener('pointerup', (e) => this.onPointerUp(e))
    this.scroller.addEventListener('pointerdown', () => this.ev.onSelect(null))
    this.scroller.addEventListener('keyup', (e) => e.shiftKey && this.onPointerUp(null))

    if (initial) await this.goTo(initial)
    this.report()

    const meta = await doc.getMetadata().catch(() => null)
    const info = (meta?.info || {}) as Record<string, unknown>
    void this.loadOutline(doc)
    return {
      title: String(info.Title || '').trim(),
      author: String(info.Author || '').trim(),
      language: String(info.Language || ''),
      publisher: '',
      pages: doc.numPages,
      toc: [],
      tocPending: true,
    }
  }

  /** In the background: finding the page of each entry can read page objects all over the file. */
  private async loadOutline(doc: PDFDocumentProxy) {
    this.outline = await this.readOutline(doc)
    if (this.destroyed) return
    this.ev.onToc?.(this.outline.map((o) => ({ label: o.label, target: JSON.stringify({ page: o.page, y: 0 }), depth: o.depth })))
    this.report() // the chapter is known now
  }

  private async readOutline(doc: PDFDocumentProxy) {
    const out: { label: string; page: number; depth: number }[] = []
    const items = await doc.getOutline().catch(() => null)
    const walk = async (list: any[] | null, depth: number) => {
      for (const it of list || []) {
        let page = 0
        try {
          let dest = it.dest
          if (typeof dest === 'string') dest = await doc.getDestination(dest)
          if (Array.isArray(dest) && dest[0]) page = typeof dest[0] === 'number' ? dest[0] + 1 : (await doc.getPageIndex(dest[0])) + 1
        } catch {
          // unresolved destination
        }
        if (page > 0) out.push({ label: String(it.title || '').trim() || '（无标题）', page, depth })
        if (it.items?.length && out.length < 2000) await walk(it.items, depth + 1)
      }
    }
    await walk(items, 0)
    return out
  }

  private fitWidth() {
    const zoom = this.typo?.zoom || 1
    const pad = this.host.clientWidth < 640 ? 16 : 40
    const avail = Math.max(240, this.host.clientWidth - pad)
    return Math.round(Math.min(avail, 960) * zoom)
  }

  private layout() {
    this.cssWidth = this.fitWidth()
    for (const p of this.pages) {
      const scale = this.cssWidth / p.w
      p.el.style.width = `${this.cssWidth}px`
      p.el.style.height = `${Math.round(p.h * scale)}px`
      p.el.style.setProperty('--total-scale-factor', String(scale))
    }
  }

  private relayout() {
    const keep = this.last?.locator
    for (const p of this.pages) this.unrenderPage(p)
    this.layout()
    if (keep) void this.goTo(keep)
    // Visible pages re-render through the intersection observer.
    this.io?.disconnect()
    for (const p of this.pages) this.io?.observe(p.el)
  }

  private async renderPage(slot: PageSlot) {
    if (slot.rendered || slot.rendering || !this.doc || !this.pdfjs) return
    const run = async () => {
      const page: PDFPageProxy = await this.doc!.getPage(slot.n)
      const base = page.getViewport({ scale: 1 })
      if (Math.abs(base.width - slot.w) > 0.5 || Math.abs(base.height - slot.h) > 0.5) {
        slot.w = base.width
        slot.h = base.height
        const scale = this.cssWidth / slot.w
        slot.el.style.height = `${Math.round(slot.h * scale)}px`
        slot.el.style.setProperty('--total-scale-factor', String(scale))
      }
      const scale = this.cssWidth / slot.w
      const viewport = page.getViewport({ scale })
      const dpr = Math.min(window.devicePixelRatio || 1, 2.5)
      const canvas = document.createElement('canvas')
      canvas.width = Math.floor(viewport.width * dpr)
      canvas.height = Math.floor(viewport.height * dpr)
      const text = document.createElement('div')
      text.className = 'textLayer'
      const marks = document.createElement('div')
      marks.className = 'bk-pdf-marks'
      const label = document.createElement('div')
      label.className = 'bk-pdf-label'
      label.textContent = this.pageLabel(slot.n)
      slot.el.replaceChildren(canvas, text, marks, label)
      const task = page.render({ canvas, viewport, transform: dpr !== 1 ? [dpr, 0, 0, dpr, 0, 0] : undefined })
      slot.task = task
      await task.promise
      const tl = new this.pdfjs!.TextLayer({ textContentSource: page.streamTextContent(), container: text, viewport })
      await tl.render()
      slot.rendered = true
      this.drawMarks(slot)
    }
    slot.rendering = run()
      .catch((e) => {
        if (e?.name !== 'RenderingCancelledException') console.warn('PDF 页面渲染失败', slot.n, e)
      })
      .finally(() => {
        slot.rendering = null
        slot.task = null
      })
    await slot.rendering
  }

  private unrenderPage(slot: PageSlot) {
    slot.task?.cancel()
    if (!slot.rendered && !slot.rendering) return
    slot.rendered = false
    for (const c of Array.from(slot.el.querySelectorAll('canvas'))) {
      c.width = 0
      c.height = 0
    }
    slot.el.replaceChildren()
  }

  private pageLabel(n: number) {
    return this.labels?.[n - 1] || String(n)
  }

  private chapterOf(page: number) {
    let label = ''
    for (const o of this.outline) {
      if (o.page <= page) label = o.label
      else if (o.page > page) continue
    }
    // outline is in document order but nested items may not be sorted by page
    let best = { page: 0, label: '' }
    for (const o of this.outline) if (o.page <= page && o.page >= best.page) best = { page: o.page, label: o.label }
    return best.label || label
  }

  /** The page under the reading line (30% down the viewport) and how far down it is. */
  private position(): { page: number; y: number } {
    const top = this.scroller.scrollTop + this.scroller.clientHeight * 0.3
    for (const p of this.pages) {
      const t = p.el.offsetTop
      const h = p.el.offsetHeight
      if (top < t + h + 7) return { page: p.n, y: Math.min(1, Math.max(0, (top - t) / Math.max(1, h))) }
    }
    return { page: this.pages.length, y: 1 }
  }

  private report() {
    if (!this.doc) return
    const { page, y } = this.position()
    const n = this.doc.numPages
    const atEnd = this.scroller.scrollTop + this.scroller.clientHeight >= this.scroller.scrollHeight - 4
    this.last = {
      locator: JSON.stringify({ page, y: round(y) }),
      percent: atEnd ? 1 : round(Math.min(1, (page - 1 + y) / n)),
      chapter: this.chapterOf(page),
      pageLabel: this.pageLabel(page),
    }
    if (page !== this.lastPage) {
      this.lastPage = page
      this.ev.onActivity(true)
    }
    this.ev.onRelocate(this.last)
  }

  private scrollToPage(page: number, y: number) {
    const slot = this.pages[Math.min(this.pages.length, Math.max(1, page)) - 1]
    if (!slot) return
    this.scroller.scrollTop = Math.max(0, slot.el.offsetTop + y * slot.el.offsetHeight - this.scroller.clientHeight * 0.3)
  }

  async goTo(locator: string) {
    const l = parsePdfLocator(locator)
    if (!l) return
    this.scrollToPage(l.page, l.rects.length ? Math.max(0, l.rects[0][2] - 0.02) : l.y)
    this.report()
  }

  async goToFraction(f: number) {
    const n = this.pages.length
    const x = Math.min(0.99999, Math.max(0, f)) * n
    this.scrollToPage(Math.floor(x) + 1, x - Math.floor(x))
    this.report()
  }

  async next() {
    this.turn(1)
  }

  async prev() {
    this.turn(-1)
  }

  /** Where the running smooth scroll is heading, so quick turns add up instead of restarting. */
  private turnTo: number | null = null

  /** Scrolls almost a screen, keeping a little overlap. */
  private turn(dir: 1 | -1) {
    const s = this.scroller
    const max = Math.max(0, s.scrollHeight - s.clientHeight)
    const from = this.turnTo ?? s.scrollTop
    if (dir > 0 ? from >= max - 2 : from <= 2) return this.ev.onEdge?.(dir > 0 ? 'end' : 'start')
    const to = Math.min(max, Math.max(0, from + dir * s.clientHeight * 0.9))
    this.turnTo = to
    window.clearTimeout(this.turnTimer)
    this.turnTimer = window.setTimeout(() => (this.turnTo = null), 450)
    s.scrollTo({ top: to, behavior: this.typo?.turnMotion === false || prefersReducedMotion() ? 'auto' : 'smooth' })
  }
  private turnTimer = 0

  // ------------------------------------------------------------ annotations

  setAnnotations(list: BookAnnotation[]) {
    this.anns = list.filter((a) => a.kind === 'highlight' && a.locator.startsWith('{'))
    for (const p of this.pages) if (p.rendered) this.drawMarks(p)
  }

  private drawMarks(slot: PageSlot) {
    const layer = slot.el.querySelector('.bk-pdf-marks')
    if (!layer) return
    const nodes: HTMLElement[] = []
    for (const a of this.anns) {
      const l = parsePdfLocator(a.locator)
      if (!l) continue
      const c = annColor(a.color)
      for (const r of l.rects) {
        if (r[0] !== slot.n) continue
        const d = document.createElement('div')
        d.dataset.ann = a.id
        d.style.left = `${r[1] * 100}%`
        d.style.top = `${r[2] * 100}%`
        d.style.width = `${r[3] * 100}%`
        d.style.height = `${r[4] * 100}%`
        if (a.style === 'underline') {
          d.className = 'bk-ul'
          d.style.color = c.solid
        } else if (a.style === 'squiggly') {
          d.className = 'bk-sq'
          d.style.backgroundImage = `url("data:image/svg+xml,${encodeURIComponent(`<svg xmlns='http://www.w3.org/2000/svg' width='8' height='4'><path d='M0 3 L2 1 L4 3 L6 1 L8 3' fill='none' stroke='${c.solid}' stroke-width='1.2'/></svg>`)}")`
        } else {
          d.className = 'bk-hl'
          d.style.background = c.fill
        }
        nodes.push(d)
      }
    }
    for (const r of this.listenMarks) {
      if (r[0] !== slot.n) continue
      const d = document.createElement('div')
      d.className = 'bk-listen'
      Object.assign(d.style, { left: `${r[1] * 100}%`, top: `${r[2] * 100}%`, width: `${r[3] * 100}%`, height: `${r[4] * 100}%` })
      nodes.push(d)
    }
    for (const s of this.searchMarks) {
      if (s.page !== slot.n) continue
      const [, x, y, w, h] = s.rect
      const d = document.createElement('div')
      d.className = 'bk-search'
      Object.assign(d.style, { left: `${x * 100}%`, top: `${y * 100}%`, width: `${w * 100}%`, height: `${h * 100}%` })
      nodes.push(d)
    }
    layer.replaceChildren(...nodes)
  }

  private setListenMarks(rects: Rect5[]) {
    const pages = new Set([...this.listenMarks, ...rects].map((r) => r[0]))
    this.listenMarks = rects
    for (const n of pages) {
      const slot = this.pages[n - 1]
      if (slot?.rendered) this.drawMarks(slot)
    }
  }

  flash(a: BookAnnotation) {
    setTimeout(() => {
      for (const el of Array.from(this.stack.querySelectorAll<HTMLElement>(`[data-ann="${CSS.escape(a.id)}"]`))) {
        el.classList.remove('bk-flash')
        void el.offsetWidth
        el.classList.add('bk-flash')
      }
    }, 350)
  }

  private pageOfNode(node: Node | null): PageSlot | null {
    const el = node instanceof Element ? node : node?.parentElement
    const pg = el?.closest<HTMLElement>('.bk-pdf-page')
    return pg ? this.pages[Number(pg.dataset.page) - 1] || null : null
  }

  private onPointerUp(e: PointerEvent | null) {
    setTimeout(() => {
      const sel = window.getSelection()
      const text = sel?.toString().trim() || ''
      if (sel && text && sel.rangeCount > 0 && this.scroller.contains(sel.anchorNode)) {
        const range = sel.getRangeAt(0)
        const rects: Rect5[] = []
        for (const cr of Array.from(range.getClientRects())) {
          if (cr.width < 1 || cr.height < 1) continue
          const cx = cr.left + cr.width / 2
          const cy = cr.top + cr.height / 2
          const slot = this.pages.find((p) => {
            const b = p.el.getBoundingClientRect()
            return cx >= b.left && cx <= b.right && cy >= b.top && cy <= b.bottom
          })
          if (!slot) continue
          const b = slot.el.getBoundingClientRect()
          rects.push([slot.n, round((cr.left - b.left) / b.width), round((cr.top - b.top) / b.height), round(cr.width / b.width), round(cr.height / b.height)])
        }
        const merged = mergeRects(rects)
        if (!merged.length) return this.ev.onSelect(null)
        const page = merged[0][0]
        const slot = this.pageOfNode(range.startContainer) || this.pages[page - 1]
        const pageText = (slot?.el.querySelector('.textLayer')?.textContent || '').replace(/\s+/g, ' ')
        const exact = text.replace(/\s+/g, ' ')
        const at = pageText.indexOf(exact.slice(0, 60))
        const n = this.doc?.numPages || 1
        const r = range.getBoundingClientRect()
        this.ev.onSelect({
          text: text.slice(0, 4000),
          locator: JSON.stringify({ page, rects: merged.slice(0, 200) }),
          pos: round((page - 1 + merged[0][2]) / n),
          chapter: this.chapterOf(page),
          pageLabel: this.pageLabel(page),
          prefix: at > 0 ? pageText.slice(Math.max(0, at - 40), at) : '',
          suffix: at >= 0 ? pageText.slice(at + exact.length, at + exact.length + 40) : '',
          rect: { left: r.left, top: r.top, bottom: r.bottom, width: r.width },
        })
        return
      }
      // A click (no selection) on a highlight opens it.
      if (!e) return
      const slot = this.pages.find((p) => {
        const b = p.el.getBoundingClientRect()
        return e.clientX >= b.left && e.clientX <= b.right && e.clientY >= b.top && e.clientY <= b.bottom
      })
      if (!slot) return
      const b = slot.el.getBoundingClientRect()
      const x = (e.clientX - b.left) / b.width
      const y = (e.clientY - b.top) / b.height
      for (let i = this.anns.length - 1; i >= 0; i--) {
        const a = this.anns[i]
        const l = parsePdfLocator(a.locator)
        const hit = l?.rects.find((r) => r[0] === slot.n && x >= r[1] && x <= r[1] + r[3] && y >= r[2] - 0.004 && y <= r[2] + r[4] + 0.004)
        if (hit) {
          this.taps.cancel()
          this.ev.onAnnotationClick(a.id, { left: b.left + hit[1] * b.width, top: b.top + hit[2] * b.height, bottom: b.top + (hit[2] + hit[4]) * b.height, width: hit[3] * b.width })
          return
        }
      }
    }, 0)
  }

  // ------------------------------------------------------------ search & text

  private async pageText(n: number): Promise<{ text: string; items: { s: number; e: number; rect: Rect5 }[] }> {
    const page = await this.doc!.getPage(n)
    const vp: PageViewport = page.getViewport({ scale: 1 })
    const tc = await page.getTextContent()
    let text = ''
    const items: { s: number; e: number; rect: Rect5 }[] = []
    for (const raw of tc.items) {
      const it = raw as TextItem
      if (typeof it.str !== 'string') continue
      const s = text.length
      text += it.str
      if (it.hasEOL) text += '\n'
      const [x, y] = [it.transform[4], it.transform[5]]
      const h = it.height || Math.hypot(it.transform[2], it.transform[3])
      const [x1, y1] = vp.convertToViewportPoint(x, y)
      const [x2, y2] = vp.convertToViewportPoint(x + it.width, y + h)
      const left = Math.min(x1, x2) / vp.width
      const top = Math.min(y1, y2) / vp.height
      items.push({ s, e: text.length, rect: [n, round(left), round(top), round(Math.abs(x2 - x1) / vp.width), round(Math.abs(y2 - y1) / vp.height)] })
    }
    return { text, items }
  }

  async search(q: string, onHit: (h: SearchHit) => void, signal: AbortSignal) {
    this.clearSearch()
    const doc = this.doc
    if (!doc || !q.trim()) return
    const needle = q.trim().toLocaleLowerCase()
    let total = 0
    for (let n = 1; n <= doc.numPages && !signal.aborted && total < 500; n++) {
      const { text, items } = await this.pageText(n)
      const hay = text.toLocaleLowerCase()
      let i = hay.indexOf(needle)
      while (i >= 0 && total < 500) {
        const it = items.find((x) => i >= x.s && i < x.e) || items[0]
        const rect = it?.rect || ([n, 0, 0, 1, 0.02] as Rect5)
        this.searchMarks.push({ page: n, rect })
        onHit({
          locator: JSON.stringify({ page: n, rects: [rect] }),
          chapter: this.chapterOf(n) || `第 ${this.pageLabel(n)} 页`,
          pre: text.slice(Math.max(0, i - 30), i).replace(/\s+/g, ' '),
          match: text.slice(i, i + needle.length),
          post: text.slice(i + needle.length, i + needle.length + 30).replace(/\s+/g, ' '),
        })
        total++
        i = hay.indexOf(needle, i + needle.length)
      }
      const slot = this.pages[n - 1]
      if (slot.rendered) this.drawMarks(slot)
    }
  }

  clearSearch() {
    const pages = new Set(this.searchMarks.map((s) => s.page))
    this.searchMarks = []
    for (const n of pages) {
      const slot = this.pages[n - 1]
      if (slot?.rendered) this.drawMarks(slot)
    }
  }

  async contextText() {
    const doc = this.doc
    const { page } = this.position()
    const chapter = this.chapterOf(page) || `第 ${this.pageLabel(page)} 页`
    if (!doc) return { chapter, text: '' }
    const parts: string[] = []
    for (let n = Math.max(1, page - 1); n <= Math.min(doc.numPages, page + 2); n++) {
      const { text } = await this.pageText(n)
      parts.push(`【第 ${this.pageLabel(n)} 页】\n${text}`)
    }
    return { chapter, text: parts.join('\n\n').slice(0, 30000) }
  }

  setTypography(t: Typography) {
    const zoomChanged = this.typo?.zoom !== t.zoom
    this.typo = t
    this.host.classList.remove('bk-theme-light', 'bk-theme-sepia', 'bk-theme-dark')
    this.host.classList.add(`bk-theme-${t.theme}`)
    this.host.style.background = THEMES[t.theme].stage
    if (zoomChanged && this.doc) this.relayout()
  }

  async cover() {
    const doc = this.doc
    if (!doc) return null
    const page = await doc.getPage(1)
    const base = page.getViewport({ scale: 1 })
    const viewport = page.getViewport({ scale: 320 / base.width })
    const canvas = document.createElement('canvas')
    canvas.width = Math.floor(viewport.width)
    canvas.height = Math.floor(viewport.height)
    await page.render({ canvas, viewport }).promise
    return new Promise<Blob | null>((res) => canvas.toBlob((b) => res(b), 'image/jpeg', 0.85))
  }

  clearSelection() {
    window.getSelection()?.removeAllRanges()
  }

  current() {
    return this.last
  }

  // ---------------------------------------------------------------- 听书

  /**
   * Reads page by page from the one in view. A sentence broken by the page end is carried over
   * so it is read in one breath; running headers / page numbers (lone short lines) are skipped.
   */
  speech(meta: { key: string; title: string }, from?: SelInfo): SpeechSource {
    return this.speechFrom(meta, from)
  }
  resumeSpeech(meta: { key: string; title: string }, at: SpeechAnchor): SpeechSource {
    return this.speechFrom(meta, at)
  }

  private speechFrom(meta: { key: string; title: string }, from?: SpeechAnchor): SpeechSource {
    let page = this.position().page
    let following = true
    let carry = ''
    // Characters of the text being read, each tied to where it sits on its page (highlight).
    let carryChars: PdfChar[] = []
    const items = new Map<number, PageItem[]>()
    // Follow the voice, but not while the reader is looking somewhere else.
    let userScrolledAt = 0
    let autoScrolledAt = 0
    const onScroll = () => {
      if (Date.now() - autoScrolledAt > 400) userScrolledAt = Date.now()
    }
    this.scroller.addEventListener('scroll', onScroll, { passive: true })
    const placeOf = (rects: Rect5[], n: number) => ({ page: rects[0]?.[0] ?? n, y: round(rects[0]?.[2] ?? 0) })
    const show = (rects: Rect5[], n: number) => {
      if (!following) {
        // No page to show it on: still keep the reading position where the voice is.
        const p = placeOf(rects, n)
        this.ev.onRelocate({ locator: JSON.stringify(p), percent: Math.min(1, (p.page - 1 + p.y) / (this.doc?.numPages || 1)), chapter: this.chapterOf(p.page), pageLabel: this.pageLabel(p.page) })
        return
      }
      this.setListenMarks(rects)
      if (Date.now() - userScrolledAt < 6000) return
      const first = rects[0]
      const slot = this.pages[(first ? first[0] : n) - 1]
      if (!slot) return
      const top = slot.el.offsetTop + (first ? first[2] : 0) * slot.el.offsetHeight
      const bottom = top + (first ? first[4] : 0) * slot.el.offsetHeight
      const v = this.scroller
      if (top < v.scrollTop + 20 || bottom > v.scrollTop + v.clientHeight - 100) {
        autoScrolledAt = Date.now()
        this.scrollToPage(first ? first[0] : n, first ? first[2] : 0)
      }
    }
    // 从这里听: start on the selection's page, at the sentence holding the selected text.
    let needle = ''
    if (from) {
      const l = parsePdfLocator(from.locator)
      if (l) {
        page = l.page
        needle = fixRadicals(from.text).replace(/\s+/g, '').slice(0, 24)
      }
    }
    const source: SpeechSource = {
      key: meta.key,
      title: meta.title,
      next: async () => {
        const doc = this.doc
        if (!doc) return []
        if (page === 0) page = this.position().page
        while (page <= doc.numPages) {
          const n = page++
          const pt = await this.pageText(n)
          const text = pt.text
          items.set(n, pt.items)
          items.delete(n - 2)
          const chars = carryChars.concat(pdfChars(text, n))
          const flat = chars.map((c) => c.c).join('')
          let cursor = 0
          let t = carry + joinPdfLines(fixRadicals(text))
          carry = ''
          carryChars = []
          if (needle) {
            const at = indexIgnoringSpace(t, needle)
            needle = ''
            if (at > 0) t = t.slice((sentenceSpans(t).find(([, e]) => e > at) || [0])[0])
          }
          if (n < doc.numPages) {
            const spans = sentenceSpans(t)
            const last = spans[spans.length - 1]
            if (last && !/[。！？!?.…；;"”’」』)）]\s*$/.test(t.slice(last[0], last[1])) && last[1] - last[0] < 400) {
              carry = t.slice(last[0])
              t = t.slice(0, last[0])
              const k = flat.lastIndexOf(squash(carry).slice(0, 12))
              if (k >= 0) carryChars = chars.slice(k)
            }
          }
          const lang = detectLang(t)
          const where = this.chapterOf(n) || `第 ${this.pageLabel(n)} 页`
          const out: Utterance[] = []
          for (const [a, b] of chunkSpans(t, lang)) {
            const said = speakable(t.slice(a, b))
            if (!hasWords(said)) continue
            const span = locate(flat, squash(t.slice(a, b)), cursor)
            if (span) cursor = span[1]
            const rects = span ? charRects(chars.slice(span[0], span[1]), items) : []
            const raw = t.slice(a, b)
            out.push({
              text: said,
              lang,
              pauseAfter: CHUNK_PAUSE + 140,
              where,
              enter: () => show(rects, n),
              leave: () => this.setListenMarks([]),
              at: () => ({ locator: JSON.stringify(placeOf(rects, n)), text: raw }),
            })
          }
          if (out.length) return out
        }
        if (carry) {
          const said = speakable(carry)
          carry = ''
          if (hasWords(said)) return [{ text: said, pauseAfter: 0 }]
        }
        return []
      },
      reset: () => {
        page = 0
        carry = ''
        carryChars = []
        needle = ''
      },
      follow: (on) => {
        following = on
        if (!on) this.setListenMarks([])
      },
      dispose: () => {
        this.scroller.removeEventListener('scroll', onScroll)
        this.setListenMarks([])
        this.speeches.delete(source)
        if (this.destroyed) this.release()
      },
    }
    this.speeches.add(source)
    return source
  }

  /** Frees the document once neither the page nor 听书 needs it. */
  private release() {
    if (this.speeches.size) return
    void this.loading?.destroy()
    this.loading = null
    this.doc = null
  }

  destroy() {
    this.destroyed = true
    for (const s of this.speeches) s.follow?.(false)
    window.clearTimeout(this.scrollTimer)
    this.io?.disconnect()
    this.ro?.disconnect()
    for (const p of this.pages) this.unrenderPage(p)
    this.release()
    this.host.replaceChildren()
  }
}

/** Joins the many per-span rects of a selection into one rect per line. */
function mergeRects(rects: Rect5[]): Rect5[] {
  const sorted = [...rects].sort((a, b) => a[0] - b[0] || a[2] - b[2] || a[1] - b[1])
  const out: Rect5[] = []
  for (const r of sorted) {
    const last = out[out.length - 1]
    if (last && last[0] === r[0]) {
      const lastMid = last[2] + last[4] / 2
      const mid = r[2] + r[4] / 2
      const sameLine = Math.abs(lastMid - mid) < Math.max(last[4], r[4]) * 0.5
      if (sameLine && r[1] <= last[1] + last[3] + 0.02) {
        const x1 = Math.min(last[1], r[1])
        const y1 = Math.min(last[2], r[2])
        const x2 = Math.max(last[1] + last[3], r[1] + r[3])
        const y2 = Math.max(last[2] + last[4], r[2] + r[4])
        out[out.length - 1] = [r[0], round(x1), round(y1), round(x2 - x1), round(y2 - y1)]
        continue
      }
    }
    out.push(r)
  }
  return out
}

/** Joins a PDF page's text lines into prose: no spaces inside Chinese, de-hyphenated English. */
function joinPdfLines(text: string): string {
  const lines = text
    .split('\n')
    .map((l) => l.trim())
    .filter((l) => l && !/^[-–—\s]*[\divxlcIVXLC]{1,5}[-–—\s]*$/.test(l))
  let out = ''
  for (const l of lines) {
    if (!out) out = l
    else if (/[A-Za-z]-$/.test(out) && /^[a-z]/.test(l)) out = out.slice(0, -1) + l
    else if (/[\u3000-\u9fff\uff00-\uffef]$/.test(out) || /^[\u3000-\u9fff\uff00-\uffef]/.test(l)) out += l
    else out += ' ' + l
  }
  return out + ' '
}

/** Offset in text where needle starts when whitespace is ignored on both sides (-1 if absent). */
function indexIgnoringSpace(text: string, needle: string): number {
  const idx: number[] = []
  let flat = ''
  for (let i = 0; i < text.length; i++) {
    if (/\s/.test(text[i])) continue
    idx.push(i)
    flat += text[i]
  }
  const k = flat.indexOf(needle)
  return k < 0 ? -1 : idx[k]
}

// ---------------------------------------------------------------- 听书 highlight helpers

type PageItem = { s: number; e: number; rect: Rect5 }
/** One visible character of a page's text: normalized as spoken, and where it came from. */
type PdfChar = { c: string; page: number; i: number }

const squash = (t: string) => fixRadicals(t).replace(/[\s-]+/g, '')

function pdfChars(text: string, page: number): PdfChar[] {
  const out: PdfChar[] = []
  for (let i = 0; i < text.length; i++) {
    const c = fixRadicals(text[i])
    if (/[\s-]/.test(c)) continue
    out.push({ c, page, i })
  }
  return out
}

/** [start, end) of chunk inside flat from cursor; falls back to matching its two ends. */
function locate(flat: string, chunk: string, cursor: number): [number, number] | null {
  if (!chunk) return null
  let k = flat.indexOf(chunk, cursor)
  if (k >= 0) return [k, k + chunk.length]
  const head = chunk.slice(0, 8)
  const tail = chunk.slice(-8)
  k = flat.indexOf(head, cursor)
  if (k < 0) return null
  const e = flat.indexOf(tail, k + head.length)
  return e >= 0 && e - k < chunk.length * 2 ? [k, e + tail.length] : [k, Math.min(flat.length, k + chunk.length)]
}

/** Rectangles covering chars: one per text run they touch, cut to the covered share of the run. */
function charRects(chars: PdfChar[], items: Map<number, PageItem[]>): Rect5[] {
  const out: Rect5[] = []
  let cur: { item: PageItem; from: number; to: number } | null = null
  const flush = () => {
    if (!cur) return
    const { item, from, to } = cur
    const [p, x, y, w, h] = item.rect
    const len = Math.max(1, item.e - item.s)
    out.push([p, round(x + (w * (from - item.s)) / len), y, round((w * (to - from + 1)) / len), h])
    cur = null
  }
  for (const ch of chars) {
    const list = items.get(ch.page)
    const item = list?.find((it) => ch.i >= it.s && ch.i < it.e)
    if (!item) continue
    if (cur && cur.item === item) cur.to = ch.i
    else {
      flush()
      cur = { item, from: ch.i, to: ch.i }
    }
  }
  flush()
  return out
}
