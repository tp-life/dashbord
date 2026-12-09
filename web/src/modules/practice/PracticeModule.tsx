import { useCallback, useEffect, useMemo, useState } from 'react'
import {
  BarChart3,
  BookOpen,
  Check,
  CheckCircle2,
  Download,
  FileText,
  Flame,
  Info,
  Layers,
  ListChecks,
  Loader2,
  MessageSquare,
  Pause,
  Play,
  Plus,
  RefreshCw,
  RotateCcw,
  Send,
  Settings,
  Trash2,
  Upload,
} from 'lucide-react'
import { ShellLayout, SidebarNav, type NavItem } from '../../shell/Layout'
import { initialTab, readHash, writeHash } from '../../shell/hash'
import { useRegisterCommands, useShell, type CommandItem } from '../../shell/context'
import { useLiveEvent } from '../../shell/live'
import { useFeatures } from '../../shell/features'
import { CodeEditor } from '../../components/CodeEditor'
import { AIStatusCard } from '../../components/settings/AIStatusCard'
import { Dialog, Field, SettingRow, Switch } from '../../ui/forms'
import {
  Card,
  EmptyState,
  MeterBar,
  Notice,
  Page,
  PageHeader,
  Pill,
  SearchField,
  Segmented,
  StatGrid,
  StatTile,
  Tag,
  Toolbar,
  type Tone,
} from '../../ui/kit'
import { Widget } from '../../workbench/HomeWidgets'
import { ProblemSolver } from './ProblemSolver'
import {
  practiceApi,
  type CardUnit,
  type PracticeCard,
  type PracticeDeck,
  type PracticeInterview,
  type PracticeList,
  type PracticeProblem,
  type PracticeSettings,
  type PracticeStats,
  type TodayPlan,
} from './api'

type Tab = 'today' | 'problems' | 'lists' | 'cards' | 'review' | 'interview' | 'stats' | 'settings'
const VALID_TABS: readonly Tab[] = ['today', 'problems', 'lists', 'cards', 'review', 'interview', 'stats', 'settings']

const NAV: NavItem<Tab>[] = [
  { id: 'today', label: '今日计划', icon: Flame, section: '练习' },
  { id: 'problems', label: '题库', icon: BookOpen, section: '练习' },
  { id: 'lists', label: '题单', icon: ListChecks, section: '练习' },
  { id: 'interview', label: '模拟面试', icon: MessageSquare, section: '练习' },
  { id: 'cards', label: '知识卡片', icon: Layers, section: '沉淀与复习' },
  { id: 'review', label: '复习队列', icon: RotateCcw, section: '沉淀与复习' },
  { id: 'stats', label: '统计', icon: BarChart3, section: '管理' },
  { id: 'settings', label: '设置', icon: Settings, section: '管理' },
]

const REASON_LABEL: Record<string, string> = {
  daily: '每日一题',
  review: '到期复习',
  weak_tag: '薄弱题型',
}

const DIFF_META: Record<string, { label: string; tone: Tone }> = {
  Easy: { label: '简单', tone: 'ok' },
  Medium: { label: '中等', tone: 'warn' },
  Hard: { label: '困难', tone: 'error' },
}

const CARD_KIND_LABEL: Record<string, string> = {
  qa: '问答',
  cloze: '填空',
  concept: '概念',
}

const CARD_STATUS_META: Record<string, { label: string; tone: Tone }> = {
  pending: { label: '待确认', tone: 'warn' },
  active: { label: '学习中', tone: 'info' },
  suspended: { label: '已暂停', tone: 'neutral' },
  mastered: { label: '已掌握', tone: 'ok' },
}

function renderClozeFront(front: string, cloze: number, revealed: boolean): string {
  if (!cloze) return front
  return front.replace(/\{\{c(\d+)::([^}]+)\}\}/g, (_, idxStr, content) => {
    const idx = Number(idxStr)
    if (idx === cloze) {
      return revealed ? `【${content}】` : '[ ... ]'
    }
    return content
  })
}

export function PracticeModule({ active }: { active: boolean }) {
  const [tab, setTab] = useState<Tab>(() => initialTab('practice', VALID_TABS, 'today'))
  const [activeSlug, setActiveSlug] = useState<string | null>(null)
  const [activeMode, setActiveMode] = useState<'daily' | 'list' | 'review' | 'free'>('free')
  const [rev, setRev] = useState(0)

  const reload = useCallback(() => setRev((n) => n + 1), [])
  useLiveEvent((ev) => {
    if (ev.type === 'practice.changed' || ev.type === 'reset') reload()
  })

  useEffect(() => {
    const onHash = () => {
      const h = readHash()
      if (h.module === 'practice' && VALID_TABS.includes(h.tab as Tab)) {
        setActiveSlug(null)
        setTab(h.tab as Tab)
      }
    }
    window.addEventListener('hashchange', onHash)
    return () => window.removeEventListener('hashchange', onHash)
  }, [])

  useEffect(() => {
    if (active) writeHash('practice', tab)
  }, [active, tab])

  const commands = useMemo<CommandItem[]>(
    () =>
      NAV.map((item) => ({
        id: `practice.page.${item.id}`,
        category: '页面跳转',
        title: item.id === 'settings' || item.id === 'stats' ? `学习 · ${item.label}` : item.label,
        sub: `学习 · ${item.label}`,
        keywords: ['practice', '学习', '刷题', item.id],
        icon: item.icon,
        module: 'practice',
        run: () => {
          setActiveSlug(null)
          setTab(item.id)
        },
      })),
    [],
  )
  useRegisterCommands('practice', commands)

  if (!active) return null

  const openProblem = (slug: string, mode: 'daily' | 'list' | 'review' | 'free' = 'free') => {
    setActiveSlug(slug)
    setActiveMode(mode)
  }

  return (
    <ShellLayout
      bleed={Boolean(activeSlug)}
      nav={
        <SidebarNav
          items={NAV}
          active={tab}
          onSelect={(next) => {
            setActiveSlug(null)
            setTab(next)
          }}
        />
      }
    >
      {activeSlug ? (
        <ProblemSolver slug={activeSlug} mode={activeMode} onBack={() => setActiveSlug(null)} onSolved={reload} />
      ) : (
        <>
          {tab === 'today' && <TodayView rev={rev} onOpen={(s, m) => openProblem(s, m)} onGoTab={setTab} />}
          {tab === 'problems' && <ProblemsView rev={rev} onOpen={(s) => openProblem(s, 'free')} />}
          {tab === 'lists' && <ListsView rev={rev} onOpen={(s) => openProblem(s, 'list')} />}
          {tab === 'cards' && <CardsView rev={rev} onReload={reload} />}
          {tab === 'review' && <ReviewView rev={rev} onOpenProblem={(s) => openProblem(s, 'review')} onReload={reload} />}
          {tab === 'interview' && <InterviewView rev={rev} onReload={reload} />}
          {tab === 'stats' && <StatsView rev={rev} />}
          {tab === 'settings' && <SettingsView rev={rev} onReload={reload} />}
        </>
      )}
    </ShellLayout>
  )
}

// ---------------------------------------------------------------- Today

function TodayView({ rev, onOpen, onGoTab }: { rev: number; onOpen: (slug: string, mode: 'daily' | 'review') => void; onGoTab: (t: Tab) => void }) {
  const [plan, setPlan] = useState<TodayPlan | null>(null)
  useEffect(() => {
    practiceApi.today().then(setPlan).catch(() => {})
  }, [rev])

  return (
    <Page>
      <PageHeader
        title="今日学习"
        description="每天少量高频算法题与间隔重复复习，确定性挑选确保多端离线一致。"
        actions={
          <button type="button" onClick={() => onGoTab('review')} className="ui-btn ui-btn-primary">
            <RotateCcw className="h-3.5 w-3.5" /> 进入复习队列
          </button>
        }
      />

      {!plan ? (
        <div className="space-y-4">
          <StatGrid cols={4}>
            {Array.from({ length: 4 }, (_, i) => (
              <div key={i} className="ui-skeleton h-28 rounded-xl" />
            ))}
          </StatGrid>
          <div className="ui-skeleton h-64 rounded-xl" />
        </div>
      ) : (
        <>
          <StatGrid cols={4}>
            <StatTile label="今日题目进度" value={`${plan.daily_done}/${plan.items.length}`} icon={Flame} hint={plan.date} />
            <StatTile
              label="待复习题目"
              value={plan.due_problems}
              tone={plan.due_problems > 0 ? 'warn' : 'neutral'}
              icon={BookOpen}
              hint="点击进入复习队列"
              onClick={() => onGoTab('review')}
            />
            <StatTile
              label="待复习知识卡片"
              value={plan.due_cards}
              tone={plan.due_cards > 0 ? 'info' : 'neutral'}
              icon={Layers}
              hint="SM-2 间隔重复"
              onClick={() => onGoTab('review')}
            />
            <StatTile
              label="连续打卡"
              value={plan.streak}
              unit="天"
              tone={plan.streak > 0 ? 'ok' : 'neutral'}
              icon={CheckCircle2}
              hint="每天至少完成 1 次练习或复习"
            />
          </StatGrid>

          {plan.pending_cards > 0 && (
            <Notice
              tone="info"
              icon={Info}
              action={
                <button type="button" onClick={() => onGoTab('cards')} className="ui-btn ui-btn-sm">
                  去确认
                </button>
              }
            >
              有 {plan.pending_cards} 张 AI 候选卡片等待确认，确认后才会加入复习队列。
            </Notice>
          )}

          <Card title={`今日推荐（${plan.date}）`} description="优先覆盖到期复习与近期薄弱题型" flush>
            {plan.items.length === 0 ? (
              <div className="p-6">
                <EmptyState icon={Flame} title="今日暂无推荐题目" description="可前往「题库」同步力扣题库或自选题单开始练习。" />
              </div>
            ) : (
              <div className="divide-y divide-hairline-soft">
                {plan.items.map((it) => {
                  const dm = DIFF_META[it.difficulty]
                  return (
                    <div key={it.slug} className="ui-row-hover flex items-center justify-between gap-4 px-5 py-3.5">
                      <div className="min-w-0 flex-1">
                        <div className="flex flex-wrap items-center gap-2">
                          <Tag>{REASON_LABEL[it.reason] || it.reason}</Tag>
                          <span className="truncate text-[14px] font-medium text-ink">
                            {it.frontend_id ? `${it.frontend_id}. ` : ''}
                            {it.title_cn || it.title}
                          </span>
                          {dm && <Pill tone={dm.tone}>{dm.label}</Pill>}
                          {it.done_today && <Pill tone="ok" dot>今日已完成</Pill>}
                        </div>
                        {(it.tags || []).length > 0 && (
                          <div className="mt-1.5 flex flex-wrap gap-1.5">
                            {(it.tags || []).map((t) => (
                              <span key={t} className="text-[12px] text-muted">
                                #{t}
                              </span>
                            ))}
                          </div>
                        )}
                      </div>
                      <button
                        type="button"
                        onClick={() => onOpen(it.slug, it.reason === 'review' ? 'review' : 'daily')}
                        className={`ui-btn shrink-0 ${it.done_today ? '' : 'ui-btn-primary'}`}
                      >
                        {it.done_today ? '再刷一次' : '开始做题'}
                      </button>
                    </div>
                  )
                })}
              </div>
            )}
          </Card>
        </>
      )}
    </Page>
  )
}

// ---------------------------------------------------------------- Problems

function ProblemsView({ rev, onOpen }: { rev: number; onOpen: (slug: string) => void }) {
  const { notify } = useShell()
  const [items, setItems] = useState<PracticeProblem[] | null>(null)
  const [q, setQ] = useState('')
  const [diff, setDiff] = useState<'' | 'Easy' | 'Medium' | 'Hard'>('')
  const [syncing, setSyncing] = useState(false)

  const load = useCallback(() => {
    practiceApi
      .listProblems({ q, difficulty: diff })
      .then((r) => setItems(r.items || []))
      .catch(() => setItems([]))
  }, [q, diff])

  useEffect(load, [load, rev])

  const syncLC = async () => {
    setSyncing(true)
    try {
      const r = await practiceApi.syncCatalog(q)
      notify(`已从力扣同步 ${r.synced} 道题目`)
      load()
    } catch (e: unknown) {
      notify(e instanceof Error ? e.message : '拉取失败', true)
    } finally {
      setSyncing(false)
    }
  }

  return (
    <Page>
      <PageHeader
        title="题库"
        description="按题号、中文标题或 slug 检索本地题库，支持一键从力扣拉取增量题目。"
        actions={
          <button type="button" disabled={syncing} onClick={syncLC} className="ui-btn">
            <RefreshCw className={`h-3.5 w-3.5 ${syncing ? 'animate-spin' : ''}`} />
            {syncing ? '同步中…' : '从力扣拉取'}
          </button>
        }
      />

      <Toolbar
        end={
          <Segmented
            value={diff}
            onChange={setDiff}
            options={[
              { value: '', label: '全部' },
              { value: 'Easy', label: '简单' },
              { value: 'Medium', label: '中等' },
              { value: 'Hard', label: '困难' },
            ]}
          />
        }
      >
        <SearchField value={q} onChange={setQ} placeholder="搜索题号 / 中文名 / slug…" className="w-80" />
      </Toolbar>

      {items === null ? (
        <div className="space-y-2">
          {Array.from({ length: 6 }, (_, i) => (
            <div key={i} className="ui-skeleton h-11 rounded-lg" />
          ))}
        </div>
      ) : items.length === 0 ? (
        <EmptyState
          icon={BookOpen}
          title={q || diff ? '没有匹配的题目' : '题库是空的'}
          description={q || diff ? '换个关键词或难度再试。' : '从力扣拉取题目列表，之后可以按难度和题单练习。'}
          action={
            q || diff ? (
              <button
                type="button"
                onClick={() => {
                  setQ('')
                  setDiff('')
                }}
                className="ui-btn"
              >
                清空筛选
              </button>
            ) : (
              <button type="button" disabled={syncing} onClick={syncLC} className="ui-btn ui-btn-primary">
                {syncing ? '拉取中…' : '从力扣拉取'}
              </button>
            )
          }
        />
      ) : (
        <Card flush>
          <div className="overflow-x-auto">
            <table className="ui-table">
              <thead>
                <tr>
                  <th className="w-20">#</th>
                  <th>题目</th>
                  <th className="w-24">难度</th>
                  <th>标签</th>
                  <th className="w-32">状态</th>
                </tr>
              </thead>
              <tbody>
                {items.map((p) => {
                  const dm = DIFF_META[p.difficulty]
                  return (
                    <tr key={p.slug} onClick={() => onOpen(p.slug)} className="cursor-pointer">
                      <td className="font-mono tabular-nums text-muted">{p.frontend_id || '—'}</td>
                      <td className="font-medium text-ink">{p.title_cn || p.title}</td>
                      <td>{dm ? <Pill tone={dm.tone}>{dm.label}</Pill> : <span className="text-muted">{p.difficulty}</span>}</td>
                      <td className="max-w-[280px] truncate text-muted">{(p.tags || []).slice(0, 3).join(' · ') || '—'}</td>
                      <td>
                        {p.flags?.mastered ? (
                          <Pill tone="ok" dot>
                            已掌握
                          </Pill>
                        ) : p.schedule?.last_grade ? (
                          <Tag>{p.schedule.last_grade}</Tag>
                        ) : (
                          <span className="text-muted-soft">未做</span>
                        )}
                      </td>
                    </tr>
                  )
                })}
              </tbody>
            </table>
          </div>
        </Card>
      )}
    </Page>
  )
}

// ---------------------------------------------------------------- Lists

function ListsView({ rev, onOpen }: { rev: number; onOpen: (slug: string) => void }) {
  const { notify, confirm } = useShell()
  const [lists, setLists] = useState<PracticeList[] | null>(null)
  const [selectedId, setSelectedId] = useState<string>('')
  const [creating, setCreating] = useState(false)
  const [newName, setNewName] = useState('')
  const [newSlugs, setNewSlugs] = useState('')
  const [saving, setSaving] = useState(false)

  const load = useCallback(() => {
    practiceApi
      .listLists()
      .then((r) => {
        const arr = r.items || []
        setLists(arr)
        if (!selectedId && arr.length) setSelectedId(arr[0].id)
      })
      .catch(() => setLists([]))
  }, [selectedId])
  useEffect(load, [load, rev])

  const current = (lists || []).find((l) => l.id === selectedId) || (lists || [])[0]

  const createCustom = async () => {
    if (!newName.trim()) return
    setSaving(true)
    try {
      const slugs = newSlugs
        .split(/[\s,]+/)
        .map((s) => s.trim())
        .filter(Boolean)
      const created = await practiceApi.createList({ name: newName.trim(), slugs })
      setNewName('')
      setNewSlugs('')
      setCreating(false)
      setSelectedId(created.id)
      notify(`已创建题单「${created.name}」`)
      load()
    } catch (e: unknown) {
      notify(e instanceof Error ? e.message : '创建失败', true)
    } finally {
      setSaving(false)
    }
  }

  return (
    <Page>
      <PageHeader
        title="题单"
        description="内置高频题单与自建同步题单，按进度逐题推进。"
        actions={
          <button type="button" onClick={() => setCreating(true)} className="ui-btn ui-btn-primary">
            <Plus className="h-3.5 w-3.5" /> 新建题单
          </button>
        }
      />

      {lists === null ? (
        <div className="grid grid-cols-1 gap-4 md:grid-cols-12">
          <div className="ui-skeleton h-72 rounded-xl md:col-span-4" />
          <div className="ui-skeleton h-72 rounded-xl md:col-span-8" />
        </div>
      ) : (
        <div className="grid grid-cols-1 gap-4 md:grid-cols-12">
          <div className="md:col-span-4">
            <Card title="全部题单" flush>
              <div className="divide-y divide-hairline-soft">
                {lists.map((l) => {
                  const pct = l.slugs.length ? Math.round(((l.solved_count || 0) / l.slugs.length) * 100) : 0
                  const active = current?.id === l.id
                  return (
                    <button
                      key={l.id}
                      type="button"
                      onClick={() => setSelectedId(l.id)}
                      className={`block w-full px-4 py-3 text-left transition-colors ${active ? 'bg-primary-soft/55' : 'hover:bg-surface'}`}
                    >
                      <div className="flex items-center justify-between gap-2 text-[13px]">
                        <span className={`truncate font-medium ${active ? 'text-primary-ink' : 'text-ink'}`}>{l.name}</span>
                        <span className="shrink-0 font-mono text-[12px] tabular-nums text-muted">
                          {l.solved_count || 0}/{l.slugs.length}
                        </span>
                      </div>
                      <div className="mt-2">
                        <MeterBar value={pct} />
                      </div>
                    </button>
                  )
                })}
              </div>
            </Card>
          </div>

          <div className="md:col-span-8">
            {current ? (
              <Card
                title={current.name}
                description={`${current.kind === 'builtin' ? '内置题单' : '自建题单（多端同步）'} · 进度 ${current.solved_count || 0}/${current.slugs.length}`}
                flush
                actions={
                  current.kind === 'custom' ? (
                    <button
                      type="button"
                      onClick={() =>
                        confirm({
                          title: `删除题单「${current.name}」？`,
                          description: '删除题单不会删除题目本身及历史做题记录。',
                          confirmLabel: '删除题单',
                          danger: true,
                          onConfirm: async () => {
                            await practiceApi.deleteList(current.id)
                            setSelectedId('')
                            notify('已删除题单')
                            load()
                          },
                        })
                      }
                      className="ui-btn ui-btn-sm text-tone-error"
                    >
                      <Trash2 className="h-3.5 w-3.5" /> 删除
                    </button>
                  ) : undefined
                }
              >
                <div className="overflow-x-auto">
                  <table className="ui-table">
                    <thead>
                      <tr>
                        <th className="w-14">#</th>
                        <th>题目</th>
                        <th className="w-24">难度</th>
                        <th className="w-24">最近评分</th>
                      </tr>
                    </thead>
                    <tbody>
                      {(current.entries || []).map((e, i) => {
                        const dm = DIFF_META[e.difficulty]
                        return (
                          <tr key={e.slug} onClick={() => onOpen(e.slug)} className="cursor-pointer">
                            <td className="font-mono tabular-nums text-muted">{i + 1}</td>
                            <td>
                              <span className={`font-medium ${e.solved ? 'text-tone-ok' : 'text-ink'}`}>{e.title_cn || e.title}</span>
                            </td>
                            <td>{dm ? <Pill tone={dm.tone}>{dm.label}</Pill> : <span className="text-muted">{e.difficulty}</span>}</td>
                            <td className="text-muted">{e.last_grade ? <Tag>{e.last_grade}</Tag> : '—'}</td>
                          </tr>
                        )
                      })}
                    </tbody>
                  </table>
                </div>
              </Card>
            ) : (
              <EmptyState icon={ListChecks} title="请选择题单" description="点击左侧题单查看包含的题目与完成进度。" />
            )}
          </div>
        </div>
      )}

      <Dialog
        open={creating}
        title="新建自建题单"
        description="题单配置会随学习模块自动多端同步。"
        onClose={() => setCreating(false)}
        footer={
          <>
            <button type="button" onClick={() => setCreating(false)} className="ui-btn">
              取消
            </button>
            <button type="button" disabled={saving || !newName.trim()} onClick={createCustom} className="ui-btn ui-btn-primary">
              {saving && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
              创建题单
            </button>
          </>
        }
      >
        <Field label="题单名称">
          <input value={newName} onChange={(e) => setNewName(e.target.value)} placeholder="例如：面试高频 30 题" className="ui-input" autoFocus />
        </Field>
        <Field label="题目 slug 列表" hint="用逗号、空格或换行分隔，例如 two-sum, lru-cache">
          <textarea value={newSlugs} onChange={(e) => setNewSlugs(e.target.value)} rows={4} placeholder="two-sum, lru-cache" className="ui-textarea font-mono text-[13px]" />
        </Field>
      </Dialog>
    </Page>
  )
}

// ---------------------------------------------------------------- Cards & Decks

function CardsView({ rev, onReload }: { rev: number; onReload: () => void }) {
  const { notify, confirm } = useShell()
  const [decks, setDecks] = useState<PracticeDeck[]>([])
  const [cards, setCards] = useState<PracticeCard[] | null>(null)
  const [deckId, setDeckId] = useState<string>('')
  const [status, setStatus] = useState<string>('')
  const [newDeckName, setNewDeckName] = useState('')
  const [editing, setEditing] = useState<Partial<PracticeCard> | null>(null)
  const [importOpen, setImportOpen] = useState(false)
  const [importFmt, setImportFmt] = useState<'markdown' | 'tsv'>('markdown')
  const [importText, setImportText] = useState('')

  const load = useCallback(() => {
    practiceApi
      .listDecks()
      .then((r) => setDecks(r.items || []))
      .catch(() => {})
    practiceApi
      .listCards({ deck_id: deckId || undefined, status: status || undefined })
      .then((r) => setCards(r.items || []))
      .catch(() => setCards([]))
  }, [deckId, status])

  useEffect(load, [load, rev])

  const saveCard = async () => {
    if (!editing?.front?.trim()) return
    try {
      if (editing.id) {
        await practiceApi.updateCard(editing.id, editing)
        notify('已更新知识卡片')
      } else {
        await practiceApi.createCard({ ...editing, deck_id: editing.deck_id || deckId || 'default', status: editing.status || 'active' })
        notify('已创建知识卡片')
      }
      setEditing(null)
      load()
      onReload()
    } catch (e: unknown) {
      notify(e instanceof Error ? e.message : '保存失败', true)
    }
  }

  return (
    <Page>
      <PageHeader
        title="知识卡片"
        description="管理牌组与闪卡，支持问答、填空（{{c1::...}}）与概念卡片，按 SM-2 调度复习。"
        actions={
          <>
            <button type="button" onClick={() => setImportOpen(true)} className="ui-btn">
              <Upload className="h-3.5 w-3.5" /> 导入
            </button>
            <a
              href={`/api/practice/cards/export?format=markdown${deckId ? `&deck_id=${encodeURIComponent(deckId)}` : ''}`}
              className="ui-btn"
            >
              <Download className="h-3.5 w-3.5" /> 导出 MD
            </a>
            <button
              type="button"
              onClick={() => setEditing({ deck_id: deckId || 'default', kind: 'qa', front: '', back: '', tags: [], status: 'active' })}
              className="ui-btn ui-btn-primary"
            >
              <Plus className="h-3.5 w-3.5" /> 新建卡片
            </button>
          </>
        }
      />

      <div className="grid grid-cols-1 gap-4 md:grid-cols-12">
        <div className="md:col-span-3">
          <Card title="牌组">
            <div className="space-y-1">
              <button
                type="button"
                onClick={() => setDeckId('')}
                className={`flex h-8 w-full items-center justify-between rounded-md px-2.5 text-left text-[13px] ${
                  deckId === '' ? 'bg-primary-soft font-medium text-primary-ink' : 'text-body hover:bg-surface-strong/70 hover:text-ink'
                }`}
              >
                <span>全部牌组</span>
              </button>
              {decks.map((d) => {
                const on = deckId === d.id
                return (
                  <div
                    key={d.id}
                    className={`flex h-8 items-center justify-between gap-1 rounded-md px-2.5 text-[13px] ${
                      on ? 'bg-primary-soft font-medium text-primary-ink' : 'text-body hover:bg-surface-strong/70 hover:text-ink'
                    }`}
                  >
                    <button type="button" onClick={() => setDeckId(d.id)} className="min-w-0 flex-1 truncate text-left">
                      {d.name} <span className="font-mono text-[11px] text-muted">({d.card_count || 0})</span>
                    </button>
                    <div className="flex shrink-0 items-center gap-0.5">
                      <button
                        type="button"
                        aria-label={d.suspended ? '恢复牌组' : '暂停牌组'}
                        title={d.suspended ? '恢复牌组' : '暂停牌组'}
                        onClick={async () => {
                          await practiceApi.updateDeck(d.id, { ...d, suspended: !d.suspended })
                          load()
                        }}
                        className="ui-icon-btn h-6 w-6"
                      >
                        {d.suspended ? <Play className="h-3 w-3" /> : <Pause className="h-3 w-3" />}
                      </button>
                      {d.id !== 'default' && (
                        <button
                          type="button"
                          aria-label="删除牌组"
                          title="删除牌组（卡片将移至默认牌组）"
                          onClick={() =>
                            confirm({
                              title: `删除牌组「${d.name}」？`,
                              description: '该牌组下的所有卡片将自动移至默认牌组，不会丢失。',
                              confirmLabel: '删除牌组',
                              danger: true,
                              onConfirm: async () => {
                                await practiceApi.deleteDeck(d.id)
                                if (deckId === d.id) setDeckId('')
                                notify('已删除牌组')
                                load()
                              },
                            })
                          }
                          className="ui-icon-btn h-6 w-6 hover:text-tone-error"
                        >
                          <Trash2 className="h-3 w-3" />
                        </button>
                      )}
                    </div>
                  </div>
                )
              })}
              <form
                onSubmit={async (e) => {
                  e.preventDefault()
                  if (!newDeckName.trim()) return
                  await practiceApi.createDeck({ name: newDeckName.trim() })
                  setNewDeckName('')
                  load()
                }}
                className="flex gap-1.5 pt-3"
              >
                <input
                  value={newDeckName}
                  onChange={(e) => setNewDeckName(e.target.value)}
                  placeholder="新牌组名"
                  className="ui-input ui-input-sm flex-1"
                />
                <button type="submit" aria-label="创建牌组" className="ui-btn ui-btn-primary">
                  <Plus className="h-3.5 w-3.5" />
                </button>
              </form>
            </div>
          </Card>
        </div>

        <div className="space-y-4 md:col-span-9">
          <Toolbar>
            <Segmented
              value={status}
              onChange={setStatus}
              options={[
                { value: '', label: '全部' },
                { value: 'pending', label: '待确认候选' },
                { value: 'active', label: '学习中' },
                { value: 'suspended', label: '已暂停' },
                { value: 'mastered', label: '已掌握' },
              ]}
            />
          </Toolbar>

          {cards === null ? (
            <div className="space-y-2">
              {Array.from({ length: 4 }, (_, i) => (
                <div key={i} className="ui-skeleton h-24 rounded-xl" />
              ))}
            </div>
          ) : cards.length === 0 ? (
            <EmptyState
              icon={Layers}
              title="暂无知识卡片"
              description="手动创建，或在笔记、阅读、热点与源码阅读中用 AI 一键提炼。"
              action={
                <button
                  type="button"
                  onClick={() => setEditing({ deck_id: deckId || 'default', kind: 'qa', front: '', back: '', tags: [], status: 'active' })}
                  className="ui-btn ui-btn-primary"
                >
                  <Plus className="h-3.5 w-3.5" /> 新建卡片
                </button>
              }
            />
          ) : (
            <Card flush>
              <div className="divide-y divide-hairline-soft">
                {cards.map((c) => {
                  const sm = CARD_STATUS_META[c.status] || { label: c.status, tone: 'neutral' as Tone }
                  return (
                    <div key={c.id} className="space-y-2 px-5 py-4">
                      <div className="flex flex-wrap items-center justify-between gap-2">
                        <div className="flex flex-wrap items-center gap-1.5">
                          <Tag>{CARD_KIND_LABEL[c.kind] || c.kind}</Tag>
                          <Pill tone={sm.tone}>{sm.label}</Pill>
                          {c.source_kind !== 'manual' && <span className="text-[12px] text-muted">来源：{c.source_kind}</span>}
                        </div>
                        <div className="flex items-center gap-1.5">
                          {c.status === 'pending' && (
                            <button
                              type="button"
                              onClick={async () => {
                                await practiceApi.updateCard(c.id, { ...c, status: 'active' })
                                notify('已确认加入复习')
                                load()
                                onReload()
                              }}
                              className="ui-btn ui-btn-sm text-tone-ok"
                            >
                              <Check className="h-3.5 w-3.5" /> 确认加入复习
                            </button>
                          )}
                          <button type="button" onClick={() => setEditing(c)} className="ui-btn ui-btn-sm ui-btn-ghost">
                            编辑
                          </button>
                          <button
                            type="button"
                            onClick={() =>
                              confirm({
                                title: '删除这张知识卡片？',
                                description: '删除后该卡片及其复习记录将同步移除。',
                                confirmLabel: '删除',
                                danger: true,
                                onConfirm: async () => {
                                  await practiceApi.deleteCard(c.id)
                                  notify('已删除卡片')
                                  load()
                                  onReload()
                                },
                              })
                            }
                            className="ui-btn ui-btn-sm ui-btn-ghost text-tone-error"
                          >
                            删除
                          </button>
                        </div>
                      </div>
                      <div className="whitespace-pre-wrap text-[13px] font-medium leading-relaxed text-ink">{c.front}</div>
                      {c.back && (
                        <div className="whitespace-pre-wrap border-t border-hairline-soft pt-2 text-[13px] leading-relaxed text-muted">{c.back}</div>
                      )}
                    </div>
                  )
                })}
              </div>
            </Card>
          )}
        </div>
      </div>

      {/* Edit Modal */}
      <Dialog
        open={Boolean(editing)}
        title={editing?.id ? '编辑知识卡片' : '新建知识卡片'}
        onClose={() => setEditing(null)}
        footer={
          <>
            <button type="button" onClick={() => setEditing(null)} className="ui-btn">
              取消
            </button>
            <button type="button" disabled={!editing?.front?.trim()} onClick={saveCard} className="ui-btn ui-btn-primary">
              保存
            </button>
          </>
        }
      >
        {editing && (
          <>
            <div className="grid grid-cols-3 gap-3">
              <Field label="牌组">
                <select value={editing.deck_id || 'default'} onChange={(e) => setEditing({ ...editing, deck_id: e.target.value })} className="ui-select">
                  {decks.map((d) => (
                    <option key={d.id} value={d.id}>
                      {d.name}
                    </option>
                  ))}
                </select>
              </Field>
              <Field label="类型">
                <select value={editing.kind || 'qa'} onChange={(e) => setEditing({ ...editing, kind: e.target.value as PracticeCard['kind'] })} className="ui-select">
                  <option value="qa">问答</option>
                  <option value="cloze">填空 ({'{{c1::...}}'})</option>
                  <option value="concept">概念</option>
                </select>
              </Field>
              <Field label="状态">
                <select value={editing.status || 'active'} onChange={(e) => setEditing({ ...editing, status: e.target.value as PracticeCard['status'] })} className="ui-select">
                  <option value="active">学习中</option>
                  <option value="pending">待确认</option>
                  <option value="suspended">暂停</option>
                  <option value="mastered">已掌握</option>
                </select>
              </Field>
            </div>
            <Field label="正面" hint="填空卡请使用 {{c1::关键词}} 语法标记挖空位置">
              <textarea
                rows={3}
                value={editing.front || ''}
                onChange={(e) => setEditing({ ...editing, front: e.target.value })}
                placeholder="输入问题、概念或挖空句子…"
                className="ui-textarea"
              />
            </Field>
            <Field label="背面（答案 / 解释 / 例子）">
              <textarea
                rows={4}
                value={editing.back || ''}
                onChange={(e) => setEditing({ ...editing, back: e.target.value })}
                placeholder="输入参考答案或补充说明…"
                className="ui-textarea"
              />
            </Field>
          </>
        )}
      </Dialog>

      {/* Import Modal */}
      <Dialog
        open={importOpen}
        wide
        title="导入知识卡片"
        description="支持 Markdown（Q:/A: 块）或 Anki TSV 批量导入到当前选中牌组。"
        onClose={() => setImportOpen(false)}
        footer={
          <>
            <button type="button" onClick={() => setImportOpen(false)} className="ui-btn">
              取消
            </button>
            <button
              type="button"
              disabled={!importText.trim()}
              onClick={async () => {
                await practiceApi.importCards({ format: importFmt, deck_id: deckId || 'default', text: importText })
                setImportOpen(false)
                setImportText('')
                notify('导入成功')
                load()
                onReload()
              }}
              className="ui-btn ui-btn-primary"
            >
              导入
            </button>
          </>
        }
      >
        <Segmented
          value={importFmt}
          onChange={setImportFmt}
          options={[
            { value: 'markdown', label: 'Markdown (Q:/A:)' },
            { value: 'tsv', label: 'Anki TSV' },
          ]}
        />
        <Field label="粘贴内容">
          <textarea
            rows={8}
            value={importText}
            onChange={(e) => setImportText(e.target.value)}
            placeholder={importFmt === 'markdown' ? 'Q: 问题\nA: 答案\nTags: 分布式\n---' : '正面\t背面\t标签'}
            className="ui-textarea font-mono text-[13px]"
          />
        </Field>
      </Dialog>
    </Page>
  )
}

// ---------------------------------------------------------------- Unified Review Queue

function ReviewView({ rev, onOpenProblem, onReload }: { rev: number; onOpenProblem: (slug: string) => void; onReload: () => void }) {
  const [filter, setFilter] = useState<'all' | 'problems' | 'cards'>('all')
  const [problems, setProblems] = useState<{ slug: string; frontend_id: string; title: string; title_cn: string; difficulty: string; overdue_days: number }[]>([])
  const [cards, setCards] = useState<CardUnit[]>([])
  const [revealed, setRevealed] = useState(false)

  const load = useCallback(() => {
    practiceApi
      .reviewQueue()
      .then((r) => {
        setProblems(r.problems || [])
        setCards(r.cards || [])
        setRevealed(false)
      })
      .catch(() => {})
  }, [])
  useEffect(load, [load, rev])

  const activeCard = cards[0]

  const rateCard = useCallback(
    async (grade: 'again' | 'hard' | 'good' | 'easy') => {
      if (!activeCard) return
      await practiceApi.reviewCard(activeCard.card.id, activeCard.cloze, grade)
      setCards((prev) => prev.slice(1))
      setRevealed(false)
      onReload()
    },
    [activeCard, onReload],
  )

  useEffect(() => {
    if (!activeCard || filter === 'problems') return
    const onKey = (e: KeyboardEvent) => {
      if (e.target instanceof HTMLInputElement || e.target instanceof HTMLTextAreaElement) return
      if (e.code === 'Space') {
        e.preventDefault()
        setRevealed((r) => !r)
      } else if (revealed) {
        if (e.key === '1') void rateCard('again')
        else if (e.key === '2') void rateCard('hard')
        else if (e.key === '3') void rateCard('good')
        else if (e.key === '4') void rateCard('easy')
      }
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [activeCard, revealed, filter, rateCard])

  return (
    <Page>
      <PageHeader
        title="复习队列"
        description="按 SM-2 记忆曲线集中复习到期知识卡片与算法题，支持空格翻面与 1–4 数字键评分。"
      />

      <Toolbar>
        <Segmented
          value={filter}
          onChange={setFilter}
          options={[
            { value: 'all', label: '全部', count: problems.length + cards.length },
            { value: 'cards', label: '知识卡片', count: cards.length },
            { value: 'problems', label: '算法题', count: problems.length },
          ]}
        />
      </Toolbar>

      {filter !== 'problems' && (
        <Card
          title="知识卡片复习"
          description={
            <span className="inline-flex items-center gap-1.5">
              按 <kbd className="ui-kbd">Space</kbd> 翻面，按 <kbd className="ui-kbd">1</kbd>–<kbd className="ui-kbd">4</kbd> 评分
            </span>
          }
          actions={<Tag mono>剩余 {cards.length} 张</Tag>}
        >
          {activeCard ? (
            <div className="mx-auto max-w-2xl space-y-4">
              <div className="flex min-h-[160px] flex-col justify-center rounded-xl border border-hairline-soft bg-surface p-6">
                <div className="mb-3 flex items-center gap-2 text-[12px] text-muted">
                  <Pill tone={activeCard.is_new ? 'info' : activeCard.overdue_days > 0 ? 'warn' : 'neutral'}>
                    {activeCard.is_new ? '新卡' : activeCard.overdue_days > 0 ? `逾期 ${activeCard.overdue_days} 天` : '今日到期'}
                  </Pill>
                  <Tag>{CARD_KIND_LABEL[activeCard.card.kind] || activeCard.card.kind}</Tag>
                  {activeCard.cloze > 0 && <Tag mono>空 #{activeCard.cloze}</Tag>}
                </div>
                <div className="whitespace-pre-wrap text-[16px] font-medium leading-relaxed text-ink">
                  {renderClozeFront(activeCard.card.front, activeCard.cloze, revealed)}
                </div>
                {revealed && activeCard.card.back && (
                  <div className="mt-4 whitespace-pre-wrap border-t border-hairline pt-4 text-[14px] leading-relaxed text-body">
                    {activeCard.card.back}
                  </div>
                )}
              </div>
              {!revealed ? (
                <button type="button" onClick={() => setRevealed(true)} className="ui-btn ui-btn-primary ui-btn-lg w-full">
                  显示答案（空格）
                </button>
              ) : (
                <div className="grid grid-cols-2 gap-2 sm:grid-cols-4">
                  {(
                    [
                      { g: 'again', key: '1', label: '忘了', cls: 'border-tone-error-line bg-tone-error-soft text-tone-error' },
                      { g: 'hard', key: '2', label: '模糊', cls: 'border-tone-warn-line bg-tone-warn-soft text-tone-warn' },
                      { g: 'good', key: '3', label: '想起', cls: 'border-tone-ok-line bg-tone-ok-soft text-tone-ok' },
                      { g: 'easy', key: '4', label: '秒答', cls: 'border-tone-info-line bg-tone-info-soft text-tone-info' },
                    ] as const
                  ).map((b) => (
                    <button
                      key={b.g}
                      type="button"
                      onClick={() => void rateCard(b.g)}
                      className={`flex h-10 items-center justify-center gap-2 rounded-lg border text-[13px] font-medium active:scale-[0.97] ${b.cls}`}
                    >
                      <kbd className="ui-kbd">{b.key}</kbd>
                      <span>{b.label}</span>
                    </button>
                  ))}
                </div>
              )}
            </div>
          ) : (
            <EmptyState icon={CheckCircle2} title="今日知识卡片已全部复习完成" description="干得漂亮，明天会按记忆曲线继续安排到期卡片。" />
          )}
        </Card>
      )}

      {filter !== 'cards' && (
        <Card title="到期复习题目" flush>
          {problems.length === 0 ? (
            <div className="p-6">
              <EmptyState icon={BookOpen} title="暂无到期题目" description="所有已做题目的下一次复习时间均未到期。" />
            </div>
          ) : (
            <div className="divide-y divide-hairline-soft">
              {problems.map((p) => (
                <div key={p.slug} className="ui-row-hover flex items-center justify-between gap-3 px-5 py-3">
                  <div className="flex min-w-0 items-center gap-2.5">
                    <span className="truncate text-[13px] font-medium text-ink">
                      {p.frontend_id ? `${p.frontend_id}. ` : ''}
                      {p.title_cn || p.title}
                    </span>
                    <Pill tone={p.overdue_days > 0 ? 'warn' : 'info'}>
                      {p.overdue_days > 0 ? `逾期 ${p.overdue_days} 天` : '今日到期'}
                    </Pill>
                  </div>
                  <button type="button" onClick={() => onOpenProblem(p.slug)} className="ui-btn ui-btn-sm">
                    重做复习
                  </button>
                </div>
              ))}
            </div>
          )}
        </Card>
      )}
    </Page>
  )
}

// ---------------------------------------------------------------- Mock Interviews

function InterviewView({ rev, onReload }: { rev: number; onReload: () => void }) {
  const { notify } = useShell()
  const { enabled } = useFeatures()
  const [list, setList] = useState<PracticeInterview[]>([])
  const [active, setActive] = useState<PracticeInterview | null>(null)
  const [topics, setTopics] = useState<{ id: string; title: string; category: string }[]>([])
  const [stages, setStages] = useState<string[]>([])
  const [kind, setKind] = useState<'algo' | 'design'>('design')
  const [topicInput, setTopicInput] = useState('')
  const [msgInput, setMsgInput] = useState('')
  const [codeInput, setCodeInput] = useState('')
  const [sending, setSending] = useState(false)

  const load = useCallback(() => {
    practiceApi
      .listInterviews()
      .then((r) => setList(r.items || []))
      .catch(() => {})
    practiceApi
      .designTopics()
      .then((r) => {
        setTopics(r.topics || [])
        setStages(r.stages || [])
      })
      .catch(() => {})
  }, [])
  useEffect(load, [load, rev])

  const start = async () => {
    try {
      const iv = await practiceApi.startInterview(kind, topicInput.trim() || undefined)
      setActive(iv)
      setTopicInput('')
      load()
    } catch (e: unknown) {
      notify(e instanceof Error ? e.message : '发起失败', true)
    }
  }

  const sendMsg = async (nextStage?: string) => {
    if (!active || !msgInput.trim()) return
    setSending(true)
    try {
      await practiceApi.sendInterviewMsg(active.id, msgInput.trim(), active.kind === 'algo' ? codeInput : '', nextStage)
      setMsgInput('')
      const fresh = await practiceApi.getInterview(active.id)
      setActive(fresh)
    } catch (e: unknown) {
      notify(e instanceof Error ? e.message : '发送失败', true)
    } finally {
      setSending(false)
    }
  }

  const finish = async () => {
    if (!active) return
    setSending(true)
    try {
      const r = await practiceApi.finishInterview(active.id)
      setActive(r.interview)
      if (r.pending_cards?.length) {
        notify(`已根据面试遗漏点生成 ${r.pending_cards.length} 张待确认知识卡片`)
      } else {
        notify('已生成面试复盘报告')
      }
      load()
      onReload()
    } catch (e: unknown) {
      notify(e instanceof Error ? e.message : '生成复盘失败', true)
    } finally {
      setSending(false)
    }
  }

  return (
    <Page>
      <PageHeader title="模拟面试" description="45 分钟算法面或经典系统设计面，结束后自动生成复盘报告与待确认知识卡片。" />

      <div className="grid grid-cols-1 gap-4 lg:grid-cols-12">
        <div className="space-y-4 lg:col-span-4">
          <Card title="发起模拟面试">
            <div className="space-y-3">
              <Segmented
                value={kind}
                onChange={setKind}
                options={[
                  { value: 'design', label: '系统设计面' },
                  { value: 'algo', label: '算法面 (45m)' },
                ]}
              />
              {kind === 'design' ? (
                <select value={topicInput} onChange={(e) => setTopicInput(e.target.value)} className="ui-select">
                  <option value="">随机抽取经典系统设计题（30 题）</option>
                  {topics.map((t) => (
                    <option key={t.id} value={t.title}>
                      [{t.category}] {t.title}
                    </option>
                  ))}
                </select>
              ) : (
                <input
                  value={topicInput}
                  onChange={(e) => setTopicInput(e.target.value)}
                  placeholder="题目 slug（留空自动推荐薄弱题）"
                  className="ui-input"
                />
              )}
              <button type="button" onClick={start} className="ui-btn ui-btn-primary w-full">
                开始模拟面试
              </button>
            </div>
          </Card>

          <Card title="历史面试" flush>
            {list.length === 0 ? (
              <div className="p-6 text-center text-[13px] text-muted">暂无历史面试记录</div>
            ) : (
              <div className="divide-y divide-hairline-soft">
                {list.map((iv) => {
                  const on = active?.id === iv.id
                  return (
                    <button
                      key={iv.id}
                      type="button"
                      onClick={() => practiceApi.getInterview(iv.id).then(setActive)}
                      className={`block w-full px-4 py-3 text-left transition-colors ${on ? 'bg-primary-soft/55' : 'hover:bg-surface'}`}
                    >
                      <div className={`truncate text-[13px] font-medium ${on ? 'text-primary-ink' : 'text-ink'}`}>{iv.topic}</div>
                      <div className="mt-1 flex items-center justify-between text-[12px] text-muted">
                        <span>{iv.kind === 'design' ? '系统设计' : '算法面'}</span>
                        <Pill tone={iv.status === 'finished' ? 'ok' : 'info'}>{iv.status === 'finished' ? '已复盘' : '进行中'}</Pill>
                      </div>
                    </button>
                  )
                })}
              </div>
            )}
          </Card>
        </div>

        <div className="lg:col-span-8">
          {active ? (
            <Card
              title={active.topic}
              description={active.kind === 'design' ? `当前阶段：${active.stage}` : '算法模拟面试'}
              actions={
                <>
                  {enabled('notes') && (
                    <button
                      type="button"
                      onClick={async () => {
                        const r = await practiceApi.saveInterviewNote(active.id)
                        notify('已存为笔记', { link: { module: 'notes', tab: r.note_id }, actionLabel: '打开笔记' })
                      }}
                      className="ui-btn ui-btn-sm"
                    >
                      <FileText className="h-3.5 w-3.5" /> 存为笔记
                    </button>
                  )}
                  {active.status !== 'finished' && (
                    <button type="button" disabled={sending} onClick={finish} className="ui-btn ui-btn-primary ui-btn-sm">
                      {sending && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
                      结束并出复盘报告
                    </button>
                  )}
                </>
              }
            >
              <div className="space-y-4">
                {active.kind === 'design' && stages.length > 0 && active.status !== 'finished' && (
                  <div className="flex flex-wrap gap-1.5">
                    {stages.map((st) => (
                      <button
                        key={st}
                        type="button"
                        onClick={() => setActive({ ...active, stage: st })}
                        className={`rounded-md border px-2.5 py-1 text-[12px] transition-colors ${
                          active.stage === st
                            ? 'border-primary/40 bg-primary-soft font-medium text-primary-ink'
                            : 'border-hairline bg-surface text-muted hover:text-ink'
                        }`}
                      >
                        {st}
                      </button>
                    ))}
                  </div>
                )}

                <div className="max-h-[400px] space-y-3 overflow-y-auto pr-1">
                  {(active.messages || []).map((m) => (
                    <div
                      key={m.id}
                      className={`rounded-xl border p-3.5 text-[13px] leading-relaxed whitespace-pre-wrap ${
                        m.role === 'user'
                          ? 'ml-8 border-primary/25 bg-primary-soft/50 text-ink'
                          : 'mr-8 border-hairline-soft bg-surface text-body'
                      }`}
                    >
                      <div className="mb-1 text-[11px] font-medium text-muted">{m.role === 'user' ? '我' : 'AI 面试官'}</div>
                      <div>{m.content}</div>
                    </div>
                  ))}
                </div>

                {active.report && (
                  <div className="space-y-1.5 rounded-xl border border-tone-ok-line bg-tone-ok-soft/40 p-4">
                    <div className="text-[13px] font-semibold text-tone-ok">面试复盘报告</div>
                    <div className="whitespace-pre-wrap text-[13px] leading-relaxed text-ink">{active.report}</div>
                  </div>
                )}

                {active.status !== 'finished' && (
                  <div className="space-y-2.5 border-t border-hairline-soft pt-3">
                    {active.kind === 'algo' && <CodeEditor value={codeInput} onChange={setCodeInput} minHeight={140} />}
                    <div className="flex gap-2">
                      <textarea
                        rows={2}
                        value={msgInput}
                        onChange={(e) => setMsgInput(e.target.value)}
                        placeholder={active.kind === 'design' ? '阐述你的架构设计、权衡，或贴 Mermaid 图…' : '回复面试官的追问…'}
                        className="ui-textarea flex-1"
                      />
                      <button type="button" disabled={sending} onClick={() => void sendMsg(active.stage)} aria-label="发送回复" className="ui-btn ui-btn-primary self-end">
                        {sending ? <Loader2 className="h-4 w-4 animate-spin" /> : <Send className="h-4 w-4" />}
                      </button>
                    </div>
                  </div>
                )}
              </div>
            </Card>
          ) : (
            <EmptyState icon={MessageSquare} title="尚未选择面试" description="选择左侧的历史面试记录，或直接发起一场新的系统设计 / 算法模拟面试。" />
          )}
        </div>
      </div>
    </Page>
  )
}

// ---------------------------------------------------------------- Stats

function StatsView({ rev }: { rev: number }) {
  const [st, setSt] = useState<PracticeStats | null>(null)
  useEffect(() => {
    practiceApi.stats().then(setSt).catch(() => {})
  }, [rev])

  return (
    <Page>
      <PageHeader title="学习统计" description="题型掌握度、牌组遗忘率与最容易遗忘的知识卡片排行。" />

      {!st ? (
        <div className="space-y-4">
          <StatGrid cols={4}>
            {Array.from({ length: 4 }, (_, i) => (
              <div key={i} className="ui-skeleton h-28 rounded-xl" />
            ))}
          </StatGrid>
          <div className="ui-skeleton h-64 rounded-xl" />
        </div>
      ) : (
        <>
          <StatGrid cols={4}>
            <StatTile
              label="已解决题目"
              value={st.solved_problems}
              icon={BookOpen}
              hint={`简 ${st.difficulty.Easy || 0} · 中 ${st.difficulty.Medium || 0} · 难 ${st.difficulty.Hard || 0}`}
            />
            <StatTile label="做题 / 复习记录" value={`${st.total_attempts} / ${st.total_card_revs}`} icon={BarChart3} />
            <StatTile label="知识卡片总数" value={st.total_cards} icon={Layers} />
            <StatTile label="连续打卡" value={st.streak} unit="天" tone={st.streak > 0 ? 'ok' : 'neutral'} icon={Flame} />
          </StatGrid>

          <div className="grid grid-cols-1 gap-4 md:grid-cols-2">
            <Card title="题型掌握度" description="综合覆盖率与近期独立通过率计算">
              {(st.tag_mastery || []).length === 0 ? (
                <div className="py-6 text-center text-[13px] text-muted">暂无做题统计</div>
              ) : (
                <div className="space-y-3">
                  {(st.tag_mastery || []).slice(0, 12).map((tm) => {
                    const pct = Math.min(100, Math.round(tm.score * 100))
                    return (
                      <div key={tm.tag} className="space-y-1.5 text-[13px]">
                        <div className="flex items-center justify-between gap-2">
                          <span className="font-medium text-ink">{tm.tag}</span>
                          <span className="font-mono text-[12px] tabular-nums text-muted">
                            {tm.solved}/{tm.total} · {pct}%
                          </span>
                        </div>
                        <MeterBar value={pct} />
                      </div>
                    )
                  })}
                </div>
              )}
            </Card>

            <div className="space-y-4">
              <Card title="牌组遗忘率" flush>
                {(st.deck_stats || []).length === 0 ? (
                  <div className="p-6 text-center text-[13px] text-muted">暂无牌组统计</div>
                ) : (
                  <div className="divide-y divide-hairline-soft">
                    {st.deck_stats.map((ds) => (
                      <div key={ds.deck_id} className="flex items-center justify-between gap-2 px-5 py-3 text-[13px]">
                        <span className="font-medium text-ink">
                          {ds.name} <span className="font-mono text-[12px] text-muted">({ds.card_count} 卡)</span>
                        </span>
                        <span className="font-mono text-[12px] tabular-nums text-muted">
                          复习 {ds.reviews} · 遗忘率 {ds.lapse_rate}%
                        </span>
                      </div>
                    ))}
                  </div>
                )}
              </Card>

              <Card title="最常忘的 10 张卡片" flush>
                {(st.hardest_cards || []).length === 0 ? (
                  <div className="p-6 text-center text-[13px] text-muted">暂无遗忘记录</div>
                ) : (
                  <div className="divide-y divide-hairline-soft">
                    {st.hardest_cards.map((hc) => (
                      <div key={hc.card_id} className="flex items-center justify-between gap-3 px-5 py-3 text-[13px]">
                        <span className="truncate text-ink">{hc.front}</span>
                        <Pill tone="error">
                          忘 {hc.lapses}/{hc.reviews}
                        </Pill>
                      </div>
                    ))}
                  </div>
                )}
              </Card>
            </div>
          </div>
        </>
      )}
    </Page>
  )
}

// ---------------------------------------------------------------- Settings

function SettingsView({ rev, onReload }: { rev: number; onReload: () => void }) {
  const { notify } = useShell()
  const [cfg, setCfg] = useState<PracticeSettings | null>(null)
  const [goPath, setGoPath] = useState('')
  const [resolvedGo, setResolvedGo] = useState('')
  const [goErr, setGoErr] = useState('')
  const [saving, setSaving] = useState(false)

  useEffect(() => {
    practiceApi
      .getSettings()
      .then((r) => {
        setCfg(r.settings)
        setGoPath(r.local?.go_binary_path || '')
        setResolvedGo(r.resolved_go || '')
        setGoErr(r.go_status_err || '')
      })
      .catch(() => {})
  }, [rev])

  const save = async () => {
    if (!cfg) return
    setSaving(true)
    try {
      await practiceApi.saveSettings({ settings: cfg, local: { go_binary_path: goPath } })
      notify('已保存学习设置')
      onReload()
    } catch (e: unknown) {
      notify(e instanceof Error ? e.message : '保存失败', true)
    } finally {
      setSaving(false)
    }
  }

  return (
    <Page>
      <PageHeader
        title="学习设置"
        description="配置每日题目与卡片配额，以及本机 Go 运行环境路径。"
        actions={
          <button type="button" disabled={!cfg || saving} onClick={save} className="ui-btn ui-btn-primary">
            {saving && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
            保存设置
          </button>
        }
      />

      {!cfg ? (
        <div className="max-w-2xl space-y-4">
          <div className="ui-skeleton h-56 rounded-xl" />
          <div className="ui-skeleton h-32 rounded-xl" />
        </div>
      ) : (
        <div className="max-w-2xl space-y-4">
          <AIStatusCard />
          <Card title="学习偏好" description="以下偏好随学习模块自动多端同步">
            <div className="grid grid-cols-1 gap-4 sm:grid-cols-2">
              <Field label="每日推荐题数">
                <input
                  type="number"
                  min={1}
                  max={5}
                  value={cfg.daily_count}
                  onChange={(e) => setCfg({ ...cfg, daily_count: Number(e.target.value) })}
                  className="ui-input"
                />
              </Field>
              <Field label="难度偏好">
                <select value={cfg.difficulty_pref} onChange={(e) => setCfg({ ...cfg, difficulty_pref: e.target.value })} className="ui-select">
                  <option value="balanced">均衡</option>
                  <option value="easy">偏简单</option>
                  <option value="medium">偏中等</option>
                  <option value="hard">偏困难</option>
                </select>
              </Field>
              <Field label="每日新卡上限">
                <input
                  type="number"
                  min={1}
                  max={100}
                  value={cfg.daily_new_cards}
                  onChange={(e) => setCfg({ ...cfg, daily_new_cards: Number(e.target.value) })}
                  className="ui-input"
                />
              </Field>
              <Field label="每日复习卡上限">
                <input
                  type="number"
                  min={5}
                  max={500}
                  value={cfg.daily_max_reviews}
                  onChange={(e) => setCfg({ ...cfg, daily_max_reviews: Number(e.target.value) })}
                  className="ui-input"
                />
              </Field>
            </div>
            <div className="mt-4 divide-y divide-hairline-soft border-t border-hairline-soft">
              <SettingRow title="今日推荐包含到期复习题" description="优先将到期未复习的题目排进每日计划">
                <Switch
                  label="今日推荐包含到期复习题"
                  checked={cfg.include_review}
                  onChange={(v) => setCfg({ ...cfg, include_review: v })}
                />
              </SettingRow>
              <SettingRow title="在日程中显示「今日学习」全天条目" description="便于在日历与今日议程中一并追踪">
                <Switch
                  label="在日程中显示今日学习"
                  checked={cfg.show_in_calendar}
                  onChange={(v) => setCfg({ ...cfg, show_in_calendar: v })}
                />
              </SettingRow>
            </div>
          </Card>

          <Card title="本机 Go 工具链" description="仅在本机生效，不参与多端同步">
            <Field
              label="go 可执行文件路径"
              hint={resolvedGo ? `当前生效：${resolvedGo}` : goErr || '未检测到 Go，留空将自动从 PATH 查找'}
            >
              <input
                value={goPath}
                onChange={(e) => setGoPath(e.target.value)}
                placeholder="留空自动从 PATH 查找，或填绝对路径如 /usr/local/go/bin/go"
                className="ui-input font-mono"
              />
            </Field>
          </Card>
        </div>
      )}
    </Page>
  )
}

// ---------------------------------------------------------------- Workbench Widget

export function PracticeTodayWidget({ active = true }: { active?: boolean }) {
  const [plan, setPlan] = useState<TodayPlan | null>(null)
  const load = useCallback(() => {
    if (!active) return
    practiceApi.today().then(setPlan).catch(() => {})
  }, [active])
  useEffect(load, [load])
  useLiveEvent((ev) => {
    if (ev.type === 'practice.changed' || ev.type === 'reset') load()
  })

  return (
    <Widget
      title="今日学习"
      icon={Flame}
      iconTone="text-primary bg-primary-soft border-primary/20"
      href="#practice/today"
      linkLabel="进入学习"
      meta={
        plan && (
          <span className="font-mono text-[11px] font-normal tabular-nums text-muted">
            {plan.daily_done}/{plan.items.length} · 连续 {plan.streak} 天
          </span>
        )
      }
    >
      <div className="flex flex-1 flex-col gap-3 p-4">
        <div className="grid grid-cols-2 gap-2.5">
          <a
            href="#practice/review"
            className="rounded-lg border border-hairline-soft bg-surface px-3 py-2 transition-colors hover:border-hairline-strong"
          >
            <div className="text-[11px] text-muted">待复习题目</div>
            <div className={`mt-0.5 font-mono text-[16px] font-semibold tabular-nums ${(plan?.due_problems ?? 0) > 0 ? 'text-tone-warn' : 'text-ink'}`}>
              {plan?.due_problems ?? 0}
            </div>
          </a>
          <a
            href="#practice/review"
            className="rounded-lg border border-hairline-soft bg-surface px-3 py-2 transition-colors hover:border-hairline-strong"
          >
            <div className="text-[11px] text-muted">待复习卡片</div>
            <div className={`mt-0.5 font-mono text-[16px] font-semibold tabular-nums ${(plan?.due_cards ?? 0) > 0 ? 'text-primary' : 'text-ink'}`}>
              {plan?.due_cards ?? 0}
            </div>
          </a>
        </div>

        {!plan ? (
          <div className="space-y-1.5">
            <div className="ui-skeleton h-7" />
            <div className="ui-skeleton h-7" />
          </div>
        ) : plan.items.length === 0 ? (
          <div className="py-4 text-center text-[12px] text-muted">今日暂无推荐题目</div>
        ) : (
          <div className="divide-y divide-hairline-soft">
            {plan.items.map((it) => {
              const dm = DIFF_META[it.difficulty]
              return (
                <a
                  key={it.slug}
                  href="#practice/today"
                  className="ui-row-hover flex items-center justify-between gap-2 rounded-md px-1.5 py-2 text-[13px]"
                >
                  <span className="truncate text-ink">{it.title_cn || it.title}</span>
                  {it.done_today ? (
                    <Pill tone="ok">已完成</Pill>
                  ) : dm ? (
                    <Tag>{dm.label}</Tag>
                  ) : (
                    <Tag>{it.difficulty}</Tag>
                  )}
                </a>
              )
            })}
          </div>
        )}
      </div>
    </Widget>
  )
}
