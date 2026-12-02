import { useCallback, useEffect, useRef, useState, useSyncExternalStore } from 'react'
import { api } from '../../api'
import { useLiveEvent } from '../../shell/live'

export type Board = 'cn' | 'crypto'
export type Kind = 'stock' | 'index' | 'spot' | 'perp'
export type CNStatus = 'pre' | 'auction' | 'open' | 'lunch' | 'closed' | 'holiday'

export interface Quote {
  ref: string
  exchange: 'cn' | 'bn' | 'okx'
  kind: Kind
  name: string
  code: string
  quote?: string
  price: number
  change: number
  change_pct: number
  open: number
  prev_close: number
  high: number
  low: number
  volume: number
  amount: number
  turnover?: number
  pe?: number
  market_cap?: number
  limit_up?: number
  limit_down?: number
  mark_price?: number
  funding_rate?: number
  next_funding_time?: number
  source: string
  time: string
}

export interface BoardQuotes {
  board: Board
  starred: boolean
  items: Quote[]
  indices?: Quote[]
  status?: CNStatus
  route?: 'proxyd' | 'direct'
  errors?: string[]
  fetched_at: string
}

export interface Point {
  t: number
  p: number
  avg?: number
  v: number
}

export interface Intraday {
  ref: string
  prev_close: number
  start: number
  end: number
  points: Point[]
  source: string
}

export interface Candle {
  t: number
  o: number
  h: number
  l: number
  c: number
  v: number
  a?: number
}

export interface KlineResult {
  ref: string
  period: string
  bars: Candle[]
  source: string
  more: boolean
}

export interface SearchItem {
  ref: string
  name: string
  code: string
  kind: Kind
  exchange: 'cn' | 'bn' | 'okx'
  tag?: string
}

export interface Watch {
  ref: string
  board: Board
  name: string
  sort_order: number
  created_at: string
}

export interface MarketSettings {
  up_color: 'red' | 'green'
}

export const marketApi = {
  board: (board: Board) => api<BoardQuotes>(`/api/market/quotes?board=${board}`),
  quotes: (refs: string[]) => api<{ items: Quote[]; errors?: string[] }>(`/api/market/quotes?refs=${encodeURIComponent(refs.join(','))}`),
  sparks: (refs: string[]) => api<{ series: Record<string, number[]> }>(`/api/market/sparks?refs=${encodeURIComponent(refs.join(','))}`),
  search: (board: Board, q: string) => api<{ items: SearchItem[] }>(`/api/market/search?board=${board}&q=${encodeURIComponent(q)}`),
  intraday: (ref: string) => api<Intraday>(`/api/market/intraday?ref=${encodeURIComponent(ref)}`),
  kline: (ref: string, period: string, before?: number) =>
    api<KlineResult>(`/api/market/kline?ref=${encodeURIComponent(ref)}&period=${period}${before ? `&before=${before}` : ''}`),
  watchlist: (board?: Board) => api<{ items: Watch[] }>(`/api/market/watchlist${board ? `?board=${board}` : ''}`),
  star: (ref: string, name: string) => api<Watch>('/api/market/watchlist', { method: 'POST', body: JSON.stringify({ ref, name }) }),
  unstar: (ref: string) => api<{ ok: boolean }>(`/api/market/watchlist?ref=${encodeURIComponent(ref)}`, { method: 'DELETE' }),
  reorder: (board: Board, refs: string[]) => api<{ ok: boolean }>('/api/market/watchlist/order', { method: 'PUT', body: JSON.stringify({ board, refs }) }),
  settings: () => api<MarketSettings>('/api/market/settings'),
  saveSettings: (s: MarketSettings) => api<MarketSettings>('/api/market/settings', { method: 'PUT', body: JSON.stringify(s) }),
}

export const boardOf = (ref: string): Board => (ref.startsWith('cn:') ? 'cn' : 'crypto')

// ---------------------------------------------------------------- labels & formatting

export const STATUS_LABEL: Record<CNStatus, string> = {
  pre: '盘前',
  auction: '集合竞价',
  open: '交易中',
  lunch: '午间休市',
  closed: '已收盘',
  holiday: '休市',
}

export const isLive = (s?: CNStatus) => s === 'open' || s === 'auction'

export const EXCHANGE_LABEL: Record<string, string> = { cn: 'A 股', bn: '币安', okx: 'OKX' }
export const SOURCE_LABEL: Record<string, string> = { tencent: '腾讯', eastmoney: '东方财富', binance: '币安', okx: 'OKX' }

/** Short market tag shown next to a code: 沪 / 深 / 北 / 指数 / 永续. */
export function kindTag(q: { ref: string; kind: Kind }): string {
  if (q.kind === 'perp') return '永续'
  if (q.kind === 'index') return '指数'
  if (q.kind === 'spot') return '现货'
  const m = q.ref.slice(3, 5)
  return m === 'sh' ? '沪' : m === 'sz' ? '深' : m === 'bj' ? '北' : ''
}

/** Display code: 600519 / BTC/USDT. */
export function displayCode(q: { ref: string; code: string; quote?: string; name?: string }): string {
  if (q.ref.startsWith('cn:')) return q.code
  const base = q.name || q.code
  return q.quote ? `${base}/${q.quote}` : q.code
}

/** Number of decimals for a price of this instrument. */
export function priceDigits(q: { ref: string; kind: Kind; code?: string }, price: number): number {
  if (q.ref.startsWith('cn:')) {
    // Funds (ETF / LOF: sh5xxxxx, sz15xxxx, sz16xxxx) quote in 0.001.
    const code = q.ref.slice(5)
    return q.kind === 'stock' && /^(5|1[56])/.test(code) ? 3 : 2
  }
  const a = Math.abs(price)
  if (a >= 1000) return 2
  if (a >= 1) return 4
  if (a === 0) return 2
  // Keep 4 significant digits for sub-unit prices (0.05936, 0.00001234).
  return Math.min(10, Math.max(4, 3 - Math.floor(Math.log10(a))))
}

export function fmtPrice(q: { ref: string; kind: Kind }, price: number): string {
  if (!price) return '—'
  const d = priceDigits(q, price)
  const s = price.toLocaleString('en-US', { minimumFractionDigits: Math.min(d, 2), maximumFractionDigits: d })
  return s
}

export function fmtPct(v: number, hasPrice = true): string {
  if (!hasPrice) return '—'
  const s = Math.abs(v).toFixed(2)
  return v > 0 ? `+${s}%` : v < 0 ? `−${s}%` : `${s}%`
}

export function fmtChange(q: { ref: string; kind: Kind }, v: number): string {
  const s = fmtPrice(q, Math.abs(v)).replace('—', '0')
  return v > 0 ? `+${s}` : v < 0 ? `−${s}` : s
}

/** 1.23 亿 / 4,560 万 style big numbers. */
export function fmtBig(v?: number, unit = ''): string {
  if (!v) return '—'
  const a = Math.abs(v)
  if (a >= 1e12) return `${(v / 1e12).toFixed(2)} 万亿${unit}`
  if (a >= 1e8) return `${(v / 1e8).toFixed(2)} 亿${unit}`
  if (a >= 1e4) return `${(v / 1e4).toFixed(a >= 1e6 ? 0 : 2)} 万${unit}`
  return `${v.toLocaleString('en-US', { maximumFractionDigits: 2 })}${unit}`
}

export function fmtFunding(v?: number): string {
  if (v === undefined || v === null) return '—'
  const s = (v * 100).toFixed(4)
  return v > 0 ? `+${s}%` : `${s}%`
}

/** Tailwind text class for a signed change. */
export const toneText = (v: number) => (v > 0 ? 'text-rise' : v < 0 ? 'text-fall' : 'text-muted')

// ---------------------------------------------------------------- settings (shared, applied to <html>)

let settings: MarketSettings = { up_color: (localStorage.getItem('dashbord_market_up') as 'red' | 'green') || 'red' }
const listeners = new Set<() => void>()
let loaded = false

function applySettings(s: MarketSettings) {
  settings = s
  document.documentElement.dataset.marketUp = s.up_color
  try {
    localStorage.setItem('dashbord_market_up', s.up_color)
  } catch {
    // ignore
  }
  listeners.forEach((l) => l())
}
applySettings(settings)

export function reloadMarketSettings() {
  marketApi.settings().then(applySettings, () => {})
}

/** 行情 settings shared by every component; the first user loads them from the server. */
export function useMarketSettings(): [MarketSettings, (s: MarketSettings) => Promise<void>] {
  const s = useSyncExternalStore(
    (cb) => {
      listeners.add(cb)
      return () => listeners.delete(cb)
    },
    () => settings,
  )
  useEffect(() => {
    if (!loaded) {
      loaded = true
      reloadMarketSettings()
    }
  }, [])
  const save = useCallback(async (next: MarketSettings) => {
    applySettings(next)
    applySettings(await marketApi.saveSettings(next))
  }, [])
  return [s, save]
}

// ---------------------------------------------------------------- detail drawer bus

const DETAIL_EVENT = 'dashbord:market-detail'

/** Opens the K-line / 分时 drawer for an instrument (handled by MarketDetailHost). */
export function openMarketDetail(ref: string, seed?: Partial<Quote>) {
  window.dispatchEvent(new CustomEvent(DETAIL_EVENT, { detail: { ref, seed } }))
}

export function useMarketDetailRequests(fn: (ref: string, seed?: Partial<Quote>) => void) {
  const ref = useRef(fn)
  ref.current = fn
  useEffect(() => {
    const on = (e: Event) => {
      const d = (e as CustomEvent).detail
      ref.current(d.ref, d.seed)
    }
    window.addEventListener(DETAIL_EVENT, on)
    return () => window.removeEventListener(DETAIL_EVENT, on)
  }, [])
}

// ---------------------------------------------------------------- polling hooks

function usePageVisible(): boolean {
  const [v, setV] = useState(() => !document.hidden)
  useEffect(() => {
    const on = () => setV(!document.hidden)
    document.addEventListener('visibilitychange', on)
    return () => document.removeEventListener('visibilitychange', on)
  }, [])
  return v
}

/** Which way each price moved on the latest refresh (for the flash). */
export type Moves = Record<string, { dir: 1 | -1; at: number }>

/**
 * Polls a board while `active` and the tab is visible: every 3 s while prices move (A 股 in
 * session, crypto always), once a minute otherwise. Refreshes at once on watchlist changes.
 */
export function useBoardQuotes(board: Board, active: boolean) {
  const [data, setData] = useState<BoardQuotes | null>(null)
  const [error, setError] = useState('')
  const [loading, setLoading] = useState(false)
  const [moves, setMoves] = useState<Moves>({})
  const visible = usePageVisible()
  const prev = useRef(new Map<string, number>())
  const seq = useRef(0)

  const load = useCallback(async () => {
    const my = ++seq.current
    setLoading(true)
    try {
      const d = await marketApi.board(board)
      if (my !== seq.current) return
      const now = Date.now()
      const next: Moves = {}
      for (const q of [...d.items, ...(d.indices || [])]) {
        const p = prev.current.get(q.ref)
        if (p !== undefined && q.price && p !== q.price) next[q.ref] = { dir: q.price > p ? 1 : -1, at: now }
        if (q.price) prev.current.set(q.ref, q.price)
      }
      if (Object.keys(next).length) setMoves((m) => ({ ...m, ...next }))
      setData(d)
      setError(d.items.every((q) => !q.price) && d.errors?.length ? d.errors.join('；') : '')
    } catch (e: any) {
      if (my === seq.current) setError(e?.message || '请求失败')
    } finally {
      if (my === seq.current) setLoading(false)
    }
  }, [board])

  const live = board === 'crypto' || isLive(data?.status)
  useEffect(() => {
    if (!active || !visible) return
    load()
    const t = setInterval(load, live ? 3000 : 60000)
    return () => clearInterval(t)
  }, [active, visible, live, load])

  const timer = useRef<ReturnType<typeof setTimeout> | null>(null)
  useLiveEvent((m) => {
    if (m.type !== 'market.changed') return
    if (timer.current) clearTimeout(timer.current)
    timer.current = setTimeout(() => {
      load()
      reloadMarketSettings()
    }, 200)
  })

  return { data, error, loading, moves, reload: load }
}

/** Small price series for the visible rows, refreshed every minute. */
export function useSparks(refs: string[], active: boolean): Record<string, number[]> {
  const [series, setSeries] = useState<Record<string, number[]>>({})
  const key = refs.join(',')
  const visible = usePageVisible()
  useEffect(() => {
    if (!active || !visible || !key) return
    let alive = true
    const load = () =>
      marketApi.sparks(key.split(',')).then(
        (r) => alive && setSeries((s) => ({ ...s, ...r.series })),
        () => {},
      )
    load()
    const t = setInterval(load, 60000)
    return () => {
      alive = false
      clearInterval(t)
    }
  }, [key, active, visible])
  return series
}

/** Starred refs of every board (for ☆ toggles), kept in sync over the live stream. */
export function useStarred() {
  const [items, setItems] = useState<Watch[] | null>(null)
  const load = useCallback(() => {
    marketApi.watchlist().then((r) => setItems(r.items), () => {})
  }, [])
  useEffect(load, [load])
  useLiveEvent((m) => {
    if (m.type === 'market.changed') load()
  })
  const set = new Set((items || []).map((w) => w.ref))
  return { items, starred: set, reload: load }
}
