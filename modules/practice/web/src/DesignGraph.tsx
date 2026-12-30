// 仅解释 Mermaid 流程图的有限文本语法。画板使用自有 SVG 图元，节点标签作为纯文本，不执行 HTML、链接、脚本或初始化指令。
import { useId, useRef } from 'react'
import { Notice } from './runtime'
import { singlePoints, type DesignPlan, type Point } from './designModel'

export const sampleDiagram = 'flowchart LR\nClient[客户端] --> Gateway[网关]\nGateway --> Service[订单服务]\nService --> Cache[缓存]\nService --> DB[数据库]'

/** graph 接收 Mermaid 文本，返回节点顺序、标签和箭头。每行可写节点或带短标签的连续箭头，超限和无法解析的写法报出行号。 */
export function graph(source: string) {
  const labels = new Map<string, string>()
  const edges: [string, string][] = []
  const captions: string[] = []
  const lines = source.trim().split('\n')
  const header = /^(?:flowchart|graph)\s+(LR|TD|TB)$/.exec(lines[0].trim())
  if (!header) throw new Error('第一行请填写 flowchart LR 或 flowchart TD')
  for (let i = 1; i < lines.length; i++) {
    const line = lines[i].trim()
    if (!line || line.startsWith('%%')) continue
    // 只在箭头后接受 |文字|，按段保留方向。标签作为 SVG 文本渲染，不执行 HTML 或交互指令。
    const ids = line.split('-->').map((part, index) => {
      if (index > 0) {
        const caption = /^\s*\|([^|<>]{1,24})\|/.exec(part)
        captions.push(caption?.[1].trim() || '')
        if (caption) part = part.slice(caption[0].length)
      }
      const match = /^([A-Za-z][A-Za-z0-9_]{0,23})(?:\[([^\[\]<>]{1,24})\])?$/.exec(part.trim())
      if (!match) throw new Error('请检查第 ' + (i + 1) + ' 行的节点标识或标签')
      const [, id, label] = match
      if (label || !labels.has(id)) labels.set(id, label || id)
      return id
    })
    for (let j = 1; j < ids.length; j++) {
      if (ids[j - 1] === ids[j]) throw new Error('第 ' + (i + 1) + ' 行的箭头不能指回同一节点')
      edges.push([ids[j - 1], ids[j]])
    }
    if (labels.size > 16 || edges.length > 32) throw new Error('一张图最多 16 个节点、32 条连线')
  }
  return { labels, edges, captions, vertical: header[1] !== 'LR' }
}

/** bound 接收画板坐标，返回约束在视区内的整数点，防止触摸拖到画板外后无法再次操作。 */
function bound(x: number, y: number): Point {
  return { x: Math.min(655, Math.max(65, Math.round(x))), y: Math.min(415, Math.max(25, Math.round(y))) }
}

/** DesignGraph 接收设计方案和可选布局回调，返回可拖动、键盘移动或只读的架构图。无效语法保留原稿并显示提示。 */
export function DesignGraph({ plan, move }: { plan: DesignPlan; move?: (positions: DesignPlan['positions']) => void }) {
  const marker = useId().replace(/:/g, '')
  const drag = useRef<number | null>(null)
  if (!plan.diagram.trim()) return <p className="text-muted">待补架构图</p>
  let model: ReturnType<typeof graph>
  try { model = graph(plan.diagram) } catch (e) { return <Notice>当前图仅供静态预览。要启用拖拽与自动单点分析，{(e as Error).message}。</Notice> }
  const points = new Map<string, Point>()
  // 先按声明顺序分行或分列。拖动后的坐标按节点标识绑定，改标签、换屏幕都不会打乱已有位置。
  for (const id of model.labels.keys()) {
    const index = points.size
    const a = index % 4, b = Math.floor(index / 4)
    points.set(id, Object.hasOwn(plan.positions, id) ? plan.positions[id] :
      bound(90 + (model.vertical ? b : a) * 180, 55 + (model.vertical ? a : b) * 110))
  }
  /** update 接收节点标识与新坐标，无返回值。只导出当前图上存在的位置，避免删掉的节点继续占用图的容量。 */
  function update(id: string, point: Point) {
    points.set(id, point)
    move?.(Object.fromEntries(points))
  }
  return <div className="overflow-x-auto rounded-lg border border-hairline bg-surface">
    <svg viewBox="0 0 720 440" className="w-full min-w-[520px]" aria-label="架构图预览">
      <defs><marker id={marker} markerWidth="6" markerHeight="6" refX="5" refY="3" orient="auto">
        <path d="M0,0 L6,3 L0,6 Z" fill="currentColor" /></marker></defs>
      {model.edges.map(([from, to], i) => {
        const a = points.get(from)!, b = points.get(to)!
        // 箭头止于目标矩形边界。节点重叠时不产生无穷大或指向画板外的线段。
        const dx = b.x - a.x, dy = b.y - a.y
        const factor = 1 - 1 / Math.max(1, Math.abs(dx) / 62, Math.abs(dy) / 22)
        return <g key={i}><line x1={a.x} y1={a.y} x2={a.x + dx * factor} y2={a.y + dy * factor}
          stroke="currentColor" opacity={0.6} strokeWidth={2} markerEnd={'url(#' + marker + ')'} />
          {model.captions[i] && <text x={(a.x+b.x)/2} y={(a.y+b.y)/2 - 6} fontSize={12} textAnchor="middle" fill="currentColor">
            <title>{model.captions[i]}</title>
            {model.captions[i].length > 7 ? model.captions[i].slice(0,6) + '…' : model.captions[i]}
          </text>}
        </g>
      })}
      {[...points].map(([id, point]) => {
        const label = model.labels.get(id)!
        return <g key={id} transform={'translate(' + point.x + ' ' + point.y + ')'} aria-label={label}
          className={move ? 'cursor-grab touch-none select-none' : ''} tabIndex={move ? 0 : undefined}
          onPointerDown={event => {
            if (!move || !event.isPrimary) return
            event.currentTarget.setPointerCapture(event.pointerId)
            drag.current = event.pointerId
          }}
          onLostPointerCapture={() => { drag.current = null }}
          onPointerMove={event => {
            if (!move || drag.current !== event.pointerId || !event.currentTarget.hasPointerCapture(event.pointerId)) return
            // 触摸和鼠标均以客户区坐标上报，反变换后才是视口缩放、横向滚动下的画布坐标。
            const matrix = event.currentTarget.ownerSVGElement?.getScreenCTM()
            if (!matrix || !matrix.a || !matrix.d) return
            const next = new DOMPoint(event.clientX, event.clientY).matrixTransform(matrix.inverse())
            update(id, bound(next.x, next.y))
          }}
          onKeyDown={event => {
            if (!move || !['ArrowLeft','ArrowRight','ArrowUp','ArrowDown'].includes(event.key)) return
            event.preventDefault()
            update(id, bound(point.x + (event.key === 'ArrowRight' ? 10 : event.key === 'ArrowLeft' ? -10 : 0),
              point.y + (event.key === 'ArrowDown' ? 10 : event.key === 'ArrowUp' ? -10 : 0)))
          }}>
          <title>{id + ' · ' + label}</title>
          <rect x="-60" y="-20" width="120" height="40" rx="8" fill="currentColor" className="text-surface" />
          <rect x="-60" y="-20" width="120" height="40" rx="8" fill="currentColor" fillOpacity=".1" stroke="currentColor" className="text-primary-ink" />
          <text textAnchor="middle" y={5} fontSize={14} fill="currentColor">{label.length > 7 ? label.slice(0, 6) + '…' : label}</text>
        </g>
      })}
    </svg>
  </div>
}

/** DesignRisks 接收当前方案，返回按单个节点失效分组的受影响路径。只分析图中明确画出的连接，无法解析时保留手工预案入口。 */
export function DesignRisks({ plan }: { plan: DesignPlan }) {
  if (!plan.diagram.trim()) return null
  let model: ReturnType<typeof graph>
  try { model = graph(plan.diagram) } catch { return <Notice>此图不支持自动分析，请手动核对单点、替代路径和故障切换条件。</Notice> }
  const risks = singlePoints([...model.labels.keys()], model.edges)
  return <section className="space-y-2 text-sm" aria-label="节点失效推演">
    <strong>候选单点 · {risks.size}</strong>
    <p className="text-xs text-muted">依次移除一个节点，检查其他节点之间原本可达的有向路径。请另行核对副本、切换条件和真实调用关系。</p>
    {[...risks].map(([id, paths]) => <details key={id} className="rounded-md border border-hairline p-2">
      <summary>{model.labels.get(id)}（{id}）失效 · {paths.length} 对节点断开</summary>
      <p className="mt-2 break-words font-mono text-xs">{paths.join('、')}</p>
    </details>)}
  </section>
}
