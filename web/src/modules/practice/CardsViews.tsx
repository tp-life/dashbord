import { useCallback, useEffect, useRef, useState } from 'react'
import { BookOpen, Check, CheckCircle2, Download, Layers, Pause, Play, Plus, Trash2, Upload } from 'lucide-react'
import { useShell } from '../../shell/context'
import { Dialog, Field } from '../../ui/forms'
import { Card, EmptyState, Page, PageHeader, Pill, Segmented, Tag, Toolbar, type Tone } from '../../ui/kit'
import { practiceApi, type CardUnit, type PracticeCard, type PracticeDeck } from './api'
import { CARD_KIND_LABEL, CARD_STATUS_META, renderClozeFront } from './shared'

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

const unitKey = (u: CardUnit) => `${u.card.id}:${u.cloze}`

export function ReviewView({ rev, onOpenProblem, onReload }: { rev: number; onOpenProblem: (slug: string) => void; onReload: () => void }) {
  const { notify } = useShell()
  const [filter, setFilter] = useState<'all' | 'problems' | 'cards'>('all')
  const [problems, setProblems] = useState<{ slug: string; frontend_id: string; title: string; title_cn: string; difficulty: string; overdue_days: number }[]>([])
  const [cards, setCards] = useState<CardUnit[]>([])
  const [revealed, setRevealed] = useState(false)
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
        setLoadErr('')
        if (at < 0) setRevealed(false)
      })
      .catch((e: unknown) => {
        if (mine === seq.current) setLoadErr(e instanceof Error ? e.message : '加载失败')
      })
  }, [])
  useEffect(load, [load, rev])

  const activeCard = cards[0]
  currentRef.current = activeCard ? unitKey(activeCard) : ''

  const rateCard = useCallback(
    async (grade: 'again' | 'hard' | 'good' | 'easy') => {
      if (!activeCard || ratingRef.current) return
      ratingRef.current = true
      setRating(true)
      seq.current++
      try {
        await practiceApi.reviewCard(activeCard.card.id, activeCard.cloze, grade)
        const done = unitKey(activeCard)
        seq.current++
        currentRef.current = ''
        setCards((prev) => prev.filter((u) => unitKey(u) !== done))
        setRevealed(false)
        onReload()
      } catch (e: unknown) {
        notify(`评分没有保存，请重试：${e instanceof Error ? e.message : '网络错误'}`, true)
      } finally {
        ratingRef.current = false
        setRating(false)
      }
    },
    [activeCard, onReload, notify],
  )

  useEffect(() => {
    if (!activeCard || filter === 'problems') return
    const onKey = (e: KeyboardEvent) => {
      if (e.repeat || e.ctrlKey || e.metaKey || e.altKey) return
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
                      disabled={rating}
                      onClick={() => void rateCard(b.g)}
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
