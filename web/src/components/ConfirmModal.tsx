import { useEffect, useRef, useState } from 'react'
import { AlertTriangle, Info, Loader2, X } from 'lucide-react'
import { useEscape } from '../hooks/useEscape'
import { useLatest, usePresence } from '../shell/motion'

export interface ConfirmOption {
  id: string
  label: string
  hint?: string
  defaultChecked?: boolean
  danger?: boolean
}

export interface ConfirmState {
  title: string
  description: string
  impactItems?: string[]
  /** Heading of impactItems (default 受影响关联项). */
  impactTitle?: string
  options?: ConfirmOption[]
  confirmLabel?: string
  danger?: boolean
  onConfirm: (checked: Record<string, boolean>) => Promise<void> | void
}

interface Props {
  state: ConfirmState | null
  onClose: () => void
}

export function ConfirmModal({ state: live, onClose }: Props) {
  const [checked, setChecked] = useState<Record<string, boolean>>({})
  const [busy, setBusy] = useState(false)
  // Keep showing the last state while the dialog animates out.
  const state = useLatest(live)
  const { mounted, state: phase } = usePresence(Boolean(live), 140)
  const confirmRef = useRef<HTMLButtonElement | null>(null)
  const cancelRef = useRef<HTMLButtonElement | null>(null)

  useEffect(() => {
    if (!live) return
    const init: Record<string, boolean> = {}
    for (const opt of live.options || []) {
      init[opt.id] = Boolean(opt.defaultChecked)
    }
    setChecked(init)
    setBusy(false)
    // Focus the safe choice: Cancel for destructive actions, Confirm otherwise. Restore focus on close.
    const prev = document.activeElement as HTMLElement | null
    const t = setTimeout(() => (live.danger !== false ? cancelRef.current : confirmRef.current)?.focus(), 30)
    return () => {
      clearTimeout(t)
      prev?.focus?.()
    }
  }, [live])

  useEscape(Boolean(live) && !busy, onClose)

  if (!mounted || !state) return null

  const danger = state.danger !== false
  const runConfirm = async () => {
    setBusy(true)
    try {
      await state.onConfirm(checked)
      onClose()
    } finally {
      setBusy(false)
    }
  }

  return (
    <div data-state={phase} className="ui-overlay fixed inset-0 z-[70] flex items-center justify-center p-4" onMouseDown={(e) => e.target === e.currentTarget && !busy && onClose()}>
      <div role="alertdialog" aria-modal="true" aria-labelledby="confirm-title" className="w-full max-w-[440px] overflow-hidden rounded-2xl border border-hairline bg-canvas shadow-2xl">
        <div className="flex items-start gap-3 px-5 pb-1 pt-5">
          <span className={`mt-0.5 flex h-8 w-8 shrink-0 items-center justify-center rounded-full ${danger ? 'bg-tone-error-soft text-tone-error' : 'bg-primary-soft text-primary'}`}>
            {danger ? <AlertTriangle className="h-4 w-4" /> : <Info className="h-4 w-4" />}
          </span>
          <div className="min-w-0 flex-1">
            <h2 id="confirm-title" className="text-[15px] leading-6">
              {state.title}
            </h2>
            <p className="mt-1 text-[13px] leading-relaxed text-body">{state.description}</p>
          </div>
          <button type="button" disabled={busy} onClick={onClose} aria-label="关闭" className="ui-icon-btn -mr-1.5 -mt-1 h-7 w-7">
            <X className="h-4 w-4" />
          </button>
        </div>

        <div className="space-y-3 px-5 pb-5 pl-16 pt-3 text-[13px]">
          {state.impactItems && state.impactItems.length > 0 && (
            <div className="rounded-md border border-hairline bg-surface px-3 py-2.5">
              <div className="ui-eyebrow mb-1.5">{state.impactTitle || '受影响关联项'}</div>
              <ul className="space-y-1 font-mono text-[12px] text-body">
                {state.impactItems.map((it, idx) => (
                  <li key={idx} className="flex items-center gap-2 truncate">
                    <span className="h-1 w-1 shrink-0 rounded-full bg-muted-soft" />
                    <span className="truncate">{it}</span>
                  </li>
                ))}
              </ul>
            </div>
          )}

          {state.options && state.options.length > 0 && (
            <div className="space-y-1">
              {state.options.map((opt) => (
                <label key={opt.id} className="-mx-2 flex cursor-pointer items-start gap-2.5 rounded-md px-2 py-1.5 hover:bg-surface">
                  <input
                    type="checkbox"
                    disabled={busy}
                    checked={Boolean(checked[opt.id])}
                    onChange={(e) => setChecked((prev) => ({ ...prev, [opt.id]: e.target.checked }))}
                    className={`mt-[3px] h-3.5 w-3.5 ${opt.danger ? 'accent-[var(--color-tone-error)]' : ''}`}
                  />
                  <div>
                    <div className={`font-medium ${opt.danger ? 'text-tone-error' : 'text-ink'}`}>{opt.label}</div>
                    {opt.hint && <div className="mt-0.5 text-[12px] text-muted">{opt.hint}</div>}
                  </div>
                </label>
              ))}
            </div>
          )}
        </div>

        <div className="flex justify-end gap-2 border-t border-hairline bg-surface px-5 py-3">
          <button ref={cancelRef} type="button" disabled={busy} onClick={onClose} className="ui-btn">
            取消
          </button>
          <button ref={confirmRef} type="button" disabled={busy} onClick={runConfirm} className={`ui-btn ${danger ? 'ui-btn-danger' : 'ui-btn-primary'}`}>
            {busy && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
            {state.confirmLabel || '确认执行'}
          </button>
        </div>
      </div>
    </div>
  )
}
