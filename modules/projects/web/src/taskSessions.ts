/** 看板当前挂载期间的编辑会话。尚未提交的表单只存在于各自组件中，提交期间的本机加密副本由任务草稿入口管理。 */
import type { Task, TaskInput } from './api'

/** 每次打开都创建独立对象。即使任务 ID 相同，旧请求也不能关闭重新打开的窗口。 */
export type TaskSession = { task?: Task; initial?: Partial<TaskInput> }
export type Sessions = { current?: TaskSession; pending?: TaskSession; kept: TaskSession[] }
export type EditorAction =
  | { type: 'open'; target: TaskSession }
  | { type: 'cancel' }
  | { type: 'keep' | 'close'; source: TaskSession }

/**
 * 根据 state（Sessions，看板内会话）与 action（EditorAction，打开、取消、保留或关闭）
 * 返回下一份 Sessions，不抛异常。保留草稿时复用原编辑实例，避免把新提醒内容混入旧草稿。
 */
export function changeSession(state: Sessions, action: EditorAction): Sessions {
  const { current, pending, kept } = state
  if (action.type === 'cancel') return { current, kept }
  if (action.type === 'open') {
    const request = action.target
    if (current && current.task?.id === request.task?.id) return { current, kept }
    const target = kept.find((s) => s.task?.id === request.task?.id) ?? request
    if (current) return { current, pending: target, kept }
    return { current: target, kept: kept.filter((s) => s !== target) }
  }
  // 已切走的保存回执只移除自己的后台实例。当前窗口及指向其他任务的切换请求保持原样。
  if (action.source !== current) {
    return { current, pending: pending === action.source ? undefined : pending, kept: kept.filter((s) => s !== action.source) }
  }
  const rest = kept.filter((s) => s !== pending)
  if (action.type === 'keep') rest.push(current)
  return { current: pending, kept: rest }
}
