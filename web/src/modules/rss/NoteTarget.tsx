import { useEffect, useState } from 'react'
import { CalendarDays, FilePlus2, FileText, Loader2, Lock, Search } from 'lucide-react'
import { Dialog } from '../../ui/forms'
import { useShell } from '../../shell/context'
import { isLockedError, notesApi, unlockToken, type Note } from '@workbench-modules/notes/api'

const LAST_KEY = 'dashbord_rss_last_note'

/**
 * Chooses the note a quote goes into: a recent note, a search result, or a new note.
 * onDone receives the note the Markdown was appended to.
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
  const [q, setQ] = useState('')
  const [notes, setNotes] = useState<Note[] | null>(null)
  const [busy, setBusy] = useState('')
  const last = (() => {
    try {
      return localStorage.getItem(LAST_KEY) || ''
    } catch {
      return ''
    }
  })()

  useEffect(() => {
    const t = setTimeout(() => notesApi.list(q.trim()).then(setNotes, () => setNotes([])), q ? 200 : 0)
    return () => clearTimeout(t)
  }, [q])

  const remember = (id: string) => {
    try {
      localStorage.setItem(LAST_KEY, id)
    } catch {
      // ignore
    }
  }

  const done = (n: { id: string; title: string }) => {
    remember(n.id)
    notify(`已加入笔记「${n.title || '无标题'}」`)
    onClose()
  }

  const append = async (n: Note) => {
    setBusy(n.id)
    try {
      done(await notesApi.append(n.id, markdown))
    } catch (e) {
      notify(isLockedError(e) ? '这篇笔记已加密：请先在笔记里解锁后再引用' : (e as Error).message, true)
      setBusy('')
    }
  }

  const create = async () => {
    setBusy('new')
    try {
      done(await notesApi.create({ title: newTitle, content: markdown + '\n' }))
    } catch (e) {
      notify((e as Error).message, true)
      setBusy('')
    }
  }

  const daily = async () => {
    setBusy('daily')
    try {
      const d = new Date()
      const p = (n: number) => String(n).padStart(2, '0')
      const r = await notesApi.openDaily(`${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())}`)
      done(await notesApi.append(r.note_id, markdown))
    } catch (e) {
      notify(isLockedError(e) ? '今日笔记已加密：请先在笔记里解锁后再引用' : (e as Error).message, true)
      setBusy('')
    }
  }

  const sorted = (notes || []).slice().sort((a, b) => (a.id === last ? -1 : b.id === last ? 1 : b.updated_at.localeCompare(a.updated_at))).slice(0, 30)

  return (
    <Dialog title={title} description={description} onClose={onClose}>
      <div className="relative mb-2">
        <Search className="pointer-events-none absolute left-2.5 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-muted-soft" />
        <input autoFocus className="ui-input pl-8" value={q} onChange={(e) => setQ(e.target.value)} placeholder="搜索笔记…" />
      </div>
      <div className="max-h-[320px] space-y-0.5 overflow-y-auto">
        <button type="button" disabled={!!busy} onClick={create} className="flex w-full items-center gap-2 rounded-md px-2.5 py-2 text-left text-[13px] text-primary hover:bg-surface-strong">
          {busy === 'new' ? <Loader2 className="h-4 w-4 animate-spin" /> : <FilePlus2 className="h-4 w-4" />} 新建笔记「{newTitle}」
        </button>
        <button type="button" disabled={!!busy} onClick={daily} className="flex w-full items-center gap-2 rounded-md px-2.5 py-2 text-left text-[13px] text-primary hover:bg-surface-strong">
          {busy === 'daily' ? <Loader2 className="h-4 w-4 animate-spin" /> : <CalendarDays className="h-4 w-4" />} 追加到今日笔记
        </button>
        {notes === null ? (
          <div className="ui-skeleton mx-2 h-8 rounded" />
        ) : (
          sorted.map((n) => {
            const locked = n.locked && !unlockToken(n.id)
            return (
              <button
                key={n.id}
                type="button"
                disabled={!!busy || locked}
                title={locked ? '加密笔记：先在笔记里解锁' : undefined}
                onClick={() => append(n)}
                className="flex w-full items-center gap-2 rounded-md px-2.5 py-2 text-left text-[13px] text-body hover:bg-surface-strong disabled:opacity-50"
              >
                {busy === n.id ? <Loader2 className="h-4 w-4 animate-spin" /> : n.icon ? <span className="w-4 text-center">{n.icon}</span> : <FileText className="h-4 w-4 text-muted" />}
                <span className="min-w-0 flex-1 truncate">{n.title || '无标题'}</span>
                {n.id === last && <span className="text-[11px] text-muted-soft">上次</span>}
                {n.locked && <Lock className="h-3.5 w-3.5 text-muted-soft" />}
              </button>
            )
          })
        )}
      </div>
    </Dialog>
  )
}
