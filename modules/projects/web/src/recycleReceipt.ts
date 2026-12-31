/** 回收站共用回执规则。业务已落库但同步登记待补时只提示，不重放写入。 */
import type { ReferenceImpactData } from './ReferenceImpact'

type RecycleReceipt = { ok: boolean; warning?: string; sync_pending?: boolean }

/** 接收回收、恢复或清理接口的回执，返回提示文本。未明确确认或字段类型异常时抛错，由调用方重新核对。 */
export function recycleWarning(receipt: RecycleReceipt): string {
  if (receipt?.ok !== true || (receipt.warning !== undefined && typeof receipt.warning !== 'string') ||
      (receipt.sync_pending !== undefined && typeof receipt.sync_pending !== 'boolean')) {
    throw new Error('操作结果未确认，请刷新回收站后核对')
  }
  return receipt.warning?.trim() || (receipt.sync_pending ? '本机已保存，等待同步登记' : '')
}

/** 预览固定本机成员版本，部署不可用时明确保留空值，不将未知状态显示为零。 */
export interface ProjectImpact {
  id: string
  name: string
  archived: boolean
  token: string
  batch?: string
  tasks: number
  iterations: number
  requirements: number
  milestones: number
  workflows: number
  profiles: number
  plans: number
  scripts: number
  pending: number
  conflicts: number
  independent: number
  changed: number
  active: number
  references?: ReferenceImpactData
  deployment: { version: number; instances: number; running: number; unknown: number; jobs: number } | null
}

/** 接收 value（接口预览）、id（选中的项目标识）与 batch（恢复批次，回收时不传），返回完整预览。
 * 缺少计数或版本时抛错，不能让用户在未知影响被显示为零的情况下确认。部署缺席由服务端显式返回空值。 */
export function checkedProjectImpact(value: ProjectImpact, id: string, batch?: string): ProjectImpact {
  if (!id || value?.id !== id || value.batch !== batch || typeof value.token !== 'string' || !value.token.trim() ||
      typeof value.name !== 'string' || !value.name.trim() || typeof value.archived !== 'boolean') {
    throw new Error('项目状态已变化，请关闭窗口后重新选择')
  }
  const counts = [value.tasks, value.iterations, value.requirements, value.milestones, value.workflows, value.profiles,
    value.plans, value.scripts, value.pending, value.conflicts, value.independent, value.changed, value.active]
  const deployment = value.deployment
  if (deployment !== null) {
    if (deployment?.version !== 1 || deployment.running + deployment.unknown > deployment.instances) {
      throw new Error('部署影响范围未确认，请重新预览')
    }
    counts.push(deployment.instances, deployment.running, deployment.unknown, deployment.jobs)
  }
  if (counts.some(count => !Number.isSafeInteger(count) || count < 0)) {
    throw new Error('项目影响范围不完整，请重新预览')
  }
  return value
}

/** 确认摘要仅用于绑定本次预检结果。设备标识和同步基线不进入页面。 */
export interface CleanupReport {
  confirmation?: string
  expired: boolean
  affected: number
  detach: number
  tasks: number
  iterations: number
  requirements: number
  milestones: number
  workflows: number
  profiles: number
  plans: number
  scripts: number
  pending: number
  conflicts: number
  unconfirmed: number
  active: number
  references?: ReferenceImpactData
  changed: number
  independent: number
  deployment?: { instances: number; jobs: number }
  peers: { verified: boolean; known: number; missing: number; behind: number; incompatible: number; different: number; unsafe: number }
  blockers: string[]
}

/** 接收 report（本次清理预检），返回完整计数和阻断原因。字段异常或确认与证据矛盾时抛错。
 * 所有入口必须先证明设备回执齐备。具体清理条件由服务端在写入前独立重算，界面不会修补缺失计数。
 */
export function checkedCleanup(report: CleanupReport): CleanupReport {
  const peers = report?.peers
  if (typeof report?.expired !== 'boolean' || typeof peers?.verified !== 'boolean' ||
      !Array.isArray(report.blockers) || report.blockers.some(code => typeof code !== 'string' || !code.trim())) {
    throw new Error('清理检查信息不完整，请重新核对')
  }
  const counts = [report.affected, report.detach, report.tasks, report.iterations, report.requirements, report.milestones,
    report.workflows, report.profiles, report.plans, report.scripts, report.pending, report.conflicts, report.unconfirmed,
    report.active, report.changed, report.independent, peers.known, peers.missing, peers.behind, peers.incompatible, peers.different, peers.unsafe]
  if (report.deployment) counts.push(report.deployment.instances, report.deployment.jobs)
  if (counts.some(value => !Number.isSafeInteger(value) || value < 0)) throw new Error('清理范围未确认，请更新服务后重新检查')
  if (report.confirmation !== undefined && (typeof report.confirmation !== 'string' || !/^[a-f0-9]{64}$/.test(report.confirmation) ||
      report.blockers.length || !peers.verified || !peers.known || peers.missing || peers.behind || peers.incompatible || peers.different ||
      report.pending || report.conflicts || report.unconfirmed || report.active)) throw new Error('清理确认与设备或同步状态不一致')
  return report
}
