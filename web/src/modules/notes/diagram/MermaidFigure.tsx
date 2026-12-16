import { useEffect, useState } from 'react'
import { Loader2, Maximize2 } from 'lucide-react'
import { LightboxViewer } from './LightboxViewer'
import { cachedMermaidSvg, renderMermaidSvg } from './mermaidEngine'
import { isDarkThemeActive } from './palette'
import { downloadSvgString } from './svgExport'

/** Read-only Mermaid diagram. Code that does not parse stays readable as text (AI answers, half-streamed blocks). */
export function MermaidFigure({ code, noteTheme, title = 'Mermaid 图表' }: { code: string; noteTheme?: string; title?: string }) {
  const dark = isDarkThemeActive(noteTheme)
  const [res, setRes] = useState<{ svg: string } | { error: string } | null>(() => cachedMermaidSvg(code, dark))
  const [lightbox, setLightbox] = useState(false)

  useEffect(() => {
    const hit = cachedMermaidSvg(code, dark)
    if (hit) {
      setRes(hit)
      return
    }
    let alive = true
    const timer = window.setTimeout(() => {
      void renderMermaidSvg(code, dark).then((r) => {
        if (alive) setRes(r)
      })
    }, 200)
    return () => {
      alive = false
      window.clearTimeout(timer)
    }
  }, [code, dark])

  if (res && 'error' in res) {
    return (
      <div className="my-3">
        <pre>
          <code className="hljs language-mermaid">{code}</code>
        </pre>
        <div className="mt-1 text-[11px] text-muted" title={res.error}>
          这段 Mermaid 有语法错误，显示源码
        </div>
      </div>
    )
  }
  const svg = res?.svg
  return (
    <div className="group relative my-3 overflow-hidden rounded-xl border border-hairline bg-canvas">
      {svg ? (
        <>
          <div
            onClick={() => setLightbox(true)}
            className="flex cursor-zoom-in items-center justify-center overflow-auto p-4 [&>svg]:h-auto [&>svg]:max-h-[480px] [&>svg]:max-w-full"
            dangerouslySetInnerHTML={{ __html: svg }}
          />
          <button
            type="button"
            title="放大查看"
            aria-label="放大查看"
            onClick={() => setLightbox(true)}
            className="ui-icon-btn absolute right-2 top-2 h-6 w-6 opacity-0 focus-visible:opacity-100 group-hover:opacity-100"
          >
            <Maximize2 className="h-3.5 w-3.5" />
          </button>
        </>
      ) : (
        <div className="flex min-h-24 items-center justify-center gap-2 text-xs text-muted">
          <Loader2 className="h-4 w-4 animate-spin" />
          正在渲染图表…
        </div>
      )}
      {lightbox && svg && (
        <LightboxViewer title={title} svg={svg} darkMode={false} onClose={() => setLightbox(false)} onDownloadSvg={() => downloadSvgString(svg, 'mermaid-diagram.svg')} />
      )}
    </div>
  )
}
