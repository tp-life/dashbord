import { useCallback, useEffect, useRef, useState } from 'react'
import { BarChart3, Cloud, Copy, File as FileIcon, Film, HardDrive, Image as ImageIcon, Images, Music } from 'lucide-react'
import { authLostEvent } from '@workbench/shell'
import { formatBytes } from './runtime'
import { useShell } from './runtime'
import { openLink, useLiveEvent } from './runtime'
import { copyText, COPY_FAILED } from './runtime'
import { Widget } from './runtime'
import { assetLink, assetsApi, copiedLabel, formatDuration, type AssetStorageAnalytics, type AssetView } from './api'

let recentAssetsCache: { items: AssetView[]; at: number } | null = null
let overviewAssetsCache: { stats: AssetStorageAnalytics; at: number } | null = null
let assetsAuthBound = false
function ensureAssetsAuthReset() {
  if (assetsAuthBound || typeof window === 'undefined') return
  assetsAuthBound = true
  window.addEventListener(authLostEvent(), () => {
    recentAssetsCache = null
    overviewAssetsCache = null
  })
}

/** 最近素材：展示最近上传/纳管的 8 个素材缩略图与快捷复制入口 */
export function AssetsRecentWidget({ active }: { active: boolean }) {
  ensureAssetsAuthReset()
  const { notify } = useShell()
  const [items, setItems] = useState<AssetView[] | null>(() => recentAssetsCache?.items ?? null)
  const abortRef = useRef<AbortController | null>(null)

  const load = useCallback((force = false) => {
    if (!force && recentAssetsCache && Date.now() - recentAssetsCache.at < 15_000) return
    abortRef.current?.abort()
    const ctl = new AbortController()
    abortRef.current = ctl
    assetsApi
      .listItems({ limit: 8, sort: 'created_desc' }, ctl.signal)
      .then(
        (r) => {
          if (ctl.signal.aborted) return
          recentAssetsCache = { items: r.items, at: Date.now() }
          setItems(r.items)
        },
        () => {
          if (!ctl.signal.aborted) setItems((p) => p ?? [])
        },
      )
  }, [])

  useEffect(() => {
    if (!active) {
      abortRef.current?.abort()
      return
    }
    load(false)
    return () => abortRef.current?.abort()
  }, [active, load])

  useLiveEvent((m) => {
    if (m.type === 'assets.changed' || m.type === 'reset') {
      recentAssetsCache = null
      if (active) load(true)
    }
  })

  return (
    <Widget
      title="最近素材"
      icon={Images}
      iconTone="text-primary bg-primary-soft border-tone-info-line"
      href="#assets"
      linkLabel="素材中心"
    >
      {!items ? (
        <div className="ui-skeleton m-3 h-28 rounded-lg" />
      ) : !items.length ? (
        <div className="px-4 py-6 text-center text-[12.5px] text-muted">
          还没有纳管素材。前往素材中心接入 OSS 桶或本机目录即可开始整理。
        </div>
      ) : (
        <div className="grid grid-cols-2 gap-2 p-3 @sm:grid-cols-4">
          {items.map((it) => (
            <div
              key={it.id}
              onClick={() => openLink({ module: 'assets', tab: `item/${it.id}` })}
              className="group relative flex cursor-pointer flex-col overflow-hidden rounded-lg border border-hairline-soft bg-surface transition hover:border-primary/60"
            >
              <div className="relative aspect-[16/10] w-full overflow-hidden bg-surface-strong">
                {it.thumb_url ? (
                  <img
                    src={it.thumb_url}
                    alt={it.title}
                    loading="lazy"
                    className="h-full w-full object-cover transition duration-200 group-hover:scale-[1.03]"
                  />
                ) : (
                  <div className="flex h-full w-full items-center justify-center text-muted">
                    {it.kind === 'video' ? (
                      <Film className="h-5 w-5 opacity-60" />
                    ) : it.kind === 'audio' ? (
                      <Music className="h-5 w-5 text-primary/70" />
                    ) : it.kind === 'image' ? (
                      <ImageIcon className="h-5 w-5 opacity-60" />
                    ) : (
                      <FileIcon className="h-5 w-5 opacity-60" />
                    )}
                  </div>
                )}
                {it.duration_ms > 0 && (
                  <span className="absolute bottom-1 right-1 rounded bg-black/65 px-1 py-0.5 font-mono text-[9.5px] text-white">
                    {formatDuration(it.duration_ms)}
                  </span>
                )}
                <button
                  type="button"
                  title="复制链接"
                  onClick={async (e) => {
                    e.stopPropagation()
                    const ok = await copyText(assetLink(it))
                    notify(ok ? copiedLabel('已复制链接', assetLink(it)) : COPY_FAILED, !ok)
                  }}
                  className="absolute right-1 top-1 rounded bg-black/65 p-1 text-white opacity-0 transition hover:bg-primary group-hover:opacity-100"
                >
                  <Copy className="h-3 w-3" />
                </button>
              </div>
              <div className="truncate px-1.5 py-1 text-[11px] text-ink" title={it.title}>
                {it.title}
              </div>
            </div>
          ))}
        </div>
      )}
    </Widget>
  )
}

/** 素材存储概览：展示各 OSS 桶/本机卷占用、待整理数与重复可回收估算 */
export function AssetsOverviewWidget({ active }: { active: boolean }) {
  ensureAssetsAuthReset()
  const [stats, setStats] = useState<AssetStorageAnalytics | null>(() => overviewAssetsCache?.stats ?? null)
  const abortRef = useRef<AbortController | null>(null)

  const load = useCallback((force = false) => {
    if (!force && overviewAssetsCache && Date.now() - overviewAssetsCache.at < 15_000) return
    abortRef.current?.abort()
    const ctl = new AbortController()
    abortRef.current = ctl
    assetsApi.storageAnalytics(ctl.signal).then(
      (next) => {
        if (ctl.signal.aborted) return
        overviewAssetsCache = { stats: next, at: Date.now() }
        setStats(next)
      },
      () => {
        if (!ctl.signal.aborted) setStats((p) => p ?? null)
      },
    )
  }, [])

  useEffect(() => {
    if (!active) {
      abortRef.current?.abort()
      return
    }
    load(false)
    return () => abortRef.current?.abort()
  }, [active, load])

  useLiveEvent((m) => {
    if (m.type === 'assets.changed' || m.type === 'reset') {
      overviewAssetsCache = null
      if (active) load(true)
    }
  })

  return (
    <Widget
      title="素材存储概览"
      icon={BarChart3}
      iconTone="text-violet-500 bg-violet-500/10 border-violet-500/20"
      href="#assets"
      linkLabel="素材中心"
    >
      {!stats ? (
        <div className="ui-skeleton m-3 h-28 rounded-lg" />
      ) : (
        <div className="space-y-3 p-3.5 text-xs">
          <div className="grid grid-cols-3 gap-2 text-center">
            <div className="rounded-lg border border-hairline-soft bg-surface py-2">
              <div className="text-[10.5px] text-muted">总素材</div>
              <div className="mt-0.5 text-sm font-semibold text-ink">{stats.total_assets}</div>
              <div className="text-[10px] text-muted">{formatBytes(stats.total_bytes)}</div>
            </div>
            <div className="rounded-lg border border-hairline-soft bg-surface py-2">
              <div className="text-[10.5px] text-muted">待打标</div>
              <div className="mt-0.5 text-sm font-semibold text-ink">{stats.total_untagged}</div>
              <div className="text-[10px] text-muted">收件箱</div>
            </div>
            <div className="rounded-lg border border-hairline-soft bg-surface py-2">
              <div className="text-[10.5px] text-muted">重复组</div>
              <div className="mt-0.5 text-sm font-semibold text-primary">{stats.duplicate_groups}</div>
              <div className="text-[10px] text-muted">省 {formatBytes(stats.reclaimable_bytes)}</div>
            </div>
          </div>
          {stats.sources.length > 0 && (
            <div className="space-y-1.5">
              {stats.sources.slice(0, 4).map((s) => (
                <button
                  key={s.source_id}
                  type="button"
                  onClick={() => openLink({ module: 'assets', tab: `source/${s.source_id}` })}
                  className="flex w-full items-center justify-between gap-2 rounded-md px-1.5 py-1 text-left hover:bg-surface"
                >
                  <span className="flex min-w-0 items-center gap-1.5 text-ink">
                    {s.source_kind === 's3' ? (
                      <Cloud className="h-3.5 w-3.5 shrink-0 text-primary" />
                    ) : (
                      <HardDrive className="h-3.5 w-3.5 shrink-0 text-emerald-500" />
                    )}
                    <span className="truncate">{s.source_name}</span>
                  </span>
                  <span className="shrink-0 font-mono text-[11px] text-muted">
                    {s.asset_count} · {formatBytes(s.total_bytes)}
                  </span>
                </button>
              ))}
            </div>
          )}
        </div>
      )}
    </Widget>
  )
}
