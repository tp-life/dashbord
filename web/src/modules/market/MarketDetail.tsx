import { useCallback, useEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import { Bell, Loader2, NotebookPen, Sparkles, X } from 'lucide-react'
import { useEscape } from '../../hooks/useEscape'
import { Segmented } from '../../ui/kit'
import { IntradayChart, KlineChart } from './Charts'
import {
  displayCode,
  EXCHANGE_LABEL,
  fmtBig,
  fmtChange,
  fmtFunding,
  fmtPct,
  fmtPrice,
  marketApi,
  SOURCE_LABEL,
  toneText,
  useAlerts,
  useStarred,
  type Candle,
  type Intraday,
  type Kind,
  type Quote,
} from './api'
import { KindTag, StarButton } from './parts'
import { AIPanel, AlertsPanel, NotesPanel } from './DetailExtras'
import { BoardsPanel, BookPanel, DerivsPanel, FlowPanel, NewsPanel, NoticesPanel, ProfilePanel, TradesPanel } from './DetailSections'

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
const INFO_KEY = 'dashbord_market_detail_info'

type Tab = 'intraday' | '1m' | '5m' | '15m' | '1h' | '4h' | '1d' | '1w' | '1M'

const CN_TABS: { value: Tab; label: string }[] = [
  { value: 'intraday', label: '分时' },
  { value: '1d', label: '日K' },
  { value: '1w', label: '周K' },
  { value: '1M', label: '月K' },
]
const CRYPTO_TABS: { value: Tab; label: string }[] = [
  { value: 'intraday', label: '24h' },
  { value: '1m', label: '1分' },
  { value: '5m', label: '5分' },
  { value: '15m', label: '15分' },
  { value: '1h', label: '1时' },
  { value: '4h', label: '4时' },
  { value: '1d', label: '日K' },
  { value: '1w', label: '周K' },
  { value: '1M', label: '月K' },
]

const TAB_KEY = 'dashbord_market_detail_tab'

function refKind(ref: string): Kind {
  if (ref.startsWith('cn:')) return /^cn:(sh000|sz399|bj899)/.test(ref) ? 'index' : 'stock'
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
export function MarketDetail({ target, seed, onClose }: { target: string; seed?: Partial<Quote>; onClose: () => void }) {
  const cn = target.startsWith('cn:')
  const tabs = cn ? CN_TABS : CRYPTO_TABS
  const [tab, setTab] = useState<Tab>(() => {
    const saved = localStorage.getItem(`${TAB_KEY}_${cn ? 'cn' : 'crypto'}`) as Tab | null
    return saved && tabs.some((t) => t.value === saved) ? saved : cn ? 'intraday' : '1h'
  })
  const [q, setQ] = useState<Quote | null>(seed && seed.price !== undefined ? (seed as Quote) : null)
  const [qErr, setQErr] = useState('')
  const [intraday, setIntraday] = useState<Intraday | null>(null)
  const [bars, setBars] = useState<Candle[] | null>(null)
  const [more, setMore] = useState(false)
  const [loadingMore, setLoadingMore] = useState(false)
  const [chartErr, setChartErr] = useState('')
  const [source, setSource] = useState('')
  const { starred } = useStarred()
  useEscape(true, onClose)

  const kind = q?.kind || refKind(target)
  const meta = { ref: target, kind }
  const infoTabs = INFO_TABS[kind]
  const [info, setInfo] = useState<InfoTab | null>(() => localStorage.getItem(`${INFO_KEY}_${refKind(target)}`) as InfoTab | null)
  const infoTab = info && infoTabs.includes(info) ? info : infoTabs[0]
  const infoRef = useRef<HTMLDivElement | null>(null)
  const { items: alerts } = useAlerts(target)
  const activeAlerts = (alerts || []).filter((a) => a.enabled).length
  const jumpInfo = (t: InfoTab) => {
    setInfo(t)
    requestAnimationFrame(() => infoRef.current?.scrollIntoView({ behavior: 'smooth', block: 'start' }))
  }
  const selectInfo = (t: InfoTab) => {
    setInfo(t)
    try {
      localStorage.setItem(`${INFO_KEY}_${kind}`, t)
    } catch {
      // ignore
    }
  }

  // Quote: every 3 s for crypto and A 股 in session, once a minute otherwise.
  const quoteLive = !cn || (q ? Date.now() - new Date(q.time).getTime() < 3 * 60000 : true)
  useEffect(() => {
    let alive = true
    const load = () =>
      marketApi.quotes([target]).then(
        (r) => {
          if (!alive) return
          if (r.items[0]) {
            setQ(r.items[0])
            setQErr('')
          } else setQErr(r.errors?.join('；') || '取不到报价')
        },
        (e) => alive && setQErr(e.message),
      )
    load()
    const t = setInterval(load, quoteLive ? 3000 : 60000)
    return () => {
      alive = false
      clearInterval(t)
    }
  }, [target, quoteLive])

  // Chart data for the selected tab.
  useEffect(() => {
    let alive = true
    setChartErr('')
    setMore(false)
    if (tab === 'intraday') {
      setBars(null)
      const load = () =>
        marketApi.intraday(target).then(
          (d) => {
            if (!alive) return
            setIntraday(d)
            setSource(d.source)
          },
          (e) => alive && setChartErr(e.message),
        )
      load()
      const t = setInterval(load, 30000)
      return () => {
        alive = false
        clearInterval(t)
      }
    }
    setIntraday(null)
    setBars(null)
    marketApi.kline(target, tab).then(
      (r) => {
        if (!alive) return
        setBars(r.bars)
        setMore(r.more)
        setSource(r.source)
      },
      (e) => alive && setChartErr(e.message),
    )
    return () => {
      alive = false
    }
  }, [target, tab])

  const selectTab = (t: Tab) => {
    setTab(t)
    try {
      localStorage.setItem(`${TAB_KEY}_${cn ? 'cn' : 'crypto'}`, t)
    } catch {
      // ignore
    }
  }

  const barsRef = useRef<Candle[] | null>(null)
  barsRef.current = bars
  const loadMore = useCallback(async () => {
    const cur = barsRef.current
    if (!cur?.length || loadingMore) return
    setLoadingMore(true)
    try {
      const r = await marketApi.kline(target, tab, cur[0].t)
      setBars((b) => (b && b[0]?.t === cur[0].t ? [...r.bars.filter((x) => x.t < cur[0].t), ...b] : b))
      setMore(r.more && r.bars.length > 0)
    } catch {
      setMore(false)
    } finally {
      setLoadingMore(false)
    }
  }, [target, tab, loadingMore])

  // The newest bar follows the live price.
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

  const has = !!q?.price
  const isStarred = starred.has(target)
  const name = q?.name || seed?.name || target.split(':').pop() || ''

  const stats: { label: string; value: ReactNode; tone?: string }[] = []
  if (q) {
    if (cn) {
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
          { label: '成交量', value: fmtBig(q.volume, ' 手') },
          { label: '成交额', value: fmtBig(q.amount) },
          {
            label: '换手率',
            value: q.turnover ? `${q.turnover.toFixed(2)}%` : '—',
          },
          { label: '市盈率 TTM', value: q.pe ? q.pe.toFixed(2) : '—' },
          { label: '总市值', value: fmtBig(q.market_cap) },
        )
      } else {
        stats.push({ label: '成交额', value: fmtBig(q.amount) })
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

  return (
    <div className="ui-overlay ui-overlay-drawer fixed inset-0 z-50 flex justify-end" onMouseDown={(e) => e.target === e.currentTarget && onClose()}>
      <div role="dialog" aria-modal="true" aria-label={`${name} 行情`} className="flex h-full w-full max-w-[1000px] flex-col border-l border-hairline-soft bg-surface shadow-2xl">
        <div className="border-b border-hairline-soft bg-canvas px-5 pb-4 pt-3.5">
          <div className="flex items-start justify-between gap-3">
            <div className="min-w-0">
              <div className="flex flex-wrap items-center gap-2">
                <h2 className="truncate font-semibold text-ink">{name}</h2>
                <KindTag q={meta} />
                <span className="font-mono text-[12px] text-muted">{q ? displayCode(q) : target.split(':').pop()}</span>
                <span className="rounded bg-surface-strong px-1.5 text-[11px] leading-[18px] text-muted">{EXCHANGE_LABEL[target.split(':')[0]]}</span>
              </div>
              <div className="mt-2 flex flex-wrap items-baseline gap-x-3 gap-y-1">
                <span className={`font-mono text-[28px] font-semibold leading-none tabular-nums ${has ? toneText(q!.change) : 'text-muted'}`}>{q ? fmtPrice(q, q.price) : '—'}</span>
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
        </div>
        <div className="@container min-h-0 flex-1 overflow-y-auto px-5 py-4">
          <div className="mb-3 overflow-x-auto">
            <Segmented options={tabs} value={tab} onChange={selectTab} />
          </div>
          <div className={`grid items-start gap-3 ${kind !== 'index' ? '@[760px]:grid-cols-[minmax(0,1fr)_216px]' : ''}`}>
            <div className="min-w-0">
              <div className="ui-card relative overflow-hidden p-2">
                {chartErr ? (
                  <div className="flex h-[360px] items-center justify-center px-6 text-center text-[13px] text-tone-error">{chartErr}</div>
                ) : tab === 'intraday' ? (
                  intraday ? (
                    intraday.points.length ? (
                      <IntradayChart data={intraday} q={meta} />
                    ) : (
                      <div className="flex h-[360px] items-center justify-center text-[13px] text-muted">今天还没有分时数据</div>
                    )
                  ) : (
                    <ChartLoading />
                  )
                ) : liveBars ? (
                  liveBars.length ? (
                    <KlineChart key={tab} bars={liveBars} q={meta} intradayPeriod={!['1d', '1w', '1M'].includes(tab)} more={more} loadingMore={loadingMore} onMore={loadMore} />
                  ) : (
                    <div className="flex h-[360px] items-center justify-center text-[13px] text-muted">没有 K 线数据</div>
                  )
                ) : (
                  <ChartLoading />
                )}
              </div>
              <div className="mt-2 flex flex-wrap justify-between gap-2 text-[11px] text-muted-soft">
                <span>{tab === 'intraday' ? (cn ? '分时 · 黄线为均价' : '最近 24 小时 · 5 分钟') : cn ? '前复权 · 均线 MA5 / 10 / 20 / 60' : '均线 MA5 / 10 / 20 / 60 · 向左拖动加载更早数据'}</span>
                {source && <span>数据来源：{SOURCE_LABEL[source] || source}</span>}
              </div>
            </div>
            {kind !== 'index' && <BookPanel target={target} kind={kind} live={!cn || quoteLive} />}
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
              {infoTab === 'ai' && <AIPanel target={target} />}
              {infoTab === 'notes' && <NotesPanel target={target} q={q} onLeave={onClose} />}
              {infoTab === 'alerts' && <AlertsPanel target={target} kind={kind} q={q} />}
            </div>
          </div>
        </div>
      </div>
    </div>
  )
}

function ChartLoading() {
  return (
    <div className="flex h-[360px] items-center justify-center text-muted" aria-busy="true">
      <Loader2 className="h-5 w-5 animate-spin" />
    </div>
  )
}

export default MarketDetail
