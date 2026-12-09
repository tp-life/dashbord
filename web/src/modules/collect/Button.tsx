import { useState, useSyncExternalStore } from 'react'
import { Bookmark, BookmarkCheck } from 'lucide-react'
import { useShell } from '../../shell/context'
import { useFeatures } from '../../shell/features'
import { collectApi, collectLookup, openCollectItem, type QuickCollectRequest } from './api'

/**
 * Collect toggle for other modules. Pass either `source` (deterministic
 * provenance, e.g. "video:youtube:<id>") with a `request`, or `rssArticleId`.
 * Clicking when not collected saves directly; when collected opens the item.
 */
export function CollectButton({
  source,
  rssArticleId,
  request,
  removeLater,
  className = 'ui-icon-btn h-8 w-8',
  iconClass = 'h-4 w-4',
  label,
}: {
  source?: string
  rssArticleId?: string
  request?: QuickCollectRequest
  removeLater?: boolean
  className?: string
  iconClass?: string
  label?: string
}) {
  const { enabled } = useFeatures()
  const { notify } = useShell()
  const [busy, setBusy] = useState(false)
  const found = useSyncExternalStore(collectLookup.subscribe, () =>
    rssArticleId ? collectLookup.rss(rssArticleId) : source ? collectLookup.source(source) : null,
  )
  if (!enabled('collect')) return null
  const on = !!found
  const click = async (e: React.MouseEvent) => {
    e.stopPropagation()
    if (found) {
      openCollectItem(found)
      return
    }
    setBusy(true)
    try {
      let id = ''
      if (rssArticleId) {
        const r = await collectApi.fromRSS(rssArticleId, { remove_later: removeLater })
        id = r.item.id
        collectLookup.setRSS(rssArticleId, id)
      } else if (request) {
        const r = await collectApi.create({
          kind: request.kind || 'link',
          url: request.url,
          title: request.title,
          content: request.text,
          source,
          source_label: request.source_label,
          meta: request.meta,
          fetch_meta: !request.title,
          allow_dup: true,
        })
        id = r.item.id
        if (source) collectLookup.setSource(source, id)
      }
      if (id) notify('已收藏', { onClick: () => openCollectItem(id), actionLabel: '加标签/备注' })
    } catch (err: any) {
      notify(`收藏失败：${err.message}`, true)
    } finally {
      setBusy(false)
    }
  }
  const Icon = on ? BookmarkCheck : Bookmark
  const title = on ? '已收藏 · 点击编辑' : '收藏'
  return (
    <button type="button" className={className} aria-label={title} title={title} aria-pressed={on} disabled={busy} onClick={click}>
      <Icon className={`${iconClass} ${on ? 'fill-current text-tone-warn' : ''}`} />
      {label && <span>{on ? '已收藏' : label}</span>}
    </button>
  )
}

/** Small read-only indicator for lists (e.g. reader article list). */
export function CollectedMark({ rssArticleId, className = 'h-3 w-3' }: { rssArticleId: string; className?: string }) {
  const found = useSyncExternalStore(collectLookup.subscribe, () => collectLookup.rss(rssArticleId))
  return found ? <BookmarkCheck aria-label="已收藏" className={`${className} shrink-0 fill-current text-tone-warn`} /> : null
}

/** Collect button for the audio / video docks: player tracks are RSS articles, or collect items ("collect:<id>"). */
export function TrackCollectButton({ articleId, className, iconClass }: { articleId: string; className?: string; iconClass?: string }) {
  const { enabled } = useFeatures()
  if (!enabled('collect')) return null
  if (articleId.startsWith('collect:')) {
    const id = articleId.slice(8)
    return (
      <button type="button" className={className || 'ui-icon-btn h-7 w-7'} title="已收藏 · 点击编辑" aria-label="已收藏 · 点击编辑" onClick={() => openCollectItem(id)}>
        <BookmarkCheck className={`${iconClass || 'h-3.5 w-3.5'} fill-current text-tone-warn`} />
      </button>
    )
  }
  return <CollectButton rssArticleId={articleId} className={className} iconClass={iconClass} />
}
