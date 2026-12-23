import { useEffect, useRef } from 'react'
import type { NotesFrontendCapabilities } from '@workbench-modules/notes/contract'
import { getRSSContext, useShell } from './runtime'

type PickAndAppend = NotesFrontendCapabilities['notes.pick_and_append.v1']
type OpenNote = NotesFrontendCapabilities['notes.open.v1']

/** The note picker stays open as long as the user needs (the broker's default call timeout is 10 s). */
const PICK_TIMEOUT_MS = 24 * 60 * 60 * 1000

/**
 * Sends Markdown to a note the user picks: 笔记's notes.pick_and_append.v1 dialog (a recent note, a
 * search result, today's daily note, or a new note titled newTitle). Renders nothing itself; onClose
 * runs once the dialog is done. Without notes it reports that instead.
 */
export function QuoteToNoteDialog({
  markdown,
  newTitle,
  title = '引用到笔记',
  description = '选中的段落会以引用块加到笔记末尾，并附上文章出处。',
  onClose,
}: {
  markdown: string
  newTitle: string
  title?: string
  description?: string
  onClose: () => void
}) {
  const { notify } = useShell()
  const started = useRef(false)
  const alive = useRef(true)
  useEffect(() => {
    alive.current = true
    if (!started.current) {
      started.current = true
      const ctx = getRSSContext()
      if (!ctx || !ctx.capabilities.isAvailable('notes.pick_and_append.v1')) {
        notify('笔记模块未开启：开启后才能把内容加入笔记', true)
        onClose()
      } else {
        ctx.capabilities
          .call<PickAndAppend['req'], PickAndAppend['res']>('notes.pick_and_append.v1', { markdown, new_title: newTitle, title, description }, { timeoutMs: PICK_TIMEOUT_MS })
          .catch((e: Error) => notify(e.message, true))
          .finally(() => alive.current && onClose())
      }
    }
    return () => {
      alive.current = false
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [])
  return null
}

/** Opens a note through notes.open.v1 (false when notes is off). */
export function openNoteViaNotes(id: string): boolean {
  const ctx = getRSSContext()
  if (!id || !ctx || !ctx.capabilities.isAvailable('notes.open.v1')) return false
  void ctx.capabilities.call<OpenNote['req'], OpenNote['res']>('notes.open.v1', { id }).catch(() => {})
  return true
}
