/** 多仓库调度器只控制尚未发送的请求。共享仓库按预览分组排队，各项目回执始终按原顺序归位。 */
import type { BatchItemResult } from './api'
import type { batchTarget } from './batchTargets'

export type PullItem = { target: ReturnType<typeof batchTarget>; preview: BatchItemResult }
export type PullProgress = { total: number; completed: number; running: string[]; stopping: boolean }
export type PullReview = {
  items: PullItem[]; scope?: string; approve: (ids: Set<string>) => Promise<void>; close: () => void
}

/** 接收 item（预览条目），返回能否按新协议执行。旧宿主缺少工作树或批准摘要时禁止降级执行，无异常。 */
export function canApprove(item: PullItem): boolean {
  const plan = item.preview.pull
  // 旧宿主仅返回静态摘要，无法区分同项目的两次预览。必须先看到本轮标识，才允许用户勾选。
  return !!(item.preview.ok === true && !item.preview.outcome && item.target.id === item.preview.id &&
    item.target.updated_at === item.preview.updated_at && plan?.group && plan.root && plan.to && typeof plan.proof === 'string' && plan.proof.indexOf('.') > 0 && !plan.proof.endsWith('.'))
}

/** 接收 items（已勾选的目标）、signal（停止排队信号）、send（单仓执行函数）、progress（进度回调）和 current（派发前仍可执行的判断）。
 * 返回按原顺序排列的全部回执。明确拒绝视为跳过，网络异常和回执错位只标记该项目待核对，不重放写入。 */
export async function runPullQueue(items: PullItem[], signal: AbortSignal,
  send: (item: PullItem) => Promise<BatchItemResult>, progress: (value: PullProgress) => void,
  current: (item: PullItem) => boolean): Promise<BatchItemResult[]> {
  const uncertain = new Set<string>()
  const sent = new Set<string>()
  const results: BatchItemResult[] = []

  /** 接收 i（原序号）、error（原因）和 unknown（是否无法确认），返回局部回执。剔除预览授权和路径，无异常。 */
  function refused(i: number, error: string, unknown = false): BatchItemResult {
    const { id, updated_at } = items[i].target
    const name = items[i].preview.name
    return { id, name, updated_at, tasks: 0, milestones: 0, ok: false, outcome: unknown ? 'unconfirmed' : 'skipped', error }
  }
  const rows = items.map((item, i) => {
    const valid = canApprove(item)
    results[i] = refused(i, valid ? '已取消，未发送请求' : '缺少有效的工作树预览')
    return { group: valid ? item.preview.pull!.group : '', name: item.preview.name }
  })
  /** 接收 i（快进目标下标），返回回执完成通知，未收到有效回执的项目必须单独核对。 */
  async function submit(i: number) {
    const item = items[i]
    const plan = item.preview.pull!
    // 只核对即将派发的单项。其他仓库已经快进而离开筛选结果时，不应误取消本项。
    if (!current(item) || uncertain.has(plan.group) || sent.has(plan.root)) {
      results[i] = refused(i, '项目已变化、同一工作树已派发或同仓上一项待核对')
      return
    }
    sent.add(plan.root)
    try {
      const result = await send(item)
      // 不接受仅包含 ok 的旧回执。只有服务端回显本次预览证据、项目版本和明确终态才能继续同仓后续操作。
      const valid = result?.id === item.target.id && result.updated_at === item.target.updated_at &&
        result.pull_proof === plan.proof && (result.ok === true && result.outcome === 'success' ||
          result.ok === false && (result.outcome === 'skipped' || result.outcome === 'failed' || result.outcome === 'unconfirmed'))
      results[i] = valid ? result : refused(i, '回执与本次批准不符，请核对仓库', true)
    } catch (error) {
      const status = (error as { status?: number } | null)?.status
      const denied = [400, 401, 403, 409].includes(status ?? 0)
      results[i] = refused(i, denied ? '仓库状态或权限已变化，请重新预览' : '未收到完整回执，请核对实际分支', !denied)
    }
    if (results[i].outcome === 'unconfirmed') uncertain.add(plan.group)
  }
  await runGroupedQueue(rows, signal, submit, progress)
  return results
}

/** 输入 rows（带仓库分组的目标）、signal（停止信号）、send（逐项处理，负责归档每条错误）和 progress（进度通知）。
 * 返回队列结束的承诺。空分组代表预检失败，不能派发。每个公共仓库由同一协程独占，不同仓库同时至多三个。 */
export async function runGroupedQueue(rows: { group: string; name: string }[], signal: AbortSignal,
  send: (index: number) => Promise<void>, progress: (value: PullProgress) => void) {
  const groups = new Map<string, number[]>()
  const running = new Map<number, string>()
  let completed = 0
  /** 无参数或返回值，发布独立进度快照。停止只影响后续取项，不把在途请求标记为已取消。 */
  function publish() {
    progress({ total: rows.length, completed, running: [...running.values()], stopping: signal.aborted })
  }
  for (let i = 0; i < rows.length; i++) {
    const key = rows[i].group
    if (!key) { completed++; continue }
    const group = groups.get(key) ?? []
    group.push(i)
    groups.set(key, group)
  }
  const queues = [...groups.values()]
  let cursor = 0

  /** 无参数。每个工作协程独占一个公共仓库队列，返回该协程完成通知。先核实取消信号再派发，单仓失败不会丢失其他回执。 */
  async function worker() {
    while (!signal.aborted && cursor < queues.length) {
      const queue = queues[cursor++]
      for (const i of queue) {
        if (signal.aborted) return
        running.set(i, rows[i].name)
        publish()
        try {
          // 进度通知也可能同步触发取消，派发前再核对一次。
          if (!signal.aborted) await send(i)
        } finally {
          running.delete(i)
          completed++
          publish()
        }
      }
    }
  }

  signal.addEventListener('abort', publish)
  try {
    await Promise.all(Array.from({ length: Math.min(3, queues.length) }, worker))
  } finally {
    signal.removeEventListener('abort', publish)
  }
}
