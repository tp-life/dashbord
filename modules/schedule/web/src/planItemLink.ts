import { openLink, type UiLink } from './runtime'
import { todoApi, type DailyPlanItem, type PlanTarget, type WhatNowOption } from './api'

export type PlanLinkableItem = Pick<DailyPlanItem, 'title' | 'source_kind' | 'source_id' | 'targets' | 'todo_id' | 'goal_id'> & {
  description?: string
  first_step?: string
}

/** Pages a plan item opens when its source kind names no specific entry. */
const SOURCE_MODULE: Record<string, UiLink> = {
  goal_new: { module: 'schedule', tab: 'goals' },
  practice: { module: 'practice', tab: 'review' },
  codelab: { module: 'codelab', tab: 'repos' },
  collect: { module: 'collect' },
  rss: { module: 'rss', tab: 'later' },
  note: { module: 'notes' },
  weekly: { module: 'notes' },
}

const PRACTICE_PROBLEM_HINT = /(刷题|算法题|力扣|leetcode|lc\b|题目|做题|热题|hot\s*100|题单|每日一题)/i
const PRACTICE_CARD_HINT = /(记忆卡|知识卡|卡片|复习队列|闪卡)/i

function fallbackPracticeLink(item: PlanLinkableItem): UiLink {
  const text = `${item.title || ''} ${item.description || ''} ${item.first_step || ''}`
  if (PRACTICE_PROBLEM_HINT.test(text) && !PRACTICE_CARD_HINT.test(text)) {
    return { module: 'practice', tab: 'today' }
  }
  return SOURCE_MODULE.practice
}

/** Returns the deduplicated list of concrete jump targets for a plan item or WhatNow option. */
export function resolveItemTargets(item: PlanLinkableItem): PlanTarget[] {
  const seen = new Set<string>()
  const out: PlanTarget[] = []
  const add = (t: PlanTarget) => {
    const kind = (t.kind || '').trim()
    const id = (t.id || '').trim()
    if (!kind || !id) return
    const key = `${kind}\0${id}`
    if (seen.has(key)) return
    seen.add(key)
    out.push({ ...t, kind, id })
  }
  for (const t of item.targets || []) {
    if (t.kind === 'todo' && item.source_kind === 'todo') continue
    add(t)
  }
  if (
    out.length === 0 &&
    item.source_id &&
    item.source_kind &&
    item.source_kind !== 'goal_new' &&
    item.source_kind !== 'todo'
  ) {
    add({ kind: item.source_kind, id: item.source_id })
  }
  return out
}

export function targetKindLabel(kind: string): string {
  switch (kind) {
    case 'practice':
      return '刷题'
    case 'codelab':
      return '源码'
    case 'collect':
      return '收藏'
    case 'rss':
      return '文章'
    case 'note':
      return '笔记'
    case 'weekly':
      return '周报'
    case 'project_task':
      return '项目任务'
    case 'project':
      return '项目'
    case 'todo':
      return '待办'
    case 'goal':
      return '目标'
    case 'url':
      return '链接'
    default:
      return '跳转'
  }
}

export function formatTargetLabel(t: PlanTarget): string {
  if (t.label && t.label.trim()) return t.label.trim()
  switch (t.kind) {
    case 'practice':
      return t.id
    case 'weekly':
      return '查看周报'
    case 'note':
      return '打开笔记'
    case 'project_task':
      return '打开项目任务'
    case 'project':
      return '打开项目'
    case 'codelab':
      return '打开源码仓库'
    case 'collect':
      return '打开收藏'
    case 'rss':
      return '打开文章'
    case 'url':
      return t.id
    default:
      return t.id
  }
}

/** Opens one concrete PlanTarget directly in its owning module (or a new tab for external URLs). */
export async function openPlanTarget(target: PlanTarget): Promise<void> {
  const id = (target.id || '').trim()
  if (!id) return
  switch (target.kind) {
    case 'practice':
      openLink({ module: 'practice', tab: 'problem:' + id, ref: 'problem:' + id })
      return
    case 'codelab':
      openLink({ module: 'codelab', tab: 'repo:' + id, ref: 'repo:' + id })
      return
    case 'collect':
      openLink({ module: 'collect', tab: 'item/' + encodeURIComponent(id) })
      return
    case 'rss':
      openLink({ module: 'rss', tab: 'all/' + id })
      return
    case 'note':
    case 'weekly':
      openLink({ module: 'notes', tab: id, ref: id })
      return
    case 'project_task': {
      if (target.meta) {
        openLink({ module: 'projects', tab: target.meta, ref: 'task:' + id })
        return
      }
      const tasks = await todoApi.projectTasks({ status: 'all' })
      const tk = tasks.find((t) => t.id === id)
      if (tk) {
        openLink({ module: 'projects', tab: tk.project_id, ref: 'task:' + tk.id })
        return
      }
      openLink({ module: 'projects', tab: 'tasks' })
      return
    }
    case 'project':
      openLink({ module: 'projects', tab: id, ref: 'tab:plan' })
      return
    case 'todo':
      openLink({ module: 'schedule', tab: 'today', ref: 'todo:' + id })
      return
    case 'goal':
      openLink({ module: 'schedule', tab: 'goals' })
      return
    case 'url':
      window.open(id, '_blank', 'noopener,noreferrer')
      return
  }
}

/** Whether clicking a plan item or WhatNow option leads somewhere. */
export function planItemHasTarget(item: PlanLinkableItem | WhatNowOption): boolean {
  if (resolveItemTargets(item).length > 0) return true
  if (item.source_kind === 'project_task' && item.source_id) return true
  if (item.todo_id || (item.source_kind === 'todo' && item.source_id)) return true
  return !!item.goal_id || !!SOURCE_MODULE[item.source_kind]
}

/**
 * Opens what a daily plan item (or WhatNow option) refers to:
 * 1) If concrete targets exist (single or multi-problem / multi-article / linked note/task/URL),
 *    opens the first unfinished target (or first target if all are done).
 * 2) Otherwise opens the source module page (choosing practice/today vs practice/review smartly).
 * 3) Otherwise opens the adopted/source todo or the goal list.
 */
export async function openPlanItem(item: PlanLinkableItem | WhatNowOption): Promise<void> {
  const targets = resolveItemTargets(item)
  if (targets.length > 0) {
    const next = targets.find((t) => !t.done) || targets[0]
    await openPlanTarget(next)
    return
  }
  if (item.source_kind === 'project_task' && item.source_id) {
    await openPlanTarget({ kind: 'project_task', id: item.source_id })
    return
  }
  if (item.source_kind === 'practice') {
    openLink(fallbackPracticeLink(item))
    return
  }
  const modLink = item.source_kind !== 'goal_new' ? SOURCE_MODULE[item.source_kind] : undefined
  if (modLink) {
    openLink(modLink)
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
