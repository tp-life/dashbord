/** 部署配置只由项目所有者调用自己的认证接口。调用者身份来自宿主，不能由表单指定。 */
import type { shellApi } from '@workbench/shell'
import type { Project } from './hostTypes'

const endpoint = '/api/projects-hub/deployment/v1'

/** 保存操作显式区分创建与修改，防止缺少标识的旧草稿被误当成新服务。 */
type DeploymentSave = { operation: 'create' | 'update'; draft: Partial<Project> }

/** 接收宿主认证请求函数 api（typeof shellApi），返回两个独立的能力处理函数。装配时不读数据，无错误。 */
export function deploymentConfigHandlers(api: typeof shellApi) {
  /** 请求体为空，meta（宿主调用信息）必须标明部署模块。返回可部署配置列表，未授权或查询失败时拒绝。 */
  async function list(_input: Record<string, never>, meta: { callerId: string }): Promise<Project[]> {
    if (meta.callerId !== 'deploy') throw new Error('无权读取项目部署配置')
    return api<Project[]>(endpoint)
  }

  /**
   * 按 req（DeploymentSave）和 meta（宿主调用信息）保存配置，返回项目所有者确认的版本。
   * 不补读或替换草稿版本。拒绝越权调用和无版本更新，数据库冲突或网络失败由编辑器展示。
   */
  async function save(req: DeploymentSave, meta: { callerId: string }): Promise<Project> {
    if (meta.callerId !== 'deploy') throw new Error('无权修改项目部署配置')
    const { operation, draft } = req
    const body = JSON.stringify(draft)
    if (operation === 'create') return api<Project>(endpoint, { method: 'POST', body })
    if (operation !== 'update' || !draft.id || !draft.updated_at) throw new Error('缺少项目版本，请刷新后重新编辑')
    return api<Project>(`${endpoint}/${encodeURIComponent(draft.id)}`, { method: 'PUT', body })
  }

  return { list, save }
}
