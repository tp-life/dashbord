import type { ReactNode } from 'react'
import { Loader2, X } from 'lucide-react'
import { useFormGuard } from '../hooks/useFormGuard'

export function Switch({
  checked,
  onChange,
  busy,
  disabled,
  label,
}: {
  checked: boolean
  onChange: (v: boolean) => void
  busy?: boolean
  disabled?: boolean
  label: string
}) {
  return (
    <button
      type="button"
      role="switch"
      aria-checked={checked}
      aria-label={label}
      disabled={busy || disabled}
      onClick={() => onChange(!checked)}
      className={`relative inline-flex h-5 w-9 shrink-0 items-center rounded-full transition-colors duration-[var(--duration-base)] disabled:opacity-50 ${
        checked ? 'bg-primary' : 'bg-hairline-strong'
      }`}
    >
      {busy ? (
        <Loader2 className="absolute left-1/2 h-3 w-3 -translate-x-1/2 animate-spin text-white" />
      ) : (
        <span
          className={`inline-block h-4 w-4 rounded-full bg-white shadow-sm transition-transform duration-[var(--duration-base)] ease-[var(--ease-out)] ${
            checked ? 'translate-x-[18px]' : 'translate-x-0.5'
          }`}
        />
      )}
    </button>
  )
}

/** One setting: title + explanation on the left, control on the right. */
export function SettingRow({ title, description, children }: { title: ReactNode; description?: ReactNode; children?: ReactNode }) {
  return (
    <div className="flex items-center justify-between gap-6 py-3.5">
      <div className="min-w-0">
        <div className="text-[13px] font-medium text-ink">{title}</div>
        {description && <div className="mt-0.5 text-[12px] leading-relaxed text-muted">{description}</div>}
      </div>
      {children && <div className="flex shrink-0 items-center gap-2">{children}</div>}
    </div>
  )
}

export function Field({ label, hint, children, className = '' }: { label: string; hint?: ReactNode; children: ReactNode; className?: string }) {
  return (
    <label className={`block ${className}`}>
      <span className="ui-label">{label}</span>
      {children}
      {hint && <span className="mt-1.5 block text-[12px] leading-relaxed text-muted">{hint}</span>}
    </label>
  )
}

/** Form dialog in the page-kit style. */
export function Dialog({
  title,
  description,
  onClose,
  children,
  footer,
  wide,
}: {
  title: string
  description?: ReactNode
  onClose: () => void
  children: ReactNode
  footer?: ReactNode
  /** true: medium width; 'xl': extra wide (multi-column pickers). */
  wide?: boolean | 'xl'
}) {
  const form = useFormGuard(true, onClose)
  return (
    <div className="ui-overlay fixed inset-0 z-50 flex items-center justify-center p-4" onMouseDown={(e) => e.target === e.currentTarget && form.requestClose()} {...form.formProps}>
      <div role="dialog" aria-modal="true" aria-label={title} className={`flex max-h-[88vh] w-full flex-col overflow-hidden rounded-[10px] bg-canvas shadow-2xl ${wide === 'xl' ? 'max-w-4xl' : wide ? 'max-w-2xl' : 'max-w-lg'}`}>
        <div className="flex items-start justify-between gap-4 px-6 pb-2 pt-5">
          <div className="min-w-0">
            <h2 className="text-base font-semibold text-ink">{title}</h2>
            {description && <p className="mt-1 text-[13px] leading-relaxed text-muted">{description}</p>}
          </div>
          <button type="button" aria-label="关闭" onClick={onClose} className="ui-icon-btn -mr-2 -mt-1 shrink-0">
            <X className="h-4 w-4" />
          </button>
        </div>
        <div className="min-h-0 flex-1 space-y-4 overflow-y-auto px-6 py-4">{children}</div>
        {footer && <div className="flex justify-end gap-2 border-t border-hairline-soft bg-surface px-6 py-3">{footer}</div>}
      </div>
    </div>
  )
}
