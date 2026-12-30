/** 可见区按片段挂载项目行。观测器和测量高度只属于本次列表展示，不持久化或同步。 */
import { useLayoutEffect, useRef, useState, type ReactNode } from 'react'
import type { Layout, WindowEntry } from './projectList'

/**
 * 接收 entries（该段行）、layout（布局）、force（键盘或返回定位需要）、first（首段）及 render（行渲染回调）。
 * 返回占位或真实内容。浏览器缺少可见区接口时保留所有行，不影响可访问性和操作范围。
 */
export function ProjectWindow({ entries, layout, force, first, render }: {
  entries: WindowEntry[]
  layout: Layout
  force: boolean
  first: boolean
  render: (entry: WindowEntry) => ReactNode
}) {
  const root = useRef<HTMLDivElement>(null)
  const [visible, setVisible] = useState(first || typeof IntersectionObserver === 'undefined')
  const [focused, setFocused] = useState(false)
  const [height, setHeight] = useState(0)
  const mounted = visible || force || focused
  const cards = layout === 'cards'

  /** 无参数，返回停止观察的清理函数。预挂载上下两侧内容，避免切换滚动容器后手动维护窗口偏移。 */
  useLayoutEffect(() => {
    const node = root.current
    if (!node || typeof IntersectionObserver === 'undefined') return
    const observer = new IntersectionObserver(items => {
      const latest = items.at(-1)
      if (latest) setVisible(latest.isIntersecting)
    }, { rootMargin: '800px 0px' })
    observer.observe(node)
    return () => observer.disconnect()
  }, [])

  /** 无参数，返回测量清理函数。仅测量真实内容，避免占位高度在窗口缩放时反复覆盖最后一次实际高度。 */
  useLayoutEffect(() => {
    const node = root.current
    if (!mounted || !node) return
    /** 无参数和返回值。保留换行、宽度和多标签带来的真实高度，卸载时维持滚动锚点。 */
    function measure() {
      if (node) setHeight(node.getBoundingClientRect().height)
    }
    measure()
    if (typeof ResizeObserver === 'undefined') return
    const observer = new ResizeObserver(measure)
    observer.observe(node)
    return () => observer.disconnect()
  }, [mounted, entries, layout])

  // 未测量的卡片根据响应式列数估算整行高度。常规行按密度估算，分组标题不使用项目行高度。
  const estimate = entries.reduce((sum, entry) => sum + (!entry.project ? 40 : layout === 'compact' ? 48 : 86), 0)
  const rows = entries.length
  const placeholder = height ? { height } : cards ? undefined : { height: estimate }
  return <div ref={root} style={mounted ? undefined : placeholder}
    onFocusCapture={() => setFocused(true)} onBlurCapture={event => {
      if (!event.currentTarget.contains(event.relatedTarget)) setFocused(false)
    }}
    className={mounted && cards ? 'grid grid-cols-1 gap-3 md:grid-cols-2 xl:grid-cols-3' : undefined}>
    {mounted ? entries.map(render) : cards && !height ? (
      <div aria-hidden>
        <div className="md:hidden" style={{ height: rows * 210 }} />
        <div className="hidden md:block xl:hidden" style={{ height: Math.ceil(rows / 2) * 210 }} />
        <div className="hidden xl:block" style={{ height: Math.ceil(rows / 3) * 210 }} />
      </div>
    ) : null}
  </div>
}
