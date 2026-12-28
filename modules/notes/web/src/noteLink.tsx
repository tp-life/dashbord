import { useCallback, useEffect, useState } from 'react'
import type { Editor, Range } from '@tiptap/core'
import type { SuggestionMatch, Trigger } from '@tiptap/suggestion'
import { ArrowDownLeft, ArrowUpRight, FilePlus2, FileText, Link2, Lock } from 'lucide-react'
import { api, openLink, useLiveEvent, type UiLink } from './runtime'
import { notesApi, noteTitle, type Note, type NoteBacklink } from './api'
import type { SlashItem } from './slash'

/*
 * Links between notes: "[[" (or "【【") searches pages and inserts `[标题](#notes/<id>)`, the same
 * Markdown a new sub-page inserts. The backend indexes these links (store/notes_links.go).
 */

/** Address of a note in the shell. */
export const noteHref = (id: string) => `#notes/${id}`

/** Follows a "#notes/<id>" link inside the current shell. */
export function followNoteLink(href: string): boolean {
  const m = /^#notes\/([A-Za-z0-9_-]{8,64})$/.exec(href)
  if (!m) return false
  window.location.hash = noteHref(m[1])
  return true
}

let noteCache: Note[] = []
let cachedAt = 0

export async function loadNoteIndex(force = false): Promise<void> {
  if (!force && Date.now() - cachedAt < 60_000) return
  cachedAt = Date.now()
  try {
    noteCache = await notesApi.list()
  } catch {
    cachedAt = 0
  }
}

let refreshTimer: ReturnType<typeof setTimeout> | undefined

/** Reloads the list once changes settle (every autosave announces one). */
export function refreshNoteIndex() {
  clearTimeout(refreshTimer)
  refreshTimer = setTimeout(() => void loadNoteIndex(true), 1500)
}

/** Matches "[[query" or "【【query" up to the caret. */
export function findNoteLinkMatch(config: Trigger): SuggestionMatch {
  const { $position } = config
  const text = $position.parent.textBetween(0, $position.parentOffset, '￼', '￼')
  const idx = Math.max(text.lastIndexOf('[['), text.lastIndexOf('【【'))
  if (idx < 0) return null
  const query = text.slice(idx + 2)
  if (query.length > 40 || /[\]】￼]/.test(query)) return null
  return { range: { from: $position.start() + idx, to: $position.pos }, query, text: text.slice(idx) }
}

function insertNoteLink(editor: Editor, range: Range, n: Pick<Note, 'id' | 'title'>) {
  // Brackets would need escaping inside a Markdown link text.
  const text = noteTitle(n).replace(/\[/g, '（').replace(/\]/g, '）')
  editor
    .chain()
    .focus()
    .deleteRange(range)
    .insertContent([
      { type: 'text', text, marks: [{ type: 'link', attrs: { href: `#notes/${n.id}` } }] },
      { type: 'text', text: ' ' },
    ])
    .run()
}

export function noteLinkItems(query: string, opts: { noteId: () => string; notify: (msg: string, err?: boolean) => void }): SlashItem[] {
  const q = query.trim().toLowerCase()
  const self = opts.noteId()
  const byId = new Map(noteCache.map((n) => [n.id, n]))
  const rank = (n: Note) => {
    const t = noteTitle(n).toLowerCase()
    return t === q ? 0 : t.startsWith(q) ? 1 : 2
  }
  const hits = noteCache
    .filter((n) => n.id !== self && (!q || noteTitle(n).toLowerCase().includes(q)))
    .sort((a, b) => (q ? rank(a) - rank(b) : 0) || b.updated_at.localeCompare(a.updated_at))
    .slice(0, 8)
  const items: SlashItem[] = hits.map((n) => {
    const parent = byId.get(n.parent_id)
    return {
      id: 'note-' + n.id,
      title: (n.icon ? n.icon + ' ' : '') + noteTitle(n),
      hint: parent ? `在「${noteTitle(parent)}」下` : n.locked ? '已加密' : n.excerpt || '空白页面',
      icon: n.locked ? Lock : FileText,
      keywords: '',
      run: (e, r) => insertNoteLink(e, r, n),
    }
  })
  const title = query.trim()
  if (title && self && !hits.some((n) => noteTitle(n).toLowerCase() === q)) {
    items.push({
      id: 'note-new',
      title: `新建子页面「${title}」`,
      hint: '创建在本页下并插入链接',
      icon: FilePlus2,
      keywords: '',
      run: (e, r) => {
        e.chain().focus().deleteRange(r).run()
        const at = r.from
        notesApi.create({ title, parent_id: self }).then(
          (n) => {
            void loadNoteIndex(true)
            if (e.isDestroyed) return opts.notify(`已新建「${title}」，但页面已切换，没有插入链接`, true)
            const pos = Math.min(at, e.state.doc.content.size)
            insertNoteLink(e, { from: pos, to: pos }, n)
          },
          (err) => opts.notify('新建子页面失败：' + err.message, true),
        )
      },
    })
  }
  return items
}

interface CrossRefItem {
  entity: { module: string; type: string; id: string }
  relation: string
  title: string
  subtitle?: string
  locked?: boolean
  missing?: boolean
  link: UiLink
}

interface CrossRefRes {
  inbound?: CrossRefItem[]
  outbound?: CrossRefItem[]
}

const CROSS_REL_LABEL: Record<string, string> = {
  embed: '内嵌引用',
  linked_note: '关联笔记',
  derived_note: '衍生笔记',
  belongs_project: '所属项目',
  source: '知识溯源',
}

/** "引用本页": notes linking to this one + cross-module entities referencing/referenced by this note. */
export function Backlinks({ noteId }: { noteId: string }) {
  const [list, setList] = useState<NoteBacklink[]>([])
  const [crossIn, setCrossIn] = useState<CrossRefItem[]>([])
  const [crossOut, setCrossOut] = useState<CrossRefItem[]>([])
  const load = useCallback(() => {
    let live = true
    notesApi.backlinks(noteId).then((l) => live && setList(l), () => {})
    api<CrossRefRes>(`/api/refs?module=notes&type=note&id=${encodeURIComponent(noteId)}`).then(
      (res) => {
        if (!live) return
        setCrossIn((res.inbound || []).filter((it) => it.entity.module !== 'notes'))
        setCrossOut((res.outbound || []).filter((it) => it.entity.module !== 'notes'))
      },
      () => {},
    )
    return () => {
      live = false
    }
  }, [noteId])
  useEffect(load, [load])
  useLiveEvent((m) => {
    if (
      m.type === 'notes.changed' ||
      m.type === 'projects.changed' ||
      m.type === 'schedule.changed' ||
      m.type === 'todos.changed' ||
      m.type === 'practice.changed' ||
      m.type === 'collect.changed' ||
      m.type === 'market.changed' ||
      m.type === 'reset'
    ) {
      load()
    }
  })
  const totalCross = crossIn.length + crossOut.length
  if (!list.length && !totalCross) return null
  return (
    <section className="mt-10 space-y-4 border-t pt-4" style={{ borderColor: 'var(--np-line, var(--color-hairline))' }} aria-label="引用本页与跨模块关联">
      {list.length > 0 && (
        <div>
          <div className="mb-2 text-[11px] font-medium tracking-wide opacity-60">引用本页的笔记 · {list.length}</div>
          <div className="grid gap-1">
            {list.map((b) => (
              <a key={b.id} href={noteHref(b.id)} className="flex items-start gap-2 rounded-md px-2 py-1.5 text-[13px] hover:bg-[var(--np-soft,var(--color-surface-strong))]">
                {b.icon ? <span className="text-[15px] leading-5">{b.icon}</span> : <FileText className="mt-0.5 h-4 w-4 shrink-0 text-muted" />}
                <span className="min-w-0">
                  <span className="block truncate">{noteTitle(b)}</span>
                  {b.context && <span className="line-clamp-2 block text-[12px] opacity-60">{b.context}</span>}
                </span>
              </a>
            ))}
          </div>
        </div>
      )}
      {totalCross > 0 && (
        <div className="space-y-2">
          <div className="flex items-center gap-1.5 text-[11px] font-medium tracking-wide opacity-60">
            <Link2 className="h-3.5 w-3.5" />
            <span>跨模块关联 · {totalCross}</span>
          </div>
          {crossIn.length > 0 && (
            <div className="grid gap-1">
              {crossIn.map((it) => (
                <button
                  key={`in:${it.entity.module}:${it.entity.type}:${it.entity.id}:${it.relation}`}
                  type="button"
                  disabled={it.missing}
                  onClick={() => openLink(it.link)}
                  className="flex w-full items-center justify-between gap-2 rounded-md px-2 py-1.5 text-left text-[13px] hover:bg-[var(--np-soft,var(--color-surface-strong))] disabled:opacity-55"
                >
                  <span className="flex min-w-0 items-center gap-2">
                    <ArrowDownLeft className="h-3.5 w-3.5 shrink-0 opacity-60" />
                    <span className="min-w-0">
                      <span className="block truncate">{it.title}</span>
                      {it.subtitle && <span className="block truncate text-[12px] opacity-60">{it.subtitle}</span>}
                    </span>
                  </span>
                  <span className="shrink-0 rounded bg-canvas px-1.5 py-0.5 text-[11px] opacity-70">
                    {CROSS_REL_LABEL[it.relation] || it.relation}
                  </span>
                </button>
              ))}
            </div>
          )}
          {crossOut.length > 0 && (
            <div className="grid gap-1">
              {crossOut.map((it) => (
                <button
                  key={`out:${it.entity.module}:${it.entity.type}:${it.entity.id}:${it.relation}`}
                  type="button"
                  disabled={it.missing}
                  onClick={() => openLink(it.link)}
                  className="flex w-full items-center justify-between gap-2 rounded-md px-2 py-1.5 text-left text-[13px] hover:bg-[var(--np-soft,var(--color-surface-strong))] disabled:opacity-55"
                >
                  <span className="flex min-w-0 items-center gap-2">
                    <ArrowUpRight className="h-3.5 w-3.5 shrink-0 opacity-60" />
                    <span className="min-w-0">
                      <span className="block truncate">{it.title}</span>
                      {it.subtitle && <span className="block truncate text-[12px] opacity-60">{it.subtitle}</span>}
                    </span>
                  </span>
                  <span className="shrink-0 rounded bg-canvas px-1.5 py-0.5 text-[11px] opacity-70">
                    {CROSS_REL_LABEL[it.relation] || it.relation}
                  </span>
                </button>
              ))}
            </div>
          )}
        </div>
      )}
    </section>
  )
}
