import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState, type CSSProperties, type ReactNode } from 'react'
import { createPortal } from 'react-dom'
import {
  ArrowLeft,
  Bookmark,
  BookmarkCheck,
  BookmarkPlus,
  ChevronLeft,
  ChevronRight,
  Clock,
  Copy,
  Download,
  FileDown,
  Headphones,
  Highlighter,
  Languages,
  Layers,
  Lightbulb,
  List,
  Loader2,
  MessageSquareQuote,
  MoreHorizontal,
  NotebookPen,
  RotateCcw,
  Search,
  Sparkles,
  StickyNote,
  Trash2,
  Type,
  X,
} from 'lucide-react'
import { useMediaQuery } from '../../../hooks/useMediaQuery'
import { useShell } from '../../../shell/context'
import { useFeatures } from '../../../shell/features'
import { useLiveEvent } from '../../../shell/live'
import { copyText, COPY_FAILED } from '../../../ui/clipboard'
import { GenerateCardsModal } from '../../../components/GenerateCardsModal'
import { CompanionPanel, SELECTION_PROMPTS } from '../Companion'
import { QuoteToNoteDialog } from '../NoteTarget'
import { collectApi, openCollectItem } from '../../collect/api'
import { openNote } from '../../notes/api'
import {
  ANN_COLORS,
  ANN_STYLES,
  annColor,
  booksApi,
  formatDuration,
  otherDeviceAhead,
  type AnnColor,
  type AnnStyle,
  type Book,
  type BookAnnotation,
  type BookProgress,
} from './api'
import { coverDataURL, DEFAULT_TYPOGRAPHY, THEMES, type BookFont, type Loc, type ReaderEngine, type SearchHit, type SelInfo, type TocItem, type Typography } from './engine'
import { RemoteFile } from './remoteFile'
import { ListenBar, ListenButton } from '../listen/ListenBar'
import { narrator, takeListenRequest } from '../listen/narrator'

const TYPO_KEY = 'dashbord_books_typography'
const STYLE_KEY = 'dashbord_books_style'
const BOOK_QUICK = [
  { label: '本章要点', prompt: '用几条要点概括当前这一章（这部分内容）。' },
  { label: '核心论证', prompt: '这部分的核心观点和论证思路是什么？' },
  { label: '解释难点', prompt: '这部分有哪些概念、典故或背景知识普通读者可能不懂？逐个简要解释。' },
  { label: '联系我的划线', prompt: '结合我在这一章的划线和笔记，帮我梳理这一章我关注的重点，并指出我可能遗漏的要点。' },
  { label: '提几个问题', prompt: '围绕这部分内容，提 3 个能检验我是否读懂的问题（先只给问题）。' },
]

function loadTypography(): Typography {
  try {
    return { ...DEFAULT_TYPOGRAPHY, ...JSON.parse(localStorage.getItem(TYPO_KEY) || '{}') }
  } catch {
    return DEFAULT_TYPOGRAPHY
  }
}

const loadStyle = (): { color: AnnColor; style: AnnStyle } => {
  try {
    return { color: 'yellow', style: 'highlight', ...JSON.parse(localStorage.getItem(STYLE_KEY) || '{}') }
  } catch {
    return { color: 'yellow', style: 'highlight' }
  }
}

type Panel = 'toc' | 'notes' | 'search' | null
type NotesFilter = 'all' | 'notes' | 'bookmarks' | AnnColor

function Swatches({ value, onPick }: { value?: string; onPick: (c: AnnColor) => void }) {
  return (
    <div className="flex items-center gap-1 px-1">
      {ANN_COLORS.map((c) => (
        <button
          key={c.id}
          type="button"
          title={`${c.label}色`}
          aria-label={`${c.label}色`}
          onClick={() => onPick(c.id)}
          className={`h-5 w-5 rounded-full border-2 transition-transform hover:scale-110 ${value === c.id ? 'border-ink' : 'border-transparent'}`}
          style={{ background: c.solid }}
        />
      ))}
    </div>
  )
}

function StylePicker({ value, onPick }: { value: AnnStyle; onPick: (s: AnnStyle) => void }) {
  return (
    <div className="flex items-center rounded-md bg-surface p-0.5">
      {ANN_STYLES.map((s) => (
        <button
          key={s.id}
          type="button"
          onClick={() => onPick(s.id)}
          className={`rounded px-1.5 py-0.5 text-[11px] ${value === s.id ? 'bg-canvas text-ink shadow-sm' : 'text-muted hover:text-ink'}`}
        >
          {s.label}
        </button>
      ))}
    </div>
  )
}

function ToolBtn({ icon: Icon, label, onClick }: { icon: any; label: string; onClick: () => void }) {
  return (
    <button type="button" onClick={onClick} className="inline-flex h-7 shrink-0 items-center gap-1 whitespace-nowrap rounded-md px-2 text-[12px] text-body hover:bg-surface-strong hover:text-ink">
      <Icon className="h-3.5 w-3.5" /> {label}
    </button>
  )
}

/**
 * A popup anchored to a viewport rect: above it when it fits, else below, else
 * pinned inside the viewport (scrolling if taller than the window). Placement is
 * measured from the real box so tall editors never run off the top.
 */
function Floating({ rect, children, onClose, onEscape, width }: { rect: SelInfo['rect']; children: ReactNode; onClose: () => void; onEscape?: () => void; width?: number }) {
  const ref = useRef<HTMLDivElement | null>(null)
  const [pos, setPos] = useState<{ left: number; top: number } | null>(null)
  const closeRef = useRef(onClose)
  closeRef.current = onClose
  const escRef = useRef(onEscape ?? onClose)
  escRef.current = onEscape ?? onClose
  useLayoutEffect(() => {
    const el = ref.current
    if (!el) return
    const place = () => {
      const m = 8
      const gap = 8
      const vw = window.innerWidth
      const vh = window.innerHeight
      const w = el.offsetWidth
      const h = el.offsetHeight
      const left = Math.max(m, Math.min(vw - w - m, rect.left + rect.width / 2 - w / 2))
      let top: number
      if (rect.top - gap - h >= m) top = rect.top - gap - h
      else if (rect.bottom + gap + h <= vh - m) top = rect.bottom + gap
      else top = Math.max(m, Math.min(vh - h - m, rect.bottom + gap))
      setPos((p) => (p && p.left === left && p.top === top ? p : { left, top }))
    }
    place()
    const ro = new ResizeObserver(place)
    ro.observe(el)
    window.addEventListener('resize', place)
    return () => {
      ro.disconnect()
      window.removeEventListener('resize', place)
    }
  }, [rect.left, rect.top, rect.bottom, rect.width])
  useEffect(() => {
    const hide = (e: Event) => {
      if ((e.target as HTMLElement)?.closest?.('[data-book-float]')) return
      closeRef.current()
    }
    // Esc elsewhere is handled by the reader's key handler (which also sees keys from the book frame).
    const key = (e: KeyboardEvent) => e.key === 'Escape' && (e.target as HTMLElement)?.closest?.('[data-book-float]') && escRef.current()
    document.addEventListener('mousedown', hide)
    window.addEventListener('keydown', key)
    return () => {
      document.removeEventListener('mousedown', hide)
      window.removeEventListener('keydown', key)
    }
  }, [])
  return createPortal(
    <div
      ref={ref}
      data-book-float
      className="ui-pop fixed z-50 max-h-[calc(100vh-16px)] max-w-[calc(100vw-16px)] overflow-y-auto rounded-lg border border-hairline bg-canvas p-1.5 shadow-lg"
      style={{ left: pos?.left ?? 0, top: pos?.top ?? 0, width, visibility: pos ? undefined : 'hidden' }}
    >
      {children}
    </div>,
    document.body,
  )
}

export function BookReader({ bookId, onBack }: { bookId: string; onBack: () => void }) {
  const { notify, confirm, openPanelSettings } = useShell()
  const { enabled: featureOn } = useFeatures()
  const [book, setBook] = useState<Book | null>(null)
  const [state, setState] = useState<'loading' | 'ready' | 'nofile' | 'error'>('loading')
  const [error, setError] = useState('')
  const [downloading, setDownloading] = useState(false)
  const [reloadKey, setReloadKey] = useState(0)
  const [anns, setAnns] = useState<BookAnnotation[]>([])
  const [toc, setToc] = useState<TocItem[]>([])
  const [tocPending, setTocPending] = useState(false)
  /** MB received while opening; only shown once it is more than a moment's wait. */
  const [receivedMB, setReceivedMB] = useState(0)
  const [loc, setLoc] = useState<Loc | null>(null)
  const [panel, setPanel] = useState<Panel>(null)
  const [filter, setFilter] = useState<NotesFilter>('all')
  const [typo, setTypo] = useState<Typography>(loadTypography)
  const [typoAnchor, setTypoAnchor] = useState<DOMRect | null>(null)
  const [moreAnchor, setMoreAnchor] = useState<DOMRect | null>(null)
  const [returnLoc, setReturnLoc] = useState<{ locator: string; percent: number } | null>(null)
  const [pen, setPen] = useState(loadStyle)
  const [sel, setSel] = useState<SelInfo | null>(null)
  const [noteDraft, setNoteDraft] = useState<{ sel: SelInfo; text: string } | null>(null)
  const [editing, setEditing] = useState<{ ann: BookAnnotation; rect: SelInfo['rect']; note: string } | null>(null)
  const [ahead, setAhead] = useState<BookProgress | null>(null)
  const [companion, setCompanion] = useState(() => localStorage.getItem('dashbord_books_companion') === '1')
  const [ask, setAsk] = useState<{ quote: string; prompt?: string; seq: number } | null>(null)
  const [quote, setQuote] = useState<{ markdown: string; title: string } | null>(null)
  const [cards, setCards] = useState<string | null>(null)
  const [query, setQuery] = useState('')
  const [hits, setHits] = useState<SearchHit[]>([])
  const [searching, setSearching] = useState(false)
  const [exporting, setExporting] = useState(false)
  const hostRef = useRef<HTMLDivElement | null>(null)
  const engineRef = useRef<ReaderEngine | null>(null)
  const bookRef = useRef<Book | null>(null)
  const searchAbort = useRef<AbortController | null>(null)
  const progressTimer = useRef(0)
  const pendingProgress = useRef<Loc | null>(null)
  const activity = useRef({ last: 0, pages: 0, seconds: 0 })
  const wide = useMediaQuery('(min-width: 1280px)')
  const isMobile = useMediaQuery('(max-width: 767.98px)')

  bookRef.current = book

  useEffect(() => {
    localStorage.setItem('dashbord_books_companion', companion ? '1' : '0')
  }, [companion])

  // ---------------------------------------------------------------- progress & reading time

  const flushProgress = useCallback(() => {
    window.clearTimeout(progressTimer.current)
    progressTimer.current = 0
    const p = pendingProgress.current
    if (!p || !p.locator) return
    pendingProgress.current = null
    void booksApi.progress(bookId, { locator: p.locator, percent: p.percent, chapter: p.chapter }).catch(() => {})
  }, [bookId])

  const flushReading = useCallback(() => {
    const a = activity.current
    if (a.seconds < 5 && a.pages === 0) return
    const secs = Math.min(3600, Math.round(a.seconds))
    const pages = a.pages
    a.seconds = 0
    a.pages = 0
    void booksApi.reading(bookId, secs, pages).catch(() => {})
  }, [bookId])

  useEffect(() => {
    // Count time only while the page is visible and the reader was used in the last 2 minutes.
    const tick = window.setInterval(() => {
      const a = activity.current
      if (document.visibilityState === 'visible' && Date.now() - a.last < 120_000) a.seconds += 15
      if (a.seconds >= 60) flushReading()
    }, 15_000)
    const onHide = () => {
      if (document.visibilityState === 'hidden') {
        flushProgress()
        flushReading()
      }
    }
    document.addEventListener('visibilitychange', onHide)
    window.addEventListener('pagehide', onHide)
    return () => {
      window.clearInterval(tick)
      document.removeEventListener('visibilitychange', onHide)
      window.removeEventListener('pagehide', onHide)
      flushProgress()
      flushReading()
    }
  }, [flushProgress, flushReading])

  // ---------------------------------------------------------------- open

  const loadAnns = useCallback(async () => {
    const r = await booksApi.annotations(bookId)
    setAnns(r.annotations)
    engineRef.current?.setAnnotations(r.annotations)
  }, [bookId])

  useEffect(() => {
    let cancelled = false
    let engine: ReaderEngine | null = null
    let file: RemoteFile | null = null
    let isOpen = false
    setState('loading')
    setReceivedMB(0)
    setToc([])
    setTocPending(true)
    ;(async () => {
      try {
        const { book: b, device_id: deviceId } = await booksApi.get(bookId)
        if (cancelled) return
        setBook(b)
        if (b.file_state !== 'local') {
          setState('nofile')
          return
        }
        file = new RemoteFile({
          url: booksApi.fileURL(bookId),
          size: b.size,
          name: b.file_name || `${b.title}.${b.format}`,
          type: b.format === 'pdf' ? 'application/pdf' : 'application/epub+zip',
          format: b.format,
          onProgress: (n) => {
            if (!isOpen && !cancelled) setReceivedMB(Math.floor(n / 104857.6) / 10)
          },
        })
        await file.open()
        if (cancelled || !hostRef.current) return
        const events = {
          onRelocate: (l: Loc) => {
            setLoc(l)
            pendingProgress.current = l
            // Not restarted by later moves: 听书 moves on every few seconds, also after this page is closed.
            if (!progressTimer.current) progressTimer.current = window.setTimeout(flushProgress, 2000)
          },
          onSelect: (s: SelInfo | null) => {
            setSel(s)
            if (s) setEditing(null)
          },
          onAnnotationClick: (id: string, rect: SelInfo['rect']) => {
            setAnns((list) => {
              const a = list.find((x) => x.id === id)
              if (a) setEditing({ ann: a, rect, note: a.note })
              return list
            })
          },
          onActivity: (turn: boolean) => {
            activity.current.last = Date.now()
            if (turn) activity.current.pages++
          },
          onKey: (e: KeyboardEvent) => onKeyRef.current(e),
          onDismiss: () => dismissRef.current(),
          onToc: (t: TocItem[]) => {
            if (cancelled) return
            setToc(t)
            setTocPending(false)
          },
        }
        if (b.format === 'pdf') {
          const { PdfEngine } = await import('./pdfEngine')
          engine = new PdfEngine(hostRef.current, events)
        } else {
          const { EpubEngine } = await import('./epubEngine')
          engine = new EpubEngine(hostRef.current, events)
        }
        engineRef.current = engine
        engine.setTypography(loadTypography())
        const mine = b.progress?.find((p) => p.device_id === deviceId)
        const other = otherDeviceAhead(b, deviceId)
        const start = mine?.locator || other?.locator || ''
        const opened = await engine.open(file, file.name, start)
        isOpen = true
        if (cancelled) return
        if (mine && other) setAhead(other)
        if (!opened.tocPending) {
          setToc(opened.toc)
          setTocPending(false)
        }
        setState('ready')
        activity.current.last = Date.now()
        void loadAnns()
        // Fill what the server could not read (cover, PDF title / pages) once.
        const patch: Parameters<typeof booksApi.update>[1] = {}
        if (!b.cover) {
          const blob = await engine.cover().catch(() => null)
          if (blob) patch.cover = await coverDataURL(blob).catch(() => '')
          if (!patch.cover) delete patch.cover
        }
        if (opened.pages && opened.pages !== b.pages) patch.pages = opened.pages
        const fileStem = (b.file_name || '').replace(/\.(epub|pdf)$/i, '')
        if (opened.title && (b.title === fileStem || !b.title)) patch.title = opened.title
        if (opened.author && !b.author) patch.author = opened.author
        if (opened.language && !b.language) patch.language = opened.language
        if (opened.publisher && !b.publisher) patch.publisher = opened.publisher
        if (Object.keys(patch).length) {
          const nb = await booksApi.update(bookId, patch).catch(() => null)
          if (nb && !cancelled) setBook(nb)
        }
      } catch (e: any) {
        if (cancelled || e?.message === 'closed') return
        console.error(e)
        setError(e?.message || String(e))
        setState('error')
      }
    })()
    return () => {
      cancelled = true
      // Once open, 听书 may go on reading the file after this page is closed.
      if (!isOpen) file?.abort()
      flushProgress()
      engine?.destroy()
      engineRef.current = null
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [bookId, reloadKey])

  useLiveEvent((m) => {
    if (m.type === 'books.changed' && state === 'ready') void loadAnns()
  })

  useEffect(() => {
    localStorage.setItem(TYPO_KEY, JSON.stringify(typo))
    engineRef.current?.setTypography(typo)
  }, [typo])

  useEffect(() => {
    localStorage.setItem(STYLE_KEY, JSON.stringify(pen))
  }, [pen])

  // Search marks only while the search tab is open.
  useEffect(() => {
    if (panel === 'search') return
    searchAbort.current?.abort()
    engineRef.current?.clearSearch()
    setHits([])
    setSearching(false)
  }, [panel])

  // ---------------------------------------------------------------- actions

  const createAnn = async (s: SelInfo, extra: { color?: AnnColor; style?: AnnStyle; note?: string; keepSelection?: boolean } = {}) => {
    const color = extra.color || pen.color
    const style = extra.style || pen.style
    try {
      const a = await booksApi.createAnnotation(bookId, {
        kind: 'highlight',
        color,
        style,
        note: extra.note || '',
        locator: s.locator,
        pos: s.pos,
        exact: s.text,
        prefix: s.prefix,
        suffix: s.suffix,
        chapter: s.chapter,
        page_label: s.pageLabel,
      })
      setAnns((list) => {
        const next = [...list, a].sort((x, y) => x.pos - y.pos)
        engineRef.current?.setAnnotations(next)
        return next
      })
      // keepSelection: saved in the background while the reader may already be selecting something else.
      if (!extra.keepSelection) {
        engineRef.current?.clearSelection()
        setSel(null)
      }
      return a
    } catch (e: any) {
      notify('划线失败：' + e.message, true)
      return null
    }
  }

  const updateAnn = async (a: BookAnnotation, p: { color?: AnnColor; style?: AnnStyle; note?: string }) => {
    try {
      const n = await booksApi.updateAnnotation(a.id, p)
      setAnns((list) => {
        const next = list.map((x) => (x.id === n.id ? n : x))
        engineRef.current?.setAnnotations(next)
        return next
      })
      setEditing((e) => (e && e.ann.id === n.id ? { ...e, ann: n } : e))
      return n
    } catch (e: any) {
      notify('保存失败：' + e.message, true)
      return null
    }
  }

  const deleteAnn = async (a: BookAnnotation) => {
    try {
      await booksApi.deleteAnnotation(a.id)
      setAnns((list) => {
        const next = list.filter((x) => x.id !== a.id)
        engineRef.current?.setAnnotations(next)
        return next
      })
      setEditing(null)
    } catch (e: any) {
      notify('删除失败：' + e.message, true)
    }
  }

  const askAI = (text: string, prompt?: string) => {
    setCompanion(true)
    setAsk({ quote: text, prompt, seq: Date.now() })
  }

  const bookTitle = book ? `《${book.title}》` : ''
  const quoteMd = (text: string, chapter: string, note = '') =>
    `> ${text.replace(/\n+/g, '\n> ')}\n>\n> —— ${bookTitle}${book?.author ? ' · ' + book.author : ''}${chapter ? ' · ' + chapter : ''}` + (note ? `\n\n${note}` : '')

  const toCollect = (text: string, chapter: string, note = '') => {
    collectApi
      .create({ kind: 'text', title: `${bookTitle}${chapter ? ' · ' + chapter : ''}`, content: text, note, source: 'books', source_label: '书架', meta: { book_id: bookId, author: book?.author || '' } })
      .then(
        (r: any) => notify('已添加到收藏', { onClick: () => openCollectItem(r.item?.id || r.id), actionLabel: '查看' }),
        (e) => notify('收藏失败：' + e.message, true),
      )
  }

  const current = loc
  const bookmarkHere = useMemo(() => {
    if (!current) return null
    return anns.find((a) => a.kind === 'bookmark' && (a.locator === current.locator || Math.abs(a.pos - current.percent) < 0.002)) || null
  }, [anns, current])

  const toggleBookmark = async () => {
    const l = engineRef.current?.current()
    if (!l) return
    if (bookmarkHere) return deleteAnn(bookmarkHere)
    try {
      const a = await booksApi.createAnnotation(bookId, { kind: 'bookmark', locator: l.locator, pos: l.percent, chapter: l.chapter, page_label: l.pageLabel })
      setAnns((list) => [...list, a].sort((x, y) => x.pos - y.pos))
      notify('已加书签')
    } catch (e: any) {
      notify('加书签失败：' + e.message, true)
    }
  }

  const jump = async (locator: string, a?: BookAnnotation) => {
    await engineRef.current?.goTo(locator)
    if (a) engineRef.current?.flash?.(a)
    if (!wide) setPanel(null)
  }

  const runSearch = async (q: string) => {
    searchAbort.current?.abort()
    engineRef.current?.clearSearch()
    setHits([])
    if (!q.trim()) return
    const ctl = new AbortController()
    searchAbort.current = ctl
    setSearching(true)
    const found: SearchHit[] = []
    let flushAt = 0
    try {
      await engineRef.current?.search(
        q.trim(),
        (h) => {
          found.push(h)
          if (Date.now() - flushAt > 200) {
            flushAt = Date.now()
            setHits([...found])
          }
        },
        ctl.signal,
      )
    } catch (e) {
      console.warn(e)
    } finally {
      if (!ctl.signal.aborted) {
        setHits([...found])
        setSearching(false)
      }
    }
  }

  const exportNote = async () => {
    setExporting(true)
    try {
      const r = await booksApi.exportNote(bookId)
      notify(`已导出到笔记「${r.title}」`, { onClick: () => openNote(r.note_id), actionLabel: '打开' })
    } catch (e: any) {
      notify('导出失败：' + e.message, true)
    } finally {
      setExporting(false)
    }
  }

  // Keyboard: arrows / PageUp / PageDown / space turn pages (also from inside EPUB iframes).
  // Closing the highlight editor keeps an unsaved note (the textarea may unmount before its blur fires).
  const closeEditing = () => {
    if (editing && editing.note !== editing.ann.note) void updateAnn(editing.ann, { note: editing.note })
    setEditing(null)
  }
  // Clicking away from a new note keeps what was typed (saved as a highlight with that note);
  // 取消 / Esc discard it.
  const closeNoteDraft = (keep: boolean) => {
    if (keep && noteDraft?.text.trim()) void createAnn(noteDraft.sel, { note: noteDraft.text, keepSelection: true })
    setNoteDraft(null)
  }
  const dismissRef = useRef<() => void>(() => {})
  dismissRef.current = () => {
    if (editing) closeEditing()
    if (noteDraft) closeNoteDraft(true)
    setTypoAnchor(null)
    setMoreAnchor(null)
  }

  const onKeyRef = useRef<(e: KeyboardEvent) => void>(() => {})
  const listenKey = `book:${bookId}`
  const makeListen = (from?: SelInfo) => (engineRef.current && state === 'ready' ? engineRef.current.speech({ key: listenKey, title: book?.title || '' }, from) : null)
  // Opened from a shelf card's 听书: start reading as soon as the book is ready.
  useEffect(() => {
    if (state === 'error' || state === 'nofile') void takeListenRequest(listenKey) // cannot read it: drop the request
    if (state !== 'ready' || !takeListenRequest(listenKey)) return
    const cur = narrator.getState()
    if (cur.key === listenKey && cur.status !== 'idle') return narrator.resume() // already reading it in the background
    const src = makeListen()
    if (src) void narrator.start(src)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [state, listenKey])
  const listenFromHere = (s: SelInfo) => {
    const src = makeListen(s)
    setSel(null)
    engineRef.current?.clearSelection()
    if (src) void narrator.start(src)
  }

  onKeyRef.current = (e: KeyboardEvent) => {
    const t = e.target as HTMLElement | null
    if (t && (t.isContentEditable || ['INPUT', 'TEXTAREA', 'SELECT'].includes(t.tagName))) return
    if (e.metaKey || e.ctrlKey || e.altKey) return
    const eng = engineRef.current
    if (!eng) return
    // 听书: l starts / stops it; while it plays, space pauses instead of turning the page.
    const listening = narrator.getState().key === listenKey && narrator.getState().status !== 'idle'
    if (e.key === 'l') {
      e.preventDefault()
      if (listening) narrator.stop()
      else {
        const src = makeListen()
        if (src) void narrator.start(src)
      }
      return
    }
    if (listening && e.key === ' ' && !e.shiftKey) {
      e.preventDefault()
      narrator.toggle()
      return
    }
    if (e.key === 'ArrowRight' || e.key === 'PageDown' || (e.key === ' ' && !e.shiftKey)) {
      if (book?.format === 'pdf' && e.key === ' ') return
      e.preventDefault()
      void eng.next()
    } else if (e.key === 'ArrowLeft' || e.key === 'PageUp' || (e.key === ' ' && e.shiftKey)) {
      if (book?.format === 'pdf' && e.key === ' ') return
      e.preventDefault()
      void eng.prev()
    } else if (e.key === 'Escape') {
      if (editing) closeEditing()
      else if (noteDraft) closeNoteDraft(false)
      else if (sel) setSel(null)
      else if (panel) setPanel(null)
    } else if (e.key === 'a') {
      setCompanion((x) => !x)
    }
  }
  useEffect(() => {
    const h = (e: KeyboardEvent) => onKeyRef.current(e)
    window.addEventListener('keydown', h)
    return () => window.removeEventListener('keydown', h)
  }, [])

  const extraBody = useCallback(async () => ({ context: (await engineRef.current?.contextText()) || { chapter: '', text: '' } }), [])

  // ---------------------------------------------------------------- render

  const visibleAnns = anns.filter((a) => {
    if (filter === 'all') return true
    if (filter === 'notes') return a.kind === 'highlight' && !!a.note
    if (filter === 'bookmarks') return a.kind === 'bookmark'
    return a.kind === 'highlight' && a.color === filter
  })
  const curTocIdx = useMemo(() => {
    if (!loc?.chapter) return -1
    return toc.findIndex((t) => t.label === loc.chapter)
  }, [toc, loc?.chapter])
  const bookmarkPositions = useMemo(() => anns.filter((a) => a.kind === 'bookmark').map((a) => a.pos), [anns])
  const theme = THEMES[typo.theme]
  const readerVars = useMemo(
    () =>
      ({
        '--bk-bg': theme.bg,
        '--bk-stage': theme.stage,
        '--bk-fg': theme.fg,
        '--bk-muted': theme.muted,
        '--bk-border': theme.border,
        '--bk-chrome': theme.chrome,
        '--bk-track': theme.track,
        '--bk-accent': theme.accent,
        '--bk-pill-bg': theme.pillBg,
        '--bk-shadow': theme.shadow,
      }) as CSSProperties,
    [theme],
  )
  const handleSeek = useCallback(
    (f: number) => {
      const cur = engineRef.current?.current()
      if (cur && cur.locator && Math.abs(cur.percent - f) > 0.015) {
        setReturnLoc({ locator: cur.locator, percent: cur.percent })
      }
      void engineRef.current?.goToFraction(f)
    },
    [],
  )
  const updateTypo = useCallback((patch: Partial<Typography>) => {
    setTypo((prev) => ({ ...prev, ...patch }))
  }, [])
  const isPdf = book?.format === 'pdf'
  const isDual = !isPdf && typo.width >= 900 && typo.flow === 'paginated'
  const paperMaxW = isPdf ? undefined : isDual ? 1240 : typo.flow === 'scrolled' ? Math.min(typo.width + 160, 960) : typo.width + 160

  if (state === 'nofile' && book) {
    return (
      <div className="flex h-full flex-col" style={readerVars}>
        <ReaderTop book={book} onBack={onBack} />
        <div className="flex flex-1 flex-col items-center justify-center gap-3 px-6 text-center" style={{ background: 'var(--bk-stage)' }}>
          {book.cover ? <img src={book.cover} alt="" className="h-44 rounded-lg shadow-md" /> : null}
          <div className="text-[15px] font-medium" style={{ color: 'var(--bk-fg)' }}>
            {book.title}
          </div>
          {book.file_state === 'remote' ? (
            <>
              <p className="max-w-sm text-[13px]" style={{ color: 'var(--bk-muted)' }}>
                这本书的文件在同步存储里（来自 {book.origin_device || '其他设备'}），下载到本机后就能阅读，阅读进度和划线已经同步过来了。
              </p>
              <button
                type="button"
                className="ui-btn ui-btn-primary"
                disabled={downloading}
                onClick={async () => {
                  setDownloading(true)
                  try {
                    await booksApi.download(bookId)
                    notify('已下载到本机')
                    setReloadKey((k) => k + 1)
                  } catch (e: any) {
                    notify('下载失败：' + e.message, true)
                  } finally {
                    setDownloading(false)
                  }
                }}
              >
                {downloading ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Download className="h-3.5 w-3.5" />} 下载到本机（{(book.size / 1048576).toFixed(1)} MB）
              </button>
            </>
          ) : (
            <p className="max-w-sm text-[13px]" style={{ color: 'var(--bk-muted)' }}>
              这本书的文件只在 {book.origin_device || '其他设备'} 上。在那台设备上开启「书架」同步并上传文件后，这里就可以下载；也可以把同一个文件直接导入本机，会自动接上进度和划线。
            </p>
          )}
        </div>
      </div>
    )
  }

  return (
    <div className="flex h-full min-w-0" style={readerVars}>
      <div className="flex min-w-0 flex-1 flex-col" style={{ background: 'var(--bk-stage)' }}>
        <ReaderTop book={book} onBack={onBack}>
          <div className="flex shrink-0 items-center gap-0.5">
            <ReaderIconBtn active={panel === 'toc'} title="目录" aria-label="目录" onClick={() => setPanel((p) => (p === 'toc' ? null : 'toc'))}>
              <List className="h-4 w-4" />
            </ReaderIconBtn>
            {!isMobile && (
              <>
                <ReaderIconBtn active={panel === 'notes'} title="划线与笔记" aria-label="划线与笔记" onClick={() => setPanel((p) => (p === 'notes' ? null : 'notes'))}>
                  <Highlighter className="h-4 w-4" />
                </ReaderIconBtn>
                <ReaderIconBtn active={panel === 'search'} title="书内搜索" aria-label="书内搜索" onClick={() => setPanel((p) => (p === 'search' ? null : 'search'))}>
                  <Search className="h-4 w-4" />
                </ReaderIconBtn>
                <span aria-hidden className="mx-1 h-4 w-px" style={{ background: 'var(--bk-border)' }} />
                <ReaderIconBtn active={!!bookmarkHere} title={bookmarkHere ? '移除书签' : '加书签'} aria-label="书签" onClick={toggleBookmark} disabled={state !== 'ready'}>
                  {bookmarkHere ? <BookmarkCheck className="h-4 w-4" /> : <BookmarkPlus className="h-4 w-4" />}
                </ReaderIconBtn>
              </>
            )}
            <ReaderIconBtn
              active={!!typoAnchor}
              title="排版与主题"
              aria-label="排版与主题"
              onClick={(e) => {
                const r = e.currentTarget.getBoundingClientRect()
                setMoreAnchor(null)
                setTypoAnchor((cur) => (cur ? null : r))
              }}
            >
              <Type className="h-4 w-4" />
            </ReaderIconBtn>
            {!isMobile && (
              <>
                <span aria-hidden className="mx-1 h-4 w-px" style={{ background: 'var(--bk-border)' }} />
                {featureOn('notes') && (
                  <ReaderIconBtn
                    disabled={exporting}
                    title="把全部划线与笔记导出为一篇笔记（再次导出会更新同一篇）"
                    aria-label="导出为笔记"
                    onClick={exportNote}
                  >
                    {exporting ? <Loader2 className="h-4 w-4 animate-spin" /> : <NotebookPen className="h-4 w-4" />}
                  </ReaderIconBtn>
                )}
                <a
                  className="inline-flex h-8 w-8 items-center justify-center rounded-lg transition-[color,background-color,transform] duration-[var(--duration-fast)] hover:bg-[var(--bk-pill-bg)] active:scale-[0.92]"
                  style={{ color: 'var(--bk-muted)' }}
                  href={booksApi.exportMarkdownURL(bookId)}
                  title="下载划线与笔记（Markdown）"
                  aria-label="下载 Markdown"
                >
                  <FileDown className="h-4 w-4" />
                </a>
              </>
            )}
            <ListenButton
              sourceKey={listenKey}
              make={() => makeListen()}
              disabled={state !== 'ready'}
              className="inline-flex h-8 w-8 items-center justify-center rounded-lg transition-[color,background-color,transform] duration-[var(--duration-fast)] hover:bg-[var(--bk-pill-bg)] active:scale-[0.92] disabled:opacity-40"
              style={{ color: 'var(--bk-muted)' }}
            />
            <ReaderIconBtn active={companion} title="AI 伴读 (a)" aria-label="AI 伴读" aria-pressed={companion} onClick={() => setCompanion((x) => !x)}>
              <Sparkles className="h-4 w-4" />
            </ReaderIconBtn>
            {isMobile && (
              <ReaderIconBtn
                active={!!moreAnchor}
                title="更多操作"
                aria-label="更多操作"
                onClick={(e) => {
                  const r = e.currentTarget.getBoundingClientRect()
                  setTypoAnchor(null)
                  setMoreAnchor((cur) => (cur ? null : r))
                }}
              >
                <MoreHorizontal className="h-4 w-4" />
              </ReaderIconBtn>
            )}
          </div>
        </ReaderTop>
        {typoAnchor && <TypographyPanel anchor={typoAnchor} typo={typo} pdf={isPdf} onChange={updateTypo} onClose={() => setTypoAnchor(null)} />}
        {moreAnchor && (
          <ReaderMoreMenu
            anchor={moreAnchor}
            panel={panel}
            annsCount={anns.length}
            bookmarkHere={!!bookmarkHere}
            ready={state === 'ready'}
            notesEnabled={featureOn('notes')}
            exporting={exporting}
            markdownURL={booksApi.exportMarkdownURL(bookId)}
            onClose={() => setMoreAnchor(null)}
            onTogglePanel={(p) => setPanel((cur) => (cur === p ? null : p))}
            onToggleBookmark={() => void toggleBookmark()}
            onExportNote={() => void exportNote()}
          />
        )}

        {ahead && (
          <div className="flex items-center gap-2 border-b px-4 py-1.5 text-[12px]" style={{ background: 'var(--bk-pill-bg)', borderColor: 'var(--bk-border)', color: 'var(--bk-fg)' }}>
            <span className="min-w-0 flex-1 truncate">
              在 {ahead.device_name || '其他设备'} 上读到 {Math.round(ahead.percent * 100)}%{ahead.chapter ? `（${ahead.chapter}）` : ''}
            </span>
            <button
              type="button"
              className="shrink-0 font-medium hover:underline"
              style={{ color: 'var(--bk-accent)' }}
              onClick={() => {
                void engineRef.current?.goTo(ahead.locator)
                setAhead(null)
              }}
            >
              跳转
            </button>
            <button type="button" aria-label="忽略" className="shrink-0 opacity-70 hover:opacity-100" onClick={() => setAhead(null)}>
              <X className="h-3.5 w-3.5" />
            </button>
          </div>
        )}

        <div className="relative flex min-h-0 flex-1">
          {panel && (
            <>
              <div aria-hidden className="absolute inset-0 z-20 bg-black/25 backdrop-blur-[1px] xl:hidden" onClick={() => setPanel(null)} />
              <aside className="flex w-[300px] max-w-[85vw] shrink-0 flex-col border-r border-hairline bg-canvas max-xl:absolute max-xl:inset-y-0 max-xl:left-0 max-xl:z-30 max-xl:shadow-xl">
              <div className="flex h-10 shrink-0 items-center gap-1 border-b border-hairline px-2">
                {(['toc', 'notes', 'search'] as const).map((p) => (
                  <button key={p} type="button" onClick={() => setPanel(p)} className={`rounded-md px-2 py-1 text-[12px] ${panel === p ? 'bg-surface-strong text-ink' : 'text-muted hover:text-ink'}`}>
                    {p === 'toc' ? '目录' : p === 'notes' ? `标注 ${anns.length || ''}` : '搜索'}
                  </button>
                ))}
                <button type="button" className="ui-icon-btn ml-auto" aria-label="关闭" onClick={() => setPanel(null)}>
                  <X className="h-4 w-4" />
                </button>
              </div>
              <div className="min-h-0 flex-1 overflow-y-auto">
                {panel === 'toc' &&
                  (toc.length ? (
                    <ul className="py-1">
                      {toc.map((t, i) => (
                        <li key={i}>
                          <button
                            type="button"
                            onClick={() => jump(t.target)}
                            className={`block w-full truncate py-1.5 pr-3 text-left text-[13px] hover:bg-surface ${i === curTocIdx ? 'font-medium text-primary' : 'text-body'}`}
                            style={{ paddingLeft: 12 + t.depth * 14 }}
                            title={t.label}
                          >
                            {t.label}
                          </button>
                        </li>
                      ))}
                    </ul>
                  ) : (
                    <p className="p-4 text-[12px] text-muted">{tocPending ? '正在读取目录…' : '这本书没有目录。'}</p>
                  ))}
                {panel === 'notes' && (
                  <div>
                    <div className="flex flex-wrap items-center gap-1 border-b border-hairline-soft px-2 py-2">
                      {(['all', 'notes', 'bookmarks'] as const).map((f) => (
                        <button key={f} type="button" onClick={() => setFilter(f)} className={`rounded-full px-2 py-0.5 text-[11px] ${filter === f ? 'bg-ink text-canvas' : 'bg-surface text-muted hover:text-ink'}`}>
                          {f === 'all' ? '全部' : f === 'notes' ? '有笔记' : '书签'}
                        </button>
                      ))}
                      {ANN_COLORS.map((c) => (
                        <button key={c.id} type="button" title={`${c.label}色`} aria-label={`只看${c.label}色`} onClick={() => setFilter(filter === c.id ? 'all' : c.id)} className={`h-4 w-4 rounded-full border-2 ${filter === c.id ? 'border-ink' : 'border-transparent'}`} style={{ background: c.solid }} />
                      ))}
                    </div>
                    {visibleAnns.length === 0 ? (
                      <p className="p-4 text-[12px] leading-relaxed text-muted">选中书里的文字，就可以用不同颜色划线、加下划线或写笔记。</p>
                    ) : (
                      <ul className="divide-y divide-hairline-soft">
                        {visibleAnns.map((a) => (
                          <li key={a.id} className="group px-3 py-2.5">
                            <button type="button" className="block w-full text-left" onClick={() => jump(a.locator, a)}>
                              <div className="mb-1 flex items-center gap-1.5 text-[11px] text-muted-soft">
                                {a.kind === 'bookmark' ? <Bookmark className="h-3 w-3" /> : <span className="h-2 w-2 shrink-0 rounded-full" style={{ background: annColor(a.color).solid }} />}
                                <span className="truncate">{a.chapter || (a.page_label ? `第 ${a.page_label} 页` : `${Math.round(a.pos * 100)}%`)}</span>
                              </div>
                              {a.kind === 'bookmark' ? (
                                <div className="text-[13px] text-body">书签{a.note ? ` · ${a.note}` : ''}</div>
                              ) : (
                                <div className="line-clamp-4 text-[13px] leading-relaxed text-body">
                                  <span
                                    style={{
                                      background: a.style === 'highlight' ? annColor(a.color).fill : undefined,
                                      boxDecorationBreak: 'clone',
                                      WebkitBoxDecorationBreak: 'clone',
                                      textDecoration: a.style !== 'highlight' ? `underline ${a.style === 'squiggly' ? 'wavy' : 'solid'} ${annColor(a.color).solid}` : undefined,
                                      textUnderlineOffset: 3,
                                    }}
                                  >
                                    {a.exact}
                                  </span>
                                </div>
                              )}
                              {a.note && a.kind !== 'bookmark' && (
                                <div className="mt-1.5 flex gap-1.5 rounded bg-surface px-2 py-1 text-[12px] leading-relaxed text-ink">
                                  <StickyNote className="mt-0.5 h-3 w-3 shrink-0 text-muted" />
                                  <span className="whitespace-pre-wrap">{a.note}</span>
                                </div>
                              )}
                            </button>
                            <div className="mt-1.5 flex gap-3 text-[11px] text-muted sm:hidden sm:group-hover:flex">
                              {a.kind !== 'bookmark' && (
                                <button type="button" className="hover:text-ink" onClick={() => copyText(a.exact).then((ok) => notify(ok ? '已复制' : COPY_FAILED, !ok))}>
                                  复制
                                </button>
                              )}
                              <button
                                type="button"
                                className="hover:text-tone-error"
                                onClick={() => confirm({ title: '删除这条标注？', description: a.exact ? `「${a.exact.slice(0, 60)}」` : '书签', danger: true, confirmLabel: '删除', onConfirm: () => deleteAnn(a) })}
                              >
                                删除
                              </button>
                            </div>
                          </li>
                        ))}
                      </ul>
                    )}
                  </div>
                )}
                {panel === 'search' && (
                  <div>
                    <form
                      className="border-b border-hairline-soft p-2"
                      onSubmit={(e) => {
                        e.preventDefault()
                        void runSearch(query)
                      }}
                    >
                      <input autoFocus value={query} onChange={(e) => setQuery(e.target.value)} placeholder="搜索书中的文字，回车开始" className="ui-input w-full" />
                    </form>
                    {searching && (
                      <div className="flex items-center gap-1.5 px-3 py-2 text-[12px] text-muted">
                        <Loader2 className="h-3.5 w-3.5 animate-spin" /> 搜索中… 已找到 {hits.length} 处
                      </div>
                    )}
                    {!searching && query && hits.length === 0 && <p className="p-3 text-[12px] text-muted">没有找到。</p>}
                    <ul className="divide-y divide-hairline-soft">
                      {hits.map((h, i) => (
                        <li key={i}>
                          <button type="button" className="block w-full px-3 py-2 text-left hover:bg-surface" onClick={() => jump(h.locator)}>
                            <div className="truncate text-[11px] text-muted-soft">{h.chapter}</div>
                            <div className="text-[12px] leading-relaxed text-body">
                              {h.pre}
                              <mark className="rounded bg-tone-warn-soft px-0.5 text-ink">{h.match}</mark>
                              {h.post}
                            </div>
                          </button>
                        </li>
                      ))}
                    </ul>
                  </div>
                )}
              </div>
            </aside>
            </>
          )}

          <div
            className={`relative flex min-w-0 flex-1 items-stretch justify-center overflow-hidden ${!isPdf ? 'md:px-6 md:py-4 lg:px-10 lg:py-5' : ''}`}
            style={{ background: 'var(--bk-stage)' }}
          >
            {/* Elevated book-page surface on desktop for EPUB; full-bleed on phones and PDFs. */}
            <div
              className={`relative h-full w-full overflow-hidden ${!isPdf ? 'md:rounded-2xl md:border' : ''}`}
              style={
                !isPdf
                  ? {
                      maxWidth: isMobile ? undefined : paperMaxW,
                      background: 'var(--bk-bg)',
                      borderColor: 'var(--bk-border)',
                      boxShadow: isMobile ? undefined : 'var(--bk-shadow)',
                    }
                  : { background: 'var(--bk-stage)' }
              }
            >
              <div ref={hostRef} className="absolute inset-0" style={{ background: isPdf ? 'var(--bk-stage)' : 'var(--bk-bg)' }} />
              <ListenBar
                sourceKey={listenKey}
                tone="book"
                ready={state === 'ready'}
                attach={(at) => (engineRef.current && state === 'ready' ? engineRef.current.resumeSpeech({ key: listenKey, title: book?.title || '' }, at) : null)}
              />
              {/* Whisper-soft book spine crease in desktop 2-column spread mode. */}
              {isDual && state === 'ready' && (
                <div
                  aria-hidden
                  className="pointer-events-none absolute inset-y-4 left-1/2 z-[1] hidden w-8 -translate-x-1/2 lg:block"
                  style={{
                    background:
                      typo.theme === 'dark'
                        ? 'linear-gradient(90deg, transparent 0%, rgba(0,0,0,0.22) 50%, transparent 100%)'
                        : typo.theme === 'sepia'
                          ? 'linear-gradient(90deg, transparent 0%, rgba(92,69,44,0.065) 50%, transparent 100%)'
                          : 'linear-gradient(90deg, transparent 0%, rgba(15,23,42,0.045) 50%, transparent 100%)',
                  }}
                />
              )}
            </div>

            {state === 'loading' && (
              <div className="pointer-events-none absolute inset-0 z-10 flex items-center justify-center">
                <div
                  className="flex items-center gap-2 rounded-full border px-4 py-2 text-[13px] shadow-sm backdrop-blur-md"
                  style={{ background: 'var(--bk-chrome)', borderColor: 'var(--bk-border)', color: 'var(--bk-muted)' }}
                >
                  <Loader2 className="h-4 w-4 animate-spin" style={{ color: 'var(--bk-accent)' }} /> 正在打开…
                  {receivedMB >= 1 && book && (
                    <span className="tabular-nums">
                      {receivedMB.toFixed(1)} / {(book.size / 1048576).toFixed(1)} MB
                    </span>
                  )}
                </div>
              </div>
            )}
            {state === 'error' && (
              <div className="absolute inset-0 z-10 flex flex-col items-center justify-center gap-3 px-6 text-center">
                <p className="text-[13px] text-tone-error">打开失败：{error}</p>
                <button type="button" className="ui-btn" onClick={onBack}>
                  返回书架
                </button>
              </div>
            )}
            {state === 'ready' && !isPdf && typo.flow === 'paginated' && (
              <>
                <button
                  type="button"
                  aria-label="上一页"
                  title="上一页（←）"
                  onClick={() => engineRef.current?.prev()}
                  className="absolute left-3 top-1/2 z-10 hidden h-10 w-10 -translate-y-1/2 items-center justify-center rounded-full border opacity-35 shadow-sm backdrop-blur-md transition-[opacity,transform,box-shadow] duration-[var(--duration-base)] ease-[var(--ease-spring-snappy)] hover:scale-105 hover:opacity-100 hover:shadow-md active:scale-95 md:flex lg:left-4"
                  style={{ background: 'var(--bk-chrome)', borderColor: 'var(--bk-border)', color: 'var(--bk-fg)' }}
                >
                  <ChevronLeft className="h-5 w-5" />
                </button>
                <button
                  type="button"
                  aria-label="下一页"
                  title="下一页（→）"
                  onClick={() => engineRef.current?.next()}
                  className="absolute right-3 top-1/2 z-10 hidden h-10 w-10 -translate-y-1/2 items-center justify-center rounded-full border opacity-35 shadow-sm backdrop-blur-md transition-[opacity,transform,box-shadow] duration-[var(--duration-base)] ease-[var(--ease-spring-snappy)] hover:scale-105 hover:opacity-100 hover:shadow-md active:scale-95 md:flex lg:right-4"
                  style={{ background: 'var(--bk-chrome)', borderColor: 'var(--bk-border)', color: 'var(--bk-fg)' }}
                >
                  <ChevronRight className="h-5 w-5" />
                </button>
              </>
            )}
          </div>
        </div>

        <ProgressBar
          loc={loc}
          disabled={state !== 'ready'}
          onSeek={handleSeek}
          onPrev={() => void engineRef.current?.prev()}
          onNext={() => void engineRef.current?.next()}
          onOpenToc={() => setPanel((p) => (p === 'toc' ? null : 'toc'))}
          readSeconds={book?.read_seconds || 0}
          totalPages={book?.pages || 0}
          bookmarks={bookmarkPositions}
          returnLoc={returnLoc}
          onReturn={() => {
            if (!returnLoc) return
            const target = returnLoc.locator
            setReturnLoc(null)
            void engineRef.current?.goTo(target)
          }}
          onDismissReturn={() => setReturnLoc(null)}
        />
      </div>

      {companion && wide && (
        <div className="h-full">
          <CompanionPanel
            articleId={bookId}
            chatURL={`/api/books/${bookId}/chat`}
            intro="问问关于正在读的这部分的任何事（会把阅读位置附近的文字和你在这一章的划线发给 AI）。在书里选中一段，可以只针对那一段翻译、解释或提问。"
            quick={BOOK_QUICK}
            extraBody={extraBody}
            pending={ask}
            onConsumed={() => setAsk(null)}
            onClose={() => setCompanion(false)}
            onOpenSettings={() => openPanelSettings('ai')}
          />
        </div>
      )}
      {companion && !wide && (
        <>
          <div aria-hidden className="fixed inset-0 z-30 bg-black/30" onClick={() => setCompanion(false)} />
          <div className="fixed inset-y-0 right-0 z-40 w-full max-w-[380px] shadow-2xl">
            <CompanionPanel
              articleId={bookId}
              chatURL={`/api/books/${bookId}/chat`}
              quick={BOOK_QUICK}
              extraBody={extraBody}
              pending={ask}
              onConsumed={() => setAsk(null)}
              onClose={() => setCompanion(false)}
              onOpenSettings={() => openPanelSettings('ai')}
            />
          </div>
        </>
      )}

      {sel && !noteDraft && (
        <Floating rect={sel.rect} onClose={() => setSel(null)}>
          <div className="flex flex-col gap-1">
            <div className="flex items-center gap-1.5">
              <Swatches
                value={pen.color}
                onPick={(c) => {
                  setPen((p) => ({ ...p, color: c }))
                  void createAnn(sel, { color: c })
                }}
              />
              <StylePicker value={pen.style} onPick={(s) => setPen((p) => ({ ...p, style: s }))} />
            </div>
            <div className="flex max-w-[460px] flex-wrap items-center gap-0.5">
              <ToolBtn icon={Highlighter} label="划线" onClick={() => void createAnn(sel)} />
              <ToolBtn icon={StickyNote} label="笔记" onClick={() => setNoteDraft({ sel, text: '' })} />
              <ToolBtn icon={Headphones} label="从这里听" onClick={() => listenFromHere(sel)} />
              <ToolBtn icon={Copy} label="复制" onClick={() => copyText(sel.text).then((ok) => (notify(ok ? '已复制' : COPY_FAILED, !ok), setSel(null)))} />
              <ToolBtn icon={Languages} label="翻译" onClick={() => (askAI(sel.text, SELECTION_PROMPTS.translate), setSel(null))} />
              <ToolBtn icon={Lightbulb} label="解释" onClick={() => (askAI(sel.text, SELECTION_PROMPTS.explain), setSel(null))} />
              <ToolBtn icon={MessageSquareQuote} label="问 AI" onClick={() => (askAI(sel.text), setSel(null))} />
              {featureOn('notes') && <ToolBtn icon={NotebookPen} label="引用到笔记" onClick={() => (setQuote({ markdown: quoteMd(sel.text, sel.chapter), title: `${bookTitle}读书笔记` }), setSel(null))} />}
              {featureOn('collect') && <ToolBtn icon={BookmarkPlus} label="收藏" onClick={() => (toCollect(sel.text, sel.chapter), setSel(null))} />}
              {featureOn('practice') && <ToolBtn icon={Layers} label="制卡" onClick={() => (setCards(sel.text), setSel(null))} />}
            </div>
          </div>
        </Floating>
      )}

      {noteDraft && (
        <Floating rect={noteDraft.sel.rect} width={380} onClose={() => closeNoteDraft(true)} onEscape={() => closeNoteDraft(false)}>
          <NoteEditor
            quote={noteDraft.sel.text}
            initial=""
            color={pen.color}
            onColor={(c) => setPen((p) => ({ ...p, color: c }))}
            onChange={(text) => setNoteDraft((d) => (d ? { ...d, text } : d))}
            onCancel={() => closeNoteDraft(false)}
            onSave={async (text) => {
              const a = await createAnn(noteDraft.sel, { note: text })
              if (a) setNoteDraft(null)
            }}
          />
        </Floating>
      )}

      {editing && (
        <Floating rect={editing.rect} width={380} onClose={closeEditing}>
          <div className="space-y-2 p-1">
            <div className="flex items-center gap-2">
              <Swatches value={editing.ann.color} onPick={(c) => void updateAnn(editing.ann, { color: c })} />
              <StylePicker value={editing.ann.style} onPick={(s) => void updateAnn(editing.ann, { style: s })} />
              <button type="button" className="ui-icon-btn ml-auto" title="关闭（Esc）" aria-label="关闭" onClick={closeEditing}>
                <X className="h-4 w-4" />
              </button>
            </div>
            <div className="line-clamp-3 border-l-2 pl-2 text-[12px] leading-relaxed text-muted" style={{ borderColor: annColor(editing.ann.color).solid }}>
              {editing.ann.exact}
            </div>
            <textarea
              value={editing.note}
              onChange={(e) => setEditing({ ...editing, note: e.target.value })}
              onBlur={() => editing.note !== editing.ann.note && void updateAnn(editing.ann, { note: editing.note })}
              placeholder="写下你的想法…"
              rows={6}
              className="ui-input min-h-[132px] w-full resize-y text-[13px] leading-relaxed"
            />
            <div className="flex flex-wrap items-center gap-0.5">
              <ToolBtn icon={Copy} label="复制" onClick={() => copyText(editing.ann.exact).then((ok) => notify(ok ? '已复制' : COPY_FAILED, !ok))} />
              <ToolBtn icon={MessageSquareQuote} label="问 AI" onClick={() => (askAI(editing.ann.exact), setEditing(null))} />
              {featureOn('notes') && <ToolBtn icon={NotebookPen} label="引用到笔记" onClick={() => (setQuote({ markdown: quoteMd(editing.ann.exact, editing.ann.chapter, editing.note), title: `${bookTitle}读书笔记` }), setEditing(null))} />}
              {featureOn('collect') && <ToolBtn icon={BookmarkPlus} label="收藏" onClick={() => (toCollect(editing.ann.exact, editing.ann.chapter, editing.note), setEditing(null))} />}
              <button type="button" onClick={() => void deleteAnn(editing.ann)} className="ml-auto inline-flex h-7 items-center gap-1 rounded-md px-2 text-[12px] text-tone-error hover:bg-tone-error-soft">
                <Trash2 className="h-3.5 w-3.5" /> 删除
              </button>
            </div>
          </div>
        </Floating>
      )}

      {quote && <QuoteToNoteDialog markdown={quote.markdown} newTitle={quote.title} onClose={() => setQuote(null)} />}
      {cards !== null && (
        <GenerateCardsModal open onClose={() => setCards(null)} title={`${bookTitle}${loc?.chapter ? ' · ' + loc.chapter : ''}`} text={cards} sourceKind="manual" sourceId={bookId} sourceUrl="" />
      )}
    </div>
  )
}

function ReaderIconBtn({
  active,
  className = '',
  children,
  ...props
}: React.ButtonHTMLAttributes<HTMLButtonElement> & { active?: boolean }) {
  return (
    <button
      type="button"
      {...props}
      className={`inline-flex h-8 w-8 shrink-0 items-center justify-center rounded-lg transition-[color,background-color,transform] duration-[var(--duration-fast)] hover:bg-[var(--bk-pill-bg)] active:scale-[0.92] disabled:opacity-40 ${className}`}
      style={{
        color: active ? 'var(--bk-accent)' : 'var(--bk-muted)',
        backgroundColor: active ? 'var(--bk-pill-bg)' : undefined,
      }}
    >
      {children}
    </button>
  )
}

function ReaderTop({ book, onBack, children }: { book: Book | null; onBack: () => void; children?: ReactNode }) {
  return (
    <div
      className="flex h-11 shrink-0 items-center gap-1 border-b px-2 backdrop-blur-md sm:px-3"
      style={{ background: 'var(--bk-chrome)', borderColor: 'var(--bk-border)', color: 'var(--bk-fg)' }}
    >
      <ReaderIconBtn title="返回书架" aria-label="返回书架" onClick={onBack}>
        <ArrowLeft className="h-4 w-4" />
      </ReaderIconBtn>
      <div className="min-w-0 flex-1 px-1">
        <div className="truncate text-[13.5px] font-medium leading-tight" style={{ color: 'var(--bk-fg)' }}>
          {book?.title || '…'}
        </div>
        {book?.author && (
          <div className="truncate text-[11px] leading-tight" style={{ color: 'var(--bk-muted)' }}>
            {book.author}
          </div>
        )}
      </div>
      {children}
    </div>
  )
}

function ProgressBar({
  loc,
  disabled,
  onSeek,
  onPrev,
  onNext,
  onOpenToc,
  readSeconds,
  totalPages,
  bookmarks,
  returnLoc,
  onReturn,
  onDismissReturn,
}: {
  loc: Loc | null
  disabled: boolean
  onSeek: (f: number) => void
  onPrev: () => void
  onNext: () => void
  onOpenToc: () => void
  readSeconds: number
  totalPages: number
  bookmarks: number[]
  returnLoc: { locator: string; percent: number } | null
  onReturn: () => void
  onDismissReturn: () => void
}) {
  const trackRef = useRef<HTMLDivElement | null>(null)
  const [drag, setDrag] = useState<number | null>(null)
  const [hover, setHover] = useState<number | null>(null)
  const pct = Math.min(1, Math.max(0, drag ?? loc?.percent ?? 0))
  const activePreview = drag ?? hover

  const fractionFromX = (clientX: number) => {
    const el = trackRef.current
    if (!el) return 0
    const r = el.getBoundingClientRect()
    if (r.width <= 0) return 0
    return Math.min(1, Math.max(0, (clientX - r.left) / r.width))
  }

  const onPointerDown = (e: React.PointerEvent<HTMLDivElement>) => {
    if (disabled) return
    e.currentTarget.setPointerCapture(e.pointerId)
    const f = fractionFromX(e.clientX)
    setDrag(f)
    setHover(f)
  }

  const onPointerMove = (e: React.PointerEvent<HTMLDivElement>) => {
    if (disabled) return
    const f = fractionFromX(e.clientX)
    setHover(f)
    if (drag !== null) setDrag(f)
  }

  const commitDrag = () => {
    if (drag !== null) {
      const target = drag
      setDrag(null)
      onSeek(target)
    }
  }

  const onKeyDown = (e: React.KeyboardEvent<HTMLDivElement>) => {
    if (disabled) return
    const step = e.key === 'PageUp' || e.key === 'PageDown' ? 0.05 : 0.01
    if (e.key === 'ArrowRight' || e.key === 'ArrowUp' || e.key === 'PageUp') {
      e.preventDefault()
      onSeek(Math.min(1, pct + step))
    } else if (e.key === 'ArrowLeft' || e.key === 'ArrowDown' || e.key === 'PageDown') {
      e.preventDefault()
      onSeek(Math.max(0, pct - step))
    } else if (e.key === 'Home') {
      e.preventDefault()
      onSeek(0)
    } else if (e.key === 'End') {
      e.preventDefault()
      onSeek(1)
    }
  }

  const pctLabel = `${(pct * 100).toFixed(1)}%`
  const pageInfo = loc?.pageLabel ? (totalPages > 0 ? `${loc.pageLabel} / ${totalPages} 页` : `第 ${loc.pageLabel} 页`) : ''
  const previewPct = activePreview !== null ? activePreview : pct
  const previewClamped = Math.min(94, Math.max(6, previewPct * 100))
  const previewPage = totalPages > 0 ? Math.min(totalPages, Math.max(1, Math.round(previewPct * totalPages) || 1)) : 0

  const scrubber = (
    <div
      ref={trackRef}
      role="slider"
      tabIndex={disabled ? -1 : 0}
      aria-label="阅读进度"
      aria-valuemin={0}
      aria-valuemax={100}
      aria-valuenow={Math.round(pct * 1000) / 10}
      aria-valuetext={`${pctLabel}${pageInfo ? `，${pageInfo}` : ''}`}
      onPointerDown={onPointerDown}
      onPointerMove={onPointerMove}
      onPointerUp={commitDrag}
      onPointerCancel={() => setDrag(null)}
      onPointerLeave={() => {
        if (drag === null) setHover(null)
      }}
      onKeyDown={onKeyDown}
      className={`group/scrub relative flex h-8 min-w-0 flex-1 touch-none select-none items-center ${disabled ? 'pointer-events-none opacity-45' : 'cursor-pointer'}`}
    >
      {/* Floating scrub preview bubble */}
      {activePreview !== null && !disabled && (
        <div
          className="pointer-events-none absolute -top-8 z-20 -translate-x-1/2 whitespace-nowrap rounded-full border px-2.5 py-0.5 text-[11px] font-medium tabular-nums shadow-md backdrop-blur-md"
          style={{
            left: `${previewClamped}%`,
            background: 'var(--bk-chrome)',
            borderColor: 'var(--bk-border)',
            color: 'var(--bk-fg)',
          }}
        >
          {(previewPct * 100).toFixed(1)}%
          {previewPage > 0 ? <span style={{ color: 'var(--bk-muted)' }}> · 第 {previewPage} 页</span> : null}
        </div>
      )}

      {/* Track rail */}
      <div
        className={`relative w-full overflow-visible rounded-full transition-[height] duration-[var(--duration-fast)] ${
          drag !== null ? 'h-[6px]' : 'h-[4px] group-hover/scrub:h-[6px]'
        }`}
        style={{ background: 'var(--bk-track)' }}
      >
        {/* Filled progress */}
        <div
          className="absolute inset-y-0 left-0 rounded-full"
          style={{
            width: `${pct * 100}%`,
            background: 'var(--bk-accent)',
          }}
        />
        {/* Bookmark tick marks */}
        {bookmarks.map((pos, i) => (
          <span
            key={i}
            aria-hidden
            className="pointer-events-none absolute top-1/2 h-2 w-[3px] -translate-x-1/2 -translate-y-1/2 rounded-full opacity-75"
            style={{
              left: `${Math.min(100, Math.max(0, pos * 100))}%`,
              background: pos <= pct ? 'var(--bk-bg)' : 'var(--bk-accent)',
            }}
          />
        ))}
        {/* Hover ghost hairline */}
        {hover !== null && drag === null && !disabled && (
          <span
            aria-hidden
            className="pointer-events-none absolute top-1/2 h-2.5 w-[2px] -translate-x-1/2 -translate-y-1/2 rounded-full opacity-50"
            style={{ left: `${hover * 100}%`, background: 'var(--bk-fg)' }}
          />
        )}
        {/* Precision thumb */}
        <span
          aria-hidden
          className={`pointer-events-none absolute top-1/2 -translate-x-1/2 -translate-y-1/2 rounded-full border-2 shadow-sm transition-[transform,opacity] duration-[var(--duration-fast)] ${
            drag !== null ? 'h-3.5 w-3.5 scale-110 opacity-100' : 'h-3 w-3 opacity-85 group-hover/scrub:scale-110 group-hover/scrub:opacity-100'
          }`}
          style={{
            left: `${pct * 100}%`,
            background: 'var(--bk-accent)',
            borderColor: 'var(--bk-bg)',
          }}
        />
      </div>
    </div>
  )

  const returnPill = returnLoc ? (
    <span
      className="inline-flex shrink-0 items-center gap-1 rounded-full border pl-2 pr-1 py-0.5 text-[11px] tabular-nums"
      style={{ background: 'var(--bk-pill-bg)', borderColor: 'var(--bk-border)', color: 'var(--bk-fg)' }}
    >
      <button type="button" onClick={onReturn} className="inline-flex items-center gap-1 font-medium hover:underline" style={{ color: 'var(--bk-accent)' }}>
        <RotateCcw className="h-3 w-3" /> 回到 {Math.round(returnLoc.percent * 100)}%
      </button>
      <button type="button" aria-label="忽略返回" onClick={onDismissReturn} className="rounded-full p-0.5 opacity-60 hover:opacity-100">
        <X className="h-2.5 w-2.5" />
      </button>
    </span>
  ) : null

  return (
    <div
      className="shrink-0 border-t backdrop-blur-md"
      style={{ background: 'var(--bk-chrome)', borderColor: 'var(--bk-border)', color: 'var(--bk-muted)' }}
    >
      {/* Desktop single-row footer */}
      <div className="hidden h-12 items-center gap-3 px-4 text-[12px] sm:flex lg:px-6">
        <div className="flex min-w-0 max-w-[32%] shrink-0 items-center gap-1">
          <ReaderIconBtn disabled={disabled} title="上一页" aria-label="上一页" onClick={onPrev} className="!h-7 !w-7">
            <ChevronLeft className="h-4 w-4" />
          </ReaderIconBtn>
          <ReaderIconBtn disabled={disabled} title="下一页" aria-label="下一页" onClick={onNext} className="!h-7 !w-7">
            <ChevronRight className="h-4 w-4" />
          </ReaderIconBtn>
          <button
            type="button"
            onClick={onOpenToc}
            title={loc?.chapter ? `${loc.chapter}（点击打开目录）` : '打开目录'}
            className="min-w-0 truncate rounded-md px-1.5 py-1 text-left transition-colors hover:bg-[var(--bk-pill-bg)] hover:text-[var(--bk-fg)]"
            style={{ color: 'var(--bk-muted)' }}
          >
            {loc?.chapter || '目录'}
          </button>
        </div>

        <div className="flex min-w-0 flex-1 items-center gap-2.5">
          {scrubber}
          {returnPill}
        </div>

        <div className="flex shrink-0 items-center gap-2.5 tabular-nums">
          <span className="font-medium" style={{ color: 'var(--bk-fg)' }}>
            {pctLabel}
          </span>
          {pageInfo && <span>{pageInfo}</span>}
          {readSeconds > 0 && (
            <span className="hidden items-center gap-1 md:inline-flex" title="本书累计阅读时长">
              <Clock className="h-3 w-3 opacity-75" />
              {formatDuration(readSeconds)}
            </span>
          )}
        </div>
      </div>

      {/* Mobile compact two-tier footer */}
      <div className="flex flex-col gap-0.5 px-3 pb-1.5 pt-1.5 text-[11.5px] sm:hidden">
        <div className="flex items-center justify-between gap-2">
          <button
            type="button"
            onClick={onOpenToc}
            className="min-w-0 flex-1 truncate text-left font-normal"
            style={{ color: 'var(--bk-muted)' }}
          >
            {loc?.chapter || '点击查看目录'}
          </button>
          <div className="flex shrink-0 items-center gap-1.5 tabular-nums">
            {returnPill}
            <span className="font-medium" style={{ color: 'var(--bk-fg)' }}>
              {pctLabel}
            </span>
            {pageInfo && <span>· {pageInfo}</span>}
          </div>
        </div>
        <div className="flex items-center gap-1.5">
          <ReaderIconBtn disabled={disabled} title="上一页" aria-label="上一页" onClick={onPrev} className="!h-8 !w-8">
            <ChevronLeft className="h-4 w-4" />
          </ReaderIconBtn>
          {scrubber}
          <ReaderIconBtn disabled={disabled} title="下一页" aria-label="下一页" onClick={onNext} className="!h-8 !w-8">
            <ChevronRight className="h-4 w-4" />
          </ReaderIconBtn>
        </div>
      </div>
    </div>
  )
}

function NoteEditor({ quote, initial, color, onColor, onChange, onSave, onCancel }: { quote: string; initial: string; color: AnnColor; onColor: (c: AnnColor) => void; onChange?: (t: string) => void; onSave: (t: string) => void; onCancel: () => void }) {
  const [text, setText] = useState(initial)
  const [busy, setBusy] = useState(false)
  return (
    <div className="space-y-2 p-1">
      <div className="line-clamp-3 border-l-2 pl-2 text-[12px] leading-relaxed text-muted" style={{ borderColor: annColor(color).solid }}>
        {quote}
      </div>
      <textarea
        autoFocus
        value={text}
        onChange={(e) => {
          setText(e.target.value)
          onChange?.(e.target.value)
        }}
        onKeyDown={(e) => {
          if (e.key === 'Enter' && (e.metaKey || e.ctrlKey)) {
            setBusy(true)
            onSave(text)
          }
        }}
        placeholder="写下你的想法…（Ctrl/⌘ + Enter 保存）"
        rows={6}
        className="ui-input min-h-[132px] w-full resize-y text-[13px] leading-relaxed"
      />
      <div className="flex items-center gap-2">
        <Swatches value={color} onPick={onColor} />
        <div className="ml-auto flex gap-1.5">
          <button type="button" className="ui-btn" onClick={onCancel}>
            取消
          </button>
          <button
            type="button"
            className="ui-btn ui-btn-primary"
            disabled={busy || !text.trim()}
            onClick={() => {
              setBusy(true)
              onSave(text)
            }}
          >
            保存笔记
          </button>
        </div>
      </div>
    </div>
  )
}

function ReaderMoreMenu({
  anchor,
  panel,
  annsCount,
  bookmarkHere,
  ready,
  notesEnabled,
  exporting,
  markdownURL,
  onClose,
  onTogglePanel,
  onToggleBookmark,
  onExportNote,
}: {
  anchor: DOMRect
  panel: Panel
  annsCount: number
  bookmarkHere: boolean
  ready: boolean
  notesEnabled: boolean
  exporting: boolean
  markdownURL: string
  onClose: () => void
  onTogglePanel: (p: 'notes' | 'search') => void
  onToggleBookmark: () => void
  onExportNote: () => void
}) {
  const left = Math.max(8, Math.min(window.innerWidth - 200, anchor.right - 192))
  const top = Math.min(window.innerHeight - 240, anchor.bottom + 6)
  return createPortal(
    <>
      <div className="fixed inset-0 z-40" onClick={onClose} />
      <div
        data-book-float
        className="ui-pop fixed z-50 w-48 rounded-xl border border-hairline bg-canvas p-1.5 shadow-xl"
        style={{ left, top }}
      >
        <button
          type="button"
          className={`flex h-9 w-full items-center gap-2.5 rounded-lg px-2.5 text-left text-[13px] ${panel === 'notes' ? 'bg-primary-soft font-medium text-primary' : 'text-body hover:bg-surface'}`}
          onClick={() => (onTogglePanel('notes'), onClose())}
        >
          <Highlighter className="h-4 w-4 shrink-0" /> 划线与笔记{annsCount ? `（${annsCount}）` : ''}
        </button>
        <button
          type="button"
          className={`flex h-9 w-full items-center gap-2.5 rounded-lg px-2.5 text-left text-[13px] ${panel === 'search' ? 'bg-primary-soft font-medium text-primary' : 'text-body hover:bg-surface'}`}
          onClick={() => (onTogglePanel('search'), onClose())}
        >
          <Search className="h-4 w-4 shrink-0" /> 书内搜索
        </button>
        <button
          type="button"
          disabled={!ready}
          className={`flex h-9 w-full items-center gap-2.5 rounded-lg px-2.5 text-left text-[13px] disabled:opacity-40 ${bookmarkHere ? 'font-medium text-primary' : 'text-body hover:bg-surface'}`}
          onClick={() => (onToggleBookmark(), onClose())}
        >
          {bookmarkHere ? <BookmarkCheck className="h-4 w-4 shrink-0" /> : <BookmarkPlus className="h-4 w-4 shrink-0" />}
          {bookmarkHere ? '移除当前书签' : '添加书签'}
        </button>
        <div className="my-1 border-t border-hairline-soft" />
        {notesEnabled && (
          <button
            type="button"
            disabled={exporting}
            className="flex h-9 w-full items-center gap-2.5 rounded-lg px-2.5 text-left text-[13px] text-body hover:bg-surface disabled:opacity-40"
            onClick={() => (onExportNote(), onClose())}
          >
            {exporting ? <Loader2 className="h-4 w-4 shrink-0 animate-spin" /> : <NotebookPen className="h-4 w-4 shrink-0" />} 导出为笔记
          </button>
        )}
        <a
          href={markdownURL}
          className="flex h-9 w-full items-center gap-2.5 rounded-lg px-2.5 text-left text-[13px] text-body hover:bg-surface"
          onClick={onClose}
        >
          <FileDown className="h-4 w-4 shrink-0" /> 下载 Markdown
        </a>
      </div>
    </>,
    document.body,
  )
}

function TypographyPanel({ anchor, typo, pdf, onChange, onClose }: { anchor: DOMRect; typo: Typography; pdf: boolean; onChange: (patch: Partial<Typography>) => void; onClose: () => void }) {
  const ref = useRef<HTMLDivElement | null>(null)
  const [pos, setPos] = useState<{ left: number; top: number } | null>(null)
  useLayoutEffect(() => {
    const el = ref.current
    if (!el) return
    const place = () => {
      const m = 8
      const w = el.offsetWidth
      const h = el.offsetHeight
      const left = Math.max(m, Math.min(window.innerWidth - w - m, anchor.right - w))
      const top = Math.max(m, Math.min(window.innerHeight - h - m, anchor.bottom + 8))
      setPos({ left, top })
    }
    place()
    window.addEventListener('resize', place)
    return () => window.removeEventListener('resize', place)
  }, [anchor])
  useEffect(() => {
    const h = (e: MouseEvent) => {
      if (ref.current && !ref.current.contains(e.target as Node) && !(e.target as HTMLElement).closest('[aria-label="排版与主题"]')) onClose()
    }
    const key = (e: KeyboardEvent) => e.key === 'Escape' && onClose()
    document.addEventListener('mousedown', h)
    window.addEventListener('keydown', key)
    return () => {
      document.removeEventListener('mousedown', h)
      window.removeEventListener('keydown', key)
    }
  }, [onClose])
  const Row = ({ label, value, children }: { label: string; value?: string; children: ReactNode }) => (
    <div className="flex items-center justify-between gap-3">
      <span className="text-[12px] text-muted">
        {label}
        {value ? <span className="ml-1.5 font-medium tabular-nums text-ink">{value}</span> : null}
      </span>
      <div className="flex items-center gap-1">{children}</div>
    </div>
  )
  const Seg = <T extends string | number>({ items, value, onPick }: { items: [T, string][]; value: T; onPick: (v: T) => void }) => (
    <div className="inline-flex items-center rounded-lg border border-hairline bg-surface p-0.5">
      {items.map(([v, label]) => (
        <button
          key={String(v)}
          type="button"
          onClick={() => onPick(v)}
          className={`h-6 rounded-md px-2 text-[12px] transition-colors ${value === v ? 'bg-canvas font-medium text-ink shadow-xs' : 'text-muted hover:text-ink'}`}
        >
          {label}
        </button>
      ))}
    </div>
  )
  const Step = ({ onClick, children }: { onClick: () => void; children: ReactNode }) => (
    <button type="button" onClick={onClick} className="h-7 min-w-8 rounded-lg border border-hairline bg-surface/60 px-2 text-[12px] font-medium text-body hover:bg-surface-strong hover:text-ink">
      {children}
    </button>
  )
  return createPortal(
    <div
      ref={ref}
      data-book-float
      className="ui-pop fixed z-50 w-[min(288px,calc(100vw-16px))] space-y-3 rounded-xl border border-hairline bg-canvas p-3.5 text-ink shadow-xl"
      style={{ left: pos?.left ?? 0, top: pos?.top ?? 0, visibility: pos ? undefined : 'hidden' }}
    >
      <div className="grid grid-cols-3 gap-1.5">
        {(Object.keys(THEMES) as Typography['theme'][]).map((t) => {
          const on = typo.theme === t
          return (
            <button
              key={t}
              type="button"
              onClick={() => onChange({ theme: t })}
              className={`flex h-9 items-center justify-center gap-1.5 rounded-lg border text-[12px] font-medium transition-[border-color,box-shadow] ${
                on ? 'border-primary ring-2 ring-primary/20' : 'border-hairline hover:border-hairline-strong'
              }`}
              style={{ background: THEMES[t].bg, color: THEMES[t].fg }}
            >
              <span className="h-2 w-2 rounded-full" style={{ background: THEMES[t].accent }} />
              {THEMES[t].label}
            </button>
          )
        })}
      </div>
      {pdf ? (
        <Row label="缩放" value={`${Math.round(typo.zoom * 100)}%`}>
          <Step onClick={() => onChange({ zoom: Math.max(0.5, Math.round((typo.zoom - 0.1) * 10) / 10) })}>−</Step>
          <Step onClick={() => onChange({ zoom: 1 })}>适宽</Step>
          <Step onClick={() => onChange({ zoom: Math.min(3, Math.round((typo.zoom + 0.1) * 10) / 10) })}>+</Step>
        </Row>
      ) : (
        <>
          <Row label="字体">
            <Seg<BookFont>
              items={[
                ['default', '默认'],
                ['serif', '宋体'],
                ['sans', '黑体'],
              ]}
              value={typo.font || 'default'}
              onPick={(font) => onChange({ font })}
            />
          </Row>
          <Row label="字号" value={`${typo.fontSize}%`}>
            <Step onClick={() => onChange({ fontSize: Math.max(70, typo.fontSize - 10) })}>A−</Step>
            <Step onClick={() => onChange({ fontSize: Math.min(200, typo.fontSize + 10) })}>A+</Step>
          </Row>
          <Row label="行距" value={typo.lineHeight.toFixed(1)}>
            <Step onClick={() => onChange({ lineHeight: Math.max(1.2, Math.round((typo.lineHeight - 0.1) * 10) / 10) })}>−</Step>
            <Step onClick={() => onChange({ lineHeight: Math.min(2.4, Math.round((typo.lineHeight + 0.1) * 10) / 10) })}>+</Step>
          </Row>
          <Row label="版心宽度">
            <Seg<number>
              items={[
                [620, '窄'],
                [760, '中'],
                [1100, '双栏'],
              ]}
              value={typo.width}
              onPick={(width) => onChange({ width })}
            />
          </Row>
          <Row label="翻页方式">
            <Seg<Typography['flow']>
              items={[
                ['paginated', '翻页'],
                ['scrolled', '滚动'],
              ]}
              value={typo.flow}
              onPick={(flow) => onChange({ flow })}
            />
          </Row>
        </>
      )}
    </div>,
    document.body,
  )
}
