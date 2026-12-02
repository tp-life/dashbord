import { useEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import { ArrowDownWideNarrow, Bell, Bitcoin, CandlestickChart, GripVertical, LayoutDashboard, Loader2, RefreshCw, Search, Settings2, Trash2 } from 'lucide-react'
import { initialTab, readHash, writeHash } from '../../shell/hash'
import { PanelSettingsFooter, ShellLayout, SidebarNav, type NavItem } from '../../shell/Layout'
import { useShell } from '../../shell/context'
import { Notice, Page, PageHeader, RowMenu, Segmented } from '../../ui/kit'
import { sortQuotes, type MarketSort } from '../../workbench/MarketWidgets'
import {
  displayCode,
  EXCHANGE_LABEL,
  fmtBig,
  fmtChange,
  fmtFunding,
  fmtPrice,
  marketApi,
  openMarketDetail,
  toneText,
  useBoardQuotes,
  useMarketSettings,
  useSparks,
  useStarred,
  type Board,
  type Quote,
  type SearchItem,
  type TickerSettings,
} from './api'
import { AlertsPage, OverviewPage } from './Overview'
import { ChangePill, IndexCell, KindTag, PriceSpark, SessionBadge, StarButton } from './parts'

type MarketPage = Board | 'overview' | 'alerts'
const VALID: readonly MarketPage[] = ['cn', 'crypto', 'overview', 'alerts']
const NAV: NavItem<MarketPage>[] = [
  { id: 'cn', label: 'A 股', icon: CandlestickChart },
  { id: 'crypto', label: '加密货币', icon: Bitcoin },
  { id: 'overview', label: '市场概览', icon: LayoutDashboard },
  { id: 'alerts', label: '价格提醒', icon: Bell },
]
const SORT_LABEL: Record<MarketSort, string> = { custom: '自定义顺序', up: '涨幅最大', down: '跌幅最大', amount: '成交额最高' }

/** 行情 module: full watchlists, search to add, drag to reorder. */
export function MarketModule({ active }: { active: boolean }) {
  const [board, setBoard] = useState<MarketPage>(() => initialTab('market', VALID, 'cn'))
  useEffect(() => {
    const on = () => {
      const h = readHash()
      if (h.module === 'market' && VALID.includes(h.tab as MarketPage)) setBoard(h.tab as MarketPage)
    }
    window.addEventListener('hashchange', on)
    return () => window.removeEventListener('hashchange', on)
  }, [])
  useEffect(() => {
    if (active) writeHash('market', board)
  }, [active, board])
  const [settings, saveSettings] = useMarketSettings()
  const { notify } = useShell()
  const saveTicker = (p: Partial<TickerSettings>) => saveSettings({ ...settings, ticker: { ...settings.ticker, ...p } }).catch((e) => notify('保存失败：' + e.message, true))

  if (!active) return null
  return (
    <ShellLayout nav={<SidebarNav items={NAV} active={board} onSelect={setBoard} />} footer={<PanelSettingsFooter label="A 股直连 · 币安 / OKX 在 proxyd 可用时经其代理" />}>
      {board === 'overview' ? (
        <OverviewPage />
      ) : board === 'alerts' ? (
        <AlertsPage />
      ) : (
        <BoardPage
          key={board}
          board={board}
          upColor={
            <div className="flex items-center gap-1.5">
              <Segmented
                value={settings.up_color}
                onChange={(v) => saveSettings({ ...settings, up_color: v }).catch((e) => notify('保存失败：' + e.message, true))}
                options={[
                  { value: 'red', label: '红涨绿跌' },
                  { value: 'green', label: '绿涨红跌' },
                ]}
              />
              <RowMenu
                label="行情设置"
                icon={Settings2}
                items={[
                  { label: '底部滚动行情', checked: !settings.ticker.hidden, onClick: () => saveTicker({ hidden: !settings.ticker.hidden }) },
                  {
                    label: '在行情页也显示',
                    checked: settings.ticker.show_on_market,
                    disabled: settings.ticker.hidden,
                    onClick: () => saveTicker({ show_on_market: !settings.ticker.show_on_market }),
                  },
                  {
                    label: '财报与分红日期进日程',
                    separator: true,
                    checked: !settings.calendar_off,
                    onClick: () => saveSettings({ ...settings, calendar_off: !settings.calendar_off }).catch((e) => notify('保存失败：' + e.message, true)),
                  },
                ]}
              />
            </div>
          }
        />
      )}
    </ShellLayout>
  )
}

function BoardPage({ board, upColor }: { board: Board; upColor: ReactNode }) {
  const cn = board === 'cn'
  const { notify } = useShell()
  const { data, error, loading, moves, reload } = useBoardQuotes(board, true)
  const { starred } = useStarred()
  const [sort, setSort] = useState<MarketSort>('custom')
  const items = data?.items || []
  const shown = useMemo(() => sortQuotes(items, sort), [items, sort])
  const sparks = useSparks(
    useMemo(() => items.map((q) => q.ref), [items]),
    true,
  )

  // Drag to reorder (custom order, starred list only).
  const [order, setOrder] = useState<string[] | null>(null)
  const dragRef = useRef<string | null>(null)
  const rows = useMemo(() => {
    if (!order) return shown
    const by = new Map(items.map((q) => [q.ref, q]))
    return order.map((r) => by.get(r)).filter(Boolean) as Quote[]
  }, [order, shown, items])
  const canDrag = !!data?.starred && sort === 'custom'
  const commitOrder = async (refs: string[]) => {
    try {
      await marketApi.reorder(board, refs)
    } catch (e: any) {
      notify('保存顺序失败：' + e.message, true)
    } finally {
      setOrder(null)
    }
  }

  return (
    <Page>
      <PageHeader
        title={cn ? 'A 股' : '加密货币'}
        description={cn ? '收藏的股票、指数和 ETF。行情来自腾讯，交易时段每 3 秒刷新；点击一行查看分时与 K 线。' : '收藏的币安、OKX 现货和 U 本位永续合约，每 3 秒刷新；币安不可用时自动改用 OKX。'}
        meta={
          <>
            {cn ? <SessionBadge status={data?.status} /> : data && <span>{data.route === 'proxyd' ? '经 proxyd 代理访问' : '直连交易所'}</span>}
            {data && <span>{data.starred ? `收藏 ${items.length} 个` : '还没有收藏，下面是默认列表'}</span>}
          </>
        }
        actions={upColor}
      />

      <SymbolSearch board={board} starred={starred} />

      {error && <Notice tone="error">{error}</Notice>}

      {cn && data?.indices && data.indices.length > 0 && (
        <div className="ui-card grid grid-cols-3 gap-1 p-1.5">
          {data.indices.map((q) => (
            <IndexCell key={q.ref} q={q} move={moves[q.ref]} />
          ))}
        </div>
      )}

      <div className="ui-card overflow-hidden">
        <div className="flex items-center justify-between gap-2 border-b border-hairline-soft px-4 py-2">
          <span className="text-[12px] text-muted">
            {!data ? '' : !data.starred ? '还没有收藏：在上方搜索添加，或点每行右侧的 ☆' : canDrag ? '拖动左侧手柄调整顺序，首页卡片使用同样的顺序' : `按${SORT_LABEL[sort]}排列`}
          </span>
          <div className="flex items-center gap-1">
            <RowMenu
              size="sm"
              icon={ArrowDownWideNarrow}
              label={`排序：${SORT_LABEL[sort]}`}
              items={(Object.keys(SORT_LABEL) as MarketSort[]).map((k) => ({ label: SORT_LABEL[k], checked: sort === k, onClick: () => setSort(k) }))}
            />
            <button type="button" onClick={reload} title="刷新" aria-label="刷新" className="ui-icon-btn h-7 w-7">
              <RefreshCw className={`h-3.5 w-3.5 ${loading && !data ? 'animate-spin text-primary' : ''}`} />
            </button>
          </div>
        </div>
        <div className="overflow-x-auto">
          <table className="ui-table min-w-[820px]">
            <thead>
              <tr>
                <th className="w-8 !pl-3 !pr-0" aria-label="排序" />
                <th>名称</th>
                <th className="text-right">最新价</th>
                <th className="text-right">涨跌</th>
                <th className="text-right">涨跌幅</th>
                <th className="text-right">{cn ? '成交额' : '24h 成交额'}</th>
                <th className="text-right">{cn ? '换手率' : '资金费率'}</th>
                <th>{cn ? '今日走势' : '24h 走势'}</th>
                <th className="w-12" aria-label="收藏" />
              </tr>
            </thead>
            <tbody>
              {!data ? (
                <tr>
                  <td colSpan={9} className="py-10 text-center text-muted">
                    <Loader2 className="mx-auto h-5 w-5 animate-spin" />
                  </td>
                </tr>
              ) : (
                rows.map((q) => (
                  <tr
                    key={q.ref}
                    className="cursor-pointer"
                    onClick={() => openMarketDetail(q.ref, q)}
                    draggable={canDrag}
                    onDragStart={(e) => {
                      dragRef.current = q.ref
                      e.dataTransfer.effectAllowed = 'move'
                      setOrder(items.map((x) => x.ref))
                    }}
                    onDragOver={(e) => {
                      const from = dragRef.current
                      if (!from || !order || from === q.ref) return
                      e.preventDefault()
                      const next = order.filter((r) => r !== from)
                      next.splice(next.indexOf(q.ref) + (order.indexOf(from) < order.indexOf(q.ref) ? 1 : 0), 0, from)
                      if (next.join() !== order.join()) setOrder(next)
                    }}
                    onDragEnd={() => {
                      dragRef.current = null
                      if (order && order.join() !== items.map((x) => x.ref).join()) commitOrder(order)
                      else setOrder(null)
                    }}
                    style={order && dragRef.current === q.ref ? { opacity: 0.5 } : undefined}
                  >
                    <td className="!py-2 !pl-3 !pr-0 text-muted-soft">{canDrag && <GripVertical className="h-4 w-4 cursor-grab" aria-label="拖动排序" />}</td>
                    <td className="!py-2">
                      <div className="flex min-w-0 items-center gap-2">
                        <span className="truncate font-medium text-ink">{q.name}</span>
                        <KindTag q={q} />
                      </div>
                      <div className="font-mono text-[11px] text-muted">
                        {displayCode(q)}
                        {!cn && <span className="ml-1.5 font-sans">{EXCHANGE_LABEL[q.exchange]}</span>}
                      </div>
                    </td>
                    <td className="!py-2 text-right">
                      <span
                        key={moves[q.ref]?.at}
                        className={`rounded px-1 font-mono tabular-nums ${q.price ? 'text-ink' : 'text-muted'} ${moves[q.ref] ? (moves[q.ref].dir > 0 ? 'mk-flash-rise' : 'mk-flash-fall') : ''}`}
                      >
                        {fmtPrice(q, q.price)}
                      </span>
                    </td>
                    <td className={`!py-2 text-right font-mono tabular-nums ${toneText(q.change)}`}>{q.price ? fmtChange(q, q.change) : '—'}</td>
                    <td className="!py-2 text-right">
                      <ChangePill pct={q.change_pct} has={q.price > 0} />
                    </td>
                    <td className="!py-2 text-right font-mono tabular-nums text-body">{fmtBig(q.amount)}</td>
                    <td className={`!py-2 text-right font-mono tabular-nums ${cn ? 'text-body' : toneText(q.funding_rate || 0)}`}>
                      {cn ? (q.turnover ? `${q.turnover.toFixed(2)}%` : '—') : q.kind === 'perp' ? fmtFunding(q.funding_rate) : '—'}
                    </td>
                    <td className="!py-2">
                      <PriceSpark values={sparks[q.ref]} base={cn ? q.prev_close : undefined} className="h-7 w-24" />
                    </td>
                    <td className="!py-2 text-right">
                      {data.starred ? (
                        <button
                          type="button"
                          title="取消收藏"
                          aria-label={`取消收藏 ${q.name}`}
                          className="ui-icon-btn h-7 w-7 hover:text-tone-error"
                          onClick={(e) => {
                            e.stopPropagation()
                            marketApi.unstar(q.ref).catch((err) => notify('取消收藏失败：' + err.message, true))
                          }}
                        >
                          <Trash2 className="h-3.5 w-3.5" />
                        </button>
                      ) : (
                        <StarButton target={q.ref} name={q.name} on={starred.has(q.ref)} className="h-7 w-7" />
                      )}
                    </td>
                  </tr>
                ))
              )}
            </tbody>
          </table>
        </div>
      </div>
    </Page>
  )
}

/** Search box with a result list; ☆ stars, a click opens the chart. */
function SymbolSearch({ board, starred }: { board: Board; starred: Set<string> }) {
  const [q, setQ] = useState('')
  const [items, setItems] = useState<SearchItem[] | null>(null)
  const [busy, setBusy] = useState(false)
  const [err, setErr] = useState('')
  useEffect(() => {
    const term = q.trim()
    if (!term) {
      setItems(null)
      setErr('')
      return
    }
    let alive = true
    const t = setTimeout(() => {
      setBusy(true)
      marketApi
        .search(board, term)
        .then(
          (r) => alive && (setItems(r.items), setErr('')),
          (e) => alive && setErr(e.message),
        )
        .finally(() => alive && setBusy(false))
    }, 250)
    return () => {
      alive = false
      clearTimeout(t)
    }
  }, [q, board])

  return (
    <div className="ui-card overflow-hidden">
      <label className="relative block">
        <Search className="pointer-events-none absolute left-4 top-1/2 h-4 w-4 -translate-y-1/2 text-muted-soft" />
        <input
          value={q}
          onChange={(e) => setQ(e.target.value)}
          onKeyDown={(e) => e.key === 'Escape' && setQ('')}
          placeholder={board === 'cn' ? '搜索股票、指数、ETF：代码、名称或拼音首字母（如 600519、茅台、gzmt）' : '搜索币种或交易对（如 BTC、ETHUSDT、SOL/USDC）'}
          className="h-11 w-full bg-transparent pl-10 pr-10 text-[13px] text-ink outline-none placeholder:text-muted-soft"
        />
        {busy && <Loader2 className="absolute right-4 top-1/2 h-4 w-4 -translate-y-1/2 animate-spin text-muted" />}
      </label>
      {(items || err) && (
        <div className="max-h-[320px] overflow-y-auto border-t border-hairline-soft p-1.5">
          {err ? (
            <div className="px-3 py-4 text-center text-[12px] text-tone-error">{err}</div>
          ) : items!.length === 0 ? (
            <div className="px-3 py-4 text-center text-[12px] text-muted">没有找到匹配的标的</div>
          ) : (
            items!.map((it) => (
              <div
                key={it.ref}
                role="button"
                tabIndex={0}
                onClick={() => openMarketDetail(it.ref, { ref: it.ref, name: it.name, kind: it.kind, exchange: it.exchange })}
                onKeyDown={(e) => e.key === 'Enter' && openMarketDetail(it.ref, { ref: it.ref, name: it.name, kind: it.kind, exchange: it.exchange })}
                className="ui-row-hover group flex h-9 cursor-pointer items-center gap-2.5 rounded-lg px-2.5"
              >
                <StarButton target={it.ref} name={it.name} on={starred.has(it.ref)} />
                <span className="truncate text-[13px] font-medium text-ink group-hover:text-primary">{it.name}</span>
                {board !== 'cn' && <KindTag q={it} />}
                <span className="font-mono text-[12px] text-muted">{board === 'cn' ? it.code : `${it.name}/${it.tag}`}</span>
                <span className="ml-auto shrink-0 text-[11px] text-muted">{board === 'cn' ? it.tag : EXCHANGE_LABEL[it.exchange]}</span>
              </div>
            ))
          )}
        </div>
      )}
    </div>
  )
}
