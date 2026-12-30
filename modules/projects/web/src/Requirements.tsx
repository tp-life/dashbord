/** 项目计划中的需求及其任务引用。按当前项目的可见任务解析名称，回收或缺失的任务保留原关联。 */
import { effectiveTasks } from './progressMetrics'
import { useContext, useEffect, useRef, useState } from 'react'
import { Dialog, Notice, useShell } from './runtime'
import { planApi, type Requirement, type RequirementText, type Task } from './api'
import { operationId } from './taskRequests'
import { PlanSubmission } from './TaskDrafts'
import { taskTypeLabel } from './taskTypes'

type Props = {
  project: string
  focus?: { seq: number; ref: string } | null
  rows: Requirement[]
  tasks: Task[]
  reload: () => void
  split: (row: Requirement) => void
}

const fields = [
  ['background', '背景'], ['proposal', '方案或资料引用'], ['criteria', '验收条件'], ['conclusion', '验收结论'],
] as const

/** 接收可选 row（需求快照），返回仍有关联的任务 ID 数组。偶数版本是移除记录，不向用户展示，无异常。 */
function linked(row?: Requirement): string[] {
  return Object.entries(row?.task_links ?? {}).filter(([, version]) => version % 2 === 1).map(([id]) => id)
}

/** 接收 Props（项目、需求、任务与刷新和拆分回调），返回可折叠的需求区。回收失败保留原记录并提示重读。 */
export function Requirements({ project, focus, rows, tasks, reload, split }: Props) {
  const [editor, setEditor] = useState<{ original?: Requirement } | null>(null)
  const { notify, confirm } = useShell()
  const target = useRef<HTMLDetailsElement>(null)
  // 聚焦浏览器原生的摘要，保留用户对其他行的展开状态。下一次同一链接仍可重新定位。
  useEffect(() => {
    if (!focus || !target.current) return
    target.current.open = true
    target.current.querySelector('summary')?.focus({ preventScroll: true })
    target.current.scrollIntoView({ block: 'nearest' })
  }, [focus])
  const byID = new Map(tasks.map(task => [task.id, task]))

  /** 接收 row（原始需求版本），打开确认窗口，无返回值。请求冲突不会覆盖并发编辑。 */
  function recycle(row: Requirement) {
    confirm({
      title: '回收「' + row.title + '」？', description: '关联任务将保留在看板上。可从计划回收站恢复需求。', confirmLabel: '回收',
      /** 无参数，返回回收 Promise。登记延迟单独提示，避免用户重复操作。 */
      onConfirm: async () => {
        try {
          const receipt = await planApi.recycleRequirement(row)
          notify(receipt.warning || '需求已回收', !!receipt.warning)
          reload()
        } catch (error) { notify(error instanceof Error ? error.message : '回收失败，请刷新后重试', true) }
      },
    })
  }

  return <section aria-label="项目需求" className="space-y-2">
    <div className="flex items-center gap-3">
      <h3 className="text-sm font-medium">需求 <span className="text-muted">{rows.length}</span></h3>
      <button type="button" className="ui-btn h-8" onClick={() => setEditor({})}>新建需求</button>
    </div>
    {rows.map(row => {
      const ids = linked(row)
      const active = effectiveTasks(ids.flatMap(id => byID.get(id) ?? []))
      const done = active.filter(task => task.status === 'done').length
      return <details key={row.id} ref={focus?.ref === 'requirement:' + row.id ? target : undefined} className="ui-card px-3 py-2 text-[13px]">
        <summary className="cursor-pointer break-words">{row.title}
          <span className="ml-3 text-muted">{done}/{active.length} 项任务完成 · {row.conclusion.trim() ? '已记录验收结论' : '待验收'}</span>
        </summary>
        <div className="mt-3 space-y-2">
          {fields.map(([key, label]) => row[key] && <div key={key}><span className="text-muted">{label}</span>
            <p className="whitespace-pre-wrap break-words">{row[key]}</p></div>)}
          {ids.map(id => {
            const task = byID.get(id)
            return <p key={id} className="break-words text-muted">{task
              ? '#' + task.number + ' · ' + taskTypeLabel(task.task_type) + ' · ' + task.title + (task.end_reason ? ' · 已取消' : '')
              : '任务暂不可用 · ' + id}</p>
          })}
          <div className="flex flex-wrap gap-2">
            <button type="button" className="ui-btn" onClick={() => setEditor({ original: row })}>编辑与关联任务</button>
            <button type="button" className="ui-btn" onClick={() => split(row)}>拆分任务</button>
            <button type="button" className="ui-btn" onClick={() => recycle(row)}>回收需求</button>
          </div>
        </div>
      </details>
    })}
    {editor && <RequirementEditor project={project} original={editor.original} tasks={tasks} reload={reload} close={() => setEditor(null)} />}
  </section>
}

/** 接收所属项目、可选原记录、任务与关闭和重读回调，返回编辑对话框。错误保留输入和操作号，重试仍使用原版本。 */
function RequirementEditor({ project, original, tasks, reload, close }: Pick<Props, 'project' | 'tasks' | 'reload'> & {
  original?: Requirement; close: () => void
}) {
  const { requirement } = useContext(PlanSubmission)
  const [values, setValues] = useState<RequirementText>({
    title: original?.title ?? '', background: original?.background ?? '', proposal: original?.proposal ?? '',
    criteria: original?.criteria ?? '', conclusion: original?.conclusion ?? '',
  })
  // 打开表单时固定原集合。刷新可更新任务名称，但不能把未看到的关联或新版本当作用户已确认的内容。
  const [ids, setIds] = useState(() => linked(original))
  const [query, setQuery] = useState('')
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const operation = useRef('')
  const writing = useRef(false)
  const known = new Set(tasks.map(t => t.id))
  const choices = tasks.map(t => ({ id: t.id, label: '#' + t.number + ' · ' + t.title }))
    .concat(ids.filter(id => !known.has(id)).map(id => ({ id, label: '任务暂不可用 · ' + id })))

  /** 无参数，返回保存 Promise。同步互斥避免快速双击，只有收到回执后关闭编辑器。 */
  async function save() {
    if (writing.current || !values.title.trim()) return
    writing.current = true
    setBusy(true)
    setError('')
    try {
      operation.current ||= operationId()
      await requirement(project, { ...values, title: values.title.trim(), task_ids: ids }, operation.current, original)
      reload()
      close()
    } catch (e) { setError(e instanceof Error ? e.message : '需求保存失败，请核对后重试') }
    finally { writing.current = false; setBusy(false) }
  }

  return <Dialog title={original ? '编辑需求' : '新建需求'} onClose={() => { if (!writing.current) close() }}
    footer={<button type="button" className="ui-btn ui-btn-primary" disabled={busy || !values.title.trim()} onClick={() => void save()}>保存需求</button>}>
    {error && <Notice tone="error">{error}</Notice>}
    <fieldset disabled={busy} className="max-h-[65vh] min-w-0 space-y-3 overflow-y-auto text-[13px]">
      <label className="block">标题<input className="ui-input w-full" maxLength={300} required value={values.title}
        onChange={event => setValues({ ...values, title: event.target.value })} /></label>
      {fields.map(([key, label]) => <label className="block" key={key}>{label}
        <textarea className="ui-textarea w-full" rows={2} maxLength={20000} value={values[key]}
          onChange={event => setValues({ ...values, [key]: event.target.value })} /></label>)}
      <label className="block">关联已有任务（已选 {ids.length} 项）
        <input className="ui-input w-full" placeholder="搜索任务编号或标题" value={query} onChange={event => setQuery(event.target.value)} />
      </label>
      {choices.filter(t => t.label.toLowerCase().includes(query.trim().toLowerCase())).map(t =>
        <label key={t.id} className="flex items-center gap-2 break-words">
          <input type="checkbox" checked={ids.includes(t.id)} onChange={event => setIds(event.target.checked
            ? [...ids, t.id] : ids.filter(id => id !== t.id))} />{t.label}
        </label>)}
    </fieldset>
  </Dialog>
}
