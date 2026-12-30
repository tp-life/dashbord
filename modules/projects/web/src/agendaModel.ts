/** 跨项目浏览只保存当前页面的筛选和返回位置，不改变任务日期、个人安排或项目列表偏好。 */

export type AgendaView = 'today' | 'milestones' | 'recent'
export type AgendaFilter = { state: 'open' | 'done' | 'all'; project: string; page: number }
export type AgendaSession = { filter: AgendaFilter; anchor?: string; day?: string }
export type AgendaItem = {
  id: string
  project_id: string
  project_name: string
  kind: 'task' | 'milestone'
  status: string
  title: string
  due_at?: string
  all_day: boolean
  overdue?: boolean
  updated_at: string
}
export type AgendaPage = { observed_at: string; items: AgendaItem[]; more: boolean; day: string; tomorrow: string }

/** 无参数，返回独立浏览会话。今日和里程碑不共用页码或项目条件，无异常。 */
export function agendaSession(): AgendaSession {
  return { filter: { state: 'open', project: '', page: 0 } }
}

/** 接收 view（浏览范围）与 filter（完整页面筛选，概览省略），返回只读请求地址。项目标识经参数编码，最近动态只支持预览。 */
export function agendaPath(view: AgendaView, filter?: AgendaFilter) {
  const params = new URLSearchParams({ view })
  if (!filter || view === 'recent') params.set('preview', '1')
  else {
    params.set('page', String(filter.page))
    params.set('state', filter.state)
    if (filter.project) params.set('project_id', filter.project)
  }
  return '/api/projects-hub/development/agenda?' + params
}

/** 接收 item（跨项目记录），返回浏览位置身份。不同项目和类型即使本地编号相同也不能相互替代，无异常。 */
export function agendaKey(item: AgendaItem): string {
  return JSON.stringify([item.project_id, item.kind, item.id])
}

/** 接收 item（计划项），返回工作区截止提示。保留服务器返回的当地日期与时分，避免客户端时区将其平移至前一天。 */
export function agendaDue(item: AgendaItem): string {
  const due = item.due_at
  if (!due) return '未定日期'
  return (item.all_day ? due.slice(0, 10) : due.slice(0, 16).replace('T', ' ')) + (item.overdue ? ' · 逾期' : '')
}

/** 接收 page（同一时刻的服务端快照），返回距离下一次状态变化的毫秒数。只比较同源时间以容忍客户端时钟偏差。
 * 时间字段缺失或异常时返回空值，仅响应手动刷新、项目事件和页面恢复，不创建循环重试。 */
export function agendaDelay(page: AgendaPage): number | null {
  const observed = Date.parse(page.observed_at)
  let next = Date.parse(page.tomorrow)
  for (const item of page.items) {
    if (item.all_day || item.overdue || !item.due_at || item.status === 'done') continue
    const due = Date.parse(item.due_at)
    if (due > observed && due < next) next = due
  }
  if (!Number.isFinite(next - observed) || next <= observed) return null
  return Math.max(1000, next - observed + 500)
}
