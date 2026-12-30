/** 任务前置条件与人工推进。显示只读的历史快照，表单仅提交目标关系，提交前由项目仓储复核。 */
import { useEffect, useState } from 'react'
import { planApi, type AggregatedTask, type DependencyEdit, type Task, type TaskWork } from './api'

/** 接收 work（任务工作明细），返回仍然生效的前置与两个独立标志，无异常。历史理由不得带入下一次操作。 */
export function dependencyEdit(work?: TaskWork): DependencyEdit {
  const task_ids = Object.entries(work?.dependencies ?? {}).filter(([, version]) => version % 2 === 1).map(([id]) => id)
  return { task_ids, blocked: !!work?.blocked, waiting: !!work?.waiting }
}

/** 接收 task（带本机判定的任务），返回可读状态或空值。不可见端点不展示标识或标题，无异常。 */
export function GateLabel({ task }: { task: Task }) {
  const gate = task.gate
  if (!gate) return null
  return <span className="text-[12px] text-tone-warn">{[
    gate.unknown && '依赖无法判定', gate.blocked && '阻塞', gate.waiting && '等待',
    gate.pending?.length && '前置未完成 ' + gate.pending.length + ' 项',
  ].filter(Boolean).join(' · ')}</span>
}

/** 接收 task（本项目或跨项目候选），返回带项目名、编号与状态的可读标签，无异常。 */
function label(task: Task) {
  const project = 'project_name' in task && task.project_name ? String(task.project_name) + ' · ' : ''
  return project + '#' + task.number + ' ' + task.title + (task.end_reason ? ' · 已取消，未交付' : task.status === 'done' ? ' · 已完成' : ' · 未完成')
}

/** 接收 rows（已授权候选）、ids（已选标识）、change（目标集合回调）与 loading（是否读取中），返回选择器。
 * 已选项独立于搜索结果，加载失败或范围缩小时仍保留关系；只能手工移除，不能借自由输入构造新边。 */
export function Prerequisites({ rows, ids, change, loading }: {
  rows: Task[]; ids: string[]; change: (ids: string[]) => void; loading?: boolean
}) {
  const [query, setQuery] = useState('')
  const text = query.trim().toLowerCase()
  const chosen = new Set(ids)
  const matches = rows.filter(row => !chosen.has(row.id) && (!text || label(row).toLowerCase().includes(text)))
  const index = new Map(rows.map(row => [row.id, row]))
  return <div className="space-y-1.5 text-[13px]">
    <span>前置任务 · {ids.length || '无'}</span>
    {ids.map((id, i) => {
      const target = index.get(id)
      return <div key={id} className="flex items-center justify-between gap-2">
        <span className="min-w-0 break-words">{target ? label(target) : loading ? '正在核对前置任务' : '无法读取前置任务 ' + (i + 1)}</span>
        <button className="ui-btn ui-btn-sm shrink-0" type="button" onClick={() => change(ids.filter(item => item !== id))}>解除</button>
      </div>
    })}
    {(rows.length > 10 || !!query) && <input className="ui-input" type="search" placeholder="搜索项目、编号或任务标题"
      aria-label="搜索前置任务" value={query} onChange={event => setQuery(event.target.value)} />}
    <select className="ui-select w-full" aria-label="添加前置任务" value="" disabled={!!loading || !matches.length}
      onChange={event => { if (event.target.value) change([...ids, event.target.value]); setQuery('') }}>
      <option value="">{loading ? '读取前置任务中…' : matches.length ? '选择已有任务' : '没有可选任务'}</option>
      {matches.slice(0, 100).map(row => <option value={row.id} key={row.id}>{label(row)}</option>)}
    </select>
    {matches.length > 100 && <p className="text-muted">仅显示前 100 项，请输入关键词缩小范围。</p>}
  </div>
}

/** 接收 task（可选原任务）、value（当前输入）、change（表单回调）、hidden（会话隐藏）及 advancing（本次是否推进）。
 * 返回约束编辑区。仅在展开或已有前置时加载跨项目列表，切换会话时取消旧读取，失败不清空表单。 */
export function DependencyFields({ task, value, change, hidden, advancing }: {
  task?: Task; value: DependencyEdit; change: (edit: DependencyEdit) => void; hidden: boolean; advancing: boolean
}) {
  const [open, setOpen] = useState(value.task_ids.length > 0)
  const [rows, setRows] = useState<AggregatedTask[]>([])
  const [state, setState] = useState<'loading' | 'failed' | 'ready'>('loading')
  const [attempt, setAttempt] = useState(0)
  useEffect(() => {
    if (!open || hidden) return
    const request = new AbortController()
    setState('loading')
    void planApi.allTasks({ status: 'all', include_archived: true }, request.signal).then(data => {
      if (request.signal.aborted) return
      setRows(data.filter(row => row.id !== task?.id))
      setState('ready')
    }, () => {
      if (request.signal.aborted) return
      setRows([])
      setState('failed')
    })
    return () => request.abort()
  }, [task?.id, open, hidden, attempt])

  const history = Object.entries(task?.work?.dependency_overrides ?? {}).sort(([, a], [, b]) => b.at.localeCompare(a.at))
  return <div className="space-y-2 rounded-md border border-hairline p-3 text-[13px]">
    <div className="flex flex-wrap items-center gap-3">
      <label><input type="checkbox" checked={value.blocked} onChange={e => change({ ...value, blocked: e.target.checked })} /> 阻塞</label>
      <label><input type="checkbox" checked={value.waiting} onChange={e => change({ ...value, waiting: e.target.checked })} /> 等待</label>
      <button type="button" className="ui-btn ui-btn-sm" aria-expanded={open} onClick={() => setOpen(!open)}>
        {open ? '收起前置任务' : '选择前置任务 · ' + value.task_ids.length}
      </button>
    </div>
    {task?.gate && <p>已保存状态 · <GateLabel task={task} /></p>}
    {open && <>
      <Prerequisites rows={rows} ids={value.task_ids} loading={state === 'loading'}
        change={ids => change({ ...value, task_ids: ids, override_reason: undefined })} />
      {state === 'failed' && <p role="alert">无法读取前置任务，原关系已保留。
        <button className="ui-btn ui-btn-sm" type="button" onClick={() => setAttempt(n => n + 1)}>重试</button></p>}
    </>}
    {advancing && (value.blocked || value.waiting || !!value.task_ids.length) && <label className="block">
      本次越过原因（受阻时必填，依赖无法判定时不能越过）
      <textarea className="ui-textarea mt-1" maxLength={500} rows={2} value={value.override_reason ?? ''}
        onChange={event => change({ ...value, override_reason: event.target.value })} />
    </label>}
    {!!history.length && <details>
      <summary>人工越过记录 · {history.length}</summary>
      {history.map(([id, item]) => <p key={id} className="mt-1 break-words text-muted">
        {new Date(item.at).toLocaleString()} · {item.from || '新建'} → {item.to}
        {item.blocked && ' · 阻塞'}{item.waiting && ' · 等待'}{item.pending?.length ? ' · 未完成前置 ' + item.pending.length + ' 项' : ''} · {item.reason}
      </p>)}
    </details>}
  </div>
}
