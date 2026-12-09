import { lazy, Suspense, useCallback, useEffect, useRef, useState } from 'react'
import { ChevronLeft, Loader2, Lock } from 'lucide-react'
import { useShell } from '../shell/context'
import { notesApi, noteTitle, type Note, type NotePatch } from '../modules/notes/api'
import { goMobile } from './route'

const BlockEditor = lazy(() => import('../modules/notes/BlockEditor'))

const SAVE_DELAY = 800
const BACKUP_PREFIX = 'dashbord_mobile_note_pending:'

type SaveState = 'saved' | 'pending' | 'saving' | 'error'

/**
 * Unsaved edits are mirrored to localStorage until the server has them, so a dropped connection,
 * a killed app or a reload never loses text. `base` is the server version the edits were made on.
 */
interface Backup {
  base: string
  patch: NotePatch
}

function readBackup(id: string): Backup | null {
  try {
    const b = JSON.parse(localStorage.getItem(BACKUP_PREFIX + id) || 'null') as Backup | null
    return b && typeof b.base === 'string' && b.patch ? b : null
  } catch {
    return null
  }
}

function writeBackup(id: string, b: Backup | null) {
  try {
    if (b && Object.keys(b.patch).length) localStorage.setItem(BACKUP_PREFIX + id, JSON.stringify(b))
    else localStorage.removeItem(BACKUP_PREFIX + id)
  } catch {
    // ignore
  }
}

export function NoteEditPage({ id }: { id: string }) {
  const { notify } = useShell()
  const [note, setNote] = useState<Note | null>(null)
  const [err, setErr] = useState('')
  const [title, setTitle] = useState('')
  const [content, setContent] = useState('')
  const [epoch, setEpoch] = useState(0)
  const [save, setSave] = useState<SaveState>('saved')

  const pending = useRef<NotePatch>({})
  const base = useRef('')
  /** Last title/content the server has: edits equal to it are not sent (no no-op PUTs on open). */
  const saved = useRef<{ title: string; content: string }>({ title: '', content: '' })
  const timer = useRef<ReturnType<typeof setTimeout> | undefined>(undefined)
  const saving = useRef<Promise<void> | null>(null)

  const flush = useCallback(async () => {
    clearTimeout(timer.current)
    if (saving.current) await saving.current
    const patch = pending.current
    if (!Object.keys(patch).length) return
    pending.current = {}
    setSave('saving')
    const run = (async () => {
      try {
        const n = await notesApi.update(id, patch)
        base.current = n.updated_at
        saved.current = { title: n.title, content: n.content }
        setNote((cur) => (cur ? { ...cur, ...n } : n))
        const left = Object.keys(pending.current).length > 0
        writeBackup(id, left ? { base: base.current, patch: pending.current } : null)
        setSave(left ? 'pending' : 'saved')
      } catch (e: any) {
        pending.current = { ...patch, ...pending.current }
        writeBackup(id, { base: base.current, patch: pending.current })
        setSave('error')
        notify(navigator.onLine ? '保存失败：' + e.message : '当前离线，修改已暂存在本机，联网后会继续保存', true)
      }
    })()
    saving.current = run
    await run
    saving.current = null
  }, [id, notify])

  const queue = useCallback(
    (p: NotePatch) => {
      const next: NotePatch = { ...pending.current, ...p }
      if (next.title !== undefined && next.title === saved.current.title) delete next.title
      if (next.content !== undefined && next.content === saved.current.content) delete next.content
      pending.current = next
      writeBackup(id, { base: base.current, patch: next })
      if (!Object.keys(next).length) {
        clearTimeout(timer.current)
        setSave('saved')
        return
      }
      setSave('pending')
      clearTimeout(timer.current)
      timer.current = setTimeout(() => void flush(), SAVE_DELAY)
    },
    [flush, id],
  )

  // Load the note, then re-apply edits left over from an earlier failed save.
  useEffect(() => {
    let alive = true
    setNote(null)
    setErr('')
    notesApi
      .get(id)
      .then(async (n) => {
        if (!alive) return
        base.current = n.updated_at
        saved.current = { title: n.title, content: n.content }
        let t = n.title
        let c = n.content
        const b = readBackup(id)
        if (b) {
          if (b.base === n.updated_at) {
            // Nobody changed the note since: continue saving the leftover edits.
            t = b.patch.title ?? t
            c = b.patch.content ?? c
            pending.current = b.patch
            setSave('pending')
            timer.current = setTimeout(() => void flush(), 0)
            notify('已恢复上次未保存的修改')
          } else {
            // The note changed elsewhere meanwhile: keep both, never overwrite the newer version.
            writeBackup(id, null)
            try {
              const copy = await notesApi.create({
                title: `${b.patch.title ?? noteTitle(n)}（手机未保存副本）`,
                content: b.patch.content ?? n.content,
                icon: n.icon,
                parent_id: n.parent_id,
              })
              notify(`笔记已在其他设备修改，本机未保存的内容另存为「${noteTitle(copy)}」`)
            } catch (e: any) {
              writeBackup(id, b)
              notify('保存冲突副本失败：' + e.message, true)
            }
          }
        }
        setNote(n)
        setTitle(t)
        setContent(c)
        setEpoch((e) => e + 1)
      })
      .catch((e) => alive && setErr(e.message))
    return () => {
      alive = false
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [id])

  // Save before the page goes away: leaving the note, switching apps, or the browser closing.
  useEffect(() => {
    const onHide = () => {
      if (document.visibilityState === 'hidden') void flush()
    }
    const onOnline = () => {
      if (Object.keys(pending.current).length) void flush()
    }
    document.addEventListener('visibilitychange', onHide)
    window.addEventListener('pagehide', onHide)
    window.addEventListener('online', onOnline)
    return () => {
      document.removeEventListener('visibilitychange', onHide)
      window.removeEventListener('pagehide', onHide)
      window.removeEventListener('online', onOnline)
      void flush()
    }
  }, [flush])

  const back = () => {
    void flush()
    if (window.history.length > 1) window.history.back()
    else goMobile({ page: 'notes' })
  }

  const saveLabel = save === 'saving' ? '保存中…' : save === 'pending' ? '待保存' : save === 'error' ? '未保存' : '已保存'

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
          </div>
        </>
      )}
    </div>
  )
}
