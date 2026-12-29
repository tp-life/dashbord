import { useState } from 'react'
import { AlertTriangle, CheckCircle2, ExternalLink, FilePlus2, Loader2, RotateCcw, Send, ShieldCheck, Sparkles } from 'lucide-react'
import { Dialog, Notice, Pill, Segmented, useShell } from './runtime'
import { aiKbApi, revisionsApi, type AIAskRes, type AIEvidenceRes, type AIScopeKind, type Note } from './api'

/**
 * 可追溯知识库 AI 问答与受控写入面板（Phase 8）：
 * - 切换提问范围时立即重置上下文与证据，绝不把宽范围材料带入窄范围；
 * - 发送外部模型前强制先预览可读证据并由用户勾选授权；
 * - 写入建议支持存为新篇、追加到当前篇（保留修订快照并可一键撤销）或拒绝。
 */
export function NotesAIDialog({
  open,
  activeNote,
  onClose,
  onOpenNote,
  onMutated,
}: {
  open: boolean
  activeNote?: Note | null
  onClose: () => void
  onOpenNote: (noteId: string) => void
  onMutated?: () => void
}) {
  const { notify } = useShell()
  const [scope, setScopeState] = useState<AIScopeKind>(activeNote ? 'note' : 'kb')
  const [question, setQuestion] = useState('')
  const [authorized, setAuthorized] = useState(false)
  const [evidence, setEvidence] = useState<AIEvidenceRes | null>(null)
  const [answer, setAnswer] = useState<AIAskRes | null>(null)
  const [busy, setBusy] = useState(false)
  const [lastUndo, setLastUndo] = useState<{ noteId: string; revId: string } | null>(null)

  const setScope = (next: AIScopeKind) => {
    setScopeState(next)
    // 范围变化时隔离历史上下文，防止宽范围材料泄露至窄范围。
    setEvidence(null)
    setAnswer(null)
    setAuthorized(false)
  }

  const previewEvidence = async () => {
    if (!question.trim()) return
    setBusy(true)
    setAnswer(null)
    try {
      const r = await aiKbApi.evidence({
        scope,
        question: question.trim(),
        note_id: activeNote?.id,
        folder_id: activeNote?.parent_id || activeNote?.id,
      })
      setEvidence(r)
    } catch (e: any) {
      notify('检索授权证据失败：' + e.message, true)
    } finally {
      setBusy(false)
    }
  }

  const askAI = async () => {
    if (!question.trim() || !authorized) return
    setBusy(true)
    try {
      const r = await aiKbApi.ask({
        scope,
        question: question.trim(),
        note_id: activeNote?.id,
        folder_id: activeNote?.parent_id || activeNote?.id,
        authorized: true,
      })
      setAnswer(r)
    } catch (e: any) {
      notify('AI 问答失败：' + e.message, true)
    } finally {
      setBusy(false)
    }
  }

  const saveAsNew = async () => {
    if (!answer?.answer) return
    setBusy(true)
    try {
      const r = await aiKbApi.apply({
        mode: 'new_note',
        title: `AI 整理：${question.trim().slice(0, 24)}`,
        content: answer.answer,
        source_note_ids: answer.citations.map((c) => c.note_id),
      })
      notify(`已保存为新笔记：${r.note.title}`)
      onMutated?.()
      onOpenNote(r.note.id)
      onClose()
    } catch (e: any) {
      notify('保存新笔记失败：' + e.message, true)
    } finally {
      setBusy(false)
    }
  }

  const appendToActive = async () => {
    if (!answer?.answer || !activeNote) return
    setBusy(true)
    try {
      const r = await aiKbApi.apply({
        mode: 'append',
        target_note_id: activeNote.id,
        content: answer.answer,
        base_updated_at: activeNote.updated_at,
        source_note_ids: answer.citations.map((c) => c.note_id),
      })
      if (r.revision_id) setLastUndo({ noteId: activeNote.id, revId: r.revision_id })
      notify('已追加到当前笔记（写入前已自动保留修订快照）')
      onMutated?.()
    } catch (e: any) {
      notify('追加失败：' + e.message, true)
    } finally {
      setBusy(false)
    }
  }

  const undoLastApply = async () => {
    if (!lastUndo) return
    setBusy(true)
    try {
      await revisionsApi.restore(lastUndo.noteId, lastUndo.revId)
      setLastUndo(null)
      notify('已撤销刚才的 AI 写入')
      onMutated?.()
    } catch (e: any) {
      notify('撤销失败：' + e.message, true)
    } finally {
      setBusy(false)
    }
  }

  return (
    <Dialog open={open} onClose={onClose} title="知识库 AI（受控证据与可追溯出处）" wide>
      <div className="space-y-3">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <Segmented<AIScopeKind>
            value={scope}
            onChange={setScope}
            options={[
              { value: 'note', label: '当前笔记' },
              { value: 'folder', label: '当前目录' },
              { value: 'kb', label: '全知识库' },
            ]}
          />
          <span className="inline-flex items-center gap-1 text-[11.5px] text-muted-soft">
            <ShieldCheck className="h-3.5 w-3.5" /> 加锁、回收站与 AI 排除（含祖先继承）自动排除
          </span>
        </div>

        <div className="flex gap-2">
          <input
            type="text"
            value={question}
            onChange={(e) => setQuestion(e.target.value)}
            placeholder="输入想问知识库的问题…"
            className="ui-input flex-1"
          />
          <button type="button" disabled={busy || !question.trim()} onClick={() => void previewEvidence()} className="ui-btn ui-btn-sm shrink-0">
            {busy ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Sparkles className="h-3.5 w-3.5" />}
            1. 预览证据
          </button>
        </div>

        {evidence && (
          <div className="space-y-2 rounded-lg border border-hairline-soft bg-surface/40 p-3 text-[12.5px]">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <span className="font-medium text-ink">
                可发送证据：{evidence.evidence.length} 条（约 {evidence.total_chars} 字）
                {evidence.excluded_count > 0 && ` · 已自动排除 ${evidence.excluded_count} 篇受限笔记`}
              </span>
              {evidence.insufficient_evidence && <Pill tone="warn">证据不足</Pill>}
            </div>
            {evidence.evidence.length > 0 && (
              <div className="max-h-36 space-y-1 overflow-y-auto">
                {evidence.evidence.map((ev) => (
                  <div key={ev.evidence_id} className="rounded bg-canvas px-2.5 py-1.5">
                    <div className="font-medium text-ink">
                      [{ev.evidence_id}] {ev.note_title || '无标题'}
                    </div>
                    <div className="line-clamp-2 text-[11.5px] text-muted">{ev.snippet}</div>
                  </div>
                ))}
              </div>
            )}
            <div className="flex flex-wrap items-center justify-between gap-2 border-t border-hairline-soft pt-2">
              <label className="inline-flex cursor-pointer items-center gap-1.5 text-[12px] text-muted">
                <input type="checkbox" checked={authorized} onChange={(e) => setAuthorized(e.target.checked)} />
                <span>我已核对以上范围与证据，授权发送给已配置的 AI 模型（已发内容无法由本地撤回）</span>
              </label>
              <button
                type="button"
                disabled={busy || !authorized || evidence.insufficient_evidence}
                onClick={() => void askAI()}
                className="ui-btn ui-btn-primary ui-btn-sm"
              >
                {busy ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Send className="h-3.5 w-3.5" />}
                2. 发送提问
              </button>
            </div>
          </div>
        )}

        {answer && (
          <div className="space-y-2.5 rounded-lg border border-hairline bg-canvas p-3">
            {answer.insufficient_evidence && (
              <Notice tone="warn" icon={AlertTriangle}>
                当前授权范围内证据不足，未调用外部模型。
              </Notice>
            )}
            <div className="whitespace-pre-wrap text-[13.5px] leading-relaxed text-ink">{answer.answer}</div>
            {answer.citations.length > 0 && (
              <div className="flex flex-wrap gap-1.5 border-t border-hairline-soft pt-2">
                {answer.citations.map((c) => (
                  <button
                    key={c.evidence_id}
                    type="button"
                    onClick={() => {
                      onOpenNote(c.note_id)
                      onClose()
                    }}
                    className="inline-flex items-center gap-1 rounded border border-hairline-soft bg-surface/60 px-2 py-0.5 text-[11.5px] text-ink hover:bg-surface-strong"
                  >
                    <span>[{c.evidence_id}]</span>
                    <span className="max-w-[140px] truncate">{c.note_title || '无标题'}</span>
                    <ExternalLink className="h-3 w-3 text-muted" />
                  </button>
                ))}
              </div>
            )}
            <div className="flex flex-wrap items-center gap-2 border-t border-hairline-soft pt-2">
              <button type="button" disabled={busy} onClick={() => void saveAsNew()} className="ui-btn ui-btn-sm">
                <FilePlus2 className="h-3.5 w-3.5" /> 存为新笔记
              </button>
              {activeNote && !activeNote.locked && (
                <button type="button" disabled={busy} onClick={() => void appendToActive()} className="ui-btn ui-btn-primary ui-btn-sm">
                  <CheckCircle2 className="h-3.5 w-3.5" /> 追加到当前笔记
                </button>
              )}
              {lastUndo && (
                <button type="button" disabled={busy} onClick={() => void undoLastApply()} className="ui-btn ui-btn-sm">
                  <RotateCcw className="h-3.5 w-3.5" /> 撤销刚才写入
                </button>
              )}
              <button type="button" onClick={() => setAnswer(null)} className="ui-btn ui-btn-ghost ui-btn-sm ml-auto">
                忽略建议
              </button>
            </div>
          </div>
        )}
      </div>
    </Dialog>
  )
}
