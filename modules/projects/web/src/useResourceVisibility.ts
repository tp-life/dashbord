/** 项目资料的可见周期只存在当前窗口。切换标签或从浏览器历史恢复后，应当重新核对目录、资料和检索权限。 */
import { useLayoutEffect, useRef, useState } from 'react'
import { watchResourceWindow, watchSuspension } from './resourceSuspension'

/** 接收 discard（无参清理回调），无返回值或异常。用于无法靠重新读取恢复的单次授权。
 * 每次提交后更新回调引用，确保使用最新的请求与选择。只订阅一次，避免后台渲染重复触发撤销。
 */
export function useResourceSuspension(discard: () => void) {
  const latest = useRef(discard)
  useLayoutEffect(() => { latest.current = discard })
  useLayoutEffect(() => watchSuspension(document, window, () => latest.current()), [])
}

/** 无参数，返回可见周期和当前操作的校验函数。后台周期为零，非浏览器环境不自动申请资料。
 * 事件到达时先同步作废旧回执，再安排重新渲染。即使隐藏和恢复被合并，旧操作也不能继续关联或打开页面。 */
export function useResourceWindow() {
  const [visibility, setVisibility] = useState(() => typeof document !== 'undefined' && !document.hidden ? 1 : 0)
  const generation = useRef(1)
  const active = useRef(false)
  useLayoutEffect(() => {
    active.current = !document.hidden
    // 接收 visible（当前是否可读）、renew（是否需要更换授权周期），无返回值，不发起写入。
    const unsubscribe = watchResourceWindow(document, window, (visible, renew) => {
      if (visible && (renew || !active.current)) generation.current++
      active.current = visible
      setVisibility(visible ? generation.current : 0)
    })
    // 无参数或返回值。卸载后迟到的操作不能再导航，即使对应的项目仍在其他面板中可见。
    return () => { active.current = false; unsubscribe() }
  }, [])

  /** 无参数，返回操作是否仍属于当前可见周期。仅核对窗口状态，最终授权由资料所有者决定。 */
  function isCurrent() {
    return active.current && visibility === generation.current && !document.hidden
  }
  return { visibility, isCurrent }
}

/** 无参数，返回只读资料的当前可见周期，隐藏时为零。旧周期结果由消费方在绘制前清除。 */
export function useResourceVisibility() {
  return useResourceWindow().visibility
}
