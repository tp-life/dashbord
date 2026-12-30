/** 任务前置条件与人工推进。显示只读的历史快照，表单仅提交目标关系，提交前由项目仓储复核。 */
import { useLayoutEffect, useState } from 'react'
import { planApi, type Prerequisite, type PrerequisitePage, type DependencyEdit, type Task, type TaskWork } from './api'
import { useLiveEvent } from './runtime'
import { useResourceWindow } from './useResourceVisibility'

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
function label(task: Task | Prerequisite) {
  const project = 'project_name' in task && task.project_name ? String(task.project_name) + ' · ' : ''
  return project + '#' + task.number + ' ' + task.title + (task.end_reason ? ' · 已取消，未交付' : task.status === 'done' ? ' · 已完成' : ' · 未完成')
}

/** 每次核对的已选标识数与服务端上限一致。本地候选也按相同大小展示。 */
const pageSize = 50

/** 接收 start（当前页首下标）和 count（总项数），返回有效页首下标，无异常。末页清空时退回上一页。 */
function pageStart(start: number, count: number) {
  return Math.min(start, Math.max(0, Math.ceil(count / pageSize) - 1) * pageSize)
}

/** 接收 rows（本项目已加载的计划）、ids（已选标识）和 change（目标集合回调），返回拆分用的本地选择器。
 * 不为每条拆分结果重新请求项目列表。同名候选过多时允许翻页，范围缩小时保留原选择。 */
export function Prerequisites({ rows, ids, change }: {
  rows: Task[]; ids: string[]; change: (ids: string[]) => void
}) {
  const [query, setQuery] = useState('')
  const [start, setStart] = useState(0)
  const text = query.trim().toLowerCase()
  const chosen = new Set(ids)
  const matches = rows.filter(row => !chosen.has(row.id) && (!text || label(row).toLowerCase().includes(text)))
  const offset = pageStart(start, matches.length)
  return <div className="space-y-1.5 text-[13px]">
    <span>前置任务 · {ids.length || '无'}</span>
    <SelectedPrerequisites rows={rows} ids={ids} offset={0} remove={id => change(ids.filter(item => item !== id))} />
    {(rows.length > 10 || !!query) && <input className="ui-input" type="search" placeholder="搜索编号或任务标题"
      aria-label="搜索前置任务" value={query} onChange={event => { setQuery(event.target.value); setStart(0) }} />}
    <select className="ui-select w-full" aria-label="添加前置任务" value="" disabled={!matches.length}
      onChange={event => { if (event.target.value) change([...ids, event.target.value]) }}>
      <option value="">{matches.length ? '选择已有任务' : '没有可选任务'}</option>
      {matches.slice(offset, offset + pageSize).map(row => <option value={row.id} key={row.id}>{label(row)}</option>)}
    </select>
    {matches.length > pageSize && <div className="flex items-center justify-end gap-2">
      <button type="button" disabled={!offset} onClick={() => setStart(offset - pageSize)}>上一页候选</button>
      <span>{offset + 1}–{Math.min(offset + pageSize, matches.length)} / {matches.length}</span>
      <button type="button" disabled={offset + pageSize >= matches.length} onClick={() => setStart(offset + pageSize)}>下一页候选</button>
    </div>}
  </div>
}

/** 接收 rows（本项目计划或跨项目摘要）、ids（当前页标识）、offset（首行序号）、remove（解除回调）及 loading（核对中）。
 * 返回已选项。不可读的任务不回显标识，缺少标题不能被解释为用户主动解除。 */
function SelectedPrerequisites({ rows, ids, offset, remove, loading }: {
  rows: (Task | Prerequisite)[]; ids: string[]; offset: number; remove: (id: string) => void; loading?: boolean
}) {
  if (!ids.length) return null
  const index = new Map(rows.map(row => [row.id, row]))
  return <>{ids.map((id, i) => {
    const target = index.get(id)
    const unavailable = target && 'unavailable' in target && target.unavailable
    return <div key={id} className="flex items-center justify-between gap-2">
      <span className="min-w-0 break-words">{target ? label(target) : loading ? '正在核对前置任务' : '无法读取前置任务 ' + (offset + i + 1)}
        {unavailable && <span className="text-tone-warn"> · 前置链不可用或成环，不能推进</span>}
      </span>
      <button className="ui-btn ui-btn-sm shrink-0" type="button" onClick={() => remove(id)}>解除</button>
    </div>
  })}</>
}

/** 接收 project（项目标识）、body（查询字符串或空值）、version（本次核对版本）和 delay（防抖毫秒）。
 * 返回当前响应、等待中的未定义值或失败空值。快速输入或切换后台时先撤销上一页，旧响应不能重新展示标题。 */
function usePrerequisitePage(project: string, body: string, version: string, delay: number) {
  const [page, setPage] = useState<PrerequisitePage | null>()
  useLayoutEffect(() => {
    setPage(undefined)
    if (!body || !version) return
    const controller = new AbortController()
    // 搜索词经短暂防抖，核对已选任务不等待用户停止输入。两种读取各自取消，互不覆盖。
    const timer = window.setTimeout(() => {
      void planApi.prerequisites(project, body, controller.signal).then(result => {
        if (!controller.signal.aborted) setPage(result)
      }).catch(() => { if (!controller.signal.aborted) setPage(null) })
    }, delay)
    // 无参数或返回值。卸载、改词或翻页时同时取消尚未触发的定时器和已发出的读取。
    return () => { window.clearTimeout(timer); controller.abort() }
  }, [project, body, version, delay])
  return page
}

/** 接收 project（编辑所属项目）、self（可选原任务标识）、ids（表单内所有前置标识）和 change（完整选择回调）。
 * 返回跨项目选择器。两类分页都只缓存位置。失联、目标回收或重连时保留手动选择，不自动发起保存。 */
function CrossProjectPrerequisites({ project, self, ids, change }: {
  project: string; self?: string; ids: string[]; change: (ids: string[]) => void
}) {
  const [query, setQuery] = useState('')
  const [history, setHistory] = useState([''])
  const [start, setStart] = useState(0)
  const [revision, setRevision] = useState(0)
  const { visibility, isCurrent } = useResourceWindow()
  // 移除最后一页唯一的任务后退回上一页。只请求当前页，避免大量旧关联让请求体超过限制。
  const offset = pageStart(start, ids.length)
  const selected = ids.slice(offset, offset + pageSize)
  const version = visibility ? visibility + '/' + revision : ''
  const chosen = usePrerequisitePage(project, selected.length ? JSON.stringify({ mode: 'selected', self, ids: selected }) : '', version, 0)
  const page = usePrerequisitePage(project, JSON.stringify({
    mode: 'search', self, query: query.trim(), after: history[history.length - 1],
  }), version, 200)
  const included = new Set(ids)
  const matches = page?.items.filter(row => !included.has(row.id)) ?? []

  /** 无参数和返回值。重查只替换当前摘要，不清空已输入的标题、依赖以及越过说明。 */
  function refresh() { setRevision(value => value + 1) }
  // 项目事件可能来自另一项目的回收或恢复，必须重查前置链，不能只比较编辑中任务的版本。
  useLiveEvent(event => {
    if (event.type === 'projects.changed' || event.type === 'reset' || event.type === 'features.changed') refresh()
  })

  /** 接收 id（候选任务标识字符串），无返回值。仅允许当前可选项，保存时仍需在同一写事务验证。 */
  function add(id: string) {
    if (!isCurrent() || !matches.some(row => row.id === id && !row.unavailable)) return
    setStart(Math.floor(ids.length / pageSize) * pageSize)
    change([...ids, id])
  }

  return <div className="space-y-1.5 text-[13px]">
    <div className="flex items-center justify-between gap-2">
      <span>前置任务 · {ids.length || '无'}</span>
      <button className="ui-btn ui-btn-sm" type="button" onClick={refresh}>重新核对</button>
    </div>
    <SelectedPrerequisites rows={chosen?.items ?? []} ids={selected} offset={offset} loading={chosen === undefined}
      remove={id => change(ids.filter(item => item !== id))} />
    {ids.length > pageSize && <div className="flex items-center justify-end gap-2">
      <button type="button" disabled={!offset} onClick={() => setStart(offset - pageSize)}>上一页已选</button>
      <span>{offset + 1}–{offset + selected.length}</span>
      <button type="button" disabled={offset + pageSize >= ids.length} onClick={() => setStart(offset + pageSize)}>下一页已选</button>
    </div>}
    <input className="ui-input w-full" type="search" aria-label="搜索前置任务" maxLength={200}
      placeholder="搜索项目、编号或任务标题" value={query}
      onKeyDown={event => { if (event.key === 'Enter' && !event.nativeEvent.isComposing) event.preventDefault() }}
      onChange={event => { setQuery(event.target.value); setHistory(['']) }} />
    <select className="ui-select w-full" aria-label="添加前置任务" value="" disabled={!matches.length}
      onChange={event => add(event.target.value)}>
      <option value="">{page === undefined ? '读取前置任务中…' : page === null ? '无法读取候选' :
        matches.length ? '选择已有任务' : '本页没有可添加的任务'}</option>
      {matches.map(row => <option key={row.id} value={row.id} disabled={row.unavailable}>
        {label(row)}{row.unavailable && ' · 前置链不可用或成环'}
      </option>)}
    </select>
    {(history.length > 1 || page?.next) && <div className="flex items-center justify-end gap-2">
      <button type="button" disabled={history.length === 1} onClick={() => setHistory(history.slice(0, -1))}>上一页候选</button>
      <span>第 {history.length} 页</span>
      <button type="button" disabled={!page?.next} onClick={() => { if (page?.next) setHistory([...history, page.next]) }}>下一页候选</button>
    </div>}
    {(page === null || chosen === null) && <p role="alert">前置任务核对失败，原关系已保留。请重新核对。</p>}
  </div>
}

/** 接收 project（项目标识）、task（可选原任务）、value（当前输入）、change（表单回调）、hidden（会话隐藏）及 advancing（是否推进）。
 * 返回约束编辑区。折叠或隐藏时销毁跨项目投影，保留表单选择，恢复后重新核对。 */
export function DependencyFields({ project, task, value, change, hidden, advancing }: {
  project: string; task?: Task; value: DependencyEdit; change: (edit: DependencyEdit) => void; hidden: boolean; advancing: boolean
}) {
  const [open, setOpen] = useState(value.task_ids.length > 0)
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
    {open && !hidden && <CrossProjectPrerequisites project={project} self={task?.id} ids={value.task_ids}
      change={ids => change({ ...value, task_ids: ids, override_reason: undefined })} />}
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
