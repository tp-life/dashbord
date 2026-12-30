/** 项目目录和计划视图共用的本机焦点恢复，仅操作当前页面的滚动容器。 */
/**
 * 接收 node（已挂载的行或容器元素），返回排除入场平移后的视口纵坐标，单位为 CSS 像素。
 * 不支持动画查询时沿用当前几何位置。仅在记忆和恢复焦点时取样，不在滚动或逐行渲染时扫描祖先。
 */
export function positionTop(node: HTMLElement): number {
  let top = node.getBoundingClientRect().top
  if (typeof node.getAnimations !== 'function' || typeof KeyframeEffect === 'undefined' || typeof DOMMatrixReadOnly === 'undefined') return top
  // 页面切换时宿主内容可能还在向上平移。把当前帧的位移写入滚动量会导致动画结束后行位置漂移。
  // 只处理结束时回到原位的纵向平移，保留虚拟列表的静态定位、缩放和其他持续变换。
  for (let parent = node.parentElement; parent; parent = parent.parentElement) {
    /** 接收 animation（浏览器动画实例），返回是否为祖先自身的入场动画。忽略伪元素和缺少关键帧的效果。 */
    const entering = parent.getAnimations().some(animation => {
      const effect = animation.effect
      if (animation.playState !== 'running' || !(effect instanceof KeyframeEffect) || effect.target !== parent || effect.pseudoElement) return false
      const frames = effect.getKeyframes()
      return frames.at(-1)?.transform === 'none' && String(frames[0]?.transform).startsWith('translateY(')
    })
    if (!entering) continue
    const transform = getComputedStyle(parent).transform
    if (transform === 'none') continue
    const matrix = new DOMMatrixReadOnly(transform)
    if (matrix.is2D && matrix.a === 1 && matrix.b === 0 && matrix.c === 0 && matrix.d === 1 && matrix.e === 0) {
      top -= matrix.f
    }
  }
  return top
}

/** 接收 node（起始元素），返回最近的可纵向滚动父元素。仅支持横向滚动的看板不拦截查找，窗口滚动时返回 null，无异常。 */
export function verticalScroller(node: HTMLElement) {
  let parent = node.parentElement
  while (parent && parent !== document.body) {
    if (/(auto|scroll)/.test(getComputedStyle(parent).overflowY) && parent.scrollHeight > parent.clientHeight) break
    parent = parent.parentElement
  }
  return parent && parent !== document.body ? parent : null
}

/** 接收 node（原生按钮）与 top（离开前相对视口的纵坐标数值），无返回值。
 * 宿主可能使用内部滚动容器。只移动最近的可滚动父级，找不到时回退到窗口，尺寸改变后将目标限制在可见范围内。
 */
export function restorePosition(node: HTMLButtonElement, top: number) {
  node.focus({ preventScroll: true })
  const frame = verticalScroller(node)
  // 恢复与记录使用同一坐标系，一次完成定位。不能等动画结束再滚动，以免覆盖用户随后的操作。
  const frameTop = frame ? positionTop(frame) : 0
  const min = Math.max(0, frameTop)
  const bottom = frame ? frameTop + frame.getBoundingClientRect().height : window.innerHeight
  const max = Math.min(window.innerHeight, bottom) - node.getBoundingClientRect().height
  const delta = positionTop(node) - Math.max(min, Math.min(max, top))
  if (frame) frame.scrollTop += delta
  else window.scrollBy(0, delta)
}
