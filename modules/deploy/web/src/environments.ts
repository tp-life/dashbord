/** 部署环境使用本模块的稳定标识，不解析主机名、实例名或外部项目配置来推断风险。 */
import type { Deployment } from './hostTypes'

export const risks = { development: '开发', test: '测试', staging: '预发', production: '生产' } as const
export type Risk = keyof typeof risks
export type Environment = { id: string; project_id: string; name: string; risk: Risk; builtin?: Risk }

/** 接收 value（unknown，接口返回的文本），返回是否为已去除首尾空白的非空字符串。无异常，拒绝数组隐式转换。 */
function validText(value: unknown): value is string {
  return typeof value === 'string' && !!value && value.trim() === value && !/\p{Cc}/u.test(value)
}

/** 接收 value（unknown，环境风险），返回是否为本模块支持的风险字面量，缺失或格式不合法返回假。 */
function validRisk(value: unknown): value is Risk {
  return typeof value === 'string' && Object.prototype.hasOwnProperty.call(risks, value)
}

/** 接收 value（unknown，环境显示名），按服务端的 Unicode 字符数限制返回是否合法，无异常。 */
function validName(value: unknown): value is string {
  return validText(value) && Array.from(value).length <= 48
}

/** 接收 project（当前项目标识）和 rows（服务端环境列表），返回原列表。归属、编号、风险或内置定义不完整时抛错。
 * 同名自定义项允许共存。每个内置风险必须且只能出现一次，避免断网或截断响应被当作可解除分配的空列表。
 */
export function checkedEnvironments(project: string, rows: Environment[]): Environment[] {
  const ids = new Set<string>()
  const builtins = new Set<Risk>()
  if (!validText(project) || !Array.isArray(rows)) throw new Error('环境列表不完整，请重新读取')
  for (const row of rows) {
    if (row?.project_id !== project || !validText(row.id) || ids.has(row.id) ||
        !validName(row.name) || !validRisk(row.risk) ||
        (row.builtin !== undefined && (row.builtin !== row.risk || builtins.has(row.builtin)))) {
      throw new Error('环境列表与项目或风险级别不符，请重新读取')
    }
    ids.add(row.id)
    if (row.builtin) builtins.add(row.builtin)
  }
  if (builtins.size !== Object.keys(risks).length) throw new Error('环境列表不完整，请重新读取')
  return rows
}

/** 接收 expected（Environment，用户选定的定义）及 current（Environment，可缺失的最新定义）。
 * 返回两个快照的身份、风险与名称是否全部匹配。缺失时返回假，不能将同名自定义项替代内置项。 */
export function sameDefinition(expected: Environment, current?: Environment): boolean {
  return !!current && current.id === expected.id && current.project_id === expected.project_id && current.name === expected.name &&
    current.risk === expected.risk && current.builtin === expected.builtin
}

/** 接收 initial（Deployment，打开弹窗的实例）、fresh（Deployment，重新读取的实例）与 rows（Environment[]，最新定义）。
 * 返回原实例是否仍可编辑，无异常。定义和实例可分别同步，必须同时核对原版本、关联编号与展示的名称和风险。 */
export function sameAssignment(initial: Deployment, fresh: Deployment, rows: Environment[]): boolean {
  return !!initial.updated_at && fresh?.id === initial.id && fresh.project_id === initial.project_id &&
    fresh.host_id === initial.host_id && fresh.updated_at === initial.updated_at &&
    (fresh.environment_id ?? '') === (initial.environment_id ?? '') &&
    (fresh.environment_name ?? '') === (initial.environment_name ?? '') &&
    (fresh.environment_risk ?? '') === (initial.environment_risk ?? '') &&
    sameEnvironment(initial, rows.find(row => row.id === initial.environment_id))
}

/** 接收 d（实例快照）与 row（环境定义，未分配或引用未到达时为空），返回名称与风险是否仍一致。
 * 悬空引用可以人工解除，定义到达后必须重新打开实例，禁止沿用之前显示的未知风险。
 */
export function sameEnvironment(d: Deployment, row?: Environment): boolean {
  if (row && (row.project_id !== d.project_id || row.id !== d.environment_id)) return false
  return (d.environment_name ?? '') === (row?.name ?? '') && (d.environment_risk ?? '') === (row?.risk ?? '')
}

/** 接收 d（当前部署投影），返回是否必须进入人工确认，无异常。旧端、未到达的环境和未知风险全部保守处理。 */
export function needsEnvironmentReview(d: Deployment): boolean {
  return !validText(d.environment_id) || !validName(d.environment_name) ||
    (d.environment_risk !== 'development' && d.environment_risk !== 'test')
}

/** 接收 d（部署实例），返回名称及固定风险，无错误。即使生产更名为测试，也必须同时呈现真实级别。 */
export function environmentLabel(d: Deployment): string {
  if (!d.environment_id) return '未分配 · 人工确认'
  const risk = d.environment_risk
  if (!validText(d.environment_id) || !validName(d.environment_name) ||
      !validRisk(risk)) return '环境待核对 · 人工确认'
  return d.environment_name + ' · ' + risks[risk] + '风险'
}
