import { Graph, Node, type Cell } from '@antv/x6'
import DOMPurify from 'dompurify'
import { getArchIcon } from './archIcons'
import { CANVAS_FONT_FAMILY, EDGE_LABEL_FILL, EDGE_STROKE_DEFAULT, getPalette } from './palette'
import type { DiagramEdgeData, DiagramNodeData, DiagramNodeKind, DiagramScene, ErField, PaletteKey } from './types'

let shapesRegistered = false

const PORT_ATTRS = {
  circle: {
    r: 4.5,
    magnet: true,
    stroke: '#3370ff',
    strokeWidth: 1.5,
    fill: '#ffffff',
    style: { visibility: 'hidden' },
  },
}

export const FOUR_WAY_PORTS = {
  groups: {
    top: { position: 'top', attrs: PORT_ATTRS },
    right: { position: 'right', attrs: PORT_ATTRS },
    bottom: { position: 'bottom', attrs: PORT_ATTRS },
    left: { position: 'left', attrs: PORT_ATTRS },
  },
  items: [
    { id: 'port-top', group: 'top' },
    { id: 'port-right', group: 'right' },
    { id: 'port-bottom', group: 'bottom' },
    { id: 'port-left', group: 'left' },
  ],
}

export function setGraphPortsVisible(container: HTMLElement | null, visible: boolean) {
  if (!container) return
  const ports = container.querySelectorAll<SVGElement>('.x6-port-body')
  for (const p of ports) {
    p.style.visibility = visible ? 'visible' : 'hidden'
  }
}

export function setNodePortsVisible(container: HTMLElement | null, nodeId: string, visible: boolean) {
  if (!container) return
  const cellEl = container.querySelector<SVGElement>(`.x6-cell[data-cell-id="${CSS.escape(nodeId)}"]`)
  if (!cellEl) return
  const ports = cellEl.querySelectorAll<SVGElement>('.x6-port-body')
  for (const p of ports) {
    p.style.visibility = visible ? 'visible' : 'hidden'
  }
}

/** Wraps CJK + Latin text nicely for pure SVG `<text>` without relying on foreignObject. */
export function wrapSvgLabel(text: string, maxWidthPx: number, fontSize = 13, maxLines = 4): string {
  const clean = (text || '').replace(/\r/g, '').trim()
  if (!clean) return ''
  const unit = Math.max(8, fontSize)
  const lines: string[] = []
  for (const rawLine of clean.split('\n')) {
    let cur = ''
    let w = 0
    for (const ch of rawLine) {
      const cw = ch.charCodeAt(0) > 255 ? unit : unit * 0.58
      if (w + cw > maxWidthPx && cur.length > 0) {
        lines.push(cur)
        cur = ch
        w = cw
        if (lines.length >= maxLines) break
      } else {
        cur += ch
        w += cw
      }
    }
    if (lines.length < maxLines && cur) lines.push(cur)
    if (lines.length >= maxLines) break
  }
  return lines.join('\n')
}

export function defaultNodeSize(kind: DiagramNodeKind, data?: Partial<DiagramNodeData>): { width: number; height: number } {
  switch (kind) {
    case 'flow-start':
      return { width: 136, height: 44 }
    case 'flow-process':
      return { width: 156, height: 52 }
    case 'flow-decision':
      return { width: 140, height: 80 }
    case 'flow-io':
      return { width: 160, height: 52 }
    case 'flow-doc':
      return { width: 152, height: 60 }
    case 'flow-note':
      return { width: 176, height: 74 }
    case 'arch-node':
      return { width: 184, height: 62 }
    case 'group-box':
      return { width: 340, height: 220 }
    case 'swimlane':
      return { width: 280, height: 420 }
    case 'er-table': {
      const rows = Math.max(1, data?.fields?.length || 3)
      return { width: 220, height: 38 + rows * 26 + 8 }
    }
    case 'image-node':
      return { width: 220, height: 150 }
  }
}

export function registerFeishuShapes() {
  if (shapesRegistered) return
  shapesRegistered = true

  Graph.registerNode(
    'flow-start',
    {
      inherit: 'rect',
      width: 136,
      height: 44,
      ports: FOUR_WAY_PORTS,
      attrs: {
        body: { rx: 22, ry: 22, strokeWidth: 1.5, fill: '#ecfdf3', stroke: '#16a34a' },
        label: { fontSize: 13, fontWeight: 500, fontFamily: CANVAS_FONT_FAMILY, fill: '#14532d' },
      },
    },
    true,
  )

  Graph.registerNode(
    'flow-process',
    {
      inherit: 'rect',
      width: 156,
      height: 52,
      ports: FOUR_WAY_PORTS,
      attrs: {
        body: { rx: 8, ry: 8, strokeWidth: 1.5, fill: '#eff5ff', stroke: '#3370ff' },
        label: { fontSize: 13, fontWeight: 500, fontFamily: CANVAS_FONT_FAMILY, fill: '#143066' },
      },
    },
    true,
  )

  Graph.registerNode(
    'flow-decision',
    {
      inherit: 'polygon',
      width: 140,
      height: 80,
      ports: FOUR_WAY_PORTS,
      attrs: {
        body: { refPoints: '0,10 10,0 20,10 10,20', strokeWidth: 1.5, fill: '#fffbeb', stroke: '#d97706' },
        label: { fontSize: 13, fontWeight: 500, fontFamily: CANVAS_FONT_FAMILY, fill: '#78350f' },
      },
    },
    true,
  )

  Graph.registerNode(
    'flow-io',
    {
      inherit: 'polygon',
      width: 160,
      height: 52,
      ports: FOUR_WAY_PORTS,
      attrs: {
        body: { refPoints: '12,0 100,0 88,100 0,100', strokeWidth: 1.5, fill: '#ecfeff', stroke: '#0891b2' },
        label: { fontSize: 13, fontWeight: 500, fontFamily: CANVAS_FONT_FAMILY, fill: '#164e63' },
      },
    },
    true,
  )

  Graph.registerNode(
    'flow-doc',
    {
      inherit: 'rect',
      width: 152,
      height: 60,
      ports: FOUR_WAY_PORTS,
      markup: [
        { tagName: 'rect', selector: 'body' },
        { tagName: 'line', selector: 'accent' },
        { tagName: 'text', selector: 'label' },
      ],
      attrs: {
        body: { refWidth: '100%', refHeight: '100%', rx: 6, ry: 6, strokeWidth: 1.5, fill: '#f5f3ff', stroke: '#7c3aed' },
        accent: { refX: 0, refY: 0, refX2: 0, refY2: '100%', stroke: '#7c3aed', strokeWidth: 4 },
        label: { refX: '52%', refY: '50%', textAnchor: 'middle', textVerticalAnchor: 'middle', fontSize: 13, fontWeight: 500, fontFamily: CANVAS_FONT_FAMILY, fill: '#4c1d95' },
      },
    },
    true,
  )

  Graph.registerNode(
    'flow-note',
    {
      inherit: 'rect',
      width: 176,
      height: 74,
      ports: FOUR_WAY_PORTS,
      attrs: {
        body: { rx: 6, ry: 6, strokeWidth: 1.2, strokeDasharray: '4 3', fill: '#fffbeb', stroke: '#d97706' },
        label: { fontSize: 12.5, fontFamily: CANVAS_FONT_FAMILY, fill: '#78350f' },
      },
    },
    true,
  )

  Graph.registerNode(
    'arch-node',
    {
      inherit: 'rect',
      width: 184,
      height: 62,
      ports: FOUR_WAY_PORTS,
      markup: [
        { tagName: 'rect', selector: 'body' },
        { tagName: 'rect', selector: 'iconBg' },
        { tagName: 'path', selector: 'iconPath' },
        { tagName: 'text', selector: 'title' },
        { tagName: 'text', selector: 'subtitle' },
      ],
      attrs: {
        body: { refWidth: '100%', refHeight: '100%', rx: 10, ry: 10, strokeWidth: 1.5, fill: '#ffffff', stroke: '#3370ff' },
        iconBg: { x: 10, y: 13, width: 36, height: 36, rx: 8, ry: 8, fill: '#eff5ff' },
        iconPath: {
          d: getArchIcon('service').paths.join(' '),
          transform: 'translate(16, 19) scale(1)',
          fill: 'none',
          stroke: '#3370ff',
          strokeWidth: 1.8,
          strokeLinecap: 'round',
          strokeLinejoin: 'round',
        },
        title: {
          x: 56,
          y: 26,
          fontSize: 13.5,
          fontWeight: 600,
          fontFamily: CANVAS_FONT_FAMILY,
          fill: '#143066',
          textAnchor: 'start',
          textVerticalAnchor: 'middle',
        },
        subtitle: {
          x: 56,
          y: 44,
          fontSize: 11,
          fontFamily: CANVAS_FONT_FAMILY,
          fill: '#64748b',
          textAnchor: 'start',
          textVerticalAnchor: 'middle',
        },
      },
    },
    true,
  )

  Graph.registerNode(
    'group-box',
    {
      inherit: 'rect',
      width: 340,
      height: 220,
      zIndex: 0,
      ports: FOUR_WAY_PORTS,
      markup: [
        { tagName: 'rect', selector: 'body' },
        { tagName: 'rect', selector: 'headerPill' },
        { tagName: 'text', selector: 'label' },
      ],
      attrs: {
        body: {
          refWidth: '100%',
          refHeight: '100%',
          rx: 12,
          ry: 12,
          fill: 'rgba(239, 245, 255, 0.55)',
          stroke: '#3370ff',
          strokeWidth: 1.5,
          strokeDasharray: '6 4',
        },
        headerPill: { x: 12, y: 10, width: 112, height: 24, rx: 6, ry: 6, fill: '#dbe8ff' },
        label: {
          x: 22,
          y: 22,
          fontSize: 12,
          fontWeight: 600,
          fontFamily: CANVAS_FONT_FAMILY,
          fill: '#143066',
          textAnchor: 'start',
          textVerticalAnchor: 'middle',
        },
      },
    },
    true,
  )

  Graph.registerNode(
    'swimlane',
    {
      inherit: 'rect',
      width: 280,
      height: 420,
      zIndex: 0,
      markup: [
        { tagName: 'rect', selector: 'body' },
        { tagName: 'rect', selector: 'header' },
        { tagName: 'text', selector: 'label' },
      ],
      attrs: {
        body: {
          refWidth: '100%',
          refHeight: '100%',
          rx: 10,
          ry: 10,
          fill: 'rgba(248, 250, 252, 0.72)',
          stroke: '#cbd5e1',
          strokeWidth: 1.5,
        },
        header: { refWidth: '100%', height: 36, rx: 10, ry: 10, fill: '#dbe8ff' },
        label: {
          refX: '50%',
          y: 18,
          fontSize: 13,
          fontWeight: 600,
          fontFamily: CANVAS_FONT_FAMILY,
          fill: '#143066',
          textAnchor: 'middle',
          textVerticalAnchor: 'middle',
        },
      },
    },
    true,
  )

  Graph.registerNode(
    'er-table',
    {
      inherit: 'rect',
      width: 220,
      height: 124,
      ports: FOUR_WAY_PORTS,
      markup: [
        { tagName: 'rect', selector: 'body' },
        { tagName: 'rect', selector: 'header' },
        { tagName: 'text', selector: 'title' },
        { tagName: 'text', selector: 'fieldsText' },
      ],
      attrs: {
        body: { refWidth: '100%', refHeight: '100%', rx: 8, ry: 8, fill: '#ffffff', stroke: '#3370ff', strokeWidth: 1.5 },
        header: { refWidth: '100%', height: 34, rx: 8, ry: 8, fill: '#dbe8ff' },
        title: {
          x: 12,
          y: 17,
          fontSize: 13,
          fontWeight: 600,
          fontFamily: CANVAS_FONT_FAMILY,
          fill: '#143066',
          textAnchor: 'start',
          textVerticalAnchor: 'middle',
        },
        fieldsText: {
          x: 12,
          y: 52,
          fontSize: 11.5,
          fontFamily: 'ui-monospace, SFMono-Regular, Menlo, monospace',
          fill: '#334155',
          textAnchor: 'start',
          textVerticalAnchor: 'top',
          lineHeight: 22,
        },
      },
    },
    true,
  )

  Graph.registerNode(
    'image-node',
    {
      inherit: 'rect',
      width: 220,
      height: 150,
      ports: FOUR_WAY_PORTS,
      markup: [
        { tagName: 'rect', selector: 'body' },
        { tagName: 'image', selector: 'img' },
        { tagName: 'text', selector: 'label' },
      ],
      attrs: {
        body: { refWidth: '100%', refHeight: '100%', rx: 8, ry: 8, fill: '#ffffff', stroke: '#cbd5e1', strokeWidth: 1.2 },
        img: { x: 8, y: 8, refWidth: -16, refHeight: -34, preserveAspectRatio: 'xMidYMid meet' },
        label: {
          refX: '50%',
          refY: '100%',
          refY2: -13,
          fontSize: 11.5,
          fontFamily: CANVAS_FONT_FAMILY,
          fill: '#475569',
          textAnchor: 'middle',
          textVerticalAnchor: 'middle',
        },
      },
    },
    true,
  )
}

function formatErFields(fields: ErField[] = []): string {
  if (!fields.length) return 'PK  id : bigint\n    name : varchar'
  return fields
    .map((f) => {
      const badge = f.pk ? 'PK ' : f.fk ? 'FK ' : '   '
      const typ = f.type ? ` : ${f.type}` : ''
      return `${badge} ${f.name}${typ}`
    })
    .join('\n')
}

/** Applies palette, icon, wrapped text, and size adjustments from `node.getData()` to its SVG attrs. */
export function applyNodeAppearance(node: Node) {
  const data = (node.getData() || {}) as DiagramNodeData
  const kind = (data.kind || node.shape || 'flow-process') as DiagramNodeKind
  const pal = getPalette(data.palette)
  const size = node.getSize()
  const fs = data.fontSize || 13
  const dash = data.dashed ? '6 4' : ''

  switch (kind) {
    case 'flow-start':
    case 'flow-process':
    case 'flow-decision':
    case 'flow-io':
    case 'flow-note': {
      const pad = kind === 'flow-decision' ? 0.56 : 0.82
      node.setAttrs({
        body: {
          fill: pal.fill,
          stroke: pal.stroke,
          strokeDasharray: kind === 'flow-note' ? '4 3' : dash,
        },
        label: {
          text: wrapSvgLabel(data.label || '', size.width * pad, fs),
          fill: pal.text,
          fontSize: fs,
        },
      })
      break
    }
    case 'flow-doc': {
      node.setAttrs({
        body: { fill: pal.fill, stroke: pal.stroke, strokeDasharray: dash },
        accent: { stroke: pal.stroke },
        label: { text: wrapSvgLabel(data.label || '', size.width * 0.78, fs), fill: pal.text, fontSize: fs },
      })
      break
    }
    case 'arch-node': {
      const icon = getArchIcon(data.icon)
      const hasSub = !!(data.subtitle && data.subtitle.trim())
      node.setAttrs({
        body: { fill: '#ffffff', stroke: pal.stroke, strokeDasharray: dash },
        iconBg: { fill: pal.fill, y: Math.max(8, Math.round((size.height - 36) / 2)) },
        iconPath: {
          d: icon.paths.join(' '),
          stroke: pal.stroke,
          transform: `translate(16, ${Math.max(14, Math.round((size.height - 24) / 2))}) scale(1)`,
        },
        title: {
          text: wrapSvgLabel(data.label || icon.label, size.width - 68, fs, 1),
          fill: pal.text,
          fontSize: fs,
          y: hasSub ? Math.round(size.height * 0.38) : Math.round(size.height * 0.5),
        },
        subtitle: {
          text: hasSub ? wrapSvgLabel(data.subtitle || '', size.width - 68, 11, 1) : '',
          fill: pal.subtext,
          y: Math.round(size.height * 0.7),
        },
      })
      break
    }
    case 'group-box': {
      const label = data.label || '分组区域'
      const pillW = Math.min(size.width - 24, Math.max(76, label.length * 13 + 24))
      node.setAttrs({
        body: {
          fill: pal.groupFill,
          stroke: pal.stroke,
          strokeDasharray: data.dashed === false ? '' : '6 4',
        },
        headerPill: { fill: pal.headerFill, width: pillW },
        label: { text: label, fill: pal.text },
      })
      break
    }
    case 'swimlane': {
      node.setAttrs({
        body: { fill: pal.groupFill, stroke: pal.stroke, strokeDasharray: dash },
        header: { fill: pal.headerFill },
        label: { text: data.label || '泳道', fill: pal.text },
      })
      break
    }
    case 'er-table': {
      const fields = data.fields && data.fields.length ? data.fields : [{ name: 'id', type: 'bigint', pk: true }, { name: 'name', type: 'varchar' }]
      const needH = Math.max(88, 42 + fields.length * 22 + 12)
      if (Math.abs(size.height - needH) > 6) {
        node.resize(size.width, needH)
      }
      node.setAttrs({
        body: { fill: '#ffffff', stroke: pal.stroke },
        header: { fill: pal.headerFill },
        title: { text: data.label || 'entity_table', fill: pal.text },
        fieldsText: { text: formatErFields(fields), fill: '#334155' },
      })
      break
    }
    case 'image-node': {
      node.setAttrs({
        body: { stroke: pal.stroke },
        img: { 'xlink:href': data.imageUrl || '', href: data.imageUrl || '' },
        label: { text: data.label || '' },
      })
      break
    }
  }
}

export function buildEdgeConfig(data: DiagramEdgeData = {}) {
  const stroke = data.color || EDGE_STROKE_DEFAULT
  const lineType = data.lineType || 'manhattan'
  const router =
    lineType === 'manhattan'
      ? { name: 'manhattan', args: { padding: 18, step: 10 } }
      : { name: 'normal' }
  const connector =
    lineType === 'smooth'
      ? { name: 'smooth' }
      : lineType === 'manhattan'
        ? { name: 'rounded', args: { radius: 8 } }
        : { name: 'normal' }
  const arrow = data.arrow || 'end'
  const targetMarker = arrow === 'none' ? null : { name: 'block', width: 10, height: 7, fill: stroke }
  const sourceMarker = arrow === 'both' ? { name: 'block', width: 10, height: 7, fill: stroke } : null
  const labels = data.label
    ? [
        {
          attrs: {
            text: { text: data.label, fill: EDGE_LABEL_FILL, fontSize: 11.5, fontFamily: CANVAS_FONT_FAMILY },
            rect: { fill: '#ffffff', stroke: '#e2e8f0', strokeWidth: 1, rx: 4, ry: 4, refWidth: 10, refHeight: 6, refX: -5, refY: -3 },
          },
          position: 0.5,
        },
      ]
    : []
  return {
    router,
    connector,
    attrs: {
      line: {
        stroke,
        strokeWidth: 1.6,
        strokeDasharray: data.dashed ? '5 4' : undefined,
        targetMarker,
        sourceMarker,
      },
    },
    labels,
    data: { ...data, lineType, arrow, color: stroke },
  }
}

export function applyEdgeAppearance(edge: Cell) {
  if (!edge.isEdge()) return
  const data = (edge.getData() || {}) as DiagramEdgeData
  const cfg = buildEdgeConfig(data)
  edge.setRouter(cfg.router)
  edge.setConnector(cfg.connector)
  edge.setAttrs(cfg.attrs)
  edge.setLabels(cfg.labels)
}

export function createNodeOnGraph(
  graph: Graph,
  opts: {
    id?: string
    kind: DiagramNodeKind
    x: number
    y: number
    width?: number
    height?: number
    label?: string
    subtitle?: string
    icon?: string
    palette?: PaletteKey
    dashed?: boolean
    fields?: ErField[]
    imageUrl?: string
    parent?: string
  },
): Node {
  const def = defaultNodeSize(opts.kind, { fields: opts.fields })
  const data: DiagramNodeData = {
    kind: opts.kind,
    label: opts.label ?? defaultLabelForKind(opts.kind, opts.icon),
    subtitle: opts.subtitle,
    icon: opts.icon,
    palette: opts.palette ?? defaultPaletteForKind(opts.kind, opts.icon),
    dashed: opts.dashed,
    fields: opts.fields,
    imageUrl: opts.imageUrl,
  }
  const node = graph.addNode({
    id: opts.id,
    shape: opts.kind,
    x: opts.x,
    y: opts.y,
    width: opts.width ?? def.width,
    height: opts.height ?? def.height,
    zIndex: opts.kind === 'group-box' || opts.kind === 'swimlane' ? 0 : 2,
    data,
  })
  applyNodeAppearance(node)
  if (opts.parent) {
    const parentCell = graph.getCellById(opts.parent)
    if (parentCell && parentCell.isNode()) {
      parentCell.addChild(node)
    }
  }
  return node
}

export function defaultLabelForKind(kind: DiagramNodeKind, icon?: string): string {
  switch (kind) {
    case 'flow-start':
      return '开始'
    case 'flow-process':
      return '处理步骤'
    case 'flow-decision':
      return '条件判断'
    case 'flow-io':
      return '输入 / 输出'
    case 'flow-doc':
      return '文档 / 产物'
    case 'flow-note':
      return '补充说明'
    case 'arch-node':
      return getArchIcon(icon).label
    case 'group-box':
      return '业务域 / VPC 分组'
    case 'swimlane':
      return '职能泳道'
    case 'er-table':
      return 'users'
    case 'image-node':
      return '图片节点'
  }
}

export function defaultPaletteForKind(kind: DiagramNodeKind, icon?: string): PaletteKey {
  if (kind === 'arch-node') return getArchIcon(icon).defaultPalette
  switch (kind) {
    case 'flow-start':
      return 'green'
    case 'flow-decision':
    case 'flow-note':
      return 'amber'
    case 'flow-io':
      return 'teal'
    case 'flow-doc':
      return 'purple'
    case 'group-box':
      return 'blue'
    case 'swimlane':
      return 'slate'
    case 'er-table':
      return 'blue'
    default:
      return 'blue'
  }
}

/** Serializes the X6 graph to a compact, deterministic scene JSON suitable for SQLite + sync. */
export function serializeScene(graph: Graph, direction: 'LR' | 'TB' = 'LR'): DiagramScene {
  const cells: Record<string, any>[] = []
  // Export containers first, then nodes, then edges for stable deterministic order.
  const nodes = graph.getNodes().slice().sort((a, b) => {
    const za = a.getZIndex() ?? 1
    const zb = b.getZIndex() ?? 1
    if (za !== zb) return za - zb
    return a.id.localeCompare(b.id)
  })
  for (const n of nodes) {
    const pos = n.getPosition()
    const sz = n.getSize()
    const parent = n.getParentId() || undefined
    cells.push({
      id: n.id,
      shape: n.shape,
      x: Math.round(pos.x),
      y: Math.round(pos.y),
      width: Math.round(sz.width),
      height: Math.round(sz.height),
      zIndex: n.getZIndex() ?? (n.shape === 'group-box' || n.shape === 'swimlane' ? 0 : 2),
      ...(parent ? { parent } : {}),
      data: n.getData() || {},
    })
  }
  const edges = graph.getEdges().slice().sort((a, b) => a.id.localeCompare(b.id))
  for (const e of edges) {
    const src = e.getSource()
    const tgt = e.getTarget()
    const vertices = e.getVertices()
    cells.push({
      id: e.id,
      shape: 'edge',
      source: src,
      target: tgt,
      ...(vertices.length ? { vertices } : {}),
      data: e.getData() || {},
    })
  }
  return { schemaVersion: 1, theme: 'feishu', direction, cells }
}

/** Loads a serialized DiagramScene onto an X6 graph cleanly. */
export function deserializeScene(graph: Graph, raw: DiagramScene | string | undefined): { direction: 'LR' | 'TB' } {
  registerFeishuShapes()
  let scene: DiagramScene | null = null
  if (typeof raw === 'string') {
    try {
      scene = JSON.parse(raw) as DiagramScene
    } catch {
      scene = null
    }
  } else if (raw && typeof raw === 'object') {
    scene = raw
  }
  graph.clearCells()
  if (!scene || !Array.isArray(scene.cells)) {
    return { direction: 'LR' }
  }
  const parentLinks: { child: Node; parentId: string }[] = []
  for (const c of scene.cells) {
    if (c.shape === 'edge') continue
    const kind = (c.data?.kind || c.shape || 'flow-process') as DiagramNodeKind
    const node = createNodeOnGraph(graph, {
      id: c.id,
      kind,
      x: Number(c.x) || 0,
      y: Number(c.y) || 0,
      width: Number(c.width) || undefined,
      height: Number(c.height) || undefined,
      label: c.data?.label,
      subtitle: c.data?.subtitle,
      icon: c.data?.icon,
      palette: c.data?.palette,
      dashed: c.data?.dashed,
      fields: c.data?.fields,
      imageUrl: c.data?.imageUrl,
    })
    if (typeof c.zIndex === 'number') node.setZIndex(c.zIndex)
    if (c.parent) parentLinks.push({ child: node, parentId: String(c.parent) })
  }
  for (const link of parentLinks) {
    const p = graph.getCellById(link.parentId)
    if (p && p.isNode()) p.addChild(link.child)
  }
  for (const c of scene.cells) {
    if (c.shape !== 'edge') continue
    const cfg = buildEdgeConfig(c.data || {})
    graph.addEdge({
      id: c.id,
      source: c.source,
      target: c.target,
      vertices: Array.isArray(c.vertices) ? c.vertices : undefined,
      zIndex: 3,
      ...cfg,
    })
  }
  return { direction: scene.direction === 'TB' ? 'TB' : 'LR' }
}

/** Exports the current X6 graph as a clean, XSS-sanitized standalone SVG string and bounding dimensions. */
export async function exportCleanSvg(graph: Graph): Promise<{ svg: string; width: number; height: number }> {
  const cells = graph.getCells()
  if (!cells.length) {
    return {
      svg: '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 320 120" width="320" height="120"><text x="160" y="64" text-anchor="middle" fill="#94a3b8" font-size="13">空白画板，点击编辑开始绘图</text></svg>',
      width: 320,
      height: 120,
    }
  }
  const bbox = graph.getContentBBox({ useCellGeometry: true })
  const pad = 24
  const width = Math.max(120, Math.ceil(bbox.width + pad * 2))
  const height = Math.max(80, Math.ceil(bbox.height + pad * 2))

  // Temporarily hide interactive tools/ports/selection before snapshotting.
  const container = graph.container
  setGraphPortsVisible(container, false)
  graph.cleanSelection?.()
  for (const c of cells) c.removeTools()

  const rawSvg = await graph.toSVGAsync({
    preserveDimensions: { width, height },
    copyStyles: false,
    beforeSerialize(svgEl) {
      svgEl.setAttribute('viewBox', `${Math.floor(bbox.x - pad)} ${Math.floor(bbox.y - pad)} ${width} ${height}`)
      svgEl.setAttribute('width', String(width))
      svgEl.setAttribute('height', String(height))
      svgEl.style.maxWidth = '100%'
      svgEl.style.height = 'auto'
      // Remove any leftover hidden port circles so exported SVG stays crisp and tiny.
      svgEl.querySelectorAll('.x6-port').forEach((el) => el.remove())
      svgEl.querySelectorAll('.x6-cell-tool').forEach((el) => el.remove())
      return svgEl
    },
  })

  const clean = DOMPurify.sanitize(rawSvg, {
    USE_PROFILES: { svg: true, svgFilters: true },
    FORBID_TAGS: ['script', 'foreignObject', 'iframe', 'object', 'embed'],
  })
  return { svg: clean, width, height }
}

/** Renders an SVG string to a crisp 2x PNG data URL in-browser for one-click download. */
export async function svgToPngDataUrl(svg: string, width = 800, height = 500, darkBg = false): Promise<string> {
  const blob = new Blob([svg], { type: 'image/svg+xml;charset=utf-8' })
  const url = URL.createObjectURL(blob)
  try {
    const img = await new Promise<HTMLImageElement>((resolve, reject) => {
      const el = new Image()
      el.onload = () => resolve(el)
      el.onerror = () => reject(new Error('SVG 转 PNG 失败'))
      el.src = url
    })
    const scale = 2
    const w = Math.max(120, img.naturalWidth || width)
    const h = Math.max(80, img.naturalHeight || height)
    const canvas = document.createElement('canvas')
    canvas.width = w * scale
    canvas.height = h * scale
    const ctx = canvas.getContext('2d')
    if (!ctx) throw new Error('Canvas 不可用')
    ctx.fillStyle = darkBg ? '#16181d' : '#ffffff'
    ctx.fillRect(0, 0, canvas.width, canvas.height)
    ctx.scale(scale, scale)
    if (darkBg) {
      ctx.filter = 'invert(0.92) hue-rotate(180deg)'
    }
    ctx.drawImage(img, 0, 0, w, h)
    return canvas.toDataURL('image/png')
  } finally {
    URL.revokeObjectURL(url)
  }
}

export function downloadDataUrl(dataUrl: string, filename: string) {
  const a = document.createElement('a')
  a.href = dataUrl
  a.download = filename
  document.body.appendChild(a)
  a.click()
  a.remove()
}

export function downloadSvgString(svg: string, filename: string) {
  const blob = new Blob([svg], { type: 'image/svg+xml;charset=utf-8' })
  const url = URL.createObjectURL(blob)
  downloadDataUrl(url, filename)
  setTimeout(() => URL.revokeObjectURL(url), 1000)
}
