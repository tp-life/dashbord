/** 看板内部拖动时补足浏览器缺失的纵向边缘滚动。鼠标坐标和动画仅存在于本次拖动，不写入同步或备份。 */
import { verticalScroller } from './restorePosition'

/** 接收 board（当前看板元素）与 clearMarker（清除旧落点的无参函数），返回解绑函数。
 * 只在拖动源仍属于当前快照时安装。找不到可滚动容器或页面不可见时不滚动，无业务异常。 */
export function watchBoardDrag(board: HTMLElement, clearMarker: () => void) {
  const viewport = verticalScroller(board)
  const scroller = viewport ?? document.scrollingElement
  let frame = 0
  let x = 0
  let y = 0
  let lastOver = 0
  let lastFrame = 0
  let waitUntil = 0
  let previousTop = 0
  let direction = 0

  /** 无参数和返回值。离开边缘、外部拖动取消或窗口失焦后撤销动画，重复调用安全。 */
  function stop() {
    cancelAnimationFrame(frame)
    frame = 0
    direction = 0
    clearMarker()
  }

  /** 接收 now（浏览器帧时钟，毫秒），无返回值。悬停过期、滚动到底或遮挡时停止，不沿用上次命中。 */
  function tick(now: number) {
    frame = 0
    // 浏览器静止悬停时仍会周期发送 dragover。丢失 dragend 时也不能让页面无限滚动。
    if (!scroller || document.hidden || now - lastOver > 800 || !board.contains(document.elementFromPoint(x, y))) {
      stop()
      return
    }
    const bounds = viewport?.getBoundingClientRect()
    const top = Math.max(0, bounds?.top ?? 0)
    const bottom = Math.min(window.innerHeight, bounds?.bottom ?? window.innerHeight)
    const band = Math.min(40, (bottom - top) / 3)
    const edge = y - top < bottom - y ? -1 : 1
    const distance = edge < 0 ? y - top : bottom - y
    if (distance < 0 || distance >= band) {
      // 普通卡片悬停只停掉动画，放置线要保留到用户离开该卡或产生实际滚动。
      direction = 0
      return
    }

    // 先给浏览器 200 毫秒启动原生滚动。原生、滚轮或其他来源改变位置时重新等待，避免两种速度叠加。
    const current = scroller.scrollTop
    if (direction !== edge || current !== previousTop) waitUntil = now + 200
    direction = edge
    if (now >= waitUntil) {
      // 按帧间隔换算速度，限制长帧的单次步长。滚动后原卡可能被虚拟段替换，立即撤掉旧指示线。
      const speed = 0.2 + (1 - distance / band) * 0.9
      scroller.scrollTop = current + edge * speed * Math.min(32, now - lastFrame)
      if (scroller.scrollTop === current) {
        stop()
        return
      }
      clearMarker()
    }
    previousTop = scroller.scrollTop
    lastFrame = now
    frame = requestAnimationFrame(tick)
  }

  /** 接收 event（原生拖动事件），无返回值。只记录指针，能否放置仍由列的实时命中校验决定。 */
  function track(event: DragEvent) {
    x = event.clientX
    y = event.clientY
    lastOver = performance.now()
    if (!frame) frame = requestAnimationFrame(tick)
  }

  /** 接收 event（原生离开事件），无返回值。在卡片之间移动时保留计时，离开看板立即停止。 */
  function leave(event: DragEvent) {
    if (!(event.relatedTarget instanceof Node) || !board.contains(event.relatedTarget)) stop()
  }

  board.addEventListener('dragover', track)
  board.addEventListener('dragleave', leave)
  window.addEventListener('scroll', clearMarker, true)
  window.addEventListener('resize', stop)
  window.addEventListener('blur', stop)
  window.addEventListener('drop', stop, true)
  window.addEventListener('dragend', stop, true)
  /** 无参数和返回值。快照失效或组件卸载时一并释放页面监听与当前动画，无需等待下一帧。 */
  return () => {
    stop()
    board.removeEventListener('dragover', track)
    board.removeEventListener('dragleave', leave)
    window.removeEventListener('scroll', clearMarker, true)
    window.removeEventListener('resize', stop)
    window.removeEventListener('blur', stop)
    window.removeEventListener('drop', stop, true)
    window.removeEventListener('dragend', stop, true)
  }
}
