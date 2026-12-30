/** 项目迭代使用独立于里程碑的筛选与确认流程。关闭清单来自完整项目快照，不采用看板当前可见卡片。 */
import { useContext, useEffect, useRef, useState } from 'react'
import { planApi, type ClosePreview, type Iteration, type IterationInput, type IterationResult, type Task } from './api'
import { Dialog, Notice, useShell } from './runtime'
import { PlanSubmission } from './TaskDrafts'
import { effectiveTasks } from './progressMetrics'
import { operationId } from './taskRequests'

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
  const assigned = current ? effectiveTasks(tasks.filter(task => task.work?.iteration_id === current.id)) : []
  const byID = new Map(tasks.map(task => [task.id, task]))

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
        <span className="text-muted">{periods[current.cadence]} · {current.start} 至 {current.end} · 已完成 {assigned.filter(t => t.status === 'done').length}/{assigned.length}</span>
        {!current.ending && <>
          <button className="ui-btn ui-btn-sm" type="button" onClick={() => setEditor({ item: current })}>编辑</button>
          <button className="ui-btn ui-btn-sm" type="button" onClick={() => setClosing(current)}>结束迭代</button>
        </>}
        <button className="ui-btn ui-btn-sm" type="button" onClick={() => recycle(current)}>回收</button>
      </>}
    </div>
    {current?.ending && <details className="rounded-md border border-hairline p-2">
      <summary>结转记录 · {Object.keys(current.ending.decisions).length} 项</summary>
      {current.ending.next_id && <p>下一期 · {rows.find(row => row.id === current.ending?.next_id)?.title || '暂不可用'}</p>}
      {Object.entries(current.ending.decisions).map(([id, choice]) => {
        const task = byID.get(id)
        return <p className="mt-1 break-words text-muted" key={id}>{task ? '#' + task.number + ' ' + task.title : '任务暂不可用'} · {destinations[choice]}</p>
      })}
    </details>}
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

/** 接收 item（打开时的原版本）、close（关闭面板）与 reload（刷新项目），返回两阶段确认面板。
 * 预览可取消，确认只在全部明确选择后提交。冲突时重新读取整份清单，不能沿用上次的选择或令牌。 */
function CloseIteration({ item, close, reload }: { item: Iteration; close: () => void; reload: () => void }) {
  const [preview, setPreview] = useState<ClosePreview>()
  const [decisions, setDecisions] = useState<IterationResult['decisions']>({})
  const [next, setNext] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const writing = useRef(false)
  useEffect(() => {
    const request = new AbortController()
    void planApi.closeIteration(item, undefined, undefined, request.signal).then(data => {
      if (!request.signal.aborted) setPreview(data)
    }, e => { if (!request.signal.aborted) setError(e instanceof Error ? e.message : '读取清单失败') })
    return () => request.abort()
  }, [item])

  const needsNext = Object.values(decisions).includes('next')
  const ready = preview?.token && preview.open.every(task => decisions[task.id]) && (!needsNext || !!next)
  /** 无参数，返回确认 Promise。网络中断时复用原决议，只有服务端明确回执才关闭，过期预览必须重新打开。 */
  async function submit() {
    if (!preview || !ready || writing.current) return
    writing.current = true
    setBusy(true)
    setError('')
    try {
      const reply = await planApi.closeIteration(item, preview.token, { decisions, next_id: needsNext ? next : undefined })
      if (!reply.closed) throw new Error('未收到迭代结束回执')
      close()
      reload()
    } catch (e) {
      if ((e as { status?: number }).status === 409) setPreview(undefined)
      setError(e instanceof Error ? e.message : '未确认迭代结束结果')
    } finally { writing.current = false; setBusy(false) }
  }

  return <Dialog title={'结束迭代 · ' + item.title} description="逐项决定未完成任务的去向。已完成和已取消的任务保留原归属，里程碑仍需单独验收。"
    onClose={() => { if (!writing.current) close() }} footer={<button type="button" className="ui-btn ui-btn-primary" disabled={busy || !ready}
      onClick={() => void submit()}>确认结束</button>}>
    {error && <Notice tone="error">{error} <button type="button" className="ui-btn ui-btn-sm" onClick={() => { close(); reload() }}>返回并刷新</button></Notice>}
    {!preview && !error && <p role="status">正在核对任务…</p>}
    {preview && <fieldset disabled={busy} className="max-h-[60vh] space-y-3 overflow-y-auto text-[13px]">
      <p>未完成任务 · {preview.open.length} 项</p>
      {preview.open.map(task => <label key={task.id} className="flex flex-wrap items-center justify-between gap-2">
        <span className="min-w-0 flex-1 basis-48 break-words">#{task.number} {task.title}</span>
        <select className="ui-select w-auto" value={decisions[task.id] ?? ''} onChange={e => setDecisions({
          ...decisions, [task.id]: e.target.value as IterationResult['decisions'][string],
        })}>
          <option value="" disabled>选择去向</option>
          {Object.entries(destinations).map(([key, name]) => <option value={key} key={key}>{name}</option>)}
        </select>
      </label>)}
      {needsNext && <label className="block">下一期
        <select className="ui-select w-full" value={next} onChange={e => setNext(e.target.value)}>
          <option value="">请选择后续迭代</option>
          {preview.targets.map(row => <option key={row.id} value={row.id}>{row.title} · {row.start} 至 {row.end}</option>)}
          {preview.generated && <option value={preview.generated.id}>新建 · {preview.generated.start} 至 {preview.generated.end}</option>}
        </select>
      </label>}
    </fieldset>}
  </Dialog>
}
