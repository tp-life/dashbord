/** 任务的短期请求标识和逐项回执处理。拆解候选仅在当前页面内存，主动提交的任务表单可单独保存加密草稿。 */
import type { TaskType } from './taskTypes'
import type { DecomposedTask } from './api'

/**
 * 为一次创建意图生成 UUID 字符串，无参数。非安全来源可能不提供 randomUUID，
 * 此时用浏览器随机字节生成标准第四版 UUID。随机源不可用时抛错，不降级为标题判重。
 */
export function operationId(): string {
  if (globalThis.crypto.randomUUID) return globalThis.crypto.randomUUID()
  const bytes = globalThis.crypto.getRandomValues(new Uint8Array(16))
  bytes[6] = (bytes[6] & 15) | 64
  bytes[8] = (bytes[8] & 63) | 128
  return Array.from(bytes, (n) => n.toString(16).padStart(2, '0')).join('')
    .replace(/^(.{8})(.{4})(.{4})(.{4})(.{12})$/, '$1-$2-$3-$4-$5')
}

/** 拆解批次中的候选。编辑标题、改变勾选或手工续办均保留原始标识。 */
export type Candidate = DecomposedTask & { prerequisites: string[]; task_type: TaskType; checked: boolean; operation: string; due: string | null }

/**
 * 从 t（DecomposedTask）生成候选 Candidate。相对日期在预览时确定，避免跨午夜续办改变请求。
 * 超出日期范围或缺少随机源时抛错，由生成界面报告。
 */
export function candidate(t: DecomposedTask): Candidate {
  const date = new Date()
  date.setHours(0, 0, 0, 0)
  const days = t.suggested_due_days ?? 0
  if (days > 0) date.setDate(date.getDate() + days)
  return { ...t, prerequisites: [], task_type: 'general', checked: true, operation: operationId(), due: days > 0 ? date.toISOString() : null }
}

/**
 * 顺序提交 selected（Candidate 数组），create 为单项异步写入，ack 为已确认操作 ID 的回调。
 * 返回 Promise<void>。首个失败立即向上传递，已确认项已移出待办列表，未确认项保留原标识。
 */
export async function acceptCandidates(selected: Candidate[], create: (item: Candidate) => Promise<unknown>, ack: (operation: string) => void) {
  for (const item of selected) {
    await create(item)
    ack(item.operation)
  }
}
