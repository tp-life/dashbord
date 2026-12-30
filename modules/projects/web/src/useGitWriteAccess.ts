/** Git 写入意图仅在本机当前工作树有效。权限和确认状态不写入项目数据，不参与同步或备份。 */
import { useExecutionScope } from './useExecutionScope'
import { useResourceWindow } from './useResourceVisibility'
import type { HubProject } from './api'
import { CAP, useCapability } from './runtime'

/**
 * 接收 project（包含项目标识和本机目录的 HubProject 子集），返回本机写权限、限制原因和延迟回调检查函数。
 * 只控制交互，真正的请求仍由宿主授权。目录未绑定或能力不可用时只读，不抛错。
 */
export function useGitWriteAccess({ id, local_dir, archived }: Pick<HubProject, 'id' | 'local_dir' | 'archived'>) {
  const capability = useCapability(CAP.projectScripts)
  const page = useResourceWindow()
  const available = !!local_dir && !archived && capability.available
  const authorized = useExecutionScope(JSON.stringify([id, local_dir]), available)
  /** 无参数，返回当前确认是否仍在原可见周期和授权范围内。切回同一窗口不能恢复旧确认，无异常。 */
  function isCurrent() {
    return authorized() && page.isCurrent()
  }
  return { available, reason: archived ? '已归档项目仅可查看' : capability.reason, isCurrent }
}
