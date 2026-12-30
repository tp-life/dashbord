// 卡片管理与复习队列。复习筛选随学习导航保存，翻面状态仅留在页面，已确认的重练可跨端接续。
import { DoubtButton, DoubtList, doubtReasons } from './ReviewDoubts'
import { RatingHistory } from './RatingHistory'
import { ClozeEdit } from './ClozeEdit'
import { CardExchange, type CardTransfer, type CardFile } from './CardExchange'
import { CardCitations } from './CardCitations'
import { useReviewRollover } from './useReviewRollover'
import { useReviewOutbox, type RatingOperation } from './reviewOutbox'
import { Widget } from './runtime'
import { ReviewBreakCard } from './ReviewBreakCard'
import type { OpenDoubt, BreakProgress, ClozePreview, ScheduleState } from './api'
import { ReviewCalendar, ReviewRisk } from './ReviewCalendar'
import { useReviewSwipe } from './reviewSwipe'
import { acceptsStudyKey } from './studyKeys'
import type { ReviewFilter } from './PracticeModule'
import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { BookOpen, Check, CheckCircle2, Download, ExternalLink, Layers, Pause, Play, Plus, Trash2, Undo2, Upload } from 'lucide-react'
import { Markdown } from './runtime'
import { useShell } from './runtime'
import { Dialog, Field } from './runtime'
import { Card, EmptyState, Page, PageHeader, Pill, RowMenu, SearchField, Segmented, Tag, Toolbar, type Tone } from './runtime'
import { practiceApi, type CardUnit, type RelearnUnit, type PracticeCard, type PracticeDeck } from './api'
import { CARD_KIND_LABEL, CARD_SOURCE_LABEL, CARD_STATUS_META, errText, renderClozeFront } from './shared'

const PAGE = 100

/** sourceHash 接收知识卡，返回原有来源的宿主导航地址。缺失或无法识别时返回空串，不访问目标服务。 */
function sourceHash(c: PracticeCard): string {
  if (c.source_kind === 'interview') return '#practice/interview'
  if (!c.source_id) return ''
  const id = encodeURIComponent(c.source_id)
  if (c.source_kind === 'note') return `#notes/${id}`
  if (c.source_kind === 'rss' || c.source_kind === 'video') return `#rss/all/${id}`
  if (c.source_kind === 'collect') return `#collect/item/${id}`
  if (c.source_kind === 'codelab') return `#practice/repo:${c.source_id}`
  if (c.source_kind === 'book') return `#books/${id}`
  return ''
}

/** CardSource 接收知识卡，返回既有来源标记和可选外链，未标注类别时不显示。导航失败由目标页处理。 */
function CardSource({ card }: { card: PracticeCard }) {
  const label = CARD_SOURCE_LABEL[card.source_kind]
  if (!label) return null
  const hash = sourceHash(card)
  const url = /^https?:/i.test(card.source_url || '') ? card.source_url : ''
  return (
    <span className="inline-flex items-center gap-1.5 text-[12px] text-muted">
      来源：
      {hash ? (
        <a href={hash} className="text-primary hover:underline">
          {label}
        </a>
      ) : (
        label
      )}
      {url && (
        <a href={url} target="_blank" rel="noreferrer" aria-label="打开原文" title={url} className="hover:text-ink">
          <ExternalLink className="h-3 w-3" />
        </a>
      )}
    </span>
  )
}

/** OriginCard 接收历史卡号、刷新号和当前筛选的卡片快照，返回只读回忆入口。不会因查看而安排新复习、写入评分或展示面试内容。 */
function OriginCard({ cardID, cards, rev }: { rev: number; cardID: string; cards: PracticeCard[] | null }) {
  const [shown, reveal] = useState(false)
  const card = cards?.find(item => item.id === cardID && item.source_kind !== 'interview')
  // 回看入口不复用队列的当前挖空编号。首次展示遮住全部挖空，揭晓时再还原内容，不能提前展示答案。
  const front = card?.front.replace(/\{\{c\d+::([\s\S]*?)(?:\}\}(?!\})|$)/g, (_, value: string) => shown ? value.split('::')[0] : '［…］')
  return <Card title="关联的知识卡片" description="仅核对原卡，不改变复习计划。" actions={<><a className="ui-btn ui-btn-sm" href="#practice/review:cards">返回复习</a><a className="ui-btn ui-btn-sm" href="#practice/goals">返回目标</a></>}>
    {card ? <div className="space-y-3 break-words text-sm">
      <p className="whitespace-pre-wrap">{front}</p>
      <button className="ui-btn" aria-expanded={shown} onClick={() => reveal(!shown)}>{shown ? '收起背面' : '查看背面'}</button>
      {shown && <><p className="whitespace-pre-wrap">{card.back}</p><CardCitations card={card.id} rev={rev} readOnly /></>}
    </div> : <p className="text-sm text-muted">{cards ? '卡片不可用或尚未同步。' : '正在核对卡片…'}</p>}
  </Card>
}

/** CardsView 接收快速制卡标志、历史评分对应的可选卡号、刷新序号、刷新回调与可选问答草案，返回卡片管理页面。仅初始化时带入导师内容，关闭弹窗丢弃，保存失败保留编辑。 */
export function CardsView({ quickCard, cardID, rev, onReload, initialDraft }: { quickCard?: boolean; cardID?: string; rev: number; onReload: () => void; initialDraft?: Pick<PracticeCard, 'front' | 'back'> }) {
  const { notify, confirm } = useShell()
  const [decks, setDecks] = useState<PracticeDeck[]>([])
  const [cards, setCards] = useState<PracticeCard[] | null>(null)
  const [deckId, setDeckId] = useState<string>('')
  const [status, setStatus] = useState<string>('')
  const [newDeckName, setNewDeckName] = useState('')
  const [editing, setEditing] = useState<Partial<PracticeCard> | null>(initialDraft
    ? { front: initialDraft.front, back: initialDraft.back, deck_id: 'default', kind: 'qa', tags: ['导师问答'], status: 'active' } : null)
  // 打开编辑器时冻结原卡。后台刷新只更新目录，不能悄悄改变待提交草案的基线。
  const [original, setOriginal] = useState<PracticeCard>()
  const [comparison, setComparison] = useState<{ draft: Partial<PracticeCard>; plan: ClozePreview }>()
  const [saving, setSaving] = useState(false)
  // 每个输入操作都会替换编辑对象，哪怕只改标签，也需重新核对原预览绑定的草案。
  const preview = comparison && comparison.draft === editing ? comparison.plan : undefined
  // 在卡片页内再次发起命令时，不能通过卸载页面来开启新编辑器，否则会丢失未保存的输入。
  useEffect(() => {
    if (quickCard) setEditing(current => current ?? { deck_id: deckId || 'default', kind: 'qa', front: '', back: '', tags: [], status: 'active' })
  }, [quickCard, deckId])
  const [transfer, setTransfer] = useState<CardTransfer>()
  // 只在本页筛选衍生记录，不保存为账号偏好。清理沿用现有逐卡删除与同步墓碑。
  const [interviewsOnly, filterInterviews] = useState(false)
  const [scope, setScope] = useState<Set<string>>()
  const [q, setQ] = useState('')
  const [shown, setShown] = useState(PAGE)
  const [selected, setSelected] = useState<Set<string>>(new Set())
  const [busy, setBusy] = useState(false)
  const seq = useRef(0)

  /** load 无参数，异步刷新牌组与卡片，无返回值。只接收最后一次请求，筛选切换期间禁止沿用旧列表导出。 */
  const load = useCallback(() => {
    const mine = ++seq.current
    practiceApi
      .listDecks()
      .then((r) => mine === seq.current && setDecks(r.items || []))
      .catch(() => {})
    practiceApi
      .listCards({ deck_id: deckId || undefined, status: status || undefined })
      .then((r) => mine === seq.current && setCards(r.items || []))
      .catch((e: unknown) => {
        if (mine !== seq.current) return
        setCards((cur) => cur || [])
        notify(errText(e, '卡片加载失败'), true)
      })
  }, [deckId, status, notify])

  useEffect(() => { setCards(null) }, [deckId, status])
  useEffect(load, [load, rev])
  useEffect(() => {
    setShown(PAGE)
    setSelected(new Set())
  }, [deckId, status, q, scope, interviewsOnly])

  const found = useMemo(() => {
    const words = q.toLowerCase().split(/\s+/).filter(Boolean)

    return (cards || []).filter((c) => {
      if (interviewsOnly && c.source_kind !== 'interview') return false
      if (scope && !scope.has(c.id)) return false
      if (!words.length) return true
      const text = [c.front, c.back, ...(c.tags || [])].join('\n').toLowerCase()
      return words.every((w) => text.includes(w))
    })
  }, [cards, q, scope, interviewsOnly])
  // 异步刷新可能移除已勾选的卡片，所有批量操作都先与当前列表取交集。
  const picked = found.filter((c) => selected.has(c.id)).map((c) => c.id)

  /** act 接收写操作、成功提示与可选错误提示，返回异步成功标志。失败通知用户，最终刷新服务端状态。 */
  const act = async (run: () => Promise<unknown>, done: string, failed = '操作失败') => {
    setBusy(true)
    try {
      await run()
      if (done) notify(done)
      return true
    } catch (e: unknown) {
      notify(errText(e, failed), true)
      return false
    } finally {
      setBusy(false)
      load()
      onReload()
    }
  }
  /** batch 接收批量操作与动作名称，返回提交任务。只在成功时清除选择，异常交由 act 处理。 */
  const batch = async (op: Parameters<typeof practiceApi.batchCards>[1], verb: string) => {
    if (await act(() => practiceApi.batchCards(picked, op), `已${verb} ${picked.length} 张卡片`)) setSelected(new Set())
  }
  /** exportAs 接收导出格式，冻结本次选中或筛选范围，无返回值。禁止把空选择回退到整个牌组。 */
  const exportAs = (format: CardFile) => {
    const ids = found.filter(c => (!selected.size || selected.has(c.id)) && c.source_kind !== 'interview' && c.status !== 'withdrawn').map(c => c.id)
    if (!ids.length || ids.length > 500) return notify('请选择 1 至 500 张普通卡片，面试卡和已收回卡不参与导出', true)
    setTransfer({mode:'export',format,ids})
  }

  /** locate 接收批次普通卡编号，切换到本批视图。缺失或已删除的卡片自动忽略，无返回值和额外写入。 */
  function locate(ids: string[]) {
    setTransfer(undefined); filterInterviews(false); setScope(new Set(ids)); setQ(''); setDeckId(''); setStatus('')
  }

  /** closeEditor 无参数、无返回值。请求进行中防止误关，结束后同时清理原卡和核对内容，无异常。 */
  function closeEditor() {
    if (saving) return
    setOriginal(undefined)
    setComparison(undefined)
    setEditing(null)
  }

  /** saveCard 接收保存动作，返回异步任务。首次保存遇到编号变化时等待确认，发生冲突则保留输入并撤销过期确认。 */
  const saveCard = async (action: 'check' | 'preserve' | 'split') => {
    if (saving || !editing?.front?.trim() || (action !== 'check' && !preview)) return
    setSaving(true)
    try {
      if (editing.id) {
        if (original && original.id === editing.id && original.status !== 'withdrawn' && (original.kind === 'cloze' || editing.kind === 'cloze')) {
          const result = await practiceApi.editCloze(original, editing, action, preview?.confirm)
          if (result.preview) {
            setComparison({ draft: editing, plan: result.preview })
            return
          }
          if (!result.card) throw new Error('没有收到卡片保存结果')
          if (action === 'split') locate([original.id, result.card.id])
        } else {
          await practiceApi.updateCard(editing.id, editing)
        }
        notify(action === 'split' ? '已另存新卡，原卡与评分已保留' : '已更新知识卡片')
      } else {
        await practiceApi.createCard({ ...editing, deck_id: editing.deck_id || deckId || 'default', status: editing.status || 'active' })
        notify('已创建知识卡片')
      }
      closeEditor()
      load()
      onReload()
    } catch (e: unknown) {
      setComparison(undefined)
      notify(errText(e, '保存失败'), true)
    } finally {
      setSaving(false)
    }
  }

  // 原卡回看时不渲染下方管理列表，避免列表里的完整卡背和挖空答案提前揭晓。
  if (cardID) return <Page><OriginCard cardID={cardID} cards={cards} rev={rev} /></Page>
  return (
    <Page>
      <PageHeader
        title="知识卡片"
        description="管理牌组与闪卡，支持问答、填空（{{c1::...}}）与概念卡片，可在学习设置中调整复习策略。"
        actions={
          <>
            <button type="button" onClick={() => setTransfer({ mode:'import', format:'tsv' })} className="ui-btn">
              <Upload className="h-3.5 w-3.5" /> 导入
            </button>
            <button type="button" className="ui-btn" onClick={() => setTransfer({ mode:'history', format:'tsv' })}>导入记录</button>
            <RowMenu
              label={selected.size ? '导出所选卡片' : '导出筛选结果'}
              icon={Download}
              items={[
                { label: '导出 Anki 卡包', onClick: () => exportAs('apkg') },
                { label: '导出 Markdown', onClick: () => exportAs('markdown') },
                { label: '导出 Anki（TSV）', onClick: () => exportAs('tsv') },
              ]}
            />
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
                        disabled={busy}
                        onClick={() => void act(() => practiceApi.updateDeck(d.id, { ...d, suspended: !d.suspended }), '')}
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
                                if ((await act(() => practiceApi.deleteDeck(d.id), '已删除牌组')) && deckId === d.id) setDeckId('')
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
                  if (await act(() => practiceApi.createDeck({ name: newDeckName.trim() }), '')) setNewDeckName('')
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
                { value: 'withdrawn', label: '已收回' },
              ]}
            />
            <label className="flex items-center gap-2 text-sm">
              <input type="checkbox" checked={interviewsOnly} onChange={e => filterInterviews(e.target.checked)} />
              仅面试衍生卡片
            </label>
            <SearchField value={q} onChange={setQ} placeholder="搜索正面、背面或标签…" className="w-full sm:w-64" />
          </Toolbar>

          {scope && <div className="flex flex-wrap items-center gap-2 text-sm">
            正在查看导入批次 · 当前 {found.length} 张
            <button className="ui-btn ui-btn-sm" onClick={() => setScope(undefined)}>退出批次筛选</button>
          </div>}
          {found.length > 0 && (
            <div className="flex min-h-8 flex-wrap items-center gap-2 text-[13px] text-muted">
              <label className="flex cursor-pointer items-center gap-2">
                <input
                  type="checkbox"
                  checked={picked.length === found.length}
                  ref={(el) => {
                    if (el) el.indeterminate = picked.length > 0 && picked.length < found.length
                  }}
                  onChange={(e) => setSelected(e.target.checked ? new Set(found.map((c) => c.id)) : new Set())}
                />
                {picked.length ? `已选 ${picked.length} 张` : `全选（${found.length} 张）`}
              </label>
              {picked.length > 0 && (
                <>
                  <select
                    aria-label="移动到牌组"
                    value=""
                    disabled={busy}
                    onChange={(e) => void batch({ action: 'move', deck_id: e.target.value }, '移动')}
                    className="ui-select h-8 w-auto"
                  >
                    <option value="" disabled>
                      移动到…
                    </option>
                    {decks.map((d) => (
                      <option key={d.id} value={d.id}>
                        {d.name}
                      </option>
                    ))}
                  </select>
                  <select
                    aria-label="修改状态"
                    value=""
                    disabled={busy}
                    onChange={(e) => void batch({ action: 'status', status: e.target.value as PracticeCard['status'] }, '更新')}
                    className="ui-select h-8 w-auto"
                  >
                    <option value="" disabled>
                      状态改为…
                    </option>
                    {(['active', 'suspended', 'mastered'] as const).map((s) => (
                      <option key={s} value={s}>
                        {CARD_STATUS_META[s].label}
                      </option>
                    ))}
                  </select>
                  <button
                    type="button"
                    disabled={busy}
                    onClick={() =>
                      confirm({
                        title: `删除选中的 ${picked.length} 张卡片？`,
                        description: found.some(c => selected.has(c.id) && c.source_kind === 'interview')
                          ? '将删除所选卡片和对应复习记录，保留面试原文。请另行核对其他设备及历史备份。'
                          : '卡片和它们的复习记录会一起删除，并同步到其他设备。',
                        confirmLabel: '删除',
                        danger: true,
                        onConfirm: () => batch({ action: 'delete' }, '删除'),
                      })
                    }
                    className="ui-btn ui-btn-sm text-tone-error"
                  >
                    <Trash2 className="h-3.5 w-3.5" /> 删除
                  </button>
                </>
              )}
            </div>
          )}

          {cards === null ? (
            <div className="space-y-2">
              {Array.from({ length: 4 }, (_, i) => (
                <div key={i} className="ui-skeleton h-24 rounded-xl" />
              ))}
            </div>
          ) : (q || scope) && found.length === 0 ? (
            <EmptyState icon={Layers} title="没有匹配的卡片" description="换个关键词，或切换左侧牌组和上方状态。" />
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
                {found.slice(0, shown).map((c) => {
                  const sm = CARD_STATUS_META[c.status] || { label: c.status, tone: 'neutral' as Tone }
                  return (
                    <div key={c.id} className="space-y-2 px-5 py-4">
                      <div className="flex flex-wrap items-center justify-between gap-2">
                        <div className="flex flex-wrap items-center gap-1.5">
                          <input
                            type="checkbox"
                            aria-label="选择卡片"
                            className="mr-1"
                            checked={selected.has(c.id)}
                            onChange={(e) => {
                              const next = new Set(selected)
                              if (e.target.checked) next.add(c.id)
                              else next.delete(c.id)
                              setSelected(next)
                            }}
                          />
                          <Tag>{CARD_KIND_LABEL[c.kind] || c.kind}</Tag>
                          <Pill tone={sm.tone}>{sm.label}</Pill>
                          {(c.tags || []).map((t) => (
                            <span key={t} className="text-[12px] text-muted">
                              #{t}
                            </span>
                          ))}
                          <CardSource card={c} />
                          {c.source_kind !== 'interview' && c.status !== 'withdrawn' && <><CardCitations card={c.id} rev={rev} /><RatingHistory card={c.id} rev={rev} refresh={onReload} /></>}
                        </div>
                        <div className="flex items-center gap-1.5">
                          {(c.status === 'pending' || c.status === 'withdrawn') && (
                            <button
                              type="button"
                              disabled={busy}
                              onClick={() => void act(() => practiceApi.updateCard(c.id, { ...c, status: 'active' }), '已确认加入复习')}
                              className="ui-btn ui-btn-sm text-tone-ok"
                            >
                              <Check className="h-3.5 w-3.5" /> 确认加入复习
                            </button>
                          )}
                          <button type="button" onClick={() => { setOriginal(c); setEditing(c) }} className="ui-btn ui-btn-sm ui-btn-ghost">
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
                                  await act(() => practiceApi.deleteCard(c.id), '已删除卡片', '删除失败')
                                },
                              })
                            }
                            className="ui-btn ui-btn-sm ui-btn-ghost text-tone-error"
                          >
                            删除
                          </button>
                        </div>
                      </div>
                      {c.source_kind === 'card_pack' ? <p className="whitespace-pre-wrap font-medium">{c.front}</p> : <Markdown text={c.front} className="font-medium" />}
                      {c.back && (
                        <div className="border-t border-hairline-soft pt-2">
                          {c.source_kind === 'card_pack' ? <p className="whitespace-pre-wrap">{c.back}</p> : <Markdown text={c.back} />}
                        </div>
                      )}
                    </div>
                  )
                })}
              </div>
              {found.length > shown && (
                <button type="button" onClick={() => setShown((n) => n + PAGE)} className="ui-btn ui-btn-ghost m-3">
                  继续显示（已显示 {shown} / {found.length}）
                </button>
              )}
            </Card>
          )}
        </div>
      </div>

      {/* Edit Modal */}
      <Dialog
        open={Boolean(editing)}
        title={editing?.id ? '编辑知识卡片' : '新建知识卡片'}
        onClose={closeEditor}
        footer={
          <>
            <button type="button" onClick={closeEditor} disabled={saving} className="ui-btn">
              取消
            </button>
            {preview ? <>
              <button type="button" disabled={saving} onClick={() => saveCard('split')} className="ui-btn">另存新卡</button>
              {preview.preserved && <button type="button" disabled={saving} onClick={() => saveCard('preserve')} className="ui-btn ui-btn-primary">
                保留原编号和排期
              </button>}
            </> : <button type="button" disabled={saving || !editing?.front?.trim()} onClick={() => saveCard('check')} className="ui-btn ui-btn-primary">
              {saving ? '正在保存…' : '保存'}
            </button>}
          </>
        }
      >
        {editing && (
          <fieldset disabled={saving} className="min-w-0 space-y-3">
            {preview && <ClozeEdit plan={preview} />}
            <div className="grid grid-cols-1 gap-3 sm:grid-cols-3">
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
                  {editing.status === 'withdrawn' && <option value="withdrawn">已收回</option>}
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
                placeholder="输入参考答案或补充说明，支持 Markdown…"
                className="ui-textarea"
              />
            </Field>
            <Field label="标签" hint="用逗号分隔">
              <input
                defaultValue={(editing.tags || []).join('，')}
                onChange={(e) => setEditing({ ...editing, tags: e.target.value.split(/[,，]/).map((t) => t.trim()).filter(Boolean) })}
                className="ui-input"
              />
            </Field>
          </fieldset>
        )}
      </Dialog>

      {transfer && <CardExchange initial={transfer} deck={deckId} decks={decks} rev={rev}
        close={() => setTransfer(undefined)} refresh={() => { load(); onReload() }} locate={locate} />}
    </Page>
  )
}

// ---------------------------------------------------------------- Unified Review Queue

/** unitKey 接收挖空单元，返回当前内容键。卡面被编辑时必须重新翻面，无错误。 */
const unitKey = (u: CardUnit) => `${u.card.id}:${u.cloze}:${u.version || ''}`

type Grade = 'again' | 'hard' | 'good' | 'easy'

/** 每步保存原操作和重练队列，临时重练按步骤号撤销，不生成正式评分。 */
interface Undo {
  unit: CardUnit
  operation?: RatingOperation
  temporary?: RatingOperation
  relearn: RelearnUnit[]
}

const GRADE_BUTTONS: { g: Grade; key: string; label: string; cls: string }[] = [
  { g: 'again', key: '1', label: '忘了', cls: 'border-tone-error-line bg-tone-error-soft text-tone-error' },
  { g: 'hard', key: '2', label: '模糊', cls: 'border-tone-warn-line bg-tone-warn-soft text-tone-warn' },
  { g: 'good', key: '3', label: '想起', cls: 'border-tone-ok-line bg-tone-ok-soft text-tone-ok' },
  { g: 'easy', key: '4', label: '秒答', cls: 'border-tone-info-line bg-tone-info-soft text-tone-info' },
]
/** 临时重练只决定是否继续展示，原始评分决定正式排期。 */
const RELEARN_BUTTONS = [
  { ...GRADE_BUTTONS[0], label: '还没记住' },
  { ...GRADE_BUTTONS[2], key: '2', label: '记住了' },
]

/** ReviewView 接收刷新序号、筛选值及跳转和刷新回调，返回对应队列。网络失败保留当前卡片并提供重试。 */
export function ReviewView({ rev, filter, setFilter, onOpenProblem, onReload, compact }: { rev: number; onReload: () => void } & (
  { compact: true; filter: 'cards'; setFilter?: never; onOpenProblem?: never } |
  { compact?: false; filter: ReviewFilter; setFilter: (next: ReviewFilter) => void; onOpenProblem: (slug: string) => void }
)) {
  const { notify } = useShell()
  const [progress, setProgress] = useState<BreakProgress>()
  const [problems, setProblems] = useState<{ slug: string; frontend_id: string; title: string; title_cn: string; difficulty: string; overdue_days: number; schedule: ScheduleState }[]>([])
  const [doubts, setDoubts] = useState<{ scope: string; items: OpenDoubt[] }>()
  const [queue, setCards] = useState<CardUnit[]>([])
  const [relearn, setRelearn] = useState<RelearnUnit[]>([])
  const [history, setHistory] = useState<Undo[]>([])
  const [revealedKey, setRevealedKey] = useState('') // 翻面绑定卡面版本，切换卡片时答案默认隐藏
  const [loaded, setLoaded] = useState(false)
  const [loadErr, setLoadErr] = useState('')
  const [rating, setRating] = useState(false)
  const [repair, setRepair] = useState('')
  const ratingRef = useRef(false)
  const currentRef = useRef('')
  const seq = useRef(0)
  /** reset 无参数，登出时让旧请求失效并清空所有可见内容和撤销历史，不清理加密副本。 */
  const reset = useCallback(() => {
    seq.current++
    setRepair('')
    setDoubts(undefined)
    currentRef.current = ''
    setCards([])
    setProblems([])
    setProgress(undefined)
    setHistory([])
    setRelearn([])
    setRevealedKey('')
    setLoaded(false)
  }, [])
  /** confirmed 无参数，服务端收到操作后废弃确认前的旧请求并刷新队列，无返回值及错误。 */
  const confirmed = useCallback(() => { seq.current++; onReload() }, [onReload])
  const { connect, rate, mark, solve, step, replace, undo: undoRating, pending, issue, message, discard, flush, clear } = useReviewOutbox(confirmed, reset)
  const pendingRef = useRef(pending)
  pendingRef.current = pending
  // 服务器尚未收到的评分不能被后台刷新重新派发。已排队撤销的卡片仍可再次作答，新作答拥有独立操作号。
  const cancelled = new Set(pending.entries.filter(e => e.op.undo).map(e => e.op.id))
  const cards = queue.filter(u => !pending.entries.some(({ op }) => !op.doubt && !op.step && !op.undo && !cancelled.has(op.id) &&
    op.card === u.card.id && op.cloze === u.cloze && op.base.version === u.version))
  const rejected = issue?.entry.op
  const latest = rejected && !rejected.doubt && !rejected.step && !rejected.undo && !cancelled.has(rejected.id) && !progress?.window.paused
    ? queue.find(u => u.card.id === rejected.card && u.cloze === rejected.cloze) : undefined
  const repairing = !!latest && repair === rejected?.id
  const notice = (pending.entries.length > 0 || pending.broken > 0 || message || issue) && (
    <div role="status" className="space-y-2 rounded-lg border border-tone-warn-line bg-tone-warn-soft p-3 text-xs text-tone-warn">
      {pending.entries.length > 0 && <p>本机有 {pending.entries.length} 项评分、标疑、重练或撤销待确认，清理浏览器数据会丢失未提交记录。
        <button type="button" className="ml-2 underline" onClick={() => void flush()}>重试补交</button></p>}
      {pending.broken > 0 && <p>{pending.broken} 份本机记录无法解密，已保留原副本。</p>}
      {message && <p>{message}</p>}
      {issue && <p>{new Date(issue.entry.op.base.at * 1000).toLocaleString()} · {issue.entry.op.doubt ? <a className="underline" href={'#practice/cards:' + encodeURIComponent(issue.entry.op.card)}>核对标疑原卡 · {doubtReasons[issue.entry.op.doubt.reason]}{issue.entry.op.cloze > 0 && " · 空 " + issue.entry.op.cloze}</a> : issue.entry.op.step ? '重练' : issue.entry.op.undo ? '撤销' : GRADE_BUTTONS.find(b => b.g === issue.entry.op.grade)?.label} · {issue.reason}
        {latest && <button type="button" disabled={rating} className="ml-2 underline" onClick={() => {
          setRevealedKey('')
          setRepair(repairing ? '' : issue.entry.op.id)
          if (filter === 'problems') setFilter?.('cards')
        }}>{repairing ? '取消核对' : '核对当前卡片并重新评分'}</button>}
        <button type="button" disabled={rating} className="ml-2 underline" onClick={discard}>丢弃本机操作</button></p>}
    </div>
  )

  /** load 无参数，异步读取队列。忽略较早请求，网络失败时保留尚未确认的评分。 */
  const load = useCallback(() => {
    const mine = ++seq.current
    practiceApi
      .reviewQueue()
      .then(async (r) => {
        if (mine !== seq.current) return
        await connect(r.access, r.server_time)
        if (mine !== seq.current) return
        setDoubts(!compact && r.access && r.doubts ? { scope: r.access.scope, items: r.doubts } : undefined)
        // 工作台只展示普通卡片，面试衍生卡保留在完整复习页，避免在首页曝光私密内容。
        const next = (r.cards || []).filter(u => !compact || u.card.source_kind !== 'interview')
        const at = next.findIndex((u) => unitKey(u) === currentRef.current)
        if (at > 0) next.unshift(...next.splice(at, 1))
        // 仅保留正在补交的那次重练，其他卡片继续接收跨端更新。被拒绝的旧版本不能挡住新卡面。
        if (!ratingRef.current) {
          const inflight = new Set<string>()
          const blocked = new Set<string>()
          for (const { op } of pendingRef.current.entries) {
            if (op.doubt) continue
            const review = op.step?.review_id || op.id
            if (op.rejected) blocked.add(review)
            else inflight.add(review)
          }
          for (const review of blocked) inflight.delete(review)
          const remote = (r.relearn || []).filter(u => !compact || u.card.source_kind !== 'interview')
          // 接收本机队列 prev，返回同一时刻的合并视图，无写入及异常。正在完成的项目已从 prev 移除，不能从旧响应复活。
          setRelearn(prev => {
            if (!inflight.size || r.progress?.window.paused) return remote
            const local = prev.filter(u => inflight.has(u.review_id))
            const rest = remote.filter(u => !inflight.has(u.review_id))
            return [...rest, ...local].sort((a, b) => a.order - b.order || a.review_id.localeCompare(b.review_id))
          })
        }
        setProgress(r.progress)
        setProblems(r.problems || [])
        setCards(next)
        setLoaded(true)
        setLoadErr('')
      })
      .catch((e: unknown) => {
        if (mine !== seq.current) return
        if ([401, 403].includes((e as { status?: number }).status || 0)) clear()
        setLoadErr(errText(e, '加载失败'))
      })
  }, [connect, clear, compact])
  useEffect(load, [load, rev])

  useReviewRollover(progress, onReload)
  const paused = progress?.window.paused
  const activeCard = paused ? undefined : repairing ? latest : cards[0] || relearn[0]
  const relearning = !repairing && !cards.length && Boolean(activeCard)
  const revealed = activeCard !== undefined && unitKey(activeCard) === revealedKey
  currentRef.current = activeCard ? unitKey(activeCard) : ''
  const setRevealed = useCallback((on: boolean) => setRevealedKey(on ? currentRef.current : ''), [])

  /** guarded 接收提交回调与失败提示，串行执行评分或撤销，异步结束。失败保留卡片，迟到的队列响应作废。 */
  const guarded = useCallback(
    async (run: () => Promise<void>, failed: string) => {
      if (ratingRef.current) return
      ratingRef.current = true
      setRating(true)
      seq.current++
      try {
        await run()
        seq.current++
        currentRef.current = ''
        setRevealedKey('')
        onReload()
      } catch (e: unknown) {
        notify(`${failed}：${errText(e, '网络错误')}`, true)
      } finally {
        ratingRef.current = false
        setRating(false)
      }
    },
    [notify, onReload],
  )

  /** rateCard 接收等级，正式评分与临时重练分别持久化，仅正式评分参与排期。失败由 guarded 提示。 */
  const rateCard = useCallback(
    (grade: Grade) => {
      const unit = activeCard
      if (!unit || ratingRef.current) return
      const others = relearn.filter((u) => unitKey(u) !== unitKey(unit))
      if (relearning) {
        void guarded(async () => {
          const item = relearn[0]
          const temporary = await step(item, grade === 'again' ? 'repeat' : 'finish')
          setHistory(h => [...h, { unit, relearn, temporary }])
          setRelearn(grade === 'again' ? [...others, { ...item, order: temporary.step!.order, repeats: (item.repeats || 0) + 1 }] : others)
        }, '重练没有保存，请重试')
        return
      }
      void guarded(async () => {
        const operation = await (repairing ? replace(unit, grade) : rate(unit, grade))
        setRepair('')
        setHistory((h) => [...h.filter(step => !repairing || step.operation?.id !== repair), { unit, operation, relearn }])
        setCards((prev) => prev.filter((u) => unitKey(u) !== unitKey(unit)))
        setRelearn(grade === 'again' ? [...others, { ...unit, review_id: operation.id, order: operation.base.at * 1000 }] : others)
      }, '评分没有保存，请重试')
    },
    [activeCard, relearn, relearning, guarded, rate, step, repairing, repair, replace],
  )

  /** undo 无参数，按原号撤销本页最后一次正式评分或重练。失败保留历史供重试，服务端刷新时合并其他设备的操作。 */
  const undo = useCallback(() => {
    const last = history[history.length - 1]
    if (!last || ratingRef.current) return
    void guarded(async () => {
      if (last.temporary) {
        await step(last.relearn[0], 'undo', last.temporary.id)
      } else if (last.operation) {
        await undoRating(last.operation)
        setCards(prev => [last.unit, ...prev.filter(u => unitKey(u) !== unitKey(last.unit))])
      }
      setHistory(h => h.slice(0, -1))
      setRelearn(last.relearn)
    }, '撤销失败')
  }, [history, guarded, undoRating, step])

  useEffect(() => {
    if (compact || paused || filter === 'problems') return
    /** onKey 接收窗口键盘事件，无返回值。仅在当前卡已经翻面后转发评分，保存错误由评分流程反馈。 */
    const onKey = (e: KeyboardEvent) => {
      if (!acceptsStudyKey(e) || ratingRef.current) return
      if (e.key === 'z' || e.key === 'Z') undo()
      else if (!activeCard) return
      else if (e.code === 'Space') {
        e.preventDefault()
        setRevealed(!revealed)
      } else if (revealed) {
        const b = (relearning ? RELEARN_BUTTONS : GRADE_BUTTONS).find((x) => x.key === e.key)
        if (b) rateCard(b.g)
      }
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [activeCard, revealed, relearning, filter, compact, paused, rateCard, undo, setRevealed])

  const swipe = useReviewSwipe(currentRef.current, revealed && !rating, rateCard)

  const panel = activeCard ? (
    <div className="mx-auto min-w-0 max-w-2xl space-y-4 [overflow-wrap:anywhere]">
      {repairing && <p className="text-sm text-tone-warn">请按当前内容重新作答。新评分使用本次时间，保存后清理原来被拒绝的副本。</p>}
      <div {...swipe}
        className={compact ? "min-w-0 max-h-64 overflow-auto" : "flex min-h-[160px] flex-col justify-center rounded-xl border border-hairline-soft bg-surface p-6"}>
        <div className="mb-3 flex flex-wrap items-center gap-2 text-[12px] text-muted">
          <Pill tone={relearning ? 'warn' : activeCard.is_new ? 'info' : activeCard.overdue_days > 0 ? 'warn' : 'neutral'}>
            {relearning ? `第 ${(relearn[0].repeats || 0) + 1} 次重练，不影响排期` : activeCard.is_new ? '新卡' : activeCard.overdue_days > 0 ? `逾期 ${activeCard.overdue_days} 天` : '今日到期'}
          </Pill>
          {!compact && !relearning && <ReviewRisk state={activeCard.schedule} />}
          <Tag>{CARD_KIND_LABEL[activeCard.card.kind] || activeCard.card.kind}</Tag>
          {activeCard.cloze > 0 && <Tag mono>空 #{activeCard.cloze}</Tag>}
          {/* 资料的章节和原始来源可能提示答案，完整队列只在翻面后展示。首页紧凑队列不载入资料。 */}
          {!compact && revealed && <CardSource card={activeCard.card} />}
        </div>
        {activeCard.card.source_kind === 'card_pack'
          ? <p className="whitespace-pre-wrap font-medium">{renderClozeFront(activeCard.card.front, activeCard.cloze, revealed)}</p>
          : <Markdown compact={false} className="font-medium" text={renderClozeFront(activeCard.card.front, activeCard.cloze, revealed)} />}
        {revealed && activeCard.card.back && (
          <div className="mt-4 border-t border-hairline pt-4">
            {activeCard.card.source_kind === 'card_pack' ? <p className="whitespace-pre-wrap">{activeCard.card.back}</p> : <Markdown compact={false} text={activeCard.card.back} />}
          </div>
        )}
      </div>
      {doubts && activeCard.card.source_kind !== 'interview' && <DoubtButton key={unitKey(activeCard)}
        unit={activeCard} mark={mark} pending={pending} open={doubts.items} />}
      {revealed && !compact && activeCard.card.source_kind !== 'interview' && <CardCitations key={activeCard.card.id} card={activeCard.card.id} rev={rev} readOnly />}
      {revealed && <p className="hidden text-center text-xs text-muted [@media(pointer:coarse)]:block">在卡面左滑忘了，右滑想起，可撤销</p>}
      {!revealed ? (
        <button type="button" onClick={() => setRevealed(true)} className="ui-btn ui-btn-primary ui-btn-lg w-full">
          {compact ? '显示答案' : '显示答案（空格）'}
        </button>
      ) : (
        <div className={`grid grid-cols-2 gap-2 ${relearning || compact ? '' : 'sm:grid-cols-4'}`}>
          {(relearning ? RELEARN_BUTTONS : GRADE_BUTTONS).map((b) => (
            <button
              key={b.g}
              type="button"
              disabled={rating}
              onClick={() => rateCard(b.g)}
              className={`flex h-10 items-center justify-center gap-2 rounded-lg border text-[13px] font-medium active:scale-[0.97] disabled:opacity-60 ${b.cls}`}
            >
              {!compact && <kbd className="ui-kbd">{b.key}</kbd>}
              <span>{b.label}</span>
            </button>
          ))}
        </div>
      )}
    </div>
  ) : pending.entries.length ? (
    <p className="py-3 text-sm text-muted">本轮已看完，正在等待服务端确认。</p>
  ) : loadErr ? (
    <EmptyState
      icon={Layers}
      title="复习队列加载失败"
      description={loadErr}
      action={
        <button type="button" onClick={load} className="ui-btn">
          重试
        </button>
      }
    />
  ) : !loaded ? (
    <div className="ui-skeleton mx-auto h-40 max-w-2xl rounded-xl" />
  ) : (
    <EmptyState icon={CheckCircle2} title={progress?.card_held ? '今天的卡片额度已用完' : '暂无待复习卡片'} description={progress?.card_held ? '仍有到期卡片等待后续批次。' : '后续将按所选策略继续安排。'} />
  )
  if (compact) return (
    <Widget title="快速复习" icon={Layers} iconTone="text-primary bg-primary-soft border-primary/20"
      href="#practice/review:cards" linkLabel="完整队列" meta={loaded && !paused ? <span className="text-xs text-muted">剩余 {cards.length + relearn.length}</span> : undefined}>
      <div className="min-w-0 space-y-3 p-4">
        {notice}
        {paused ? <a href="#practice/review" className="text-sm text-muted">复习已暂停 · 管理休假</a> : panel}
        {!paused && history.length > 0 && <button type="button" disabled={rating} onClick={undo} className="ui-btn ui-btn-sm"><Undo2 size={14} />撤销上一步</button>}
      </div>
    </Widget>
  )

  return (
    <Page>
      <PageHeader
        title="复习队列"
        description="按当前策略集中复习到期知识卡片与算法题，空格翻面，1–4 评分，Z 撤销上次评分。"
      />

      {notice}
      {doubts && filter !== 'problems' && <DoubtList {...doubts} solve={solve} pending={pending} />}
      {progress && <ReviewBreakCard progress={progress} reload={onReload} busy={rating} />}
      {loadErr && paused && <button className="ui-btn" onClick={load}>刷新失败，点击重试</button>}
      {!paused && <Toolbar>
        <Segmented
          value={filter}
          onChange={setFilter}
          options={[
            { value: 'all', label: '全部', count: problems.length + cards.length + relearn.length },
            { value: 'cards', label: '知识卡片', count: cards.length + relearn.length },
            { value: 'problems', label: '算法题', count: problems.length },
          ]}
        />
      </Toolbar>}

      {loaded && !loadErr && !paused && <ReviewCalendar rev={rev} filter={filter} pending={pending.entries.length > 0} />}

      {!paused && filter !== 'problems' && (
        <Card
          title="知识卡片复习"
          description={
            <span className="inline-flex items-center gap-1.5">
              按 <kbd className="ui-kbd">Space</kbd> 翻面，按 <kbd className="ui-kbd">1</kbd>–<kbd className="ui-kbd">4</kbd> 评分，按 <kbd className="ui-kbd">Z</kbd> 撤销
            </span>
          }
          actions={
            <>
              {history.length > 0 && (
                <button type="button" disabled={rating} onClick={undo} title="撤销上一次评分（Z）" className="ui-btn ui-btn-sm">
                  <Undo2 className="h-3.5 w-3.5" /> 撤销
                </button>
              )}
              <Tag mono>
                剩余 {cards.length + relearn.length} 张{relearn.length > 0 ? ` · 重练 ${relearn.length}` : ''}
              </Tag>
            </>
          }
        >
          {panel}
        </Card>
      )}

      {!paused && filter !== 'cards' && (
        <Card title="到期复习题目" flush>
          {problems.length === 0 ? (
            <div className="p-6">
              <EmptyState icon={BookOpen} title={progress?.problem_held ? "今日补题额度已用完" : "暂无到期题目"} description={progress?.problem_held ? "余下的题目将在后续批次安排。" : "暂无需要立即复习的题目。"} />
            </div>
          ) : (
            <div className="divide-y divide-hairline-soft">
              {problems.map((p) => (
                <div key={p.slug} className="ui-row-hover flex items-center justify-between gap-3 px-5 py-3">
                  <div className="flex min-w-0 flex-wrap items-center gap-2.5">
                    <span className="truncate text-[13px] font-medium text-ink">
                      {p.frontend_id ? `${p.frontend_id}. ` : ''}
                      {p.title_cn || p.title}
                    </span>
                    <Pill tone={p.overdue_days > 0 ? 'warn' : 'info'}>
                      {p.overdue_days > 0 ? `逾期 ${p.overdue_days} 天` : '今日到期'}
                    </Pill>
                    <ReviewRisk state={p.schedule} />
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
