import { useCallback, useEffect, useRef, useState } from 'react'
import { BookOpen, CheckCircle2, Flame, Info, Layers, ListChecks, Loader2, Pencil, Plus, RefreshCw, RotateCcw, Trash2 } from 'lucide-react'
import { useShell } from './runtime'
import { useFeatures } from './runtime'
import { Dialog, Field } from './runtime'
import { Card, EmptyState, MeterBar, Notice, Page, PageHeader, Pill, SearchField, Segmented, StatGrid, StatTile, Tag, Toolbar } from './runtime'
import { practiceApi, type CatalogSyncStatus, type PracticeList, type PracticeProblem, type ProblemStatus, type TodayPlan } from './api'
import { REASON_LABEL, DIFF_META, GRADE_LABEL, errText, parseSlugs } from './shared'
import { type Tab } from './PracticeModule'
import { ContinueReading } from './ContinueReading'

/** TodayView 接收刷新序号和题目、仓库、页签导航回调，返回今日面板。加载失败时仍保留目标和复习入口。 */
export function TodayView({
  rev,
  onOpen,
  onOpenRepo,
  onGoTab,
}: {
  rev: number
  onOpen: (slug: string, mode: 'daily' | 'review') => void
  onOpenRepo: (id: string, at?: { file: string; line?: number }) => void
  onGoTab: (t: Tab) => void
}) {
  const { enabled } = useFeatures()
  const [plan, setPlan] = useState<TodayPlan | null>(null)
  useEffect(() => {
    practiceApi.today().then(setPlan).catch(() => {})
  }, [rev])

  return (
    <Page>
      <PageHeader
        title="今日学习"
        description="今天的算法题、到期复习和正在读的源码，各设备看到的推荐一致。"
        actions={
          <div className="flex flex-wrap gap-2">
            <button type="button" onClick={() => onGoTab('goals')} className="ui-btn">学习目标</button>
            <button type="button" onClick={() => onGoTab('review')} className="ui-btn ui-btn-primary">
              <RotateCcw className="h-3.5 w-3.5" /> 进入复习队列
            </button>
          </div>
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
              hint="做题、复习或完成阅读步骤都算"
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

          <Card title={`今日推荐（${plan.date}）`} description="力扣每日一题、到期复习，其余按设置中的推荐来源选取" flush>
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

          {enabled('codelab') && <ContinueReading rev={rev} onOpen={onOpenRepo} />}
        </>
      )}
    </Page>
  )
}

// ---------------------------------------------------------------- Problems

const PAGE = 200

const STATUS_OPTIONS: { value: ProblemStatus; label: string }[] = [
  { value: '', label: '全部' },
  { value: 'new', label: '未做' },
  { value: 'wrong', label: '错题' },
  { value: 'due', label: '到期' },
  { value: 'mastered', label: '已掌握' },
]

export function ProblemsView({ rev, onOpen }: { rev: number; onOpen: (slug: string) => void }) {
  const { notify } = useShell()
  const [items, setItems] = useState<PracticeProblem[] | null>(null)
  const [q, setQ] = useState('')
  const [diff, setDiff] = useState<'' | 'Easy' | 'Medium' | 'Hard'>('')
  const [status, setStatus] = useState<ProblemStatus>('')
  const [tag, setTag] = useState('')
  const [tags, setTags] = useState<string[]>([])
  const seq = useRef(0)
  const [searching, setSearching] = useState(false)
  const [sync, setSync] = useState<CatalogSyncStatus | null>(null)
  const [shown, setShown] = useState(PAGE)
  const syncing = searching || Boolean(sync?.running)

  const load = useCallback(() => {
    const mine = ++seq.current // typing sends one request per key: only the newest answer counts
    practiceApi
      .listProblems({ q, difficulty: diff, status, tag })
      .then((r) => {
        if (mine !== seq.current) return
        setItems(r.items || [])
        setTags(r.tags || [])
      })
      .catch((e: unknown) => {
        if (mine !== seq.current) return
        setItems((cur) => cur || [])
        notify(errText(e, '题库加载失败'), true)
      })
  }, [q, diff, status, tag, notify])
  useEffect(() => setShown(PAGE), [q, diff, status, tag])
  const filtered = Boolean(q || diff || status || tag)

  // The catalog downloads in the background: pick up a running download and follow it.
  useEffect(() => {
    practiceApi.catalogSyncStatus().then(setSync).catch(() => {})
  }, [])
  useEffect(() => {
    if (!sync?.running) return
    const t = window.setTimeout(() => {
      practiceApi
        .catalogSyncStatus()
        .then((s) => {
          setSync(s)
          if (s.running) return
          if (s.error) notify(s.error, true)
          else notify(`已从力扣拉取 ${s.done} 道题目`)
          load()
        })
        .catch(() => setSync({ ...sync }))
    }, 1000)
    return () => window.clearTimeout(t)
  }, [sync, notify, load])

  useEffect(load, [load, rev])

  const syncLC = async () => {
    try {
      if (!q.trim()) {
        setSync(await practiceApi.startCatalogSync())
        return
      }
      setSearching(true)
      const r = await practiceApi.searchCatalog(q.trim())
      notify(`已从力扣拉取 ${r.synced} 道匹配的题目`)
      load()
    } catch (e: unknown) {
      notify(e instanceof Error ? e.message : '拉取失败', true)
    } finally {
      setSearching(false)
    }
  }

  return (
    <Page>
      <PageHeader
        title="题库"
        description="按题号、中文标题或 slug 检索本地题库，可从力扣拉取全部题目；输入关键词后只拉取匹配的题目。"
        actions={
          <button type="button" disabled={syncing} onClick={syncLC} className="ui-btn">
            <RefreshCw className={`h-3.5 w-3.5 ${syncing ? 'animate-spin' : ''}`} />
            {sync?.running ? `拉取中 ${sync.done}/${sync.total || '…'}` : searching ? '拉取中…' : q.trim() ? '从力扣拉取匹配题目' : '从力扣拉取全部'}
          </button>
        }
      />

      <Toolbar
        end={
          <>
            <Segmented value={status} onChange={setStatus} options={STATUS_OPTIONS} />
            <select aria-label="按标签筛选" value={tag} onChange={(e) => setTag(e.target.value)} className="ui-select h-9 w-auto max-w-[10rem]">
              <option value="">全部标签</option>
              {tags.map((t) => (
                <option key={t} value={t}>
                  {t}
                </option>
              ))}
            </select>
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
          </>
        }
      >
        <SearchField value={q} onChange={setQ} placeholder="搜索题号 / 中文名 / slug…" className="w-full sm:w-80" />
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
          title={filtered ? '没有匹配的题目' : '题库是空的'}
          description={status === 'wrong' && !q && !diff && !tag ? '自评为「没做出」的题会收在这里，标记为已掌握后移出。' : filtered ? '换个关键词或筛选条件再试。' : '从力扣拉取题目列表，之后可以按难度和题单练习。'}
          action={
            filtered ? (
              <button
                type="button"
                onClick={() => {
                  setQ('')
                  setDiff('')
                  setStatus('')
                  setTag('')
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
                {items.slice(0, shown).map((p) => {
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
                          <Tag>{GRADE_LABEL[p.schedule.last_grade] || p.schedule.last_grade}</Tag>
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
          {items.length > shown && (
            <button type="button" onClick={() => setShown((n) => n + PAGE)} className="ui-btn ui-btn-ghost m-3">
              继续显示（已显示 {shown} / {items.length}）
            </button>
          )}
        </Card>
      )}
    </Page>
  )
}

// ---------------------------------------------------------------- Lists

export function ListsView({ rev, onOpen }: { rev: number; onOpen: (slug: string) => void }) {
  const { notify, confirm } = useShell()
  const [lists, setLists] = useState<PracticeList[] | null>(null)
  const [selectedId, setSelectedId] = useState<string>('')
  const [editing, setEditing] = useState<{ id?: string } | null>(null) // without an ID: a new list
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
      .catch((e: unknown) => {
        setLists((cur) => cur || [])
        notify(errText(e, '题单加载失败'), true)
      })
  }, [selectedId, notify])
  useEffect(load, [load, rev])

  const current = (lists || []).find((l) => l.id === selectedId) || (lists || [])[0]

  const openEditor = (l?: PracticeList) => {
    setNewName(l?.name || '')
    setNewSlugs((l?.slugs || []).join('\n'))
    setEditing({ id: l?.id })
  }

  const saveList = async () => {
    if (!newName.trim() || !editing) return
    setSaving(true)
    try {
      const body = { name: newName.trim(), slugs: parseSlugs(newSlugs) }
      const saved = editing.id ? await practiceApi.updateList(editing.id, body) : await practiceApi.createList(body)
      setEditing(null)
      setSelectedId(saved.id)
      notify(`${editing.id ? '已保存' : '已创建'}题单「${saved.name}」（${body.slugs.length} 题）`)
      load()
    } catch (e: unknown) {
      notify(errText(e, '保存失败'), true)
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
          <button type="button" onClick={() => openEditor()} className="ui-btn ui-btn-primary">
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
                        <MeterBar value={pct} progress />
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
                    <>
                      <button type="button" onClick={() => openEditor(current)} className="ui-btn ui-btn-sm">
                        <Pencil className="h-3.5 w-3.5" /> 编辑
                      </button>
                      <button
                        type="button"
                        onClick={() =>
                          confirm({
                            title: `删除题单「${current.name}」？`,
                            description: '删除题单不会删除题目本身及历史做题记录。',
                            confirmLabel: '删除题单',
                            danger: true,
                            onConfirm: async () => {
                              try {
                                await practiceApi.deleteList(current.id)
                                setSelectedId('')
                                notify('已删除题单')
                                load()
                              } catch (e: unknown) {
                                notify(errText(e, '删除失败'), true)
                              }
                            },
                          })
                        }
                        className="ui-btn ui-btn-sm text-tone-error"
                      >
                        <Trash2 className="h-3.5 w-3.5" /> 删除
                      </button>
                    </>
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
                            <td className="text-muted">{e.last_grade ? <Tag>{GRADE_LABEL[e.last_grade] || e.last_grade}</Tag> : '—'}</td>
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
        open={Boolean(editing)}
        title={editing?.id ? '编辑题单' : '新建自建题单'}
        description="题单配置会随学习模块自动多端同步。"
        onClose={() => setEditing(null)}
        footer={
          <>
            <button type="button" onClick={() => setEditing(null)} className="ui-btn">
              取消
            </button>
            <button type="button" disabled={saving || !newName.trim()} onClick={saveList} className="ui-btn ui-btn-primary">
              {saving && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
              {editing?.id ? '保存' : '创建题单'}
            </button>
          </>
        }
      >
        <Field label="题单名称">
          <input value={newName} onChange={(e) => setNewName(e.target.value)} placeholder="例如：面试高频 30 题" className="ui-input" autoFocus />
        </Field>
        <Field label={`题目（${parseSlugs(newSlugs).length} 题）`} hint="填题目 slug 或力扣题目链接，用逗号、空格或换行分隔；顺序就是练习顺序。">
          <textarea value={newSlugs} onChange={(e) => setNewSlugs(e.target.value)} rows={8} placeholder={'two-sum\nhttps://leetcode.cn/problems/lru-cache/'} className="ui-textarea font-mono text-[13px]" />
        </Field>
      </Dialog>
    </Page>
  )
}
