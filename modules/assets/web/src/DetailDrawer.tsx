import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import {
  Clock,
  Copy,
  Download,
  FileText,
  Film,
  FolderPlus,
  Headphones,
  Images,
  Link2,
  Loader2,
  Lock,
  Merge,
  Music,
  Plus,
  RefreshCw,
  Repeat,
  RotateCcw,
  ShieldAlert,
  Sparkles,
  Star,
  Tag as TagIcon,
  Trash2,
  X,
  ZoomIn,
} from 'lucide-react'
import { formatBytes } from './runtime'
import { useAudioPlayer } from './runtime'
import { copyText, COPY_FAILED } from './runtime'
import { ConfirmModal, type ConfirmState } from './runtime'
import {
  assetEmbedURL,
  assetLink,
  assetsApi,
  copiedLabel,
  formatDuration,
  formatTimecode,
  KIND_LABEL,
  LICENSE_META,
  type AITagSuggestion,
  type AssetCollection,
  type AssetLicense,
  type AssetMarker,
  type AssetSource,
  type AssetTag,
  type AssetTagGroup,
  type AssetUsages,
  type AssetView,
  type SimilarImageMatch,
} from './api'
import { isTypingTarget, parseRatingDigitKey } from './ImageLightbox'

interface Props {
  assetId: string | null
  sources: AssetSource[]
  tagGroups: AssetTagGroup[]
  tags: AssetTag[]
  collections: AssetCollection[]
  aiConfigured?: boolean
  shortcutsDisabled?: boolean
  syncedRating?: { id: string; rating: number } | null
  onClose: () => void
  onChanged: () => void
  onOpenLightbox?: (item: AssetView, playUrl: string) => void
  onSelectAsset?: (id: string) => void
  onNotify: (msg: string, isError?: boolean) => void
  onTagCreated: (tag: AssetTag) => void
}

export function DetailDrawer({
  assetId,
  sources,
  tagGroups,
  tags,
  collections,
  aiConfigured,
  shortcutsDisabled,
  syncedRating,
  onClose,
  onChanged,
  onOpenLightbox,
  onSelectAsset,
  onNotify,
  onTagCreated,
}: Props) {
  const { playTrack: playAudioDock } = useAudioPlayer()
  const [loading, setLoading] = useState(false)
  const [item, setItem] = useState<AssetView | null>(null)
  const [markers, setMarkers] = useState<AssetMarker[]>([])
  const [playUrl, setPlayUrl] = useState('')
  const [peaks, setPeaks] = useState<number[]>([])
  const [probing, setProbing] = useState(false)
  const [aiBusy, setAiBusy] = useState(false)
  const [aiSug, setAiSug] = useState<AITagSuggestion | null>(null)
  const [aiPickExisting, setAiPickExisting] = useState<Set<string>>(new Set())
  const [aiPickNew, setAiPickNew] = useState<Set<string>>(new Set())
  const [usages, setUsages] = useState<AssetUsages | null>(null)
  const [similarOpen, setSimilarOpen] = useState(false)
  const [similarBusy, setSimilarBusy] = useState(false)
  const [similarMatches, setSimilarMatches] = useState<SimilarImageMatch[]>([])

  // Editable form state
  const [title, setTitle] = useState('')
  const [note, setNote] = useState('')
  const [licenseType, setLicenseType] = useState<AssetLicense>('unknown')
  const [licenseSourceName, setLicenseSourceName] = useState('')
  const [licenseSourceURL, setLicenseSourceURL] = useState('')
  const [attributionText, setAttributionText] = useState('')
  const [newTagName, setNewTagName] = useState('')
  const [newTagGroupId, setNewTagGroupId] = useState('')

  // Marker composer & playback state
  const mediaRef = useRef<HTMLVideoElement | HTMLAudioElement | null>(null)
  const [markerLabel, setMarkerLabel] = useState('')
  const [markerNote, setMarkerNote] = useState('')
  const [inMs, setInMs] = useState<number | null>(null)
  const [outMs, setOutMs] = useState<number | null>(null)
  const [playPosMs, setPlayPosMs] = useState(0)
  const [mediaDurMs, setMediaDurMs] = useState(0)
  const [loopMarkerId, setLoopMarkerId] = useState<string | null>(null)
  const [playRate, setPlayRate] = useState(1)

  // Safe delete dialog
  const [confirmState, setConfirmState] = useState<ConfirmState | null>(null)

  const source = useMemo(() => sources.find((s) => s.id === item?.source_id), [sources, item?.source_id])

  const load = useCallback(async () => {
    if (!assetId) {
      setItem(null)
      setMarkers([])
      setPlayUrl('')
      setPeaks([])
      return
    }
    setLoading(true)
    try {
      const res = await assetsApi.getItem(assetId)
      setItem(res.item)
      setMarkers(res.markers || [])
      setTitle(res.item.title)
      setNote(res.item.note || '')
      setLicenseType(res.item.license_type || 'unknown')
      setLicenseSourceName(res.item.license_source_name || '')
      setLicenseSourceURL(res.item.license_source_url || '')
      setAttributionText(res.item.attribution_text || '')
      setInMs(null)
      setOutMs(null)
      setPlayPosMs(0)
      setMediaDurMs(res.item.duration_ms || 0)
      setLoopMarkerId(null)
      setPlayRate(1)
      setAiSug(null)
      setUsages(null)
      setSimilarOpen(false)
      setSimilarMatches([])

      assetsApi
        .itemUsages(res.item.id)
        .then(setUsages)
        .catch(() => setUsages(null))

      if (res.item.kind === 'video' || res.item.kind === 'audio' || res.item.kind === 'image') {
        try {
          const p = await assetsApi.playURL(res.item.id, { expires_seconds: 1800 })
          setPlayUrl(p.url)
        } catch {
          setPlayUrl(res.item.public_url || res.item.thumb_url || '')
        }
      } else {
        setPlayUrl('')
      }
      if (res.item.kind === 'audio') {
        assetsApi
          .waveform(res.item.id)
          .then((w) => setPeaks(w.peaks || []))
          .catch(() => setPeaks([]))
      } else {
        setPeaks([])
      }
    } catch (e) {
      onNotify(e instanceof Error ? e.message : String(e), true)
    } finally {
      setLoading(false)
    }
  }, [assetId, onNotify])

  useEffect(() => {
    void load()
  }, [load])

  // Keep drawer star rating in sync when rated inside ImageLightbox
  useEffect(() => {
    if (!syncedRating) return
    setItem((prev) => (prev && prev.id === syncedRating.id ? { ...prev, rating: syncedRating.rating } : prev))
  }, [syncedRating])

  const patchItem = useCallback(
    async (patch: Record<string, unknown>, quiet = false) => {
      if (!item) return
      try {
        const updated = await assetsApi.updateItem(item.id, patch)
        setItem(updated)
        onChanged()
        if (!quiet) onNotify('已保存')
      } catch (e) {
        onNotify(e instanceof Error ? e.message : String(e), true)
      }
    },
    [item, onChanged, onNotify],
  )

  const toggleTag = async (tagId: string) => {
    if (!item) return
    const cur = new Set(item.tag_ids || [])
    if (cur.has(tagId)) cur.delete(tagId)
    else cur.add(tagId)
    await patchItem({ tag_ids: Array.from(cur) }, true)
  }

  const handleQuickCreateTag = async () => {
    const trimmed = newTagName.trim()
    if (!trimmed || !item) return
    try {
      const created = await assetsApi.createTag({ name: trimmed, group_id: newTagGroupId })
      onTagCreated(created)
      setNewTagName('')
      const cur = new Set(item.tag_ids || [])
      cur.add(created.id)
      await patchItem({ tag_ids: Array.from(cur) }, true)
    } catch (e) {
      onNotify(e instanceof Error ? e.message : String(e), true)
    }
  }

  const toggleCollection = async (collId: string) => {
    if (!item) return
    const has = (item.collection_ids || []).includes(collId)
    try {
      if (has) await assetsApi.removeCollectionItems(collId, [item.id])
      else await assetsApi.addCollectionItems(collId, [item.id])
      await load()
      onChanged()
    } catch (e) {
      onNotify(e instanceof Error ? e.message : String(e), true)
    }
  }

  const handleCopy = async (text: string, label: string) => {
    const ok = await copyText(text)
    onNotify(ok ? `已复制 ${label}` : COPY_FAILED, !ok)
  }

  const handleCopySigned = async (seconds: number, label: string) => {
    if (!item) return
    try {
      const res = await assetsApi.playURL(item.id, { expires_seconds: seconds })
      await handleCopy(res.url, label)
    } catch (e) {
      onNotify(e instanceof Error ? e.message : String(e), true)
    }
  }

  const handleDownload = async () => {
    if (!item) return
    try {
      const res = await assetsApi.playURL(item.id, { expires_seconds: 600, download: true })
      window.open(res.url, '_blank', 'noopener')
    } catch (e) {
      onNotify(e instanceof Error ? e.message : String(e), true)
    }
  }

  const handleProbe = async () => {
    if (!item) return
    setProbing(true)
    try {
      const updated = await assetsApi.probeItem(item.id)
      setItem(updated)
      if (updated.kind === 'audio') {
        const w = await assetsApi.waveform(updated.id)
        setPeaks(w.peaks || [])
      }
      onChanged()
      onNotify('元信息与预览已补全')
    } catch (e) {
      onNotify(e instanceof Error ? e.message : String(e), true)
    } finally {
      setProbing(false)
    }
  }

  const handleAITag = async () => {
    if (!item) return
    setAiBusy(true)
    try {
      const res = await assetsApi.aiTagItem(item.id, false)
      setAiSug(res.suggestion)
      setAiPickExisting(new Set(res.suggestion.existing_tag_ids || []))
      setAiPickNew(new Set(res.suggestion.new_tags || []))
    } catch (e) {
      onNotify(e instanceof Error ? e.message : String(e), true)
    } finally {
      setAiBusy(false)
    }
  }

  const handleAcceptAISuggestion = async () => {
    if (!item || !aiSug) return
    setAiBusy(true)
    try {
      const mergedTagIds = new Set<string>(item.tag_ids || [])
      for (const tid of aiPickExisting) mergedTagIds.add(tid)
      for (const name of aiPickNew) {
        const created = await assetsApi.createTag({ name })
        onTagCreated(created)
        mergedTagIds.add(created.id)
      }
      await patchItem(
        {
          tag_ids: Array.from(mergedTagIds),
          ai_summary: aiSug.summary,
          ai_ocr: aiSug.ocr_text,
        },
        true,
      )
      setAiSug(null)
      onNotify('已采纳 AI 识别标签与描述')
    } catch (e) {
      onNotify(e instanceof Error ? e.message : String(e), true)
    } finally {
      setAiBusy(false)
    }
  }

  const currentMs = () => Math.round((mediaRef.current?.currentTime || 0) * 1000)

  const handleAddMarker = async () => {
    if (!item) return
    const start = inMs ?? currentMs()
    const end = outMs && outMs > start ? outMs : 0
    const lbl = markerLabel.trim() || `打点 ${formatTimecode(start)}`
    try {
      const mk = await assetsApi.createMarker(item.id, {
        start_ms: start,
        end_ms: end,
        label: lbl,
        note: markerNote.trim(),
      })
      setMarkers((prev) => [...prev, mk].sort((a, b) => a.start_ms - b.start_ms))
      setMarkerLabel('')
      setMarkerNote('')
      setInMs(null)
      setOutMs(null)
      onChanged()
    } catch (e) {
      onNotify(e instanceof Error ? e.message : String(e), true)
    }
  }

  const seekTo = (ms: number, loopId: string | null = null) => {
    setLoopMarkerId(loopId)
    if (!mediaRef.current) return
    mediaRef.current.currentTime = ms / 1000
    void mediaRef.current.play().catch(() => {})
  }

  // Track playback position, duration, and interval marker looping
  const handleMediaTimeUpdate = () => {
    const el = mediaRef.current
    if (!el) return
    const ms = Math.round(el.currentTime * 1000)
    setPlayPosMs(ms)
    if (el.duration && Number.isFinite(el.duration)) {
      setMediaDurMs(Math.round(el.duration * 1000))
    }
    if (loopMarkerId) {
      const mk = markers.find((x) => x.id === loopMarkerId)
      if (mk && mk.end_ms > mk.start_ms && ms >= mk.end_ms) {
        el.currentTime = mk.start_ms / 1000
      }
    }
  }

  // Quick numeric star rating (0-5) for any previewed asset in the right drawer
  useEffect(() => {
    if (!item || shortcutsDisabled || confirmState) return
    const onKeyDown = (e: KeyboardEvent) => {
      if (isTypingTarget(e.target)) return
      const digit = parseRatingDigitKey(e)
      if (digit === null) return
      e.preventDefault()
      setItem((prev) => (prev ? { ...prev, rating: digit } : prev))
      void patchItem({ rating: digit }, true)
      onNotify(digit > 0 ? `已评 ${digit} 星` : '已清除星级评分')
    }
    window.addEventListener('keydown', onKeyDown)
    return () => window.removeEventListener('keydown', onKeyDown)
  }, [item, shortcutsDisabled, confirmState, patchItem, onNotify])

  // Video/audio editing shortcuts: I (In), O (Out), M (Mark), J/K/L (Shuttle), Space (Play/Pause)
  const addMarkerRef = useRef(handleAddMarker)
  addMarkerRef.current = handleAddMarker
  useEffect(() => {
    if (!item || shortcutsDisabled || confirmState || (item.kind !== 'video' && item.kind !== 'audio')) return
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.metaKey || e.ctrlKey || e.altKey) return
      if (isTypingTarget(e.target)) return
      const el = mediaRef.current
      if (!el) return
      const key = e.key.toLowerCase()
      if (key === 'i') {
        e.preventDefault()
        const ms = Math.round(el.currentTime * 1000)
        setInMs(ms)
        onNotify(`已设入点 ${formatTimecode(ms)}`)
      } else if (key === 'o') {
        e.preventDefault()
        const ms = Math.round(el.currentTime * 1000)
        setOutMs(ms)
        onNotify(`已设出点 ${formatTimecode(ms)}`)
      } else if (key === 'm') {
        e.preventDefault()
        void addMarkerRef.current()
      } else if (key === 'j') {
        e.preventDefault()
        if (el.paused) {
          el.currentTime = Math.max(0, el.currentTime - 5)
        } else {
          const next = el.playbackRate > 1 ? 1 : 0.5
          el.playbackRate = next
          setPlayRate(next)
        }
      } else if (key === 'k') {
        e.preventDefault()
        el.playbackRate = 1
        setPlayRate(1)
        if (el.paused) void el.play().catch(() => {})
        else el.pause()
      } else if (key === 'l') {
        e.preventDefault()
        const next = el.paused ? 1 : el.playbackRate < 1.5 ? 1.5 : 2
        el.playbackRate = next
        setPlayRate(next)
        if (el.paused) void el.play().catch(() => {})
      } else if (e.code === 'Space') {
        e.preventDefault()
        if (el.paused) void el.play().catch(() => {})
        else el.pause()
      }
    }
    window.addEventListener('keydown', onKeyDown)
    return () => window.removeEventListener('keydown', onKeyDown)
  }, [item, shortcutsDisabled, confirmState, onNotify])

  const handleTrashOrRestore = async () => {
    if (!item) return
    try {
      if (item.trashed_at) {
        await assetsApi.restoreItem(item.id)
        onNotify('已还原素材')
      } else {
        await assetsApi.deleteItem(item.id)
        onNotify('已移入素材回收站（OSS 原文件未改动）')
      }
      onChanged()
      onClose()
    } catch (e) {
      onNotify(e instanceof Error ? e.message : String(e), true)
    }
  }

  const handleFindSimilar = async () => {
    if (!item || item.kind !== 'image') return
    setSimilarOpen(true)
    setSimilarBusy(true)
    try {
      const res = await assetsApi.findSimilarItem(item.id, 10, 24)
      setSimilarMatches(res.matches || [])
    } catch (e) {
      onNotify(e instanceof Error ? e.message : String(e), true)
    } finally {
      setSimilarBusy(false)
    }
  }

  const handleMergeSimilarToTrash = async (removeId: string) => {
    if (!item) return
    try {
      await assetsApi.mergeDuplicates({ keep_id: item.id, remove_ids: [removeId], delete_remote: false })
      setSimilarMatches((prev) => prev.filter((m) => m.item.id !== removeId))
      onNotify('已保留当前素材，并将相似项合并移入回收站（未删除原文件）')
      onChanged()
    } catch (e) {
      onNotify(e instanceof Error ? e.message : String(e), true)
    }
  }

  const openHardDeleteConfirm = () => {
    if (!item) return
    const impacts: string[] = [`存储源：${source?.name || item.source_id}`, `路径：${item.object_key}`]
    if (usages) {
      if (usages.notes.length > 0) {
        impacts.push(`正被 ${usages.notes.length} 篇笔记引用：${usages.notes.slice(0, 3).map((n) => `「${n.title}」`).join('、')}${usages.notes.length > 3 ? '…' : ''}`)
      }
      if (usages.encrypted_notes_count > 0) {
        impacts.push(`另有 ${usages.encrypted_notes_count} 篇加密笔记无法检查引用`)
      }
      if (usages.collections.length > 0) {
        impacts.push(`所属素材集：${usages.collections.map((c) => c.name).join('、')}`)
      }
    }
    setConfirmState({
      title: '彻底删除素材',
      description: `确定要从素材中心索引中永久移除「${item.title}」吗？${
        item.remote_missing
          ? '上次扫描没有找到它的原文件；如果该路径以后又出现文件，会作为新素材入库。'
          : '默认保留存储源中的原文件，并记入忽略名单，以后扫描会跳过它；可在存储源设置里恢复。'
      }`,
      impactTitle: '影响与引用检查',
      impactItems: impacts,
      options: canDeleteRemote
        ? [
            {
              id: 'delete_remote',
              label: '同时删除远端 OSS 原文件（不可恢复）',
              hint: `将调用 S3 Delete 删除桶 ${source?.bucket} 下的该对象`,
              defaultChecked: false,
              danger: true,
            },
          ]
        : undefined,
      confirmLabel: '确认删除',
      danger: true,
      scene: 'assets_delete_remote',
      onConfirm: async (checked) => {
        const delRemote = Boolean(checked.delete_remote) && canDeleteRemote
        try {
          await assetsApi.deleteItem(item.id, { permanent: true, deleteRemote: delRemote })
          onNotify(delRemote ? '已从索引及远端 OSS 彻底删除' : item.remote_missing ? '已移出素材库' : '已移出素材库（保留原文件，以后扫描会跳过）')
          setConfirmState(null)
          onChanged()
          onClose()
        } catch (e) {
          onNotify(e instanceof Error ? e.message : String(e), true)
        }
      },
    })
  }

  const groupedTags = useMemo(() => {
    const byGroup = new Map<string, AssetTag[]>()
    for (const t of tags) {
      const key = t.group_id || ''
      const arr = byGroup.get(key) || []
      arr.push(t)
      byGroup.set(key, arr)
    }
    const sections: { id: string; name: string; color: string; tags: AssetTag[] }[] = []
    for (const g of tagGroups) {
      sections.push({ id: g.id, name: g.name, color: g.color, tags: byGroup.get(g.id) || [] })
    }
    const ungrouped = byGroup.get('') || []
    if (ungrouped.length > 0 || sections.length === 0) {
      sections.push({ id: '', name: '自由标签', color: '', tags: ungrouped })
    }
    return sections
  }, [tagGroups, tags])

  if (!assetId) return null

  const canDeleteRemote = source?.kind === 's3' && !source.read_only
  const embedLink = item ? assetEmbedURL(item) : ''
  const imagePreviewUrl = item?.preview_url || playUrl || item?.thumb_url || ''

  return (
    <aside className="flex h-full w-full flex-col border-l border-hairline-soft bg-canvas lg:w-[400px] lg:shrink-0">
      <div className="flex items-center justify-between border-b border-hairline-soft px-4 py-2.5">
        <div className="flex min-w-0 items-center gap-2">
          <span className="truncate text-sm font-semibold text-ink">{item?.title || '素材详情'}</span>
          {item && (
            <span className="shrink-0 rounded bg-surface-strong px-1.5 py-0.5 text-[10px] font-medium text-muted">
              {KIND_LABEL[item.kind]}
            </span>
          )}
        </div>
        <div className="flex items-center gap-1">
          {item && (
            <button
              type="button"
              className={`ui-btn p-1.5 ${item.favorite ? 'text-amber-500' : 'text-muted'}`}
              title={item.favorite ? '取消星标' : '加星标'}
              onClick={() => void patchItem({ favorite: !item.favorite }, true)}
            >
              <Star className="h-3.5 w-3.5" fill={item.favorite ? 'currentColor' : 'none'} />
            </button>
          )}
          <button type="button" className="ui-btn p-1.5" onClick={onClose} title="关闭">
            <X className="h-4 w-4" />
          </button>
        </div>
      </div>

      {loading || !item ? (
        <div className="flex flex-1 items-center justify-center text-muted">
          <Loader2 className="h-5 w-5 animate-spin" />
        </div>
      ) : (
        <div className="flex-1 space-y-4 overflow-y-auto p-4">
          {/* Media Preview Stage */}
          <div className="overflow-hidden rounded-xl border border-hairline-soft bg-surface">
            {item.kind === 'image' && (
              <div
                className="group relative flex max-h-64 cursor-zoom-in items-center justify-center bg-black/5 p-2"
                title="点击放大预览（支持滚轮缩放与 0-5 快捷评星）"
                onClick={() => onOpenLightbox?.(item, imagePreviewUrl)}
              >
                <img
                  src={imagePreviewUrl}
                  alt={item.title}
                  className="max-h-60 max-w-full rounded object-contain transition duration-150 group-hover:brightness-95"
                />
                {item.preview_url && (
                  <span
                    className="absolute left-2 top-2 rounded bg-black/60 px-1.5 py-0.5 text-[10px] text-white/90 backdrop-blur-sm"
                    title="原文件为 TIFF/HEIC 等格式，预览已自动转码为高清 JPEG；下载与复制链接仍保留原文件"
                  >
                    转码预览
                  </span>
                )}
                <button
                  type="button"
                  onClick={(e) => {
                    e.stopPropagation()
                    onOpenLightbox?.(item, imagePreviewUrl)
                  }}
                  className="absolute right-2 top-2 flex items-center gap-1 rounded-md bg-black/60 px-2 py-1 text-[11px] text-white opacity-80 backdrop-blur-sm transition hover:bg-primary group-hover:opacity-100"
                  title="放大预览"
                >
                  <ZoomIn className="h-3.5 w-3.5" /> 放大
                </button>
                {item.dominant_color && (
                  <span
                    className="absolute bottom-2 right-2 h-4 w-4 rounded-full border border-white/80 shadow"
                    style={{ backgroundColor: item.dominant_color }}
                    title={`主色调 ${item.dominant_color}`}
                  />
                )}
              </div>
            )}

            {item.kind === 'video' && (
              <div className="bg-black">
                {playUrl ? (
                  <video
                    ref={(el) => {
                      mediaRef.current = el
                    }}
                    src={playUrl}
                    poster={item.has_thumb ? item.thumb_url : undefined}
                    controls
                    preload="metadata"
                    onTimeUpdate={handleMediaTimeUpdate}
                    onLoadedMetadata={handleMediaTimeUpdate}
                    className="max-h-60 w-full"
                  />
                ) : (
                  <div className="flex h-40 items-center justify-center text-muted">
                    <Film className="h-8 w-8" />
                  </div>
                )}
              </div>
            )}

            {item.kind === 'audio' && (
              <div className="space-y-2.5 p-3">
                <div className="flex items-center justify-between gap-2">
                  <div className="flex items-center gap-2 text-xs text-muted">
                    <Music className="h-4 w-4 text-primary" />
                    <span>{formatDuration(item.duration_ms) || '未知时长'}</span>
                    {item.audio_codec && <span className="uppercase">{item.audio_codec}</span>}
                  </div>
                  {playUrl && (
                    <button
                      type="button"
                      className="ui-btn text-xs"
                      onClick={() =>
                        playAudioDock({
                          articleId: `asset:${item.id}`,
                          audioUrl: playUrl,
                          title: item.title,
                          feedTitle: item.source_name || '素材中心',
                        })
                      }
                    >
                      <Headphones className="h-3.5 w-3.5" /> 悬浮播放条
                    </button>
                  )}
                </div>
                {peaks.length > 0 && (
                  <div className="flex h-12 items-end gap-[2px] rounded bg-surface-strong px-1.5 py-1">
                    {peaks.map((v, i) => (
                      <div
                        key={i}
                        className="flex-1 rounded-sm bg-primary/75"
                        style={{ height: `${Math.max(8, Math.round(v * 100))}%` }}
                      />
                    ))}
                  </div>
                )}
                {playUrl && (
                  <audio
                    ref={(el) => {
                      mediaRef.current = el
                    }}
                    src={playUrl}
                    controls
                    preload="metadata"
                    onTimeUpdate={handleMediaTimeUpdate}
                    onLoadedMetadata={handleMediaTimeUpdate}
                    className="h-9 w-full"
                  />
                )}
              </div>
            )}

            {item.kind === 'file' && (
              <div className="flex flex-col items-center justify-center gap-2 py-8 text-muted">
                <span className="text-xs font-mono uppercase">{item.filename.split('.').pop() || 'FILE'}</span>
                <span className="text-xs">{formatBytes(item.size_bytes)}</span>
              </div>
            )}

            {/* Quick action bar */}
            <div className="flex flex-wrap items-center gap-1.5 border-t border-hairline-soft bg-canvas px-2.5 py-2">
              <button type="button" className="ui-btn text-xs" onClick={() => void handleCopy(assetLink(item), copiedLabel('URL', assetLink(item)))}>
                <Copy className="h-3 w-3" /> URL
              </button>
              {item.kind === 'image' && (
                <>
                  <button
                    type="button"
                    className="ui-btn text-xs"
                    onClick={() => void handleCopy(`![${item.title}](${embedLink})`, copiedLabel('Markdown', embedLink))}
                  >
                    MD
                  </button>
                  <button
                    type="button"
                    className="ui-btn text-xs"
                    onClick={() => void handleCopy(`<img src="${embedLink}" alt="${item.title}" />`, copiedLabel('HTML', embedLink))}
                  >
                    HTML
                  </button>
                </>
              )}
              {source?.kind === 's3' && (
                <button type="button" className="ui-btn text-xs" onClick={() => void handleCopySigned(3600, '1 小时签名链')}>
                  <Link2 className="h-3 w-3" /> 1h 临时链
                </button>
              )}
              <button type="button" className="ui-btn text-xs" onClick={() => void handleDownload()}>
                <Download className="h-3 w-3" /> 下载
              </button>
              <button type="button" className="ui-btn text-xs" disabled={probing} onClick={() => void handleProbe()}>
                {probing ? <Loader2 className="h-3 w-3 animate-spin" /> : <RefreshCw className="h-3 w-3" />}
                提取元信息
              </button>
              <button
                type="button"
                className="ui-btn text-xs"
                disabled={aiBusy}
                title={aiConfigured ? '使用已配置的视觉/多模态 AI 识别标签与画面描述' : '需先在「面板设置 → AI 模型」配置 API Key'}
                onClick={() => void handleAITag()}
              >
                {aiBusy ? <Loader2 className="h-3 w-3 animate-spin" /> : <Sparkles className="h-3 w-3 text-primary" />}
                AI 视觉打标
              </button>
            </div>

            {/* CDN Presets copy row */}
            {source && source.cdn_presets?.length > 0 && item.preset_urls && Object.keys(item.preset_urls).length > 0 && (
              <div className="flex flex-wrap items-center gap-1 border-t border-hairline-soft bg-surface px-2.5 py-1.5">
                <span className="text-[11px] text-muted">CDN：</span>
                {source.cdn_presets.map((p) => {
                  const u = item.preset_urls?.[p.id]
                  if (!u) return null
                  return (
                    <button
                      key={p.id}
                      type="button"
                      className="rounded border border-hairline-soft bg-canvas px-1.5 py-0.5 text-[11px] text-ink hover:border-primary hover:text-primary"
                      onClick={() => void handleCopy(u, `CDN「${p.name}」`)}
                    >
                      {p.name}
                    </button>
                  )
                })}
              </div>
            )}
          </div>

          {item.remote_missing && (
            <div className="flex items-center gap-2 rounded-lg border border-amber-500/30 bg-amber-500/10 px-3 py-2 text-xs text-amber-600">
              <ShieldAlert className="h-4 w-4 shrink-0" />
              <span>最近一次扫描未在存储源中发现该文件（可能已在外部移动或删除）。</span>
            </div>
          )}

          {/* AI Vision Tagging Review Box */}
          {aiSug && (
            <div className="space-y-2 rounded-lg border border-primary/40 bg-primary-soft/25 p-3 text-xs">
              <div className="flex items-center justify-between gap-2">
                <span className="flex items-center gap-1.5 font-medium text-primary">
                  <Sparkles className="h-3.5 w-3.5" /> AI 识别建议
                  {aiSug.model && <span className="font-mono text-[10px] opacity-75">({aiSug.model})</span>}
                </span>
                <button type="button" className="text-muted hover:text-ink" onClick={() => setAiSug(null)}>
                  <X className="h-3.5 w-3.5" />
                </button>
              </div>
              {aiSug.summary && (
                <div className="rounded bg-canvas/80 px-2 py-1.5 text-[11.5px] leading-relaxed text-ink">
                  <span className="font-medium text-muted">画面描述：</span>
                  {aiSug.summary}
                </div>
              )}
              {aiSug.ocr_text && (
                <div className="rounded bg-canvas/80 px-2 py-1.5 text-[11.5px] text-ink">
                  <span className="font-medium text-muted">画面文字：</span>
                  {aiSug.ocr_text}
                </div>
              )}
              {(aiSug.existing_tag_ids?.length > 0 || aiSug.new_tags?.length > 0) && (
                <div className="flex flex-wrap gap-1">
                  {aiSug.existing_tag_ids?.map((tid, idx) => {
                    const name = aiSug.existing_tags?.[idx] || tags.find((t) => t.id === tid)?.name || tid
                    const on = aiPickExisting.has(tid)
                    return (
                      <button
                        key={tid}
                        type="button"
                        onClick={() =>
                          setAiPickExisting((prev) => {
                            const next = new Set(prev)
                            if (on) next.delete(tid)
                            else next.add(tid)
                            return next
                          })
                        }
                        className={`rounded-full border px-2 py-0.5 text-[11px] ${
                          on ? 'border-primary bg-primary text-white' : 'border-hairline-soft bg-canvas text-muted'
                        }`}
                      >
                        #{name}
                      </button>
                    )
                  })}
                  {aiSug.new_tags?.map((name) => {
                    const on = aiPickNew.has(name)
                    return (
                      <button
                        key={name}
                        type="button"
                        onClick={() =>
                          setAiPickNew((prev) => {
                            const next = new Set(prev)
                            if (on) next.delete(name)
                            else next.add(name)
                            return next
                          })
                        }
                        className={`rounded-full border px-2 py-0.5 text-[11px] ${
                          on ? 'border-emerald-600 bg-emerald-600 text-white' : 'border-hairline-soft bg-canvas text-muted'
                        }`}
                      >
                        +{name}
                      </button>
                    )
                  })}
                </div>
              )}
              <div className="flex justify-end gap-1.5 pt-1">
                <button type="button" className="ui-btn text-xs" onClick={() => setAiSug(null)}>
                  放弃
                </button>
                <button
                  type="button"
                  className="ui-btn ui-btn-primary text-xs"
                  disabled={aiBusy}
                  onClick={() => void handleAcceptAISuggestion()}
                >
                  {aiBusy && <Loader2 className="h-3 w-3 animate-spin" />} 采纳所选
                </button>
              </div>
            </div>
          )}

          {(item.ai_summary || item.ai_ocr) && !aiSug && (
            <div className="space-y-1 rounded-lg border border-hairline-soft bg-surface px-3 py-2 text-[11.5px]">
              <div className="flex items-center gap-1 font-medium text-muted">
                <Sparkles className="h-3 w-3 text-primary" /> AI 检索摘要
              </div>
              {item.ai_summary && <div className="text-ink">{item.ai_summary}</div>}
              {item.ai_ocr && <div className="text-muted">OCR：{item.ai_ocr}</div>}
            </div>
          )}

          {/* Title & Rating */}
          <div className="space-y-2">
            <div className="flex items-center gap-2">
              <input
                className="ui-input text-sm font-medium"
                value={title}
                onChange={(e) => setTitle(e.target.value)}
                onBlur={() => {
                  if (title.trim() && title.trim() !== item.title) {
                    void patchItem({ title: title.trim() }, true)
                  }
                }}
              />
              <div className="flex shrink-0 items-center gap-0.5" title="点击评星，或按键盘数字键 1-5 快速评星、0 清零">
                {[1, 2, 3, 4, 5].map((r) => (
                  <button
                    key={r}
                    type="button"
                    className={`p-0.5 ${r <= item.rating ? 'text-amber-500' : 'text-muted/40 hover:text-amber-400'}`}
                    title={`设为 ${r} 星（快捷键 ${r}）`}
                    onClick={() => void patchItem({ rating: r === item.rating ? 0 : r }, true)}
                  >
                    <Star className="h-3.5 w-3.5" fill={r <= item.rating ? 'currentColor' : 'none'} />
                  </button>
                ))}
                <span className="ml-1 rounded bg-surface-strong px-1 py-0.5 font-mono text-[9.5px] text-muted" title="预览时可直接按数字键 0-5 评分">
                  0-5
                </span>
              </div>
            </div>
            <textarea
              className="ui-input min-h-[56px] text-xs"
              placeholder="添加素材使用备注、镜头描述、适用场景..."
              value={note}
              onChange={(e) => setNote(e.target.value)}
              onBlur={() => {
                if (note !== (item.note || '')) void patchItem({ note }, true)
              }}
            />
          </div>

          {/* Grouped Tags */}
          <div className="space-y-2 rounded-lg border border-hairline-soft bg-surface p-3">
            <div className="flex items-center justify-between">
              <span className="flex items-center gap-1.5 text-xs font-medium text-ink">
                <TagIcon className="h-3.5 w-3.5 text-primary" /> 分组标签
              </span>
            </div>
            <div className="space-y-2">
              {groupedTags.map((sec) =>
                sec.tags.length === 0 ? null : (
                  <div key={sec.id || 'free'} className="space-y-1">
                    <div className="text-[11px] font-medium text-muted">{sec.name}</div>
                    <div className="flex flex-wrap gap-1">
                      {sec.tags.map((t) => {
                        const active = (item.tag_ids || []).includes(t.id)
                        return (
                          <button
                            key={t.id}
                            type="button"
                            onClick={() => void toggleTag(t.id)}
                            className={`rounded-full border px-2 py-0.5 text-[11px] transition ${
                              active
                                ? 'border-primary bg-primary text-white'
                                : 'border-hairline-soft bg-canvas text-ink hover:border-primary/50'
                            }`}
                          >
                            {t.name}
                          </button>
                        )
                      })}
                    </div>
                  </div>
                ),
              )}
            </div>
            <div className="flex gap-1.5 pt-1">
              <select
                className="ui-input w-24 shrink-0 text-xs"
                value={newTagGroupId}
                onChange={(e) => setNewTagGroupId(e.target.value)}
              >
                <option value="">自由标签</option>
                {tagGroups.map((g) => (
                  <option key={g.id} value={g.id}>
                    {g.name}
                  </option>
                ))}
              </select>
              <input
                className="ui-input text-xs"
                placeholder="输入新标签回车..."
                value={newTagName}
                onChange={(e) => setNewTagName(e.target.value)}
                onKeyDown={(e) => {
                  if (e.key === 'Enter') {
                    e.preventDefault()
                    void handleQuickCreateTag()
                  }
                }}
              />
              <button type="button" className="ui-btn shrink-0 px-2 text-xs" onClick={() => void handleQuickCreateTag()}>
                <Plus className="h-3.5 w-3.5" />
              </button>
            </div>
          </div>

          {/* Collections */}
          {collections.length > 0 && (
            <div className="space-y-2 rounded-lg border border-hairline-soft bg-surface p-3">
              <div className="flex items-center gap-1.5 text-xs font-medium text-ink">
                <FolderPlus className="h-3.5 w-3.5 text-primary" /> 所属素材集 / 项目包
              </div>
              <div className="flex flex-wrap gap-1.5">
                {collections.filter((c) => !c.archived || item.collection_ids?.includes(c.id)).map((c) => {
                  const active = (item.collection_ids || []).includes(c.id)
                  return (
                    <button
                      key={c.id}
                      type="button"
                      onClick={() => void toggleCollection(c.id)}
                      className={`rounded-md border px-2 py-1 text-xs transition ${
                        active
                          ? 'border-primary bg-primary-soft font-medium text-primary'
                          : 'border-hairline-soft bg-canvas text-muted hover:text-ink'
                      }`}
                    >
                      {c.name}
                    </button>
                  )
                })}
              </div>
            </div>
          )}

          {/* Timecode Markers (Video / Audio) */}
          {(item.kind === 'video' || item.kind === 'audio') && (
            <div className="space-y-2 rounded-lg border border-hairline-soft bg-surface p-3">
              <div className="flex items-center justify-between">
                <span className="flex items-center gap-1.5 text-xs font-medium text-ink">
                  <Clock className="h-3.5 w-3.5 text-primary" /> 时间码打点 ({markers.length})
                  {playRate !== 1 && <span className="rounded bg-primary-soft px-1 text-[10px] font-mono text-primary">{playRate}x</span>}
                </span>
                <div className="flex items-center gap-1">
                  <button
                    type="button"
                    className="ui-btn px-1.5 py-0.5 text-[11px]"
                    onClick={() => setInMs(currentMs())}
                    title="设为入点 (快捷键 I)"
                  >
                    入点 {inMs !== null ? formatTimecode(inMs) : ''}
                  </button>
                  <button
                    type="button"
                    className="ui-btn px-1.5 py-0.5 text-[11px]"
                    onClick={() => setOutMs(currentMs())}
                    title="设为出点 (快捷键 O)"
                  >
                    出点 {outMs !== null ? formatTimecode(outMs) : ''}
                  </button>
                </div>
              </div>
              {mediaDurMs > 0 && (
                <div
                  className="relative h-3.5 w-full cursor-pointer overflow-hidden rounded bg-surface-strong"
                  title="点击跳转时间轴"
                  onClick={(e) => {
                    const rect = e.currentTarget.getBoundingClientRect()
                    const pct = Math.max(0, Math.min(1, (e.clientX - rect.left) / rect.width))
                    seekTo(Math.round(pct * mediaDurMs))
                  }}
                >
                  <div
                    className="pointer-events-none absolute inset-y-0 left-0 bg-primary/20"
                    style={{ width: `${Math.min(100, (playPosMs / mediaDurMs) * 100)}%` }}
                  />
                  {inMs !== null && outMs !== null && outMs > inMs && (
                    <div
                      className="pointer-events-none absolute inset-y-0 bg-amber-400/40"
                      style={{
                        left: `${Math.min(100, (inMs / mediaDurMs) * 100)}%`,
                        width: `${Math.max(1, ((outMs - inMs) / mediaDurMs) * 100)}%`,
                      }}
                    />
                  )}
                  {markers.map((m) => {
                    const leftPct = Math.min(99, (m.start_ms / mediaDurMs) * 100)
                    const widthPct = m.end_ms > m.start_ms ? Math.max(1.5, ((m.end_ms - m.start_ms) / mediaDurMs) * 100) : 1.5
                    return (
                      <div
                        key={m.id}
                        title={`${formatTimecode(m.start_ms)} ${m.label}`}
                        className={`pointer-events-none absolute inset-y-0.5 rounded-sm ${
                          loopMarkerId === m.id ? 'bg-amber-500' : 'bg-primary'
                        }`}
                        style={{ left: `${leftPct}%`, width: `${Math.min(100 - leftPct, widthPct)}%` }}
                      />
                    )
                  })}
                </div>
              )}
              <div className="text-[10.5px] text-muted">
                快捷键：<kbd className="rounded border border-hairline-soft px-1 font-mono">I</kbd> 入点 ·{' '}
                <kbd className="rounded border border-hairline-soft px-1 font-mono">O</kbd> 出点 ·{' '}
                <kbd className="rounded border border-hairline-soft px-1 font-mono">M</kbd> 打点 ·{' '}
                <kbd className="rounded border border-hairline-soft px-1 font-mono">J/K/L</kbd> 变速 ·{' '}
                <kbd className="rounded border border-hairline-soft px-1 font-mono">Space</kbd> 播放
              </div>
              <div className="flex gap-1.5">
                <input
                  className="ui-input text-xs"
                  placeholder="打点标题（如：副歌卡点 / 航拍转场）"
                  value={markerLabel}
                  onChange={(e) => setMarkerLabel(e.target.value)}
                  onKeyDown={(e) => {
                    if (e.key === 'Enter') {
                      e.preventDefault()
                      void handleAddMarker()
                    }
                  }}
                />
                <button type="button" className="ui-btn ui-btn-primary shrink-0 px-2.5 text-xs" onClick={() => void handleAddMarker()}>
                  打点
                </button>
              </div>
              {markers.length > 0 && (
                <div className="space-y-1">
                  {markers.map((m) => {
                    const isLooping = loopMarkerId === m.id
                    return (
                      <div
                        key={m.id}
                        className={`group flex items-center justify-between gap-2 rounded border px-2 py-1.5 text-xs ${
                          isLooping ? 'border-amber-500/60 bg-amber-500/10' : 'border-hairline-soft bg-canvas'
                        }`}
                      >
                        <button
                          type="button"
                          className="flex min-w-0 flex-1 items-center gap-2 text-left hover:text-primary"
                          onClick={() => seekTo(m.start_ms, null)}
                        >
                          <span className="shrink-0 rounded bg-primary-soft px-1.5 py-0.5 font-mono text-[11px] text-primary">
                            {formatTimecode(m.start_ms)}
                            {m.end_ms > m.start_ms ? `–${formatTimecode(m.end_ms)}` : ''}
                          </span>
                          <span className="truncate text-ink">{m.label}</span>
                        </button>
                        {m.end_ms > m.start_ms && (
                          <button
                            type="button"
                            title={isLooping ? '停止区间循环' : '循环播放此区间'}
                            className={`rounded p-0.5 transition ${
                              isLooping ? 'text-amber-600' : 'text-muted hover:text-primary'
                            }`}
                            onClick={() => (isLooping ? setLoopMarkerId(null) : seekTo(m.start_ms, m.id))}
                          >
                            <Repeat className="h-3.5 w-3.5" />
                          </button>
                        )}
                        <button
                          type="button"
                          className="text-muted opacity-0 transition hover:text-rose-500 group-hover:opacity-100"
                          onClick={async () => {
                            await assetsApi.deleteMarker(m.id)
                            if (loopMarkerId === m.id) setLoopMarkerId(null)
                            setMarkers((arr) => arr.filter((x) => x.id !== m.id))
                            onChanged()
                          }}
                        >
                          <Trash2 className="h-3.5 w-3.5" />
                        </button>
                      </div>
                    )
                  })}
                </div>
              )}
            </div>
          )}

          {/* License & Attribution */}
          <div className="space-y-2 rounded-lg border border-hairline-soft bg-surface p-3">
            <div className="flex items-center gap-1.5 text-xs font-medium text-ink">
              <Sparkles className="h-3.5 w-3.5 text-primary" /> 版权与来源
            </div>
            <div className="grid grid-cols-2 gap-2">
              <select
                className="ui-input text-xs"
                value={licenseType}
                onChange={(e) => {
                  const v = e.target.value as AssetLicense
                  setLicenseType(v)
                  void patchItem({ license_type: v }, true)
                }}
              >
                {(Object.keys(LICENSE_META) as AssetLicense[]).map((k) => (
                  <option key={k} value={k}>
                    {LICENSE_META[k].label}
                  </option>
                ))}
              </select>
              <input
                className="ui-input text-xs"
                placeholder="来源平台/作者"
                value={licenseSourceName}
                onChange={(e) => setLicenseSourceName(e.target.value)}
                onBlur={() => void patchItem({ license_source_name: licenseSourceName }, true)}
              />
            </div>
            <input
              className="ui-input text-xs"
              placeholder="出处链接 URL"
              value={licenseSourceURL}
              onChange={(e) => setLicenseSourceURL(e.target.value)}
              onBlur={() => void patchItem({ license_source_url: licenseSourceURL }, true)}
            />
            <input
              className="ui-input text-xs"
              placeholder="视频简介署名文案（导出素材集署名清单时自动引用）"
              value={attributionText}
              onChange={(e) => setAttributionText(e.target.value)}
              onBlur={() => void patchItem({ attribution_text: attributionText }, true)}
            />
          </div>

          {/* Technical Info */}
          <div className="space-y-1 rounded-lg border border-hairline-soft bg-surface p-3 text-[11px] text-muted">
            <div className="flex justify-between">
              <span>存储源</span>
              <span className="font-medium text-ink">{item.source_name || item.source_id}</span>
            </div>
            <div className="flex justify-between gap-2">
              <span className="shrink-0">对象路径</span>
              <span className="truncate font-mono text-ink" title={item.object_key}>
                {item.object_key}
              </span>
            </div>
            <div className="flex justify-between">
              <span>文件大小</span>
              <span className="text-ink">{formatBytes(item.size_bytes)}</span>
            </div>
            {item.width > 0 && (
              <div className="flex justify-between">
                <span>分辨率 / 画幅</span>
                <span className="text-ink">
                  {item.width} × {item.height} {item.aspect_ratio ? `(${item.aspect_ratio})` : ''}
                </span>
              </div>
            )}
            {item.duration_ms > 0 && (
              <div className="flex justify-between">
                <span>时长 / 帧率</span>
                <span className="text-ink">
                  {formatDuration(item.duration_ms)} {item.fps > 0 ? `· ${item.fps} fps` : ''}
                </span>
              </div>
            )}
            {(item.video_codec || item.audio_codec) && (
              <div className="flex justify-between">
                <span>编码</span>
                <span className="font-mono uppercase text-ink">
                  {[item.video_codec, item.audio_codec].filter(Boolean).join(' / ')}
                </span>
              </div>
            )}
            {item.sha256 && (
              <div className="flex justify-between gap-2">
                <span className="shrink-0">SHA-256</span>
                <span className="truncate font-mono text-ink" title={item.sha256}>
                  {item.sha256.slice(0, 16)}…
                </span>
              </div>
            )}
          </div>

          {/* 4B: Find similar images */}
          {item.kind === 'image' && (
            <div className="space-y-2 rounded-lg border border-hairline-soft bg-surface p-3 text-xs">
              <div className="flex items-center justify-between gap-2">
                <span className="flex items-center gap-1.5 font-medium text-ink">
                  <Images className="h-3.5 w-3.5 text-primary" /> 相似图片
                </span>
                <button
                  type="button"
                  className="ui-btn px-2 py-1 text-[11px]"
                  disabled={similarBusy}
                  onClick={() => void handleFindSimilar()}
                >
                  {similarBusy ? <Loader2 className="h-3 w-3 animate-spin" /> : <Images className="h-3 w-3" />}
                  {similarOpen ? '重新查找' : '查找相似'}
                </button>
              </div>
              {similarOpen && !similarBusy && (
                similarMatches.length === 0 ? (
                  <p className="text-[11px] text-muted">未找到视觉相似的其他图片。</p>
                ) : (
                  <div className="space-y-1.5">
                    {similarMatches.map((m) => (
                      <div key={m.item.id} className="flex items-center gap-2 rounded border border-hairline-soft bg-page p-1.5">
                        <div className="h-8 w-10 shrink-0 overflow-hidden rounded bg-surface-strong">
                          {m.item.thumb_url && <img src={m.item.thumb_url} alt={m.item.title} className="h-full w-full object-cover" />}
                        </div>
                        <div className="min-w-0 flex-1">
                          <div className="truncate text-[11px] font-medium text-ink">{m.item.title}</div>
                          <div className="text-[10px] text-muted">
                            相似度 {m.similarity}% · {m.item.width > 0 ? `${m.item.width}×${m.item.height}` : formatBytes(m.item.size_bytes)}
                          </div>
                        </div>
                        {onSelectAsset && (
                          <button
                            type="button"
                            className="shrink-0 text-[11px] text-muted hover:text-primary"
                            onClick={() => onSelectAsset(m.item.id)}
                          >
                            查看
                          </button>
                        )}
                        <button
                          type="button"
                          className="shrink-0 rounded px-1.5 py-0.5 text-[11px] text-amber-600 hover:bg-amber-500/10"
                          title="将相似项标签和打点合并到当前素材，并将相似项移入回收站（不删原文件）"
                          onClick={() => void handleMergeSimilarToTrash(m.item.id)}
                        >
                          <Merge className="inline h-3 w-3" /> 移入回收站
                        </button>
                      </div>
                    ))}
                  </div>
                )
              )}
            </div>
          )}

          {/* 4A: Reverse usages */}
          {usages && (
            <div className="space-y-1.5 rounded-lg border border-hairline-soft bg-surface p-3 text-[11px]">
              <div className="flex items-center gap-1.5 font-medium text-ink">
                <Link2 className="h-3.5 w-3.5 text-primary" /> 引用位置
              </div>
              {usages.notes.length === 0 && usages.collections.length === 0 && usages.projects.length === 0 ? (
                <div className="text-muted">暂未发现笔记、素材集或项目引用。</div>
              ) : (
                <div className="space-y-1">
                  {usages.notes.length > 0 && (
                    <div className="flex flex-wrap items-center gap-1">
                      <span className="text-muted">笔记：</span>
                      {usages.notes.map((n) => (
                        <button
                          key={n.id}
                          type="button"
                          className="inline-flex items-center gap-1 rounded bg-surface-strong px-1.5 py-0.5 text-ink hover:text-primary"
                          onClick={() => {
                            window.location.hash = `#notes/${n.id}`
                          }}
                        >
                          <FileText className="h-3 w-3" /> {n.title}
                        </button>
                      ))}
                    </div>
                  )}
                  {usages.collections.length > 0 && (
                    <div className="flex flex-wrap items-center gap-1">
                      <span className="text-muted">素材集：</span>
                      {usages.collections.map((c) => (
                        <span key={c.id} className="rounded bg-surface-strong px-1.5 py-0.5 text-ink">
                          {c.name}{c.is_cover ? '（封面）' : ''}
                        </span>
                      ))}
                    </div>
                  )}
                  {usages.projects.length > 0 && (
                    <div className="flex flex-wrap items-center gap-1">
                      <span className="text-muted">项目：</span>
                      {usages.projects.map((p) => (
                        <span key={p.id} className="rounded bg-surface-strong px-1.5 py-0.5 text-ink">
                          {p.name}
                        </span>
                      ))}
                    </div>
                  )}
                </div>
              )}
              {usages.encrypted_notes_count > 0 && (
                <div className="flex items-center gap-1 text-[10.5px] text-amber-600">
                  <Lock className="h-3 w-3 shrink-0" />
                  另有 {usages.encrypted_notes_count} 篇加密笔记无法检查引用内容
                </div>
              )}
            </div>
          )}

          {/* Safe Deletion Footer */}
          <div className="flex items-center justify-between gap-2 border-t border-hairline-soft pt-3">
            <button type="button" className="ui-btn text-xs" onClick={() => void handleTrashOrRestore()}>
              {item.trashed_at ? (
                <>
                  <RotateCcw className="h-3.5 w-3.5" /> 还原素材
                </>
              ) : (
                <>
                  <Trash2 className="h-3.5 w-3.5" /> 移入回收站
                </>
              )}
            </button>
            <button
              type="button"
              className="ui-btn text-xs text-rose-500 hover:border-rose-500/40 hover:bg-rose-500/10"
              onClick={openHardDeleteConfirm}
            >
              彻底删除
            </button>
          </div>
        </div>
      )}

      <ConfirmModal state={confirmState} onClose={() => setConfirmState(null)} />
    </aside>
  )
}
