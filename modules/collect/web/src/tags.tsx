// Collect tags and excerpt text: light helpers other modules (阅读, Home widgets) use without loading the heavy CollectUI/Markdown chunk.
import { useEffect, useState } from 'react'
import { X } from 'lucide-react'
import { authLostEvent } from '@workbench/shell'
import { openLink, useLiveEvent } from './runtime'
import { collectApi, hostOf, SOURCE_LABEL, sourceKey, type CollectItem, type CollectTag } from './api'

let tagsCache: CollectTag[] | null = null
let tagsInflight: Promise<void> | null = null
let tagsAuthBound = false
const tagSubs = new Set<(t: CollectTag[]) => void>()

function ensureTagsAuthReset() {
  if (tagsAuthBound || typeof window === 'undefined') return
  tagsAuthBound = true
  window.addEventListener(authLostEvent(), () => {
    tagsCache = null
    tagsInflight = null
  })
}

function loadTags() {
  ensureTagsAuthReset()
  if (tagsInflight) return
  tagsInflight = collectApi
    .tags()
    .then(
      (t) => {
        tagsCache = t
        for (const s of tagSubs) s(t)
      },
      () => {},
    )
    .finally(() => {
      tagsInflight = null
    })
}

/** Shared tag list (refreshed on collect.changed while active). */
export function useCollectTags(active = true): CollectTag[] {
  ensureTagsAuthReset()
  const [tags, setTags] = useState<CollectTag[]>(tagsCache || [])
  useEffect(() => {
    tagSubs.add(setTags)
    if (active && !tagsCache) loadTags()
    return () => {
      tagSubs.delete(setTags)
    }
  }, [active])
  useLiveEvent((m) => {
    if (m.type === 'collect.changed' || m.type === 'reset') {
      tagsCache = null
      if (active) loadTags()
    }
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

export function SourceText({ item, link = true }: { item: CollectItem; link?: boolean }) {
  const key = sourceKey(item.source)
  const site = item.meta?.site || hostOf(item.url)
  const label = item.source_label || site || SOURCE_LABEL[key] || key
  if (link && key === 'note' && item.source.length > 5) {
    return (
      <button type="button" className="truncate hover:underline" onClick={() => openLink({ module: 'notes', tab: item.source.slice(5) })}>
        {label || '笔记'}
      </button>
    )
  }
  return <span className="truncate">{label}</span>
}
