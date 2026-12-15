import { useEffect, useLayoutEffect, useRef, useState, type ReactNode } from 'react'
import { createPortal } from 'react-dom'
import { Check, MoreHorizontal, Search, type LucideIcon } from 'lucide-react'
import { useEscape } from '../hooks/useEscape'
import { usePresence } from '../shell/motion'

/*
 * Page kit (DESIGN.md §6): the building blocks every content page is assembled from, so pages
 * share one rhythm — header, KPI row, toolbar, cards/tables — on the gray page canvas.
 */

export type Tone = 'ok' | 'warn' | 'error' | 'info' | 'neutral'

const TONE_TEXT: Record<Tone, string> = {
  ok: 'text-tone-ok',
  warn: 'text-tone-warn',
  error: 'text-tone-error',
  info: 'text-tone-info',
  neutral: 'text-body',
}
const TONE_PILL: Record<Tone, string> = {
  ok: 'bg-tone-ok-soft text-tone-ok ring-1 ring-inset ring-tone-ok-line/80',
  warn: 'bg-tone-warn-soft text-tone-warn ring-1 ring-inset ring-tone-warn-line/80',
  error: 'bg-tone-error-soft text-tone-error ring-1 ring-inset ring-tone-error-line/80',
  info: 'bg-tone-info-soft text-tone-info ring-1 ring-inset ring-tone-info-line/80',
  neutral: 'bg-surface-sunken text-muted ring-1 ring-inset ring-hairline',
}
const TONE_DOT: Record<Tone, string> = {
  ok: 'bg-tone-ok-bright',
  warn: 'bg-tone-warn-bright',
  error: 'bg-tone-error-bright',
  info: 'bg-tone-info-bright',
  neutral: 'bg-tone-muted',
}
const TONE_STROKE: Record<Tone, string> = {
  ok: 'var(--color-tone-ok-bright)',
  warn: 'var(--color-tone-warn-bright)',
  error: 'var(--color-tone-error-bright)',
  info: 'var(--color-primary)',
  neutral: 'var(--color-muted)',
}

export function PageHeader({ title, description, actions, meta }: { title: ReactNode; description?: ReactNode; actions?: ReactNode; meta?: ReactNode }) {
  return (
    <header className="flex flex-wrap items-start justify-between gap-x-4 gap-y-3 sm:gap-x-6">
      <div className="min-w-0">
        <h1 className="text-[20px] font-semibold leading-tight tracking-[-0.01em] text-ink sm:text-[22px]">{title}</h1>
        {description && <p className="mt-1.5 max-w-3xl text-[13px] leading-relaxed text-muted">{description}</p>}
        {meta && <div className="mt-2 flex flex-wrap items-center gap-x-3 gap-y-1 text-[12px] text-muted">{meta}</div>}
      </div>
      {actions && <div className="flex shrink-0 flex-wrap items-center gap-2 pt-0.5">{actions}</div>}
    </header>
  )
}

/** Vertical page rhythm: 16px on mobile, 24px on desktop. */
export function Page({ children }: { children: ReactNode }) {
  return <div className="space-y-4 sm:space-y-6">{children}</div>
}

export function StatGrid({ children, cols = 4 }: { children: ReactNode; cols?: 3 | 4 }) {
  return <div className={`grid grid-cols-2 gap-3 sm:gap-4 ${cols === 4 ? 'lg:grid-cols-4' : 'lg:grid-cols-3'}`}>{children}</div>
}

/**
 * KPI tile: label, large figure, one line of context, and optionally a live sparkline or a
 * usage meter along the bottom edge.
 */
export function StatTile({
  label,
  value,
  unit,
  hint,
  tone = 'neutral',
  icon: Icon,
  spark,
  meter,
  onClick,
}: {
  label: string
  value: ReactNode
  unit?: string
  hint?: ReactNode
  tone?: Tone
  icon?: LucideIcon
  spark?: number[]
  meter?: number
  onClick?: () => void
}) {
  const Tag = onClick ? 'button' : 'div'
  return (
    <Tag
      type={onClick ? 'button' : undefined}
      onClick={onClick}
      className={`ui-card group relative flex min-w-0 flex-col overflow-hidden p-3.5 text-left sm:p-5 ${onClick ? 'ui-card-link cursor-pointer' : ''}`}
    >
      <div className="flex items-center justify-between gap-2">
        <span className="truncate text-[13px] font-medium text-muted">{label}</span>
        {Icon && (
          <span className="flex h-7 w-7 shrink-0 items-center justify-center rounded-lg border border-hairline-soft bg-surface text-muted transition-[color,background-color,transform] duration-[var(--duration-base)] ease-[var(--ease-spring-snappy)] group-hover:scale-105 group-hover:text-primary">
            <Icon className="h-3.5 w-3.5" strokeWidth={1.9} />
          </span>
        )}
      </div>
      <div className="mt-2.5 flex items-baseline gap-1 sm:mt-3">
        <span className={`ui-figure ${tone === 'neutral' ? '' : TONE_TEXT[tone]}`}>{value}</span>
        {unit && <span className="text-[13px] font-medium text-muted">{unit}</span>}
      </div>
      {hint && <div className="mt-1.5 truncate text-[12px] text-muted">{hint}</div>}
      {spark && (
        <div className="-mx-3.5 -mb-3.5 mt-3 sm:-mx-5 sm:-mb-5">
          <Sparkline values={spark} tone={tone === 'neutral' ? 'info' : tone} className="h-11 w-full" />
        </div>
      )}
      {meter !== undefined && (
        <div className="mt-4">
          <MeterBar value={meter} />
        </div>
      )}
    </Tag>
  )
}

/** 0–100 usage bar; colour escalates at 70 / 90. */
/** `progress` is for completion, where a full bar is good; without it high values warn (usage). */
export function MeterBar({ value, muted, progress }: { value: number; muted?: boolean; progress?: boolean }) {
  const p = Math.max(0, Math.min(100, value || 0))
  const color = muted ? 'bg-hairline-strong' : progress ? 'bg-primary' : p >= 90 ? 'bg-tone-error' : p >= 70 ? 'bg-tone-warn' : 'bg-primary'
  return (
    <div className="h-1.5 overflow-hidden rounded-full bg-surface-sunken">
      <div className={`h-full rounded-full ${color} transition-[width] duration-[var(--duration-slower)] ease-[var(--ease-out)]`} style={{ width: `${p}%` }} />
    </div>
  )
}

/** Labelled usage meter for dense rows (CPU / 内存 / 磁盘). */
export function MeterStat({ label, value, probed = true }: { label: string; value: number; probed?: boolean }) {
  const p = Math.round(Math.max(0, Math.min(100, value || 0)))
  return (
    <div className="min-w-0">
      <div className="mb-1.5 flex items-baseline justify-between gap-2 text-[12px]">
        <span className="text-muted">{label}</span>
        <span className="font-mono tabular-nums text-ink">{probed ? `${p}%` : '—'}</span>
      </div>
      <MeterBar value={probed ? p : 0} muted={!probed} />
    </div>
  )
}

/** Area sparkline; collects nothing itself (see useSamples). */
export function Sparkline({ values, max, tone = 'info', className = 'h-10 w-full' }: { values: number[]; max?: number; tone?: Tone; className?: string }) {
  const id = useRef(`sp${Math.random().toString(36).slice(2, 8)}`).current
  if (values.length < 2) return <div className={className} />
  const w = 100
  const h = 32
  // Without a fixed max, scale to the data with headroom (and a floor so noise stays flat-ish).
  const top = max ?? Math.max(5, Math.max(...values) * 1.35)
  const pts = values.map((v, i) => [(i / (values.length - 1)) * w, h - (v / top) * (h - 4) - 2])
  const line = pts.map(([x, y], i) => `${i === 0 ? 'M' : 'L'}${x.toFixed(2)},${y.toFixed(2)}`).join(' ')
  const c = TONE_STROKE[tone]
  return (
    <svg viewBox={`0 0 ${w} ${h}`} preserveAspectRatio="none" className={className} aria-hidden>
      <defs>
        <linearGradient id={id} x1="0" x2="0" y1="0" y2="1">
          <stop offset="0" stopColor={c} stopOpacity="0.16" />
          <stop offset="1" stopColor={c} stopOpacity="0" />
        </linearGradient>
      </defs>
      <path d={`${line} L${w},${h} L0,${h} Z`} fill={`url(#${id})`} />
      <path d={line} fill="none" stroke={c} strokeWidth={1.5} vectorEffect="non-scaling-stroke" strokeLinejoin="round" />
    </svg>
  )
}

/** Keeps the last `size` readings of a polled value (a new sample whenever `stamp` changes). */
export function useSamples(value: number | undefined, stamp: unknown, size = 40): number[] {
  const [buf, setBuf] = useState<number[]>([])
  useEffect(() => {
    if (value === undefined || Number.isNaN(value)) return
    setBuf((b) => [...b.slice(-(size - 1)), value])
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [stamp])
  return buf
}

const CARD_EDGE: Record<Tone, string> = {
  ok: 'border-t-tone-ok-bright',
  warn: 'border-t-tone-warn-bright',
  error: 'border-t-tone-error-bright',
  info: 'border-t-tone-info-bright',
  neutral: '',
}
const CARD_HEAD: Record<Tone, string> = {
  ok: 'border-tone-ok-line bg-tone-ok-soft/50',
  warn: 'border-tone-warn-line bg-tone-warn-soft/50',
  error: 'border-tone-error-line bg-tone-error-soft/50',
  info: 'border-tone-info-line bg-tone-info-soft/50',
  neutral: 'border-hairline-soft',
}

export function Card({
  title,
  description,
  actions,
  children,
  flush,
  accent,
  className = '',
}: {
  title?: ReactNode
  description?: ReactNode
  actions?: ReactNode
  children: ReactNode
  flush?: boolean
  /** State of what the card shows: a coloured top edge, tinted header and a dot before the title. */
  accent?: Tone
  className?: string
}) {
  const a: Tone = accent ?? 'neutral'
  const tinted = a !== 'neutral'
  return (
    <section className={`ui-card overflow-hidden ${tinted ? `border-t-2 ${CARD_EDGE[a]}` : ''} ${className}`}>
      {(title || description || actions) && (
        <div className={`border-b px-3.5 py-3 sm:px-5 sm:py-3.5 ${tinted ? CARD_HEAD[a] : 'border-hairline-soft'}`}>
          {(title || actions) && (
            <div className="flex flex-wrap items-center justify-between gap-x-3 gap-y-2">
              {title && (
                <h2 className="flex min-w-0 items-center gap-2 truncate text-sm font-semibold text-ink">
                  {tinted && <span className={`h-2 w-2 shrink-0 rounded-full ${TONE_DOT[a]}`} />}
                  {title}
                </h2>
              )}
              {actions && <div className="ml-auto flex max-w-full shrink-0 flex-wrap items-center gap-1.5">{actions}</div>}
            </div>
          )}
          {description && <p className={`${title || actions ? (actions ? 'mt-1' : 'mt-0.5') : ''} text-[12px] text-muted`}>{description}</p>}
        </div>
      )}
      <div className={flush ? '' : 'p-3.5 sm:p-5'}>{children}</div>
    </section>
  )
}

export function Toolbar({ children, end }: { children: ReactNode; end?: ReactNode }) {
  return (
    <div className="flex flex-wrap items-center gap-2">
      {children}
      {end && <div className="ml-auto flex flex-wrap items-center gap-2">{end}</div>}
    </div>
  )
}

export function SearchField({ value, onChange, placeholder, className = 'w-full sm:w-72' }: { value: string; onChange: (v: string) => void; placeholder: string; className?: string }) {
  return (
    <label className={`relative block max-w-full ${className}`}>
      <Search className="pointer-events-none absolute left-2.5 top-1/2 h-4 w-4 -translate-y-1/2 text-muted-soft" />
      <input value={value} onChange={(e) => onChange(e.target.value)} placeholder={placeholder} className="ui-input h-9 bg-canvas pl-8" />
    </label>
  )
}

/** Segmented filter with a sliding selection. */
export function Segmented<T extends string>({
  options,
  value,
  onChange,
}: {
  options: { value: T; label: string; count?: number }[]
  value: T
  onChange: (v: T) => void
}) {
  const wrap = useRef<HTMLDivElement | null>(null)
  const ind = useRef<HTMLDivElement | null>(null)
  const placed = useRef(false)
  useLayoutEffect(() => {
    const c = wrap.current
    const i = ind.current
    const el = c?.querySelector<HTMLElement>('[data-active="true"]')
    if (!c || !i || !el) return
    if (!placed.current) i.style.transition = 'none'
    i.style.transform = `translateX(${el.offsetLeft}px)`
    i.style.width = `${el.offsetWidth}px`
    i.style.opacity = '1'
    if (!placed.current) {
      void i.offsetWidth
      i.style.transition = ''
      placed.current = true
    }
  }, [value, options.length, options.map((o) => o.count).join()])
  return (
    <div ref={wrap} role="tablist" className="no-scrollbar relative inline-flex h-9 max-w-full items-center overflow-x-auto rounded-lg border border-hairline bg-surface-sunken p-0.5 shadow-[inset_0_1px_2px_rgb(15_23_42/0.05)]">
      <div
        ref={ind}
        aria-hidden
        style={{ boxShadow: 'var(--shadow-indicator)' }}
        className="absolute bottom-0.5 left-0 top-0.5 rounded-[6px] border border-hairline-soft bg-canvas opacity-0 transition-[transform,width] duration-[var(--duration-slow)] ease-[var(--ease-spring)]"
      />
      {options.map((o) => {
        const on = o.value === value
        return (
          <button
            key={o.value}
            type="button"
            role="tab"
            aria-selected={on}
            data-active={on}
            onClick={() => onChange(o.value)}
            className={`relative z-10 inline-flex h-full items-center gap-1.5 whitespace-nowrap rounded-[6px] px-3 text-[13px] active:scale-[0.97] ${on ? 'font-medium text-ink' : 'text-muted hover:text-ink'}`}
          >
            {o.label}
            {o.count !== undefined && <span className={`font-mono text-[11px] tabular-nums ${on ? 'text-muted' : 'text-muted-soft'}`}>{o.count}</span>}
          </button>
        )
      })}
    </div>
  )
}

export function Pill({ tone = 'neutral', dot, children, title }: { tone?: Tone; dot?: boolean; children: ReactNode; title?: string }) {
  return (
    <span title={title} className={`inline-flex shrink-0 items-center gap-1.5 whitespace-nowrap rounded-full px-2 py-0.5 text-[12px] font-medium leading-[18px] ${TONE_PILL[tone]}`}>
      {dot && <span className={`h-1.5 w-1.5 rounded-full ${TONE_DOT[tone]}`} />}
      {children}
    </span>
  )
}

/** Quiet metadata chip (group, arch, mode…). */
export function Tag({ children, mono, title }: { children: ReactNode; mono?: boolean; title?: string }) {
  return (
    <span title={title} className={`inline-flex shrink-0 items-center gap-1 whitespace-nowrap rounded border border-hairline bg-canvas px-1.5 text-[11px] leading-[18px] text-muted ${mono ? 'font-mono' : ''}`}>
      {children}
    </span>
  )
}

export function StatusDot({ tone, live }: { tone: Tone; live?: boolean }) {
  return <span className={`relative inline-block h-2 w-2 shrink-0 rounded-full ${TONE_DOT[tone]} ${live ? 'ui-live-dot' : ''}`} />
}

export function EmptyState({ icon: Icon, title, description, action }: { icon?: LucideIcon; title: string; description?: ReactNode; action?: ReactNode }) {
  return (
    <div className="ui-card flex flex-col items-center px-6 py-14 text-center">
      {Icon && (
        <div className="flex h-12 w-12 items-center justify-center rounded-xl border border-hairline bg-surface text-muted shadow-sm">
          <Icon className="h-5 w-5" strokeWidth={1.8} />
        </div>
      )}
      <div className="mt-4 text-sm font-semibold text-ink">{title}</div>
      {description && <p className="mt-1.5 max-w-md text-[13px] leading-relaxed text-muted">{description}</p>}
      {action && <div className="mt-5">{action}</div>}
    </div>
  )
}

/** Inline notice band (attention, info) placed above content. */
export function Notice({ tone = 'warn', icon: Icon, children, action }: { tone?: Tone; icon?: LucideIcon; children: ReactNode; action?: ReactNode }) {
  const bar: Record<Tone, string> = {
    ok: 'before:bg-tone-ok-bright',
    warn: 'before:bg-tone-warn-bright',
    error: 'before:bg-tone-error-bright',
    info: 'before:bg-tone-info-bright',
    neutral: 'before:bg-hairline-strong',
  }
  return (
    <div
      className={`ui-card relative flex flex-wrap items-center justify-between gap-3 overflow-hidden py-3 pl-5 pr-3 text-[13px] text-body before:absolute before:inset-y-0 before:left-0 before:w-[3px] ${bar[tone]}`}
    >
      <div className="flex min-w-0 flex-1 items-center gap-2.5">
        {Icon && <Icon className={`h-4 w-4 shrink-0 ${TONE_TEXT[tone]}`} />}
        <span className="leading-relaxed">{children}</span>
      </div>
      {action}
    </div>
  )
}

export interface MenuEntry {
  label: string
  icon?: LucideIcon
  onClick: () => void
  danger?: boolean
  disabled?: boolean
  hidden?: boolean
  separator?: boolean
  /** Shows a check mark (choice menus). */
  checked?: boolean
}

/**
 * Overflow ("更多") menu. Portaled and fixed-positioned so table scroll containers do not clip it;
 * flips upward near the bottom of the viewport.
 */
export function RowMenu({
  items,
  label = '更多操作',
  size = 'md',
  icon: TriggerIcon = MoreHorizontal,
}: {
  items: MenuEntry[]
  label?: string
  size?: 'sm' | 'md'
  /** Trigger icon (default: ⋯). */
  icon?: LucideIcon
}) {
  const [open, setOpen] = useState(false)
  const btn = useRef<HTMLButtonElement | null>(null)
  const menu = useRef<HTMLDivElement | null>(null)
  const [pos, setPos] = useState<{ top: number; left: number; up: boolean }>({ top: 0, left: 0, up: false })
  const { mounted, state } = usePresence(open, 120)
  useEscape(open, () => setOpen(false))

  useLayoutEffect(() => {
    if (!open || !btn.current) return
    const r = btn.current.getBoundingClientRect()
    const width = 200
    const est = items.filter((i) => !i.hidden).length * 34 + 12
    const up = r.bottom + est + 8 > window.innerHeight
    setPos({ top: up ? r.top - 6 : r.bottom + 6, left: Math.max(8, Math.min(r.right - width, window.innerWidth - width - 8)), up })
  }, [open, items])

  useEffect(() => {
    if (!open) return
    const close = (e: Event) => {
      const t = e.target as Node
      if (menu.current?.contains(t) || btn.current?.contains(t)) return
      setOpen(false)
    }
    const onScroll = () => setOpen(false)
    document.addEventListener('mousedown', close)
    window.addEventListener('scroll', onScroll, true)
    window.addEventListener('resize', onScroll)
    return () => {
      document.removeEventListener('mousedown', close)
      window.removeEventListener('scroll', onScroll, true)
      window.removeEventListener('resize', onScroll)
    }
  }, [open])

  const visible = items.filter((i) => !i.hidden)
  return (
    <>
      <button
        ref={btn}
        type="button"
        aria-label={label}
        aria-haspopup="menu"
        aria-expanded={open}
        onClick={(e) => {
          e.stopPropagation()
          setOpen((v) => !v)
        }}
        className={`ui-icon-btn ${size === 'sm' ? 'h-7 w-7' : ''} ${open ? 'bg-surface-strong text-ink' : ''}`}
      >
        <TriggerIcon className={size === 'sm' ? 'h-3.5 w-3.5' : 'h-4 w-4'} />
      </button>
      {mounted &&
        createPortal(
          <div
            ref={menu}
            role="menu"
            data-state={state}
            onClick={(e) => e.stopPropagation()}
            style={{ top: pos.top, left: pos.left, transformOrigin: pos.up ? 'bottom right' : 'top right', translate: pos.up ? '0 -100%' : undefined }}
            className="ui-pop ui-glass-menu fixed z-[70] max-h-[70dvh] w-[204px] overflow-y-auto rounded-xl border p-1.5 shadow-xl"
          >
            {visible.map((it, i) => {
              const Icon = it.icon
              return (
                <div key={it.label + i}>
                  {it.separator && i > 0 && <div className="my-1 h-px bg-hairline-soft" />}
                  <button
                    type="button"
                    role="menuitem"
                    disabled={it.disabled}
                    onClick={() => {
                      setOpen(false)
                      it.onClick()
                    }}
                    className={`flex h-8 w-full items-center gap-2.5 rounded-lg px-2.5 text-left text-[13px] active:scale-[0.98] disabled:pointer-events-none disabled:opacity-40 ${
                      it.danger ? 'text-tone-error hover:bg-tone-error-soft' : 'text-body hover:bg-surface-strong/75 hover:text-ink'
                    }`}
                  >
                    {Icon ? <Icon className="h-4 w-4 shrink-0 opacity-80" strokeWidth={1.8} /> : <span className="w-4" />}
                    <span className="flex-1 truncate">{it.label}</span>
                    {it.checked && <Check className="h-3.5 w-3.5 shrink-0 text-primary" strokeWidth={2.2} />}
                  </button>
                </div>
              )
            })}
          </div>,
          document.body,
        )}
    </>
  )
}
