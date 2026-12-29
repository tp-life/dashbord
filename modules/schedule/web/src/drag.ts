import { useCallback, useEffect, useRef, useState, type PointerEvent as ReactPointerEvent } from 'react'

/*
 * Pointer dragging for the calendar views. Mouse and pen only: on touch screens the same gesture
 * scrolls the page.
 */

const THRESHOLD = 4

export interface DragHandlers {
  /** Called once when the pointer has moved far enough, then on every move. */
  onMove: (x: number, y: number) => void
  onDrop: () => void
  onCancel: () => void
  /** Scrolled while the pointer rests near its top or bottom edge. */
  scroller?: HTMLElement | null
}

/**
 * Tracks one drag from a pointerdown.
 * - Mouse/pen: starts immediately after moving > 4px.
 * - Touch (Q48 / A13): ordinary swipe prioritizes page scroll; holding still for 350ms enters drag mode.
 * Escape cancels; the click that ends a drag is swallowed.
 */
export function trackDrag(e: ReactPointerEvent, h: DragHandlers): (() => void) | undefined {
  const isTouch = e.pointerType === 'touch'
  if (!isTouch && e.button !== 0) return
  const x0 = e.clientX
  const y0 = e.clientY
  let x = x0
  let y = y0
  let active = false
  let touchArmed = !isTouch
  let timer = 0
  let holdTimer = 0

  const swallowClick = () => {
    const stop = (ev: MouseEvent) => {
      ev.stopPropagation()
      ev.preventDefault()
    }
    window.addEventListener('click', stop, true)
    setTimeout(() => window.removeEventListener('click', stop, true), 0)
  }
  const cleanup = () => {
    clearInterval(timer)
    clearTimeout(holdTimer)
    window.removeEventListener('pointermove', move)
    window.removeEventListener('pointerup', up)
    window.removeEventListener('pointercancel', cancel)
    window.removeEventListener('keydown', key, true)
    document.body.style.userSelect = ''
  }
  if (isTouch) {
    holdTimer = window.setTimeout(() => {
      touchArmed = true
      active = true
      document.body.style.userSelect = 'none'
      if (h.scroller) timer = window.setInterval(autoScroll, 30)
      h.onMove(x, y)
    }, 350)
  }
  const move = (ev: PointerEvent) => {
    x = ev.clientX
    y = ev.clientY
    if (!touchArmed) {
      // 普通触摸滑动超过 8px 优先交给浏览器滚动，取消长按拖拽。
      if (Math.hypot(x - x0, y - y0) > 8) {
        cleanup()
      }
      return
    }
    if (!active) {
      if (Math.hypot(x - x0, y - y0) < THRESHOLD) return
      active = true
      document.body.style.userSelect = 'none'
      window.getSelection()?.removeAllRanges()
      if (h.scroller) timer = window.setInterval(autoScroll, 30)
    }
    h.onMove(x, y)
  }
  const autoScroll = () => {
    const el = h.scroller!
    const r = el.getBoundingClientRect()
    const dy = y < r.top + 28 ? -8 : y > r.bottom - 28 ? 8 : 0
    const before = el.scrollTop
    if (dy) el.scrollTop += dy
    if (el.scrollTop !== before) h.onMove(x, y)
  }
  const up = () => {
    cleanup()
    if (!active) return
    swallowClick()
    h.onDrop()
  }
  const cancel = () => {
    cleanup()
    if (active) h.onCancel()
  }
  const key = (ev: KeyboardEvent) => {
    if (ev.key !== 'Escape' || !active) return
    ev.stopPropagation()
    ev.preventDefault()
    cancel()
    // The button is still down: its release must not count as a click.
    window.addEventListener('pointerup', swallowClick, { once: true })
  }
  window.addEventListener('pointermove', move)
  window.addEventListener('pointerup', up)
  window.addEventListener('pointercancel', cancel)
  window.addEventListener('keydown', key, true)
  return cleanup
}

/** Drag state plus a starter; the running drag is dropped when the view unmounts. */
export function useDrag<T>() {
  const [state, setState] = useState<T | null>(null)
  const latest = useRef<T | null>(null)
  const stop = useRef<(() => void) | undefined>(undefined)
  useEffect(() => () => stop.current?.(), [])
  const start = useCallback((e: ReactPointerEvent, at: (x: number, y: number) => T | null, onDrop: (v: T) => void, scroller?: HTMLElement | null) => {
    const set = (v: T | null) => {
      latest.current = v
      setState(v)
    }
    stop.current = trackDrag(e, {
      scroller,
      onMove: (x, y) => {
        const v = at(x, y)
        if (v) set(v)
      },
      onDrop: () => {
        const v = latest.current
        set(null)
        if (v) onDrop(v)
      },
      onCancel: () => set(null),
    })
  }, [])
  return [state, start] as const
}
