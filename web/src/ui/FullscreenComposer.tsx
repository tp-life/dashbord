import { useEffect, useState, type ReactNode } from 'react'
import { createPortal } from 'react-dom'
import { ChevronDown } from 'lucide-react'
import { useEscape } from '../hooks/useEscape'

interface ViewportBox {
  height: number
  offsetTop: number
}

/** Tracks the visual viewport so the composer footer stays pinned right above the mobile soft keyboard. */
function useVisualViewport(active: boolean): ViewportBox | null {
  const [box, setBox] = useState<ViewportBox | null>(null)
  useEffect(() => {
    if (!active) {
      setBox(null)
      return
    }
    const vv = window.visualViewport
    if (!vv) return
    const update = () => {
      setBox({
        height: Math.round(vv.height),
        offsetTop: Math.round(vv.offsetTop),
      })
    }
    update()
    vv.addEventListener('resize', update)
    vv.addEventListener('scroll', update)
    return () => {
      vv.removeEventListener('resize', update)
      vv.removeEventListener('scroll', update)
    }
  }, [active])
  return box
}

/**
 * Full-screen input overlay for distraction-free writing on mobile and desktop.
 * Keeps the header pinned at the top and the footer right above the on-screen keyboard.
 */
export function FullscreenComposer({
  open,
  onClose,
  title,
  ariaLabel,
  headerRight,
  footer,
  children,
}: {
  open: boolean
  onClose: () => void
  title: ReactNode
  ariaLabel: string
  headerRight?: ReactNode
  footer?: ReactNode
  children: ReactNode
}) {
  useEscape(open, onClose)
  const vp = useVisualViewport(open)

  if (!open) return null

  const style = vp
    ? {
        top: `${vp.offsetTop}px`,
        height: `${vp.height}px`,
      }
    : undefined

  return createPortal(
    <div
      role="dialog"
      aria-modal="true"
      aria-label={ariaLabel}
      style={style}
      className="ui-enter fixed inset-x-0 top-0 z-[60] flex h-[100dvh] flex-col bg-canvas text-ink"
    >
      <header className="flex shrink-0 items-center justify-between gap-2 border-b border-hairline bg-canvas/95 px-3 py-2 pt-[calc(0.5rem+env(safe-area-inset-top))] backdrop-blur sm:px-5 sm:py-3">
        <button
          type="button"
          onClick={onClose}
          className="ui-btn ui-btn-ghost h-9 shrink-0 gap-1 px-2 text-[13px] text-muted hover:text-ink"
          aria-label="收起全屏输入"
        >
          <ChevronDown className="h-4 w-4" />
          <span>收起</span>
        </button>
        <div className="flex min-w-0 flex-1 items-center justify-center">{title}</div>
        <div className="flex shrink-0 items-center justify-end gap-1.5">{headerRight}</div>
      </header>

      <div className="mx-auto flex min-h-0 w-full max-w-3xl flex-1 flex-col overflow-y-auto px-4 py-3 sm:px-6 sm:py-5">
        {children}
      </div>

      {footer && (
        <footer className="shrink-0 border-t border-hairline bg-surface/90 backdrop-blur">
          <div className="mx-auto w-full max-w-3xl px-3 py-2.5 pb-[calc(0.625rem+env(safe-area-inset-bottom))] sm:px-6 sm:py-3">
            {footer}
          </div>
        </footer>
      )}
    </div>,
    document.body,
  )
}
