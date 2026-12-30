/** 研发概览与独立浏览页使用同一份只读计划协议。可见时跟随项目变更和工作区换日，离开后取消请求。 */
import { useCallback, useEffect, useRef, useState } from 'react'
import { api, Card, Page, PageHeader, useLiveEvent } from './runtime'
import type { ProjectSummary } from './api'
import {
  agendaDelay, agendaDue, agendaKey, agendaPath, agendaSession, type AgendaFilter, type AgendaItem, type AgendaPage, type AgendaSession, type AgendaView,
} from './agendaModel'

type Open = (id: string, ref: string) => void
const titles = { today: '今日截止', milestones: '里程碑', recent: '最近计划动态' }

/** 接收 path（当前条件对应的请求地址），返回同一范围的结果与重试回调。撤权立即清除旧标题，其他错误仅保留同范围快照。 */
function useAgenda(path: string) {
  const [snapshot, setSnapshot] = useState<{ path: string; data?: AgendaPage; failed?: boolean }>()
  const request = useRef<AbortController | null>(null)
  const delay = useRef<ReturnType<typeof setTimeout> | undefined>(undefined)

  /** 无参数，返回当前范围的读取任务。后发请求取代前一轮，取消后即使网络迟到也不能回填旧页。 */
  const reload = useCallback(async () => {
    if (document.hidden) return
    request.current?.abort()
    const control = new AbortController()
    request.current = control
    try {
      const data = await api<AgendaPage>(path, { cache: 'no-store', timeoutMs: 10000, signal: control.signal })
      if (!control.signal.aborted) setSnapshot({ path, data })
    } catch (e) {
      if (control.signal.aborted) return
      const status = (e as { status?: number })?.status
      setSnapshot(old => ({ path, failed: true, data: status === 401 || status === 403 || old?.path !== path ? undefined : old.data }))
    }
  }, [path])
  useEffect(() => {
    void reload()
    document.addEventListener('visibilitychange', reload)
    return () => {
      request.current?.abort()
      clearTimeout(delay.current)
      document.removeEventListener('visibilitychange', reload)
    }
  }, [reload])
  useLiveEvent(event => {
    if (event.type !== 'projects.changed' && event.type !== 'reset') return
    clearTimeout(delay.current)
    delay.current = setTimeout(reload, 350)
  })
  const current = snapshot?.path === path ? snapshot : undefined
  const page = current?.data
  useEffect(() => {
    if (!page || current?.failed) return
    // 只在下一次精确截止或工作区跨日时重读。异地设备可能有时钟偏差，避免重复立即触发。
    const wait = agendaDelay(page)
    if (wait === null) return
    const timeout = setTimeout(reload, wait)
    return () => clearTimeout(timeout)
  }, [reload, page, current?.failed])
  return { ...current, reload }
}

/** 接收 item（计划项），返回其当前状态标签。最近动态只陈述当前事实，不根据更新时间推断发生了哪种操作。 */
function statusLabel(item: AgendaItem) {
  if (item.status === 'done') return '已完成'
  if (item.kind === 'milestone') return '未关闭'
  return item.status === 'doing' ? '进行中' : '未完成'
}

/** 接收视图、可选会话与项目目录、导航及展开回调，返回计划卡片。无会话时仅读取概览前六条，失败允许独立重试。 */
export function AgendaCard({ view, session, projects, onOpen, onExpand }: {
  view: AgendaView
  session?: AgendaSession
  projects?: ProjectSummary[]
  onOpen: Open
  onExpand?: () => void
}) {
  const [filter, setFilter] = useState(() => session?.filter ?? agendaSession().filter)
  const { data, failed, reload } = useAgenda(agendaPath(view, session ? filter : undefined))
  const container = useRef<HTMLDivElement>(null)
  const restore = useRef(session?.anchor)

  /** 接收 patch（局部筛选），无返回值。修改项目或状态回到第一页，不能沿用原筛选下的行位置。 */
  const change = useCallback((patch: Partial<AgendaFilter>) => {
    if (!session) return
    restore.current = session.anchor = undefined
    session.filter = { ...session.filter, page: 0, ...patch }
    setFilter(session.filter)
  }, [session])
  useEffect(() => {
    if (!data || !session) return
    const changedDay = view === 'today' && session.day && session.day !== data.day
    session.day = data.day
    // 上次访问的日期或最后一页已失效时回到开头，不将空页解释为当前筛选没有数据。
    if (filter.page && (changedDay || !data.items.length)) {
      change({ page: 0 })
      return
    }
    if (!restore.current) return
    const index = data.items.findIndex(item => agendaKey(item) === restore.current)
    restore.current = undefined
    const target = container.current?.querySelectorAll<HTMLButtonElement>('[data-project-key-item]')[index]
    target?.focus({ preventScroll: true })
    target?.scrollIntoView({ block: 'nearest', behavior: 'instant' })
  }, [data, session, filter.page, change, view])

  /** 接收 item（用户选择的当前记录），无返回值。仅在实际导航时记住稳定身份，刷新和翻页都不能改变最近访问。 */
  function open(item: AgendaItem) {
    if (session) session.anchor = agendaKey(item)
    onOpen(item.project_id, item.kind + ':' + item.id)
  }

  return (
    <Card title={titles[view] + (view === 'today' && data ? ' · ' + data.day : '')} flush
      actions={onExpand && <button type="button" className="ui-btn ui-btn-sm" onClick={onExpand}>查看全部</button>}>
      {session && <div className="flex flex-wrap items-center gap-2 px-4 py-2">
        <select aria-label="筛选项目" className="ui-input min-h-9 max-w-full" value={filter.project} onChange={event => change({ project: event.target.value })}>
          <option value="">全部活动项目</option>
          {filter.project && !projects?.some(p => p.id === filter.project) && <option value={filter.project}>项目已不可用</option>}
          {projects?.map(p => <option key={p.id} value={p.id}>{p.name} · {p.slug}</option>)}
        </select>
        <select aria-label="完成状态" className="ui-input min-h-9" value={filter.state}
          onChange={event => change({ state: event.target.value as AgendaFilter['state'] })}>
          <option value="open">未完成</option><option value="done">已完成</option><option value="all">全部状态</option>
        </select>
      </div>}
      {failed && <div role="alert" className="px-4 py-2 text-[13px] text-tone-warn">
        计划读取失败。{data && '保留上次读取的记录。'} <button type="button" className="ui-btn ui-btn-sm" onClick={reload}>重试</button>
      </div>}
      {!data && !failed && <p role="status" className="px-4 py-3 text-[13px] text-muted">正在读取计划…</p>}
      {data && !data.items.length && <p className="px-4 py-3 text-[13px] text-muted">
        {view === 'today' && filter.state === 'open' ? '没有今天截止的未完成事项。' : '当前范围暂无计划记录。'}
      </p>}
      <div ref={container}>
        {data?.items.map(item => (
          <button type="button" key={agendaKey(item)} data-project-key-item onClick={() => open(item)}
            className="flex min-h-11 w-full flex-wrap items-center gap-x-3 gap-y-1 border-t border-hairline-soft px-4 py-2 text-left hover:bg-surface">
            <span className="min-w-0 flex-[1_1_12rem]">
              <span className="block truncate text-[13px] font-medium text-ink">{item.title}</span>
              <span className="block truncate text-[12px] text-muted">{item.project_name} · {item.kind === 'task' ? '任务' : '里程碑'} · {statusLabel(item)}</span>
            </span>
            <span className={item.overdue && view !== 'recent' ? 'text-[12px] text-tone-error' : 'text-[12px] text-muted'}>
              {view === 'recent' ? new Date(item.updated_at).toLocaleString() : agendaDue(item)}
            </span>
          </button>
        ))}
      </div>
      {session && (!!filter.page || data?.more) && <div className="flex items-center justify-end gap-3 px-4 py-2 text-[12px] text-muted">
        <button type="button" className="ui-btn ui-btn-sm" disabled={!filter.page} onClick={() => change({ page: filter.page - 1 })}>上一页</button>
        第 {filter.page + 1} 页
        <button type="button" className="ui-btn ui-btn-sm" disabled={!data?.more} onClick={() => change({ page: filter.page + 1 })}>下一页</button>
      </div>}
    </Card>
  )
}

/** 接收 view（今日或里程碑）、session（页内会话）、projects（活动项目）与 onOpen（详情导航），返回独立页面。无写入或额外授权。 */
export function ProjectAgendaPage({ view, session, projects, onOpen }: {
  view: 'today' | 'milestones'
  session: AgendaSession
  projects: ProjectSummary[]
  onOpen: Open
}) {
  return <Page>
    <PageHeader title={titles[view]} description={view === 'today'
      ? '按工作区日期汇总任务和里程碑的截止时间。个人日程安排独立管理。'
      : '查看各项目的里程碑，点击名称进入对应计划。未定日期的里程碑排在同状态末尾。'} />
    <AgendaCard view={view} session={session} projects={projects} onOpen={onOpen} />
  </Page>
}
