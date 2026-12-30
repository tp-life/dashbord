/** 项目任务和里程碑的编辑对话框。 */
import { TaskHandoff } from './TaskHandoff'
import { ProjectAssistant } from './ProjectAssistant'
import { TaskDevelopment } from './TaskDevelopment'
import { activeDevelopment, type DevelopmentFocus } from './taskDevelopmentRefs'
import { DependencyFields, dependencyEdit } from './TaskDependencies'
import { TaskWorkFields, useTaskWork } from './TaskWorkFields'
import { TaskTypeOptions } from './TaskTypeControls'
import { appendTaskTemplate, taskTypeLabel, type TaskType } from './taskTypes'
import { useContext, useEffect, useLayoutEffect, useRef, useState, type ReactNode } from 'react'
import { ArrowUpRight, GitCommitHorizontal, Loader2, Trash2 } from 'lucide-react'
import { useShell } from './runtime'
import { Dialog, Field } from './runtime'
import { Drawer } from '@workbench/ui'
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
  type Iteration,
  type Milestone,
  type MilestoneInput,
  type Task,
  type TaskInput,
  type TaskStatus,
} from './api'

interface DueForm {
  date: string
  time: string // 空串表示全天
  remind: number
}

/** 接收截止时间 ISO 字符串、全天标记和提醒分钟数，返回表单字段。未定日期保留提醒选项，无写入。 */
function dueFromIso(iso: string | null | undefined, allDay: boolean, remind: number): DueForm {
  if (!iso) return { date: '', time: '', remind }
  const d = new Date(iso)
  return { date: toDateInput(d), time: allDay ? '' : toTimeInput(d), remind }
}

/** 接收 f（日期表单），返回截止时间与全天标记。无效日期返回校验提示，不向服务端发请求。 */
function dueToIso(f: DueForm): [string | null, boolean] | string {
  if (!f.date) return [null, true]
  const d = fromInputs(f.date, f.time || undefined)
  if (!d) return '日期或时间无效'
  return [d.toISOString(), !f.time]
}

/** 接收 value（日期表单）与 onChange（替换回调），返回日期与提醒控件，未设日期时禁用提醒。 */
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
  developmentFocus?: DevelopmentFocus
  projectId: string
  task?: Task
  initial?: Partial<TaskInput>
  milestones?: Milestone[]
  projectName?: string
  onOpenProject?: () => void
  onClose: () => void
  onSaved: () => void | Promise<void>
  hidden?: boolean
  revision?: string
  navigation?: ReactNode
  versionChanged?: boolean
  onKeep?: () => void
  switching?: { label: string; cancel: () => void }
}

/**
 * 根据 props（TaskDialogProps）渲染项目和任务独占的编辑器，返回 React 元素。
 * 当其他入口直接替换任务时强制重建表单。输入和保存异常由内部编辑器保留并报告。
 */
export function TaskDialog(props: TaskDialogProps) {
  return <TaskEditor key={JSON.stringify([props.projectId, props.task?.id, props.revision])} {...props} />
}

/**
 * 根据 TaskDialogProps 中的任务快照、里程碑和导航回调生成表单，返回 React 元素或 null。
 * 保留的会话不挂载弹窗和快捷键，仍持有各自的表单、错误和进行中的请求。
 */
function TaskEditor({
  projectId, task, developmentFocus, initial, milestones, projectName, onOpenProject, onClose, onSaved, hidden, switching, revision, navigation, onKeep, versionChanged,
}: TaskDialogProps) {
  const { confirm, notify } = useShell()
  const src = task || initial || {}
  const [title, setTitle] = useState(src.title || '')
  const [description, setDescription] = useState(src.description || '')
  const [taskType, setTaskType] = useState<TaskType>(src.task_type || 'general')
  const [status, setStatus] = useState<TaskStatus | 'cancelled'>(src.end_reason ?? src.status ?? 'todo')
  // 只有实际修改过研发关联才发送完整选择，避免旧草稿或快速操作清空新端数据。
  const [development, setDevelopment] = useState(initial?.development_edit)
  const [dependencies, setDependencies] = useState(() => initial?.dependency_edit ?? dependencyEdit(src.work))
  const work = useTaskWork(projectId, task, src.work, !!hidden, status === 'done' && task?.status !== 'done')
  const [priority, setPriority] = useState(src.priority || 0)
  const [milestone, setMilestone] = useState(src.milestone_id || '')
  const [iterationId, setIterationId] = useState(task?.work?.iteration_id ?? initial?.iteration_id ?? '')
  const [iterations, setIterations] = useState<Iteration[]>([])
  const [iterationError, setIterationError] = useState(false)
  // 草稿操作号与正式记录分开保存。父项在另一页确认后也不能把原选择默默改成「无」。
  const [parent, setParent] = useState('')
  const pending = useContext(PlanSubmission).pending.filter(row => row.project_id === projectId)
  const [loadedMilestones, setLoadedMilestones] = useState<Milestone[]>(milestones || [])
  const [due, setDue] = useState<DueForm>(() => dueFromIso(src.due_at, src.all_day ?? true, src.remind_minutes ?? NO_REMINDER))
  const [busy, setBusy] = useState(false)
  const [err, setErr] = useState('')

  const [optionsError, setOptionsError] = useState(false)
  const [optionsReload, setOptionsReload] = useState(0)
  // 迭代独立于里程碑。编辑器即使从全部任务页打开也只读取当前项目，不把失效引用误当成待规划。
  useEffect(() => {
    if (hidden) return
    const control = new AbortController()
    void planApi.iterations(projectId, control.signal).then(rows => {
      if (control.signal.aborted) return
      setIterations(rows.filter(row => row.project_id === projectId))
      setIterationError(false)
    }, () => {
      if (control.signal.aborted) return
      setIterations([])
      setIterationError(true)
    })
    return () => control.abort()
  }, [projectId, hidden, optionsReload])
  // 全部任务页的摘要不包含已完成的里程碑。只读取当前抽屉所属项目的选项，隐藏或切换后取消在途请求。
  useEffect(() => {
    if (hidden || milestones) return
    const control = new AbortController()
    void planApi.allMilestones({ project_id: projectId, include_done: true }, control.signal).then(
      items => {
        if (control.signal.aborted) return
        setLoadedMilestones(items.filter(item => item.project_id === projectId))
        setOptionsError(false)
      },
      error => {
        if (control.signal.aborted) return
        if (error?.status === 401 || error?.status === 403) setLoadedMilestones([])
        setOptionsError(true)
      },
    )
    return () => control.abort()
  }, [hidden, projectId, milestones, optionsReload])
  const options = milestones ?? loadedMilestones

  const mounted = useRef(false)
  const writing = useRef(false)
  const submitTask = useContext(TaskSubmission)
  const [submissionId] = useState(() => revision ?? operationId())
  const dirty = useRef(false)
  const cancelChoice = useRef<HTMLButtonElement>(null)
  const [closing, setClosing] = useState(false)
  /** 无参数，返回刷新任务。提交已经确认，刷新异常只能单独提示，不能把成功写入误报成可重新提交。 */
  async function finish() {
    try {
      await onSaved()
    } catch {
      notify('已保存，任务列表刷新失败，请刷新后核对', true)
    }
    if (mounted.current) onClose()
  }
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
    // 切换窗口与保存可能发生在同一轮事件中，先同步核对可见周期，避免旧确认写入离线草稿。
    if (status === 'done' && task?.status !== 'done' && !work.isCurrent()) return setErr('请重新核对未完事项')
    if (work.problem) return setErr(work.problem)
    const input: TaskInput = {
      work: work.work,
      development_edit: development,
      dependency_edit: dependencies,
      confirm_unfinished: work.approved ? work.pending : undefined,
      task_type: taskType,
      title: title.trim(),
      description,
      status: status === 'cancelled' ? 'done' : status,
      end_reason: status === 'cancelled' ? 'cancelled' : undefined,
      priority,
      milestone_id: milestone,
      iteration_id: iterationId,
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
      await finish()
    } catch (e: any) {
      setErr(e.message)
      // 事务复核可能发现打开编辑器后新增的子任务。刷新清单，让用户重新确认，保留当前草稿。
      if (status === 'done' && task?.status !== 'done') {
        work.setConfirmed('')
        work.setAttempt(value => value + 1)
      }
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
          await finish()
        } catch (error) {
          setErr(error instanceof Error ? error.message : '移入回收站失败')
        } finally {
          writing.current = false
          setBusy(false)
        }
      },
    })

  // 上一项或下一项按钮在确认区出现时会卸载，焦点落在可逆的取消操作，避免回车直接保存或放弃。
  const deciding = !!switching || closing
  useLayoutEffect(() => {
    if (!hidden && deciding && !busy) cancelChoice.current?.focus({ preventScroll: true })
  }, [hidden, deciding, busy])
  if (hidden) return null
  /** 无参数、无返回值。切换和关闭提示均可退回原表单。抽屉内未提交的编辑必须显式选择去留。 */
  const dismiss = () => {
    if (writing.current) return
    if (switching) switching.cancel()
    else if (closing) setClosing(false)
    else if (onKeep && dirty.current) setClosing(true)
    else onClose()
  }
  // 外部能力提供的弹窗沿用原布局。只有拥有独立会话和草稿恢复入口的任务页启用右侧抽屉。
  const Surface = onKeep ? Drawer : Dialog
  return (
    <Surface
      title={task ? `${projectName ? projectName + ' · ' : ''}任务 #${task.number}` : '新建任务'}
      description={task ? undefined : '在提交说明中用 task:12 关联任务 #12。完成任务需在看板中确认。'}
      onClose={dismiss}
      {...(onKeep ? {} : { wide: true })}
      footer={
        <>
          {task && !deciding && (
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
          {deciding && <button type="button" className="ui-btn ui-btn-danger" disabled={busy} onClick={onClose}>
            {switching ? '放弃并切换' : '放弃并关闭'}
          </button>}
          {onKeep && <button type="button" className="ui-btn" disabled={busy} onClick={() => {
            setClosing(false)
            onKeep()
          }}>{switching ? '保留草稿并切换' : '保留草稿'}</button>}
          <button ref={cancelChoice} type="button" className="ui-btn" disabled={busy} onClick={dismiss}>
            {switching ? '取消切换' : closing ? '继续编辑' : '取消'}
          </button>
          <button type="button" className="ui-btn ui-btn-primary" disabled={busy} onClick={save}>
            {busy && <Loader2 className="h-3.5 w-3.5 animate-spin" />}{switching ? '保存并切换' : '保存'}
          </button>
        </>
      }
    >
      {deciding && <p role="status" className="text-[13px] text-muted">
        {switching ? '即将打开 ' + switching.label + '。' : '当前任务有未保存的修改。'}保留的草稿仅在本页有效，尚未备份。
      </p>}
      {versionChanged && <p role="status" className="text-[13px] text-tone-warn">任务已有更新。当前草稿保留打开时的版本，保存时会核对冲突。</p>}
      {optionsError && <p role="alert" className="text-[13px] text-tone-warn">
        里程碑未能刷新，原归属已保留。
        <button type="button" className="ui-btn ui-btn-sm" onClick={() => setOptionsReload(value => value + 1)}>重试</button>
      </p>}
      {navigation && !deciding && <fieldset className="min-w-0" disabled={busy}>{navigation}</fieldset>}
      {/* 抽屉自行处理关闭、保留和切换，避免内核的双选放弃提示先于四种操作出现。外部弹窗继续沿用内核保护。 */}
      <fieldset disabled={busy} className="min-w-0 space-y-3" onChange={event => {
        if (!onKeep) return
        dirty.current = true
        event.stopPropagation()
      }}>
        <Field label="标题">
          <input className="ui-input" data-autofocus value={title} onChange={(e) => setTitle(e.target.value)} onKeyDown={(e) => e.key === 'Enter' && !e.nativeEvent.isComposing && !e.repeat && save()} />
        </Field>
        <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
          <Field label="任务类型">
            <select className="ui-select" value={taskType} onChange={event => setTaskType(event.target.value as TaskType)}>
              <TaskTypeOptions />
            </select>
          </Field>
          <Field label="状态">
            <select className="ui-select" value={status} onChange={e => { work.setConfirmed(''); setDependencies({ ...dependencies, override_reason: undefined }); setStatus(e.target.value as TaskStatus | 'cancelled') }}>
              {(Object.keys(STATUS_LABEL) as TaskStatus[]).filter(s => s !== 'done' || !task?.end_reason).map((s) => (
                <option key={s} value={s}>
                  {STATUS_LABEL[s]}
                </option>
              ))}
              {(task?.status !== 'done' || task.end_reason) && <option value="cancelled">已取消（不计进度）</option>}
            </select>
          </Field>
          {status === 'cancelled' && <p className="text-[12px] text-muted">取消后不计入进度，也不会满足其他任务的前置条件。可重开后重新安排。</p>}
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
              {milestone && !options.some(item => item.id === milestone) &&
                <option value={'saved:' + milestone}>原里程碑（暂不可用）</option>}
              {options.map((m) => (
                <option key={m.id} value={'saved:' + m.id}>
                  {m.title}
                </option>
              ))}
            </select>
          </Field>
        </div>
        <DueFields value={due} onChange={setDue} />
        {taskType !== 'general' && <button type="button" className="ui-btn ui-btn-sm" onClick={() => {
          // 按钮不会冒泡表单的变更事件。只有实际增加了栏目才标记本会话有未保存内容。
          const next = appendTaskTemplate(taskType, description)
          if (next !== description) {
            dirty.current = true
            setDescription(next)
          }
        }}>补充{taskTypeLabel(taskType)}说明模板</button>}
        <Field label="迭代">
          <select className="ui-select" value={iterationId} onChange={event => setIterationId(event.target.value)}>
            <option value="">待规划</option>
            {iterationId && !iterations.some(row => row.id === iterationId) && <option value={iterationId}>原迭代（暂不可用）</option>}
            {iterations.filter(row => !row.ending || row.id === task?.work?.iteration_id).map(row =>
              <option key={row.id} value={row.id}>{row.title} · {row.start}{row.ending && ' · 已结束'}</option>)}
          </select>
          {iterationError && <button type="button" className="ui-btn ui-btn-sm" onClick={() => setOptionsReload(n => n + 1)}>重新读取迭代</button>}
        </Field>
        <DependencyFields project={projectId} task={task} value={dependencies} hidden={!!hidden}
          advancing={status !== 'cancelled' && task?.status !== 'done' && status !== task?.status && status !== 'todo'}
          change={value => { dirty.current = true; setDependencies(value) }} />
        {task && <ProjectAssistant project={projectId} task={task.id} />}
        {task && <TaskHandoff task={task} selected={development ?? activeDevelopment(src.work)}
          change={next => { dirty.current = true; setDevelopment(next) }} />}
        <TaskDevelopment focus={developmentFocus} task={task} project={projectId} value={development ?? activeDevelopment(src.work)}
          change={next => { dirty.current = true; setDevelopment(next) }} />
        <TaskWorkFields model={work} changed={() => { dirty.current = true }} />
        <Field label="说明（可选）">
          <textarea className="ui-textarea" rows={4} value={description} onChange={(e) => setDescription(e.target.value)} />
        </Field>
      </fieldset>
      {task?.commits && task.commits.length > 0 && (
        <div>
          <div className="ui-eyebrow pb-1.5">本机扫描到的提交</div>
          <div className="space-y-1">
            {task.commits.map((c) => (
              <div key={c.sha} className="flex items-center gap-2 text-[12.5px]">
                <GitCommitHorizontal className="h-3.5 w-3.5 shrink-0 text-muted-soft" />
                <span className="font-mono text-[11.5px] text-muted">{shortSha(c.sha)}</span>
                <span className="min-w-0 flex-1 truncate text-ink">{c.subject}</span>
                {c.closes && <span className="shrink-0 text-[11px] text-tone-ok">含关闭引用</span>}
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
    </Surface>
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
  const [weight, setWeight] = useState(String(milestone?.weight ?? 1))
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
    if (!/^\d+$/.test(weight) || Number(weight) > 1000000) return setErr('权重须为 0 至 1000000 的整数')
    const input: MilestoneInput = { weight: Number(weight), title: title.trim(), description, done, due_at: d[0], remind_minutes: d[0] ? due.remind : NO_REMINDER }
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
      <div className="grid min-w-0 grid-cols-1 gap-3 sm:grid-cols-2">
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
      <Field label="进度权重">
        <input className="ui-input" type="number" min={0} max={1000000} step={1} value={weight} onChange={e => setWeight(e.target.value)} />
        <p className="mt-1 text-[12px] text-muted">默认为 1，设为 0 时不参与加权。验收不改变任务完成比例。</p>
      </Field>
      {milestone && (
        <label className="flex items-center gap-2 text-[13px]">
          <input type="checkbox" checked={done} onChange={(e) => setDone(e.target.checked)} /> 已验收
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
