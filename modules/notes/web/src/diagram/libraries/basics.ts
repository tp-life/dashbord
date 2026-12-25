import type { ExcalidrawElementSkeleton } from '@excalidraw/excalidraw/data/transform'
import { getPalette } from '../palette'
import type { PaletteKey } from '../types'

/** Built-in shapes drawn for dashbord: Chinese labels, editable text, and UML/ER connectors that use
 *  Excalidraw's own arrowheads so they can be bound to shapes after dropping. */
export interface BasicShape {
  id: string
  name: string
  keywords?: string
  elements: ExcalidrawElementSkeleton[]
}

const INK = '#1e1e1e'
type Sk = Record<string, any>

function style(p?: PaletteKey): Sk {
  if (!p) return { strokeColor: INK, backgroundColor: 'transparent' }
  const s = getPalette(p)
  return { strokeColor: s.stroke, backgroundColor: s.fill, fillStyle: 'solid' }
}

const box = (text: string, w: number, h: number, p?: PaletteKey, extra: Sk = {}): Sk => ({
  type: 'rectangle', x: 0, y: 0, width: w, height: h, ...style(p), label: { text, fontSize: 18, strokeColor: INK }, ...extra,
})
const text = (t: string, x: number, y: number, size = 16, extra: Sk = {}): Sk => ({ type: 'text', text: t, x, y, fontSize: size, strokeColor: INK, ...extra })
const line = (points: number[][], x = 0, y = 0, extra: Sk = {}): Sk => {
  const span = (axis: number) => Math.max(...points.map((p) => p[axis])) - Math.min(...points.map((p) => p[axis]))
  return { type: 'line', x, y, points, width: span(0), height: span(1), strokeColor: INK, ...extra }
}
const arrow = (start: string | null, end: string | null, extra: Sk = {}): Sk => ({
  type: 'arrow', x: 0, y: 0, points: [[0, 0], [180, 0]], strokeColor: INK, startArrowhead: start, endArrowhead: end, roundness: null, ...extra,
})
const label = (t: string): Sk => ({ label: { text: t, fontSize: 16 } })

let seq = 0
function shape(name: string, elements: Sk[], keywords = ''): BasicShape {
  const id = `basic-${++seq}`
  const grouped = elements.length > 1
  return {
    id,
    name,
    keywords,
    elements: elements.map((e) => {
      if (!grouped) return e
      const groupIds = [id]
      return { ...e, groupIds, ...(e.label ? { label: { ...e.label, groupIds } } : {}) }
    }) as ExcalidrawElementSkeleton[],
  }
}

/** A titled box with compartments below, as used for classes, interfaces, enums and tables. */
function compartments(title: string, parts: string[][], p: PaletteKey, w = 220): Sk[] {
  const titleH = title.includes('\n') ? 60 : 40
  const heights = parts.map((rows) => rows.length * 20 + 20)
  const total = titleH + heights.reduce((a, b) => a + b, 0)
  const s = getPalette(p)
  const out: Sk[] = [
    { type: 'rectangle', x: 0, y: 0, width: w, height: total, ...style(p) },
    { type: 'rectangle', x: 0, y: 0, width: w, height: titleH, ...style(p), backgroundColor: s.headerFill, label: { text: title, fontSize: 18, strokeColor: INK } },
  ]
  let y = titleH
  parts.forEach((rows, i) => {
    out.push(text(rows.join('\n'), 12, y + 10))
    y += heights[i]
    if (i < parts.length - 1) out.push(line([[0, 0], [w, 0]], 0, y, { strokeColor: s.stroke }))
  })
  return out
}

function cylinder(t: string, p: PaletteKey): Sk[] {
  const s = style(p)
  return [
    { type: 'ellipse', x: 0, y: 92, width: 140, height: 36, ...s },
    { type: 'rectangle', x: 0, y: 18, width: 140, height: 92, ...s, strokeColor: 'transparent', roughness: 0 },
    line([[0, 0], [0, 92]], 0, 18, { strokeColor: s.strokeColor }),
    line([[0, 0], [0, 92]], 140, 18, { strokeColor: s.strokeColor }),
    { type: 'ellipse', x: 0, y: 0, width: 140, height: 36, ...s },
    { type: 'rectangle', x: 4, y: 48, width: 132, height: 50, strokeColor: 'transparent', backgroundColor: 'transparent', label: { text: t, fontSize: 18, strokeColor: INK } },
  ]
}

const actor = (t: string): Sk[] => [
  { type: 'ellipse', x: 18, y: 0, width: 28, height: 28, strokeColor: INK },
  line([[0, 0], [0, 40]], 32, 28),
  line([[0, 0], [64, 0]], 0, 42),
  line([[0, 30], [24, 0], [48, 30]], 8, 68),
  text(t, 14, 106, 18),
]

const zone = (t: string, p: PaletteKey, w = 360, h = 220, dashed = true): Sk[] => [
  { type: 'rectangle', x: 0, y: 0, width: w, height: h, ...style(p), opacity: 60, strokeStyle: dashed ? 'dashed' : 'solid', roundness: { type: 3 } },
  text(t, 14, 10, 18),
]

export const ARCH_BASICS: BasicShape[] = [
  shape('服务', [box('业务服务\nService', 170, 70, 'blue', { roundness: { type: 3 } })], 'service 微服务 应用'),
  shape('多实例服务', [
    box('', 170, 70, 'blue', { x: 16, y: 16, label: undefined }),
    box('', 170, 70, 'blue', { x: 8, y: 8, label: undefined }),
    box('服务集群 ×N', 170, 70, 'blue'),
  ], 'cluster 集群 replicas'),
  shape('API 网关', [box('API 网关\n鉴权 · 限流', 80 + 100, 70, 'purple', { roundness: { type: 3 } })], 'gateway nginx'),
  shape('负载均衡', [{ type: 'diamond', x: 0, y: 0, width: 190, height: 110, ...style('purple'), label: { text: '负载均衡', fontSize: 18, strokeColor: INK } }], 'lb load balancer slb'),
  shape('数据库', cylinder('数据库', 'green'), 'database mysql postgres db'),
  shape('缓存', cylinder('缓存 Redis', 'rose'), 'cache redis'),
  shape('对象存储', cylinder('对象存储', 'amber'), 'oss s3 storage'),
  shape('消息队列', [
    { type: 'rectangle', x: 0, y: 0, width: 210, height: 56, ...style('amber') },
    ...[30, 60, 90].map((x) => line([[0, 0], [0, 56]], x, 0, { strokeColor: getPalette('amber').stroke })),
    { type: 'rectangle', x: 92, y: 4, width: 116, height: 48, strokeColor: 'transparent', backgroundColor: 'transparent', label: { text: '消息队列', fontSize: 18, strokeColor: INK } },
  ], 'mq kafka rabbitmq queue'),
  shape('浏览器 / Web 端', [
    { type: 'rectangle', x: 0, y: 0, width: 190, height: 120, ...style('blue') },
    line([[0, 0], [190, 0]], 0, 26, { strokeColor: getPalette('blue').stroke }),
    ...[12, 28, 44].map((x) => ({ type: 'ellipse', x, y: 8, width: 10, height: 10, ...style('blue') })),
    { type: 'rectangle', x: 5, y: 40, width: 180, height: 66, strokeColor: 'transparent', backgroundColor: 'transparent', label: { text: 'Web 前端', fontSize: 18, strokeColor: INK } },
  ], 'browser web 客户端 client'),
  shape('移动端', [
    { type: 'rectangle', x: 0, y: 0, width: 84, height: 140, ...style('teal'), roundness: { type: 3 } },
    line([[0, 0], [24, 0]], 30, 128, { strokeColor: getPalette('teal').stroke }),
    { type: 'rectangle', x: 4, y: 40, width: 76, height: 50, strokeColor: 'transparent', backgroundColor: 'transparent', label: { text: 'App', fontSize: 18, strokeColor: INK } },
  ], 'mobile app 手机 客户端'),
  shape('用户', actor('用户'), 'user actor'),
  shape('定时任务 / Worker', [box('定时任务\nWorker', 170, 70, 'teal', { strokeStyle: 'dashed', roundness: { type: 3 } })], 'cron job worker 异步'),
  shape('第三方系统', [box('第三方系统\n外部依赖', 170, 70, 'slate', { roundness: { type: 3 } })], 'external third party'),
  shape('分组边界', zone('服务分组', 'blue'), 'group 分层 集群'),
  shape('网络区域', zone('VPC / 内网', 'green'), 'vpc subnet 子网 网络'),
  shape('三层架构骨架', [
    ...['接入层', '服务层', '数据层'].flatMap((t, i) =>
      zone(t, (['purple', 'blue', 'green'] as PaletteKey[])[i], 560, 120, false).map((e) => ({ ...e, y: e.y + i * 140 })),
    ),
  ], 'layer 分层 layered'),
  shape('同步调用', [arrow(null, 'arrow', label('HTTP / RPC'))], 'sync call http rpc'),
  shape('异步消息', [arrow(null, 'arrow', { strokeStyle: 'dashed', ...label('异步事件') })], 'async event'),
  shape('双向通信', [arrow('arrow', 'arrow', label('WebSocket'))], 'bidirectional websocket'),
]

const lifeline = (t: string): Sk[] => [box(t, 130, 46, 'blue'), line([[0, 0], [0, 260]], 65, 46, { strokeStyle: 'dashed' })]

export const UML_BASICS: BasicShape[] = [
  shape('类', compartments('ClassName', [['- id: Long', '- name: String'], ['+ getId(): Long', '+ save(): void']], 'blue'), 'class 类图'),
  shape('抽象类', compartments('«abstract»\nAbstractClass', [['# field: Type'], ['+ doWork(): void']], 'purple'), 'abstract class 类图'),
  shape('接口', compartments('«interface»\nRepository', [['+ find(id): T', '+ save(t: T): void']], 'teal'), 'interface 类图'),
  shape('枚举', compartments('«enumeration»\nStatus', [['PENDING', 'ACTIVE', 'CLOSED']], 'amber', 190), 'enum 类图'),
  shape('对象', compartments('order: Order', [['id = 1001', 'status = PAID']], 'slate', 190), 'object 对象图'),
  shape('包', [
    { type: 'rectangle', x: 0, y: 0, width: 90, height: 26, ...style('slate') },
    { type: 'rectangle', x: 0, y: 26, width: 220, height: 120, ...style('slate'), label: { text: 'package', fontSize: 18, strokeColor: INK } },
  ], 'package 包图'),
  shape('关联', [arrow(null, null, label('1     *'))], 'association 关系'),
  shape('单向关联', [arrow(null, 'arrow')], 'directed association 关系'),
  shape('继承（泛化）', [arrow(null, 'triangle_outline')], 'extends inheritance generalization 关系'),
  shape('实现', [arrow(null, 'triangle_outline', { strokeStyle: 'dashed' })], 'implements realization 关系'),
  shape('依赖', [arrow(null, 'arrow', { strokeStyle: 'dashed' })], 'dependency 关系'),
  shape('聚合', [arrow('diamond_outline', null)], 'aggregation 关系'),
  shape('组合', [arrow('diamond', null)], 'composition 关系'),
  shape('参与者', actor('角色'), 'actor 用例图'),
  shape('用例', [{ type: 'ellipse', x: 0, y: 0, width: 180, height: 80, ...style('blue'), label: { text: '用例名称', fontSize: 18, strokeColor: INK } }], 'use case 用例图'),
  shape('系统边界', zone('系统名称', 'slate', 320, 360, false), 'system boundary 用例图'),
  shape('包含 «include»', [arrow(null, 'arrow', { strokeStyle: 'dashed', ...label('«include»') })], 'include 用例图'),
  shape('扩展 «extend»', [arrow(null, 'arrow', { strokeStyle: 'dashed', ...label('«extend»') })], 'extend 用例图'),
  shape('生命线', lifeline('对象'), 'lifeline 时序图 顺序图 sequence'),
  shape('激活条', [{ type: 'rectangle', x: 0, y: 0, width: 16, height: 110, ...style('amber') }], 'activation 时序图 sequence'),
  shape('同步消息', [arrow(null, 'triangle', label('request()'))], 'message 时序图 sequence'),
  shape('异步消息', [arrow(null, 'arrow', label('notify()'))], 'async message 时序图 sequence'),
  shape('返回消息', [arrow('arrow', null, { strokeStyle: 'dashed', ...label('result') })], 'return 时序图 sequence'),
  shape('组合片段 alt', [
    { type: 'rectangle', x: 0, y: 0, width: 360, height: 200, strokeColor: INK, backgroundColor: 'transparent' },
    line([[0, 26], [52, 26], [66, 12], [66, 0]]),
    text('alt', 14, 3, 16),
    text('[条件成立]', 84, 6, 16),
    line([[0, 0], [360, 0]], 0, 104, { strokeStyle: 'dashed' }),
    text('[否则]', 14, 112, 16),
  ], 'alt opt loop fragment 时序图 sequence'),
  shape('初始状态', [{ type: 'ellipse', x: 0, y: 0, width: 26, height: 26, strokeColor: INK, backgroundColor: INK, fillStyle: 'solid' }], 'initial 状态图 活动图'),
  shape('终止状态', [
    { type: 'ellipse', x: 0, y: 0, width: 32, height: 32, strokeColor: INK },
    { type: 'ellipse', x: 7, y: 7, width: 18, height: 18, strokeColor: INK, backgroundColor: INK, fillStyle: 'solid' },
  ], 'final 状态图 活动图'),
  shape('状态', [box('状态', 150, 60, 'green', { roundness: { type: 3 } })], 'state 状态图'),
  shape('状态转移', [arrow(null, 'arrow', label('事件 [条件]'))], 'transition 状态图'),
  shape('注释', [
    line([[0, 0], [140, 0], [160, 20], [160, 70], [0, 70], [0, 0]], 0, 0, { ...style('amber') }),
    line([[0, 0], [0, 20], [20, 20]], 140, 0, { strokeColor: getPalette('amber').stroke }),
    text('注释说明', 14, 26, 16),
  ], 'note comment'),
  shape('ER 实体表', compartments('table_name', [['PK id: bigint', 'FK user_id: bigint', 'created_at: timestamp']], 'green', 230), 'er entity table 数据库 表'),
  shape('ER 一对一', [arrow('crowfoot_one', 'crowfoot_one')], 'er one to one 1:1 关系'),
  shape('ER 一对多', [arrow('crowfoot_one', 'crowfoot_many')], 'er one to many 1:n 关系'),
  shape('ER 一对一或多', [arrow('crowfoot_one', 'crowfoot_one_or_many')], 'er one or many 关系'),
  shape('ER 多对多', [arrow('crowfoot_many', 'crowfoot_many')], 'er many to many n:m 关系'),
]

const polygon = (points: number[][], t: string, p: PaletteKey, tx: number, ty: number): Sk[] => [line([...points, points[0]], 0, 0, style(p)), text(t, tx, ty, 18)]

export const FLOW_BASICS: BasicShape[] = [
  shape('开始', [box('开始', 130, 50, 'green', { type: 'ellipse' })], 'start begin'),
  shape('结束', [box('结束', 130, 50, 'rose', { type: 'ellipse' })], 'end stop'),
  shape('处理步骤', [box('处理步骤', 160, 60, 'blue')], 'process step'),
  shape('判断', [{ type: 'diamond', x: 0, y: 0, width: 190, height: 110, ...style('amber'), label: { text: '是否通过？', fontSize: 18, strokeColor: INK } }], 'decision if 条件 分支'),
  shape('输入 / 输出', polygon([[26, 0], [186, 0], [160, 60], [0, 60]], '输入 / 输出', 'teal', 48, 19), 'input output io data'),
  shape('子流程', [
    { type: 'rectangle', x: 0, y: 0, width: 180, height: 60, ...style('blue') },
    line([[0, 0], [0, 60]], 14, 0, { strokeColor: getPalette('blue').stroke }),
    line([[0, 0], [0, 60]], 166, 0, { strokeColor: getPalette('blue').stroke }),
    { type: 'rectangle', x: 18, y: 4, width: 144, height: 52, strokeColor: 'transparent', backgroundColor: 'transparent', label: { text: '子流程', fontSize: 18, strokeColor: INK } },
  ], 'subprocess predefined'),
  shape('人工操作', polygon([[0, 0], [180, 0], [154, 60], [26, 60]], '人工操作', 'purple', 54, 19), 'manual'),
  shape('准备', polygon([[26, 0], [154, 0], [180, 30], [154, 60], [26, 60], [0, 30]], '准备', 'slate', 72, 19), 'preparation init'),
  shape('连接点', [box('A', 46, 46, 'slate', { type: 'ellipse' })], 'connector'),
  shape('数据存储', cylinder('数据存储', 'green'), 'database storage'),
  shape('流程线', [arrow(null, 'arrow')], 'flow arrow 箭头'),
  shape('是', [arrow(null, 'arrow', label('是'))], 'yes 分支 箭头'),
  shape('否', [arrow(null, 'arrow', label('否'))], 'no 分支 箭头'),
  shape('判断分支骨架', [
    { id: 'd', type: 'diamond', x: 0, y: 0, width: 190, height: 110, ...style('amber'), label: { text: '条件？', fontSize: 18, strokeColor: INK } },
    { ...box('处理 A', 150, 60, 'blue'), id: 'a', x: 290, y: 25 },
    { ...box('处理 B', 150, 60, 'rose'), id: 'b', x: 20, y: 200 },
    { type: 'arrow', x: 196, y: 55, points: [[0, 0], [88, 0]], strokeColor: INK, start: { id: 'd' }, end: { id: 'a' }, ...label('是') },
    { type: 'arrow', x: 95, y: 116, points: [[0, 0], [0, 78]], strokeColor: INK, start: { id: 'd' }, end: { id: 'b' }, ...label('否') },
  ], 'decision branch if else'),
  shape('横向泳道', [
    ...['用户', '服务端', '审核'].flatMap((t, i) => [
      { type: 'rectangle', x: 0, y: i * 120, width: 620, height: 120, ...style((['blue', 'teal', 'purple'] as PaletteKey[])[i]), opacity: 60 },
      { ...box(t, 90, 120, (['blue', 'teal', 'purple'] as PaletteKey[])[i]), y: i * 120 },
    ]),
  ], 'swimlane 泳道 跨职能'),
]
