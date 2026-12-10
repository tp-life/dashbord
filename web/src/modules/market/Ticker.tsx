import { memo, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { CandlestickChart, ChevronUp, Pause, Play, Settings2, X } from 'lucide-react'
import { RowMenu, type MenuEntry } from '../../ui/kit'
import { useShell } from '../../shell/context'
import { usePageVisible } from '../../shell/visibility'
import {
  ALL_BOARDS,
  BOARD_LABEL,
  BOARD_SHORT,
  collectGroups,
  encodeTickerBoards,
  fmtPct,
  fmtPrice,
  isLive,
  MOVER_PCT,
  openMarketDetail,
  STATUS_LABEL,
  tickerBoardsSet,
  toneText,
  useAlertFlash,
  useBoardQuotes,
  useMarketSettings,
  useStarred,
  type Board,
  type BoardQuotes,
  type Moves,
  type Quote,
  type TickerSettings,
} from './api'

const SPEED: Record<TickerSettings['speed'], number> = { slow: 24, normal: 40, fast: 64 } // px / s
const COLLAPSE_KEY = 'dashbord_market_ticker_collapsed'

const INDEX_SHORT: Record<string, string> = {
  上证指数: '上证',
  深证成指: '深成',
  创业板指: '创业',
  科创50: '科创50',
  北证50: '北证50',
  沪深300: '沪深300',
  恒生指数: '恒指',
  恒生科技指数: '恒科',
  国企指数: '国企',
  纳斯达克: '纳指',
  道琼斯: '道指',
  标普500: '标普',
}

function shortName(q: Quote): string {
  if (q.kind === 'index') return INDEX_SHORT[q.name] || q.name.replace(/指数$/, '')
  return q.name || q.code
}

/** What a board contributes to the bar: the watchlist (filtered by groups/movers), or the first few defaults when nothing is starred. */
function boardItems(d: BoardQuotes | null, explicit: boolean, groups: Set<string>, moversOnly: boolean): Quote[] {
  if (!d) return []
  let items = d.items.filter((q) => q.price)
  if (!d.starred) {
    // Only show default lists for CN / Crypto (or when HK/US is explicitly chosen), and never when filtering by watchlist groups.
    if (groups.size > 0) return []
    if (!explicit && (d.board === 'hk' || d.board === 'us')) return []
    items = items.slice(0, d.board === 'cn' ? 3 : 2)
  } else if (groups.size > 0) {
    items = items.filter((q) => !!q.group && groups.has(q.group))
  }
  if (moversOnly) {
    items = items.filter((q) => Math.abs(q.change_pct) >= MOVER_PCT)
  }
  return items
}

/**
 * Site-wide bottom bar: the starred quotes scroll by on every page. Hover pauses,
 * the wheel nudges, a click opens the detail drawer.
 */
export function TickerBar() {
  const { module, notify } = useShell()
  const [settings, saveSettings] = useMarketSettings()
  const t = settings.ticker
  const [collapsed, setCollapsed] = useState(() => localStorage.getItem(COLLAPSE_KEY) === '1')
  const [paused, setPaused] = useState(false)
  const pageVisible = usePageVisible()

  const shown = !t.hidden && (t.show_on_market || module !== 'market')
  const active = shown && !collapsed && pageVisible
  const enabledBoards = useMemo(() => tickerBoardsSet(t.boards), [t.boards])
  const explicitBoards = t.boards !== 'both' && t.boards !== 'all' && t.boards !== ''
  const { items: watchAll } = useStarred()
  const hasHKStar = useMemo(() => (watchAll || []).some((w) => w.board === 'hk'), [watchAll])
  const hasUSStar = useMemo(() => (watchAll || []).some((w) => w.board === 'us'), [watchAll])
  const allGroups = useMemo(() => collectGroups(watchAll || []), [watchAll])

  const wantCN = active && enabledBoards.has('cn')
  const wantHK = active && enabledBoards.has('hk') && (explicitBoards || hasHKStar)
  const wantUS = active && enabledBoards.has('us') && (explicitBoards || hasUSStar)
  const wantCrypto = active && enabledBoards.has('crypto')

  const cn = useBoardQuotes('cn', wantCN)
  const hk = useBoardQuotes('hk', wantHK)
  const us = useBoardQuotes('us', wantUS)
  const crypto = useBoardQuotes('crypto', wantCrypto)

  const setCollapse = (v: boolean) => {
    setCollapsed(v)
    try {
      localStorage.setItem(COLLAPSE_KEY, v ? '1' : '0')
    } catch {
      // ignore
    }
  }
  const save = (patch: Partial<TickerSettings>) =>
    saveSettings({ ...settings, ticker: { ...t, ...patch } }).catch((e) => notify('保存失败：' + e.message, true))

  // Corner overlays (terminal dock, toasts) sit above the bar or the collapsed pill.
  const reserve = !shown ? 0 : collapsed ? 40 : 28
  useEffect(() => {
    document.documentElement.style.setProperty('--ticker-h', `${reserve}px`)
    return () => {
      document.documentElement.style.setProperty('--ticker-h', '0px')
    }
  }, [reserve])

  if (!shown) return null
  if (collapsed) {
    return (
      <button
        type="button"
        onClick={() => setCollapse(false)}
        title="展开底部行情"
        className="fixed bottom-3 right-4 z-[40] inline-flex h-7 items-center gap-1.5 rounded-full border border-hairline bg-surface px-3 text-[12px] text-body shadow-md hover:text-ink"
      >
        <CandlestickChart className="h-3.5 w-3.5" strokeWidth={1.8} />
        行情
        <ChevronUp className="h-3.5 w-3.5 text-muted" />
      </button>
    )
  }

  const groupSet = new Set((t.groups || []).filter((g) => allGroups.includes(g)))
  const moversOnly = !!t.movers_only
  const cnItems = wantCN ? boardItems(cn.data, explicitBoards, groupSet, moversOnly) : []
  const hkItems = wantHK ? boardItems(hk.data, explicitBoards, groupSet, moversOnly) : []
  const usItems = wantUS ? boardItems(us.data, explicitBoards, groupSet, moversOnly) : []
  const cryptoItems = wantCrypto ? boardItems(crypto.data, explicitBoards, groupSet, moversOnly) : []
  const all = [...cnItems, ...hkItems, ...usItems, ...cryptoItems]
  const anyLoaded = (wantCN && !!cn.data) || (wantHK && !!hk.data) || (wantUS && !!us.data) || (wantCrypto && !!crypto.data)
  const up = all.filter((q) => q.change_pct > 0).length
  const down = all.filter((q) => q.change_pct < 0).length
  const status = cn.data?.status
  const live = isLive(status)

  const toggleBoard = (b: Board) => {
    const next = new Set(enabledBoards)
    if (next.has(b)) {
      if (next.size === 1) return
      next.delete(b)
    } else {
      next.add(b)
    }
    save({ boards: encodeTickerBoards(next) })
  }

  const toggleGroup = (g: string) => {
    const next = new Set(groupSet)
    if (next.has(g)) next.delete(g)
    else next.add(g)
    save({ groups: Array.from(next) })
  }

  const menu: MenuEntry[] = [
    ...ALL_BOARDS.map((b) => ({
      label: BOARD_LABEL[b],
      checked: enabledBoards.has(b),
      onClick: () => toggleBoard(b),
    })),
    ...(allGroups.length > 0
      ? [
          { label: '全部分组', separator: true, checked: groupSet.size === 0, onClick: () => save({ groups: [] }) },
          ...allGroups.map((g) => ({ label: `分组：${g}`, checked: groupSet.has(g), onClick: () => toggleGroup(g) })),
        ]
      : []),
    { label: '慢速滚动', separator: true, checked: t.speed === 'slow', onClick: () => save({ speed: 'slow' }) },
    { label: '中速滚动', checked: t.speed === 'normal', onClick: () => save({ speed: 'normal' }) },
    { label: '快速滚动', checked: t.speed === 'fast', onClick: () => save({ speed: 'fast' }) },
    { label: '只看涨跌幅', separator: true, checked: t.pct_only, onClick: () => save({ pct_only: !t.pct_only }) },
    { label: `仅看异动（±${MOVER_PCT}%）`, checked: moversOnly, onClick: () => save({ movers_only: !moversOnly }) },
    { label: '在行情页也显示', checked: t.show_on_market, onClick: () => save({ show_on_market: !t.show_on_market }) },
    { label: '关闭底部行情', separator: true, danger: true, onClick: () => save({ hidden: true }) },
  ]

  const emptyMsg = !anyLoaded
    ? cn.error || hk.error || us.error || crypto.error || '正在获取行情…'
    : moversOnly
      ? `暂无涨跌幅超过 ±${MOVER_PCT}% 的标的`
      : groupSet.size > 0
        ? '所选分组暂无行情'
        : '暂无行情'

  return (
    <div className="flex h-7 shrink-0 items-stretch border-t border-hairline bg-surface-sunken text-[12px]">
      <div className="flex shrink-0 items-center gap-2 border-r border-hairline-soft pl-3 pr-2.5">
        <CandlestickChart className="h-3.5 w-3.5 text-muted" strokeWidth={1.8} />
        {status && wantCN && (
          <span className="inline-flex items-center gap-1 text-muted" title={`A 股${STATUS_LABEL[status]}`}>
            <span className={`h-1.5 w-1.5 rounded-full ${live ? 'animate-pulse bg-tone-ok-bright' : 'bg-tone-muted'}`} />
            <span className="max-sm:hidden">{STATUS_LABEL[status]}</span>
          </span>
        )}
        {moversOnly && (
          <span className="rounded bg-tone-warn-soft px-1 text-[10px] leading-[15px] text-tone-warn" title={`仅显示涨跌幅超过 ±${MOVER_PCT}% 的标的`}>
            异动
          </span>
        )}
        {all.length > 0 && (
          <span className="font-mono tabular-nums" title={`上涨 ${up} · 下跌 ${down}`}>
            <span className="text-rise">↑{up}</span> <span className="text-fall">↓{down}</span>
          </span>
        )}
      </div>
      <Marquee speed={SPEED[t.speed]} paused={paused || !pageVisible}>
        {cnItems.length > 0 && <Segment label={BOARD_SHORT.cn} items={cnItems} moves={cn.moves} pctOnly={t.pct_only} />}
        {hkItems.length > 0 && <Segment label={BOARD_SHORT.hk} items={hkItems} moves={hk.moves} pctOnly={t.pct_only} />}
        {usItems.length > 0 && <Segment label={BOARD_SHORT.us} items={usItems} moves={us.moves} pctOnly={t.pct_only} />}
        {cryptoItems.length > 0 && <Segment label={BOARD_SHORT.crypto} items={cryptoItems} moves={crypto.moves} pctOnly={t.pct_only} />}
        {all.length === 0 && <span className="px-3 text-muted">{emptyMsg}</span>}
      </Marquee>
      <div className="flex shrink-0 items-center gap-0.5 border-l border-hairline-soft px-1">
        <button type="button" className="ui-icon-btn h-6 w-6" title={paused ? '继续滚动' : '暂停滚动'} onClick={() => setPaused((v) => !v)}>
          {paused ? <Play className="h-3 w-3" /> : <Pause className="h-3 w-3" />}
        </button>
        <RowMenu items={menu} label="底部行情设置" size="sm" icon={Settings2} />
        <button type="button" className="ui-icon-btn h-6 w-6" title="收起" onClick={() => setCollapse(true)}>
          <X className="h-3 w-3" />
        </button>
      </div>
    </div>
  )
}

const Segment = memo(function Segment({ label, items, moves, pctOnly }: { label: string; items: Quote[]; moves: Moves; pctOnly: boolean }) {
  const alerted = useAlertFlash()
  return (
    <span className="inline-flex items-center">
      <span className="mx-2 rounded bg-surface-strong px-1.5 text-[10.5px] leading-[16px] text-muted">{label}</span>
      {items.map((q) => (
        <TickItem key={q.ref} q={q} move={moves[q.ref]} pctOnly={pctOnly} alerted={!!alerted[q.ref]} />
      ))}
    </span>
  )
})

function TickItem({ q, move, pctOnly, alerted }: { q: Quote; move?: Moves[string]; pctOnly: boolean; alerted: boolean }) {
  const flash = move && Date.now() - move.at < 1500 ? (move.dir > 0 ? 'mk-flash-rise' : 'mk-flash-fall') : ''
  return (
    <button
      type="button"
      onClick={() => openMarketDetail(q.ref, q)}
      title={`${q.name} ${fmtPrice(q, q.price)} ${fmtPct(q.change_pct)}`}
      className={`inline-flex h-7 items-center gap-1.5 rounded px-2 hover:bg-surface-strong/70 ${alerted ? 'animate-pulse bg-tone-warn-soft ring-1 ring-inset ring-tone-warn/40' : ''}`}
    >
      <span className="text-body">{shortName(q)}</span>
      {q.kind === 'perp' && <span className="rounded bg-tone-warn-soft px-0.5 text-[10px] leading-[14px] text-tone-warn">永</span>}
      {!pctOnly && (
        <span key={move?.at} className={`rounded px-0.5 font-mono tabular-nums text-ink ${flash}`}>
          {fmtPrice(q, q.price)}
        </span>
      )}
      <span className={`font-mono tabular-nums ${toneText(q.change_pct)}`}>{fmtPct(q.change_pct)}</span>
    </button>
  )
}

/**
 * Endless horizontal scroll: the content is rendered twice and shifted with a transform driven by
 * requestAnimationFrame, so price updates never restart the motion. Content narrower than the bar
 * stays still.
 */
const MARQUEE_FRAME_MS = 32 // ~30fps: smooth at 24–64 px/s and avoids 120Hz ProMotion churn

function Marquee({ speed, paused, children }: { speed: number; paused: boolean; children: React.ReactNode }) {
  const box = useRef<HTMLDivElement | null>(null)
  const track = useRef<HTMLDivElement | null>(null)
  const copy = useRef<HTMLDivElement | null>(null)
  const [overflow, setOverflow] = useState(false)
  const [hovered, setHovered] = useState(false)
  const offset = useRef(0)
  const width = useRef(0)
  const reduced = useMemo(() => window.matchMedia?.('(prefers-reduced-motion: reduce)').matches ?? false, [])

  useLayoutEffect(() => {
    const measure = () => {
      if (!box.current || !copy.current) return
      width.current = copy.current.scrollWidth
      setOverflow(width.current > box.current.clientWidth + 1)
    }
    measure()
    const ro = new ResizeObserver(measure)
    if (box.current) ro.observe(box.current)
    if (copy.current) ro.observe(copy.current)
    return () => ro.disconnect()
  }, [])

  const apply = () => {
    if (track.current) track.current.style.transform = overflow ? `translate3d(${-offset.current.toFixed(1)}px,0,0)` : ''
  }

  const animating = overflow && !paused && !reduced && !hovered

  useEffect(() => {
    if (!overflow) {
      offset.current = 0
      apply()
      return
    }
    if (!animating) return
    let raf = 0
    let last = performance.now()
    const tick = (now: number) => {
      const elapsed = now - last
      if (elapsed >= MARQUEE_FRAME_MS) {
        const dt = Math.min(100, elapsed) / 1000
        last = now
        if (width.current) {
          offset.current = (offset.current + speed * dt) % width.current
          apply()
        }
      }
      raf = requestAnimationFrame(tick)
    }
    raf = requestAnimationFrame(tick)
    return () => cancelAnimationFrame(raf)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [overflow, animating, speed])

  useEffect(() => {
    const el = box.current
    if (!el || !overflow) return
    const onWheel = (e: WheelEvent) => {
      const d = Math.abs(e.deltaX) > Math.abs(e.deltaY) ? e.deltaX : e.deltaY
      if (!d || !width.current) return
      e.preventDefault()
      offset.current = (((offset.current + d) % width.current) + width.current) % width.current
      apply()
    }
    el.addEventListener('wheel', onWheel, { passive: false })
    return () => el.removeEventListener('wheel', onWheel)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [overflow])

  return (
    <div
      ref={box}
      className="relative min-w-0 flex-1 overflow-hidden"
      onMouseEnter={() => setHovered(true)}
      onMouseLeave={() => setHovered(false)}
      style={overflow ? { maskImage: 'linear-gradient(90deg, transparent, #000 16px, #000 calc(100% - 16px), transparent)' } : undefined}
    >
      <div ref={track} className={`flex h-full w-max items-center whitespace-nowrap ${animating ? 'will-change-transform' : ''}`}>
        <div ref={copy} className="flex items-center pr-6">
          {children}
        </div>
        {overflow && (
          <div className="flex items-center pr-6" aria-hidden inert>
            {children}
          </div>
        )}
      </div>
    </div>
  )
}
