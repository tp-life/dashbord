/** 本机提交列表的增量分支图。每页只延续上页的末行，筛选时不把未展示的父提交当成待展开分支。 */
import type { Commit } from './api'

/** 一个提交所在的轨道、上方进入的提交号、下方等待的父提交号及其轨道。fresh 表示没有已显示的子节点。 */
export interface GraphRow {
  lane: number
  above: (string | null)[]
  below: (string | null)[]
  parentLanes: number[]
  fresh: boolean
}

export const COMMIT_PAGE = 100
export const GRAPH_COLORS = ['#3b82f6', '#10b981', '#f59e0b', '#ef4444', '#8b5cf6', '#06b6d4', '#ec4899', '#84cc16']

/** 接收 commits（本页提交）和 prior（上页末尾等待的父提交），返回本页各行布局。
 * 同一提交收到多条分支时只保留最左一条，首个父节点沿原轨道继续。轨道过多时返回空数组，改用提交号避免挤掉标题。
 */
export function layoutGraph(commits: Commit[], prior: GraphRow['below'] = []): GraphRow[] {
  const lanes = prior.slice()
  const rows: GraphRow[] = []
  for (const c of commits) {
    let lane = lanes.indexOf(c.sha)
    const fresh = lane < 0
    if (fresh) {
      lane = lanes.indexOf(null)
      if (lane < 0) lane = lanes.length
      lanes[lane] = c.sha
    }
    const above = lanes.slice()
    for (let i = 0; i < lanes.length; i++) if (i !== lane && lanes[i] === c.sha) lanes[i] = null
    const parentLanes: number[] = []
    for (const [index, parent] of c.parents.entries()) {
      let target = index === 0 ? lane : lanes.indexOf(parent)
      if (target < 0) target = lanes.indexOf(null)
      if (target < 0) target = lanes.length
      lanes[target] = parent
      parentLanes.push(target)
      // 大量独立引用或超多父节点可能令每行都复制巨型数组。整张图统一退回短号，避免截断后画出错误连线。
      if (lanes.length > 16) return []
    }
    if (!c.parents.length) lanes[lane] = null
    while (lanes.length && lanes[lanes.length - 1] === null) lanes.pop()
    rows.push({ lane, above, below: lanes.slice(), parentLanes, fresh })
  }
  return rows
}

/** 已加载的完整页共享旧数组，只有最后一页可以不足一百条。筛选或图太宽时以短号代替轨道。 */
export interface CommitFeed {
  pages: { items: Commit[]; graph: GraphRow[] }[]
  count: number
  next?: string
  lanes: number
  simple: boolean
}

/** 接收前序 feed（首页为空）、新页 page 和 filtered（是否筛选），返回合并后的列表，无副作用。
 * 使用固定分页直接定位可见行，服务端非末页数量错误时拒绝破坏索引。
 */
export function appendCommits(feed: CommitFeed | null, page: { items: Commit[]; next?: string }, filtered: boolean): CommitFeed {
  const old = feed?.pages ?? []
  if (page.items.length > COMMIT_PAGE || (page.next && page.items.length !== COMMIT_PAGE)) {
    throw new Error('提交分页不完整，请重新加载')
  }
  const prior = old.at(-1)?.graph.at(-1)?.below
  const graph = filtered || feed?.simple ? [] : layoutGraph(page.items, prior)
  let lanes = feed?.lanes ?? 1
  for (const row of graph) lanes = Math.max(lanes, row.above.length, row.below.length)
  return {
    pages: [...old, { items: page.items, graph }],
    count: (feed?.count ?? 0) + page.items.length,
    next: page.next,
    lanes,
    simple: filtered || !!feed?.simple || graph.length !== page.items.length,
  }
}
