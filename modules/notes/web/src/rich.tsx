import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import { createPortal } from 'react-dom'
import { Mark, Node, type Editor } from '@tiptap/core'
import { NodeViewWrapper, ReactNodeViewRenderer, type NodeViewProps } from '@tiptap/react'
import { CalendarDays, CalendarPlus, ChevronLeft, ChevronRight, ExternalLink, Loader2, Pencil, Plus, Trash2 } from 'lucide-react'
import { useLiveEvent } from './runtime'
import { openOccurrence, repeatText, scheduleApi, type EventInput, type Occurrence, type ScheduleEvent } from '@workbench-modules/schedule/api'
import { addDays, fmtDay, fmtTime, sameDay, startOfDay, startOfMonth, startOfWeek, toDateInput, WEEKDAY, isPastDay, parseQuick } from '@workbench/ui/datetime'
import { EventDialog } from '@workbench-modules/schedule/EventDialog'
import { quickToInput, whenLabel } from '@workbench-modules/schedule/QuickAdd'

/** Shown when a quick-add phrase names a day before today (the schedule module rejects those). */
export const PAST_DAY_MSG = '不能添加过去日期的日程，开始日期最早为今天'

/*
 * Rich text and calendar pieces of the block editor. Markdown has no colours, so each is stored as
 * a small inline HTML tag that the server lets through when publishing (see notes/rich.go):
 *
 *   <span data-color="red">…</span>  <mark data-color="yellow">…</mark>  <u>…</u>
 *   <time datetime="2026-12-01">12月1日 周二</time>   <span data-event="ID">📅 周会 · …</span>
 *   <div data-calendar="week"></div>
 */

// ---------------------------------------------------------------- colours

export interface NoteColor {
  id: string
  label: string
}

export const NOTE_COLORS: NoteColor[] = [
  { id: 'gray', label: '灰色' },
  { id: 'slate', label: '深灰' },
  { id: 'brown', label: '棕色' },
  { id: 'red', label: '红色' },
  { id: 'rose', label: '玫红' },
  { id: 'orange', label: '橙色' },
  { id: 'amber', label: '琥珀' },
  { id: 'yellow', label: '黄色' },
  { id: 'lime', label: '青柠' },
  { id: 'green', label: '绿色' },
  { id: 'teal', label: '青绿' },
  { id: 'cyan', label: '天青' },
  { id: 'sky', label: '天蓝' },
  { id: 'blue', label: '蓝色' },
  { id: 'indigo', label: '靛蓝' },
  { id: 'purple', label: '紫色' },
  { id: 'pink', label: '粉色' },
]
const COLOR_IDS = NOTE_COLORS.map((c) => c.id)
const HEX_COLOR_RE = /^#[0-9a-fA-F]{6}(?:[0-9a-fA-F]{2})?$/

export const isHexColor = (c?: string | null): c is string => !!c && HEX_COLOR_RE.test(c)
export const isValidNoteColor = (c?: string | null): boolean => !!c && (COLOR_IDS.includes(c) || HEX_COLOR_RE.test(c))
const normalizeColor = (c: string) => (c.startsWith('#') ? c.toLowerCase() : c)

const esc = (s: string) => s.replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;').replace(/"/g, '&quot;')
const unesc = (s: string) =>
  s
    .replace(/&lt;/g, '<')
    .replace(/&gt;/g, '>')
    .replace(/&quot;/g, '"')
    .replace(/&#39;/g, "'")
    .replace(/&amp;/g, '&')

/** Marked tokenizer for `<tag data-color="x">…</tag>`, allowing nested tags of the same name. */
function colorTokenizer(name: string, tag: string) {
  const open = new RegExp(`^<${tag} data-color="(${COLOR_IDS.join('|')}|#[0-9a-fA-F]{6}(?:[0-9a-fA-F]{2})?)">`)
  return {
    name,
    level: 'inline' as const,
    start: (src: string) => src.indexOf(`<${tag} data-color=`),
    tokenize(src: string, _tokens: unknown, lexer: any) {
      const m = open.exec(src)
      if (!m) return undefined
      const re = new RegExp(`\\\\[\\s\\S]|\`+|<${tag}\\b|</${tag}>`, 'gi')
      re.lastIndex = m[0].length
      let depth = 1
      let x: RegExpExecArray | null
      while ((x = re.exec(src))) {
        const t = x[0]
        if (t[0] === '`') {
          const cs = /^(`+)([^`]|[^`][\s\S]*?[^`])\1(?!`)/.exec(src.slice(x.index))
          if (cs) re.lastIndex = x.index + cs[0].length
          continue
        }
        if (t[0] === '\\') continue
        if (t.startsWith('</')) {
          if (--depth === 0) {
            const text = src.slice(m[0].length, x.index)
            if (!text) return undefined
            return { type: name, raw: src.slice(0, re.lastIndex), text, color: normalizeColor(m[1]), tokens: lexer.inlineTokens(text) }
          }
        } else depth++
      }
      return undefined
    },
  }
}

function colorMark(name: string, tag: string) {
  const cssProp = tag === 'span' ? 'color' : 'background-color'
  return Mark.create({
    name,
    addAttributes() {
      return {
        color: {
          default: 'yellow',
          parseHTML: (el: HTMLElement) => {
            const v = el.getAttribute('data-color')
            return v ? normalizeColor(v) : null
          },
          renderHTML: (a: { color: string }) => {
            const c = a.color ? normalizeColor(a.color) : 'yellow'
            return isHexColor(c) ? { 'data-color': c, style: `${cssProp}:${c}` } : { 'data-color': c }
          },
        },
      }
    },
    parseHTML() {
      return [{ tag: `${tag}[data-color]`, getAttrs: (el: HTMLElement) => (isValidNoteColor(el.getAttribute('data-color')) ? null : false) }]
    },
    renderHTML({ HTMLAttributes }: any) {
      return [tag, HTMLAttributes, 0]
    },
    markdownTokenizer: colorTokenizer(name, tag),
    parseMarkdown(token: any, helpers: any) {
      return helpers.applyMark(name, helpers.parseInline(token.tokens || []), { color: normalizeColor(token.color) })
    },
    renderMarkdown(node: any, helpers: any) {
      const c = node.attrs?.color ? normalizeColor(node.attrs.color) : 'yellow'
      return `<${tag} data-color="${c}">${helpers.renderChildren(node)}</${tag}>`
    },
  } as any)
}

export const QUICK_TEXT_COLORS: NoteColor[] = [
  { id: 'red', label: '红色' },
  { id: 'orange', label: '橙色' },
  { id: 'blue', label: '蓝色' },
  { id: 'green', label: '绿色' },
]

/*
 * Browser-local UI memory for last-used text/highlight colours.
 * Explicitly excluded from multi-device sync (ephemeral editor convenience state, not persisted in SQLite).
 */
const LAST_COLOR_KEY: Record<'textColor' | 'bgColor', string> = {
  textColor: 'dashbord_note_last_fg',
  bgColor: 'dashbord_note_last_bg',
}
const DEFAULT_LAST_COLOR: Record<'textColor' | 'bgColor', string> = {
  textColor: 'red',
  bgColor: 'yellow',
}
const lastColorListeners = new Set<() => void>()

export function getLastColor(kind: 'textColor' | 'bgColor'): string {
  try {
    const v = localStorage.getItem(LAST_COLOR_KEY[kind])
    if (isValidNoteColor(v)) return normalizeColor(v!)
  } catch {
    // ignore
  }
  return DEFAULT_LAST_COLOR[kind]
}

export function setLastColor(kind: 'textColor' | 'bgColor', color: string) {
  if (!isValidNoteColor(color)) return
  const norm = normalizeColor(color)
  try {
    localStorage.setItem(LAST_COLOR_KEY[kind], norm)
  } catch {
    // ignore
  }
  lastColorListeners.forEach((fn) => fn())
}

export function useLastColors(): { fg: string; bg: string } {
  const [val, setVal] = useState(() => ({ fg: getLastColor('textColor'), bg: getLastColor('bgColor') }))
  useEffect(() => {
    const update = () => setVal({ fg: getLastColor('textColor'), bg: getLastColor('bgColor') })
    lastColorListeners.add(update)
    return () => {
      lastColorListeners.delete(update)
    }
  }, [])
  return val
}

export function colorLabel(color: string): string {
  return NOTE_COLORS.find((c) => c.id === color)?.label || color.toUpperCase()
}

/** Toggles the last-used text or highlight colour on the selection (or active mark). */
export function toggleLastColor(editor: Editor, kind: 'textColor' | 'bgColor'): boolean {
  const color = getLastColor(kind)
  const cur = (editor.getAttributes(kind).color as string) || ''
  const c = editor.chain().focus()
  if (cur && normalizeColor(cur) === color) return c.unsetMark(kind).run()
  return c.setMark(kind, { color }).run()
}

export const TextColor = colorMark('textColor', 'span').extend({
  addKeyboardShortcuts() {
    return {
      'Alt-Shift-c': () => toggleLastColor(this.editor, 'textColor'),
    }
  },
})
export const BgColor = colorMark('bgColor', 'mark').extend({
  addKeyboardShortcuts() {
    return {
      'Mod-Shift-h': () => toggleLastColor(this.editor, 'bgColor'),
    }
  },
})

/** Applies a colour (or removes it with null) to the selection, remembering non-null choices. */
export function applyColor(editor: Editor, kind: 'textColor' | 'bgColor', color: string | null) {
  const c = editor.chain().focus()
  if (color) {
    setLastColor(kind, color)
    c.setMark(kind, { color }).run()
  } else {
    c.unsetMark(kind).run()
  }
}

// ---------------------------------------------------------------- floating panel

/** A small panel fixed next to an anchor rect; closes on outside click and Esc. */
export function Floating({ rect, onClose, children, width = 260 }: { rect: DOMRect; onClose: () => void; children: ReactNode; width?: number }) {
  const ref = useRef<HTMLDivElement | null>(null)
  const [pos, setPos] = useState<{ top: number; left: number } | null>(null)
  useLayoutEffect(() => {
    const h = ref.current?.offsetHeight || 300
    const top = rect.bottom + 6 + h < window.innerHeight ? rect.bottom + 6 : Math.max(8, rect.top - 6 - h)
    setPos({ top, left: Math.max(8, Math.min(rect.left, window.innerWidth - width - 8)) })
  }, [rect, width])
  useEffect(() => {
    const down = (e: MouseEvent) => {
      if (ref.current && !ref.current.contains(e.target as globalThis.Node)) onClose()
    }
    const key = (e: KeyboardEvent) => {
      if (e.key === 'Escape') {
        e.stopPropagation()
        onClose()
      }
    }
    document.addEventListener('mousedown', down, true)
    document.addEventListener('keydown', key, true)
    return () => {
      document.removeEventListener('mousedown', down, true)
      document.removeEventListener('keydown', key, true)
    }
  }, [onClose])
  return createPortal(
    <div
      ref={ref}
      className="ui-pop fixed z-[80] max-w-[calc(100vw-1rem)] rounded-lg border border-hairline bg-canvas p-2 text-[13px] text-body shadow-xl"
      style={{ width: `min(${width}px, calc(100vw - 16px))`, top: pos?.top ?? -9999, left: pos?.left ?? -9999 }}
      onMouseDown={(e) => {
        // keep the editor selection unless an input inside the panel is clicked
        if (!(e.target instanceof HTMLInputElement)) e.preventDefault()
      }}
    >
      {children}
    </div>,
    document.body,
  )
}

/** Caret rect of the editor selection, for anchoring a Floating panel. */
export function caretRect(editor: Editor): DOMRect {
  const c = editor.view.coordsAtPos(editor.state.selection.from)
  return new DOMRect(c.left, c.top, 1, c.bottom - c.top)
}

// ---------------------------------------------------------------- dates

export function parseDateKey(s: string): Date | null {
  const m = /^(\d{4})-(\d{2})-(\d{2})$/.exec(s)
  return m ? new Date(+m[1], +m[2] - 1, +m[3]) : null
}

/** Absolute label stored in Markdown: "12月1日 周二" (with the year when not this year). */
export function dateText(d: Date, now = new Date()): string {
  const base = `${d.getMonth() + 1}月${d.getDate()}日 周${WEEKDAY[d.getDay()]}`
  return d.getFullYear() === now.getFullYear() ? base : `${d.getFullYear()}年${base}`
}

/** Month grid date picker (weeks start on Monday). */
export function MiniCalendar({ value, onPick, dots }: { value?: Date | null; onPick: (d: Date) => void; dots?: Set<string> }) {
  const [month, setMonth] = useState(() => startOfMonth(value || new Date()))
  const today = new Date()
  const first = startOfWeek(month)
  const days = Array.from({ length: 42 }, (_, i) => addDays(first, i))
  return (
    <div className="select-none">
      <div className="mb-1 flex items-center justify-between px-1">
        <span className="text-[13px] font-medium text-ink">
          {month.getFullYear()}年{month.getMonth() + 1}月
        </span>
        <span className="flex items-center">
          <button type="button" aria-label="上个月" className="ui-icon-btn h-6 w-6" onClick={() => setMonth(new Date(month.getFullYear(), month.getMonth() - 1, 1))}>
            <ChevronLeft className="h-3.5 w-3.5" />
          </button>
          <button type="button" className="rounded px-1.5 text-[12px] text-muted hover:bg-surface-strong hover:text-ink" onClick={() => setMonth(startOfMonth(new Date()))}>
            今天
          </button>
          <button type="button" aria-label="下个月" className="ui-icon-btn h-6 w-6" onClick={() => setMonth(new Date(month.getFullYear(), month.getMonth() + 1, 1))}>
            <ChevronRight className="h-3.5 w-3.5" />
          </button>
        </span>
      </div>
      <div className="grid grid-cols-7 text-center text-[11px] text-muted-soft">
        {['一', '二', '三', '四', '五', '六', '日'].map((w) => (
          <div key={w} className="py-1">
            {w}
          </div>
        ))}
      </div>
      <div className="grid grid-cols-7 gap-y-0.5 text-center text-[12px]">
        {days.map((d) => {
          const out = d.getMonth() !== month.getMonth()
          const sel = value && sameDay(d, value)
          const isToday = sameDay(d, today)
          return (
            <button
              key={d.getTime()}
              type="button"
              onClick={() => onPick(d)}
              className={`relative mx-auto flex h-7 w-7 items-center justify-center rounded-full ${sel ? 'bg-primary text-white' : isToday ? 'font-semibold text-primary hover:bg-surface-strong' : out ? 'text-muted-soft hover:bg-surface-strong' : 'text-ink hover:bg-surface-strong'}`}
            >
              {d.getDate()}
              {dots?.has(toDateInput(d)) && !sel && <span className="absolute bottom-0.5 h-1 w-1 rounded-full bg-primary/70" />}
            </button>
          )
        })}
      </div>
    </div>
  )
}

/** Quick choices shown above the picker and in the "@" menu. */
export function quickDates(now = new Date()): { label: string; keys: string; date: Date }[] {
  const t = startOfDay(now)
  const nextMon = addDays(startOfWeek(t), 7)
  const fri = addDays(startOfWeek(t), 4)
  const list = [
    { label: '今天', keys: 'today jt 今天', date: t },
    { label: '明天', keys: 'tomorrow mt 明天', date: addDays(t, 1) },
    { label: '后天', keys: 'ht 后天', date: addDays(t, 2) },
  ]
  if (fri > addDays(t, 2)) list.push({ label: '本周五', keys: 'friday bzw 本周五 周五', date: fri })
  list.push({ label: '下周一', keys: 'monday xzy 下周一 下周', date: nextMon })
  list.push({ label: '一周后', keys: 'week yzh 一周后 下周', date: addDays(t, 7) })
  return list
}

export function DatePickerPanel({ rect, value, onPick, onClose, extra }: { rect: DOMRect; value?: Date | null; onPick: (d: Date) => void; onClose: () => void; extra?: ReactNode }) {
  return (
    <Floating rect={rect} onClose={onClose} width={252}>
      <div className="mb-2 flex flex-wrap gap-1">
        {quickDates()
          .slice(0, 5)
          .map((q) => (
            <button key={q.label} type="button" className="rounded-md border border-hairline px-1.5 py-0.5 text-[12px] hover:bg-surface-strong" onClick={() => onPick(q.date)}>
              {q.label}
            </button>
          ))}
      </div>
      <MiniCalendar value={value} onPick={onPick} />
      {extra && <div className="mt-2 border-t border-hairline-soft pt-2">{extra}</div>}
    </Floating>
  )
}

function DateChipView({ node, updateAttributes, deleteNode, selected, editor, extension }: NodeViewProps) {
  const [open, setOpen] = useState<DOMRect | null>(null)
  const [dialog, setDialog] = useState<EventInput | null>(null)
  const d = parseDateKey(node.attrs.date) || new Date()
  const today = startOfDay(new Date())
  const diff = Math.round((startOfDay(d).getTime() - today.getTime()) / 86400000)
  const tone = diff === 0 ? 'today' : diff < 0 ? 'past' : diff <= 3 ? 'soon' : ''
  const noteId = (extension.options as { noteId: () => string }).noteId()
  return (
    <NodeViewWrapper as="span" className="note-date-wrap">
      <button
        type="button"
        contentEditable={false}
        data-tone={tone}
        className={`note-date ${selected ? 'is-selected' : ''}`}
        title={`${node.attrs.date}，点击修改`}
        onClick={(e) => editor.isEditable && setOpen((e.currentTarget as HTMLElement).getBoundingClientRect())}
      >
        <CalendarDays className="h-[0.95em] w-[0.95em]" />
        {fmtDay(d)}
      </button>
      {open && (
        <DatePickerPanel
          rect={open}
          value={d}
          onClose={() => setOpen(null)}
          onPick={(nd) => {
            updateAttributes({ date: toDateInput(nd) })
            setOpen(null)
          }}
          extra={
            <div className="flex flex-col">
              {!isPastDay(d) && (
                <button
                  type="button"
                  className="flex items-center gap-2 rounded-md px-2 py-1.5 text-left hover:bg-surface-strong"
                  onClick={() => {
                    setOpen(null)
                    const s = new Date(d.getFullYear(), d.getMonth(), d.getDate(), 9)
                    setDialog({
                      title: '',
                      description: '',
                      start_at: s.toISOString(),
                      end_at: new Date(s.getTime() + 3600_000).toISOString(),
                      all_day: false,
                      location: '',
                      remind_minutes: 10,
                      repeat: 'none',
                      repeat_until: null,
                      note_id: noteId,
                      project_id: '',
                    })
                  }}
                >
                  <CalendarPlus className="h-3.5 w-3.5 text-muted" /> 在这天添加日程…
                </button>
              )}
              <button
                type="button"
                className="flex items-center gap-2 rounded-md px-2 py-1.5 text-left text-tone-error hover:bg-surface-strong"
                onClick={() => {
                  setOpen(null)
                  deleteNode()
                }}
              >
                <Trash2 className="h-3.5 w-3.5" /> 删除日期
              </button>
            </div>
          }
        />
      )}
      {dialog && <EventDialog initial={dialog} onClose={() => setDialog(null)} onSaved={() => setDialog(null)} />}
    </NodeViewWrapper>
  )
}

export const DateChip = Node.create<{ noteId: () => string }>({
  name: 'dateChip',
  group: 'inline',
  inline: true,
  atom: true,
  selectable: true,
  addOptions() {
    return { noteId: () => '' }
  },
  addAttributes() {
    return {
      date: {
        default: toDateInput(new Date()),
        parseHTML: (el: HTMLElement) => el.getAttribute('datetime'),
        renderHTML: (a: { date: string }) => ({ datetime: a.date }),
      },
    }
  },
  parseHTML() {
    return [{ tag: 'time[datetime]' }]
  },
  renderHTML({ node, HTMLAttributes }: any) {
    const d = parseDateKey(node.attrs.date)
    return ['time', HTMLAttributes, d ? dateText(d) : node.attrs.date]
  },
  renderText({ node }: any) {
    const d = parseDateKey(node.attrs.date)
    return d ? dateText(d) : node.attrs.date
  },
  addNodeView() {
    return ReactNodeViewRenderer(DateChipView, { as: 'span' })
  },
  markdownTokenizer: {
    name: 'dateChip',
    level: 'inline',
    start: (src: string) => src.indexOf('<time datetime='),
    tokenize(src: string) {
      const m = /^<time datetime="(\d{4}-\d{2}-\d{2})">([^<]*)<\/time>/.exec(src)
      return m ? { type: 'dateChip', raw: m[0], date: m[1] } : undefined
    },
  },
  parseMarkdown: (token: any, helpers: any) => helpers.createNode('dateChip', { date: token.date }),
  renderMarkdown: (node: any) => {
    const d = parseDateKey(node.attrs?.date || '')
    return `<time datetime="${node.attrs?.date}">${d ? dateText(d) : ''}</time>`
  },
} as any)

/** Inserts a date chip at the selection (or over range). */
export function insertDate(editor: Editor, d: Date, range?: { from: number; to: number }) {
  const c = editor.chain().focus()
  ;(range ? c.deleteRange(range) : c)
    .insertContent([
      { type: 'dateChip', attrs: { date: toDateInput(d) } },
      { type: 'text', text: ' ' },
    ])
    .run()
}

// ---------------------------------------------------------------- schedule events

let eventCache = new Map<string, Promise<ScheduleEvent | null>>()
let upcomingCache: { list: Occurrence[]; at: number } | null = null
let upcomingInflight: Promise<Occurrence[]> | null = null

export function loadUpcomingEvents(force = false): Promise<Occurrence[]> {
  const fresh = upcomingCache && Date.now() - upcomingCache.at < 30_000
  if (!force && fresh) return Promise.resolve(upcomingCache!.list)
  if (!force && upcomingInflight) return upcomingInflight
  upcomingInflight = scheduleApi
    .upcoming(60)
    .then((list) => {
      upcomingCache = { list, at: Date.now() }
      return list
    })
    .catch(() => upcomingCache?.list || [])
    .finally(() => {
      upcomingInflight = null
    })
  return upcomingInflight
}

export function getCachedUpcomingEvents(): Occurrence[] {
  return upcomingCache?.list || []
}

export function invalidateUpcomingEvents() {
  upcomingCache = null
}

/** Current or next occurrence when loaded from the server, the stored time for one just created. */
function eventTimes(e: ScheduleEvent): [Date, Date] {
  const o = e as Occurrence
  return [new Date(o.start || e.start_at), new Date(o.end || e.end_at)]
}

function loadEvent(id: string): Promise<ScheduleEvent | null> {
  let p = eventCache.get(id)
  if (!p) {
    p = scheduleApi.get(id).catch((e) => (e?.status === 404 ? null : Promise.reject(e)))
    eventCache.set(id, p)
  }
  return p
}

/** Event label stored in Markdown (refreshed by the server when publishing). */
export function eventText(e: { title: string; start_at: string; all_day: boolean }): string {
  const s = new Date(e.start_at)
  return `📅 ${e.title} · ${dateText(s)}${e.all_day ? '' : ' ' + fmtTime(s)}`
}

function EventChipView({ node, deleteNode, selected, editor }: NodeViewProps) {
  const id: string = node.attrs.id
  const [ev, setEv] = useState<ScheduleEvent | null | undefined>(undefined)
  const [open, setOpen] = useState<DOMRect | null>(null)
  const [editing, setEditing] = useState(false)
  const load = useCallback(() => {
    loadEvent(id).then(setEv, () => setEv(undefined))
  }, [id])
  useEffect(load, [load])
  useLiveEvent((m) => {
    if (m.type === 'schedule.changed') {
      eventCache.delete(id)
      load()
    }
  })
  const label =
    ev === undefined
      ? (node.attrs.label as string).replace(/^📅\s*/, '')
      : ev
        ? `${ev.title} · ${whenLabel(...eventTimes(ev), ev.all_day)}${ev.repeat !== 'none' ? '（' + repeatText(ev) + '）' : ''}`
        : '日程已删除'
  return (
    <NodeViewWrapper as="span" className="note-date-wrap">
      <button
        type="button"
        contentEditable={false}
        data-gone={ev === null || undefined}
        className={`note-event ${selected ? 'is-selected' : ''}`}
        onClick={(e) => setOpen((e.currentTarget as HTMLElement).getBoundingClientRect())}
      >
        <CalendarDays className="h-[0.95em] w-[0.95em]" />
        {label}
      </button>
      {open && (
        <Floating rect={open} onClose={() => setOpen(null)} width={280}>
          {ev ? (
            <div className="px-1 pb-1">
              <div className="text-[14px] font-medium text-ink">{ev.title}</div>
              <div className="mt-0.5 text-[12px] text-muted">
                {whenLabel(...eventTimes(ev), ev.all_day)}
                {ev.repeat !== 'none' && ` · ${repeatText(ev)}`}
              </div>
              {ev.location && <div className="mt-0.5 text-[12px] text-muted">📍 {ev.location}</div>}
              {ev.description && <div className="mt-1.5 line-clamp-3 whitespace-pre-wrap text-[12px] text-body">{ev.description}</div>}
            </div>
          ) : (
            <div className="px-1 pb-1 text-[12px] text-muted">{ev === null ? '这个日程已被删除。' : '读取日程失败。'}</div>
          )}
          <div className="mt-1 flex flex-col border-t border-hairline-soft pt-1">
            {ev && (
              <button
                type="button"
                className="flex items-center gap-2 rounded-md px-2 py-1.5 text-left hover:bg-surface-strong"
                onClick={() => {
                  setOpen(null)
                  setEditing(true)
                }}
              >
                <Pencil className="h-3.5 w-3.5 text-muted" /> 编辑日程
              </button>
            )}
            <a href="#schedule/agenda" className="flex items-center gap-2 rounded-md px-2 py-1.5 hover:bg-surface-strong">
              <ExternalLink className="h-3.5 w-3.5 text-muted" /> 打开日程
            </a>
            {editor.isEditable && (
              <button
                type="button"
                className="flex items-center gap-2 rounded-md px-2 py-1.5 text-left text-tone-error hover:bg-surface-strong"
                onClick={() => {
                  setOpen(null)
                  deleteNode()
                }}
              >
                <Trash2 className="h-3.5 w-3.5" /> 从笔记中移除（日程保留）
              </button>
            )}
          </div>
        </Floating>
      )}
      {editing && ev && (
        <EventDialog
          event={ev}
          onClose={() => setEditing(false)}
          onSaved={() => {
            setEditing(false)
            eventCache.delete(id)
            load()
          }}
        />
      )}
    </NodeViewWrapper>
  )
}

export const EventChip = Node.create({
  name: 'eventChip',
  group: 'inline',
  inline: true,
  atom: true,
  selectable: true,
  addAttributes() {
    return {
      id: { default: '', parseHTML: (el: HTMLElement) => el.getAttribute('data-event'), renderHTML: (a: { id: string }) => ({ 'data-event': a.id }) },
      label: { default: '', parseHTML: (el: HTMLElement) => el.textContent || '', renderHTML: () => ({}) },
    }
  },
  parseHTML() {
    return [{ tag: 'span[data-event]' }]
  },
  renderHTML({ node, HTMLAttributes }: any) {
    return ['span', HTMLAttributes, node.attrs.label || '📅 日程']
  },
  renderText({ node }: any) {
    return node.attrs.label
  },
  addNodeView() {
    return ReactNodeViewRenderer(EventChipView, { as: 'span' })
  },
  markdownTokenizer: {
    name: 'eventChip',
    level: 'inline',
    start: (src: string) => src.indexOf('<span data-event='),
    tokenize(src: string) {
      const m = /^<span data-event="([A-Za-z0-9_-]{1,64})">([^<]*)<\/span>/.exec(src)
      return m ? { type: 'eventChip', raw: m[0], id: m[1], label: unesc(m[2]) } : undefined
    },
  },
  parseMarkdown: (token: any, helpers: any) => helpers.createNode('eventChip', { id: token.id, label: token.label }),
  renderMarkdown: (node: any) => `<span data-event="${node.attrs?.id}">${esc(node.attrs?.label || '📅 日程')}</span>`,
} as any)

export function insertEventChip(editor: Editor, ev: ScheduleEvent, range?: { from: number; to: number }) {
  eventCache.set(ev.id, Promise.resolve(ev))
  const c = editor.chain().focus()
  ;(range ? c.deleteRange(range) : c)
    .insertContent([
      { type: 'eventChip', attrs: { id: ev.id, label: eventText(ev) } },
      { type: 'text', text: ' ' },
    ])
    .run()
}

/** Create-or-link panel: natural-language quick add, or pick an upcoming event. */
export function EventPickerPanel({
  rect,
  noteId,
  initialText = '',
  heading,
  onDone,
  onClose,
}: {
  rect: DOMRect
  noteId: string
  initialText?: string
  heading?: string
  onDone: (ev: ScheduleEvent) => void
  onClose: () => void
}) {
  const [text, setText] = useState(initialText)
  const [busy, setBusy] = useState(false)
  const [err, setErr] = useState('')
  const [upcoming, setUpcoming] = useState<Occurrence[] | null>(() => (upcomingCache ? upcomingCache.list : null))
  useEffect(() => {
    loadUpcomingEvents().then(setUpcoming)
  }, [])
  const parsed = useMemo(() => (text.trim() ? parseQuick(text) : null), [text])
  const matches = useMemo(() => {
    const seen = new Set<string>()
    const q = text.trim().toLowerCase()
    return (upcoming || []).filter((o) => !seen.has(o.id) && seen.add(o.id) && (!q || o.title.toLowerCase().includes(q))).slice(0, 6)
  }, [upcoming, text])
  const create = async () => {
    if (!parsed || !parsed.title || busy) {
      if (!parsed || !parsed.title) setErr('请包含时间与标题，例如「明天 15:00 评审会」')
      return
    }
    if (isPastDay(parsed.start)) return setErr(PAST_DAY_MSG)
    setBusy(true)
    setErr('')
    try {
      const ev = await scheduleApi.create({ ...quickToInput(parsed), note_id: noteId })
      invalidateUpcomingEvents()
      onDone(ev)
    } catch (e: any) {
      setErr(e.message)
      setBusy(false)
    }
  }
  return (
    <Floating rect={rect} onClose={onClose} width={350}>
      <div className="px-1 pb-1 text-[11px] text-muted-soft">{heading || '新建日程并插入（关联到这篇笔记）'}</div>
      <form
        onSubmit={(e) => {
          e.preventDefault()
          void create()
        }}
      >
        <input
          autoFocus
          value={text}
          onChange={(e) => {
            setText(e.target.value)
            if (err) setErr('')
          }}
          placeholder="明天 15:00 评审会 1小时 / 每周一 10点 例会"
          className="ui-input ui-input-sm w-full"
        />
      </form>
      {parsed && (
        <div className="mt-1.5 flex items-center gap-2 rounded-md bg-surface px-2 py-1.5 text-[12px]">
          <CalendarPlus className="h-3.5 w-3.5 shrink-0 text-primary" />
          <span className="min-w-0 flex-1 truncate">
            <b className="font-medium text-ink">{parsed.title || '（无标题）'}</b> · {whenLabel(parsed.start, parsed.end, parsed.allDay)}
            {parsed.repeat !== 'none' && ` · ${repeatText({ repeat: parsed.repeat, repeat_interval: parsed.repeatInterval, repeat_days: parsed.repeatDays })}`}
            {isPastDay(parsed.start) && <span className="text-tone-error"> · 不能添加过去的日期</span>}
          </span>
          <button type="button" className="ui-btn ui-btn-primary h-6 px-2 text-[12px]" disabled={busy || !parsed.title || isPastDay(parsed.start)} onClick={() => void create()}>
            {busy ? <Loader2 className="h-3 w-3 animate-spin" /> : '回车创建'}
          </button>
        </div>
      )}
      {err && <div className="mt-1 px-1 text-[12px] text-tone-error">{err}</div>}
      <div className="mt-2 px-1 pb-1 text-[11px] text-muted-soft">或插入已有日程</div>
      {upcoming === null ? (
        <div className="ui-skeleton mx-1 h-7" />
      ) : matches.length === 0 ? (
        <div className="px-1 pb-1 text-[12px] text-muted">{text ? '没有匹配的日程' : '未来 60 天没有日程'}</div>
      ) : (
        matches.map((o) => (
          <button key={o.id} type="button" className="flex w-full items-center gap-2 rounded-md px-2 py-1.5 text-left hover:bg-surface-strong" onClick={() => onDone(o)}>
            <span className="min-w-0 flex-1 truncate text-ink">{o.title}</span>
            <span className="shrink-0 text-[11px] text-muted">{whenLabel(new Date(o.start), new Date(o.end), o.all_day)}</span>
          </button>
        ))
      )}
    </Floating>
  )
}

// ---------------------------------------------------------------- calendar block

export type CalendarView = 'week' | 'month' | 'upcoming'
const VIEW_LABEL: Record<CalendarView, string> = { week: '本周', month: '本月', upcoming: '未来 7 天' }

function viewRange(view: CalendarView, offset: number): { from: Date; to: Date; anchor: Date; title: string } {
  const now = new Date()
  if (view === 'month') {
    const anchor = new Date(now.getFullYear(), now.getMonth() + offset, 1)
    const from = startOfWeek(anchor)
    return { from, to: addDays(from, 42), anchor, title: `${anchor.getFullYear()}年${anchor.getMonth() + 1}月` }
  }
  if (view === 'week') {
    const from = addDays(startOfWeek(now), offset * 7)
    const last = addDays(from, 6)
    const name = offset === 0 ? '本周' : offset === 1 ? '下周' : offset === -1 ? '上周' : ''
    return { from, to: addDays(from, 7), anchor: from, title: `${name ? name + ' · ' : ''}${from.getMonth() + 1}月${from.getDate()}日 – ${last.getMonth() + 1}月${last.getDate()}日` }
  }
  const from = addDays(startOfDay(now), offset * 7)
  return { from, to: addDays(from, 7), anchor: from, title: offset === 0 ? '未来 7 天' : `${from.getMonth() + 1}月${from.getDate()}日起 7 天` }
}

function occByDay(items: Occurrence[], from: Date, to: Date): Map<string, Occurrence[]> {
  const map = new Map<string, Occurrence[]>()
  for (const o of items) {
    const s = new Date(o.start)
    const e = new Date(o.end)
    for (let d = startOfDay(s); d < to && (d < e || sameDay(d, s)); d = addDays(d, 1)) {
      if (d >= from) {
        const k = toDateInput(d)
        map.set(k, [...(map.get(k) || []), o])
      }
      if (!o.all_day) break
    }
  }
  return map
}

function CalendarBlockView({ node, updateAttributes, deleteNode, selected, editor, extension }: NodeViewProps) {
  return (
    <NodeViewWrapper className={`note-cal-block ${selected ? 'is-selected' : ''}`} data-drag-handle="">
      <CalendarCard
        view={(node.attrs.view as CalendarView) || 'week'}
        noteId={(extension.options as { noteId: () => string }).noteId()}
        onView={editor.isEditable ? (view) => updateAttributes({ view }) : undefined}
        onDelete={editor.isEditable ? () => deleteNode() : undefined}
      />
    </NodeViewWrapper>
  )
}

/** Live schedule calendar, shared by the editor block and the preview (which passes no edit handlers). */
export function CalendarCard({ view, noteId, onView, onDelete }: { view: CalendarView; noteId: string; onView?: (v: CalendarView) => void; onDelete?: () => void }) {
  const [offset, setOffset] = useState(0)
  const [items, setItems] = useState<Occurrence[] | null>(null)
  const [dialog, setDialog] = useState<{ event?: ScheduleEvent; initial?: EventInput } | null>(null)
  const { from, to, anchor, title } = useMemo(() => viewRange(view, offset), [view, offset])
  const load = useCallback(() => {
    scheduleApi.occurrences(from, to).then(setItems, () => setItems([]))
  }, [from, to])
  useEffect(load, [load])
  useLiveEvent((m) => {
    if (m.type === 'schedule.changed') load()
  })
  const byDay = useMemo(() => occByDay(items || [], from, to), [items, from, to])
  const today = new Date()
  const newAt = (d: Date) => {
    if (isPastDay(d)) return
    const s = new Date(d.getFullYear(), d.getMonth(), d.getDate(), sameDay(d, today) ? Math.min(23, today.getHours() + 1) : 9)
    setDialog({
      initial: {
        title: '',
        description: '',
        start_at: s.toISOString(),
        end_at: new Date(s.getTime() + 3600_000).toISOString(),
        all_day: false,
        location: '',
        remind_minutes: 10,
        repeat: 'none',
        repeat_until: null,
        note_id: noteId,
        project_id: '',
      },
    })
  }
  const item = (o: Occurrence, compact?: boolean) => (
    <button
      key={o.id + o.start}
      type="button"
      title={`${o.title} · ${whenLabel(new Date(o.start), new Date(o.end), o.all_day)}`}
      onClick={(e) => {
        e.stopPropagation()
        openOccurrence(o, (ev) => setDialog({ event: ev }))
      }}
      className={`flex w-full min-w-0 items-baseline gap-1.5 rounded px-1 text-left hover:bg-[var(--np-soft,var(--color-surface))] ${compact ? 'text-[11.5px] leading-[1.6]' : 'py-0.5 text-[13.5px]'}`}
    >
      <span className="shrink-0 tabular-nums text-[var(--np-muted,var(--color-muted))]">{o.all_day ? '全天' : fmtTime(new Date(o.start))}</span>
      <span className="truncate">{o.title}</span>
    </button>
  )

  let body: ReactNode
  if (items === null) body = <div className="ui-skeleton h-20" />
  else if (view === 'month') {
    const days = Array.from({ length: 42 }, (_, i) => addDays(from, i))
    body = (
      <div className="grid grid-cols-7 overflow-hidden rounded-md border border-[var(--np-line,var(--color-hairline))]">
        {['一', '二', '三', '四', '五', '六', '日'].map((w) => (
          <div key={w} className="border-b border-[var(--np-line,var(--color-hairline))] py-1 text-center text-[11px] text-[var(--np-muted,var(--color-muted))]">
            {w}
          </div>
        ))}
        {days.map((d, i) => {
          const list = byDay.get(toDateInput(d)) || []
          const out = d.getMonth() !== anchor.getMonth()
          return (
            <div
              key={i}
              onDoubleClick={() => newAt(d)}
              className={`group/day min-h-[76px] min-w-0 p-1 ${i % 7 ? 'border-l' : ''} ${i >= 7 ? 'border-t' : ''} border-[var(--np-line,var(--color-hairline))] ${out ? 'opacity-45' : ''}`}
            >
              <div className="flex items-center justify-between">
                <span className={`inline-flex h-5 min-w-5 items-center justify-center rounded-full px-1 text-[11.5px] ${sameDay(d, today) ? 'bg-primary font-semibold text-white' : ''}`}>
                  {d.getDate()}
                </span>
                <button
                  type="button"
                  aria-label="在这天新建日程"
                  onClick={() => newAt(d)}
                  className={`hidden h-4 w-4 items-center justify-center rounded text-[var(--np-muted,var(--color-muted))] hover:bg-[var(--np-soft,var(--color-surface))] ${isPastDay(d) ? '' : 'group-hover/day:flex'}`}
                >
                  <Plus className="h-3 w-3" />
                </button>
              </div>
              {list.slice(0, 3).map((o) => item(o, true))}
              {list.length > 3 && <div className="px-1 text-[11px] text-[var(--np-muted,var(--color-muted))]">还有 {list.length - 3} 项</div>}
            </div>
          )
        })}
      </div>
    )
  } else {
    const days = Array.from({ length: 7 }, (_, i) => addDays(from, i))
    const shown = view === 'upcoming' ? days.filter((d) => byDay.get(toDateInput(d))?.length) : days
    body =
      shown.length === 0 ? (
        <div className="py-2 text-[13px] text-[var(--np-muted,var(--color-muted))]">这段时间没有安排</div>
      ) : (
        <div>
          {shown.map((d, i) => {
            const list = byDay.get(toDateInput(d)) || []
            const isToday = sameDay(d, today)
            return (
              <div key={i} className={`group/day flex gap-3 py-1.5 ${i ? 'border-t border-[var(--np-line,var(--color-hairline))]' : ''}`}>
                <div className={`w-[7.5em] shrink-0 pt-0.5 text-[13px] ${isToday ? 'font-semibold text-[var(--np-link,var(--color-primary))]' : 'text-[var(--np-muted,var(--color-muted))]'}`}>
                  {d.getMonth() + 1}月{d.getDate()}日 周{WEEKDAY[d.getDay()]}
                </div>
                <div className="min-w-0 flex-1">{list.length ? list.map((o) => item(o)) : <div className="py-0.5 text-[13px] text-[var(--np-muted,var(--color-muted))] opacity-70">无安排</div>}</div>
                <button
                  type="button"
                  aria-label="在这天新建日程"
                  onClick={() => newAt(d)}
                  className={`invisible mt-0.5 flex h-6 w-6 shrink-0 items-center justify-center rounded text-[var(--np-muted,var(--color-muted))] hover:bg-[var(--np-soft,var(--color-surface))] ${isPastDay(d) ? '' : 'group-hover/day:visible'}`}
                >
                  <Plus className="h-3.5 w-3.5" />
                </button>
              </div>
            )
          })}
        </div>
      )
  }

  return (
    <>
      <div contentEditable={false} className="select-none">
        <div className="mb-2 flex flex-wrap items-center gap-2">
          <span className="flex items-center gap-1.5 text-[14px] font-semibold">
            <CalendarDays className="h-4 w-4 text-[var(--np-link,var(--color-primary))]" /> {title}
          </span>
          <span className="flex items-center">
            <button type="button" aria-label="上一段" className="ui-icon-btn h-6 w-6" onClick={() => setOffset((o) => o - 1)}>
              <ChevronLeft className="h-3.5 w-3.5" />
            </button>
            {offset !== 0 && (
              <button type="button" className="rounded px-1.5 text-[12px] text-muted hover:bg-surface-strong" onClick={() => setOffset(0)}>
                回到今天
              </button>
            )}
            <button type="button" aria-label="下一段" className="ui-icon-btn h-6 w-6" onClick={() => setOffset((o) => o + 1)}>
              <ChevronRight className="h-3.5 w-3.5" />
            </button>
          </span>
          <span className="ml-auto flex items-center gap-1">
            {onView && (
              <span className="flex rounded-md border border-[var(--np-line,var(--color-hairline))] p-0.5">
                {(Object.keys(VIEW_LABEL) as CalendarView[]).map((v) => (
                  <button
                    key={v}
                    type="button"
                    onClick={() => {
                      setOffset(0)
                      onView(v)
                    }}
                    className={`rounded px-1.5 py-0.5 text-[12px] ${v === view ? 'bg-[var(--np-soft,var(--color-surface-strong))] font-medium text-[var(--np-fg,var(--color-ink))]' : 'text-[var(--np-muted,var(--color-muted))] hover:text-[var(--np-fg,var(--color-ink))]'}`}
                  >
                    {VIEW_LABEL[v]}
                  </button>
                ))}
              </span>
            )}
            <button
              type="button"
              aria-label="新建日程"
              title="新建日程"
              className="ui-icon-btn h-7 w-7"
              onClick={() => newAt(view === 'upcoming' || offset === 0 || isPastDay(anchor) ? today : anchor)}
            >
              <Plus className="h-3.5 w-3.5" />
            </button>
            {onDelete && (
              <button type="button" aria-label="删除日历块" title="删除日历块" className="ui-icon-btn h-7 w-7" onClick={onDelete}>
                <Trash2 className="h-3.5 w-3.5" />
              </button>
            )}
          </span>
        </div>
        {body}
      </div>
      {dialog && (
        <EventDialog
          event={dialog.event}
          initial={dialog.initial}
          onClose={() => setDialog(null)}
          onSaved={() => {
            setDialog(null)
            load()
          }}
        />
      )}
    </>
  )
}

export const CalendarBlock = Node.create<{ noteId: () => string }>({
  name: 'calendarBlock',
  group: 'block',
  atom: true,
  selectable: true,
  draggable: true,
  addOptions() {
    return { noteId: () => '' }
  },
  addAttributes() {
    return {
      view: {
        default: 'week',
        parseHTML: (el: HTMLElement) => el.getAttribute('data-calendar'),
        renderHTML: (a: { view: string }) => ({ 'data-calendar': a.view }),
      },
    }
  },
  parseHTML() {
    return [{ tag: 'div[data-calendar]' }]
  },
  renderHTML({ HTMLAttributes }: any) {
    return ['div', HTMLAttributes]
  },
  addNodeView() {
    return ReactNodeViewRenderer(CalendarBlockView)
  },
  markdownTokenizer: {
    name: 'calendarBlock',
    level: 'block',
    start: (src: string) => src.indexOf('<div data-calendar='),
    tokenize(src: string) {
      const m = /^ {0,3}<div data-calendar="(week|month|upcoming)"><\/div>[ \t]*(?:\n+|$)/.exec(src)
      return m ? { type: 'calendarBlock', raw: m[0], view: m[1] } : undefined
    },
  },
  parseMarkdown: (token: any, helpers: any) => helpers.createNode('calendarBlock', { view: token.view }),
  renderMarkdown: (node: any) => `<div data-calendar="${node.attrs?.view || 'week'}"></div>`,
} as any)

export function insertCalendar(editor: Editor, view: CalendarView, range?: { from: number; to: number }) {
  const c = editor.chain().focus()
  ;(range ? c.deleteRange(range) : c).insertContent({ type: 'calendarBlock', attrs: { view } }).run()
}

/** Resets cached events (e.g. when the editor is re-created). */
export function resetEventCache() {
  eventCache = new Map()
  upcomingCache = null
}
