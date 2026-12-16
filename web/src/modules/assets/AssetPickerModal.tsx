import { useEffect, useRef, useState } from 'react'
import { Film, File as FileIcon, Image as ImageIcon, Loader2, Music, Search } from 'lucide-react'
import { formatBytes } from '../../api'
import { useLiveEvent } from '../../shell/live'
import { Dialog } from '../../ui/forms'
import { useDebounced } from '../../hooks/useDebounced'
import { assetEmbedURL, assetsApi, formatDuration, isPrivateAssetURL, KIND_LABEL, type AssetKind, type AssetTag, type AssetView } from './api'
import { LoadMore } from './LoadMore'
import { useAssetList } from './useAssetList'

export interface PickedAsset {
  item: AssetView
  url: string
  presetName?: string
}

interface Props {
  open: boolean
  onClose: () => void
  onPick: (picked: PickedAsset) => void
  defaultKind?: AssetKind | ''
}

export function AssetPickerModal({ open, onClose, onPick, defaultKind = '' }: Props) {
  const [q, setQ] = useState('')
  const [kind, setKind] = useState<AssetKind | ''>(defaultKind)
  const [tagId, setTagId] = useState('')
  const [tags, setTags] = useState<AssetTag[]>([])
  const [selected, setSelected] = useState<AssetView | null>(null)
  const [presetKey, setPresetKey] = useState('')
  const scroller = useRef<HTMLDivElement | null>(null)

  const settledQ = useDebounced(q.trim())
  const list = useAssetList(
    open ? { q: settledQ || undefined, kind: kind || undefined, tag_ids: tagId ? [tagId] : undefined, sort: 'created_desc' } : null,
  )
  const { items, key: listKey, refresh } = list

  const loadTags = () =>
    assetsApi
      .listTags()
      .then(setTags)
      .catch(() => {})

  useEffect(() => {
    if (open) void loadTags()
  }, [open])

  useEffect(() => {
    setSelected(null)
    setPresetKey('')
    scroller.current?.scrollTo(0, 0)
  }, [listKey])

  useLiveEvent((ev) => {
    if (!open || ev.type !== 'assets.changed') return
    void loadTags()
    refresh()
  })

  const resolveURL = (it: AssetView, preset?: string) => (preset && it.preset_urls?.[preset]) || assetEmbedURL(it)

  const handleConfirm = (it: AssetView, chosenPreset?: string) => {
    onPick({ item: it, url: resolveURL(it, chosenPreset), presetName: chosenPreset || undefined })
  }

  const presets = selected?.preset_urls ? Object.keys(selected.preset_urls) : []

  return (
    <Dialog
      open={open}
      onClose={onClose}
      wide
      title="从素材中心插入"
      description="搜索并选择已纳管的图片、视频、音频或文件插入当前笔记。"
      footer={
        <div className="flex w-full items-center justify-between gap-2">
          <div className="flex min-w-0 items-center gap-2 text-xs text-muted">
            {selected && presets.length > 0 && (
              <select
                className="ui-input ui-input-sm h-8 w-auto text-xs"
                value={presetKey}
                onChange={(e) => setPresetKey(e.target.value)}
                aria-label="CDN 预设"
              >
                <option value="">原始链接</option>
                {presets.map((k) => (
                  <option key={k} value={k}>
                    CDN 预设 · {k}
                  </option>
                ))}
              </select>
            )}
            {selected && (
              <span className="min-w-0">
                <span className="block truncate">{selected.title}</span>
                {isPrivateAssetURL(resolveURL(selected, presetKey)) && (
                  <span className="block text-[11px] text-amber-600">插入后只有能访问本 Dashbord 的人能看到，发布到外部不会显示</span>
                )}
              </span>
            )}
          </div>
          <div className="flex items-center gap-2">
            <button type="button" className="ui-btn" onClick={onClose}>
              取消
            </button>
            <button
              type="button"
              className="ui-btn ui-btn-primary"
              disabled={!selected}
              onClick={() => selected && handleConfirm(selected, presetKey)}
            >
              插入到笔记
            </button>
          </div>
        </div>
      }
    >
      <div className="space-y-3">
        <div className="flex flex-wrap items-center gap-2">
          <div className="relative flex-1 min-w-[180px]">
            <Search className="pointer-events-none absolute left-2.5 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-muted" />
            <input
              className="ui-input pl-8 text-xs"
              value={q}
              onChange={(e) => setQ(e.target.value)}
              placeholder="搜索标题、文件名、备注、打点…"
              autoFocus
            />
          </div>
          <div className="flex items-center gap-1 text-xs">
            {(
              [
                ['', '全部'],
                ['image', '图片'],
                ['video', '视频'],
                ['audio', '音频'],
                ['file', '文件'],
              ] as const
            ).map(([k, label]) => (
              <button
                key={k}
                type="button"
                onClick={() => setKind(k)}
                className={`rounded-md border px-2 py-1 ${
                  kind === k ? 'border-primary bg-primary-soft text-primary font-medium' : 'border-hairline-soft text-muted hover:text-ink'
                }`}
              >
                {label}
              </button>
            ))}
          </div>
        </div>

        {tags.length > 0 && (
          <div className="flex flex-wrap gap-1">
            {tagId && (
              <button
                type="button"
                onClick={() => setTagId('')}
                className="rounded-full border border-hairline-soft px-2 py-0.5 text-[11px] text-muted hover:text-ink"
              >
                全部标签
              </button>
            )}
            {tags.slice(0, 16).map((t) => (
              <button
                key={t.id}
                type="button"
                onClick={() => setTagId((cur) => (cur === t.id ? '' : t.id))}
                className={`rounded-full border px-2 py-0.5 text-[11px] ${
                  tagId === t.id ? 'border-primary bg-primary text-white' : 'border-hairline-soft bg-surface text-body hover:border-hairline-strong'
                }`}
              >
                #{t.name}
              </button>
            ))}
          </div>
        )}

        <div ref={scroller} className="max-h-[420px] overflow-y-auto rounded-lg border border-hairline-soft bg-surface p-2">
          {list.error ? (
            <div className="flex flex-col items-center gap-2 py-12 text-xs text-rose-500">
              加载失败：{list.error}
              <button type="button" className="ui-btn text-xs" onClick={refresh}>
                重试
              </button>
            </div>
          ) : list.loading ? (
            <div className="flex items-center justify-center gap-2 py-12 text-xs text-muted">
              <Loader2 className="h-4 w-4 animate-spin" /> 加载素材中…
            </div>
          ) : items.length === 0 ? (
            <div className="py-12 text-center text-xs text-muted">没有匹配的素材</div>
          ) : (
            <div className="grid grid-cols-2 gap-2 sm:grid-cols-3 md:grid-cols-4">
              {items.map((it) => {
                const isSel = selected?.id === it.id
                return (
                  <button
                    key={it.id}
                    type="button"
                    onClick={() => {
                      setSelected(it)
                      setPresetKey('')
                    }}
                    onDoubleClick={() => handleConfirm(it)}
                    className={`group flex flex-col overflow-hidden rounded-lg border text-left transition ${
                      isSel ? 'border-primary ring-2 ring-primary/25 bg-primary-soft/20' : 'border-hairline-soft bg-page hover:border-hairline-strong'
                    }`}
                  >
                    <div className="relative aspect-[16/10] w-full overflow-hidden bg-surface-strong">
                      {it.thumb_url ? (
                        <img src={it.thumb_url} alt={it.title} loading="lazy" className="h-full w-full object-cover" />
                      ) : (
                        <div className="flex h-full w-full items-center justify-center text-muted">
                          {it.kind === 'video' ? (
                            <Film className="h-6 w-6 opacity-60" />
                          ) : it.kind === 'audio' ? (
                            <Music className="h-6 w-6 text-primary/70" />
                          ) : it.kind === 'image' ? (
                            <ImageIcon className="h-6 w-6 opacity-60" />
                          ) : (
                            <FileIcon className="h-6 w-6 opacity-60" />
                          )}
                        </div>
                      )}
                      {it.duration_ms > 0 && (
                        <span className="absolute bottom-1 right-1 rounded bg-black/65 px-1 py-0.5 font-mono text-[9.5px] text-white">
                          {formatDuration(it.duration_ms)}
                        </span>
                      )}
                    </div>
                    <div className="p-1.5">
                      <div className="truncate text-[11.5px] font-medium text-ink">{it.title}</div>
                      <div className="truncate text-[10px] text-muted">
                        {KIND_LABEL[it.kind]} · {formatBytes(it.size_bytes)}
                      </div>
                    </div>
                  </button>
                )
              })}
            </div>
          )}
          {!list.error && <LoadMore list={list} root={scroller} />}
        </div>
      </div>
    </Dialog>
  )
}
