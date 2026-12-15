import dagre from '@dagrejs/dagre'
import type { Graph, Node } from '@antv/x6'
import { applyNodeAppearance } from './shapes'

function isContainer(node: Node): boolean {
  return node.shape === 'group-box' || node.shape === 'swimlane'
}

/**
 * Auto-layouts the X6 graph via Dagre (supports LR / TB and resizes parent group-box / swimlane
 * containers around their children). Wrapped in `batchUpdate` so a single Ctrl+Z reverts it.
 */
export function applyDagreLayout(graph: Graph, direction: 'LR' | 'TB' = 'LR') {
  const nodes = graph.getNodes()
  if (!nodes.length) return

  const containers = nodes.filter(isContainer)
  const leaves = nodes.filter((n) => !isContainer(n))
  const edges = graph.getEdges()

  graph.batchUpdate('auto-layout', () => {
    const g = new dagre.graphlib.Graph({ compound: true })
    g.setGraph({
      rankdir: direction,
      nodesep: 48,
      ranksep: 72,
      marginx: 40,
      marginy: 40,
    })
    g.setDefaultEdgeLabel(() => ({}))

    for (const c of containers) {
      g.setNode(c.id, { label: c.id, clusterLabelPos: 'top' })
    }
    for (const n of leaves) {
      const sz = n.getSize()
      g.setNode(n.id, { width: sz.width, height: sz.height })
      const pid = n.getParentId()
      if (pid && containers.some((c) => c.id === pid)) {
        g.setParent(n.id, pid)
      }
    }
    for (const e of edges) {
      const src = e.getSourceCellId()
      const tgt = e.getTargetCellId()
      if (src && tgt && g.hasNode(src) && g.hasNode(tgt) && src !== tgt) {
        g.setEdge(src, tgt)
      }
    }

    dagre.layout(g)

    // First position all leaf nodes.
    for (const n of leaves) {
      const pos = g.node(n.id)
      if (!pos) continue
      const sz = n.getSize()
      n.position(Math.round(pos.x - sz.width / 2), Math.round(pos.y - sz.height / 2))
    }

    // Then fit every container cleanly around its children (or keep dagre box if empty).
    for (const c of containers) {
      const kids = (c.getChildren() || []).filter((ch): ch is Node => ch.isNode())
      if (kids.length) {
        let minX = Infinity
        let minY = Infinity
        let maxX = -Infinity
        let maxY = -Infinity
        for (const k of kids) {
          const b = k.getBBox()
          minX = Math.min(minX, b.x)
          minY = Math.min(minY, b.y)
          maxX = Math.max(maxX, b.x + b.width)
          maxY = Math.max(maxY, b.y + b.height)
        }
        const padX = 24
        const topPad = c.shape === 'swimlane' ? 54 : 46
        const botPad = 24
        c.position(Math.round(minX - padX), Math.round(minY - topPad), { deep: false })
        c.resize(Math.max(200, Math.round(maxX - minX + padX * 2)), Math.max(120, Math.round(maxY - minY + topPad + botPad)))
        applyNodeAppearance(c)
      } else {
        const pos = g.node(c.id)
        if (pos) {
          const sz = c.getSize()
          c.position(Math.round(pos.x - sz.width / 2), Math.round(pos.y - sz.height / 2), { deep: false })
        }
      }
    }

    // Reset manual edge vertices so Manhattan router recomputes clean obstacle-free paths.
    for (const e of edges) {
      e.setVertices([])
    }
  })
}
