import { useId, useMemo, useState } from 'react'
import { Tag, X } from 'lucide-react'
import type { Note } from './api'

/** Same rules as the backend (store.NormalizeNoteTags), so the page shows what will be stored. */
export function cleanTag(raw: string): string {
  return raw
    .trim()
    .replace(/[,，、\s]+/g, '-')
    .replace(/^#+/, '')
    .slice(0, 40)
}

export interface TagCount {
  tag: string
  count: number
}

export function useTagCounts(notes: Note[] | null): TagCount[] {
  return useMemo(() => {
    const m = new Map<string, TagCount>()
    for (const n of notes || [])
      for (const t of n.tags || []) {
        const k = t.toLowerCase()
        const c = m.get(k)
        if (c) c.count++
        else m.set(k, { tag: t, count: 1 })
      }
    return [...m.values()].sort((a, b) => b.count - a.count || a.tag.localeCompare(b.tag))
  }, [notes])
}

export const hasTag = (n: Note, tag: string) => (n.tags || []).some((t) => t.toLowerCase() === tag.toLowerCase())

/** Tag chips under the page title. */
export function TagEditor({ tags, known, locked, readOnly, onChange }: { tags: string[]; known: TagCount[]; locked: boolean; readOnly: boolean; onChange: (tags: string[]) => void }) {
  const [adding, setAdding] = useState(false)
  const [text, setText] = useState('')
  const listId = useId()
  const commit = (keep: boolean) => {
    // Commas separate several tags; spaces stay inside one.
    const add = text.split(/[,，、]/).map(cleanTag).filter(Boolean)
    const next = [...tags]
    for (const t of add) if (!next.some((x) => x.toLowerCase() === t.toLowerCase())) next.push(t)
    if (next.length !== tags.length) onChange(next.sort().slice(0, 20))
    setText('')
    if (!keep) setAdding(false)
  }
  if (readOnly && !tags.length) return null
  return (
    <div className="mb-4 flex flex-wrap items-center gap-1.5 text-[12px]" aria-label="标签">
      {tags.map((t) => (
        <span key={t} className="inline-flex items-center gap-1 rounded-full bg-[var(--np-soft,var(--color-surface-strong))] px-2 py-0.5">
          #{t}
          {!readOnly && (
            <button type="button" aria-label={`移除标签 ${t}`} className="opacity-50 hover:opacity-100" onClick={() => onChange(tags.filter((x) => x !== t))}>
              <X className="h-3 w-3" />
            </button>
          )}
        </span>
      ))}
      {!readOnly &&
        (adding ? (
          <>
            <input
              autoFocus
              value={text}
              list={listId}
              maxLength={120}
              aria-label="添加标签"
              placeholder="标签名，回车添加"
              className="w-36 rounded-md bg-[var(--np-soft,var(--color-surface-strong))] px-2 py-0.5 outline-none"
              onChange={(e) => setText(e.target.value)}
              onBlur={() => commit(false)}
              onKeyDown={(e) => {
                if (e.nativeEvent.isComposing) return
                if (e.key === 'Enter' || e.key === ',') {
                  e.preventDefault()
                  commit(true)
                } else if (e.key === 'Escape') {
                  setText('')
                  setAdding(false)
                } else if (e.key === 'Backspace' && !text && tags.length) onChange(tags.slice(0, -1))
              }}
            />
            <datalist id={listId}>
              {known.filter((k) => !tags.includes(k.tag)).map((k) => <option key={k.tag} value={k.tag} />)}
            </datalist>
          </>
        ) : (
          <button type="button" className="inline-flex items-center gap-1 rounded-md px-1.5 py-0.5 opacity-60 hover:bg-[var(--np-soft,var(--color-surface-strong))] hover:opacity-100" onClick={() => setAdding(true)}>
            <Tag className="h-3 w-3" /> 添加标签
          </button>
        ))}
      {locked && (adding || tags.length > 0) && <span className="text-[11px] opacity-50">标签和标题不加密</span>}
    </div>
  )
}

export function TagFilter({ counts, value, onChange }: { counts: TagCount[]; value: string; onChange: (tag: string) => void }) {
  const [all, setAll] = useState(false)
  if (!counts.length) return null
  const shown = all ? counts : counts.slice(0, 12)
  return (
    <div className="flex flex-wrap gap-1.5" role="group" aria-label="按标签筛选">
      {shown.map((c) => {
        const on = c.tag.toLowerCase() === value.toLowerCase()
        return (
          <button
            key={c.tag}
            type="button"
            aria-pressed={on}
            onClick={() => onChange(on ? '' : c.tag)}
            className={`max-w-full truncate rounded-full border px-2 py-0.5 text-[12px] ${on ? 'border-primary bg-primary-soft text-primary-ink' : 'border-hairline text-muted hover:text-ink'}`}
          >
            #{c.tag} <span className="opacity-60">{c.count}</span>
          </button>
        )
      })}
      {counts.length > 12 && (
        <button type="button" className="px-1 text-[12px] text-muted hover:text-ink" onClick={() => setAll((v) => !v)}>
          {all ? '收起' : `还有 ${counts.length - 12} 个`}
        </button>
      )}
    </div>
  )
}
