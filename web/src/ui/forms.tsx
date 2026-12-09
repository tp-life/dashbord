import { useId, useRef, type ReactNode } from 'react'
import { createPortal } from 'react-dom'
import { Loader2, X } from 'lucide-react'
import { useFormGuard } from '../hooks/useFormGuard'
import { usePresence } from '../shell/motion'
import { useFocusTrap } from './modal'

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
      className={`group relative inline-flex h-[22px] w-10 shrink-0 items-center rounded-full shadow-[inset_0_1px_2px_rgb(15_23_42/0.14)] transition-[background-color,box-shadow,transform] duration-[var(--duration-base)] active:scale-[0.95] disabled:opacity-50 ${
        checked ? 'bg-primary' : 'bg-hairline-strong'
      }`}
    >
      {busy ? (
        <Loader2 className="absolute left-1/2 h-3 w-3 -translate-x-1/2 animate-spin text-white" />
      ) : (
        <span
          className={`inline-block h-[18px] w-[18px] rounded-full bg-white shadow-sm transition-[transform,width] duration-[var(--duration-base)] ease-[var(--ease-spring-snappy)] group-active:w-[20px] ${
            checked ? 'translate-x-[20px] group-active:translate-x-[18px]' : 'translate-x-0.5'
          }`}
        />
      )}
    </button>
  )
}

/** One setting: title + explanation on the left, control on the right. */
export function SettingRow({ title, description, children }: { title: ReactNode; description?: ReactNode; children?: ReactNode }) {
  return (
    <div className="flex flex-col gap-3 py-3.5 sm:flex-row sm:items-center sm:justify-between sm:gap-6">
      <div className="min-w-0">
        <div className="text-[13px] font-medium text-ink">{title}</div>
        {description && <div className="mt-0.5 text-[12px] leading-relaxed text-muted">{description}</div>}
      </div>
      {children && <div className="flex shrink-0 flex-wrap items-center gap-2">{children}</div>}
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

/** Form dialog in the page-kit style. Supports optional `open` prop for exit presence animation. */
export function Dialog({
  open = true,
  title,
  description,
  onClose,
  children,
  footer,
  wide,
  mobileFullscreen,
}: {
  open?: boolean
  title: string
  description?: ReactNode
  onClose: () => void
  children: ReactNode
  footer?: ReactNode
  /** true: medium width; 'xl': extra wide (multi-column pickers). */
  wide?: boolean | 'xl'
  /** On phone viewports (< 640px), expand into a full-screen editor sheet for comfortable form editing. */
  mobileFullscreen?: boolean
}) {
  const { mounted, state } = usePresence(open, 140)
  const form = useFormGuard(open, onClose)
  const overlayRef = useRef<HTMLDivElement | null>(null)
  useFocusTrap(overlayRef, open)
  if (!mounted) return null
  return createPortal(
    <div
      ref={overlayRef}
      data-state={state}
      className={`ui-overlay fixed inset-0 z-50 flex items-center justify-center ${mobileFullscreen ? 'p-0 sm:p-4' : 'p-2.5 sm:p-4'}`}
      onMouseDown={(e) => e.target === e.currentTarget && form.requestClose()}
      {...form.formProps}
    >
      <div
        role="dialog"
        aria-modal="true"
        aria-label={title}
        className={`flex w-full flex-col overflow-hidden bg-canvas shadow-2xl ${
          mobileFullscreen
            ? `h-[100dvh] max-h-none rounded-none border-0 sm:h-auto sm:max-h-[88dvh] sm:rounded-2xl sm:border sm:border-hairline ${wide === 'xl' ? 'sm:max-w-4xl' : wide ? 'sm:max-w-2xl' : 'sm:max-w-lg'}`
            : `max-h-[92dvh] rounded-2xl border border-hairline sm:max-h-[88dvh] ${wide === 'xl' ? 'max-w-4xl' : wide ? 'max-w-2xl' : 'max-w-lg'}`
        }`}
      >
        <div
          className={`flex items-start justify-between gap-3 px-4 pb-2 sm:gap-4 sm:px-6 sm:pt-5 ${
            mobileFullscreen ? 'border-b border-hairline-soft pb-3 pt-[calc(0.875rem+env(safe-area-inset-top))] sm:border-b-0 sm:pb-2' : 'pt-4'
          }`}
        >
          <div className="min-w-0">
            <h2 className="text-base font-semibold text-ink">{title}</h2>
            {description && <p className="mt-1 text-[13px] leading-relaxed text-muted">{description}</p>}
          </div>
          <button type="button" aria-label="关闭" onClick={onClose} className="ui-icon-btn -mr-1.5 -mt-1 shrink-0 sm:-mr-2">
            <X className="h-4 w-4" />
          </button>
        </div>
        <div className="min-h-0 flex-1 space-y-4 overflow-y-auto px-4 py-3.5 sm:px-6 sm:py-4">{children}</div>
        {footer && (
          <div className="flex flex-wrap items-center justify-end gap-2 border-t border-hairline-soft bg-surface px-4 py-3 pb-[calc(0.75rem+env(safe-area-inset-bottom))] sm:px-6 sm:pb-3">
            {footer}
          </div>
        )}
      </div>
    </div>,
    document.body,
  )
}

const DRAWER_WIDTH = {
  md: 'max-w-xl',
  lg: 'max-w-2xl',
  xl: 'max-w-4xl',
} as const

/** Right-side slide-over drawer in the page-kit style with ui-overlay-drawer motion & Esc stack. */
export function Drawer({
  open = true,
  title,
  description,
  headerExtra,
  onClose,
  children,
  footer,
  width = 'md',
  flush,
}: {
  open?: boolean
  title: ReactNode
  description?: ReactNode
  headerExtra?: ReactNode
  onClose: () => void
  children: ReactNode
  footer?: ReactNode
  width?: keyof typeof DRAWER_WIDTH
  flush?: boolean
}) {
  const { mounted, state } = usePresence(open, 180)
  // Same rule as Dialog: Esc / backdrop ask before discarding edits made inside; × closes at once.
  const form = useFormGuard(open, onClose)
  const overlayRef = useRef<HTMLDivElement | null>(null)
  const titleId = useId()
  useFocusTrap(overlayRef, open, 'container')
  if (!mounted) return null
  return createPortal(
    <div
      ref={overlayRef}
      data-state={state}
      className="ui-overlay ui-overlay-drawer fixed inset-0 z-50 flex justify-end"
      onMouseDown={(e) => e.target === e.currentTarget && form.requestClose()}
      {...form.formProps}
    >
      <div
        role="dialog"
        aria-modal="true"
        aria-labelledby={titleId}
        className={`flex h-full w-full flex-col border-l border-hairline bg-canvas shadow-2xl ${DRAWER_WIDTH[width]}`}
      >
        <div className="flex items-start justify-between gap-3 border-b border-hairline px-4 py-3.5 pt-[calc(0.875rem+env(safe-area-inset-top))] sm:px-5 sm:py-4">
          <div className="min-w-0 flex-1">
            {description && <div className="mb-1.5 flex flex-wrap items-center gap-1.5">{description}</div>}
            <h2 id={titleId} className="text-[15px] font-semibold leading-snug text-ink">
              {title}
            </h2>
          </div>
          <div className="flex shrink-0 items-center gap-1.5">
            {headerExtra}
            <button type="button" aria-label="关闭" onClick={onClose} className="ui-icon-btn h-8 w-8 sm:h-7 sm:w-7">
              <X className="h-4 w-4" />
            </button>
          </div>
        </div>
        <div className={flush ? 'flex min-h-0 flex-1 flex-col overflow-hidden' : 'min-h-0 flex-1 space-y-4 overflow-y-auto p-4 text-[13px] sm:p-5'}>{children}</div>
        {footer && (
          <div className="flex flex-wrap items-center justify-between gap-2 border-t border-hairline-soft bg-surface px-4 py-3 pb-[calc(0.75rem+env(safe-area-inset-bottom))] sm:px-5 sm:pb-3">
            {footer}
          </div>
        )}
      </div>
    </div>,
    document.body,
  )
}
