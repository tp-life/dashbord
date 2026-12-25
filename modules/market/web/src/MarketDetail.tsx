import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import { createPortal } from 'react-dom'
import { Bell, GitCompareArrows, Loader2, Maximize2, Minimize2, NotebookPen, Search, Sparkles, X } from 'lucide-react'
import { useEscape } from './runtime'
import { Segmented } from './runtime'
import {
  IntradayChart,
  KlineChart,
  mergeLiveBar,
  type AlertPriceLine,
  type IntradayCompare,
  type KlineCompare,
  type MainOverlay,
  type SubIndicator,
} from './Charts'
import {
  boardOf,
  displayCode,
  EXCHANGE_LABEL,
  fmtBig,
  fmtChange,
  fmtFunding,
  fmtPct,
  fmtPrice,
  isEquityRef,
  marketApi,
  SOURCE_LABEL,
  toneText,
  useAlerts,
  useStarred,
  type AdjustMode,
  type Board,
  type Candle,
  type Intraday,
  type Kind,
  type Quote,
  type SearchItem,
} from './api'
import { KindTag, StarButton } from './parts'
import { AIPanel, AlertsPanel, NotesPanel } from './DetailExtras'
import { BoardsPanel, BookPanel, DerivsPanel, FlowPanel, NewsPanel, NoticesPanel, ProfilePanel, TradesPanel } from './DetailSections'
import { startPolling } from './runtime'
import { useFocusTrap } from './runtime'

type InfoTab = 'news' | 'notices' | 'flow' | 'profile' | 'boards' | 'derivs' | 'trades' | 'ai' | 'notes' | 'alerts'
const INFO_LABEL: Record<InfoTab, string> = {
  ai: 'AI 解读',
  notes: '笔记',
  alerts: '提醒',
  news: '资讯',
  notices: '公告',
  flow: '资金',
  profile: '基本面',
  boards: '板块',
  derivs: '合约数据',
  trades: '成交',
}
const INFO_TABS: Record<Kind, InfoTab[]> = {
  stock: ['news', 'notices', 'flow', 'profile', 'boards', 'ai', 'notes', 'alerts'],
  index: ['boards', 'news', 'ai', 'notes', 'alerts'],
  spot: ['news', 'trades', 'ai', 'notes', 'alerts'],
  perp: ['derivs', 'trades', 'news', 'ai', 'notes', 'alerts'],
}
const HKUS_INFO_TABS: InfoTab[] = ['news', 'ai', 'notes', 'alerts']
const INFO_KEY = 'dashbord_market_detail_info'

type Tab = 'intraday' | 'intraday5' | '1m' | '5m' | '15m' | '30m' | '60m' | '1h' | '4h' | '1d' | '1w' | '1M'

const CN_TABS: { value: Tab; label: string }[] = [
  { value: 'intraday', label: '分时' },
  { value: 'intraday5', label: '5日' },
  { value: '5m', label: '5分' },
  { value: '15m', label: '15分' },
  { value: '30m', label: '30分' },
  { value: '60m', label: '60分' },
  { value: '1d', label: '日K' },
  { value: '1w', label: '周K' },
  { value: '1M', label: '月K' },
]
const CRYPTO_TABS: { value: Tab; label: string }[] = [
  { value: 'intraday', label: '24h' },
  { value: '1m', label: '1分' },
  { value: '5m', label: '5分' },
  { value: '15m', label: '15分' },
  { value: '30m', label: '30分' },
  { value: '1h', label: '1时' },
  { value: '4h', label: '4时' },
  { value: '1d', label: '日K' },
  { value: '1w', label: '周K' },
  { value: '1M', label: '月K' },
]

const ADJUST_OPTIONS: { value: AdjustMode; label: string }[] = [
  { value: 'qfq', label: '前复权' },
  { value: 'hfq', label: '后复权' },
  { value: 'none', label: '不复权' },
]
const OVERLAY_OPTIONS: { value: MainOverlay; label: string }[] = [
  { value: 'ma', label: 'MA' },
  { value: 'ema', label: 'EMA' },
  { value: 'boll', label: 'BOLL' },
  { value: 'none', label: '关' },
]
const SUB_OPTIONS: { value: SubIndicator; label: string }[] = [
  { value: 'none', label: '成交量' },
  { value: 'macd', label: 'MACD' },
  { value: 'rsi', label: 'RSI' },
  { value: 'kdj', label: 'KDJ' },
]

const TAB_KEY = 'dashbord_market_detail_tab'
const ADJUST_KEY = 'dashbord_market_kline_adjust'
const OVERLAY_KEY = 'dashbord_market_kline_overlay'
const SUB_KEY = 'dashbord_market_kline_sub'

interface CompareTarget {
  ref: string
  name: string
  kind: Kind
}

const COMPARE_PRESETS: Record<Board, CompareTarget[]> = {
  cn: [
    { ref: 'cn:sh000300', name: '沪深300', kind: 'index' },
    { ref: 'cn:sh000001', name: '上证指数', kind: 'index' },
    { ref: 'cn:sz399006', name: '创业板指', kind: 'index' },
    { ref: 'cn:sh000688', name: '科创50', kind: 'index' },
    { ref: 'hk:HSI', name: '恒生指数', kind: 'index' },
    { ref: 'us:.INX', name: '标普500', kind: 'index' },
  ],
  hk: [
    { ref: 'hk:HSI', name: '恒生指数', kind: 'index' },
    { ref: 'hk:HSTECH', name: '恒生科技', kind: 'index' },
    { ref: 'cn:sh000300', name: '沪深300', kind: 'index' },
    { ref: 'us:.INX', name: '标普500', kind: 'index' },
  ],
  us: [
    { ref: 'us:.INX', name: '标普500', kind: 'index' },
    { ref: 'us:.IXIC', name: '纳斯达克', kind: 'index' },
    { ref: 'us:.DJI', name: '道琼斯', kind: 'index' },
    { ref: 'bn:spot:BTCUSDT', name: 'BTC', kind: 'spot' },
  ],
  crypto: [
    { ref: 'bn:spot:BTCUSDT', name: 'BTC', kind: 'spot' },
    { ref: 'bn:spot:ETHUSDT', name: 'ETH', kind: 'spot' },
    { ref: 'bn:spot:SOLUSDT', name: 'SOL', kind: 'spot' },
    { ref: 'us:.IXIC', name: '纳斯达克', kind: 'index' },
  ],
}

function refKind(ref: string): Kind {
  if (ref.startsWith('cn:')) return /^cn:(sh000|sz399|bj899)/.test(ref) ? 'index' : 'stock'
  if (ref.startsWith('hk:')) return /^hk:\d{5}$/.test(ref) ? 'stock' : 'index'
  if (ref.startsWith('us:')) return ref.startsWith('us:.') ? 'index' : 'stock'
  return ref.includes(':perp:') ? 'perp' : 'spot'
}

function Countdown({ at }: { at: number }) {
  const [now, setNow] = useState(Date.now())
  useEffect(() => {
    const t = setInterval(() => setNow(Date.now()), 1000)
    return () => clearInterval(t)
  }, [])
  const s = Math.max(0, Math.floor((at - now) / 1000))
  const p = (n: number) => String(n).padStart(2, '0')
  return <>{`${p(Math.floor(s / 3600))}:${p(Math.floor((s % 3600) / 60))}:${p(s % 60)}`}</>
}

function Stat({ label, children, className = '' }: { label: string; children: ReactNode; className?: string }) {
  return (
    <div className="min-w-0">
      <div className="text-[11px] text-muted">{label}</div>
      <div className={`truncate font-mono text-[13px] tabular-nums text-ink ${className}`}>{children}</div>
    </div>
  )
}

/** K-line / 分时 drawer for one instrument. */
export function MarketDetail({
  target,
  seed,
  initialInfo,
  onClose,
}: {
  target: string
  seed?: Partial<Quote>
  initialInfo?: string
  onClose: () => void
}) {
  const board = boardOf(target)
  const cn = board === 'cn'
  const hk = board === 'hk'
  const us = board === 'us'
  const equity = isEquityRef(target)
  const tabs = equity ? CN_TABS : CRYPTO_TABS
  const [tab, setTab] = useState<Tab>(() => {
    const saved = localStorage.getItem(`${TAB_KEY}_${equity ? 'cn' : 'crypto'}`) as Tab | null
    return saved && tabs.some((t) => t.value === saved) ? saved : equity ? 'intraday' : '1h'
  })
  const [adjust, setAdjust] = useState<AdjustMode>(() => {
    const saved = localStorage.getItem(ADJUST_KEY) as AdjustMode | null
    return saved === 'hfq' || saved === 'none' ? saved : 'qfq'
  })
  const [overlay, setOverlay] = useState<MainOverlay>(() => {
    const saved = localStorage.getItem(OVERLAY_KEY) as MainOverlay | null
    return saved === 'ema' || saved === 'boll' || saved === 'none' ? saved : 'ma'
  })
  const [subIndicator, setSubIndicator] = useState<SubIndicator>(() => {
    const saved = localStorage.getItem(SUB_KEY) as SubIndicator | null
    return saved === 'macd' || saved === 'rsi' || saved === 'kdj' ? saved : 'none'
  })
  const [expanded, setExpanded] = useState(false)
  const [q, setQ] = useState<Quote | null>(seed && seed.price !== undefined ? (seed as Quote) : null)
  const [qErr, setQErr] = useState('')
  const [intraday, setIntraday] = useState<Intraday | null>(null)
  const [bars, setBars] = useState<Candle[] | null>(null)
  const [more, setMore] = useState(false)
  const [loadingMore, setLoadingMore] = useState(false)
  const [chartErr, setChartErr] = useState('')
  const [source, setSource] = useState('')
  const [cmpTarget, setCmpTarget] = useState<CompareTarget | null>(null)
  const [cmpBars, setCmpBars] = useState<Candle[] | null>(null)
  const [cmpIntraday, setCmpIntraday] = useState<Intraday | null>(null)
  const [cmpBusy, setCmpBusy] = useState(false)
  const [cmpErr, setCmpErr] = useState('')
  const { starred } = useStarred()
  useEscape(true, onClose)
  const layerRef = useRef<HTMLDivElement | null>(null)
  useFocusTrap(layerRef, true, 'container')

  const kind = q?.kind || refKind(target)
  const meta = { ref: target, kind }
  const infoTabs = hk || us ? HKUS_INFO_TABS : INFO_TABS[kind]
  const showBook = (cn && kind === 'stock') || !equity
  const [info, setInfo] = useState<InfoTab | null>(() => {
    if (initialInfo && infoTabs.includes(initialInfo as InfoTab)) return initialInfo as InfoTab
    return localStorage.getItem(`${INFO_KEY}_${hk || us ? 'hkus' : refKind(target)}`) as InfoTab | null
  })
  const infoTab = info && infoTabs.includes(info) ? info : infoTabs[0]
  const infoRef = useRef<HTMLDivElement | null>(null)
  const { items: alerts } = useAlerts(target)
  const activeAlerts = (alerts || []).filter((a) => a.enabled).length
  const alertLines = useMemo<AlertPriceLine[]>(
    () =>
      (alerts || [])
        .filter((a): a is typeof a & { kind: 'price_above' | 'price_below' } => a.enabled && (a.kind === 'price_above' || a.kind === 'price_below'))
        .map((a) => ({ id: a.id, price: a.value, kind: a.kind, note: a.note })),
    [alerts],
  )
  useEffect(() => {
    if (initialInfo && infoTabs.includes(initialInfo as InfoTab)) {
      requestAnimationFrame(() => infoRef.current?.scrollIntoView({ behavior: 'smooth', block: 'start' }))
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [])
  const jumpInfo = (t: InfoTab) => {
    setInfo(t)
    requestAnimationFrame(() => infoRef.current?.scrollIntoView({ behavior: 'smooth', block: 'start' }))
  }
  const selectInfo = (t: InfoTab) => {
    setInfo(t)
    try {
      localStorage.setItem(`${INFO_KEY}_${hk || us ? 'hkus' : kind}`, t)
    } catch {
      // ignore
    }
  }

  // Quote: every 3 s for crypto and equities in session, every 5 s while recovering from stale/error, once a minute otherwise.
  const [quoteStale, setQuoteStale] = useState(false)
  const quoteLive = !equity || (q ? Date.now() - new Date(q.time).getTime() < 3 * 60000 : true)
  const quoteDay = q?.time ? new Date(q.time).toDateString() : ''
  useEffect(() => {
    let alive = true
    const load = () =>
      marketApi.quotes([target]).then(
        (r) => {
          if (!alive) return
          setQuoteStale(Boolean(r.stale || r.errors?.length))
          if (r.items[0]) {
            setQ(r.items[0])
            setQErr('')
          } else setQErr(r.errors?.join('；') || '取不到报价')
        },
        (e) => {
          if (!alive) return
          setQuoteStale(true)
          setQErr(e.message)
        },
      )
    const stop = startPolling(load, quoteLive ? 3000 : quoteStale ? 5000 : 60000)
    return () => {
      alive = false
      stop()
    }
  }, [target, quoteLive, quoteStale])

  // Reload K-line bars when a quote rolls over to a new trading day or candle bucket while open.
  const klineDayRef = useRef('')
  const [klineRollTick, setKlineRollTick] = useState(0)
  useEffect(() => {
    if (!quoteDay) return
    if (klineDayRef.current && klineDayRef.current !== quoteDay) {
      setKlineRollTick((n) => n + 1)
    }
    klineDayRef.current = quoteDay
  }, [quoteDay])

  const isIntradayTab = tab === 'intraday' || tab === 'intraday5'
  const isDailyOrHigher = tab === '1d' || tab === '1w' || tab === '1M'
  const showAdjust = equity && isDailyOrHigher

  // Chart data for the selected tab.
  useEffect(() => {
    let alive = true
    setChartErr('')
    setMore(false)
    if (isIntradayTab) {
      setBars(null)
      const days = tab === 'intraday5' ? 5 : 1
      const load = () =>
        marketApi.intraday(target, { days }).then(
          (d) => {
            if (!alive) return
            setIntraday(d)
            setSource(d.source)
          },
          (e) => alive && setChartErr(e.message),
        )
      const stop = startPolling(load, tab === 'intraday5' ? 60000 : 30000)
      return () => {
        alive = false
        stop()
      }
    }
    setIntraday(null)
    setBars(null)
    const adj = showAdjust ? adjust : undefined
    const loadKline = () =>
      marketApi.kline(target, tab, undefined, adj ? { adjust: adj } : undefined).then(
        (r) => {
          if (!alive) return
          setBars(r.bars)
          setMore(r.more)
          setSource(r.source)
        },
        (e) => alive && setChartErr(e.message),
      )
    if (!isDailyOrHigher && quoteLive) {
      // Sub-day K-line periods refresh periodically so newly formed bars appear automatically.
      const stop = startPolling(loadKline, 30000)
      return () => {
        alive = false
        stop()
      }
    }
    void loadKline()
    return () => {
      alive = false
    }
  }, [target, tab, adjust, showAdjust, isIntradayTab, isDailyOrHigher, quoteLive, klineRollTick])

  // Comparison series for the active chart tab.
  useEffect(() => {
    if (!cmpTarget) {
      setCmpBars(null)
      setCmpIntraday(null)
      setCmpErr('')
      setCmpBusy(false)
      return
    }
    let alive = true
    setCmpBusy(true)
    setCmpErr('')
    if (isIntradayTab) {
      setCmpBars(null)
      if (boardOf(cmpTarget.ref) !== board) {
        setCmpIntraday(null)
        setCmpBusy(false)
        setCmpErr('跨市场分时不可对比，请切换日K/周K/月K')
        return
      }
      const days = tab === 'intraday5' ? 5 : 1
      const load = () =>
        marketApi
          .intraday(cmpTarget.ref, { days })
          .then(
            (d) => alive && (setCmpIntraday(d), setCmpErr('')),
            (e) => alive && setCmpErr(e.message),
          )
          .finally(() => alive && setCmpBusy(false))
      const stop = startPolling(load, tab === 'intraday5' ? 60000 : 30000)
      return () => {
        alive = false
        stop()
      }
    }
    setCmpIntraday(null)
    if (isEquityRef(cmpTarget.ref) && !['5m', '15m', '30m', '60m', '1d', '1w', '1M'].includes(tab)) {
      setCmpBars(null)
      setCmpBusy(false)
      setCmpErr('股票对比仅支持 5分/15分/30分/60分/日K/周K/月K')
      return
    }
    const cmpAdj = isEquityRef(cmpTarget.ref) && isDailyOrHigher ? adjust : undefined
    marketApi
      .kline(cmpTarget.ref, tab, undefined, cmpAdj ? { adjust: cmpAdj } : undefined)
      .then(
        (r) => alive && (setCmpBars(r.bars), setCmpErr('')),
        (e) => alive && setCmpErr(e.message),
      )
      .finally(() => alive && setCmpBusy(false))
    return () => {
      alive = false
    }
  }, [cmpTarget, tab, adjust, board, isIntradayTab, isDailyOrHigher])

  const selectTab = (t: Tab) => {
    setTab(t)
    try {
      localStorage.setItem(`${TAB_KEY}_${equity ? 'cn' : 'crypto'}`, t)
    } catch {
      // ignore
    }
  }
  const selectAdjust = (a: AdjustMode) => {
    setAdjust(a)
    try {
      localStorage.setItem(ADJUST_KEY, a)
    } catch {
      // ignore
    }
  }
  const selectOverlay = (o: MainOverlay) => {
    setOverlay(o)
    try {
      localStorage.setItem(OVERLAY_KEY, o)
    } catch {
      // ignore
    }
  }
  const selectSub = (s: SubIndicator) => {
    setSubIndicator(s)
    try {
      localStorage.setItem(SUB_KEY, s)
    } catch {
      // ignore
    }
  }

  const pickCompare = (c: CompareTarget | null) => {
    setCmpTarget(c)
    if (!c) return
    if (isIntradayTab && boardOf(c.ref) !== board) {
      selectTab('1d')
    } else if (isEquityRef(c.ref) && !['intraday', 'intraday5', '5m', '15m', '30m', '60m', '1d', '1w', '1M'].includes(tab)) {
      selectTab('1d')
    }
  }

  const barsRef = useRef<Candle[] | null>(null)
  barsRef.current = bars
  const loadMore = useCallback(async () => {
    const cur = barsRef.current
    if (!cur?.length || loadingMore) return
    setLoadingMore(true)
    try {
      const r = await marketApi.kline(target, tab, cur[0].t, showAdjust ? { adjust } : undefined)
      setBars((b) => (b && b[0]?.t === cur[0].t ? [...r.bars.filter((x) => x.t < cur[0].t), ...b] : b))
      setMore(r.more && r.bars.length > 0)
    } catch {
      setMore(false)
    } finally {
      setLoadingMore(false)
    }
  }, [target, tab, adjust, showAdjust, loadingMore])

  // Update only the latest candle when q.time falls in the same bucket; roll cleanly on new bucket.
  const mergedLive = useMemo(() => mergeLiveBar(bars, q, tab, target), [bars, q?.price, q?.time, tab, target])
  const liveBars = mergedLive.bars
  const lastRollRef = useRef(0)
  useEffect(() => {
    if (!mergedLive.rolled || isIntradayTab) return
    const now = Date.now()
    if (now - lastRollRef.current < 15000) return
    lastRollRef.current = now
    setKlineRollTick((n) => n + 1)
  }, [mergedLive.rolled, isIntradayTab])

  const klineCompare = useMemo<KlineCompare | null>(() => {
    if (!cmpTarget || !cmpBars?.length) return null
    return { ref: cmpTarget.ref, name: cmpTarget.name, kind: cmpTarget.kind, bars: cmpBars }
  }, [cmpTarget, cmpBars])

  const intradayCompare = useMemo<IntradayCompare | null>(() => {
    if (!cmpTarget || !cmpIntraday?.points?.length) return null
    return {
      ref: cmpTarget.ref,
      name: cmpTarget.name,
      kind: cmpTarget.kind,
      prev_close: cmpIntraday.prev_close,
      points: cmpIntraday.points,
    }
  }, [cmpTarget, cmpIntraday])

  const has = !!q?.price
  const isStarred = starred.has(target)
  const name = q?.name || seed?.name || target.split(':').pop() || ''

  const stats: { label: string; value: ReactNode; tone?: string }[] = []
  if (q) {
    if (equity) {
      const curUnit = hk ? ' HKD' : us ? ' USD' : ''
      stats.push(
        {
          label: '今开',
          value: fmtPrice(q, q.open),
          tone: toneText(q.open - q.prev_close),
        },
        { label: '昨收', value: fmtPrice(q, q.prev_close) },
        {
          label: '最高',
          value: fmtPrice(q, q.high),
          tone: toneText(q.high - q.prev_close),
        },
        {
          label: '最低',
          value: fmtPrice(q, q.low),
          tone: toneText(q.low - q.prev_close),
        },
      )
      if (kind === 'stock') {
        if (cn) {
          stats.push(
            {
              label: '涨停',
              value: q.limit_up ? fmtPrice(q, q.limit_up) : '—',
              tone: 'text-rise',
            },
            {
              label: '跌停',
              value: q.limit_down ? fmtPrice(q, q.limit_down) : '—',
              tone: 'text-fall',
            },
          )
        }
        stats.push(
          { label: '成交量', value: fmtBig(q.volume, cn ? ' 手' : ' 股') },
          { label: '成交额', value: fmtBig(q.amount, curUnit) },
          {
            label: '换手率',
            value: q.turnover ? `${q.turnover.toFixed(2)}%` : '—',
          },
          { label: '市盈率 TTM', value: q.pe ? q.pe.toFixed(2) : '—' },
          ...(q.pb ? [{ label: '市净率 PB', value: q.pb.toFixed(2) }] : []),
          ...(q.div_yield ? [{ label: '股息率', value: `${q.div_yield.toFixed(2)}%` }] : []),
          { label: '总市值', value: fmtBig(q.market_cap, curUnit) },
        )
      } else {
        if (q.amount) stats.push({ label: '成交额', value: fmtBig(q.amount, curUnit) })
        else if (q.volume) stats.push({ label: '成交量', value: fmtBig(q.volume, cn ? ' 手' : ' 股') })
      }
    } else {
      stats.push(
        { label: '24h 开盘', value: fmtPrice(q, q.open) },
        { label: '24h 最高', value: fmtPrice(q, q.high) },
        { label: '24h 最低', value: fmtPrice(q, q.low) },
        { label: '24h 成交量', value: fmtBig(q.volume, ` ${q.name}`) },
        {
          label: '24h 成交额',
          value: fmtBig(q.amount, q.quote ? ` ${q.quote}` : ''),
        },
      )
      if (kind === 'perp') {
        stats.push(
          {
            label: '标记价格',
            value: q.mark_price ? fmtPrice(q, q.mark_price) : '—',
          },
          {
            label: '资金费率',
            value: fmtFunding(q.funding_rate),
            tone: toneText(q.funding_rate || 0),
          },
          {
            label: '下次结算',
            value: q.next_funding_time ? <Countdown at={q.next_funding_time} /> : '—',
          },
        )
      }
    }
  }

  const chartHeight = expanded ? 500 : 360
  const has52W = !!(q && q.high_52w && q.low_52w && q.high_52w > q.low_52w && q.price > 0)
  const pct52W = has52W ? Math.max(0, Math.min(100, ((q!.price - q!.low_52w!) / (q!.high_52w! - q!.low_52w!)) * 100)) : 0

  return (
    <div ref={layerRef} className="ui-overlay ui-overlay-drawer fixed inset-0 z-50 flex justify-end" onMouseDown={(e) => e.target === e.currentTarget && onClose()}>
      <div
        role="dialog"
        aria-modal="true"
        aria-label={`${name} 行情`}
        className={`flex h-full w-full flex-col border-l border-hairline-soft bg-surface pb-[env(safe-area-inset-bottom)] pt-[env(safe-area-inset-top)] shadow-2xl transition-[max-width] duration-150 sm:pb-0 sm:pt-0 ${expanded ? 'max-w-[1440px]' : 'max-w-[1000px]'}`}
      >
        <div className="border-b border-hairline-soft bg-canvas px-4 pb-3.5 pt-3 sm:px-5 sm:pb-4 sm:pt-3.5">
          <div className="flex flex-wrap items-start justify-between gap-2 sm:flex-nowrap sm:gap-3">
            <div className="min-w-0 flex-1">
              <div className="flex flex-wrap items-center gap-1.5 sm:gap-2">
                <h2 className="truncate font-semibold text-ink">{name}</h2>
                <KindTag q={meta} />
                <span className="font-mono text-[12px] text-muted">{q ? displayCode(q) : target.split(':').pop()}</span>
                <span className="rounded bg-surface-strong px-1.5 text-[11px] leading-[18px] text-muted">{EXCHANGE_LABEL[target.split(':')[0]]}</span>
              </div>
              <div className="mt-2 flex flex-wrap items-baseline gap-x-3 gap-y-1">
                <span className={`font-mono text-[24px] font-semibold leading-none tabular-nums sm:text-[28px] ${has ? toneText(q!.change) : 'text-muted'}`}>{q ? fmtPrice(q, q.price) : '—'}</span>
                {q && has && (
                  <span className={`font-mono text-[14px] tabular-nums ${toneText(q.change)}`}>
                    {fmtChange(q, q.change)} {fmtPct(q.change_pct)}
                  </span>
                )}
                {q?.time && (
                  <span className="text-[12px] text-muted">
                    {new Date(q.time).toLocaleString('zh-CN', {
                      hour12: false,
                    })}
                  </span>
                )}
              </div>
              {qErr && !q && <div className="mt-2 text-[12px] text-tone-error">{qErr}</div>}
            </div>
            <div className="flex shrink-0 items-center gap-1">
              <button type="button" title="AI 解读" className="ui-icon-btn" onClick={() => jumpInfo('ai')}>
                <Sparkles className="h-4 w-4" />
              </button>
              <button type="button" title="笔记" className="ui-icon-btn" onClick={() => jumpInfo('notes')}>
                <NotebookPen className="h-4 w-4" />
              </button>
              <button type="button" title={activeAlerts ? `${activeAlerts} 条提醒` : '价格提醒'} className="ui-icon-btn relative" onClick={() => jumpInfo('alerts')}>
                <Bell className="h-4 w-4" />
                {activeAlerts > 0 && <span className="absolute right-1 top-1 h-1.5 w-1.5 rounded-full bg-tone-warn-bright" />}
              </button>
              <StarButton target={target} name={name} on={isStarred} className="h-8 w-8" />
              <button
                type="button"
                title={expanded ? '还原宽度' : '放大看图'}
                aria-label={expanded ? '还原宽度' : '放大看图'}
                onClick={() => setExpanded((v) => !v)}
                className="ui-icon-btn hidden sm:inline-flex"
              >
                {expanded ? <Minimize2 className="h-4 w-4" /> : <Maximize2 className="h-4 w-4" />}
              </button>
              <button type="button" aria-label="关闭" onClick={onClose} className="ui-icon-btn">
                <X className="h-4 w-4" />
              </button>
            </div>
          </div>
          {stats.length > 0 && (
            <div className={`mt-4 grid grid-cols-3 gap-x-4 gap-y-2.5 ${stats.length > 8 ? 'sm:grid-cols-6' : stats.length > 5 ? 'sm:grid-cols-4' : 'sm:grid-cols-5'}`}>
              {stats.map((s) => (
                <Stat key={s.label} label={s.label} className={s.tone}>
                  {s.value}
                </Stat>
              ))}
            </div>
          )}
          {has52W && (
            <div className="mt-3 flex items-center gap-2.5 text-[11px] text-muted">
              <span className="shrink-0">52周区间</span>
              <span className="shrink-0 font-mono tabular-nums text-body">{fmtPrice(q!, q!.low_52w!)}</span>
              <div className="relative h-1.5 flex-1 rounded-full bg-surface-strong">
                <div className="h-full rounded-full bg-primary/40" style={{ width: `${pct52W}%` }} />
                <span
                  className="absolute top-1/2 h-2.5 w-2.5 -translate-x-1/2 -translate-y-1/2 rounded-full border border-surface bg-primary"
                  style={{ left: `${pct52W}%` }}
                  title={`当前处于 52 周区间 ${pct52W.toFixed(0)}% 位置`}
                />
              </div>
              <span className="shrink-0 font-mono tabular-nums text-body">{fmtPrice(q!, q!.high_52w!)}</span>
              <span className="hidden shrink-0 font-mono tabular-nums text-muted-soft sm:inline">{pct52W.toFixed(0)}%</span>
            </div>
          )}
        </div>
        <div className="@container min-h-0 flex-1 overflow-y-auto px-3.5 py-3.5 sm:px-5 sm:py-4">
          <div className="mb-2.5 flex flex-wrap items-center justify-between gap-2">
            <div className="min-w-0 max-w-full overflow-x-auto">
              <Segmented options={tabs} value={tab} onChange={selectTab} />
            </div>
            <div className="flex flex-wrap items-center gap-1.5">
              {cmpTarget && (
                <span
                  className="inline-flex h-7 items-center gap-1.5 rounded-md border border-blue-500/30 bg-blue-500/10 pl-2 pr-1 text-[12px] text-blue-500"
                  title={cmpErr || `正在对比 ${cmpTarget.name}`}
                >
                  <span className="h-1.5 w-1.5 rounded-full bg-blue-500" />
                  <span className="max-w-[120px] truncate">{cmpTarget.name}</span>
                  {cmpBusy && <Loader2 className="h-3 w-3 animate-spin" />}
                  <button
                    type="button"
                    aria-label="取消对比"
                    onClick={() => pickCompare(null)}
                    className="inline-flex h-5 w-5 items-center justify-center rounded hover:bg-blue-500/15"
                  >
                    <X className="h-3 w-3" />
                  </button>
                </span>
              )}
              <ComparePicker board={board} selfRef={target} active={cmpTarget} onPick={pickCompare} />
            </div>
          </div>
          {!isIntradayTab && (
            <div className="mb-2.5 flex flex-wrap items-center gap-x-3 gap-y-1.5 text-[11.5px]">
              {showAdjust && (
                <div className="flex items-center gap-1">
                  <span className="text-muted">复权</span>
                  <div className="inline-flex rounded-md border border-hairline p-0.5">
                    {ADJUST_OPTIONS.map((o) => (
                      <button
                        key={o.value}
                        type="button"
                        onClick={() => selectAdjust(o.value)}
                        className={`rounded px-1.5 py-0.5 text-[11px] transition-colors ${
                          adjust === o.value ? 'bg-surface-strong font-medium text-ink' : 'text-muted hover:text-ink'
                        }`}
                      >
                        {o.label}
                      </button>
                    ))}
                  </div>
                </div>
              )}
              {!cmpTarget && (
                <>
                  <div className="flex items-center gap-1">
                    <span className="text-muted">主图</span>
                    <div className="inline-flex rounded-md border border-hairline p-0.5">
                      {OVERLAY_OPTIONS.map((o) => (
                        <button
                          key={o.value}
                          type="button"
                          onClick={() => selectOverlay(o.value)}
                          className={`rounded px-1.5 py-0.5 text-[11px] transition-colors ${
                            overlay === o.value ? 'bg-surface-strong font-medium text-ink' : 'text-muted hover:text-ink'
                          }`}
                        >
                          {o.label}
                        </button>
                      ))}
                    </div>
                  </div>
                  <div className="flex items-center gap-1">
                    <span className="text-muted">副图</span>
                    <div className="inline-flex rounded-md border border-hairline p-0.5">
                      {SUB_OPTIONS.map((o) => (
                        <button
                          key={o.value}
                          type="button"
                          onClick={() => selectSub(o.value)}
                          className={`rounded px-1.5 py-0.5 text-[11px] transition-colors ${
                            subIndicator === o.value ? 'bg-surface-strong font-medium text-ink' : 'text-muted hover:text-ink'
                          }`}
                        >
                          {o.label}
                        </button>
                      ))}
                    </div>
                  </div>
                </>
              )}
            </div>
          )}
          {cmpErr && <div className="mb-2 text-[12px] text-tone-warn">{cmpErr}</div>}
          <div className={`grid items-start gap-3 ${showBook ? '@[760px]:grid-cols-[minmax(0,1fr)_216px]' : ''}`}>
            <div className="min-w-0">
              <div className="ui-card relative overflow-hidden p-2">
                {chartErr ? (
                  <div className="flex items-center justify-center px-6 text-center text-[13px] text-tone-error" style={{ height: chartHeight }}>
                    {chartErr}
                  </div>
                ) : isIntradayTab ? (
                  intraday ? (
                    intraday.points.length ? (
                      <IntradayChart
                        key={tab}
                        data={intraday}
                        q={meta}
                        compare={intradayCompare}
                        alertLines={alertLines}
                        multiDay={tab === 'intraday5'}
                        height={chartHeight}
                      />
                    ) : (
                      <div className="flex items-center justify-center text-[13px] text-muted" style={{ height: chartHeight }}>
                        今天还没有分时数据
                      </div>
                    )
                  ) : (
                    <ChartLoading height={chartHeight} />
                  )
                ) : liveBars ? (
                  liveBars.length ? (
                    <KlineChart
                      key={`${tab}:${showAdjust ? adjust : ''}`}
                      bars={liveBars}
                      q={meta}
                      compare={klineCompare}
                      alertLines={alertLines}
                      overlay={overlay}
                      subIndicator={subIndicator}
                      intradayPeriod={!isDailyOrHigher}
                      more={more}
                      loadingMore={loadingMore}
                      onMore={loadMore}
                      height={chartHeight}
                    />
                  ) : (
                    <div className="flex items-center justify-center text-[13px] text-muted" style={{ height: chartHeight }}>
                      没有 K 线数据
                    </div>
                  )
                ) : (
                  <ChartLoading height={chartHeight} />
                )}
              </div>
              <div className="mt-2 flex flex-wrap justify-between gap-2 text-[11px] text-muted-soft">
                <span>
                  {cmpTarget
                    ? `对比模式 · 蓝线为 ${cmpTarget.name}，纵轴显示相对涨跌幅（%）`
                    : tab === 'intraday5'
                      ? `近 ${intraday?.days?.length || 5} 日分时 · 黄线为当日均价，虚线为起始基准价`
                      : tab === 'intraday'
                        ? equity
                          ? `分时 · 虚线为昨收，黄线为均价${us ? '（美东交易时段）' : ''}`
                          : '最近 24 小时 · 5 分钟'
                        : `${showAdjust ? `${ADJUST_OPTIONS.find((x) => x.value === adjust)?.label} · ` : ''}${overlay === 'ma' ? 'MA5/10/20/60' : overlay === 'ema' ? 'EMA12/26/60' : overlay === 'boll' ? 'BOLL(20,2)' : '纯 K 线'}${subIndicator !== 'none' ? ` + ${subIndicator.toUpperCase()}` : ''}${more ? ' · 向左拖动加载更早数据' : ''}`}
                </span>
                {source && <span>数据来源：{SOURCE_LABEL[source] || source}</span>}
              </div>
            </div>
            {showBook && <BookPanel target={target} kind={kind} live={!equity || quoteLive} />}
          </div>

          <div ref={infoRef} className="mt-6 scroll-mt-4 border-t border-hairline-soft pt-4">
            <div className="mb-3 overflow-x-auto">
              <Segmented
                options={infoTabs.map((t) => ({
                  value: t,
                  label: INFO_LABEL[t],
                }))}
                value={infoTab}
                onChange={selectInfo}
              />
            </div>
            <div key={infoTab}>
              {infoTab === 'news' && <NewsPanel target={target} />}
              {infoTab === 'notices' && <NoticesPanel target={target} />}
              {infoTab === 'flow' && <FlowPanel target={target} live={quoteLive} />}
              {infoTab === 'profile' && <ProfilePanel target={target} />}
              {infoTab === 'boards' && <BoardsPanel target={target} live={quoteLive} starred={starred} />}
              {infoTab === 'derivs' && <DerivsPanel target={target} base={q?.name || ''} />}
              {infoTab === 'trades' && <TradesPanel target={target} kind={kind} base={q?.name || ''} />}
              {infoTab === 'ai' && <AIPanel target={target} q={q} period={tab === 'intraday5' ? 'intraday' : tab} onLeave={onClose} />}
              {infoTab === 'notes' && <NotesPanel target={target} q={q} period={tab === 'intraday5' ? 'intraday' : tab} onLeave={onClose} />}
              {infoTab === 'alerts' && <AlertsPanel target={target} kind={kind} q={q} />}
            </div>
          </div>
        </div>
      </div>
    </div>
  )
}

/** Popover to pick a benchmark or search any symbol to overlay on the chart. */
function ComparePicker({
  board,
  selfRef,
  active,
  onPick,
}: {
  board: Board
  selfRef: string
  active: CompareTarget | null
  onPick: (c: CompareTarget | null) => void
}) {
  const [open, setOpen] = useState(false)
  const [q, setQ] = useState('')
  const [hits, setHits] = useState<SearchItem[] | null>(null)
  const [busy, setBusy] = useState(false)
  const btn = useRef<HTMLButtonElement | null>(null)
  const pop = useRef<HTMLDivElement | null>(null)
  const [pos, setPos] = useState({ top: 0, left: 0 })
  useEscape(open, () => setOpen(false))

  useLayoutEffect(() => {
    if (!open || !btn.current) return
    const r = btn.current.getBoundingClientRect()
    const w = 268
    setPos({ top: r.bottom + 6, left: Math.max(8, Math.min(r.right - w, window.innerWidth - w - 8)) })
  }, [open])

  useEffect(() => {
    if (!open) return
    const close = (e: Event) => {
      const t = e.target as Node
      if (pop.current?.contains(t) || btn.current?.contains(t)) return
      setOpen(false)
    }
    document.addEventListener('mousedown', close)
    return () => document.removeEventListener('mousedown', close)
  }, [open])

  useEffect(() => {
    const term = q.trim()
    if (!open || !term) {
      setHits(null)
      setBusy(false)
      return
    }
    let alive = true
    const t = setTimeout(() => {
      setBusy(true)
      marketApi
        .search('all', term)
        .then(
          (r) => alive && setHits(r.items.filter((x) => x.ref !== selfRef)),
          () => alive && setHits([]),
        )
        .finally(() => alive && setBusy(false))
    }, 220)
    return () => {
      alive = false
      clearTimeout(t)
    }
  }, [q, open, selfRef])

  const presets = COMPARE_PRESETS[board].filter((p) => p.ref !== selfRef)

  return (
    <>
      <button
        ref={btn}
        type="button"
        onClick={() => setOpen((v) => !v)}
        className={`ui-btn h-7 px-2 text-[12px] ${active ? 'border-blue-500/40 text-blue-500' : ''}`}
        title="叠加另一个标的或指数的涨跌幅曲线"
      >
        <GitCompareArrows className="h-3.5 w-3.5" />
        对比走势
      </button>
      {open &&
        createPortal(
          <div
            ref={pop}
            style={{ top: pos.top, left: pos.left }}
            className="ui-glass-menu fixed z-[75] w-[268px] rounded-xl border p-2 shadow-xl"
          >
            <label className="relative block">
              <Search className="pointer-events-none absolute left-2.5 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-muted-soft" />
              <input
                autoFocus
                value={q}
                onChange={(e) => setQ(e.target.value)}
                placeholder="搜索任意标的对比（A股/港股/美股/加密）"
                className="ui-input h-8 w-full pl-8 pr-7 text-[12px]"
              />
              {busy && <Loader2 className="absolute right-2.5 top-1/2 h-3.5 w-3.5 -translate-y-1/2 animate-spin text-muted" />}
            </label>
            {hits ? (
              <div className="mt-1.5 max-h-56 overflow-y-auto">
                {hits.length === 0 ? (
                  <div className="py-4 text-center text-[12px] text-muted">没有找到匹配标的</div>
                ) : (
                  hits.slice(0, 15).map((it) => (
                    <button
                      key={it.ref}
                      type="button"
                      onClick={() => {
                        onPick({ ref: it.ref, name: it.name, kind: it.kind })
                        setOpen(false)
                        setQ('')
                      }}
                      className="flex h-8 w-full items-center gap-2 rounded-md px-2 text-left text-[12px] hover:bg-surface-strong"
                    >
                      <span className="truncate font-medium text-ink">{it.name}</span>
                      <span className="font-mono text-[11px] text-muted">{it.code}</span>
                      <span className="ml-auto shrink-0 text-[10.5px] text-muted-soft">{EXCHANGE_LABEL[it.exchange]}</span>
                    </button>
                  ))
                )}
              </div>
            ) : (
              <div className="mt-2">
                <div className="px-1 text-[11px] text-muted">常用对比</div>
                <div className="mt-1.5 flex flex-wrap gap-1">
                  {presets.map((p) => {
                    const on = active?.ref === p.ref
                    return (
                      <button
                        key={p.ref}
                        type="button"
                        onClick={() => {
                          onPick(on ? null : p)
                          setOpen(false)
                        }}
                        className={`rounded-md border px-2 py-1 text-[12px] transition-colors ${
                          on ? 'border-blue-500/40 bg-blue-500/10 text-blue-500' : 'border-hairline bg-surface text-body hover:border-primary/40 hover:text-ink'
                        }`}
                      >
                        {p.name}
                      </button>
                    )
                  })}
                </div>
              </div>
            )}
          </div>,
          document.body,
        )}
    </>
  )
}

function ChartLoading({ height = 360 }: { height?: number }) {
  return (
    <div className="flex items-center justify-center text-muted" style={{ height }} aria-busy="true">
      <Loader2 className="h-5 w-5 animate-spin" />
    </div>
  )
}

export default MarketDetail
