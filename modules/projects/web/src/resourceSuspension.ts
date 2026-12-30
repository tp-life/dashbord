/** 本机窗口可能在后台、历史快照或离线时错过撤权通知。仅通知消费方丢弃临时授权，不持久化任何状态。 */

/** 接收 page（文档事件源）、host（窗口事件源）、discard（无参撤权回调），返回解除订阅的函数。
 * 在隐藏通知到达时同步中止请求，不能等 React 重绘后才阻止下载。历史快照可能缺少隐藏通知，
 * 恢复时再清一次。回调须可重复执行且不抛错，普通聚焦、恢复联网均不自动申请资料。
 */
export function watchSuspension(page: EventTarget & { readonly hidden: boolean }, host: EventTarget, discard: () => void) {
  /** 无参数和返回值。只处理进入后台的通知，避免正常恢复时误删刚开始的操作。 */
  function visibility() {
    if (page.hidden) discard()
  }
  /** 接收 event（浏览器页面事件），无返回值或异常。普通首次展示不影响当前授权。 */
  function restore(event: Event) {
    if ((event as PageTransitionEvent).persisted) discard()
  }
  page.addEventListener('visibilitychange', visibility)
  host.addEventListener('pagehide', discard)
  host.addEventListener('pageshow', restore)
  host.addEventListener('offline', discard)
  visibility()
  // 无参数、无返回值或异常。卸载后旧项目不得响应新窗口的授权变化。
  return () => {
    page.removeEventListener('visibilitychange', visibility)
    host.removeEventListener('pagehide', discard)
    host.removeEventListener('pageshow', restore)
    host.removeEventListener('offline', discard)
  }
}
