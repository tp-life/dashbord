import { useEffect, useRef, useState, type ReactNode } from 'react'
import { CheckCircle2, XCircle } from 'lucide-react'
import { wsUrl } from '../runtime'
import type { InitLogEntry } from '../runtime'

export type InitStreamState = 'idle' | 'success' | 'error' | 'cancelled'

const now = () => new Date().toTimeString().slice(0, 8)

/**
 * Follows a background init task over its WebSocket: replays the snapshot, appends live log lines,
 * and reports the terminal state. Closing the socket never cancels the task server-side.
 */
export function useInitTaskStream(taskId: string, opts: { onDone?: () => void; onTasksChange?: () => void }) {
  const { onDone, onTasksChange } = opts
  const onDoneRef = useRef(onDone)
  const onTasksChangeRef = useRef(onTasksChange)
  onDoneRef.current = onDone
  onTasksChangeRef.current = onTasksChange
  const [logs, setLogs] = useState<InitLogEntry[]>([])
  const [running, setRunning] = useState(false)
  const [state, setState] = useState<InitStreamState>('idle')

  useEffect(() => {
    if (!taskId) return
    let cancelled = false
    let terminal = false
    const ws = new WebSocket(wsUrl(`/api/init-tasks/${taskId}/ws`))

    ws.onmessage = (ev) => {
      if (cancelled) return
      try {
        const msg = JSON.parse(ev.data)
        if (msg.type === 'snapshot' && msg.task) {
          setLogs(msg.task.logs || [])
          setRunning(msg.task.status === 'running')
          if (msg.task.status === 'success') {
            terminal = true
            setState('success')
          } else if (msg.task.status === 'error') {
            terminal = true
            setState('error')
          } else if (msg.task.status === 'cancelled') {
            terminal = true
            setState('cancelled')
          }
        } else if (msg.type === 'log' && msg.entry) {
          setLogs((prev) => [...prev, msg.entry])
        } else if (msg.type === 'done' || msg.type === 'error' || msg.type === 'cancelled') {
          terminal = true
          if (msg.message) setLogs((prev) => [...prev, { timestamp: now(), message: msg.message }])
          setRunning(false)
          setState(msg.type === 'done' ? 'success' : msg.type)
          onTasksChangeRef.current?.()
          if (msg.type === 'done') onDoneRef.current?.()
        }
      } catch {
        // ignore malformed frames
      }
    }

    const onDisconnect = () => {
      if (cancelled || terminal) return
      terminal = true
      setRunning(false)
      setState('error')
      setLogs((prev) => [...prev, { timestamp: now(), message: '任务日志连接意外断开，请刷新确认状态' }])
      onTasksChangeRef.current?.()
    }
    ws.onerror = onDisconnect
    ws.onclose = onDisconnect

    return () => {
      cancelled = true
      ws.onmessage = null
      ws.onerror = null
      ws.onclose = null
      ws.close()
    }
  }, [taskId])

  /** Reset local view before starting a new task. */
  const begin = () => {
    setLogs([])
    setRunning(true)
    setState('idle')
  }
  /** Show a client-side failure (e.g. the start request itself was rejected). */
  const fail = (message: string) => {
    setLogs([{ timestamp: now(), message: '[ERROR] ' + message }])
    setRunning(false)
    setState('error')
  }
  /** Re-attach to an already-running task, or clear the pane when there is none. */
  const reset = (attachRunning: boolean) => {
    setState('idle')
    setRunning(attachRunning)
    if (!attachRunning) setLogs([])
  }

  return { logs, running, state, begin, fail, reset }
}

export function InitLogPane({
  logs,
  running,
  state,
  title = '实时安装输出',
  successText = '初始化完成',
  empty,
  highlight,
}: {
  logs: InitLogEntry[]
  running: boolean
  state: InitStreamState
  title?: string
  successText?: string
  empty: ReactNode
  /** Optional extra class for a line (e.g. to emphasise generated keys). */
  highlight?: (message: string) => string
}) {
  const endRef = useRef<HTMLDivElement | null>(null)
  useEffect(() => {
    endRef.current?.scrollIntoView({ behavior: 'auto' })
  }, [logs])

  return (
    <div className="flex min-h-0 flex-col overflow-hidden rounded-lg border border-hairline-soft ui-code">
      <div className="flex shrink-0 items-center justify-between border-b border-hairline-soft px-3.5 py-2 text-xs">
        <span className="text-muted">{title}</span>
        {running && <span className="text-[12px] text-tone-ok">后台运行中 · 可安全关闭弹窗</span>}
        {state === 'success' && (
          <span className="flex items-center gap-1 text-tone-ok">
            <CheckCircle2 className="h-3.5 w-3.5" /> {successText}
          </span>
        )}
        {(state === 'error' || state === 'cancelled') && (
          <span className="flex items-center gap-1 text-tone-error">
            <XCircle className="h-3.5 w-3.5" /> {state === 'cancelled' ? '已中止' : '执行出错'}
          </span>
        )}
      </div>
      <div className="flex-1 overflow-y-auto p-3.5 font-mono text-xs leading-relaxed text-ink">
        {logs.length === 0 ? (
          <div className="py-12 text-center text-muted-soft">{empty}</div>
        ) : (
          logs.map((l, i) => (
            <div
              key={i}
              className={`whitespace-pre-wrap break-all py-0.5 ${
                l.message.startsWith('[ERROR]') || l.message.startsWith('[已中止]') ? 'text-tone-error' : highlight?.(l.message) || ''
              }`}
            >
              <span className="mr-2 text-muted">[{l.timestamp}]</span>
              {l.message}
            </div>
          ))
        )}
        <div ref={endRef} />
      </div>
    </div>
  )
}
