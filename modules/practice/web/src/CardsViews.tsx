import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { BookOpen, Check, CheckCircle2, Download, ExternalLink, Layers, Pause, Play, Plus, Trash2, Undo2, Upload } from 'lucide-react'
import { Markdown } from './runtime'
import { useShell } from './runtime'
import { Dialog, Field } from './runtime'
import { Card, EmptyState, Page, PageHeader, Pill, RowMenu, SearchField, Segmented, Tag, Toolbar, type Tone } from './runtime'
import { practiceApi, type CardUnit, type PracticeCard, type PracticeDeck } from './api'
import { CARD_KIND_LABEL, CARD_SOURCE_LABEL, CARD_STATUS_META, errText, renderClozeFront } from './shared'

const PAGE = 100

/** Address of what a card was made from, or '' when it is not inside the panel. */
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

export function CardsView({ rev, onReload }: { rev: number; onReload: () => void }) {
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
  const [q, setQ] = useState('')
  const [shown, setShown] = useState(PAGE)
  const [selected, setSelected] = useState<Set<string>>(new Set())
  const [busy, setBusy] = useState(false)
  const seq = useRef(0)

  const load = useCallback(() => {
    practiceApi
      .listDecks()
      .then((r) => setDecks(r.items || []))
      .catch(() => {})
    const mine = ++seq.current
    practiceApi
      .listCards({ deck_id: deckId || undefined, status: status || undefined })
      .then((r) => mine === seq.current && setCards(r.items || []))
      .catch((e: unknown) => {
        if (mine !== seq.current) return
        setCards((cur) => cur || [])
        notify(errText(e, '卡片加载失败'), true)
      })
  }, [deckId, status, notify])

  useEffect(load, [load, rev])
  useEffect(() => {
    setShown(PAGE)
    setSelected(new Set())
  }, [deckId, status, q])

  const found = useMemo(() => {
    const words = q.toLowerCase().split(/\s+/).filter(Boolean)
    if (!words.length) return cards || []
    return (cards || []).filter((c) => {
      const text = [c.front, c.back, ...(c.tags || [])].join('\n').toLowerCase()
      return words.every((w) => text.includes(w))
    })
  }, [cards, q])
  // Only what the list still contains: a card may have been removed elsewhere since it was ticked.
  const picked = found.filter((c) => selected.has(c.id)).map((c) => c.id)

  /** Runs one change, reports the outcome and refreshes. */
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
  const batch = async (op: Parameters<typeof practiceApi.batchCards>[1], verb: string) => {
    if (await act(() => practiceApi.batchCards(picked, op), `已${verb} ${picked.length} 张卡片`)) setSelected(new Set())
  }
  const exportAs = (format: 'markdown' | 'tsv') => {
    window.location.href = `/api/practice/cards/export?format=${format}${deckId ? `&deck_id=${encodeURIComponent(deckId)}` : ''}`
  }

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
            <RowMenu
              label={deckId ? '导出当前牌组' : '导出全部卡片'}
              icon={Download}
              items={[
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
              ]}
            />
            <SearchField value={q} onChange={setQ} placeholder="搜索正面、背面或标签…" className="w-full sm:w-64" />
          </Toolbar>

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
                        description: '卡片和它们的复习记录会一起删除，并同步到其他设备。',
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
          ) : q && found.length === 0 ? (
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
                        </div>
                        <div className="flex items-center gap-1.5">
                          {c.status === 'pending' && (
                            <button
                              type="button"
                              disabled={busy}
                              onClick={() => void act(() => practiceApi.updateCard(c.id, { ...c, status: 'active' }), '已确认加入复习')}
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
                      <Markdown text={c.front} className="font-medium" />
                      {c.back && (
                        <div className="border-t border-hairline-soft pt-2">
                          <Markdown text={c.back} />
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
              disabled={busy || !importText.trim()}
              onClick={async () => {
                let n = 0
                const ok = await act(
                  async () => {
                    n = (await practiceApi.importCards({ format: importFmt, deck_id: deckId || 'default', text: importText })).imported
                  },
                  '',
                  '导入失败',
                )
                if (!ok) return
                if (!n) {
                  notify('没有识别出卡片，请检查格式', true)
                  return
                }
                notify(`已导入 ${n} 张卡片`)
                setImportOpen(false)
                setImportText('')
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

const unitKey = (u: CardUnit) => `${u.card.id}:${u.cloze}`

type Grade = 'again' | 'hard' | 'good' | 'easy'

/** One step back: the review to delete (none for a relearning step) and the relearning list before it. */
interface Undo {
  unit: CardUnit
  reviewId?: string
  relearn: CardUnit[]
}

const GRADE_BUTTONS: { g: Grade; key: string; label: string; cls: string }[] = [
  { g: 'again', key: '1', label: '忘了', cls: 'border-tone-error-line bg-tone-error-soft text-tone-error' },
  { g: 'hard', key: '2', label: '模糊', cls: 'border-tone-warn-line bg-tone-warn-soft text-tone-warn' },
  { g: 'good', key: '3', label: '想起', cls: 'border-tone-ok-line bg-tone-ok-soft text-tone-ok' },
  { g: 'easy', key: '4', label: '秒答', cls: 'border-tone-info-line bg-tone-info-soft text-tone-info' },
]
/** A relearning round only repeats the card: the schedule comes from the first answer. */
const RELEARN_BUTTONS = [
  { ...GRADE_BUTTONS[0], label: '还没记住' },
  { ...GRADE_BUTTONS[2], key: '2', label: '记住了' },
]

export function ReviewView({ rev, onOpenProblem, onReload }: { rev: number; onOpenProblem: (slug: string) => void; onReload: () => void }) {
  const { notify } = useShell()
  const [filter, setFilter] = useState<'all' | 'problems' | 'cards'>('all')
  const [problems, setProblems] = useState<{ slug: string; frontend_id: string; title: string; title_cn: string; difficulty: string; overdue_days: number }[]>([])
  const [cards, setCards] = useState<CardUnit[]>([])
  const [relearn, setRelearn] = useState<CardUnit[]>([]) // forgotten in this session: shown again at the end
  const [history, setHistory] = useState<Undo[]>([])
  const [revealedKey, setRevealedKey] = useState('') // belongs to one card, so another card starts hidden
  const [loaded, setLoaded] = useState(false)
  const [loadErr, setLoadErr] = useState('')
  const [rating, setRating] = useState(false)
  const ratingRef = useRef(false) // blocks a second key press before the state update lands
  const currentRef = useRef('') // unit on screen, which a background refresh must not replace
  const seq = useRef(0) // drops queue responses that are older than the last rating

  const load = useCallback(() => {
    const mine = ++seq.current
    practiceApi
      .reviewQueue()
      .then((r) => {
        if (mine !== seq.current) return
        const next = r.cards || []
        const at = next.findIndex((u) => unitKey(u) === currentRef.current)
        if (at > 0) next.unshift(...next.splice(at, 1))
        setProblems(r.problems || [])
        setCards(next)
        setLoaded(true)
        setLoadErr('')
      })
      .catch((e: unknown) => {
        if (mine === seq.current) setLoadErr(errText(e, '加载失败'))
      })
  }, [])
  useEffect(load, [load, rev])

  const activeCard = cards[0] || relearn[0]
  const relearning = !cards.length && Boolean(activeCard)
  const revealed = Boolean(activeCard) && unitKey(activeCard) === revealedKey
  currentRef.current = activeCard ? unitKey(activeCard) : ''
  const setRevealed = useCallback((on: boolean) => setRevealedKey(on ? currentRef.current : ''), [])

  /** Saves through `run` once at a time; a queue answer from before it is dropped. */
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

  const rateCard = useCallback(
    (grade: Grade) => {
      const unit = activeCard
      if (!unit || ratingRef.current) return
      const others = relearn.filter((u) => unitKey(u) !== unitKey(unit))
      const after = grade === 'again' ? [...others, unit] : others
      if (relearning) {
        setHistory((h) => [...h, { unit, relearn }])
        setRelearn(after)
        setRevealedKey('')
        return
      }
      void guarded(async () => {
        const r = await practiceApi.reviewCard(unit.card.id, unit.cloze, grade)
        setHistory((h) => [...h, { unit, reviewId: r.review.id, relearn }])
        setCards((prev) => prev.filter((u) => unitKey(u) !== unitKey(unit)))
        setRelearn(after)
      }, '评分没有保存，请重试')
    },
    [activeCard, relearn, relearning, guarded],
  )

  const undo = useCallback(() => {
    const last = history[history.length - 1]
    if (!last || ratingRef.current) return
    const back = () => {
      setHistory((h) => h.slice(0, -1))
      setRelearn(last.relearn)
    }
    if (!last.reviewId) {
      back()
      setRevealedKey('')
      return
    }
    void guarded(async () => {
      await practiceApi.undoCardReview(last.reviewId!)
      back()
      setCards((prev) => [last.unit, ...prev.filter((u) => unitKey(u) !== unitKey(last.unit))])
    }, '撤销失败')
  }, [history, guarded])

  useEffect(() => {
    if (filter === 'problems') return
    const onKey = (e: KeyboardEvent) => {
      if (e.repeat || e.ctrlKey || e.metaKey || e.altKey) return
      if (e.target instanceof HTMLInputElement || e.target instanceof HTMLTextAreaElement) return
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
  }, [activeCard, revealed, relearning, filter, rateCard, undo, setRevealed])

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
                剩余 {cards.length} 张{relearn.length > 0 ? ` · 重学 ${relearn.length}` : ''}
              </Tag>
            </>
          }
        >
          {activeCard ? (
            <div className="mx-auto max-w-2xl space-y-4">
              <div className="flex min-h-[160px] flex-col justify-center rounded-xl border border-hairline-soft bg-surface p-6">
                <div className="mb-3 flex items-center gap-2 text-[12px] text-muted">
                  <Pill tone={relearning ? 'warn' : activeCard.is_new ? 'info' : activeCard.overdue_days > 0 ? 'warn' : 'neutral'}>
                    {relearning ? '本次重学，不影响排期' : activeCard.is_new ? '新卡' : activeCard.overdue_days > 0 ? `逾期 ${activeCard.overdue_days} 天` : '今日到期'}
                  </Pill>
                  <Tag>{CARD_KIND_LABEL[activeCard.card.kind] || activeCard.card.kind}</Tag>
                  {activeCard.cloze > 0 && <Tag mono>空 #{activeCard.cloze}</Tag>}
                  <CardSource card={activeCard.card} />
                </div>
                <Markdown compact={false} className="font-medium" text={renderClozeFront(activeCard.card.front, activeCard.cloze, revealed)} />
                {revealed && activeCard.card.back && (
                  <div className="mt-4 border-t border-hairline pt-4">
                    <Markdown compact={false} text={activeCard.card.back} />
                  </div>
                )}
              </div>
              {!revealed ? (
                <button type="button" onClick={() => setRevealed(true)} className="ui-btn ui-btn-primary ui-btn-lg w-full">
                  显示答案（空格）
                </button>
              ) : (
                <div className={`grid grid-cols-2 gap-2 ${relearning ? '' : 'sm:grid-cols-4'}`}>
                  {(relearning ? RELEARN_BUTTONS : GRADE_BUTTONS).map((b) => (
                    <button
                      key={b.g}
                      type="button"
                      disabled={rating}
                      onClick={() => rateCard(b.g)}
                      className={`flex h-10 items-center justify-center gap-2 rounded-lg border text-[13px] font-medium active:scale-[0.97] disabled:opacity-60 ${b.cls}`}
                    >
                      <kbd className="ui-kbd">{b.key}</kbd>
                      <span>{b.label}</span>
                    </button>
                  ))}
                </div>
              )}
            </div>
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
