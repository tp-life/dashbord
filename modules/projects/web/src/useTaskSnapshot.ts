/** 任务视图的本机读快照。同一筛选刷新失败才保留旧数据，未授权和已失效的项目不可回看。 */
import { useCallback, useLayoutEffect, useRef, useState } from 'react'
import { useLiveEvent } from './runtime'
import { projectAccessDenied } from './projectPages'

type Reader<T> = (signal: AbortSignal) => Promise<T>
type Snapshot<T> = { read: Reader<T>; data?: T; at?: string; error?: string }

/** 接收 read（由查询参数稳定绑定的读取函数）、clear（撤权清理回调）及 schedule（是否响应日程刷新）。
 * 返回快照、错误说明和刷新入口。旧回包只能被丢弃，读取异常不会传给已完成的写请求。
 */
export function useTaskSnapshot<T>(read: Reader<T>, clear: () => void, schedule = false) {
  const [snapshot, setSnapshot] = useState<Snapshot<T>>()
  const active = useRef<Reader<T> | null>(null)
  const request = useRef<AbortController | null>(null)
  const disconnected = useRef(false)
  const timer = useRef<ReturnType<typeof setTimeout> | undefined>(undefined)

  /** 无参数，返回刷新 Promise。通过最新页面的读取函数刷新，旧草稿的保存回调不能把筛选切回打开时的条件。 */
  const load = useCallback(async () => {
    const reader = active.current
    if (!reader) return
    clearTimeout(timer.current)
    request.current?.abort()
    const control = new AbortController()
    request.current = control
    try {
      const data = await reader(control.signal)
      if (control.signal.aborted) return
      disconnected.current = false
      setSnapshot({ read: reader, data, at: new Date().toLocaleString() })
    } catch (cause) {
      if (control.signal.aborted) return
      // 聚合读取可能仍有另一条在途请求。整轮失败后取消剩余读取，不拼接两次查询的计划和里程碑。
      control.abort()
      const failure = cause as { status?: number; timeout?: boolean; message?: string }
      const revoked = projectAccessDenied(cause) || failure?.status === 404
      if (revoked) clear()
      disconnected.current = !revoked && (cause instanceof TypeError || !!failure?.timeout || failure?.status === 0)
      const error = disconnected.current ? '无法连接工作台宿主，任务未更新。' : failure?.message || '任务加载失败'
      setSnapshot(old => !revoked && old?.read === reader ? { ...old, error } : { read: reader, error })
    } finally {
      if (request.current === control) request.current = null
    }
  }, [clear])

  useLayoutEffect(() => {
    active.current = read
    disconnected.current = false
    /** 无参数与返回值。只恢复当前查询失败的读快照。断网时的鉴权拒绝不得通过重连恢复旧页面，
     * 在途刷新继续由原请求处理，避免打断看板移动后正在等待的重读。 */
    function reconnect() {
      if (disconnected.current && !request.current) void load()
    }
    window.addEventListener('online', reconnect)
    void load()
    return () => {
      window.removeEventListener('online', reconnect)
      active.current = null
      clearTimeout(timer.current)
      request.current?.abort()
    }
  }, [load, read])
  useLiveEvent(event => {
    if (event.type !== 'projects.changed' && event.type !== 'reset' && !(schedule && event.type === 'schedule.changed')) return
    clearTimeout(timer.current)
    timer.current = setTimeout(load, 300)
  })
  const current = snapshot?.read === read ? snapshot : undefined
  const error = current?.error ? current.error + (current.at ? ' 正在显示上次成功读取的数据（' + current.at + '）。' : '') : ''
  return { data: current?.data, error, load }
}
