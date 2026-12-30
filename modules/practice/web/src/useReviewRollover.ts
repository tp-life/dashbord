/** 复习日界以服务端返回的剩余秒数为准，避免浏览器旅行换区或夏令时造成重复派发。 */
import { useEffect } from 'react'

/** useReviewRollover 接收最新响应对象和重读回调，无返回值。页面休眠后恢复可见性时补读，失败留给调用方提示。 */
export function useReviewRollover(snapshot: { refresh_after?: number } | null | undefined, reload: () => void) {
  useEffect(() => {
    if (!snapshot?.refresh_after) return
    const delay = snapshot.refresh_after * 1000 + 250
    const due = Date.now() + delay
    let fired = false
    /** refresh 无参数，在页面可见且未处理时重读一次，无返回值。离线期间保留事件，联网后再尝试。 */
    const refresh = () => {
      if (fired || document.hidden || !navigator.onLine || Date.now() < due) return
      fired = true
      reload()
    }
    const timer = window.setTimeout(refresh, delay)
    document.addEventListener('visibilitychange', refresh)
    window.addEventListener('online', refresh)
    return () => {
      window.clearTimeout(timer)
      document.removeEventListener('visibilitychange', refresh)
      window.removeEventListener('online', refresh)
    }
  }, [snapshot, reload])
}
