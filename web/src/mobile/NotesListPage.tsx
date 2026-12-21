import { useCallback, useEffect, useMemo, useState } from 'react'
import { Loader2, Lock, Pin, Plus } from 'lucide-react'
import { useShell } from '../shell/context'
import { useLiveEvent } from '../shell/live'
import { SearchField } from '../ui/kit'
import { notesApi, noteTitle, type Note } from '@workbench-modules/notes/api'
import { goMobile } from './route'

function relDate(iso: string): string {
  const d = new Date(iso)
  const now = new Date()
  const sameDay = d.toDateString() === now.toDateString()
  if (sameDay) return d.toLocaleTimeString('zh-CN', { hour: '2-digit', minute: '2-digit' })
  const days = Math.floor((now.getTime() - d.getTime()) / 86400000)
  if (days < 7) return `${Math.max(days, 1)} 天前`
  return d.toLocaleDateString('zh-CN', d.getFullYear() === now.getFullYear() ? { month: 'numeric', day: 'numeric' } : undefined)
}

/** 笔记: every note (sub-pages included) as a flat list, pinned first, then most recently edited. */
export function NotesListPage() {
  const { notify } = useShell()
  const [q, setQ] = useState('')
  const [notes, setNotes] = useState<Note[] | null>(null)
  const [err, setErr] = useState('')
  const [creating, setCreating] = useState(false)

  const load = useCallback(async (query: string) => {
    try {
      setNotes(await notesApi.list(query.trim()))
      setErr('')
    } catch (e: any) {
      setErr(e.message)
    }
  }, [])

  useEffect(() => {
    const t = window.setTimeout(() => void load(q), q ? 250 : 0)
    return () => window.clearTimeout(t)
  }, [q, load])

  useLiveEvent((m) => {
    if (m.type === 'notes.changed' || m.type === 'reset') void load(q)
  })

  const sorted = useMemo(
    () => [...(notes || [])].sort((a, b) => Number(b.pinned) - Number(a.pinned) || b.updated_at.localeCompare(a.updated_at)),
    [notes],
  )

  const create = async () => {
    setCreating(true)
    try {
      const n = await notesApi.create({ title: '', content: '', icon: '📝' })
      goMobile({ page: 'note', id: n.id })
    } catch (e: any) {
      notify('新建失败：' + e.message, true)
    } finally {
      setCreating(false)
    }
  }

  return (
    <div className="space-y-3">
      <SearchField value={q} onChange={setQ} placeholder="搜索笔记" className="w-full" />
      {err && <div className="rounded-lg bg-tone-error-soft px-3 py-2 text-[13px] text-tone-error">加载失败：{err}</div>}
      {notes === null && !err ? (
        <div className="flex justify-center py-10 text-muted">
          <Loader2 className="h-5 w-5 animate-spin" />
        </div>
      ) : sorted.length === 0 ? (
        <div className="py-12 text-center text-[14px] text-muted">{q ? '没有匹配的笔记' : '还没有笔记'}</div>
      ) : (
        <ul className="ui-card divide-y divide-hairline-soft overflow-hidden">
          {sorted.map((n) => (
            <li key={n.id}>
              <button type="button" onClick={() => goMobile({ page: 'note', id: n.id })} className="flex w-full items-start gap-3 px-3.5 py-3 text-left active:bg-surface-strong">
                <span className="mt-0.5 w-5 shrink-0 text-center text-[16px] leading-none">{n.icon || '📄'}</span>
                <span className="min-w-0 flex-1">
                  <span className="flex items-center gap-1.5">
                    <span className="truncate text-[15px] font-medium text-ink">{noteTitle(n)}</span>
                    {n.pinned && <Pin className="h-3 w-3 shrink-0 text-muted" />}
                    {n.locked && <Lock className="h-3 w-3 shrink-0 text-muted" />}
                  </span>
                  {n.excerpt && !n.locked && <span className="mt-0.5 line-clamp-2 block text-[13px] leading-snug text-muted">{n.excerpt}</span>}
                </span>
                <span className="shrink-0 pt-0.5 text-[12px] text-muted-soft">{relDate(n.updated_at)}</span>
              </button>
            </li>
          ))}
        </ul>
      )}
      <button
        type="button"
        onClick={() => void create()}
        disabled={creating}
        aria-label="新建笔记"
        className="ui-btn ui-btn-primary fixed bottom-[calc(env(safe-area-inset-bottom)+76px)] right-5 z-30 h-12 w-12 justify-center rounded-full p-0 shadow-xl"
      >
        {creating ? <Loader2 className="h-5 w-5 animate-spin" /> : <Plus className="h-5 w-5" />}
      </button>
    </div>
  )
}
