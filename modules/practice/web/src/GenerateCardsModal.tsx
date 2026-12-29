import { useEffect, useState } from 'react'
import { AlertTriangle, Check, CheckCircle2, Loader2, Trash2 } from 'lucide-react'
import { practiceApi, type ParsedCard, type PracticeDeck } from './api'
import { useShellChrome } from '@workbench/shell'
import { Dialog, Notice, Tag } from '@workbench/ui'

interface Props {
  open: boolean
  onClose: () => void
  /** 仅全部选中卡片持久化成功后通知。取消、失败和仅生成候选时不确认。 */
  onSaved?: () => void
  title: string
  text: string
  sourceKind: 'note' | 'rss' | 'hot' | 'video' | 'codelab' | 'interview' | 'collect' | 'book' | 'manual'
  sourceId?: string
  sourceUrl?: string
}

const KIND_LABEL: Record<string, string> = {
  qa: '问答',
  cloze: '填空',
  concept: '概念',
}

/** 接收弹窗参数与可选成功回调，返回卡片编辑界面。模型及保存失败在弹窗中反馈，调用方不会收到误确认。 */
export function GenerateCardsModal({ open, onClose, onSaved, title, text, sourceKind, sourceId, sourceUrl }: Props) {
  const { notify } = useShellChrome()
  const [decks, setDecks] = useState<PracticeDeck[]>([])
  const [deckId, setDeckId] = useState('default')
  const [loading, setLoading] = useState(false)
  const [saving, setSaving] = useState(false)
  const [error, setError] = useState('')
  const [cards, setCards] = useState<(ParsedCard & { selected: boolean })[]>([])
  const [doneCount, setDoneCount] = useState<number | null>(null)

  useEffect(() => {
    if (!open) return
    setError('')
    setDoneCount(null)
    setCards([])
    practiceApi
      .listDecks()
      .then((r) => setDecks(r.items || []))
      .catch(() => {})
    if (!text.trim()) {
      setError('内容为空，无法生成知识卡片')
      return
    }
    setLoading(true)
    practiceApi
      .generateCards({ title, text, source_kind: sourceKind, source_id: sourceId, source_url: sourceUrl, max_cards: 4 })
      .then((res) => {
        setCards((res.candidates || []).map((c) => ({ ...c, selected: true })))
      })
      .catch((e: Error) => setError(e.message || 'AI 生成失败'))
      .finally(() => setLoading(false))
  }, [open, title, text, sourceKind, sourceId, sourceUrl])

  const selectedCount = cards.filter((c) => c.selected && c.front.trim()).length

  const saveSelected = async () => {
    const picked = cards.filter((c) => c.selected && c.front.trim())
    if (picked.length === 0) return
    setSaving(true)
    setError('')
    try {
      for (const c of picked) {
        await practiceApi.createCard({
          deck_id: deckId,
          kind: c.kind,
          front: c.front,
          back: c.back,
          tags: c.tags || [],
          source_kind: sourceKind,
          source_id: sourceId || '',
          source_url: sourceUrl || '',
          status: 'active',
        })
      }
      setDoneCount(picked.length)
      onSaved?.()
      notify(`已加入 ${picked.length} 张知识卡片到复习队列`)
    } catch (e: unknown) {
      setError(e instanceof Error ? e.message : '保存失败')
    } finally {
      setSaving(false)
    }
  }

  return (
    <Dialog
      open={open}
      wide
      title="AI 生成知识卡片"
      description={title ? `来源：${title} · 勾选并编辑候选卡片，确认后才会加入复习队列` : '勾选并编辑候选卡片，确认后才会加入复习队列'}
      onClose={onClose}
      footer={
        !loading && doneCount === null ? (
          <>
            <button type="button" onClick={onClose} className="ui-btn">
              取消
            </button>
            <button type="button" disabled={saving || selectedCount === 0} onClick={saveSelected} className="ui-btn ui-btn-primary">
              {saving ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Check className="h-3.5 w-3.5" />}
              {saving ? '保存中…' : `确认加入 (${selectedCount})`}
            </button>
          </>
        ) : (
          <button type="button" onClick={onClose} className="ui-btn ui-btn-primary">
            完成
          </button>
        )
      }
    >
      {loading && (
        <div className="space-y-3 py-2">
          <div className="flex items-center gap-2 text-[13px] text-muted">
            <Loader2 className="h-4 w-4 animate-spin text-primary" />
            <span>AI 正在提炼候选知识卡片…</span>
          </div>
          <div className="ui-skeleton h-28 rounded-xl" />
          <div className="ui-skeleton h-28 rounded-xl" />
        </div>
      )}

      {error && (
        <Notice tone="error" icon={AlertTriangle}>
          {error}
        </Notice>
      )}

      {doneCount !== null && (
        <Notice tone="ok" icon={CheckCircle2}>
          已确认加入 {doneCount} 张知识卡片到学习复习队列。
        </Notice>
      )}

      {!loading && doneCount === null && cards.length > 0 && (
        <div className="space-y-3">
          <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-hairline-soft bg-surface px-3.5 py-2.5">
            <label className="flex items-center gap-2 text-[13px] text-body">
              <span className="shrink-0 text-muted">目标牌组</span>
              <select value={deckId} onChange={(e) => setDeckId(e.target.value)} className="ui-select ui-select-sm w-44">
                {decks.map((d) => (
                  <option key={d.id} value={d.id}>
                    {d.name}
                  </option>
                ))}
              </select>
            </label>
            <span className="text-[12px] text-muted">已选 {selectedCount} / {cards.length} 张</span>
          </div>

          <div className="space-y-3">
            {cards.map((c, idx) => (
              <div
                key={idx}
                className={`space-y-2.5 rounded-xl border p-3.5 transition-colors ${
                  c.selected ? 'border-hairline bg-surface' : 'border-hairline-soft bg-surface/40 opacity-55'
                }`}
              >
                <div className="flex items-center justify-between gap-2">
                  <label className="flex cursor-pointer items-center gap-2 text-[13px] text-ink">
                    <input
                      type="checkbox"
                      checked={c.selected}
                      onChange={(e) => setCards((prev) => prev.map((x, i) => (i === idx ? { ...x, selected: e.target.checked } : x)))}
                    />
                    <span className="font-medium">候选卡片 #{idx + 1}</span>
                    <Tag>{KIND_LABEL[c.kind] || c.kind}</Tag>
                  </label>
                  <button
                    type="button"
                    aria-label="移除候选卡片"
                    title="移除"
                    onClick={() => setCards((prev) => prev.filter((_, i) => i !== idx))}
                    className="ui-icon-btn h-7 w-7 hover:text-tone-error"
                  >
                    <Trash2 className="h-3.5 w-3.5" />
                  </button>
                </div>
                <textarea
                  value={c.front}
                  onChange={(e) => setCards((prev) => prev.map((x, i) => (i === idx ? { ...x, front: e.target.value } : x)))}
                  rows={2}
                  placeholder="正面（问题 / 挖空）"
                  className="ui-textarea text-[13px]"
                />
                <textarea
                  value={c.back}
                  onChange={(e) => setCards((prev) => prev.map((x, i) => (i === idx ? { ...x, back: e.target.value } : x)))}
                  rows={2}
                  placeholder="背面（答案 / 解释）"
                  className="ui-textarea text-[13px]"
                />
              </div>
            ))}
          </div>
        </div>
      )}
    </Dialog>
  )
}
