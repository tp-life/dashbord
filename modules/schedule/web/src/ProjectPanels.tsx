import { useCallback, useEffect, useMemo, useState } from 'react'
import { ArrowUpRight, CheckCircle2, ChevronDown, ChevronRight, Circle, FolderUp } from 'lucide-react'
import type { PanelRenderProps } from '@workbench/sdk'
import { Card } from '@workbench/ui'
import { fmtTime } from '@workbench/ui/datetime'
import { openLink, useLiveEvent, useShell } from './runtime'

/** 项目详情页插槽传入的本地端口消息（B1：不跨模块导入 projects/contract）。 */
export interface ProjectPanelPayload {
  projectId: string
  openTab: (tab: string) => void
}
import { openOccurrence, scheduleApi, todoApi, type Occurrence, type ScheduleTodo, type TodoList } from './api'
import { SourceIcon } from './views'
import { EventDialog } from './EventDialog'
import { PromoteTodoDialog, TodoDialog } from './TodoDialog'

/*
 * 日程's panels in a project's page (projects.detail.cards / projects.plan.sections, Phase 3C):
 * the project's upcoming items and the personal todos linked to it. Moved here from projects, which
 * no longer imports schedule.
 */

/** "今天 15:00" / "12月3日" — a due day relative to today. */
function dueLabel(iso: string, allDay: boolean): string {
  const d = new Date(iso)
  const today = new Date()
  today.setHours(0, 0, 0, 0)
  const days = Math.round((new Date(d.getFullYear(), d.getMonth(), d.getDate()).getTime() - today.getTime()) / 86400000)
  const day = days === 0 ? '今天' : days === 1 ? '明天' : days === -1 ? '昨天' : `${d.getMonth() + 1}月${d.getDate()}日`
  return allDay ? day : `${day} ${fmtTime(d)}`
}

/** Next two weeks of this project's tasks, milestones, attached events, and linked personal todos. */
export function ProjectUpcomingPanel({ payload }: PanelRenderProps<ProjectPanelPayload>) {
  const { projectId, openTab } = payload
  const onPlan = () => openTab('plan')
  const { notify } = useShell()
  const [items, setItems] = useState<Occurrence[] | null>(null)
  const [linkedTodos, setLinkedTodos] = useState<ScheduleTodo[]>([])
  const [todoLists, setTodoLists] = useState<TodoList[]>([])
  const [showUndated, setShowUndated] = useState(false)
  const [dialog, setDialog] = useState<Occurrence | null>(null)
  const [todoDlg, setTodoDlg] = useState<ScheduleTodo | null>(null)
  const [promoteTodo, setPromoteTodo] = useState<ScheduleTodo | null>(null)
  const [seq, setSeq] = useState(0)

  const reload = useCallback(() => setSeq((n) => n + 1), [])

  useEffect(() => {
    const from = new Date()
    from.setHours(0, 0, 0, 0)
    const to = new Date(from)
    to.setDate(to.getDate() + 14)
    scheduleApi.occurrences(from, to).then(
      (all) => setItems(all.filter((o) => o.project_id === projectId && !o.done)),
      () => setItems([]),
    )
    todoApi.list({ project_id: projectId }).then(setLinkedTodos, () => setLinkedTodos([]))
    todoApi.lists().then((r) => setTodoLists(r.lists), () => {})
  }, [projectId, seq])

  useLiveEvent((m) => {
    if (m.type === 'schedule.changed' || m.type === 'projects.changed') reload()
  })

  const overdueTodos = useMemo(() => linkedTodos.filter((t) => !!t.overdue && !t.done), [linkedTodos])
  const undatedTodos = useMemo(() => linkedTodos.filter((t) => !t.due_at && !t.done), [linkedTodos])
  // Avoid duplicating a dated overdue todo that already appears in today's occurrences window.
  const upcomingItems = useMemo(() => {
    if (!items) return null
    const overdueIds = new Set(overdueTodos.map((t) => t.id))
    return items.filter((o) => !(o.source === 'todo' && o.ref && overdueIds.has(o.ref)))
  }, [items, overdueTodos])

  const toggleTodo = async (id: string, title: string) => {
    try {
      const res = await todoApi.toggle(id, true)
      if (res.next) notify(`已完成「${title}」，已生成下次待办`)
      else notify(`已完成待办：${title}`)
      reload()
    } catch (e: any) {
      notify('更新待办失败：' + e.message, true)
    }
  }

  return (
    <Card
      title="近期安排"
      description="逾期待办、未来 14 天的任务、里程碑与关联日程"
      actions={
        <button type="button" className="ui-btn ui-btn-ghost h-7 px-2 text-[12px]" onClick={onPlan}>
          计划
        </button>
      }
    >
      {upcomingItems === null ? (
        <div className="text-[13px] text-muted">加载中…</div>
      ) : upcomingItems.length === 0 && overdueTodos.length === 0 && undatedTodos.length === 0 ? (
        <div className="text-[13px] text-muted">没有安排</div>
      ) : (
        <div className="space-y-2.5">
          {overdueTodos.length > 0 && (
            <div className="space-y-1.5">
              {overdueTodos.map((t) => (
                <div key={`ov:${t.id}`} className="flex w-full items-center gap-2 text-left text-[13px]">
                  <span className="w-24 shrink-0 text-[12px] font-medium text-tone-error">
                    {t.due_at ? dueLabel(t.due_at, t.all_day) : ''} · 逾期
                  </span>
                  <button
                    type="button"
                    onClick={() => void toggleTodo(t.id, t.title)}
                    className="shrink-0 text-tone-error hover:opacity-80"
                    title="勾选完成待办"
                    aria-label="勾选完成待办"
                  >
                    <Circle className="h-3.5 w-3.5" />
                  </button>
                  <button type="button" onClick={() => setTodoDlg(t)} className="min-w-0 flex-1 truncate text-left text-body hover:text-ink">
                    {t.title}
                  </button>
                </div>
              ))}
            </div>
          )}

          {upcomingItems.length > 0 && (
            <div className="space-y-1.5">
              {upcomingItems.slice(0, 8).map((o) => (
                <div key={o.id + o.start} className="flex w-full items-center gap-2 text-left text-[13px]">
                  <span className="w-24 shrink-0 text-[12px] text-muted">{dueLabel(o.start, o.all_day)}</span>
                  {o.source === 'todo' && o.ref ? (
                    <button
                      type="button"
                      onClick={() => void toggleTodo(o.ref!, o.title)}
                      className="shrink-0 text-[var(--cal-todo-solid)] hover:opacity-80"
                      title="勾选完成待办"
                      aria-label="勾选完成待办"
                    >
                      {o.done ? <CheckCircle2 className="h-3.5 w-3.5" /> : <Circle className="h-3.5 w-3.5" />}
                    </button>
                  ) : (
                    <SourceIcon o={o} />
                  )}
                  <button
                    type="button"
                    className="min-w-0 flex-1 truncate text-left text-body hover:text-ink"
                    onClick={() =>
                      openOccurrence(o, setDialog, (occ) => {
                        if (occ.ref) todoApi.get(occ.ref).then(setTodoDlg, () => {})
                      })
                    }
                  >
                    {o.title}
                  </button>
                </div>
              ))}
            </div>
          )}

          {undatedTodos.length > 0 && (
            <div className={upcomingItems.length > 0 || overdueTodos.length > 0 ? 'border-t border-hairline-soft pt-2' : ''}>
              <div className="flex items-center justify-between">
                <button
                  type="button"
                  onClick={() => setShowUndated((v) => !v)}
                  className="inline-flex items-center gap-1 text-[12px] font-medium text-muted hover:text-ink"
                >
                  {showUndated ? <ChevronDown className="h-3.5 w-3.5" /> : <ChevronRight className="h-3.5 w-3.5" />}
                  关联的个人待办（无日期）
                  <span className="font-mono text-[11px]">{undatedTodos.length}</span>
                </button>
                <button
                  type="button"
                  onClick={() => openLink({ module: 'schedule', tab: 'todos' })}
                  className="text-[11.5px] text-muted hover:text-primary"
                >
                  去待办
                </button>
              </div>
              {showUndated && (
                <div className="mt-1.5 space-y-1 pl-1">
                  {undatedTodos.map((t) => (
                    <div key={t.id} className="flex items-center gap-2 text-[12.5px]">
                      <button
                        type="button"
                        onClick={() => void toggleTodo(t.id, t.title)}
                        className="shrink-0 text-[var(--cal-todo-solid)] hover:opacity-80"
                        title="勾选完成"
                        aria-label="勾选完成"
                      >
                        <Circle className="h-3.5 w-3.5" />
                      </button>
                      <button type="button" onClick={() => setTodoDlg(t)} className="min-w-0 flex-1 truncate text-left text-body hover:text-ink">
                        {t.title}
                      </button>
                    </div>
                  ))}
                </div>
              )}
            </div>
          )}
        </div>
      )}
      {dialog && <EventDialog event={dialog} onClose={() => setDialog(null)} onSaved={reload} />}
      {todoDlg && (
        <TodoDialog
          todo={todoDlg}
          lists={todoLists}
          onClose={() => setTodoDlg(null)}
          onSaved={reload}
          onPromote={(td) => setPromoteTodo(td)}
        />
      )}
      {promoteTodo && <PromoteTodoDialog todo={promoteTodo} onClose={() => setPromoteTodo(null)} onPromoted={reload} />}
    </Card>
  )
}

/** The personal todos linked to a project, under its plan board (shown only when there are any). */
export function ProjectTodosPanel({ payload }: PanelRenderProps<ProjectPanelPayload>) {
  const { projectId } = payload
  const { notify } = useShell()
  const [linkedTodos, setLinkedTodos] = useState<ScheduleTodo[]>([])
  const [todoLists, setTodoLists] = useState<TodoList[]>([])
  const [todosOpen, setTodosOpen] = useState(true)
  const [todoDlg, setTodoDlg] = useState<ScheduleTodo | null>(null)
  const [promoteTodo, setPromoteTodo] = useState<ScheduleTodo | null>(null)
  const [seq, setSeq] = useState(0)
  const reload = useCallback(() => setSeq((n) => n + 1), [])
  useEffect(() => {
    todoApi.list({ project_id: projectId }).then(setLinkedTodos, () => setLinkedTodos([]))
    todoApi.lists().then((r) => setTodoLists(r.lists), () => {})
  }, [projectId, seq])
  useLiveEvent((m) => {
    if (m.type === 'schedule.changed' || m.type === 'projects.changed') reload()
  })
  return (
    <>
      {linkedTodos.length > 0 && (
        <section className="ui-card overflow-hidden">
          <div className="flex items-center justify-between gap-2 border-b border-hairline-soft bg-surface/50 px-4 py-2.5">
            <button
              type="button"
              onClick={() => setTodosOpen((v) => !v)}
              className="flex items-center gap-1.5 text-[13px] font-medium text-ink"
            >
              {todosOpen ? <ChevronDown className="h-4 w-4 text-muted" /> : <ChevronRight className="h-4 w-4 text-muted" />}
              <CheckCircle2 className="h-3.5 w-3.5 text-[var(--cal-todo-solid)]" />
              关联的个人待办
              <span className="rounded-full bg-[var(--cal-todo-soft)] px-2 font-mono text-[11px] text-[var(--cal-todo-ink)]">{linkedTodos.length}</span>
            </button>
            <button
              type="button"
              onClick={() => openLink({ module: 'schedule', tab: 'todos' })}
              className="inline-flex items-center gap-1 text-[12px] text-muted hover:text-primary"
            >
              在待办中查看 <ArrowUpRight className="h-3 w-3" />
            </button>
          </div>
          {todosOpen && (
            <div className="divide-y divide-hairline-soft/70 p-1.5">
              {linkedTodos.map((td) => (
                <div key={td.id} className="group flex items-start gap-2.5 rounded-md px-2.5 py-2 hover:bg-surface">
                  <button
                    type="button"
                    onClick={async () => {
                      try {
                        const res = await todoApi.toggle(td.id, !td.done)
                        if (res.next) notify(`已完成「${td.title}」，已生成下次待办`)
                        else notify(`已完成待办：${td.title}`)
                        reload()
                      } catch (e: any) {
                        notify('更新待办失败：' + e.message, true)
                      }
                    }}
                    className="mt-0.5 shrink-0 text-[var(--cal-todo-solid)]"
                    title="勾选完成"
                    aria-label="勾选完成"
                  >
                    {td.done ? <CheckCircle2 className="h-4 w-4" /> : <Circle className="h-4 w-4" />}
                  </button>
                  <button type="button" onClick={() => setTodoDlg(td)} className="min-w-0 flex-1 text-left">
                    <div className="truncate text-[13px] font-medium text-ink hover:text-primary">{td.title}</div>
                    {td.description.trim() && (
                      <div className="mt-0.5 line-clamp-2 whitespace-pre-line text-[12px] leading-relaxed text-muted">{td.description.trim()}</div>
                    )}
                  </button>
                  {td.due_at ? (
                    <span className={`shrink-0 font-mono text-[11.5px] ${td.overdue ? 'font-medium text-tone-error' : 'text-muted'}`}>
                      {dueLabel(td.due_at, td.all_day)}
                      {td.overdue ? ' · 逾期' : ''}
                    </span>
                  ) : (
                    <span className="shrink-0 text-[11.5px] text-muted-soft">无日期</span>
                  )}
                  <button
                    type="button"
                    onClick={() => setPromoteTodo(td)}
                    className="ui-btn h-6 shrink-0 px-2 text-[11.5px] opacity-100 sm:opacity-0 sm:group-hover:opacity-100"
                    title="升级为项目看板任务"
                  >
                    <FolderUp className="h-3 w-3" /> 转入看板
                  </button>
                </div>
              ))}
            </div>
          )}
        </section>
      )}

      {todoDlg && (
        <TodoDialog
          todo={todoDlg}
          lists={todoLists}
          onClose={() => setTodoDlg(null)}
          onSaved={reload}
          onPromote={(td) => setPromoteTodo(td)}
        />
      )}
      {promoteTodo && <PromoteTodoDialog todo={promoteTodo} onClose={() => setPromoteTodo(null)} onPromoted={reload} />}
    </>
  )
}
