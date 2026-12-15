import { useCallback, useEffect, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import {
  Clipboard,
  Export,
  Graph,
  History,
  Keyboard,
  Selection,
  Snapline,
  Transform,
  type Cell,
  type Edge,
  type Node,
} from '@antv/x6'
import {
  AlignCenterHorizontal,
  AlignCenterVertical,
  AlignLeft,
  AlignStartVertical,
  ArrowRight,
  Check,
  ChevronDown,
  ChevronLeft,
  ChevronRight,
  Download,
  ImagePlus,
  LayoutGrid,
  Loader2,
  Maximize2,
  Moon,
  PanelLeft,
  Redo2,
  Sparkles,
  Sun,
  Trash2,
  Undo2,
  X,
} from 'lucide-react'
import { ARCH_ICONS } from './archIcons'
import { diagramApi } from './api'
import { buildSceneFromIR } from './converters'
import { compressDiagramImage, estimateDataUrlBytes } from './imageCompress'
import { applyDagreLayout } from './layout'
import { PALETTE_LIST } from './palette'
import { attachQuickSpawnTools } from './quickSpawn'
import {
  applyEdgeAppearance,
  applyNodeAppearance,
  buildEdgeConfig,
  createNodeOnGraph,
  deserializeScene,
  downloadDataUrl,
  downloadSvgString,
  exportCleanSvg,
  registerFeishuShapes,
  serializeScene,
  setNodePortsVisible,
  svgToPngDataUrl,
} from './shapes'
import { DIAGRAM_TEMPLATES } from './templates'
import type {
  DiagramEdgeData,
  DiagramIR,
  DiagramNodeData,
  DiagramNodeKind,
  DiagramScene,
  ErField,
  NoteDiagramDTO,
  PaletteKey,
} from './types'
import { AiDiagramDialog } from './AiDiagramDialog'

export interface X6EditorModalProps {
  /** Existing diagram ID to load & update, or null when creating a new diagram. */
  diagramId?: string | null
  noteId?: string
  initialTitle?: string
  /** Optional pre-built scene (e.g. from Mermaid conversion or AI IR) for brand-new diagrams. */
  initialScene?: DiagramScene | null
  darkMode: boolean
  onSaved: (dto: NoteDiagramDTO) => void
  onClose: () => void
  notify?: (msg: string, err?: boolean) => void
}

const FLOW_PALETTE_ITEMS: { kind: DiagramNodeKind; label: string; hint: string }[] = [
  { kind: 'flow-start', label: '开始 / 结束', hint: '圆角胶囊' },
  { kind: 'flow-process', label: '处理步骤', hint: '圆角矩形' },
  { kind: 'flow-decision', label: '条件判断', hint: '分支菱形' },
  { kind: 'flow-io', label: '输入 / 输出', hint: '平行四边形' },
  { kind: 'flow-doc', label: '文档 / 产物', hint: '带色条卡片' },
  { kind: 'flow-note', label: '注释便签', hint: '虚线说明' },
]

export default function X6EditorModal({
  diagramId,
  noteId = '',
  initialTitle = '',
  initialScene = null,
  darkMode,
  onSaved,
  onClose,
  notify,
}: X6EditorModalProps) {
  const containerRef = useRef<HTMLDivElement | null>(null)
  const graphRef = useRef<Graph | null>(null)
  const fileInputRef = useRef<HTMLInputElement | null>(null)

  const [title, setTitle] = useState(initialTitle || '未命名图表')
  const [direction, setDirection] = useState<'LR' | 'TB'>('LR')
  const [canvasDark, setCanvasDark] = useState(darkMode)
  const [sidebarOpen, setSidebarOpen] = useState(true)
  const [sideTab, setSideTab] = useState<'flow' | 'arch' | 'container' | 'er'>('flow')
  const [loading, setLoading] = useState(!!diagramId)
  const [saving, setSaving] = useState(false)
  const [dirty, setDirty] = useState(!!initialScene)
  const [isEmpty, setIsEmpty] = useState(!diagramId && !initialScene)
  const [canUndo, setCanUndo] = useState(false)
  const [canRedo, setCanRedo] = useState(false)
  const [selectedCells, setSelectedCells] = useState<Cell[]>([])
  const [tplMenuOpen, setTplMenuOpen] = useState(false)
  const [aiOpen, setAiOpen] = useState(false)
  const [editingCell, setEditingCell] = useState<{
    id: string
    isEdge: boolean
    kind?: DiagramNodeKind
    label: string
    subtitle: string
    icon: string
    fields: ErField[]
  } | null>(null)
  const [updatedAt, setUpdatedAt] = useState<string | undefined>(undefined)
  const [activeId, setActiveId] = useState<string | null>(diagramId || null)

  const openEditForCell = useCallback((cell: Cell) => {
    if (cell.isEdge()) {
      const data = (cell.getData() || {}) as DiagramEdgeData
      setEditingCell({
        id: cell.id,
        isEdge: true,
        label: data.label || '',
        subtitle: '',
        icon: '',
        fields: [],
      })
      return
    }
    if (cell.isNode()) {
      const data = (cell.getData() || {}) as DiagramNodeData
      setEditingCell({
        id: cell.id,
        isEdge: false,
        kind: (data.kind || cell.shape) as DiagramNodeKind,
        label: data.label || '',
        subtitle: data.subtitle || '',
        icon: data.icon || 'service',
        fields: data.fields ? data.fields.map((f) => ({ ...f })) : [{ name: 'id', type: 'bigint', pk: true }, { name: 'name', type: 'varchar' }],
      })
    }
  }, [])

  const applyIRToGraph = useCallback((ir: DiagramIR, replace = true) => {
    const graph = graphRef.current
    if (!graph) return
    const scene = buildSceneFromIR(ir)
    if (replace) {
      const meta = deserializeScene(graph, scene)
      setDirection(meta.direction)
      if (ir.title) setTitle(ir.title)
    } else {
      // Append offset to the right of existing content
      const bbox = graph.getContentBBox({ useCellGeometry: true })
      const dx = graph.getCells().length ? Math.round(bbox.x + bbox.width + 80) : 0
      const dy = graph.getCells().length ? Math.round(bbox.y) : 0
      const idMap = new Map<string, string>()
      const suffix = '_' + Math.random().toString(36).slice(2, 6)
      graph.batchUpdate('append-ir', () => {
        for (const c of scene.cells) {
          if (c.shape === 'edge') continue
          const nid = c.id + suffix
          idMap.set(c.id, nid)
        }
        for (const c of scene.cells) {
          if (c.shape === 'edge') continue
          createNodeOnGraph(graph, {
            id: idMap.get(c.id),
            kind: (c.data?.kind || c.shape) as DiagramNodeKind,
            x: (Number(c.x) || 0) + dx,
            y: (Number(c.y) || 0) + dy,
            width: c.width,
            height: c.height,
            label: c.data?.label,
            subtitle: c.data?.subtitle,
            icon: c.data?.icon,
            palette: c.data?.palette,
            dashed: c.data?.dashed,
            fields: c.data?.fields,
            parent: c.parent ? idMap.get(c.parent) : undefined,
          })
        }
        for (const c of scene.cells) {
          if (c.shape !== 'edge') continue
          const srcId = idMap.get(c.source?.cell)
          const tgtId = idMap.get(c.target?.cell)
          if (!srcId || !tgtId) continue
          graph.addEdge({
            source: { cell: srcId },
            target: { cell: tgtId },
            zIndex: 3,
            ...buildEdgeConfig(c.data || {}),
          })
        }
      })
    }
    setIsEmpty(graph.getCells().length === 0)
    setDirty(true)
    setTimeout(() => {
      graph.zoomToFit({ padding: 48, maxScale: 1.15 })
      graph.centerContent()
    }, 30)
  }, [])

  // Initialize AntV X6 v3 Graph once when modal mounts; dispose completely on unmount!
  useEffect(() => {
    const el = containerRef.current
    if (!el) return
    registerFeishuShapes()

    const graph: Graph = new Graph({
      container: el,
      autoResize: true,
      background: { color: 'transparent' },
      grid: {
        size: 16,
        visible: true,
        type: 'dot',
        args: { color: '#cbd5e1', thickness: 1 },
      },
      panning: { enabled: true, modifiers: ['space'] },
      mousewheel: {
        enabled: true,
        zoomAtMousePosition: true,
        modifiers: ['ctrl', 'meta'],
        minScale: 0.25,
        maxScale: 3,
      },
      embedding: {
        enabled: true,
        findParent({ node }) {
          const bbox = node.getBBox()
          return this.getNodes().filter((n) => {
            if (n.id === node.id) return false
            if (n.shape !== 'group-box' && n.shape !== 'swimlane') return false
            return n.getBBox().isIntersectWithRect(bbox)
          })
        },
      },
      connecting: {
        router: { name: 'manhattan', args: { padding: 18, step: 10 } },
        connector: { name: 'rounded', args: { radius: 8 } },
        anchor: 'center',
        connectionPoint: 'boundary',
        allowBlank: false,
        allowLoop: false,
        snap: { radius: 22 },
        createEdge() {
          return this.createEdge({ zIndex: 3, ...buildEdgeConfig({ lineType: 'manhattan', arrow: 'end' }) })
        },
        validateConnection({ targetMagnet }) {
          return !!targetMagnet
        },
      },
      highlighting: {
        magnetAdsorbed: {
          name: 'stroke',
          args: { attrs: { fill: '#3370ff', stroke: '#3370ff' } },
        },
      },
    })

    graph
      .use(new Snapline({ enabled: true, sharp: true }))
      .use(
        new Selection({
          enabled: true,
          multiple: true,
          rubberband: true,
          movable: true,
          showNodeSelectionBox: true,
          strict: false,
        }),
      )
      .use(new Transform({ resizing: { enabled: true, minWidth: 64, minHeight: 34 }, rotating: false }))
      .use(new Clipboard({ enabled: true }))
      .use(new Keyboard({ enabled: true, global: false }))
      .use(new History({ enabled: true }))
      .use(new Export())

    graphRef.current = graph

    const syncDirtyAndHistory = () => {
      setDirty(true)
      setIsEmpty(graph.getCells().length === 0)
      setCanUndo(graph.canUndo())
      setCanRedo(graph.canRedo())
    }

    graph.on('history:change', () => {
      setCanUndo(graph.canUndo())
      setCanRedo(graph.canRedo())
      setIsEmpty(graph.getCells().length === 0)
    })
    graph.on('cell:added', syncDirtyAndHistory)
    graph.on('cell:removed', syncDirtyAndHistory)
    graph.on('cell:change:position', syncDirtyAndHistory)
    graph.on('cell:change:size', ({ cell }) => {
      if (cell.isNode()) applyNodeAppearance(cell)
      syncDirtyAndHistory()
    })
    graph.on('cell:change:data', syncDirtyAndHistory)
    graph.on('edge:connected', syncDirtyAndHistory)

    graph.on('selection:changed', ({ selected }) => {
      setSelectedCells(selected)
    })

    // Hover ports + Feishu 4-way "+" quick-spawn buttons
    graph.on('node:mouseenter', ({ node }) => {
      setNodePortsVisible(graph.container, node.id, true)
      attachQuickSpawnTools(graph, node, (created) => {
        openEditForCell(created)
      })
    })
    graph.on('node:mouseleave', ({ node }) => {
      setNodePortsVisible(graph.container, node.id, false)
      node.removeTools()
    })
    graph.on('edge:mouseenter', ({ edge }) => {
      edge.addTools([
        { name: 'vertices' },
        { name: 'segments' },
        { name: 'button-remove', args: { distance: -30 } },
      ])
    })
    graph.on('edge:mouseleave', ({ edge }) => {
      edge.removeTools()
    })

    graph.on('node:dblclick', ({ node }) => openEditForCell(node))
    graph.on('edge:dblclick', ({ edge }) => openEditForCell(edge))
    graph.on('blank:dblclick', ({ x, y }) => {
      const node = createNodeOnGraph(graph, {
        kind: 'flow-process',
        x: Math.round(x - 78),
        y: Math.round(y - 26),
        label: '新节点',
      })
      graph.resetSelection(node)
      openEditForCell(node)
    })

    // Keyboard shortcuts
    graph.bindKey(['meta+z', 'ctrl+z'], () => {
      if (graph.canUndo()) graph.undo()
      return false
    })
    graph.bindKey(['meta+shift+z', 'ctrl+shift+z', 'ctrl+y'], () => {
      if (graph.canRedo()) graph.redo()
      return false
    })
    graph.bindKey(['meta+c', 'ctrl+c'], () => {
      const cells = graph.getSelectedCells()
      if (cells.length) graph.copy(cells)
      return false
    })
    graph.bindKey(['meta+v', 'ctrl+v'], () => {
      if (!graph.isClipboardEmpty()) {
        const cells = graph.paste({ offset: 28 })
        graph.cleanSelection()
        graph.select(cells)
      }
      return false
    })
    graph.bindKey(['meta+d', 'ctrl+d'], () => {
      const cells = graph.getSelectedCells()
      if (cells.length) {
        graph.copy(cells)
        const pasted = graph.paste({ offset: 28 })
        graph.cleanSelection()
        graph.select(pasted)
      }
      return false
    })
    graph.bindKey(['backspace', 'delete'], () => {
      const cells = graph.getSelectedCells()
      if (cells.length) graph.removeCells(cells)
      return false
    })
    graph.bindKey('f', () => {
      if (graph.getCells().length) {
        graph.zoomToFit({ padding: 48, maxScale: 1.15 })
        graph.centerContent()
      }
      return false
    })

    // Load initial data
    let cancelled = false
    if (diagramId) {
      setLoading(true)
      diagramApi
        .get(diagramId, noteId)
        .then((dto) => {
          if (cancelled) return
          setTitle(dto.title || '未命名图表')
          setUpdatedAt(dto.updated_at)
          const meta = deserializeScene(graph, dto.scene)
          setDirection(meta.direction)
          setIsEmpty(graph.getCells().length === 0)
          graph.cleanHistory()
          setDirty(false)
          setLoading(false)
          if (graph.getCells().length) {
            setTimeout(() => {
              graph.zoomToFit({ padding: 48, maxScale: 1.15 })
              graph.centerContent()
            }, 30)
          }
        })
        .catch((err) => {
          if (cancelled) return
          setLoading(false)
          notify?.('加载画板失败：' + err.message, true)
        })
    } else if (initialScene) {
      const meta = deserializeScene(graph, initialScene)
      setDirection(meta.direction)
      setIsEmpty(graph.getCells().length === 0)
      graph.cleanHistory()
      setDirty(true)
      setTimeout(() => {
        graph.zoomToFit({ padding: 48, maxScale: 1.15 })
        graph.centerContent()
      }, 30)
    }

    return () => {
      cancelled = true
      graphRef.current = null
      graph.dispose()
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [diagramId])

  // Clipboard image paste into canvas -> compress WebP & add image-node
  const insertCompressedImageFile = useCallback(
    async (file: Blob) => {
      const graph = graphRef.current
      if (!graph) return
      let existingBytes = 0
      for (const n of graph.getNodes()) {
        const d = (n.getData() || {}) as DiagramNodeData
        if (d.imageUrl) existingBytes += estimateDataUrlBytes(d.imageUrl)
      }
      try {
        const res = await compressDiagramImage(file, existingBytes)
        const area = graph.getGraphArea()
        const dispW = Math.min(320, Math.max(140, res.width))
        const dispH = Math.round((dispW / Math.max(1, res.width)) * res.height) + 26
        const node = createNodeOnGraph(graph, {
          kind: 'image-node',
          x: Math.round(area.x + area.width / 2 - dispW / 2),
          y: Math.round(area.y + area.height / 2 - dispH / 2),
          width: dispW,
          height: Math.min(280, Math.max(100, dispH)),
          label: '贴图',
          imageUrl: res.dataUrl,
        })
        graph.resetSelection(node)
        notify?.(`已压缩为 WebP（${Math.round(res.bytes / 1024)} KB）并插入画板`)
      } catch (err: any) {
        notify?.(err.message || '图片处理失败', true)
      }
    },
    [notify],
  )

  useEffect(() => {
    const onPaste = (e: ClipboardEvent) => {
      if (editingCell || aiOpen) return
      const items = e.clipboardData?.items
      if (!items) return
      for (const it of items) {
        if (it.type.startsWith('image/')) {
          const f = it.getAsFile()
          if (f) {
            e.preventDefault()
            void insertCompressedImageFile(f)
            return
          }
        }
      }
    }
    window.addEventListener('paste', onPaste)
    return () => window.removeEventListener('paste', onPaste)
  }, [editingCell, aiOpen, insertCompressedImageFile])

  const addShapeAtCenter = (kind: DiagramNodeKind, icon?: string, label?: string) => {
    const graph = graphRef.current
    if (!graph) return
    const area = graph.getGraphArea()
    const jitter = Math.round((Math.random() - 0.5) * 40)
    const node = createNodeOnGraph(graph, {
      kind,
      icon,
      label,
      x: Math.round(area.x + area.width / 2 - 80 + jitter),
      y: Math.round(area.y + area.height / 2 - 30 + jitter),
    })
    graph.resetSelection(node)
  }

  const handleSave = async (closeAfter = false) => {
    const graph = graphRef.current
    if (!graph || saving) return
    setSaving(true)
    try {
      const scene = serializeScene(graph, direction)
      const { svg, width, height } = await exportCleanSvg(graph)
      const payload = {
        note_id: noteId,
        title: title.trim() || '未命名图表',
        kind: 'x6' as const,
        scene,
        preview_svg: svg,
        width,
        height,
        expected_updated_at: updatedAt,
      }
      const saved = activeId ? await diagramApi.update(activeId, payload) : await diagramApi.create(payload)
      setActiveId(saved.id)
      setUpdatedAt(saved.updated_at)
      setDirty(false)
      onSaved(saved)
      if (closeAfter) onClose()
    } catch (err: any) {
      notify?.('保存画板失败：' + (err?.message || err), true)
    } finally {
      setSaving(false)
    }
  }

  const handleAutoLayout = (dir: 'LR' | 'TB') => {
    const graph = graphRef.current
    if (!graph) return
    setDirection(dir)
    applyDagreLayout(graph, dir)
    graph.zoomToFit({ padding: 48, maxScale: 1.15 })
    graph.centerContent()
  }

  const handleExport = async (fmt: 'svg' | 'png') => {
    const graph = graphRef.current
    if (!graph) return
    try {
      const { svg, width, height } = await exportCleanSvg(graph)
      const base = (title.trim() || 'diagram').replace(/[/\\:*?"<>|]/g, '_')
      if (fmt === 'svg') {
        downloadSvgString(svg, `${base}.svg`)
      } else {
        const png = await svgToPngDataUrl(svg, width, height, canvasDark)
        downloadDataUrl(png, `${base}.png`)
      }
    } catch (err: any) {
      notify?.('导出失败：' + err.message, true)
    }
  }

  // Selected style helpers
  const selectedNodes = selectedCells.filter((c): c is Node => c.isNode())
  const selectedEdges = selectedCells.filter((c): c is Edge => c.isEdge())

  const updateSelectedNodes = (patch: Partial<DiagramNodeData>) => {
    const graph = graphRef.current
    if (!graph || !selectedNodes.length) return
    graph.batchUpdate('style-node', () => {
      for (const n of selectedNodes) {
        const next = { ...(n.getData() || {}), ...patch }
        n.setData(next)
        applyNodeAppearance(n)
      }
    })
  }

  const updateSelectedEdges = (patch: Partial<DiagramEdgeData>) => {
    const graph = graphRef.current
    if (!graph || !selectedEdges.length) return
    graph.batchUpdate('style-edge', () => {
      for (const e of selectedEdges) {
        const next = { ...(e.getData() || {}), ...patch }
        e.setData(next)
        applyEdgeAppearance(e)
      }
    })
  }

  const alignSelected = (mode: 'left' | 'centerX' | 'top' | 'centerY') => {
    const graph = graphRef.current
    if (!graph || selectedNodes.length < 2) return
    const boxes = selectedNodes.map((n) => ({ n, b: n.getBBox() }))
    graph.batchUpdate('align', () => {
      if (mode === 'left') {
        const minX = Math.min(...boxes.map((x) => x.b.x))
        for (const { n, b } of boxes) n.position(Math.round(minX), Math.round(b.y))
      } else if (mode === 'centerX') {
        const cx = boxes.reduce((s, x) => s + x.b.x + x.b.width / 2, 0) / boxes.length
        for (const { n, b } of boxes) n.position(Math.round(cx - b.width / 2), Math.round(b.y))
      } else if (mode === 'top') {
        const minY = Math.min(...boxes.map((x) => x.b.y))
        for (const { n, b } of boxes) n.position(Math.round(b.x), Math.round(minY))
      } else if (mode === 'centerY') {
        const cy = boxes.reduce((s, x) => s + x.b.y + x.b.height / 2, 0) / boxes.length
        for (const { n, b } of boxes) n.position(Math.round(b.x), Math.round(cy - b.height / 2))
      }
    })
  }

  const commitEditingCell = () => {
    const graph = graphRef.current
    if (!graph || !editingCell) return
    const cell = graph.getCellById(editingCell.id)
    if (cell) {
      if (editingCell.isEdge && cell.isEdge()) {
        cell.setData({ ...(cell.getData() || {}), label: editingCell.label.trim() })
        applyEdgeAppearance(cell)
      } else if (cell.isNode()) {
        const cur = (cell.getData() || {}) as DiagramNodeData
        const next: DiagramNodeData = {
          ...cur,
          label: editingCell.label,
          subtitle: editingCell.subtitle,
          icon: editingCell.icon || cur.icon,
          fields: editingCell.kind === 'er-table' ? editingCell.fields.filter((f) => f.name.trim()) : cur.fields,
        }
        cell.setData(next)
        applyNodeAppearance(cell)
      }
    }
    setEditingCell(null)
  }

  return createPortal(
    <div className={`fixed inset-0 z-[1150] flex flex-col ${canvasDark ? 'bg-[#14161c] text-zinc-100' : 'bg-[#f8fafc] text-zinc-900'}`}>
      {/* Top Feishu-style clean header bar */}
      <header
        className={`flex h-12 shrink-0 items-center justify-between gap-2 border-b px-3 ${
          canvasDark ? 'border-white/10 bg-[#1a1d26]' : 'border-zinc-200 bg-white'
        }`}
      >
        <div className="flex min-w-0 items-center gap-2">
          <button
            type="button"
            title={sidebarOpen ? '收起图形栏' : '展开图形栏'}
            onClick={() => setSidebarOpen((v) => !v)}
            className={`flex h-8 w-8 items-center justify-center rounded-md ${canvasDark ? 'hover:bg-white/10' : 'hover:bg-zinc-100'}`}
          >
            <PanelLeft className="h-4 w-4" />
          </button>
          <input
            type="text"
            value={title}
            onChange={(e) => {
              setTitle(e.target.value)
              setDirty(true)
            }}
            placeholder="输入图表标题..."
            className={`h-8 w-52 rounded-md border border-transparent px-2 text-sm font-medium outline-none focus:border-blue-500 ${
              canvasDark ? 'bg-transparent text-zinc-100 focus:bg-white/5' : 'bg-transparent text-zinc-900 focus:bg-zinc-50'
            }`}
          />
          <span className={`hidden text-[11px] sm:inline ${canvasDark ? 'text-zinc-400' : 'text-zinc-500'}`}>
            {saving ? '保存中…' : dirty ? '有未保存修改' : '已保存'}
          </span>
        </div>

        {/* Center quick tools */}
        <div className="flex items-center gap-1">
          <button
            type="button"
            disabled={!canUndo}
            title="撤销 (Ctrl+Z)"
            onClick={() => graphRef.current?.undo()}
            className="flex h-8 w-8 items-center justify-center rounded-md disabled:opacity-35 hover:bg-black/5 dark:hover:bg-white/10"
          >
            <Undo2 className="h-4 w-4" />
          </button>
          <button
            type="button"
            disabled={!canRedo}
            title="重做 (Ctrl+Shift+Z)"
            onClick={() => graphRef.current?.redo()}
            className="flex h-8 w-8 items-center justify-center rounded-md disabled:opacity-35 hover:bg-black/5 dark:hover:bg-white/10"
          >
            <Redo2 className="h-4 w-4" />
          </button>

          <div className={`mx-1 h-4 w-px ${canvasDark ? 'bg-white/15' : 'bg-zinc-200'}`} />

          <button
            type="button"
            title="一键横向自动排版"
            onClick={() => handleAutoLayout('LR')}
            className={`flex h-8 items-center gap-1 rounded-md px-2 text-xs font-medium ${canvasDark ? 'hover:bg-white/10' : 'hover:bg-zinc-100'}`}
          >
            <LayoutGrid className="h-3.5 w-3.5" />
            横向排版
          </button>
          <button
            type="button"
            title="一键纵向自动排版"
            onClick={() => handleAutoLayout('TB')}
            className={`hidden h-8 items-center gap-1 rounded-md px-2 text-xs font-medium md:flex ${canvasDark ? 'hover:bg-white/10' : 'hover:bg-zinc-100'}`}
          >
            纵向排版
          </button>

          {/* Templates dropdown */}
          <div className="relative">
            <button
              type="button"
              onClick={() => setTplMenuOpen((v) => !v)}
              className={`flex h-8 items-center gap-1 rounded-md px-2 text-xs font-medium ${canvasDark ? 'hover:bg-white/10' : 'hover:bg-zinc-100'}`}
            >
              模板
              <ChevronDown className="h-3.5 w-3.5 opacity-70" />
            </button>
            {tplMenuOpen && (
              <div
                className={`absolute left-0 top-9 z-30 w-64 rounded-lg border p-1.5 shadow-xl ${
                  canvasDark ? 'border-white/15 bg-[#1e222d]' : 'border-zinc-200 bg-white'
                }`}
              >
                {DIAGRAM_TEMPLATES.map((t) => (
                  <button
                    key={t.id}
                    type="button"
                    onClick={() => {
                      setTplMenuOpen(false)
                      applyIRToGraph(t.ir, true)
                    }}
                    className={`flex w-full flex-col rounded-md px-2.5 py-2 text-left ${canvasDark ? 'hover:bg-white/10' : 'hover:bg-zinc-100'}`}
                  >
                    <span className="text-xs font-medium">{t.title}</span>
                    <span className="text-[11px] opacity-65">{t.hint}</span>
                  </button>
                ))}
              </div>
            )}
          </div>

          <button
            type="button"
            onClick={() => setAiOpen(true)}
            className="flex h-8 items-center gap-1 rounded-md bg-blue-600/10 px-2.5 text-xs font-medium text-blue-600 hover:bg-blue-600/20 dark:text-blue-400"
          >
            <Sparkles className="h-3.5 w-3.5" />
            AI 生成
          </button>
        </div>

        {/* Right actions */}
        <div className="flex items-center gap-1.5">
          <button
            type="button"
            title="居中适配全图 (F)"
            onClick={() => {
              const g = graphRef.current
              if (g && g.getCells().length) {
                g.zoomToFit({ padding: 48, maxScale: 1.15 })
                g.centerContent()
              }
            }}
            className={`flex h-8 w-8 items-center justify-center rounded-md ${canvasDark ? 'hover:bg-white/10' : 'hover:bg-zinc-100'}`}
          >
            <Maximize2 className="h-3.5 w-3.5" />
          </button>
          <button
            type="button"
            title={canvasDark ? '切换浅色画布' : '切换暗色画布'}
            onClick={() => setCanvasDark((v) => !v)}
            className={`flex h-8 w-8 items-center justify-center rounded-md ${canvasDark ? 'hover:bg-white/10' : 'hover:bg-zinc-100'}`}
          >
            {canvasDark ? <Sun className="h-3.5 w-3.5" /> : <Moon className="h-3.5 w-3.5" />}
          </button>
          <button
            type="button"
            title="导出矢量 SVG"
            onClick={() => void handleExport('svg')}
            className={`hidden h-8 items-center gap-1 rounded-md px-2 text-xs sm:flex ${canvasDark ? 'hover:bg-white/10' : 'hover:bg-zinc-100'}`}
          >
            <Download className="h-3.5 w-3.5" />
            SVG
          </button>
          <button
            type="button"
            title="导出高清 PNG"
            onClick={() => void handleExport('png')}
            className={`hidden h-8 items-center gap-1 rounded-md px-2 text-xs sm:flex ${canvasDark ? 'hover:bg-white/10' : 'hover:bg-zinc-100'}`}
          >
            PNG
          </button>
          <button
            type="button"
            disabled={saving}
            onClick={() => void handleSave(true)}
            className="flex h-8 items-center gap-1 rounded-md bg-blue-600 px-3 text-xs font-medium text-white shadow-xs hover:bg-blue-700 disabled:opacity-50"
          >
            {saving ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Check className="h-3.5 w-3.5" />}
            完成
          </button>
          <button
            type="button"
            title="放弃未保存改动并关闭"
            onClick={onClose}
            className={`flex h-8 w-8 items-center justify-center rounded-md ${canvasDark ? 'hover:bg-white/10' : 'hover:bg-zinc-100'}`}
          >
            <X className="h-4 w-4" />
          </button>
        </div>
      </header>

      <div className="relative flex min-h-0 flex-1">
        {/* Left collapsible Feishu shape palette */}
        {sidebarOpen && (
          <aside
            className={`flex w-56 shrink-0 flex-col border-r ${
              canvasDark ? 'border-white/10 bg-[#1a1d26]' : 'border-zinc-200 bg-white'
            }`}
          >
            <div className={`grid grid-cols-4 border-b p-1 text-[11px] font-medium ${canvasDark ? 'border-white/10' : 'border-zinc-100'}`}>
              {(
                [
                  ['flow', '流程'],
                  ['arch', '架构'],
                  ['container', '分组'],
                  ['er', 'ER'],
                ] as const
              ).map(([k, lbl]) => (
                <button
                  key={k}
                  type="button"
                  onClick={() => setSideTab(k)}
                  className={`rounded py-1.5 transition-colors ${
                    sideTab === k
                      ? 'bg-blue-600/12 text-blue-600 dark:text-blue-400'
                      : 'opacity-70 hover:opacity-100'
                  }`}
                >
                  {lbl}
                </button>
              ))}
            </div>

            <div className="flex-1 space-y-2 overflow-y-auto p-2.5">
              {sideTab === 'flow' && (
                <>
                  <div className="text-[11px] opacity-60">点击添加到画布，悬停节点四周「+」可快速续接</div>
                  <div className="grid grid-cols-1 gap-1.5">
                    {FLOW_PALETTE_ITEMS.map((item) => (
                      <button
                        key={item.kind}
                        type="button"
                        onClick={() => addShapeAtCenter(item.kind)}
                        className={`flex items-center justify-between rounded-lg border px-2.5 py-2 text-left transition-colors ${
                          canvasDark
                            ? 'border-white/10 bg-white/5 hover:border-blue-500/50 hover:bg-blue-500/10'
                            : 'border-zinc-200 bg-zinc-50/70 hover:border-blue-400 hover:bg-blue-50/70'
                        }`}
                      >
                        <span className="text-xs font-medium">{item.label}</span>
                        <span className="text-[10px] opacity-60">{item.hint}</span>
                      </button>
                    ))}
                  </div>
                </>
              )}

              {sideTab === 'arch' && (
                <div className="grid grid-cols-2 gap-1.5">
                  {ARCH_ICONS.map((ic) => (
                    <button
                      key={ic.id}
                      type="button"
                      onClick={() => addShapeAtCenter('arch-node', ic.id, ic.label)}
                      className={`flex flex-col items-center gap-1.5 rounded-lg border p-2 text-center transition-colors ${
                        canvasDark
                          ? 'border-white/10 bg-white/5 hover:border-blue-500/50 hover:bg-blue-500/10'
                          : 'border-zinc-200 bg-zinc-50/70 hover:border-blue-400 hover:bg-blue-50/70'
                      }`}
                    >
                      <svg viewBox="0 0 24 24" className="h-5 w-5 text-blue-500" fill="none" stroke="currentColor" strokeWidth={1.8} strokeLinecap="round" strokeLinejoin="round">
                        {ic.paths.map((d, idx) => (
                          <path key={idx} d={d} />
                        ))}
                      </svg>
                      <span className="line-clamp-1 text-[11px] font-medium">{ic.label}</span>
                    </button>
                  ))}
                </div>
              )}

              {sideTab === 'container' && (
                <div className="space-y-2">
                  <div className="text-[11px] opacity-60">拖入节点至容器内自动成组，移动容器整体联动</div>
                  <button
                    type="button"
                    onClick={() => addShapeAtCenter('group-box', undefined, 'VPC / 业务域分组')}
                    className={`flex w-full flex-col rounded-lg border border-dashed p-3 text-left ${
                      canvasDark ? 'border-blue-400/50 bg-blue-500/10 hover:bg-blue-500/15' : 'border-blue-400 bg-blue-50/60 hover:bg-blue-50'
                    }`}
                  >
                    <span className="text-xs font-medium">架构虚线分组框</span>
                    <span className="mt-0.5 text-[11px] opacity-65">适合微服务集群、VPC、分层域</span>
                  </button>
                  <button
                    type="button"
                    onClick={() => addShapeAtCenter('swimlane', undefined, '职能泳道')}
                    className={`flex w-full flex-col rounded-lg border p-3 text-left ${
                      canvasDark ? 'border-white/15 bg-white/5 hover:bg-white/10' : 'border-zinc-300 bg-zinc-50 hover:bg-zinc-100'
                    }`}
                  >
                    <span className="text-xs font-medium">跨部门 / 系统泳道</span>
                    <span className="mt-0.5 text-[11px] opacity-65">带顶部标题栏，支持多列并排</span>
                  </button>
                </div>
              )}

              {sideTab === 'er' && (
                <div className="space-y-2">
                  <div className="text-[11px] opacity-60">双击 ER 表卡片可增删主键 PK / 外键 FK 字段</div>
                  <button
                    type="button"
                    onClick={() => addShapeAtCenter('er-table', undefined, 'entity_table')}
                    className={`flex w-full flex-col rounded-lg border p-3 text-left ${
                      canvasDark ? 'border-white/15 bg-white/5 hover:bg-white/10' : 'border-zinc-200 bg-zinc-50 hover:bg-blue-50/60'
                    }`}
                  >
                    <span className="text-xs font-medium">ER 数据库实体表</span>
                    <span className="mt-0.5 text-[11px] opacity-65">支持主键/外键标识与关系连线</span>
                  </button>
                  <button
                    type="button"
                    onClick={() => fileInputRef.current?.click()}
                    className={`flex w-full items-center gap-2 rounded-lg border p-3 text-left ${
                      canvasDark ? 'border-white/15 bg-white/5 hover:bg-white/10' : 'border-zinc-200 bg-zinc-50 hover:bg-blue-50/60'
                    }`}
                  >
                    <ImagePlus className="h-4 w-4 text-blue-500" />
                    <div>
                      <div className="text-xs font-medium">插入图片节点</div>
                      <div className="text-[10px] opacity-65">自动压缩 WebP ≤ 300KB，也支持 Ctrl+V</div>
                    </div>
                  </button>
                  <input
                    ref={fileInputRef}
                    type="file"
                    accept="image/*"
                    className="hidden"
                    onChange={(e) => {
                      const f = e.target.files?.[0]
                      e.target.value = ''
                      if (f) void insertCompressedImageFile(f)
                    }}
                  />
                </div>
              )}
            </div>

            <div className={`border-t px-3 py-2 text-[10px] leading-relaxed opacity-60 ${canvasDark ? 'border-white/10' : 'border-zinc-100'}`}>
              双击空白新建 · 双击节点改字 · 空格+拖拽平移 · Ctrl+滚轮缩放
            </div>
          </aside>
        )}

        {/* Canvas workspace */}
        <div className="relative flex-1 overflow-hidden">
          <div
            ref={containerRef}
            className="h-full w-full"
            style={{ filter: canvasDark ? 'invert(0.92) hue-rotate(180deg)' : undefined }}
          />

          {loading && (
            <div className="absolute inset-0 z-20 flex items-center justify-center bg-black/20 backdrop-blur-[1px]">
              <div className="flex items-center gap-2 rounded-lg bg-white px-4 py-2.5 text-sm text-zinc-800 shadow-lg dark:bg-zinc-900 dark:text-zinc-100">
                <Loader2 className="h-4 w-4 animate-spin text-blue-500" />
                正在加载画板…
              </div>
            </div>
          )}

          {/* Contextual floating style toolbar (Feishu-style minimal bubble) */}
          {selectedCells.length > 0 && !loading && (
            <div
              className={`absolute left-1/2 top-3 z-20 flex -translate-x-1/2 items-center gap-1.5 rounded-xl border px-2.5 py-1.5 shadow-lg ${
                canvasDark ? 'border-white/15 bg-[#1e222d]/95 text-zinc-100' : 'border-zinc-200 bg-white/95 text-zinc-800'
              }`}
            >
              {selectedNodes.length > 0 && (
                <>
                  <div className="flex items-center gap-1">
                    {PALETTE_LIST.map((p) => (
                      <button
                        key={p.key}
                        type="button"
                        title={p.label}
                        onClick={() => updateSelectedNodes({ palette: p.key as PaletteKey })}
                        className="h-5 w-5 rounded-full border transition-transform hover:scale-110"
                        style={{ backgroundColor: p.fill, borderColor: p.stroke }}
                      />
                    ))}
                  </div>
                  <div className="mx-1 h-4 w-px bg-current opacity-15" />
                  <button
                    type="button"
                    onClick={() => {
                      const cur = (selectedNodes[0].getData() as DiagramNodeData)?.dashed
                      updateSelectedNodes({ dashed: !cur })
                    }}
                    className="rounded px-2 py-1 text-[11px] hover:bg-black/5 dark:hover:bg-white/10"
                  >
                    虚/实框
                  </button>
                  {selectedNodes.length === 1 && (
                    <button
                      type="button"
                      onClick={() => openEditForCell(selectedNodes[0])}
                      className="rounded px-2 py-1 text-[11px] hover:bg-black/5 dark:hover:bg-white/10"
                    >
                      编辑内容
                    </button>
                  )}
                  {selectedNodes.length >= 2 && (
                    <>
                      <div className="mx-1 h-4 w-px bg-current opacity-15" />
                      <button type="button" title="左对齐" onClick={() => alignSelected('left')} className="rounded p-1 hover:bg-black/5 dark:hover:bg-white/10">
                        <AlignLeft className="h-3.5 w-3.5" />
                      </button>
                      <button type="button" title="水平居中" onClick={() => alignSelected('centerX')} className="rounded p-1 hover:bg-black/5 dark:hover:bg-white/10">
                        <AlignCenterHorizontal className="h-3.5 w-3.5" />
                      </button>
                      <button type="button" title="顶对齐" onClick={() => alignSelected('top')} className="rounded p-1 hover:bg-black/5 dark:hover:bg-white/10">
                        <AlignStartVertical className="h-3.5 w-3.5" />
                      </button>
                      <button type="button" title="垂直居中" onClick={() => alignSelected('centerY')} className="rounded p-1 hover:bg-black/5 dark:hover:bg-white/10">
                        <AlignCenterVertical className="h-3.5 w-3.5" />
                      </button>
                    </>
                  )}
                </>
              )}

              {selectedEdges.length > 0 && (
                <>
                  <button
                    type="button"
                    onClick={() => updateSelectedEdges({ lineType: 'manhattan' })}
                    className="rounded px-2 py-1 text-[11px] hover:bg-black/5 dark:hover:bg-white/10"
                  >
                    正交折线
                  </button>
                  <button
                    type="button"
                    onClick={() => updateSelectedEdges({ lineType: 'smooth' })}
                    className="rounded px-2 py-1 text-[11px] hover:bg-black/5 dark:hover:bg-white/10"
                  >
                    平滑曲线
                  </button>
                  <button
                    type="button"
                    onClick={() => updateSelectedEdges({ lineType: 'straight' })}
                    className="rounded px-2 py-1 text-[11px] hover:bg-black/5 dark:hover:bg-white/10"
                  >
                    直线
                  </button>
                  <button
                    type="button"
                    onClick={() => {
                      const cur = (selectedEdges[0].getData() as DiagramEdgeData)?.dashed
                      updateSelectedEdges({ dashed: !cur })
                    }}
                    className="rounded px-2 py-1 text-[11px] hover:bg-black/5 dark:hover:bg-white/10"
                  >
                    虚/实线
                  </button>
                  <button
                    type="button"
                    title="切换箭头"
                    onClick={() => {
                      const cur = (selectedEdges[0].getData() as DiagramEdgeData)?.arrow || 'end'
                      const next = cur === 'end' ? 'both' : cur === 'both' ? 'none' : 'end'
                      updateSelectedEdges({ arrow: next })
                    }}
                    className="flex items-center gap-1 rounded px-2 py-1 text-[11px] hover:bg-black/5 dark:hover:bg-white/10"
                  >
                    <ArrowRight className="h-3 w-3" />
                    箭头
                  </button>
                  {selectedEdges.length === 1 && (
                    <button
                      type="button"
                      onClick={() => openEditForCell(selectedEdges[0])}
                      className="rounded px-2 py-1 text-[11px] hover:bg-black/5 dark:hover:bg-white/10"
                    >
                      连线文字
                    </button>
                  )}
                </>
              )}

              <div className="mx-1 h-4 w-px bg-current opacity-15" />
              <button
                type="button"
                title="删除所选 (Delete)"
                onClick={() => graphRef.current?.removeCells(selectedCells)}
                className="rounded p-1 text-rose-500 hover:bg-rose-500/10"
              >
                <Trash2 className="h-3.5 w-3.5" />
              </button>
            </div>
          )}

          {/* Empty canvas quick-start bar */}
          {isEmpty && !loading && (
            <div className="pointer-events-none absolute inset-0 z-10 flex items-center justify-center p-4">
              <div
                className={`pointer-events-auto max-w-xl rounded-2xl border p-5 shadow-xl ${
                  canvasDark ? 'border-white/10 bg-[#1a1d26]/95' : 'border-zinc-200 bg-white/95'
                }`}
              >
                <div className="text-sm font-semibold">从模板或 AI 快速起步，或直接从左侧拖入图形</div>
                <div className="mt-1 text-xs opacity-65">悬停任意节点四周的蓝色「+」即可一键生成并连接下一节点</div>
                <div className="mt-4 grid grid-cols-2 gap-2 sm:grid-cols-3">
                  {DIAGRAM_TEMPLATES.map((t) => (
                    <button
                      key={t.id}
                      type="button"
                      onClick={() => applyIRToGraph(t.ir, true)}
                      className={`flex flex-col rounded-xl border p-3 text-left transition-colors ${
                        canvasDark
                          ? 'border-white/10 bg-white/5 hover:border-blue-500/60 hover:bg-blue-500/10'
                          : 'border-zinc-200 bg-zinc-50 hover:border-blue-400 hover:bg-blue-50/70'
                      }`}
                    >
                      <span className="text-xs font-medium">{t.title}</span>
                      <span className="mt-1 line-clamp-2 text-[11px] opacity-65">{t.hint}</span>
                    </button>
                  ))}
                  <button
                    type="button"
                    onClick={() => setAiOpen(true)}
                    className="flex flex-col rounded-xl border border-blue-500/40 bg-blue-600/10 p-3 text-left text-blue-600 transition-colors hover:bg-blue-600/15 dark:text-blue-400"
                  >
                    <span className="flex items-center gap-1 text-xs font-semibold">
                      <Sparkles className="h-3.5 w-3.5" />
                      AI 一句话生图
                    </span>
                    <span className="mt-1 text-[11px] opacity-80">描述业务或架构，自动排版生成可编辑画板</span>
                  </button>
                </div>
              </div>
            </div>
          )}

          {/* Collapse handle when sidebar is hidden */}
          {!sidebarOpen && (
            <button
              type="button"
              onClick={() => setSidebarOpen(true)}
              className={`absolute left-3 top-3 z-10 flex h-8 items-center gap-1 rounded-lg border px-2 text-xs shadow-sm ${
                canvasDark ? 'border-white/15 bg-[#1e222d]' : 'border-zinc-200 bg-white'
              }`}
            >
              <ChevronRight className="h-3.5 w-3.5" />
              图形库
            </button>
          )}
        </div>
      </div>

      {/* Node / Edge / ER Fields edit dialog */}
      {editingCell && (
        <div
          className="fixed inset-0 z-[1180] flex items-center justify-center bg-black/45 p-4"
          onClick={(e) => {
            if (e.target === e.currentTarget) setEditingCell(null)
          }}
        >
          <div
            className={`w-full max-w-md rounded-xl border p-4 shadow-2xl ${
              canvasDark ? 'border-white/15 bg-[#1e222d] text-zinc-100' : 'border-zinc-200 bg-white text-zinc-900'
            }`}
          >
            <div className="mb-3 flex items-center justify-between">
              <div className="text-sm font-semibold">
                {editingCell.isEdge ? '编辑连线标签' : editingCell.kind === 'er-table' ? '编辑 ER 实体表' : '编辑节点内容'}
              </div>
              <button type="button" onClick={() => setEditingCell(null)} className="rounded p-1 opacity-70 hover:opacity-100">
                <X className="h-4 w-4" />
              </button>
            </div>

            <div className="space-y-3">
              <div>
                <label className="mb-1 block text-xs opacity-70">{editingCell.kind === 'er-table' ? '表名' : '主标题 / 文字'}</label>
                <input
                  autoFocus
                  type="text"
                  value={editingCell.label}
                  onChange={(e) => setEditingCell({ ...editingCell, label: e.target.value })}
                  onKeyDown={(e) => {
                    if (e.key === 'Enter' && editingCell.kind !== 'er-table') commitEditingCell()
                  }}
                  className={`h-9 w-full rounded-lg border px-2.5 text-sm outline-none focus:border-blue-500 ${
                    canvasDark ? 'border-white/15 bg-white/5' : 'border-zinc-300 bg-white'
                  }`}
                />
              </div>

              {!editingCell.isEdge && editingCell.kind === 'arch-node' && (
                <>
                  <div>
                    <label className="mb-1 block text-xs opacity-70">副标题（技术栈 / 说明）</label>
                    <input
                      type="text"
                      value={editingCell.subtitle}
                      onChange={(e) => setEditingCell({ ...editingCell, subtitle: e.target.value })}
                      onKeyDown={(e) => {
                        if (e.key === 'Enter') commitEditingCell()
                      }}
                      placeholder="例如：Nginx · 限流鉴权"
                      className={`h-9 w-full rounded-lg border px-2.5 text-sm outline-none focus:border-blue-500 ${
                        canvasDark ? 'border-white/15 bg-white/5' : 'border-zinc-300 bg-white'
                      }`}
                    />
                  </div>
                  <div>
                    <label className="mb-1 block text-xs opacity-70">架构图标</label>
                    <div className="grid max-h-32 grid-cols-4 gap-1.5 overflow-y-auto">
                      {ARCH_ICONS.map((ic) => (
                        <button
                          key={ic.id}
                          type="button"
                          onClick={() => setEditingCell({ ...editingCell, icon: ic.id })}
                          className={`flex items-center gap-1 rounded-md border px-2 py-1 text-[11px] ${
                            editingCell.icon === ic.id
                              ? 'border-blue-500 bg-blue-500/15 text-blue-500'
                              : canvasDark
                                ? 'border-white/10 hover:bg-white/5'
                                : 'border-zinc-200 hover:bg-zinc-50'
                          }`}
                        >
                          <span className="truncate">{ic.label}</span>
                        </button>
                      ))}
                    </div>
                  </div>
                </>
              )}

              {!editingCell.isEdge && editingCell.kind === 'er-table' && (
                <div>
                  <div className="mb-1 flex items-center justify-between">
                    <label className="text-xs opacity-70">字段列表</label>
                    <button
                      type="button"
                      onClick={() =>
                        setEditingCell({
                          ...editingCell,
                          fields: [...editingCell.fields, { name: 'column_name', type: 'varchar' }],
                        })
                      }
                      className="text-xs text-blue-500 hover:underline"
                    >
                      + 添加字段
                    </button>
                  </div>
                  <div className="max-h-48 space-y-1.5 overflow-y-auto">
                    {editingCell.fields.map((f, idx) => (
                      <div key={idx} className="flex items-center gap-1.5">
                        <input
                          type="text"
                          value={f.name}
                          placeholder="字段名"
                          onChange={(e) => {
                            const next = editingCell.fields.slice()
                            next[idx] = { ...next[idx], name: e.target.value }
                            setEditingCell({ ...editingCell, fields: next })
                          }}
                          className={`h-8 flex-1 rounded border px-2 text-xs ${canvasDark ? 'border-white/15 bg-white/5' : 'border-zinc-300'}`}
                        />
                        <input
                          type="text"
                          value={f.type || ''}
                          placeholder="类型"
                          onChange={(e) => {
                            const next = editingCell.fields.slice()
                            next[idx] = { ...next[idx], type: e.target.value }
                            setEditingCell({ ...editingCell, fields: next })
                          }}
                          className={`h-8 w-24 rounded border px-2 text-xs ${canvasDark ? 'border-white/15 bg-white/5' : 'border-zinc-300'}`}
                        />
                        <button
                          type="button"
                          onClick={() => {
                            const next = editingCell.fields.slice()
                            next[idx] = { ...next[idx], pk: !next[idx].pk, fk: false }
                            setEditingCell({ ...editingCell, fields: next })
                          }}
                          className={`h-8 rounded border px-1.5 text-[10px] font-semibold ${f.pk ? 'border-amber-500 bg-amber-500/15 text-amber-500' : 'border-current/15 opacity-50'}`}
                        >
                          PK
                        </button>
                        <button
                          type="button"
                          onClick={() => {
                            const next = editingCell.fields.slice()
                            next[idx] = { ...next[idx], fk: !next[idx].fk, pk: false }
                            setEditingCell({ ...editingCell, fields: next })
                          }}
                          className={`h-8 rounded border px-1.5 text-[10px] font-semibold ${f.fk ? 'border-blue-500 bg-blue-500/15 text-blue-500' : 'border-current/15 opacity-50'}`}
                        >
                          FK
                        </button>
                        <button
                          type="button"
                          onClick={() => {
                            const next = editingCell.fields.filter((_, i) => i !== idx)
                            setEditingCell({ ...editingCell, fields: next })
                          }}
                          className="p-1 text-rose-500 hover:bg-rose-500/10 rounded"
                        >
                          <Trash2 className="h-3.5 w-3.5" />
                        </button>
                      </div>
                    ))}
                  </div>
                </div>
              )}
            </div>

            <div className="mt-4 flex justify-end gap-2">
              <button
                type="button"
                onClick={() => setEditingCell(null)}
                className={`h-8 rounded-lg px-3 text-xs ${canvasDark ? 'hover:bg-white/10' : 'hover:bg-zinc-100'}`}
              >
                取消
              </button>
              <button
                type="button"
                onClick={commitEditingCell}
                className="h-8 rounded-lg bg-blue-600 px-3.5 text-xs font-medium text-white hover:bg-blue-700"
              >
                确定
              </button>
            </div>
          </div>
        </div>
      )}

      {/* AI Generator modal directly usable inside canvas */}
      {aiOpen && (
        <AiDiagramDialog
          noteId={noteId}
          defaultTarget="x6"
          lockTarget="x6"
          darkMode={canvasDark}
          onClose={() => setAiOpen(false)}
          onInsertX6={(ir) => {
            setAiOpen(false)
            applyIRToGraph(ir, isEmpty)
          }}
        />
      )}
    </div>,
    document.body,
  )
}
