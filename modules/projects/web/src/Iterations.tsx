/** 项目迭代使用独立于里程碑的筛选与确认流程。关闭清单来自完整项目快照，不采用看板当前可见卡片。 */
import { useContext, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { planApi, type ClosePreview, type Iteration, type IterationInput, type IterationResult, type Task } from './api'
import { Dialog, Notice, useLiveEvent, useShell } from './runtime'
import { PlanSubmission } from './TaskDrafts'
import { effectiveTasks } from './progressMetrics'
import { operationId } from './taskRequests'
import { useResourceWindow } from './useResourceVisibility'

const periods = { week: '单周', fortnight: '双周', month: '月度', custom: '自定义' }
const destinations = { next: '下一期', backlog: '待规划', keep: '保留原归属' }
type Props = {
  project: string; rows: Iteration[]; tasks: Task[]; reload: () => void
  filter: string; select: (id: string) => void
}

/** 接收项目、可见迭代、未筛选任务、刷新回调和筛选状态，返回迭代管理区。回收只隐藏迭代，任务改派后恢复不会覆盖新归属。 */
export function Iterations({ project, rows, tasks, reload, filter, select }: Props) {
  const { confirm, notify } = useShell()
  const [editor, setEditor] = useState<{ item?: Iteration }>()
  const [closing, setClosing] = useState<Iteration>()
  const current = rows.find(row => row.id === filter)
  // 搜索和拖动只改变可见范围，迭代统计始终覆盖完整成员。避免每次按键都扫描全部任务。
  const assigned = useMemo(() => {
    const members = current ? effectiveTasks(tasks.filter(task => task.work?.iteration_id === current.id)) : []
    return { done: members.filter(task => task.status === 'done').length, total: members.length }
  }, [current, tasks])

  /** 接收 item（当前迭代及其版本），打开确认窗口，无返回值。回收冲突保留旧视图并提示重新加载。 */
  function recycle(item: Iteration) {
    confirm({
      title: '回收「' + item.title + '」？', description: '任务和里程碑会保留。恢复迭代时，已改派的任务仍归新迭代。', confirmLabel: '回收',
      /** 无参数，返回提交 Promise。登记延迟单独提示，防止重复操作。 */
      onConfirm: async () => {
        try {
          const receipt = await planApi.recycleIteration(item)
          notify(receipt.warning || '迭代已回收', !!receipt.warning)
          select('')
          reload()
        } catch (e) { notify(e instanceof Error ? e.message : '回收迭代失败', true) }
      },
    })
  }

  return <section className="space-y-2 text-[13px]" aria-label="迭代">
    <div className="flex flex-wrap items-center gap-2">
      <strong>迭代</strong>
      <select className="ui-select h-8 w-auto max-w-full" aria-label="筛选迭代" value={filter} onChange={e => select(e.target.value)}>
        <option value="">全部迭代</option><option value="unplanned">待规划</option>
        {rows.map(row => <option key={row.id} value={row.id}>{row.ending ? '已结束 · ' : ''}{row.title} · {row.start}</option>)}
      </select>
      <button className="ui-btn ui-btn-sm" type="button" onClick={() => setEditor({})}>新建迭代</button>
      {current && <>
        <span className="text-muted">{periods[current.cadence]} · {current.start} 至 {current.end} · 已完成 {assigned.done}/{assigned.total}</span>
        {!current.ending && <>
          <button className="ui-btn ui-btn-sm" type="button" onClick={() => setEditor({ item: current })}>编辑</button>
          <button className="ui-btn ui-btn-sm" type="button" onClick={() => setClosing(current)}>结束迭代</button>
        </>}
        <button className="ui-btn ui-btn-sm" type="button" onClick={() => recycle(current)}>回收</button>
      </>}
    </div>
    {current?.ending && <CloseHistory key={current.id} result={current.ending} tasks={tasks} rows={rows} />}
    {editor && <IterationEditor project={project} item={editor.item} close={() => setEditor(undefined)}
      saved={id => { setEditor(undefined); select(id); reload() }} />}
    {closing && <CloseIteration item={closing} close={() => setClosing(undefined)} reload={reload} />}
  </section>
}

/** 接收项目 ID、原迭代和关闭、保存回调，返回周期编辑器。只保存可编辑字段，重试同一操作时复用标识，失败保留输入。 */
function IterationEditor({ project, item, close, saved }: {
  project: string; item?: Iteration; close: () => void; saved: (id: string) => void
}) {
  const { iteration } = useContext(PlanSubmission)
  const [title, setTitle] = useState(item?.title ?? '')
  const [cadence, setCadence] = useState<IterationInput['cadence']>(item?.cadence ?? 'week')
  const [start, setStart] = useState(item?.start ?? '')
  const [end, setEnd] = useState(item?.end ?? '')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const operation = useRef('')
  const writing = useRef(false)
  /** 无参数，返回保存 Promise。固定周期只提交首日，月度统一从一日开始；服务端计算尾日并校验闰年。 */
  async function submit() {
    if (writing.current) return
    writing.current = true
    setBusy(true)
    setError('')
    try {
      operation.current ||= operationId()
      const row = await iteration(project, {
        title: title.trim(), cadence, start: cadence === 'month' ? start.slice(0, 7) + '-01' : start, end: cadence === 'custom' ? end : '',
      }, operation.current, item)
      saved(row.id)
    } catch (e) { setError(e instanceof Error ? e.message : '无法保存迭代') }
    finally { writing.current = false; setBusy(false) }
  }

  return <Dialog title={item ? '编辑迭代' : '新建迭代'} onClose={() => { if (!writing.current) close() }}
    footer={<button type="button" className="ui-btn ui-btn-primary" onClick={() => void submit()}
      disabled={busy || !title.trim() || !start || (cadence === 'custom' && (!end || end < start))}>保存迭代</button>}>
    <fieldset disabled={busy} className="space-y-3 text-[13px]">
      {error && <Notice tone="error">{error}</Notice>}
      <label className="block">名称<input className="ui-input w-full" value={title} maxLength={300} onChange={e => setTitle(e.target.value)} /></label>
      <label className="block">周期<select className="ui-select w-full" value={cadence} onChange={e => setCadence(e.target.value as IterationInput['cadence'])}>
        {Object.entries(periods).map(([key, name]) => <option key={key} value={key}>{name}</option>)}
      </select></label>
      {cadence === 'month' ? <label className="block">自然月<input type="month" className="ui-input w-full" value={start.slice(0, 7)}
        onChange={e => setStart(e.target.value ? e.target.value + '-01' : '')} /></label> :
        <label className="block">开始日期<input type="date" className="ui-input w-full" value={start} onChange={e => setStart(e.target.value)} /></label>}
      {cadence === 'custom' && <label className="block">结束日期（含当日）<input type="date" min={start} className="ui-input w-full"
        value={end} onChange={e => setEnd(e.target.value)} /></label>}
    </fieldset>
  </Dialog>
}

/** 窄屏也只挂载一页表单。页码和未提交的选择仅保存在当前页面，不参与同步或备份。 */
const closePageSize = 30

/** 接收 count（总项数）、start（本页起点）及 jump（切换到指定起点的回调），返回结转翻页控件，无副作用。
 * 按任务序号显示范围，末页不允许再前进。 */
function ClosePages({ count, start, jump }: { count: number; start: number; jump: (start: number) => void }) {
  if (count <= closePageSize) return null
  return <div className="flex flex-wrap items-center justify-between gap-2">
    <button type="button" className="ui-btn ui-btn-sm" disabled={!start} onClick={() => jump(start - closePageSize)}>上一页</button>
    <span>{start + 1}–{Math.min(start + closePageSize, count)} / {count}</span>
    <button type="button" className="ui-btn ui-btn-sm" disabled={start + closePageSize >= count}
      onClick={() => jump(start + closePageSize)}>下一页</button>
  </div>
}

/** 接收 result（已保存的结转决定）、tasks（可见任务）和 rows（可见迭代），返回分页记录。
 * 回收或改派不能删除历史决定。仅在展开后按当前可见范围解析标题，失效引用不显示旧名称。 */
function CloseHistory({ result, tasks, rows }: { result: IterationResult; tasks: Task[]; rows: Iteration[] }) {
  const [expanded, setExpanded] = useState(false)
  const [offset, setOffset] = useState(0)
  // 只保留标识顺序，展开后按当前页取决定，避免为所有历史任务分配键值对。
  const ids = useMemo(() => Object.keys(result.decisions), [result])
  const byID = useMemo(() => expanded ? new Map(tasks.map(task => [task.id, task])) : undefined, [expanded, tasks])
  const start = offset < ids.length ? offset : 0
  return <details className="rounded-md border border-hairline p-2" onToggle={event => setExpanded(event.currentTarget.open)}>
    <summary>结转记录 · {ids.length} 项</summary>
    {expanded && <>
      {result.next_id && <p>下一期 · {rows.find(row => row.id === result.next_id)?.title || '暂不可用'}</p>}
      <ClosePages count={ids.length} start={start} jump={setOffset} />
      {ids.slice(start, start + closePageSize).map(id => {
        const choice = result.decisions[id]
        const task = byID?.get(id)
        return <p className="mt-1 break-words text-muted" key={id}>{task ? '#' + task.number + ' ' + task.title : '任务暂不可用'} · {destinations[choice]}</p>
      })}
    </>}
  </details>
}

/** 接收 item（打开时的迭代）、close（关闭面板回调）与 reload（刷新项目回调），返回两阶段确认面板。
 * 选择只绑定完整预览摘要。失联后不自动重发，已发出但回执不明的提交只能按原样重试。 */
function CloseIteration({ item, close, reload }: { item: Iteration; close: () => void; reload: () => void }) {
  const [preview, setPreview] = useState<ClosePreview>()
  const [decisions, setDecisions] = useState<IterationResult['decisions']>({})
  const [next, setNext] = useState('')
  const [start, setStart] = useState(0)
  const [revision, setRevision] = useState(0)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [changed, setChanged] = useState(false)
  const [retry, setRetry] = useState<{ token: string; result: IterationResult }>()
  const writing = useRef(false)
  const prior = useRef('')
  const list = useRef<HTMLDivElement>(null)
  const { visibility, isCurrent } = useResourceWindow()

  useLiveEvent(event => {
    // 提交可能比成功回执先发布事件。此时不能用第二次预览把成功误报成并发冲突。
    if (writing.current || retry) return
    if (event.type === 'projects.changed' || event.type === 'reset' || event.type === 'features.changed') {
      setRevision(value => value + 1)
    }
  })
  useLayoutEffect(() => {
    if (retry) return
    setPreview(undefined)
    if (!visibility || writing.current) return
    const request = new AbortController()
    setError('')
    void planApi.closeIteration(item, undefined, undefined, request.signal).then(data => {
      if (request.signal.aborted) return
      // 已完成成员、目标周期和可生成的下一期也在摘要内。无关项目变化后摘要相同，保留已做的逐项决定。
      if (prior.current && prior.current !== data.token) {
        setDecisions({})
        setNext('')
        setStart(0)
        setChanged(true)
      }
      prior.current = data.token
      setPreview(data)
    }, e => {
      if (!request.signal.aborted) setError(e instanceof Error ? e.message : '读取清单失败')
    })
    // 无参数和返回值。隐藏或重查时丢弃迟到的旧清单，不能覆盖已核对的新版本。
    return () => request.abort()
  }, [item, visibility, revision, retry])

  // 每页只展示部分成员，必须按整份预览复核逐项决定。没有未完成任务时允许提交显式空清单。
  const choices = Object.values(decisions)
  const needsNext = choices.includes('next')
  const missing = preview?.open.findIndex(task => !Object.hasOwn(decisions, task.id)) ?? -1
  const ready = !!preview?.token && missing < 0 && (!needsNext || !!next)

  /** 接收 offset（目标页起点），无返回值。切换长列表后回到页首，不影响其余页的选择。 */
  function jump(offset: number) {
    setStart(offset)
    if (list.current) list.current.scrollTop = 0
  }

  /** 无参数，返回提交 Promise。写事务拒绝旧预览后只允许重新读取，连接中断时保留原请求等待用户决定。 */
  async function submit() {
    if (writing.current || !isCurrent()) return
    const command = retry ?? (preview && ready ? {
      token: preview.token, result: { decisions, next_id: needsNext ? next : undefined },
    } : undefined)
    if (!command) return
    writing.current = true
    setBusy(true)
    setError('')
    try {
      const reply = await planApi.closeIteration(item, command.token, command.result)
      if (!reply.closed) throw new Error('未收到迭代结束回执')
      close()
      reload()
    } catch (e) {
      const status = (e as { status?: number })?.status
      setPreview(undefined)
      // 网关超时与传输中断一样，无法确认服务端是否已提交。仅明确拒绝时允许核对后改选。
      if (status && status >= 400 && status < 500 && status !== 408) {
        setRetry(undefined)
        setDecisions({})
        setNext('')
        setStart(0)
      } else {
        // 可能已经落库但尚未登记同步。禁止改选去向后重试，也不把网络异常当成执行失败。
        setRetry(command)
      }
      setError(e instanceof Error ? e.message : '未确认迭代结束结果')
    } finally { writing.current = false; setBusy(false) }
  }

  return <Dialog title={'结束迭代 · ' + item.title} description="逐项决定未完成任务的去向。已完成和已取消的任务保留原归属，里程碑仍需单独验收。"
    onClose={() => { if (!writing.current) close() }} footer={<button type="button" className="ui-btn ui-btn-primary"
      disabled={busy || !visibility || (!retry && !ready)} onClick={() => void submit()}>{retry ? '重试原决定' : '确认结束'}</button>}>
    {error && <Notice tone="error">{error}
      {retry ? <p>请核对执行结果。重试将提交完全相同的决定。</p> :
        <button type="button" className="ui-btn ui-btn-sm" onClick={() => setRevision(value => value + 1)}>重新核对清单</button>}
      <button type="button" className="ui-btn ui-btn-sm" onClick={() => { close(); reload() }}>返回并刷新</button>
    </Notice>}
    {!preview && !error && !busy && <p role="status">正在核对任务…</p>}
    {preview && <fieldset disabled={busy} className="min-w-0 space-y-3 text-[13px]">
      {changed && <Notice tone="warn">成员或下一期已有变化，请重新选择全部去向。</Notice>}
      <div className="flex flex-wrap items-center justify-between gap-2">
        <p role="status">已选择 {choices.length} / {preview.open.length} 项</p>
        {missing >= 0 && <button type="button" className="ui-btn ui-btn-sm" onClick={() => {
          jump(Math.floor(missing / closePageSize) * closePageSize)
          // 翻页后等待控件挂载，按本页下标定位，避免把任务标识拼入选择器。
          requestAnimationFrame(() => list.current?.querySelectorAll('select')[missing % closePageSize]?.focus())
        }}>定位首个未选项</button>}
      </div>
      {needsNext && <label className="block">下一期
        <select className="ui-select w-full" aria-label="结转至下一期" value={next} onChange={e => setNext(e.target.value)}>
          <option value="">请选择后续迭代</option>
          {preview.targets.map(row => <option key={row.id} value={row.id}>{row.title} · {row.start} 至 {row.end}</option>)}
          {preview.generated && <option value={preview.generated.id}>新建 · {preview.generated.start} 至 {preview.generated.end}</option>}
        </select>
      </label>}
      <ClosePages count={preview.open.length} start={start} jump={jump} />
      <div ref={list} className="max-h-[45vh] space-y-3 overflow-y-auto">
        {preview.open.slice(start, start + closePageSize).map(task => <label key={task.id} className="flex flex-wrap items-center justify-between gap-2">
          <span className="min-w-0 flex-1 basis-48 break-words">#{task.number} {task.title}</span>
          <select className="ui-select w-auto" aria-label={'任务 #' + task.number + ' 去向'}
            value={Object.hasOwn(decisions, task.id) ? decisions[task.id] : ''} onChange={e => {
              setChanged(false)
              const choice = e.currentTarget.value as IterationResult['decisions'][string]
              setDecisions(previous => ({ ...previous, [task.id]: choice }))
            }}>
            <option value="" disabled>选择去向</option>
            {Object.entries(destinations).map(([key, name]) => <option value={key} key={key}>{name}</option>)}
          </select>
        </label>)}
      </div>
    </fieldset>}
  </Dialog>
}
