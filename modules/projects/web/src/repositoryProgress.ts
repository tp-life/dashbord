/** 手动仓库检查的流式协议。一次检查只保留当前会话的项目标识、状态和检查时间，不保存路径或输出。 */
export type CheckItem = { id: string; state: 'ok' | 'failed' | 'stale'; checked_at?: string }
export type Progress = {
  total?: number
  complete: boolean
  items: Map<string, CheckItem>
  failed: number
  stale: number
  latest?: string
}

/** 无参数，返回本轮空进度。每次创建独立的结果表，无异常。 */
export function emptyProgress(): Progress {
  return { items: new Map(), complete: false, failed: 0, stale: 0 }
}

/** 接收 current（当前详情标识）和 visible（可见行标识序列），返回去重且有界的优先清单，无异常。
 * 顺序只影响检查时间，隐藏项目仍由服务端决定是否纳入全量检查。 */
export function checkPriority(current: string | undefined, visible: string[]) {
  return Array.from(new Set([current || '', ...visible].filter(Boolean))).slice(0, 128)
}

/** 接收 progress（请求独占的进度）及 text（单帧字符串），更新计数，无返回值。
 * 同一标识只允许结束一次，缺失总数或部分成功即断流均不能宣称整轮完成，协议错误抛出异常。 */
export function readProgress(progress: Progress, text: string) {
  const value = JSON.parse(text)
  if (progress.complete) throw new Error('收到额外的仓库进度')
  if (progress.total === undefined) {
    if (!Number.isSafeInteger(value.total) || value.total < 0) throw new Error('检查数量无效')
    progress.total = value.total
    return
  }
  if (value.complete === true) {
    if (progress.items.size !== progress.total) throw new Error('仓库结果不完整')
    progress.complete = true
    return
  }
  if (typeof value.id !== 'string' || !value.id || progress.items.has(value.id) ||
    progress.items.size >= progress.total || !['ok', 'failed', 'stale'].includes(value.state)) {
    throw new Error('仓库检查结果无效')
  }
  if (value.checked_at && (!progress.latest || Date.parse(value.checked_at) > Date.parse(progress.latest))) {
    progress.latest = value.checked_at
  }
  progress.items.set(value.id, value)
  if (value.state === 'failed') progress.failed++
  if (value.state === 'stale') progress.stale++
}
