import { createContext, lazy, Suspense, useCallback, useContext, useEffect, useState } from 'react'
import { Node, type Editor, type Range } from '@tiptap/core'
import { NodeViewWrapper, ReactNodeViewRenderer, type NodeViewProps } from '@tiptap/react'
import { Download, Edit3, Loader2, Lock, Maximize2, Moon, Sun, Trash2, Workflow } from 'lucide-react'
import { useLiveEvent } from '../../../shell/live'
import { useShell } from '../../../shell/context'
import { diagramApi } from './api'
import { LightboxViewer } from './LightboxViewer'
import { isDarkThemeActive } from './palette'
import { downloadDataUrl, downloadSvgString, svgToPngDataUrl } from './svgExport'
import type { NoteDiagramDTO } from './types'

// Lazy: reading notes only shows the stored SVG, the editor loads when a board is opened.
export const ExcalidrawEditorModal = lazy(async () => {
  await import('./excalidrawAssets')
  return import('./ExcalidrawEditorModal')
})

export interface DiagramHostContextValue {
  noteId: string
  noteTheme?: string
  mobile?: boolean
  onConvertMermaid?: (code: string, replaceNode?: () => void, insertAfter?: (dto: NoteDiagramDTO) => void) => void
}

export const DiagramHostContext = createContext<DiagramHostContextValue>({ noteId: '' })

/** Stored pictures by board, shared with the read-only preview. */
export const DIAGRAM_PREVIEW_CACHE = new Map<string, NoteDiagramDTO>()

export function primeDiagramPreviewCache(dto: NoteDiagramDTO) {
  DIAGRAM_PREVIEW_CACHE.set(dto.id, dto)
}

function escapeAttr(v: string): string {
  return (v || '').replace(/&/g, '&amp;').replace(/"/g, '&quot;').replace(/</g, '&lt;').replace(/>/g, '&gt;')
}

function unescapeAttr(v: string): string {
  return (v || '').replace(/&quot;/g, '"').replace(/&lt;/g, '<').replace(/&gt;/g, '>').replace(/&amp;/g, '&')
}

export function diagramBlockMarkdown(attrs: { diagramId: string; title?: string; height?: number }): string {
  const parts = [`data-diagram="${escapeAttr(attrs.diagramId)}"`]
  if (attrs.title) parts.push(`data-title="${escapeAttr(attrs.title)}"`)
  if (attrs.height && attrs.height >= 160 && attrs.height <= 960) parts.push(`data-height="${Math.round(attrs.height)}"`)
  return `<div ${parts.join(' ')}></div>\n`
}

const DIAGRAM_ID_RE = /^[A-Za-z0-9_-]{8,64}$/
const DIAGRAM_BLOCK_RE = /^ {0,3}<div((?:\s+data-(?:diagram|title|height)="[^"<>]*")+)\s*><\/div>[ \t]*(?:\n+|$)/
const DIAGRAM_ATTR_RE = /\s+data-(diagram|title|height)="([^"<>]*)"/g

export function parseDiagramAttrs(raw: string): { diagramId: string; title: string; height: number } | null {
  let diagramId = ''
  let title = ''
  let height = 0
  let m: RegExpExecArray | null
  DIAGRAM_ATTR_RE.lastIndex = 0
  while ((m = DIAGRAM_ATTR_RE.exec(raw)) !== null) {
    const val = unescapeAttr(m[2])
    if (m[1] === 'diagram') diagramId = val.trim()
    else if (m[1] === 'title') title = val
    else if (m[1] === 'height') height = Number(val) || 0
  }
  if (!DIAGRAM_ID_RE.test(diagramId)) return null
  return { diagramId, title, height }
}

export function insertDiagramBlock(editor: Editor, dto: NoteDiagramDTO, range?: Range) {
  primeDiagramPreviewCache(dto)
  const content = {
    type: 'diagramBlock',
    attrs: { diagramId: dto.id, title: dto.title || '未命名图表', height: 0 },
  }
  const chain = editor.chain().focus()
  if (range) chain.deleteRange(range)
  chain.insertContent(content).run()
}

function DiagramBlockView({ node, updateAttributes, deleteNode, editor }: NodeViewProps) {
  const host = useContext(DiagramHostContext)
  const { notify } = useShell()
  const diagramId = String(node.attrs.diagramId || '')
  const fallbackTitle = String(node.attrs.title || '流程图 / 架构图')
  const customHeight = Number(node.attrs.height) || 0

  const [dto, setDto] = useState<NoteDiagramDTO | null>(() => DIAGRAM_PREVIEW_CACHE.get(diagramId) || null)
  const [loading, setLoading] = useState(() => !DIAGRAM_PREVIEW_CACHE.has(diagramId))
  const [err, setErr] = useState('')
  const [lockedErr, setLockedErr] = useState(false)
  const [editing, setEditing] = useState(false)
  const [lightbox, setLightbox] = useState(false)
  const [forceLight, setForceLight] = useState(false)

  const darkMode = isDarkThemeActive(host.noteTheme)
  const effectiveDark = darkMode && !forceLight
  const isMobile = host.mobile || (typeof window !== 'undefined' && window.innerWidth < 768)

  const fetchPreview = useCallback(
    (silent = false) => {
      if (!diagramId) return
      if (!silent) setLoading(true)
      setErr('')
      setLockedErr(false)
      diagramApi
        .preview(diagramId, host.noteId)
        .then((res) => {
          DIAGRAM_PREVIEW_CACHE.set(diagramId, res)
          setDto(res)
          setLoading(false)
          if (res.title && res.title !== fallbackTitle && editor.isEditable) {
            updateAttributes({ title: res.title })
          }
        })
        .catch((e: any) => {
          setLoading(false)
          const msg = String(e?.message || e || '加载画板失败')
          if (msg.includes('锁定') || msg.includes('解锁')) setLockedErr(true)
          setErr(msg)
        })
    },
    [diagramId, host.noteId, fallbackTitle, editor.isEditable, updateAttributes],
  )

  useEffect(() => {
    fetchPreview(DIAGRAM_PREVIEW_CACHE.has(diagramId))
  }, [diagramId, fetchPreview])

  // Auto-refresh preview when another device syncs updates (unless actively editing).
  useLiveEvent((ev) => {
    if (editing) return
    if (ev.type === 'notes.changed' || ev.type === 'sync.completed') {
      fetchPreview(true)
    }
  })

  const title = dto?.title || fallbackTitle
  const svg = dto?.preview_svg || ''

  const handleDownloadSvg = () => {
    if (!svg) return
    downloadSvgString(svg, `${(title || 'diagram').replace(/[/\\:*?"<>|]/g, '_')}.svg`)
  }
  const handleDownloadPng = async () => {
    if (!svg) return
    try {
      const png = await svgToPngDataUrl(svg, dto?.width || 800, dto?.height || 480, effectiveDark)
      downloadDataUrl(png, `${(title || 'diagram').replace(/[/\\:*?"<>|]/g, '_')}.png`)
    } catch (e: any) {
      notify('导出 PNG 失败：' + e.message, true)
    }
  }

  return (
    <NodeViewWrapper contentEditable={false} data-diagram-block={diagramId} className="my-3">
      <div className="group relative overflow-hidden rounded-xl border border-hairline bg-surface/60 transition-colors hover:border-primary/40">
        {/* Compact header strip */}
        <div className="flex items-center justify-between gap-2 border-b border-hairline/70 bg-surface px-3 py-1.5 text-xs">
          <div className="flex min-w-0 items-center gap-1.5 text-ink">
            <Workflow className="h-3.5 w-3.5 shrink-0 text-primary" />
            <span className="truncate font-medium">{title}</span>
            {isMobile && <span className="text-[10px] text-muted">· 只读预览</span>}
          </div>
          <div className="flex items-center gap-1 opacity-85 transition-opacity group-hover:opacity-100">
            {darkMode && (
              <button
                type="button"
                title={forceLight ? '跟随暗色主题' : '临时切为浅色画底'}
                onClick={() => setForceLight((v) => !v)}
                className="flex h-6 w-6 items-center justify-center rounded text-muted hover:bg-surface-strong hover:text-ink"
              >
                {forceLight ? <Moon className="h-3.5 w-3.5" /> : <Sun className="h-3.5 w-3.5" />}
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
                  title="下载 SVG"
                  onClick={handleDownloadSvg}
                  className="hidden h-6 items-center gap-0.5 rounded px-1.5 text-[11px] text-muted hover:bg-surface-strong hover:text-ink sm:flex"
                >
                  <Download className="h-3 w-3" />
                  SVG
                </button>
              </>
            )}
            {editor.isEditable && !isMobile && !lockedErr && (
              <button
                type="button"
                onClick={() => setEditing(true)}
                className="flex h-6 items-center gap-1 rounded bg-primary-soft px-2 text-[11px] font-medium text-primary-ink hover:bg-primary/15"
              >
                <Edit3 className="h-3 w-3" />
                编辑
              </button>
            )}
            {editor.isEditable && (
              <button
                type="button"
                title="移除画板块"
                onClick={deleteNode}
                className="flex h-6 w-6 items-center justify-center rounded text-muted hover:bg-rose-500/10 hover:text-rose-500"
              >
                <Trash2 className="h-3.5 w-3.5" />
              </button>
            )}
          </div>
        </div>

        {/* Pure static SVG preview area (no editor code loaded) */}
        <div
          onClick={() => {
            if (isMobile && svg) setLightbox(true)
          }}
          onDoubleClick={() => {
            if (editor.isEditable && !isMobile && !lockedErr) setEditing(true)
            else if (svg) setLightbox(true)
          }}
          style={{ minHeight: customHeight ? `${customHeight}px` : undefined }}
          className={`flex items-center justify-center overflow-auto p-4 ${
            effectiveDark ? 'bg-[#16181d]' : 'bg-white'
          } ${editor.isEditable && !isMobile ? 'cursor-pointer' : 'cursor-zoom-in'}`}
        >
          {loading ? (
            <div className="flex items-center gap-2 py-8 text-xs text-muted">
              <Loader2 className="h-4 w-4 animate-spin" />
              加载图表预览…
            </div>
          ) : lockedErr ? (
            <div className="flex items-center gap-2 py-8 text-xs text-muted">
              <Lock className="h-4 w-4" />
              此画板已随笔记加密，解锁笔记后查看
            </div>
          ) : err ? (
            <div className="py-8 text-xs text-rose-500">{err}</div>
          ) : svg ? (
            <div
              className="flex max-h-[520px] w-full items-center justify-center [&>svg]:max-h-[480px] [&>svg]:max-w-full [&>svg]:h-auto"
              style={{ filter: effectiveDark ? 'invert(0.92) hue-rotate(180deg)' : undefined }}
              dangerouslySetInnerHTML={{ __html: svg }}
            />
          ) : (
            <div className="py-8 text-xs text-muted">空白画板，双击开始绘图</div>
          )}
        </div>
      </div>

      {lightbox && svg && (
        <LightboxViewer
          title={title}
          svg={svg}
          darkMode={effectiveDark}
          onClose={() => setLightbox(false)}
          onDownloadSvg={handleDownloadSvg}
          onDownloadPng={() => void handleDownloadPng()}
        />
      )}

      {editing && (
        <Suspense
          fallback={
            <div className="fixed inset-0 z-[1150] flex items-center justify-center bg-black/50 text-sm text-white">
              <Loader2 className="mr-2 h-4 w-4 animate-spin" />
              正在加载画板引擎…
            </div>
          }
        >
          <ExcalidrawEditorModal
            diagramId={diagramId}
            noteId={host.noteId}
            initialTitle={title}
            darkMode={darkMode}
            notify={notify}
            onSaved={(saved) => {
              DIAGRAM_PREVIEW_CACHE.set(saved.id, saved)
              setDto(saved)
              if (editor.isEditable && saved.title) {
                updateAttributes({ title: saved.title })
              }
            }}
            onClose={() => setEditing(false)}
          />
        </Suspense>
      )}
    </NodeViewWrapper>
  )
}

export const DiagramBlock = Node.create({
  name: 'diagramBlock',
  group: 'block',
  atom: true,
  selectable: true,
  draggable: true,
  addAttributes() {
    return {
      diagramId: {
        default: '',
        parseHTML: (el: HTMLElement) => el.getAttribute('data-diagram') || '',
        renderHTML: (a: { diagramId: string }) => ({ 'data-diagram': a.diagramId || '' }),
      },
      title: {
        default: '',
        parseHTML: (el: HTMLElement) => el.getAttribute('data-title') || '',
        renderHTML: (a: { title: string }) => (a.title ? { 'data-title': a.title } : {}),
      },
      height: {
        default: 0,
        parseHTML: (el: HTMLElement) => Number(el.getAttribute('data-height')) || 0,
        renderHTML: (a: { height: number }) => (a.height > 0 ? { 'data-height': String(a.height) } : {}),
      },
    }
  },
  parseHTML() {
    return [
      {
        tag: 'div[data-diagram]',
        getAttrs: (el: HTMLElement) => (DIAGRAM_ID_RE.test(el.getAttribute('data-diagram') || '') ? null : false),
      },
    ]
  },
  renderHTML({ HTMLAttributes }: any) {
    return ['div', HTMLAttributes]
  },
  addNodeView() {
    return ReactNodeViewRenderer(DiagramBlockView)
  },
  markdownTokenizer: {
    name: 'diagramBlock',
    level: 'block',
    start: (src: string) => src.indexOf('<div data-diagram='),
    tokenize(src: string) {
      const m = DIAGRAM_BLOCK_RE.exec(src)
      if (!m) return undefined
      const parsed = parseDiagramAttrs(m[1])
      if (!parsed) return undefined
      return { type: 'diagramBlock', raw: m[0], ...parsed }
    },
  },
  parseMarkdown: (token: any, helpers: any) =>
    helpers.createNode('diagramBlock', {
      diagramId: token.diagramId || '',
      title: token.title || '',
      height: Number(token.height) || 0,
    }),
  renderMarkdown: (node: any) =>
    diagramBlockMarkdown({
      diagramId: node.attrs?.diagramId || '',
      title: node.attrs?.title || '',
      height: Number(node.attrs?.height) || 0,
    }),
} as any)
