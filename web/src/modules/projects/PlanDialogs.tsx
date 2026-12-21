import { useEffect, useState } from 'react'
import { ArrowUpRight, GitCommitHorizontal, Loader2, Trash2 } from 'lucide-react'
import { useShell } from '../../shell/context'
import { Dialog, Field } from '../../ui/forms'
import { fromInputs, toDateInput, toTimeInput } from '@workbench-modules/schedule/dates'
import { NO_REMINDER } from '@workbench-modules/schedule/api'
import { REMIND_ALLDAY, REMIND_TIMED, remindOption } from '@workbench-modules/schedule/EventDialog'
import { useScheduleSettings } from '@workbench-modules/schedule/settings'
import {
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
  useScheduleSettings() // the reminder labels show its time
  const allDay = !value.time
  const opts = allDay ? REMIND_ALLDAY : REMIND_TIMED
  return (
    <div className="grid grid-cols-1 gap-3 sm:grid-cols-3">
      <Field label="截止日期">
        <input type="date" className="ui-input" value={value.date} onChange={(e) => onChange({ ...value, date: e.target.value, remind: e.target.value ? value.remind : NO_REMINDER })} />
      </Field>
      <Field label="时间（可选）">
        <input type="time" className="ui-input" value={value.time} disabled={!value.date} onChange={(e) => onChange({ ...value, time: e.target.value })} />
      </Field>
      <Field label="提醒">
        <select className="ui-select" value={opts.includes(value.remind) ? value.remind : NO_REMINDER} disabled={!value.date} onChange={(e) => onChange({ ...value, remind: Number(e.target.value) })}>
          {opts.map((m) => (
            <option key={m} value={m}>
              {remindOption(m, allDay)}
            </option>
          ))}
        </select>
      </Field>
    </div>
  )
}

export function TaskDialog({
  projectId,
  task,
  initial,
  milestones,
  projectName,
  onOpenProject,
  onClose,
  onSaved,
}: {
  projectId: string
  task?: Task
  initial?: Partial<TaskInput>
  milestones?: Milestone[]
  projectName?: string
  onOpenProject?: () => void
  onClose: () => void
  onSaved: () => void
}) {
  const { confirm } = useShell()
  const src = task || initial || {}
  const [title, setTitle] = useState(src.title || '')
  const [description, setDescription] = useState(src.description || '')
  const [status, setStatus] = useState<TaskStatus>(src.status || 'todo')
  const [priority, setPriority] = useState(src.priority || 0)
  const [milestone, setMilestone] = useState(src.milestone_id || '')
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

  const save = async () => {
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
    setBusy(true)
    setErr('')
    try {
      if (task) await planApi.updateTask(task.id, input)
      else await planApi.createTask(projectId, input)
      onSaved()
      onClose()
    } catch (e: any) {
      setErr(e.message)
    } finally {
      setBusy(false)
    }
  }

  const remove = () =>
    task &&
    confirm({
      title: `删除任务 #${task.number}？`,
      description: task.title,
      danger: true,
      confirmLabel: '删除',
      onConfirm: async () => {
        await planApi.deleteTask(task.id)
        onSaved()
        onClose()
      },
    })

  return (
    <Dialog
      title={task ? `${projectName ? projectName + ' · ' : ''}任务 #${task.number}` : '新建任务'}
      description={task ? undefined : '提交信息里写 #编号 会自动关联，写 fixes #编号 会把任务标记为完成'}
      onClose={onClose}
      wide
      footer={
        <>
          {task && (
            <button type="button" className="ui-btn ui-btn-danger mr-auto" onClick={remove}>
              <Trash2 className="h-3.5 w-3.5" /> 删除
            </button>
          )}
          {onOpenProject && (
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
          <button type="button" className="ui-btn" onClick={onClose}>
            取消
          </button>
          <button type="button" className="ui-btn ui-btn-primary" disabled={busy} onClick={save}>
            {busy && <Loader2 className="h-3.5 w-3.5 animate-spin" />}保存
          </button>
        </>
      }
    >
      <Field label="标题">
        <input className="ui-input" autoFocus value={title} onChange={(e) => setTitle(e.target.value)} onKeyDown={(e) => e.key === 'Enter' && save()} />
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
          <select className="ui-select" value={milestone} onChange={(e) => setMilestone(e.target.value)}>
            <option value="">无</option>
            {loadedMilestones.map((m) => (
              <option key={m.id} value={m.id}>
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

export function MilestoneDialog({ projectId, milestone, onClose, onSaved }: { projectId: string; milestone?: Milestone; onClose: () => void; onSaved: () => void }) {
  useScheduleSettings() // the reminder labels show its time
  const { confirm } = useShell()
  const [title, setTitle] = useState(milestone?.title || '')
  const [description, setDescription] = useState(milestone?.description || '')
  const [done, setDone] = useState(milestone?.done || false)
  const [due, setDue] = useState<DueForm>(() => dueFromIso(milestone?.due_at, true, milestone?.remind_minutes ?? NO_REMINDER))
  const [busy, setBusy] = useState(false)
  const [err, setErr] = useState('')

  const save = async () => {
    if (!title.trim()) return setErr('请填写里程碑标题')
    const d = dueToIso({ ...due, time: '' })
    if (typeof d === 'string') return setErr(d)
    const input: MilestoneInput = { title: title.trim(), description, done, due_at: d[0], remind_minutes: d[0] ? due.remind : NO_REMINDER }
    setBusy(true)
    setErr('')
    try {
      if (milestone) await planApi.updateMilestone(milestone.id, input)
      else await planApi.createMilestone(projectId, input)
      onSaved()
      onClose()
    } catch (e: any) {
      setErr(e.message)
    } finally {
      setBusy(false)
    }
  }

  const remove = () =>
    milestone &&
    confirm({
      title: `删除里程碑「${milestone.title}」？`,
      description: '其中的任务会保留，只是不再属于这个里程碑。',
      danger: true,
      confirmLabel: '删除',
      onConfirm: async () => {
        await planApi.deleteMilestone(milestone.id)
        onSaved()
        onClose()
      },
    })

  return (
    <Dialog
      title={milestone ? '编辑里程碑' : '新建里程碑'}
      onClose={onClose}
      footer={
        <>
          {milestone && (
            <button type="button" className="ui-btn ui-btn-danger mr-auto" onClick={remove}>
              <Trash2 className="h-3.5 w-3.5" /> 删除
            </button>
          )}
          <button type="button" className="ui-btn" onClick={onClose}>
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
          <select className="ui-select" value={REMIND_ALLDAY.includes(due.remind) ? due.remind : NO_REMINDER} disabled={!due.date} onChange={(e) => setDue({ ...due, remind: Number(e.target.value) })}>
            {REMIND_ALLDAY.map((m) => (
              <option key={m} value={m}>
                {remindOption(m, true)}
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
