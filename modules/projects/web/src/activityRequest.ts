/** 项目检索、决策任务和复盘共用的单来源读取入口。请求号只存在内存，不随分页或跨模块调用转发。 */
import { api } from './runtime'
import { checkedActivityPage, type Page, type Source } from './activityTimeline'
import { operationId } from './taskRequests'

type Query = { project: string; source: Source; scope: string; query?: string; cursor?: string; from?: string; to?: string; merged?: boolean }

/** 接收 input（项目、来源、筛选范围和游标）与 signal（当前面板的撤销信号），返回完整分页的 Promise。
 * 错页、超时或取消均抛错，交由对应来源显示失败。脚本只走控制台授权入口，禁止失败后退回普通查询。
 */
export async function readActivityPage<T extends Page = Page>(input: Query, signal: AbortSignal): Promise<T> {
  const { project, ...query } = input
  const request = operationId()
  const path = query.source === 'script' ? '/activity/scripts' : '/activity/query'
  const page = await api<T>('/api/projects-hub/' + encodeURIComponent(project) + path, {
    method: 'POST', cache: 'no-store', signal, timeoutMs: 4000, body: JSON.stringify({ ...query, request_id: request }),
  })
  const result = checkedActivityPage(page, query.source, project, query.scope, query.cursor ?? '', query, request)
  if (!result || signal.aborted) throw new Error('检索回执已失效，请重新读取')
  return result
}
