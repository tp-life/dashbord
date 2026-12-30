/** 本机窗口可能在后台、历史快照或离线时错过撤权通知。一次性授权直接撤销，可重新查询的资料由消费方复核。窗口状态不持久化。 */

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

/** 接收 page（文档事件源）、host（窗口事件源）与 update（接收可见性和强制重查标记的回调），返回取消订阅函数。
 * 仅用于允许重新查询的资料，不能用于提交操作。离线可能仅表示外网断开，本机工作台仍可重新核权。
 * 进入历史缓存后网络事件不能使冻结的页面重新查询，只有页面重新展示后才允许读取。 */
export function watchResourceWindow(page: EventTarget & { readonly hidden: boolean }, host: EventTarget,
  update: (visible: boolean, renew: boolean) => void) {
  let away = false
  /** 无参数或返回值。重复可见通知保留当前周期，隐藏时停止展示与请求。 */
  function visibility() { update(!away && !page.hidden, false) }
  /** 无参数或返回值。先标记页面已离开，防止此时文档仍报告可见。 */
  function hide() { away = true; visibility() }
  /** 接收 event（页面恢复事件），无返回值。历史恢复可能没有前置隐藏通知，仍需作废旧结果。 */
  function restore(event: Event) {
    away = false
    update(!page.hidden, !!(event as PageTransitionEvent).persisted)
  }
  /** 无参数或返回值。切网时不沿用原连接的授权，无论当前标签是否发生过可见性变化。 */
  function network() { update(!away && !page.hidden, true) }
  page.addEventListener('visibilitychange', visibility)
  host.addEventListener('pagehide', hide)
  host.addEventListener('pageshow', restore)
  host.addEventListener('offline', network)
  host.addEventListener('online', network)
  visibility()
  // 无参数或返回值。卸载后解除全部监听，旧项目不能再发起读取。
  return () => {
    page.removeEventListener('visibilitychange', visibility)
    host.removeEventListener('pagehide', hide)
    host.removeEventListener('pageshow', restore)
    host.removeEventListener('offline', network)
    host.removeEventListener('online', network)
  }
}
