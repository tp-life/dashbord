// 章节任务的本机协议。目录不含原文，用户打开单个任务详情才取回选定范围，未确认的编辑不会进入同步。
import { api } from './runtime'
import type { Item, Source } from './materials'
import type { Attachment, Goal } from './GoalsView'

export const modes = { quick: '快速了解', study: '系统学习', deep: '深度研究' }
export const jobStates = { queued: '排队中', running: '运行中', paused: '已暂停', waiting: '等待核对', failed: '执行失败', ready: '待确认' }
export type Mode = keyof typeof modes
export type Part = {
  key: string; title: string; bytes: number; line: number; text: string; reused: boolean
  result?: { summary: string; points: string[] | null; concept?: string; exercise?: string; question?: string
    prerequisite?: string; contrast?: string; principle?: string; project?: string }
}
export type ChapterJob = {
  id: string; material: string; title: string; source: Source; mode: Mode; state: keyof typeof jobStates
  reason?: string; total: number; done: number; reused: number; template: string; scope: string
  control: number; digest: string; priority: boolean; bytes: number; expires: number; parts?: Part[]
}
export type ReviewContext = {
  items: Item[]; concepts?: { id: string; names: string[] }[]
  draft: (goal: Goal, refs: Attachment[]) => void; reload: () => void
}
export const chapterPath = '/api/practice/materials/chapters'

/** chapterCommand 接收任务控制或预览字段，返回本机工作台的任务响应。失败由调用方保留输入，禁止自动重发。 */
export function chapterCommand(data: object) {
  return api<ChapterJob>(chapterPath, { method: 'POST', body: JSON.stringify(data) })
}

/** sameSource 接收任务和最新资料，返回能否使用当前资料交付结果。避免把书目进度变化当成换版，所有定位字段均须相同，无异常。 */
export function sameSource(job: ChapterJob, item?: Item): item is Item {
  return item?.status === 'active' && job.material === item.material && job.template === 'extract-v1' &&
    job.scope === 'local-text' && (Object.keys({ ...job.source, ...item.value.source }) as (keyof Source)[]).every(k => job.source[k] === item.value.source[k])
}
