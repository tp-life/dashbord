import { useEffect, useRef, useState } from 'react'
import { CheckCircle2, ExternalLink, Loader2, RotateCcw, Square, Terminal, XCircle } from 'lucide-react'
import { Pill } from './runtime'
import { remoteApi, stripAnsi, type CloneTask } from './api'

/** Embedded real-time progress + streaming git clone log viewer for one or more clone tasks. */
export function CloneProgressView({
  initialTasks,
  onTaskUpdated,
  onOpenProject,
  onRetry,
}: {
  initialTasks: CloneTask[]
  onTaskUpdated?: (task: CloneTask) => void
  onOpenProject?: (projectId: string) => void
  onRetry?: (task: CloneTask) => Promise<CloneTask | null>
}) {
  const [tasks, setTasks] = useState<CloneTask[]>(initialTasks)
  const [selectedId, setSelectedId] = useState<string>(initialTasks[0]?.id || '')
  const [logs, setLogs] = useState<Record<string, string>>({})
  const [cancelling, setCancelling] = useState<Record<string, boolean>>({})
  const [retrying, setRetrying] = useState<Record<string, boolean>>({})
  const logBoxRef = useRef<HTMLPreElement | null>(null)
  const onTaskUpdatedRef = useRef(onTaskUpdated)
  onTaskUpdatedRef.current = onTaskUpdated

  // Per-task stream teardown map so completing one task never churns sibling SSE connections.
  const streamsRef = useRef<Map<string, () => void>>(new Map())

  // Clean up all active streams on unmount.
  useEffect(() => {
    const streams = streamsRef.current
    return () => {
      streams.forEach((stop) => stop())
      streams.clear()
    }
  }, [])

  // Start SSE (with offset-aware polling fallback) for any running task not yet subscribed.
  useEffect(() => {
    const streams = streamsRef.current
    const runningSet = new Set(tasks.filter((t) => t.status === 'running').map((t) => t.id))

    // Tear down streams for tasks that are no longer running or removed.
    for (const [tid, stop] of streams.entries()) {
      if (!runningSet.has(tid)) {
        stop()
        streams.delete(tid)
      }
    }

    for (const tid of runningSet) {
      if (streams.has(tid)) continue

      let closed = false
      let pollTimer: ReturnType<typeof setInterval> | null = null
      let since = 0

      const finishTask = (finalTask: CloneTask) => {
        setTasks((prev) => prev.map((t) => (t.id === tid ? finalTask : t)))
        onTaskUpdatedRef.current?.(finalTask)
        const stop = streams.get(tid)
        if (stop) {
          stop()
          streams.delete(tid)
        }
      }

      const startPoll = () => {
        if (pollTimer || closed) return
        let inFlight = false
        const tick = async () => {
          if (inFlight || closed) return
          inFlight = true
          try {
            const reqSince = since
            const res = await remoteApi.cloneTask(tid, reqSince)
            if (closed) return
            since = res.next
            if (res.output) {
              setLogs((prev) => ({
                ...prev,
                [tid]: reqSince === 0 ? res.output : (prev[tid] || '') + res.output,
              }))
            }
            setTasks((prev) => prev.map((t) => (t.id === tid ? res.task : t)))
            if (res.task.status !== 'running') {
              finishTask(res.task)
            }
          } catch {
            // retry on next interval
          } finally {
            inFlight = false
          }
        }
        void tick()
        pollTimer = setInterval(tick, 700)
      }

      if (typeof EventSource !== 'undefined') {
        const es = new EventSource(`/api/projects-hub/clone-tasks/${encodeURIComponent(tid)}/stream`)
        es.addEventListener('init', (ev) => {
          try {
            const data = JSON.parse((ev as MessageEvent).data) as { task: CloneTask; output: string; next?: number }
            if (typeof data.next === 'number') since = data.next
            if (data.output) setLogs((prev) => ({ ...prev, [tid]: data.output }))
            setTasks((prev) => prev.map((t) => (t.id === tid ? data.task : t)))
            if (data.task.status !== 'running') {
              finishTask(data.task)
            }
          } catch {
            // ignore
          }
        })
        es.addEventListener('log', (ev) => {
          try {
            const data = JSON.parse((ev as MessageEvent).data) as { chunk: string; next?: number }
            if (typeof data.next === 'number') since = data.next
            if (data.chunk) setLogs((prev) => ({ ...prev, [tid]: (prev[tid] || '') + data.chunk }))
          } catch {
            // ignore
          }
        })
        es.addEventListener('done', (ev) => {
          try {
            const data = JSON.parse((ev as MessageEvent).data) as { task: CloneTask }
            finishTask(data.task)
          } catch {
            es.close()
          }
        })
        es.onerror = () => {
          es.close()
          if (!closed) startPoll()
        }
        streams.set(tid, () => {
          closed = true
          es.close()
          if (pollTimer) clearInterval(pollTimer)
        })
      } else {
        startPoll()
        streams.set(tid, () => {
          closed = true
          if (pollTimer) clearInterval(pollTimer)
        })
      }
    }
  }, [tasks])

  // If a task was already finished when mounted (e.g. reopened from Task Tray), fetch its logs once.
  useEffect(() => {
    for (const t of initialTasks) {
      if (t.status !== 'running' && !logs[t.id]) {
        remoteApi
          .cloneTask(t.id, 0)
          .then((res) => {
            if (res.output) setLogs((prev) => ({ ...prev, [t.id]: res.output }))
          })
          .catch(() => {})
      }
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [initialTasks])

  // Auto-scroll active log box
  const activeLog = stripAnsi(logs[selectedId] || '')
  useEffect(() => {
    const el = logBoxRef.current
    if (el) el.scrollTop = el.scrollHeight
  }, [activeLog, selectedId])

  const cancel = async (tid: string) => {
    setCancelling((c) => ({ ...c, [tid]: true }))
    try {
      await remoteApi.cancelClone(tid)
    } finally {
      setCancelling((c) => ({ ...c, [tid]: false }))
    }
  }

  const retry = async (task: CloneTask) => {
    if (!onRetry) return
    setRetrying((r) => ({ ...r, [task.id]: true }))
    try {
      const next = await onRetry(task)
      if (next) {
        setTasks((prev) => prev.map((t) => (t.id === task.id ? next : t)))
        setSelectedId(next.id)
      }
    } finally {
      setRetrying((r) => ({ ...r, [task.id]: false }))
    }
  }

  const selected = tasks.find((t) => t.id === selectedId) || tasks[0]

  return (
    <div className="space-y-3">
      <div className="overflow-hidden rounded-lg border border-hairline">
        {tasks.map((t) => (
          <div
            key={t.id}
            onClick={() => setSelectedId(t.id)}
            className={`flex cursor-pointer items-center gap-3 border-b border-hairline-soft px-3.5 py-2.5 last:border-b-0 ${
              selected?.id === t.id ? 'bg-surface-sunken/70' : 'hover:bg-surface'
            }`}
          >
            {t.status === 'running' ? (
              <Loader2 className="h-4 w-4 shrink-0 animate-spin text-tone-info" />
            ) : t.status === 'success' ? (
              <CheckCircle2 className="h-4 w-4 shrink-0 text-tone-ok" />
            ) : (
              <XCircle className="h-4 w-4 shrink-0 text-tone-error" />
            )}
            <div className="min-w-0 flex-1">
              <div className="flex items-center gap-2">
                <span className="truncate text-[13px] font-medium text-ink">{t.name}</span>
                <Pill tone={t.status === 'success' ? 'ok' : t.status === 'running' ? 'info' : t.status === 'cancelled' ? 'warn' : 'error'}>
                  {t.status === 'running' ? '克隆中' : t.status === 'success' ? '已完成' : t.status === 'cancelled' ? '已取消' : '失败'}
                </Pill>
              </div>
              <div className="truncate font-mono text-[11.5px] text-muted">{t.target_dir}</div>
              {t.error && <div className="mt-0.5 truncate text-[12px] text-tone-error">{t.error}</div>}
            </div>
            <div className="flex shrink-0 items-center gap-1.5" onClick={(e) => e.stopPropagation()}>
              {t.status === 'running' && (
                <button type="button" className="ui-btn h-7 px-2 text-[12px]" disabled={cancelling[t.id]} onClick={() => cancel(t.id)}>
                  <Square className="h-3 w-3" /> 取消
                </button>
              )}
              {(t.status === 'error' || t.status === 'cancelled') && onRetry && (
                <button type="button" className="ui-btn h-7 px-2 text-[12px]" disabled={retrying[t.id]} onClick={() => retry(t)}>
                  {retrying[t.id] ? <Loader2 className="h-3 w-3 animate-spin" /> : <RotateCcw className="h-3 w-3" />} 重试
                </button>
              )}
              {t.status === 'success' && t.project_id && onOpenProject && (
                <button type="button" className="ui-btn ui-btn-primary h-7 px-2.5 text-[12px]" onClick={() => onOpenProject(t.project_id!)}>
                  <ExternalLink className="h-3 w-3" /> 打开项目
                </button>
              )}
            </div>
          </div>
        ))}
      </div>

      {selected && (
        <div className="overflow-hidden rounded-lg border border-hairline bg-surface-sunken">
          <div className="flex items-center justify-between border-b border-hairline-soft bg-surface px-3 py-1.5 text-[11.5px] text-muted">
            <span className="inline-flex items-center gap-1.5 font-medium">
              <Terminal className="h-3.5 w-3.5" /> 克隆输出 · {selected.name}
            </span>
            <span className="font-mono text-[11px]">{selected.repo_url}</span>
          </div>
          <pre
            ref={logBoxRef}
            className="max-h-56 min-h-[120px] overflow-auto whitespace-pre-wrap break-all px-3.5 py-2.5 font-mono text-[11.5px] leading-relaxed text-body"
          >
            {activeLog || (selected.status === 'running' ? '正在连接远端仓库…' : '暂无输出')}
          </pre>
        </div>
      )}
    </div>
  )
}
