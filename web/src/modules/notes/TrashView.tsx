import { useEffect, useState } from 'react'
import { FileText, Loader2, RotateCcw, Trash2 } from 'lucide-react'
import { useShell } from '../../shell/context'
import { Dialog } from '../../ui/forms'
import { EmptyState, Pill, Tag } from '../../ui/kit'
import { formatLocalDateTime, openNote, trashApi, type TrashBatch } from './api'

export function TrashDialog({ onClose, onChanged }: { onClose: () => void; onChanged: () => void }) {
  const { notify, confirm } = useShell()

  const [batches, setBatches] = useState<TrashBatch[] | null>(null)
  const [busy, setBusy] = useState<string>('')

  const load = () => {
    trashApi
      .list()
      .then((r) => setBatches(r.batches || []))
      .catch((e) => {
        notify(`加载回收站失败：${e.message}`, true)
        setBatches([])
      })
  }

  useEffect(() => {
    load()
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [])

  const restore = async (b: TrashBatch) => {
    setBusy(b.batch_id)
    try {
      await trashApi.restore(b.batch_id)
      notify(`已恢复「${b.title || '无标题'}」${b.count > 1 ? `（共 ${b.count} 篇）` : ''}`)
      load()
      onChanged()
    } catch (e: any) {
      notify(`恢复失败：${e.message}`, true)
    } finally {
      setBusy('')
    }
  }

  const purge = (b: TrashBatch) => {
    confirm({
      title: `彻底删除「${b.title || '无标题'}」？`,
      description: `彻底删除后将无法在回收站中恢复，并会清除关联的日程链接（本机历史版本仍会保留 7 天）。${b.count > 1 ? `包含 ${b.count} 篇子页面。` : ''}`,
      confirmLabel: '彻底删除',
      danger: true,
      onConfirm: async () => {
        setBusy(b.batch_id)
        try {
          await trashApi.purge(b.batch_id)
          notify('已彻底删除')
          load()
          onChanged()
        } catch (e: any) {
          notify(`彻底删除失败：${e.message}`, true)
        } finally {
          setBusy('')
        }
      },
    })
  }

  const emptyAll = () => {
    confirm({
      title: '清空回收站？',
      description: '回收站中的所有笔记都会被彻底删除，多端同步后其他设备上的回收站也会清空。',
      confirmLabel: '清空回收站',
      danger: true,
      onConfirm: async () => {
        setBusy('__empty__')
        try {
          const r = await trashApi.empty()
          notify(`已清空回收站（共 ${r.purged} 篇）`)
          load()
          onChanged()
        } catch (e: any) {
          notify(`清空失败：${e.message}`, true)
        } finally {
          setBusy('')
        }
      },
    })
  }

  return (
    <Dialog
      wide
      title="笔记回收站"
      description="保留 30 天后自动彻底清除 · 多端同步"
      onClose={onClose}
      footer={
        <div className="flex w-full items-center justify-between gap-2">
          <div>
            {batches && batches.length > 0 && (
              <button type="button" disabled={busy !== ''} onClick={emptyAll} className="ui-btn ui-btn-sm text-tone-error">
                <Trash2 className="h-3.5 w-3.5" /> 清空回收站
              </button>
            )}
          </div>
          <button type="button" onClick={onClose} className="ui-btn">
            关闭
          </button>
        </div>
      }
    >
      {batches === null ? (
        <div className="space-y-2">
          <div className="ui-skeleton h-16 rounded-xl" />
          <div className="ui-skeleton h-16 rounded-xl" />
        </div>
      ) : batches.length === 0 ? (
        <EmptyState icon={Trash2} title="回收站是空的" description="删除的笔记会暂存在这里 30 天，随时可以一键恢复。" />
      ) : (
        <div className="divide-y divide-hairline-soft overflow-hidden rounded-xl border border-hairline-soft bg-surface">
          {batches.map((b) => (
            <div key={b.batch_id} className="ui-row-hover flex flex-wrap items-center justify-between gap-2.5 px-3.5 py-3 sm:flex-nowrap sm:gap-3 sm:px-4 sm:py-3.5">
              <div className="min-w-0 flex-1">
                <div className="flex flex-wrap items-center gap-2">
                  {b.icon ? <span className="text-[15px]">{b.icon}</span> : <FileText className="h-4 w-4 shrink-0 text-muted" />}
                  <button
                    type="button"
                    onClick={() => {
                      onClose()
                      openNote(b.root_note_id)
                    }}
                    className="truncate text-[13px] font-medium text-ink hover:text-primary hover:underline"
                  >
                    {b.title || '无标题'}
                  </button>
                  {b.count > 1 && <Tag>含 {b.count - 1} 个子页面</Tag>}
                  {b.modified_after_delete && <Pill tone="warn">删除后有修改</Pill>}
                </div>
                <div className="mt-1 text-[12px] text-muted">
                  删除于 {formatLocalDateTime(b.deleted_at)}
                  {b.device ? ` · ${b.device}` : ''} · 剩余 {b.days_left} 天
                </div>
              </div>
              <div className="flex shrink-0 items-center gap-1.5">
                <button type="button" disabled={busy === b.batch_id} onClick={() => restore(b)} className="ui-btn ui-btn-sm">
                  {busy === b.batch_id ? <Loader2 className="h-3 w-3 animate-spin" /> : <RotateCcw className="h-3 w-3" />}
                  恢复
                </button>
                <button type="button" disabled={busy === b.batch_id} onClick={() => purge(b)} className="ui-btn ui-btn-sm text-tone-error">
                  <Trash2 className="h-3 w-3" /> 彻底删除
                </button>
              </div>
            </div>
          ))}
        </div>
      )}
    </Dialog>
  )
}
