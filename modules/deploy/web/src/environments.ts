/** 部署环境使用本模块的稳定标识，不解析主机名、实例名或外部项目配置来推断风险。 */
import type { Deployment } from './hostTypes'

export const risks = { development: '开发', test: '测试', staging: '预发', production: '生产' } as const
export type Risk = keyof typeof risks
export type Environment = { id: string; project_id: string; name: string; risk: Risk; builtin?: Risk }

/** 接收 project（当前项目标识）和 rows（服务端环境列表），返回原列表。归属、编号、风险或内置定义不完整时抛错。
 * 同名自定义项允许共存。每个内置风险必须且只能出现一次，避免断网或截断响应被当作可解除分配的空列表。
 */
export function checkedEnvironments(project: string, rows: Environment[]): Environment[] {
  const ids = new Set<string>()
  const builtins = new Set<Risk>()
  for (const row of rows) {
    if (!project || row.project_id !== project || typeof row.id !== 'string' || !row.id || ids.has(row.id) || !row.name?.trim() ||
        !Object.prototype.hasOwnProperty.call(risks, row.risk) ||
        (row.builtin !== undefined && (row.builtin !== row.risk || builtins.has(row.builtin)))) {
      throw new Error('环境列表与项目或风险级别不符，请重新读取')
    }
    ids.add(row.id)
    if (row.builtin) builtins.add(row.builtin)
  }
  if (builtins.size !== Object.keys(risks).length) throw new Error('环境列表不完整，请重新读取')
  return rows
}

/** 接收 d（实例快照）与 row（环境定义，未分配或引用未到达时为空），返回名称与风险是否仍一致。
 * 悬空引用可以人工解除，定义到达后必须重新打开实例，禁止沿用之前显示的未知风险。
 */
export function sameEnvironment(d: Deployment, row?: Environment): boolean {
  if (row && (row.project_id !== d.project_id || row.id !== d.environment_id)) return false
  return (d.environment_name || '') === (row?.name || '') && (d.environment_risk || '') === (row?.risk || '')
}

/** 接收 d（当前部署投影），返回是否必须进入人工确认，无异常。旧端、未到达的环境和未知风险全部保守处理。 */
export function needsEnvironmentReview(d: Deployment): boolean {
  return !d.environment_id || !d.environment_name || (d.environment_risk !== 'development' && d.environment_risk !== 'test')
}

/** 接收 d（部署实例），返回名称及固定风险，无错误。即使生产更名为测试，也必须同时呈现真实级别。 */
export function environmentLabel(d: Deployment): string {
  if (!d.environment_id) return '未分配 · 人工确认'
  const risk = d.environment_risk
  if (!d.environment_name || !risk || !Object.prototype.hasOwnProperty.call(risks, risk)) return '环境待核对 · 人工确认'
  return d.environment_name + ' · ' + risks[risk as Risk] + '风险'
}
