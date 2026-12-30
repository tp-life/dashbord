/** 部署编辑与外部操作共用本机版本预检。版本与待办均由服务器提供，页面不自行生成或保存。 */
import { api, type Deployment } from './runtime'

/** 页面只提示恢复本机登记，不引导重复创建、发布或修改远端资源。 */
export const deploymentPendingNotice = '实例已保存在本机，跨设备同步待登记。请检查存储后重启补登。'

/**
 * 在独立的外部操作开始前核对用户见到的目标，读取期间不锁住数据库。
 * @param expected Deployment，表单打开时的实例及绑定。
 * @param version string，最近一次成功保存的版本，默认使用表单原版本。
 * @returns Promise<void>，目标与版本一致时完成。
 * @throws 查询失败、目标缺失或版本变化时终止，后端配置写入仍须再次核对版本。
 */
export async function confirmDeploymentVersion(expected: Deployment, version = expected.updated_at): Promise<void> {
  const current = await api<Deployment>(`/api/deployments/${encodeURIComponent(expected.id)}`)
  if (!version || current.updated_at !== version || current.id !== expected.id ||
    current.host_id !== expected.host_id || current.project_id !== expected.project_id || current.host_missing) {
    throw new Error('实例配置或关联已变化，请刷新后重新核对目标')
  }
}
