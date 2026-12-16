import { useCallback, useEffect, useState } from 'react'
import { Loader2, Lock, Maximize2, Workflow } from 'lucide-react'
import { useLiveEvent } from '../../../shell/live'
import { diagramApi } from './api'
import { DIAGRAM_PREVIEW_CACHE } from './DiagramBlock'
import { LightboxViewer } from './LightboxViewer'
import { isDarkThemeActive } from './palette'
import { downloadSvgString } from './svgExport'
import type { NoteDiagramDTO } from './types'

/** A board in the read-only note preview: its stored picture, without the editor. */
export function DiagramFigure({ diagramId, title, height, noteId, noteTheme }: { diagramId: string; title: string; height: number; noteId: string; noteTheme?: string }) {
  const [dto, setDto] = useState<NoteDiagramDTO | null>(() => DIAGRAM_PREVIEW_CACHE.get(diagramId) || null)
  const [err, setErr] = useState('')
  const [lightbox, setLightbox] = useState(false)
  const dark = isDarkThemeActive(noteTheme)

  const load = useCallback(() => {
    diagramApi
      .preview(diagramId, noteId)
      .then((r) => {
        DIAGRAM_PREVIEW_CACHE.set(diagramId, r)
        setDto(r)
        setErr('')
      })
      .catch((e: unknown) => {
        setDto(null)
        setErr(e instanceof Error ? e.message : '加载画板失败')
      })
  }, [diagramId, noteId])
  useEffect(load, [load])
  useLiveEvent((ev) => {
    if (ev.type === 'notes.changed' || ev.type === 'sync.completed') load()
  })

  const name = dto?.title || title || '流程图 / 架构图'
  const svg = dto?.preview_svg || ''
  const locked = /锁定|解锁/.test(err)
  return (
    <div className="overflow-hidden rounded-xl border border-hairline bg-surface/60">
      <div className="flex items-center gap-1.5 border-b border-hairline/70 bg-surface px-3 py-1.5 text-xs text-ink">
        <Workflow className="h-3.5 w-3.5 shrink-0 text-primary" />
        <span className="min-w-0 flex-1 truncate font-medium">{name}</span>
        {svg && (
          <button type="button" title="放大查看" aria-label="放大查看" onClick={() => setLightbox(true)} className="ui-icon-btn h-6 w-6">
            <Maximize2 className="h-3.5 w-3.5" />
          </button>
        )}
      </div>
      <div
        onClick={() => svg && setLightbox(true)}
        style={{ minHeight: height || undefined }}
        className={`flex items-center justify-center overflow-auto p-4 ${dark ? 'bg-[#16181d]' : 'bg-white'} ${svg ? 'cursor-zoom-in' : ''}`}
      >
        {svg ? (
          <div
            className="flex w-full items-center justify-center [&>svg]:h-auto [&>svg]:max-h-[480px] [&>svg]:max-w-full"
            style={{ filter: dark ? 'invert(0.92) hue-rotate(180deg)' : undefined }}
            dangerouslySetInnerHTML={{ __html: svg }}
          />
        ) : locked ? (
          <div className="flex items-center gap-2 py-8 text-xs text-muted">
            <Lock className="h-4 w-4" />
            此画板已随笔记加密，解锁笔记后查看
          </div>
        ) : err ? (
          <div className="py-8 text-xs text-tone-error">{err}</div>
        ) : dto ? (
          <div className="py-8 text-xs text-muted">空白画板</div>
        ) : (
          <Loader2 className="my-8 h-4 w-4 animate-spin text-muted" />
        )}
      </div>
      {lightbox && svg && (
        <LightboxViewer title={name} svg={svg} darkMode={dark} onClose={() => setLightbox(false)} onDownloadSvg={() => downloadSvgString(svg, `${name.replace(/[/\\:*?"<>|]/g, '_')}.svg`)} />
      )}
    </div>
  )
}
