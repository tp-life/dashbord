import { useRef, useState, type ComponentType } from 'react'
import { useEditorState, type Editor } from '@tiptap/react'
import {
  ArrowLeft,
  Baseline,
  Bold,
  CalendarClock,
  CalendarDays,
  CheckSquare,
  ChevronDown,
  Code,
  Code2,
  Highlighter,
  ImageIcon,
  Italic,
  Keyboard,
  Link2,
  List,
  ListOrdered,
  Mic,
  Palette,
  Paperclip,
  Quote,
  Redo2,
  RemoveFormatting,
  Strikethrough,
  Table2,
  Underline,
  Undo2,
} from 'lucide-react'
import {
  applyColor,
  caretRect,
  colorLabel,
  Floating,
  insertCalendar,
  isHexColor,
  NOTE_COLORS,
  QUICK_TEXT_COLORS,
  setLastColor,
  toggleLastColor,
  useLastColors,
  type CalendarView,
} from './rich'
import { ALT_LABEL, MOD_LABEL, SHORTCUT_GROUPS } from './shortcuts'

export function ToolBtn({
  on,
  label,
  onClick,
  disabled,
  children,
}: {
  on?: boolean
  label: string
  onClick: (e: React.MouseEvent<HTMLButtonElement>) => void
  disabled?: boolean
  children: React.ReactNode
}) {
  return (
    <button
      type="button"
      aria-label={label}
      title={label}
      aria-pressed={on}
      disabled={disabled}
      onMouseDown={(e) => e.preventDefault()}
      onClick={onClick}
      className={`flex h-7 min-w-7 shrink-0 items-center justify-center gap-0.5 rounded px-1 disabled:opacity-35 ${on ? 'bg-primary-soft text-primary-ink' : 'text-body hover:bg-surface-strong'}`}
    >
      {children}
    </button>
  )
}

const Sep = () => <span className="mx-0.5 h-4 w-px shrink-0 bg-hairline" />

// ---------------------------------------------------------------- colour helpers & HSV picker

type ColorKind = 'textColor' | 'bgColor'

const RECENT_KEY: Record<ColorKind, string> = {
  textColor: 'dashbord_note_custom_fg',
  bgColor: 'dashbord_note_custom_bg',
}
const MAX_RECENT = 6

function loadRecentColors(kind: ColorKind): string[] {
  try {
    const raw = JSON.parse(localStorage.getItem(RECENT_KEY[kind]) || '[]')
    if (Array.isArray(raw)) return raw.filter((x): x is string => isHexColor(x)).slice(0, MAX_RECENT)
  } catch {
    // ignore
  }
  return []
}

function saveRecentColor(kind: ColorKind, hex: string) {
  const c = hex.toLowerCase()
  const next = [c, ...loadRecentColors(kind).filter((x) => x !== c)].slice(0, MAX_RECENT)
  try {
    localStorage.setItem(RECENT_KEY[kind], JSON.stringify(next))
  } catch {
    // ignore
  }
}

function hsvToRgb(h: number, s: number, v: number): [number, number, number] {
  const c = v * s
  const x = c * (1 - Math.abs(((h / 60) % 2) - 1))
  const m = v - c
  let r = 0
  let g = 0
  let b = 0
  if (h < 60) [r, g, b] = [c, x, 0]
  else if (h < 120) [r, g, b] = [x, c, 0]
  else if (h < 180) [r, g, b] = [0, c, x]
  else if (h < 240) [r, g, b] = [0, x, c]
  else if (h < 300) [r, g, b] = [x, 0, c]
  else [r, g, b] = [c, 0, x]
  return [Math.round((r + m) * 255), Math.round((g + m) * 255), Math.round((b + m) * 255)]
}

function rgbToHsv(r: number, g: number, b: number): { h: number; s: number; v: number } {
  const rn = r / 255
  const gn = g / 255
  const bn = b / 255
  const max = Math.max(rn, gn, bn)
  const min = Math.min(rn, gn, bn)
  const d = max - min
  let h = 0
  if (d !== 0) {
    if (max === rn) h = 60 * (((gn - bn) / d) % 6)
    else if (max === gn) h = 60 * ((bn - rn) / d + 2)
    else h = 60 * ((rn - gn) / d + 4)
  }
  if (h < 0) h += 360
  return { h, s: max === 0 ? 0 : d / max, v: max }
}

function hexToHsva(hex: string, fallbackAlpha: number): { h: number; s: number; v: number; a: number } {
  const m = /^#([0-9a-f]{2})([0-9a-f]{2})([0-9a-f]{2})([0-9a-f]{2})?$/i.exec(hex.trim())
  if (!m) return { h: 217, s: 0.78, v: 0.92, a: fallbackAlpha }
  const r = parseInt(m[1], 16)
  const g = parseInt(m[2], 16)
  const b = parseInt(m[3], 16)
  const a = m[4] ? parseInt(m[4], 16) / 255 : fallbackAlpha
  return { ...rgbToHsv(r, g, b), a }
}

const hex2 = (n: number) => Math.max(0, Math.min(255, Math.round(n))).toString(16).padStart(2, '0')

function hsvaToHex(h: number, s: number, v: number, a: number, withAlpha: boolean): string {
  const [r, g, b] = hsvToRgb(h, s, v)
  const base = `#${hex2(r)}${hex2(g)}${hex2(b)}`
  if (!withAlpha || a >= 0.995) return base
  return base + hex2(a * 255)
}

function CustomColorPicker({
  kind,
  initial,
  onKindChange,
  onBack,
  onApply,
}: {
  kind: ColorKind
  initial: string
  onKindChange: (k: ColorKind) => void
  onBack: () => void
  onApply: (k: ColorKind, hex: string) => void
}) {
  const isBg = kind === 'bgColor'
  const init = hexToHsva(isHexColor(initial) ? initial : isBg ? '#3b82f64d' : '#3b82f6', isBg ? 0.3 : 1)
  const [h, setH] = useState(init.h)
  const [s, setS] = useState(init.s)
  const [v, setV] = useState(init.v)
  const [a, setA] = useState(init.a)
  const [hexInput, setHexInput] = useState(() => hsvaToHex(init.h, init.s, init.v, init.a, isBg).slice(0, 7))
  const svRef = useRef<HTMLDivElement | null>(null)
  const hueRef = useRef<HTMLDivElement | null>(null)
  const alphaRef = useRef<HTMLDivElement | null>(null)

  const syncHex = (nh: number, ns: number, nv: number) => {
    setHexInput(hsvaToHex(nh, ns, nv, 1, false))
  }

  const switchKind = (next: ColorKind) => {
    if (next === kind) return
    onKindChange(next)
    setA(next === 'bgColor' ? 0.3 : 1)
  }

  const updateSV = (clientX: number, clientY: number) => {
    const el = svRef.current
    if (!el) return
    const r = el.getBoundingClientRect()
    const ns = Math.max(0, Math.min(1, (clientX - r.left) / r.width))
    const nv = Math.max(0, Math.min(1, 1 - (clientY - r.top) / r.height))
    setS(ns)
    setV(nv)
    syncHex(h, ns, nv)
  }

  const updateHue = (clientX: number) => {
    const el = hueRef.current
    if (!el) return
    const r = el.getBoundingClientRect()
    const nh = Math.max(0, Math.min(359.9, ((clientX - r.left) / r.width) * 360))
    setH(nh)
    syncHex(nh, s, v)
  }

  const updateAlpha = (clientX: number) => {
    const el = alphaRef.current
    if (!el) return
    const r = el.getBoundingClientRect()
    const na = Math.max(0.1, Math.min(1, (clientX - r.left) / r.width))
    setA(na)
  }

  const solidHex = hsvaToHex(h, s, v, 1, false)
  const finalHex = hsvaToHex(h, s, v, a, isBg)
  const hueColor = `hsl(${Math.round(h)}, 100%, 50%)`

  const handleHexChange = (val: string) => {
    setHexInput(val)
    const norm = val.trim().startsWith('#') ? val.trim() : '#' + val.trim()
    if (/^#[0-9a-f]{6}$/i.test(norm)) {
      const p = hexToHsva(norm, a)
      setH(p.h)
      setS(p.s)
      setV(p.v)
    }
  }

  return (
    <div className="select-none space-y-2.5">
      <div className="flex items-center justify-between gap-1">
        <button
          type="button"
          onClick={onBack}
          className="inline-flex items-center gap-1 rounded px-1 py-0.5 text-[11.5px] text-muted hover:bg-surface-strong hover:text-ink"
        >
          <ArrowLeft className="h-3 w-3" /> 预设色板
        </button>
        <div className="inline-flex rounded-md border border-hairline bg-surface p-0.5 text-[11px]">
          <button
            type="button"
            onClick={() => switchKind('textColor')}
            className={`rounded px-1.5 py-0.5 ${!isBg ? 'bg-canvas font-medium text-ink shadow-xs' : 'text-muted hover:text-ink'}`}
          >
            文字
          </button>
          <button
            type="button"
            onClick={() => switchKind('bgColor')}
            className={`rounded px-1.5 py-0.5 ${isBg ? 'bg-canvas font-medium text-ink shadow-xs' : 'text-muted hover:text-ink'}`}
          >
            背景
          </button>
        </div>
      </div>

      {/* 2D Saturation / Value colour pad */}
      <div
        ref={svRef}
        role="slider"
        aria-label="选择饱和度与亮度"
        tabIndex={0}
        onPointerDown={(e) => {
          e.preventDefault()
          e.currentTarget.setPointerCapture(e.pointerId)
          updateSV(e.clientX, e.clientY)
        }}
        onPointerMove={(e) => {
          if (e.buttons === 1) updateSV(e.clientX, e.clientY)
        }}
        className="relative h-[132px] w-full cursor-crosshair overflow-hidden rounded-lg border border-hairline"
        style={{
          backgroundColor: hueColor,
          backgroundImage: 'linear-gradient(to top, #000, transparent), linear-gradient(to right, #fff, transparent)',
        }}
      >
        <span
          className="pointer-events-none absolute h-3.5 w-3.5 -translate-x-1/2 -translate-y-1/2 rounded-full border-2 border-white shadow-[0_0_0_1px_rgba(0,0,0,0.45)]"
          style={{ left: `${s * 100}%`, top: `${(1 - v) * 100}%`, backgroundColor: solidHex }}
        />
      </div>

      {/* Hue rainbow bar */}
      <div
        ref={hueRef}
        role="slider"
        aria-label="选择色相"
        tabIndex={0}
        onPointerDown={(e) => {
          e.preventDefault()
          e.currentTarget.setPointerCapture(e.pointerId)
          updateHue(e.clientX)
        }}
        onPointerMove={(e) => {
          if (e.buttons === 1) updateHue(e.clientX)
        }}
        className="relative h-3.5 w-full cursor-pointer rounded-full border border-hairline"
        style={{
          background: 'linear-gradient(to right, #ff0000 0%, #ffff00 17%, #00ff00 33%, #00ffff 50%, #0000ff 67%, #ff00ff 83%, #ff0000 100%)',
        }}
      >
        <span
          className="pointer-events-none absolute top-1/2 h-4 w-4 -translate-x-1/2 -translate-y-1/2 rounded-full border-2 border-white shadow-[0_0_0_1px_rgba(0,0,0,0.35)]"
          style={{ left: `${(h / 360) * 100}%`, backgroundColor: hueColor }}
        />
      </div>

      {/* Opacity slider for background highlight */}
      {isBg && (
        <div className="space-y-1">
          <div className="flex items-center justify-between text-[11px] text-muted">
            <span>背景透明度</span>
            <span className="font-mono tabular-nums">{Math.round(a * 100)}%</span>
          </div>
          <div
            ref={alphaRef}
            role="slider"
            aria-label="选择背景透明度"
            tabIndex={0}
            onPointerDown={(e) => {
              e.preventDefault()
              e.currentTarget.setPointerCapture(e.pointerId)
              updateAlpha(e.clientX)
            }}
            onPointerMove={(e) => {
              if (e.buttons === 1) updateAlpha(e.clientX)
            }}
            className="note-color-checker relative h-3.5 w-full cursor-pointer overflow-hidden rounded-full border border-hairline"
          >
            <div className="absolute inset-0" style={{ background: `linear-gradient(to right, transparent, ${solidHex})` }} />
            <span
              className="pointer-events-none absolute top-1/2 h-4 w-4 -translate-x-1/2 -translate-y-1/2 rounded-full border-2 border-white shadow-[0_0_0_1px_rgba(0,0,0,0.35)]"
              style={{ left: `${a * 100}%`, backgroundColor: finalHex }}
            />
          </div>
        </div>
      )}

      {/* Preview + HEX input + Apply */}
      <div className="flex items-center gap-1.5">
        <span
          className="flex h-7 shrink-0 items-center justify-center rounded-md border border-hairline px-2 text-[12px] font-medium"
          style={isBg ? { backgroundColor: finalHex, color: 'var(--color-ink)' } : { color: finalHex }}
        >
          示例 Aa
        </span>
        <input
          value={hexInput}
          onChange={(e) => handleHexChange(e.target.value)}
          onKeyDown={(e) => {
            if (e.key === 'Enter') {
              e.preventDefault()
              onApply(kind, finalHex)
            }
          }}
          aria-label="HEX 颜色值"
          placeholder="#3b82f6"
          maxLength={7}
          className="ui-input ui-input-sm h-7 min-w-0 flex-1 px-2 font-mono text-[12px] uppercase"
        />
        <button type="button" className="ui-btn ui-btn-primary h-7 shrink-0 px-2.5 text-[12px]" onClick={() => onApply(kind, finalHex)}>
          应用
        </button>
      </div>
    </div>
  )
}

/** Text and background colour swatches (expanded palette + custom HSV colour wheel). */
export function ColorPalette({ editor, onDone }: { editor: Editor; onDone: () => void }) {
  const cur = useEditorState({
    editor,
    selector: ({ editor: e }) => ({ fg: (e.getAttributes('textColor').color as string) || '', bg: (e.getAttributes('bgColor').color as string) || '' }),
  })
  const savedSel = useRef({ from: editor.state.selection.from, to: editor.state.selection.to })
  const [customKind, setCustomKind] = useState<ColorKind | null>(null)
  const [recentFg, setRecentFg] = useState(() => loadRecentColors('textColor'))
  const [recentBg, setRecentBg] = useState(() => loadRecentColors('bgColor'))

  const applyWithSelection = (kind: ColorKind, color: string | null) => {
    const { from, to } = savedSel.current
    const docSize = editor.state.doc.content.size
    const c = editor
      .chain()
      .focus()
      .setTextSelection({ from: Math.min(from, docSize), to: Math.min(to, docSize) })
    if (color) {
      setLastColor(kind, color)
      c.setMark(kind, { color }).run()
    } else {
      c.unsetMark(kind).run()
    }
  }

  if (customKind) {
    return (
      <CustomColorPicker
        kind={customKind}
        initial={customKind === 'textColor' ? cur.fg : cur.bg}
        onKindChange={setCustomKind}
        onBack={() => setCustomKind(null)}
        onApply={(k, hex) => {
          saveRecentColor(k, hex)
          if (k === 'textColor') setRecentFg(loadRecentColors('textColor'))
          else setRecentBg(loadRecentColors('bgColor'))
          applyWithSelection(k, hex)
          onDone()
        }}
      />
    )
  }

  const swatch = (kind: ColorKind, id: string | null, label: string) => {
    const on = (kind === 'textColor' ? cur.fg : cur.bg) === (id || '')
    const hex = isHexColor(id)
    return (
      <button
        key={kind + (id || 'default')}
        type="button"
        title={label}
        aria-label={label}
        aria-pressed={on}
        onMouseDown={(e) => e.preventDefault()}
        onClick={() => {
          applyColor(editor, kind, id)
          onDone()
        }}
        className={`flex h-7 w-7 items-center justify-center rounded-md border text-[13px] font-semibold ${on ? 'border-primary ring-1 ring-primary' : 'border-hairline hover:border-hairline-strong'}`}
      >
        {kind === 'textColor' ? (
          <span className="note-swatch" data-color={!hex ? id || undefined : undefined} style={hex ? { color: id } : undefined}>
            A
          </span>
        ) : (
          <span className="note-swatch-bg h-full w-full rounded-[5px]" data-color={!hex ? id || undefined : undefined} style={hex ? { backgroundColor: id } : undefined} />
        )}
      </button>
    )
  }

  const sectionHeader = (kind: ColorKind, title: string) => (
    <div className="flex items-center justify-between px-0.5 pb-1">
      <span className="text-[11px] text-muted-soft">{title}</span>
      <button
        type="button"
        onMouseDown={(e) => e.preventDefault()}
        onClick={() => {
          savedSel.current = { from: editor.state.selection.from, to: editor.state.selection.to }
          setCustomKind(kind)
        }}
        className="inline-flex items-center gap-1 rounded px-1.5 py-0.5 text-[11px] text-muted hover:bg-surface-strong hover:text-ink"
        title={`打开${title}颜色盘`}
      >
        <Palette className="h-3 w-3" />
        颜色盘
      </button>
    </div>
  )

  return (
    <div className="note-palette">
      {sectionHeader('textColor', '文字颜色')}
      <div className="grid grid-cols-6 gap-1">
        {swatch('textColor', null, '默认颜色')}
        {NOTE_COLORS.map((c) => swatch('textColor', c.id, c.label))}
      </div>
      {recentFg.length > 0 && (
        <div className="mt-1.5 flex items-center gap-1">
          {recentFg.map((hex) => swatch('textColor', hex, `自定义 ${hex.toUpperCase()}`))}
        </div>
      )}
      <div className="pt-2.5">{sectionHeader('bgColor', '背景色')}</div>
      <div className="grid grid-cols-6 gap-1">
        {swatch('bgColor', null, '无背景')}
        {NOTE_COLORS.map((c) => swatch('bgColor', c.id, c.label + '背景'))}
      </div>
      {recentBg.length > 0 && (
        <div className="mt-1.5 flex items-center gap-1">
          {recentBg.map((hex) => swatch('bgColor', hex, `自定义背景 ${hex.toUpperCase()}`))}
        </div>
      )}
    </div>
  )
}

/** Quick one-click text colours + last-used highlight button (shared by Toolbar & BubbleMenu). */
export function QuickColorStrip({ editor, compact = false }: { editor: Editor; compact?: boolean }) {
  const last = useLastColors()
  const st = useEditorState({
    editor,
    selector: ({ editor: e }) => ({
      fg: (e.getAttributes('textColor').color as string) || '',
      bg: (e.getAttributes('bgColor').color as string) || '',
    }),
  })
  const colors = compact ? QUICK_TEXT_COLORS.slice(0, 3) : QUICK_TEXT_COLORS
  const bgHex = isHexColor(last.bg)
  const bgActive = !!st.bg && st.bg === last.bg

  return (
    <span className="inline-flex items-center gap-0.5">
      {colors.map((c) => {
        const active = st.fg === c.id
        return (
          <button
            key={c.id}
            type="button"
            aria-label={`${c.label}文字`}
            title={`${c.label}文字（再点取消）`}
            aria-pressed={active}
            onMouseDown={(e) => e.preventDefault()}
            onClick={() => applyColor(editor, 'textColor', active ? null : c.id)}
            className={`flex h-7 w-6 shrink-0 items-center justify-center rounded text-[12.5px] font-bold ${active ? 'bg-primary-soft ring-1 ring-primary/50' : 'hover:bg-surface-strong'}`}
          >
            <span className="note-swatch" data-color={c.id}>
              A
            </span>
          </button>
        )
      })}
      <button
        type="button"
        aria-label={`一键高亮：${colorLabel(last.bg)}`}
        title={`高亮：${colorLabel(last.bg)} (${MOD_LABEL}+Shift+H)`}
        aria-pressed={bgActive}
        onMouseDown={(e) => e.preventDefault()}
        onClick={() => toggleLastColor(editor, 'bgColor')}
        className={`flex h-7 min-w-7 shrink-0 items-center justify-center rounded px-1 ${bgActive ? 'bg-primary-soft text-primary-ink ring-1 ring-primary/40' : 'text-body hover:bg-surface-strong'}`}
      >
        <span
          className="note-swatch-bg flex h-5 w-5 items-center justify-center rounded"
          data-color={!bgHex ? last.bg : undefined}
          style={bgHex ? { backgroundColor: last.bg } : undefined}
        >
          <Highlighter className="h-3.5 w-3.5" />
        </span>
      </button>
    </span>
  )
}

/**
 * Split "A ▾" colour button:
 * - clicking "A" immediately applies/toggles the last-used text colour (Alt+Shift+C);
 * - clicking "▾" opens the full preset + custom HSV colour palette.
 */
export function ColorButton({ editor }: { editor: Editor }) {
  const [rect, setRect] = useState<DOMRect | null>(null)
  const last = useLastColors()
  const st = useEditorState({
    editor,
    selector: ({ editor: e }) => ({ fg: (e.getAttributes('textColor').color as string) || '', bg: (e.getAttributes('bgColor').color as string) || '' }),
  })
  const shownFg = st.fg || last.fg
  const fgHex = isHexColor(shownFg)
  const bgHex = isHexColor(st.bg)
  return (
    <>
      <span className={`inline-flex h-7 shrink-0 items-center rounded ${rect ? 'bg-primary-soft text-primary-ink' : ''}`}>
        <button
          type="button"
          aria-label={`复用上次文字颜色：${colorLabel(last.fg)}`}
          title={`一键套用上次文字色：${colorLabel(last.fg)} (${ALT_LABEL}+Shift+C)`}
          aria-pressed={!!st.fg && st.fg === last.fg}
          onMouseDown={(e) => e.preventDefault()}
          onClick={() => toggleLastColor(editor, 'textColor')}
          className="flex h-7 w-6 items-center justify-center rounded-l text-body hover:bg-surface-strong"
        >
          <span
            className="note-swatch-bg relative flex h-5 w-5 items-center justify-center rounded"
            data-color={!bgHex ? st.bg || undefined : undefined}
            style={bgHex ? { backgroundColor: st.bg } : undefined}
          >
            <Baseline className="note-swatch h-3.5 w-3.5" data-color={!fgHex ? shownFg || undefined : undefined} style={fgHex ? { color: shownFg } : undefined} />
          </span>
        </button>
        <button
          type="button"
          aria-label="打开完整颜色面板"
          title="更多文字色 / 背景色与取色盘"
          aria-expanded={!!rect}
          onMouseDown={(e) => e.preventDefault()}
          onClick={(e) => setRect(rect ? null : e.currentTarget.getBoundingClientRect())}
          className="flex h-7 w-4 items-center justify-center rounded-r text-muted hover:bg-surface-strong hover:text-ink"
        >
          <ChevronDown className="h-3 w-3" />
        </button>
      </span>
      {rect && (
        <Floating rect={rect} onClose={() => setRect(null)} width={240}>
          <ColorPalette editor={editor} onDone={() => setRect(null)} />
        </Floating>
      )}
    </>
  )
}

/** Lightweight keyboard-shortcut reference popover ("?" button or Mod+/). */
export function ShortcutsPanel({ rect, onClose }: { rect: DOMRect; onClose: () => void }) {
  return (
    <Floating rect={rect} onClose={onClose} width={380}>
      <div className="mb-2 flex items-center justify-between px-1">
        <span className="text-[12.5px] font-semibold text-ink">笔记快捷键速查</span>
        <span className="text-[11px] text-muted-soft">{MOD_LABEL}+/ 随时开关</span>
      </div>
      <div className="max-h-[420px] space-y-3 overflow-y-auto px-1 pb-1">
        {SHORTCUT_GROUPS.map((g) => (
          <div key={g.title}>
            <div className="mb-1 text-[11px] font-medium text-muted-soft">{g.title}</div>
            <div className="space-y-1">
              {g.items.map((it) => (
                <div key={it.label} className="flex items-center justify-between gap-2 text-[12px]">
                  <span className="truncate text-body">{it.label}</span>
                  <span className="flex shrink-0 items-center gap-1">
                    {it.keys.map((k) => (
                      <kbd key={k} className="note-kbd">
                        {k}
                      </kbd>
                    ))}
                  </span>
                </div>
              ))}
            </div>
          </div>
        ))}
      </div>
    </Floating>
  )
}

export interface ToolbarActions {
  insertImage: () => void
  insertVoice: (rect: DOMRect) => void
  insertFile: () => void
  insertDate: (rect: DOMRect) => void
  insertEvent: (rect: DOMRect) => void
  /** Commands other modules contribute with a toolbar label (notes.editor.slash, e.g. 行情). */
  contributed: { id: string; title: string; label: string; icon: ComponentType<{ className?: string }>; run: (rect: DOMRect) => void }[]
  setLink: () => void
  toggleShortcuts: (rect: DOMRect) => void
  shortcutsOpen?: boolean
}

const BLOCKS = [
  { id: 'p', label: '正文' },
  { id: 'h1', label: '标题 1' },
  { id: 'h2', label: '标题 2' },
  { id: 'h3', label: '标题 3' },
] as const

/** Formatting toolbar pinned above the block editor. */
export function EditorToolbar({ editor, actions }: { editor: Editor; actions: ToolbarActions }) {
  const st = useEditorState({
    editor,
    selector: ({ editor: e }) => ({
      block: e.isActive('heading', { level: 1 }) ? 'h1' : e.isActive('heading', { level: 2 }) ? 'h2' : e.isActive('heading', { level: 3 }) ? 'h3' : 'p',
      bold: e.isActive('bold'),
      italic: e.isActive('italic'),
      underline: e.isActive('underline'),
      strike: e.isActive('strike'),
      code: e.isActive('code'),
      link: e.isActive('link'),
      ul: e.isActive('bulletList'),
      ol: e.isActive('orderedList'),
      todo: e.isActive('taskList'),
      quote: e.isActive('blockquote'),
      codeBlock: e.isActive('codeBlock'),
      undo: e.can().undo(),
      redo: e.can().redo(),
    }),
  })
  const [calMenu, setCalMenu] = useState<DOMRect | null>(null)
  const c = () => editor.chain().focus()
  const cal = (v: CalendarView) => {
    insertCalendar(editor, v)
    setCalMenu(null)
  }
  return (
    <div className="note-toolbar" role="toolbar" aria-label="格式">
      <ToolBtn label="撤销 (Ctrl+Z)" disabled={!st.undo} onClick={() => c().undo().run()}>
        <Undo2 className="h-3.5 w-3.5" />
      </ToolBtn>
      <ToolBtn label="重做 (Ctrl+Shift+Z)" disabled={!st.redo} onClick={() => c().redo().run()}>
        <Redo2 className="h-3.5 w-3.5" />
      </ToolBtn>
      <Sep />
      <select
        aria-label="段落样式"
        value={st.block}
        onChange={(e) => {
          const v = e.target.value
          if (v === 'p') c().setParagraph().run()
          else
            c()
              .setHeading({ level: Number(v[1]) as 1 | 2 | 3 })
              .run()
        }}
        className="h-7 shrink-0 cursor-pointer rounded border-0 bg-transparent px-1 text-[12.5px] text-body hover:bg-surface-strong focus:outline-none"
      >
        {BLOCKS.map((b) => (
          <option key={b.id} value={b.id}>
            {b.label}
          </option>
        ))}
      </select>
      <Sep />
      <ToolBtn on={st.bold} label={`加粗 (${MOD_LABEL}+B)`} onClick={() => c().toggleBold().run()}>
        <Bold className="h-3.5 w-3.5" />
      </ToolBtn>
      <ToolBtn on={st.italic} label={`斜体 (${MOD_LABEL}+I)`} onClick={() => c().toggleItalic().run()}>
        <Italic className="h-3.5 w-3.5" />
      </ToolBtn>
      <ToolBtn on={st.underline} label={`下划线 (${MOD_LABEL}+U)`} onClick={() => c().toggleUnderline().run()}>
        <Underline className="h-3.5 w-3.5" />
      </ToolBtn>
      <ToolBtn on={st.strike} label={`删除线 (${MOD_LABEL}+Shift+S)`} onClick={() => c().toggleStrike().run()}>
        <Strikethrough className="h-3.5 w-3.5" />
      </ToolBtn>
      <ToolBtn on={st.code} label={`行内代码 (${MOD_LABEL}+E)`} onClick={() => c().toggleCode().run()}>
        <Code className="h-3.5 w-3.5" />
      </ToolBtn>
      <Sep />
      <QuickColorStrip editor={editor} />
      <ColorButton editor={editor} />
      <ToolBtn label={`清除格式 (${MOD_LABEL}+\\)`} onClick={() => c().unsetAllMarks().run()}>
        <RemoveFormatting className="h-3.5 w-3.5" />
      </ToolBtn>
      <ToolBtn on={st.link} label={`链接 (${MOD_LABEL}+K)`} onClick={actions.setLink}>
        <Link2 className="h-3.5 w-3.5" />
      </ToolBtn>
      <Sep />
      <ToolBtn on={st.ul} label="无序列表" onClick={() => c().toggleBulletList().run()}>
        <List className="h-3.5 w-3.5" />
      </ToolBtn>
      <ToolBtn on={st.ol} label="有序列表" onClick={() => c().toggleOrderedList().run()}>
        <ListOrdered className="h-3.5 w-3.5" />
      </ToolBtn>
      <ToolBtn on={st.todo} label="待办列表（行首 【】 ）" onClick={() => c().toggleTaskList().run()}>
        <CheckSquare className="h-3.5 w-3.5" />
      </ToolBtn>
      <ToolBtn on={st.quote} label="引用（行首 》 ）" onClick={() => c().toggleBlockquote().run()}>
        <Quote className="h-3.5 w-3.5" />
      </ToolBtn>
      <ToolBtn on={st.codeBlock} label="代码块" onClick={() => c().toggleCodeBlock().run()}>
        <Code2 className="h-3.5 w-3.5" />
      </ToolBtn>
      <ToolBtn label="表格" onClick={() => c().insertTable({ rows: 3, cols: 3, withHeaderRow: true }).run()}>
        <Table2 className="h-3.5 w-3.5" />
      </ToolBtn>
      <ToolBtn label="上传图片" onClick={actions.insertImage}>
        <ImageIcon className="h-3.5 w-3.5" />
      </ToolBtn>
      <ToolBtn label="录制语音 / 插入音频" onClick={(e) => actions.insertVoice(e.currentTarget.getBoundingClientRect())}>
        <Mic className="h-3.5 w-3.5" />
      </ToolBtn>
      <ToolBtn label="保存文件附件" onClick={actions.insertFile}>
        <Paperclip className="h-3.5 w-3.5" />
      </ToolBtn>
      <Sep />
      <ToolBtn label={`插入日期 (${ALT_LABEL}+Shift+D 或输入 @)`} onClick={() => actions.insertDate(caretRect(editor))}>
        <CalendarDays className="h-3.5 w-3.5" />
      </ToolBtn>
      <ToolBtn label={`插入 / 选中转日程 (${MOD_LABEL}+Shift+E)`} onClick={() => actions.insertEvent(caretRect(editor))}>
        <CalendarClock className="h-3.5 w-3.5" />
      </ToolBtn>
      {actions.contributed.map((c) => (
        <ToolBtn key={c.id} label={c.title} onClick={(e) => c.run(e.currentTarget.getBoundingClientRect())}>
          <c.icon className="h-3.5 w-3.5" />
          <span className="text-[12px]">{c.label}</span>
        </ToolBtn>
      ))}
      <ToolBtn label="插入日历视图" on={!!calMenu} onClick={(e) => setCalMenu(calMenu ? null : e.currentTarget.getBoundingClientRect())}>
        <span className="text-[12px]">日历</span>
        <ChevronDown className="h-3 w-3 text-muted" />
      </ToolBtn>
      <span className="ml-auto flex items-center">
        <ToolBtn label={`快捷键速查 (${MOD_LABEL}+/)`} on={actions.shortcutsOpen} onClick={(e) => actions.toggleShortcuts(e.currentTarget.getBoundingClientRect())}>
          <Keyboard className="h-3.5 w-3.5" />
        </ToolBtn>
      </span>
      {calMenu && (
        <Floating rect={calMenu} onClose={() => setCalMenu(null)} width={200}>
          <div className="px-1 pb-1 text-[11px] text-muted-soft">插入日历视图（实时显示日程）</div>
          {(
            [
              ['week', '本周', '按天列出本周安排'],
              ['month', '本月', '月历格子'],
              ['upcoming', '未来 7 天', '只列有安排的日子'],
            ] as const
          ).map(([v, t, h]) => (
            <button key={v} type="button" className="flex w-full flex-col rounded-md px-2 py-1.5 text-left hover:bg-surface-strong" onClick={() => cal(v)}>
              <span className="text-[13px] text-ink">{t}</span>
              <span className="text-[11px] text-muted">{h}</span>
            </button>
          ))}
        </Floating>
      )}
    </div>
  )
}
