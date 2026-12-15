import type { ExcalidrawElementSkeleton } from '@excalidraw/excalidraw/data/transform'
import type { BinaryFileData } from '@excalidraw/excalidraw/types'
import { BOARD_FONT_SIZE, compartmentHeight, ER_FONT_SIZE, tableHeaderHeight, type Board, type BoardEdge, type BoardNode } from './converters'
import { EDGE_STROKE_DEFAULT, getPalette } from './palette'

type Point = { x: number; y: number }

const ARROW_GAP = 6

const center = (n: BoardNode): Point => ({ x: n.x + n.width / 2, y: n.y + n.height / 2 })

/** Where the line from the center of n towards p leaves n, plus a small gap. */
function leavePoint(n: BoardNode, p: Point): Point {
  const c = center(n)
  const dx = p.x - c.x
  const dy = p.y - c.y
  const len = Math.hypot(dx, dy)
  if (!len) return c
  const hw = n.width / 2
  const hh = n.height / 2
  const t = n.kind === 'flow-decision' ? 1 / (Math.abs(dx) / hw + Math.abs(dy) / hh) : 1 / Math.max(Math.abs(dx) / hw, Math.abs(dy) / hh)
  const k = Math.min(t + ARROW_GAP / len, 1)
  return { x: c.x + dx * k, y: c.y + dy * k }
}

/** Drops bends that sit (almost) on the line between their neighbors. */
function simplify(points: Point[]): Point[] {
  return points.filter((p, i) => {
    if (i === 0 || i === points.length - 1) return true
    const a = points[i - 1]
    const b = points[i + 1]
    const len = Math.hypot(b.x - a.x, b.y - a.y)
    return !!len && Math.abs((b.x - a.x) * (a.y - p.y) - (a.x - p.x) * (b.y - a.y)) / len > 8
  })
}

function edgeSkeleton(e: BoardEdge, source: BoardNode, target: BoardNode): ExcalidrawElementSkeleton {
  const bends = simplify(e.points || []).slice(1, -1)
  const start = leavePoint(source, bends[0] || center(target))
  const end = leavePoint(target, bends[bends.length - 1] || center(source))
  const route = [start, ...bends, end]
  const heads = e.heads || [null, 'arrow']
  return {
    type: 'arrow',
    x: start.x,
    y: start.y,
    points: route.map((p) => [p.x - start.x, p.y - start.y]),
    strokeColor: e.color || EDGE_STROKE_DEFAULT,
    strokeStyle: e.dashed ? 'dashed' : 'solid',
    roundness: bends.length ? { type: 2 } : null,
    startArrowhead: heads[0],
    endArrowhead: heads[1],
    start: { id: source.id },
    end: { id: target.id },
    ...(e.label ? { label: { text: e.label, fontSize: 16 } } : {}),
  } as ExcalidrawElementSkeleton
}

function nodeSkeletons(n: BoardNode): ExcalidrawElementSkeleton[] {
  const p = getPalette(n.palette)
  const box = { id: n.id, x: n.x, y: n.y, width: n.width, height: n.height, strokeColor: p.stroke, fillStyle: 'solid' as const }
  if (n.kind === 'group-box' || n.kind === 'swimlane') {
    return [
      { ...box, type: 'rectangle', backgroundColor: p.fill, opacity: 60, strokeStyle: n.dashed ? 'dashed' : 'solid', strokeWidth: 1, roundness: { type: 3 } },
      { type: 'text', text: n.label || ' ', x: n.x + 14, y: n.y + 10, fontSize: BOARD_FONT_SIZE, strokeColor: p.text },
    ] as ExcalidrawElementSkeleton[]
  }
  if (n.rows) {
    const groupIds = [`table-${n.id}`]
    const label = n.label || ' '
    const headerHeight = tableHeaderHeight(label)
    const out: Record<string, any>[] = [
      { ...box, type: 'rectangle', backgroundColor: p.fill, groupIds },
      { ...box, id: `${n.id}-head`, type: 'rectangle', height: headerHeight, backgroundColor: p.headerFill, groupIds, label: { text: label, fontSize: BOARD_FONT_SIZE, strokeColor: p.text, groupIds } },
    ]
    let y = n.y + headerHeight
    n.rows.forEach((rows, i) => {
      if (i) out.push({ type: 'line', x: n.x, y, width: n.width, height: 0, points: [[0, 0], [n.width, 0]], strokeColor: p.stroke, groupIds })
      if (rows.length) out.push({ type: 'text', text: rows.join('\n'), x: n.x + 14, y: y + 10, fontSize: ER_FONT_SIZE, strokeColor: p.text, groupIds })
      y += compartmentHeight(rows)
    })
    return out as unknown as ExcalidrawElementSkeleton[]
  }
  const text = [n.label, n.subtitle].filter(Boolean).join('\n')
  return [
    {
      ...box,
      type: n.kind === 'flow-decision' ? 'diamond' : 'rectangle',
      backgroundColor: p.fill,
      strokeStyle: n.kind === 'flow-note' ? 'dashed' : 'solid',
      roundness: n.kind === 'flow-process' || n.kind === 'flow-doc' || n.kind === 'flow-io' ? null : { type: 3 },
      ...(text ? { label: { text, fontSize: BOARD_FONT_SIZE, strokeColor: p.text } } : {}),
    } as ExcalidrawElementSkeleton,
  ]
}

/** Turns a positioned board into Excalidraw element skeletons (for convertToExcalidrawElements). */
export function boardToSkeleton(board: Board): { elements: ExcalidrawElementSkeleton[]; files: BinaryFileData[] } {
  const elements: ExcalidrawElementSkeleton[] = []
  const files: BinaryFileData[] = []
  const byId = new Map<string, BoardNode>()
  for (const n of board.nodes) {
    const mime = /^data:(image\/(?:png|jpeg|webp));base64,/.exec(n.imageUrl || '')?.[1]
    if (n.imageUrl && mime) {
      const fileId = `img-${n.id}`
      files.push({ id: fileId, dataURL: n.imageUrl, mimeType: mime, created: Date.now() } as unknown as BinaryFileData)
      elements.push({ type: 'image', id: n.id, fileId, x: n.x, y: n.y, width: n.width, height: n.height, status: 'saved' } as unknown as ExcalidrawElementSkeleton)
      continue // Excalidraw's converter cannot bind arrows to images
    }
    byId.set(n.id, n)
    elements.push(...nodeSkeletons(n))
  }
  const placed = new Map(board.nodes.map((n) => [n.id, n]))
  for (const e of board.edges) {
    const source = placed.get(e.source)
    const target = placed.get(e.target)
    if (!source || !target) continue
    const sk = edgeSkeleton(e, source, target) as any
    if (!byId.has(source.id)) delete sk.start
    if (!byId.has(target.id)) delete sk.end
    elements.push(sk)
  }
  return { elements, files }
}
