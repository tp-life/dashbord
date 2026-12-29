import { AssetThumbnail } from './AssetThumbnail'
import { useEffect, useState } from 'react'
import { BookmarkCheck, ChevronRight, FolderOpen, Pencil, Pin, Plus, X } from 'lucide-react'
import type { AssetCollection, AssetSavedFilter } from './api'

/** Row buttons show on hover; touch screens have no hover, so there they always show. */
const rowAction =
  'rounded p-1 text-muted opacity-0 transition hover:bg-surface-strong hover:text-ink focus-visible:opacity-100 group-hover:opacity-100 [@media(hover:none)]:opacity-100'

const rowClass = (current: boolean) =>
  `flex min-w-0 flex-1 items-center justify-between rounded-lg px-2.5 py-1.5 text-left transition ${
    current ? 'bg-primary-soft font-medium text-primary' : 'text-ink hover:bg-surface-strong'
  }`

/** The cover image, or a folder if there is none or it is gone. */
export function CollectionCover({ assetId, className }: { assetId: string; className: string }) {
  const [broken, setBroken] = useState('')
  if (!assetId || broken === assetId) return <FolderOpen className="h-3.5 w-3.5 shrink-0" />
  return (
    <AssetThumbnail
      src={`/api/assets/items/${encodeURIComponent(assetId)}/thumb`}
      alt=""
      draggable={false}
      onError={() => setBroken(assetId)}
      className={`shrink-0 rounded object-cover ${className}`}
    />
  )
}

export function SidebarCollections({
  collections,
  currentId,
  onOpen,
  onCreate,
  onEdit,
  onMove,
}: {
  collections: AssetCollection[]
  currentId: string
  onOpen: (id: string) => void
  onCreate: () => void
  onEdit: (coll: AssetCollection) => void
  /** before: the collection to put it in front of; empty for the end of its section. */
  onMove: (id: string, before: string) => void
}) {
  const [dragId, setDragId] = useState('')
  const [overId, setOverId] = useState('')
  const [showArchived, setShowArchived] = useState(false)
  const active = collections.filter((c) => !c.archived)
  const archived = collections.filter((c) => c.archived)
  const openedArchived = archived.some((c) => c.id === currentId)

  useEffect(() => {
    if (openedArchived) setShowArchived(true)
  }, [openedArchived])

  const dragged = active.find((c) => c.id === dragId)
  // Pinned collections stay on top: each section is sorted on its own.
  const section = dragged ? active.filter((c) => c.pinned === dragged.pinned) : []

  const row = (c: AssetCollection, sortable: boolean) => (
    <div
      key={c.id}
      draggable={sortable}
      onDragStart={(e) => {
        e.dataTransfer.effectAllowed = 'move'
        setDragId(c.id)
      }}
      onDragEnd={() => {
        setDragId('')
        setOverId('')
      }}
      onDragOver={(e) => {
        if (!dragged || c.id === dragId || c.pinned !== dragged.pinned || !sortable) return
        e.preventDefault()
        setOverId(c.id)
      }}
      onDrop={(e) => {
        if (!dragged || overId !== c.id) return
        e.preventDefault()
        e.stopPropagation()
        // Dragging down puts it after the row under the pointer, dragging up in front of it.
        const from = section.findIndex((x) => x.id === dragId)
        const to = section.findIndex((x) => x.id === c.id)
        onMove(dragId, from < to ? (section[to + 1]?.id ?? '') : c.id)
        setDragId('')
        setOverId('')
      }}
      className={`group flex items-center rounded-lg ${dragId === c.id ? 'opacity-40' : ''} ${overId === c.id ? 'ring-2 ring-primary/40' : ''}`}
    >
      <button type="button" onClick={() => onOpen(c.id)} className={rowClass(currentId === c.id)} title={c.description || undefined}>
        <span className="flex min-w-0 items-center gap-2">
          <CollectionCover assetId={c.cover_asset_id} className="h-4 w-6" />
          <span className="truncate">{c.name}</span>
          {c.pinned && <Pin className="h-3 w-3 shrink-0 opacity-60" />}
        </span>
        <span className="text-[11px] opacity-70">{c.item_count ?? 0}</span>
      </button>
      <button type="button" className={rowAction} title="编辑素材集" aria-label={`编辑素材集 ${c.name}`} onClick={() => onEdit(c)}>
        <Pencil className="h-3 w-3" />
      </button>
    </div>
  )

  return (
    <div className="space-y-1">
      <div className="flex items-center justify-between px-2.5">
        <span className="text-[10px] font-semibold uppercase tracking-wider text-muted">素材集 / 项目包</span>
        <button type="button" className="text-muted hover:text-primary" title="新建素材集" aria-label="新建素材集" onClick={onCreate}>
          <Plus className="h-3.5 w-3.5" />
        </button>
      </div>
      {active.length === 0 ? <div className="px-2.5 text-[11px] text-muted/70">暂无项目包</div> : active.map((c) => row(c, true))}
      {archived.length > 0 && (
        <>
          <button
            type="button"
            aria-expanded={showArchived}
            className="flex w-full items-center gap-1 px-2.5 py-1 text-[11px] text-muted hover:text-ink"
            onClick={() => setShowArchived((v) => !v)}
          >
            <ChevronRight className={`h-3 w-3 transition ${showArchived ? 'rotate-90' : ''}`} /> 已归档 {archived.length}
          </button>
          {showArchived && archived.map((c) => row(c, false))}
        </>
      )}
    </div>
  )
}

export function SidebarFilters({
  filters,
  currentId,
  onOpen,
  onRename,
  onDelete,
}: {
  filters: AssetSavedFilter[]
  currentId: string
  onOpen: (f: AssetSavedFilter) => void
  onRename: (f: AssetSavedFilter) => void
  onDelete: (f: AssetSavedFilter) => void
}) {
  if (filters.length === 0) return null
  return (
    <div className="space-y-0.5">
      <div className="px-2.5 text-[10px] font-semibold uppercase tracking-wider text-muted">智能筛选</div>
      {filters.map((f) => (
        <div key={f.id} className="group flex items-center">
          <button type="button" onClick={() => onOpen(f)} className={rowClass(currentId === f.id)}>
            <span className="flex min-w-0 items-center gap-2">
              <BookmarkCheck className="h-3.5 w-3.5 shrink-0" />
              <span className="truncate">{f.name}</span>
            </span>
          </button>
          <button type="button" className={rowAction} title="重命名" aria-label={`重命名智能筛选 ${f.name}`} onClick={() => onRename(f)}>
            <Pencil className="h-3 w-3" />
          </button>
          <button type="button" className={`${rowAction} hover:text-rose-500`} title="删除" aria-label={`删除智能筛选 ${f.name}`} onClick={() => onDelete(f)}>
            <X className="h-3 w-3" />
          </button>
        </div>
      ))}
    </div>
  )
}
