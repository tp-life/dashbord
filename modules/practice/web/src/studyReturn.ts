/** 学习内页的返回位置只在本次模块会话中有效。属于本机界面运行态，不写磁盘、同步或备份。 */
import { createContext, useContext, useEffect, useLayoutEffect, useMemo, useState, type MouseEvent } from 'react'
import { lockEvent } from './studyWorkspace'

type Filters = { concept: string; scene: string; cause: string; onlyOpen: boolean }
type Page = 'today' | 'groups'
type Point = { key: string; top: number; until?: number; filters?: Filters }
export const StudyReturn = createContext<Map<Page, Point> | undefined>(undefined)

/** useStudyReturn 接收学习区是否可用的布尔值，返回两个页面共用的临时定位表。退出、切换身份时清空，无网络或存储错误。 */
export function useStudyReturn(enabled: boolean) {
  const points = useMemo(() => new Map<Page, Point>(), [enabled])
  useEffect(() => {
    /** clear 无参数，撤销当前浏览会话的位置记录，无返回值或异常。 */
    function clear() { points.clear() }
    window.addEventListener(lockEvent, clear)
    return () => {
      clear()
      window.removeEventListener(lockEvent, clear)
    }
  }, [points])
  return points
}

/** useReturnPoint 接收来源页 page 和数据是否就绪的标志 ready，返回上次筛选及导航前的记录函数。
 * 只定位本次请求仍返回的操作。解决或改因后定位到筛选栏，不重新显示过期数据。没有记录时沿用浏览器默认行为。
 */
export function useReturnPoint(page: Page, ready: boolean) {
  const points = useContext(StudyReturn)
  const [saved] = useState(() => {
    const point = points?.get(page)
    return point && (!point.until || point.until > performance.now()) ? point : undefined
  })
  useLayoutEffect(() => {
    if (!ready || !saved || !points || points.get(page) !== saved) return
    // 同一批刷新中建议可能短暂卸载。期限从首次可定位开始计算，重挂载不能延长窗口。
    saved.until ??= performance.now() + 1200
    const remaining = saved.until - performance.now()
    if (remaining <= 0) {
      points.delete(page)
      return
    }
    const { top } = saved
    // 错因、场景等来自用户输入。逐一比对属性，避免把任意文本拼接进选择器。
    const target = Array.from(document.querySelectorAll<HTMLElement>('[data-study-return]')).find(el => el.dataset.studyReturn === saved.key)
      ?? document.querySelector<HTMLElement>('[data-study-fallback="' + page + '"]')
    if (!target) return
    const detail = target.closest('details')
    if (detail) detail.open = true
    let parent = target.parentElement
    while (parent && !/^(auto|scroll)$/.test(getComputedStyle(parent).overflowY)) parent = parent.parentElement
    const container = parent ?? document.scrollingElement
    if (!container) return
    // 上方卡片分批到达，入场位移和浏览器自动锚定还可能在尺寸不变时移动操作。
    // 只在返回后的短窗口内按帧核对一个元素，忽略不足一像素的舍入偏差，用户操作后立即停止。
    let frame = 0
    /** align 无参数，按按钮与视口的偏差调整真实滚动容器，无返回值。布局受限时由浏览器截断到可滚动范围。 */
    function align() {
      if (!target?.isConnected || !container) return
      const delta = target.getBoundingClientRect().top - top
      if (Math.abs(delta) >= 1) container.scrollTop += delta
      frame = requestAnimationFrame(align)
    }
    const events = ['touchstart', 'pointerdown', 'wheel', 'keydown']
    /** stop 无参数，遇到手动操作或超时放弃本次位置，不能清除随后点击的新入口，无返回值或外部错误。 */
    function stop() {
      if (points?.get(page) === saved) points?.delete(page)
      cleanup()
    }
    /** cleanup 无参数，释放短期布局监听与定时器。异步数据临时卸载时保留原期限，无返回值或异常。 */
    function cleanup() {
      cancelAnimationFrame(frame)
      clearTimeout(timer)
      for (const event of events) window.removeEventListener(event, stop, true)
    }
    const timer = window.setTimeout(stop, remaining)
    for (const event of events) window.addEventListener(event, stop, true)
    align()
    return cleanup
  }, [page, points, ready, saved])

  /** remember 接收点击事件 e 和可选分组筛选 filters，记录有标识的导航操作，无返回值。新标签页和非导航点击不改变返回点。 */
  function remember(e: MouseEvent<HTMLElement>, filters?: Filters) {
    const key = e.currentTarget.dataset.studyReturn
    if (key && !e.metaKey && !e.ctrlKey && !e.shiftKey && !e.altKey) {
      points?.set(page, { key, filters, top: e.currentTarget.getBoundingClientRect().top })
    }
  }
  return { filters: saved?.filters, remember }
}
