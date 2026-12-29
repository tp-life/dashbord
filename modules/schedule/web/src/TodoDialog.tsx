import { useEffect, useState } from 'react'
import { ArrowUpRight, CheckCircle2, Circle, ExternalLink, FilePlus2, Flag, FolderUp, Loader2, Plus, Trash2, X } from 'lucide-react'
import { api, useShell, openLink } from './runtime'
import { Dialog, Field, Switch } from '@workbench/ui'
import { listProjectsViaBroker, notesApi, noteTitle, openNote, type Note, planApi, type Milestone } from './bridges'
import {
  askNotificationPermission,
  NO_REMINDER,
  TODO_PRIORITY_LABEL,
  todoApi,
  type ScheduleTodo,
  type TodoInput,
  type TodoList,
  type TodoSubtask,
  type Goal,
  goalsApi,
} from './api'
import { addDays, fromInputs, toDateInput, toTimeInput } from './dates'
import { REMIND_ALLDAY, REMIND_TIMED, remindOption } from './EventDialog'
import { useScheduleSettings } from './settings'
import { RepeatDetails, RepeatSelect, shiftDays, type RepeatForm } from './RepeatField'
import { PlanTargetChips } from './PlanTargetChips'

const PRIO_BTN: Record<number, string> = {
  0: 'border-hairline text-muted hover:text-ink',
  1: 'border-tone-info-line bg-tone-info-soft text-tone-info',
  2: 'border-tone-warn-line bg-tone-warn-soft text-tone-warn',
  3: 'border-tone-error-line bg-tone-error-soft text-tone-error',
}

export const LIST_COLORS = ['#3b6cf6', '#10b981', '#8b5cf6', '#f59e0b', '#ef4444', '#ec4899', '#14b8a6', '#64748b']

interface Form extends RepeatForm {
  title: string
  description: string
  listId: string
  priority: number
  tags: string[]
  dueDate: string
  dueTime: string
  allDay: boolean
  remind: number
  noteId: string
  projectId: string
  milestoneId: string
  goalId: string
}

function toForm(t: Partial<ScheduleTodo | TodoInput>): Form {
  const due = t.due_at ? new Date(t.due_at) : null
  const allDay = t.all_day ?? true
  return {
    title: t.title || '',
    description: t.description || '',
    listId: t.list_id || '',
    priority: t.priority ?? 0,
    tags: t.tags ? [...t.tags] : [],
    dueDate: due ? toDateInput(due) : '',
    dueTime: due && !allDay ? toTimeInput(due) : '09:00',
    allDay,
    remind: t.remind_minutes ?? NO_REMINDER,
    repeat: t.repeat || 'none',
    interval: t.repeat_interval || 1,
    days: t.repeat_days || [],
    until: t.repeat_until ? toDateInput(new Date(t.repeat_until)) : '',
    noteId: t.note_id || '',
    projectId: t.project_id || '',
    milestoneId: '',
    goalId: t.goal_id || '',
  }
}

function nextMondayDate(): string {
  const d = new Date()
  const diff = (8 - d.getDay()) % 7 || 7
  return toDateInput(addDays(d, diff))
}

export function TodoDialog({
  todo,
  initial,
  defaultAsProjectTask = false,
  lists,
  onClose,
  onSaved,
  onPromote,
}: {
  todo?: ScheduleTodo | null
  initial?: Partial<TodoInput>
  defaultAsProjectTask?: boolean
  lists: TodoList[]
  onClose: () => void
  onSaved: () => void
  onPromote?: (t: ScheduleTodo) => void
}) {
  const { notify, confirm } = useShell()
  const [form, setForm] = useState<Form>(() => toForm(todo || initial || {}))
  const [asProjectTask, setAsProjectTask] = useState(!todo && defaultAsProjectTask && !!(initial?.project_id))
  const [tagDraft, setTagDraft] = useState('')
  const [subtasks, setSubtasks] = useState<{ id?: string; title: string; done: boolean }[]>(() =>
    todo ? todo.subtasks.map((s) => ({ id: s.id, title: s.title, done: s.done })) : (initial?.subtasks || []).map((s) => ({ title: s.title, done: !!s.done })),
  )
  const [subDraft, setSubDraft] = useState('')
  const [notes, setNotes] = useState<Note[] | null>(null)
  const [projects, setProjects] = useState<{ id: string; name: string; archived: boolean }[] | null>(null)
  const [milestones, setMilestones] = useState<Milestone[]>([])
  const [goals, setGoals] = useState<Goal[]>([])
  const [busy, setBusy] = useState(false)
  const [err, setErr] = useState('')
  useScheduleSettings() // the reminder labels show its time

  const set = <K extends keyof Form>(k: K, v: Form[K]) => setForm((f) => ({ ...f, [k]: v }))
  const setDue = (v: string) => setForm((f) => ({ ...f, dueDate: v, days: shiftDays(f.days, fromInputs(f.dueDate), fromInputs(v)) }))

  useEffect(() => {
    notesApi.list().then(setNotes, () => setNotes([]))
    goalsApi.list().then(setGoals, () => {})
    listProjectsViaBroker().then(setProjects, () => setProjects([]))
  }, [])

  useEffect(() => {
    if (!asProjectTask || !form.projectId) {
      setMilestones([])
      return
    }
    planApi.get(form.projectId).then(
      (p) => setMilestones(p.milestones || []),
      () => setMilestones([]),
    )
  }, [asProjectTask, form.projectId])

  const addTag = () => {
    const clean = tagDraft.trim().replace(/^#/, '')
    if (!clean) return
    if (!form.tags.includes(clean)) set('tags', [...form.tags, clean])
    setTagDraft('')
  }

  const addSubtask = async () => {
    const title = subDraft.trim()
    if (!title) return
    setSubDraft('')
    if (todo) {
      try {
        const created: TodoSubtask = await todoApi.createSubtask(todo.id, title)
        setSubtasks((prev) => [...prev, { id: created.id, title: created.title, done: created.done }])
        onSaved()
      } catch (e: any) {
        notify('添加子任务失败：' + e.message, true)
      }
    } else {
      setSubtasks((prev) => [...prev, { title, done: false }])
    }
  }

  const toggleSubtask = async (idx: number) => {
    const item = subtasks[idx]
    const nextDone = !item.done
    setSubtasks((prev) => prev.map((s, i) => (i === idx ? { ...s, done: nextDone } : s)))
    if (todo && item.id) {
      try {
        await todoApi.updateSubtask(todo.id, item.id, { done: nextDone })
        onSaved()
      } catch (e: any) {
        setSubtasks((prev) => prev.map((s, i) => (i === idx ? { ...s, done: item.done } : s)))
        notify('更新子任务失败：' + e.message, true)
      }
    }
  }

  const removeSubtask = async (idx: number) => {
    const item = subtasks[idx]
    setSubtasks((prev) => prev.filter((_, i) => i !== idx))
    if (todo && item.id) {
      try {
        await todoApi.removeSubtask(todo.id, item.id)
        onSaved()
      } catch (e: any) {
        setSubtasks((prev) => [...prev.slice(0, idx), item, ...prev.slice(idx)])
        notify('删除子任务失败：' + e.message, true)
      }
    }
  }

  const save = async () => {
    if (!form.title.trim()) {
      setErr('请填写待办标题')
      return
    }
    let due: Date | null = null
    if (form.dueDate) {
      due = fromInputs(form.dueDate, form.allDay ? undefined : form.dueTime)
      if (!due) {
        setErr('请填写有效的截止日期和时间')
        return
      }
    }
    let until: Date | null = null
    if (form.repeat !== 'none' && form.until) {
      until = fromInputs(form.until)
      if (!until) {
        setErr('重复截止日期无效')
        return
      }
      until = new Date(until.getFullYear(), until.getMonth(), until.getDate(), 23, 59, 59)
    }

    setBusy(true)
    setErr('')
    try {
      const remind = due ? form.remind : NO_REMINDER
      if (due && remind >= 0) askNotificationPermission()

      if (!todo && asProjectTask && form.projectId) {
        let desc = form.description.trim()
        if (subtasks.length > 0) {
          const cl = subtasks.map((s) => `- [${s.done ? 'x' : ' '}] ${s.title}`).join('\n')
          desc = desc ? `${desc}\n\n${cl}` : cl
        }
        const task = await planApi.createTask(form.projectId, {
          title: form.title.trim(),
          description: desc,
          status: 'todo',
          priority: form.priority,
          milestone_id: form.milestoneId,
          due_at: due ? due.toISOString() : null,
          all_day: due ? form.allDay : true,
          remind_minutes: remind,
        })
        notify(`已创建项目任务 #${task.number}：${task.title}`)
        onSaved()
        onClose()
        return
      }

      const payload: TodoInput = {
        list_id: form.listId,
        title: form.title.trim(),
        description: form.description,
        done: todo?.done,
        priority: form.priority,
        tags: form.tags,
        due_at: due ? due.toISOString() : null,
        all_day: due ? form.allDay : true,
        remind_minutes: remind,
        repeat: form.repeat,
        repeat_interval: form.interval || 1,
        repeat_days: form.days,
        repeat_until: until ? until.toISOString() : null,
        note_id: form.noteId,
        project_id: form.projectId,
        goal_id: form.goalId,
        subtasks: todo ? undefined : subtasks.map((s) => ({ title: s.title, done: s.done })),
      }

      let savedTodo: ScheduleTodo | undefined
      if (todo) savedTodo = await todoApi.update(todo.id, payload)
      else savedTodo = await todoApi.create(payload)
      notify(todo ? '待办已保存' : `已添加待办：${payload.title}`)
      onSaved()
      onClose()
      return savedTodo
    } catch (e: any) {
      setErr(e.message)
      return undefined
    } finally {
      setBusy(false)
    }
  }

  // A5 修复：转为项目任务前先保存未提交的编辑器草稿；保存失败时保持编辑器打开不丢失用户输入。
  const saveAndPromote = async () => {
    if (!todo || !onPromote || busy) return
    const trimmedTitle = form.title.trim()
    if (!trimmedTitle) {
      setErr('请输入标题')
      return
    }
    const dirty =
      trimmedTitle !== todo.title ||
      form.description !== (todo.description || '') ||
      form.priority !== todo.priority ||
      form.listId !== (todo.list_id || '') ||
      form.projectId !== (todo.project_id || '') ||
      form.goalId !== (todo.goal_id || '') ||
      form.noteId !== (todo.note_id || '')
    if (!dirty) {
      onClose()
      onPromote(todo)
      return
    }
    const saved = await save()
    if (saved) {
      onPromote(saved)
    }
  }

  const remove = () => {
    if (!todo) return
    confirm({
      title: `删除待办「${todo.title}」？`,
      description: todo.subtasks.length > 0 ? `包含 ${todo.subtasks.length} 条子任务，删除后无法恢复。` : '删除后无法恢复。',
      confirmLabel: '删除',
      danger: true,
      onConfirm: async () => {
        try {
          await todoApi.remove(todo.id)
          notify('待办已删除')
          onSaved()
          onClose()
        } catch (e: any) {
          notify('删除失败：' + e.message, true)
        }
      },
    })
  }

  const createNote = async () => {
    try {
      const title = form.title.trim() || '待办笔记'
      const n = await notesApi.create({ title, icon: '✅', content: form.description ? `${form.description}\n\n` : '' })
      setNotes((list) => [n, ...(list || [])])
      set('noteId', n.id)
      notify(`已新建笔记「${title}」并关联，保存待办后生效`)
    } catch (e: any) {
      notify('新建笔记失败：' + e.message, true)
    }
  }

  const remindOptions = form.allDay ? REMIND_ALLDAY : REMIND_TIMED
  const linkedNote = notes?.find((n) => n.id === form.noteId)

  return (
    <Dialog
      title={todo ? '编辑待办' : asProjectTask ? '新建项目任务' : '新建待办'}
      description={todo?.done && todo.done_at ? `已完成于 ${new Date(todo.done_at).toLocaleString('zh-CN', { hour12: false })}` : undefined}
      onClose={onClose}
      wide
      mobileFullscreen
      footer={
        <>
          {todo && (
            <button type="button" onClick={remove} className="ui-btn mr-auto">
              <Trash2 className="h-3.5 w-3.5" /> 删除
            </button>
          )}
          {todo && onPromote && (
            <button
              type="button"
              disabled={busy}
              onClick={() => void saveAndPromote()}
              className="ui-btn"
              title="保存当前修改并将此个人待办升级为项目看板任务（分配 #任务号）"
            >
              <FolderUp className="h-3.5 w-3.5" /> 转为项目任务…
            </button>
          )}
          <button type="button" onClick={onClose} className="ui-btn">
            取消
          </button>
          <button type="button" onClick={save} disabled={busy} className="ui-btn ui-btn-primary">
            {busy && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
            保存
          </button>
        </>
      }
    >
      <form
        onSubmit={(e) => {
          e.preventDefault()
          void save()
        }}
        className="space-y-4"
      >
        {todo?.targets && todo.targets.length > 0 && (
          <div className="rounded-lg border border-primary/25 bg-primary-soft/25 px-3 py-2">
            <div className="mb-1.5 text-[11.5px] font-medium text-muted">快捷跳转</div>
            <PlanTargetChips
              targets={todo.targets}
              onOpened={onClose}
              onError={(e) => notify(e.message || '打开失败', true)}
            />
          </div>
        )}
        <Field label="标题">
          <textarea
            autoFocus
            rows={2}
            value={form.title}
            onChange={(e) => set('title', e.target.value.replace(/\n/g, ' '))}
            onKeyDown={(e) => {
              if (e.key === 'Enter' && !e.nativeEvent.isComposing) {
                e.preventDefault()
                void save()
              }
            }}
            className="ui-textarea min-h-[44px] resize-none py-2 text-[15px] font-medium leading-snug"
            placeholder="要做什么？"
          />
        </Field>

        {/* List selector (always available for personal todos, even when linked to a project) */}
        {!asProjectTask && (
          <Field label="所属清单">
            <select value={form.listId} onChange={(e) => set('listId', e.target.value)} className="ui-select">
              <option value="">收集箱</option>
              {lists.map((l) => (
                <option key={l.id} value={l.id}>
                  {l.icon ? l.icon + ' ' : ''}
                  {l.name}
                </option>
              ))}
            </select>
          </Field>
        )}

        {/* Goal link; a goal that is gone or not synced yet stays selected instead of being dropped */}
        {!asProjectTask && (goals.length > 0 || form.goalId) && (
          <Field label="关联目标（可选）" hint="完成情况会计入目标进度">
            <select value={form.goalId} onChange={(e) => set('goalId', e.target.value)} className="ui-select">
              <option value="">不关联</option>
              {form.goalId && !goals.some((g) => g.id === form.goalId) && <option value={form.goalId}>当前关联的目标</option>}
              {goals
                .filter((g) => g.status === 'active' || g.status === 'paused' || g.id === form.goalId)
                .map((g) => (
                  <option key={g.id} value={g.id}>
                    {g.title}
                  </option>
                ))}
            </select>
          </Field>
        )}

        {/* Project link + target mode switch when creating */}
        {projects && projects.length > 0 && (
          <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
            <Field label="关联项目（可选）" hint="关联后也会显示在项目概览与计划页">
              <select
                value={form.projectId}
                onChange={(e) => {
                  const pid = e.target.value
                  setForm((f) => ({ ...f, projectId: pid, milestoneId: '' }))
                  if (!pid) setAsProjectTask(false)
                }}
                className="ui-select"
              >
                <option value="">不关联</option>
                {projects
                  .filter((p) => !p.archived || p.id === form.projectId)
                  .map((p) => (
                    <option key={p.id} value={p.id}>
                      {p.name}
                    </option>
                  ))}
              </select>
            </Field>
            {!todo && form.projectId && (
              <Field label="创建落点" hint={asProjectTask ? '自动分配 #任务号，进入项目看板并支持提交关闭' : '保留在个人待办，并与项目双向可见'}>
                <div className="inline-flex h-[34px] w-full items-center rounded-md border border-hairline bg-surface p-0.5 text-[12.5px]">
                  <button
                    type="button"
                    onClick={() => setAsProjectTask(false)}
                    className={`flex-1 rounded-[5px] py-1 font-medium transition-colors ${!asProjectTask ? 'bg-canvas text-ink shadow-xs' : 'text-muted hover:text-ink'}`}
                  >
                    个人待办
                  </button>
                  <button
                    type="button"
                    onClick={() => setAsProjectTask(true)}
                    className={`flex-1 rounded-[5px] py-1 font-medium transition-colors ${asProjectTask ? 'bg-canvas text-ink shadow-xs' : 'text-muted hover:text-ink'}`}
                  >
                    项目看板任务
                  </button>
                </div>
              </Field>
            )}
          </div>
        )}

        {/* Milestone selector when creating directly as project task */}
        {!todo && asProjectTask && milestones.length > 0 && (
          <Field label="所属里程碑（可选）">
            <select value={form.milestoneId} onChange={(e) => set('milestoneId', e.target.value)} className="ui-select">
              <option value="">不关联里程碑</option>
              {milestones.map((m) => (
                <option key={m.id} value={m.id}>
                  {m.title}
                </option>
              ))}
            </select>
          </Field>
        )}

        {/* Priority */}
        <Field label="优先级">
          <div className="flex flex-wrap gap-2">
            {[0, 1, 2, 3].map((p) => (
              <button
                key={p}
                type="button"
                onClick={() => set('priority', p)}
                className={`inline-flex items-center gap-1.5 rounded-md border px-3 py-1.5 text-[12.5px] font-medium transition-colors ${
                  form.priority === p ? PRIO_BTN[p] + ' ring-1 ring-current/30' : 'border-hairline bg-surface text-muted hover:text-ink'
                }`}
              >
                <Flag className="h-3.5 w-3.5" />
                {TODO_PRIORITY_LABEL[p]}
              </button>
            ))}
          </div>
        </Field>

        {/* Due date & time */}
        <div className="space-y-2.5 rounded-lg border border-hairline-soft bg-surface/60 p-3">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <span className="text-[12.5px] font-medium text-ink">截止日期（可选，留空为无日期）</span>
            <div className="flex items-center gap-1 text-[11.5px]">
              <button type="button" className="ui-btn h-6 px-2 text-[11.5px]" onClick={() => setDue(toDateInput(new Date()))}>
                今天
              </button>
              <button type="button" className="ui-btn h-6 px-2 text-[11.5px]" onClick={() => setDue(toDateInput(addDays(new Date(), 1)))}>
                明天
              </button>
              <button type="button" className="ui-btn h-6 px-2 text-[11.5px]" onClick={() => setDue(nextMondayDate())}>
                下周一
              </button>
              {form.dueDate && (
                <button
                  type="button"
                  className="ui-btn h-6 px-2 text-[11.5px] text-muted"
                  onClick={() => setForm((f) => ({ ...f, dueDate: '', remind: NO_REMINDER, repeat: 'none', interval: 1, days: [], until: '' }))}
                >
                  清除
                </button>
              )}
            </div>
          </div>
          <div className="flex flex-wrap items-center gap-3">
            <input type="date" value={form.dueDate} onChange={(e) => setDue(e.target.value)} className="ui-input w-full sm:w-44" />
            {form.dueDate && (
              <>
                <div className="flex items-center gap-2">
                  <span className="text-[12.5px] text-muted">全天</span>
                  <Switch
                    checked={form.allDay}
                    label="全天"
                    onChange={(v) => setForm((f) => ({ ...f, allDay: v, remind: v ? (f.remind > 0 && f.remind < 1440 ? NO_REMINDER : f.remind) : f.remind }))}
                  />
                </div>
                {!form.allDay && <input type="time" value={form.dueTime} onChange={(e) => set('dueTime', e.target.value)} className="ui-input w-[116px]" />}
              </>
            )}
          </div>
          {form.dueDate && (
            <div className={`grid gap-3 pt-1 ${!asProjectTask ? 'grid-cols-1 sm:grid-cols-2' : 'grid-cols-1'}`}>
              <Field label="提醒">
                <select value={form.remind} onChange={(e) => set('remind', +e.target.value)} className="ui-select">
                  {(remindOptions.includes(form.remind) ? remindOptions : [...remindOptions, form.remind].sort((a, b) => a - b)).map((m) => (
                    <option key={m} value={m}>
                      {remindOption(m, form.allDay)}
                    </option>
                  ))}
                </select>
              </Field>
              {!asProjectTask && (
                <RepeatSelect value={form} onChange={(p) => setForm((f) => ({ ...f, ...p }))} />
              )}
            </div>
          )}
          {!asProjectTask && form.dueDate && (
            <RepeatDetails
              value={form}
              start={form.dueDate}
              untilHint="勾选完成时自动生成下一周期待办，直到此日期为止"
              onChange={(p) => setForm((f) => ({ ...f, ...p }))}
            />
          )}
        </div>

        {/* Subtasks */}
        <div className="space-y-2">
          <div className="flex items-center justify-between">
            <span className="ui-label !mb-0">
              子任务清单
              {subtasks.length > 0 && (
                <span className="ml-1.5 font-mono text-[11px] font-normal text-muted">
                  {subtasks.filter((s) => s.done).length}/{subtasks.length}
                </span>
              )}
            </span>
            {!todo && asProjectTask && subtasks.length > 0 && <span className="text-[11.5px] text-muted">将自动转为任务描述的 Markdown 复选框</span>}
          </div>
          {subtasks.length > 0 && (
            <div className="space-y-1 rounded-lg border border-hairline-soft bg-surface/40 p-2">
              {subtasks.map((st, idx) => (
                <div key={st.id || idx} className="group flex items-center gap-2 rounded px-1.5 py-1 hover:bg-surface">
                  <button
                    type="button"
                    onClick={() => void toggleSubtask(idx)}
                    className="shrink-0 text-[var(--cal-todo-solid)]"
                    aria-label={st.done ? '取消完成子任务' : '完成子任务'}
                  >
                    {st.done ? <CheckCircle2 className="h-4 w-4" /> : <Circle className="h-4 w-4 text-muted-soft hover:text-[var(--cal-todo-solid)]" />}
                  </button>
                  <span className={`min-w-0 flex-1 text-[13px] ${st.done ? 'text-muted line-through' : 'text-ink'}`}>{st.title}</span>
                  <button
                    type="button"
                    onClick={() => void removeSubtask(idx)}
                    className="rounded p-1 text-muted-soft opacity-100 hover:text-tone-error sm:p-0.5 sm:opacity-0 sm:group-hover:opacity-100"
                    aria-label="删除子任务"
                  >
                    <X className="h-3.5 w-3.5" />
                  </button>
                </div>
              ))}
            </div>
          )}
          <div className="flex gap-1.5">
            <input
              value={subDraft}
              onChange={(e) => setSubDraft(e.target.value)}
              onKeyDown={(e) => {
                if (e.key === 'Enter' && !e.nativeEvent.isComposing) {
                  e.preventDefault()
                  void addSubtask()
                }
              }}
              className="ui-input"
              placeholder="输入子任务并按回车连续添加…"
            />
            <button type="button" onClick={() => void addSubtask()} className="ui-btn shrink-0">
              <Plus className="h-3.5 w-3.5" /> 添加
            </button>
          </div>
        </div>

        {/* Tags (personal todo only) */}
        {!asProjectTask && (
          <Field label="标签（可选）">
            <div className="space-y-2">
              {form.tags.length > 0 && (
                <div className="flex flex-wrap gap-1.5">
                  {form.tags.map((tg) => (
                    <span key={tg} className="inline-flex items-center gap-1 rounded-full border border-hairline bg-surface px-2.5 py-0.5 text-[12px] text-ink">
                      #{tg}
                      <button
                        type="button"
                        onClick={() => set('tags', form.tags.filter((x) => x !== tg))}
                        className="text-muted hover:text-tone-error"
                        aria-label={`移除标签 ${tg}`}
                      >
                        <X className="h-3 w-3" />
                      </button>
                    </span>
                  ))}
                </div>
              )}
              <div className="flex gap-1.5">
                <input
                  value={tagDraft}
                  onChange={(e) => setTagDraft(e.target.value)}
                  onKeyDown={(e) => {
                    if ((e.key === 'Enter' || e.key === ',') && !e.nativeEvent.isComposing) {
                      e.preventDefault()
                      addTag()
                    }
                  }}
                  className="ui-input"
                  placeholder="输入标签后按回车添加"
                />
                <button type="button" onClick={addTag} className="ui-btn shrink-0">
                  添加
                </button>
              </div>
            </div>
          </Field>
        )}

        {/* Description */}
        <Field label="备注（可选，支持 Markdown）">
          <textarea value={form.description} onChange={(e) => set('description', e.target.value)} rows={4} className="ui-textarea min-h-[108px]" placeholder="补充细节、链接或背景说明…" />
        </Field>

        {/* Linked note (personal todo only) */}
        {!asProjectTask && (
          <Field label="关联笔记（可选）">
            <div className="flex gap-2">
              <select value={form.noteId} onChange={(e) => set('noteId', e.target.value)} className="ui-select min-w-0 flex-1" disabled={!notes}>
                <option value="">{notes ? '不关联' : '加载中…'}</option>
                {notes?.map((n) => (
                  <option key={n.id} value={n.id}>
                    {n.icon ? n.icon + ' ' : ''}
                    {noteTitle(n)}
                  </option>
                ))}
              </select>
              {linkedNote ? (
                <button
                  type="button"
                  className="ui-btn ui-btn-lg shrink-0"
                  onClick={() => {
                    onClose()
                    openNote(linkedNote.id)
                  }}
                >
                  <ExternalLink className="h-3.5 w-3.5" /> 打开
                </button>
              ) : (
                <button type="button" className="ui-btn ui-btn-lg shrink-0" onClick={createNote}>
                  <FilePlus2 className="h-3.5 w-3.5" /> 新建笔记
                </button>
              )}
            </div>
          </Field>
        )}

        {err && (
          <div className="text-[12px] text-tone-error" role="alert">
            {err}
          </div>
        )}
        <button type="submit" hidden />
      </form>
    </Dialog>
  )
}

// ---------------------------------------------------------------- Promote to Project Task Dialog

export function PromoteTodoDialog({
  todo,
  onClose,
  onPromoted,
}: {
  todo: ScheduleTodo
  onClose: () => void
  onPromoted: () => void
}) {
  const { notify } = useShell()
  const [projects, setProjects] = useState<{ id: string; name: string; archived: boolean }[] | null>(null)
  const [projectId, setProjectId] = useState(todo.project_id || '')
  const [milestones, setMilestones] = useState<Milestone[]>([])
  const [milestoneId, setMilestoneId] = useState('')
  const [archiveTodo, setArchiveTodo] = useState(false)
  const [busy, setBusy] = useState(false)
  const [err, setErr] = useState('')

  useEffect(() => {
    listProjectsViaBroker().then(
      (list) => {
        const active = list.filter((p) => !p.archived || p.id === todo.project_id)
        setProjects(active)
        if (!projectId && active.length > 0) setProjectId(active[0].id)
      },
      () => setProjects([]),
    )
  }, [])

  useEffect(() => {
    if (!projectId) {
      setMilestones([])
      setMilestoneId('')
      return
    }
    planApi.get(projectId).then(
      (p) => setMilestones(p.milestones || []),
      () => setMilestones([]),
    )
  }, [projectId])

  const submit = async () => {
    if (!projectId) {
      setErr('请选择目标项目')
      return
    }
    setBusy(true)
    setErr('')
    try {
      const res = await todoApi.promote(todo.id, {
        project_id: projectId,
        milestone_id: milestoneId,
        archive_todo: archiveTodo,
      })
      notify(`已转为项目任务 #${res.task.number}：${res.task.title}`, {
        link: { module: 'projects', tab: projectId, ref: 'tab:plan' },
        actionLabel: '查看计划',
      })
      onPromoted()
      onClose()
    } catch (e: any) {
      setErr(e.message)
    } finally {
      setBusy(false)
    }
  }

  return (
    <Dialog
      title="转为项目任务"
      description={`将「${todo.title}」升级为项目看板中的正式任务，自动分配 #任务号并支持 Git Commit 自动关闭。`}
      onClose={onClose}
      footer={
        <>
          <button type="button" onClick={onClose} className="ui-btn">
            取消
          </button>
          <button type="button" onClick={submit} disabled={busy || !projectId} className="ui-btn ui-btn-primary">
            {busy ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <ArrowUpRight className="h-3.5 w-3.5" />}
            转为项目任务
          </button>
        </>
      }
    >
      <div className="space-y-4">
        <Field label="目标项目">
          <select
            value={projectId}
            onChange={(e) => {
              setProjectId(e.target.value)
              setMilestoneId('')
            }}
            className="ui-select"
            disabled={!projects}
          >
            <option value="">{projects ? (projects.length ? '请选择项目' : '暂无可用项目') : '加载中…'}</option>
            {projects?.map((p) => (
              <option key={p.id} value={p.id}>
                {p.name}
              </option>
            ))}
          </select>
        </Field>
        {milestones.length > 0 && (
          <Field label="所属里程碑（可选）">
            <select value={milestoneId} onChange={(e) => setMilestoneId(e.target.value)} className="ui-select">
              <option value="">不关联里程碑</option>
              {milestones.map((m) => (
                <option key={m.id} value={m.id}>
                  {m.title}
                </option>
              ))}
            </select>
          </Field>
        )}
        {todo.subtasks.length > 0 && (
          <div className="rounded-lg border border-hairline-soft bg-surface px-3 py-2 text-[12.5px] text-muted">
            包含 <span className="font-mono font-medium text-ink">{todo.subtasks.length}</span> 条子任务，将自动转写为任务描述中的 Markdown 复选框（<code className="font-mono">- [ ]</code>）。
          </div>
        )}
        <div className="flex items-center justify-between rounded-lg border border-hairline-soft bg-surface/60 px-3 py-2.5">
          <div>
            <div className="text-[13px] font-medium text-ink">保留原待办为已完成</div>
            <div className="text-[12px] text-muted">关闭则直接移除原个人待办，避免重复显示</div>
          </div>
          <Switch checked={archiveTodo} onChange={setArchiveTodo} label="保留原待办" />
        </div>
        {err && <div className="text-[12px] text-tone-error">{err}</div>}
      </div>
    </Dialog>
  )
}

// ---------------------------------------------------------------- Todo List Dialog

export function TodoListDialog({
  list,
  onClose,
  onSaved,
  onDeleted,
}: {
  list?: TodoList | null
  onClose: () => void
  onSaved: () => void
  onDeleted?: () => void
}) {
  const { notify, confirm } = useShell()
  const [name, setName] = useState(list?.name || '')
  const [color, setColor] = useState(list?.color || LIST_COLORS[0])
  const [icon, setIcon] = useState(list?.icon || '')
  const [busy, setBusy] = useState(false)
  const [err, setErr] = useState('')

  const save = async () => {
    if (!name.trim()) {
      setErr('请填写清单名称')
      return
    }
    setBusy(true)
    setErr('')
    try {
      if (list) {
        await todoApi.updateList(list.id, { name: name.trim(), color, icon: icon.trim(), sort_order: list.sort_order })
        notify('清单已更新')
      } else {
        await todoApi.createList({ name: name.trim(), color, icon: icon.trim() })
        notify(`已新建清单「${name.trim()}」`)
      }
      onSaved()
      onClose()
    } catch (e: any) {
      setErr(e.message)
    } finally {
      setBusy(false)
    }
  }

  const remove = () => {
    if (!list) return
    confirm({
      title: `删除清单「${list.name}」？`,
      description: '清单下的所有待办不会丢失，将自动回到「收集箱」。',
      confirmLabel: '删除',
      danger: true,
      onConfirm: async () => {
        try {
          await todoApi.removeList(list.id)
          notify('清单已删除，原待办已移至收集箱')
          onDeleted ? onDeleted() : onSaved()
          onClose()
        } catch (e: any) {
          notify('删除失败：' + e.message, true)
        }
      },
    })
  }

  return (
    <Dialog
      title={list ? '编辑清单' : '新建清单'}
      onClose={onClose}
      footer={
        <>
          {list && (
            <button type="button" onClick={remove} className="ui-btn mr-auto">
              <Trash2 className="h-3.5 w-3.5" /> 删除
            </button>
          )}
          <button type="button" onClick={onClose} className="ui-btn">
            取消
          </button>
          <button type="button" onClick={save} disabled={busy} className="ui-btn ui-btn-primary">
            {busy && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
            保存
          </button>
        </>
      }
    >
      <form
        onSubmit={(e) => {
          e.preventDefault()
          void save()
        }}
        className="space-y-4"
      >
        <div className="grid grid-cols-[84px_minmax(0,1fr)] gap-3">
          <Field label="图标">
            <input value={icon} onChange={(e) => setIcon(e.target.value)} className="ui-input text-center" placeholder="📁" maxLength={8} />
          </Field>
          <Field label="名称">
            <input autoFocus value={name} onChange={(e) => setName(e.target.value)} className="ui-input" placeholder="例如：工作、学习、生活" />
          </Field>
        </div>
        <Field label="颜色">
          <div className="flex flex-wrap gap-2">
            {LIST_COLORS.map((c) => (
              <button
                key={c}
                type="button"
                onClick={() => setColor(c)}
                className={`h-7 w-7 rounded-full transition-transform ${color === c ? 'scale-110 ring-2 ring-ink ring-offset-2 ring-offset-canvas' : 'hover:scale-105'}`}
                style={{ backgroundColor: c }}
                aria-label={c}
              />
            ))}
          </div>
        </Field>
        {err && <div className="text-[12px] text-tone-error">{err}</div>}
        <button type="submit" hidden />
      </form>
    </Dialog>
  )
}

/** Convenience helper to jump straight to a project's plan tab from anywhere. */
export function openProjectTask(projectId: string, _taskId?: string) {
  openLink({ module: 'projects', tab: projectId, ref: 'tab:plan' })
}
