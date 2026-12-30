/** 看板拖放仅表达一张卡片相对锚点的位置，完整列顺序由项目所有者在写入时核对。 */
import type { Task, TaskStatus } from './api'

/** 接收 point（视口指针坐标）、rect（当前挂载区域边界）、zone（列边或卡片下标）和 length（可见列长度）。
 * 返回落点间隙与指示线方向。原生滚动后旧事件可能落在新卡片、列间空白或虚拟占位上，失效位置不推断为列尾，无异常。
 */
export function boardGap(point: { clientX: number; clientY: number }, rect: Pick<DOMRect, 'left' | 'right' | 'top' | 'bottom'>,
  zone: { boardEdge?: string; boardIndex?: string }, length: number) {
  const { clientX: x, clientY: y } = point
  if (!(x >= rect.left && x < rect.right && y >= rect.top && y < rect.bottom)) return
  if (zone.boardEdge === 'head') return { gap: 0, side: 'after' }
  if (zone.boardEdge === 'tail') return { gap: length, side: 'before' }
  if (zone.boardEdge !== undefined || !zone.boardIndex || !/^\d+$/.test(zone.boardIndex)) return
  const index = Number(zone.boardIndex)
  if (!Number.isSafeInteger(index) || index >= length) return
  return y < (rect.top + rect.bottom) / 2 ? { gap: index, side: 'before' } : { gap: index + 1, side: 'after' }
}

/**
 * 从 moving（拖动开始时的 Task）、to（TaskStatus）、visible（目标列可见 Task 数组）
 * 和 gap（number，原列中的间隙）、columns（可选的起止列 ID）生成移动请求。原地释放返回 null，不抛异常。
 * 同列向下移动要扣掉原卡片，避免移除后落点再向后偏一位。
 */
export function positionForDrop(moving: Task, to: TaskStatus, visible: Task[], gap: number, columns?: { from_column: string; to_column: string }) {
  if (!Number.isSafeInteger(gap)) return null
  const index = visible.findIndex((item) => item.id === moving.id)
  const at = Math.max(0, Math.min(gap, visible.length))
  const insert = index >= 0 && index < at ? at - 1 : at
  if (index === insert) return null
  // 直接把移除原卡后的下标映射回原列。大型看板的移动菜单每次改变选择都要定位锚点，
  // 无需为此复制数千个对象引用。列尾使用前一张卡作为锚点，空列没有锚点。
  const remaining = visible.length - Number(index >= 0)
  const anchorIndex = Math.min(insert, remaining - 1)
  const anchor = visible[index >= 0 && index <= anchorIndex ? anchorIndex + 1 : anchorIndex]
  return {
    ...columns, id: moving.id, updated_at: moving.updated_at, from: moving.status, to,
    anchor_id: anchor?.id, anchor_version: anchor?.updated_at, after: !!anchor && insert === remaining,
  }
}

export type TaskPosition = NonNullable<ReturnType<typeof positionForDrop>> & { override_reason?: string }

/** 临时排序只持有本次可见快照和派生顺序。任务状态、完成时间和排序值始终由服务端计算。 */
export type BoardProjection = {
  base: Record<string, Task[]>
  rows: Record<string, Task[]>
  id: string
}

/** 接收 base（当前可见列）、project（项目标识）和 request（由原先所见间隙生成的相对位置）。
 * 返回临时展示顺序；版本过期、锚点消失、跨项目或列变更均返回空值，无异常或写入。
 * 已筛掉的任务不得成为新锚点，也不能据此推断完整列位置。复用未涉及的列，便于按段渲染。 */
export function projectMove(base: Record<string, Task[]>, project: string, request: TaskPosition): BoardProjection | undefined {
  const { from_column: from, to_column: to, id, anchor_id: anchor, anchor_version: version } = request
  if (!from || !to || !Object.hasOwn(base, from) || !Object.hasOwn(base, to) || !project || !id || !request.updated_at) return
  const source = base[from]
  const index = source.findIndex(row => row.id === id)
  const card = source[index]
  if (!card || card.project_id !== project || card.status !== request.from || card.updated_at !== request.updated_at) return
  if (from !== to && base[to].some(row => row.id === id)) return
  const remaining = source.slice()
  remaining.splice(index, 1)
  const target = from === to ? remaining : base[to].slice()
  let at = 0
  if (anchor) {
    const next = target.findIndex(row => row.id === anchor)
    if (next < 0 || !version || target[next].updated_at !== version || target[next].project_id !== project) return
    at = next + Number(request.after)
  } else if (target.length || version || request.after) {
    // 空列在确认前出现了任务，原本的「列尾」不再有唯一含义，需要用户重新选择。
    return
  }
  if (from === to && index === at) return
  target.splice(at, 0, card)
  return { base, id, rows: { ...base, [from]: remaining, [to]: target } }
}

/** 接收 visible（目标列可见任务）、moving（原卡标识）和 search（编号或标题），返回至多一百个候选及截断标识。
 * 精确编号可直达末尾的同名任务。只限制菜单的节点数量，提交仍取完整列快照中的锚点，无匹配时返回空数组。 */
export function moveOptions(visible: Task[], moving: string, search: string) {
  const query = search.trim().toLowerCase()
  const numbered = /^#\d+$/.test(query)
  const options: Task[] = []
  for (const task of visible) {
    if (task.id === moving) continue
    if (numbered ? '#' + task.number !== query : query && !task.title.toLowerCase().includes(query) && !String(task.number).includes(query)) continue
    if (options.length === 100) return { options, truncated: true }
    options.push(task)
  }
  return { options, truncated: false }
}
