import { Dialog } from '../../ui/forms'
import type { RepeatScope } from './api'

const TEXT: Record<RepeatScope, [string, string]> = {
  one: ['仅此次', '其他重复保持不变'],
  following: ['此次及以后', '之前的重复保持不变'],
  all: ['全部重复', '包括过去的每一次'],
}

/** Asks which occurrences of a repeating event an edit, a drag or a deletion applies to. */
export function RepeatScopeDialog({
  action,
  scopes = ['one', 'following', 'all'],
  onPick,
  onClose,
}: {
  action: 'edit' | 'delete'
  scopes?: RepeatScope[]
  onPick: (scope: RepeatScope) => void
  onClose: () => void
}) {
  const del = action === 'delete'
  return (
    <Dialog
      title={del ? '删除重复日程' : '修改重复日程'}
      description={del ? '要删除哪些重复？删除后无法恢复。' : '要把修改应用到哪些重复？'}
      onClose={onClose}
      footer={
        <button type="button" onClick={onClose} className="ui-btn">
          取消
        </button>
      }
    >
      <div className="space-y-2">
        {scopes.map((s) => (
          <button
            key={s}
            type="button"
            onClick={() => onPick(s)}
            className="flex w-full flex-col rounded-lg border border-hairline px-3.5 py-2.5 text-left hover:bg-surface-strong"
          >
            <span className={`text-[13.5px] font-medium ${del ? 'text-tone-error' : 'text-ink'}`}>{TEXT[s][0]}</span>
            <span className="text-[12px] text-muted">{TEXT[s][1]}</span>
          </button>
        ))}
      </div>
    </Dialog>
  )
}
