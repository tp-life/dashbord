import { useMemo, useState } from 'react'
import { ArrowDownWideNarrow, Bitcoin, CandlestickChart, RefreshCw } from 'lucide-react'
import { RowMenu } from '../ui/kit'
import { useBoardQuotes, useSparks, useStarred, type Board, type Quote } from '../modules/market/api'
import { IndexCell, QuoteRow, SessionBadge } from '../modules/market/parts'
import { Widget } from './HomeWidgets'

export type MarketSort = 'custom' | 'up' | 'down' | 'amount'
const SORT_LABEL: Record<MarketSort, string> = { custom: '自定义顺序', up: '涨幅最大', down: '跌幅最大', amount: '成交额最高' }
type CryptoFilter = 'all' | 'spot' | 'perp'
const FILTER_LABEL: Record<CryptoFilter, string> = { all: '全部', spot: '现货', perp: '合约' }

function usePref<T extends string>(key: string, fallback: T): [T, (v: T) => void] {
  const [v, setV] = useState<T>(() => (localStorage.getItem(key) as T) || fallback)
  return [
    v,
    (next: T) => {
      setV(next)
      try {
        localStorage.setItem(key, next)
      } catch {
        // ignore
      }
    },
  ]
}

export function sortQuotes(items: Quote[], sort: MarketSort): Quote[] {
  if (sort === 'custom') return items
  const out = [...items]
  const has = (q: Quote) => (q.price ? 0 : 1)
  if (sort === 'up') out.sort((a, b) => has(a) - has(b) || b.change_pct - a.change_pct)
  if (sort === 'down') out.sort((a, b) => has(a) - has(b) || a.change_pct - b.change_pct)
  if (sort === 'amount') out.sort((a, b) => b.amount - a.amount)
  return out
}

/** ↑ rising · ↓ falling counts. */
function Breadth({ items }: { items: Quote[] }) {
  let up = 0
  let down = 0
  for (const q of items) {
    if (!q.price) continue
    if (q.change_pct > 0) up++
    else if (q.change_pct < 0) down++
  }
  if (!up && !down) return null
  return (
    <span className="hidden font-mono text-[11px] font-normal tabular-nums @[380px]:inline" title={`上涨 ${up} · 下跌 ${down}`}>
      <span className="text-rise">↑{up}</span> <span className="text-fall">↓{down}</span>
    </span>
  )
}

/** Home card of one board: starred list (or the default list), sortable, scrolls past ~8 rows. */
function MarketWidget({ board, active }: { board: Board; active: boolean }) {
  const cn = board === 'cn'
  const { data, error, loading, moves, reload } = useBoardQuotes(board, active)
  const { starred } = useStarred()
  const [sort, setSort] = usePref<MarketSort>(`dashbord_market_sort_${board}`, 'custom')
  const [filter, setFilter] = usePref<CryptoFilter>('dashbord_market_filter', 'all')

  const items = data?.items || []
  const hasBoth = !cn && items.some((q) => q.kind === 'perp') && items.some((q) => q.kind === 'spot')
  const shown = useMemo(() => {
    const f = hasBoth && filter !== 'all' ? items.filter((q) => q.kind === filter) : items
    return sortQuotes(f, sort)
  }, [items, sort, filter, hasBoth])
  const sparks = useSparks(
    useMemo(() => items.map((q) => q.ref), [items]),
    active,
  )

  return (
    <Widget
      title={cn ? 'A 股' : '加密货币'}
      icon={cn ? CandlestickChart : Bitcoin}
      iconTone={cn ? 'bg-rise-soft text-rise border-hairline-soft' : 'bg-tone-warn-soft text-tone-warn border-tone-warn-line/70'}
      href={`#market/${board}`}
      meta={
        <>
          {cn ? (
            <SessionBadge status={data?.status} />
          ) : data?.route === 'proxyd' ? (
            <span className="rounded bg-surface-strong px-1.5 py-px text-[11px] font-normal text-muted" title="币安 / OKX 经 proxyd 代理访问">
              proxyd
            </span>
          ) : null}
          {hasBoth && filter !== 'all' && <span className="rounded bg-primary-soft px-1.5 py-px text-[11px] font-normal text-primary-ink">仅{FILTER_LABEL[filter]}</span>}
          <Breadth items={items} />
        </>
      }
      actions={
        <>
          <RowMenu
            size="sm"
            icon={ArrowDownWideNarrow}
            label={`排序：${SORT_LABEL[sort]}${hasBoth && filter !== 'all' ? ` · 仅${FILTER_LABEL[filter]}` : ''}`}
            items={[
              ...(Object.keys(SORT_LABEL) as MarketSort[]).map((k) => ({ label: SORT_LABEL[k], checked: sort === k, onClick: () => setSort(k) })),
              ...(hasBoth
                ? (Object.keys(FILTER_LABEL) as CryptoFilter[]).map((k, i) => ({
                    label: k === 'all' ? '现货和合约' : `只看${FILTER_LABEL[k]}`,
                    checked: filter === k,
                    separator: i === 0,
                    onClick: () => setFilter(k),
                  }))
                : []),
            ]}
          />
          <button type="button" onClick={reload} disabled={loading} title="刷新行情" aria-label="刷新行情" className="ui-icon-btn h-7 w-7">
            <RefreshCw className={`h-3.5 w-3.5 ${loading && !data ? 'animate-spin text-primary' : ''}`} />
          </button>
        </>
      }
    >
      {cn && data?.indices && data.indices.length > 0 && (
        <div className="grid shrink-0 grid-cols-3 gap-1 border-b border-hairline-soft px-2 py-1.5">
          {data.indices.map((q) => (
            <IndexCell key={q.ref} q={q} move={moves[q.ref]} />
          ))}
        </div>
      )}
      <div className="max-h-[300px] min-h-[120px] flex-1 overflow-y-auto p-1.5">
        {!data ? (
          error ? (
            <div className="px-3 py-7 text-center text-[12px] text-tone-error">{error}</div>
          ) : (
            <div className="space-y-2 p-2" aria-busy="true">
              {Array.from({ length: 5 }, (_, i) => (
                <div key={i} className="ui-skeleton h-6" style={{ width: `${92 - i * 6}%` }} />
              ))}
            </div>
          )
        ) : shown.length === 0 ? (
          <div className="px-3 py-7 text-center text-[12px] text-muted">没有{filter === 'perp' ? '合约' : '现货'}收藏</div>
        ) : (
          shown.map((q) => <QuoteRow key={q.ref} q={q} spark={sparks[q.ref]} move={moves[q.ref]} starred={starred.has(q.ref)} />)
        )}
      </div>
      {data && (
        <div className="flex shrink-0 items-center justify-between gap-2 border-t border-hairline-soft px-4 py-1.5 text-[11px] text-muted">
          <span className="truncate">
            {data.starred ? `收藏 ${items.length} 个` : '默认列表 · 悬停点 ☆ 收藏'}
            {error && <span className="text-tone-error"> · {error}</span>}
          </span>
          <a href={`#market/${board}`} className="shrink-0 hover:text-ink">
            {data.starred ? '管理收藏' : '搜索添加'}
          </a>
        </div>
      )}
    </Widget>
  )
}

export function MarketCNWidget({ active }: { active: boolean }) {
  return <MarketWidget board="cn" active={active} />
}

export function MarketCryptoWidget({ active }: { active: boolean }) {
  return <MarketWidget board="crypto" active={active} />
}
