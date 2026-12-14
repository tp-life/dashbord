import { useCallback, useEffect, useState, type ReactNode } from 'react'
import { Bell, Loader2, RefreshCw } from 'lucide-react'
import { Notice, Page, PageHeader, Segmented } from '../../ui/kit'
import {
  fmtBig,
  fmtPct,
  fmtPrice,
  marketApi,
  openMarketDetail,
  SOURCE_LABEL,
  toneText,
  useAlerts,
  useStarred,
  type Board,
  type BoardItem,
  type CNOverview,
  type CryptoOverview,
  type Member,
  type Quote,
} from './api'
import { LineSeries } from './DetailSections'
import { AlertRow } from './DetailExtras'
import { IndexCell, StarButton } from './parts'
import { startPolling } from '../../hooks/usePolling'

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

/** Sector tiles coloured by today's change. */
function Heatmap({ items }: { items: BoardItem[] | null }) {
  if (!items?.length) return <div className="py-6 text-center text-[12px] text-muted">暂无数据</div>
  const max = Math.max(1, ...items.map((b) => Math.abs(b.change_pct)))
  return (
    <div className="grid grid-cols-3 gap-1 @[700px]:grid-cols-6 @[1000px]:grid-cols-8">
      {items.map((b) => {
        const a = Math.min(1, Math.abs(b.change_pct) / max)
        const bg = b.change_pct > 0 ? 'var(--color-rise)' : b.change_pct < 0 ? 'var(--color-fall)' : 'var(--color-muted-soft)'
        return (
          <div
            key={b.code}
            title={`${b.name} ${fmtPct(b.change_pct)}${b.leader ? ` · 领涨 ${b.leader} ${fmtPct(b.leader_pct || 0)}` : ''}`}
            className="relative overflow-hidden rounded-md px-2 py-1.5"
            style={{ background: `color-mix(in srgb, ${bg} ${Math.round(12 + a * 58)}%, transparent)` }}
          >
            <div className="truncate text-[11.5px] text-ink">{b.name}</div>
            <div className="font-mono text-[11px] tabular-nums text-ink/80">{fmtPct(b.change_pct)}</div>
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
            <Panel title="热门概念" end="今日涨幅前 10">
              <div className="-mx-1">
                {(data.concepts || []).map((c) => (
                  <div key={c.code} className="flex items-center gap-2 px-1 py-1 text-[12px]">
                    <span className="min-w-0 flex-1 truncate text-body">{c.name}</span>
                    {c.leader && (
                      <span className="hidden truncate text-[11px] text-muted @[500px]:inline">
                        领涨 {c.leader} <span className={toneText(c.leader_pct || 0)}>{fmtPct(c.leader_pct || 0)}</span>
                      </span>
                    )}
                    <span className={`w-[64px] text-right font-mono tabular-nums ${toneText(c.change_pct)}`}>{fmtPct(c.change_pct)}</span>
                  </div>
                ))}
              </div>
            </Panel>
          </div>
          <Panel title="行业热力图" end="按今日涨跌幅着色，悬停查看领涨股">
            <Heatmap items={data.industries} />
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
            <Panel title="24h 涨幅榜" end="币安 USDT 现货">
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
            <span>{data.errors?.length ? `部分数据取不到：${data.errors.join('；')}` : '数据来源：币安、CoinGecko、alternative.me（经 proxyd 时走代理）'}</span>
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

/** 市场概览: A 股 breadth, sectors and movers; crypto mood and movers. */
export function OverviewPage() {
  const [board, setBoard] = useState<Board>(() => (localStorage.getItem('dashbord_market_overview') as Board) || 'cn')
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
        description={board === 'cn' ? 'A 股涨跌分布、行业与概念板块、涨跌和成交额排行，每分钟刷新。' : '加密市场情绪、市值占比和币安现货排行，每分钟刷新。'}
        actions={
          <Segmented
            value={board}
            onChange={pick}
            options={[
              { value: 'cn', label: 'A 股' },
              { value: 'crypto', label: '加密货币' },
            ]}
          />
        }
      />
      {board === 'cn' ? <CNPage /> : <CryptoPage />}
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
        description="在任意标的的详情里添加提醒。A 股只在交易时段检查，加密货币全天检查；触发后写入通知中心、弹出浏览器通知，并在底部行情条中高亮。"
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
