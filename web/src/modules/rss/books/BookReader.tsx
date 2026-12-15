import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import { createPortal } from 'react-dom'
import {
  ArrowLeft,
  Bookmark,
  BookmarkCheck,
  BookmarkPlus,
  ChevronLeft,
  ChevronRight,
  Copy,
  Download,
  FileDown,
  Highlighter,
  Languages,
  Layers,
  Lightbulb,
  List,
  Loader2,
  MessageSquareQuote,
  NotebookPen,
  Search,
  Sparkles,
  StickyNote,
  Trash2,
  Type,
  X,
} from 'lucide-react'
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
import { coverDataURL, DEFAULT_TYPOGRAPHY, THEMES, type Loc, type ReaderEngine, type SearchHit, type SelInfo, type TocItem, type Typography } from './engine'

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
  const [loc, setLoc] = useState<Loc | null>(null)
  const [panel, setPanel] = useState<Panel>(null)
  const [filter, setFilter] = useState<NotesFilter>('all')
  const [typo, setTypo] = useState<Typography>(loadTypography)
  const [typoOpen, setTypoOpen] = useState(false)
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
  const wide = typeof window !== 'undefined' && window.matchMedia('(min-width: 1280px)').matches

  bookRef.current = book

  useEffect(() => {
    localStorage.setItem('dashbord_books_companion', companion ? '1' : '0')
  }, [companion])

  // ---------------------------------------------------------------- progress & reading time

  const flushProgress = useCallback(() => {
    window.clearTimeout(progressTimer.current)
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
    setState('loading')
    ;(async () => {
      try {
        const { book: b, device_id: deviceId } = await booksApi.get(bookId)
        if (cancelled) return
        setBook(b)
        if (b.file_state !== 'local') {
          setState('nofile')
          return
        }
        const res = await fetch(booksApi.fileURL(bookId))
        if (!res.ok) throw new Error(res.status === 404 ? '这本书的文件不在本机' : `HTTP ${res.status}`)
        const blob = await res.blob()
        if (cancelled || !hostRef.current) return
        const events = {
          onRelocate: (l: Loc) => {
            setLoc(l)
            pendingProgress.current = l
            window.clearTimeout(progressTimer.current)
            progressTimer.current = window.setTimeout(flushProgress, 2000)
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
        const opened = await engine.open(blob, b.file_name || `${b.title}.${b.format}`, start)
        if (cancelled) return
        if (mine && other) setAhead(other)
        setToc(opened.toc)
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
  }

  const onKeyRef = useRef<(e: KeyboardEvent) => void>(() => {})
  onKeyRef.current = (e: KeyboardEvent) => {
    const t = e.target as HTMLElement | null
    if (t && (t.isContentEditable || ['INPUT', 'TEXTAREA', 'SELECT'].includes(t.tagName))) return
    if (e.metaKey || e.ctrlKey || e.altKey) return
    const eng = engineRef.current
    if (!eng) return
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

  if (state === 'nofile' && book) {
    return (
      <div className="flex h-full flex-col">
        <ReaderTop book={book} onBack={onBack} />
        <div className="flex flex-1 flex-col items-center justify-center gap-3 px-6 text-center">
          {book.cover ? <img src={book.cover} alt="" className="h-40 rounded shadow" /> : null}
          <div className="text-[15px] font-medium text-ink">{book.title}</div>
          {book.file_state === 'remote' ? (
            <>
              <p className="max-w-sm text-[13px] text-muted">这本书的文件在同步存储里（来自 {book.origin_device || '其他设备'}），下载到本机后就能阅读，阅读进度和划线已经同步过来了。</p>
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
            <p className="max-w-sm text-[13px] text-muted">
              这本书的文件只在 {book.origin_device || '其他设备'} 上。在那台设备上开启「书架」同步并上传文件后，这里就可以下载；也可以把同一个文件直接导入本机，会自动接上进度和划线。
            </p>
          )}
        </div>
      </div>
    )
  }

  return (
    <div className="flex h-full min-w-0">
      <div className="flex min-w-0 flex-1 flex-col">
        <ReaderTop book={book} onBack={onBack}>
          <button type="button" className={`ui-icon-btn ${panel === 'toc' ? 'text-primary' : ''}`} title="目录" aria-label="目录" onClick={() => setPanel((p) => (p === 'toc' ? null : 'toc'))}>
            <List className="h-4 w-4" />
          </button>
          <button type="button" className={`ui-icon-btn ${panel === 'notes' ? 'text-primary' : ''}`} title="划线与笔记" aria-label="划线与笔记" onClick={() => setPanel((p) => (p === 'notes' ? null : 'notes'))}>
            <Highlighter className="h-4 w-4" />
          </button>
          <button type="button" className={`ui-icon-btn ${panel === 'search' ? 'text-primary' : ''}`} title="书内搜索" aria-label="书内搜索" onClick={() => setPanel((p) => (p === 'search' ? null : 'search'))}>
            <Search className="h-4 w-4" />
          </button>
          <button type="button" className={`ui-icon-btn ${bookmarkHere ? 'text-primary' : ''}`} title={bookmarkHere ? '移除书签' : '加书签'} aria-label="书签" onClick={toggleBookmark} disabled={state !== 'ready'}>
            {bookmarkHere ? <BookmarkCheck className="h-4 w-4" /> : <BookmarkPlus className="h-4 w-4" />}
          </button>
          <div className="relative">
            <button type="button" className={`ui-icon-btn ${typoOpen ? 'text-primary' : ''}`} title="排版与主题" aria-label="排版与主题" onClick={() => setTypoOpen((x) => !x)}>
              <Type className="h-4 w-4" />
            </button>
            {typoOpen && <TypographyPanel typo={typo} pdf={book?.format === 'pdf'} onChange={setTypo} onClose={() => setTypoOpen(false)} />}
          </div>
          {featureOn('notes') && (
            <button type="button" className="ui-icon-btn" disabled={exporting} title="把全部划线与笔记导出为一篇笔记（再次导出会更新同一篇）" aria-label="导出为笔记" onClick={exportNote}>
              {exporting ? <Loader2 className="h-4 w-4 animate-spin" /> : <NotebookPen className="h-4 w-4" />}
            </button>
          )}
          <a className="ui-icon-btn" href={booksApi.exportMarkdownURL(bookId)} title="下载划线与笔记（Markdown）" aria-label="下载 Markdown">
            <FileDown className="h-4 w-4" />
          </a>
          <button type="button" className={`ui-icon-btn ${companion ? 'text-primary' : ''}`} title="AI 伴读 (a)" aria-label="AI 伴读" aria-pressed={companion} onClick={() => setCompanion((x) => !x)}>
            <Sparkles className="h-4 w-4" />
          </button>
        </ReaderTop>

        {ahead && (
          <div className="flex items-center gap-2 border-b border-hairline bg-primary-soft px-4 py-1.5 text-[12px] text-ink">
            <span className="min-w-0 flex-1 truncate">
              在 {ahead.device_name || '其他设备'} 上读到 {Math.round(ahead.percent * 100)}%{ahead.chapter ? `（${ahead.chapter}）` : ''}
            </span>
            <button
              type="button"
              className="shrink-0 font-medium text-primary hover:underline"
              onClick={() => {
                void engineRef.current?.goTo(ahead.locator)
                setAhead(null)
              }}
            >
              跳转
            </button>
            <button type="button" aria-label="忽略" className="shrink-0 text-muted hover:text-ink" onClick={() => setAhead(null)}>
              <X className="h-3.5 w-3.5" />
            </button>
          </div>
        )}

        <div className="flex min-h-0 flex-1">
          {panel && (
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
                    <p className="p-4 text-[12px] text-muted">这本书没有目录。</p>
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
                            <div className="mt-1 hidden gap-2 text-[11px] text-muted group-hover:flex">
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
          )}

          <div className="relative min-w-0 flex-1">
            <div ref={hostRef} className="absolute inset-0" style={{ background: THEMES[typo.theme].bg }} />
            {state === 'loading' && (
              <div className="absolute inset-0 flex items-center justify-center gap-2 text-[13px] text-muted">
                <Loader2 className="h-4 w-4 animate-spin" /> 正在打开…
              </div>
            )}
            {state === 'error' && (
              <div className="absolute inset-0 flex flex-col items-center justify-center gap-2 px-6 text-center">
                <p className="text-[13px] text-tone-error">打开失败：{error}</p>
                <button type="button" className="ui-btn" onClick={onBack}>
                  返回书架
                </button>
              </div>
            )}
            {state === 'ready' && book?.format !== 'pdf' && (
              <>
                <button type="button" aria-label="上一页" onClick={() => engineRef.current?.prev()} className="absolute inset-y-0 left-0 z-10 hidden w-10 items-center justify-center text-muted-soft opacity-0 hover:opacity-100 sm:flex">
                  <ChevronLeft className="h-6 w-6" />
                </button>
                <button type="button" aria-label="下一页" onClick={() => engineRef.current?.next()} className="absolute inset-y-0 right-0 z-10 hidden w-10 items-center justify-center text-muted-soft opacity-0 hover:opacity-100 sm:flex">
                  <ChevronRight className="h-6 w-6" />
                </button>
              </>
            )}
          </div>
        </div>

        <ProgressBar loc={loc} disabled={state !== 'ready'} onSeek={(f) => engineRef.current?.goToFraction(f)} readSeconds={book?.read_seconds || 0} />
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

function ReaderTop({ book, onBack, children }: { book: Book | null; onBack: () => void; children?: ReactNode }) {
  return (
    <div className="flex h-11 shrink-0 items-center gap-1 border-b border-hairline bg-canvas px-2">
      <button type="button" className="ui-icon-btn" title="返回书架" aria-label="返回书架" onClick={onBack}>
        <ArrowLeft className="h-4 w-4" />
      </button>
      <div className="min-w-0 flex-1 px-1">
        <div className="truncate text-[13px] font-medium text-ink">{book?.title || '…'}</div>
        {book?.author && <div className="truncate text-[11px] text-muted">{book.author}</div>}
      </div>
      {children}
    </div>
  )
}

function ProgressBar({ loc, disabled, onSeek, readSeconds }: { loc: Loc | null; disabled: boolean; onSeek: (f: number) => void; readSeconds: number }) {
  const [drag, setDrag] = useState<number | null>(null)
  const pct = drag ?? loc?.percent ?? 0
  return (
    <div className="flex h-9 shrink-0 items-center gap-3 border-t border-hairline bg-canvas px-4 text-[11px] text-muted">
      <span className="hidden min-w-0 max-w-[40%] truncate sm:block" title={loc?.chapter}>
        {loc?.chapter || ' '}
      </span>
      <input
        type="range"
        min={0}
        max={1000}
        disabled={disabled}
        value={Math.round(pct * 1000)}
        onChange={(e) => setDrag(Number(e.target.value) / 1000)}
        onPointerUp={() => {
          if (drag != null) onSeek(drag)
          setDrag(null)
        }}
        onKeyUp={() => {
          if (drag != null) onSeek(drag)
          setDrag(null)
        }}
        className="min-w-0 flex-1 accent-[var(--color-primary)]"
        aria-label="阅读进度"
      />
      <span className="shrink-0 tabular-nums">
        {(pct * 100).toFixed(1)}%{loc?.pageLabel ? ` · 第 ${loc.pageLabel} 页` : ''}
      </span>
      {readSeconds > 0 && <span className="hidden shrink-0 md:inline">已读 {formatDuration(readSeconds)}</span>}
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

function TypographyPanel({ typo, pdf, onChange, onClose }: { typo: Typography; pdf: boolean; onChange: (t: Typography) => void; onClose: () => void }) {
  const ref = useRef<HTMLDivElement | null>(null)
  useEffect(() => {
    const h = (e: MouseEvent) => {
      if (ref.current && !ref.current.contains(e.target as Node) && !(e.target as HTMLElement).closest('[aria-label="排版与主题"]')) onClose()
    }
    document.addEventListener('mousedown', h)
    return () => document.removeEventListener('mousedown', h)
  }, [onClose])
  const set = (p: Partial<Typography>) => onChange({ ...typo, ...p })
  const Row = ({ label, children }: { label: string; children: ReactNode }) => (
    <div className="flex items-center justify-between gap-3">
      <span className="text-[12px] text-muted">{label}</span>
      <div className="flex items-center gap-1">{children}</div>
    </div>
  )
  const Step = ({ onClick, children }: { onClick: () => void; children: ReactNode }) => (
    <button type="button" onClick={onClick} className="h-7 min-w-7 rounded-md border border-hairline px-2 text-[12px] text-body hover:bg-surface">
      {children}
    </button>
  )
  return (
    <div ref={ref} className="ui-pop absolute right-0 top-9 z-40 w-64 space-y-3 rounded-lg border border-hairline bg-canvas p-3 shadow-lg">
      <Row label="主题">
        {(Object.keys(THEMES) as Typography['theme'][]).map((t) => (
          <button key={t} type="button" onClick={() => set({ theme: t })} className={`h-7 rounded-md border px-2 text-[12px] ${typo.theme === t ? 'border-primary' : 'border-hairline'}`} style={{ background: THEMES[t].bg, color: THEMES[t].fg }}>
            {THEMES[t].label}
          </button>
        ))}
      </Row>
      {pdf ? (
        <Row label={`缩放 ${Math.round(typo.zoom * 100)}%`}>
          <Step onClick={() => set({ zoom: Math.max(0.5, Math.round((typo.zoom - 0.1) * 10) / 10) })}>−</Step>
          <Step onClick={() => set({ zoom: 1 })}>适宽</Step>
          <Step onClick={() => set({ zoom: Math.min(3, Math.round((typo.zoom + 0.1) * 10) / 10) })}>+</Step>
        </Row>
      ) : (
        <>
          <Row label={`字号 ${typo.fontSize}%`}>
            <Step onClick={() => set({ fontSize: Math.max(70, typo.fontSize - 10) })}>A−</Step>
            <Step onClick={() => set({ fontSize: Math.min(200, typo.fontSize + 10) })}>A+</Step>
          </Row>
          <Row label={`行距 ${typo.lineHeight.toFixed(1)}`}>
            <Step onClick={() => set({ lineHeight: Math.max(1.2, Math.round((typo.lineHeight - 0.1) * 10) / 10) })}>−</Step>
            <Step onClick={() => set({ lineHeight: Math.min(2.4, Math.round((typo.lineHeight + 0.1) * 10) / 10) })}>+</Step>
          </Row>
          <Row label="版心宽度">
            {[
              [620, '窄'],
              [760, '中'],
              [1100, '双栏'],
            ].map(([w, l]) => (
              <Step key={w} onClick={() => set({ width: Number(w) })}>
                <span className={typo.width === w ? 'text-primary' : ''}>{l}</span>
              </Step>
            ))}
          </Row>
          <Row label="翻页方式">
            <Step onClick={() => set({ flow: 'paginated' })}>
              <span className={typo.flow === 'paginated' ? 'text-primary' : ''}>翻页</span>
            </Step>
            <Step onClick={() => set({ flow: 'scrolled' })}>
              <span className={typo.flow === 'scrolled' ? 'text-primary' : ''}>滚动</span>
            </Step>
          </Row>
        </>
      )}
    </div>
  )
}
