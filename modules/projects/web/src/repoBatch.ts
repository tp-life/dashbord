/** 多仓库操作的项目内接口。批准后每个目标只发送一次，连接丢失只查询原回执。 */
import { api } from './runtime'
import { projectAccessDenied } from './projectPages'
import { repoPlanMatches, repoReady, repoReceiptMatches, type RepoAction, type RepoPlan, type RepoResult, type RepoRow } from './repoBatchState'

/** 接收 id（项目标识），返回本模块本机请求地址，无网络操作或异常。 */
function base(id: string) {
  return '/api/projects-hub/' + encodeURIComponent(id)
}

/** 输入 action（动作）、row（项目基线和目标）与 controller（本次预览控制器），返回独立预览行。
 * 单仓不可用只影响本行。明确的权限拒绝先中止整轮预览，避免宿主开关刷新前仍然发出其他读取。 */
export async function inspectRepo(action: RepoAction, row: RepoRow, controller: AbortController): Promise<RepoRow> {
  const { source, wanted } = row
  try {
    const plan = await api<RepoPlan>(base(source.id) + '/batch/preview', {
      method: 'POST', signal: controller.signal, timeoutMs: 32000, body: JSON.stringify({ action, updated_at: source.updated_at, target: wanted ?? '' }),
    })
    if (!repoPlanMatches(action, row, plan)) throw new Error('预览目标不一致')
    const next = { source, wanted, plan, selected: false }
    return { ...next, selected: repoReady(next) }
  } catch (error) {
    if (projectAccessDenied(error)) controller.abort(error)
    return { source, wanted, selected: false, error: error instanceof Error ? error.message : '无法读取工作树' }
  }
}

/** 接收 plan（已批准预览）、canQuery（窗口仍可读的判断函数）、可选 action（仅首次调用提供）及 denied（本轮撤权回调）。返回单仓回执，旧端、回执丢失或目标不符时标为待核对。
 * 测试与构建仍从项目命令接口启动。原请求超时后只查票据，绝不自动重发命令。 */
export async function repoResult(plan: RepoPlan, canQuery: () => boolean, action?: RepoAction, denied?: () => void): Promise<RepoResult> {
  const lost: RepoResult = { id: plan.id, outcome: 'unconfirmed', message: '未能确认结果，请查询回执或核对本机现场' }
  if (!plan.ticket || (action && action !== plan.action)) return lost
  const script = action === 'test' || action === 'build'
  const path = action ? script ? '/scripts/run' : '/batch/apply' : '/batch/result'
  try {
    const result = await api<RepoResult>(base(plan.id) + path, {
      method: 'POST', timeoutMs: action ? 240000 : 12000,
      body: JSON.stringify(script ? { batch_ticket: plan.ticket } : { ticket: plan.ticket }),
    })
    if (repoReceiptMatches(plan, result)) return result
  } catch (error) {
    // 拒绝补查不能证明原写入没有执行。停止排队并保留待核对状态，恢复后可由用户查原票据。
    if (projectAccessDenied(error)) {
      denied?.()
      return { ...lost, message: '项目或命令权限已变化，请恢复后核对原回执' }
    }
    // 写入可能已被服务端认领。读回失败时保留未知状态，不影响其他独立仓库回执。
  }
  return action && canQuery() ? repoResult(plan, canQuery, undefined, denied) : lost
}
