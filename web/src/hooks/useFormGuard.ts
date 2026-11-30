import { useCallback, useEffect, useRef } from 'react'
import { useShell } from '../shell/context'
import { useEscape } from './useEscape'

/*
 * Esc (and a backdrop click, where a dialog has one) is easy to hit by accident and would throw away
 * a half-filled form. useFormGuard marks the form dirty on the first edit inside the element that
 * spreads `formProps` (React change events bubble), and then asks before such an implicit close.
 * Explicit buttons (取消 / ×) still close right away.
 */
export function useFormGuard(active: boolean, onClose: () => void, escEnabled = active) {
  const { confirm } = useShell()
  const dirty = useRef(false)
  useEffect(() => {
    if (active) dirty.current = false
  }, [active])
  const closeRef = useRef(onClose)
  closeRef.current = onClose

  const requestClose = useCallback(() => {
    if (!dirty.current) return closeRef.current()
    confirm({
      title: '放弃未保存的内容？',
      description: '表单里填写的内容还没有保存，关闭后会丢失。',
      confirmLabel: '放弃并关闭',
      danger: true,
      onConfirm: () => closeRef.current(),
    })
  }, [confirm])
  useEscape(escEnabled, requestClose)

  const markDirty = useCallback(() => {
    dirty.current = true
  }, [])
  return { requestClose, formProps: { onChange: markDirty } }
}
