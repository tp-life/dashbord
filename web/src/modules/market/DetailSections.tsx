import { useCallback, useEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import { ChevronDown, ChevronRight, ExternalLink, Loader2, RefreshCw, Rss } from 'lucide-react'
import {
  fmtBig,
  fmtFunding,
  fmtPct,
  fmtPrice,
  marketApi,
  openMarketDetail,
  priceDigits,
  SOURCE_LABEL,
  toneText,
  type Book,
  type Boards,
  type BoardItem,
  type DetailSection,
  type Derivs,
  type Flow,
  type Kind,
  type Member,
  type News,
  type NewsItem,
  type Profile,
  type SeriesPoint,
  type Trade,
} from './api'
import { StarButton } from './parts'
import { CorpEvents } from './DetailExtras'
import { startPolling } from '../../hooks/usePolling'

// ---------------------------------------------------------------- data hook

/** Loads one detail section; refreshes every `refresh` ms while the tab is visible. */
export function useDetail<T>(section: DetailSection, ref: string, opts: { enabled?: boolean; refresh?: number; page?: number } = {}) {
  const { enabled = true, refresh = 0, page = 1 } = opts
  const [data, setData] = useState<T | null>(null)
  const [error, setError] = useState('')
  const [loading, setLoading] = useState(false)
  const seq = useRef(0)
  const load = useCallback(async () => {
    const my = ++seq.current
    setLoading(true)
    try {
      const d = await marketApi.detail<T>(section, ref, page)
      if (my !== seq.current) return
      setData(d)
      setError('')
    } catch (e: any) {
      if (my === seq.current) setError(e?.message || '请求失败')
    } finally {
      if (my === seq.current) setLoading(false)
    }
  }, [section, ref, page])
  useEffect(() => {
    if (!enabled) return
    if (!refresh) {
      load()
      return
    }
    return startPolling(load, refresh)
  }, [enabled, refresh, load])
  return { data, error, loading, reload: load }
}

// ---------------------------------------------------------------- shared bits

export function SectionState({ loading, error, onRetry, empty, children }: { loading: boolean; error: string; onRetry: () => void; empty?: boolean; children?: ReactNode }) {
  if (error && empty !== false)
    return (
      <div className="flex flex-col items-center gap-2 py-10 text-center text-[13px]">
        <span className="text-tone-error">加载失败：{error}</span>
        <button type="button" className="ui-btn h-7 px-2.5 text-[12px]" onClick={onRetry}>
          <RefreshCw className="h-3.5 w-3.5" />
          重试
        </button>
      </div>
    )
  if (loading && empty !== false)
    return (
      <div className="flex justify-center py-10 text-muted" aria-busy="true">
        <Loader2 className="h-5 w-5 animate-spin" />
      </div>
    )
  return <>{children}</>
}

function SubHead({ children, end }: { children: ReactNode; end?: ReactNode }) {
  return (
    <div className="mb-2 mt-1 flex items-center justify-between gap-2">
      <h3 className="text-[12px] font-medium text-muted">{children}</h3>
      {end && <div className="text-[11px] text-muted-soft">{end}</div>}
    </div>
  )
}

/** Signed CNY / USDT amount: +1.23 亿. */
function fmtSigned(v: number, unit = ''): string {
  if (!v) return '0'
  const s = fmtBig(Math.abs(v), unit)
  return v > 0 ? `+${s}` : `−${s}`
}

const hm = (t: number) =>
  new Date(t).toLocaleTimeString('zh-CN', {
    hour12: false,
    hour: '2-digit',
    minute: '2-digit',
  })
const hms = (t: number) => new Date(t).toLocaleTimeString('zh-CN', { hour12: false })
const md = (t: number) => {
  const d = new Date(t)
  return `${d.getMonth() + 1}/${d.getDate()}`
}

/** Bars around zero, coloured by sign; hover shows the label and value. */
export function DivergingBars({ points, format, height = 96, label }: { points: { t: number; v: number }[]; format: (v: number) => string; height?: number; label: (t: number) => string }) {
  const [hover, setHover] = useState<number | null>(null)
  if (!points.length) return <div className="py-6 text-center text-[12px] text-muted">暂无数据</div>
  const max = Math.max(...points.map((p) => Math.abs(p.v))) || 1
  const w = 100 / points.length
  const mid = height / 2
  const h = hover !== null ? points[hover] : points[points.length - 1]
  return (
    <div>
      <div className="mb-1 flex justify-between text-[11px] text-muted">
        <span>{label(h.t)}</span>
        <span className={`font-mono tabular-nums ${toneText(h.v)}`}>{format(h.v)}</span>
      </div>
      <svg viewBox={`0 0 100 ${height}`} preserveAspectRatio="none" className="w-full" style={{ height }} onMouseLeave={() => setHover(null)}>
        <line x1="0" x2="100" y1={mid} y2={mid} stroke="var(--color-hairline-strong)" strokeWidth={1} vectorEffect="non-scaling-stroke" />
        {points.map((p, i) => {
          const bh = (Math.abs(p.v) / max) * (mid - 2)
          return (
            <g key={p.t} onMouseEnter={() => setHover(i)}>
              <rect x={i * w} y={0} width={w} height={height} fill="transparent" />
              <rect
                x={i * w + w * 0.15}
                width={w * 0.7}
                y={p.v >= 0 ? mid - bh : mid}
                height={Math.max(bh, 0.5)}
                fill={p.v >= 0 ? 'var(--color-rise)' : 'var(--color-fall)'}
                opacity={hover === null || hover === i ? 0.85 : 0.4}
              />
            </g>
          )
        })}
      </svg>
    </div>
  )
}

/** Simple line with hover read-out. */
export function LineSeries({
  points,
  format,
  label,
  height = 96,
  tone = 'var(--color-primary)',
  baseline,
}: {
  points: { t: number; v: number }[]
  format: (v: number) => string
  label: (t: number) => string
  height?: number
  tone?: string
  baseline?: number
}) {
  const [hover, setHover] = useState<number | null>(null)
  if (points.length < 2) return <div className="py-6 text-center text-[12px] text-muted">暂无数据</div>
  const vals = points.map((p) => p.v)
  let lo = Math.min(...vals)
  let hi = Math.max(...vals)
  if (baseline !== undefined) {
    lo = Math.min(lo, baseline)
    hi = Math.max(hi, baseline)
  }
  const span = hi - lo || Math.abs(hi) * 0.01 || 1
  const x = (i: number) => (i / (points.length - 1)) * 100
  const y = (v: number) => height - 3 - ((v - lo) / span) * (height - 6)
  const d = points.map((p, i) => `${i ? 'L' : 'M'}${x(i).toFixed(2)},${y(p.v).toFixed(2)}`).join(' ')
  const h = hover !== null ? points[hover] : points[points.length - 1]
  return (
    <div>
      <div className="mb-1 flex justify-between text-[11px] text-muted">
        <span>{label(h.t)}</span>
        <span className="font-mono tabular-nums text-ink">{format(h.v)}</span>
      </div>
      <svg
        viewBox={`0 0 100 ${height}`}
        preserveAspectRatio="none"
        className="w-full"
        style={{ height }}
        onMouseMove={(e) => {
          const r = e.currentTarget.getBoundingClientRect()
          setHover(Math.round(((e.clientX - r.left) / r.width) * (points.length - 1)))
        }}
        onMouseLeave={() => setHover(null)}
      >
        {baseline !== undefined && (
          <line x1="0" x2="100" y1={y(baseline)} y2={y(baseline)} stroke="var(--color-hairline-strong)" strokeDasharray="3 3" strokeWidth={1} vectorEffect="non-scaling-stroke" />
        )}
        <path d={d} fill="none" stroke={tone} strokeWidth={1.6} vectorEffect="non-scaling-stroke" strokeLinejoin="round" />
        {hover !== null && <line x1={x(hover)} x2={x(hover)} y1={0} y2={height} stroke="var(--color-hairline-strong)" strokeWidth={1} vectorEffect="non-scaling-stroke" />}
      </svg>
    </div>
  )
}

// ---------------------------------------------------------------- order book

/** 五档盘口 (A 股) or the top of the order book (crypto), refreshed every 3 s. */
export function BookPanel({ target, kind, live }: { target: string; kind: Kind; live: boolean }) {
  const cn = target.startsWith('cn:')
  const { data, error, loading, reload } = useDetail<Book>('book', target, {
    refresh: live ? 3000 : 0,
  })
  const depth = cn ? 5 : 10
  const meta = { ref: target, kind }
  const asks = (data?.asks || []).slice(0, depth)
  const bids = (data?.bids || []).slice(0, depth)
  const maxV = Math.max(1, ...asks.map((l) => l.v), ...bids.map((l) => l.v))
  const sumB = bids.reduce((a, l) => a + l.v, 0)
  const sumA = asks.reduce((a, l) => a + l.v, 0)
  const ratio = sumA + sumB ? ((sumB - sumA) / (sumA + sumB)) * 100 : 0
  const fmtV = (v: number) => (cn ? v.toLocaleString('en-US') : v >= 1000 ? fmtBig(v) : v.toLocaleString('en-US', { maximumFractionDigits: v >= 1 ? 3 : 5 }))

  const row = (l: { p: number; v: number } | undefined, label: string, side: 'ask' | 'bid') => (
    <div key={label} className="relative flex h-[22px] items-center gap-2 px-2 font-mono text-[12px] tabular-nums">
      {l && <span className={`absolute inset-y-[3px] right-0 rounded-sm ${side === 'ask' ? 'bg-fall-soft' : 'bg-rise-soft'}`} style={{ width: `${(l.v / maxV) * 100}%` }} />}
      {label && <span className="relative w-7 shrink-0 font-sans text-[11px] text-muted">{label}</span>}
      <span className={`relative flex-1 ${side === 'ask' ? 'text-fall' : 'text-rise'}`}>{l ? fmtPrice(meta, l.p) : '—'}</span>
      <span className="relative text-body">{l ? fmtV(l.v) : ''}</span>
    </div>
  )

  return (
    <div className="ui-card flex flex-col overflow-hidden py-1.5">
      <div className="flex items-center justify-between px-2 pb-1 text-[11px] text-muted">
        <span>{cn ? '五档盘口' : '盘口'}</span>
        {(sumA > 0 || sumB > 0) && (
          <span title="委比 = (买量 − 卖量) / (买量 + 卖量)">
            委比 <span className={`font-mono tabular-nums ${toneText(ratio)}`}>{fmtPct(ratio)}</span>
          </span>
        )}
      </div>
      <SectionState loading={loading && !data} error={error} onRetry={reload} empty={!data}>
        <div>{Array.from({ length: depth }, (_, i) => depth - 1 - i).map((i) => row(asks[i], cn ? `卖${i + 1}` : '', 'ask'))}</div>
        <div className="mx-2 my-1 h-px bg-hairline-soft" />
        <div>{Array.from({ length: depth }, (_, i) => row(bids[i], cn ? `买${i + 1}` : '', 'bid'))}</div>
        {cn && data && (data.outer || data.inner) ? (
          <div className="mt-1 flex justify-between border-t border-hairline-soft px-2 pt-1.5 text-[11px] text-muted">
            <span>
              外盘 <span className="font-mono text-rise">{fmtBig(data.outer)}</span>
            </span>
            <span>
              内盘 <span className="font-mono text-fall">{fmtBig(data.inner)}</span>
            </span>
          </div>
        ) : null}
      </SectionState>
    </div>
  )
}

// ---------------------------------------------------------------- crypto trades

export function TradesPanel({ target, kind, base }: { target: string; kind: Kind; base: string }) {
  const { data, error, loading, reload } = useDetail<{
    items: Trade[]
    source: string
  }>('trades', target, { refresh: 3000 })
  const meta = { ref: target, kind }
  return (
    <SectionState loading={loading && !data} error={error} onRetry={reload} empty={!data}>
      <div className="grid grid-cols-[1fr_1fr_1fr] px-1 pb-1 text-[11px] text-muted">
        <span>时间</span>
        <span className="text-right">价格</span>
        <span className="text-right">数量（{base}）</span>
      </div>
      <div className="max-h-[360px] overflow-y-auto">
        {(data?.items || []).map((t, i) => (
          <div key={`${t.t}-${i}`} className="grid grid-cols-[1fr_1fr_1fr] px-1 font-mono text-[12px] leading-[22px] tabular-nums">
            <span className="text-muted">{hms(t.t)}</span>
            <span className={`text-right ${t.buy ? 'text-rise' : 'text-fall'}`}>{fmtPrice(meta, t.p)}</span>
            <span className="text-right text-body">{t.v.toLocaleString('en-US', { maximumFractionDigits: 6 })}</span>
          </div>
        ))}
      </div>
      <div className="mt-2 text-[11px] text-muted-soft">上涨色为主动买入，下跌色为主动卖出</div>
    </SectionState>
  )
}

// ---------------------------------------------------------------- news & notices

function NewsRow({ n }: { n: NewsItem }) {
  return (
    <a href={n.url} target="_blank" rel="noreferrer" className="group block rounded-lg px-2 py-2 hover:bg-surface-strong/60">
      <div className="flex items-start gap-2">
        <span className="min-w-0 flex-1 text-[13px] leading-snug text-ink group-hover:text-primary">{n.title}</span>
        <ExternalLink className="mt-0.5 h-3 w-3 shrink-0 text-muted-soft opacity-0 group-hover:opacity-100" />
      </div>
      {n.digest && <div className="mt-0.5 line-clamp-2 text-[12px] leading-snug text-muted">{n.digest}</div>}
      <div className="mt-1 flex flex-wrap items-center gap-x-2 gap-y-1 text-[11px] text-muted-soft">
        <span className="font-mono">{n.time}</span>
        {n.source && <span>{n.source}</span>}
        {n.tags?.map((t) => (
          <span key={t} className="rounded bg-surface-strong px-1 leading-[16px] text-muted">
            {t}
          </span>
        ))}
      </div>
    </a>
  )
}

/** Headlines (web search) plus matching 阅读 articles. */
export function NewsPanel({ target }: { target: string }) {
  const [page, setPage] = useState(1)
  const [items, setItems] = useState<NewsItem[]>([])
  const { data, error, loading, reload } = useDetail<News>('news', target, {
    page,
  })
  useEffect(() => {
    if (!data) return
    setItems((cur) => (page === 1 ? data.items : [...cur, ...data.items.filter((n) => !cur.some((c) => c.url === n.url))]))
  }, [data, page])
  const [rssShown, setRssShown] = useState<NewsItem[]>([])
  useEffect(() => {
    if (page === 1 && data) setRssShown(data.rss || [])
  }, [data, page])
  return (
    <SectionState loading={loading && !data} error={error} onRetry={reload} empty={!data}>
      {rssShown.length > 0 && (
        <div className="mb-3">
          <SubHead end="匹配你在「阅读」中的订阅">
            <span className="inline-flex items-center gap-1">
              <Rss className="h-3 w-3" />
              订阅中的相关文章
            </span>
          </SubHead>
          <div className="-mx-2">
            {rssShown.slice(0, 6).map((n) => (
              <NewsRow key={n.url + n.time} n={n} />
            ))}
          </div>
        </div>
      )}
      <SubHead end={data?.source ? SOURCE_LABEL[data.source] || data.source : undefined}>相关资讯</SubHead>
      {data?.error && !items.length ? (
        <div className="py-6 text-center text-[13px] text-muted">
          资讯暂时取不到（{data.error}）
          <button type="button" className="ml-2 text-primary hover:underline" onClick={reload}>
            重试
          </button>
        </div>
      ) : items.length === 0 ? (
        <div className="py-6 text-center text-[13px] text-muted">没有找到相关资讯</div>
      ) : (
        <div className="-mx-2">
          {items.map((n) => (
            <NewsRow key={n.url + n.time} n={n} />
          ))}
        </div>
      )}
      {items.length >= 20 * page && (
        <div className="mt-2 flex justify-center">
          <button type="button" className="ui-btn h-7 px-3 text-[12px]" disabled={loading} onClick={() => setPage((p) => p + 1)}>
            {loading ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : null}
            加载更多
          </button>
        </div>
      )}
    </SectionState>
  )
}

export function NoticesPanel({ target }: { target: string }) {
  const [page, setPage] = useState(1)
  const [items, setItems] = useState<NewsItem[]>([])
  const { data, error, loading, reload } = useDetail<{ items: NewsItem[]; source?: string }>('notices', target, { page })
  useEffect(() => {
    if (data) setItems((cur) => (page === 1 ? data.items : [...cur, ...data.items.filter((n) => !cur.some((c) => c.url === n.url))]))
  }, [data, page])
  return (
    <SectionState loading={loading && !data} error={error} onRetry={reload} empty={!data}>
      {items.length === 0 ? (
        <div className="py-6 text-center text-[13px] text-muted">没有公告</div>
      ) : (
        <div className="-mx-2">
          {items.map((n) => (
            <NewsRow key={n.url + n.time} n={n} />
          ))}
        </div>
      )}
      {items.length >= 20 * page && (
        <div className="mt-2 flex justify-center">
          <button type="button" className="ui-btn h-7 px-3 text-[12px]" disabled={loading} onClick={() => setPage((p) => p + 1)}>
            加载更多
          </button>
        </div>
      )}
      {data?.source && <div className="mt-2 text-right text-[11px] text-muted-soft">数据来源：{SOURCE_LABEL[data.source] || data.source}</div>}
    </SectionState>
  )
}

// ---------------------------------------------------------------- money flow

export function FlowPanel({ target, live }: { target: string; live: boolean }) {
  const { data, error, loading, reload } = useDetail<Flow>('flow', target, {
    refresh: live ? 60000 : 0,
  })
  const split = data?.today
  const parts: { label: string; v: number }[] = split
    ? [
        { label: '超大单', v: split.huge },
        { label: '大单', v: split.large },
        { label: '中单', v: split.medium },
        { label: '小单', v: split.small },
      ]
    : []
  const max = Math.max(1, ...parts.map((p) => Math.abs(p.v)))
  const minutePts = (data?.minute || []).map((p) => ({ t: p.t, v: p.main }))
  return (
    <SectionState loading={loading && !data} error={error} onRetry={reload} empty={!data}>
      {split && (
        <div className={minutePts.length >= 2 ? 'grid gap-5 @[620px]:grid-cols-2' : ''}>
          <div>
            <SubHead end={data?.day}>今日资金</SubHead>
            <div className="mb-3 flex items-baseline gap-2">
              <span className="text-[12px] text-muted">主力净流入</span>
              <span className={`font-mono text-[18px] font-semibold tabular-nums ${toneText(split.main)}`}>{fmtSigned(split.main)}</span>
            </div>
            <div className="space-y-1.5">
              {parts.map((p) => (
                <div key={p.label} className="grid grid-cols-[48px_1fr_92px] items-center gap-2 text-[12px]">
                  <span className="text-muted">{p.label}</span>
                  <div className="relative h-2.5">
                    <div className="absolute inset-y-0 left-1/2 w-px bg-hairline-strong" />
                    <div
                      className={`absolute inset-y-0 rounded-sm ${p.v >= 0 ? 'left-1/2 bg-rise' : 'right-1/2 bg-fall'}`}
                      style={{
                        width: `${(Math.abs(p.v) / max) * 50}%`,
                        opacity: 0.8,
                      }}
                    />
                  </div>
                  <span className={`text-right font-mono tabular-nums ${toneText(p.v)}`}>{fmtSigned(p.v)}</span>
                </div>
              ))}
            </div>
            <div className="mt-2 text-[11px] text-muted-soft">主力 = 超大单 + 大单</div>
          </div>
          {minutePts.length >= 2 && (
            <div>
              <SubHead>今日主力净流入（累计）</SubHead>
              <LineSeries points={minutePts} format={(v) => fmtSigned(v)} label={hm} baseline={0} tone="var(--color-primary)" />
            </div>
          )}
        </div>
      )}
      <div className="mt-5">
        <SubHead>近 20 日主力净流入</SubHead>
        <DivergingBars points={(data?.daily || []).map((p) => ({ t: p.t, v: p.main }))} format={(v) => fmtSigned(v)} label={(t) => new Date(t).toLocaleDateString('zh-CN')} />
      </div>
      <div className="mt-2 text-right text-[11px] text-muted-soft">数据来源：{SOURCE_LABEL[data?.source || 'tencent'] || data?.source}</div>
    </SectionState>
  )
}

// ---------------------------------------------------------------- fundamentals

export function ProfilePanel({ target }: { target: string }) {
  const { data, error, loading, reload } = useDetail<Profile>('profile', target)
  const [more, setMore] = useState(false)
  const fin = data?.fin || []
  return (
    <SectionState loading={loading && !data} error={error} onRetry={reload} empty={!data}>
      {data && (
        <>
          <div className="grid grid-cols-2 gap-x-4 gap-y-2 text-[12px] @[620px]:grid-cols-4">
            {[
              ['所属行业', data.industry],
              ['上市板块', data.market],
              ['上市日期', data.listed],
              ['成立日期', data.founded],
              ['董事长', data.chairman],
              ['员工人数', data.employees ? data.employees.toLocaleString('en-US') : ''],
              ['所在地', data.province],
              ['官网', data.website],
            ]
              .filter(([, v]) => v)
              .map(([k, v]) => (
                <div key={k} className="min-w-0">
                  <div className="text-[11px] text-muted">{k}</div>
                  {k === '官网' ? (
                    <a href={`https://${String(v).replace(/^https?:\/\//, '')}`} target="_blank" rel="noreferrer" className="block truncate text-primary hover:underline">
                      {v}
                    </a>
                  ) : (
                    <div className="truncate text-ink" title={String(v)}>
                      {v}
                    </div>
                  )}
                </div>
              ))}
          </div>
          {data.intro && (
            <div className="mt-4">
              <SubHead>{data.full_name}</SubHead>
              <p className={`text-[13px] leading-relaxed text-body ${more ? '' : 'line-clamp-3'}`}>{data.intro}</p>
              <button type="button" className="mt-1 text-[12px] text-primary hover:underline" onClick={() => setMore((v) => !v)}>
                {more ? '收起' : '展开全部'}
              </button>
            </div>
          )}
          {fin.length > 0 && (
            <div className="mt-4">
              <SubHead end="单位：元">主要财务指标</SubHead>
              <div className="overflow-x-auto">
                <table className="w-full min-w-[560px] text-[12px]">
                  <thead>
                    <tr className="text-left text-[11px] text-muted">
                      <th className="py-1.5 pr-2 font-normal">报告期</th>
                      <th className="py-1.5 pr-2 text-right font-normal">营业收入</th>
                      <th className="py-1.5 pr-2 text-right font-normal">同比</th>
                      <th className="py-1.5 pr-2 text-right font-normal">归母净利润</th>
                      <th className="py-1.5 pr-2 text-right font-normal">同比</th>
                      <th className="py-1.5 pr-2 text-right font-normal">ROE</th>
                      <th className="py-1.5 pr-2 text-right font-normal">毛利率</th>
                      <th className="py-1.5 text-right font-normal">每股收益</th>
                    </tr>
                  </thead>
                  <tbody className="font-mono tabular-nums">
                    {fin.map((r) => (
                      <tr key={r.period} className="border-t border-hairline-soft">
                        <td className="py-1.5 pr-2 font-sans text-body">{r.period}</td>
                        <td className="py-1.5 pr-2 text-right text-ink">{fmtBig(r.revenue)}</td>
                        <td className={`py-1.5 pr-2 text-right ${toneText(r.revenue_yoy)}`}>{r.revenue_yoy ? fmtPct(r.revenue_yoy) : '—'}</td>
                        <td className="py-1.5 pr-2 text-right text-ink">{fmtSigned(r.profit).replace(/^\+/, '')}</td>
                        <td className={`py-1.5 pr-2 text-right ${toneText(r.profit_yoy)}`}>{r.profit_yoy ? fmtPct(r.profit_yoy) : '—'}</td>
                        <td className="py-1.5 pr-2 text-right text-body">{r.roe ? `${r.roe.toFixed(2)}%` : '—'}</td>
                        <td className="py-1.5 pr-2 text-right text-body">{r.gross_margin ? `${r.gross_margin.toFixed(2)}%` : '—'}</td>
                        <td className="py-1.5 text-right text-body">{r.eps ? r.eps.toFixed(2) : '—'}</td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            </div>
          )}
          <CorpEvents target={target} />
          <div className="mt-2 text-right text-[11px] text-muted-soft">
            数据来源：{data.source === 'tencent' ? '腾讯财经 F10' : '东方财富 F10 / 数据中心'}
          </div>
        </>
      )}
    </SectionState>
  )
}

// ---------------------------------------------------------------- sectors

function BoardRow({ b, open, onToggle, starred }: { b: BoardItem; open: boolean; onToggle: () => void; starred: Set<string> }) {
  return (
    <div className="border-b border-hairline-soft last:border-0">
      <button type="button" onClick={onToggle} className="flex w-full items-center gap-2 px-2 py-2 text-left hover:bg-surface-strong/50">
        {open ? <ChevronDown className="h-3.5 w-3.5 shrink-0 text-muted" /> : <ChevronRight className="h-3.5 w-3.5 shrink-0 text-muted" />}
        <span className="min-w-0 flex-1 truncate text-[13px] text-ink">{b.name}</span>
        {b.leader && (
          <span className="hidden truncate text-[11px] text-muted @[520px]:inline">
            领涨 {b.leader} <span className={`font-mono ${toneText(b.leader_pct || 0)}`}>{fmtPct(b.leader_pct || 0)}</span>
          </span>
        )}
        <span className={`w-[68px] text-right font-mono text-[12px] tabular-nums ${toneText(b.change_pct)}`}>{fmtPct(b.change_pct)}</span>
      </button>
      {open && <BoardMembers code={b.code} starred={starred} />}
    </div>
  )
}

function BoardMembers({ code, starred }: { code: string; starred: Set<string> }) {
  const [items, setItems] = useState<Member[] | null>(null)
  const [error, setError] = useState('')
  useEffect(() => {
    let alive = true
    marketApi.members(code).then(
      (r) => alive && setItems(r.items),
      (e) => alive && setError(e.message),
    )
    return () => {
      alive = false
    }
  }, [code])
  if (error) return <div className="px-8 pb-3 text-[12px] text-tone-error">{error}</div>
  if (!items)
    return (
      <div className="flex justify-center pb-3 text-muted">
        <Loader2 className="h-4 w-4 animate-spin" />
      </div>
    )
  return (
    <div className="grid gap-x-4 px-6 pb-2 @[620px]:grid-cols-2">
      {items.map((m) => {
        const meta = { ref: m.ref, kind: 'stock' as Kind }
        return (
          <div
            key={m.ref}
            role="button"
            tabIndex={0}
            onClick={() => openMarketDetail(m.ref, { name: m.name })}
            onKeyDown={(e) => e.key === 'Enter' && openMarketDetail(m.ref, { name: m.name })}
            className="flex cursor-pointer items-center gap-2 rounded-md px-1 py-1 text-[12px] hover:bg-surface-strong/60"
          >
            <StarButton target={m.ref} name={m.name} on={starred.has(m.ref)} />
            <span className="min-w-0 flex-1 truncate text-body">{m.name}</span>
            <span className="font-mono text-muted tabular-nums">{m.price ? m.price.toFixed(priceDigits(meta, m.price)) : '—'}</span>
            <span className={`w-[60px] text-right font-mono tabular-nums ${toneText(m.change_pct)}`}>{fmtPct(m.change_pct)}</span>
          </div>
        )
      })}
    </div>
  )
}

export function BoardsPanel({ target, live, starred }: { target: string; live: boolean; starred: Set<string> }) {
  const { data, error, loading, reload } = useDetail<Boards>('boards', target, {
    refresh: live ? 60000 : 0,
  })
  const [open, setOpen] = useState<string | null>(null)
  const toggle = (c: string) => setOpen((o) => (o === c ? null : c))
  const list = (title: string, items: BoardItem[] | undefined, end?: string) =>
    items && items.length > 0 ? (
      <div className="mb-4">
        <SubHead end={end}>{title}</SubHead>
        <div className="ui-card overflow-hidden p-0">
          {items.map((b) => (
            <BoardRow key={b.code} b={b} open={open === b.code} onToggle={() => toggle(b.code)} starred={starred} />
          ))}
        </div>
      </div>
    ) : null
  return (
    <SectionState loading={loading && !data} error={error} onRetry={reload} empty={!data}>
      {data?.boards ? list(`所属板块 · ${data.boards.length} 个`, data.boards, '点开查看成分股，按今日涨幅排序') : null}
      {list('领涨行业', data?.top, '点开查看成分股')}
      {list('领跌行业', data?.bottom)}
      {data && !data.boards?.length && !data.top?.length && <div className="py-6 text-center text-[13px] text-muted">没有板块数据</div>}
    </SectionState>
  )
}

// ---------------------------------------------------------------- perpetual statistics

export function DerivsPanel({ target, base }: { target: string; base: string }) {
  const { data, error, loading, reload } = useDetail<Derivs>('derivs', target, {
    refresh: 5 * 60000,
  })
  const oi = data?.open_interest || []
  const lastOI = oi[oi.length - 1]
  const firstOI = oi[0]
  const oiChange = lastOI && firstOI && oi.length > 1 && firstOI.v ? ((lastOI.v - firstOI.v) / firstOI.v) * 100 : null
  const ls = data?.long_short || []
  const lastLS = ls[ls.length - 1]
  const funding = data?.funding || []
  const avgFunding = useMemo(() => (funding.length ? funding.reduce((a, p) => a + p.v, 0) / funding.length : 0), [funding])
  const label = (t: number) => `${md(t)} ${hm(t)}`
  const tiles: { label: string; value: ReactNode; sub?: ReactNode }[] = []
  if (lastOI)
    tiles.push({
      label: '持仓量',
      value: `${fmtBig(lastOI.v)} ${base}`,
      sub: (
        <>
          ≈ {fmtBig(lastOI.w, ' USDT')}
          {oiChange !== null && <span className={`ml-1 ${toneText(oiChange)}`}>{fmtPct(oiChange)} / 48h</span>}
        </>
      ),
    })
  if (lastLS)
    tiles.push({
      label: '多空账户比',
      value: lastLS.v.toFixed(2),
      sub: lastLS.w ? `多 ${(lastLS.w * 100).toFixed(1)}% · 空 ${((1 - lastLS.w) * 100).toFixed(1)}%` : undefined,
    })
  if (funding.length)
    tiles.push({
      label: `近 ${funding.length} 期平均资金费率`,
      value: fmtFunding(avgFunding),
      sub: `年化约 ${(avgFunding * 3 * 365 * 100).toFixed(1)}%`,
    })

  return (
    <SectionState loading={loading && !data} error={error} onRetry={reload} empty={!data}>
      {tiles.length > 0 && (
        <div className="mb-4 grid grid-cols-1 gap-3 @[520px]:grid-cols-3">
          {tiles.map((t) => (
            <div key={t.label} className="ui-card px-3 py-2.5">
              <div className="text-[11px] text-muted">{t.label}</div>
              <div className="mt-0.5 font-mono text-[16px] font-semibold tabular-nums text-ink">{t.value}</div>
              {t.sub && <div className="mt-0.5 text-[11px] text-muted">{t.sub}</div>}
            </div>
          ))}
        </div>
      )}
      <div className="grid gap-5 @[620px]:grid-cols-2">
        {oi.length > 1 && (
          <div>
            <SubHead end="每小时 · 48 小时">持仓量</SubHead>
            <LineSeries points={oi} format={(v) => `${fmtBig(v)} ${base}`} label={label} />
          </div>
        )}
        {ls.length > 1 && (
          <div>
            <SubHead end="大于 1 表示做多账户更多">多空账户比</SubHead>
            <LineSeries points={ls} format={(v) => v.toFixed(3)} label={label} baseline={1} tone="var(--color-tone-warn)" />
          </div>
        )}
        {(data?.taker || []).length > 1 && (
          <div>
            <SubHead end="主动买入量 / 主动卖出量">主动买卖比</SubHead>
            <LineSeries points={data!.taker!} format={(v) => v.toFixed(3)} label={label} baseline={1} tone="var(--color-tone-info)" />
          </div>
        )}
        {funding.length > 0 && (
          <div>
            <SubHead end="每次结算">资金费率</SubHead>
            <DivergingBars points={funding.map((p: SeriesPoint) => ({ t: p.t, v: p.v }))} format={fmtFunding} label={label} />
          </div>
        )}
      </div>
      {data?.errors?.length ? <div className="mt-3 text-[11px] text-tone-warn">部分数据取不到：{data.errors.join('；')}</div> : null}
      <div className="mt-2 text-right text-[11px] text-muted-soft">数据来源：{data?.source === 'okx' ? 'OKX（不提供多空比）' : '币安'}</div>
    </SectionState>
  )
}
