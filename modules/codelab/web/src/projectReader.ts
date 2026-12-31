/** 项目深读入口只保留本次定位请求和阅读窗口。回执及关闭函数属于本机运行状态，不持久化、同步或备份。 */
import type { CleanupFn, ModalOptions, WorkbenchModuleContext } from '@workbench/sdk'
import type { CodelabFrontendCapabilities } from './contract'

const capability = 'codelab.open_project_file.v1'
type Reader = CodelabFrontendCapabilities[typeof capability]

/** 接收 ctx（宿主模块上下文）与 render（按仓库标识、目标位置生成弹窗内容的函数）。
 * 返回能力及监听的清理函数。宿主注册失败向上传递，取消的定位不会在恢复权限后自动重试。 */
export function registerProjectReader(ctx: WorkbenchModuleContext, render: (repo: string, target: Reader['req']) => ModalOptions['render']): CleanupFn {
  let disposed = false
  let pending: AbortController | undefined
  let close: CleanupFn | undefined

  /** 无参数，返回项目和阅读模块是否仍启用且可读取本机文件，不抛异常。最终权限还须由服务端核实。 */
  function allowed() {
    return !disposed && ctx.features.enabled('projects') && ctx.features.enabled(ctx.moduleId) && ctx.features.allows('deploy.fs')
  }

  /** 无参数、返回值或异常。先移除旧请求身份再取消网络等待，即使响应已在事件队列里也不能打开窗口。 */
  function cancel() {
    const previous = pending
    pending = undefined
    previous?.abort()
  }

  /** 无参数和返回值。停用或注销时同时撤销已打开的阅读窗口。宿主关闭接口可重复调用。 */
  function revoke() {
    cancel()
    close?.()
    close = undefined
  }

  /** 接收 req（项目内的文件定位消息）和 meta（宿主认证的调用者标识），返回本次是否打开。
   * 不接受调用方指定的本机目录，拒绝陌生调用者。正常请求错误交由项目页面降级处理。 */
  async function open(req: Reader['req'], meta: { callerId: string }): Promise<Reader['res']> {
    if (meta.callerId !== 'projects') throw new Error('无权打开项目源码')
    if (!allowed() || document.hidden || close || pending) return { opened: false }
    const target = { project_id: req.project_id, file: req.file, head: req.head, line: req.line }
    const request = new AbortController()
    pending = request
    // 调用方等待二十秒。在其超时前取消本地查询，避免调用方已经降级后突然弹出旧文件。
    // 已撤销的调用可能仍在等待底层响应。它的定时器只能取消自己，不能影响后来重新发起的请求。
    const timer = setTimeout(() => { if (pending === request) cancel() }, 16000)
    try {
      const reply = await ctx.apiFetch<{ repo_id: string }>('/api/codelab/project-reader', {
        method: 'POST', cache: 'no-store', signal: request.signal, body: JSON.stringify(target),
      })
      if (pending !== request || !allowed() || document.hidden || !reply.repo_id) return { opened: false }
      // 关闭动画可能晚于下一次授权。旧弹窗的回调只能释放自己的句柄，不能解除新窗口的撤权保护。
      const dismiss = ctx.ui.openModal({
        title: '源码阅读',
        render: render(reply.repo_id, target),
        onClose: () => { if (close === dismiss) close = undefined },
      })
      close = dismiss
      return { opened: true }
    } catch (error) {
      if (request.signal.aborted) return { opened: false }
      throw error
    } finally {
      clearTimeout(timer)
      if (pending === request) pending = undefined
    }
  }

  // 事件通知先于宿主开关快照刷新。先取消在途操作，随后仅在确实撤权时关闭已打开的窗口。
  const unregister = ctx.capabilities.provide<Reader['req'], Reader['res']>(capability, open)
  const offFeatures = ctx.features.subscribe(() => { if (!allowed()) revoke() })
  const offEvents = ctx.events.subscribe(event => {
    if (event.type === 'reset') revoke()
    else if (event.type === 'features.changed' || event.type === 'projects.changed' || event.type === 'codelab.changed') cancel()
  })
  const offRoute = ctx.route.subscribe(cancel)
  /** 无参数、返回值或异常。仅撤回尚未打开的请求，普通切窗不丢弃正在编辑的批注。 */
  function visibility() {
    if (document.hidden) cancel()
  }
  document.addEventListener('visibilitychange', visibility)
  window.addEventListener('offline', cancel)
  window.addEventListener('pagehide', cancel)
  // 无参数和返回值。先将旧注册永久置为失效，再释放本次注册独占的弹窗与监听。
  return () => {
    disposed = true
    revoke()
    unregister()
    offEvents()
    offFeatures()
    offRoute()
    document.removeEventListener('visibilitychange', visibility)
    window.removeEventListener('offline', cancel)
    window.removeEventListener('pagehide', cancel)
  }
}
