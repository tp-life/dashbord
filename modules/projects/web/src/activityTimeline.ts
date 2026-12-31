/** 项目时间线的纯内存归并。每个来源单独核权和分页，页面历史仅保留定位信息，不包含标题。 */
export const labels = {
  task: '任务', plan: '本机计划变更', requirement: '需求', note: '笔记', commit: '任务提交',
  issue: '议题关联', review: '评审关联', development: '研发关联', run: '本机工作流', script: '脚本与本地 CI', receipt: '本机发布回执', release: '发布计划',
}
export type Source = keyof typeof labels
type Entry = { id: string; project?: string; name?: string; task?: string; milestone?: string; title: string; at?: string }
export type Selection = { source: Source; item: Entry }
export type Page = { request_id?: string; project_id?: string; source?: Source; scope?: string; items: Entry[]; next?: string; after?: string[] }
export type Pages = Partial<Record<Source, Page | null>>
/** 空字符串从来源首页读取。未登记的来源已经读完或由用户明确跳过，不保留它的任何旧结果。 */
export type Positions = Partial<Record<Source, string>>

/** 接收 page（单来源回执）、source（来源）、project 与 scope（项目及范围）、cursor（本页起点）及 range（可选的起止时间字符串）与 request（本次请求号，离线投影可省略）。
 * 返回可展示的页或空值。拒绝跨项目行、损坏的时间及不前进的游标，不能用部分有效行推断被拒绝范围的数量。
 * 旧服务没有逐项游标时允许阅读，由统一翻页逻辑判断能否继续，项目组成员与笔记后代仍由服务端核权。
 */
export function checkedActivityPage<T extends Page>(page: T, source: Source, project: string, scope: string, cursor: string,
  range?: { from?: string; to?: string }, request?: string): T | null {
  // 空页和只含笔记的页没有逐行项目编号，必须在读取行之前核对查询归属。
  if (request !== undefined && (!request || page?.request_id !== request || page.project_id !== project ||
      page.source !== source || page.scope !== scope)) return null
  if (!Array.isArray(page?.items) || page.items.length > 20) return null
  // 归并翻页只推进已经展示的连续前缀。来源逆序或重复会使页尾游标越过未展示的事实，整页交给用户重读。
  const seen = new Set<string>()
  let previous: string | undefined
  for (const item of page.items) {
    if (typeof item?.id !== 'string' || !item.id.trim() || typeof item.title !== 'string') return null
    if (source === 'note' ? item.project || item.name || item.task || item.milestone
      : typeof item.project !== 'string' || !item.project.trim() || (scope === 'project' && item.project !== project)) return null
    if (source === 'release' ? item.at != null : typeof item.at !== 'string' || !Number.isFinite(Date.parse(item.at))) return null
    const key = JSON.stringify([item.project, item.id])
    if (seen.has(key)) return null
    seen.add(key)
    if (item.at && ((previous && compareActivityTime(previous, item.at) < 0) ||
        (range?.from && compareActivityTime(item.at, range.from) < 0) ||
        (range?.to && compareActivityTime(item.at, range.to) >= 0))) return null
    previous = item.at
  }
  if (page.next != null && (typeof page.next !== 'string' || !page.next || page.next === cursor || !page.items.length)) return null
  if (page.after != null && (!Array.isArray(page.after) || page.after.length !== page.items.length ||
    page.after.some(value => typeof value !== 'string' || !value || value === cursor) ||
    new Set(page.after).size !== page.after.length || (page.next && page.next !== page.after[page.after.length - 1]))) return null
  return page
}

/** 接收 at（带时区的时间字符串），返回秒内纳秒数。无小数补零，避免按毫秒排序时覆盖更精确的先后关系。 */
function fraction(at: string) {
  return Number((/\.(\d{1,9})/.exec(at)?.[1] || '').padEnd(9, '0'))
}

/** 接收 first、second（可选的时间字符串），返回时间升序比较值，无异常。无时间的提示始终排在记录之后。 */
export function compareActivityTime(first?: string, second?: string) {
  if (!first || !second) return first ? -1 : second ? 1 : 0
  return Date.parse(first) - Date.parse(second) || fraction(first) - fraction(second)
}

/** 接收 sources（有序来源）和 pages（本次读取结果），返回去重后的事件和稳定键。
 * 同一来源时间相等时保留服务端顺序，防止前端重排后游标跳过同刻事件。缺时间的计划仅在关键字检索排在末尾。
 */
export function orderedActivity(sources: Source[], pages: Pages): [string, Selection][] {
  const unique = new Map<string, Selection>()
  for (const source of sources) {
    for (const item of pages[source]?.items || []) {
      const key = JSON.stringify([source, item.project, item.id])
      if (!unique.has(key)) unique.set(key, { source, item })
    }
  }
  return Array.from(unique.entries()).sort(([, a], [, b]) => {
    const first = a.item.at
    const second = b.item.at
    if (!first || !second) return first ? -1 : second ? 1 : 0
    return compareActivityTime(second, first)
  })
}

/** 接收 sources（活动来源）、positions（本页起点）及 pages（各来源的返回值），返回可显示的二十项、下一组位置和缺失状态。
 * 来源失败时允许浏览成功结果，翻页前需明确放弃失败来源。无行级位置的旧服务无法证明局部进度，停止统一翻页。
 */
export function timelinePage(sources: Source[], positions: Positions, pages: Pages) {
  const active = sources.filter(source => positions[source] !== undefined)
  const waiting = active.some(source => pages[source] === undefined)
  const failed = active.filter(source => pages[source] === null)
  const rows = orderedActivity(active, pages).slice(0, 20)
  const next: Positions = {}
  let unsupported = false
  for (const source of active) {
    const page = pages[source]
    if (!page) continue
    // 只按该来源在服务端原页中的连续前缀前进。相同事件的重复行不能占用显示配额，也不能把下一条挤出游标。
    const shown = new Set(rows.filter(([, entry]) => entry.source === source).map(([key]) => key))
    const remaining = page.items.findIndex(item => !shown.has(JSON.stringify([source, item.project, item.id])))
    const used = remaining < 0 ? page.items.length : remaining
    // 未入选的来源不能前移。一次恰好消费完整页时优先使用普通下一页位置，避免重读已结束的来源。
    if (used === page.items.length) {
      if (page.next) next[source] = page.next
    } else if (!used) {
      next[source] = positions[source]
    } else {
      const cursor = page.after?.[used - 1]
      if (cursor) next[source] = cursor
      else unsupported = true
    }
  }
  return { active, rows, waiting, failed, unsupported, next: !waiting && !unsupported && Object.keys(next).length ? next : undefined }
}
