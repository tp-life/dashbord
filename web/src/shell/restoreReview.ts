/** 旗舰设置页的恢复确认端口。处理内核的两个恢复请求与本机副本恢复，普通同步、模块调用和其他写入仍使用原 API。 */
import { api, type ApiError, type ApiInit } from '../api'

/** 预览仅含范围、计数和模块给出的提示。不接收本机文件、业务正文、凭据或比对用的摘要。 */
export interface RestoreReview {
  required: boolean
  local?: boolean
  selectable?: boolean
  choice?: string
  created_at: string
  preview_token?: string
  modules: {
    id: string
    title: string
    records: number
    missing: boolean
    detail?: {
      rows: { label: string; add: number; replace: number; same: number; keep: number; skip: number }[] | null
      blockers: string[] | null
      notices: string[] | null
      incoming_credentials: number
      apply_credentials: number
    }
  }[]
}

/** 一次挂载的设置页只管理一个请求。更换页面后，迟到的响应不能在新页面发起提交。 */
type ReviewPort = (report: RestoreReview, source: string) => Promise<RestoreReview | undefined>
let active: ReviewPort | undefined
export const restoreCatalogChanged = 'dashbord:restore-catalog-changed'
export const restoreIncomplete = 'dashbord:restore-incomplete'
export const restoreCancelled = '已取消恢复，未更改本机数据'

/** 注册 show（接收预览并返回用户决定的函数），返回仅解除本次订阅的清理函数。无网络操作或异常。 */
export function registerRestoreReview(show: ReviewPort) {
  active = show
  return () => {
    if (active === show) active = undefined
  }
}

/** 以 path（内核请求路径）和 init（API 请求参数）执行请求，返回原接口响应。预览失败、取消或页面关闭均终止写入。 */
export async function reviewedShellApi<T>(path: string, init?: ApiInit): Promise<T> {
  const local = path === '/api/sync/restore/local/apply'
  if (init?.method !== 'POST' || (!local && path !== '/api/sync/backups/restore' && path !== '/api/sync/snapshots/restore')) {
    return api<T>(path, init)
  }
  if (typeof init.body !== 'string') throw new Error('无法识别恢复范围，请重新选择')
  const show = active
  // 预览使用独立只读地址。旧版服务缺少该地址时必须失败，避免误把请求当成正式恢复。
  const preview = local ? '/api/sync/restore/local/preview' : '/api/sync/restore/preview'
  const report = await api<RestoreReview>(preview, { ...init, timeoutMs: local ? 185000 : 125000 })
  if (active !== show || init.signal?.aborted) throw new Error(restoreCancelled)
  let body = init.body
  let endpoint = path
  if (local || report.required !== false) {
    if (!show) throw new Error(restoreCancelled)
    const confirmed = await show({ ...report, local }, body)
    if (!confirmed?.preview_token || active !== show || init.signal?.aborted) throw new Error(restoreCancelled)
    // 局部恢复必须使用单独入口和该范围自己的确认。来源仍取自原请求，不允许弹窗重新指定备份或扩大模块范围。
    if (confirmed.choice) {
      endpoint = '/api/sync/restore/selection/apply'
      body = JSON.stringify({ ...JSON.parse(body), local, choice: confirmed.choice, preview_token: confirmed.preview_token })
    } else {
      body = JSON.stringify({ ...JSON.parse(body), preview_token: confirmed.preview_token })
    }
  }
  try {
    return await api<T>(endpoint, { ...init, body })
  } catch (cause) {
    // 混合恢复可能只完成部分模块。保留这次的脱敏进度供用户决定重试范围，关闭后不转交给下一次设置会话。
    if (active === show && cause instanceof Error && (cause as ApiError).code === 'restore_incomplete') {
      window.dispatchEvent(new CustomEvent(restoreIncomplete, { detail: cause.message }))
    }
    throw cause
  } finally {
    // 请求被拒绝也可能已发布安全副本或留下中断标记，通知设置页重新检查。
    window.dispatchEvent(new Event(restoreCatalogChanged))
  }
}
