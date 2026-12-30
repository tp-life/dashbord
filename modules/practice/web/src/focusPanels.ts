// 专注面板尺寸只适合本浏览器的屏幕，属于本机窗口状态，不进入学习同步、设备备份或共享偏好。
import { useState } from 'react'

/** usePanelSize 接收面板名 name、默认尺寸 initial 和边界 min、max，返回本机尺寸及调整函数。受限浏览器回退到本页内存。 */
export function usePanelSize(name: 'split' | 'route', initial: number, min: number, max: number) {
  const key = 'practice.focus.' + name
  const [size, setSize] = useState(() => {
    try {
      const cached = Number(localStorage.getItem(key))
      if (Number.isFinite(cached) && cached >= min && cached <= max) return cached
    } catch {
      /* 隐私浏览禁用存储时仍可拖动。 */
    }
    return initial
  })
  /** resize 接收目标尺寸 value，按可读范围保存整数，无返回值。直接在用户调整时写入，立即切换任务也不会丢掉最后一次调整。 */
  function resize(value: number) {
    if (!Number.isFinite(value)) return
    const next = Math.min(max, Math.max(min, Math.round(value)))
    if (next === size) return
    setSize(next)
    try {
      localStorage.setItem(key, String(next))
    } catch {
      /* 存储失败不影响本次布局。 */
    }
  }
  return [size, resize] as const
}
