/** 计划进度只读当前活动任务与可见目标。筛选、取消、回收及改派均触发重算，结果不写入同步或备份。 */
import type { Milestone, Task } from './api'

type WorkItem = Pick<Task, 'id' | 'project_id' | 'status' | 'end_reason' | 'milestone_id' | 'work' | 'parent_unavailable'>
type Goal = Pick<Milestone, 'id' | 'project_id' | 'title' | 'weight' | 'done'>

/** 接收 rows（已筛选且未回收的任务数组），返回按稳定 ID 去重后的有效工作项，无异常。
 * 先明确范围再排除父级。子项可以跨迭代或目标，只有在当前范围内仍有效的子项才替代父任务。
 * 缺失、跨项目或离线成环的引用不能吞掉本应单计的工作，检查项不进入任务集合。 */
export function effectiveTasks(rows: readonly WorkItem[]) {
  const active = new Map<string, WorkItem>()
  for (const task of rows) {
    if (!task.end_reason) active.set(task.id, task)
  }
  const parents = new Set<string>()
  for (const item of active.values()) {
    const id = item.work?.parent_task_id
    if (!id || item.parent_unavailable || id === item.id) continue
    const parent = active.get(id)
    if (parent && parent.project_id === item.project_id && !parent.work?.parent_task_id) parents.add(id)
  }
  for (const id of parents) active.delete(id)
  return [...active.values()]
}

/** 接收 rows（活动任务）及 milestones（当前范围目标），返回三种进度的原始分子、分母及覆盖明细，无异常。
 * 按范围去重后再按目标分组。权重只乘目标内的件数比例，最后展示时才舍入。验收只计目标开关。 */
export function planProgress(rows: readonly WorkItem[], milestones: readonly Goal[]) {
  const items = effectiveTasks(rows)
  const goals = new Map(milestones.map(goal => [goal.id, { ...goal, weight: goal.weight ?? 1, total: 0, finished: 0 }]))
  let done = 0, estimated = 0, points = 0, donePoints = 0, unassigned = 0
  for (const item of items) {
    const finished = item.status === 'done'
    if (finished) done++
    const estimate = item.work?.estimate ?? 0
    if (estimate > 0) {
      estimated++
      points += estimate
      if (finished) donePoints += estimate
    }
    const goal = goals.get(item.milestone_id)
    if (!goal || goal.project_id !== item.project_id) {
      unassigned++
      continue
    }
    goal.total++
    if (finished) goal.finished++
  }
  const empty: string[] = []
  const excluded: string[] = []
  let weighted = 0, weights = 0, delivered = 0
  for (const goal of goals.values()) {
    if (goal.done) delivered++
    if (!goal.total) empty.push(goal.title)
    else if (!goal.weight) excluded.push(goal.title)
    else {
      weighted += goal.weight * goal.finished / goal.total
      weights += goal.weight
    }
  }
  return { total: items.length, done, estimated, points, donePoints, unassigned, goals, delivered, weighted, weights, empty, excluded }
}

/** 接收 numerator、denominator（数值分子、分母），返回百分比文字或空值，无异常。
 * 空分母交给界面解释。接近完成但尚有余量时避免提前显示全部完成。 */
export function progressPercent(numerator: number, denominator: number) {
  if (!denominator) return null
  const percent = Math.round(numerator * 1000 / denominator) / 10
  if (percent === 100 && numerator < denominator) return '>99.9%'
  if (percent === 0 && numerator > 0) return '<0.1%'
  return percent + '%'
}
