import { openLink, type UiLink } from '../../shell/live'
import { todoApi, type DailyPlanItem } from './api'

/** Pages a plan item opens when its source kind names no specific entry. */
const SOURCE_MODULE: Record<string, UiLink> = {
  goal_new: { module: 'schedule', tab: 'goals' },
  practice: { module: 'practice', tab: 'review' },
  codelab: { module: 'codelab' },
  collect: { module: 'collect' },
  rss: { module: 'rss', tab: 'later' },
  weekly: { module: 'notes' },
}

/** The exact entry a learning / reading / weekly item refers to (source_id is validated by the planner). */
function sourceEntryLink(item: DailyPlanItem): UiLink | undefined {
  const id = item.source_id
  if (!id) return undefined
  switch (item.source_kind) {
    case 'practice':
      return { module: 'practice', tab: 'problems', ref: 'problem:' + id }
    case 'codelab':
      return { module: 'codelab', tab: 'repos', ref: 'repo:' + id }
    case 'collect':
      return { module: 'collect', tab: 'item/' + encodeURIComponent(id) }
    case 'rss':
      return { module: 'rss', tab: 'all/' + id }
    case 'weekly':
      return { module: 'notes', ref: id }
  }
  return undefined
}

/** Whether clicking a plan item leads somewhere. */
export function planItemHasTarget(item: DailyPlanItem): boolean {
  if (item.source_kind === 'project_task' && item.source_id) return true
  if (item.todo_id || (item.source_kind === 'todo' && item.source_id)) return true
  return !!item.goal_id || !!SOURCE_MODULE[item.source_kind]
}

/**
 * Opens what a daily plan item refers to: the project task, the existing todo, the exact practice problem / codelab
 * repo / collect item / article / weekly report it was drawn from (or that module's page when the planner had no
 * single entry), else the todo it was adopted as, else the goal list.
 */
export async function openPlanItem(item: DailyPlanItem): Promise<void> {
  if (item.source_kind === 'project_task' && item.source_id) {
    const tasks = await todoApi.projectTasks({ status: 'all' })
    const tk = tasks.find((t) => t.id === item.source_id)
    if (tk) {
      openLink({ module: 'projects', tab: tk.project_id, ref: 'task:' + tk.id })
      return
    }
  }
  // Learning / reading / weekly items open their source even once adopted as a todo (e.g. the card review queue).
  const entry = sourceEntryLink(item) || (item.source_kind !== 'goal_new' ? SOURCE_MODULE[item.source_kind] : undefined)
  if (entry) {
    openLink(entry)
    return
  }
  const todoId = item.todo_id || (item.source_kind === 'todo' ? item.source_id : '')
  if (todoId) {
    openLink({ module: 'schedule', tab: 'today', ref: 'todo:' + todoId })
    return
  }
  const link = SOURCE_MODULE[item.source_kind] || (item.goal_id ? SOURCE_MODULE.goal_new : undefined)
  if (link) openLink(link)
}
