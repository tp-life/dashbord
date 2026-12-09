import { useCallback, useEffect, useMemo, useState } from 'react'
import {
  ArrowUpRight,
  CheckSquare,
  Copy,
  ExternalLink,
  Flame,
  LayoutGrid,
  Loader2,
  MessageSquare,
  NotebookPen,
  Plus,
  RefreshCw,
  Settings,
  Sparkles,
  Trash2,
  TrendingUp,
  X,
} from 'lucide-react'
import { ShellLayout, SidebarNav, type NavItem } from '../../shell/Layout'
import { initialTab, readHash, writeHash } from '../../shell/hash'
import { useRegisterCommands, useShell, type CommandItem } from '../../shell/context'
import { useLiveEvent } from '../../shell/live'
import { useFeatures } from '../../shell/features'
import { Drawer, Field, SettingRow, Switch } from '../../ui/forms'
import { Card, EmptyState, Page, PageHeader, Pill, Segmented, Tag, Toolbar } from '../../ui/kit'
import { Widget } from '../../workbench/HomeWidgets'
import { GenerateCardsModal } from '../../components/GenerateCardsModal'
import { hotApi, sourceLabel, type HotAIEntry, type HotCluster, type HotItem, type HotKeyword, type HotSettings, type HotSourceView, type SparkPoint } from './api'
import { copyText, COPY_FAILED } from '../../ui/clipboard'

type HotTab = 'aggregate' | 'sources' | 'settings'
const VALID_TABS: readonly HotTab[] = ['aggregate', 'sources', 'settings']
const NAV: NavItem<HotTab>[] = [
  { id: 'aggregate', label: '聚合趋势', icon: TrendingUp },
  { id: 'sources', label: '分源榜单', icon: LayoutGrid },
  { id: 'settings', label: '设置与关键词', icon: Settings },
]

function SparkSVG({ points, width = 64, height = 20 }: { points?: SparkPoint[]; width?: number; height?: number }) {
  if (!points || points.length < 2) {
    return <span className="inline-block w-14 text-center font-mono text-[11px] text-muted-soft">—</span>
  }
  const ranks = points.map((p) => p.rank)
  const minR = Math.min(...ranks)
  const maxR = Math.max(...ranks)
  const span = Math.max(1, maxR - minR)
  const stepX = width / Math.max(1, points.length - 1)
  const d = points
    .map((p, i) => {
      const x = (i * stepX).toFixed(1)
      // Lower rank (e.g. #1) is higher up on the chart!
      const y = (2 + ((p.rank - minR) / span) * (height - 4)).toFixed(1)
      return `${i === 0 ? 'M' : 'L'}${x},${y}`
    })
    .join(' ')
  return (
    <svg viewBox={`0 0 ${width} ${height}`} width={width} height={height} className="h-auto max-w-full shrink-0 text-primary">
      <path d={d} fill="none" stroke="currentColor" strokeWidth="1.6" strokeLinecap="round" strokeLinejoin="round" />
    </svg>
  )
}

function ClusterDetailDrawer({ cluster, onClose }: { cluster: HotCluster; onClose: () => void }) {
  const { notify } = useShell()
  const { enabled } = useFeatures()
  const [why, setWhy] = useState<HotAIEntry | null>(null)
  const [comments, setComments] = useState<HotAIEntry | null>(null)
  const [busyWhy, setBusyWhy] = useState(false)
  const [busyComments, setBusyComments] = useState(false)
  const [busyAction, setBusyAction] = useState('')
  const [cardsOpen, setCardsOpen] = useState(false)

  useEffect(() => {
    hotApi.markSeen(cluster.id).catch(() => {})
    hotApi
      .cluster(cluster.id)
      .then((res) => {
        if (res.why) setWhy(res.why)
        if (res.comments) setComments(res.comments)
      })
      .catch(() => {})
  }, [cluster.id])

  const loadWhy = async (force = false) => {
    setBusyWhy(true)
    try {
      const res = await hotApi.aiWhy({
        cluster_id: cluster.id,
        title: cluster.title,
        desc: cluster.desc,
        url: cluster.url,
        platforms: cluster.platforms.map(sourceLabel),
        force,
      })
      setWhy(res)
    } catch (e: any) {
      notify(`AI 解读失败：${e.message}`, true)
    } finally {
      setBusyWhy(false)
    }
  }

  const loadComments = async (force = false) => {
    if (!cluster.hn_item_id) return
    setBusyComments(true)
    try {
      const res = await hotApi.aiComments({ hn_item_id: cluster.hn_item_id, title: cluster.title, force })
      setComments(res)
    } catch (e: any) {
      notify(`评论总结失败：${e.message}`, true)
    } finally {
      setBusyComments(false)
    }
  }

  const saveNote = async () => {
    setBusyAction('note')
    try {
      const n = await hotApi.toNote({
        title: cluster.title,
        url: cluster.url,
        desc: cluster.desc,
        why: why?.content,
        comments: comments?.content,
        platforms: cluster.platforms.map(sourceLabel),
      })
      notify(`已存为笔记「${n.title}」`, { link: { module: 'notes', tab: n.id }, actionLabel: '打开笔记' })
    } catch (e: any) {
      notify(`存为笔记失败：${e.message}`, true)
    } finally {
      setBusyAction('')
    }
  }

  const saveTodo = async () => {
    setBusyAction('todo')
    try {
      await hotApi.toTodo({ title: cluster.title, url: cluster.url })
      notify('已加入日程待办（稍后读）')
    } catch (e: any) {
      notify(`加入待办失败：${e.message}`, true)
    } finally {
      setBusyAction('')
    }
  }

  return (
    <>
      <Drawer
        title={cluster.title}
        description={
          <>
            {cluster.platforms.map((p) => (
              <Tag key={p}>{sourceLabel(p)}</Tag>
            ))}
            {cluster.rising && <Pill tone="error">上升 {cluster.rank_delta > 0 ? `↑${cluster.rank_delta}` : ''}</Pill>}
            {cluster.is_new && <Pill tone="ok">新上榜</Pill>}
            {cluster.persistent && <Pill tone="warn">持续霸榜</Pill>}
          </>
        }
        onClose={onClose}
        footer={
          <>
            <div className="flex flex-wrap items-center gap-1.5">
              {enabled('notes') && (
                <button type="button" disabled={busyAction === 'note'} onClick={saveNote} className="ui-btn ui-btn-sm">
                  {busyAction === 'note' ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <NotebookPen className="h-3.5 w-3.5" />}
                  存为笔记
                </button>
              )}
              {enabled('schedule') && (
                <button type="button" disabled={busyAction === 'todo'} onClick={saveTodo} className="ui-btn ui-btn-sm">
                  {busyAction === 'todo' ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <CheckSquare className="h-3.5 w-3.5" />}
                  加入待办
                </button>
              )}
              {enabled('practice') && (
                <button type="button" onClick={() => setCardsOpen(true)} className="ui-btn ui-btn-sm">
                  <Sparkles className="h-3.5 w-3.5" />
                  生成卡片
                </button>
              )}
            </div>
            <div className="flex items-center gap-1.5">
              {cluster.url && (
                <>
                  <button
                    type="button"
                    onClick={() => copyText(cluster.url).then((ok) => notify(ok ? '已复制链接' : COPY_FAILED, !ok))}
                    className="ui-btn ui-btn-sm"
                  >
                    <Copy className="h-3.5 w-3.5" /> 复制链接
                  </button>
                  <a href={cluster.url} target="_blank" rel="noopener noreferrer" className="ui-btn ui-btn-primary ui-btn-sm">
                    原站打开 <ArrowUpRight className="h-3.5 w-3.5" />
                  </a>
                </>
              )}
            </div>
          </>
        }
      >
        {cluster.desc && <p className="leading-relaxed text-body">{cluster.desc}</p>}

        {cluster.sparkline && cluster.sparkline.length >= 2 && (
          <div className="rounded-xl border border-hairline-soft bg-surface p-4">
            <div className="mb-2 flex items-center justify-between text-[12px] text-muted">
              <span>24 小时排名走势（越高排名越靠前）</span>
              <span className="font-mono tabular-nums">{cluster.sparkline.length} 次采样</span>
            </div>
            <SparkSVG points={cluster.sparkline} width={440} height={54} />
          </div>
        )}

        <Card
          title={
            <span className="inline-flex items-center gap-1.5">
              <Sparkles className="h-4 w-4 text-primary" />
              为什么火（AI 解读）
            </span>
          }
          actions={
            <button type="button" disabled={busyWhy} onClick={() => loadWhy(Boolean(why))} className="ui-btn ui-btn-sm">
              {busyWhy && <Loader2 className="h-3 w-3 animate-spin" />}
              {why ? '重新生成' : '生成解读'}
            </button>
          }
        >
          {why ? (
            <div className="whitespace-pre-wrap leading-relaxed text-body">{why.content}</div>
          ) : (
            <div className="text-[12px] text-muted">点击「生成解读」按需调用 AI 分析该热点的背景与讨论焦点（缓存 24 小时）。</div>
          )}
        </Card>

        {cluster.hn_item_id && (
          <Card
            title={
              <span className="inline-flex items-center gap-1.5">
                <MessageSquare className="h-4 w-4 text-tone-info" />
                Hacker News 评论总结
              </span>
            }
            actions={
              <button type="button" disabled={busyComments} onClick={() => loadComments(Boolean(comments))} className="ui-btn ui-btn-sm">
                {busyComments && <Loader2 className="h-3 w-3 animate-spin" />}
                {comments ? '重新总结' : '总结前 60 条评论'}
              </button>
            }
          >
            {comments ? (
              <div className="whitespace-pre-wrap leading-relaxed text-body">{comments.content}</div>
            ) : (
              <div className="text-[12px] text-muted">拉取前 60 条高赞评论（深度 ≤ 2）并由 AI 提炼核心观点与争议（缓存 6 小时）。</div>
            )}
          </Card>
        )}

        <div>
          <div className="ui-eyebrow mb-2">各平台原始条目（{cluster.items.length}）</div>
          <div className="divide-y divide-hairline-soft overflow-hidden rounded-xl border border-hairline-soft bg-surface">
            {cluster.items.map((it) => (
              <a
                key={it.id}
                href={it.url}
                target="_blank"
                rel="noopener noreferrer"
                className="ui-row-hover flex items-center justify-between gap-2 px-3.5 py-2.5 text-[13px]"
              >
                <div className="flex min-w-0 flex-1 items-center gap-2">
                  <Tag mono>
                    {sourceLabel(it.source)} #{it.last_rank}
                  </Tag>
                  <span className="truncate text-ink">{it.title}</span>
                </div>
                <ExternalLink className="h-3.5 w-3.5 shrink-0 text-muted" />
              </a>
            ))}
          </div>
        </div>
      </Drawer>

      <GenerateCardsModal
        open={cardsOpen}
        onClose={() => setCardsOpen(false)}
        title={cluster.title}
        text={[cluster.title, cluster.desc || '', why?.content || '', comments?.content || ''].filter(Boolean).join('\n\n')}
        sourceKind="hot"
        sourceId={cluster.id}
        sourceUrl={cluster.url}
      />
    </>
  )
}

export function HotModule({ active }: { active: boolean }) {
  const { notify } = useShell()
  const [tab, setTab] = useState<HotTab>(() => initialTab('hot', VALID_TABS, 'aggregate'))
  const [category, setCategory] = useState<'all' | 'tech' | 'general'>('all')
  const [risingOnly, setRisingOnly] = useState(false)
  const [matchedOnly, setMatchedOnly] = useState(false)
  const [clusters, setClusters] = useState<HotCluster[] | null>(null)
  const [cards, setCards] = useState<{ source: HotSourceView; items: HotItem[] }[] | null>(null)
  const [sources, setSources] = useState<HotSourceView[]>([])
  const [keywords, setKeywords] = useState<HotKeyword[]>([])
  const [settings, setSettings] = useState<HotSettings>({ default_view: 'aggregate', default_category: 'all', dailyhot_base_url: '', retention_days: 7 })
  const [refreshing, setRefreshing] = useState(false)
  const [selected, setSelected] = useState<HotCluster | null>(null)
  const [newWord, setNewWord] = useState('')
  const [newKind, setNewKind] = useState<'watch' | 'block'>('watch')
  const [newReddit, setNewReddit] = useState('')
  const [newDailyHot, setNewDailyHot] = useState('')

  useEffect(() => {
    const onHash = () => {
      const h = readHash()
      if (h.module === 'hot' && VALID_TABS.includes(h.tab as HotTab)) setTab(h.tab as HotTab)
    }
    window.addEventListener('hashchange', onHash)
    return () => window.removeEventListener('hashchange', onHash)
  }, [])
  useEffect(() => {
    if (active) writeHash('hot', tab)
  }, [active, tab])

  const loadAgg = useCallback(() => {
    hotApi
      .aggregate({ category, rising: risingOnly, matched: matchedOnly })
      .then((r) => setClusters(r.clusters || []))
      .catch(() => setClusters((p) => p ?? []))
  }, [category, risingOnly, matchedOnly])

  const loadSourcesTab = useCallback(() => {
    hotApi
      .bySource()
      .then((r) => setCards(r.cards || []))
      .catch(() => setCards((p) => p ?? []))
  }, [])

  const loadSettingsTab = useCallback(() => {
    hotApi.sources().then(setSources).catch(() => {})
    hotApi.keywords().then(setKeywords).catch(() => {})
    hotApi.settings().then(setSettings).catch(() => {})
  }, [])

  useEffect(() => {
    if (!active) return
    if (tab === 'aggregate') loadAgg()
    else if (tab === 'sources') loadSourcesTab()
    else loadSettingsTab()
  }, [active, tab, loadAgg, loadSourcesTab, loadSettingsTab])

  useLiveEvent((m) => {
    if (!active) return
    if (m.type === 'hot.changed' || m.type === 'reset') {
      if (tab === 'aggregate') loadAgg()
      else if (tab === 'sources') loadSourcesTab()
      else loadSettingsTab()
    }
  })

  const triggerRefresh = async (sourceId?: string) => {
    setRefreshing(true)
    try {
      const r = await hotApi.refresh(sourceId)
      notify(`已刷新 ${r.refreshed}/${r.total} 个热点源`)
      if (tab === 'aggregate') loadAgg()
      else loadSourcesTab()
    } catch (e: any) {
      notify(`刷新失败：${e.message}`, true)
    } finally {
      setRefreshing(false)
    }
  }

  const commands = useMemo<CommandItem[]>(
    () =>
      NAV.map((item) => ({
        id: `hot.page.${item.id}`,
        category: '页面跳转',
        title: item.id === 'settings' ? '热点 · 设置与关键词' : item.label,
        sub: `热点 · ${item.label}`,
        keywords: ['hot', '热点', '热榜', item.id],
        icon: item.icon,
        module: 'hot',
        run: () => setTab(item.id),
      })),
    [],
  )
  useRegisterCommands('hot', commands)

  if (!active) return null

  return (
    <ShellLayout nav={<SidebarNav items={NAV} active={tab} onSelect={setTab} />}>
      {tab === 'aggregate' && (
        <Page>
          <PageHeader
            title="聚合趋势"
            description="跨平台聚类去重并追踪 24 小时排名走势，点击任意热点查看 AI 解读与原站讨论。"
            actions={
              <button type="button" disabled={refreshing} onClick={() => triggerRefresh()} className="ui-btn">
                <RefreshCw className={`h-3.5 w-3.5 ${refreshing ? 'animate-spin' : ''}`} />
                立即刷新
              </button>
            }
          />

          <Toolbar
            end={
              <div className="flex flex-wrap items-center gap-4 text-[13px] text-body">
                <label className="flex cursor-pointer items-center gap-2">
                  <Switch label="只看上升" checked={risingOnly} onChange={setRisingOnly} />
                  <span>只看上升</span>
                </label>
                <label className="flex cursor-pointer items-center gap-2">
                  <Switch label="只看命中关键词" checked={matchedOnly} onChange={setMatchedOnly} />
                  <span>只看命中</span>
                </label>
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

          {clusters === null ? (
            <div className="space-y-2">
              {Array.from({ length: 6 }, (_, i) => (
                <div key={i} className="ui-skeleton h-12 rounded-xl" />
              ))}
            </div>
          ) : clusters.length === 0 ? (
            <EmptyState
              icon={Flame}
              title="暂无热榜数据"
              description="点击右上角「立即刷新」采样，或放宽当前筛选条件。"
              action={
                <button type="button" disabled={refreshing} onClick={() => triggerRefresh()} className="ui-btn ui-btn-primary">
                  <RefreshCw className={`h-3.5 w-3.5 ${refreshing ? 'animate-spin' : ''}`} /> 立即刷新
                </button>
              }
            />
          ) : (
            <Card flush>
              <div className="divide-y divide-hairline-soft">
                {clusters.map((c, idx) => {
                  const matched = (c.matched_keywords?.length || 0) > 0
                  return (
                    <button
                      key={c.id}
                      type="button"
                      onClick={() => setSelected(c)}
                      className={`ui-row-hover flex w-full items-center gap-2.5 px-3 py-3 text-left sm:gap-3 sm:px-4 ${
                        matched ? 'bg-tone-warn-soft/25' : ''
                      } ${c.seen ? 'opacity-70' : ''}`}
                    >
                      <span className="w-5 shrink-0 text-right font-mono text-[12px] tabular-nums text-muted-soft sm:w-6">{idx + 1}</span>
                      <span className="w-10 shrink-0 text-center font-mono text-[11px] tabular-nums sm:w-12">
                        {c.rank_delta >= 5 ? (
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
                        <div className="line-clamp-2 text-[13px] font-medium text-ink sm:truncate">{c.title}</div>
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
          <PageHeader
            title="分源榜单"
            description="每个数据源展示最近采样的前 20 条热榜条目，支持单源独立刷新。"
            actions={
              <button type="button" disabled={refreshing} onClick={() => triggerRefresh()} className="ui-btn">
                <RefreshCw className={`h-3.5 w-3.5 ${refreshing ? 'animate-spin' : ''}`} /> 全部刷新
              </button>
            }
          />
          {cards === null ? (
            <div className="grid gap-4 md:grid-cols-2 xl:grid-cols-3">
              {Array.from({ length: 6 }, (_, i) => (
                <div key={i} className="ui-skeleton h-72 rounded-xl" />
              ))}
            </div>
          ) : (
            <div className="grid gap-4 md:grid-cols-2 xl:grid-cols-3">
              {cards.map(({ source, items }) => (
                <Card
                  key={source.meta.id}
                  title={source.meta.name}
                  accent={source.health.open ? 'error' : 'neutral'}
                  flush
                  actions={
                    <div className="flex items-center gap-1.5">
                      {source.health.open && (
                        <Pill tone="error" dot title={source.health.last_error}>
                          暂时不可用
                        </Pill>
                      )}
                      <button
                        type="button"
                        aria-label={`刷新 ${source.meta.name}`}
                        title="刷新此源"
                        onClick={() => triggerRefresh(source.meta.id)}
                        className="ui-icon-btn h-7 w-7"
                      >
                        <RefreshCw className="h-3.5 w-3.5" />
                      </button>
                    </div>
                  }
                >
                  <div className="max-h-80 divide-y divide-hairline-soft overflow-y-auto px-4 py-1">
                    {items.length === 0 ? (
                      <div className="py-10 text-center text-[12px] text-muted">暂无采样数据</div>
                    ) : (
                      items.map((it) => (
                        <a
                          key={it.id}
                          href={it.url}
                          target="_blank"
                          rel="noopener noreferrer"
                          className="flex items-baseline gap-2.5 py-2 text-[13px] text-body hover:text-primary"
                        >
                          <span className="w-5 shrink-0 text-right font-mono text-[11px] tabular-nums text-muted-soft">{it.last_rank}</span>
                          <span className="min-w-0 flex-1 truncate">{it.title}</span>
                        </a>
                      ))
                    )}
                  </div>
                </Card>
              ))}
            </div>
          )}
        </Page>
      )}

      {tab === 'settings' && (
        <Page>
          <PageHeader
            title="热点设置与关键词"
            description="管理数据源开关、自部署 DailyHotApi 地址，以及高亮盯梢词与屏蔽词。"
            actions={
              <button
                type="button"
                onClick={() => hotApi.saveSettings(settings).then(() => notify('已保存热点设置'), (e) => notify(e.message, true))}
                className="ui-btn ui-btn-primary"
              >
                保存设置
              </button>
            }
          />

          <div className="max-w-3xl space-y-5">
            <Card title="通用设置与 DailyHotApi">
              <div className="grid gap-4 sm:grid-cols-2">
                <Field label="自部署 DailyHotApi 地址（可选）">
                  <input
                    value={settings.dailyhot_base_url}
                    onChange={(e) => setSettings({ ...settings, dailyhot_base_url: e.target.value })}
                    placeholder="https://hot-api.example.com"
                    className="ui-input"
                  />
                </Field>
                <Field label="缓存保留天数">
                  <input
                    type="number"
                    min={1}
                    max={30}
                    value={settings.retention_days}
                    onChange={(e) => setSettings({ ...settings, retention_days: Number(e.target.value) || 7 })}
                    className="ui-input"
                  />
                </Field>
              </div>
            </Card>

            <Card title="盯梢词与屏蔽词" description="盯梢词会在聚合趋势中高亮标注，屏蔽词会自动隐藏匹配条目">
              <div className="space-y-3">
                <form
                  onSubmit={async (e) => {
                    e.preventDefault()
                    if (!newWord.trim()) return
                    try {
                      await hotApi.addKeyword(newWord.trim(), newKind)
                      setNewWord('')
                      loadSettingsTab()
                    } catch (err: any) {
                      notify(err.message, true)
                    }
                  }}
                  className="flex flex-wrap gap-2"
                >
                  <select value={newKind} onChange={(e) => setNewKind(e.target.value as 'watch' | 'block')} className="ui-select w-28">
                    <option value="watch">盯梢词</option>
                    <option value="block">屏蔽词</option>
                  </select>
                  <input value={newWord} onChange={(e) => setNewWord(e.target.value)} placeholder="输入关键词（不区分大小写）…" className="ui-input min-w-[140px] flex-1" />
                  <button type="submit" className="ui-btn ui-btn-primary ui-btn-lg">
                    <Plus className="h-3.5 w-3.5" /> 添加
                  </button>
                </form>
                <div className="flex flex-wrap gap-1.5">
                  {keywords.map((kw) => (
                    <span
                      key={kw.id}
                      className={`inline-flex items-center gap-1 rounded-full px-2.5 py-0.5 text-[12px] font-medium ${
                        kw.kind === 'watch'
                          ? 'bg-tone-warn-soft text-tone-warn ring-1 ring-inset ring-tone-warn-line/80'
                          : 'bg-surface-sunken text-muted line-through ring-1 ring-inset ring-hairline'
                      }`}
                    >
                      {kw.word}
                      <button type="button" onClick={() => hotApi.deleteKeyword(kw.id).then(loadSettingsTab)} className="hover:text-ink" aria-label="删除关键词">
                        <X className="h-3 w-3" />
                      </button>
                    </span>
                  ))}
                  {keywords.length === 0 && <span className="text-[12px] text-muted">尚未添加关键词</span>}
                </div>
              </div>
            </Card>

            <Card
              title="数据源管理"
              flush
              actions={
                <div className="flex flex-wrap gap-2">
                  <form
                    onSubmit={async (e) => {
                      e.preventDefault()
                      if (!newReddit.trim()) return
                      const id = 'reddit:' + newReddit.trim().replace(/^r\//, '')
                      await hotApi.saveSource(id, { id, enabled: true, sort: sources.length })
                      setNewReddit('')
                      loadSettingsTab()
                    }}
                    className="flex items-center gap-1.5"
                  >
                    <input value={newReddit} onChange={(e) => setNewReddit(e.target.value)} placeholder="Reddit 子版块" className="ui-input ui-input-sm w-32" />
                    <button type="submit" className="ui-btn ui-btn-sm">
                      + Reddit
                    </button>
                  </form>
                  <form
                    onSubmit={async (e) => {
                      e.preventDefault()
                      if (!newDailyHot.trim()) return
                      const id = 'dailyhot:' + newDailyHot.trim().replace(/^\//, '')
                      await hotApi.saveSource(id, { id, enabled: true, sort: sources.length })
                      setNewDailyHot('')
                      loadSettingsTab()
                    }}
                    className="flex items-center gap-1.5"
                  >
                    <input value={newDailyHot} onChange={(e) => setNewDailyHot(e.target.value)} placeholder="DailyHot 如 ithome" className="ui-input ui-input-sm w-36" />
                    <button type="submit" className="ui-btn ui-btn-sm">
                      + DailyHot
                    </button>
                  </form>
                </div>
              }
            >
              <div className="divide-y divide-hairline-soft px-3.5 sm:px-5">
                {sources.map((sv) => (
                  <SettingRow
                    key={sv.meta.id}
                    title={sv.meta.name}
                    description={
                      <span>
                        <span className="font-mono">{sv.meta.id}</span> · 默认 {Math.round(sv.meta.default_interval_s / 60)} 分钟
                        {sv.health.open && <span className="ml-2 text-tone-error">· 熔断中：{sv.health.last_error}</span>}
                      </span>
                    }
                  >
                    {(sv.meta.id.startsWith('dailyhot:') || sv.meta.id.startsWith('reddit:')) && (
                      <button
                        type="button"
                        aria-label={`删除 ${sv.meta.name}`}
                        onClick={() => hotApi.deleteSource(sv.meta.id).then(loadSettingsTab)}
                        className="ui-icon-btn h-7 w-7 hover:text-tone-error"
                      >
                        <Trash2 className="h-3.5 w-3.5" />
                      </button>
                    )}
                    <Switch
                      label={`启用${sv.meta.name}`}
                      checked={sv.config.enabled}
                      onChange={async (on) => {
                        await hotApi.saveSource(sv.meta.id, { ...sv.config, enabled: on })
                        loadSettingsTab()
                      }}
                    />
                  </SettingRow>
                ))}
              </div>
            </Card>
          </div>
        </Page>
      )}

      {selected && <ClusterDetailDrawer cluster={selected} onClose={() => setSelected(null)} />}
    </ShellLayout>
  )
}

export function HotRisingWidget({ active }: { active: boolean }) {
  const [cat, setCat] = useState<'all' | 'tech'>('all')
  const [items, setItems] = useState<HotCluster[] | null>(null)

  const load = useCallback(() => {
    hotApi
      .aggregate({ category: cat, rising: false })
      .then((r) => {
        const list = r.clusters || []
        const rising = list.filter((c) => c.rising || c.is_new)
        setItems((rising.length >= 4 ? rising : list).slice(0, 8))
      })
      .catch(() => setItems([]))
  }, [cat])

  useEffect(() => {
    if (active) load()
  }, [active, load])
  useLiveEvent((m) => {
    if (active && (m.type === 'hot.changed' || m.type === 'reset')) load()
  })

  return (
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
          <div className="space-y-2">
            <div className="ui-skeleton h-7" />
            <div className="ui-skeleton h-7" />
            <div className="ui-skeleton h-7" />
          </div>
        ) : items.length === 0 ? (
          <div className="py-6 text-center text-[12px] text-muted">暂无热点采样数据，进入热点模块可手动刷新</div>
        ) : (
          <div className="divide-y divide-hairline-soft">
            {items.map((c, idx) => (
              <a
                key={c.id}
                href={c.url || '#hot/aggregate'}
                target={c.url ? '_blank' : undefined}
                rel={c.url ? 'noopener noreferrer' : undefined}
                className="ui-row-hover flex items-center gap-2.5 rounded-md px-1.5 py-2 text-[13px]"
              >
                <span className="w-4 shrink-0 text-right font-mono text-[11px] tabular-nums text-muted-soft">{idx + 1}</span>
                <span className="min-w-0 flex-1 truncate text-ink">{c.title}</span>
                <Tag>{sourceLabel(c.platforms[0] || '')}</Tag>
              </a>
            ))}
          </div>
        )}
      </div>
    </Widget>
  )
}
