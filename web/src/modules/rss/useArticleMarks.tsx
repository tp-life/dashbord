import { useCallback, useEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import { BookmarkPlus, Copy, Layers, MessageSquareQuote, NotebookPen, StickyNote, X } from 'lucide-react'
import { useShell } from '../../shell/context'
import { useFeatures } from '../../shell/features'
import { useLiveEvent } from '../../shell/live'
import { copyText, COPY_FAILED } from '../../ui/clipboard'
import { GenerateCardsModal } from '../../components/GenerateCardsModal'
import { collectApi, openCollectItem } from '../collect/api'
import { AnnotationEditor, Floating, loadPen, NoteEditor, savePen, ToolBtn, type AnchorRect } from './annotateUI'
import { ANN_COLORS, annColor, type AnnColor, type AnnStyle } from './books/api'
import { QuoteToNoteDialog } from './NoteTarget'
import { articleTitle, quoteMarkdown, type ArticleDetail, type ReadingVersion } from './api'
import { clearArticleMark, onArticleMark, peekArticleMark, readingApi, type ArticleAnnotation } from './reading'
import { locate, rangeOf, selectionAnchor, textIndex } from './textAnchor'

// Highlights in the open article. They are drawn with the CSS Custom Highlight API, like the line
// being read aloud: the article's DOM is never touched, so adding one while 听书 plays cannot move
// the ranges it works with.

const VERSION_LABEL: Record<ReadingVersion, string> = { original: '原文', translation: '译文', rewrite: '改写' }
const EXACT_MAX = 4000
const FLASH = 'dashbord-mark-flash'
const markName = (color: string, style: string) => `dashbord-mark-${color}-${style}`

type Registry = Map<string, unknown>
const registry = () => (CSS as unknown as { highlights?: Registry }).highlights
const HighlightCtor = () => (window as unknown as { Highlight?: new (...r: Range[]) => { priority: number } }).Highlight

function ensureStyles() {
  if (document.getElementById('dashbord-mark-style')) return
  const st = document.createElement('style')
  st.id = 'dashbord-mark-style'
  st.textContent =
    ANN_COLORS.map(
      (c) => `::highlight(${markName(c.id, 'highlight')}) { background-color: ${c.fill}; }
::highlight(${markName(c.id, 'underline')}) { text-decoration: underline 2px ${c.solid}; }
::highlight(${markName(c.id, 'squiggly')}) { text-decoration: underline wavy ${c.solid}; }`,
    ).join('\n') + `\n::highlight(${FLASH}) { background-color: rgba(99, 102, 241, .45); }`
  document.head.appendChild(st)
}

function clearPaint() {
  const reg = registry()
  if (reg) for (const k of [...reg.keys()]) if (k.startsWith('dashbord-mark-')) reg.delete(k)
}

function paint(ranges: Map<string, Range>, anns: ArticleAnnotation[]) {
  clearPaint()
  const reg = registry()
  const H = HighlightCtor()
  if (!reg || !H) return
  ensureStyles()
  const groups = new Map<string, Range[]>()
  for (const a of anns) {
    const r = ranges.get(a.id)
    if (!r) continue
    const k = markName(annColor(a.color).id, a.style)
    groups.set(k, [...(groups.get(k) || []), r])
  }
  for (const [k, rs] of groups) {
    const h = new H(...rs)
    h.priority = -1 // the line being read aloud stays on top
    reg.set(k, h)
  }
}

const rectOf = (r: Range): AnchorRect => {
  const b = r.getBoundingClientRect()
  return { left: b.left, top: b.top, bottom: b.bottom, width: b.width }
}

// The selection toolbar lives in the module; the open reader registers how to mark a selection.
export interface Marker {
  mark: (range: Range, color?: AnnColor) => void
  note: (range: Range) => void
}
let marker: Marker | null = null
export const articleMarker = () => marker

export function useArticleMarks({
  article,
  version,
  body,
  bodySeq,
  scroller,
  busy,
  onVersion,
  onJump,
  onAsk,
}: {
  article: ArticleDetail | null
  version: ReadingVersion
  body: React.RefObject<HTMLElement | null>
  /** Changes whenever the body was rendered again. */
  bodySeq: number
  scroller: React.RefObject<HTMLElement | null>
  /** A reading version is still loading. */
  busy: boolean
  onVersion: (v: ReadingVersion) => void
  /** About to scroll to a highlight. */
  onJump: () => void
  onAsk?: (quote: string) => void
}): { count: number; open: boolean; toggle: () => void; panel: ReactNode; popups: ReactNode } {
  const { notify } = useShell()
  const { enabled } = useFeatures()
  const id = article?.id || ''
  const [anns, setAnns] = useState<ArticleAnnotation[]>([])
  const [ranges, setRanges] = useState<Map<string, Range>>(new Map())
  const [open, setOpen] = useState(false)
  const [editing, setEditing] = useState<{ id: string; rect: AnchorRect; note: string } | null>(null)
  const [draft, setDraft] = useState<{ range: Range; rect: AnchorRect; text: string } | null>(null)
  const [pen, setPen] = useState(loadPen)
  const [quote, setQuote] = useState<string | null>(null)
  const [cards, setCards] = useState<string | null>(null)
  /** Highlight to scroll to once its version is on screen. */
  const [target, setTarget] = useState('')

  useEffect(() => savePen(pen), [pen])

  const load = useCallback(() => {
    if (id) readingApi.annotations(id).then(setAnns, () => {})
  }, [id])
  useEffect(load, [load])
  useLiveEvent((m) => {
    if (m.type === 'rss.changed' || m.type === 'reset') load()
  })

  const shown = useMemo(() => anns.filter((a) => a.version === version), [anns, version])

  useEffect(() => {
    const el = body.current
    const next = new Map<string, Range>()
    if (el?.isConnected && shown.length) {
      const ix = textIndex(el)
      for (const a of shown) {
        const at = locate(ix, a)
        const r = at && rangeOf(ix, at[0], at[1])
        if (r) next.set(a.id, r)
      }
    }
    setRanges(next)
    paint(next, shown)
  }, [shown, bodySeq, body])
  useEffect(() => clearPaint, [])

  // A click on a highlight opens it.
  const latest = useRef({ ranges, shown })
  latest.current = { ranges, shown }
  useEffect(() => {
    const el = body.current
    if (!el) return
    const onClick = (e: MouseEvent) => {
      if ((e.target as Element).closest('a,button,summary,audio,video') || !window.getSelection()?.isCollapsed) return
      // The topmost (latest) of overlapping highlights.
      for (const a of [...latest.current.shown].reverse()) {
        const r = latest.current.ranges.get(a.id)
        if (r && Array.from(r.getClientRects()).some((b) => e.clientX >= b.left && e.clientX <= b.right && e.clientY >= b.top - 2 && e.clientY <= b.bottom + 2)) {
          setEditing({ id: a.id, rect: rectOf(r), note: a.note })
          return
        }
      }
    }
    el.addEventListener('click', onClick)
    return () => el.removeEventListener('click', onClick)
  }, [bodySeq, body])

  const create = async (range: Range, extra: { color?: AnnColor; note?: string } = {}) => {
    const el = body.current
    const at = el && selectionAnchor(el, range, EXACT_MAX)
    if (!el || !at) {
      notify('只能在正文里划线', true)
      return null
    }
    const ix = textIndex(el)
    const found = locate(ix, at)
    try {
      const a = await readingApi.annotate(id, { ...at, ...pen, ...extra, version, pos: found ? found[0] / Math.max(1, ix.text.length) : 0 })
      setAnns((l) => [...l.filter((x) => x.id !== a.id), a].sort((x, y) => x.pos - y.pos))
      return a
    } catch (e: any) {
      notify('划线失败：' + e.message, true)
      return null
    }
  }
  const update = async (a: ArticleAnnotation, p: { color?: AnnColor; style?: AnnStyle; note?: string }) => {
    try {
      const next = await readingApi.updateAnnotation(a.id, p)
      setAnns((l) => l.map((x) => (x.id === a.id ? next : x)))
      if (p.color || p.style) setPen((v) => ({ color: p.color || v.color, style: p.style || v.style }))
    } catch (e: any) {
      notify('保存失败：' + e.message, true)
    }
  }
  const remove = async (a: ArticleAnnotation) => {
    try {
      await readingApi.deleteAnnotation(a.id)
      setAnns((l) => l.filter((x) => x.id !== a.id))
      setEditing(null)
      notify('已删除划线', { actionLabel: '撤销', onClick: () => void readingApi.annotate(id, a).then(load, (e) => notify('撤销失败：' + e.message, true)) })
    } catch (e: any) {
      notify('删除失败：' + e.message, true)
    }
  }

  const actions = useRef<Marker>({ mark: () => {}, note: () => {} })
  actions.current = {
    mark: (range, color) => {
      if (color) setPen((v) => ({ ...v, color }))
      void create(range, color ? { color } : {})
    },
    note: (range) => setDraft({ range, rect: rectOf(range), text: '' }),
  }
  useEffect(() => {
    const m: Marker = { mark: (r, c) => actions.current.mark(r, c), note: (r) => actions.current.note(r) }
    marker = m
    return () => {
      if (marker === m) marker = null
    }
  }, [])

  // ---------------------------------------------------------------- jumping

  useEffect(() => {
    if (!id) return
    const take = () => {
      const t = peekArticleMark(id)
      if (!t) return
      clearArticleMark()
      setTarget(t)
    }
    take()
    return onArticleMark(take)
  }, [id])
  useEffect(() => {
    if (!target || busy) return
    const a = anns.find((x) => x.id === target)
    if (!a) return
    if (a.version !== version) {
      onVersion(a.version)
      return
    }
    // Ranges are computed right after the body is on screen.
    const t = window.setTimeout(() => {
      setTarget('')
      const r = latest.current.ranges.get(a.id)
      const sc = scroller.current
      if (!r || !sc) {
        setOpen(true)
        notify('正文有变化，找不到这处划线的原文了', true)
        return
      }
      onJump()
      sc.scrollTo({ top: sc.scrollTop + r.getBoundingClientRect().top - sc.getBoundingClientRect().top - sc.clientHeight * 0.3 })
      const H = HighlightCtor()
      if (H) {
        registry()?.set(FLASH, new H(r))
        window.setTimeout(() => registry()?.delete(FLASH), 1400)
      }
    }, 120)
    return () => window.clearTimeout(t)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [target, busy, anns, version, bodySeq])

  // ---------------------------------------------------------------- rendering

  const title = article ? articleTitle(article) : ''
  const toQuote = (a: ArticleAnnotation) => (article ? quoteMarkdown(a.exact, { title, url: article.url, feed_title: article.feed_title }) + (a.note ? `\n\n${a.note}` : '') : '')
  const cur = editing && anns.find((a) => a.id === editing.id)
  const closeEditing = () => {
    if (cur && editing.note !== cur.note) void update(cur, { note: editing.note })
    setEditing(null)
  }
  const popups = (
    <>
      {draft && (
        <Floating rect={draft.rect} width={380} onClose={() => !draft.text.trim() && setDraft(null)} onEscape={() => setDraft(null)}>
          <NoteEditor
            quote={String(draft.range)}
            initial=""
            color={pen.color}
            onColor={(color) => setPen((v) => ({ ...v, color }))}
            onChange={(text) => setDraft((d) => d && { ...d, text })}
            onCancel={() => setDraft(null)}
            onSave={async (note) => {
              if (await create(draft.range, { note })) setDraft(null)
            }}
          />
        </Floating>
      )}
      {editing && cur && (
        <Floating rect={editing.rect} width={380} onClose={closeEditing}>
          <AnnotationEditor ann={cur} note={editing.note} onNote={(note) => setEditing({ ...editing, note })} onPatch={(p) => void update(cur, p)} onDelete={() => void remove(cur)} onClose={closeEditing}>
            <ToolBtn icon={Copy} label="复制" onClick={() => copyText(cur.exact).then((ok) => notify(ok ? '已复制' : COPY_FAILED, !ok))} />
            {onAsk && <ToolBtn icon={MessageSquareQuote} label="问 AI" onClick={() => (onAsk(cur.exact), closeEditing())} />}
            {enabled('notes') && <ToolBtn icon={NotebookPen} label="引用到笔记" onClick={() => (setQuote(toQuote({ ...cur, note: editing.note })), closeEditing())} />}
            {enabled('collect') && (
              <ToolBtn
                icon={BookmarkPlus}
                label="收藏"
                onClick={() => {
                  collectApi.fromRSSExcerpt(id, { content: cur.exact }).then(
                    (r) => notify('已添加到收藏', { onClick: () => openCollectItem(r.item.id), actionLabel: '加标签/备注' }),
                    (e) => notify(`收藏失败：${e.message}`, true),
                  )
                  closeEditing()
                }}
              />
            )}
            {enabled('practice') && <ToolBtn icon={Layers} label="制卡" onClick={() => (setCards([cur.exact, editing.note].filter(Boolean).join('\n\n')), closeEditing())} />}
          </AnnotationEditor>
        </Floating>
      )}
      {quote !== null && <QuoteToNoteDialog markdown={quote} newTitle={title} onClose={() => setQuote(null)} />}
      {cards !== null && <GenerateCardsModal open onClose={() => setCards(null)} title={title} text={cards} sourceKind="rss" sourceId={id} sourceUrl={article?.url || ''} />}
    </>
  )

  const row = (a: ArticleAnnotation) => {
    const lost = a.version === version && !busy && !ranges.has(a.id)
    return (
      <li key={a.id}>
        <button type="button" onClick={() => setTarget(a.id)} className="block w-full px-4 py-2.5 text-left hover:bg-surface">
          <span className="line-clamp-4 border-l-2 pl-2 text-[13px] leading-relaxed text-body" style={{ borderColor: annColor(a.color).solid }}>
            {a.exact}
          </span>
          {a.note && (
            <span className="mt-1 flex items-start gap-1 text-[12px] leading-relaxed text-muted">
              <StickyNote className="mt-0.5 h-3 w-3 shrink-0" /> <span className="line-clamp-3 whitespace-pre-wrap">{a.note}</span>
            </span>
          )}
          {(lost || a.version !== version) && <span className={`mt-1 block text-[11px] ${lost ? 'text-tone-warn' : 'text-muted-soft'}`}>{lost ? '正文有变化，找不到这段原文' : `在${VERSION_LABEL[a.version]}里`}</span>}
        </button>
        {lost && (
          <button type="button" onClick={() => void remove(a)} className="px-4 pb-2 text-[11px] text-muted-soft hover:text-tone-error">
            删除这条划线
          </button>
        )}
      </li>
    )
  }
  const panel = open ? (
    <aside aria-label="划线" className="absolute inset-y-0 right-0 z-20 flex w-full max-w-[320px] shrink-0 flex-col border-l border-hairline bg-canvas shadow-xl xl:static xl:w-[300px] xl:shadow-none">
      <div className="flex h-11 shrink-0 items-center gap-2 border-b border-hairline px-4 text-[13px] font-medium text-ink">
        划线 {anns.length > 0 && <span className="font-normal text-muted">{anns.length}</span>}
        <button type="button" className="ui-icon-btn ml-auto" aria-label="关闭划线列表" onClick={() => setOpen(false)}>
          <X className="h-4 w-4" />
        </button>
      </div>
      {anns.length ? (
        <ul className="min-h-0 flex-1 divide-y divide-hairline-soft overflow-y-auto">{[...shown, ...anns.filter((a) => a.version !== version)].map(row)}</ul>
      ) : (
        <p className="px-4 py-8 text-center text-[12px] leading-relaxed text-muted">在正文里选中一段文字，点「划线」或「批注」。</p>
      )}
    </aside>
  ) : null
  return { count: anns.length, open, toggle: () => setOpen((v) => !v), panel, popups }
}
