/** Git 写入意图仅在本机当前工作树有效。权限和确认状态不写入项目数据，不参与同步或备份。 */
import { useExecutionScope } from './useExecutionScope'
import type { HubProject } from './api'
import { CAP, useCapability } from './runtime'

/**
 * 接收 project（包含项目标识和本机目录的 HubProject 子集），返回本机写权限、限制原因和延迟回调检查函数。
 * 只控制交互，真正的请求仍由宿主授权。目录未绑定或能力不可用时只读，不抛错。
 */
export function useGitWriteAccess({ id, local_dir }: Pick<HubProject, 'id' | 'local_dir'>) {
  const capability = useCapability(CAP.projectScripts)
  const available = !!local_dir && capability.available
  const isCurrent = useExecutionScope(JSON.stringify([id, local_dir]), available)
  return { available, reason: capability.reason, isCurrent }
}
