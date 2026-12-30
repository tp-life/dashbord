/** 仓库检查进度独立渲染，避免每条 Git 回执都触发项目目录、筛选与详情重新计算。 */
import { forwardRef, useImperativeHandle, useLayoutEffect, useMemo, useRef, useState } from 'react'
import type { ProjectSummary } from './api'
import { streamSSE } from './runtime'
import { checkPriority, emptyProgress, readProgress, type CheckItem } from './repositoryProgress'

type Props = {
  list: ProjectSummary[] | null
  current?: string
  busy: (running: boolean) => void
  reload: () => Promise<void>
}
export type CheckControl = { start: () => void; cancel: () => void }
const states = { ok: '已检查', failed: '检查失败', stale: '项目已变化，已跳过' }
const pageSize = 24

/** 无参数，返回当前视口中已显示的项目标识。虚拟列表会额外挂载上下相邻分段，不能一并视为可见。 */
function visibleProjects(): string[] {
  const ids: string[] = []
  for (const button of Array.from(document.querySelectorAll<HTMLButtonElement>('button[data-project-row]'))) {
    const rect = button.getBoundingClientRect()
    if (button.dataset.projectRow && rect.width && rect.height && rect.bottom > 0 && rect.top < window.innerHeight &&
      rect.right > 0 && rect.left < window.innerWidth) ids.push(button.dataset.projectRow)
  }
  return ids
}

/** 接收 Props（目录、当前项目、忙碌回调与分页回读）和 ref（页面操作入口），返回本轮报告或空节点。
 * 运行期间允许在项目之间切换。离开模块或身份范围改变时断开旧流，任何晚到结果都不能改写新页面。 */
export const RepositoryChecks = forwardRef<CheckControl, Props>(function RepositoryChecks({ list, current, busy, reload }, ref) {
  const control = useRef<AbortController | null>(null)
  const panel = useRef<HTMLDivElement>(null)
  const [report, setReport] = useState<{
    total?: number; items: CheckItem[]; failed: number; stale: number; latest?: string; label: string
  } | null>(null)
  const [page, setPage] = useState(0)
  const names = useMemo(() => new Map((list || []).map(p => [p.id, p.name])), [list])
  useLayoutEffect(() => () => {
    control.current?.abort()
    control.current = null
    busy(false)
  }, [busy])

  /** 无参数，返回本次流消费的 Promise。取消与中断均保留已确认的逐仓回执，结束时通过分页目录回读真实落盘值。 */
  async function start() {
    if (control.current) return
    const priority = checkPriority(current, visibleProjects())
    const request = new AbortController()
    control.current = request
    const progress = emptyProgress()
    busy(true)
    setPage(0)
    let timer: ReturnType<typeof setTimeout> | undefined
    /** 接收 label（终态文案，空串表示执行中），无返回值。合并短时间内的密集推送，避免逐帧复制长列表。 */
    function publish(label = '') {
      timer = undefined
      if (control.current !== request) return
      const { total, failed, stale, latest, items } = progress
      setReport({ total, failed, stale, latest, items: Array.from(items.values()), label })
    }
    publish()
    requestAnimationFrame(() => {
      if (control.current === request) panel.current?.scrollIntoView({ block: 'nearest' })
    })
    let outcome = '连接中断，部分结果可能未收到'
    try {
      /** 接收 text（单仓事件），无返回值。解析失败中止本轮，拒绝把不完整响应解释为成功。 */
      const receive = (text: string) => {
        if (request.signal.aborted) return
        readProgress(progress, text)
        if (timer === undefined) timer = setTimeout(publish, 150)
      }
      await streamSSE('/api/projects-hub/refresh/stream', { priority }, receive, request.signal)
      if (progress.complete) outcome = progress.total ? '检查结束' : '没有需要检查的本机仓库'
    } catch (error) {
      if (request.signal.aborted) outcome = '已取消，已完成的结果保留'
      else if ([401, 403].includes((error as { status?: number }).status || 0)) outcome = '当前无权检查仓库'
      request.abort()
    } finally {
      clearTimeout(timer)
      if (control.current === request) {
        publish(outcome)
        control.current = null
        busy(false)
        void reload()
      }
    }
  }

  /** 向父页面提供启动与取消操作。取消只作用于当前请求，重复点击无副作用。 */
  useImperativeHandle(ref, () => ({ start, cancel: () => control.current?.abort() }))
  if (!report) return null
  const { items, label, total, latest, failed, stale } = report
  const recent = items.at(-1)
  return (
    <div className="mb-3 rounded-lg border border-line p-3 text-[13px]" ref={panel}>
      <div className="flex flex-wrap items-center gap-2">
        <span role="status">{label || '正在检查仓库'} · {items.length}/{total ?? '…'}</span>
        {failed > 0 && <span className="text-tone-warn">{failed} 项失败</span>}
        {stale > 0 && <span>{stale} 项已跳过</span>}
        {latest && <span className="text-muted">最近检查 {new Date(latest).toLocaleString()}</span>}
        {label ? <button type="button" className="ui-btn ui-btn-sm" onClick={() => setReport(null)}>收起报告</button>
          : <button type="button" className="ui-btn ui-btn-sm" onClick={() => control.current?.abort()}>取消检查</button>}
      </div>
      {recent && <details className="mt-2">
        <summary className="cursor-pointer truncate">逐仓结果 · {names.get(recent.id) || '项目不可见'} · {states[recent.state]}</summary>
        <ul className="mt-2 space-y-1">
          {items.slice(page * pageSize, (page + 1) * pageSize).map(item => (
            <li key={item.id} className="flex flex-wrap gap-2">
              <span className="min-w-0 flex-1 truncate">{names.get(item.id) || '项目不可见'}</span>
              <span>{states[item.state]}</span>
              <span className="text-muted">{item.checked_at ? new Date(item.checked_at).toLocaleString() : '未更新'}</span>
            </li>
          ))}
        </ul>
        {items.length > pageSize && <div className="mt-2 flex items-center gap-2">
          <button className="ui-btn ui-btn-sm" type="button" disabled={!page} onClick={() => setPage(page - 1)}>上一页</button>
          {page + 1}/{Math.ceil(items.length / pageSize)}
          <button className="ui-btn ui-btn-sm" type="button" disabled={(page + 1) * pageSize >= items.length} onClick={() => setPage(page + 1)}>下一页</button>
        </div>}
      </details>}
    </div>
  )
})
