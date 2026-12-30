/** 学习日与目标页共享的本机解锁状态。只传递当前会话中的不可导出密钥，不在地址、站点存储或跨窗口消息中携带。 */
import { authLostEvent } from '@workbench/shell'
import { useEffect, useRef } from 'react'

export type StudyIdentity = { scope: string; key: CryptoKey }
export type StudyWorkspace = ReturnType<typeof useStudyWorkspace>
// 兼容先前已打开的目标页，沿用其撤销通知名称。
export const lockEvent = 'practice:lock-goals-v1'

/** useStudyWorkspace 接收学习模块是否仍启用且活跃的布尔值，返回当前会话的内存密钥引用。没有持久化写入。
 * 仅允许同一工作区内切换学习页签时继续离线编辑。离开模块、身份失效或注销都释放密钥，不能仅凭本机密文解锁。
 */
export function useStudyWorkspace(enabled: boolean) {
  const session = useRef<StudyIdentity | undefined>(undefined)
  useEffect(() => {
    if (!enabled) session.current = undefined
    // 同源标签共享登录态，另一页可能正在离线阅读。通知只含撤销指令，不携带目标、身份或密钥。
    // 其他页只执行本地撤销，不重复发送，以免多窗口循环广播。
    let channel: BroadcastChannel | undefined
    try { channel = new BroadcastChannel(lockEvent) } catch { /* 浏览器禁止广播时，沿用当前页注销与请求身份核对。 */ }
    /** receive 无参数，撤销本机解锁并通知正在编辑的表单，无返回值或存储错误。 */
    function receive() {
      session.current = undefined
      window.dispatchEvent(new Event(lockEvent))
    }
    /** revoke 无参数，注销时清空本页并通知同源窗口，无返回值。浏览器不支持广播时仍清空本页。 */
    function revoke() {
      receive()
      channel?.postMessage('lock')
    }
    const event = authLostEvent()
    channel?.addEventListener('message', receive)
    window.addEventListener(event, revoke)
    window.addEventListener('dashbord:logout', revoke)
    return () => {
      session.current = undefined
      channel?.close()
      window.removeEventListener(event, revoke)
      window.removeEventListener('dashbord:logout', revoke)
    }
  }, [enabled])
  return session
}
