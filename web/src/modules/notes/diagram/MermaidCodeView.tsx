import { useContext, useEffect, useRef, useState } from 'react'
import { NodeViewContent, NodeViewWrapper, type NodeViewProps } from '@tiptap/react'
import { ArrowUpRight, Check, Code2, Columns2, Copy, Download, Eye, Loader2, Maximize2, Workflow } from 'lucide-react'
import { copyText } from '../../../ui/clipboard'
import { useShell } from '../../../shell/context'
import { DiagramHostContext, insertDiagramBlock } from './DiagramBlock'
import { LightboxViewer } from './LightboxViewer'
import { renderMermaidSvg } from './mermaidEngine'
import { isDarkThemeActive } from './palette'
import { downloadDataUrl, downloadSvgString, svgToPngDataUrl } from './svgExport'
import { MERMAID_TEMPLATES } from './templates'

type ViewMode = 'preview' | 'split' | 'code'

/** Feishu-themed Mermaid block view with IntersectionObserver lazy rendering, split preview, and board conversion. */
export function MermaidCodeView({ node, editor, getPos }: NodeViewProps) {
  const host = useContext(DiagramHostContext)
  const { notify } = useShell()
  const code = node.textContent
  const darkMode = isDarkThemeActive(host.noteTheme)
  const isMobile = host.mobile || (typeof window !== 'undefined' && window.innerWidth < 768)

  const [mode, setMode] = useState<ViewMode>(() => (!code.trim() ? 'split' : 'preview'))
  const [inView, setInView] = useState(false)
  const [svg, setSvg] = useState('')
  const [err, setErr] = useState('')
  const [rendering, setRendering] = useState(false)
  const [copied, setCopied] = useState(false)
  const [lightbox, setLightbox] = useState(false)
  const rootRef = useRef<HTMLDivElement | null>(null)

  // Lazy load Mermaid only when the block scrolls near the viewport.
  useEffect(() => {
    const el = rootRef.current
    if (!el || inView) return
    if (typeof IntersectionObserver === 'undefined') {
      setInView(true)
      return
    }
    const obs = new IntersectionObserver(
      (entries) => {
        if (entries.some((e) => e.isIntersecting)) {
          setInView(true)
          obs.disconnect()
        }
      },
      { rootMargin: '220px' },
    )
    obs.observe(el)
    return () => obs.disconnect()
  }, [inView])

  useEffect(() => {
    if (!inView || mode === 'code') return
    if (!code.trim()) {
      setSvg('')
      setErr('')
      return
    }
    let alive = true
    const timer = window.setTimeout(() => {
      setRendering(true)
      renderMermaidSvg(code, darkMode).then((res) => {
        if (!alive) return
        setRendering(false)
        if ('svg' in res) {
          setSvg(res.svg)
          setErr('')
        } else {
          setErr(res.error)
        }
      })
    }, 180)
    return () => {
      alive = false
      window.clearTimeout(timer)
    }
  }, [code, darkMode, inView, mode])

  const replaceCodeWith = (nextCode: string) => {
    if (!editor.isEditable || typeof getPos !== 'function') return
    const pos = getPos()
    if (typeof pos !== 'number') return
    editor
      .chain()
      .focus()
      .command(({ tr }) => {
        tr.replaceWith(pos + 1, pos + 1 + node.content.size, editor.schema.text(nextCode))
        return true
      })
      .run()
  }

  const handleConvert = () => {
    if (!host.onConvertMermaid) return
    const pos = typeof getPos === 'function' ? getPos() : undefined
    host.onConvertMermaid(
      code,
      typeof pos === 'number'
        ? () => {
            editor
              .chain()
              .focus()
              .deleteRange({ from: pos, to: pos + node.nodeSize })
              .run()
          }
        : undefined,
      (dto) => {
        if (typeof pos === 'number') {
          const insertPos = Math.min(pos + node.nodeSize, editor.state.doc.content.size)
          editor
            .chain()
            .focus()
            .insertContentAt(insertPos, { type: 'diagramBlock', attrs: { diagramId: dto.id, title: dto.title } })
            .run()
        } else {
          insertDiagramBlock(editor, dto)
        }
      },
    )
  }

  const handleDownloadSvg = () => {
    if (!svg) return
    downloadSvgString(svg, 'mermaid-diagram.svg')
  }
  const handleDownloadPng = async () => {
    if (!svg) return
    try {
      const png = await svgToPngDataUrl(svg, 900, 540, false)
      downloadDataUrl(png, 'mermaid-diagram.png')
    } catch (e: any) {
      notify('导出 PNG 失败：' + e.message, true)
    }
  }

  return (
    <NodeViewWrapper className="note-mermaid my-3">
      <div ref={rootRef} className="overflow-hidden rounded-xl border border-hairline bg-surface/60">
        {/* Toolbar */}
        <div
          contentEditable={false}
          className="flex flex-wrap items-center justify-between gap-2 border-b border-hairline/70 bg-surface px-3 py-1.5 text-xs"
        >
          <div className="flex items-center gap-1.5">
            <Workflow className="h-3.5 w-3.5 text-primary" />
            <span className="font-medium text-ink">Mermaid 图表</span>
            <div className="ml-1 flex items-center rounded-md border border-hairline bg-canvas p-0.5 text-[11px]">
              <button
                type="button"
                onClick={() => setMode('preview')}
                className={`flex items-center gap-1 rounded px-1.5 py-0.5 ${mode === 'preview' ? 'bg-primary-soft text-primary-ink font-medium' : 'text-muted hover:text-ink'}`}
              >
                <Eye className="h-3 w-3" />
                预览
              </button>
              {!isMobile && editor.isEditable && (
                <button
                  type="button"
                  onClick={() => setMode('split')}
                  className={`flex items-center gap-1 rounded px-1.5 py-0.5 ${mode === 'split' ? 'bg-primary-soft text-primary-ink font-medium' : 'text-muted hover:text-ink'}`}
                >
                  <Columns2 className="h-3 w-3" />
                  分屏
                </button>
              )}
              {editor.isEditable && (
                <button
                  type="button"
                  onClick={() => setMode('code')}
                  className={`flex items-center gap-1 rounded px-1.5 py-0.5 ${mode === 'code' ? 'bg-primary-soft text-primary-ink font-medium' : 'text-muted hover:text-ink'}`}
                >
                  <Code2 className="h-3 w-3" />
                  代码
                </button>
              )}
            </div>
          </div>

          <div className="flex items-center gap-1">
            {editor.isEditable && !isMobile && host.onConvertMermaid && code.trim() && (
              <button
                type="button"
                title="转为可自由编辑的 Excalidraw 画板（支持流程图、ER 图、时序图、类图）"
                onClick={handleConvert}
                className="flex h-6 items-center gap-1 rounded bg-primary-soft px-2 text-[11px] font-medium text-primary-ink hover:bg-primary/15"
              >
                <ArrowUpRight className="h-3 w-3" />
                转为自由画板
              </button>
            )}
            {svg && (
              <>
                <button
                  type="button"
                  title="放大查看"
                  onClick={() => setLightbox(true)}
                  className="flex h-6 w-6 items-center justify-center rounded text-muted hover:bg-surface-strong hover:text-ink"
                >
                  <Maximize2 className="h-3.5 w-3.5" />
                </button>
                <button
                  type="button"
                  title="导出 SVG"
                  onClick={handleDownloadSvg}
                  className="hidden h-6 items-center gap-0.5 rounded px-1.5 text-[11px] text-muted hover:bg-surface-strong hover:text-ink sm:flex"
                >
                  <Download className="h-3 w-3" />
                  SVG
                </button>
              </>
            )}
            <button
              type="button"
              title="复制 Mermaid 源码"
              onClick={() =>
                void copyText(code).then((ok) => {
                  if (!ok) return
                  setCopied(true)
                  setTimeout(() => setCopied(false), 1200)
                })
              }
              className="flex h-6 w-6 items-center justify-center rounded text-muted hover:bg-surface-strong hover:text-ink"
            >
              {copied ? <Check className="h-3 w-3 text-tone-ok" /> : <Copy className="h-3 w-3" />}
            </button>
          </div>
        </div>

        {/* Starter templates strip when code is empty */}
        {!code.trim() && editor.isEditable && (
          <div contentEditable={false} className="flex flex-wrap items-center gap-1.5 border-b border-hairline/60 bg-canvas/70 px-3 py-2 text-[11px]">
            <span className="text-muted">快速套用模板：</span>
            {MERMAID_TEMPLATES.map((t) => (
              <button
                key={t.id}
                type="button"
                onClick={() => replaceCodeWith(t.code)}
                className="rounded-md border border-hairline bg-surface px-2 py-0.5 text-body hover:border-primary/50 hover:text-primary-ink"
              >
                {t.label}
              </button>
            ))}
          </div>
        )}

        {/* Body: preview / split / code */}
        <div className={mode === 'split' ? 'grid grid-cols-1 divide-y divide-hairline md:grid-cols-2 md:divide-x md:divide-y-0' : ''}>
          {/* Code editor (kept mounted so ProseMirror NodeViewContent stays intact; hidden visually in preview mode) */}
          <div className={mode === 'preview' ? 'hidden' : 'bg-canvas/80 p-3'}>
            <pre spellCheck={false} className="!m-0 !border-0 !bg-transparent !p-0 text-xs leading-relaxed">
              <NodeViewContent<'code'> as="code" className="language-mermaid font-mono" />
            </pre>
          </div>

          {mode !== 'code' && (
            <div
              contentEditable={false}
              onDoubleClick={() => {
                if (svg) setLightbox(true)
              }}
              className="flex min-h-32 items-center justify-center overflow-auto bg-canvas p-4"
            >
              {rendering && !svg ? (
                <div className="flex items-center gap-2 text-xs text-muted">
                  <Loader2 className="h-4 w-4 animate-spin" />
                  正在渲染 Mermaid…
                </div>
              ) : err ? (
                <div className="w-full rounded-lg border border-amber-500/30 bg-amber-500/10 p-3 text-xs text-amber-700 dark:text-amber-300">
                  <div className="font-medium">Mermaid 语法有误</div>
                  <div className="mt-1 whitespace-pre-wrap font-mono text-[11px] opacity-90">{err}</div>
                </div>
              ) : svg ? (
                <div
                  className="flex w-full cursor-zoom-in items-center justify-center [&>svg]:max-h-[480px] [&>svg]:max-w-full [&>svg]:h-auto"
                  dangerouslySetInnerHTML={{ __html: svg }}
                />
              ) : (
                <div className="text-xs text-muted">点击上方模板或在左侧输入 Mermaid 语法</div>
              )}
            </div>
          )}
        </div>
      </div>

      {lightbox && svg && (
        <LightboxViewer
          title="Mermaid 图表"
          svg={svg}
          darkMode={false}
          onClose={() => setLightbox(false)}
          onDownloadSvg={handleDownloadSvg}
          onDownloadPng={() => void handleDownloadPng()}
        />
      )}
    </NodeViewWrapper>
  )
}
