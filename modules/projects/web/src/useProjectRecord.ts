/** 完整项目资料仅保留在当前选择的内存中。切换项目或失去权限后不继续保留旧配置。 */
import { useCallback, useLayoutEffect, useRef, useState } from 'react'
import { projectsApi, type HubProject, type ProjectSummary } from './api'
import { projectAccessDenied } from './projectPages'

type RecordState = { id: string; value?: HubProject; failed?: string; retryOnReconnect?: boolean; loadedAt?: string }

/**
 * 接收 id（详情路由标识，空串表示未选中）、summary（可能晚于详情到达的摘要）、missing（完整目录中缺失）和 onDenied（当前会话撤权回调）。
 * 返回当前项目、失败说明、重新读取和本地回执处理。只有同一目录的临时读取失败可保留已打开的编辑器。
 * 旧页面回执、取消和切换路径不能让旧工作树恢复可操作状态。
 */
export function useProjectRecord(id: string, summary: ProjectSummary | undefined, missing: boolean, onDenied: () => void) {
  const [state, setState] = useState<RecordState>({ id: '' })
  const request = useRef<AbortController | null>(null)
  const last = useRef<RecordState>({ id: '' })
  const version = summary?.updated_at
  const directory = summary?.local_dir

  /** 接收 next（本次详情状态），无返回值。同步记录已接受的回执，避免紧随其后的目录刷新重新请求同一版本。 */
  const replace = useCallback((next: RecordState) => {
    last.current = next
    setState(next)
  }, [])

  /** 接收 value（服务端确认的完整项目），无返回值。先取消在途只读请求，迟到的旧回复不得覆盖已保存的配置。 */
  const accept = useCallback((value: HubProject) => {
    if (value.id !== id || last.current.id !== id) return
    request.current?.abort()
    replace({ id, value, loadedAt: new Date().toLocaleString() })
  }, [id, replace])

  /** 无参数，返回当前标识的读取 Promise。断连保留同路径内容，鉴权失败、缺失或回收时移除详情。 */
  const retry = useCallback(async () => {
    request.current?.abort()
    if (!id) {
      replace({ id })
      return
    }
    const control = new AbortController()
    request.current = control
    const old = last.current
    const retain = !missing && old.id === id && old.value && (directory === undefined || old.value.local_dir === directory)
    const previous = retain ? { id, value: old.value, loadedAt: old.loadedAt } : { id }
    replace(previous)
    try {
      const item = await projectsApi.detail(id, control.signal)
      if (!control.signal.aborted) replace({ id, value: item, loadedAt: new Date().toLocaleString() })
    } catch (error) {
      if (control.signal.aborted) return
      const status = (error as { status?: number })?.status
      // 单项不存在只撤下该详情。明确撤权则必须停止整个旧会话，不能把停用模块的 409 当成断网保留旧配置。
      if (projectAccessDenied(error)) {
        replace({ id })
        onDenied()
      } else if (status === 404) {
        replace({ id, failed: '项目不存在或已移入回收站。' })
      } else {
        // 只有传输中断或超时才跟随重连。路径不一致、解密错误和目标已回收须由用户核对后手动重读。
        const retryOnReconnect = error instanceof TypeError || (error as { timeout?: boolean })?.timeout === true
        replace({ ...previous, retryOnReconnect, failed: '项目详情暂时无法读取，请核对连接和本机配置。' })
      }
    }
  }, [id, directory, missing, replace, onDenied])

  useLayoutEffect(() => {
    const previous = last.current
    // 新目录只更新 Git 缓存时无需重新解密项目配置，当前详情的实时工作树由自己的状态请求负责。
    if (missing || !id || previous.id !== id || !previous.value || previous.failed ||
        (version !== undefined && (previous.value.updated_at !== version || previous.value.local_dir !== directory))) {
      void retry()
    }
    return () => request.current?.abort()
  }, [id, version, directory, missing, retry])

  const selected = state.id === id ? state : undefined
  // 目录已读到相同版本时，重连不会触发上面的版本效应。仅为当前失败的详情监听重连，每次只尝试读取一次。
  useLayoutEffect(() => {
    if (!id || !selected?.retryOnReconnect) return
    /** 无参数和返回值。新请求或手动保存已接管时跳过，避免用旧回调取消正在读取的新版本。 */
    function reconnect() {
      if (last.current.id === id && last.current.retryOnReconnect) void retry()
    }
    window.addEventListener('online', reconnect)
    return () => window.removeEventListener('online', reconnect)
  }, [id, selected?.retryOnReconnect, retry])

  // 路径变更时布局效应在浏览器绘制前移除旧资料。成功的单项读取可能比目录更新，不用旧目录屏蔽新详情。
  return {
    current: selected?.value,
    failed: selected?.failed, loadedAt: selected?.loadedAt, retry, accept,
  }
}
