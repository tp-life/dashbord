// 架构推演首版固定以天、秒、KiB 与 GiB 计量。历史只保存输入和公式版本，旧版算法不得随新版本更改。
export const parameters = {
  daily: ['日请求量', '次/天', 1, 1e15, true],
  peak: ['峰值倍率', '倍', 1, 10000, false],
  read: ['读请求占比', '%', 0, 100, false],
  hit: ['读缓存命中率', '%', 0, 100, false],
  budget: ['数据库承载上限', 'QPS', 1, 1e12, false],
  kib: ['每次写入新增', 'KiB', 0.000001, 1e9, false],
  days: ['数据保留期', '天', 1, 36500, true],
  copies: ['总副本数', '含主副本', 1, 100, true],
  price: ['存储月单价', '元/GiB', 0, 1e6, false],
} as const
export const questions = {
  scope: ['需求范围', '明确核心用户、请求类型、一致性、延迟目标和不做的事。'],
  source: ['假设与价格来源', '记录流量样本、时间窗口、地区、报价来源与日期。'],
  api: ['接口与数据模型', '列出路径、请求与响应、幂等键、索引和分区方式。'],
  domain: ['领域边界', '按业务职责划分限界上下文，写清各自独占的数据和对外能力。'],
  aggregate: ['聚合与一致性', '列出聚合根、实体、值对象和必须在同一事务维持的不变量。'],
  events: ['领域服务与协作', '哪些规则跨聚合？说明服务职责、事件版本、幂等处理与补偿策略。'],
  risk: ['单点与取舍', '哪一个节点故障会中断主路径？说明切换策略与一致性代价。'],
  surge: ['十倍流量预案', '定位先触顶的资源，写下扩容、限流和验证方法。'],
  outage: ['缓存失效预案', '如何保护数据库、降级读请求，判断缓存可以恢复？'],
  decision: ['设计结论', '对照备选方案说明选择、剩余风险，以及需要真实压测的指标。'],
} as const
export type Key = keyof typeof parameters
export type Note = keyof typeof questions
export type Inputs = Partial<Record<Key, number>>
export type Point = { x: number; y: number }
export type DesignPlan = {
  version: 1; notes: Partial<Record<Note, string>>; inputs: Inputs
  diagram: string; positions: Record<string, Point>
}
export const keys = Object.keys(parameters) as Key[]

/** valid 接收估算项和未知值，返回数值是否在业务范围内。缺项由调用处保留，非法数字不能参与计算。 */
export function valid(key: Key, value: unknown): value is number {
  const [, , min, max, integer] = parameters[key]
  return typeof value === 'number' && value >= min && value <= max && (!integer || Number.isInteger(value))
}

/** readPlan 接收可能由其他设备同步的报告字符串，返回受支持的首版方案。损坏数据与未来版本只显示原文，不按当前公式推算。 */
export function readPlan(raw: string): DesignPlan | undefined {
  try {
    const p: DesignPlan = JSON.parse(raw)
    if (p.version !== 1 || typeof p.diagram !== 'string' || p.diagram.length > 8000 ||
      [p.inputs, p.notes, p.positions].some(v => !v || typeof v !== 'object' || Array.isArray(v))) return
    for (const [key, value] of Object.entries(p.inputs)) if (!keys.includes(key as Key) || !valid(key as Key, value)) return
    for (const [key, value] of Object.entries(p.notes)) if (!Object.hasOwn(questions, key) || typeof value !== 'string') return
    for (const [id, pos] of Object.entries(p.positions)) {
      if (!/^[A-Za-z][A-Za-z0-9_]{0,23}$/.test(id) || !Number.isInteger(pos.x) || !Number.isInteger(pos.y) ||
        pos.x < 65 || pos.x > 655 || pos.y < 25 || pos.y > 415) return
    }
    return p
  } catch { return }
}

/** estimate 接收版本一的原始假设、流量系数与缓存状态，返回每秒请求、回源和容量估算。缺项只影响需要该项的结果。
 * 假定每个写请求落库一次，缓存只吸收读流量。写入为净新增，容量为保留期满后的稳态，未计索引和压缩。
 */
export function estimate(input: Inputs, scale: 1 | 10, outage: boolean) {
  const { daily, peak, read, kib, days, copies, price, budget } = input
  const hit = outage ? 0 : input.hit
  const avg = daily === undefined ? undefined : daily * scale / 86400
  const top = avg === undefined || peak === undefined ? undefined : avg * peak
  const reads = top === undefined || read === undefined ? undefined : top * read / 100
  const writes = top === undefined || read === undefined ? undefined : top * (100 - read) / 100
  const db = hit === 0 || read === 0 ? top : reads === undefined || writes === undefined || hit === undefined ? undefined : writes + reads * (100 - hit) / 100
  const capacity = daily === undefined || read === undefined || kib === undefined || days === undefined || copies === undefined ?
    undefined : daily * scale * (100 - read) / 100 * kib * days * copies / 1048576
  const cost = capacity === undefined || price === undefined ? undefined : capacity * price
  const spare = db === undefined || budget === undefined ? undefined : budget - db
  return { avg, top, reads, writes, db, spare, capacity, cost }
}

/** singlePoints 接收节点标识和有向边，返回每个候选单点移除后受影响的路径端点。
 * 逐点比较正常和缺少该节点时的可达集合。使用已访问集合终止环路，跳过故障节点自身及原本就不连通的端点。
 */
export function singlePoints(ids: string[], edges: [string, string][]) {
  /** reachable 接收起点和可选移除节点，返回剩余图从起点能到达的所有节点。画板最多十六个节点，无递归或外部调用。 */
  function reachable(start: string, removed?: string) {
    const seen = new Set([start])
    for (const current of seen) {
      for (const [a, b] of edges) if (a === current && b !== removed) seen.add(b)
    }
    return seen
  }
  const result = new Map<string, string[]>()
  for (const start of ids) {
    const normal = reachable(start)
    for (const missing of normal) {
      if (missing === start) continue
      const remaining = reachable(start, missing)
      for (const end of normal) {
        if (end === missing || remaining.has(end)) continue
        const paths = result.get(missing) || []
        paths.push(start + ' → ' + end)
        result.set(missing, paths)
      }
    }
  }
  return result
}
