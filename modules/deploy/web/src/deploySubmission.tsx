/** 部署任务的直接提交与实时日志跟踪。关闭弹窗或断开日志连接不会中止后台发布。 */
import { useEffect, useLayoutEffect, useRef, useState } from 'react'
import { api, wsUrl, type DeployTask, type DeployInstanceState, type DeployLogEntry } from './runtime'

interface Observers {
  accepted?: () => void
  finished: (task: DeployTask) => void
  rejected?: (message: string) => void
}

async function readTask(id: string): Promise<DeployTask> {
  const task = await api<DeployTask>('/api/deploy-tasks/' + encodeURIComponent(id), { cache: 'no-store', timeoutMs: 10000 })
  if (task?.id !== id || !task.status) throw new Error('无法读取发布任务状态')
  return task
}

export function useDeploySubmission(scope: string | undefined, observers: Observers) {
  const callbacks = useRef(observers)
  const previous = useRef(scope)
  const current = useRef('')
  const mounted = useRef(false)
  const sending = useRef(false)

  const [activeTaskId, setActiveTaskId] = useState('')
  const [reconnectSeq, setReconnectSeq] = useState(0)
  const [disconnected, setDisconnected] = useState(false)
  const [running, setRunning] = useState(false)
  const [resultState, setResultState] = useState<DeployTask['status'] | 'idle'>('idle')
  const [summary, setSummary] = useState<{ text: string; hasFail: boolean } | null>(null)
  const [logs, setLogs] = useState<DeployLogEntry[]>([])
  const [statusMap, setStatusMap] = useState<Record<string, DeployInstanceState>>({})
  const [submitError, setSubmitError] = useState('')

  useLayoutEffect(() => {
    mounted.current = true
    return () => {
      mounted.current = false
    }
  }, [])

  useLayoutEffect(() => {
    callbacks.current = observers
    if (previous.current === scope) return
    previous.current = scope
    sending.current = false
    current.current = ''
    setActiveTaskId('')
    setDisconnected(false)
    setRunning(false)
    setResultState('idle')
    setSummary(null)
    setLogs([])
    setStatusMap({})
    setSubmitError('')
  }, [scope, observers])

  function follow(id: string) {
    if (current.current || !id) return
    current.current = id
    setDisconnected(false)
    setSubmitError('')
    setActiveTaskId(id)
    setRunning(true)
  }

  function apply(task: DeployTask) {
    if (!mounted.current || task.id !== current.current) return
    if (task.logs) setLogs(task.logs)
    if (task.instance_status) setStatusMap(task.instance_status)
    if (task.status === 'running') {
      setResultState('running')
      setRunning(true)
      setActiveTaskId(task.id)
      return
    }
    current.current = ''
    setActiveTaskId('')
    setDisconnected(false)
    setRunning(false)
    setResultState(task.status)
    const text = task.summary || task.error || (task.status === 'success' ? '交付完成' : '交付未完成')
    setSummary({ text, hasFail: task.status !== 'success' })
    setLogs((prev) => [...prev, { timestamp: new Date().toTimeString().slice(0, 8), stage: task.status === 'success' ? 'done' : 'error', message: text }])
    callbacks.current.finished(task)
  }

  async function submit(body: Record<string, unknown>) {
    if (!mounted.current || current.current || sending.current || !scope || previous.current !== scope) return
    sending.current = true
    setSubmitError('')
    setDisconnected(false)
    setLogs([])
    setStatusMap({})
    setSummary(null)
    setResultState('idle')
    setRunning(true)
    try {
      const task = await api<DeployTask>('/api/deploy-tasks', {
        method: 'POST',
        timeoutMs: 30000,
        body: JSON.stringify(body),
      })
      if (!mounted.current || previous.current !== scope) return
      if (!task?.id || !task.status) throw new Error('未收到任务信息')
      current.current = task.id
      callbacks.current.accepted?.()
      apply(task)
    } catch (error) {
      if (!mounted.current || previous.current !== scope) return
      current.current = ''
      setActiveTaskId('')
      setRunning(false)
      setResultState('error')
      const text = error instanceof Error ? error.message : '无法提交发布请求'
      setSummary({ text, hasFail: true })
      setLogs([{ timestamp: new Date().toTimeString().slice(0, 8), stage: 'error', message: text }])
      setSubmitError(text)
      callbacks.current.rejected?.(text)
    } finally {
      if (previous.current === scope) sending.current = false
    }
  }

  useEffect(() => {
    if (!activeTaskId || activeTaskId !== current.current) return
    let disposed = false
    setDisconnected(false)
    async function handleClose() {
      if (disposed || current.current !== activeTaskId) return
      try {
        const task = await readTask(activeTaskId)
        if (disposed) return
        if (task.status !== 'running') {
          apply(task)
          return
        }
        if (task.logs) setLogs(task.logs)
        if (task.instance_status) setStatusMap(task.instance_status)
      } catch {
        // 日志连接断开，保留手动重连按钮
      }
      if (!disposed) setDisconnected(true)
    }
    let socket: WebSocket
    try {
      socket = new WebSocket(wsUrl('/api/deploy-tasks/' + encodeURIComponent(activeTaskId) + '/ws'))
    } catch {
      void handleClose()
      return () => {
        disposed = true
      }
    }
    socket.onclose = handleClose
    socket.onmessage = (event) => {
      if (disposed || current.current !== activeTaskId) return
      try {
        const msg = JSON.parse(event.data)
        if (msg.task) apply(msg.task)
        else if (msg.type === 'log' && msg.entry) setLogs((prev) => [...prev, msg.entry])
        else if (msg.type === 'instance_status' && msg.deployment_id && msg.state) {
          setStatusMap((prev) => ({ ...prev, [msg.deployment_id]: msg.state }))
        }
      } catch {
        socket.close()
      }
    }
    return () => {
      disposed = true
      socket.close()
    }
  }, [activeTaskId, reconnectSeq])

  const notice = disconnected && activeTaskId ? (
    <div role="status" className="flex flex-wrap items-center justify-between gap-2 border-b border-hairline px-5 py-2.5 text-xs text-tone-warn">
      <span>日志连接已断开，任务仍在后台运行。</span>
      <button type="button" className="ui-btn h-7 px-2.5 text-[12px]" onClick={() => setReconnectSeq((n) => n + 1)}>
        重新连接日志
      </button>
    </div>
  ) : submitError && !running ? (
    <div role="alert" className="border-b border-hairline px-5 py-2 text-xs text-tone-error">
      {submitError}
    </div>
  ) : null

  return { submit, follow, activeTaskId, running, blocked: running, notice, logs, resultState, statusMap, summary }
}
