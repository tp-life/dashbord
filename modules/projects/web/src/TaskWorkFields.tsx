/** 任务明细编辑。父任务通过稳定标识关联，检查项的增删与排序只修改当前表单。 */
import { useEffect, useState } from 'react'
import { planApi, type Task, type TaskCheck, type TaskWork, type Unfinished } from './api'
import { operationId } from './taskRequests'
import { Field, Notice } from './runtime'

/** 接收 work（原始明细），返回可见检查项及稳定顺序，无异常。已移除项由服务端保留，不允许用旧 ID 重新添加。 */
export function visibleChecks(work?: TaskWork) {
  return Object.entries(work?.checklist ?? {}).filter(([, item]) => !item.deleted)
    .sort(([a, x], [b, y]) => (x.position ?? 0) - (y.position ?? 0) || (a < b ? -1 : a > b ? 1 : 0))
}

/** 接收 project（项目 ID）、task（原任务）、initial（初值）、hidden（会话隐藏标志）及 finishing（是否正转为完成）。
 * 返回表单与本次确认清单。其他窗口的编辑可能晚于加载，最终由服务端事务逐项复核。读取失败时保留原引用。 */
export function useTaskWork(project: string, task: Task | undefined, initial: TaskWork | undefined, hidden: boolean, finishing: boolean) {
  // 标签逐行输入，保留编辑中的空行，提交时才排除空值。旧草稿未带标签时取原任务集合。
  const [labelText, setLabelText] = useState((initial?.issue_labels ?? task?.work?.issue_labels ?? []).join('\n'))
  const [work, setWork] = useState<TaskWork>(() => ({ timing: initial?.timing, parent_task_id: initial?.parent_task_id, estimate: initial?.estimate, acceptance: initial?.acceptance, checklist: Object.fromEntries(visibleChecks(initial)) }))
  const [rows, setRows] = useState<Task[]>([])
  const [attempt, setAttempt] = useState(0)
  const [readError, setReadError] = useState(false)
  const [loading, setLoading] = useState(true)
  const [confirmed, setConfirmed] = useState('')
  const [error, setError] = useState('')

  // 查询完整项目，不能使用看板当前筛选结果，避免遗漏其他里程碑或已完成的子任务。
  useEffect(() => {
    if (hidden) return
    const controller = new AbortController()
    setLoading(true)
    void planApi.allTasks({ project_id: project, status: 'all' }, controller.signal).then(tasks => {
      if (controller.signal.aborted) return
      setRows(tasks.filter(row => row.project_id === project))
      setReadError(false)
      setLoading(false)
    }, () => {
      if (controller.signal.aborted) return
      setRows([])
      setReadError(true)
      setLoading(false)
    })
    return () => controller.abort()
  }, [project, hidden, attempt])

  const children = task ? rows.filter(row => row.work?.parent_task_id === task.id) : []
  const parents = rows.filter(row => row.id !== task?.id && !row.work?.parent_task_id && !children.length)
  const checks = visibleChecks(work)
  const pending: Unfinished[] = []
  if (finishing) {
    for (const child of children) {
      if (child.status !== 'done') pending.push({ kind: 'task', id: child.id, text: child.title, version: child.updated_at })
    }
    for (const [id, item] of checks) {
      if (!item.done) pending.push({ kind: 'check', id, text: item.text?.trim() ?? '' })
    }
  }
  const token = JSON.stringify(pending)
  const approved = !!pending.length && confirmed === token
  const problem = finishing && !!task && loading ? '正在核对未完成的子任务，请稍后保存'
    : finishing && !!task && readError ? '请刷新任务关系后再完成当前任务'
    : checks.some(([, item]) => !item.text?.trim()) ? '请填写或移除空白检查项'
    : !Number.isInteger(work.timing?.minutes ?? 0) || (work.timing?.minutes ?? 0) < 0 || (work.timing?.minutes ?? 0) > 1000000 ? '请核对排程分钟数'
    : !Number.isInteger(work.estimate ?? 0) || (work.estimate ?? 0) < 0 || (work.estimate ?? 0) > 1000000 ? '估算请填写 0 到 1000000 的整数'
    : pending.length && !approved ? '请先处理未完事项，或确认例外后保存' : ''
  const source = task?.work?.issue
  const fields = source ? { ...work, issue_labels: [...new Set(labelText.split('\n').map(value => value.trim()).filter(Boolean))] } : work
  return { work: fields, source, labelText, setLabelText, setWork, children, parents, checks, pending, token, approved, setConfirmed, problem, readError, loading, setAttempt, error, setError }
}

/** 接收 model（当前任务编辑状态）及 changed（通知未保存变更的回调），返回父级、估算、验收、检查项及例外确认控件。
 * 操作号生成失败保留已有输入，父任务不可用时仍允许显式解除。 */
export function TaskWorkFields({ model, changed }: { model: ReturnType<typeof useTaskWork>; changed: () => void }) {
  const { work, setWork, children, parents, checks, pending, approved, setConfirmed, token } = model
  /** 接收 next（新的有序检查项列表），写回稳定身份与位置，无返回值。清单变更会撤销未提交的例外授权。 */
  function replace(next: [string, TaskCheck][]) {
    changed()
    setConfirmed('')
    setWork({ ...work, checklist: Object.fromEntries(next.map(([id, item], position) => [id, { ...item, position }])) })
  }
  /** 接收 index（当前序号）与 delta（移动方向），只在列表内部交换位置，无返回值或异常。 */
  function move(index: number, delta: number) {
    const target = index + delta
    if (target < 0 || target >= checks.length) return
    const next = checks.slice()
    const [row] = next.splice(index, 1)
    next.splice(target, 0, row)
    replace(next)
  }
  /** 无参数和返回值。创建时即固定检查项标识，重排和保存失败后仍复用原标识。 */
  function add() {
    try {
      replace([...checks, [operationId(), { text: '' }]])
      model.setError('')
    } catch { model.setError('无法生成检查项标识，请检查浏览器安全环境') }
  }

  return <>
    {model.source && <Field label={'关联议题 #' + model.source.number + ' · 本地标签（每行一个）'}>
      <textarea className="ui-input" rows={2} value={model.labelText}
        onChange={event => { changed(); model.setLabelText(event.target.value) }} />
      <span className="text-xs text-muted">保存只修改任务。前往「协作 → Issues」核对并确认写回。</span>
    </Field>}
    <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
      <Field label="父任务">
        <select className="ui-select" value={work.parent_task_id ?? ''} disabled={model.loading}
          onChange={event => { changed(); setWork({ ...work, parent_task_id: event.target.value }) }}>
          <option value="">无父任务</option>
          {work.parent_task_id && !parents.some(row => row.id === work.parent_task_id) &&
            <option value={work.parent_task_id}>原父任务暂不可用或层级冲突</option>}
          {parents.map(row => <option key={row.id} value={row.id}>#{row.number} · {row.title}</option>)}
        </select>
      </Field>
      <Field label="估算（点）">
        <input className="ui-input" type="number" min={0} step={1} max={1000000} placeholder="未估算"
          value={work.estimate || ''} onChange={event => { changed(); setWork({ ...work, estimate: Number(event.target.value) }) }} />
      </Field>
    </div>
    <div className="grid gap-3 sm:grid-cols-2">
      <Field label="排程估算（分钟）">
        <input className="ui-input" type="number" min={0} max={1000000} step={1} placeholder="与估算点数独立"
          value={work.timing?.minutes || ''} onChange={event => { changed(); setWork({ ...work, timing: { ...work.timing, minutes: Number(event.target.value) } }) }} />
      </Field>
      <Field label="最早开始（本地时间）">
        <input className="ui-input" type="datetime-local" value={localStart(work.timing?.earliest)}
          onChange={event => {
            const value = event.target.value
            if (value && !Number.isFinite(Date.parse(value))) return
            changed()
            setWork({ ...work, timing: { ...work.timing, earliest: value ? new Date(value).toISOString() : undefined } })
          }} />
      </Field>
    </div>
    {(model.readError || !!children.length || !!work.parent_task_id || !!pending.length) && <div className="space-y-1 text-[13px] text-muted">
      {model.readError && <p>任务关系读取失败，原关联已保留。</p>}
      {!!children.length && <p>子任务 · {children.filter(row => row.status === 'done' && !row.end_reason).length}/{children.filter(row => !row.end_reason).length} 已完成 · {children.filter(row => row.end_reason).length} 已取消</p>}
      {children.map(row => <p className="break-words" key={row.id}>#{row.number} · {row.title} · {row.end_reason ? '已取消' : row.status === 'done' ? '已完成' : '未完成'}</p>)}
      <button type="button" className="ui-btn ui-btn-sm" disabled={model.loading}
        onClick={() => { setConfirmed(''); model.setAttempt(value => value + 1) }}>刷新任务关系</button>
    </div>}
    <Field label="验收结果">
      <textarea className="ui-textarea" rows={2} maxLength={20000} value={work.acceptance ?? ''}
        onChange={event => { changed(); setWork({ ...work, acceptance: event.target.value }) }} />
    </Field>
    <div className="space-y-2 text-[13px]">
      <div className="flex items-center justify-between gap-2">
        <span>检查项 · {checks.filter(([, item]) => item.done).length}/{checks.length}</span>
        <button type="button" className="ui-btn ui-btn-sm" onClick={add}>添加检查项</button>
      </div>
      {model.error && <Notice tone="error">{model.error}</Notice>}
      {checks.map(([id, item], index) => {
        /** 接收 patch（单项变更），保留同级其他输入，无返回值或异常。 */
        function patchItem(patch: TaskCheck) {
          const next = checks.slice()
          next[index] = [id, { ...item, ...patch }]
          replace(next)
        }
        return <div key={id} className="flex items-center gap-1">
          <input type="checkbox" checked={!!item.done} aria-label={'完成检查项 ' + (index + 1)}
            onChange={event => patchItem({ done: event.target.checked })} />
          <input className="ui-input min-w-0 flex-1" maxLength={500} aria-label={'检查项 ' + (index + 1)} value={item.text ?? ''}
            onChange={event => patchItem({ text: event.target.value })} />
          <button type="button" className="ui-btn ui-btn-sm" aria-label="上移检查项" disabled={!index} onClick={() => move(index, -1)}>↑</button>
          <button type="button" className="ui-btn ui-btn-sm" aria-label="下移检查项" disabled={index === checks.length - 1} onClick={() => move(index, 1)}>↓</button>
          <button type="button" className="ui-btn ui-btn-sm" onClick={() => replace(checks.filter(([key]) => key !== id))}>移除</button>
        </div>
      })}
    </div>
    {!!pending.length && <div className="space-y-2 rounded-md border border-hairline p-3 text-[13px]">
      <strong>还有 {pending.length} 项未完成</strong>
      {pending.map(item => <p className="break-words" key={item.kind + item.id}>{item.kind === 'task' ? '子任务' : '检查项'} · {item.text}</p>)}
      <label className="flex gap-2"><input type="checkbox" checked={approved} onChange={event => setConfirmed(event.target.checked ? token : '')} />
        确认例外，只完成当前任务，保留上述未完事项</label>
    </div>}
  </>
}

/** 接收 iso（带时区的可选时间字符串），返回本地日期时间控件的分钟值。无效或缺失时留空，无异常。 */
function localStart(iso?: string) {
  if (!iso || !Number.isFinite(Date.parse(iso))) return ''
  const date = new Date(iso)
  return new Date(date.getTime() - date.getTimezoneOffset() * 60000).toISOString().slice(0, 16)
}
