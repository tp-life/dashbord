import { useEffect, useRef } from 'react'

/*
 * Esc closes only the topmost layer: handlers form a stack in activation order, so a confirm
 * dialog opened over another dialog closes alone.
 */
const stack: { current: () => void }[] = []

function onKey(e: KeyboardEvent) {
  if (e.key !== 'Escape' || e.isComposing) return
  const top = stack[stack.length - 1]
  if (!top) return
  e.stopPropagation()
  top.current()
}

export function useEscape(active: boolean, onClose: () => void) {
  const ref = useRef(onClose)
  ref.current = onClose
  useEffect(() => {
    if (!active) return
    const entry = { current: () => ref.current() }
    if (stack.length === 0) window.addEventListener('keydown', onKey)
    stack.push(entry)
    return () => {
      const i = stack.indexOf(entry)
      if (i >= 0) stack.splice(i, 1)
      if (stack.length === 0) window.removeEventListener('keydown', onKey)
    }
  }, [active])
}
