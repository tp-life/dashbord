/** 全部任务视图只展示同一轮查询的任务与里程碑。未确认的任务表单由项目的本机草稿入口处理。 */
import { useCallback, useEffect, useMemo, useState } from 'react'
import { CalendarDays, CheckCircle2, Circle, Flag, FolderGit2, Kanban, List, Plus } from 'lucide-react'
import { useShell } from './runtime'
import { GateLabel } from './TaskDependencies'
import { useTaskSnapshot } from './useTaskSnapshot'
import { Card, EmptyState, Notice, Page, PageHeader, SearchField, Segmented, Toolbar } from './runtime'
import { taskTypeLabel, type TaskType } from './taskTypes'
import { TaskTypeBadge, TaskTypeFilter } from './TaskTypeControls'
import { quickTaskEnter } from './projectShortcuts'
import { useQuickTask } from './useQuickTask'
import {
  isOverdue,
  planApi,
  PRIORITY_LABEL,
  STATUS_LABEL,
  taskInput,
  type AggregatedTask,
  type ProjectSummary,
  type TaskStatus,
} from './api'
import { TaskDrawers, useTaskEditors } from './TaskDrawers'
import { taskKey } from './taskSessions'
import { dueLabel } from './PlanTab'
import { projectColor } from './visual'

const PRIORITY_CLS = ['', 'bg-tone-info-soft text-tone-info', 'bg-tone-warn-soft text-tone-warn', 'bg-tone-error-soft text-tone-error']
const COLUMNS: TaskStatus[] = ['todo', 'doing', 'done']

/** 接收 projects（项目目录）和 onOpenProject（导航回调），返回跨项目任务页。同范围读取失败保留快照和重试入口。 */
export function AllTasksPage({
  projects,
  onOpenProject,
}: {
  projects: ProjectSummary[]
  onOpenProject: (projectId: string, ref?: string) => void
}) {
  const { notify } = useShell()
  const liveProjects = useMemo(() => projects.filter((p) => !p.archived), [projects])
  const editors = useTaskEditors()
  const names = useMemo(() => new Map(projects.map(p => [p.id, p.name])), [projects])
  const [view, setView] = useState<'list' | 'board'>('list')
  const [statusFilter, setStatusFilter] = useState<'open' | 'done' | 'all'>('open')
  const [projectFilter, setProjectFilter] = useState('')
  const [typeFilter, setTypeFilter] = useState<TaskType | ''>('')
  const [priorityFilter, setPriorityFilter] = useState(-1)
  const [overdueOnly, setOverdueOnly] = useState(false)
  const [q, setQ] = useState('')
  const [groupBy, setGroupBy] = useState<'project' | 'due' | 'priority'>('project')

  // 只在首次进入时填充默认项目。原项目消失后不能把已经输入的任务静默改投到其他项目。
  const [quickProject, setQuickProject] = useState('')
  useEffect(() => {
    if (!quickProject && liveProjects.length) setQuickProject(liveProjects[0].id)
  }, [liveProjects, quickProject])
  const target = liveProjects.find(p => p.id === (projectFilter || quickProject))?.id ?? ''

  /** 接收 signal（本轮取消信号），返回同一筛选下的任务和里程碑。任一失败则整轮作废。 */
  const read = useCallback(async (signal: AbortSignal) => {
    const [tasks, milestones] = await Promise.all([
      planApi.allTasks({
        status: view === 'board' ? 'all' : statusFilter,
        project_id: projectFilter || undefined,
        task_type: typeFilter || undefined,
        priority: priorityFilter >= 0 ? priorityFilter : undefined,
        overdue: overdueOnly || undefined,
        q: q.trim() || undefined,
      }, signal),
      planApi.allMilestones({ project_id: projectFilter || undefined }, signal),
    ])
    return { tasks, milestones }
  }, [view, statusFilter, projectFilter, typeFilter, priorityFilter, overdueOnly, q])
  const { data, error: err, load } = useTaskSnapshot(read, editors.clear)
  const tasks = data?.tasks ?? null
  const milestones = data?.milestones ?? []

  const { text: quickText, edit: setQuickText, parsed, creating, submit: quickAdd } = useQuickTask(target, '', load, typeFilter || 'general')

  const quickType = parsed?.task_type || typeFilter || 'general'

  /** 按 t（AggregatedTask）当前版本切换到 next（TaskStatus），返回 Promise<void>，冲突时提示。 */
  const cycleStatus = async (t: AggregatedTask, next: TaskStatus) => {
    if (t.gate && t.status !== 'done' && next !== 'todo') { editors.open(t); return }
    try {
      await planApi.updateTask(t.id, { ...taskInput(t), status: next }, t)
      void load()
    } catch (e: any) {
      notify(e.message, true)
    }
  }

  const grouped = useMemo(() => {
    const list = tasks || []
    const map = new Map<string, { key: string; title: string; projectId?: string; items: AggregatedTask[] }>()
    for (const t of list) {
      let key = ''
      let title = ''
      let pid: string | undefined
      if (groupBy === 'project') {
        key = t.project_id
        title = t.project_name || '未知项目'
        pid = t.project_id
      } else if (groupBy === 'priority') {
        key = String(t.priority)
        title = t.priority > 0 ? `${PRIORITY_LABEL[t.priority]}优先级` : '普通优先级'
      } else {
        if (isOverdue(t)) {
          key = '0-overdue'
          title = '已逾期'
        } else if (t.due_at) {
          const days = Math.round((new Date(t.due_at).getTime() - Date.now()) / 86400000)
          if (days <= 0) {
            key = '1-today'
            title = '今天'
          } else if (days <= 7) {
            key = '2-week'
            title = '未来 7 天'
          } else {
            key = '3-later'
            title = '更晚'
          }
        } else {
          key = '4-none'
          title = '无截止日期'
        }
      }
      let g = map.get(key)
      if (!g) {
        g = { key, title, projectId: pid, items: [] }
        map.set(key, g)
      }
      g.items.push(t)
    }
    const arr = Array.from(map.values())
    if (groupBy === 'priority') arr.sort((a, b) => Number(b.key) - Number(a.key))
    else if (groupBy === 'due') arr.sort((a, b) => a.key.localeCompare(b.key))
    else arr.sort((a, b) => a.title.localeCompare(b.title))
    return arr
  }, [tasks, groupBy])

  const columns = useMemo(() => {
    const by: Record<TaskStatus, AggregatedTask[]> = { todo: [], doing: [], done: [] }
    for (const t of tasks || []) by[t.status].push(t)
    return by
  }, [tasks])

  // 按实际展示顺序导航。列表先按分组，跨项目看板按列，均不得把当前筛选以外的项目加入切换范围。
  const ordered = useMemo(() => view === 'board' ? COLUMNS.flatMap(col => columns[col]) : grouped.flatMap(group => group.items),
    [columns, grouped, view])

  return (
    <div ref={editors.root} className="min-w-0" tabIndex={-1}>
      <Page>
        <PageHeader
          title="全部任务"
          description="跨项目聚合所有看板任务与近期里程碑，支持按项目/优先级/逾期筛选与跨项目快速新建。"
          actions={
            <Segmented
              value={view}
              onChange={setView}
              options={[
                { value: 'list', label: '清单' },
                { value: 'board', label: '看板' },
              ]}
            />
          }
        />

        <TaskDrawers editors={editors} rows={ordered} name={id => names.get(id) ?? ''} reload={load} />
        {liveProjects.length > 0 && (
          <div className="flex flex-wrap items-center gap-2">
            <select
              className="ui-select h-11 w-full min-w-0 max-w-full sm:h-9 sm:w-auto sm:max-w-[220px] text-[13px]"
              value={target}
              onChange={(e) => setQuickProject(e.target.value)}
              disabled={!!projectFilter}
              aria-label="新任务归属项目"
            >
              {!target && <option disabled value="">请重新选择项目</option>}
              {liveProjects.map((p) => (
                <option key={p.id} value={p.id}>
                  {p.name}
                </option>
              ))}
            </select>
            <input
              className="ui-input h-11 min-w-0 flex-1 sm:h-9 sm:basis-48"
              data-project-quick="all"
              value={quickText}
              onChange={(e) => setQuickText(e.target.value)}
              onKeyDown={(e) => quickTaskEnter(e.nativeEvent) && void quickAdd()}
              placeholder="跨项目快速添加任务，如：周五 完善接口鉴权"
            />
            <button type="button" className="ui-btn ui-btn-primary h-11 shrink-0 sm:h-9" disabled={creating || !target || !quickText.trim()} onClick={() => void quickAdd()}>
              <Plus className="h-3.5 w-3.5" /> 添加{quickType === 'general' ? '任务' : taskTypeLabel(quickType)}
            </button>
          </div>
        )}

        {milestones.length > 0 && (
          <div className="grid gap-3 sm:grid-cols-2 xl:grid-cols-3">
            {milestones.slice(0, 6).map((m) => {
              const pct = m.total_tasks > 0 ? Math.round((m.done_tasks / m.total_tasks) * 100) : 0
              const c = projectColor(m.project_id)
              return (
                <button
                  key={m.id}
                  type="button"
                  onClick={() => onOpenProject(m.project_id, `milestone:${m.id}`)}
                  className={`ui-card ui-card-link border-t-[3px] p-3 text-left ${m.overdue ? '!border-tone-error-bright/70' : ''}`}
                  style={{ borderTopColor: m.overdue ? 'var(--color-tone-error-bright)' : c.fg }}
                >
                  <div className="flex items-center gap-2">
                    <Flag className="h-3.5 w-3.5 shrink-0" style={{ color: m.overdue ? 'var(--color-tone-error-bright)' : c.fg }} />
                    <span className="truncate text-[13px] font-medium text-ink">{m.title}</span>
                    <span className="ml-auto shrink-0 rounded px-1.5 py-0.5 text-[11px]" style={{ background: c.bg, color: c.fg }}>
                      {m.project_name}
                    </span>
                  </div>
                  <div className="mt-2 h-1.5 overflow-hidden rounded-full bg-surface-sunken">
                    <div className="h-full rounded-full" style={{ width: `${pct}%`, background: m.overdue ? 'var(--color-tone-error-bright)' : c.fg }} />
                  </div>
                  <div className="mt-1.5 flex items-center text-[11.5px] text-muted">
                    <span>
                      {m.total_tasks ? m.done_tasks + '/' + m.total_tasks + ' 完成' : '暂无任务'}
                    </span>
                    <span className={`ml-auto ${m.overdue ? 'font-medium text-tone-error' : ''}`}>
                      {m.due_at ? dueLabel(m.due_at, true) + (m.overdue ? ' · 逾期' : '') : '未定日期'}
                    </span>
                  </div>
                </button>
              )
            })}
          </div>
        )}

        <Toolbar
          end={
            <div className="flex flex-wrap items-center gap-2">
              {view === 'list' && (
                <select className="ui-select h-10 w-auto min-w-0 max-w-full text-[12.5px] sm:h-8" aria-label="任务分组" value={groupBy} onChange={(e) => setGroupBy(e.target.value as any)}>
                  <option value="project">按项目分组</option>
                  <option value="due">按截止时间分组</option>
                  <option value="priority">按优先级分组</option>
                </select>
              )}
              <div data-project-search className="contents"><SearchField value={q} onChange={setQ} placeholder="搜索任务标题、描述或项目" /></div>
            </div>
          }
        >
          <div className="flex flex-wrap items-center gap-2">
            {view === 'list' && (
              <Segmented
                value={statusFilter}
                onChange={setStatusFilter}
                options={[
                  { value: 'open', label: '未完成' },
                  { value: 'done', label: '已完成' },
                  { value: 'all', label: '全部' },
                ]}
              />
            )}
            <select className="ui-select h-10 w-auto min-w-0 max-w-full text-[12.5px] sm:h-8" aria-label="按项目筛选任务" value={projectFilter} onChange={(e) => setProjectFilter(e.target.value)}>
              <option value="">全部项目</option>
              {projectFilter && !target && <option value={projectFilter}>原项目已不可用</option>}
              {liveProjects.map((p) => (
                <option key={p.id} value={p.id}>
                  {p.name}
                </option>
              ))}
            </select>
            <TaskTypeFilter value={typeFilter} onChange={setTypeFilter} />
            <select className="ui-select h-8 w-auto text-[12.5px]" value={priorityFilter} onChange={(e) => setPriorityFilter(Number(e.target.value))}>
              <option value={-1}>全部优先级</option>
              <option value={3}>高优先</option>
              <option value={2}>中优先</option>
              <option value={1}>低优先</option>
              <option value={0}>无优先级</option>
            </select>
            <button
              type="button"
              className={`ui-btn h-8 px-2.5 text-[12px] ${overdueOnly ? 'border-tone-error-line bg-tone-error-soft text-tone-error' : ''}`}
              onClick={() => setOverdueOnly((v) => !v)}
            >
              仅看逾期
            </button>
          </div>
        </Toolbar>

        {err && <Notice tone="error">{err} <button type="button" className="ui-btn" onClick={load}>重试</button></Notice>}
        {tasks === null ? (
          !err && <div role="status" className="text-[13px] text-muted">加载中…</div>
        ) : tasks.length === 0 ? (
          <EmptyState icon={view === 'board' ? Kanban : List} title="没有匹配的项目任务" description="可以在上方快速创建新任务，或调整筛选条件。" />
        ) : view === 'list' ? (
          <div className="space-y-4">
            {grouped.map((g) => (
              <Card
                key={g.key}
                flush
                title={`${g.title} · ${g.items.length}`}
                actions={
                  g.projectId ? (
                    <button type="button" className="ui-btn ui-btn-ghost h-7 px-2 text-[12px]" onClick={() => onOpenProject(g.projectId!, 'tab:plan')}>
                      <FolderGit2 className="h-3.5 w-3.5" /> 进入项目计划
                    </button>
                  ) : undefined
                }
              >
                {g.items.map((t) => {
                  const overdue = isOverdue(t)
                  const c = projectColor(t.project_id)
                  return (
                    <div key={taskKey(t)} className="flex flex-wrap items-center gap-2.5 border-b border-hairline-soft px-4 py-2.5 last:border-b-0 hover:bg-surface">
                      <button
                        type="button"
                        onClick={() => void cycleStatus(t, t.status === 'done' ? 'todo' : 'done')}
                        className={`shrink-0 ${t.status === 'done' ? 'text-tone-ok' : 'text-muted hover:text-primary'}`}
                        title={t.status === 'done' ? '重新打开' : '标记完成'}
                      >
                        {t.status === 'done' ? <CheckCircle2 className="h-4 w-4" /> : <Circle className="h-4 w-4" />}
                      </button>
                      <span className="font-mono text-[11.5px] text-muted-soft">#{t.number}</span>
                      <button type="button" data-project-key-item data-task-return={taskKey(t)} onClick={() => editors.open(t)} className={`min-h-10 min-w-0 flex-1 basis-[70%] break-words text-left sm:min-h-0 sm:basis-0 sm:truncate text-[13px] ${t.status === 'done' ? 'text-muted line-through' : 'text-ink hover:text-primary'}`}>
                        {t.title} {t.end_reason && <span className="text-muted">已取消</span>} <GateLabel task={t} />
                      </button>
                      {groupBy !== 'project' && (
                        <button
                          type="button"
                          onClick={() => onOpenProject(t.project_id, `task:${t.id}`)}
                          className="max-w-full truncate rounded px-1.5 py-0.5 text-[11px]"
                          style={{ background: c.bg, color: c.fg }}
                        >
                          {t.project_name}
                        </button>
                      )}
                      {t.milestone_title && (
                        <span className="hidden items-center gap-1 text-[11.5px] text-muted sm:inline-flex">
                          <Flag className="h-3 w-3" /> {t.milestone_title}
                        </span>
                      )}
                      <TaskTypeBadge kind={t.task_type} />
                      {t.priority > 0 && <span className={`rounded-sm px-1.5 text-[11px] font-medium leading-[18px] ${PRIORITY_CLS[t.priority]}`}>{PRIORITY_LABEL[t.priority]}</span>}
                      {t.status === 'doing' && <span className="rounded-sm bg-tone-warn-soft px-1.5 text-[11px] font-medium text-tone-warn">进行中</span>}
                      {t.due_at && (
                        <span className={`inline-flex items-center gap-1 text-[11.5px] ${overdue ? 'font-medium text-tone-error' : 'text-muted'}`}>
                          <CalendarDays className="h-3 w-3" />
                          {dueLabel(t.due_at, t.all_day)}
                        </span>
                      )}
                    </div>
                  )
                })}
              </Card>
            ))}
          </div>
        ) : (
          <div className="grid gap-4 lg:grid-cols-3">
            {COLUMNS.map((col) => (
              <div key={col} className="flex min-h-[220px] flex-col rounded-lg border border-hairline-soft bg-surface p-2.5">
                <div className="mb-2 flex items-center justify-between px-1 text-[12.5px] font-medium text-ink">
                  <span>{STATUS_LABEL[col]}</span>
                  <span className="rounded-full bg-surface-sunken px-2 font-mono text-[11px] text-muted">{columns[col].length}</span>
                </div>
                <div className="space-y-2">
                  {columns[col].map((t) => {
                    const c = projectColor(t.project_id)
                    const overdue = isOverdue(t)
                    const nextStatus: TaskStatus = col === 'todo' ? 'doing' : col === 'doing' ? 'done' : 'todo'
                    return (
                      <div key={taskKey(t)} className="rounded-md border border-hairline bg-canvas p-2.5 shadow-xs">
                        <div className="mb-1 flex items-center gap-1.5">
                          <button
                            type="button"
                            onClick={() => onOpenProject(t.project_id, 'tab:plan')}
                            className="rounded px-1.5 py-0.5 text-[10.5px] font-medium"
                            style={{ background: c.bg, color: c.fg }}
                          >
                            {t.project_name}
                          </button>
                          <span className="font-mono text-[11px] text-muted-soft">#{t.number}</span>
                          <button
                            type="button"
                            onClick={() => void cycleStatus(t, nextStatus)}
                            className="ml-auto text-[11px] text-muted hover:text-primary"
                            title={`移至「${STATUS_LABEL[nextStatus]}」`}
                          >
                            → {STATUS_LABEL[nextStatus]}
                          </button>
                        </div>
                        <button type="button" data-project-key-item data-task-return={taskKey(t)} onClick={() => editors.open(t)} className={`block w-full text-left text-[13px] font-medium ${col === 'done' ? 'text-muted line-through' : 'text-ink hover:text-primary'}`}>
                          {t.title} {t.end_reason && <span className="text-muted">已取消</span>} <GateLabel task={t} />
                        </button>
                        {(t.due_at || t.priority > 0 || (t.task_type && t.task_type !== 'general')) && (
                          <div className="mt-1.5 flex flex-wrap items-center gap-2 text-[11.5px] text-muted">
                            <TaskTypeBadge kind={t.task_type} />
                            {t.priority > 0 && <span className={`rounded-sm px-1.5 font-medium ${PRIORITY_CLS[t.priority]}`}>{PRIORITY_LABEL[t.priority]}优先</span>}
                            {t.due_at && (
                              <span className={`inline-flex items-center gap-1 ${overdue ? 'font-medium text-tone-error' : ''}`}>
                                <CalendarDays className="h-3 w-3" /> {dueLabel(t.due_at, t.all_day)}
                              </span>
                            )}
                          </div>
                        )}
                      </div>
                    )
                  })}
                  {columns[col].length === 0 && <div className="py-6 text-center text-[12px] text-muted-soft">暂无任务</div>}
                </div>
              </div>
            ))}
          </div>
        )}
      </Page>
    </div>
  )
}
