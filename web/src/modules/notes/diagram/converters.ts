import dagre from '@dagrejs/dagre'
import type { DiagramIR, DiagramIRGroup, DiagramIRNode, DiagramNodeKind, EdgeHead, ErField, LegacyX6Scene, PaletteKey } from './types'

export interface BoardNode {
  id: string
  kind: DiagramNodeKind
  label: string
  subtitle?: string
  palette: PaletteKey
  /** Text rows under the title of an er-table or uml-class, by compartment. */
  rows?: string[][]
  imageUrl?: string
  dashed?: boolean
  x: number
  y: number
  width: number
  height: number
}

export interface BoardEdge {
  source: string
  target: string
  label?: string
  dashed?: boolean
  heads?: [EdgeHead | null, EdgeHead | null]
  color?: string
  /** Route between the two nodes (both ends included); straight when missing. */
  points?: { x: number; y: number }[]
}

/** Positioned nodes and edges, independent of any canvas library. */
export interface Board {
  nodes: BoardNode[]
  edges: BoardEdge[]
}

/** Color of an architecture node by the role the AI (or an older board) gave it. */
const ROLE_PALETTES: Record<string, PaletteKey> = {
  gateway: 'purple',
  lb: 'purple',
  ai: 'purple',
  mobile: 'teal',
  worker: 'teal',
  cdn: 'teal',
  db: 'green',
  monitor: 'green',
  cache: 'rose',
  firewall: 'rose',
  mq: 'amber',
  oss: 'amber',
  cloud: 'slate',
}

function defaultPalette(kind: DiagramNodeKind, icon?: string): PaletteKey {
  if (kind === 'arch-node') return ROLE_PALETTES[icon || ''] || 'blue'
  const byKind: Partial<Record<DiagramNodeKind, PaletteKey>> = {
    'flow-start': 'green',
    'flow-decision': 'amber',
    'flow-note': 'amber',
    'flow-io': 'teal',
    'flow-doc': 'purple',
    swimlane: 'slate',
  }
  return byKind[kind] || 'blue'
}

export const BOARD_FONT_SIZE = 18
export const ER_FONT_SIZE = 16
const ER_ROW_HEIGHT = ER_FONT_SIZE * 1.25
const ER_ROW_PADDING = 10

export const tableHeaderHeight = (label: string) => label.split('\n').length * BOARD_FONT_SIZE * 1.25 + 18
export const compartmentHeight = (rows: string[]) => rows.length * ER_ROW_HEIGHT + ER_ROW_PADDING * 2

/** Rough hand-drawn text width: CJK glyphs are square, the rest a bit over half as wide. */
function textWidth(text: string, size: number): number {
  let w = 0
  for (const ch of text) w += ch.charCodeAt(0) > 0x2e7f ? size : size * 0.6
  return w
}

function erFieldText(f: ErField): string {
  return `${f.pk ? 'PK ' : f.fk ? 'FK ' : ''}${f.name}${f.type ? `: ${f.type}` : ''}`
}

function nodeRows(kind: DiagramNodeKind, n: { fields?: ErField[]; members?: string[][] }): string[][] | undefined {
  if (kind === 'er-table') return [(n.fields || []).map(erFieldText)]
  if (kind === 'uml-class') return n.members || [[], []]
  return undefined
}

function nodeSize(kind: DiagramNodeKind, n: DiagramIRNode): { width: number; height: number } {
  const rows = nodeRows(kind, n)
  if (rows) {
    const w = Math.max(...n.label.split('\n').map((l) => textWidth(l, BOARD_FONT_SIZE)), ...rows.flat().map((r) => textWidth(r, ER_FONT_SIZE)))
    const height = tableHeaderHeight(n.label) + rows.reduce((sum, r) => sum + compartmentHeight(r), 0)
    return { width: Math.round(Math.max(160, w + 40)), height: Math.round(height) }
  }
  const lines = [n.label, n.subtitle || ''].filter(Boolean)
  const widest = Math.max(...lines.map((l) => textWidth(l, BOARD_FONT_SIZE)), 0)
  const inner = Math.min(240, Math.max(96, widest))
  const textRows = lines.reduce((sum, l) => sum + Math.max(1, Math.ceil(textWidth(l, BOARD_FONT_SIZE) / inner)), 0)
  const textH = textRows * BOARD_FONT_SIZE * 1.25
  // Text inside a diamond only gets half of its width and height.
  if (kind === 'flow-decision') return { width: Math.round(inner * 2 + 24), height: Math.round(textH * 2 + 36) }
  return { width: Math.round(inner + 36), height: Math.round(textH + 30) }
}

/** Lays out a structured DiagramIR (from templates, AI, or the Mermaid parser). */
export function layoutIR(ir: DiagramIR): Board {
  const groups = ir.groups || []
  const groupIds = new Set(groups.map((g) => g.id))
  const g = new dagre.graphlib.Graph({ compound: true, multigraph: true })
  g.setGraph({ rankdir: ir.direction === 'TB' ? 'TB' : 'LR', nodesep: 56, ranksep: 96, marginx: 40, marginy: 40 })
  g.setDefaultEdgeLabel(() => ({}))
  for (const grp of groups) g.setNode(grp.id, { label: grp.label })

  const leaves = new Map<string, BoardNode>()
  for (const n of ir.nodes || []) {
    if (groupIds.has(n.id) || leaves.has(n.id)) continue
    const kind: DiagramNodeKind = n.kind || (n.icon ? 'arch-node' : n.fields?.length ? 'er-table' : 'flow-process')
    const size = nodeSize(kind, n)
    leaves.set(n.id, {
      id: n.id,
      kind,
      label: n.label,
      subtitle: n.subtitle,
      rows: nodeRows(kind, n),
      palette: n.palette || defaultPalette(kind, n.icon),
      x: 0,
      y: 0,
      ...size,
    })
    g.setNode(n.id, { ...size })
    if (n.groupId && groupIds.has(n.groupId)) g.setParent(n.id, n.groupId)
  }
  const edges = (ir.edges || []).filter((e) => e.source !== e.target && leaves.has(e.source) && leaves.has(e.target))
  edges.forEach((e, i) =>
    g.setEdge(e.source, e.target, e.label ? { width: textWidth(e.label, 16) + 12, height: 24, labelpos: 'c' } : {}, `e${i}`),
  )
  dagre.layout(g)

  for (const n of leaves.values()) {
    const pos = g.node(n.id)
    n.x = Math.round(pos.x - n.width / 2)
    n.y = Math.round(pos.y - n.height / 2)
  }
  const containers: BoardNode[] = []
  for (const grp of groups) {
    const kids = (ir.nodes || []).filter((n) => n.groupId === grp.id).map((n) => leaves.get(n.id)).filter((n): n is BoardNode => !!n)
    if (!kids.length) continue
    const kind = grp.kind || 'group-box'
    const x = Math.min(...kids.map((k) => k.x)) - 24
    const y = Math.min(...kids.map((k) => k.y)) - 48
    containers.push({
      id: grp.id,
      kind,
      label: grp.label,
      palette: grp.palette || defaultPalette(kind),
      dashed: grp.dashed ?? kind === 'group-box',
      x,
      y,
      width: Math.max(...kids.map((k) => k.x + k.width)) + 24 - x,
      height: Math.max(...kids.map((k) => k.y + k.height)) + 24 - y,
    })
  }
  return {
    nodes: [...containers, ...leaves.values()],
    edges: edges.map((e, i) => ({ ...e, points: g.edge(e.source, e.target, `e${i}`)?.points })),
  }
}

/** Reads a board saved by the previous X6 editor, keeping positions, colors, images and links. */
export function boardFromX6(raw: string): Board {
  const scene = JSON.parse(raw || '{}') as LegacyX6Scene
  const cells = Array.isArray(scene.cells) ? scene.cells : []
  const nodes: BoardNode[] = []
  for (const c of cells) {
    if (c.shape === 'edge' || !c.id) continue
    const d = c.data || {}
    const kind = (d.kind || c.shape) as DiagramNodeKind
    nodes.push({
      id: String(c.id),
      kind,
      label: String(d.label || ''),
      subtitle: d.subtitle || undefined,
      palette: d.palette || defaultPalette(kind, d.icon),
      rows: nodeRows(kind, d),
      imageUrl: d.imageUrl,
      dashed: !!d.dashed,
      x: Number(c.x) || 0,
      y: Number(c.y) || 0,
      width: Math.max(20, Number(c.width) || 150),
      height: Math.max(20, Number(c.height) || 60),
    })
  }
  const isContainer = (n: BoardNode) => n.kind === 'group-box' || n.kind === 'swimlane'
  nodes.sort((a, b) => Number(isContainer(b)) - Number(isContainer(a)))
  const byId = new Map(nodes.map((n) => [n.id, n]))
  const edges: BoardEdge[] = []
  for (const c of cells) {
    if (c.shape !== 'edge') continue
    const source = byId.get(String(c.source?.cell ?? ''))
    const target = byId.get(String(c.target?.cell ?? ''))
    if (!source || !target) continue // a free end has nothing to attach to
    const d = c.data || {}
    const center = (n: BoardNode) => ({ x: n.x + n.width / 2, y: n.y + n.height / 2 })
    const bends = (Array.isArray(c.vertices) ? c.vertices : []).map((v: any) => ({ x: Number(v.x) || 0, y: Number(v.y) || 0 }))
    edges.push({
      source: source.id,
      target: target.id,
      label: d.label || undefined,
      dashed: !!d.dashed,
      heads: d.arrow === 'none' ? [null, null] : d.arrow === 'both' ? ['arrow', 'arrow'] : undefined,
      color: d.color,
      points: bends.length ? [center(source), ...bends, center(target)] : undefined,
    })
  }
  return { nodes, edges }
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

const CLASS_HEADS: Record<string, EdgeHead> = {
  '<|': 'triangle_outline',
  '|>': 'triangle_outline',
  '*': 'diamond',
  o: 'diamond_outline',
  '<': 'arrow',
  '>': 'arrow',
}

// A "1" <|-- "many" B : label
const CLASS_RELATION_RE =
  /^(`[^`]+`|[^\s"<>|*.:`-]+)\s*(?:"([^"]*)")?\s*(<\||<|\*|(?<=[\s"])o)?(--|\.\.)(\|>|>|\*|o(?=[\s"]))?\s*(?:"([^"]*)")?\s*(`[^`]+`|[^\s"<>|*.:`-]+)\s*(?::\s*(.+))?$/

function parseMermaidClasses(lines: string[]): { ok: true; ir: DiagramIR } | { ok: false; reason: string } {
  const nodes = new Map<string, DiagramIRNode & { members: string[][] }>()
  const edges: DiagramIR['edges'] = []
  let direction: 'LR' | 'TB' = 'TB'
  let open = ''

  const generic = (s: string) => s.replace(/~([^~]+)~/g, '<$1>')
  const ensure = (raw: string) => {
    const name = raw.replace(/`/g, '').trim()
    const id = name.replace(/~.*$/, '')
    let n = nodes.get(id)
    if (!n) {
      n = { id, label: generic(name), kind: 'uml-class', palette: 'blue', members: [[], []] }
      nodes.set(id, n)
    }
    return n
  }
  const annotate = (n: DiagramIRNode, text: string) => {
    n.label = `«${text}»\n${n.label}`
    n.palette = /interface/i.test(text) ? 'teal' : /enum/i.test(text) ? 'amber' : /abstract/i.test(text) ? 'purple' : n.palette
  }
  const addMember = (n: { members: string[][] } & DiagramIRNode, raw: string) => {
    const text = generic(raw.trim().replace(/[$*]$/, ''))
    const note = /^<<(.+)>>$/.exec(text)
    if (note) annotate(n, note[1])
    else if (text) n.members[text.includes('(') ? 1 : 0].push(text)
  }

  for (const line of lines.slice(1)) {
    if (open) {
      if (line === '}') open = ''
      else addMember(ensure(open), line)
      continue
    }
    const dir = /^direction\s+(LR|RL|TB|BT|TD)$/i.exec(line)
    if (dir) {
      direction = /^[LR]/i.test(dir[1]) ? 'LR' : 'TB'
      continue
    }
    if (/^(note|style|classDef|cssClass|click|link|callback|namespace)\b/i.test(line) || line === '}') continue
    const note = /^<<(.+)>>\s+(\S+)$/.exec(line)
    if (note) {
      annotate(ensure(note[2]), note[1])
      continue
    }
    const decl = /^class\s+(`[^`]+`|[^\s{[:]+)\s*(?:\["([^"]+)"\])?\s*(?::::?\w+)?\s*(\{)?\s*(.*?)\s*(\})?$/.exec(line)
    if (decl) {
      const n = ensure(decl[1])
      if (decl[2]) n.label = decl[2]
      if (decl[4]) addMember(n, decl[4])
      if (decl[3] && !decl[5]) open = decl[1]
      continue
    }
    const rel = CLASS_RELATION_RE.exec(line)
    if (rel) {
      edges.push({
        source: ensure(rel[1]).id,
        target: ensure(rel[7]).id,
        label: [rel[2], rel[8]?.trim(), rel[6]].filter(Boolean).join('  ') || undefined,
        dashed: rel[4] === '..',
        heads: [rel[3] ? CLASS_HEADS[rel[3]] : null, rel[5] ? CLASS_HEADS[rel[5]] : null],
      })
      continue
    }
    const member = /^(`[^`]+`|[^\s:]+)\s*:\s*(.+)$/.exec(line)
    if (member) addMember(ensure(member[1]), member[2])
  }
  if (!nodes.size) return { ok: false, reason: '未能解析出有效的类' }
  return { ok: true, ir: { direction, nodes: [...nodes.values()], edges } }
}

/**
 * Parses common Mermaid flowchart/graph (with subgraphs) and erDiagram blocks into a structured
 * DiagramIR so users can convert Mermaid into an editable board with one click.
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

  // 2. Class diagram
  if (/^classDiagram\b/i.test(first)) return parseMermaidClasses(lines)

  // 3. ER Diagram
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
    reason: '当前支持把 Mermaid 流程图、ER 图、时序图和类图转为画板；其他图表请保留在 Mermaid 中编辑。',
  }
}
