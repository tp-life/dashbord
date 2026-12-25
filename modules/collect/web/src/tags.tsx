// Collect tags and excerpt text: light helpers other modules (阅读) use without loading the collect UI.
import { useEffect, useState } from 'react'
import { X } from 'lucide-react'
import { useLiveEvent } from './runtime'
import { collectApi, type CollectItem, type CollectTag } from './api'

let tagsCache: CollectTag[] | null = null
const tagSubs = new Set<(t: CollectTag[]) => void>()

function loadTags() {
  collectApi.tags().then(
    (t) => {
      tagsCache = t
      for (const s of tagSubs) s(t)
    },
    () => {},
  )
}

/** Shared tag list (refreshed on collect.changed). */
export function useCollectTags(): CollectTag[] {
  const [tags, setTags] = useState<CollectTag[]>(tagsCache || [])
  useEffect(() => {
    tagSubs.add(setTags)
    if (!tagsCache) loadTags()
    return () => {
      tagSubs.delete(setTags)
    }
  }, [])
  useLiveEvent((m) => {
    if (m.type === 'collect.changed' || m.type === 'reset') loadTags()
  })
  return tags
}

export function reloadTags() {
  loadTags()
}

const TAG_COLORS: Record<string, string> = {
  red: 'bg-tone-error-soft text-tone-error',
  orange: 'bg-tone-warn-soft text-tone-warn',
  green: 'bg-tone-ok-soft text-tone-ok',
  blue: 'bg-tone-info-soft text-tone-info',
  purple: 'bg-primary-soft text-primary-ink',
}

export function TagChip({ tag, onRemove, onClick }: { tag: { name: string; color?: string }; onRemove?: () => void; onClick?: () => void }) {
  const tone = (tag.color && TAG_COLORS[tag.color]) || 'bg-surface-strong text-body'
  return (
    <span className={`inline-flex max-w-[12rem] items-center gap-0.5 rounded-md px-1.5 py-0.5 text-[11.5px] ${tone}`}>
      <button type="button" onClick={onClick} className={`truncate ${onClick ? 'hover:underline' : 'cursor-default'}`}>
        #{tag.name}
      </button>
      {onRemove && (
        <button type="button" aria-label={`移除标签 ${tag.name}`} onClick={onRemove} className="-mr-0.5 rounded hover:bg-black/10">
          <X className="h-3 w-3" />
        </button>
      )}
    </span>
  )
}

const isMarkdown = (item: CollectItem) => item.meta?.format === 'markdown'

/** Plain text of an excerpt for one-line rows (Markdown markers dropped). */
export function excerptPlain(item: CollectItem): string {
  const t = isMarkdown(item)
    ? item.content
        .replace(/!\[[^\]]*\]\([^)]*\)/g, '')
        .replace(/\[([^\]]*)\]\([^)]*\)/g, '$1')
        .replace(/[*_`>#~]+/g, '')
    : item.content
  return t.replace(/\s+/g, ' ').trim()
}
