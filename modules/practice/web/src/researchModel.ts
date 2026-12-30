/** 学习侧的研究任务与一次性分析消息。调用候选、历史提交列表和仓库目录只留在页面。 */
import { api } from './runtime'

export const studyPath = '/api/practice/research'
export type Position = { file: string; symbol: string }
export type Step = { file?: string; symbol: string; line?: number; flow?: string; link?: 'static' | 'dynamic' | 'manual' }
export type ResearchTask = { title: string; goal?: string; steps: Step[]; notes?: string; repo?: string; head?: string; base?: string }
export type ResearchEvent = { id: string; root: string; at: number; kind: string; text?: string; witness?: string; order?: string[]; task?: ResearchTask }
export type StudyRecord = { id: string; at: number; task: ResearchTask; history: ResearchEvent[] | null; visibility: string; archived: boolean }
export type ResearchBoard = { scope: string; available: boolean; items: Record<string, StudyRecord>; missing: boolean }
export type SubmitResearch = (command: { kind: string; root?: string; visibility?: string; task?: ResearchTask; order?: string[]; text?: string; witness?: string }) => Promise<ResearchEvent | undefined>
export type ResearchGoal = { id: string; goal: { title: string; status: string } }
export type Point = Position & { readable: boolean; line: number; calls: string[] | null; unknown: string[] | null; truncated: boolean; change?: string; before?: number; prior?: string[] | null }
export type Analysis = { head: string; versions: string[]; steps: Point[] | null }
export const relations = { static: '静态同名候选', dynamic: '动态分派待核对', manual: '手动连接，未解析' }

/** inspect 接收工作区、任务中的可公开定位、取消信号，异步返回本机核对结果。接口无权传递学习者笔记，版本变化或缺权限时抛错。 */
export function inspect(scope: string, task: Partial<ResearchTask>, signal: AbortSignal) {
  const { repo, head, base, steps } = task
  return api<Analysis>(studyPath + '/trace', { method: 'POST', headers: { 'X-Practice-Scope': scope }, signal, timeoutMs: 9000,
    body: JSON.stringify({ repo, head, base, steps: steps?.map(s => ({ file: s.file, symbol: s.symbol })) ?? [] }) })
}

/** pathScore 接收固定路径和独立作答，返回逐位置核对数。保留递归产生的重复节点，缺失或多写同样影响核对，不能据此推断语义正确。 */
export function pathScore(steps: Step[], answer: string[]) {
  const matched = steps.filter((s, i) => s.symbol === answer[i]).length
  const total = Math.max(steps.length, answer.length)
  return { matched, total, exact: matched === total }
}
