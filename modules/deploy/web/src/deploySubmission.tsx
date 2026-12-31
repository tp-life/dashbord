/** 部署模块的单次确认与只读跟踪。页面只在用户确认时提交一次，断线、重连或重查都不会重新发布。 */
import { restoreBatchStates } from './receiptSteps'
import { deliveryImpact, matchesRun, matchesSelection, matchesSource, matchesWaves, matchesWindow, readablePreflight } from './deliveryImpact'
import type { Artifact, Deployment } from './hostTypes'
import { DeliveryReview, type ReviewPlan, type ReviewLevel } from './components/DeliveryReview'
import { useEffect, useLayoutEffect, useRef, useState } from 'react'
import { api, useLiveEvent, wsUrl, type DeployTask, type DeployInstanceState, type DeployLogEntry } from './runtime'

/** 任务跟踪回调仅作用于当前弹窗目标，切换目标后旧请求的迟到响应不能更新新表单。 */
interface Observers {
  /** 无参数，通知调用方刷新已受理任务，无返回值和错误。 */
  accepted?: () => void
  /** 接收 task（DeployTask，已确认终态），无返回值和错误。 */
  finished: (task: DeployTask) => void
  /** 接收 message（string，明确拒绝的原因），无返回值和错误。 */
  rejected?: (message: string) => void
}

/** 无参数，返回一次用户确认的 UUID 字符串。非安全上下文可能没有 randomUUID，不能生成安全随机数时拒绝提交。 */
function newRequestId(): string {
  const bytes = crypto.getRandomValues(new Uint8Array(16))
  bytes[6] = (bytes[6] & 15) | 64
  bytes[8] = (bytes[8] & 63) | 128
  const hex = Array.from(bytes, byte => byte.toString(16).padStart(2, '0')).join('')
  return [hex.slice(0, 8), hex.slice(8, 12), hex.slice(12, 16), hex.slice(16, 20), hex.slice(20)].join('-')
}

/** 接收 id（string，任务号），返回 Promise<DeployTask>。查询失败或收到不匹配的快照时抛错，绝不据此推断尚未执行。 */
async function readTask(id: string): Promise<DeployTask> {
  const task = await api<DeployTask>('/api/deploy-tasks/' + encodeURIComponent(id), { cache: 'no-store', timeoutMs: 10000 })
  if (task?.id !== id || !task.status) throw new Error('无法匹配本次发布回执')
  return task
}

/** 接收 scope（string 或空值，弹窗目标）、observers（Observers，状态回调）和 canSchedule（boolean，允许申请定时预览）。返回提交、跟踪和核对操作及展示状态，网络错误在弹窗内处理。 */
export function useDeploySubmission(scope: string | undefined, observers: Observers, canSchedule = false) {
  const callbacks = useRef(observers)
  const previous = useRef(scope)
  const current = useRef('')
  const mounted = useRef(false)
  const sending = useRef(false)
  // 仅在读取和展示未提交的预览时持有。写入发出前移除，避免事件通知误取消已受理任务的跟踪。
  const review = useRef<AbortController | null>(null)
  // 原确认页关闭或切换项目后销毁位置映射。只保留任务号和实例标识，不持有确认值、参数或主机配置。
  const confirmedBatch = useRef<{ id: string; groups: string[][] } | undefined>(undefined)
  // 预览阶段不占用交付回执。双击、快速切换实例和迟到的响应都不能替换当前待确认的计划。
  const [startAt, setStartAt] = useState('')
  const [level, setLevel] = useState<ReviewLevel>('L2')
  const [preview, setPreview] = useState<{ plan: ReviewPlan; body: Record<string, unknown>; signal: AbortSignal }>()
  const [preparing, setPreparing] = useState(false)
  const [reviewError, setReviewError] = useState('')
  const [activeTaskId, setActiveTaskId] = useState('')
  const [requestId, setRequestId] = useState('')
  const [pending, setPending] = useState('')
  const [checking, setChecking] = useState(false)
  const [running, setRunning] = useState(false)
  const [resultState, setResultState] = useState<DeployTask['status'] | 'idle'>('idle')
  const [summary, setSummary] = useState<{ text: string; hasFail: boolean } | null>(null)
  const [logs, setLogs] = useState<DeployLogEntry[]>([])
  const [statusMap, setStatusMap] = useState<Record<string, DeployInstanceState>>({})

  // 关闭后不再调用旧弹窗的回调，后台任务由服务端继续管理。模拟卸载不能释放正在提交的确认号。
  useLayoutEffect(() => {
    mounted.current = true
    return () => {
      mounted.current = false
      if (review.current) {
        review.current.abort()
        review.current = null
        current.current = ''
      }
    }
  }, [])

  /** 接收 message（撤销原因，可为空），只清理未提交的预览，无返回值或外部写入。原任务的只读跟踪不受影响。 */
  function discard(message: string) {
    if (!review.current || sending.current) return
    review.current.abort()
    review.current = null
    current.current = ''
    setPreparing(false)
    setPreview(undefined)
    setReviewError(message)
  }

  useLiveEvent(event => {
    if (['deploy.configuration.changed', 'deploy.environments.changed', 'hosts.changed', 'projects.changed', 'features.changed', 'reset'].includes(event.type)) {
      discard('发布目标或权限可能已变化，请重新预览。')
    }
  })
  useLayoutEffect(() => {
    /** 无参数或返回值。离开可见窗口或网络中断后只可重新预览，恢复页面不会自动再次申请授权。 */
    function leave() { discard('窗口已切换或连接中断，请重新预览。') }
    document.addEventListener('visibilitychange', leave)
    window.addEventListener('pagehide', leave)
    window.addEventListener('offline', leave)
    return () => {
      document.removeEventListener('visibilitychange', leave)
      window.removeEventListener('pagehide', leave)
      window.removeEventListener('offline', leave)
    }
  }, [])

  // 同一目标重复挂载副作用时保留同步占位，避免自动启动在首次响应前多提交一次。
  useLayoutEffect(() => {
    callbacks.current = observers
    if (previous.current === scope) return
    review.current?.abort()
    review.current = null
    previous.current = scope
    confirmedBatch.current = undefined
    sending.current = false
    setStartAt('')
    setLevel('L2')
    setPreview(undefined)
    setPreparing(false)
    setReviewError('')
    setRequestId('')
    current.current = ''
    setRunning(false)
    setChecking(false)
    setPending('')
    setActiveTaskId('')
    setSummary(null)
    setResultState('idle')
    setLogs([])
    setStatusMap({})
  }, [scope, observers])

  // 退出归档页或清空运行号时撤销未提交的定时意图，丢弃在途响应。已受理的任务只能通过取消接口中止。
  useLayoutEffect(() => {
    if (level !== 'L3' || canSchedule || running || pending || sending.current) return
    review.current?.abort()
    review.current = null
    current.current = ''
    setPreview(undefined)
    setPreparing(false)
    setStartAt('')
    setLevel('L2')
    setReviewError('定时条件已变化，请重新选择授权方式。')
  }, [canSchedule, level, pending, running])

  /** 接收 id（string，已知任务号），无返回值。只订阅既有任务，不会替换当前待核对的请求，无异常。 */
  function follow(id: string) {
    if (current.current || !id) return
    confirmedBatch.current = undefined
    current.current = id
    setRequestId(id)
    setActiveTaskId(id)
    setRunning(true)
  }

  /** 接收 id（string，待核对的确认号），无返回值和错误。停止自动跟踪，保留原号供手工读取。 */
  function pause(id: string) {
    if (!mounted.current || current.current !== id) return
    setActiveTaskId('')
    setRunning(false)
    setPending(id)
    setResultState('unverified')
  }

  /** 接收 task（DeployTask，快照或终态），无返回值。状态未知时只允许核对，已结束的任务仅回调一次。 */
  function apply(task: DeployTask) {
    if (!mounted.current || task.id !== current.current) return
    if (task.receipt_only) {
      // 服务已重启时，只有原确认页持有批次与实例的对应关系。禁止复用断线前的运行中快照或按新列表猜测。
      const binding = confirmedBatch.current
      setStatusMap({})
      try {
        if (binding && binding.id === task.id) setStatusMap(restoreBatchStates(binding.groups, task))
      } catch {
        pause(task.id)
        return
      }
    } else {
      if (task.logs) setLogs(task.logs)
      if (task.instance_status) setStatusMap(task.instance_status)
    }
    if (task.status === 'running' && !task.receipt_only) {
      setResultState('running')
      setPending('')
      setRunning(true)
      setActiveTaskId(task.id)
      return
    }
    if (!['success', 'error', 'cancelled'].includes(task.status)) {
      pause(task.id)
      return
    }
    current.current = ''
    confirmedBatch.current = undefined
    setActiveTaskId('')
    setPending('')
    setRunning(false)
    setResultState(task.status)
    const text = task.summary || task.error || (task.status === 'success' ? '交付完成' : '交付未完成')
    setSummary({ text, hasFail: task.status !== 'success' })
    setLogs(prev => [...prev, { timestamp: new Date().toTimeString().slice(0, 8), stage: task.status === 'success' ? 'done' : 'error', message: text }])
    callbacks.current.finished(task)
  }

  /** 接收 id（string，原确认号），返回 Promise<void>。查询失败时保留核对入口，包含暂时读不到登记的情况。 */
  async function verify(id: string) {
    if (!mounted.current || current.current !== id) return
    setChecking(true)
    try {
      apply(await readTask(id))
    } catch {
      pause(id)
    } finally {
      if (mounted.current && (!current.current || current.current === id)) setChecking(false)
    }
  }

  /** 接收 body（发布参数）、targets（当前渲染选中的实例数组）、archive（可选归档），返回 Promise<void>。
   * 只将发布参数发送给宿主。原选择用于核对回显，预览失败时不查询回执也不创建任务。 */
  async function submit(body: Record<string, unknown>, targets: readonly Deployment[], archive?: Artifact) {
    if (!mounted.current || document.hidden || current.current || !scope || previous.current !== scope) return
    const ctl = new AbortController()
    review.current = ctl
    let id = ''
    setReviewError('')
    setPreparing(true)
    try {
      id = newRequestId()
      current.current = id
      // 固化用户选择的数组与版本，防止预览后表单变化被带入确认请求。
      const intent: Record<string, unknown> = { ...body, level, request_id: id }
      if (body.artifact_id && (typeof body.artifact_sha256 !== 'string' || !/^[a-f0-9]{64}$/i.test(body.artifact_sha256))) {
        throw new Error('未取得原归档的完整摘要，请重新选包。')
      }
      if (level === 'L3') {
        const from = Date.parse(startAt)
        if (!canSchedule || !body.ci_run || !body.artifact_id) throw new Error('请选择开发或测试实例的已有归档，填写 CI 运行号，并取消覆盖配置。')
        if (!(from > Date.now()) || from - Date.now() > 86400000) throw new Error('请选择未来 24 小时内的开始时间。')
        intent.start_at = new Date(from).toISOString()
        intent.incremental = false
      }
      // 预览与确认均基于已序列化的深拷贝，表单数组变化不得污染正在等待的请求。
      const raw = JSON.stringify(intent)
      const frozen = JSON.parse(raw)
      const plan = await api<ReviewPlan>('/api/deploy-tasks/review', {
        method: 'POST', timeoutMs: 30000, cache: 'no-store', body: raw, signal: ctl.signal,
      })
      if (ctl.signal.aborted || !mounted.current || current.current !== id) return
      // 计划和每个目标都必须有可识别的预检结论。未知错误等级不能按提示渲染并放行确认。
      if (!readablePreflight(plan) || plan.level !== level || (level !== 'L3' && plan.request_id !== id)) {
        throw new Error('发布预览或预检结论不完整，请重新核对。')
      }
      if (!matchesSource(plan, frozen)) throw new Error('项目、归档标识或内容摘要与所选来源不一致，请刷新后重新预览。')
      if (!matchesSelection(plan, targets, archive)) throw new Error('主机、部署环境或归档来源与原选择不一致，请刷新实例和产物库后重新预览。')
      if (!matchesWaves(plan, frozen)) throw new Error('批次、首发目标或观察条件与所选策略不一致，请重新预览。')
      if (!matchesWindow(plan, frozen)) throw new Error('未收到匹配的定时窗口和授权范围，请返回重新预览。')
      if (!matchesRun(plan, frozen)) throw new Error('未收到与选包一致的 CI 核对结果，请确认服务端支持指定运行核对。')
      // 首次请求号只标识在途预览。授权、断线核对和撤销均使用服务端派生的稳定任务号。
      current.current = plan.request_id
      id = plan.request_id
      // 同一条定时计划再次预览仍有相同请求号，额外绑定本次读取，隔离旧对话框的确认和取消回调。
      setPreview({ plan, body: { ...frozen, request_id: id }, signal: ctl.signal })
    } catch (error) {
      if (ctl.signal.aborted || !mounted.current || current.current !== id) return
      review.current = null
      current.current = ''
      setReviewError(error instanceof Error ? error.message : '无法预览本次发布')
    } finally {
      if (!ctl.signal.aborted && mounted.current && previous.current === scope && (!current.current || current.current === id)) setPreparing(false)
    }
  }

  /** 接收 acknowledged（boolean，是否已核对警告），返回 Promise<void>。仅在明确确认时提交一次，响应不明时沿用原任务号核对，禁止自动重发。 */
  async function confirm(acknowledged: boolean) {
    if (!mounted.current || !preview || preview.signal !== review.current?.signal ||
        current.current !== preview.plan.request_id || previous.current !== scope || sending.current) return
    const { plan, body } = preview
    if (document.hidden || !(Date.parse(plan.expires_at) > Date.now()) || deliveryImpact(plan, body).mismatch) {
      discard('确认已过期或目标已变化，请重新预览。')
      return
    }
    review.current = null
    sending.current = true
    const id = plan.request_id
    confirmedBatch.current = plan.waves ? { id, groups: plan.waves.batches.map(group => [...group]) } : undefined
    setPreview(undefined)
    setLogs([])
    setStatusMap({})
    setSummary(null)
    setResultState('idle')
    setRunning(true)
    setRequestId(id)
    try {
      const task = await api<DeployTask>('/api/deploy-tasks', {
        method: 'POST', timeoutMs: 30000, body: JSON.stringify({ ...body, confirmation: plan.confirmation, acknowledge_warnings: acknowledged, authorize_once: plan.level === 'L3' }),
      })
      if (!mounted.current || current.current !== id) return
      if (task?.id !== id || !task.status) throw new Error('未收到本次发布回执')
      callbacks.current.accepted?.()
      apply(task)
    } catch (error) {
      if (!mounted.current || current.current !== id) return
      const status = (error as { status?: number })?.status
      if (id && ![400, 401, 403, 409, 422].includes(status ?? 0)) {
        await verify(id)
        return
      }
      current.current = ''
      confirmedBatch.current = undefined
      setRequestId('')
      setRunning(false)
      setResultState('error')
      const text = error instanceof Error ? error.message : '无法提交发布请求'
      setSummary({ text, hasFail: true })
      setLogs([{ timestamp: new Date().toTimeString().slice(0, 8), stage: 'error', message: text }])
      callbacks.current.rejected?.(text)
      setReviewError(text)
    } finally {
      if (previous.current === scope) sending.current = false
    }
  }

  // 只在任务号变化时订阅。断线后查询一次，仍运行则由用户决定何时重新连接，防止网络故障引发无限重连。
  useEffect(() => {
    if (!activeTaskId || activeTaskId !== current.current) return
    let disposed = false
    /** 无参数，返回 Promise<void>。断开后读取终态，读取失败或仍在执行时保留核对入口，无异常外抛。 */
    async function disconnected() {
      if (disposed || current.current !== activeTaskId) return
      try {
        const task = await readTask(activeTaskId)
        if (disposed) return
        if (task.status !== 'running') return apply(task)
        if (task.logs) setLogs(task.logs)
        if (task.instance_status) setStatusMap(task.instance_status)
      } catch {
        // 任务可能已在远端产生副作用，暂时查不到时不得换标识重新提交。
      }
      if (!disposed) pause(activeTaskId)
    }
    let socket: WebSocket
    try {
      socket = new WebSocket(wsUrl('/api/deploy-tasks/' + encodeURIComponent(activeTaskId) + '/ws'))
    } catch {
      void disconnected()
      return () => { disposed = true }
    }
    socket.onclose = disconnected
    /** 接收 event（MessageEvent，任务流），无返回值。损坏的消息不表示成功，关闭后改用只读查询。 */
    socket.onmessage = event => {
      if (disposed || current.current !== activeTaskId) return
      try {
        const msg = JSON.parse(event.data)
        if (msg.task) apply(msg.task)
        else if (msg.type === 'log' && msg.entry) setLogs(prev => [...prev, msg.entry])
        else if (msg.type === 'instance_status' && msg.deployment_id && msg.state) {
          setStatusMap(prev => ({ ...prev, [msg.deployment_id]: msg.state }))
        }
      } catch {
        socket.close()
      }
    }
    return () => {
      disposed = true
      socket.close()
    }
  }, [activeTaskId])

  // 只有当前预览允许确认。取消后必须生成新请求，不能把旧确认号套到新选择上。
  const notice = preview ? (
    <DeliveryReview key={preview.plan.confirmation} plan={preview.plan} body={preview.body} confirm={acknowledged => void confirm(acknowledged)}
      cancel={() => { if (preview.signal === review.current?.signal) discard('') }} />
  ) : preparing ? (
    <p role="status" className="px-5 py-3 text-xs text-muted">正在核对目标与发布参数，尚未开始执行…</p>
  ) : pending ? (
    <div role="status" className="flex flex-wrap items-center justify-between gap-2 border-b border-hairline px-5 py-3 text-xs text-tone-warn">
      <span>尚未确认发布结果，请勿重复提交。任务号 <code className="select-all">{pending}</code></span>
      <button type="button" className="ui-btn" disabled={checking} onClick={() => verify(pending)}>
        {checking ? '核对中…' : '核对原任务'}
      </button>
    </div>
  ) : (<>
    {requestId && (
    <div className="break-all border-b border-hairline px-5 py-2 text-xs text-muted">
      发布任务号 <code className="select-all">{requestId}</code> · 可在部署实例页核对回执
    </div>
    )}
    {!running && (
    <div className="flex shrink-0 flex-wrap items-center gap-2 border-b border-hairline px-5 py-2 text-xs">
      <label>本次授权
        <select className="ui-input ml-2 h-8" value={level} disabled={preparing} onChange={event => { setLevel(event.target.value as ReviewLevel); setReviewError('') }}>
          <option value="L2">L2 辅助 · 确认计划后执行</option>
          <option value="L1">L1 手工 · 单实例分步操作</option>
          <option value="L3" disabled={!canSchedule}>L3 定时一次 · 单实例归档与 CI</option>
        </select>
      </label>
      {level === 'L3' && (
        <label className="flex flex-wrap items-center gap-2">
          本地开始时间
          <input className="ui-input min-h-11 min-w-0" type="datetime-local" value={startAt} disabled={preparing}
            onChange={event => setStartAt(event.target.value)} />
          <span className="text-muted">{canSchedule ? '未来 24 小时内，开始窗口为 5 分钟。将全量传输，需匹配 GitHub 推送运行的首次尝试和产物摘要。' : '请重新选择开发或测试实例的归档与 CI 运行，或切换人工授权。'}</span>
        </label>
      )}
      {level === 'L1' && <span className="text-muted">需先打包，再从单实例选择归档、同步配置或回滚。</span>}
      {reviewError && <span role="alert" className="text-tone-error">{reviewError}</span>}
    </div>
    )}
  </>)
  return { submit, follow, activeTaskId, running, blocked: running || preparing || !!preview || !!pending, notice, logs, resultState, statusMap, summary }
}
