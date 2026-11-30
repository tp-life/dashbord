import { useEffect, useLayoutEffect, useRef, useState, type RefObject } from 'react'

/*
 * Motion helpers (DESIGN.md §8). CSS keyframes live in index.css; these hooks only decide when an
 * element is mounted and which data-state it carries, so exit animations can play before unmount.
 */

export const EXIT_MS = { fast: 120, base: 180 } as const

const reducedMotion = () => typeof window !== 'undefined' && window.matchMedia?.('(prefers-reduced-motion: reduce)').matches

/**
 * Keeps an element mounted for `exitMs` after `open` turns false so its closing animation can run.
 * Re-opening during the exit cancels it (state is set directly; nothing waits on animationend).
 */
export function usePresence(open: boolean, exitMs: number = EXIT_MS.base): { mounted: boolean; state: 'open' | 'closed' } {
  const [mounted, setMounted] = useState(open)
  useEffect(() => {
    if (open) {
      setMounted(true)
      return
    }
    if (reducedMotion()) {
      setMounted(false)
      return
    }
    const t = window.setTimeout(() => setMounted(false), exitMs)
    return () => window.clearTimeout(t)
  }, [open, exitMs])
  return { mounted: open || mounted, state: open ? 'open' : 'closed' }
}

/**
 * Remembers the last non-null value while an exit animation plays (e.g. a dialog's content after
 * its state was cleared).
 */
export function useLatest<T>(value: T | null | undefined): T | null {
  const ref = useRef<T | null>(value ?? null)
  if (value != null) ref.current = value
  return ref.current
}

/**
 * Positions an indicator element over the active item inside a container (sidebar nav, rail).
 * The first placement is instant; later moves animate via the indicator's CSS transition.
 * Items mark themselves with data-active="true".
 */
export function useSlidingIndicator(container: RefObject<HTMLElement | null>, indicator: RefObject<HTMLElement | null>, deps: unknown[]) {
  const placed = useRef(false)
  useLayoutEffect(() => {
    const c = container.current
    const ind = indicator.current
    if (!c || !ind) return
    const place = () => {
      const el = c.querySelector<HTMLElement>('[data-active="true"]')
      if (!el) {
        ind.style.opacity = '0'
        placed.current = false
        return
      }
      const cr = c.getBoundingClientRect()
      const r = el.getBoundingClientRect()
      const y = r.top - cr.top + c.scrollTop
      if (!placed.current) {
        ind.style.transition = 'none'
        // Force the instant placement before re-enabling the transition.
        ind.style.transform = `translateY(${y}px)`
        ind.style.height = `${r.height}px`
        void ind.offsetHeight
        ind.style.transition = ''
        placed.current = true
      } else {
        ind.style.transform = `translateY(${y}px)`
        ind.style.height = `${r.height}px`
      }
      ind.style.opacity = '1'
    }
    place()
    const ro = new ResizeObserver(place)
    ro.observe(c)
    return () => ro.disconnect()
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, deps)
}

/** Replays an entrance animation on `el` whenever `key` changes (content swapped in place). */
export function useEnterOnChange(el: RefObject<HTMLElement | null>, key: string, keyframes: Keyframe[], duration = 260) {
  const first = useRef(true)
  useLayoutEffect(() => {
    if (first.current) {
      first.current = false
      return
    }
    const node = el.current
    if (!node || reducedMotion() || !node.animate) return
    const a = node.animate(keyframes, { duration, easing: 'cubic-bezier(0.16, 1, 0.3, 1)' })
    return () => a.cancel()
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [key])
}

export const ENTER_Y: Keyframe[] = [
  { opacity: 0, transform: 'translateY(6px)' },
  { opacity: 1, transform: 'none' },
]
export const ENTER_X: Keyframe[] = [
  { opacity: 0, transform: 'translateX(-6px)' },
  { opacity: 1, transform: 'none' },
]

/**
 * FLIP reordering: children with data-flip-id glide from their previous position to the new one
 * whenever `key` changes (e.g. the card order while editing the layout).
 */
export function useFlip(container: RefObject<HTMLElement | null>, key: string) {
  const rects = useRef(new Map<string, DOMRect>())
  useLayoutEffect(() => {
    const c = container.current
    if (!c) return
    // Positions relative to the container, so scrolling between changes does not count as movement.
    const cr = c.getBoundingClientRect()
    const els = Array.from(c.querySelectorAll<HTMLElement>('[data-flip-id]'))
    const next = new Map<string, DOMRect>()
    for (const el of els) {
      const id = el.dataset.flipId!
      const b = el.getBoundingClientRect()
      const r = new DOMRect(b.left - cr.left, b.top - cr.top, b.width, b.height)
      next.set(id, r)
      const prev = rects.current.get(id)
      if (!prev || reducedMotion() || !el.animate) continue
      const dx = prev.left - r.left
      const dy = prev.top - r.top
      if (Math.abs(dx) < 1 && Math.abs(dy) < 1) continue
      el.animate([{ transform: `translate(${dx}px, ${dy}px)` }, { transform: 'none' }], {
        duration: 280,
        easing: 'cubic-bezier(0.16, 1, 0.3, 1)',
      })
    }
    rects.current = next
  }, [container, key])
}
