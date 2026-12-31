/** 默认只读查询本机交付回执，用户还可以明确选择远端实例核对。即使实例已删除、弹窗已关闭或后台重启，也可用原确认号核实状态。 */
import { useEffect, useRef, useState, type FormEvent } from 'react'
import { Search } from 'lucide-react'
import { api, formatTime, Dialog, useLiveEvent, isLocalHost, type Deployment, type DeployTask } from '../runtime'
import { sameTarget } from '../operationEvidence'
import { batchReceiptView, receiptView, type BatchView, type ReceiptView } from '../receiptSteps'

/** 接收 deployments（当前列表的实例数组），返回部署实例页的查询入口，无错误。仅在显式查询时读取，不把输入或查询记录写到浏览器。 */
export function DeliveryReceiptLookup({ deployments }: { deployments: Deployment[] }) {
  const [open, setOpen] = useState(false)
  return (
    <>
      <button type="button" className="ui-btn ui-btn-lg" onClick={() => setOpen(true)}>
        <Search className="h-4 w-4" /> 核对发布回执
      </button>
      {open && <LookupDialog deployments={deployments} close={() => setOpen(false)} />}
    </>
  )
}

/** 接收 deployments（实例数组）和 close（无参数的关闭回调），返回查询弹窗。网络或回执缺失均在本地提示，不提供重新执行入口。 */
function LookupDialog({ deployments, close }: { deployments: Deployment[]; close: () => void }) {
  const [target, setTarget] = useState<Deployment>()
  const remote = deployments.filter(item => !isLocalHost(item.host_id) && !item.host_missing && !!item.route_key)
  const [value, setValue] = useState('')
  const [busy, setBusy] = useState(false)
  const [message, setMessage] = useState('')
  const [receipt, setReceipt] = useState<ReceiptView>()
  const [batches, setBatches] = useState<BatchView>()
  const pending = useRef<AbortController | null>(null)
  const stale = !!target && !remote.some(item => sameTarget(target, item))

  /** 无参数，无返回值。先撤销在途查询再清空结果，即使网络层已收到响应，也不能用旧结果覆盖新选项。 */
  function clearResult() {
    pending.current?.abort()
    pending.current = null
    setBusy(false)
    setReceipt(undefined)
    setBatches(undefined)
    setMessage('')
  }
  // 弹窗卸载即放弃响应，不安排轮询。列表或授权改变后强制重新选定，防止相同实例号指向另一台机器。
  useEffect(() => () => pending.current?.abort(), [])
  useEffect(() => {
    if (!stale) return
    clearResult()
    setTarget(undefined)
    setMessage('所选目标发生变化，请重新选择查询位置。')
  }, [stale])
  useLiveEvent(event => {
    if (['deploy.configuration.changed', 'deploy.environments.changed', 'hosts.changed', 'projects.changed', 'features.changed', 'reset'].includes(event.type)) {
      clearResult()
      setTarget(undefined)
      setMessage('实例或授权可能已变化，请重新选择查询位置。')
    }
  })

  /** 接收 event（FormEvent，表单提交），返回 Promise<void>。每次仅按原号查询一次，未查到不能作为未执行的依据。 */
  async function lookup(event: FormEvent) {
    event.preventDefault()
    if (pending.current || stale) return
    const id = value.trim().toLowerCase()
    if (!/^[0-9a-f]{8}-(?:[0-9a-f]{4}-){3}[0-9a-f]{12}$/.test(id)) {
      setMessage('请输入完整的发布任务号')
      return
    }
    const request = new AbortController()
    pending.current = request
    setReceipt(undefined)
    setBatches(undefined)
    setBusy(true)
    setMessage('')
    try {
      // 保留选中时的实例版本。同步若改变目标，服务端拒绝旧选项，禁止悄悄改查另一台主机。
      if (target) {
        const raw = await api<unknown>(
          '/api/deployments/' + encodeURIComponent(target.id) + '/target-receipt', {
            method: 'POST', cache: 'no-store', signal: request.signal, timeoutMs: 18000,
            body: JSON.stringify({ request_id: id, project_id: target.project_id, host_id: target.host_id, host_address: target.host_address ?? '', route_key: target.route_key, updated_at: target.updated_at }),
          })
        if (request.signal.aborted) return
        const view = receiptView(raw, id, target.id, target)
        setReceipt(view)
        setMessage('目标机 · ' + view.status + '。仅说明该实例当次操作，请另行核对当前运行状态。')
        return
      }
      const task = await api<DeployTask>('/api/deploy-tasks/' + id + '?receipt=1', { cache: 'no-store', signal: request.signal, timeoutMs: 10000 })
      if (request.signal.aborted) return
      if (task.id !== id || !task.receipt_only) throw new Error('未收到对应回执')
      const progress = batchReceiptView(task.kind, task.status, task.batch_progress)
      const action = task.action === 'rollback' ? '回滚' : task.action === 'config_sync' ? '配置同步' : '发布'
      const scope = task.kind === 'batch' ? '批量' : '单项'
      setMessage(scope + action + ' · ' + formatTime(task.started_at) + ' · ' + task.summary)
      setBatches(progress)
    } catch {
      if (request.signal.aborted) return
      setMessage(target ? '目标机回执待核实。请检查原执行设备和发布历史，勿重复提交。' : '未能在当前设备核实这次发布。请检查原执行设备和发布历史，勿重复提交。')
    } finally {
      if (pending.current === request) {
        pending.current = null
        setBusy(false)
      }
    }
  }

  return (
    <Dialog open title="核对发布回执" onClose={close}>
      <form onSubmit={lookup} className="min-w-0 space-y-4">
        <label className="block text-xs text-muted">
          查询位置
          <select className="ui-input mt-2 min-h-11 w-full min-w-0" disabled={busy} value={target?.id || ''} onChange={event => {
            setTarget(remote.find(item => item.id === event.target.value))
            clearResult()
          }}>
            <option value="">当前设备</option>
            {target && !remote.some(item => item.id === target.id) && <option value={target.id}>已失效的目标</option>}
            {remote.map(item => <option key={item.id} value={item.id}>
              {[item.project_name, item.host_name, item.host_address, item.instance_name || item.service_name, item.id.slice(-6)].filter(Boolean).join(' · ')}
            </option>)}
          </select>
        </label>
        <label className="block text-xs text-muted">
          原发布任务号
          <input autoFocus autoComplete="off" className="ui-input mt-2 min-h-11 w-full min-w-0 font-mono" value={value} disabled={busy}
            onChange={event => { clearResult(); setValue(event.target.value) }} />
        </label>
        {stale && <p className="text-xs text-tone-warn">所选目标发生变化，请重新选择实例。</p>}
        <p role="status" className="text-xs leading-relaxed text-muted">{message || (target ? '将通过 SSH 使用目标机管理权限读取所选实例的回执，不执行发布。' : '仅查询本机记录，不会连接目标机器或重新执行。')}</p>
        {batches && !target && <BatchResults batches={batches} />}
        {receipt && !stale && <section aria-label="目标机步骤回执" className="space-y-2 text-xs">
          {receipt.steps.length > 0 && <ol className="divide-y divide-hairline rounded-lg border border-hairline px-3">
            {receipt.steps.map(row => <li key={row.label} className="flex items-center justify-between gap-2 py-2">
              <span className="text-ink">{row.label}</span>
              <span className={row.completed ? 'shrink-0 text-muted' : 'shrink-0 text-tone-warn'}>
                {row.completed ? '已完成' : '仅登记，待核实'}
              </span>
            </li>)}
          </ol>}
          <p className="leading-relaxed text-muted">{receipt.steps.length ? '仅登记表示尚无完成回执。' : '本次回执未提供步骤明细。'}缺少记录的步骤仍可能已执行，请勿重复提交。</p>
        </section>}
        <div className="flex justify-end">
          <button type="submit" className="ui-btn ui-btn-primary min-h-11" disabled={busy || !value.trim() || stale}>{busy ? '核对中…' : '查询回执'}</button>
        </div>
      </form>
    </Dialog>
  )
}


/** 接收 batches（经协议校验的批次列表），返回本机结果。旧记录不猜测单项状态，无网络操作或异常。 */
function BatchResults({ batches }: { batches: BatchView }) {
  if (!batches.length) return <p className="text-xs text-muted">原回执没有批次明细，请按实例核对发布历史。</p>
  return <section aria-label="本机批次结果" className="space-y-2 text-xs">
    <p className="leading-relaxed text-muted">序号对应原确认页。待核实的实例可能仍在执行或已经切换，请核对目标机回执。</p>
    <ol className="max-h-56 divide-y divide-hairline overflow-y-auto rounded-lg border border-hairline px-3" tabIndex={0} aria-label="按原确认顺序排列的批次">
      {batches.map((batch, wave) => (
        <li key={wave} className="flex flex-wrap gap-x-4 gap-y-2 py-2">
          <span className="font-medium text-ink">第 {wave + 1} 批</span>
          <ol className="flex flex-wrap gap-x-4 gap-y-1">
            {batch.map((row, position) => (
              <li key={position} className={row.warn ? 'text-tone-warn' : 'text-body'}>
                {position + 1}. {row.label}
              </li>
            ))}
          </ol>
        </li>
      ))}
    </ol>
  </section>
}
