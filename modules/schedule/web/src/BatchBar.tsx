import { CheckCircle2, Trash2, X } from 'lucide-react'
import { useState } from 'react'
import { api, useShell } from './runtime'
import { TODO_PRIORITY_LABEL, todoApi, type ScheduleTodo, type TodoList } from './api'
import { addDays, fromInputs, startOfDay } from './dates'
import { moveToDay, patchTodos } from './postpone'

/** Actions on the selected todos; shown at the bottom of the list while selecting. */
export function BatchBar({
  todos,
  total,
  lists,
  onSelectAll,
  onChanged,
  onClose,
}: {
  todos: ScheduleTodo[]
  total: number
  lists: TodoList[]
  onSelectAll: () => void
  onChanged: () => void
  onClose: () => void
}) {
  const { notify, confirm } = useShell()
  const [busy, setBusy] = useState(false)
  const [date, setDate] = useState('')
  const picked = fromInputs(date)
  const n = todos.length

  const run = async (text: string, fn: () => Promise<(() => Promise<unknown>) | void>) => {
    setBusy(true)
    try {
      const undo = await fn()
      notify(
        text,
        undo
          ? {
              actionLabel: '撤销',
              onClick: () => {
                undo().then(onChanged, (e: any) => notify('撤销失败：' + e.message, true))
              },
            }
          : undefined,
      )
      onClose()
      onChanged()
    } catch (e: any) {
      notify('批量操作失败：' + e.message, true)
    } finally {
      setBusy(false)
    }
  }
  const toDay = (day: Date, label: string) => run(`已将 ${n} 条待办改到${label}`, () => patchTodos(todos, (t) => moveToDay(t, day)))
  const today = startOfDay(new Date())
  const off = busy || n === 0

  return (
    <div className="ui-card sticky bottom-3 z-20 flex flex-wrap items-center gap-1.5 px-3 py-2 text-[12.5px] !shadow-lg" role="toolbar" aria-label="批量操作">
      <span className="mr-1 font-medium text-ink">已选 {n} 条</span>
      {n < total && (
        <button type="button" className="ui-btn ui-btn-sm ui-btn-ghost" onClick={onSelectAll}>
          全选 {total} 条
        </button>
      )}
      <button
        type="button"
        disabled={off}
        className="ui-btn ui-btn-sm"
        onClick={() =>
          void run(`已完成 ${n} 条待办`, async () => {
            const r = await todoApi.batch('complete', todos.map((t) => t.id))
            return () => todoApi.batch('reopen', r.ids || [])
          })
        }
      >
        <CheckCircle2 className="h-3.5 w-3.5" /> 完成
      </button>
      <button type="button" disabled={off} className="ui-btn ui-btn-sm" onClick={() => void toDay(today, '今天')}>
        今天
      </button>
      <button type="button" disabled={off} className="ui-btn ui-btn-sm" onClick={() => void toDay(addDays(today, 1), '明天')}>
        明天
      </button>
      <input
        type="date"
        disabled={off}
        aria-label="改到指定日期"
        className="ui-input h-7 w-[128px] text-[12px]"
        value={date}
        onChange={(e) => setDate(e.target.value)}
      />
      {picked && (
        <button type="button" disabled={off} className="ui-btn ui-btn-sm" onClick={() => void toDay(picked, ` ${picked.getMonth() + 1}月${picked.getDate()}日`)}>
          改到这天
        </button>
      )}
      <select
        value=""
        disabled={off}
        aria-label="改优先级"
        className="ui-select-sm w-auto"
        onChange={(e) => {
          const p = +e.target.value
          void run(`已将 ${n} 条待办的优先级改为「${TODO_PRIORITY_LABEL[p]}」`, () => patchTodos(todos, (t) => ({ id: t.id, priority: p })))
        }}
      >
        <option value="" disabled>
          优先级
        </option>
        {[3, 2, 1, 0].map((p) => (
          <option key={p} value={p}>
            {TODO_PRIORITY_LABEL[p]}
          </option>
        ))}
      </select>
      <select
        value="-"
        disabled={off}
        aria-label="移到清单"
        className="ui-select-sm w-auto max-w-36"
        onChange={(e) => {
          const id = e.target.value
          const name = lists.find((l) => l.id === id)?.name || '收集箱'
          void run(`已将 ${n} 条待办移到「${name}」`, () => patchTodos(todos, (t) => ({ id: t.id, list_id: id })))
        }}
      >
        <option value="-" disabled>
          移到清单
        </option>
        <option value="">收集箱</option>
        {lists.map((l) => (
          <option key={l.id} value={l.id}>
            {l.name}
          </option>
        ))}
      </select>
      <button
        type="button"
        disabled={off}
        className="ui-btn ui-btn-sm hover:!text-tone-error"
        onClick={() =>
          confirm({
            title: `移入回收站（${n} 条待办）？`,
            description: '选中待办及其关联时间块将移入回收站保留 30 天，期间可随时跨端恢复。',
            confirmLabel: '移入回收站',
            danger: true,
            onConfirm: async () => {
              setBusy(true)
              try {
                const res = await api<{ deleted: number; batch_id: string }>('/api/schedule/recycle-bin/soft-delete', {
                  method: 'POST',
                  body: JSON.stringify({ todo_ids: todos.map((t) => t.id) }),
                })
                notify(`已将 ${res.deleted} 条待办移入回收站（保留 30 天）`, {
                  actionLabel: '撤销',
                  onClick: () => {
                    void api('/api/schedule/recycle-bin/restore', {
                      method: 'POST',
                      body: JSON.stringify({ batch_id: res.batch_id }),
                    }).then(() => {
                      notify('已从回收站恢复')
                      onChanged()
                    })
                  },
                })
                onChanged()
                onClose()
              } catch (e: any) {
                notify('移入回收站失败：' + e.message, true)
              } finally {
                setBusy(false)
              }
            },
          })
        }
      >
        <Trash2 className="h-3.5 w-3.5" /> 移入回收站
      </button>
      <button type="button" className="ui-icon-btn ml-auto h-7 w-7" onClick={onClose} aria-label="退出多选" title="退出多选">
        <X className="h-4 w-4" />
      </button>
    </div>
  )
}
