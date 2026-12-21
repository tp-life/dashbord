import { lazy, Suspense, useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { Node, type Editor, type Range } from '@tiptap/core'
import { NodeViewWrapper, ReactNodeViewRenderer, type NodeViewProps } from '@tiptap/react'
import { ExternalLink, Loader2, RefreshCw, Search, Trash2, TrendingUp } from 'lucide-react'
import { Floating } from '@workbench-modules/notes/rich'
import {
  displayCode,
  EXCHANGE_LABEL,
  fmtBig,
  fmtChange,
  fmtPct,
  fmtPrice,
  isEquityRef,
  marketApi,
  openMarketDetail,
  toneText,
  type Candle,
  type Intraday,
  type Kind,
  type Quote,
  type SearchItem,
} from '@workbench-modules/market/api'
import { KindTag } from '@workbench-modules/market/parts'
import { startPolling } from '../../hooks/usePolling'

const IntradayChart = lazy(() => import('@workbench-modules/market/Charts').then((m) => ({ default: m.IntradayChart })))
const KlineChart = lazy(() => import('@workbench-modules/market/Charts').then((m) => ({ default: m.KlineChart })))

export type MarketPeriod = 'intraday' | '1m' | '5m' | '15m' | '1h' | '4h' | '1d' | '1w' | '1M'

const EQUITY_PERIODS: { value: MarketPeriod; label: string }[] = [
  { value: 'intraday', label: '分时' },
  { value: '1d', label: '日K' },
  { value: '1w', label: '周K' },
  { value: '1M', label: '月K' },
]

const CRYPTO_PERIODS: { value: MarketPeriod; label: string }[] = [
  { value: 'intraday', label: '24h' },
  { value: '15m', label: '15分' },
  { value: '1h', label: '1时' },
  { value: '4h', label: '4时' },
  { value: '1d', label: '日K' },
  { value: '1w', label: '周K' },
]

const PICKER_PERIODS: { value: MarketPeriod; label: string }[] = [
  { value: 'intraday', label: '分时 / 24h' },
  { value: '1d', label: '日K' },
  { value: '1w', label: '周K' },
  { value: '1M', label: '月K' },
]

const VALID_PERIODS = new Set<string>(['intraday', '1m', '5m', '15m', '1h', '4h', '1d', '1w', '1M'])
const VALID_REF_RE = /^[A-Za-z0-9:._-]{3,64}$/

function normalizePeriod(ref: string, period?: string | null): MarketPeriod {
  if (period && VALID_PERIODS.has(period)) {
    if (isEquityRef(ref) && !['intraday', '1d', '1w', '1M'].includes(period)) return 'intraday'
    return period as MarketPeriod
  }
  return 'intraday'
}

function refKind(ref: string): Kind {
  if (ref.startsWith('cn:')) return /^cn:(sh000|sz399|bj899)/.test(ref) ? 'index' : 'stock'
  if (ref.startsWith('hk:')) return /^hk:\d{5}$/.test(ref) ? 'stock' : 'index'
  if (ref.startsWith('us:')) return ref.startsWith('us:.') ? 'index' : 'stock'
  return ref.includes(':perp:') ? 'perp' : 'spot'
}

const DEFAULT_ASSETS: SearchItem[] = [
  { ref: 'cn:sh000001', name: '上证指数', code: '000001', kind: 'index', exchange: 'cn' },
  { ref: 'cn:sh000300', name: '沪深300', code: '000300', kind: 'index', exchange: 'cn' },
  { ref: 'cn:sh600519', name: '贵州茅台', code: '600519', kind: 'stock', exchange: 'cn' },
  { ref: 'hk:00700', name: '腾讯控股', code: '00700', kind: 'stock', exchange: 'hk' },
  { ref: 'hk:HSI', name: '恒生指数', code: 'HSI', kind: 'index', exchange: 'hk' },
  { ref: 'us:AAPL', name: '苹果', code: 'AAPL', kind: 'stock', exchange: 'us' },
  { ref: 'us:NVDA', name: '英伟达', code: 'NVDA', kind: 'stock', exchange: 'us' },
  { ref: 'us:.INX', name: '标普500', code: '.INX', kind: 'index', exchange: 'us' },
  { ref: 'bn:spot:BTCUSDT', name: 'BTC', code: 'BTCUSDT', kind: 'spot', exchange: 'bn' },
  { ref: 'bn:spot:ETHUSDT', name: 'ETH', code: 'ETHUSDT', kind: 'spot', exchange: 'bn' },
]

// ---------------------------------------------------------------- embedded card

export function MarketCard({
  refCode,
  period: propPeriod,
  editable,
  onPeriodChange,
  onDelete,
}: {
  refCode: string
  period?: string
  editable?: boolean
  onPeriodChange?: (p: MarketPeriod) => void
  onDelete?: () => void
}) {
  const equity = isEquityRef(refCode)
  const [period, setPeriod] = useState<MarketPeriod>(() => normalizePeriod(refCode, propPeriod))
  useEffect(() => {
    setPeriod(normalizePeriod(refCode, propPeriod))
  }, [refCode, propPeriod])

  const [q, setQ] = useState<Quote | null>(null)
  const [qErr, setQErr] = useState('')
  const [intraday, setIntraday] = useState<Intraday | null>(null)
  const [bars, setBars] = useState<Candle[] | null>(null)
  const [more, setMore] = useState(false)
  const [loadingMore, setLoadingMore] = useState(false)
  const [chartErr, setChartErr] = useState('')
  const [refreshing, setRefreshing] = useState(false)
  const [tick, setTick] = useState(0)

  const kind = q?.kind || refKind(refCode)
  const meta = useMemo(() => ({ ref: refCode, kind }), [refCode, kind])
  const tabs = useMemo(() => {
    const base = equity ? EQUITY_PERIODS : CRYPTO_PERIODS
    if (!base.some((t) => t.value === period)) {
      const lbl = period === '1m' ? '1分' : period === '5m' ? '5分' : period === '1M' ? '月K' : period
      return [...base, { value: period, label: lbl }]
    }
    return base
  }, [equity, period])

  const quoteLive = !equity || (q ? Date.now() - new Date(q.time).getTime() < 3 * 60000 : true)

  useEffect(() => {
    let alive = true
    const loadQuote = () =>
      marketApi.quotes([refCode]).then(
        (r) => {
          if (!alive) return
          if (r.items[0]) {
            setQ(r.items[0])
            setQErr('')
          } else {
            setQErr(r.errors?.join('；') || '取不到报价')
          }
        },
        (e) => alive && setQErr(e.message),
      )
    const stop = startPolling(loadQuote, quoteLive ? 15000 : 60000)
    return () => {
      alive = false
      stop()
    }
  }, [refCode, quoteLive, tick])

  useEffect(() => {
    let alive = true
    setChartErr('')
    setMore(false)
    if (period === 'intraday') {
      setBars(null)
      const load = () =>
        marketApi
          .intraday(refCode)
          .then(
            (d) => alive && setIntraday(d),
            (e) => alive && setChartErr(e.message),
          )
          .finally(() => alive && setRefreshing(false))
      const stop = startPolling(load, 60000)
      return () => {
        alive = false
        stop()
      }
    }
    setIntraday(null)
    setBars(null)
    marketApi
      .kline(refCode, period)
      .then(
        (r) => {
          if (!alive) return
          setBars(r.bars)
          setMore(r.more)
        },
        (e) => alive && setChartErr(e.message),
      )
      .finally(() => alive && setRefreshing(false))
    return () => {
      alive = false
    }
  }, [refCode, period, tick])

  const barsRef = useRef<Candle[] | null>(null)
  barsRef.current = bars
  const loadMore = useCallback(async () => {
    const cur = barsRef.current
    if (!cur?.length || loadingMore) return
    setLoadingMore(true)
    try {
      const r = await marketApi.kline(refCode, period, cur[0].t)
      setBars((b) => (b && b[0]?.t === cur[0].t ? [...r.bars.filter((x) => x.t < cur[0].t), ...b] : b))
      setMore(r.more && r.bars.length > 0)
    } catch {
      setMore(false)
    } finally {
      setLoadingMore(false)
    }
  }, [refCode, period, loadingMore])

  const liveBars = useMemo(() => {
    if (!bars?.length || !q?.price) return bars
    const last = bars[bars.length - 1]
    if (new Date(q.time).getTime() < last.t) return bars
    const upd = {
      ...last,
      c: q.price,
      h: Math.max(last.h, q.price),
      l: Math.min(last.l, q.price),
    }
    return [...bars.slice(0, -1), upd]
  }, [bars, q?.price, q?.time])

  const pickPeriod = (p: MarketPeriod) => {
    setPeriod(p)
    onPeriodChange?.(p)
  }

  const refresh = () => {
    setRefreshing(true)
    setTick((n) => n + 1)
  }

  const name = q?.name || refCode.split(':').pop() || refCode
  const ex = refCode.split(':')[0]
  const has = !!q?.price

  return (
    <div contentEditable={false} className="select-none">
      {/* Header: asset identity + period selector & actions */}
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex min-w-0 flex-wrap items-center gap-1.5">
          <button
            type="button"
            onClick={() => openMarketDetail(refCode, q || undefined)}
            className="truncate text-[14px] font-semibold text-[var(--np-fg,var(--color-ink))] hover:text-[var(--np-link,var(--color-primary))]"
            title="打开完整行情详情"
          >
            {name}
          </button>
          <KindTag q={meta} />
          <span className="font-mono text-[12px] text-[var(--np-muted,var(--color-muted))]">{q ? displayCode(q) : refCode.split(':').pop()}</span>
          {EXCHANGE_LABEL[ex] && (
            <span className="rounded bg-[var(--np-soft,var(--color-surface-strong))] px-1.5 text-[10.5px] leading-[17px] text-[var(--np-muted,var(--color-muted))]">
              {EXCHANGE_LABEL[ex]}
            </span>
          )}
        </div>
        <div className="flex items-center gap-1">
          <span className="flex rounded-md border border-[var(--np-line,var(--color-hairline))] p-0.5">
            {tabs.map((t) => (
              <button
                key={t.value}
                type="button"
                onClick={() => pickPeriod(t.value)}
                className={`rounded px-1.5 py-0.5 text-[11.5px] ${
                  t.value === period
                    ? 'bg-[var(--np-soft,var(--color-surface-strong))] font-medium text-[var(--np-fg,var(--color-ink))]'
                    : 'text-[var(--np-muted,var(--color-muted))] hover:text-[var(--np-fg,var(--color-ink))]'
                }`}
              >
                {t.label}
              </button>
            ))}
          </span>
          <button type="button" title="刷新行情" aria-label="刷新行情" className="ui-icon-btn h-7 w-7" onClick={refresh}>
            <RefreshCw className={`h-3.5 w-3.5 ${refreshing ? 'animate-spin' : ''}`} />
          </button>
          <button
            type="button"
            title="打开完整详情"
            aria-label="打开完整详情"
            className="ui-icon-btn h-7 w-7"
            onClick={() => openMarketDetail(refCode, q || undefined)}
          >
            <ExternalLink className="h-3.5 w-3.5" />
          </button>
          {editable && onDelete && (
            <button type="button" title="移除行情卡片" aria-label="移除行情卡片" className="ui-icon-btn h-7 w-7" onClick={onDelete}>
              <Trash2 className="h-3.5 w-3.5" />
            </button>
          )}
        </div>
      </div>

      {/* Live price strip */}
      <div className="mt-1.5 flex flex-wrap items-baseline justify-between gap-x-4 gap-y-1">
        <div className="flex flex-wrap items-baseline gap-x-2.5 gap-y-0.5">
          <span className={`font-mono text-[22px] font-semibold leading-none tabular-nums ${has ? toneText(q!.change) : 'text-[var(--np-muted,var(--color-muted))]'}`}>
            {q ? fmtPrice(q, q.price) : '—'}
          </span>
          {q && has && (
            <span className={`font-mono text-[12.5px] tabular-nums ${toneText(q.change)}`}>
              {fmtChange(q, q.change)} {fmtPct(q.change_pct)}
            </span>
          )}
          {q?.time && (
            <span className="text-[11px] text-[var(--np-muted,var(--color-muted))]">
              {new Date(q.time).toLocaleString('zh-CN', { month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit', hour12: false })}
            </span>
          )}
          {qErr && !q && <span className="text-[12px] text-tone-error">{qErr}</span>}
        </div>
        {q && has && (
          <div className="flex flex-wrap items-baseline gap-x-3 font-mono text-[11px] tabular-nums text-[var(--np-muted,var(--color-muted))]">
            {q.high > 0 && <span>高 {fmtPrice(q, q.high)}</span>}
            {q.low > 0 && <span>低 {fmtPrice(q, q.low)}</span>}
            {q.amount > 0 && <span>额 {fmtBig(q.amount)}</span>}
          </div>
        )}
      </div>

      {/* Chart */}
      <div className="mt-2 overflow-hidden rounded-lg border border-[var(--np-line,var(--color-hairline))] bg-[var(--np-soft,var(--color-surface))]/45 p-1">
        {chartErr ? (
          <div className="flex h-[240px] flex-col items-center justify-center gap-2 text-[12.5px] text-tone-error">
            <span>{chartErr}</span>
            <button type="button" className="ui-btn h-7 px-2.5 text-[12px]" onClick={refresh}>
              重试
            </button>
          </div>
        ) : period === 'intraday' ? (
          intraday ? (
            intraday.points.length ? (
              <Suspense fallback={<ChartSpinner />}>
                <IntradayChart data={intraday} q={meta} height={240} />
              </Suspense>
            ) : (
              <div className="flex h-[240px] items-center justify-center text-[12.5px] text-[var(--np-muted,var(--color-muted))]">今天还没有分时数据</div>
            )
          ) : (
            <ChartSpinner />
          )
        ) : liveBars ? (
          liveBars.length ? (
            <Suspense fallback={<ChartSpinner />}>
              <KlineChart
                key={`${refCode}:${period}`}
                bars={liveBars}
                q={meta}
                intradayPeriod={!['1d', '1w', '1M'].includes(period)}
                more={more}
                loadingMore={loadingMore}
                onMore={loadMore}
                height={240}
              />
            </Suspense>
          ) : (
            <div className="flex h-[240px] items-center justify-center text-[12.5px] text-[var(--np-muted,var(--color-muted))]">没有 K 线数据</div>
          )
        ) : (
          <ChartSpinner />
        )}
      </div>
    </div>
  )
}

function ChartSpinner() {
  return (
    <div className="flex h-[240px] items-center justify-center text-[var(--np-muted,var(--color-muted))]" aria-busy="true">
      <Loader2 className="h-4 w-4 animate-spin" />
    </div>
  )
}

// ---------------------------------------------------------------- TipTap node

function MarketBlockView({ node, updateAttributes, deleteNode, selected, editor }: NodeViewProps) {
  const refCode = (node.attrs.ref as string) || ''
  const period = (node.attrs.period as string) || 'intraday'
  if (!refCode) return null
  return (
    <NodeViewWrapper className={`note-market-block ${selected ? 'is-selected' : ''}`} data-drag-handle="">
      <MarketCard
        refCode={refCode}
        period={period}
        editable={editor.isEditable}
        onPeriodChange={(p) => {
          if (editor.isEditable) updateAttributes({ period: p })
        }}
        onDelete={deleteNode}
      />
    </NodeViewWrapper>
  )
}

export const MarketBlock = Node.create({
  name: 'marketBlock',
  group: 'block',
  atom: true,
  selectable: true,
  draggable: true,
  addAttributes() {
    return {
      ref: {
        default: '',
        parseHTML: (el: HTMLElement) => el.getAttribute('data-market') || '',
        renderHTML: (a: { ref: string }) => ({ 'data-market': a.ref }),
      },
      period: {
        default: 'intraday',
        parseHTML: (el: HTMLElement) => el.getAttribute('data-period') || 'intraday',
        renderHTML: (a: { period: string }) => ({ 'data-period': a.period || 'intraday' }),
      },
    }
  },
  parseHTML() {
    return [{ tag: 'div[data-market]', getAttrs: (el: HTMLElement) => (VALID_REF_RE.test(el.getAttribute('data-market') || '') ? null : false) }]
  },
  renderHTML({ HTMLAttributes }: any) {
    return ['div', HTMLAttributes]
  },
  addNodeView() {
    return ReactNodeViewRenderer(MarketBlockView)
  },
  markdownTokenizer: {
    name: 'marketBlock',
    level: 'block',
    start: (src: string) => src.indexOf('<div data-market='),
    tokenize(src: string) {
      const m = /^ {0,3}<div data-market="([A-Za-z0-9:._-]{3,64})"(?: data-period="(intraday|1m|5m|15m|1h|4h|1d|1w|1M)")?><\/div>[ \t]*(?:\n+|$)/.exec(src)
      return m ? { type: 'marketBlock', raw: m[0], ref: m[1], period: m[2] || 'intraday' } : undefined
    },
  },
  parseMarkdown: (token: any, helpers: any) => helpers.createNode('marketBlock', { ref: token.ref, period: token.period || 'intraday' }),
  renderMarkdown: (node: any) => {
    const ref = node.attrs?.ref || ''
    const period = normalizePeriod(ref, node.attrs?.period)
    return `<div data-market="${ref}" data-period="${period}"></div>`
  },
} as any)

/** Inserts an embedded market quote + trend chart block at the selection (or over range). */
export function insertMarket(editor: Editor, ref: string, period: MarketPeriod = 'intraday', noteId?: string, range?: Range) {
  const normPeriod = normalizePeriod(ref, period)
  const c = editor.chain().focus()
  ;(range ? c.deleteRange(range) : c)
    .insertContent([{ type: 'marketBlock', attrs: { ref, period: normPeriod } }, { type: 'paragraph' }])
    .run()
  if (noteId) {
    marketApi.newNote({ ref, note_id: noteId }).catch(() => {})
  }
}

// ---------------------------------------------------------------- picker panel

/** Picks any market instrument (watchlist or search across A股/港股/美股/加密) and inserts its chart & live price. */
export function MarketPickerPanel({
  rect,
  editor,
  noteId,
  onClose,
}: {
  rect: DOMRect
  editor: Editor
  noteId?: string
  onClose: () => void
}) {
  const [q, setQ] = useState('')
  const [period, setPeriod] = useState<MarketPeriod>('intraday')
  const [defaults, setDefaults] = useState<SearchItem[] | null>(null)
  const [hits, setHits] = useState<SearchItem[] | null>(null)
  const [quotes, setQuotes] = useState<Record<string, Quote>>({})
  const [active, setActive] = useState(0)
  const [busy, setBusy] = useState(false)
  const seq = useRef(0)

  // Load watchlist (fallback to popular defaults) when opened.
  useEffect(() => {
    let alive = true
    marketApi
      .watchlist()
      .then((r) => {
        if (!alive) return
        const list: SearchItem[] = r.items.length
          ? r.items.slice(0, 20).map((w) => {
              const ex = w.ref.split(':')[0] as SearchItem['exchange']
              const code = w.ref.startsWith('cn:') ? w.ref.slice(5) : w.ref.split(':').pop() || w.ref
              return { ref: w.ref, name: w.name || code, code, kind: refKind(w.ref), exchange: ex }
            })
          : DEFAULT_ASSETS
        setDefaults(list)
        marketApi
          .quotes(list.map((x) => x.ref))
          .then((qr) => {
            if (!alive) return
            const map: Record<string, Quote> = {}
            for (const item of qr.items) map[item.ref] = item
            setQuotes(map)
          })
          .catch(() => {})
      })
      .catch(() => alive && setDefaults(DEFAULT_ASSETS))
    return () => {
      alive = false
    }
  }, [])

  // Debounced cross-market search.
  useEffect(() => {
    const term = q.trim()
    if (!term) {
      setHits(null)
      setBusy(false)
      setActive(0)
      return
    }
    const n = ++seq.current
    const t = setTimeout(() => {
      setBusy(true)
      marketApi
        .search('all', term)
        .then(
          (r) => {
            if (n !== seq.current) return
            setHits(r.items.slice(0, 16))
            setActive(0)
          },
          () => n === seq.current && setHits([]),
        )
        .finally(() => n === seq.current && setBusy(false))
    }, 200)
    return () => clearTimeout(t)
  }, [q])

  const items = q.trim() ? hits : defaults

  const pick = (item: SearchItem) => {
    insertMarket(editor, item.ref, period, noteId)
    onClose()
  }

  return (
    <Floating rect={rect} onClose={onClose} width={380}>
      <div className="mb-1.5 flex items-center justify-between gap-2 px-1">
        <span className="flex items-center gap-1 text-[11.5px] font-medium text-muted">
          <TrendingUp className="h-3.5 w-3.5 text-primary" />
          引用资产走势图与实时价格
        </span>
        <div className="flex items-center gap-0.5">
          {PICKER_PERIODS.map((p) => (
            <button
              key={p.value}
              type="button"
              onClick={() => setPeriod(p.value)}
              className={`rounded px-1.5 py-0.5 text-[11px] ${period === p.value ? 'bg-surface-strong font-medium text-ink' : 'text-muted hover:text-ink'}`}
            >
              {p.label}
            </button>
          ))}
        </div>
      </div>
      <div className="relative">
        <Search className="pointer-events-none absolute left-2 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-muted-soft" />
        <input
          autoFocus
          value={q}
          onChange={(e) => setQ(e.target.value)}
          onKeyDown={(e) => {
            if (!items?.length) return
            if (e.key === 'ArrowDown') (e.preventDefault(), setActive((i) => (i + 1) % items.length))
            else if (e.key === 'ArrowUp') (e.preventDefault(), setActive((i) => (i - 1 + items.length) % items.length))
            else if (e.key === 'Enter' && !e.nativeEvent.isComposing) (e.preventDefault(), pick(items[Math.min(active, items.length - 1)]))
          }}
          placeholder="搜索 A股 / 港股 / 美股 / 加密货币代码或名称…"
          className="ui-input ui-input-sm w-full pl-7 pr-7"
        />
        {busy && <Loader2 className="absolute right-2 top-1/2 h-3.5 w-3.5 -translate-y-1/2 animate-spin text-muted" />}
      </div>
      {!q.trim() && <div className="px-1 pt-1.5 text-[11px] text-muted-soft">{defaults === DEFAULT_ASSETS ? '热门标的' : '自选标的'}</div>}
      <div className="mt-1 max-h-[290px] overflow-y-auto" role="listbox" aria-label="资产标的">
        {items === null ? (
          <div className="flex items-center gap-2 px-2 py-3 text-[12px] text-muted">
            <Loader2 className="h-3.5 w-3.5 animate-spin" /> 加载中…
          </div>
        ) : items.length === 0 ? (
          <div className="px-2 py-4 text-center text-[12px] text-muted">没有找到匹配的资产</div>
        ) : (
          items.map((it, i) => {
            const quote = quotes[it.ref]
            return (
              <button
                key={it.ref}
                type="button"
                role="option"
                aria-selected={i === active}
                onMouseEnter={() => setActive(i)}
                onClick={() => pick(it)}
                className={`flex w-full items-center gap-2 rounded-md px-2 py-1.5 text-left ${i === active ? 'bg-surface-strong' : ''}`}
              >
                <span className="min-w-0 flex-1">
                  <span className="flex items-center gap-1.5">
                    <span className="truncate text-[13px] font-medium text-ink">{quote?.name || it.name}</span>
                    <KindTag q={{ ref: it.ref, kind: it.kind }} />
                    <span className="font-mono text-[11px] text-muted">{quote ? displayCode(quote) : it.code}</span>
                  </span>
                </span>
                {quote && quote.price > 0 ? (
                  <span className="flex shrink-0 items-baseline gap-1.5 font-mono text-[12px] tabular-nums">
                    <span className="text-ink">{fmtPrice(quote, quote.price)}</span>
                    <span className={toneText(quote.change_pct)}>{fmtPct(quote.change_pct)}</span>
                  </span>
                ) : (
                  <span className="shrink-0 text-[11px] text-muted-soft">{EXCHANGE_LABEL[it.exchange] || it.tag || ''}</span>
                )}
              </button>
            )
          })
        )}
      </div>
    </Floating>
  )
}
