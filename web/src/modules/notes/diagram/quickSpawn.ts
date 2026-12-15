import type { Graph, Node } from '@antv/x6'
import { buildEdgeConfig, createNodeOnGraph } from './shapes'
import type { DiagramNodeData, DiagramNodeKind } from './types'

type Dir = 'top' | 'right' | 'bottom' | 'left'

const DIR_OFFSETS: Record<Dir, { x: string; y: string; offset: { x: number; y: number }; portOut: string; portIn: string }> = {
  top: { x: '50%', y: '0%', offset: { x: 0, y: -18 }, portOut: 'port-top', portIn: 'port-bottom' },
  right: { x: '100%', y: '50%', offset: { x: 18, y: 0 }, portOut: 'port-right', portIn: 'port-left' },
  bottom: { x: '50%', y: '100%', offset: { x: 0, y: 18 }, portOut: 'port-bottom', portIn: 'port-top' },
  left: { x: '0%', y: '50%', offset: { x: -18, y: 0 }, portOut: 'port-left', portIn: 'port-right' },
}

const SPAWN_GAP = 76

function nextKindFor(srcKind: DiagramNodeKind): DiagramNodeKind {
  if (srcKind === 'flow-start') return 'flow-process'
  if (srcKind === 'arch-node') return 'arch-node'
  if (srcKind === 'er-table') return 'er-table'
  return 'flow-process'
}

/**
 * Attaches Feishu-style 4-way "+" quick-spawn buttons around a hovered node so users can chain
 * flowchart / architecture / ER nodes with a single click (auto-connected & aligned).
 */
export function attachQuickSpawnTools(graph: Graph, node: Node, onCreated?: (newNode: Node) => void) {
  if (node.shape === 'group-box' || node.shape === 'swimlane') return
  const tools = (['top', 'right', 'bottom', 'left'] as Dir[]).map((dir) => {
    const meta = DIR_OFFSETS[dir]
    return {
      name: 'button',
      args: {
        x: meta.x,
        y: meta.y,
        offset: meta.offset,
        markup: [
          {
            tagName: 'circle',
            selector: 'bg',
            attrs: {
              r: 9,
              fill: '#3370ff',
              stroke: '#ffffff',
              strokeWidth: 1.5,
              cursor: 'pointer',
            },
          },
          {
            tagName: 'path',
            selector: 'plus',
            attrs: {
              d: 'M -4 0 L 4 0 M 0 -4 L 0 4',
              stroke: '#ffffff',
              strokeWidth: 1.8,
              strokeLinecap: 'round',
              pointerEvents: 'none',
            },
          },
        ],
        onClick({ cell }: { cell: Node }) {
          spawnConnectedNode(graph, cell, dir, onCreated)
        },
      },
    }
  })
  node.addTools(tools)
}

export function spawnConnectedNode(graph: Graph, src: Node, dir: Dir, onCreated?: (newNode: Node) => void) {
  const srcData = (src.getData() || {}) as DiagramNodeData
  const srcKind = (srcData.kind || src.shape || 'flow-process') as DiagramNodeKind
  const nextKind = nextKindFor(srcKind)
  const box = src.getBBox()
  const w = nextKind === srcKind ? box.width : nextKind === 'arch-node' ? 184 : 156
  const h = nextKind === srcKind ? box.height : nextKind === 'arch-node' ? 62 : 52

  let x = box.x
  let y = box.y
  if (dir === 'right') {
    x = box.x + box.width + SPAWN_GAP
    y = box.y + (box.height - h) / 2
  } else if (dir === 'left') {
    x = box.x - SPAWN_GAP - w
    y = box.y + (box.height - h) / 2
  } else if (dir === 'bottom') {
    x = box.x + (box.width - w) / 2
    y = box.y + box.height + SPAWN_GAP
  } else {
    x = box.x + (box.width - w) / 2
    y = box.y - SPAWN_GAP - h
  }

  let created: Node | null = null
  graph.batchUpdate('quick-spawn', () => {
    src.removeTools()
    created = createNodeOnGraph(graph, {
      kind: nextKind,
      x: Math.round(x),
      y: Math.round(y),
      width: Math.round(w),
      height: Math.round(h),
      label: nextKind === 'arch-node' ? '新服务节点' : nextKind === 'er-table' ? 'new_table' : '下一步',
      subtitle: nextKind === 'arch-node' ? '双击编辑说明' : undefined,
      icon: nextKind === 'arch-node' ? srcData.icon || 'service' : undefined,
      palette: srcData.palette || 'blue',
      parent: src.getParentId() || undefined,
    })
    const meta = DIR_OFFSETS[dir]
    const edgeCfg = buildEdgeConfig({ lineType: 'manhattan', arrow: 'end' })
    graph.addEdge({
      source: { cell: src.id, port: meta.portOut },
      target: { cell: created.id, port: meta.portIn },
      zIndex: 3,
      ...edgeCfg,
    })
  })

  if (created) {
    graph.resetSelection(created)
    onCreated?.(created)
  }
}
