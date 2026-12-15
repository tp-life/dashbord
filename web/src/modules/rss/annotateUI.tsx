import { useEffect, useLayoutEffect, useRef, useState, type ReactNode } from 'react'
import { createPortal } from 'react-dom'
import { Trash2, X } from 'lucide-react'
import { ANN_COLORS, ANN_STYLES, annColor, type AnnColor, type AnnStyle } from './books/api'

// Highlight controls shared by the book reader and the article reader.

/** Where a popup is anchored, in viewport coordinates. */
export interface AnchorRect {
  left: number
  top: number
  bottom: number
  width: number
}

const STYLE_KEY = 'dashbord_books_style'

/** The color and style used for the next highlight (this browser, shared by books and articles). */
export const loadPen = (): { color: AnnColor; style: AnnStyle } => {
  try {
    return { color: 'yellow', style: 'highlight', ...JSON.parse(localStorage.getItem(STYLE_KEY) || '{}') }
  } catch {
    return { color: 'yellow', style: 'highlight' }
  }
}

export const savePen = (pen: { color: AnnColor; style: AnnStyle }) => {
  try {
    localStorage.setItem(STYLE_KEY, JSON.stringify(pen))
  } catch {
    // ignore
  }
}

export function Swatches({ value, onPick }: { value?: string; onPick: (c: AnnColor) => void }) {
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

export function StylePicker({ value, onPick }: { value: AnnStyle; onPick: (s: AnnStyle) => void }) {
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

export function ToolBtn({ icon: Icon, label, onClick }: { icon: any; label: string; onClick: () => void }) {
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
export function Floating({ rect, children, onClose, onEscape, width }: { rect: AnchorRect; children: ReactNode; onClose: () => void; onEscape?: () => void; width?: number }) {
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

export function NoteEditor({ quote, initial, color, onColor, onChange, onSave, onCancel }: { quote: string; initial: string; color: AnnColor; onColor: (c: AnnColor) => void; onChange?: (t: string) => void; onSave: (t: string) => void; onCancel: () => void }) {
  const [text, setText] = useState(initial)
  const [busy, setBusy] = useState(false)
  const input = useRef<HTMLTextAreaElement | null>(null)
  // autoFocus does nothing here: the popup is hidden until it has been placed.
  useEffect(() => {
    const f = requestAnimationFrame(() => input.current?.focus())
    return () => cancelAnimationFrame(f)
  }, [])
  return (
    <div className="space-y-2 p-1">
      <div className="line-clamp-3 border-l-2 pl-2 text-[12px] leading-relaxed text-muted" style={{ borderColor: annColor(color).solid }}>
        {quote}
      </div>
      <textarea
        ref={input}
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

/** Popup content for an existing highlight: color, style, note, tools (children), delete. */
export function AnnotationEditor({
  ann,
  note,
  onNote,
  onPatch,
  onDelete,
  onClose,
  children,
}: {
  ann: { exact: string; color: string; style: string; note: string }
  /** The note being typed; saved on blur. */
  note: string
  onNote: (t: string) => void
  onPatch: (p: { color?: AnnColor; style?: AnnStyle; note?: string }) => void
  onDelete: () => void
  onClose: () => void
  children?: ReactNode
}) {
  return (
    <div className="space-y-2 p-1">
      <div className="flex items-center gap-2">
        <Swatches value={ann.color} onPick={(color) => onPatch({ color })} />
        <StylePicker value={ann.style as AnnStyle} onPick={(style) => onPatch({ style })} />
        <button type="button" className="ui-icon-btn ml-auto" title="关闭（Esc）" aria-label="关闭" onClick={onClose}>
          <X className="h-4 w-4" />
        </button>
      </div>
      <div className="line-clamp-3 border-l-2 pl-2 text-[12px] leading-relaxed text-muted" style={{ borderColor: annColor(ann.color).solid }}>
        {ann.exact}
      </div>
      <textarea
        value={note}
        onChange={(e) => onNote(e.target.value)}
        onBlur={() => note !== ann.note && onPatch({ note })}
        placeholder="写下你的想法…"
        rows={6}
        className="ui-input min-h-[132px] w-full resize-y text-[13px] leading-relaxed"
      />
      <div className="flex flex-wrap items-center gap-0.5">
        {children}
        <button type="button" onClick={onDelete} className="ml-auto inline-flex h-7 items-center gap-1 rounded-md px-2 text-[12px] text-tone-error hover:bg-tone-error-soft">
          <Trash2 className="h-3.5 w-3.5" /> 删除
        </button>
      </div>
    </div>
  )
}
