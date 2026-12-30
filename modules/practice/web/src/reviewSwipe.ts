/** 在线复习与离线下载共用的单指滑动判定。手势只负责选择等级，排期、重练和撤销全部交给评分用例。 */
import { useRef, type TouchEvent } from 'react'

/** useReviewSwipe 接收当前单元的版本标识、可否评分和评分回调，返回卡面触摸事件。纵向滚动、缩放、选中文字或换题时忽略操作。 */
export function useReviewSwipe(key: string, enabled: boolean, rate: (grade: 'again' | 'good') => void) {
  const swipe = useRef<{ x: number; y: number; key: string } | null>(null)
  /** start 接收触摸开始事件，保存已揭晓题的起点。多指与交互控件保留原生操作，无返回值。 */
  function start(event: TouchEvent<HTMLDivElement>) {
    const touch = event.touches[0]
    swipe.current = enabled && key && event.touches.length === 1 && !(event.target as Element).closest('a, button, pre, input, textarea')
      ? { x: touch.clientX, y: touch.clientY, key } : null
  }
  /** cancel 无参数，系统取消触摸后丢弃起点，避免下次点击被识别为滑动。 */
  function cancel() { swipe.current = null }
  /** finish 接收触摸结束事件，只对同一单元的一次明显横向移动触发回调。评分失败由原页面保留当前题目并提示。 */
  function finish(event: TouchEvent<HTMLDivElement>) {
    const origin = swipe.current
    cancel()
    if (!origin || !enabled || origin.key !== key || event.touches.length || event.changedTouches.length !== 1 ||
        window.getSelection()?.toString()) return
    const dx = event.changedTouches[0].clientX - origin.x
    const dy = event.changedTouches[0].clientY - origin.y
    if (Math.abs(dx) >= 80 && Math.abs(dx) > Math.abs(dy) * 2) rate(dx > 0 ? 'good' : 'again')
  }
  return { onTouchStart: start, onTouchCancel: cancel, onTouchEnd: finish }
}
