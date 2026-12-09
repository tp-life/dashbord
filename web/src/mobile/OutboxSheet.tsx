import { CloudUpload, Loader2, RotateCw, Trash2, X } from 'lucide-react'
import { useEscape } from '../hooks/useEscape'
import { useShell } from '../shell/context'
import { ModalShell } from '../ui/modal'
import { discard, flush, useOutbox } from './outbox'

/** Header badge: how many writes wait on this device; opens the list. */
export function OutboxBadge({ onOpen }: { onOpen: () => void }) {
  const { entries, sending, authRequired } = useOutbox()
  if (!entries.length) return null
  return (
    <button
      type="button"
      onClick={onOpen}
      className="inline-flex items-center gap-1 rounded-full border border-tone-warn-line bg-tone-warn-soft px-2.5 py-0.5 text-[12px] text-tone-warn"
      aria-label={`${entries.length} 项待提交`}
    >
      {sending ? <Loader2 className="h-3 w-3 animate-spin" /> : <CloudUpload className="h-3 w-3" />}
      {authRequired ? '需重新登录' : `待提交 ${entries.length}`}
    </button>
  )
}

function ago(ts: number): string {
  const m = Math.floor((Date.now() - ts) / 60000)
  if (m < 1) return '刚刚'
  if (m < 60) return `${m} 分钟前`
  if (m < 1440) return `${Math.floor(m / 60)} 小时前`
  return `${Math.floor(m / 1440)} 天前`
}

/** Bottom sheet with the queued writes: retry now, or drop one that will never go through. */
export function OutboxSheet({ open, onClose }: { open: boolean; onClose: () => void }) {
  const { entries, sending, authRequired } = useOutbox()
  const { confirm } = useShell()
  useEscape(open, onClose)
  if (!open) return null
  return (
    <ModalShell variant="sheet" label="待提交的修改" overlayProps={{ onClick: onClose }}>
      <div
        onClick={(e) => e.stopPropagation()}
        className="max-h-[75dvh] w-full overflow-y-auto rounded-t-2xl bg-canvas px-4 pb-[calc(env(safe-area-inset-bottom)+16px)] pt-3 shadow-2xl"
      >
        <div className="mb-3 flex items-center justify-between">
          <div className="text-[16px] font-semibold text-ink">待提交 · {entries.length}</div>
          <button type="button" onClick={onClose} className="ui-btn ui-btn-ghost h-9 w-9 px-0" aria-label="关闭">
            <X className="h-5 w-5" />
          </button>
        </div>
        <p className="mb-3 text-[13px] text-muted">
          {authRequired
            ? '登录已失效：重新登录后会自动提交，内容保存在本机不会丢失。'
            : '这些内容保存在本机，联网后按顺序自动提交；重复提交不会产生重复的笔记或待办。'}
        </p>
        {entries.length === 0 ? (
          <div className="py-6 text-center text-[14px] text-muted">全部已提交</div>
        ) : (
          <ul className="ui-card divide-y divide-hairline-soft overflow-hidden">
            {entries.map((e) => (
              <li key={e.id} className="flex items-start gap-3 px-4 py-3">
                <div className="min-w-0 flex-1">
                  <div className="truncate text-[14px] text-ink">{e.label}</div>
                  <div className="mt-0.5 text-[12px] text-muted">
                    {ago(e.created_at)}
                    {e.attempts > 0 && ` · 已尝试 ${e.attempts} 次`}
                  </div>
                  {e.last_error && <div className="mt-0.5 break-words text-[12px] text-tone-error">{e.last_error}</div>}
                </div>
                <button
                  type="button"
                  onClick={() => {
                    onClose()
                    confirm({
                      title: '丢弃这条内容？',
                      description: `「${e.label}」将不会提交，本机保存的内容也会删除。`,
                      confirmLabel: '丢弃',
                      danger: true,
                      onConfirm: () => discard(e.id),
                    })
                  }}
                  className="ui-btn ui-btn-ghost h-9 w-9 shrink-0 px-0 text-muted"
                  aria-label={`丢弃 ${e.label}`}
                >
                  <Trash2 className="h-4 w-4" />
                </button>
              </li>
            ))}
          </ul>
        )}
        {entries.length > 0 && (
          <button type="button" onClick={() => void flush()} disabled={sending} className="ui-btn ui-btn-primary mt-4 h-11 w-full justify-center">
            {sending ? <Loader2 className="h-4 w-4 animate-spin" /> : <RotateCw className="h-4 w-4" />}
            立即重试
          </button>
        )}
      </div>
    </ModalShell>
  )
}
