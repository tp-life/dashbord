/** 笔记回收站按操作批次展示和恢复，同一次回收可以包含多篇不同目录的笔记。 */
import { useEffect, useState } from 'react'
import { FileText, Loader2, RotateCcw, Trash2 } from 'lucide-react'
import { useShell } from './runtime'
import { Dialog } from './runtime'
import { EmptyState, Pill, Tag } from './runtime'
import { formatLocalDateTime, openNote, trashApi, type TrashBatch } from './api'

/** 用 onClose、onChanged（无参回调）关闭弹窗和通知刷新。返回回收站元素，请求错误通过通知展示。 */
export function TrashDialog({ onClose, onChanged }: { onClose: () => void; onChanged: () => void }) {
  const { notify, confirm } = useShell()

  const [batches, setBatches] = useState<TrashBatch[] | null>(null)
  const [busy, setBusy] = useState<string>('')

  /** 无参加载回收批次，无返回值。加载失败时提示并清空旧列表，避免继续操作过期数据。 */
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

  /** 恢复 b（TrashBatch，回收批次）并刷新列表，返回 Promise<void>。失败时通知用户且保留原列表。 */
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

  /** 确认后清除 b（TrashBatch，整个回收批次）。无返回值，请求失败保留列表并提示。 */
  const purge = (b: TrashBatch) => {
    confirm({
      title: `彻底删除「${b.title || '无标题'}」？`,
      description: `彻底删除后将无法在回收站中恢复，并会清除关联的日程链接（本机历史版本仍会保留 7 天）。${b.count > 1 ? `本批次共 ${b.count} 篇，将全部删除。` : ''}`,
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

  /** 无参请求清空全部回收批次，无返回值。取消确认不发请求，清空失败时保留原列表并通知。 */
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
                  {b.count > 1 && <Tag>整批 {b.count} 篇</Tag>}
                  {b.modified_after_delete && <Pill tone="warn">删除后有修改</Pill>}
                </div>
                {b.count > 1 && <div className="mt-1 truncate text-xs text-muted">同批还有 {b.notes.filter((n) => n.id !== b.root_note_id).slice(0, 3).map((n) => n.title || '无标题').join('、')}{b.count > 4 ? ' 等' : ''}</div>}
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
