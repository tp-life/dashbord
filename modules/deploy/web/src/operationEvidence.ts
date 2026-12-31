/** 部署页面只在本次读取范围内使用许可和回执。时间基准与连接摘要均留在内存，不写偏好、同步或备份。 */
import type { Deployment } from './hostTypes'

/** 无参数，返回请求发出时的本机时间和单调时钟读数，无外部错误。 */
export function startReading() {
  return { wall: Date.now(), monotonic: performance.now() }
}

/** 接收 started（请求开始时刻）和 now（可选的当前时刻），返回保守的已耗毫秒数。
 * 系统休眠可能暂停单调时钟，取两者较大值。时钟倒退时直接按失效处理，避免延长设备许可。 */
export function elapsedReading(started: ReturnType<typeof startReading>, now = startReading()): number {
  const wall = now.wall - started.wall
  const monotonic = now.monotonic - started.monotonic
  return wall >= 0 && monotonic >= 0 ? Math.max(wall, monotonic) : Infinity
}

/** 接收 sampled、deadline（服务端采样和到期时间字符串）、started 与可选 now（本机计时快照），返回尚可使用的毫秒数。
 * 按设备给出的时间差扣除请求和页面等待时间，不依赖两端时钟一致。缺失、非法或超过最长恢复许可的时长均返回零。 */
export function remainingPermit(sampled: string, deadline: string | undefined, started: ReturnType<typeof startReading>, now = startReading()): number {
  const duration = Date.parse(deadline ?? '') - Date.parse(sampled)
  return duration > 0 && duration <= 8 * 60 * 60 * 1000 ? Math.max(0, duration - elapsedReading(started, now)) : 0
}

/** 接收 a、b（选择时和当前的部署实例），返回目标与展示的授权范围是否仍一致，无异常。
 * 修改主机连接或独立环境定义可能不推进实例版本，须单独检查。 */
export function sameTarget(a: Deployment, b: Deployment): boolean {
  return a.id === b.id && a.project_id === b.project_id && a.updated_at === b.updated_at &&
    !a.host_missing && !b.host_missing && a.host_id === b.host_id && a.host_address === b.host_address &&
    a.route_key === b.route_key && a.service_name === b.service_name && a.current_release === b.current_release &&
    a.environment_id === b.environment_id && a.environment_name === b.environment_name && a.environment_risk === b.environment_risk
}

/** 接收 data（未知回执）、id（实例编号）、draft（提交时草稿版本）与 revision（历史编号），返回新版本和同步登记状态。
 * 不接受来源不明或没有推进版本的响应。写入可能已完成，调用方只能提示核实，不能自动重试。 */
export function copyResult(data: unknown, id: string, draft: string, revision: string) {
  const result = data as Record<string, unknown> | null
  if (result?.deployment_id !== id || result.revision !== revision || result.draft !== draft ||
      typeof result.updated_at !== 'string' || !Number.isFinite(Date.parse(result.updated_at)) ||
      result.updated_at === draft || typeof result.sync_pending !== 'boolean') {
    throw new Error('保存结果不明，请重新打开核实草稿')
  }
  return { updated_at: result.updated_at, sync_pending: result.sync_pending }
}
