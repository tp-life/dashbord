import { useCallback, useEffect, useState } from 'react'
import { RotateCcw, Trash2 } from 'lucide-react'
import { EmptyState, Pill } from '@workbench/ui'
import { useLiveEvent, useShell } from './runtime'
import { v2Api, type RecycleBinItem } from './api'

const KIND_LABEL: Record<RecycleBinItem['entity_type'], string> = {
  todo: '待办',
  event: '日程',
  goal: '目标',
  time_block: '时间块',
}

/** 30 天跨端同步回收站视图（Q46）：支持单项/整批恢复与彻底删除。 */
export function RecycleBinView({ active, onChanged }: { active: boolean; onChanged: () => void }) {
  const { notify, confirm } = useShell()
  const [items, setItems] = useState<RecycleBinItem[] | null>(null)
  const [retentionDays, setRetentionDays] = useState(30)

  const load = useCallback(async () => {
    try {
      const res = await v2Api.listRecycleBin()
      setItems(res.items || [])
      setRetentionDays(res.retention_days || 30)
    } catch {
      setItems([])
    }
  }, [])

  useEffect(() => {
    if (active) void load()
  }, [active, load])

  useLiveEvent((m) => {
    if (active && (m.type === 'schedule.changed' || m.type === 'todos.changed')) void load()
  })

  const restoreOne = async (it: RecycleBinItem) => {
    try {
      await v2Api.restoreRecycle({ entity_type: it.entity_type, entity_id: it.entity_id })
      notify(`已恢复「${it.title}」`)
      void load()
      onChanged()
    } catch (e: any) {
      notify('恢复失败：' + e.message, true)
    }
  }

  const restoreBatch = async (batchId: string) => {
    try {
      const res = await v2Api.restoreRecycle({ batch_id: batchId })
      notify(`已整批恢复 ${res.restored} 条记录`)
      void load()
      onChanged()
    } catch (e: any) {
      notify('整批恢复失败：' + e.message, true)
    }
  }

  const purgeOne = (it: RecycleBinItem) => {
    confirm({
      title: `彻底删除「${it.title}」？`,
      description: '彻底删除将向其他设备发送删除标记，无法再恢复。',
      confirmLabel: '彻底删除',
      danger: true,
      onConfirm: async () => {
        try {
          await v2Api.purgeRecycle(it.entity_type, it.entity_id)
          notify('已彻底删除')
          void load()
          onChanged()
        } catch (e: any) {
          notify('彻底删除失败：' + e.message, true)
        }
      },
    })
  }

  return (
    <div className="space-y-4">
      <div className="ui-card flex flex-wrap items-center justify-between gap-2 p-3 text-[12.5px] text-muted">
        <span>回收站内容随日程模块跨端同步，默认保留 {retentionDays} 天。恢复记录不会自动重新打开已完成的任务。</span>
        <button
          type="button"
          className="ui-btn ui-btn-sm"
          onClick={async () => {
            const res = await v2Api.purgeExpired()
            notify(res.purged > 0 ? `已清理 ${res.purged} 条过期记录` : '没有超过保留期的记录')
            void load()
          }}
        >
          清理过期项
        </button>
      </div>

      {items === null ? (
        <div className="ui-card p-5 text-[13px] text-muted">正在加载回收站…</div>
      ) : items.length === 0 ? (
        <EmptyState icon={Trash2} title="回收站为空" description="被删除的待办、日程、目标与时间块会在这里保留 30 天。" />
      ) : (
        <div className="ui-card divide-y divide-hairline-soft p-1.5">
          {items.map((it) => (
            <div key={`${it.entity_type}:${it.entity_id}`} className="flex flex-wrap items-center justify-between gap-2 px-2.5 py-2">
              <div className="min-w-0 flex-1">
                <div className="flex items-center gap-2">
                  <Pill tone="info" label={KIND_LABEL[it.entity_type] || it.entity_type} />
                  <span className="truncate text-[13.5px] font-medium text-ink">{it.title}</span>
                </div>
                <div className="mt-0.5 text-[11.5px] text-muted">
                  剩余保留 {it.days_left} 天 · 删除于 {new Date(it.deleted_at).toLocaleString('zh-CN', { hour12: false })}
                </div>
              </div>
              <div className="flex items-center gap-1.5">
                {it.delete_batch_id && (
                  <button type="button" className="ui-btn ui-btn-sm" onClick={() => void restoreBatch(it.delete_batch_id!)}>
                    整批恢复
                  </button>
                )}
                <button type="button" className="ui-btn ui-btn-sm ui-btn-primary" onClick={() => void restoreOne(it)}>
                  <RotateCcw className="h-3.5 w-3.5" /> 恢复
                </button>
                <button type="button" className="ui-btn ui-btn-sm hover:text-tone-error" onClick={() => purgeOne(it)}>
                  彻底删除
                </button>
              </div>
            </div>
          ))}
        </div>
      )}
    </div>
  )
}
