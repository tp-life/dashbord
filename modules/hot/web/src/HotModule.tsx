import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { CheckCheck, Combine, Flame, GripVertical, History, LayoutGrid, Loader2, Newspaper, RefreshCw, Settings, TrendingUp, Undo2 } from 'lucide-react'
import { ShellLayout, SidebarNav, type NavItem } from './runtime'
import { initialTab, readHash, writeHash } from './runtime'
import { useRegisterCommands, useShell, type CommandItem } from './runtime'
import { useLiveEvent } from './runtime'
import { Switch } from './runtime'
import { Card, EmptyState, Notice, Page, PageHeader, Pill, RowMenu, Segmented, Tag, Toolbar } from './runtime'
import { Widget } from './runtime'
import { agoUnix, hotApi, sourceLabel, webUrl, type HotAggregate, type HotCluster, type HotListItem, type HotSourceView } from './api'
import { BriefingDrawer, ClusterDetailDrawer } from './DetailDrawer'
import { HistoryTab } from './HistoryTab'
import { SparkSVG } from './SparkSVG'
import { useModuleSettingsTab } from './runtime'

type HotTab = 'aggregate' | 'sources' | 'history' | 'settings'
type Category = 'all' | 'tech' | 'general'
type SourceCard = { source: HotSourceView; items: HotListItem[] }
const VALID_TABS: readonly HotTab[] = ['aggregate', 'sources', 'history', 'settings']
const NAV: NavItem<HotTab>[] = [
  { id: 'aggregate', label: '聚合趋势', icon: TrendingUp },
  { id: 'sources', label: '分源榜单', icon: LayoutGrid },
  { id: 'history', label: '历史热点', icon: History },
  { id: 'settings', label: '设置与关键词', icon: Settings },
]

const isTyping = (t: EventTarget | null) => t instanceof HTMLElement && (t.isContentEditable || ['INPUT', 'TEXTAREA', 'SELECT'].includes(t.tagName))

export function HotModule({ active }: { active: boolean }) {
  const { notify } = useShell()
  const [tab, setTab] = useState<HotTab>(() => initialTab('hot', VALID_TABS, 'aggregate'))
  const [category, setCategory] = useState<Category>('all')
  const [risingOnly, setRisingOnly] = useState(false)
  const [matchedOnly, setMatchedOnly] = useState(false)
  const [unseenOnly, setUnseenOnly] = useState(false)
  const [agg, setAgg] = useState<HotAggregate | null>(null)
  const [cards, setCards] = useState<SourceCard[] | null>(null)
  const [error, setError] = useState('')
  const [refreshing, setRefreshing] = useState('') // '' | 'all' | source ID
  const [merging, setMerging] = useState(false)
  const [selected, setSelected] = useState<{ id: string; initial?: HotCluster } | null>(null)
  const [briefing, setBriefing] = useState(false)
  const [cursor, setCursor] = useState(-1)
  // Topics opened in this visit, so every list dims them at once.
  const [seen, setSeen] = useState<Set<string>>(() => new Set())
  const [defaultsReady, setDefaultsReady] = useState(false)

  useEffect(() => {
    const onHash = () => {
      const h = readHash()
      if (h.module === 'hot' && VALID_TABS.includes(h.tab as HotTab)) setTab(h.tab as HotTab)
    }
    window.addEventListener('hashchange', onHash)
    return () => window.removeEventListener('hashchange', onHash)
  }, [])

  // The saved default view and category apply once, when the module is first opened. A link to a page
  // wins over the default view.
  const linked = useRef<boolean | null>(null)
  if (linked.current === null) {
    const h = readHash()
    linked.current = h.module === 'hot' && VALID_TABS.includes(h.tab as HotTab)
  }
  useEffect(() => {
    if (!active || defaultsReady) return
    hotApi
      .settings()
      .then((s) => {
        setCategory(s.default_category)
        if (!linked.current && s.default_view === 'sources') setTab((t) => (t === 'aggregate' ? 'sources' : t))
      })
      .catch(() => {})
      .finally(() => setDefaultsReady(true))
  }, [active, defaultsReady])
  const wasActive = useRef(active)
  useEffect(() => {
    const entering = active && !wasActive.current
    wasActive.current = active
    if (entering) {
      // Coming from another module through a link to one of our pages: that page wins over the last
      // one shown here. (The shell activates us before our own hashchange listener runs.)
      const h = readHash()
      if (h.module === 'hot' && h.tab !== tab && VALID_TABS.includes(h.tab as HotTab)) {
        linked.current = true
        setTab(h.tab as HotTab)
        return
      }
    }
    if (active && defaultsReady) writeHash('hot', tab)
  }, [active, tab, defaultsReady])

  // Only the latest request may write: switching filters quickly must not show an older answer.
  const aggSeq = useRef(0)
  const loadAgg = useCallback(() => {
    const n = ++aggSeq.current
    hotApi.aggregate({ category, rising: risingOnly, matched: matchedOnly, unseen: unseenOnly }).then(
      (r) => {
        if (n !== aggSeq.current) return
        setAgg(r)
        setError('')
      },
      (e) => n === aggSeq.current && setError(e.message),
    )
  }, [category, risingOnly, matchedOnly, unseenOnly])

  const cardSeq = useRef(0)
  const loadCards = useCallback(() => {
    const n = ++cardSeq.current
    hotApi.bySource().then(
      (r) => {
        if (n !== cardSeq.current) return
        setCards(r.cards || [])
        setError('')
      },
      (e) => n === cardSeq.current && setError(e.message),
    )
  }, [])

  const reload = useCallback(() => {
    if (tab === 'aggregate') loadAgg()
    else if (tab === 'sources') loadCards()
  }, [tab, loadAgg, loadCards])

  const hotViewKey = `${tab}|${category}|${risingOnly ? 1 : 0}|${matchedOnly ? 1 : 0}|${unseenOnly ? 1 : 0}`
  const loadedHotKeyRef = useRef('')
  const hotDirtyRef = useRef(false)
  useEffect(() => {
    if (!active || !defaultsReady) return
    if (loadedHotKeyRef.current === hotViewKey && !hotDirtyRef.current) return
    loadedHotKeyRef.current = hotViewKey
    hotDirtyRef.current = false
    reload()
  }, [active, defaultsReady, hotViewKey, reload])
  useEffect(() => setCursor(-1), [category, risingOnly, matchedOnly, unseenOnly, tab])
  // 「设置与关键词」 opens 设置 › 热点 in the settings center; keyword changes re-highlight.
  useModuleSettingsTab('hot', tab, setTab, 'aggregate', reload)
  useLiveEvent((m) => {
    if (m.type !== 'hot.changed' && m.type !== 'reset') return
    if (!active || !defaultsReady) {
      hotDirtyRef.current = true
      return
    }
    reload()
  })

  const triggerRefresh = async (sourceId?: string) => {
    setRefreshing(sourceId || 'all')
    try {
      const r = await hotApi.refresh(sourceId)
      if (sourceId) notify(`已刷新 ${sourceLabel(sourceId)}`)
      else if (r.total === 0) notify('没有可刷新的热点源：都已停用或暂时不可用', true)
      else notify(`已刷新 ${r.refreshed}/${r.total} 个热点源`, r.refreshed === 0)
      reload()
    } catch (e: any) {
      notify(`刷新失败：${e.message}`, true)
    } finally {
      setRefreshing('')
    }
  }

  const markSeenLocal = useCallback((ids: string[]) => setSeen((s) => new Set([...s, ...ids])), [])
  const clusters = agg?.clusters || []
  const isSeen = (c: HotCluster) => c.seen || seen.has(c.id)
  const unread = clusters.filter((c) => !isSeen(c)).map((c) => c.id)
  const markAllSeen = async () => {
    try {
      await hotApi.markSeen(unread)
      markSeenLocal(unread)
      notify(`已将 ${unread.length} 条标为已读`)
      if (unseenOnly) loadAgg()
    } catch (e: any) {
      notify(`标记失败：${e.message}`, true)
    }
  }

  const merge = async () => {
    setMerging(true)
    try {
      const r = await hotApi.merge()
      notify(r.groups ? `AI 合并了 ${r.groups} 组相似热点` : '没有发现可以合并的热点')
      loadAgg()
    } catch (e: any) {
      notify(`AI 合并失败：${e.message}`, true)
    } finally {
      setMerging(false)
    }
  }
  const undoMerge = async () => {
    try {
      await hotApi.clearMerge()
      notify('已撤销 AI 合并')
      loadAgg()
    } catch (e: any) {
      notify(`撤销失败：${e.message}`, true)
    }
  }

  // ------------------------------------------------------------ keyboard (aggregate list)

  const rows = useRef<(HTMLButtonElement | null)[]>([])
  useEffect(() => {
    if (!active || tab !== 'aggregate' || briefing) return
    const onKey = (e: KeyboardEvent) => {
      if (e.defaultPrevented || e.metaKey || e.ctrlKey || e.altKey || isTyping(e.target)) return
      // Another dialog on top owns the keyboard; our own details drawer keeps j / k / o.
      if (document.querySelectorAll('[aria-modal="true"]').length > (selected ? 1 : 0)) return
      const cur = clusters[cursor]
      if (e.key === 'j' || e.key === 'k') {
        const next = Math.min(clusters.length - 1, Math.max(0, cursor + (e.key === 'j' ? 1 : -1)))
        if (!clusters[next]) return
        setCursor(next)
        rows.current[next]?.scrollIntoView({ block: 'nearest' })
        if (selected) setSelected({ id: clusters[next].id, initial: clusters[next] })
        else rows.current[next]?.focus({ preventScroll: true }) // Enter then opens it
      } else if (e.key === 'o') {
        const url = webUrl((selected?.initial || cur)?.url)
        if (!url) return
        window.open(url, '_blank', 'noopener,noreferrer')
      } else return
      e.preventDefault()
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [active, tab, briefing, clusters, cursor, selected])

  // ------------------------------------------------------------ source order

  const dragFrom = useRef<number | null>(null)
  const [dragOver, setDragOver] = useState(-1)
  const moveCard = (from: number, to: number) => {
    if (!cards || from === to || to < 0 || to >= cards.length) return
    const next = [...cards]
    const [m] = next.splice(from, 1)
    next.splice(to, 0, m)
    setCards(next)
    hotApi.reorderSources(next.map((c) => c.source.meta.id)).catch((e) => {
      notify(`保存排序失败：${e.message}`, true)
      loadCards()
    })
  }

  const commands = useMemo<CommandItem[]>(
    () => [
      ...NAV.map((item) => ({
        id: `hot.page.${item.id}`,
        category: '页面跳转',
        title: item.id === 'settings' ? '热点 · 设置与关键词' : item.label,
        sub: `热点 · ${item.label}`,
        keywords: ['hot', '热点', '热榜', item.id],
        icon: item.icon,
        module: 'hot' as const,
        run: () => setTab(item.id),
      })),
      {
        id: 'hot.briefing',
        category: '热点',
        title: '今日热点简报',
        keywords: ['hot', '热点', '简报', 'briefing'],
        icon: Newspaper,
        module: 'hot' as const,
        run: () => setBriefing(true),
      },
    ],
    [],
  )
  useRegisterCommands('hot', commands)

  if (!active) return null

  const filtered = category !== 'all' || risingOnly || matchedOnly || unseenOnly
  const clearFilters = () => {
    setCategory('all')
    setRisingOnly(false)
    setMatchedOnly(false)
    setUnseenOnly(false)
  }
  const errorBar = error && (
    <Notice
      tone="error"
      action={
        <button type="button" onClick={reload} className="ui-btn ui-btn-sm">
          重试
        </button>
      }
    >
      加载失败：{error}
    </Notice>
  )
  const refreshButton = (primary?: boolean) => (
    <button type="button" disabled={!!refreshing} onClick={() => triggerRefresh()} className={`ui-btn ${primary ? 'ui-btn-primary' : ''}`}>
      <RefreshCw className={`h-3.5 w-3.5 ${refreshing === 'all' ? 'animate-spin' : ''}`} /> 立即刷新
    </button>
  )

  return (
    <ShellLayout nav={<SidebarNav items={NAV} active={tab} onSelect={setTab} />}>
      {tab === 'aggregate' && (
        <Page>
          <PageHeader
            title="聚合趋势"
            description={
              <>
                各平台当前在榜的热点，相同话题合并显示。<span className="hidden sm:inline">按 j / k 上下移动，Enter 查看详情，o 打开原站。</span>
              </>
            }
            actions={
              <>
                <button type="button" onClick={() => setBriefing(true)} className="ui-btn">
                  <Newspaper className="h-3.5 w-3.5" /> 今日简报
                </button>
                {refreshButton()}
                <RowMenu
                  items={[
                    { label: merging ? '正在合并…' : 'AI 合并相似热点', icon: Combine, disabled: merging, onClick: merge },
                    { label: '撤销 AI 合并', icon: Undo2, hidden: !agg?.merged, onClick: undoMerge },
                  ]}
                />
              </>
            }
          />

          <Toolbar
            end={
              <div className="flex flex-wrap items-center gap-x-4 gap-y-2 text-[13px] text-body">
                {(
                  [
                    ['只看未读', unseenOnly, setUnseenOnly],
                    ['只看上升', risingOnly, setRisingOnly],
                    ['只看命中', matchedOnly, setMatchedOnly],
                  ] as const
                ).map(([label, on, set]) => (
                  <label key={label} className="flex cursor-pointer items-center gap-2">
                    <Switch label={label} checked={on} onChange={set} />
                    <span>{label}</span>
                  </label>
                ))}
                <button type="button" disabled={unread.length === 0} onClick={markAllSeen} className="ui-btn ui-btn-sm" title="把当前列表中的热点标为已读">
                  <CheckCheck className="h-3.5 w-3.5" /> 全部已读
                </button>
              </div>
            }
          >
            <Segmented
              value={category}
              onChange={setCategory}
              options={[
                { value: 'all', label: '全部' },
                { value: 'tech', label: '技术' },
                { value: 'general', label: '综合' },
              ]}
            />
          </Toolbar>

          {errorBar}
          {agg && (
            <div className="flex flex-wrap items-center gap-x-3 gap-y-1 text-[12px] text-muted">
              {agg.updated_at > 0 && <span>更新于 {agoUnix(agg.updated_at)}</span>}
              <span className="tabular-nums">{agg.total > clusters.length ? `共 ${agg.total} 条，显示前 ${clusters.length} 条` : `共 ${agg.total} 条`}</span>
              {merging && (
                <span className="inline-flex items-center gap-1">
                  <Loader2 className="h-3 w-3 animate-spin" /> AI 正在合并相似热点…
                </span>
              )}
              {!!agg.failing?.length && (
                <button type="button" onClick={() => setTab('sources')} className="text-left text-tone-warn hover:underline">
                  {agg.failing.length} 个源抓取失败：{agg.failing.slice(0, 3).join('、')}
                  {agg.failing.length > 3 ? ' 等' : ''}
                </button>
              )}
            </div>
          )}

          {!agg ? (
            !error && (
              <div className="space-y-2">
                {Array.from({ length: 6 }, (_, i) => (
                  <div key={i} className="ui-skeleton h-12 rounded-xl" />
                ))}
              </div>
            )
          ) : clusters.length === 0 ? (
            agg.unfiltered > 0 && filtered ? (
              <EmptyState
                icon={Flame}
                title="没有符合筛选条件的热点"
                description={`当前共有 ${agg.unfiltered} 条热点，可以放宽筛选条件。`}
                action={
                  <button type="button" onClick={clearFilters} className="ui-btn">
                    清除筛选
                  </button>
                }
              />
            ) : (
              <EmptyState icon={Flame} title="暂无热榜数据" description="面板启动约 20 秒后会自动采样，也可以立即刷新。" action={refreshButton(true)} />
            )
          ) : (
            <Card flush>
              <div className="divide-y divide-hairline-soft">
                {clusters.map((c, idx) => {
                  const matched = (c.matched_keywords?.length || 0) > 0
                  return (
                    <button
                      key={c.id}
                      ref={(el) => {
                        rows.current[idx] = el
                      }}
                      type="button"
                      onFocus={() => setCursor(idx)}
                      onClick={() => {
                        setCursor(idx)
                        setSelected({ id: c.id, initial: c })
                      }}
                      className={`ui-row-hover flex w-full items-center gap-2.5 px-3 py-3 text-left sm:gap-3 sm:px-4 ${matched ? 'bg-tone-warn-soft/25' : ''} ${isSeen(c) ? 'opacity-70' : ''}`}
                    >
                      <span className="w-5 shrink-0 text-right font-mono text-[12px] tabular-nums text-muted-soft sm:w-6">{idx + 1}</span>
                      <span className="w-10 shrink-0 text-center font-mono text-[11px] tabular-nums sm:w-12">
                        {c.rising ? (
                          <span className="font-semibold text-tone-error">↑{c.rank_delta}</span>
                        ) : c.is_new ? (
                          <Pill tone="ok">新</Pill>
                        ) : c.persistent ? (
                          <Pill tone="warn">霸榜</Pill>
                        ) : (
                          <span className="text-muted-soft">—</span>
                        )}
                      </span>
                      <div className="min-w-0 flex-1">
                        <div className="line-clamp-2 text-[13px] font-medium text-ink sm:line-clamp-1">{c.title}</div>
                        <div className="mt-1 flex flex-wrap items-center gap-1 sm:hidden">
                          {c.platforms.slice(0, 3).map((p) => (
                            <Tag key={p}>{sourceLabel(p)}</Tag>
                          ))}
                        </div>
                        {matched && (
                          <div className="mt-1 flex flex-wrap gap-1">
                            {c.matched_keywords!.map((kw) => (
                              <Pill key={kw} tone="warn">
                                #{kw}
                              </Pill>
                            ))}
                          </div>
                        )}
                      </div>
                      <div className="hidden shrink-0 items-center gap-1 sm:flex">
                        {c.platforms.slice(0, 4).map((p) => (
                          <Tag key={p}>{sourceLabel(p)}</Tag>
                        ))}
                      </div>
                      <span className="hidden shrink-0 sm:inline-flex">
                        <SparkSVG points={c.sparkline} />
                      </span>
                    </button>
                  )
                })}
              </div>
            </Card>
          )}
        </Page>
      )}

      {tab === 'sources' && (
        <Page>
          <PageHeader title="分源榜单" description="每个源当前榜单的前 20 条。拖动卡片左上角的手柄调整顺序，也可以选中手柄后按方向键。" actions={refreshButton()} />
          {errorBar}
          {cards === null ? (
            !error && (
              <div className="grid gap-4 md:grid-cols-2 xl:grid-cols-3">
                {Array.from({ length: 6 }, (_, i) => (
                  <div key={i} className="ui-skeleton h-72 rounded-xl" />
                ))}
              </div>
            )
          ) : cards.length === 0 ? (
            <EmptyState
              icon={LayoutGrid}
              title="没有启用任何数据源"
              action={
                <button type="button" onClick={() => setTab('settings')} className="ui-btn">
                  去设置
                </button>
              }
            />
          ) : (
            <div className="grid gap-4 md:grid-cols-2 xl:grid-cols-3">
              {cards.map(({ source, items }, i) => {
                const { meta, state } = source
                return (
                  <div
                    key={meta.id}
                    onDragOver={(e) => {
                      if (dragFrom.current === null) return
                      e.preventDefault()
                      setDragOver(i)
                    }}
                    onDrop={(e) => {
                      if (dragFrom.current === null) return
                      e.preventDefault()
                      moveCard(dragFrom.current, i)
                      dragFrom.current = null
                      setDragOver(-1)
                    }}
                    className={`min-w-0 rounded-xl ${dragOver === i ? 'ring-2 ring-primary/50' : ''}`}
                  >
                    <Card
                      title={
                        <>
                          <button
                            type="button"
                            draggable
                            aria-label={`调整 ${meta.name} 的位置，用方向键移动`}
                            onDragStart={(e) => {
                              dragFrom.current = i
                              e.dataTransfer.effectAllowed = 'move'
                              e.dataTransfer.setData('text/plain', meta.id) // Firefox needs data to start a drag
                            }}
                            onDragEnd={() => {
                              dragFrom.current = null
                              setDragOver(-1)
                            }}
                            onKeyDown={(e) => {
                              const d = { ArrowUp: -1, ArrowLeft: -1, ArrowDown: 1, ArrowRight: 1 }[e.key]
                              if (!d) return
                              e.preventDefault()
                              moveCard(i, i + d)
                            }}
                            className="-ml-1 cursor-grab text-muted-soft hover:text-ink"
                          >
                            <GripVertical className="h-3.5 w-3.5" />
                          </button>
                          <span className="truncate">{meta.name}</span>
                        </>
                      }
                      accent={state.last_error ? 'error' : 'neutral'}
                      flush
                      actions={
                        <div className="flex items-center gap-1.5">
                          {state.last_ok_at > 0 && <span className="text-[11px] text-muted">{agoUnix(state.last_ok_at)}</span>}
                          <button
                            type="button"
                            aria-label={`刷新 ${meta.name}`}
                            title="刷新此源"
                            disabled={!!refreshing}
                            onClick={() => triggerRefresh(meta.id)}
                            className="ui-icon-btn h-7 w-7"
                          >
                            <RefreshCw className={`h-3.5 w-3.5 ${refreshing === meta.id ? 'animate-spin' : ''}`} />
                          </button>
                        </div>
                      }
                    >
                      {state.last_error && <div className="border-b border-hairline-soft px-4 py-2 text-[12px] text-tone-error">上次抓取失败：{state.last_error}</div>}
                      <div className="max-h-80 divide-y divide-hairline-soft overflow-y-auto px-4 py-1">
                        {items.length === 0 ? (
                          <div className="py-10 text-center text-[12px] text-muted">{state.last_ok_at > 0 ? '最近没有可用的榜单' : state.last_error ? '还没有成功抓取过' : '等待首次采样'}</div>
                        ) : (
                          items.map((it) => (
                            <button
                              key={it.id}
                              type="button"
                              onClick={() => setSelected({ id: it.cluster_id || it.id })}
                              title={it.title}
                              className={`flex w-full items-baseline gap-2.5 py-2 text-left text-[13px] hover:text-primary ${it.matched_keywords?.length ? 'font-medium text-tone-warn' : 'text-body'} ${
                                it.seen || seen.has(it.cluster_id) ? 'opacity-70' : ''
                              }`}
                            >
                              <span className="w-5 shrink-0 text-right font-mono text-[11px] tabular-nums text-muted-soft">{it.last_rank}</span>
                              <span className="min-w-0 flex-1 truncate">{it.title}</span>
                            </button>
                          ))
                        )}
                      </div>
                    </Card>
                  </div>
                )
              })}
            </div>
          )}
        </Page>
      )}

      {tab === 'history' && <HistoryTab onOpen={(id) => setSelected({ id })} seen={seen} />}

      {selected && <ClusterDetailDrawer key={selected.id} id={selected.id} initial={selected.initial} onClose={() => setSelected(null)} onSeen={(id) => markSeenLocal([id])} />}
      {briefing && <BriefingDrawer category={category} onClose={() => setBriefing(false)} />}
    </ShellLayout>
  )
}

export function HotRisingWidget({ active }: { active: boolean }) {
  const [cat, setCat] = useState<'all' | 'tech'>('all')
  const [items, setItems] = useState<{ c: HotCluster; filler: boolean }[] | null>(null)
  const [error, setError] = useState('')
  const [selected, setSelected] = useState<HotCluster | null>(null)
  const [seen, setSeen] = useState<Set<string>>(() => new Set())
  const seq = useRef(0)

  const load = useCallback(() => {
    const n = ++seq.current
    hotApi.aggregate({ category: cat }).then(
      (r) => {
        if (n !== seq.current) return
        const list = r.clusters || []
        const rising = list.filter((c) => c.rising || c.is_new).slice(0, 8)
        // Top topics fill up a quiet hour, marked as such.
        const rest = list.filter((c) => !c.rising && !c.is_new).slice(0, 8 - rising.length)
        setItems([...rising.map((c) => ({ c, filler: false })), ...rest.map((c) => ({ c, filler: true }))])
        setError('')
      },
      (e) => n === seq.current && setError(e.message),
    )
  }, [cat])

  useEffect(() => {
    if (active) load()
  }, [active, load])
  useLiveEvent((m) => {
    if (active && (m.type === 'hot.changed' || m.type === 'reset')) load()
  })

  return (
    <>
      <Widget
        title="热点 · 正在上升"
        icon={Flame}
        iconTone="text-tone-error bg-tone-error-soft border-tone-error-line"
        href="#hot/aggregate"
        linkLabel="全部热点"
        actions={
          <div role="tablist" className="inline-flex h-6 items-center rounded-md border border-hairline bg-surface-sunken p-0.5 text-[11px]">
            {(
              [
                ['all', '全部'],
                ['tech', '技术'],
              ] as const
            ).map(([k, lbl]) => (
              <button
                key={k}
                type="button"
                role="tab"
                aria-selected={cat === k}
                onClick={() => setCat(k)}
                className={`h-full rounded-[4px] px-2 ${cat === k ? 'bg-canvas font-medium text-ink shadow-xs' : 'text-muted hover:text-ink'}`}
              >
                {lbl}
              </button>
            ))}
          </div>
        }
      >
        <div className="flex-1 p-4">
          {items === null ? (
            error ? (
              <div className="py-6 text-center text-[12px] text-tone-error">加载失败：{error}</div>
            ) : (
              <div className="space-y-2">
                <div className="ui-skeleton h-7" />
                <div className="ui-skeleton h-7" />
                <div className="ui-skeleton h-7" />
              </div>
            )
          ) : items.length === 0 ? (
            <div className="py-6 text-center text-[12px] text-muted">暂无热点采样数据，进入热点模块可手动刷新</div>
          ) : (
            <div className="divide-y divide-hairline-soft">
              {items.map(({ c, filler }) => (
                <button
                  key={c.id}
                  type="button"
                  onClick={() => setSelected(c)}
                  className={`ui-row-hover flex w-full items-center gap-2.5 rounded-md px-1.5 py-2 text-left text-[13px] ${c.seen || seen.has(c.id) ? 'opacity-70' : ''}`}
                >
                  <span className={`w-8 shrink-0 text-center font-mono text-[11px] tabular-nums ${c.rising ? 'font-semibold text-tone-error' : filler ? 'text-muted-soft' : 'text-tone-ok'}`}>
                    {c.rising ? `↑${c.rank_delta}` : filler ? '热门' : '新'}
                  </span>
                  <span className="min-w-0 flex-1 truncate text-ink">{c.title}</span>
                  <Tag>{sourceLabel(c.platforms[0] || '')}</Tag>
                </button>
              ))}
            </div>
          )}
        </div>
      </Widget>
      {selected && <ClusterDetailDrawer key={selected.id} id={selected.id} initial={selected} onClose={() => setSelected(null)} onSeen={(id) => setSeen((s) => new Set(s).add(id))} />}
    </>
  )
}
