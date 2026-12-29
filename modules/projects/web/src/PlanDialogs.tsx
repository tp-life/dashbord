/** 项目任务和里程碑的编辑对话框。 */
import { useContext, useEffect, useLayoutEffect, useRef, useState } from 'react'
import { ArrowUpRight, GitCommitHorizontal, Loader2, Trash2 } from 'lucide-react'
import { useShell } from './runtime'
import { Dialog, Field } from './runtime'
import { fromInputs, toDateInput, toTimeInput } from '@workbench/ui/datetime'
import { PlanSubmission, TaskSubmission } from './TaskDrafts'
import { operationId } from './taskRequests'
import { useReminderOptions } from './reminders'
import {
  NO_REMINDER,
  planApi,
  PRIORITY_LABEL,
  relTime,
  shortSha,
  STATUS_LABEL,
  type Milestone,
  type MilestoneInput,
  type Task,
  type TaskInput,
  type TaskStatus,
} from './api'

interface DueForm {
  date: string
  time: string // '' = all day
  remind: number
}

function dueFromIso(iso: string | null | undefined, allDay: boolean, remind: number): DueForm {
  if (!iso) return { date: '', time: '', remind }
  const d = new Date(iso)
  return { date: toDateInput(d), time: allDay ? '' : toTimeInput(d), remind }
}

/** → [due_at ISO | null, all_day] or an error message. */
function dueToIso(f: DueForm): [string | null, boolean] | string {
  if (!f.date) return [null, true]
  const d = fromInputs(f.date, f.time || undefined)
  if (!d) return '日期或时间无效'
  return [d.toISOString(), !f.time]
}

function DueFields({ value, onChange }: { value: DueForm; onChange: (v: DueForm) => void }) {
  const reminders = useReminderOptions()
  const allDay = !value.time
  const opts = allDay ? reminders.all_day : reminders.timed
  return (
    <div className="grid grid-cols-1 gap-3 sm:grid-cols-3">
      <Field label="截止日期">
        <input type="date" className="ui-input" value={value.date} onChange={(e) => onChange({ ...value, date: e.target.value, remind: e.target.value ? value.remind : NO_REMINDER })} />
      </Field>
      <Field label="时间（可选）">
        <input type="time" className="ui-input" value={value.time} disabled={!value.date} onChange={(e) => onChange({ ...value, time: e.target.value })} />
      </Field>
      <Field label="提醒">
        <select className="ui-select" value={opts.some((o) => o.minutes === value.remind) ? value.remind : NO_REMINDER} disabled={!value.date} onChange={(e) => onChange({ ...value, remind: Number(e.target.value) })}>
          {opts.map((o) => (
            <option key={o.minutes} value={o.minutes}>
              {o.label}
            </option>
          ))}
        </select>
      </Field>
    </div>
  )
}

/** 编辑器输入约束。切换控制由看板提供，其他宿主可直接打开单任务编辑器。 */
interface TaskDialogProps {
  projectId: string
  task?: Task
  initial?: Partial<TaskInput>
  milestones?: Milestone[]
  projectName?: string
  onOpenProject?: () => void
  onClose: () => void
  onSaved: () => void
  hidden?: boolean
  switching?: { label: string; cancel: () => void; keep: () => void }
}

/**
 * 根据 props（TaskDialogProps）渲染项目和任务独占的编辑器，返回 React 元素。
 * 当其他入口直接替换任务时强制重建表单。输入和保存异常由内部编辑器保留并报告。
 */
export function TaskDialog(props: TaskDialogProps) {
  return <TaskEditor key={JSON.stringify([props.projectId, props.task?.id])} {...props} />
}

/**
 * 根据 TaskDialogProps 中的任务快照、里程碑和导航回调生成表单，返回 React 元素或 null。
 * 保留的会话不挂载弹窗和快捷键，仍持有各自的表单、错误和进行中的请求。
 */
function TaskEditor({
  projectId, task, initial, milestones, projectName, onOpenProject, onClose, onSaved, hidden, switching,
}: TaskDialogProps) {
  const { confirm, notify } = useShell()
  const src = task || initial || {}
  const [title, setTitle] = useState(src.title || '')
  const [description, setDescription] = useState(src.description || '')
  const [status, setStatus] = useState<TaskStatus>(src.status || 'todo')
  const [priority, setPriority] = useState(src.priority || 0)
  const [milestone, setMilestone] = useState(src.milestone_id || '')
  // 草稿操作号与正式记录分开保存。父项在另一页确认后也不能把原选择默默改成「无」。
  const [parent, setParent] = useState('')
  const pending = useContext(PlanSubmission).pending.filter(row => row.project_id === projectId)
  const [loadedMilestones, setLoadedMilestones] = useState<Milestone[]>(milestones || [])
  const [due, setDue] = useState<DueForm>(() => dueFromIso(src.due_at, src.all_day ?? true, src.remind_minutes ?? NO_REMINDER))
  const [busy, setBusy] = useState(false)
  const [err, setErr] = useState('')

  useEffect(() => {
    if (milestones) {
      setLoadedMilestones(milestones)
      return
    }
    planApi.get(projectId).then(
      (p) => setLoadedMilestones(p.milestones || []),
      () => setLoadedMilestones([]),
    )
  }, [projectId, milestones])

  const mounted = useRef(false)
  const writing = useRef(false)
  const submitTask = useContext(TaskSubmission)
  const [submissionId] = useState(operationId)
  // 宿主可能在请求返回前直接替换任务。同步卸载标记使旧回执不能调用新弹窗的关闭回调。
  useLayoutEffect(() => {
    mounted.current = true
    return () => { mounted.current = false }
  }, [])

  /** 无参数。返回 Promise<void>。同一实例只允许一次写入，失败后保留原表单并显示原因。 */
  const save = async () => {
    if (writing.current || !mounted.current) return
    if (task?.project_id && task.project_id !== projectId) return setErr('任务不属于当前项目，请重新打开')
    const d = dueToIso(due)
    if (typeof d === 'string') return setErr(d)
    if (!title.trim()) return setErr('请填写任务标题')
    const input: TaskInput = {
      title: title.trim(),
      description,
      status,
      priority,
      milestone_id: milestone,
      due_at: d[0],
      all_day: d[1],
      remind_minutes: d[0] ? due.remind : NO_REMINDER,
    }
    writing.current = true
    setBusy(true)
    setErr('')
    try {
      await submitTask(projectId, input, submissionId, task, parent)
      if (!mounted.current) return
      onSaved()
      onClose()
    } catch (e: any) {
      setErr(e.message)
    } finally {
      writing.current = false
      setBusy(false)
    }
  }

  /** 无参数，打开移入回收站确认，无返回值。异步确认先核对当前实例，失败保留表单。 */
  const remove = () =>
    task &&
    confirm({
      title: `将任务 #${task.number} 移入回收站？`,
      description: `「${task.title}」将从看板和提醒中移除，默认保留 30 天。`,
      danger: true,
      confirmLabel: '移入回收站',
      /** 无参数，按打开时的项目和版本请求移入回收站，返回 Promise。冲突时保留表单并提示刷新。 */
      onConfirm: async () => {
        if (writing.current || !mounted.current) return
        if (task.project_id !== projectId) return setErr('任务不属于当前项目，请重新打开')
        writing.current = true
        setBusy(true)
        try {
          const receipt = await planApi.recycleTask(task)
          if (receipt.warning) notify(receipt.warning, true)
          if (!mounted.current) return
          onSaved()
          onClose()
        } catch (error) {
          setErr(error instanceof Error ? error.message : '移入回收站失败')
        } finally {
          writing.current = false
          setBusy(false)
        }
      },
    })

  if (hidden) return null
  /** 无参数，无返回值。切换确认期间关闭只取消切换，提交期间不得销毁回执归属的草稿。 */
  const dismiss = () => {
    if (switching) switching.cancel()
    else if (!writing.current) onClose()
  }

  return (
    <Dialog
      title={task ? `${projectName ? projectName + ' · ' : ''}任务 #${task.number}` : '新建任务'}
      description={task ? undefined : '在提交说明中用 task:12 关联任务 #12。完成任务需在看板中确认。'}
      onClose={dismiss}
      wide
      footer={
        <>
          {task && !switching && (
            <button type="button" className="ui-btn ui-btn-danger mr-auto" disabled={busy} onClick={remove}>
              <Trash2 className="h-3.5 w-3.5" /> 移入回收站
            </button>
          )}
          {onOpenProject && !busy && (
            <button
              type="button"
              className="ui-btn"
              onClick={() => {
                onClose()
                onOpenProject()
              }}
            >
              前往项目 <ArrowUpRight className="h-3.5 w-3.5" />
            </button>
          )}
          {switching && (
            <>
              <button type="button" className="ui-btn" disabled={busy} onClick={onClose}>放弃并切换</button>
              <button type="button" className="ui-btn" onClick={switching.keep}>保留草稿并切换</button>
            </>
          )}
          <button type="button" className="ui-btn" disabled={busy && !switching} onClick={dismiss}>
            {switching ? '取消切换' : '取消'}
          </button>
          <button type="button" className="ui-btn ui-btn-primary" disabled={busy} onClick={save}>
            {busy && <Loader2 className="h-3.5 w-3.5 animate-spin" />}{switching ? '保存并切换' : '保存'}
          </button>
        </>
      }
    >
      {switching && <p role="status" className="text-[13px] text-muted">收到{switching.label}的打开请求。保留的草稿仅在当前看板有效，尚未备份。</p>}
      <fieldset disabled={busy} className="min-w-0 space-y-3">
        <Field label="标题">
          <input className="ui-input" autoFocus value={title} onChange={(e) => setTitle(e.target.value)} onKeyDown={(e) => e.key === 'Enter' && !e.nativeEvent.isComposing && !e.repeat && save()} />
        </Field>
        <div className="grid grid-cols-1 gap-3 sm:grid-cols-3">
          <Field label="状态">
            <select className="ui-select" value={status} onChange={(e) => setStatus(e.target.value as TaskStatus)}>
              {(Object.keys(STATUS_LABEL) as TaskStatus[]).map((s) => (
                <option key={s} value={s}>
                  {STATUS_LABEL[s]}
                </option>
              ))}
            </select>
          </Field>
          <Field label="优先级">
            <select className="ui-select" value={priority} onChange={(e) => setPriority(Number(e.target.value))}>
              {PRIORITY_LABEL.map((l, i) => (
                <option key={i} value={i}>
                  {l}
                </option>
              ))}
            </select>
          </Field>
          <Field label="里程碑">
            <select className="ui-select" value={parent ? 'draft:' + parent : milestone ? 'saved:' + milestone : ''}
              onChange={(e) => {
                const value = e.target.value
                setParent(value.startsWith('draft:') ? value.slice(6) : '')
                setMilestone(value.startsWith('saved:') ? value.slice(6) : '')
              }}>
              <option value="">无</option>
              {parent && !pending.some(row => row.operation_id === parent) && (
                <option value={'draft:' + parent}>原里程碑草稿（提交时核对）</option>
              )}
              {pending.map(row => (
                <option key={row.operation_id} value={'draft:' + row.operation_id}>
                  {row.input.title}（待确认 · {row.operation_id.slice(0, 8)}）
                </option>
              ))}
              {loadedMilestones.map((m) => (
                <option key={m.id} value={'saved:' + m.id}>
                  {m.title}
                </option>
              ))}
            </select>
          </Field>
        </div>
        <DueFields value={due} onChange={setDue} />
        <Field label="说明（可选）">
          <textarea className="ui-textarea" rows={4} value={description} onChange={(e) => setDescription(e.target.value)} />
        </Field>
      </fieldset>
      {task?.commits && task.commits.length > 0 && (
        <div>
          <div className="ui-eyebrow pb-1.5">关联提交</div>
          <div className="space-y-1">
            {task.commits.map((c) => (
              <div key={c.sha} className="flex items-center gap-2 text-[12.5px]">
                <GitCommitHorizontal className="h-3.5 w-3.5 shrink-0 text-muted-soft" />
                <span className="font-mono text-[11.5px] text-muted">{shortSha(c.sha)}</span>
                <span className="min-w-0 flex-1 truncate text-ink">{c.subject}</span>
                {c.closes && <span className="shrink-0 text-[11px] text-tone-ok">关闭了任务</span>}
                <span className="shrink-0 text-[11.5px] text-muted">{relTime(c.at)}</span>
              </div>
            ))}
          </div>
        </div>
      )}
      {err && (
        <div className="text-[12px] text-tone-error" role="alert">
          {err}
        </div>
      )}
    </Dialog>
  )
}

/** 接收项目标识、可选里程碑和关闭、刷新回调，返回编辑对话框。请求失败时保留当前输入并展示错误。 */
export function MilestoneDialog({ projectId, milestone, onClose, onSaved }: { projectId: string; milestone?: Milestone; onClose: () => void; onSaved: () => void }) {
  const reminders = useReminderOptions()
  const { confirm, notify } = useShell()
  const { submit } = useContext(PlanSubmission)
  const [operation] = useState(operationId)
  // 弹窗以项目和目标为键。列表被刷新时保持打开表单时的原版本，不能用新版本替旧输入授权。
  const [original] = useState(milestone)
  const [title, setTitle] = useState(milestone?.title || '')
  const [description, setDescription] = useState(milestone?.description || '')
  const [done, setDone] = useState(milestone?.done || false)
  const [due, setDue] = useState<DueForm>(() => dueFromIso(milestone?.due_at, true, milestone?.remind_minutes ?? NO_REMINDER))
  const [busy, setBusy] = useState(false)
  const [err, setErr] = useState('')

  const writing = useRef(false)
  const mounted = useRef(false)
  // 任务提醒可以直接切换编辑对象。卸载后迟到的确认和保存结果不得关闭新弹窗。
  useLayoutEffect(() => {
    mounted.current = true
    return () => { mounted.current = false }
  }, [])

  /** 无参数，保存当前里程碑并返回 Promise。提交期间禁止移入回收站，失败时保留输入。 */
  const save = async () => {
    if (writing.current || !mounted.current) return
    if (!title.trim()) return setErr('请填写里程碑标题')
    const d = dueToIso({ ...due, time: '' })
    if (typeof d === 'string') return setErr(d)
    const input: MilestoneInput = { title: title.trim(), description, done, due_at: d[0], remind_minutes: d[0] ? due.remind : NO_REMINDER }
    writing.current = true
    setBusy(true)
    setErr('')
    try {
      await submit(projectId, input, operation, original)
      if (!mounted.current) return
      onSaved()
      onClose()
    } catch (e: any) {
      setErr(e.message)
    } finally {
      writing.current = false
      setBusy(false)
    }
  }

  /** 无参数，展示移入回收站确认，返回确认框调用结果。通过提交锁防止移入回收站回执晚到时覆盖后续编辑。 */
  const remove = () =>
    milestone &&
    confirm({
      title: `将里程碑「${milestone.title}」移入回收站？`,
      description: '任务仍在看板上。默认保留 30 天，恢复时不会覆盖任务的新归属。',
      danger: true,
      confirmLabel: '移入回收站',
      /** 无参数，按当前里程碑版本确认移入回收站，返回完成的 Promise。失败保留对话框，已提交的待同步结果单独提示。 */
      onConfirm: async () => {
        if (writing.current || !mounted.current) return
        if (milestone.project_id !== projectId) return setErr('里程碑不属于当前项目，请重新打开')
        writing.current = true
        setBusy(true)
        try {
          const receipt = await planApi.recycleMilestone(milestone)
          if (receipt.warning) notify(receipt.warning, true)
          if (!mounted.current) return
          onSaved()
          onClose()
        } catch (error) {
          setErr(error instanceof Error ? error.message : '移入回收站失败')
        } finally {
          writing.current = false
          setBusy(false)
        }
      },
    })

  return (
    <Dialog
      title={milestone ? '编辑里程碑' : '新建里程碑'}
      onClose={() => { if (!writing.current) onClose() }}
      footer={
        <>
          {milestone && (
            <button type="button" className="ui-btn ui-btn-danger mr-auto" disabled={busy} onClick={remove}>
              <Trash2 className="h-3.5 w-3.5" /> 移入回收站
            </button>
          )}
          <button type="button" className="ui-btn" disabled={busy} onClick={onClose}>
            取消
          </button>
          <button type="button" className="ui-btn ui-btn-primary" disabled={busy} onClick={save}>
            {busy && <Loader2 className="h-3.5 w-3.5 animate-spin" />}保存
          </button>
        </>
      }
    >
      <Field label="标题">
        <input className="ui-input" autoFocus value={title} onChange={(e) => setTitle(e.target.value)} placeholder="例如 v1.0 发布" />
      </Field>
      <div className="grid grid-cols-2 gap-3">
        <Field label="日期">
          <input type="date" className="ui-input" value={due.date} onChange={(e) => setDue({ ...due, date: e.target.value })} />
        </Field>
        <Field label="提醒">
          <select className="ui-select" value={reminders.all_day.some((o) => o.minutes === due.remind) ? due.remind : NO_REMINDER} disabled={!due.date} onChange={(e) => setDue({ ...due, remind: Number(e.target.value) })}>
            {reminders.all_day.map((o) => (
              <option key={o.minutes} value={o.minutes}>
                {o.label}
              </option>
            ))}
          </select>
        </Field>
      </div>
      <Field label="说明（可选）">
        <textarea className="ui-textarea" rows={3} value={description} onChange={(e) => setDescription(e.target.value)} />
      </Field>
      {milestone && (
        <label className="flex items-center gap-2 text-[13px]">
          <input type="checkbox" checked={done} onChange={(e) => setDone(e.target.checked)} /> 已达成
        </label>
      )}
      {err && (
        <div className="text-[12px] text-tone-error" role="alert">
          {err}
        </div>
      )}
    </Dialog>
  )
}
