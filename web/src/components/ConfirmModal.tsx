import { useEffect, useState } from 'react'
import { AlertTriangle, Loader2, X } from 'lucide-react'
import { useEscape } from '../hooks/useEscape'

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

export function ConfirmModal({ state, onClose }: Props) {
  const [checked, setChecked] = useState<Record<string, boolean>>({})
  const [busy, setBusy] = useState(false)

  useEffect(() => {
    if (!state) return
    const init: Record<string, boolean> = {}
    for (const opt of state.options || []) {
      init[opt.id] = Boolean(opt.defaultChecked)
    }
    setChecked(init)
    setBusy(false)
  }, [state])

  useEscape(Boolean(state) && !busy, onClose)

  if (!state) return null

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
    <div className="fixed inset-0 z-[70] flex items-center justify-center bg-slate-900/70 p-4 backdrop-blur-sm">
      <div className="w-full max-w-md overflow-hidden rounded-xl border border-slate-700 bg-slate-900 shadow-2xl">
        <div className="flex items-center justify-between border-b border-slate-800 px-5 py-3.5">
          <div className="flex items-center gap-2 font-semibold text-slate-100">
            <AlertTriangle className={`h-4 w-4 ${state.danger !== false ? 'text-rose-400' : 'text-amber-400'}`} />
            <span>{state.title}</span>
          </div>
          <button
            type="button"
            disabled={busy}
            onClick={onClose}
            className="rounded-lg p-1 text-slate-400 hover:bg-slate-800 hover:text-slate-100"
          >
            <X className="h-4 w-4" />
          </button>
        </div>

        <div className="space-y-3.5 p-5 text-xs">
          <p className="leading-relaxed text-slate-300">{state.description}</p>

          {state.impactItems && state.impactItems.length > 0 && (
            <div className="rounded-lg border border-amber-500/25 bg-amber-500/10 p-3 text-[12px] text-amber-200">
              <div className="mb-1 font-medium">{state.impactTitle || '受影响关联项'}：</div>
              <ul className="list-inside list-disc space-y-0.5 font-mono text-amber-200/90">
                {state.impactItems.map((it, idx) => (
                  <li key={idx} className="truncate">
                    {it}
                  </li>
                ))}
              </ul>
            </div>
          )}

          {state.options && state.options.length > 0 && (
            <div className="space-y-2 rounded-lg border border-slate-800 bg-slate-950/70 p-3">
              {state.options.map((opt) => (
                <label key={opt.id} className="flex cursor-pointer items-start gap-2.5">
                  <input
                    type="checkbox"
                    disabled={busy}
                    checked={Boolean(checked[opt.id])}
                    onChange={(e) => setChecked((prev) => ({ ...prev, [opt.id]: e.target.checked }))}
                    className={`mt-0.5 ${opt.danger ? 'accent-rose-500' : 'accent-indigo-500'}`}
                  />
                  <div>
                    <div className={`font-medium ${opt.danger ? 'text-rose-300' : 'text-slate-200'}`}>{opt.label}</div>
                    {opt.hint && <div className="mt-0.5 text-[12px] text-slate-500">{opt.hint}</div>}
                  </div>
                </label>
              ))}
            </div>
          )}
        </div>

        <div className="flex justify-end gap-2 border-t border-slate-800 bg-slate-950/60 px-5 py-3">
          <button
            type="button"
            disabled={busy}
            onClick={onClose}
            className="inline-flex h-9 items-center rounded-lg px-3.5 text-xs text-slate-400 hover:bg-slate-800"
          >
            取消 (ESC)
          </button>
          <button
            type="button"
            disabled={busy}
            onClick={runConfirm}
            className={`inline-flex h-9 items-center gap-1.5 rounded-lg px-4 text-xs font-medium text-white shadow disabled:opacity-50 ${
              state.danger !== false ? 'bg-rose-600 hover:bg-rose-500' : 'bg-indigo-600 hover:bg-indigo-500'
            }`}
          >
            {busy && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
            {state.confirmLabel || '确认执行'}
          </button>
        </div>
      </div>
    </div>
  )
}
