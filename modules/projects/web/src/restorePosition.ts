/** 项目目录和计划视图共用的本机焦点恢复，仅操作当前页面的滚动容器。 */
/** 接收 node（原生按钮）与 top（离开前相对视口的纵坐标），无返回值。
 * 宿主可能使用内部滚动容器。只移动最近的可滚动父级，窗口尺寸改变后仍保证焦点在可见范围内。
 */
export function restorePosition(node: HTMLButtonElement, top: number) {
  node.focus({ preventScroll: true })
  let parent = node.parentElement
  while (parent && parent !== document.body) {
    if (/(auto|scroll)/.test(getComputedStyle(parent).overflowY) && parent.scrollHeight > parent.clientHeight) break
    parent = parent.parentElement
  }
  const frame = parent && parent !== document.body ? parent : null
  const rect = node.getBoundingClientRect()
  const bounds = frame?.getBoundingClientRect()
  const min = Math.max(0, bounds?.top ?? 0)
  const max = Math.min(window.innerHeight, bounds?.bottom ?? window.innerHeight) - rect.height
  const delta = rect.top - Math.max(min, Math.min(max, top))
  if (frame) frame.scrollTop += delta
  else window.scrollBy(0, delta)
}
