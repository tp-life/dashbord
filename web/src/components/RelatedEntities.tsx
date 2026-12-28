import { useCallback, useEffect, useState } from 'react'
import { ArrowDownLeft, ArrowUpRight, Link2, Lock } from 'lucide-react'
import { openLink, useLiveEvent, type UiLink } from '@workbench/shell'
import { api } from '../api'

export interface RelatedEntityRef {
  module: string
  type: string
  id: string
}

export interface RelatedEntityItem {
  entity: RelatedEntityRef
  relation: string
  title: string
  subtitle?: string
  context?: string
  locked?: boolean
  missing?: boolean
  link: UiLink
}

export interface RelatedEntitiesResponse {
  entity: RelatedEntityRef
  inbound: RelatedEntityItem[]
  outbound: RelatedEntityItem[]
}

const RELATION_LABELS: Record<string, string> = {
  wikilink: '双链',
  embed: '内嵌引用',
  linked_note: '关联笔记',
  derived_note: '衍生笔记',
  belongs_project: '所属项目',
  source: '知识溯源',
  host_service: '托管服务',
}

/**
 * Shared cross-module backlinks & outbound references panel (backed by GET /api/refs).
 */
export function RelatedEntities({
  entity,
  className = '',
  compact = false,
}: {
  entity: RelatedEntityRef
  className?: string
  compact?: boolean
}) {
  const [data, setData] = useState<RelatedEntitiesResponse | null>(null)

  const load = useCallback(() => {
    if (!entity.module || !entity.type || !entity.id) return
    let live = true
    const qs = new URLSearchParams({
      module: entity.module,
      type: entity.type,
      id: entity.id,
    })
    api<RelatedEntitiesResponse>(`/api/refs?${qs.toString()}`).then(
      (res) => {
        if (live) setData(res)
      },
      () => {},
    )
    return () => {
      live = false
    }
  }, [entity.module, entity.type, entity.id])

  useEffect(() => load(), [load])
  useLiveEvent((ev) => {
    if (
      ev.type === 'reset' ||
      ev.type === 'notes.changed' ||
      ev.type === 'projects.changed' ||
      ev.type === 'schedule.changed' ||
      ev.type === 'todos.changed' ||
      ev.type === 'practice.changed' ||
      ev.type === 'collect.changed' ||
      ev.type === 'market.changed' ||
      ev.type === 'assets.changed'
    ) {
      load()
    }
  })

  const inbound = data?.inbound ?? []
  const outbound = data?.outbound ?? []
  const total = inbound.length + outbound.length
  if (total === 0) return null

  const renderGroup = (title: string, icon: React.ReactNode, items: RelatedEntityItem[]) => {
    if (!items.length) return null
    return (
      <div className="space-y-1">
        <div className="flex items-center gap-1.5 text-[11px] font-medium text-muted">
          {icon}
          <span>
            {title} · {items.length}
          </span>
        </div>
        <div className="grid gap-1">
          {items.map((it) => (
            <button
              key={`${it.entity.module}:${it.entity.type}:${it.entity.id}:${it.relation}`}
              type="button"
              disabled={it.missing}
              onClick={() => openLink(it.link)}
              className="flex w-full items-start justify-between gap-2 rounded-md px-2 py-1.5 text-left text-[13px] transition-colors hover:bg-surface-strong disabled:cursor-default disabled:opacity-55"
            >
              <span className="min-w-0 flex-1">
                <span className="flex items-center gap-1.5 truncate font-medium">
                  {it.locked && <Lock className="h-3.5 w-3.5 shrink-0 text-muted" />}
                  <span className="truncate">{it.title}</span>
                </span>
                {(it.subtitle || it.context) && (
                  <span className="mt-0.5 block truncate text-[12px] text-muted">
                    {[it.subtitle, it.context].filter(Boolean).join(' · ')}
                  </span>
                )}
              </span>
              <span className="shrink-0 rounded bg-canvas px-1.5 py-0.5 text-[11px] text-muted">
                {RELATION_LABELS[it.relation] || it.relation}
              </span>
            </button>
          ))}
        </div>
      </div>
    )
  }

  return (
    <section
      className={`border-t border-hairline ${compact ? 'mt-4 pt-3' : 'mt-6 pt-4'} space-y-3 ${className}`}
      aria-label="跨模块关联实体"
    >
      <div className="flex items-center gap-1.5 text-[11px] font-semibold tracking-wide text-muted">
        <Link2 className="h-3.5 w-3.5" />
        <span>跨模块关联 · {total}</span>
      </div>
      {renderGroup('被以下实体引用', <ArrowDownLeft className="h-3.5 w-3.5" />, inbound)}
      {renderGroup('关联到', <ArrowUpRight className="h-3.5 w-3.5" />, outbound)}
    </section>
  )
}
