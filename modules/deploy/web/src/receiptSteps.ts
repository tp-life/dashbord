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

/** 每一项只含固定文案和完成标志，未确认的步骤无法据此区分执行中、失败或连接中断。 */
export type ReceiptView = { status: string; steps: { label: string; completed: boolean }[] }

/** 接收 raw（未知网络响应）、id 与 deployment（原任务号和实例标识字符串），返回安全展示数据。
 * 旧服务没有步骤时保留状态。错号、缺项、重复、逆序或成功与恢复冲突均抛出统一错误，避免局部展示引发误判。 */
export function receiptView(raw: unknown, id: string, deployment: string): ReceiptView {
  const invalid = new Error('目标回执无法核实')
  if (!raw || typeof raw !== 'object') throw invalid
  const value = raw as Record<string, unknown>
  if (value.request_id !== id || value.deployment_id !== deployment || typeof value.status !== 'string') throw invalid
  const status = statuses.get(value.status)
  const rows = value.steps === undefined ? [] : value.steps
  if (!status || !Array.isArray(rows) || rows.length > stages.size) throw invalid
  const steps: ReceiptView['steps'] = []
  const order = Array.from(stages.keys())
  let last = -1
  for (const item of rows) {
    if (!item || typeof item.step !== 'string' || typeof item.completed !== 'boolean') throw invalid
    const label = stages.get(item.step)
    const index = order.indexOf(item.step)
    if (!label || index <= last || (value.status === 'success' && (!item.completed || item.step.startsWith('restore-')))) throw invalid
    steps.push({ label, completed: item.completed })
    last = index
  }
  if (value.status === 'success' && steps.length && order[last] !== 'record') throw invalid
  return { status, steps }
}
