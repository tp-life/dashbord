// 工作台摘要只在组件可见期间读取，不落盘、不进同步。账户撤权时清空数据，网络失败时保留操作入口并允许重试。
import { useCallback, useEffect, useState } from 'react'
import { authLostEvent } from '@workbench/shell'
import type { TodayPlan } from './api'
import { api, useLiveEvent } from './runtime'
import { lockEvent } from './studyWorkspace'
import { useReviewRollover } from './useReviewRollover'

type Goal = { id: string; title: string; done: number; skipped: number; total: number; next?: string; learning: boolean; deadline?: string }
type Concept = { id: string; name: string; step: string; scene: string; level: number }
type Report = { id: string; title: string; kind: string; date: string; through: string }
type Day = { date: string; count: number }
type Rows<T> = { items: T[]; zone: string; refresh_after: number }
type Summary = { today: TodayPlan; goals: Rows<Goal>; knowledge: Rows<Concept>; reports: Rows<Report>; heatmap: Rows<Day> }

// 今日学习和每日一题复用同一批次的在途请求。完成后立即释放，重新进入首页必须重新核对身份与最新计划。
let pending: Promise<TodayPlan> | undefined

/** today 无参数，返回当前批次的今日推荐请求。服务端拒绝或超时向调用方传播，旧响应不能清除新一轮请求。 */
function today() {
  if (!pending) {
    const task = api<TodayPlan>('/api/practice/today', { cache: 'no-store', timeoutMs: 12000 })
    pending = task
    /** release 无参数，清除当前批次的共享引用，无返回值，不取消同批其他组件的读取。 */
    function release() { if (pending === task) pending = undefined }
    void task.then(release, release)
  }
  return pending
}

/** useHomeSummary 接收固定组件类别和页面激活标志，返回最新快照、失败标记和重试函数。错误不展示旧账号的内容。
 * 同步事件、日界和手工重试均使上次请求失效。切走和登出立即放弃回调，避免迟到的明文恢复到另一个工作区。
 */
export function useHomeSummary<K extends keyof Summary>(part: K, active: boolean) {
  const [data, show] = useState<Summary[K]>()
  const [failed, fail] = useState(false)
  const [version, refresh] = useState(0)
  /** reload 无参数，开启新一轮读取，无返回值或存储副作用。两块今日组件在同一轮渲染后重新合并请求。 */
  const reload = useCallback(() => {
    if (part === 'today') pending = undefined
    refresh(n => n + 1)
  }, [part])
  useLiveEvent(event => {
    if (active && (event.type === 'practice.changed' || event.type === 'reset')) reload()
  })
  useReviewRollover(active ? data : undefined, reload)
  useEffect(() => {
    if (!active) { show(undefined); return }
    const ctl = new AbortController()
    const zone = Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC'
    const task = part === 'today' ? today() : api<Summary[K]>('/api/practice/home?part=' + part + '&zone=' + encodeURIComponent(zone),
      { cache: 'no-store', signal: ctl.signal, timeoutMs: 12000 })
    fail(false)
    task.then(value => { if (!ctl.signal.aborted) show(value as Summary[K]) })
      .catch(() => { if (!ctl.signal.aborted) { show(undefined); fail(true) } })
    /** revoke 无参数，撤销在途读取并清空此组件的摘要，无返回值。即使接口已经完成也不能继续使用旧明文。 */
    function revoke() {
      pending = undefined
      ctl.abort()
      show(undefined)
      fail(true)
    }
    const events = [authLostEvent(), lockEvent, 'dashbord:logout']
    for (const name of events) window.addEventListener(name, revoke)
    window.addEventListener('online', reload)
    return () => {
      // 切走时解除共享引用。已挂载的另一块仍能完成本轮读取，下一次进入首页不会接手上个工作区的在途响应。
      if (pending === task) pending = undefined
      ctl.abort()
      for (const name of events) window.removeEventListener(name, revoke)
      window.removeEventListener('online', reload)
    }
  }, [active, part, version, reload])
  return { data, failed, reload }
}
