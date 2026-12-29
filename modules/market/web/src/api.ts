import { useCallback, useEffect, useRef, useState, useSyncExternalStore } from 'react'
import { api } from './runtime'
import { useLiveEvent } from './runtime'
import { startPolling } from './runtime'
import { isPageHidden, subscribePageVisibility, usePageVisible } from './runtime'

export type Board = 'cn' | 'hk' | 'us' | 'crypto'
export type Exchange = 'cn' | 'hk' | 'us' | 'bn' | 'okx'
export type Kind = 'stock' | 'index' | 'spot' | 'perp'
export type CNStatus = 'pre' | 'auction' | 'open' | 'lunch' | 'post' | 'closed' | 'holiday'
export type AdjustMode = 'qfq' | 'hfq' | 'none'

export const ALL_BOARDS: readonly Board[] = ['cn', 'hk', 'us', 'crypto']
export const BOARD_LABEL: Record<Board, string> = { cn: 'A 股', hk: '港股', us: '美股', crypto: '加密货币' }
export const BOARD_SHORT: Record<Board, string> = { cn: 'A股', hk: '港股', us: '美股', crypto: '加密' }
export const MOVER_PCT = 3

export interface Quote {
  ref: string
  exchange: Exchange
  kind: Kind
  name: string
  code: string
  quote?: string
  group?: string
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
  pb?: number
  div_yield?: number
  high_52w?: number
  low_52w?: number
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
  stale?: boolean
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
  days?: string[]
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
  adjust?: AdjustMode
  bars: Candle[]
  source: string
  more: boolean
}

export interface SearchItem {
  ref: string
  name: string
  code: string
  kind: Kind
  exchange: Exchange
  tag?: string
}

export interface Watch {
  ref: string
  board: Board
  name: string
  group: string
  sort_order: number
  created_at: string
}

export interface TickerSettings {
  hidden: boolean
  boards: string
  speed: 'slow' | 'normal' | 'fast'
  show_on_market: boolean
  pct_only: boolean
  groups?: string[]
  movers_only?: boolean
}

export interface MarketSettings {
  up_color: 'red' | 'green'
  ticker: TickerSettings
  /** Keep the starred stocks' report / dividend dates off the 日程 calendar. */
  calendar_off?: boolean
}

export const DEFAULT_TICKER: TickerSettings = {
  hidden: false,
  boards: 'both',
  speed: 'normal',
  show_on_market: false,
  pct_only: false,
  groups: [],
  movers_only: false,
}

// ---------------------------------------------------------------- detail sections

export interface Level {
  p: number
  v: number
}
export interface Book {
  ref: string
  bids: Level[]
  asks: Level[]
  outer?: number
  inner?: number
}
export interface Trade {
  p: number
  v: number
  t: number
  buy: boolean
}
export interface NewsItem {
  title: string
  url: string
  time: string
  source?: string
  digest?: string
  tags?: string[]
}
export interface News {
  ref: string
  items: NewsItem[]
  rss: NewsItem[]
  source?: string
  error?: string
}
export interface FlowSplit {
  main: number
  huge: number
  large: number
  medium: number
  small: number
}
export interface Flow {
  ref: string
  today: FlowSplit
  day: string
  minute: { t: number; main: number }[] | null
  daily: { t: number; main: number }[] | null
  source?: string
}
export interface FinRow {
  period: string
  revenue: number
  revenue_yoy: number
  profit: number
  profit_yoy: number
  roe: number
  gross_margin: number
  eps: number
  bps: number
}
export interface Profile {
  ref: string
  full_name: string
  industry: string
  market: string
  listed: string
  founded: string
  chairman?: string
  employees?: number
  province?: string
  website?: string
  intro: string
  business?: string
  fin: FinRow[] | null
  source?: string
}
export interface BoardItem {
  code: string
  name: string
  change_pct: number
  leader?: string
  leader_pct?: number
}
export interface Boards {
  ref: string
  boards?: BoardItem[]
  top?: BoardItem[]
  bottom?: BoardItem[]
  source?: string
}
export interface Member {
  ref: string
  name: string
  code: string
  price: number
  change_pct: number
}
export interface SeriesPoint {
  t: number
  v: number
  w?: number
}
export interface Derivs {
  ref: string
  open_interest: SeriesPoint[] | null
  long_short: SeriesPoint[] | null
  taker: SeriesPoint[] | null
  funding: SeriesPoint[] | null
  source: string
  errors?: string[]
}

export type DetailSection = 'book' | 'trades' | 'news' | 'notices' | 'flow' | 'profile' | 'boards' | 'derivs' | 'events'

export interface CorpEvent {
  ref: string
  name: string
  kind: 'report' | 'record' | 'exdiv'
  date: string
  title: string
  detail?: string
}

export interface LinkedNote {
  id: string
  title: string
  excerpt?: string
  locked: boolean
  updated_at: string
}

export interface NoteSearchItem {
  id: string
  title: string
  parent_id?: string
  locked: boolean
  pinned: boolean
  tags?: string[]
  updated_at: string
}

export type AlertKind = 'price_above' | 'price_below' | 'pct_above' | 'pct_up' | 'pct_down' | 'funding'

export interface MarketAlert {
  id: string
  ref: string
  name: string
  kind: AlertKind
  value: number
  note: string
  enabled: boolean
  cooldown_min?: number
  triggered_at?: string
  triggered_price?: number
  created_at: string
}

export interface Breadth {
  up: number
  down: number
  flat: number
  limit_up: number
  limit_down: number
  buckets: Record<string, number>
}

export interface CNOverview {
  status: CNStatus
  indices: Quote[]
  amount: number
  breadth?: Breadth
  industries: BoardItem[] | null
  concepts: BoardItem[] | null
  gainers: Member[] | null
  losers: Member[] | null
  active: Member[] | null
  sources?: string[]
  errors?: string[]
}

export interface EquitySector {
  code: string
  name: string
  change_pct: number
  leader?: string
  leader_pct?: number
  members?: Member[]
}

export interface EquityOverview {
  board: Board
  status: CNStatus
  indices: Quote[]
  breadth?: Breadth
  sectors: EquitySector[] | null
  gainers: Member[] | null
  losers: Member[] | null
  active: Member[] | null
  sources?: string[]
  errors?: string[]
}

export interface CryptoOverview {
  fear_greed: SeriesPoint[] | null
  fear_greed_tag: string
  total_cap: number
  cap_change: number
  btc_dominance: number
  eth_dominance: number
  gainers: Quote[] | null
  losers: Quote[] | null
  active: Quote[] | null
  source?: string
  errors?: string[]
}

const MARKET_TIMEOUT_MS = 15_000

export const marketApi = {
  overview: <T,>(board: Board, fresh = false) =>
    api<T>(`/api/market/overview?board=${board}${fresh ? '&fresh=1' : ''}`, { timeoutMs: 25_000 }),
  notes: (ref: string) => api<{ notes: LinkedNote[] }>(`/api/market/notes?ref=${encodeURIComponent(ref)}`),
  searchNotes: (q: string) => api<{ notes: NoteSearchItem[] }>(`/api/market/notes/search?q=${encodeURIComponent(q)}`),
  newNote: (b: {
    ref: string
    note_id?: string
    append_note_id?: string
    title?: string
    markdown?: string
    name?: string
    code?: string
    period?: string
    price?: string
    pct?: number
  }) => api<{ note_id: string }>('/api/market/notes', { method: 'POST', body: JSON.stringify(b) }),
  unlinkNote: (ref: string, noteId: string) => api<{ ok: boolean }>(`/api/market/notes?ref=${encodeURIComponent(ref)}&note_id=${encodeURIComponent(noteId)}`, { method: 'DELETE' }),
  noteCounts: () => api<{ counts: Record<string, number> }>('/api/market/note-counts'),
  alerts: (ref?: string) => api<{ alerts: MarketAlert[] }>(`/api/market/alerts${ref ? `?ref=${encodeURIComponent(ref)}` : ''}`),
  createAlert: (a: { ref: string; name?: string; kind: AlertKind; value: number; note?: string; cooldown_min?: number }) =>
    api<MarketAlert>('/api/market/alerts', { method: 'POST', body: JSON.stringify(a) }),
  updateAlert: (id: string, a: { kind: AlertKind; value: number; note: string; enabled: boolean; cooldown_min?: number }) =>
    api<MarketAlert>(`/api/market/alerts/${id}`, { method: 'PUT', body: JSON.stringify(a) }),
  deleteAlert: (id: string) => api<{ ok: boolean }>(`/api/market/alerts/${id}`, { method: 'DELETE' }),
  detail: <T,>(section: DetailSection, ref: string, page = 1) => api<T>(`/api/market/detail/${section}?ref=${encodeURIComponent(ref)}${page > 1 ? `&page=${page}` : ''}`),
  members: (code: string) => api<{ code: string; items: Member[] }>(`/api/market/detail/members?code=${encodeURIComponent(code)}`),
  board: (board: Board, opts?: { fresh?: boolean; signal?: AbortSignal }) =>
    api<BoardQuotes>(`/api/market/quotes?board=${board}${opts?.fresh ? '&fresh=1' : ''}`, { timeoutMs: MARKET_TIMEOUT_MS, signal: opts?.signal }),
  quotes: (refs: string[], fresh = false) =>
    api<{ items: Quote[]; errors?: string[]; stale?: boolean }>(
      `/api/market/quotes?refs=${encodeURIComponent(refs.join(','))}${fresh ? '&fresh=1' : ''}`,
      { timeoutMs: MARKET_TIMEOUT_MS },
    ),
  sparks: (refs: string[], fresh = false) =>
    api<{ series: Record<string, number[]> }>(
      `/api/market/sparks?refs=${encodeURIComponent(refs.join(','))}${fresh ? '&fresh=1' : ''}`,
      { timeoutMs: 20_000 },
    ),
  search: (board: Board | 'all', q: string) => api<{ items: SearchItem[] }>(`/api/market/search?board=${board}&q=${encodeURIComponent(q)}`),
  intraday: (ref: string, opts?: boolean | { fresh?: boolean; days?: 1 | 5 }) => {
    const fresh = typeof opts === 'boolean' ? opts : !!opts?.fresh
    const days = typeof opts === 'object' && opts?.days === 5 ? 5 : 1
    return api<Intraday>(
      `/api/market/intraday?ref=${encodeURIComponent(ref)}${days === 5 ? '&days=5' : ''}${fresh ? '&fresh=1' : ''}`,
      { timeoutMs: MARKET_TIMEOUT_MS },
    )
  },
  kline: (ref: string, period: string, before?: number, opts?: { adjust?: AdjustMode; fresh?: boolean }) =>
    api<KlineResult>(
      `/api/market/kline?ref=${encodeURIComponent(ref)}&period=${period}${before ? `&before=${before}` : ''}${opts?.adjust ? `&adjust=${opts.adjust}` : ''}${opts?.fresh ? '&fresh=1' : ''}`,
    ),
  watchlist: (board?: Board) => api<{ items: Watch[] }>(`/api/market/watchlist${board ? `?board=${board}` : ''}`),
  star: (ref: string, name: string, group?: string) => api<Watch>('/api/market/watchlist', { method: 'POST', body: JSON.stringify({ ref, name, group }) }),
  unstar: (ref: string) => api<{ ok: boolean }>(`/api/market/watchlist?ref=${encodeURIComponent(ref)}`, { method: 'DELETE' }),
  reorder: (board: Board, refs: string[]) => api<{ ok: boolean }>('/api/market/watchlist/order', { method: 'PUT', body: JSON.stringify({ board, refs }) }),
  setGroup: (ref: string, group: string) => api<{ ok: boolean }>('/api/market/watchlist/group', { method: 'PUT', body: JSON.stringify({ ref, group }) }),
  renameGroup: (board: Board, from: string, to: string) => api<{ ok: boolean }>('/api/market/watchlist/groups/rename', { method: 'PUT', body: JSON.stringify({ board, from, to }) }),
  settings: () => api<MarketSettings>('/api/market/settings'),
  saveSettings: (s: MarketSettings) => api<MarketSettings>('/api/market/settings', { method: 'PUT', body: JSON.stringify(s) }),
}

export const boardOf = (ref: string): Board => {
  if (ref.startsWith('cn:')) return 'cn'
  if (ref.startsWith('hk:')) return 'hk'
  if (ref.startsWith('us:')) return 'us'
  return 'crypto'
}

export const isEquityRef = (ref: string) => ref.startsWith('cn:') || ref.startsWith('hk:') || ref.startsWith('us:')
export const isEquityBoard = (b: Board) => b !== 'crypto'

/** Distinct non-empty watchlist groups in first-seen order. */
export function collectGroups(items: { group?: string }[]): string[] {
  const out: string[] = []
  const seen = new Set<string>()
  for (const it of items) {
    const g = it.group?.trim()
    if (g && !seen.has(g)) {
      seen.add(g)
      out.push(g)
    }
  }
  return out
}

/** Parses TickerSettings.boards ("both" / "all" / "cn,us" / single board) into enabled boards. */
export function tickerBoardsSet(raw: string): Set<Board> {
  if (!raw || raw === 'both' || raw === 'all') return new Set<Board>(ALL_BOARDS)
  const out = new Set<Board>()
  for (const p of raw.split(',')) {
    const b = p.trim() as Board
    if (ALL_BOARDS.includes(b)) out.add(b)
  }
  return out.size ? out : new Set<Board>(ALL_BOARDS)
}

export function encodeTickerBoards(set: Set<Board>): string {
  const list = ALL_BOARDS.filter((b) => set.has(b))
  if (list.length === 0 || list.length === ALL_BOARDS.length) return 'both'
  return list.join(',')
}

// ---------------------------------------------------------------- labels & formatting

export const STATUS_LABEL: Record<CNStatus, string> = {
  pre: '盘前',
  auction: '集合竞价',
  open: '交易中',
  lunch: '午间休市',
  post: '盘后',
  closed: '已收盘',
  holiday: '休市',
}

export const isLive = (s?: CNStatus) => s === 'open' || s === 'auction'
export const isExtendedLive = (board: Board, s?: CNStatus) => isLive(s) || (board === 'us' && (s === 'pre' || s === 'post'))

export const EXCHANGE_LABEL: Record<string, string> = { cn: 'A 股', hk: '港股', us: '美股', bn: '币安', okx: 'OKX' }
export const SOURCE_LABEL: Record<string, string> = {
  tencent: '腾讯',
  sina: '新浪',
  cninfo: '巨潮资讯',
  eastmoney: '东方财富',
  binance: '币安',
  okx: 'OKX',
}

/** Short market tag shown next to a code: 沪 / 深 / 北 / 港 / 美 / 指数 / 永续. */
export function kindTag(q: { ref: string; kind: Kind }): string {
  if (q.kind === 'perp') return '永续'
  if (q.kind === 'index') return '指数'
  if (q.kind === 'spot') return '现货'
  if (q.ref.startsWith('hk:')) return '港'
  if (q.ref.startsWith('us:')) return '美'
  const m = q.ref.slice(3, 5)
  return m === 'sh' ? '沪' : m === 'sz' ? '深' : m === 'bj' ? '北' : ''
}

/** Display code: 600519 / 00700 / AAPL / BTC/USDT. */
export function displayCode(q: { ref: string; code: string; quote?: string; name?: string }): string {
  if (isEquityRef(q.ref)) return q.code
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
  if (q.ref.startsWith('hk:')) {
    return price > 0 && price < 1 ? 3 : 2
  }
  if (q.ref.startsWith('us:')) {
    return price > 0 && price < 1 ? 4 : 2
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

let settings: MarketSettings = {
  up_color: (localStorage.getItem('dashbord_market_up') as 'red' | 'green') || 'red',
  ticker: readTickerCache(),
}

function readTickerCache(): TickerSettings {
  try {
    return { ...DEFAULT_TICKER, ...JSON.parse(localStorage.getItem('dashbord_market_ticker') || '{}') }
  } catch {
    return DEFAULT_TICKER
  }
}
const listeners = new Set<() => void>()
let loaded = false

function applySettings(s: MarketSettings) {
  settings = { ...s, ticker: { ...DEFAULT_TICKER, ...s.ticker } }
  document.documentElement.dataset.marketUp = s.up_color
  try {
    localStorage.setItem('dashbord_market_up', s.up_color)
    localStorage.setItem('dashbord_market_ticker', JSON.stringify(settings.ticker))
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
export function openMarketDetail(ref: string, seed?: Partial<Quote>, infoTab?: string) {
  window.dispatchEvent(new CustomEvent(DETAIL_EVENT, { detail: { ref, seed, infoTab } }))
}

export function useMarketDetailRequests(fn: (ref: string, seed?: Partial<Quote>, infoTab?: string) => void) {
  const ref = useRef(fn)
  ref.current = fn
  useEffect(() => {
    const on = (e: Event) => {
      const d = (e as CustomEvent).detail
      ref.current(d.ref, d.seed, d.infoTab)
    }
    window.addEventListener(DETAIL_EVENT, on)
    return () => window.removeEventListener(DETAIL_EVENT, on)
  }, [])
}

// ---------------------------------------------------------------- polling hooks

/** Which way each price moved on the latest refresh (for the flash). */
export type Moves = Record<string, { dir: 1 | -1; at: number }>

interface BoardState {
  data: BoardQuotes | null
  error: string
  loading: boolean
  moves: Moves
}

const localDay = (ms: number) => {
  const d = new Date(ms)
  return `${d.getFullYear()}-${d.getMonth()}-${d.getDate()}`
}

/**
 * One poller per board shared by every subscriber (home cards, ticker bar, 行情 page): it runs
 * while anyone is subscribed and the tab is visible, every 3 s while prices move (A 股 in
 * session, crypto always), every 5 s while recovering from stale/error responses, once a minute otherwise.
 */
class BoardStore {
  state: BoardState = { data: null, error: '', loading: false, moves: {} }
  private listeners = new Set<() => void>()
  private subs = 0
  private prev = new Map<string, number>()
  private seq = 0
  private timer: ReturnType<typeof setTimeout> | null = null
  private debounce: ReturnType<typeof setTimeout> | null = null
  private abort: AbortController | null = null
  private lastLoad = 0
  private lastDay = ''

  constructor(private board: Board) {
    subscribePageVisibility(() => {
      if (isPageHidden()) this.schedule()
      else this.wake()
    })
    if (typeof window !== 'undefined') {
      window.addEventListener('online', () => this.wake())
      window.addEventListener('focus', () => {
        if (!this.subs || isPageHidden()) return
        const now = Date.now()
        if (!this.lastLoad || now - this.lastLoad >= 5000 || localDay(now) !== this.lastDay) {
          this.wake()
        }
      })
    }
  }

  private set(p: Partial<BoardState>) {
    this.state = { ...this.state, ...p }
    this.listeners.forEach((l) => l())
  }

  subscribe = (cb: () => void) => {
    this.listeners.add(cb)
    return () => this.listeners.delete(cb)
  }

  get = () => this.state

  private get interval() {
    if (this.board === 'crypto' || isLive(this.state.data?.status)) return 3000
    if (this.board === 'us' && (this.state.data?.status === 'pre' || this.state.data?.status === 'post')) return 10000
    if (this.state.data?.stale || this.state.error || this.state.data?.errors?.length) return 5000
    return 60000
  }

  /** (Re)arms the poll: `delay` ms from now, or the regular interval if omitted. */
  private schedule(delay?: number) {
    if (this.timer) clearTimeout(this.timer)
    this.timer = null
    if (!this.subs || isPageHidden()) return
    const wait = delay ?? Math.max(0, this.lastLoad + this.interval - Date.now())
    this.timer = setTimeout(() => this.load(), wait)
  }

  /** Triggers an immediate refresh on wake-up, reconnect, or day rollover, cancelling any stuck request. */
  private wake() {
    if (!this.subs || isPageHidden()) return
    this.schedule(0)
  }

  acquire() {
    this.subs++
    const now = Date.now()
    const dayChanged = !!this.lastDay && localDay(now) !== this.lastDay
    if (this.subs === 1) this.schedule(dayChanged ? 0 : undefined)
    else if ((!this.state.data && !this.state.loading) || dayChanged || (this.lastLoad > 0 && now - this.lastLoad >= 10000)) {
      this.schedule(0)
    }
  }

  release() {
    this.subs = Math.max(0, this.subs - 1)
    if (!this.subs) {
      this.abort?.abort()
      this.abort = null
      this.schedule()
    }
  }

  /** Coalesces bursts of watchlist events into one refresh. */
  invalidate() {
    if (this.debounce) clearTimeout(this.debounce)
    this.debounce = setTimeout(() => {
      this.load()
      reloadMarketSettings()
    }, 200)
  }

  load = async (fresh = false) => {
    this.abort?.abort()
    const ctl = new AbortController()
    this.abort = ctl
    const my = ++this.seq
    const started = Date.now()
    this.lastLoad = started
    this.lastDay = localDay(started)
    this.set({ loading: true })
    try {
      const d = await marketApi.board(this.board, { fresh, signal: ctl.signal })
      if (my !== this.seq) return
      const now = Date.now()
      const next: Moves = {}
      for (const q of [...d.items, ...(d.indices || [])]) {
        const p = this.prev.get(q.ref)
        if (p !== undefined && q.price && p !== q.price) next[q.ref] = { dir: q.price > p ? 1 : -1, at: now }
        if (q.price) this.prev.set(q.ref, q.price)
      }
      this.set({
        data: d,
        moves: Object.keys(next).length ? { ...this.state.moves, ...next } : this.state.moves,
        error: d.items.every((q) => !q.price) && d.errors?.length ? d.errors.join('；') : '',
      })
    } catch (e: any) {
      if (my === this.seq && !ctl.signal.aborted) this.set({ error: e?.message || '请求失败' })
    } finally {
      if (my === this.seq) {
        if (this.abort === ctl) this.abort = null
        this.set({ loading: false })
        this.schedule()
      }
    }
  }

  reload = () => this.load(true)
}

const stores: Partial<Record<Board, BoardStore>> = {}
const storeOf = (b: Board) => (stores[b] ??= new BoardStore(b))

/** Live quotes of a board's watchlist (or defaults); polled while `active` and the tab is visible. */
export function useBoardQuotes(board: Board, active: boolean) {
  const store = storeOf(board)
  const st = useSyncExternalStore(store.subscribe, store.get)
  useEffect(() => {
    if (!active) return
    store.acquire()
    return () => store.release()
  }, [store, active])
  useLiveEvent((m) => {
    if (m.type !== 'market.changed' || !active) return
    store.invalidate()
  })
  return { data: st.data, error: st.error, loading: st.loading, moves: st.moves, reload: store.reload }
}

/** Small price series for the visible rows, refreshed every minute and whenever `refreshKey` or `freshTick` changes. */
export function useSparks(refs: string[], active: boolean, refreshKey?: string, freshTick = 0): Record<string, number[]> {
  const [series, setSeries] = useState<Record<string, number[]>>({})
  const key = refs.join(',')
  const visible = usePageVisible()
  const prevFreshTick = useRef(freshTick)
  useEffect(() => {
    if (!active || !visible || !key) return
    let alive = true
    const forceFirst = freshTick > 0 && prevFreshTick.current !== freshTick
    prevFreshTick.current = freshTick
    let first = true
    const requested = key.split(',')
    const load = () => {
      const fresh = first && forceFirst
      first = false
      return marketApi.sparks(requested, fresh).then(
        (r) => {
          if (!alive) return
          setSeries((s) => {
            const next = { ...s }
            for (const ref of requested) {
              if (r.series[ref]?.length) next[ref] = r.series[ref]
              else delete next[ref]
            }
            return next
          })
        },
        () => {},
      )
    }
    const stop = startPolling(load, 60000)
    return () => {
      alive = false
      stop()
    }
  }, [key, active, visible, refreshKey, freshTick])
  return series
}

// Shared watchlist store: avoids firing 4–5 duplicate /api/market/watchlist requests when multiple
// Home MarketWidgets + MarketModule + TickerBar mount at once.
let starredItems: Watch[] | null = null
let starredSet = new Set<string>()
let starredInflight: Promise<void> | null = null
const starredListeners = new Set<() => void>()
let starredSnapshot: { items: Watch[] | null; starred: Set<string> } = { items: starredItems, starred: starredSet }

function emitStarred() {
  starredSnapshot = { items: starredItems, starred: starredSet }
  starredListeners.forEach((cb) => cb())
}

function reloadStarred(force = false) {
  if (starredInflight && !force) return starredInflight
  const p = marketApi
    .watchlist()
    .then(
      (r) => {
        starredItems = r.items
        starredSet = new Set((r.items || []).map((w) => w.ref))
        emitStarred()
      },
      () => {},
    )
    .finally(() => {
      if (starredInflight === p) starredInflight = null
    })
  starredInflight = p
  return p
}

/** Starred refs of every board (for ☆ toggles), shared and kept in sync over the live stream. */
export function useStarred() {
  const snap = useSyncExternalStore(
    (cb) => {
      starredListeners.add(cb)
      return () => starredListeners.delete(cb)
    },
    () => starredSnapshot,
  )
  useEffect(() => {
    if (starredItems === null) void reloadStarred(false)
  }, [])
  useLiveEvent((m) => {
    if (m.type === 'market.changed' || m.type === 'reset') void reloadStarred(true)
  })
  const reload = useCallback(() => {
    void reloadStarred(true)
  }, [])
  return { items: snap.items, starred: snap.starred, reload }
}

// Shared note-counts store: avoids duplicate /api/market/note-counts requests across Market views.
let noteCountsData: Record<string, number> = {}
let noteCountsLoaded = false
let noteCountsInflight: Promise<void> | null = null
const noteCountsListeners = new Set<() => void>()

function reloadNoteCounts(force = false) {
  if (noteCountsInflight) return noteCountsInflight
  if (noteCountsLoaded && !force) return Promise.resolve()
  const p = marketApi
    .noteCounts()
    .then(
      (r) => {
        noteCountsData = r.counts || {}
        noteCountsLoaded = true
        noteCountsListeners.forEach((cb) => cb())
      },
      () => {},
    )
    .finally(() => {
      if (noteCountsInflight === p) noteCountsInflight = null
    })
  noteCountsInflight = p
  return p
}

/** Linked note counts per ref (for watchlist badges), shared and kept in sync over the live stream. */
export function useNoteCounts() {
  const counts = useSyncExternalStore(
    (cb) => {
      noteCountsListeners.add(cb)
      return () => noteCountsListeners.delete(cb)
    },
    () => noteCountsData,
  )
  useEffect(() => {
    if (!noteCountsLoaded) void reloadNoteCounts(false)
  }, [])
  useLiveEvent((m) => {
    if (m.type === 'market.changed' || m.type === 'notes.changed' || m.type === 'reset') void reloadNoteCounts(true)
  })
  return counts
}

export const ALERT_LABEL: Record<AlertKind, string> = {
  price_above: '价格高于',
  price_below: '价格低于',
  pct_above: '涨跌幅超过 ±',
  pct_up: '涨幅达到 +',
  pct_down: '跌幅达到 −',
  funding: '资金费率超过 ±',
}

/** One-line description of an alert: 价格高于 100,000. */
export function alertText(a: Pick<MarketAlert, 'kind' | 'value'>): string {
  const v = a.value.toLocaleString('en-US', { maximumFractionDigits: 8 })
  return a.kind === 'pct_above' || a.kind === 'pct_up' || a.kind === 'pct_down' || a.kind === 'funding'
    ? `${ALERT_LABEL[a.kind]}${v}%`
    : `${ALERT_LABEL[a.kind]} ${v}`
}

export function cooldownLabel(min?: number): string {
  if (!min || min <= 0) return '一次性'
  if (min < 60) return `每 ${min} 分钟`
  if (min === 60) return '每小时'
  if (min === 1440) return '每天'
  if (min % 1440 === 0) return `每 ${min / 1440} 天`
  if (min % 60 === 0) return `每 ${min / 60} 小时`
  return `每 ${min} 分钟`
}

/** Alerts of the whole panel, shared and kept in sync over the live stream. */
export function useAlerts(ref?: string) {
  const [items, setItems] = useState<MarketAlert[] | null>(null)
  const load = useCallback(() => {
    marketApi.alerts(ref).then((r) => setItems(r.alerts), () => {})
  }, [ref])
  useEffect(load, [load])
  useLiveEvent((m) => {
    if (m.type === 'market.changed' || m.type === 'market.alert') load()
  })
  return { items, reload: load }
}

// ---------------------------------------------------------------- fired alerts (ticker highlight)

const ALERT_FLASH_MS = 30000
let flashed: Record<string, number> = {}
const flashListeners = new Set<() => void>()

/** Marks an instrument whose alert just fired (highlighted in the ticker for 30 s). */
export function flashAlert(ref: string) {
  flashed = { ...flashed, [ref]: Date.now() }
  flashListeners.forEach((l) => l())
  setTimeout(() => {
    const { [ref]: _, ...rest } = flashed
    flashed = rest
    flashListeners.forEach((l) => l())
  }, ALERT_FLASH_MS)
}

export function useAlertFlash(): Record<string, number> {
  return useSyncExternalStore(
    (cb) => {
      flashListeners.add(cb)
      return () => flashListeners.delete(cb)
    },
    () => flashed,
  )
}
