/** 看板只允许核对已随任务保存的提交。预览与确认分两次发起，不在打开任务、轮询、刷新或离线草稿重放时推进状态。 */
import { useLayoutEffect, useRef, useState } from 'react'
import type { Task } from './api'
import { type DeliveryPreview, verifyDeliveryPreview, verifyDeliveryReceipt } from './deliveryReceipt'
import { api, Dialog, Notice, useLiveEvent, useShell } from './runtime'
import { activeDevelopment } from './taskDevelopmentRefs'
import { useResourceSuspension } from './useResourceVisibility'

/** 接收 task（任务快照）和 reload（成功后刷新看板），返回核验入口或空值。手填页面和已处理提交均无推进资格。 */
export function TaskDelivery({ task, reload }: { task: Task; reload: () => Promise<void> }) {
  const [opened, setOpened] = useState('')
  const revision = [task.project_id, task.id, task.number, task.updated_at].join('/')
  const commits = activeDevelopment(task.work).filter(key => /^commit:(?:[0-9a-f]{40}|[0-9a-f]{64})$/.test(key))
    .map(key => key.slice(7)).filter(sha => !task.work?.deliveries?.[sha])
  if (task.status === 'done' || !commits.length) return null
  return <>
    <button type="button" className="relative mt-1 min-h-9 rounded px-2 text-xs text-primary hover:bg-surface sm:min-h-6"
      aria-label={'核实交付 · ' + task.title} onClick={() => setOpened(revision)}>核实交付</button>
    {opened === revision && <DeliveryDialog key={revision} task={task} commits={commits} reload={reload} close={() => setOpened('')} />}
  </>
}

/** 输入 task（任务）、commits（完整提交列表）、reload（刷新回调）与 close（关闭回调），返回本机预览弹窗。
 * 改选后清除旧结论，关闭时取消读取。执行中的确认不会因关闭视图而再次提交，失败后须重新核实。 */
function DeliveryDialog({ task, commits, reload, close }: {
  task: Task; commits: string[]; reload: () => Promise<void>; close: () => void
}) {
  const { notify } = useShell()
  const [sha, setSha] = useState(commits[0])
  const [preview, setPreview] = useState<DeliveryPreview>()
  const [accepted, setAccepted] = useState(false)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [uncertain, setUncertain] = useState(false)
  const reading = useRef<AbortController | null>(null)
  const writing = useRef<AbortController | null>(null)
  const available = useRef<DeliveryPreview | null>(null)
  // 无参数与返回值。卸载后不再消费旧回执，尤其不能关闭同一任务随后重新打开的弹窗。
  useLayoutEffect(() => () => {
    reading.current?.abort()
    writing.current?.abort()
    available.current = null
  }, [])
  const url = '/api/projects-hub/' + encodeURIComponent(task.project_id) + '/tasks/' + encodeURIComponent(task.id) + '/delivery'

  /** 无参数、返回值或异常。先同步撤销可确认的预览，再清除画面，防止通知与点击落在同一次渲染前。
   * 中断等待不能撤销已经发出的写入。重复通知也不能把待核对的结果改成可直接重试的读取。 */
  function invalidate() {
    if (!reading.current && !available.current && !writing.current) return
    reading.current?.abort()
    reading.current = null
    available.current = null
    setPreview(undefined)
    setAccepted(false)
    setBusy(false)
    if (writing.current) {
      writing.current.abort()
      writing.current = null
      setUncertain(true)
      setError('尚未确认交付结果，请刷新任务并核对当前状态。')
    } else {
      setError('项目或页面状态已变化，请重新核对目标分支。')
    }
  }
  useResourceSuspension(invalidate)
  useLiveEvent(event => {
    // 其他任务改号也会影响当前编号。自己的确认同样发布项目通知，可能先于回执到达，不能据此判断写入成败。
    if (event.type === 'features.changed' || event.type === 'reset' ||
      (event.type === 'projects.changed' && !writing.current)) invalidate()
  })

  /** 无参数，返回预览完成通知。项目或任务变更、目标分支不可达等错误留在弹窗中，不改变任务。 */
  async function inspect() {
    if (writing.current || document.hidden || uncertain) return
    available.current = null
    reading.current?.abort()
    const ctl = new AbortController()
    reading.current = ctl
    setBusy(true)
    setError('')
    setPreview(undefined)
    setAccepted(false)
    try {
      const result = await api<DeliveryPreview>(url, { method: 'POST', signal: ctl.signal, timeoutMs: 17000,
        body: JSON.stringify({ version: task.updated_at, sha }) })
      if (ctl.signal.aborted) return
      verifyDeliveryPreview(task, sha, result)
      available.current = result
      setPreview(result)
    } catch (reason) {
      if (!ctl.signal.aborted) setError(reason instanceof Error ? reason.message : '无法核实该提交')
    } finally {
      if (reading.current === ctl) {
        reading.current = null
        setBusy(false)
      }
    }
  }

  /** 无参数，返回确认完成通知。只接受本任务、本提交的已保存回执，网络中断时提示重读，禁止盲目重试。 */
  async function confirm() {
    if (!preview || available.current !== preview || document.hidden || writing.current ||
      (preview.choice.intent === 'closes' && !accepted)) return
    // 先消耗资格。断线、重复点击或并发刷新都不能重新提交这份验收。
    available.current = null
    const ctl = new AbortController()
    writing.current = ctl
    setBusy(true)
    setError('')
    try {
      const saved = await api<Task>(url, { method: 'POST', signal: ctl.signal, timeoutMs: 20000,
        body: JSON.stringify({ version: task.updated_at, sha, confirm: preview, accepted }) })
      if (ctl.signal.aborted) return
      verifyDeliveryReceipt(preview, saved)
      notify('已移至「' + preview.column.name + '」')
      close()
      void reload()
    } catch (reason) {
      if (ctl.signal.aborted) return
      setPreview(undefined)
      setAccepted(false)
      setUncertain(true)
      setError((reason instanceof Error ? reason.message : '确认结果未知') + '。请刷新任务后重新核对。')
    } finally {
      if (writing.current === ctl) {
        writing.current = null
        setBusy(false)
      }
    }
  }

  return <Dialog title={'核实交付 · #' + task.number} description={task.title} onClose={() => { if (!writing.current) close() }}
    footer={<>
      <button type="button" disabled={!!writing.current} className="ui-btn" onClick={close}>取消</button>
      {uncertain ? <button type="button" className="ui-btn ui-btn-primary" onClick={() => { close(); void reload() }}>关闭并刷新</button> :
        preview ? <button type="button" className="ui-btn ui-btn-primary" disabled={busy || (preview.choice.intent === 'closes' && !accepted)}
        onClick={() => void confirm()}>确认移至「{preview.column.name}」</button> :
        <button type="button" className="ui-btn ui-btn-primary" disabled={busy} onClick={() => void inspect()}>核对目标分支</button>}
    </>}>
    <div className="min-w-0 space-y-3 text-sm" aria-busy={busy}>
      <label className="block">已关联提交
        <select className="ui-select w-full font-mono text-xs" value={sha} disabled={busy || uncertain}
          onChange={event => { available.current = null; setSha(event.target.value); setAccepted(false); setPreview(undefined); setError('') }}>
          {commits.map(id => <option key={id} value={id}>{id}</option>)}
        </select>
      </label>
      <p className="text-xs text-muted">只核对本机项目默认分支，不会拉取远端。普通引用保留关联，只有明确的 fixes 或 closes 才会提出变更。</p>
      {busy && <p role="status">{writing.current ? '正在重新核对并保存…' : '正在核对本机提交…'}</p>}
      {error && <Notice tone="error">{error}</Notice>}
      {preview && <>
        <p className="break-all">已核实 <code>{preview.choice.intent} task:{task.number}</code> 进入本机分支 <b>{preview.choice.branch}</b>，分支头为 <code>{preview.head}</code>。</p>
        {preview.choice.intent === 'closes' ? <>
          <p className="max-h-48 overflow-auto whitespace-pre-wrap break-words rounded border border-hairline p-2">{task.work?.acceptance}</p>
          <label className="flex items-center gap-2"><input type="checkbox" checked={accepted} disabled={busy}
            onChange={event => setAccepted(event.target.checked)} />我已核对以上结果，确认验收通过并关闭任务</label>
        </> : <p>移至待验证列后仍需单独验收。</p>}
      </>}
    </div>
  </Dialog>
}
