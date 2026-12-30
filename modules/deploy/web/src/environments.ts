/** 部署环境使用本模块的稳定标识，不解析主机名、实例名或外部项目配置来推断风险。 */
import type { Deployment } from './hostTypes'

export const risks = { development: '开发', test: '测试', staging: '预发', production: '生产' } as const
export type Risk = keyof typeof risks
export type Environment = { id: string; project_id: string; name: string; risk: Risk; builtin?: Risk }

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
