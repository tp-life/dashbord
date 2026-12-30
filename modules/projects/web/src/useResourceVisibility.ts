/** 项目资料的可见周期只存在当前窗口。切换标签或从浏览器历史恢复后，应当重新核对目录、资料和检索权限。 */
import { useEffect, useLayoutEffect, useRef, useState } from 'react'
import { watchSuspension } from './resourceSuspension'

/** 接收 discard（无参清理回调），无返回值或异常。用于无法靠重新读取恢复的单次授权。
 * 每次提交后更新回调引用，确保使用最新的请求与选择。只订阅一次，避免后台渲染重复触发撤销。
 */
export function useResourceSuspension(discard: () => void) {
  const latest = useRef(discard)
  useLayoutEffect(() => { latest.current = discard })
  useLayoutEffect(() => watchSuspension(document, window, () => latest.current()), [])
}

/** 无参数，返回本次可见周期的正整数，后台返回零，无异常。非浏览器渲染不自动申请资料。
 * 页面可能在冻结时错过权限事件。即使隐藏和恢复被合并为一次渲染，也要让新请求与旧投影属于不同周期。
 */
export function useResourceVisibility() {
  const [cycle, setCycle] = useState(() => typeof document !== 'undefined' && !document.hidden ? 1 : -1)
  useEffect(() => {
    /** 无参数，撤销当前周期的展示资格，无返回值或异常。重复隐藏通知不产生额外刷新。 */
    function hide() { setCycle(value => -Math.abs(value)) }
    /** 无参数，按文档当前可见性切换周期，无返回值或异常。普通聚焦不改变周期。 */
    function update() {
      if (document.hidden) hide()
      else setCycle(value => value < 0 ? 1 - value : value)
    }
    /** 接收 event（浏览器历史恢复事件），无返回值或异常。恢复快照时即使未收到隐藏通知也要重新读取。 */
    function restore(event: PageTransitionEvent) {
      if (event.persisted) hide()
      update()
    }
    document.addEventListener('visibilitychange', update)
    window.addEventListener('pagehide', hide)
    window.addEventListener('pageshow', restore)
    update()
    // 无参数，卸载时解除本组件的三个事件订阅，无返回值或异常。
    return () => {
      document.removeEventListener('visibilitychange', update)
      window.removeEventListener('pagehide', hide)
      window.removeEventListener('pageshow', restore)
    }
  }, [])
  return Math.max(cycle, 0)
}
