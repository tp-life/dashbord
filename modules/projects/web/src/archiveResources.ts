/** 归档报告的候选只接纳各来源明示的计数。固定文字和读取时刻以外的字段均不能进入导出内容。 */
import type { ProjectRunStats } from './contract'

export type ResourceSource = 'active' | 'services'
export type ResourceObservation = {
  project: string
  observed: string
  commands?: { scripts: number; local_ci: number; workflows: number; delegated: number }
  services?: { total: number; running: number; unknown: number; building: number }
}

/** 接收 values（同一来源的计数），返回是否全部为安全非负整数。拒绝字符串、空值和估算值，无异常。 */
function counts(...values: number[]) {
  return values.every(value => Number.isSafeInteger(value) && value >= 0)
}

/** 接收 project（项目标识）、source（授权入口）及 data（单次观测），返回可采纳的纯文本或空值。
 * 读取时间可能晚于设备探活时间。服务重建、工作流和部署有交叠，不能合并计算正在运行的资源总量。
 */
export function resourceFact(project: string, source: ResourceSource, data: ResourceObservation): string | undefined {
  if (!data || data.project !== project || typeof data.observed !== 'string' || !(Date.parse(data.observed) > 0)) return
  const at = new Date(data.observed).toISOString()
  if (source === 'active') {
    const row = data.commands
    if (!row || data.services || !counts(row.scripts, row.local_ci, row.workflows, row.delegated)) return
    return '本机命令 · ' + at + ' 读取 · 运行中独立脚本 ' + row.scripts + '，本地 CI ' + row.local_ci +
      '，本项目发起的工作流 ' + row.workflows + '（自有步骤不单计），本项目代执行的步骤 ' + row.delegated
  }
  const row = data.services
  if (!row || data.commands || !counts(row.total, row.running, row.unknown, row.building) ||
    row.running + row.unknown > row.total || row.building > row.total) return
  return '本机服务 · ' + at + ' 读取 · 关联 ' + row.total + '，运行中 ' + row.running + '，状态未知 ' + row.unknown +
    '，重建中 ' + row.building + '（可与运行重叠）'
}

/** 接收 stats（公开插槽统计）和 observed（核对区读取统计的毫秒时刻），返回候选文字或空值。
 * 异常数可能包含已停止实例。旧提供方没有提供停止或未知数时明确缺失，避免将缺失解释成零。
 */
export function deploymentFact(stats: ProjectRunStats | undefined, observed: number): string | undefined {
  if (!stats || !(observed > 0) || !Number.isFinite(new Date(observed).getTime())) return
  const { total, running, bad, stopped, unknown } = stats
  if (!counts(total, running, bad) || running > total || bad > total ||
    (stopped !== undefined && (!counts(stopped) || stopped > total)) ||
    (unknown !== undefined && (!counts(unknown) || unknown > total))) return
  return '部署统计 · ' + new Date(observed).toISOString() + ' 读取 · 共 ' + total + '，运行中 ' + running + '，异常 ' + bad +
    '，停止 ' + (stopped ?? '未提供') + '，未知 ' + (unknown ?? '未提供')
}
