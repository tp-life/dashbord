/** 研发概览只读取项目列表及限量计划摘要。运行状态和请求控制器留在内存，不产生偏好、同步或备份。 */
import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { ArrowRight, CheckSquare, Download, Flag, GitBranch, Loader2 } from 'lucide-react'
import { canPull } from './batchTargets'
import { useProjectBatch } from './useProjectBatch'
import { Card, Pill, useLiveEvent } from './runtime'
import { isDirty, isOverdue, planApi, relTime, STATUS_LABEL, type DevelopmentSummary, type HubProject } from './api'
import { dueLabel } from './PlanTab'
import { projectColor } from './visual'

/**
 * 接收未归档的项目列表、列表刷新函数和项目、任务、列表导航回调，返回可独立使用的研发概览。
 * 项目列表和计划摘要独立加载，任何一项请求失败时仍显示另一项，并允许单独重试。
 */
export function DevOverviewSection({
  projects, onReload, onOpenProject, onOpenProjects, onOpenTasks,
}: {
  projects: HubProject[] | null
  onReload: () => Promise<void>
  onOpenProject: (id: string, ref?: string) => void
  onOpenProjects: () => void
  onOpenTasks: () => void
}) {
  const { run, busy: pulling } = useProjectBatch()
  const [summary, setSummary] = useState<DevelopmentSummary | null>(null)
  const [failed, setFailed] = useState(false)
  const pending = useRef<AbortController | null>(null)
  const timer = useRef<ReturnType<typeof setTimeout> | undefined>(undefined)

  /** 无参数或返回值。取消过期读取并独立报告摘要错误，已取消的迟到响应不得改变视图。 */
  const load = useCallback(() => {
    pending.current?.abort()
    const request = new AbortController()
    pending.current = request
    setFailed(false)
    planApi.development(request.signal).then(
      (data) => { if (!request.signal.aborted) setSummary(data) },
      () => { if (!request.signal.aborted) setFailed(true) },
    )
  }, [])

  // 批量同步可能连续通知多个项目。合并同一批更新并在离开页面时取消，避免后台堆积扫描。
  useEffect(() => {
    load()
    return () => {
      clearTimeout(timer.current)
      pending.current?.abort()
    }
  }, [load])
  useLiveEvent((event) => {
    if (event.type !== 'projects.changed' && event.type !== 'reset') return
    clearTimeout(timer.current)
    timer.current = setTimeout(load, 350)
  })

  const tasks = summary?.tasks ?? []
  const milestones = summary?.milestones ?? []

  const attention = useMemo(() => {
    // 以项目快照计算显示优先级。先提示读取失败和冲突，再展示修改和分支差异，无状态的项目不参与。
    const score = (p: HubProject) => {
      const g = p.git
      if (!g) return 0
      let s = 0
      if (g.error) s += 100
      if ((g.conflicted || 0) > 0) s += 90
      if (isDirty(g)) s += 40 + g.changed + g.untracked
      if (g.behind > 0) s += 30 + g.behind
      if (g.ahead > 0) s += 20 + g.ahead
      if (p.pinned) s += 5
      return s
    }
    return (projects ?? [])
      .map((p) => ({ p, s: score(p) }))
      .filter((x) => x.s >= 20)
      .sort((a, b) => b.s - a.s)
      .slice(0, 6)
      .map((x) => x.p)
  }, [projects])

  // 概览只展示前六项，不能将未展示的仓库顺带拉取。
  const pullable = attention.filter(canPull)

  return (
    <div className="space-y-3">
      <div className="flex flex-wrap items-center justify-between gap-2 pt-1">
        <h2 className="text-[15px] font-semibold text-ink">继续工作</h2>
        <div className="flex flex-wrap items-center gap-2">
          {pullable.length > 0 && (
            <button type="button" className="ui-btn h-7 px-2.5 text-[12px]" disabled={pulling} onClick={() => void run('pull_behind', pullable, onReload)}>
              {pulling ? <Loader2 className="h-3 w-3 animate-spin" /> : <Download className="h-3 w-3" />}
              拉取落后仓库 ({pullable.length})
            </button>
          )}
          <button type="button" className="ui-btn ui-btn-ghost h-7 px-2 text-[12px]" onClick={onOpenTasks}>
            <CheckSquare className="h-3.5 w-3.5" /> 全部任务
          </button>
          <button type="button" className="ui-btn ui-btn-ghost h-7 px-2 text-[12px]" onClick={onOpenProjects}>
            全部项目 <ArrowRight className="h-3.5 w-3.5" />
          </button>
        </div>
      </div>

      {failed && (
        <div role="alert" className="flex items-center gap-3 text-[13px] text-tone-warn">
          计划暂时无法更新。{summary && '当前显示的是上次加载的计划。'}
          <button type="button" onClick={load} className="ui-btn ui-btn-sm">重试</button>
        </div>
      )}
      {!summary && !failed && <p role="status" className="text-[13px] text-muted">正在读取计划…</p>}
      {summary && (
        <Card title="待办与进行中" flush>
          {tasks.length === 0 && <p className="px-4 py-3 text-[13px] text-muted">没有未完成的任务。</p>}
          {tasks.map((task) => {
            const overdue = isOverdue(task)
            return (
              <button type="button" key={task.id} onClick={() => onOpenProject(task.project_id, `task:${task.id}`)}
                className="flex w-full items-center gap-3 border-b border-hairline-soft px-4 py-2.5 text-left text-[13px] last:border-b-0 hover:bg-surface">
                <Pill tone={task.status === 'doing' ? 'info' : 'neutral'}>{STATUS_LABEL[task.status]}</Pill>
                <span className="min-w-0 flex-1 truncate font-medium text-ink">{task.title}</span>
                <span className="max-w-[30%] truncate text-[12px] text-muted">{task.project_name}</span>
                {task.due_at && <span className={`shrink-0 text-[12px] ${overdue ? 'text-tone-error' : 'text-muted'}`}>
                  {dueLabel(task.due_at, task.all_day)}{overdue && ' · 逾期'}
                </span>}
              </button>
            )
          })}
        </Card>
      )}

      <div className={`grid gap-4 ${attention.length > 0 && milestones.length > 0 ? 'lg:grid-cols-2' : ''}`}>
        {attention.length > 0 && (
          <Card title={`待处理仓库 · ${attention.length}`} flush>
            {attention.map((p) => {
              const g = p.git
              const dirty = g ? g.changed + g.untracked + (g.conflicted || 0) : 0
              return (
                <button
                  key={p.id}
                  type="button"
                  onClick={() => onOpenProject(p.id)}
                  className="flex w-full items-center gap-2.5 border-b border-hairline-soft px-4 py-2.5 text-left last:border-b-0 hover:bg-surface"
                >
                  <GitBranch className="h-3.5 w-3.5 shrink-0 text-muted" />
                  <div className="min-w-0 flex-1">
                    <div className="truncate text-[13px] font-medium text-ink">{p.name}</div>
                    <div className="truncate font-mono text-[11.5px] text-muted">
                      {g?.error ? <span className="text-tone-error">{g.error}</span> : `${g?.branch || ''}${g?.head_at ? ` · ${relTime(g.head_at)}` : ''}`}
                    </div>
                  </div>
                  <div className="flex shrink-0 items-center gap-1">
                    {dirty > 0 && <Pill tone="warn" dot>{dirty} 改动</Pill>}
                    {g && g.ahead > 0 && <Pill tone="warn">↑{g.ahead}</Pill>}
                    {g && g.behind > 0 && <Pill tone="info">↓{g.behind}</Pill>}
                  </div>
                </button>
              )
            })}
          </Card>
        )}

        {milestones.length > 0 && (
          <Card
            title={`近期里程碑 · ${milestones.length}`}
            flush
            actions={
              <button type="button" className="ui-btn ui-btn-ghost h-7 px-2 text-[12px]" onClick={onOpenTasks}>
                全部任务
              </button>
            }
          >
            {milestones.slice(0, 5).map((m) => {
              const overdue = isOverdue({ due_at: m.due_at, all_day: true, status: 'todo' })
              const pct = m.total_tasks > 0 ? Math.round((m.done_tasks / m.total_tasks) * 100) : 0
              const c = projectColor(m.project_id)
              return (
                <button
                  key={m.id}
                  type="button"
                  onClick={() => onOpenProject(m.project_id, `milestone:${m.id}`)}
                  className="block w-full border-b border-hairline-soft px-4 py-2.5 text-left last:border-b-0 hover:bg-surface"
                >
                  <div className="flex items-center gap-2 text-[13px]">
                    <Flag className="h-3.5 w-3.5 shrink-0" style={{ color: overdue ? 'var(--color-tone-error-bright)' : c.fg }} />
                    <span className="truncate font-medium text-ink">{m.title}</span>
                    <span className="rounded px-1.5 py-0.5 text-[10.5px]" style={{ background: c.bg, color: c.fg }}>
                      {m.project_name}
                    </span>
                    <span className={`ml-auto shrink-0 text-[11.5px] ${overdue ? 'font-medium text-tone-error' : 'text-muted'}`}>
                      {m.due_at ? dueLabel(m.due_at, true) + (overdue ? ' · 逾期' : '') : '未定日期'}
                    </span>
                  </div>
                  <div className="mt-1.5 flex items-center gap-2">
                    <div className="h-1.5 flex-1 overflow-hidden rounded-full bg-surface-sunken">
                      <div className="h-full rounded-full" style={{ width: `${pct}%`, background: overdue ? 'var(--color-tone-error-bright)' : c.fg }} />
                    </div>
                    <span className="font-mono text-[11px] text-muted">
                      {m.done_tasks}/{m.total_tasks}
                    </span>
                  </div>
                </button>
              )
            })}
          </Card>
        )}
      </div>
    </div>
  )
}
