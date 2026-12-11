import { useCallback, useEffect, useState } from 'react'
import { Copy, File as FileIcon, Film, Image as ImageIcon, Images, Music } from 'lucide-react'
import { useShell } from '../../shell/context'
import { openLink, useLiveEvent } from '../../shell/live'
import { copyText, COPY_FAILED } from '../../ui/clipboard'
import { Widget } from '../../workbench/HomeWidgets'
import { assetsApi, formatDuration, type AssetView } from './api'

/** 最近素材：展示最近上传/纳管的 8 个素材缩略图与快捷复制入口 */
export function AssetsRecentWidget({ active }: { active: boolean }) {
  const { notify } = useShell()
  const [items, setItems] = useState<AssetView[] | null>(null)

  const load = useCallback(() => {
    assetsApi
      .listItems({ limit: 8, sort: 'created_desc' })
      .then((r) => setItems(r.items), () => setItems([]))
  }, [])

  useEffect(() => {
    if (active) load()
  }, [active, load])

  useLiveEvent((m) => {
    if (active && (m.type === 'assets.changed' || m.type === 'reset')) load()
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
                {it.public_url && (
                  <button
                    type="button"
                    title="复制链接"
                    onClick={async (e) => {
                      e.stopPropagation()
                      const ok = await copyText(it.public_url!)
                      notify(ok ? '已复制链接' : COPY_FAILED, !ok)
                    }}
                    className="absolute right-1 top-1 rounded bg-black/65 p-1 text-white opacity-0 transition hover:bg-primary group-hover:opacity-100"
                  >
                    <Copy className="h-3 w-3" />
                  </button>
                )}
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
