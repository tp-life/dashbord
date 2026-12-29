import { useCallback, useEffect, useState } from 'react'
import { Archive, ArrowRightLeft, CheckCircle2, ExternalLink, FileOutput, Inbox, Loader2, Plus, RotateCcw } from 'lucide-react'
import { Dialog, Pill, Segmented, useShell } from './runtime'
import { capturesApi, type CaptureItem } from './api'

/**
 * 统一收件箱弹窗（Phase 4）：
 * - 汇总闪记、快速笔记与手动加入的待整理条目，不复制第二份原文；
 * - 支持独立整理单条闪记：提取为新篇（默认保留原文）、显式移动（原位留链接）、标记完成、归档、撤销/重新入箱。
 */
export function InboxDialog({
  open,
  onClose,
  onOpenNote,
  onMutated,
}: {
  open: boolean
  onClose: () => void
  onOpenNote: (noteId: string) => void
  onMutated?: () => void
}) {
  const { notify } = useShell()
  const [status, setStatus] = useState<'pending' | 'done' | 'archived' | 'all'>('pending')
  const [items, setItems] = useState<CaptureItem[] | null>(null)
  const [busyId, setBusyId] = useState('')
  const [quickFlash, setQuickFlash] = useState('')
  const [adding, setAdding] = useState(false)

  const load = useCallback(async () => {
    try {
      setItems(await capturesApi.list(status))
    } catch (e: any) {
      notify('加载收件箱失败：' + e.message, true)
      setItems([])
    }
  }, [status, notify])

  useEffect(() => {
    if (open) void load()
  }, [open, load])

  const addFlash = async (e: React.FormEvent) => {
    e.preventDefault()
    if (!quickFlash.trim() || adding) return
    setAdding(true)
    try {
      await capturesApi.create({ mode: 'flash', source: 'flash', content: quickFlash.trim() })
      setQuickFlash('')
      notify('已记入今日每日笔记并加入收件箱')
      await load()
      onMutated?.()
    } catch (err: any) {
      notify('闪记失败：' + err.message, true)
    } finally {
      setAdding(false)
    }
  }

  const runAction = async (
    item: CaptureItem,
    action: 'extract' | 'move' | 'done' | 'archive' | 'reopen',
    targetTitle?: string,
  ) => {
    setBusyId(item.id)
    try {
      const r = await capturesApi.organize(item.id, {
        action_kind: action,
        target_title: targetTitle || item.source_title || (item.snippet || '').slice(0, 24) || '整理笔记',
      })
      notify(r.action.result_summary || '整理完成')
      await load()
      onMutated?.()
    } catch (e: any) {
      notify('操作失败：' + e.message, true)
    } finally {
      setBusyId('')
    }
  }

  return (
    <Dialog open={open} onClose={onClose} title="收件箱与闪记整理" wide>
      <div className="space-y-3">
        <form onSubmit={addFlash} className="flex gap-2">
          <input
            type="text"
            value={quickFlash}
            onChange={(e) => setQuickFlash(e.target.value)}
            placeholder="记一条闪记…（自动追加到今日每日笔记并附带独立段落锚点）"
            className="ui-input flex-1"
          />
          <button type="submit" disabled={adding || !quickFlash.trim()} className="ui-btn ui-btn-primary ui-btn-sm shrink-0">
            {adding ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Plus className="h-3.5 w-3.5" />}
            记闪记
          </button>
        </form>

        <div className="flex items-center justify-between gap-2">
          <Segmented<'pending' | 'done' | 'archived' | 'all'>
            value={status}
            onChange={setStatus}
            options={[
              { value: 'pending', label: '待整理' },
              { value: 'done', label: '已整理' },
              { value: 'archived', label: '已归档' },
              { value: 'all', label: '全部' },
            ]}
          />
          <span className="text-[12px] text-muted-soft">
            提取默认保留原文；移动将原文替换为链接
          </span>
        </div>

        <div className="max-h-[54vh] space-y-2 overflow-y-auto">
          {items === null ? (
            <div className="flex items-center justify-center py-12 text-muted">
              <Loader2 className="h-5 w-5 animate-spin" />
            </div>
          ) : items.length === 0 ? (
            <div className="flex flex-col items-center justify-center gap-2 py-12 text-[13px] text-muted-soft">
              <Inbox className="h-6 w-6 opacity-50" />
              <span>当前筛选下暂无收件箱条目</span>
            </div>
          ) : (
            items.map((it) => {
              const busy = busyId === it.id
              return (
                <div key={it.id} className="rounded-lg border border-hairline-soft bg-surface/40 p-3">
                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <div className="flex min-w-0 items-center gap-1.5 text-[12px] text-muted">
                      <Pill tone={it.status === 'pending' ? 'info' : 'neutral'}>
                        {it.status === 'pending' ? '待整理' : it.status === 'done' ? '已整理' : '已归档'}
                      </Pill>
                      {it.captured_date && <span>{it.captured_date}</span>}
                      <span>·</span>
                      <button
                        type="button"
                        onClick={() => {
                          onOpenNote(it.note_id)
                          onClose()
                        }}
                        className="inline-flex items-center gap-1 truncate font-medium text-ink hover:underline"
                      >
                        {it.note_title || '原笔记'}
                        <ExternalLink className="h-3 w-3 shrink-0 text-muted" />
                      </button>
                    </div>
                    <div className="flex flex-wrap items-center gap-1">
                      {it.status === 'pending' ? (
                        <>
                          <button type="button" disabled={busy} onClick={() => void runAction(it, 'extract')} className="ui-btn ui-btn-sm" title="提取为新笔记（保留原文）">
                            <FileOutput className="h-3.5 w-3.5" /> 提取
                          </button>
                          <button type="button" disabled={busy} onClick={() => void runAction(it, 'move')} className="ui-btn ui-btn-sm" title="移动到新笔记（原位留链接）">
                            <ArrowRightLeft className="h-3.5 w-3.5" /> 移动
                          </button>
                          <button type="button" disabled={busy} onClick={() => void runAction(it, 'done')} className="ui-btn ui-btn-ghost ui-btn-sm" title="标记已整理">
                            <CheckCircle2 className="h-3.5 w-3.5" /> 完成
                          </button>
                          <button type="button" disabled={busy} onClick={() => void runAction(it, 'archive')} className="ui-btn ui-btn-ghost ui-btn-sm" title="归档">
                            <Archive className="h-3.5 w-3.5" />
                          </button>
                        </>
                      ) : (
                        <button type="button" disabled={busy} onClick={() => void runAction(it, 'reopen')} className="ui-btn ui-btn-sm">
                          <RotateCcw className="h-3.5 w-3.5" /> 重新放入收件箱
                        </button>
                      )}
                    </div>
                  </div>
                  <div className="mt-2 text-[13px] leading-relaxed text-ink">
                    {it.locked ? '🔒 来源笔记已加密' : it.snippet || '（无预览文本）'}
                  </div>
                  {it.actions && it.actions.length > 0 && (
                    <div className="mt-2 flex flex-wrap gap-1.5 border-t border-hairline-soft pt-1.5 text-[11.5px] text-muted">
                      {it.actions.slice(0, 3).map((act) => (
                        <span key={act.id} className="inline-flex items-center gap-1 rounded bg-surface-strong px-1.5 py-0.5">
                          {act.result_summary || act.action_kind}
                          {act.target_note_id && (
                            <button
                              type="button"
                              onClick={() => {
                                onOpenNote(act.target_note_id!)
                                onClose()
                              }}
                              className="text-primary hover:underline"
                            >
                              打开
                            </button>
                          )}
                        </span>
                      ))}
                    </div>
                  )}
                </div>
              )
            })
          )}
        </div>
      </div>
    </Dialog>
  )
}
