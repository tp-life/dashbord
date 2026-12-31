/** 目标机回执只呈现协议约定的状态和步骤。界面不展示远端返回的任意字段，不将登记当成业务动作已执行。 */
const statuses = new Map([
  ['accepted', '已受理，尚无终态'], ['success', '本次操作成功'],
  ['failed', '本次操作失败'], ['unverified', '结果待核实'],
])

const stages = new Map([
  ['prepare', '准备目录或传输产物'], ['configure', '共享路径与配置'], ['hook', '部署后钩子'],
  ['switch', '切换版本'], ['activate', '激活服务'], ['proxy', '代理重载与按配置检查'],
  ['verify', '按实例配置检查'], ['record', '执行设备保存发布记录'],
  ['restore-config', '还原配置文件'], ['restore-version', '恢复旧版本'],
])

/** 正常路径只接受已经完成的前驱，回滚可以直接从配置开始。代理步骤已经包含检查。 */
const predecessors = new Map<string, string[]>([
  ['prepare', ['']], ['configure', ['', 'prepare']], ['hook', ['configure']],
  ['switch', ['configure', 'hook']], ['activate', ['configure', 'switch']],
  ['proxy', ['activate']], ['verify', ['activate']], ['record', ['proxy', 'verify']],
  ['restore-config', ['configure', 'hook', 'activate', 'proxy', 'verify']],
  ['restore-version', ['restore-config']],
])

/** 每一项只含固定文案和完成标志，未确认的步骤无法据此区分执行中、失败或连接中断。 */
export type ReceiptView = { status: string; steps: { label: string; completed: boolean }[] }

/** 接收 raw（未知网络响应）、id 与 deployment（原任务号和实例标识字符串）及可选的目标版本与路径，返回安全展示数据。
 * 旧服务没有步骤时保留状态。错号、缺项、重复、逆序或成功与恢复冲突均抛出统一错误，避免局部展示引发误判。 */
export function receiptView(raw: unknown, id: string, deployment: string, target?: { updated_at: string; route_key?: string; host_id: string; project_id: string }): ReceiptView {
  const invalid = new Error('目标回执无法核实')
  if (!raw || typeof raw !== 'object') throw invalid
  const value = raw as Record<string, unknown>
  if (value.request_id !== id || value.deployment_id !== deployment || typeof value.status !== 'string') throw invalid
  // 历史步骤可以为空，当前查询响应仍必须属于所选连接。迟到的另一台主机回执不能当作当前结论。
  if (target && (!target.route_key || value.route_key !== target.route_key || value.updated_at !== target.updated_at ||
    value.host_id !== target.host_id || value.project_id !== target.project_id)) throw invalid
  const status = statuses.get(value.status)
  const rows = value.steps === undefined ? [] : value.steps
  if (!status || !Array.isArray(rows) || rows.length > stages.size) throw invalid
  const steps: ReceiptView['steps'] = []
  let previous = ''
  let completed = true
  for (const item of rows) {
    if (!item || typeof item.step !== 'string' || typeof item.completed !== 'boolean') throw invalid
    const label = stages.get(item.step)
    // 还原配置必须接在未确认的原步骤之后，恢复旧版本又必须等到配置还原完成。
    // 逐项核对前驱也会排除重复、逆序和仅有最后一项的伪成功回执。
    if (!label || !predecessors.get(item.step)?.includes(previous) || completed !== (item.step !== 'restore-config')) throw invalid
    if (value.status === 'success' && (!item.completed || item.step.startsWith('restore-'))) throw invalid
    steps.push({ label, completed: item.completed })
    previous = item.step
    completed = item.completed
  }
  if (value.status === 'success' && steps.length && previous !== 'record') throw invalid
  return { status, steps }
}

/** 批量结果按原确认页的顺序编号。待核实可能仍在执行，未登记启动也不代表任务已撤销。 */
const batchLabels = new Map([
  ['success', '成功'], ['failed', '失败'], ['unverified', '待核实'],
  ['skipped', '未开始'], ['queued', '尚未登记启动'],
])

/** 每个数组对应一个批次。旧版批量回执用空数组表示没有明细，单实例不展示此区域。 */
export type BatchView = { label: string; warn: boolean }[][]

/** 接收 kind（任务范围）、status（本机总状态）与 raw（未知位置矩阵），返回固定中文结论或单项的 undefined。
 * 批内位置与确认页一致。批次数量不依赖当前实例列表，避免删除、改名或重新排序后错认机器。
 * 非法状态、成功与明细矛盾或前一批未通过却继续执行时抛出统一错误，不展示部分可信的片段。 */
export function batchReceiptView(kind: string, status: string, raw: unknown): BatchView | undefined {
  const invalid = new Error('批次回执无法核实')
  if (kind === 'single' && raw === undefined) return undefined
  if (kind !== 'batch' || !['running', 'success', 'error', 'cancelled', 'unverified'].includes(status)) throw invalid
  if (raw === undefined) return []
  if (!Array.isArray(raw) || !raw.length) throw invalid
  const pending = status === 'running' || status === 'unverified'
  const untouched = pending ? 'queued' : 'skipped'
  const view: BatchView = []
  let stopped = false
  for (const batch of raw) {
    if (!Array.isArray(batch) || !batch.length || batch.length > 4) throw invalid
    const items: BatchView[number] = []
    // 已经并发启动的同一批可以有不同结果，限制从下一批开始生效。
    let passed = true
    for (const state of batch) {
      const label = typeof state === 'string' && batchLabels.get(state)
      if (!label || (status === 'success' && state !== 'success') || (stopped && state !== untouched) ||
          (state === 'skipped' && pending) || (state === 'queued' && !pending)) throw invalid
      if (state !== 'success') passed = false
      items.push({ label, warn: state === 'failed' || state === 'unverified' })
    }
    stopped = !passed
    view.push(items)
  }
  return view
}

/** 接收 groups（当前弹窗确认过的实例分组）与 task（已匹配原号的本机回执），返回各实例的执行状态。
 * 旧版无明细时清空现场，范围或位置不符时抛错。调用方只能在本次确认页面仍打开时使用，不能通过当前实例列表恢复对应关系。 */
export function restoreBatchStates(groups: string[][], task: { kind: string; status: string; batch_progress?: string[][] }) {
  const invalid = new Error('批次与原确认不符')
  if (task.kind !== 'batch') throw invalid
  const result: Record<string, { status: string; message: string }> = Object.create(null)
  const progress = batchReceiptView(task.kind, task.status, task.batch_progress)
  if (!task.batch_progress) return result
  if (!progress || progress.length !== groups.length) throw invalid
  for (const [index, group] of groups.entries()) {
    const batch = progress[index]
    const states = task.batch_progress[index]
    if (!batch || !states || batch.length !== group.length) throw invalid
    for (const [position, id] of group.entries()) {
      const state = states[position]
      const row = batch[position]
      if (!id || result[id] || !state || !row) throw invalid
      // 失去现场后不能用排队图标暗示本地仍有执行器，原回执只能证明没有登记过启动。
      result[id] = { status: state === 'queued' ? 'unverified' : state, message: row.label }
    }
  }
  return result
}
