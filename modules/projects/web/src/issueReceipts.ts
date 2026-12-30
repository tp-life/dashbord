/** 议题交换的临时页面数据。方向可以离线保存，稳定身份、共同版本和所选字段都必须使用本次在线回执核对。 */
import type { Task } from './api'

export const titles = { title: '标题', body: '正文', labels: '标签', state: '状态' }
export const changes = { same: '两端一致', unknown: '无共同版本', local: '本地已改', remote: '平台已改', both: '双方都改过' }
export type Key = keyof typeof titles
export type Direction = 'pull' | 'push'
export type Choices = Partial<Record<Key, Direction>>
export const keys = Object.keys(titles) as Key[]
export type Fields = { title: string; body: string; labels: string[]; state: 'open' | 'closed' | 'cancelled' }
export type Preview = {
  import_id: string; issue_number: number; token: string; provider: string; account: string; writable: boolean; url: string
  local?: Fields; remote: Fields; task_number?: number; acceptance?: string
  changes?: Record<Key, keyof typeof changes>
}
export type IssueTarget = { number: number; import_id: string; candidate?: number }

/** 接收 rows（带来源的本机选择列表）及 target（用户点选的目标对象），返回本次打开的记录或空值，无异常。
 * 普通平台列表和不同窗口保存的选择可以指向同一议题。只有点击某条记录时传回的原对象才能消费该记录。 */
export function selectedIntent<T extends { target: IssueTarget }>(rows: T[], target?: IssueTarget): T | undefined {
  return rows.find(row => row.target === target)
}

/** 接收 target（IssueTarget，来源行）和 view（Preview，平台比较），无返回值。
 * 来源、两端字段或任务身份不完整时抛错，避免缺失正文被解释成用户同意清空。 */
export function verifyIssuePreview(target: IssueTarget, view: Preview) {
  if (view?.import_id !== target.import_id || view.issue_number !== target.number || !/^[0-9a-f]{64}$/.test(view.token) ||
    !view.remote || !['open', 'closed'].includes(view.remote.state) || typeof view.writable !== 'boolean' ||
    (view.local ? !view.task_number || keys.some(key => !Object.hasOwn(changes, view.changes?.[key] ?? '')) : !!view.task_number)) {
    throw new Error('议题身份或比较结果不完整，请刷新议题列表')
  }
  for (const row of view.local ? [view.local, view.remote] : [view.remote]) {
    if (typeof row.title !== 'string' || typeof row.body !== 'string' || !Array.isArray(row.labels) ||
      !row.labels.every(label => typeof label === 'string') || !['open', 'closed', 'cancelled'].includes(row.state)) {
      throw new Error('无法读取完整议题字段，请重新比较')
    }
  }
}

/** 接收 project（string，当前项目）、view（Preview）、choices（Choices，已批准方向）和 result（任务回执）。
 * 无返回值。重复导入只证明任务已存在，无法证明本次选择已应用。身份、字段或状态不符时抛错并保留本机选择。 */
export function verifyIssueReceipt(project: string, view: Preview, choices: Choices, result: { task: Task; existed: boolean }) {
  const task = result?.task
  if (task?.id !== view.import_id || task.project_id !== project || !task.number ||
    (view.local && task.number !== view.task_number) || typeof result.existed !== 'boolean') {
    throw new Error('未收到匹配的任务回执')
  }
  if (result.existed) throw new Error('该议题已有任务，请重新比较后核对本次选择')
  const origin = task.work?.issue
  if (origin?.key !== view.import_id || origin.number !== view.issue_number) throw new Error('任务的议题来源已变化')
  // 服务端按名称排序并去重，空标签在任务明细中可省略。只核对本次选中字段，未选内容允许独立演进。
  const labels = task.work?.issue_labels ?? []
  const state = task.end_reason === 'cancelled' ? 'cancelled' : task.status === 'done' ? 'closed' : 'open'
  for (const key of keys) {
    if (!choices[key]) continue
    const expected = choices[key] === 'pull' ? view.remote : view.local
    if (!expected || (key === 'title' && task.title !== expected.title) ||
      (key === 'body' && task.description !== expected.body) || (key === 'state' && state !== expected.state) ||
      (key === 'labels' && (labels.length !== expected.labels.length || labels.some((name, i) => name !== expected.labels[i])))) {
      throw new Error(titles[key] + '与本次确认不符，请重新比较')
    }
  }
}
