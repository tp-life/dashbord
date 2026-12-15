import dagre from '@dagrejs/dagre'
import { defaultNodeSize, defaultPaletteForKind } from './shapes'
import type { DiagramIR, DiagramIRGroup, DiagramIRNode, DiagramNodeKind, DiagramScene, ErField, PaletteKey } from './types'

/** Converts a structured DiagramIR (from templates, AI, or Mermaid parser) into a laid-out X6 DiagramScene. */
export function buildSceneFromIR(ir: DiagramIR): DiagramScene {
  const direction: 'LR' | 'TB' = ir.direction === 'TB' ? 'TB' : 'LR'
  const groups = ir.groups || []
  const nodes = ir.nodes || []
  const edges = ir.edges || []

  const g = new dagre.graphlib.Graph({ compound: true })
  g.setGraph({ rankdir: direction, nodesep: 48, ranksep: 72, marginx: 40, marginy: 40 })
  g.setDefaultEdgeLabel(() => ({}))

  const groupMap = new Map<string, DiagramIRGroup>()
  for (const grp of groups) {
    groupMap.set(grp.id, grp)
    g.setNode(grp.id, { label: grp.label })
  }

  const nodeSizeMap = new Map<string, { width: number; height: number; kind: DiagramNodeKind }>()
  for (const n of nodes) {
    const kind: DiagramNodeKind = n.kind || (n.icon ? 'arch-node' : n.fields?.length ? 'er-table' : 'flow-process')
    const sz = defaultNodeSize(kind, { fields: n.fields })
    nodeSizeMap.set(n.id, { ...sz, kind })
    g.setNode(n.id, { width: sz.width, height: sz.height })
    if (n.groupId && groupMap.has(n.groupId)) {
      g.setParent(n.id, n.groupId)
    }
  }

  for (const e of edges) {
    if (nodeSizeMap.has(e.source) && nodeSizeMap.has(e.target) && e.source !== e.target) {
      g.setEdge(e.source, e.target)
    }
  }

  dagre.layout(g)

  const leafCoords = new Map<string, { x: number; y: number; width: number; height: number }>()
  for (const n of nodes) {
    const info = nodeSizeMap.get(n.id)!
    const pos = g.node(n.id)
    const x = pos ? Math.round(pos.x - info.width / 2) : 60
    const y = pos ? Math.round(pos.y - info.height / 2) : 60
    leafCoords.set(n.id, { x, y, width: info.width, height: info.height })
  }

  const cells: Record<string, any>[] = []

  // Group / swimlane containers first (zIndex 0)
  for (const grp of groups) {
    const kids = nodes.filter((n) => n.groupId === grp.id)
    let minX = Infinity
    let minY = Infinity
    let maxX = -Infinity
    let maxY = -Infinity
    for (const k of kids) {
      const b = leafCoords.get(k.id)
      if (!b) continue
      minX = Math.min(minX, b.x)
      minY = Math.min(minY, b.y)
      maxX = Math.max(maxX, b.x + b.width)
      maxY = Math.max(maxY, b.y + b.height)
    }
    const kind = grp.kind || 'group-box'
    const padX = 24
    const topPad = kind === 'swimlane' ? 54 : 46
    const botPad = 24
    const x = Number.isFinite(minX) ? Math.round(minX - padX) : 40
    const y = Number.isFinite(minY) ? Math.round(minY - topPad) : 40
    const width = Number.isFinite(maxX) ? Math.max(200, Math.round(maxX - minX + padX * 2)) : 280
    const height = Number.isFinite(maxY) ? Math.max(140, Math.round(maxY - minY + topPad + botPad)) : 200
    cells.push({
      id: grp.id,
      shape: kind,
      x,
      y,
      width,
      height,
      zIndex: 0,
      data: {
        kind,
        label: grp.label,
        palette: grp.palette || (kind === 'swimlane' ? 'slate' : 'blue'),
        dashed: grp.dashed ?? kind === 'group-box',
      },
    })
  }

  // Leaf nodes (zIndex 2)
  for (const n of nodes) {
    const info = nodeSizeMap.get(n.id)!
    const box = leafCoords.get(n.id)!
    cells.push({
      id: n.id,
      shape: info.kind,
      x: box.x,
      y: box.y,
      width: box.width,
      height: box.height,
      zIndex: 2,
      ...(n.groupId && groupMap.has(n.groupId) ? { parent: n.groupId } : {}),
      data: {
        kind: info.kind,
        label: n.label,
        subtitle: n.subtitle,
        icon: n.icon,
        palette: n.palette || defaultPaletteForKind(info.kind, n.icon),
        fields: n.fields,
      },
    })
  }

  // Edges (zIndex 3)
  edges.forEach((e, idx) => {
    if (!nodeSizeMap.has(e.source) || !nodeSizeMap.has(e.target)) return
    cells.push({
      id: `e_${idx + 1}`,
      shape: 'edge',
      source: { cell: e.source },
      target: { cell: e.target },
      data: {
        label: e.label || '',
        dashed: !!e.dashed,
        lineType: 'manhattan',
        arrow: 'end',
      },
    })
  })

  return { schemaVersion: 1, theme: 'feishu', direction, cells }
}

function unquote(s: string): string {
  const t = s.trim()
  if ((t.startsWith('"') && t.endsWith('"')) || (t.startsWith("'") && t.endsWith("'"))) {
    return t.slice(1, -1).replace(/\\"/g, '"')
  }
  return t
}

function parseMermaidNodeToken(raw: string): { id: string; label?: string; kind?: DiagramNodeKind; icon?: string; palette?: PaletteKey } | null {
  const tok = raw.trim()
  if (!tok) return null
  const m = /^([A-Za-z0-9_.-]+)(.*)$/.exec(tok)
  if (!m) return null
  const id = m[1]
  const rest = m[2].trim()
  if (!rest) return { id }

  if (rest.startsWith('[(') && rest.endsWith(')]')) {
    return { id, label: unquote(rest.slice(2, -2)), kind: 'arch-node', icon: 'db', palette: 'green' }
  }
  if ((rest.startsWith('((') && rest.endsWith('))')) || (rest.startsWith('([') && rest.endsWith('])'))) {
    return { id, label: unquote(rest.slice(2, -2)), kind: 'flow-start', palette: 'green' }
  }
  if (rest.startsWith('{') && rest.endsWith('}')) {
    const inner = rest.startsWith('{{') && rest.endsWith('}}') ? rest.slice(2, -2) : rest.slice(1, -1)
    return { id, label: unquote(inner), kind: 'flow-decision', palette: 'amber' }
  }
  if (rest.startsWith('[/') && rest.endsWith('/]')) {
    return { id, label: unquote(rest.slice(2, -2)), kind: 'flow-io', palette: 'teal' }
  }
  if (rest.startsWith('(') && rest.endsWith(')')) {
    return { id, label: unquote(rest.slice(1, -1)), kind: 'flow-start', palette: 'blue' }
  }
  if (rest.startsWith('[') && rest.endsWith(']')) {
    return { id, label: unquote(rest.slice(1, -1)), kind: 'flow-process', palette: 'blue' }
  }
  return { id, label: unquote(rest) }
}

/**
 * Parses common Mermaid flowchart/graph (with subgraphs) and erDiagram blocks into a structured
 * DiagramIR so users can convert Mermaid into an editable X6 diagram with one click.
 */
export function parseMermaidToIR(code: string): { ok: true; ir: DiagramIR } | { ok: false; reason: string } {
  const lines = code
    .replace(/\r/g, '')
    .split('\n')
    .map((l) => l.trim())
    .filter((l) => l && !l.startsWith('%%'))

  if (!lines.length) return { ok: false, reason: 'Mermaid 内容为空' }
  const first = lines[0]

  // 1. Flowchart / Graph
  const flowHead = /^(?:flowchart|graph)\s+(LR|RL|TB|TD|BT)\b/i.exec(first)
  if (flowHead) {
    const dirRaw = flowHead[1].toUpperCase()
    const direction: 'LR' | 'TB' = dirRaw === 'LR' || dirRaw === 'RL' ? 'LR' : 'TB'
    const groups: DiagramIRGroup[] = []
    const nodeMap = new Map<string, DiagramIRNode>()
    const edges: DiagramIR['edges'] = []
    const groupStack: string[] = []
    const palettes: PaletteKey[] = ['blue', 'teal', 'purple', 'green', 'amber']

    const ensureNode = (tok: ReturnType<typeof parseMermaidNodeToken>) => {
      if (!tok) return ''
      const curGroup = groupStack[groupStack.length - 1]
      const existing = nodeMap.get(tok.id)
      if (!existing) {
        nodeMap.set(tok.id, {
          id: tok.id,
          label: tok.label || tok.id,
          kind: tok.kind || 'flow-process',
          icon: tok.icon,
          palette: tok.palette,
          groupId: curGroup,
        })
      } else {
        if (tok.label && existing.label === existing.id) existing.label = tok.label
        if (tok.kind) existing.kind = tok.kind
        if (tok.icon) existing.icon = tok.icon
        if (tok.palette) existing.palette = tok.palette
        if (curGroup && !existing.groupId) existing.groupId = curGroup
      }
      return tok.id
    }

    const edgeRe = /^(.+?)\s*(-->|-.->|==>|---|--)\s*(?:\|([^|]+)\|)?\s*(.+)$/
    const edgeMidLabelRe = /^(.+?)\s*--\s+([^->]+?)\s+(-->|-.->|==>)\s*(.+)$/

    for (let i = 1; i < lines.length; i++) {
      const line = lines[i]
      if (/^(classDef|class|style|linkStyle|click)\b/i.test(line)) continue
      if (/^end$/i.test(line)) {
        groupStack.pop()
        continue
      }
      const sg = /^subgraph\s+(.+)$/i.exec(line)
      if (sg) {
        const rawHead = sg[1].trim()
        const idBracket = /^([A-Za-z0-9_.-]+)\s*\[(.+)\]$/.exec(rawHead)
        const gid = idBracket ? idBracket[1] : `sg_${groups.length + 1}`
        const glabel = idBracket ? unquote(idBracket[2]) : unquote(rawHead)
        groups.push({
          id: gid,
          label: glabel,
          kind: 'group-box',
          palette: palettes[groups.length % palettes.length],
          dashed: true,
        })
        groupStack.push(gid)
        continue
      }

      const emMid = edgeMidLabelRe.exec(line)
      if (emMid) {
        const srcId = ensureNode(parseMermaidNodeToken(emMid[1]))
        const tgtId = ensureNode(parseMermaidNodeToken(emMid[4]))
        if (srcId && tgtId) {
          edges.push({ source: srcId, target: tgtId, label: unquote(emMid[2]), dashed: emMid[3] === '-.->' })
        }
        continue
      }

      const em = edgeRe.exec(line)
      if (em) {
        const srcId = ensureNode(parseMermaidNodeToken(em[1]))
        const tgtId = ensureNode(parseMermaidNodeToken(em[4]))
        if (srcId && tgtId) {
          edges.push({ source: srcId, target: tgtId, label: em[3] ? unquote(em[3]) : undefined, dashed: em[2] === '-.->' })
        }
        continue
      }

      ensureNode(parseMermaidNodeToken(line))
    }

    if (nodeMap.size === 0) return { ok: false, reason: '未能解析出有效流程图节点' }
    return {
      ok: true,
      ir: {
        direction,
        groups,
        nodes: Array.from(nodeMap.values()),
        edges,
      },
    }
  }

  // 2. ER Diagram
  if (/^erDiagram\b/i.test(first)) {
    const nodeMap = new Map<string, DiagramIRNode>()
    const edges: DiagramIR['edges'] = []
    let activeEntity: string | null = null

    const ensureEntity = (name: string) => {
      if (!nodeMap.has(name)) {
        nodeMap.set(name, { id: name, label: name, kind: 'er-table', palette: 'blue', fields: [] })
      }
      return nodeMap.get(name)!
    }

    const relRe = /^([A-Za-z0-9_-]+)\s+([|}{o.-]+)\s+([A-Za-z0-9_-]+)\s*:\s*(.+)$/
    for (let i = 1; i < lines.length; i++) {
      const line = lines[i]
      if (activeEntity) {
        if (line === '}') {
          activeEntity = null
          continue
        }
        const parts = line.split(/\s+/)
        if (parts.length >= 2) {
          const field: ErField = {
            type: parts[0],
            name: parts[1],
            pk: parts.some((p) => p.toUpperCase() === 'PK'),
            fk: parts.some((p) => p.toUpperCase() === 'FK'),
          }
          ensureEntity(activeEntity).fields!.push(field)
        }
        continue
      }
      const openEnt = /^([A-Za-z0-9_-]+)\s*\{$/.exec(line)
      if (openEnt) {
        activeEntity = openEnt[1]
        ensureEntity(activeEntity)
        continue
      }
      const rm = relRe.exec(line)
      if (rm) {
        ensureEntity(rm[1])
        ensureEntity(rm[3])
        const card = rm[2].includes('{') ? '1:N' : rm[2].includes('}') ? 'N:1' : '1:1'
        const lbl = unquote(rm[4])
        edges.push({ source: rm[1], target: rm[3], label: lbl ? `${lbl} (${card})` : card })
      }
    }

    if (nodeMap.size === 0) return { ok: false, reason: '未能解析出有效 ER 实体' }
    return {
      ok: true,
      ir: { direction: 'LR', nodes: Array.from(nodeMap.values()), edges },
    }
  }

  return {
    ok: false,
    reason: '当前支持将 Mermaid 流程图（flowchart/graph）与 ER 关系图（erDiagram）一键转为可编辑 X6 画板；时序图/甘特图建议保留在 Mermaid 中编辑。',
  }
}
