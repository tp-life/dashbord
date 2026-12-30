/** 按实际可用内容宽度切换项目工具栏，桌面分栏和移动设备共用同一判断。测量值只在本次挂载有效。 */
import { useLayoutEffect, useRef, useState } from 'react'

/** 接收 width（像素阈值），返回容器引用和窄屏标记。环境缺少尺寸观察器时仍按窗口变化重算，不写入同步偏好。 */
export function useNarrowPanel(width: number) {
  const ref = useRef<HTMLDivElement>(null)
  const [narrow, setNarrow] = useState(false)
  /** 首次绘制前测量。后台标签页宽度为零时保留原状态，避免模块恢复时闪动或丢失正在操作的控件。 */
  useLayoutEffect(() => {
    const node = ref.current
    if (!node) return
    /** 无参数和返回值。只在跨越阈值时变化，不把连续的拖动尺寸传入项目列表。 */
    const measure = () => {
      if (node.clientWidth > 0) setNarrow(node.clientWidth < width)
    }
    measure()
    if (typeof ResizeObserver === 'undefined') {
      window.addEventListener('resize', measure)
      return () => window.removeEventListener('resize', measure)
    }
    const observer = new ResizeObserver(measure)
    observer.observe(node)
    return () => observer.disconnect()
  }, [width])
  return { ref, narrow }
}
