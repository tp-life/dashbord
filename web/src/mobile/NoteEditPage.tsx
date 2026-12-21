import { lazy, Suspense, useCallback, useEffect, useRef, useState } from 'react'
import { ChevronLeft, Loader2, Lock } from 'lucide-react'
import { useShell } from '../shell/context'
import { notesApi, noteTitle, type Note, type NotePatch } from '@workbench-modules/notes/api'
import { Backlinks } from '@workbench-modules/notes/noteLink'
import { withNotesEditorIntegrations } from '@workbench-modules/notes/integrations'
import { enqueue, flush as flushOutbox, onOutboxResult, pendingNoteEdit, setNoteBase, useOutbox } from './outbox'
import { goMobile } from './route'

const BlockEditor = lazy(withNotesEditorIntegrations(() => import('@workbench-modules/notes/BlockEditor')))

/** Edits are stored on the device at once and sent after this much quiet. */
const SAVE_DELAY = 800

/**
 * Edits go through the outbox: kept in IndexedDB until the server confirms them, sent with the
 * version they were made on, and saved as a separate copy if the note changed elsewhere meanwhile.
 */
export function NoteEditPage({ id }: { id: string }) {
  const { notify } = useShell()
  const outbox = useOutbox()
  const [note, setNote] = useState<Note | null>(null)
  const [err, setErr] = useState('')
  const [title, setTitle] = useState('')
  const [content, setContent] = useState('')
  const [epoch, setEpoch] = useState(0)
  const [reload, setReload] = useState(0)

  /** Last title/content the server has: edits equal to it are not sent (no no-op PUTs on open). */
  const saved = useRef<{ title: string; content: string }>({ title: '', content: '' })

  const queue = useCallback(
    (p: NotePatch) => {
      const queued = pendingNoteEdit(id)
      const next: NotePatch = { ...p }
      // Typing back to the saved text needs no request — unless an older edit is still queued.
      if (!queued) {
        if (next.title !== undefined && next.title === saved.current.title) delete next.title
        if (next.content !== undefined && next.content === saved.current.content) delete next.content
        if (!Object.keys(next).length) return
      }
      const label = `修改笔记：${(next.title ?? saved.current.title) || '无标题'}`
      void enqueue(
        { kind: 'note.update', method: 'PUT', path: `/api/notes/${encodeURIComponent(id)}`, body: next as Record<string, unknown>, label, coalesce: `note:${id}`, noteId: id },
        { delayMs: SAVE_DELAY },
      )
    },
    [id],
  )

  // Load the note and lay any queued (unconfirmed) edits over it.
  useEffect(() => {
    let alive = true
    setErr('')
    notesApi
      .get(id)
      .then((n) => {
        if (!alive) return
        saved.current = { title: n.title, content: n.content }
        const queued = pendingNoteEdit(id)
        const patch = (queued?.body || {}) as NotePatch
        // Without queued edits the next edit is based on this version; with them, the base stays the
        // version those edits were made on (so a change elsewhere is detected, not overwritten).
        if (!queued) setNoteBase(id, n.updated_at)
        setNote(n)
        setTitle(patch.title ?? n.title)
        setContent(patch.content ?? n.content)
        setEpoch((e) => e + 1)
        if (queued) notify('这篇笔记有尚未提交的修改，联网后会继续保存')
      })
      .catch((e) => {
        if (!alive) return
        setErr(e.message)
      })
    return () => {
      alive = false
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [id, reload])

  // Confirmed saves move the "server has" mark; a conflict reloads the newer server version.
  useEffect(
    () =>
      onOutboxResult((r) => {
        if (r.entry.noteId !== id) return
        if (r.type === 'done' && r.response) {
          saved.current = { title: r.response.title, content: r.response.content }
          setNote((cur) => (cur ? { ...cur, ...r.response } : cur))
        } else if (r.type === 'conflict') {
          notify(`笔记已在其他设备修改，本机的修改另存为「${r.copy.title}」`)
          setReload((x) => x + 1)
        } else if (r.type === 'failed') {
          notify('保存失败：' + r.error, true)
        }
      }),
    [id, notify],
  )

  // Send right away when the page goes away (leaving the note, switching apps).
  useEffect(() => {
    const onHide = () => {
      if (document.visibilityState === 'hidden') void flushOutbox()
    }
    document.addEventListener('visibilitychange', onHide)
    window.addEventListener('pagehide', onHide)
    return () => {
      document.removeEventListener('visibilitychange', onHide)
      window.removeEventListener('pagehide', onHide)
      void flushOutbox()
    }
  }, [])

  const back = () => {
    void flushOutbox()
    if (window.history.length > 1) window.history.back()
    else goMobile({ page: 'notes' })
  }

  const queued = outbox.entries.find((e) => e.noteId === id)
  const save: 'saved' | 'pending' | 'saving' | 'error' = !queued ? 'saved' : queued.last_error ? 'error' : outbox.sending ? 'saving' : 'pending'
  const saveLabel = save === 'saving' ? '保存中…' : save === 'pending' ? '待保存' : save === 'error' ? '已暂存本机' : '已保存'

  return (
    <div className="flex min-h-full flex-col">
      <div className="sticky top-0 z-20 -mx-4 mb-2 flex items-center justify-between gap-2 border-b border-hairline-soft bg-canvas/95 px-2 py-1.5 backdrop-blur">
        <button type="button" onClick={back} className="ui-btn ui-btn-ghost h-10 px-2" aria-label="返回笔记列表">
          <ChevronLeft className="h-5 w-5" /> 笔记
        </button>
        <span className={`pr-2 text-[12px] ${save === 'error' ? 'text-tone-error' : 'text-muted'}`}>{saveLabel}</span>
      </div>

      {err ? (
        <div className="rounded-lg bg-tone-error-soft px-3 py-2 text-[13px] text-tone-error">加载失败：{err}</div>
      ) : !note ? (
        <div className="flex justify-center py-10 text-muted">
          <Loader2 className="h-5 w-5 animate-spin" />
        </div>
      ) : note.locked && !note.unlocked ? (
        <div className="ui-card flex flex-col items-center px-6 py-12 text-center">
          <Lock className="h-6 w-6 text-muted" />
          <div className="mt-3 text-[15px] font-medium text-ink">{noteTitle(note)}</div>
          <p className="mt-1.5 text-[13px] text-muted">这篇笔记已加密，请在桌面版中解锁查看。</p>
        </div>
      ) : (
        <>
          <input
            value={title}
            onChange={(e) => {
              setTitle(e.target.value)
              queue({ title: e.target.value })
            }}
            placeholder="无标题"
            className="mb-2 w-full bg-transparent text-[22px] font-semibold tracking-[-0.01em] text-ink outline-none placeholder:text-muted-soft"
          />
          <div className="mobile-editor flex-1 pb-24">
            <Suspense fallback={<div className="ui-skeleton h-32" />}>
              <BlockEditor
                key={`${note.id}:${epoch}`}
                docKey={`${note.id}:${epoch}`}
                noteId={note.id}
                locked={note.locked}
                markdown={content}
                autoFocus={!content}
                onChange={(md) => {
                  setContent(md)
                  queue({ content: md })
                }}
              />
            </Suspense>
            <Backlinks noteId={note.id} />
          </div>
        </>
      )}
    </div>
  )
}
