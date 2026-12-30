/** 当前任务页面挂载期间的编辑会话。尚未提交的表单只存在于各自组件中，提交期间的本机加密副本由任务草稿入口管理。 */
import type { Task, TaskInput } from './api'

/** 每次打开都创建独立对象。即使任务 ID 相同，旧请求也不能关闭重新打开的窗口。 */
export type TaskSession = { projectId: string; revision: string; task?: Task; initial?: Partial<TaskInput> }

/** 接收 task（含项目和任务标识的对象），返回复合定位键。编码成数组避免分隔符或跨项目同号造成冲突，无异常。 */
export function taskKey(task: Pick<Task, 'project_id' | 'id'>): string {
  return JSON.stringify([task.project_id, task.id])
}

/** 接收两个 TaskSession，返回是否对应同一表单目标。重新定位已有草稿须保留原始版本，写入时由服务端检查冲突。 */
function sameEditor(left: TaskSession, right: TaskSession): boolean {
  return left.projectId === right.projectId && left.task?.id === right.task?.id
}

/** 接收原始可见顺序 order（复合键数组）、打开位置 index 与当前可见键集合 visible。
 * 返回原任务或距离最近的仍可见任务，等距优先下一项。原列表全失效时返回 undefined，避免把新插入的任务当作原邻居。 */
export function taskReturnKey(order: string[], index: number, visible: ReadonlySet<string>): string | undefined {
  if (index < 0 || index >= order.length) return
  if (visible.has(order[index])) return order[index]
  for (let gap = 1; index + gap < order.length || index >= gap; gap++) {
    if (index + gap < order.length && visible.has(order[index + gap])) return order[index + gap]
    if (index >= gap && visible.has(order[index - gap])) return order[index - gap]
  }
}

export type Sessions = { current?: TaskSession; pending?: TaskSession; kept: TaskSession[] }
export type EditorAction =
  | { type: 'open'; target: TaskSession }
  | { type: 'cancel' }
  | { type: 'reset' }
  | { type: 'keep' | 'close'; source: TaskSession }

/**
 * 根据 state（Sessions，看板内会话）与 action（EditorAction，打开、取消、保留或关闭）
 * 返回下一份 Sessions，不抛异常。保留草稿时复用原编辑实例，避免把新提醒内容混入旧草稿。
 */
export function changeSession(state: Sessions, action: EditorAction): Sessions {
  const { current, pending, kept } = state
  if (action.type === 'reset') return { kept: [] }
  if (action.type === 'cancel') return { current, kept }
  if (action.type === 'open') {
    const request = action.target
    if (current && sameEditor(current, request)) return { current, kept }
    const target = kept.find((s) => sameEditor(s, request)) ?? request
    if (current) return { current, pending: target, kept }
    return { current: target, kept: kept.filter((s) => s !== target) }
  }
  // 已切走的保存回执只移除自己的后台实例。当前窗口及指向其他任务的切换请求保持原样。
  if (action.source !== current) {
    // 过期的保留回调不能删除已藏起的草稿。只有对应会话的完成回执允许清掉它。
    if (action.type === 'keep' || !kept.includes(action.source)) return state
    return { current, pending: pending === action.source ? undefined : pending, kept: kept.filter((s) => s !== action.source) }
  }
  const rest = kept.filter((s) => s !== pending)
  if (action.type === 'keep') rest.push(current)
  return { current: pending, kept: rest }
}
