/** Git 写入意图仅在本机当前工作树有效。权限和确认状态不写入项目数据，不参与同步或备份。 */
import { useLayoutEffect, useMemo, useRef } from 'react'
import type { HubProject } from './api'
import { CAP, useCapability } from './runtime'

/**
 * 接收 project（包含项目标识和本机目录的 HubProject 子集），返回本机写权限、限制原因和延迟回调检查函数。
 * 只控制交互，真正的请求仍由宿主授权。目录未绑定或能力不可用时只读，不抛错。
 */
export function useGitWriteAccess({ id, local_dir }: Pick<HubProject, 'id' | 'local_dir'>) {
  const capability = useCapability(CAP.projectScripts)
  const available = !!local_dir && capability.available
  // 比较对象身份，防止“切走再切回”或“撤权后再授权”让旧弹窗重新合法。只在渲染提交后发布新身份，
  // 避免未完成的并发渲染提前使当前页面的确认失效。宿主弹窗可能活得比发起操作的面板更久。
  const scope = useMemo(() => ({ id, local_dir, available }), [id, local_dir, available])
  const active = useRef<typeof scope | null>(null)
  useLayoutEffect(() => {
    active.current = scope
    return () => { active.current = null }
  }, [scope])

  /** 无参数，返回发起操作时的工作树和权限是否仍有效。组件卸载后返回假，不发请求。 */
  function isCurrent() {
    return available && active.current === scope
  }
  return { available, reason: capability.reason, isCurrent }
}
