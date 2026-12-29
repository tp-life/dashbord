/** 部署侧的项目配置协议。只经宿主能力总线调用，缺少提供者时保留本地草稿和已有实例。 */
import type { Project } from './hostTypes'
import { getDeployContext } from './setup'

/** 无参数，返回宿主为本模块绑定的能力客户端。调用者身份由宿主注入，卸载后不缓存旧客户端。 */
function projectBroker() {
  const ctx = getDeployContext()
  if (!ctx) throw new Error('项目配置能力未就绪')
  return ctx.capabilities
}

/** 无参数，返回可部署项目的配置数组。缺失、未授权与网络错误由页面展示，不能解释为删除。 */
export async function listProjectConfigs(): Promise<Project[]> {
  return projectBroker().call<Record<string, never>, Project[]>('projects.list_deployment_configs.v1', {})
}

/** 接收 operation（创建或修改）和 draft（表单草稿），返回保存后的配置，能力拒绝或版本冲突直接传回页面。 */
async function save(operation: 'create' | 'update', draft: Partial<Project>): Promise<Project> {
  const request = { operation, draft }
  return projectBroker().call<typeof request, Project>('projects.save_deployment_config.v1', request)
}

/** 以表单 draft（Partial<Project>）创建模板，返回所有者生成的标识和配置。请求失败不自动重试以免重复创建。 */
export function createProjectConfig(draft: Partial<Project>): Promise<Project> {
  return save('create', draft)
}

/** 以 draft（Partial<Project>）中的原始标识和版本提交表单，返回已提交配置。缺少版本或冲突时拒绝覆盖。 */
export async function updateProjectConfig(draft: Partial<Project>): Promise<Project> {
  if (!draft.id || !draft.updated_at) throw new Error('缺少项目版本，请刷新后重新编辑')
  return save('update', draft)
}
