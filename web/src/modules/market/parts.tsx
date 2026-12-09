import { memo, useState } from 'react'
import { Star } from 'lucide-react'
import { useShell } from '../../shell/context'
import { fmtPct, fmtPrice, isEquityRef, isLive, kindTag, marketApi, openMarketDetail, STATUS_LABEL, toneText, type CNStatus, type Quote } from './api'

/** Price line for a row; coloured by the move from `base` (previous close) or the first sample. */
export const PriceSpark = memo(function PriceSpark({ values, base, className = 'h-6 w-16' }: { values?: number[]; base?: number; className?: string }) {
  if (!values || values.length < 2) return <div className={className} aria-hidden />
  const w = 64
  const h = 24
  const ref = base || values[0]
  const lo = Math.min(...values, ref)
  const hi = Math.max(...values, ref)
  const span = hi - lo || Math.abs(hi) * 0.001 || 1
  const y = (v: number) => h - 2 - ((v - lo) / span) * (h - 4)
  const line = values.map((v, i) => `${i === 0 ? 'M' : 'L'}${((i / (values.length - 1)) * w).toFixed(2)},${y(v).toFixed(2)}`).join(' ')
  const last = values[values.length - 1]
  const color = last > ref ? 'var(--color-rise)' : last < ref ? 'var(--color-fall)' : 'var(--color-muted-soft)'
  return (
    <svg viewBox={`0 0 ${w} ${h}`} preserveAspectRatio="none" className={className} aria-hidden>
      <line x1="0" x2={w} y1={y(ref)} y2={y(ref)} stroke="var(--color-hairline-strong)" strokeWidth={1} strokeDasharray="2 2" vectorEffect="non-scaling-stroke" />
      <path d={line} fill="none" stroke={color} strokeWidth={1.4} vectorEffect="non-scaling-stroke" strokeLinejoin="round" />
    </svg>
  )
})

/** Change % in a soft pill of the rise / fall colour. */
export function ChangePill({ pct, has = true, className = '' }: { pct: number; has?: boolean; className?: string }) {
  const tone = !has || pct === 0 ? 'bg-surface-strong/70 text-muted' : pct > 0 ? 'bg-rise-soft text-rise' : 'bg-fall-soft text-fall'
  return <span className={`inline-flex min-w-[64px] justify-end rounded-md px-1.5 py-px font-mono text-[12px] font-medium tabular-nums ${tone} ${className}`}>{fmtPct(pct, has)}</span>
}

/** A 股 session badge: pulsing dot while trading. */
export function SessionBadge({ status }: { status?: CNStatus }) {
  if (!status) return null
  const live = isLive(status)
  return (
    <span className={`inline-flex items-center gap-1.5 rounded-full px-2 py-px text-[11px] font-normal ${live ? 'bg-tone-ok-soft text-tone-ok' : 'bg-surface-strong/70 text-muted'}`}>
      <span className={`h-1.5 w-1.5 rounded-full ${live ? 'animate-pulse bg-tone-ok-bright' : 'bg-tone-muted'}`} />
      {STATUS_LABEL[status]}
    </span>
  )
}

export function KindTag({ q }: { q: { ref: string; kind: Quote['kind'] } }) {
  // Only 指数 and 永续 are worth a tag; 沪 / 深 and 现货 are implied by the code.
  if (q.kind !== 'index' && q.kind !== 'perp') return null
  const t = kindTag(q)
  const perp = q.kind === 'perp'
  return (
    <span className={`shrink-0 rounded px-1 text-[10px] leading-[15px] ${perp ? 'bg-tone-warn-soft text-tone-warn' : 'bg-surface-strong text-muted'}`}>{t}</span>
  )
}

/** ☆ toggle; stops the row click. */
export function StarButton({ target: r, name, group, on, className = '' }: { target: string; name: string; group?: string; on: boolean; className?: string }) {
  const { notify } = useShell()
  const [busy, setBusy] = useState(false)
  return (
    <button
      type="button"
      disabled={busy}
      aria-pressed={on}
      aria-label={on ? `取消收藏 ${name}` : `收藏 ${name}`}
      title={on ? '取消收藏' : '收藏'}
      onClick={async (e) => {
        e.stopPropagation()
        setBusy(true)
        try {
          if (on) await marketApi.unstar(r)
          else await marketApi.star(r, name, group)
        } catch (err: any) {
          notify((on ? '取消收藏失败：' : '收藏失败：') + err.message, true)
        } finally {
          setBusy(false)
        }
      }}
      className={`inline-flex h-6 w-6 shrink-0 items-center justify-center rounded-md hover:bg-surface-strong ${on ? 'text-tone-warn-bright' : 'text-muted-soft hover:text-ink'} ${className}`}
    >
      <Star className="h-3.5 w-3.5" fill={on ? 'currentColor' : 'none'} strokeWidth={1.9} />
    </button>
  )
}

/** One quote row of a home card. */
export const QuoteRow = memo(function QuoteRow({
  q,
  spark,
  move,
  starred,
}: {
  q: Quote
  spark?: number[]
  move?: { dir: 1 | -1; at: number }
  starred: boolean
}) {
  const has = q.price > 0
  const equity = isEquityRef(q.ref)
  return (
    <div
      role="button"
      tabIndex={0}
      onClick={() => openMarketDetail(q.ref, q)}
      onKeyDown={(e) => {
        if (e.key === 'Enter' || e.key === ' ') {
          e.preventDefault()
          openMarketDetail(q.ref, q)
        }
      }}
      className="ui-row-hover group grid h-9 cursor-pointer grid-cols-[minmax(0,1fr)_88px_68px] items-center gap-2.5 rounded-lg px-2.5 @[380px]:grid-cols-[minmax(0,1fr)_64px_88px_68px]"
      title={`${q.name} · 查看 K 线`}
    >
      <span className="flex min-w-0 items-center gap-1.5 overflow-hidden">
        <StarButton target={q.ref} name={q.name} on={starred} className={starred ? '' : 'opacity-100 sm:opacity-0 sm:group-hover:opacity-100 sm:focus-visible:opacity-100'} />
        <span className="min-w-0 truncate text-[13px] font-medium text-ink group-hover:text-primary">
          {q.name}
          {q.quote && <span className="font-mono text-[11px] font-normal text-muted">/{q.quote}</span>}
        </span>
        <KindTag q={q} />
        {equity && <span className="hidden shrink-0 font-mono text-[11px] text-muted @[460px]:inline">{q.code}</span>}
        {q.exchange === 'okx' && <span className="hidden shrink-0 text-[11px] text-muted @[460px]:inline">OKX</span>}
      </span>
      <PriceSpark values={spark} base={equity ? q.prev_close : undefined} className="hidden h-6 w-16 @[380px]:block" />
      <span
        key={move?.at}
        className={`truncate rounded px-1 text-right font-mono text-[13px] tabular-nums ${has ? 'text-ink' : 'text-muted'} ${move ? (move.dir > 0 ? 'mk-flash-rise' : 'mk-flash-fall') : ''}`}
      >
        {fmtPrice(q, q.price)}
      </span>
      <ChangePill pct={q.change_pct} has={has} />
    </div>
  )
})

/** Compact index cell (上证 / 深成 / 创业). */
export function IndexCell({ q, move }: { q: Quote; move?: { dir: 1 | -1; at: number } }) {
  const short = q.name.replace('指数', '')
  return (
    <button type="button" onClick={() => openMarketDetail(q.ref, q)} className="min-w-0 rounded-md px-2 py-1 text-left hover:bg-surface-strong/70">
      <span className="flex items-baseline justify-between gap-1.5">
        <span className="truncate text-[11px] text-muted">{short}</span>
        <span className={`shrink-0 font-mono text-[11px] tabular-nums ${toneText(q.change_pct)}`}>{fmtPct(q.change_pct, q.price > 0)}</span>
      </span>
      <span key={move?.at} className={`block truncate rounded font-mono text-[13px] font-medium tabular-nums ${toneText(q.change_pct)} ${move ? (move.dir > 0 ? 'mk-flash-rise' : 'mk-flash-fall') : ''}`}>
        {fmtPrice(q, q.price)}
      </span>
    </button>
  )
}
