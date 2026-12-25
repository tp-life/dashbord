import { useCallback, useEffect, useState, type ReactNode } from 'react'
import { Bell, ChevronDown, ChevronRight, Loader2, RefreshCw, X } from 'lucide-react'
import { Notice, Page, PageHeader, Segmented } from './runtime'
import {
  BOARD_LABEL,
  fmtBig,
  fmtPct,
  fmtPrice,
  marketApi,
  openMarketDetail,
  priceDigits,
  SOURCE_LABEL,
  toneText,
  useAlerts,
  useStarred,
  type Board,
  type BoardItem,
  type CNOverview,
  type CryptoOverview,
  type EquityOverview,
  type EquitySector,
  type Kind,
  type Member,
  type Quote,
} from './api'
import { BoardMembers, LineSeries } from './DetailSections'
import { AlertRow } from './DetailExtras'
import { IndexCell, SessionBadge, StarButton } from './parts'
import { startPolling } from './runtime'

function usePoll<T>(load: (fresh?: boolean) => Promise<T>, every: number, deps: unknown[]) {
  const [data, setData] = useState<T | null>(null)
  const [error, setError] = useState('')
  const [loading, setLoading] = useState(false)
  // eslint-disable-next-line react-hooks/exhaustive-deps
  const run = useCallback(async (fresh = false) => {
    setLoading(true)
    try {
      setData(await load(fresh))
      setError('')
    } catch (e: any) {
      setError(e?.message || '请求失败')
    } finally {
      setLoading(false)
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, deps)
  useEffect(() => {
    return startPolling(() => run(false), every)
  }, [run, every])
  const reload = useCallback(() => run(true), [run])
  return { data, error, loading, reload }
}

function Panel({ title, end, children, className = '' }: { title: ReactNode; end?: ReactNode; children: ReactNode; className?: string }) {
  return (
    <section className={`ui-card overflow-hidden p-0 ${className}`}>
      <header className="flex min-h-10 flex-wrap items-center justify-between gap-x-2 gap-y-1 border-b border-hairline-soft px-3.5 py-2 sm:px-4">
        <h2 className="text-[13px] font-semibold text-ink">{title}</h2>
        {end && <div className="text-[11px] text-muted">{end}</div>}
      </header>
      <div className="p-3">{children}</div>
    </section>
  )
}

function RankList({ items, starred, amount }: { items: (Member | Quote)[] | null; starred: Set<string>; amount?: boolean }) {
  if (!items?.length) return <div className="py-6 text-center text-[12px] text-muted">暂无数据</div>
  return (
    <div className="-mx-1">
      {items.map((m, i) => {
        const kind = 'kind' in m ? m.kind : 'stock'
        const meta = { ref: m.ref, kind }
        const amt = 'amount' in m ? m.amount : 0
        return (
          <div
            key={m.ref}
            role="button"
            tabIndex={0}
            onClick={() => openMarketDetail(m.ref, { name: m.name })}
            onKeyDown={(e) => e.key === 'Enter' && openMarketDetail(m.ref, { name: m.name })}
            className="flex cursor-pointer items-center gap-2 rounded-md px-1 py-1 text-[12px] hover:bg-surface-strong/60"
          >
            <span className="w-4 shrink-0 text-right font-mono text-[11px] text-muted-soft">{i + 1}</span>
            <StarButton target={m.ref} name={m.name} on={starred.has(m.ref)} />
            <span className="min-w-0 flex-1 truncate text-body">{m.name}</span>
            {amount ? <span className="font-mono tabular-nums text-muted">{fmtBig(amt)}</span> : <span className="font-mono tabular-nums text-muted">{m.price ? fmtPrice(meta, m.price) : '—'}</span>}
            <span className={`w-[64px] text-right font-mono tabular-nums ${toneText(m.change_pct)}`}>{fmtPct(m.change_pct)}</span>
          </div>
        )
      })}
    </div>
  )
}

/** Sector tiles coloured by today's change; click to inspect sector members. */
function Heatmap({
  items,
  selected,
  onSelect,
}: {
  items: (BoardItem | EquitySector)[] | null
  selected?: string | null
  onSelect?: (item: BoardItem | EquitySector) => void
}) {
  if (!items?.length) return <div className="py-6 text-center text-[12px] text-muted">暂无数据</div>
  const max = Math.max(1, ...items.map((b) => Math.abs(b.change_pct)))
  return (
    <div className="grid grid-cols-3 gap-1 @[700px]:grid-cols-6 @[1000px]:grid-cols-8">
      {items.map((b) => {
        const a = Math.min(1, Math.abs(b.change_pct) / max)
        const bg = b.change_pct > 0 ? 'var(--color-rise)' : b.change_pct < 0 ? 'var(--color-fall)' : 'var(--color-muted-soft)'
        const active = selected === b.code
        return (
          <button
            key={b.code}
            type="button"
            onClick={() => onSelect?.(b)}
            title={`${b.name} ${fmtPct(b.change_pct)}${b.leader ? ` · 领涨 ${b.leader} ${fmtPct(b.leader_pct || 0)}` : ''}（点击查看成分股）`}
            className={`relative overflow-hidden rounded-md px-2 py-1.5 text-left transition-shadow hover:ring-1 hover:ring-primary/50 ${active ? 'ring-2 ring-primary' : ''}`}
            style={{ background: `color-mix(in srgb, ${bg} ${Math.round(12 + a * 58)}%, transparent)` }}
          >
            <div className="truncate text-[11.5px] text-ink">{b.name}</div>
            <div className="font-mono text-[11px] tabular-nums text-ink/80">{fmtPct(b.change_pct)}</div>
          </button>
        )
      })}
    </div>
  )
}

function StaticMembersGrid({ items, starred }: { items: Member[]; starred: Set<string> }) {
  return (
    <div className="grid gap-x-4 @[620px]:grid-cols-2">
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
            <span className="font-mono text-[11px] text-muted-soft">{m.code}</span>
            <span className="font-mono tabular-nums text-muted">{m.price ? m.price.toFixed(priceDigits(meta, m.price)) : '—'}</span>
            <span className={`w-[60px] text-right font-mono tabular-nums ${toneText(m.change_pct)}`}>{fmtPct(m.change_pct)}</span>
          </div>
        )
      })}
    </div>
  )
}

const BUCKETS = Array.from({ length: 23 }, (_, i) => i - 11)
const bucketLabel = (k: number) => (k === 11 ? '涨停' : k === -11 ? '跌停' : k === 0 ? '平' : k > 0 ? `${k - 1}~${k}%` : `${k + 1}~${k}%`.replace(/^0/, '-0'))

function CNPage() {
  const { starred } = useStarred()
  const { data, error, loading, reload } = usePoll((fresh) => marketApi.overview<CNOverview>('cn', fresh), 60000, [])
  const [selectedIndustry, setSelectedIndustry] = useState<BoardItem | null>(null)
  const [openConcept, setOpenConcept] = useState<string | null>(null)
  const b = data?.breadth
  const hasBuckets = b ? Object.keys(b.buckets || {}).length > 0 : false
  const maxBucket = b && hasBuckets ? Math.max(1, ...Object.values(b.buckets)) : 1
  return (
    <div className="@container space-y-4">
      {error && !data && (
        <Notice
          tone="error"
          action={
            <button className="ui-btn h-7 px-2.5 text-[12px]" onClick={reload}>
              重试
            </button>
          }
        >
          {error}
        </Notice>
      )}
      {!data && !error && (
        <div className="flex justify-center py-16 text-muted">
          <Loader2 className="h-5 w-5 animate-spin" />
        </div>
      )}
      {data && (
        <>
          <div className="ui-card grid grid-cols-2 gap-1 p-2 sm:grid-cols-3 @[700px]:grid-cols-6">
            {data.indices.map((q) => (
              <IndexCell key={q.ref} q={q} />
            ))}
          </div>
          <div className="grid gap-4 @[900px]:grid-cols-[minmax(0,1fr)_minmax(0,1fr)]">
            <Panel title="涨跌分布" end={b ? `上涨 ${b.up} · 平 ${b.flat} · 下跌 ${b.down}` : undefined}>
              {b ? (
                <>
                  <div className="mb-3 flex flex-wrap gap-x-6 gap-y-2 text-[12px]">
                    <span>
                      <span className="text-muted">涨停 </span>
                      <span className="font-mono text-[16px] font-semibold text-rise">{b.limit_up}</span>
                    </span>
                    <span>
                      <span className="text-muted">跌停 </span>
                      <span className="font-mono text-[16px] font-semibold text-fall">{b.limit_down}</span>
                    </span>
                    <span>
                      <span className="text-muted">两市成交额 </span>
                      <span className="font-mono text-[16px] font-semibold text-ink">{fmtBig(data.amount)}</span>
                    </span>
                  </div>
                  {hasBuckets && (
                    <>
                      <div className="flex h-28 items-end gap-[3px]">
                        {BUCKETS.map((k) => {
                          const n = b.buckets[String(k)] || 0
                          return (
                            <div key={k} className="group relative flex h-full flex-1 flex-col justify-end" title={`${bucketLabel(k)}：${n} 家`}>
                              <div
                                className="w-full rounded-t-sm"
                                style={{
                                  height: `${(n / maxBucket) * 100}%`,
                                  minHeight: n ? 2 : 0,
                                  background: k > 0 ? 'var(--color-rise)' : k < 0 ? 'var(--color-fall)' : 'var(--color-muted-soft)',
                                  opacity: 0.8,
                                }}
                              />
                            </div>
                          )
                        })}
                      </div>
                      <div className="mt-1 flex justify-between text-[10.5px] text-muted-soft">
                        <span>跌停</span>
                        <span>平</span>
                        <span>涨停</span>
                      </div>
                    </>
                  )}
                  <div className="mt-3 h-2 overflow-hidden rounded-full bg-surface-strong">
                    <div className="flex h-full">
                      <div className="bg-rise" style={{ width: `${(b.up / Math.max(1, b.up + b.down + b.flat)) * 100}%` }} />
                      <div className="bg-muted-soft" style={{ width: `${(b.flat / Math.max(1, b.up + b.down + b.flat)) * 100}%` }} />
                      <div className="flex-1 bg-fall" />
                    </div>
                  </div>
                </>
              ) : (
                <div className="py-6 text-center text-[12px] text-muted">涨跌分布暂时取不到</div>
              )}
            </Panel>
            <Panel title="热门概念" end="今日涨幅前 10 · 点击展开成分股">
              <div className="-mx-1">
                {(data.concepts || []).map((c) => {
                  const open = openConcept === c.code
                  return (
                    <div key={c.code} className="border-b border-hairline-soft/60 last:border-0">
                      <button
                        type="button"
                        onClick={() => setOpenConcept(open ? null : c.code)}
                        className="flex w-full items-center gap-1.5 rounded-md px-1 py-1.5 text-left text-[12px] hover:bg-surface-strong/60"
                      >
                        {open ? <ChevronDown className="h-3.5 w-3.5 shrink-0 text-muted" /> : <ChevronRight className="h-3.5 w-3.5 shrink-0 text-muted" />}
                        <span className="min-w-0 flex-1 truncate text-body">{c.name}</span>
                        {c.leader && (
                          <span className="hidden truncate text-[11px] text-muted @[500px]:inline">
                            领涨 {c.leader} <span className={toneText(c.leader_pct || 0)}>{fmtPct(c.leader_pct || 0)}</span>
                          </span>
                        )}
                        <span className={`w-[64px] text-right font-mono tabular-nums ${toneText(c.change_pct)}`}>{fmtPct(c.change_pct)}</span>
                      </button>
                      {open && (
                        <div className="pb-1 pt-0.5">
                          <BoardMembers code={c.code} starred={starred} />
                        </div>
                      )}
                    </div>
                  )
                })}
              </div>
            </Panel>
          </div>
          <Panel title="行业热力图" end="点击板块查看成分股，悬停查看领涨股">
            <Heatmap
              items={data.industries}
              selected={selectedIndustry?.code}
              onSelect={(item) => setSelectedIndustry((cur) => (cur?.code === item.code ? null : item))}
            />
            {selectedIndustry && (
              <div className="mt-3 rounded-lg border border-hairline-soft bg-canvas/50 pt-2">
                <div className="mb-1.5 flex items-center justify-between px-3 text-[12px]">
                  <div className="flex items-center gap-2">
                    <span className="font-semibold text-ink">{selectedIndustry.name}</span>
                    <span className={`font-mono tabular-nums ${toneText(selectedIndustry.change_pct)}`}>{fmtPct(selectedIndustry.change_pct)}</span>
                    <span className="text-[11px] text-muted">成分股（按涨跌幅排序）</span>
                  </div>
                  <button type="button" aria-label="关闭成分股" className="ui-icon-btn h-6 w-6" onClick={() => setSelectedIndustry(null)}>
                    <X className="h-3.5 w-3.5" />
                  </button>
                </div>
                <BoardMembers code={selectedIndustry.code} starred={starred} />
              </div>
            )}
          </Panel>
          <div className="grid gap-4 @[900px]:grid-cols-3">
            <Panel title="涨幅榜">
              <RankList items={data.gainers} starred={starred} />
            </Panel>
            <Panel title="跌幅榜">
              <RankList items={data.losers} starred={starred} />
            </Panel>
            <Panel title="成交额榜">
              <RankList items={data.active} starred={starred} amount />
            </Panel>
          </div>
          <div className="flex items-center justify-between text-[11px] text-muted-soft">
            <span>
              {data.errors?.length
                ? `部分数据取不到：${data.errors.join('；')}`
                : `数据来源：${data.sources?.length ? data.sources.map((s) => SOURCE_LABEL[s] || s).join('、') : '腾讯'}`}
            </span>
            <button type="button" className="inline-flex items-center gap-1 hover:text-ink" onClick={reload}>
              <RefreshCw className={`h-3 w-3 ${loading ? 'animate-spin' : ''}`} />
              刷新
            </button>
          </div>
        </>
      )}
    </div>
  )
}

function EquityOverviewPage({ board }: { board: 'hk' | 'us' }) {
  const { starred } = useStarred()
  const { data, error, loading, reload } = usePoll((fresh) => marketApi.overview<EquityOverview>(board, fresh), 60000, [board])
  const [selectedSector, setSelectedSector] = useState<string | null>(null)
  const activeSector = (data?.sectors || []).find((s) => s.code === selectedSector) || null
  const b = data?.breadth
  return (
    <div className="@container space-y-4">
      {error && !data && (
        <Notice
          tone="error"
          action={
            <button className="ui-btn h-7 px-2.5 text-[12px]" onClick={reload}>
              重试
            </button>
          }
        >
          {error}
        </Notice>
      )}
      {!data && !error && (
        <div className="flex justify-center py-16 text-muted">
          <Loader2 className="h-5 w-5 animate-spin" />
        </div>
      )}
      {data && (
        <>
          <div className="ui-card grid grid-cols-3 gap-1 p-2">
            {data.indices.map((q) => (
              <IndexCell key={q.ref} q={q} />
            ))}
          </div>
          <Panel
            title="核心板块表现"
            end={
              <div className="flex items-center gap-2">
                <SessionBadge status={data.status} />
                {b && (
                  <span className="font-mono tabular-nums">
                    <span className="text-rise">↑{b.up}</span> · 平 {b.flat} · <span className="text-fall">↓{b.down}</span>
                  </span>
                )}
              </div>
            }
          >
            <div className="grid grid-cols-2 gap-1.5 sm:grid-cols-3 @[900px]:grid-cols-6">
              {(data.sectors || []).map((sec) => {
                const bg = sec.change_pct > 0 ? 'var(--color-rise)' : sec.change_pct < 0 ? 'var(--color-fall)' : 'var(--color-muted-soft)'
                const intensity = Math.min(1, Math.abs(sec.change_pct) / 4)
                const on = selectedSector === sec.code
                return (
                  <button
                    key={sec.code}
                    type="button"
                    onClick={() => setSelectedSector(on ? null : sec.code)}
                    className={`rounded-lg px-2.5 py-2 text-left transition-shadow hover:ring-1 hover:ring-primary/50 ${on ? 'ring-2 ring-primary' : ''}`}
                    style={{ background: `color-mix(in srgb, ${bg} ${Math.round(12 + intensity * 48)}%, transparent)` }}
                  >
                    <div className="truncate text-[12px] font-medium text-ink">{sec.name}</div>
                    <div className="mt-0.5 font-mono text-[13px] font-semibold tabular-nums text-ink">{fmtPct(sec.change_pct)}</div>
                    {sec.leader && (
                      <div className="mt-0.5 truncate text-[10.5px] text-ink/75">
                        领涨 {sec.leader} {fmtPct(sec.leader_pct || 0)}
                      </div>
                    )}
                  </button>
                )
              })}
            </div>
            {activeSector && activeSector.members && (
              <div className="mt-3 rounded-lg border border-hairline-soft bg-canvas/50 p-2.5">
                <div className="mb-1.5 flex items-center justify-between text-[12px]">
                  <div className="flex items-center gap-2">
                    <span className="font-semibold text-ink">{activeSector.name}</span>
                    <span className={`font-mono tabular-nums ${toneText(activeSector.change_pct)}`}>{fmtPct(activeSector.change_pct)}</span>
                  </div>
                  <button type="button" aria-label="关闭成分股" className="ui-icon-btn h-6 w-6" onClick={() => setSelectedSector(null)}>
                    <X className="h-3.5 w-3.5" />
                  </button>
                </div>
                <StaticMembersGrid items={activeSector.members} starred={starred} />
              </div>
            )}
          </Panel>
          <div className="grid gap-4 @[900px]:grid-cols-3">
            <Panel title="核心池涨幅榜">
              <RankList items={data.gainers} starred={starred} />
            </Panel>
            <Panel title="核心池跌幅榜">
              <RankList items={data.losers} starred={starred} />
            </Panel>
            <Panel title="核心池成交额榜">
              <RankList items={data.active} starred={starred} amount />
            </Panel>
          </div>
          <div className="flex items-center justify-between text-[11px] text-muted-soft">
            <span>
              {data.errors?.length
                ? `部分数据取不到：${data.errors.join('；')}`
                : `${BOARD_LABEL[board]}核心权重股与热门标的汇总 · 数据来源：腾讯`}
            </span>
            <button type="button" className="inline-flex items-center gap-1 hover:text-ink" onClick={reload}>
              <RefreshCw className={`h-3 w-3 ${loading ? 'animate-spin' : ''}`} />
              刷新
            </button>
          </div>
        </>
      )}
    </div>
  )
}

function fearTone(v: number): string {
  if (v < 25) return 'text-fall'
  if (v < 45) return 'text-tone-warn'
  if (v <= 55) return 'text-muted'
  return 'text-rise'
}

function CryptoPage() {
  const { starred } = useStarred()
  const { data, error, loading, reload } = usePoll((fresh) => marketApi.overview<CryptoOverview>('crypto', fresh), 60000, [])
  const fg = data?.fear_greed || []
  const last = fg[fg.length - 1]
  return (
    <div className="@container space-y-4">
      {error && !data && (
        <Notice
          tone="error"
          action={
            <button className="ui-btn h-7 px-2.5 text-[12px]" onClick={reload}>
              重试
            </button>
          }
        >
          {error}
        </Notice>
      )}
      {!data && !error && (
        <div className="flex justify-center py-16 text-muted">
          <Loader2 className="h-5 w-5 animate-spin" />
        </div>
      )}
      {data && (
        <>
          <div className="grid gap-4 @[900px]:grid-cols-[minmax(0,1fr)_minmax(0,1fr)]">
            <Panel title="恐惧与贪婪指数" end="alternative.me · 每日">
              {last ? (
                <div className="grid gap-4 @[500px]:grid-cols-[140px_minmax(0,1fr)]">
                  <div>
                    <div className={`font-mono text-[40px] font-semibold leading-none tabular-nums ${fearTone(last.v)}`}>{last.v}</div>
                    <div className={`mt-1 text-[13px] ${fearTone(last.v)}`}>{data.fear_greed_tag}</div>
                    <div className="mt-2 text-[11px] text-muted">0 极度恐惧 · 100 极度贪婪</div>
                  </div>
                  <LineSeries points={fg} format={(v) => String(v)} label={(t) => new Date(t).toLocaleDateString('zh-CN')} baseline={50} tone="var(--color-tone-warn)" />
                </div>
              ) : (
                <div className="py-6 text-center text-[12px] text-muted">暂时取不到</div>
              )}
            </Panel>
            <Panel title="市场总览" end="CoinGecko">
              {data.total_cap ? (
                <div className="grid grid-cols-2 gap-4">
                  <div>
                    <div className="text-[11px] text-muted">总市值</div>
                    <div className="font-mono text-[18px] font-semibold tabular-nums text-ink">${(data.total_cap / 1e12).toFixed(2)}T</div>
                    <div className={`font-mono text-[12px] ${toneText(data.cap_change)}`}>{fmtPct(data.cap_change)} / 24h</div>
                  </div>
                  <div>
                    <div className="text-[11px] text-muted">BTC 市值占比</div>
                    <div className="font-mono text-[18px] font-semibold tabular-nums text-ink">{data.btc_dominance.toFixed(1)}%</div>
                    <div className="text-[12px] text-muted">ETH {data.eth_dominance.toFixed(1)}%</div>
                  </div>
                  <div className="col-span-2">
                    <div className="flex h-2 overflow-hidden rounded-full bg-surface-strong">
                      <div className="bg-tone-warn" style={{ width: `${data.btc_dominance}%` }} title="BTC" />
                      <div className="bg-tone-info" style={{ width: `${data.eth_dominance}%` }} title="ETH" />
                    </div>
                    <div className="mt-1 flex gap-3 text-[11px] text-muted">
                      <span className="inline-flex items-center gap-1">
                        <span className="h-2 w-2 rounded-full bg-tone-warn" />
                        BTC
                      </span>
                      <span className="inline-flex items-center gap-1">
                        <span className="h-2 w-2 rounded-full bg-tone-info" />
                        ETH
                      </span>
                      <span>其余为其他币种</span>
                    </div>
                  </div>
                </div>
              ) : (
                <div className="py-6 text-center text-[12px] text-muted">暂时取不到</div>
              )}
            </Panel>
          </div>
          <div className="grid gap-4 @[900px]:grid-cols-3">
            <Panel title="24h 涨幅榜" end={`${SOURCE_LABEL[data.source || 'binance'] || '币安'} USDT 现货`}>
              <RankList items={data.gainers} starred={starred} />
            </Panel>
            <Panel title="24h 跌幅榜" end="成交额 ≥ 200 万 USDT">
              <RankList items={data.losers} starred={starred} />
            </Panel>
            <Panel title="24h 成交额榜">
              <RankList items={data.active} starred={starred} amount />
            </Panel>
          </div>
          <div className="flex items-center justify-between text-[11px] text-muted-soft">
            <span>
              {data.errors?.length
                ? `部分数据取不到：${data.errors.join('；')}`
                : `数据来源：${SOURCE_LABEL[data.source || 'binance'] || '币安'}、CoinGecko、alternative.me（经 proxyd 时走代理）`}
            </span>
            <button type="button" className="inline-flex items-center gap-1 hover:text-ink" onClick={reload}>
              <RefreshCw className={`h-3 w-3 ${loading ? 'animate-spin' : ''}`} />
              刷新
            </button>
          </div>
        </>
      )}
    </div>
  )
}

const OVERVIEW_DESC: Record<Board, string> = {
  cn: 'A 股涨跌分布、行业与概念板块（点击下钻成分股）、涨跌和成交额排行，每分钟刷新。',
  hk: '恒生系列指数、港股核心行业板块与热门标的排行，每分钟刷新。',
  us: '美股三大指数、科技巨头 / 半导体 / 热门中概 / 核心 ETF 板块表现，每分钟刷新。',
  crypto: '加密市场情绪、市值占比和 USDT 现货排行（币安不可用时自动切 OKX），每分钟刷新。',
}

/** 市场概览: A 股 / 港股 / 美股 / 加密货币. */
export function OverviewPage() {
  const [board, setBoard] = useState<Board>(() => {
    const saved = localStorage.getItem('dashbord_market_overview') as Board | null
    return saved === 'hk' || saved === 'us' || saved === 'crypto' ? saved : 'cn'
  })
  const pick = (b: Board) => {
    setBoard(b)
    try {
      localStorage.setItem('dashbord_market_overview', b)
    } catch {
      // ignore
    }
  }
  return (
    <Page>
      <PageHeader
        title="市场概览"
        description={OVERVIEW_DESC[board]}
        actions={
          <Segmented
            value={board}
            onChange={pick}
            options={[
              { value: 'cn', label: 'A 股' },
              { value: 'hk', label: '港股' },
              { value: 'us', label: '美股' },
              { value: 'crypto', label: '加密货币' },
            ]}
          />
        }
      />
      {board === 'cn' ? <CNPage /> : board === 'crypto' ? <CryptoPage /> : <EquityOverviewPage key={board} board={board} />}
    </Page>
  )
}

/** All price alerts in one list. */
export function AlertsPage() {
  const { items } = useAlerts()
  const on = (items || []).filter((a) => a.enabled)
  const off = (items || []).filter((a) => !a.enabled)
  return (
    <Page>
      <PageHeader
        title="价格提醒"
        description="在任意标的详情里添加，支持直接编辑、单向涨跌幅与重复冷却。A/港股在交易时段检查，美股含盘前盘后，加密货币全天检查；触发后推送至通知中心、浏览器通知与 Web Push。"
        meta={<span>{on.length} 条等待触发</span>}
      />
      {!items ? (
        <div className="flex justify-center py-16 text-muted">
          <Loader2 className="h-5 w-5 animate-spin" />
        </div>
      ) : items.length === 0 ? (
        <div className="ui-card flex flex-col items-center gap-2 py-14 text-center text-[13px] text-muted">
          <Bell className="h-6 w-6 text-muted-soft" />
          还没有提醒。打开任意股票或币种的详情，在「提醒」里添加。
        </div>
      ) : (
        <div className="space-y-4">
          {[
            ['等待触发', on],
            ['已触发或停用', off],
          ].map(([title, list]) =>
            (list as typeof on).length ? (
              <section key={title as string}>
                <h2 className="mb-2 text-[12px] font-medium text-muted">{title as string}</h2>
                <div className="ui-card divide-y divide-hairline-soft overflow-hidden p-0">
                  {(list as typeof on).map((a) => (
                    <AlertRow key={a.id} a={a} showName onOpen={() => openMarketDetail(a.ref, { name: a.name })} />
                  ))}
                </div>
              </section>
            ) : null,
          )}
        </div>
      )}
    </Page>
  )
}
