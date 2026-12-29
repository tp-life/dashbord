import { AssetThumbnail } from './AssetThumbnail'
import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import {
  BarChart3,
  Check,
  ChevronRight,
  Cloud,
  Copy,
  File as FileIcon,
  FileWarning,
  Film,
  Folder,
  FolderOutput,
  HardDrive,
  Headphones,
  Image as ImageIcon,
  Images,
  Inbox,
  LayoutGrid,
  List,
  Loader2,
  Music,
  Pencil,
  Plus,
  RefreshCw,
  Search,
  Settings,
  SlidersHorizontal,
  Star,
  Trash2,
  Upload,
  Wand2,
  X,
  ZoomIn,
} from 'lucide-react'
import { formatBytes } from './runtime'
import { ShellLayout } from './runtime'
import { useShell } from './runtime'
import { useLiveEvent } from './runtime'
import { locationEvent, readHash, writeHash } from './runtime'
import { useAudioPlayer } from './runtime'
import { ConfirmModal, type ConfirmState } from './runtime'
import { useDebounced } from './useDebounced'
import { useEscape } from './runtime'
import { copyText, COPY_FAILED } from './runtime'
import { Dialog } from './runtime'
import { EmptyState, Notice, Segmented } from './runtime'
import {
  ASPECT_OPTIONS,
  assetEmbedURL,
  assetLink,
  assetsApi,
  copiedLabel,
  COLOR_SWATCHES,
  formatDuration,
  KIND_LABEL,
  LICENSE_META,
  RATING_FILTER_OPTIONS,
  type AssetCapabilities,
  type AssetCollection,
  type AssetCounts,
  type AssetJob,
  type AssetKind,
  type AssetLicense,
  type AssetSavedFilter,
  type AssetSource,
  type AssetTag,
  type AssetTagGroup,
  type AssetView,
} from './api'
import { BatchBar } from './BatchBar'
import { CollectionDialog } from './CollectionDialog'
import { DetailDrawer } from './DetailDrawer'
import { ExportCollectionModal } from './ExportCollectionModal'
import { ImageLightbox, isTypingTarget } from './ImageLightbox'
import { ImageStudioModal, loadStudioEnabled, saveStudioEnabled } from './ImageStudioModal'
import { InsightsModal } from './InsightsModal'
import { NameDialog } from './NameDialog'
import { CollectionCover, SidebarCollections, SidebarFilters } from './SidebarLists'
import { SourceModal } from './SourceModal'
import { TagManagerDialog } from './TagManagerDialog'
import { LoadMore } from './LoadMore'
import { UploadQueue, useUploadQueue } from './UploadQueue'
import { batchProblems, useBatchRunner } from './useBatchRunner'
import { useAssetFolders, useAssetList, useAssetSelection, type AssetListQuery } from './useAssetList'

type NavMode = 'logic' | 'storage'
type LogicView =
  | 'all'
  | 'favorite'
  | 'untagged'
  | 'trashed'
  | 'missing'
  | `kind:${AssetKind}`
  | `collection:${string}`
  | `filter:${string}`

const SORT_OPTIONS = [
  { id: 'created_desc', label: '最新入库' },
  { id: 'updated_desc', label: '最近更新' },
  { id: 'size_desc', label: '体积从大到小' },
  { id: 'duration_desc', label: '时长从长到短' },
  { id: 'rating_desc', label: '评分最高' },
  { id: 'title_asc', label: '名称 A-Z' },
]

/** How this browser likes to look at the library. A display preference of this machine, so it is not synced. */
interface ViewPrefs {
  view: 'grid' | 'list'
  sort: string
  /** Inside a collection; 'collection' is the order arranged by hand. */
  collectionSort: string
}
const VIEW_PREFS_KEY = 'dashbord_assets_view'

function loadViewPrefs(): ViewPrefs {
  let raw: Partial<ViewPrefs> = {}
  try {
    raw = (JSON.parse(localStorage.getItem(VIEW_PREFS_KEY) || '{}') as Partial<ViewPrefs> | null) ?? {}
  } catch {
    // unreadable or blocked storage: use the defaults
  }
  const known = (id?: string) => SORT_OPTIONS.some((o) => o.id === id)
  return {
    view: raw.view === 'list' ? 'list' : 'grid',
    sort: known(raw.sort) ? raw.sort! : 'created_desc',
    collectionSort: known(raw.collectionSort) ? raw.collectionSort! : 'collection',
  }
}

/** The conditions a smart filter holds, in words. */
function describeFilter(q: AssetListQuery, names: { tags: Map<string, AssetTag>; collections: AssetCollection[]; sources: AssetSource[] }): string {
  const parts = [
    q.q && `搜索「${q.q}」`,
    q.kind && KIND_LABEL[q.kind as AssetKind],
    q.favorite && '星标',
    q.untagged && '未打标',
    q.collection_id && `素材集「${names.collections.find((c) => c.id === q.collection_id)?.name ?? '已删除'}」`,
    q.source_id && `存储源「${names.sources.find((s) => s.id === q.source_id)?.name ?? '已删除'}」`,
    q.prefix && `目录 ${q.prefix}`,
    q.tag_ids?.length && q.tag_ids.map((id) => `#${names.tags.get(id)?.name ?? '已删除'}`).join(' '),
    q.aspect && (ASPECT_OPTIONS.find((o) => o.id === q.aspect)?.label ?? q.aspect),
    q.rating !== undefined && `${q.rating} 星`,
    q.min_rating !== undefined && `${q.min_rating} 星及以上`,
    q.color && `主色 ${COLOR_SWATCHES.find((c) => c.hex === q.color)?.name ?? q.color}`,
    q.license && (LICENSE_META[q.license as AssetLicense]?.label ?? q.license),
  ]
  return parts.filter(Boolean).join(' · ')
}

const sampleTitles = (titles: string[], total: number) =>
  total > 5 ? [...titles.slice(0, 5), `…等共 ${total} 项`] : titles

/** Shift- or Ctrl/Cmd-click selects instead of opening. */
const isSelectClick = (e: React.MouseEvent) => e.shiftKey || e.ctrlKey || e.metaKey

/** Shift-click would otherwise also select the text between the two clicks. */
const keepTextUnselected = (e: React.MouseEvent) => {
  if (e.shiftKey) e.preventDefault()
}

interface AssetCardProps {
  item: AssetView
  selected: boolean
  /** Something is selected: keep every checkbox visible. */
  selecting: boolean
  active: boolean
  tagsById: Map<string, AssetTag>
  onSelect: (e: React.MouseEvent) => void
  onZoomImage?: () => void
  onToggleCheck: (range: boolean) => void
  onCopyUrl: () => void
  onCopyMd: () => void
  onPlayAudio: () => void
}

function AssetGridCard({
  item,
  selected,
  selecting,
  active,
  tagsById,
  onSelect,
  onZoomImage,
  onToggleCheck,
  onCopyUrl,
  onCopyMd,
  onPlayAudio,
}: AssetCardProps) {
  const [scrubIdx, setScrubIdx] = useState<number | null>(null)
  const [imgErr, setImgErr] = useState(false)
  useEffect(() => {
    setImgErr(false)
  }, [item.thumb_url])

  // 4x3 sprite sheet hover scrub
  const handleMouseMove = (e: React.MouseEvent<HTMLDivElement>) => {
    if (item.kind !== 'video' || !item.has_sprite) return
    const rect = e.currentTarget.getBoundingClientRect()
    const pct = Math.max(0, Math.min(0.999, (e.clientX - rect.left) / rect.width))
    setScrubIdx(Math.floor(pct * 12))
  }

  const spriteStyle = useMemo(() => {
    if (scrubIdx === null || !item.sprite_url) return undefined
    const col = scrubIdx % 4
    const row = Math.floor(scrubIdx / 4)
    return {
      backgroundImage: `url(${item.sprite_url})`,
      backgroundSize: '400% 300%',
      backgroundPosition: `${(col / 3) * 100}% ${(row / 2) * 100}%`,
    }
  }, [scrubIdx, item.sprite_url])

  const lic = LICENSE_META[item.license_type || 'unknown']

  return (
    <div
      onClick={onSelect}
      onMouseDown={keepTextUnselected}
      onDoubleClick={(e) => {
        if (item.kind === 'image' && !isSelectClick(e)) onZoomImage?.()
      }}
      className={`group relative flex cursor-pointer flex-col overflow-hidden rounded-xl border transition ${
        active
          ? 'border-primary ring-2 ring-primary/25 bg-surface'
          : selected
            ? 'border-primary/70 bg-primary-soft/20'
            : 'border-hairline-soft bg-surface hover:border-hairline-strong'
      }`}
    >
      {/* Visual thumbnail box */}
      <div
        className="relative aspect-[16/10] w-full overflow-hidden bg-surface-strong"
        onMouseMove={handleMouseMove}
        onMouseLeave={() => setScrubIdx(null)}
      >
        {scrubIdx !== null && spriteStyle ? (
          <div className="h-full w-full bg-no-repeat" style={spriteStyle} />
        ) : item.thumb_url && !imgErr ? (
          <AssetThumbnail
            src={item.thumb_url}
            alt={item.title}
            onError={() => setImgErr(true)}
            className="h-full w-full object-cover transition duration-200 group-hover:scale-[1.02]"
          />
        ) : (
          <div className="flex h-full w-full flex-col items-center justify-center gap-1.5 text-muted">
            {item.kind === 'video' ? (
              <Film className="h-7 w-7 opacity-60" />
            ) : item.kind === 'audio' ? (
              <Music className="h-7 w-7 text-primary/70" />
            ) : item.kind === 'image' ? (
              <ImageIcon className="h-7 w-7 opacity-60" />
            ) : (
              <FileIcon className="h-7 w-7 opacity-60" />
            )}
            <span className="text-[11px] uppercase opacity-70">{item.filename.split('.').pop()}</span>
          </div>
        )}

        {/* Top-left checkbox + aspect ratio */}
        <div className="absolute left-2 top-2 flex items-center gap-1.5">
          <button
            type="button"
            onClick={(e) => {
              e.stopPropagation()
              onToggleCheck(e.shiftKey)
            }}
            className={`flex h-5 w-5 items-center justify-center rounded border backdrop-blur-sm transition ${
              selected
                ? 'border-primary bg-primary text-white opacity-100'
                : `border-white/60 bg-black/35 text-white ${selecting ? '' : 'opacity-0 focus-visible:opacity-100 group-hover:opacity-100 [@media(hover:none)]:opacity-100'}`
            }`}
            title="选择（按住 Shift 连选）"
            aria-label={`选择 ${item.title}`}
            aria-pressed={selected}
          >
            {selected && <Check className="h-3.5 w-3.5" />}
          </button>
          {item.aspect_ratio && (
            <span className="rounded bg-black/60 px-1.5 py-0.5 text-[10px] font-medium text-white backdrop-blur-sm">
              {item.aspect_ratio}
            </span>
          )}
        </div>

        {/* Top-right favorite / license */}
        <div className="absolute right-2 top-2 flex items-center gap-1">
          {item.favorite && (
            <span className="rounded-full bg-black/55 p-1 text-amber-400">
              <Star className="h-3 w-3" fill="currentColor" />
            </span>
          )}
          {item.license_type === 'attribution' && (
            <span className="rounded bg-amber-500/90 px-1.5 py-0.5 text-[10px] font-medium text-white">需署名</span>
          )}
        </div>

        {/* Bottom-right duration / fps */}
        {(item.duration_ms > 0 || item.fps > 0) && (
          <div className="absolute bottom-2 right-2 rounded bg-black/65 px-1.5 py-0.5 font-mono text-[10px] text-white backdrop-blur-sm">
            {formatDuration(item.duration_ms)}
            {item.fps > 0 ? ` · ${Math.round(item.fps)}fps` : ''}
          </div>
        )}

        {/* Quick hover actions */}
        <div className="absolute bottom-2 left-2 flex items-center gap-1 opacity-0 transition group-hover:opacity-100">
          {item.kind === 'image' && (
            <button
              type="button"
              onClick={(e) => {
                e.stopPropagation()
                onZoomImage?.()
              }}
              className="flex items-center gap-0.5 rounded bg-black/70 px-1.5 py-0.5 text-[10px] text-white hover:bg-primary"
              title="放大预览（支持滚轮缩放与 0-5 快捷评星）"
            >
              <ZoomIn className="h-3 w-3" /> 放大
            </button>
          )}
          {item.kind === 'image' && (
            <>
              <button
                type="button"
                onClick={(e) => {
                  e.stopPropagation()
                  onCopyUrl()
                }}
                className="rounded bg-black/70 px-1.5 py-0.5 text-[10px] text-white hover:bg-primary"
                title="复制链接"
              >
                URL
              </button>
              <button
                type="button"
                onClick={(e) => {
                  e.stopPropagation()
                  onCopyMd()
                }}
                className="rounded bg-black/70 px-1.5 py-0.5 text-[10px] text-white hover:bg-primary"
                title="复制 Markdown"
              >
                MD
              </button>
            </>
          )}
          {item.kind === 'audio' && (
            <button
              type="button"
              onClick={(e) => {
                e.stopPropagation()
                onPlayAudio()
              }}
              className="flex items-center gap-1 rounded bg-primary px-2 py-0.5 text-[10px] text-white shadow"
            >
              <Headphones className="h-3 w-3" /> 试听
            </button>
          )}
        </div>

        {/* Scrub progress indicator */}
        {scrubIdx !== null && (
          <div className="absolute inset-x-0 bottom-0 h-1 bg-black/30">
            <div className="h-full bg-primary" style={{ width: `${((scrubIdx + 1) / 12) * 100}%` }} />
          </div>
        )}
      </div>

      {/* Card meta footer */}
      <div className="flex flex-1 flex-col gap-1.5 p-2.5">
        <div className="flex items-start justify-between gap-1.5">
          <div className="min-w-0 flex-1 truncate text-xs font-medium text-ink" title={item.title}>
            {item.title}
          </div>
          {item.dominant_color && (
            <span
              className="mt-0.5 h-2.5 w-2.5 shrink-0 rounded-full border border-hairline-soft"
              style={{ backgroundColor: item.dominant_color }}
            />
          )}
        </div>
        <div className="flex items-center justify-between gap-1 text-[11px] text-muted">
          <span className="truncate">{item.source_name || KIND_LABEL[item.kind]}</span>
          <div className="flex shrink-0 items-center gap-1.5">
            {item.rating > 0 && (
              <span className="flex items-center gap-0.5 font-medium text-amber-500" title={`评分 ${item.rating} 星`}>
                <Star className="h-2.5 w-2.5" fill="currentColor" />
                {item.rating}
              </span>
            )}
            <span>{formatBytes(item.size_bytes)}</span>
          </div>
        </div>
        {item.tag_ids?.length > 0 && (
          <div className="flex flex-wrap gap-1 pt-0.5">
            {item.tag_ids.slice(0, 3).map((tid) => {
              const t = tagsById.get(tid)
              if (!t) return null
              return (
                <span key={tid} className="rounded bg-surface-strong px-1.5 py-0.5 text-[10px] text-muted">
                  #{t.name}
                </span>
              )
            })}
            {item.tag_ids.length > 3 && <span className="text-[10px] text-muted">+{item.tag_ids.length - 3}</span>}
          </div>
        )}
        {item.license_type && item.license_type !== 'unknown' && (
          <div className="mt-auto pt-0.5">
            <span className={`inline-block rounded border px-1.5 py-0 text-[10px] ${lic.badge}`}>{lic.label}</span>
          </div>
        )}
      </div>
    </div>
  )
}

/**
 * 渲染素材中心并响应宿主的模块切换。参数 active 表示当前是否位于前台。
 * 返回素材页面元素，加载失败由页面内提示处理；后台保留的页面不能覆盖当前地址。
 */
export function AssetsModule({ active }: { active: boolean }) {
  const { notify } = useShell()
  const { playTrack: playAudioDock } = useAudioPlayer()

  const [caps, setCaps] = useState<AssetCapabilities | null>(null)
  const [counts, setCounts] = useState<AssetCounts | null>(null)
  const [sources, setSources] = useState<AssetSource[]>([])
  const [tagGroups, setTagGroups] = useState<AssetTagGroup[]>([])
  const [tags, setTags] = useState<AssetTag[]>([])
  const [collections, setCollections] = useState<AssetCollection[]>([])
  const [savedFilters, setSavedFilters] = useState<AssetSavedFilter[]>([])

  // Navigation & filters
  const [navMode, setNavMode] = useState<NavMode>('logic')
  const [logicView, setLogicView] = useState<LogicView>('all')
  const [activeSourceId, setActiveSourceId] = useState<string>('')
  const [browsePrefix, setBrowsePrefix] = useState<string>('')

  const [searchQ, setSearchQ] = useState('')
  const [selectedTagIds, setSelectedTagIds] = useState<string[]>([])
  const [aspectFilter, setAspectFilter] = useState('')
  const [ratingFilter, setRatingFilter] = useState('')
  const [colorFilter, setColorFilter] = useState('')
  const [licenseFilter, setLicenseFilter] = useState('')
  const [prefs, setPrefs] = useState(loadViewPrefs)
  const changePrefs = (patch: Partial<ViewPrefs>) => {
    const next = { ...prefs, ...patch }
    setPrefs(next)
    try {
      localStorage.setItem(VIEW_PREFS_KEY, JSON.stringify(next))
    } catch {
      // still applies until the page reloads
    }
  }
  const viewMode = prefs.view
  const inCollection = navMode === 'logic' && logicView.startsWith('collection:')
  const sortBy = inCollection ? prefs.collectionSort : prefs.sort
  const [showFilters, setShowFilters] = useState(false)

  const [activeAssetId, setActiveAssetId] = useState<string | null>(null)
  const [lightboxAssetId, setLightboxAssetId] = useState<string | null>(null)
  const [lightboxSeed, setLightboxSeed] = useState<{ item?: AssetView; playUrl?: string }>({})
  const [syncedRating, setSyncedRating] = useState<{ id: string; rating: number } | null>(null)
  const lightboxDirtyRef = useRef(false)

  // Modals & uploads
  const [sourceModalOpen, setSourceModalOpen] = useState(false)
  const [editingSource, setEditingSource] = useState<AssetSource | null>(null)
  const [scanningId, setScanningId] = useState<string | null>(null)
  const [jobs, setJobs] = useState<AssetJob[]>([])
  const [dragOver, setDragOver] = useState(false)
  const fileInputRef = useRef<HTMLInputElement | null>(null)

  // Quick modals for Collection / Tag / Credits / Batch
  const [collDialog, setCollDialog] = useState<{ initial: AssetCollection | null } | null>(null)
  const [tagsOpen, setTagsOpen] = useState(false)
  const [filterDialog, setFilterDialog] = useState<{ rename?: AssetSavedFilter; query?: AssetListQuery } | null>(null)
  const [creditsModal, setCreditsModal] = useState<{ title: string; text: string; warnings: string[] } | null>(null)
  const [exportColl, setExportColl] = useState<AssetCollection | null>(null)
  const [insightsOpen, setInsightsOpen] = useState(false)
  const [studioEnabled, setStudioEnabled] = useState<boolean>(() => loadStudioEnabled())
  const [studioFiles, setStudioFiles] = useState<File[] | null>(null)
  const [confirmState, setConfirmState] = useState<ConfirmState | null>(null)
  const runner = useBatchRunner()

  const tagsById = useMemo(() => new Map(tags.map((t) => [t.id, t])), [tags])
  const writableSources = useMemo(() => sources.filter((s) => !s.read_only), [sources])
  const defaultUploadSource = useMemo(
    () => writableSources.find((s) => s.is_default) || writableSources[0] || null,
    [writableSources],
  )

  const capsLoadedRef = useRef(false)
  const loadMeta = useCallback(async () => {
    try {
      const [c, cnt, srcs, grps, tgs, colls, flts] = await Promise.all([
        capsLoadedRef.current ? Promise.resolve(null) : assetsApi.capabilities(),
        assetsApi.counts(),
        assetsApi.listSources(),
        assetsApi.listTagGroups(),
        assetsApi.listTags(),
        assetsApi.listCollections(),
        assetsApi.listSavedFilters(),
      ])
      if (c) {
        capsLoadedRef.current = true
        setCaps(c)
      }
      setCounts(cnt)
      setSources(srcs)
      setTagGroups(grps)
      setTags(tgs)
      setCollections(colls)
      setSavedFilters(flts)
    } catch (e) {
      notify(e instanceof Error ? e.message : String(e), true)
    }
  }, [notify])

  const settledQ = useDebounced(searchQ.trim())
  const filtersOn = Boolean(aspectFilter || ratingFilter || colorFilter || licenseFilter || selectedTagIds.length)
  const narrowed = filtersOn || settledQ !== ''
  const activeFilter = navMode === 'logic' && logicView.startsWith('filter:') ? savedFilters.find((f) => f.id === logicView.slice(7)) : undefined

  const query = useMemo(() => {
    const params: AssetListQuery = {
      q: settledQ || undefined,
      tag_ids: selectedTagIds.length ? selectedTagIds : undefined,
      aspect: aspectFilter || undefined,
      color: colorFilter || undefined,
      license: licenseFilter || undefined,
      sort: sortBy,
    }
    if (ratingFilter.startsWith('eq:')) params.rating = Number(ratingFilter.slice(3))
    else if (ratingFilter.startsWith('min:')) params.min_rating = Number(ratingFilter.slice(4))

    if (navMode === 'storage') {
      if (!activeSourceId) return null
      // A plain folder shows its own files; searching or filtering also looks into its subfolders.
      return { ...params, source_id: activeSourceId, prefix: browsePrefix || undefined, direct: !narrowed }
    }
    if (logicView === 'favorite') params.favorite = true
    else if (logicView === 'untagged') params.untagged = true
    else if (logicView === 'trashed') params.trashed = true
    else if (logicView === 'missing') params.missing = true
    else if (logicView.startsWith('kind:')) params.kind = logicView.slice(5)
    else if (logicView.startsWith('collection:')) params.collection_id = logicView.slice(11)
    else if (activeFilter) {
      // What is set on screen replaces the same condition of the saved filter; tags add up.
      const saved = { ...(activeFilter.query as AssetListQuery) }
      if (ratingFilter) {
        delete saved.rating
        delete saved.min_rating
      }
      const own = Object.fromEntries(Object.entries(params).filter(([, v]) => v !== undefined))
      return { ...saved, ...own, tag_ids: [...new Set([...selectedTagIds, ...(saved.tag_ids ?? [])])] }
    }
    return params
  }, [navMode, activeSourceId, browsePrefix, settledQ, narrowed, selectedTagIds, aspectFilter, ratingFilter, colorFilter, licenseFilter, sortBy, logicView, activeFilter])

  const list = useAssetList(active ? query : null, { refreshOnResume: false })
  const { items, total, loading, hasMore, loadMore, refresh: loadItems, patchItem } = list
  const inFolder = navMode === 'storage' && !narrowed
  const folders = useAssetFolders(active && inFolder ? activeSourceId : '', browsePrefix, list.revision)
  const selection = useAssetSelection(items, list.key)

  // Sorting by hand: only where the whole order is visible, not in a filtered part of it.
  const arranging = inCollection && sortBy === 'collection' && !narrowed
  const [draggedIds, setDraggedIds] = useState<string[]>([])
  const [dropId, setDropId] = useState('')
  /** Something dragged from this page, not files from outside. */
  const ownDrag = useRef(false)
  const endDrag = () => {
    ownDrag.current = false
    setDraggedIds([])
    setDropId('')
  }

  const scroller = useRef<HTMLDivElement | null>(null)
  useEffect(() => {
    if (!loading) scroller.current?.scrollTo(0, 0)
  }, [list.key, loading])

  const resetFilters = () => {
    setAspectFilter('')
    setRatingFilter('')
    setColorFilter('')
    setLicenseFilter('')
    setSelectedTagIds([])
  }

  const metaLoadedRef = useRef(false)
  const dirtyRef = useRef(false)
  useEffect(() => {
    if (!active) return
    if (!metaLoadedRef.current) {
      metaLoadedRef.current = true
      dirtyRef.current = false
      void loadMeta()
      return
    }
    if (dirtyRef.current) {
      dirtyRef.current = false
      void loadMeta()
      loadItems()
    }
  }, [active, loadMeta, loadItems])

  // Live refresh on multi-tab or multi-device sync events
  useLiveEvent((ev) => {
    if (ev.type !== 'assets.changed' && ev.type !== 'reset') return
    if (!active) {
      dirtyRef.current = true
      return
    }
    void loadMeta()
    // Rating in the lightbox must not reshuffle the images it steps through.
    if (lightboxAssetId) lightboxDirtyRef.current = true
    else loadItems()
  })

  // The lightbox steps through loaded images: fetch more before it runs out.
  useEffect(() => {
    if (!lightboxAssetId || !hasMore || list.loadingMore || list.moreError) return
    const at = items.findIndex((it) => it.id === lightboxAssetId)
    if (at >= 0 && items.slice(at + 1).filter((it) => it.kind === 'image').length < 3) loadMore()
  }, [lightboxAssetId, hasMore, list.loadingMore, list.moreError, items, loadMore])

  useEscape(active && selection.ids.length > 0 && !lightboxAssetId, selection.clear)

  // Ctrl/Cmd+A selects everything loaded instead of the page text.
  const selectAllRef = useRef(selection.selectAll)
  selectAllRef.current = selection.selectAll
  useEffect(() => {
    if (!active || lightboxAssetId) return
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key.toLowerCase() !== 'a' || !(e.ctrlKey || e.metaKey) || e.shiftKey || e.altKey) return
      if (e.defaultPrevented || isTypingTarget(e.target) || document.querySelector('[aria-modal="true"]')) return
      e.preventDefault()
      selectAllRef.current()
    }
    window.addEventListener('keydown', onKeyDown)
    return () => window.removeEventListener('keydown', onKeyDown)
  }, [active, lightboxAssetId])

  // 侧栏切换只改变宿主的活动模块，刷新时宿主却优先读取地址。每次回到前台都要同步，
  // 已指向素材的链接则保留完整路径，避免覆盖素材集、存储源或详情 ID。地址不参与多端同步。
  useEffect(() => {
    if (active && readHash().module !== 'assets') writeHash('assets', '')
  }, [active])

  // 解析素材集、存储源和单个素材的深链接。
  useEffect(() => {
    const applyHash = () => {
      const h = window.location.hash.replace(/^#\/?/, '')
      if (!h.startsWith('assets/')) return
      const [, kind = '', arg = ''] = h.split('/')
      const id = decodeURIComponent(arg)
      if (!id) return
      if (kind === 'collection') {
        setNavMode('logic')
        setLogicView(`collection:${id}`)
      } else if (kind === 'source') {
        setNavMode('storage')
        setActiveSourceId(id)
        setBrowsePrefix('')
      } else if (kind === 'item') {
        setActiveAssetId(id)
      }
    }
    applyHash()
    const locEv = locationEvent()
    window.addEventListener(locEv, applyHash)
    window.addEventListener('hashchange', applyHash)
    return () => {
      window.removeEventListener(locEv, applyHash)
      window.removeEventListener('hashchange', applyHash)
    }
  }, [])

  const uploadQueue = useUploadQueue({
    onUploaded: () => {
      void loadMeta()
      loadItems()
    },
    onNotify: notify,
  })

  const trackJob = useCallback((job: AssetJob) => {
    setJobs((prev) => [job, ...prev.filter((j) => j.id !== job.id)])
  }, [])

  const runningJobs = useMemo(() => jobs.filter((j) => j.status === 'running'), [jobs])

  const jobsCheckedRef = useRef(false)
  // Load any running background jobs once on first entry (SSE assets.changed refreshes when needed).
  useEffect(() => {
    if (!active || jobsCheckedRef.current) return
    jobsCheckedRef.current = true
    assetsApi
      .listJobs()
      .then((list) => setJobs(list.filter((j) => j.status === 'running')))
      .catch(() => {})
  }, [active])

  // Poll active background jobs until finished, then refresh view and notify user.
  const prevRunningRef = useRef<Set<string>>(new Set())
  useEffect(() => {
    if (runningJobs.length === 0) return
    for (const j of runningJobs) prevRunningRef.current.add(j.id)
    const timer = window.setInterval(async () => {
      try {
        const latest = await assetsApi.listJobs()
        const byId = new Map(latest.map((j) => [j.id, j]))
        let anyDone = false
        for (const id of Array.from(prevRunningRef.current)) {
          const cur = byId.get(id)
          if (cur && cur.status !== 'running') {
            prevRunningRef.current.delete(id)
            anyDone = true
            if (cur.status === 'success') {
              notify(`${cur.title}完成${cur.message ? `：${cur.message}` : ''}`)
            } else if (cur.status === 'cancelled') {
              notify(`${cur.title}已取消`)
            } else {
              notify(`${cur.title}失败：${cur.error || cur.message || '未知错误'}`, true)
            }
          }
        }
        const stillRunning = latest.filter((j) => j.status === 'running')
        setJobs(stillRunning)
        const scanningJob = stillRunning.find((j) => j.kind === 'scan')
        setScanningId(scanningJob?.source_id || null)
        if (anyDone) {
          void loadMeta()
          loadItems()
        }
      } catch {
        // ignore transient polling failure
      }
    }, 800)
    return () => window.clearInterval(timer)
  }, [runningJobs, loadItems, loadMeta, notify])

  const handleUploadFiles = useCallback(
    async (files: FileList | File[]) => {
      const list = Array.from(files)
      if (list.length === 0) return
      const targetSrc =
        (navMode === 'storage' && sources.find((s) => s.id === activeSourceId && !s.read_only)) || defaultUploadSource
      if (!targetSrc) {
        notify('请先新增一个可写的 OSS 桶或本机目录存储源', true)
        setEditingSource(null)
        setSourceModalOpen(true)
        return
      }
      const collId = logicView.startsWith('collection:') ? logicView.slice(11) : undefined
      uploadQueue.enqueue(list, targetSrc, {
        prefix: navMode === 'storage' ? browsePrefix : undefined,
        collectionId: collId,
      })
    },
    [navMode, sources, activeSourceId, defaultUploadSource, logicView, browsePrefix, notify, uploadQueue],
  )

  const handleIncomingFiles = useCallback(
    (files: FileList | File[]) => {
      const list = Array.from(files)
      if (list.length === 0) return
      const hasProcessableImg = list.some((f) => {
        if (!f.type.startsWith('image/')) return false
        if (f.type === 'image/gif' || f.type === 'image/svg+xml' || f.type === 'image/tiff' || f.type === 'image/heic' || f.type === 'image/heif') {
          return false
        }
        return !/\.(tif|tiff|heic|heif)$/i.test(f.name)
      })
      if (studioEnabled && hasProcessableImg) {
        setStudioFiles(list)
        return
      }
      void handleUploadFiles(list)
    },
    [studioEnabled, handleUploadFiles],
  )

  // Global paste image upload when module is active
  useEffect(() => {
    if (!active) return
    const onPaste = (e: ClipboardEvent) => {
      const target = e.target as HTMLElement | null
      if (target && (target.tagName === 'INPUT' || target.tagName === 'TEXTAREA' || target.isContentEditable)) return
      const files = Array.from(e.clipboardData?.files || []).filter((f) => f.type.startsWith('image/'))
      if (files.length > 0) {
        e.preventDefault()
        handleIncomingFiles(files)
      }
    }
    window.addEventListener('paste', onPaste)
    return () => window.removeEventListener('paste', onPaste)
  }, [active, handleIncomingFiles])

  const handleScan = async (src: AssetSource) => {
    setScanningId(src.id)
    try {
      const job = await assetsApi.startScanJob(src.id)
      trackJob(job)
      notify(`已启动后台扫描「${src.name}」`)
    } catch (e) {
      setScanningId(null)
      notify(e instanceof Error ? e.message : String(e), true)
    }
  }

  /** The conditions on screen, without paging, order or tags that no longer exist. */
  const currentFilterQuery = (): AssetListQuery => {
    const { sort: _sort, direct: _direct, ...conditions } = query ?? {}
    const tagIds = conditions.tag_ids?.filter((id) => tagsById.has(id))
    return { ...conditions, tag_ids: tagIds?.length ? tagIds : undefined }
  }

  const updateActiveFilter = async () => {
    if (!activeFilter) return
    try {
      await assetsApi.updateSavedFilter(activeFilter.id, { query: currentFilterQuery() as Record<string, unknown> })
      notify(`已更新智能筛选「${activeFilter.name}」`)
      setSearchQ('')
      resetFilters()
      void loadMeta()
    } catch (e) {
      notify(e instanceof Error ? e.message : String(e), true)
    }
  }

  const submitFilterName = async (name: string) => {
    if (filterDialog?.rename) {
      await assetsApi.updateSavedFilter(filterDialog.rename.id, { name })
    } else {
      await assetsApi.createSavedFilter({ name, query: (filterDialog?.query ?? {}) as Record<string, unknown> })
      notify('已保存智能筛选')
    }
    void loadMeta()
  }

  const confirmDeleteFilter = (f: AssetSavedFilter) =>
    setConfirmState({
      title: `删除智能筛选「${f.name}」`,
      description: '只删除这组筛选条件，素材不受影响。',
      confirmLabel: '删除',
      danger: true,
      onConfirm: async () => {
        try {
          await assetsApi.deleteSavedFilter(f.id)
          setLogicView((cur) => (cur === `filter:${f.id}` ? 'all' : cur))
          void loadMeta()
        } catch (e) {
          notify(e instanceof Error ? e.message : String(e), true)
        }
      },
    })

  const confirmDeleteCollection = (c: AssetCollection) =>
    setConfirmState({
      title: `删除素材集「${c.name}」`,
      description: `只删除素材集和里面的排列顺序，${c.item_count ?? 0} 项素材仍留在素材库。暂时不用的素材集可以改为归档。`,
      confirmLabel: '删除素材集',
      danger: true,
      onConfirm: async () => {
        try {
          await assetsApi.deleteCollection(c.id)
          setCollDialog(null)
          setLogicView((cur) => (cur === `collection:${c.id}` ? 'all' : cur))
          notify('素材集已删除')
          void loadMeta()
        } catch (e) {
          notify(e instanceof Error ? e.message : String(e), true)
        }
      },
    })

  const confirmDeleteSource = (src: AssetSource) =>
    setConfirmState({
      title: `删除存储源「${src.name}」`,
      description: `只从面板移除这个存储源的配置，${src.kind === 's3' ? 'OSS 桶' : '本机目录'}里的原文件不会删除。改动会同步到其他设备。`,
      options: [
        {
          id: 'purge',
          label: `同时清除它的素材索引（${src.asset_count ?? 0} 项）`,
          hint: '标签、备注和打点一并删除，不可恢复。不勾选则保留这些条目，但无法再预览和下载；以后重新添加同一个存储源，会作为新素材入库。',
          danger: true,
        },
      ],
      confirmLabel: '删除存储源',
      danger: true,
      onConfirm: async (checked) => {
        try {
          await assetsApi.deleteSource(src.id, Boolean(checked.purge))
          setSourceModalOpen(false)
          if (activeSourceId === src.id) {
            setActiveSourceId(sources.find((s) => s.id !== src.id)?.id ?? '')
            setBrowsePrefix('')
          }
          notify(`已删除存储源「${src.name}」`)
          void loadMeta()
          loadItems()
        } catch (e) {
          notify(e instanceof Error ? e.message : String(e), true)
        }
      },
    })

  const moveCollection = async (id: string, before: string) => {
    try {
      await assetsApi.moveCollection(id, before)
    } catch (e) {
      notify(e instanceof Error ? e.message : String(e), true)
    }
    void loadMeta()
  }

  /** before: an asset id, 'first', or empty for the end. */
  const moveItems = async (ids: string[], before: string) => {
    if (!ids.length) return
    const moving = new Set(ids)
    const rest = items.filter((it) => !moving.has(it.id))
    const at = before === 'first' ? 0 : rest.findIndex((it) => it.id === before)
    // The end of a list that is only partly loaded is not on screen yet; the refresh shows it.
    if (at >= 0 || !hasMore) {
      const to = at < 0 ? rest.length : at
      list.reorder([...rest.slice(0, to), ...items.filter((it) => moving.has(it.id)), ...rest.slice(to)])
    }
    try {
      await assetsApi.moveCollectionItems(logicView.slice(11), items.filter((it) => moving.has(it.id)).map((it) => it.id), before)
    } catch (e) {
      notify(e instanceof Error ? e.message : String(e), true)
    }
    loadItems()
  }

  /** Dragging down drops behind the item under the pointer, dragging up in front of it. */
  const dropOn = (id: string) => {
    const from = items.findIndex((it) => it.id === draggedIds[0])
    const to = items.findIndex((it) => it.id === id)
    const after = items.slice(to + 1).find((it) => !draggedIds.includes(it.id))
    const behind = from < to && (after || !hasMore)
    void moveItems(draggedIds, behind ? (after?.id ?? '') : id)
  }

  const arrangeProps = (it: AssetView): React.HTMLAttributes<HTMLDivElement> =>
    arranging
      ? {
          draggable: true,
          onDragStart: (e) => {
            e.dataTransfer.effectAllowed = 'move'
            e.dataTransfer.setData('text/plain', it.title)
            setDraggedIds(selection.has(it.id) ? items.filter((x) => selection.has(x.id)).map((x) => x.id) : [it.id])
          },
          onDragOver: (e) => {
            if (!draggedIds.length || draggedIds.includes(it.id)) return
            e.preventDefault()
            setDropId(it.id)
          },
          onDrop: (e) => {
            if (!draggedIds.length || draggedIds.includes(it.id)) return
            e.preventDefault()
            dropOn(it.id)
          },
        }
      : {}
  const arrangeClass = (id: string) => `${draggedIds.includes(id) ? 'opacity-40' : ''} ${dropId === id ? 'ring-2 ring-primary' : ''}`

  const setCover = async (item: AssetView) => {
    try {
      await assetsApi.updateCollection(logicView.slice(11), { cover_asset_id: item.id })
      notify(`已把「${item.title}」设为封面`)
      selection.clear()
      void loadMeta()
    } catch (e) {
      notify(e instanceof Error ? e.message : String(e), true)
    }
  }

  const handleLightboxRate = useCallback(
    async (id: string, rating: number) => {
      try {
        const updated = await assetsApi.updateItem(id, { rating })
        patchItem(id, { rating: updated.rating })
        setLightboxSeed((prev) =>
          prev.item?.id === id ? { ...prev, item: { ...prev.item, rating: updated.rating } } : prev,
        )
        setSyncedRating({ id, rating: updated.rating })
        lightboxDirtyRef.current = true
      } catch (e) {
        notify(e instanceof Error ? e.message : String(e), true)
        throw e
      }
    },
    [notify, patchItem],
  )

  const handleCloseLightbox = useCallback(() => {
    setLightboxAssetId(null)
    setLightboxSeed({})
    if (lightboxDirtyRef.current) {
      lightboxDirtyRef.current = false
      loadItems()
      void loadMeta()
    }
  }, [loadItems, loadMeta])

  /** Deletes for good what the trash or the missing-files view shows; anything that left it meanwhile stays. */
  const purge = async (only: 'trashed' | 'missing', ids: string[], deleteRemote: boolean) => {
    const r = await runner.run(only === 'trashed' ? '彻底删除' : '移出缺失素材', ids, 20, (chunk) =>
      assetsApi.batchItems({ ids: chunk, action: 'delete', only, delete_remote: deleteRemote }),
    )
    if (!r) return
    const files = deleteRemote ? `（删除 OSS 原文件 ${r.remoteDeleted} 个${r.keptFiles ? `，保留 ${r.keptFiles} 个` : ''}）` : ''
    notify(`已移出素材库 ${r.affected} 项${files}${batchProblems(r)}`, r.failed.length > 0 || r.error !== '')
    selection.clear()
    void loadMeta()
    loadItems()
  }

  const confirmPurge = (only: 'trashed' | 'missing', ids: string[], opts: { title: string; samples?: string[]; sourceIds: string[] }) => {
    const withRemote = only === 'trashed' && sources.some((s) => opts.sourceIds.includes(s.id) && s.kind === 's3' && !s.read_only)
    setConfirmState({
      title: opts.title,
      description:
        only === 'trashed'
          ? `${ids.length} 项素材会永久移出素材库，标签、备注、打点和素材集关系一并删除，并同步到其他设备。存储源里的原文件默认保留，以后扫描会跳过。`
          : `${ids.length} 项素材会永久移出素材库，标签、备注和打点一并删除，并同步到其他设备。「缺失」只代表本机上次扫描的结果；执行前会再核对一次，文件还在或存储源不可访问的会跳过。`,
      impactTitle: '包括',
      impactItems: opts.samples,
      options: withRemote
        ? [
            {
              id: 'remote',
              label: '同时删除 OSS 里的原文件（不可恢复）',
              hint: '本机目录和只读存储源的原文件不会删除；文件仍被其他素材使用的，会留在回收站并列出原因。',
              danger: true,
            },
          ]
        : undefined,
      confirmLabel: only === 'trashed' ? '彻底删除' : '移出素材库',
      danger: true,
      scene: withRemote ? 'assets_delete_remote' : undefined,
      // Progress shows above the list, so the dialog does not wait for it.
      onConfirm: (checked) => void purge(only, ids, withRemote && Boolean(checked.remote)),
    })
  }

  const purgePicked = (picked: AssetView[]) =>
    confirmPurge(
      logicView === 'trashed' ? 'trashed' : 'missing',
      picked.map((it) => it.id),
      {
        title: logicView === 'trashed' ? `彻底删除 ${picked.length} 项素材` : `移出 ${picked.length} 项缺失素材`,
        samples: sampleTitles(picked.map((it) => it.title), picked.length),
        sourceIds: picked.map((it) => it.source_id),
      },
    )

  const emptyTrash = async () => {
    try {
      // The whole trash, whatever the search box and filters currently show.
      const all: AssetView[] = []
      for (;;) {
        const res = await assetsApi.listItems({ trashed: true, limit: 500, offset: all.length })
        all.push(...res.items)
        if (res.items.length === 0 || all.length >= res.total) break
      }
      if (all.length === 0) return
      confirmPurge(
        'trashed',
        all.map((it) => it.id),
        { title: '清空素材回收站', samples: sampleTitles(all.map((it) => it.title), all.length), sourceIds: all.map((it) => it.source_id) },
      )
    } catch (e) {
      notify(e instanceof Error ? e.message : String(e), true)
    }
  }

  const handlePlayAudioCard = async (item: AssetView) => {
    try {
      const p = await assetsApi.playURL(item.id, { expires_seconds: 1800 })
      playAudioDock({
        articleId: `asset:${item.id}`,
        audioUrl: p.url,
        title: item.title,
        feedTitle: item.source_name || '素材中心',
      })
    } catch (e) {
      notify(e instanceof Error ? e.message : String(e), true)
    }
  }

  const handleShowCredits = async (coll: AssetCollection) => {
    try {
      const res = await assetsApi.collectionCredits(coll.id)
      setCreditsModal({ title: coll.name, text: res.text, warnings: res.warnings || [] })
    } catch (e) {
      notify(e instanceof Error ? e.message : String(e), true)
    }
  }

  const openOrSelect = (e: React.MouseEvent, id: string) => {
    if (isSelectClick(e)) selection.toggle(id, e.shiftKey)
    else setActiveAssetId(id)
  }

  const toggleTagFilter = (tagId: string) => {
    setNavMode('logic')
    setSelectedTagIds((prev) => (prev.includes(tagId) ? prev.filter((x) => x !== tagId) : [...prev, tagId]))
  }

  const groupedTags = useMemo(() => {
    const byGroup = new Map<string, AssetTag[]>()
    const known = new Set(tagGroups.map((g) => g.id))
    for (const t of tags) {
      const k = known.has(t.group_id) ? t.group_id : ''
      const arr = byGroup.get(k) || []
      arr.push(t)
      byGroup.set(k, arr)
    }
    const list: { id: string; name: string; color: string; tags: AssetTag[] }[] = tagGroups.map((g) => ({
      id: g.id,
      name: g.name,
      color: g.color,
      tags: byGroup.get(g.id) || [],
    }))
    const ungrouped = byGroup.get('') || []
    if (ungrouped.length > 0) list.push({ id: '', name: '自由标签', color: '', tags: ungrouped })
    return list
  }, [tagGroups, tags])

  if (!active) return null

  const activeCollection = logicView.startsWith('collection:')
    ? collections.find((c) => c.id === logicView.slice(11))
    : null
  const activeSource = sources.find((s) => s.id === activeSourceId)

  const sidebar = (
    <div className="flex h-full flex-col gap-3 overflow-y-auto px-2 py-2 text-xs">
      <Segmented
        value={navMode}
        onChange={(v) => {
          setNavMode(v as NavMode)
          if (v === 'storage' && !activeSourceId && sources.length > 0) {
            setActiveSourceId(sources[0].id)
            setBrowsePrefix('')
          }
        }}
        options={[
          { value: 'logic', label: '逻辑视角' },
          { value: 'storage', label: '存储源' },
        ]}
      />

      {navMode === 'logic' ? (
        <>
          {/* Core views */}
          <div className="space-y-0.5">
            {[
              { id: 'all' as LogicView, label: '全部素材', icon: Images, count: counts?.all },
              { id: 'favorite' as LogicView, label: '星标收藏', icon: Star, count: counts?.favorite },
              { id: 'untagged' as LogicView, label: '未打标收件箱', icon: Inbox, count: counts?.untagged },
            ].map((row) => {
              const Icon = row.icon
              const isCur = logicView === row.id
              return (
                <button
                  key={row.id}
                  type="button"
                  onClick={() => setLogicView(row.id)}
                  className={`flex w-full items-center justify-between rounded-lg px-2.5 py-1.5 transition ${
                    isCur ? 'bg-primary-soft font-medium text-primary' : 'text-ink hover:bg-surface-strong'
                  }`}
                >
                  <span className="flex items-center gap-2">
                    <Icon className="h-3.5 w-3.5" /> {row.label}
                  </span>
                  {row.count !== undefined && <span className="text-[11px] opacity-70">{row.count}</span>}
                </button>
              )
            })}
          </div>

          {/* By media kind */}
          <div className="space-y-0.5">
            <div className="px-2.5 text-[10px] font-semibold uppercase tracking-wider text-muted">素材类型</div>
            {(
              [
                { k: 'image', label: '图片', icon: ImageIcon },
                { k: 'video', label: '视频片段', icon: Film },
                { k: 'audio', label: '音频 / BGM', icon: Music },
                { k: 'file', label: '其他文件', icon: FileIcon },
              ] as const
            ).map(({ k, label, icon: Icon }) => {
              const isCur = logicView === `kind:${k}`
              return (
                <button
                  key={k}
                  type="button"
                  onClick={() => setLogicView(`kind:${k}`)}
                  className={`flex w-full items-center justify-between rounded-lg px-2.5 py-1.5 transition ${
                    isCur ? 'bg-primary-soft font-medium text-primary' : 'text-ink hover:bg-surface-strong'
                  }`}
                >
                  <span className="flex items-center gap-2">
                    <Icon className="h-3.5 w-3.5" /> {label}
                  </span>
                  <span className="text-[11px] opacity-70">{counts?.by_kind?.[k] ?? 0}</span>
                </button>
              )
            })}
          </div>

          <SidebarCollections
            collections={collections}
            currentId={logicView.startsWith('collection:') ? logicView.slice(11) : ''}
            onOpen={(id) => setLogicView(`collection:${id}`)}
            onCreate={() => setCollDialog({ initial: null })}
            onEdit={(initial) => setCollDialog({ initial })}
            onMove={(id, before) => void moveCollection(id, before)}
          />

          <SidebarFilters
            filters={savedFilters}
            currentId={activeFilter?.id ?? ''}
            onOpen={(f) => setLogicView(`filter:${f.id}`)}
            onRename={(rename) => setFilterDialog({ rename })}
            onDelete={confirmDeleteFilter}
          />

          {/* Grouped tags */}
          <div className="space-y-2">
            <div className="flex items-center justify-between px-2.5">
              <span className="text-[10px] font-semibold uppercase tracking-wider text-muted">分组标签</span>
              <span className="flex items-center gap-2">
                {selectedTagIds.length > 0 && (
                  <button type="button" className="text-[11px] text-primary hover:underline" onClick={() => setSelectedTagIds([])}>
                    清空({selectedTagIds.length})
                  </button>
                )}
                <button type="button" className="text-muted hover:text-primary" title="管理标签" aria-label="管理标签" onClick={() => setTagsOpen(true)}>
                  <Settings className="h-3.5 w-3.5" />
                </button>
              </span>
            </div>
            {groupedTags.map((g) => (
              <div key={g.id || 'free'} className="space-y-1 px-2">
                <div className="flex items-center gap-1.5 text-[11px] font-medium text-muted">
                  {g.color && <span className="h-2 w-2 rounded-full" style={{ backgroundColor: g.color }} />}
                  <span>{g.name}</span>
                </div>
                {g.tags.length === 0 ? (
                  <div className="text-[11px] text-muted/60">暂无标签</div>
                ) : (
                  <div className="flex flex-wrap gap-1">
                    {g.tags.map((t) => {
                      const on = selectedTagIds.includes(t.id)
                      return (
                        <button
                          key={t.id}
                          type="button"
                          onClick={() => toggleTagFilter(t.id)}
                          className={`rounded-full border px-2 py-0.5 text-[11px] transition ${
                            on
                              ? 'border-primary bg-primary text-white'
                              : 'border-hairline-soft bg-surface text-ink hover:border-primary/50'
                          }`}
                        >
                          {t.name}
                          {(t.count ?? 0) > 0 && <span className="ml-1 opacity-70">{t.count}</span>}
                        </button>
                      )
                    })}
                  </div>
                )}
              </div>
            ))}
          </div>

          <div className="mt-auto space-y-0.5 border-t border-hairline-soft pt-2">
            {((counts?.missing ?? 0) > 0 || logicView === 'missing') && (
              <button
                type="button"
                onClick={() => setLogicView('missing')}
                title="上次扫描没有在存储源里找到原文件的素材"
                className={`flex w-full items-center justify-between rounded-lg px-2.5 py-1.5 transition ${
                  logicView === 'missing' ? 'bg-amber-500/10 font-medium text-amber-600' : 'text-muted hover:bg-surface-strong hover:text-ink'
                }`}
              >
                <span className="flex items-center gap-2">
                  <FileWarning className="h-3.5 w-3.5" /> 缺失文件
                </span>
                <span className="text-[11px]">{counts?.missing ?? 0}</span>
              </button>
            )}
            <button
              type="button"
              onClick={() => setLogicView('trashed')}
              className={`flex w-full items-center justify-between rounded-lg px-2.5 py-1.5 transition ${
                logicView === 'trashed' ? 'bg-rose-500/10 font-medium text-rose-500' : 'text-muted hover:bg-surface-strong hover:text-ink'
              }`}
            >
              <span className="flex items-center gap-2">
                <Trash2 className="h-3.5 w-3.5" /> 回收站
              </span>
              <span className="text-[11px]">{counts?.trashed ?? 0}</span>
            </button>
          </div>
        </>
      ) : (
        <div className="space-y-2">
          <div className="flex items-center justify-between px-1">
            <span className="text-[10px] font-semibold uppercase tracking-wider text-muted">已接入存储源 ({sources.length})</span>
            <button
              type="button"
              className="ui-btn px-1.5 py-0.5 text-[11px]"
              onClick={() => {
                setEditingSource(null)
                setSourceModalOpen(true)
              }}
            >
              <Plus className="h-3 w-3" /> 新增
            </button>
          </div>
          {sources.length === 0 ? (
            <div className="rounded-lg border border-dashed border-hairline-soft p-3 text-center text-muted">
              还没有配置 OSS 桶或本机目录
            </div>
          ) : (
            sources.map((src) => {
              const isCur = activeSourceId === src.id
              const scanning = scanningId === src.id
              return (
                <div
                  key={src.id}
                  onClick={() => {
                    setActiveSourceId(src.id)
                    setBrowsePrefix('')
                  }}
                  className={`cursor-pointer rounded-lg border p-2.5 transition ${
                    isCur ? 'border-primary bg-primary-soft/50' : 'border-hairline-soft bg-surface hover:border-hairline-strong'
                  }`}
                >
                  <div className="flex items-center justify-between gap-1">
                    <div className="flex min-w-0 items-center gap-1.5 font-medium text-ink">
                      {src.kind === 's3' ? <Cloud className="h-3.5 w-3.5 shrink-0 text-primary" /> : <HardDrive className="h-3.5 w-3.5 shrink-0 text-emerald-500" />}
                      <span className="truncate">{src.name}</span>
                    </div>
                    <div className="flex shrink-0 items-center gap-0.5">
                      <button
                        type="button"
                        className="rounded p-1 text-muted hover:bg-surface-strong hover:text-primary"
                        title="增量扫描纳管"
                        disabled={scanning}
                        onClick={(e) => {
                          e.stopPropagation()
                          void handleScan(src)
                        }}
                      >
                        <RefreshCw className={`h-3 w-3 ${scanning ? 'animate-spin' : ''}`} />
                      </button>
                      <button
                        type="button"
                        className="rounded p-1 text-muted hover:bg-surface-strong hover:text-ink"
                        title="编辑存储源"
                        onClick={(e) => {
                          e.stopPropagation()
                          setEditingSource(src)
                          setSourceModalOpen(true)
                        }}
                      >
                        <Pencil className="h-3 w-3" />
                      </button>
                    </div>
                  </div>
                  <div className="mt-1 flex items-center justify-between text-[11px] text-muted">
                    <span>
                      {src.asset_count ?? 0} 份 · {formatBytes(src.total_bytes ?? 0)}
                    </span>
                    <div className="flex items-center gap-1">
                      {src.read_only && <span className="rounded bg-surface-strong px-1 text-[10px]">只读</span>}
                      {src.is_default && <span className="rounded bg-primary-soft px-1 text-[10px] text-primary">默认</span>}
                    </div>
                  </div>
                  {src.kind === 'local' && !src.local_root_path && (
                    <div className="mt-1 text-[10px] text-amber-600">未绑定本机路径，点击编辑绑定</div>
                  )}
                  {src.last_scan_error && (
                    <div className="mt-1 line-clamp-2 text-[10px] text-rose-500" title={src.last_scan_error}>
                      上次扫描失败：{src.last_scan_error}
                    </div>
                  )}
                </div>
              )
            })
          )}
        </div>
      )}
    </div>
  )

  return (
    <ShellLayout
      bleed
      nav={sidebar}
      actions={
        <div className="flex items-center gap-1.5">
          <button
            type="button"
            className="ui-btn ui-btn-primary text-xs"
            onClick={() => fileInputRef.current?.click()}
          >
            <Upload className="h-3.5 w-3.5" /> 上传素材
          </button>
          <button
            type="button"
            className="ui-btn text-xs"
            onClick={() => setInsightsOpen(true)}
            title="多桶存储统计看板与 SHA-256 重复去重"
          >
            <BarChart3 className="h-3.5 w-3.5" /> 洞察 / 去重
          </button>
          <button
            type="button"
            className="ui-btn text-xs"
            onClick={() => {
              setEditingSource(null)
              setSourceModalOpen(true)
            }}
          >
            <Settings className="h-3.5 w-3.5" /> 存储源
          </button>
        </div>
      }
    >
      <input
        ref={fileInputRef}
        type="file"
        multiple
        className="hidden"
        onChange={(e) => {
          if (e.target.files) handleIncomingFiles(e.target.files)
          e.target.value = ''
        }}
      />

      <div
        className="relative flex h-full min-h-0 flex-1 overflow-hidden"
        // Dragging a thumbnail also carries a file: without this, letting go would upload the asset again.
        onDragStart={() => {
          ownDrag.current = true
        }}
        onDragEnd={endDrag}
        onDragOver={(e) => {
          if (ownDrag.current || !e.dataTransfer.types.includes('Files')) return
          e.preventDefault()
          setDragOver(true)
        }}
        onDragLeave={() => setDragOver(false)}
        onDrop={(e) => {
          setDragOver(false)
          if (ownDrag.current) {
            endDrag()
            return
          }
          e.preventDefault()
          if (e.dataTransfer.files?.length) handleIncomingFiles(e.dataTransfer.files)
        }}
      >
        {dragOver && (
          <div className="pointer-events-none absolute inset-3 z-30 flex flex-col items-center justify-center rounded-2xl border-2 border-dashed border-primary bg-primary-soft/80 backdrop-blur-sm">
            <Upload className="h-10 w-10 text-primary" />
            <div className="mt-2 text-sm font-semibold text-primary">松开立即上传到「{defaultUploadSource?.name || '默认存储源'}」</div>
            <div className="text-xs text-muted">支持图片、大体积视频（自动分片上传）与音频</div>
          </div>
        )}

        {/* Main Center Workspace */}
        <div className="flex min-w-0 flex-1 flex-col overflow-hidden">
          {/* Top toolbar */}
          <div className="space-y-2 border-b border-hairline-soft bg-canvas px-4 py-2.5">
            <div className="flex flex-wrap items-center gap-2">
              <div className="relative min-w-[200px] flex-1">
                <Search className="pointer-events-none absolute left-2.5 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-muted" />
                <input
                  className="ui-input pl-8 text-xs"
                  placeholder={
                    activeFilter?.query.q ? `正在搜索「${String(activeFilter.query.q)}」，输入其他词可替换` : '搜索素材名、备注、出处、时间码打点...'
                  }
                  value={searchQ}
                  onChange={(e) => setSearchQ(e.target.value)}
                />
              </div>

              <select className="ui-input w-auto text-xs" value={aspectFilter} onChange={(e) => setAspectFilter(e.target.value)}>
                {ASPECT_OPTIONS.map((o) => (
                  <option key={o.id} value={o.id}>
                    {o.label}
                  </option>
                ))}
              </select>

              <select
                className={`ui-input w-auto text-xs ${ratingFilter ? 'border-primary text-primary' : ''}`}
                value={ratingFilter}
                onChange={(e) => setRatingFilter(e.target.value)}
                title="按星级筛选素材"
              >
                {RATING_FILTER_OPTIONS.map((o) => (
                  <option key={o.id} value={o.id}>
                    {o.label}
                  </option>
                ))}
              </select>

              <select
                className="ui-input w-auto text-xs"
                value={sortBy}
                aria-label="排序"
                onChange={(e) => changePrefs(inCollection ? { collectionSort: e.target.value } : { sort: e.target.value })}
              >
                {inCollection && <option value="collection">素材集内顺序</option>}
                {SORT_OPTIONS.map((o) => (
                  <option key={o.id} value={o.id}>
                    {o.label}
                  </option>
                ))}
              </select>

              <button
                type="button"
                className={`ui-btn text-xs ${studioEnabled ? 'border-primary bg-primary-soft text-primary' : ''}`}
                title="开启后，上传图片前会先打开本地压缩/转 WebP/封面裁剪/去 EXIF 工作台（仅保存在本机浏览器）"
                onClick={() => {
                  const next = !studioEnabled
                  setStudioEnabled(next)
                  saveStudioEnabled(next)
                }}
              >
                <Wand2 className="h-3.5 w-3.5" /> 上传前处理{studioEnabled ? '：开' : ''}
              </button>

              <button
                type="button"
                className={`ui-btn text-xs ${showFilters || colorFilter || licenseFilter ? 'border-primary text-primary' : ''}`}
                onClick={() => setShowFilters((v) => !v)}
              >
                <SlidersHorizontal className="h-3.5 w-3.5" /> 筛选
              </button>

              <div className="flex items-center rounded-lg border border-hairline-soft bg-surface p-0.5">
                <button
                  type="button"
                  className={`rounded p-1 ${viewMode === 'grid' ? 'bg-primary text-white' : 'text-muted'}`}
                  onClick={() => changePrefs({ view: 'grid' })}
                  title="网格视图"
                >
                  <LayoutGrid className="h-3.5 w-3.5" />
                </button>
                <button
                  type="button"
                  className={`rounded p-1 ${viewMode === 'list' ? 'bg-primary text-white' : 'text-muted'}`}
                  onClick={() => changePrefs({ view: 'list' })}
                  title="列表视图"
                >
                  <List className="h-3.5 w-3.5" />
                </button>
              </div>
            </div>

            {showFilters && (
              <div className="flex flex-wrap items-center gap-3 pt-1 text-xs">
                <div className="flex items-center gap-1.5">
                  <span className="text-muted">主色调：</span>
                  {COLOR_SWATCHES.map((c) => (
                    <button
                      key={c.hex}
                      type="button"
                      title={c.name}
                      onClick={() => setColorFilter((cur) => (cur === c.hex ? '' : c.hex))}
                      className={`h-4 w-4 rounded-full border transition ${
                        colorFilter === c.hex ? 'scale-125 ring-2 ring-primary ring-offset-1' : 'border-hairline-strong'
                      }`}
                      style={{ backgroundColor: c.hex }}
                    />
                  ))}
                </div>
                <select className="ui-input w-auto text-xs" value={licenseFilter} onChange={(e) => setLicenseFilter(e.target.value)}>
                  <option value="">全部授权状态</option>
                  {(Object.keys(LICENSE_META) as AssetLicense[]).map((k) => (
                    <option key={k} value={k}>
                      {LICENSE_META[k].label}
                    </option>
                  ))}
                </select>
                {narrowed && (
                  <>
                    {(navMode === 'storage' || (logicView !== 'trashed' && logicView !== 'missing')) && (
                      <button type="button" className="ui-btn text-xs" onClick={() => setFilterDialog({ query: currentFilterQuery() })}>
                        保存为智能筛选
                      </button>
                    )}
                    {activeFilter && (
                      <button type="button" className="ui-btn text-xs" onClick={() => void updateActiveFilter()}>
                        更新「{activeFilter.name}」
                      </button>
                    )}
                    <button
                      type="button"
                      className="text-xs text-muted hover:text-ink"
                      onClick={() => {
                        setSearchQ('')
                        resetFilters()
                      }}
                    >
                      重置筛选
                    </button>
                  </>
                )}
              </div>
            )}

            {/* Collection header / Storage breadcrumb */}
            {activeCollection && navMode === 'logic' && (
              <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg bg-surface px-3 py-1.5 text-xs">
                <div className="flex min-w-0 items-center gap-2">
                  {activeCollection.cover_asset_id && <CollectionCover assetId={activeCollection.cover_asset_id} className="h-7 w-11" />}
                  <div className="min-w-0">
                    <span className="font-semibold text-ink">{activeCollection.name}</span>
                    {activeCollection.archived && <span className="ml-2 rounded bg-surface-strong px-1 text-[10px] text-muted">已归档</span>}
                    {activeCollection.description && <span className="ml-2 text-muted">{activeCollection.description}</span>}
                    {arranging && items.length > 1 && <span className="ml-2 text-muted-soft">拖动素材可调整顺序</span>}
                  </div>
                </div>
                <div className="flex flex-wrap items-center gap-1.5">
                  <button type="button" className="ui-btn text-xs" onClick={() => setCollDialog({ initial: activeCollection })}>
                    <Pencil className="h-3.5 w-3.5" /> 编辑
                  </button>
                  <button type="button" className="ui-btn text-xs" onClick={() => setExportColl(activeCollection)}>
                    <FolderOutput className="h-3.5 w-3.5" /> 落地剪辑目录
                  </button>
                  <button type="button" className="ui-btn text-xs" onClick={() => void handleShowCredits(activeCollection)}>
                    <Copy className="h-3.5 w-3.5" /> 导出版权署名清单
                  </button>
                </div>
              </div>
            )}

            {navMode === 'logic' && logicView === 'trashed' && (counts?.trashed ?? 0) > 0 && (
              <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg bg-surface px-3 py-1.5 text-xs text-muted">
                <span>回收站里的素材可以随时还原，重新扫描也不会把它们带回素材库。</span>
                <button type="button" className="ui-btn text-xs text-rose-500" disabled={runner.progress !== null} onClick={() => void emptyTrash()}>
                  <Trash2 className="h-3.5 w-3.5" /> 清空回收站
                </button>
              </div>
            )}

            {navMode === 'logic' && logicView === 'missing' && (
              <div className="rounded-lg bg-surface px-3 py-1.5 text-xs text-muted">
                本机上次扫描没有找到这些文件。把文件放回原位后重新扫描，标记会自动消失，标签和备注都还在；确定不要了再移出素材库。
              </div>
            )}

            {navMode === 'storage' && selectedTagIds.length > 0 && (
              <div className="flex flex-wrap items-center gap-1.5 text-xs">
                <span className="text-muted">标签筛选：</span>
                {selectedTagIds.map((id) => (
                  <button
                    key={id}
                    type="button"
                    className="flex items-center gap-1 rounded-full border border-primary bg-primary-soft px-2 py-0.5 text-[11px] text-primary"
                    title="移除这个标签条件"
                    onClick={() => setSelectedTagIds((prev) => prev.filter((x) => x !== id))}
                  >
                    {tagsById.get(id)?.name ?? '已删除的标签'} <X className="h-3 w-3" />
                  </button>
                ))}
              </div>
            )}

            {navMode === 'storage' && activeSource && (
              <div className="flex items-center justify-between gap-2 text-xs">
                <div className="flex flex-wrap items-center gap-1 text-muted">
                  <button type="button" className="font-medium text-ink hover:text-primary" onClick={() => setBrowsePrefix('')}>
                    {activeSource.name}
                  </button>
                  {browsePrefix
                    .split('/')
                    .filter(Boolean)
                    .map((seg, i, arr) => {
                      const target = arr.slice(0, i + 1).join('/') + '/'
                      return (
                        <span key={target} className="flex items-center gap-1">
                          <ChevronRight className="h-3 w-3" />
                          <button type="button" className="hover:text-primary" onClick={() => setBrowsePrefix(target)}>
                            {seg}
                          </button>
                        </span>
                      )
                    })}
                  {narrowed && <span className="ml-1 text-[11px]">（含子目录）</span>}
                </div>
                <button
                  type="button"
                  className="ui-btn text-xs"
                  disabled={scanningId === activeSource.id}
                  onClick={() => void handleScan(activeSource)}
                >
                  <RefreshCw className={`h-3.5 w-3.5 ${scanningId === activeSource.id ? 'animate-spin' : ''}`} />
                  增量扫描本源
                </button>
              </div>
            )}
          </div>

          <UploadQueue
            entries={uploadQueue.entries}
            onCancel={uploadQueue.cancel}
            onRetry={uploadQueue.retry}
            onDismiss={uploadQueue.dismiss}
            onClearFinished={uploadQueue.clearFinished}
          />

          {runningJobs.length > 0 && (
            <div className="space-y-1 border-b border-hairline-soft bg-primary-soft/50 px-4 py-2 text-xs">
              {runningJobs.map((j) => (
                <div key={j.id} className="flex items-center gap-3">
                  <Loader2 className="h-3.5 w-3.5 shrink-0 animate-spin text-primary" />
                  <span className="truncate font-medium text-ink">{j.title}</span>
                  {j.total > 0 ? (
                    <>
                      <div className="h-1.5 flex-1 overflow-hidden rounded-full bg-surface-strong">
                        <div className="h-full bg-primary transition-all" style={{ width: `${Math.round((j.done / j.total) * 100)}%` }} />
                      </div>
                      <span className="shrink-0 font-mono text-primary">
                        {j.done}/{j.total}
                      </span>
                    </>
                  ) : (
                    <span className="flex-1 truncate text-muted">{j.message || '后台执行中…'}</span>
                  )}
                  <button
                    type="button"
                    className="ui-btn px-2 py-0.5 text-[11px]"
                    onClick={() => void assetsApi.cancelJob(j.id)}
                  >
                    取消
                  </button>
                </div>
              ))}
            </div>
          )}

          {runner.progress && (
            <div className="flex items-center gap-3 border-b border-hairline-soft bg-primary-soft/50 px-4 py-2 text-xs">
              <Loader2 className="h-3.5 w-3.5 animate-spin text-primary" />
              <span className="truncate font-medium text-ink">{runner.progress.label}</span>
              <div className="h-1.5 flex-1 overflow-hidden rounded-full bg-surface-strong">
                <div className="h-full bg-primary transition-all" style={{ width: `${(runner.progress.done / runner.progress.total) * 100}%` }} />
              </div>
              <span className="font-mono text-primary">
                {runner.progress.done}/{runner.progress.total}
              </span>
              <button type="button" className="ui-btn text-xs" disabled={runner.progress.stopping} onClick={runner.stop}>
                {runner.progress.stopping ? '正在停止…' : '停止'}
              </button>
            </div>
          )}

          {/* Content Scroll Area */}
          <div ref={scroller} className="flex-1 overflow-y-auto p-4">
            {/* A deleted source can leave its assets behind: those stay visible. */}
            {sources.length === 0 && (navMode === 'storage' || (items.length === 0 && !narrowed && !loading)) ? (
              <EmptyState
                icon={Images}
                title="先接入你的第一个 OSS 桶或本机素材目录"
                description="支持阿里云 OSS、腾讯云 COS、Cloudflare R2、七牛 Kodo、AWS S3、MinIO 以及本机大视频素材盘。配置好前缀白名单即可秒级扫描纳管存量文件。"
                action={
                  <button
                    type="button"
                    className="ui-btn ui-btn-primary"
                    onClick={() => {
                      setEditingSource(null)
                      setSourceModalOpen(true)
                    }}
                  >
                    <Plus className="h-4 w-4" /> 新增存储源
                  </button>
                }
              />
            ) : list.error ? (
              <EmptyState
                icon={Images}
                title="素材列表加载失败"
                description={list.error}
                action={
                  <button type="button" className="ui-btn" onClick={loadItems}>
                    <RefreshCw className="h-4 w-4" /> 重试
                  </button>
                }
              />
            ) : loading && items.length === 0 ? (
              <div className="flex h-48 items-center justify-center text-muted">
                <Loader2 className="h-6 w-6 animate-spin" />
              </div>
            ) : (
              <div className={`space-y-4 ${loading ? 'pointer-events-none opacity-60' : ''}`}>
                {/* Subfolders in storage browse view */}
                {folders.length > 0 && (
                  <div className="grid grid-cols-2 gap-2 sm:grid-cols-3 md:grid-cols-4 xl:grid-cols-6">
                    {folders.map((f) => (
                      <button
                        key={f.prefix}
                        type="button"
                        onClick={() => setBrowsePrefix(f.prefix)}
                        className="flex items-center gap-2 rounded-lg border border-hairline-soft bg-surface px-3 py-2 text-left text-xs transition hover:border-primary hover:text-primary"
                      >
                        <Folder className="h-4 w-4 shrink-0 text-amber-500" />
                        <span className="min-w-0 flex-1 truncate font-medium">{f.name}</span>
                        <span className="text-[11px] text-muted">{f.count}</span>
                      </button>
                    ))}
                  </div>
                )}

                {items.length > 0 && (
                  <div className="flex items-center justify-between gap-2 text-xs text-muted">
                    <span>共 {total} 项</span>
                    <button
                      type="button"
                      className="hover:text-primary"
                      title="Ctrl+A 全选，Shift 点击连选，Esc 取消"
                      onClick={selection.ids.length === items.length ? selection.clear : selection.selectAll}
                    >
                      {selection.ids.length === items.length ? '取消全选' : hasMore ? `全选已加载的 ${items.length} 项` : '全选'}
                    </button>
                  </div>
                )}

                {items.length === 0 && narrowed ? (
                  <EmptyState
                    icon={Images}
                    title="没有符合条件的素材"
                    description="换个关键词，或清除筛选条件再试。"
                    action={
                      <button
                        type="button"
                        className="ui-btn"
                        onClick={() => {
                          setSearchQ('')
                          resetFilters()
                        }}
                      >
                        清除搜索和筛选
                      </button>
                    }
                  />
                ) : items.length === 0 && folders.length > 0 ? (
                  <div className="py-6 text-center text-xs text-muted">这一层没有直接存放的文件，请进入子目录查看</div>
                ) : items.length === 0 ? (
                  <EmptyState
                    icon={Images}
                    title="当前视图没有素材"
                    description="可以直接拖入图片/音视频文件上传，Ctrl+V 粘贴截图，或在「存储源」视角点击增量扫描纳管桶内已有文件。"
                  />
                ) : viewMode === 'grid' ? (
                  <div className="grid grid-cols-2 gap-3 sm:grid-cols-3 lg:grid-cols-3 xl:grid-cols-4 2xl:grid-cols-5">
                    {items.map((it) => (
                      <div key={it.id} {...arrangeProps(it)} className={`grid min-w-0 rounded-xl ${arrangeClass(it.id)}`}>
                        <AssetGridCard
                          item={it}
                          active={activeAssetId === it.id}
                          selected={selection.has(it.id)}
                          selecting={selection.ids.length > 0}
                          tagsById={tagsById}
                          onSelect={(e) => openOrSelect(e, it.id)}
                          onZoomImage={() => {
                            setActiveAssetId(it.id)
                            setLightboxSeed({ item: it })
                            setLightboxAssetId(it.id)
                          }}
                          onToggleCheck={(range) => selection.toggle(it.id, range)}
                          onCopyUrl={async () => {
                            const ok = await copyText(assetLink(it))
                            notify(ok ? copiedLabel('已复制图片链接', assetLink(it)) : COPY_FAILED, !ok)
                          }}
                          onCopyMd={async () => {
                            const ok = await copyText(`![${it.title}](${assetEmbedURL(it)})`)
                            notify(ok ? copiedLabel('已复制 Markdown', assetEmbedURL(it)) : COPY_FAILED, !ok)
                          }}
                          onPlayAudio={() => void handlePlayAudioCard(it)}
                        />
                      </div>
                    ))}
                  </div>
                ) : (
                  <div className="divide-y divide-hairline-soft overflow-hidden rounded-xl border border-hairline-soft bg-surface">
                    {items.map((it) => (
                      <div
                        key={it.id}
                        {...arrangeProps(it)}
                        onClick={(e) => openOrSelect(e, it.id)}
                        onMouseDown={keepTextUnselected}
                        onDoubleClick={(e) => {
                          if (it.kind === 'image' && !isSelectClick(e)) {
                            setActiveAssetId(it.id)
                            setLightboxSeed({ item: it })
                            setLightboxAssetId(it.id)
                          }
                        }}
                        className={`flex cursor-pointer items-center gap-3 px-3 py-2 text-xs transition ${
                          activeAssetId === it.id ? 'bg-primary-soft/50' : 'hover:bg-surface-strong'
                        } ${dropId === it.id ? 'ring-inset' : ''} ${arrangeClass(it.id)}`}
                      >
                        <input
                          type="checkbox"
                          checked={selection.has(it.id)}
                          aria-label={`选择 ${it.title}`}
                          onClick={(e) => e.stopPropagation()}
                          onChange={(e) => selection.toggle(it.id, (e.nativeEvent as MouseEvent).shiftKey)}
                        />
                        <div
                          className={`h-9 w-12 shrink-0 overflow-hidden rounded bg-surface-strong ${it.kind === 'image' ? 'cursor-zoom-in' : ''}`}
                          onClick={(e) => {
                            if (it.kind === 'image' && !isSelectClick(e)) {
                              e.stopPropagation()
                              setActiveAssetId(it.id)
                              setLightboxSeed({ item: it })
                              setLightboxAssetId(it.id)
                            }
                          }}
                          title={it.kind === 'image' ? '点击放大预览' : undefined}
                        >
                          {it.thumb_url ? (
                            <AssetThumbnail src={it.thumb_url} alt="" className="h-full w-full object-cover" />
                          ) : (
                            <div className="flex h-full w-full items-center justify-center text-muted">
                              {it.kind === 'video' ? <Film className="h-4 w-4" /> : it.kind === 'audio' ? <Music className="h-4 w-4" /> : <FileIcon className="h-4 w-4" />}
                            </div>
                          )}
                        </div>
                        <div className="min-w-0 flex-1">
                          <div className="truncate font-medium text-ink">{it.title}</div>
                          <div className="truncate font-mono text-[11px] text-muted">{it.object_key}</div>
                        </div>
                        {it.rating > 0 && (
                          <span className="flex shrink-0 items-center gap-0.5 text-amber-500" title={`评分 ${it.rating} 星`}>
                            <Star className="h-3 w-3" fill="currentColor" />
                            <span>{it.rating}</span>
                          </span>
                        )}
                        <span className="hidden shrink-0 text-muted sm:inline">{it.aspect_ratio || KIND_LABEL[it.kind]}</span>
                        <span className="hidden w-16 shrink-0 text-right font-mono text-muted md:inline">{formatDuration(it.duration_ms)}</span>
                        <span className="w-20 shrink-0 text-right text-muted">{formatBytes(it.size_bytes)}</span>
                      </div>
                    ))}
                  </div>
                )}

                <LoadMore list={list} root={scroller} />
              </div>
            )}
          </div>

          <BatchBar
            view={navMode === 'logic' && (logicView === 'trashed' || logicView === 'missing') ? logicView : 'normal'}
            collectionId={navMode === 'logic' && activeCollection ? activeCollection.id : ''}
            onMove={arranging ? (to) => void moveItems(selection.ids, to === 'first' ? 'first' : '') : undefined}
            onSetCover={inCollection && activeCollection ? (item) => void setCover(item) : undefined}
            items={items}
            selection={selection}
            tags={tags}
            collections={collections}
            sources={sources}
            runner={runner}
            onPurge={purgePicked}
            onJobStarted={trackJob}
            onDone={() => {
              void loadMeta()
              loadItems()
            }}
            onNotify={notify}
          />
        </div>

        {/* Right Inspector Drawer */}
        <DetailDrawer
          assetId={activeAssetId}
          sources={sources}
          tagGroups={tagGroups}
          tags={tags}
          collections={collections}
          aiConfigured={caps?.ai_configured}
          shortcutsDisabled={Boolean(
            lightboxAssetId ||
              sourceModalOpen ||
              collDialog ||
              tagsOpen ||
              filterDialog ||
              confirmState ||
              insightsOpen ||
              exportColl ||
              studioFiles ||
              creditsModal,
          )}
          syncedRating={syncedRating}
          onClose={() => setActiveAssetId(null)}
          onChanged={() => {
            void loadMeta()
            loadItems()
          }}
          onOpenLightbox={(item, playUrl) => {
            setLightboxSeed({ item, playUrl })
            setLightboxAssetId(item.id)
          }}
          onSelectAsset={(id) => setActiveAssetId(id)}
          onNotify={notify}
          onTagCreated={(t) => setTags((prev) => (prev.some((x) => x.id === t.id) ? prev : [...prev, t]))}
        />
      </div>

      {/* Fullscreen Image Lightbox with Zoom/Pan & 0-5 Numeric Rating */}
      <ImageLightbox
        items={items}
        assetId={lightboxAssetId}
        fallbackItem={lightboxSeed.item}
        initialPlayUrl={lightboxSeed.playUrl}
        onClose={handleCloseLightbox}
        onSelect={(id) => {
          setLightboxAssetId(id)
          if (activeAssetId) setActiveAssetId(id)
        }}
        onRate={handleLightboxRate}
        onNotify={notify}
      />

      {/* Source Create / Edit Modal */}
      <SourceModal
        open={sourceModalOpen}
        initial={editingSource}
        localAllowed={caps?.local_allowed ?? true}
        onClose={() => setSourceModalOpen(false)}
        onSaved={(saved) => {
          void loadMeta()
          if (navMode === 'storage') setActiveSourceId(saved.id)
        }}
        onDelete={confirmDeleteSource}
        onNotify={notify}
      />

      {collDialog && (
        <CollectionDialog
          key={collDialog.initial?.id ?? 'new'}
          initial={collDialog.initial}
          onClose={() => setCollDialog(null)}
          onSaved={(saved, created) => {
            if (created) {
              setNavMode('logic')
              setLogicView(`collection:${saved.id}`)
            }
            void loadMeta()
          }}
          onDelete={confirmDeleteCollection}
        />
      )}

      {tagsOpen && (
        <TagManagerDialog
          groups={tagGroups}
          tags={tags}
          savedFilters={savedFilters}
          onClose={() => setTagsOpen(false)}
          onChanged={() => {
            void loadMeta()
            loadItems()
          }}
          onReplaced={(oldId, newId) =>
            setSelectedTagIds((prev) =>
              prev.includes(oldId) ? [...new Set(prev.map((id) => (id === oldId ? (newId ?? '') : id)).filter(Boolean))] : prev,
            )
          }
          onConfirm={setConfirmState}
          onNotify={notify}
        />
      )}

      {filterDialog && (
        <NameDialog
          title={filterDialog.rename ? '重命名智能筛选' : '保存为智能筛选'}
          label="名称"
          initial={filterDialog.rename?.name}
          hint={`条件：${
            describeFilter((filterDialog.rename?.query ?? filterDialog.query ?? {}) as AssetListQuery, { tags: tagsById, collections, sources }) || '无'
          }`}
          onSubmit={submitFilterName}
          onClose={() => setFilterDialog(null)}
        />
      )}

      <ConfirmModal state={confirmState} onClose={() => setConfirmState(null)} />

      {/* What a batch could not handle */}
      <Dialog
        open={runner.failures !== null}
        onClose={runner.dismissFailures}
        title={`${runner.failures?.title ?? ''}：${runner.failures?.items.length ?? 0} 项没有完成`}
        description="其余素材已处理，这些保持原样。"
        footer={
          <button type="button" className="ui-btn" onClick={runner.dismissFailures}>
            知道了
          </button>
        }
      >
        <ul className="divide-y divide-hairline-soft text-xs">
          {runner.failures?.items.map((f) => (
            <li key={f.id} className="py-2">
              <div className="font-medium text-ink">{f.title || f.id}</div>
              <div className="mt-0.5 break-words text-rose-500">{f.error}</div>
            </li>
          ))}
        </ul>
      </Dialog>

      {/* Pre-Upload Image Studio Modal */}
      <ImageStudioModal
        files={studioFiles}
        onClose={() => setStudioFiles(null)}
        onUploadProcessed={(processed) => void handleUploadFiles(processed)}
      />

      {/* Storage Analytics & SHA-256 Deduplication Modal */}
      <InsightsModal
        open={insightsOpen}
        onClose={() => setInsightsOpen(false)}
        onChanged={() => {
          void loadMeta()
          loadItems()
        }}
        onNotify={notify}
        onSelectAsset={(id) => setActiveAssetId(id)}
        onConfirm={setConfirmState}
      />

      {/* Export Collection to Local Editing Directory Modal */}
      <ExportCollectionModal
        collection={exportColl}
        localAllowed={caps?.local_allowed ?? true}
        onClose={() => setExportColl(null)}
        onNotify={notify}
      />

      {/* Credits Export Modal */}
      <Dialog
        open={Boolean(creditsModal)}
        onClose={() => setCreditsModal(null)}
        title={`版权署名清单 · ${creditsModal?.title || ''}`}
        footer={
          <div className="flex justify-end gap-2">
            <button type="button" className="ui-btn" onClick={() => setCreditsModal(null)}>
              关闭
            </button>
            <button
              type="button"
              className="ui-btn ui-btn-primary"
              disabled={!creditsModal?.text}
              onClick={async () => {
                if (!creditsModal?.text) return
                const ok = await copyText(creditsModal.text)
                notify(ok ? '已复制署名清单' : COPY_FAILED, !ok)
              }}
            >
              <Copy className="h-3.5 w-3.5" /> 一键复制
            </button>
          </div>
        }
      >
        <div className="space-y-3">
          {creditsModal?.warnings.map((w, i) => (
            <Notice key={i} tone="warn">
              {w}
            </Notice>
          ))}
          {creditsModal?.text ? (
            <pre className="max-h-64 overflow-y-auto whitespace-pre-wrap rounded-lg border border-hairline-soft bg-surface p-3 font-mono text-xs text-ink">
              {creditsModal.text}
            </pre>
          ) : (
            <div className="text-xs text-muted">当前素材集中没有需要署名的条目。</div>
          )}
        </div>
      </Dialog>
    </ShellLayout>
  )
}
