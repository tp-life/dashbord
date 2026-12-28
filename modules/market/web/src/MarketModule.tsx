import { useEffect, useLayoutEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import { createPortal } from 'react-dom'
import {
  ArrowDownWideNarrow,
  ArrowUpDown,
  ArrowUpToLine,
  Bell,
  Bitcoin,
  Building2,
  CandlestickChart,
  Check,
  ChevronDown,
  ChevronUp,
  Flame,
  Globe2,
  GripVertical,
  LayoutDashboard,
  Loader2,
  NotebookPen,
  Pencil,
  RefreshCw,
  Search,
  Settings2,
  Tag,
  Trash2,
  X,
} from 'lucide-react'
import { api, useEscape } from './runtime'
import { initialTab, readHash, writeHash } from './runtime'
import { ShellLayout, SidebarNav, type NavItem } from './runtime'
import { useRegisterCommands, useShell, type CommandItem } from './runtime'
import { Notice, Page, PageHeader, RowMenu, Segmented } from './runtime'
import { sortQuotes, type MarketSort } from './runtime'
import {
  BOARD_LABEL,
  collectGroups,
  displayCode,
  EXCHANGE_LABEL,
  fmtBig,
  fmtChange,
  fmtFunding,
  fmtPrice,
  isEquityBoard,
  marketApi,
  MOVER_PCT,
  openMarketDetail,
  toneText,
  useAlerts,
  useBoardQuotes,
  useMarketSettings,
  useNoteCounts,
  useSparks,
  useStarred,
  type Board,
  type Quote,
  type SearchItem,
  type TickerSettings,
} from './api'
import { AlertsPage, OverviewPage } from './Overview'
import { ChangePill, IndexCell, KindTag, PriceSpark, SessionBadge, StarButton } from './parts'
import { listActiveWarnings } from './runtime'
import { MarketFooterSettings } from './FooterSettings'

type MarketPage = Board | 'overview' | 'alerts'
const VALID: readonly MarketPage[] = ['cn', 'hk', 'us', 'crypto', 'overview', 'alerts']
const NAV: NavItem<MarketPage>[] = [
  { id: 'cn', label: 'A 股', icon: CandlestickChart },
  { id: 'hk', label: '港股', icon: Building2 },
  { id: 'us', label: '美股', icon: Globe2 },
  { id: 'crypto', label: '加密货币', icon: Bitcoin },
  { id: 'overview', label: '市场概览', icon: LayoutDashboard },
  { id: 'alerts', label: '价格提醒', icon: Bell },
]
const SORT_LABEL: Record<MarketSort, string> = { custom: '自定义顺序', up: '涨幅最大', down: '跌幅最大', amount: '成交额最高' }
const UNGROUPED = '__ungrouped__'

const BOARD_DESC: Record<Board, string> = {
  cn: '收藏的股票、指数和 ETF。行情来自腾讯，交易时段每 3 秒刷新；点击一行查看分时与 K 线。',
  hk: '收藏的港股与恒生系列指数。行情来自腾讯，交易时段每 3 秒刷新；点击一行查看分时与 K 线。',
  us: '收藏的美股、ETF 与三大指数。行情来自腾讯，交易时段每 3 秒刷新；点击一行查看分时与 K 线。',
  crypto: '收藏的币安、OKX 现货和 U 本位永续合约，每 3 秒刷新；币安不可用时自动改用 OKX。',
}

const SEARCH_PLACEHOLDER: Record<Board, string> = {
  cn: '搜索 A 股股票、指数、ETF：代码、名称或拼音首字母（如 600519、茅台、gzmt）',
  hk: '搜索港股、恒生指数：代码、名称或拼音（如 00700、腾讯、hsi）',
  us: '搜索美股、ETF、指数：代码或名称（如 AAPL、NVDA、苹果、ixic）',
  crypto: '搜索币种或交易对（如 BTC、ETHUSDT、SOL/USDC）',
}

/** 行情 module: full watchlists, search to add, group & drag to reorder. */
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
  useEffect(() => {
    if (!active) return
    const d = new Date()
    const today = `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, '0')}-${String(d.getDate()).padStart(2, '0')}`
    try {
      if (localStorage.getItem('dashbord_warnings_market_open_day') === today) return
    } catch {
      // ignore
    }
    listActiveWarnings('market_open')
      .then((list) => {
        if (list.length > 0) {
          try {
            localStorage.setItem('dashbord_warnings_market_open_day', today)
          } catch {
            // ignore
          }
          notify(`行情自我警示：${list.map((w) => w.text).join('；')}`)
        }
      })
      .catch(() => {})
  }, [active, notify])
  const saveTicker = (p: Partial<TickerSettings>) => saveSettings({ ...settings, ticker: { ...settings.ticker, ...p } }).catch((e) => notify('保存失败：' + e.message, true))

  const commands = useMemo<CommandItem[]>(
    () =>
      NAV.map((item) => ({
        id: `market.page.${item.id}`,
        category: '页面跳转',
        title: item.label,
        sub: `行情 · ${item.label}`,
        keywords: ['market', '行情', item.id],
        icon: item.icon,
        module: 'market',
        run: () => setBoard(item.id),
      })),
    [],
  )
  useRegisterCommands('market', commands)

  if (!active) return null
  return (
    <ShellLayout nav={<SidebarNav items={NAV} active={board} onSelect={setBoard} />} footer={<MarketFooterSettings onOpenAlerts={() => setBoard('alerts')} />}>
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
  const equity = isEquityBoard(board)
  const { notify } = useShell()
  const { data, error, loading, moves, reload } = useBoardQuotes(board, true)
  const { starred } = useStarred()
  const noteCounts = useNoteCounts()
  const { items: allAlerts } = useAlerts()
  const alertCounts = useMemo(() => {
    const m: Record<string, number> = {}
    for (const a of allAlerts || []) {
      if (a.enabled) m[a.ref] = (m[a.ref] || 0) + 1
    }
    return m
  }, [allAlerts])
  const [sort, setSort] = useState<MarketSort>('custom')
  const [groupFilter, setGroupFilter] = useState<string>('')
  const [moversOnly, setMoversOnly] = useState(false)
  const [renaming, setRenaming] = useState<{ from: string; to: string } | null>(null)
  const items = data?.items || []

  const groups = useMemo(() => (data?.starred ? collectGroups(items) : []), [data?.starred, items])
  const groupCounts = useMemo(() => {
    const m = new Map<string, number>()
    for (const q of items) {
      const k = q.group || UNGROUPED
      m.set(k, (m.get(k) || 0) + 1)
    }
    return m
  }, [items])
  const hasUngrouped = data?.starred && groups.length > 0 && (groupCounts.get(UNGROUPED) || 0) > 0
  const activeGroup = groupFilter && (groupFilter === UNGROUPED ? hasUngrouped : groups.includes(groupFilter)) ? groupFilter : ''

  const [reviewing, setReviewing] = useState(false)
  /** 根据当前分组生成笔记。无参数，返回异步完成信号，网络或模型异常由通知展示。 */
  async function reviewGroup() {
    if (reviewing) return
    setReviewing(true)
    try {
      // 仅传分组标识，后端按自选列表重新抓取，避免排序与异动筛选影响复盘。
      const group = activeGroup === UNGROUPED ? '' : activeGroup || undefined
      const result = await api<{ note_id: string }>('/api/market/review', { method: 'POST', body: JSON.stringify({ board, group }) })
      notify('复盘已存入笔记', { link: { module: 'notes', tab: result.note_id }, actionLabel: '打开笔记' })
    } catch (error) { notify(error instanceof Error ? error.message : '生成复盘失败', true) }
    finally { setReviewing(false) }
  }

  const shown = useMemo(() => {
    let f = items
    if (activeGroup === UNGROUPED) f = f.filter((q) => !q.group)
    else if (activeGroup) f = f.filter((q) => q.group === activeGroup)
    if (moversOnly) f = f.filter((q) => q.price > 0 && Math.abs(q.change_pct) >= MOVER_PCT)
    return sortQuotes(f, sort)
  }, [items, sort, activeGroup, moversOnly])

  const [manualTick, setManualTick] = useState(0)
  const sparkRefreshKey = `${data?.status || ''}:${data?.fetched_at ? new Date(data.fetched_at).toDateString() : ''}`
  const sparks = useSparks(
    useMemo(() => items.map((q) => q.ref), [items]),
    true,
    sparkRefreshKey,
    manualTick,
  )

  // Drag to reorder (desktop) / arrow reorder mode (mobile), custom order, starred list only, when viewing all items.
  const [order, setOrder] = useState<string[] | null>(null)
  const [reordering, setReordering] = useState(false)
  const [savingOrder, setSavingOrder] = useState(false)
  const dragRef = useRef<string | null>(null)
  const rows = useMemo(() => {
    if (!order) return shown
    const by = new Map(items.map((q) => [q.ref, q]))
    return order.map((r) => by.get(r)).filter(Boolean) as Quote[]
  }, [order, shown, items])
  const canDrag = !!data?.starred && sort === 'custom' && !activeGroup && !moversOnly
  const hasAnySpark = useMemo(() => rows.some((q) => (sparks[q.ref]?.length || 0) >= 2), [rows, sparks])

  useEffect(() => {
    if (!canDrag && reordering) {
      setReordering(false)
      setOrder(null)
    }
  }, [canDrag, reordering])

  const commitOrder = async (refs: string[]) => {
    setSavingOrder(true)
    try {
      await marketApi.reorder(board, refs)
    } catch (e: any) {
      notify('保存顺序失败：' + e.message, true)
    } finally {
      setSavingOrder(false)
      setOrder(null)
    }
  }

  const startReorder = () => {
    setOrder(items.map((x) => x.ref))
    setReordering(true)
  }
  const moveOrder = (ref: string, toIdx: number) => {
    setOrder((prev) => {
      const list = prev ? [...prev] : items.map((x) => x.ref)
      const from = list.indexOf(ref)
      if (from < 0) return list
      const target = Math.max(0, Math.min(list.length - 1, toIdx))
      if (from === target) return list
      list.splice(from, 1)
      list.splice(target, 0, ref)
      return list
    })
  }
  const cancelReorder = () => {
    setReordering(false)
    setOrder(null)
  }
  const finishReorder = async () => {
    const current = order
    if (current && current.join() !== items.map((x) => x.ref).join()) {
      await commitOrder(current)
    } else {
      setOrder(null)
    }
    setReordering(false)
  }

  const commitRename = async () => {
    if (!renaming) return
    const next = renaming.to.trim()
    if (!next || next === renaming.from) {
      setRenaming(null)
      return
    }
    try {
      await marketApi.renameGroup(board, renaming.from, next)
      if (groupFilter === renaming.from) setGroupFilter(next)
      setRenaming(null)
    } catch (e: any) {
      notify('重命名失败：' + e.message, true)
    }
  }

  const dissolveGroup = async (g: string) => {
    try {
      await marketApi.renameGroup(board, g, '')
      if (groupFilter === g) setGroupFilter('')
    } catch (e: any) {
      notify('取消分组失败：' + e.message, true)
    }
  }

  return (
    <Page>
      <PageHeader
        title={BOARD_LABEL[board]}
        description={BOARD_DESC[board]}
        meta={
          <>
            {equity ? <SessionBadge status={data?.status} /> : data && <span>{data.route === 'proxyd' ? '经 proxyd 代理访问' : '直连交易所'}</span>}
            {data && <span>{data.starred ? `收藏 ${items.length} 个` : '还没有收藏，下面是默认列表'}</span>}
          </>
        }
        actions={<>{data?.starred && <button type="button" className="ui-btn ui-btn-sm" disabled={reviewing || data.stale} title="将当前分组报价交给已配置的 AI，生成复盘并存入笔记" onClick={reviewGroup}>{reviewing ? '正在生成…' : 'AI 复盘存笔记'}</button>}{upColor}</>}
      />

      <SymbolSearch board={board} starred={starred} defaultGroup={activeGroup && activeGroup !== UNGROUPED ? activeGroup : undefined} />

      {error && <Notice tone="error">{error}</Notice>}

      {equity && data?.indices && data.indices.length > 0 && (
        <div className="ui-card grid grid-cols-2 gap-1 p-1.5 sm:grid-cols-3">
          {data.indices.map((q) => (
            <IndexCell key={q.ref} q={q} move={moves[q.ref]} />
          ))}
        </div>
      )}

      {data?.starred && groups.length > 0 && (
        <div className="flex flex-wrap items-center gap-1.5">
          <button
            type="button"
            onClick={() => setGroupFilter('')}
            className={`inline-flex h-7 items-center gap-1 rounded-full border px-2.5 text-[12px] transition-colors ${
              activeGroup === '' ? 'border-primary/40 bg-primary-soft font-medium text-primary-ink' : 'border-hairline bg-surface text-muted hover:text-ink'
            }`}
          >
            全部
            <span className="font-mono text-[11px] opacity-75">{items.length}</span>
          </button>
          {groups.map((g) => {
            const on = activeGroup === g
            return (
              <button
                key={g}
                type="button"
                onClick={() => setGroupFilter(on ? '' : g)}
                className={`inline-flex h-7 items-center gap-1 rounded-full border px-2.5 text-[12px] transition-colors ${
                  on ? 'border-primary/40 bg-primary-soft font-medium text-primary-ink' : 'border-hairline bg-surface text-muted hover:text-ink'
                }`}
              >
                <Tag className="h-3 w-3 opacity-70" />
                {g}
                <span className="font-mono text-[11px] opacity-75">{groupCounts.get(g) || 0}</span>
              </button>
            )
          })}
          {hasUngrouped && (
            <button
              type="button"
              onClick={() => setGroupFilter(activeGroup === UNGROUPED ? '' : UNGROUPED)}
              className={`inline-flex h-7 items-center gap-1 rounded-full border px-2.5 text-[12px] transition-colors ${
                activeGroup === UNGROUPED ? 'border-primary/40 bg-primary-soft font-medium text-primary-ink' : 'border-hairline bg-surface text-muted hover:text-ink'
              }`}
            >
              未分组
              <span className="font-mono text-[11px] opacity-75">{groupCounts.get(UNGROUPED) || 0}</span>
            </button>
          )}
          {activeGroup && activeGroup !== UNGROUPED && (
            <div className="ml-auto flex items-center gap-1">
              {renaming?.from === activeGroup ? (
                <form
                  className="inline-flex items-center gap-1"
                  onSubmit={(e) => {
                    e.preventDefault()
                    commitRename()
                  }}
                >
                  <input
                    autoFocus
                    maxLength={20}
                    value={renaming.to}
                    onChange={(e) => setRenaming({ ...renaming, to: e.target.value })}
                    onKeyDown={(e) => e.key === 'Escape' && setRenaming(null)}
                    className="ui-input h-7 w-28 px-2 text-[12px]"
                  />
                  <button type="submit" className="ui-icon-btn h-7 w-7 text-primary" title="确认">
                    <Check className="h-3.5 w-3.5" />
                  </button>
                  <button type="button" className="ui-icon-btn h-7 w-7" title="取消" onClick={() => setRenaming(null)}>
                    <X className="h-3.5 w-3.5" />
                  </button>
                </form>
              ) : (
                <>
                  <button
                    type="button"
                    className="inline-flex h-7 items-center gap-1 rounded-md px-2 text-[12px] text-muted hover:bg-surface-strong hover:text-ink"
                    onClick={() => setRenaming({ from: activeGroup, to: activeGroup })}
                  >
                    <Pencil className="h-3 w-3" /> 重命名
                  </button>
                  <button
                    type="button"
                    className="inline-flex h-7 items-center gap-1 rounded-md px-2 text-[12px] text-muted hover:bg-surface-strong hover:text-tone-error"
                    title="移除该分组标签（保留标的收藏）"
                    onClick={() => dissolveGroup(activeGroup)}
                  >
                    <X className="h-3 w-3" /> 解散分组
                  </button>
                </>
              )}
            </div>
          )}
        </div>
      )}

      <div className="ui-card @container overflow-hidden">
        <div className="flex flex-wrap items-center justify-between gap-2 border-b border-hairline-soft px-3 py-2 sm:px-4">
          <span className="min-w-0 text-[12px] text-muted">
            {!data ? (
              ''
            ) : reordering ? (
              '点击箭头调整顺序，完成后保存'
            ) : !data.starred ? (
              <>
                <span className="hidden @[760px]:inline">还没有收藏：在上方搜索添加，或点每行右侧的 ☆</span>
                <span className="@[760px]:hidden">默认列表 · 点每行 ☆ 收藏</span>
              </>
            ) : canDrag ? (
              <>
                <span className="hidden @[760px]:inline">拖动左侧手柄调整顺序，首页卡片使用同样的顺序；点每行标签可设置分组</span>
                <span className="@[760px]:hidden">点击查看分时与 K 线</span>
              </>
            ) : (
              `按${SORT_LABEL[sort]}排列${activeGroup ? ` · ${activeGroup === UNGROUPED ? '未分组' : `分组「${activeGroup}」`}` : ''}${moversOnly ? ` · 仅看异动 ±${MOVER_PCT}%` : ''}`
            )}
          </span>
          <div className="ml-auto flex shrink-0 items-center gap-1">
            {reordering ? (
              <>
                <button type="button" onClick={cancelReorder} disabled={savingOrder} className="ui-btn ui-btn-ghost ui-btn-sm">
                  取消
                </button>
                <button type="button" onClick={finishReorder} disabled={savingOrder} className="ui-btn ui-btn-primary ui-btn-sm">
                  {savingOrder ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Check className="h-3.5 w-3.5" />}
                  完成
                </button>
              </>
            ) : (
              <>
                {canDrag && rows.length > 1 && (
                  <button
                    type="button"
                    onClick={startReorder}
                    className="inline-flex h-7 items-center gap-1 rounded-md px-2 text-[12px] text-muted hover:bg-surface-strong hover:text-ink @[760px]:hidden"
                  >
                    <ArrowUpDown className="h-3.5 w-3.5" />
                    调序
                  </button>
                )}
                <button
                  type="button"
                  onClick={() => setMoversOnly((v) => !v)}
                  title={`仅显示当日涨跌幅超过 ±${MOVER_PCT}% 的标的`}
                  className={`inline-flex h-7 items-center gap-1 rounded-md px-2 text-[12px] transition-colors ${
                    moversOnly ? 'bg-tone-warn-soft font-medium text-tone-warn' : 'text-muted hover:bg-surface-strong hover:text-ink'
                  }`}
                >
                  <Flame className="h-3.5 w-3.5" />
                  异动 ±{MOVER_PCT}%
                </button>
                <RowMenu
                  size="sm"
                  icon={ArrowDownWideNarrow}
                  label={`排序：${SORT_LABEL[sort]}`}
                  items={(Object.keys(SORT_LABEL) as MarketSort[]).map((k) => ({ label: SORT_LABEL[k], checked: sort === k, onClick: () => setSort(k) }))}
                />
                <button
                  type="button"
                  onClick={() => {
                    void reload()
                    setManualTick((n) => n + 1)
                  }}
                  title="刷新"
                  aria-label="刷新"
                  className="ui-icon-btn h-7 w-7"
                >
                  <RefreshCw className={`h-3.5 w-3.5 ${loading && !data ? 'animate-spin text-primary' : ''}`} />
                </button>
              </>
            )}
          </div>
        </div>

        {/* Mobile / narrow card list (< 760px container width): no horizontal scroll */}
        <div className="divide-y divide-hairline-soft @[760px]:hidden">
          {!data ? (
            <div className="py-10 text-center text-muted">
              <Loader2 className="mx-auto h-5 w-5 animate-spin" />
            </div>
          ) : rows.length === 0 ? (
            <div className="px-4 py-10 text-center text-[13px] text-muted">
              {moversOnly ? (
                <>
                  暂无涨跌幅超过 ±{MOVER_PCT}% 的标的 ·{' '}
                  <button type="button" className="text-primary hover:underline" onClick={() => setMoversOnly(false)}>
                    显示全部
                  </button>
                </>
              ) : (
                '该筛选条件下暂无标的'
              )}
            </div>
          ) : reordering ? (
            rows.map((q, idx) => (
              <div key={q.ref} className="flex items-center gap-2.5 px-3 py-2.5">
                <span className="w-5 shrink-0 text-center font-mono text-[11px] tabular-nums text-muted-soft">{idx + 1}</span>
                <div className="min-w-0 flex-1">
                  <div className="flex min-w-0 items-center gap-1.5">
                    <span className="truncate text-[13.5px] font-medium text-ink">{q.name}</span>
                    <KindTag q={q} />
                  </div>
                  <div className="mt-0.5 flex items-center gap-1.5 text-[11px] text-muted">
                    <span className="truncate font-mono">{displayCode(q)}</span>
                    {q.group && <span className="truncate rounded bg-primary-soft/80 px-1 text-[10px] text-primary-ink">{q.group}</span>}
                  </div>
                </div>
                <div className="flex shrink-0 items-center gap-0.5">
                  <button
                    type="button"
                    disabled={idx === 0 || savingOrder}
                    onClick={() => moveOrder(q.ref, 0)}
                    title="置顶"
                    aria-label={`置顶 ${q.name}`}
                    className="ui-icon-btn h-8 w-8 disabled:opacity-30"
                  >
                    <ArrowUpToLine className="h-4 w-4" />
                  </button>
                  <button
                    type="button"
                    disabled={idx === 0 || savingOrder}
                    onClick={() => moveOrder(q.ref, idx - 1)}
                    title="上移"
                    aria-label={`上移 ${q.name}`}
                    className="ui-icon-btn h-8 w-8 disabled:opacity-30"
                  >
                    <ChevronUp className="h-4 w-4" />
                  </button>
                  <button
                    type="button"
                    disabled={idx === rows.length - 1 || savingOrder}
                    onClick={() => moveOrder(q.ref, idx + 1)}
                    title="下移"
                    aria-label={`下移 ${q.name}`}
                    className="ui-icon-btn h-8 w-8 disabled:opacity-30"
                  >
                    <ChevronDown className="h-4 w-4" />
                  </button>
                </div>
              </div>
            ))
          ) : (
            rows.map((q) => (
              <div
                key={q.ref}
                role="button"
                tabIndex={0}
                onClick={() => openMarketDetail(q.ref, q)}
                onKeyDown={(e) => {
                  if (e.key === 'Enter' || e.key === ' ') {
                    e.preventDefault()
                    openMarketDetail(q.ref, q)
                  }
                }}
                className="cursor-pointer px-3 py-2.5 transition-colors hover:bg-surface-strong/40 active:bg-surface-strong/60"
              >
                <div className="flex items-center gap-2.5">
                  <div className="min-w-0 flex-1">
                    <div className="flex min-w-0 items-center gap-1.5">
                      <span className="truncate text-[14px] font-medium leading-snug text-ink">{q.name}</span>
                      <KindTag q={q} />
                      {(alertCounts[q.ref] || 0) > 0 && (
                        <button
                          type="button"
                          title={`${alertCounts[q.ref]} 条活跃提醒`}
                          onClick={(e) => {
                            e.stopPropagation()
                            openMarketDetail(q.ref, q, 'alerts')
                          }}
                          className="inline-flex shrink-0 items-center gap-0.5 rounded bg-tone-warn-soft px-1 text-[10px] leading-[15px] text-tone-warn hover:brightness-95"
                        >
                          <Bell className="h-2.5 w-2.5" />
                          {alertCounts[q.ref]}
                        </button>
                      )}
                      {(noteCounts[q.ref] || 0) > 0 && (
                        <button
                          type="button"
                          title={`${noteCounts[q.ref]} 篇关联笔记`}
                          onClick={(e) => {
                            e.stopPropagation()
                            openMarketDetail(q.ref, q, 'notes')
                          }}
                          className="inline-flex shrink-0 items-center gap-0.5 rounded bg-surface-strong px-1 text-[10px] leading-[15px] text-muted hover:text-ink"
                        >
                          <NotebookPen className="h-2.5 w-2.5" />
                          {noteCounts[q.ref]}
                        </button>
                      )}
                    </div>
                    <div className="mt-0.5 flex min-w-0 items-center gap-1.5 text-[11px] text-muted">
                      <span className="truncate font-mono">{displayCode(q)}</span>
                      {!equity && <span className="shrink-0">{EXCHANGE_LABEL[q.exchange]}</span>}
                    </div>
                  </div>
                  <div className="shrink-0 text-right">
                    <div
                      key={moves[q.ref]?.at}
                      className={`inline-block rounded px-1 font-mono text-[14px] font-semibold leading-snug tabular-nums ${q.price ? 'text-ink' : 'text-muted'} ${moves[q.ref] ? (moves[q.ref].dir > 0 ? 'mk-flash-rise' : 'mk-flash-fall') : ''}`}
                    >
                      {fmtPrice(q, q.price)}
                    </div>
                    <div className={`px-1 font-mono text-[11px] leading-tight tabular-nums ${toneText(q.change)}`}>
                      {q.price ? fmtChange(q, q.change) : '—'}
                    </div>
                  </div>
                  <ChangePill pct={q.change_pct} has={q.price > 0} className="min-w-[68px] shrink-0 py-1 text-[12px]" />
                </div>

                <div className="mt-2 flex items-center justify-between gap-2">
                  <div className="flex min-w-0 flex-1 items-center gap-2.5 text-[11px] text-muted">
                    {hasAnySpark && <PriceSpark values={sparks[q.ref]} base={equity ? q.prev_close : undefined} className="h-5 w-14 shrink-0" />}
                    <div className="flex min-w-0 flex-wrap items-center gap-x-2.5 gap-y-0.5 font-mono tabular-nums">
                      <span>
                        <span className="font-sans text-muted-soft">{equity ? '额 ' : '24h '}</span>
                        <span className="text-body">{fmtBig(q.amount)}</span>
                      </span>
                      {equity ? (
                        q.turnover ? (
                          <span>
                            <span className="font-sans text-muted-soft">换手 </span>
                            <span className="text-body">{q.turnover.toFixed(2)}%</span>
                          </span>
                        ) : null
                      ) : q.kind === 'perp' ? (
                        <span>
                          <span className="font-sans text-muted-soft">费率 </span>
                          <span className={toneText(q.funding_rate || 0)}>{fmtFunding(q.funding_rate)}</span>
                        </span>
                      ) : null}
                    </div>
                  </div>
                  <div className="flex shrink-0 items-center gap-1" onClick={(e) => e.stopPropagation()}>
                    {data.starred ? (
                      <>
                        <GroupTag refKey={q.ref} group={q.group || ''} groups={groups} alwaysVisible />
                        <button
                          type="button"
                          title="取消收藏"
                          aria-label={`取消收藏 ${q.name}`}
                          className="ui-icon-btn h-7 w-7 text-muted-soft hover:text-tone-error"
                          onClick={(e) => {
                            e.stopPropagation()
                            marketApi.unstar(q.ref).catch((err) => notify('取消收藏失败：' + err.message, true))
                          }}
                        >
                          <Trash2 className="h-3.5 w-3.5" />
                        </button>
                      </>
                    ) : (
                      <StarButton target={q.ref} name={q.name} on={starred.has(q.ref)} className="h-7 w-7" />
                    )}
                  </div>
                </div>
              </div>
            ))
          )}
        </div>

        {/* Desktop table (>= 760px container width) */}
        <div className="hidden overflow-x-auto @[760px]:block">
          <table className="ui-table min-w-[820px]">
            <thead>
              <tr>
                <th className="w-8 !pl-3 !pr-0" aria-label="排序" />
                <th>名称</th>
                <th className="text-right">最新价</th>
                <th className="text-right">涨跌</th>
                <th className="text-right">涨跌幅</th>
                <th className="text-right">{equity ? '成交额' : '24h 成交额'}</th>
                <th className="text-right">{equity ? '换手率' : '资金费率'}</th>
                <th>{equity ? '今日走势' : '24h 走势'}</th>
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
              ) : rows.length === 0 ? (
                <tr>
                  <td colSpan={9} className="py-10 text-center text-[13px] text-muted">
                    {moversOnly ? (
                      <>
                        暂无涨跌幅超过 ±{MOVER_PCT}% 的标的 ·{' '}
                        <button type="button" className="text-primary hover:underline" onClick={() => setMoversOnly(false)}>
                          显示全部
                        </button>
                      </>
                    ) : (
                      '该筛选条件下暂无标的'
                    )}
                  </td>
                </tr>
              ) : (
                rows.map((q) => (
                  <tr
                    key={q.ref}
                    className="group cursor-pointer"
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
                      <div className="flex min-w-0 items-center gap-1.5">
                        <span className="truncate font-medium text-ink">{q.name}</span>
                        <KindTag q={q} />
                        {data.starred && <GroupTag refKey={q.ref} group={q.group || ''} groups={groups} />}
                        {(alertCounts[q.ref] || 0) > 0 && (
                          <button
                            type="button"
                            title={`${alertCounts[q.ref]} 条活跃提醒`}
                            onClick={(e) => {
                              e.stopPropagation()
                              openMarketDetail(q.ref, q, 'alerts')
                            }}
                            className="inline-flex shrink-0 items-center gap-0.5 rounded bg-tone-warn-soft px-1 text-[10.5px] leading-[16px] text-tone-warn hover:brightness-95"
                          >
                            <Bell className="h-2.5 w-2.5" />
                            {alertCounts[q.ref]}
                          </button>
                        )}
                        {(noteCounts[q.ref] || 0) > 0 && (
                          <button
                            type="button"
                            title={`${noteCounts[q.ref]} 篇关联笔记`}
                            onClick={(e) => {
                              e.stopPropagation()
                              openMarketDetail(q.ref, q, 'notes')
                            }}
                            className="inline-flex shrink-0 items-center gap-0.5 rounded bg-surface-strong px-1 text-[10.5px] leading-[16px] text-muted hover:text-ink"
                          >
                            <NotebookPen className="h-2.5 w-2.5" />
                            {noteCounts[q.ref]}
                          </button>
                        )}
                      </div>
                      <div className="font-mono text-[11px] text-muted">
                        {displayCode(q)}
                        {!equity && <span className="ml-1.5 font-sans">{EXCHANGE_LABEL[q.exchange]}</span>}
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
                    <td className={`!py-2 text-right font-mono tabular-nums ${equity ? 'text-body' : toneText(q.funding_rate || 0)}`}>
                      {equity ? (q.turnover ? `${q.turnover.toFixed(2)}%` : '—') : q.kind === 'perp' ? fmtFunding(q.funding_rate) : '—'}
                    </td>
                    <td className="!py-2">
                      <PriceSpark values={sparks[q.ref]} base={equity ? q.prev_close : undefined} className="h-7 w-24" />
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

/** Inline group pill + portaled popover for assigning or creating a watchlist group. */
function GroupTag({ refKey, group, groups, alwaysVisible }: { refKey: string; group: string; groups: string[]; alwaysVisible?: boolean }) {
  const { notify, mobileLayout } = useShell()
  const [open, setOpen] = useState(false)
  const [input, setInput] = useState('')
  const [busy, setBusy] = useState(false)
  const btn = useRef<HTMLButtonElement | null>(null)
  const pop = useRef<HTMLDivElement | null>(null)
  const [pos, setPos] = useState({ top: 0, left: 0, up: false })
  useEscape(open, () => setOpen(false))

  useLayoutEffect(() => {
    if (!open || !btn.current) return
    const r = btn.current.getBoundingClientRect()
    const w = 220
    const up = r.bottom + 220 > window.innerHeight
    setPos({ top: up ? r.top - 6 : r.bottom + 6, left: Math.max(8, Math.min(r.left, window.innerWidth - w - 8)), up })
  }, [open])

  useEffect(() => {
    if (!open) return
    const close = (e: Event) => {
      const t = e.target as Node
      if (pop.current?.contains(t) || btn.current?.contains(t)) return
      setOpen(false)
    }
    const onScroll = (e: Event) => {
      if (pop.current?.contains(e.target as Node)) return
      setOpen(false)
    }
    document.addEventListener('pointerdown', close)
    window.addEventListener('scroll', onScroll, true)
    return () => {
      document.removeEventListener('pointerdown', close)
      window.removeEventListener('scroll', onScroll, true)
    }
  }, [open])

  const apply = async (next: string) => {
    setBusy(true)
    try {
      await marketApi.setGroup(refKey, next.trim())
      setOpen(false)
      setInput('')
    } catch (e: any) {
      notify('设置分组失败：' + e.message, true)
    } finally {
      setBusy(false)
    }
  }

  return (
    <>
      <button
        ref={btn}
        type="button"
        onClick={(e) => {
          e.stopPropagation()
          setOpen((v) => !v)
        }}
        title={group ? `分组：${group}（点击修改）` : '设置分组'}
        className={`inline-flex shrink-0 items-center gap-0.5 rounded px-1.5 text-[10.5px] leading-[17px] transition-opacity ${
          group
            ? 'bg-primary-soft/80 text-primary-ink hover:bg-primary-soft'
            : alwaysVisible
              ? 'border border-dashed border-hairline text-muted hover:border-primary/40 hover:text-ink'
              : 'border border-dashed border-hairline text-muted opacity-100 hover:border-primary/40 hover:text-ink sm:opacity-0 sm:group-hover:opacity-100 sm:focus-visible:opacity-100'
        }`}
      >
        {group || '+ 分组'}
      </button>
      {open &&
        createPortal(
          <div
            ref={pop}
            onClick={(e) => e.stopPropagation()}
            style={{ top: pos.top, left: pos.left, translate: pos.up ? '0 -100%' : undefined }}
            className="ui-glass-menu fixed z-[75] w-[220px] rounded-xl border p-2 shadow-xl"
          >
            <form
              className="flex items-center gap-1"
              onSubmit={(e) => {
                e.preventDefault()
                if (input.trim()) apply(input)
              }}
            >
              <input
                autoFocus={!mobileLayout || groups.length === 0}
                maxLength={20}
                disabled={busy}
                value={input}
                onChange={(e) => setInput(e.target.value)}
                placeholder="输入新分组名，回车保存"
                className="ui-input h-8 min-w-0 flex-1 px-2 text-[12px] sm:h-7"
              />
              {input.trim() && (
                <button type="submit" disabled={busy} className="ui-icon-btn h-8 w-8 text-primary sm:h-7 sm:w-7" title="保存">
                  <Check className="h-3.5 w-3.5" />
                </button>
              )}
            </form>
            {groups.length > 0 && (
              <div className="mt-1.5 max-h-40 overflow-y-auto border-t border-hairline-soft pt-1">
                {groups.map((g) => (
                  <button
                    key={g}
                    type="button"
                    disabled={busy}
                    onClick={() => apply(g)}
                    className="flex h-9 w-full items-center gap-2 rounded-md px-2 text-left text-[12px] text-body hover:bg-surface-strong hover:text-ink sm:h-7"
                  >
                    <Check className={`h-3 w-3 shrink-0 ${group === g ? 'text-primary opacity-100' : 'opacity-0'}`} />
                    <span className="truncate">{g}</span>
                  </button>
                ))}
              </div>
            )}
            {group && (
              <div className="mt-1 border-t border-hairline-soft pt-1">
                <button
                  type="button"
                  disabled={busy}
                  onClick={() => apply('')}
                  className="flex h-9 w-full items-center gap-2 rounded-md px-2 text-left text-[12px] text-muted hover:bg-surface-strong hover:text-tone-error sm:h-7"
                >
                  <X className="h-3 w-3 shrink-0" />
                  移出分组
                </button>
              </div>
            )}
          </div>,
          document.body,
        )}
    </>
  )
}

/** Search box with a result list; ☆ stars, a click opens the chart. */
function SymbolSearch({ board, starred, defaultGroup }: { board: Board; starred: Set<string>; defaultGroup?: string }) {
  const equity = isEquityBoard(board)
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
        <Search className="pointer-events-none absolute left-3.5 top-1/2 h-4 w-4 -translate-y-1/2 text-muted-soft sm:left-4" />
        <input
          value={q}
          onChange={(e) => setQ(e.target.value)}
          onKeyDown={(e) => e.key === 'Escape' && setQ('')}
          placeholder={SEARCH_PLACEHOLDER[board]}
          className="h-11 w-full bg-transparent pl-9 pr-10 text-[16px] text-ink outline-none placeholder:text-muted-soft sm:pl-10 sm:text-[13px]"
        />
        {busy ? (
          <Loader2 className="absolute right-3.5 top-1/2 h-4 w-4 -translate-y-1/2 animate-spin text-muted sm:right-4" />
        ) : q ? (
          <button
            type="button"
            aria-label="清空搜索"
            onClick={(e) => {
              e.preventDefault()
              setQ('')
            }}
            className="ui-icon-btn absolute right-2 top-1/2 h-7 w-7 -translate-y-1/2 sm:right-2.5"
          >
            <X className="h-3.5 w-3.5" />
          </button>
        ) : null}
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
                className="ui-row-hover group flex min-h-11 cursor-pointer items-center gap-2.5 rounded-lg px-2.5 py-1.5 sm:min-h-9 sm:py-0"
              >
                <StarButton target={it.ref} name={it.name} group={defaultGroup} on={starred.has(it.ref)} className="h-7 w-7 sm:h-6 sm:w-6" />
                <div className="flex min-w-0 flex-1 flex-col sm:flex-row sm:items-center sm:gap-2">
                  <div className="flex min-w-0 items-center gap-1.5">
                    <span className="truncate text-[13px] font-medium text-ink group-hover:text-primary">{it.name}</span>
                    {!equity && <KindTag q={it} />}
                  </div>
                  <span className="truncate font-mono text-[11px] text-muted sm:text-[12px]">{equity ? it.code : `${it.name}/${it.tag}`}</span>
                </div>
                <span className="ml-auto shrink-0 text-[11px] text-muted">{equity ? it.tag : EXCHANGE_LABEL[it.exchange]}</span>
              </div>
            ))
          )}
        </div>
      )}
    </div>
  )
}
