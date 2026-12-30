/** 看板只投影服务端提供的配置。任务保留原列标识，晚到的配置可以自动恢复显示。 */
import type { Task, TaskStatus } from './api'

export const semanticNames = { backlog: '待规划', ready: '待开始', doing: '进行中', verify: '待验证', done: '已完成' }
export type Semantic = keyof typeof semanticNames
export type BoardColumn = { id: string; name: string; semantic: Semantic }
export type ColumnCommand = { expected: BoardColumn[]; columns: BoardColumn[]; mapping: Record<string, string>; confirm?: string }
export type ColumnReceipt = { saved: boolean; token?: string; counts: Record<string, number> }

export const legacyColumns: BoardColumn[] = [
  { id: 'todo', name: '待办', semantic: 'backlog' },
  { id: 'doing', name: '进行中', semantic: 'doing' },
  { id: 'done', name: '完成', semantic: 'done' },
]

/** 接收 column（列定义），返回旧接口使用的状态，无异常。列名与排列不参与计算。 */
export function columnStatus(column: BoardColumn): TaskStatus {
  if (column.semantic === 'done') return 'done'
  return column.semantic === 'doing' || column.semantic === 'verify' ? 'doing' : 'todo'
}

/** 接收 layout（项目列）与 task（当前任务），返回实际显示列。无同状态去向时拒绝隐藏任务。 */
export function visibleColumn(layout: BoardColumn[], task: Pick<Task, 'column_id' | 'status'>): BoardColumn {
  const compatible = layout.filter(c => (columnStatus(c) === 'done') === (task.status === 'done'))
  const candidates = compatible.filter(c => columnStatus(c) === task.status)
  const column = compatible.find(c => c.id === task.column_id) ??
    candidates.find(c => c.semantic !== 'ready' && c.semantic !== 'verify') ?? candidates[0] ?? compatible[0]
  if (!column) throw new Error('看板缺少必要的状态列，请刷新后核对')
  return column
}

/** 接收 layout（列配置）及 task（已完成任务），返回重开目标。原列失效时按同语义、默认待办的顺序回退。 */
export function reopenColumn(layout: BoardColumn[], task: Task): BoardColumn {
  const same = layout.filter(c => c.semantic === task.return_semantic && columnStatus(c) !== 'done')
  return same.find(c => c.id === task.return_column_id) ?? same[0] ?? visibleColumn(layout, { status: 'todo' })
}

/** 接收 layout（当前布局）和 tasks（筛选结果），返回按列分组的任务。相同位置用编号排序，不修改原列表。 */
export function boardRows(layout: BoardColumn[], tasks: Task[]): Record<string, Task[]> {
  const result: Record<string, Task[]> = Object.fromEntries(layout.map(c => [c.id, []]))
  for (const task of tasks) result[visibleColumn(layout, task).id].push(task)
  for (const c of layout) result[c.id].sort((a, b) => a.sort_order - b.sort_order || a.number - b.number)
  return result
}
