/** 看板拖放仅表达一张卡片相对锚点的位置，完整列顺序由项目所有者在写入时核对。 */
import type { Task, TaskStatus } from './api'

/**
 * 从 moving（拖动开始时的 Task）、to（TaskStatus）、visible（目标列可见 Task 数组）
 * 和 gap（number，原列中的间隙）生成移动请求。原地释放返回 null，不抛异常。
 * 同列向下移动要扣掉原卡片，避免移除后落点再向后偏一位。
 */
export function positionForDrop(moving: Task, to: TaskStatus, visible: Task[], gap: number) {
  const index = visible.findIndex((item) => item.id === moving.id)
  const at = Math.max(0, Math.min(gap, visible.length))
  const insert = index >= 0 && index < at ? at - 1 : at
  if (index === insert) return null
  const others = visible.filter((item) => item.id !== moving.id)
  const anchor = others[insert] ?? others[insert - 1]
  return {
    id: moving.id, updated_at: moving.updated_at, from: moving.status, to,
    anchor_id: anchor?.id, anchor_version: anchor?.updated_at, after: !!anchor && insert === others.length,
  }
}

export type TaskPosition = NonNullable<ReturnType<typeof positionForDrop>>
