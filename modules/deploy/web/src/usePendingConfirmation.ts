/** 部署确认只保留在当前可见页面。窗口切换、断网或目标更新时，丢弃未提交的回执号或许可号。 */
import { useEffect, useState } from 'react'
import { useLiveEvent } from './runtime'

/** 无参数，返回待确认的标识字符串及其更新函数。只清除页面状态，不取消已发出的命令，也不发起网络请求。 */
export function usePendingConfirmation() {
  const [confirmed, setConfirmed] = useState('')
  /** 接收实时事件，权限或配置可能变化时清除勾选，无返回值和异常。 */
  useLiveEvent(event => {
    if (['deploy.configuration.changed', 'deploy.environments.changed', 'hosts.changed', 'projects.changed', 'features.changed', 'reset'].includes(event.type)) {
      setConfirmed('')
    }
  })
  // 仅在有未提交的选择时监听，关闭弹窗或清除选择后移除监听。恢复页面时必须主动重新核对。
  useEffect(() => {
    if (!confirmed) return
    /** 无参数、无返回值。撤销页面上的临时确认，服务端的在途请求仍按原任务收尾。 */
    const clear = () => setConfirmed('')
    window.addEventListener('blur', clear)
    window.addEventListener('pagehide', clear)
    window.addEventListener('offline', clear)
    document.addEventListener('visibilitychange', clear)
    return () => {
      window.removeEventListener('blur', clear)
      window.removeEventListener('pagehide', clear)
      window.removeEventListener('offline', clear)
      document.removeEventListener('visibilitychange', clear)
    }
  }, [confirmed])
  return [confirmed, setConfirmed] as const
}
