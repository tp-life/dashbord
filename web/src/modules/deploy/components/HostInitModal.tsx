import { useEffect, useRef, useState } from 'react'
import { CheckCircle2, Loader2, Minimize2, Play, Square, Wrench, X, XCircle } from 'lucide-react'
import { api, wsUrl } from '../../../api'
import { useEscape } from '../../../hooks/useEscape'
import type { Host, InitLogEntry, InitScript, InitTask } from '../../../types'

interface Props {
  host: Host | null
  tasks: InitTask[]
  onTasksChange: () => void
  onClose: () => void
  onDone: () => void
}

export function HostInitModal({ host, tasks, onTasksChange, onClose, onDone }: Props) {
  const [scripts, setScripts] = useState<InitScript[]>([])
  const [selected, setSelected] = useState<string[]>([])
  const [customScript, setCustomScript] = useState('')
  const [activeTaskId, setActiveTaskId] = useState<string>('')
  const [running, setRunning] = useState(false)
  const [state, setState] = useState<'idle' | 'success' | 'error' | 'cancelled'>('idle')
  const [logs, setLogs] = useState<InitLogEntry[]>([])
  const endRef = useRef<HTMLDivElement | null>(null)
  const wsRef = useRef<WebSocket | null>(null)

  useEscape(Boolean(host), onClose)

  useEffect(() => {
    if (!host) return
    api<InitScript[]>('/api/init-scripts').then((list) => {
      setScripts(list)
      setSelected(['builtin-base-tools'])
    })

    // Re-attach if this host already has a running background task
    const existing = tasks.find((t) => t.host_id === host.id && t.status === 'running')
    if (existing) {
      setActiveTaskId(existing.id)
      setRunning(true)
      setState('idle')
    } else {
      setActiveTaskId('')
      setLogs([])
      setState('idle')
      setRunning(false)
    }
  }, [host?.id])

  useEffect(() => {
    wsRef.current?.close()
    wsRef.current = null
    if (!activeTaskId) return

    let cancelled = false
    const ws = new WebSocket(wsUrl(`/api/init-tasks/${activeTaskId}/ws`))
    wsRef.current = ws

    ws.onmessage = (ev) => {
      if (cancelled) return
      try {
        const msg = JSON.parse(ev.data)
        if (msg.type === 'snapshot' && msg.task) {
          setLogs(msg.task.logs || [])
          setRunning(msg.task.status === 'running')
          if (msg.task.status === 'success') setState('success')
          else if (msg.task.status === 'error') setState('error')
          else if (msg.task.status === 'cancelled') setState('cancelled')
        } else if (msg.type === 'log' && msg.entry) {
          setLogs((prev) => [...prev, msg.entry])
        } else if (msg.type === 'done') {
          if (msg.message) {
            setLogs((prev) => [...prev, { timestamp: new Date().toTimeString().slice(0, 8), message: msg.message }])
          }
          setRunning(false)
          setState('success')
          onTasksChange()
          onDone()
        } else if (msg.type === 'error' || msg.type === 'cancelled') {
          if (msg.message) {
            setLogs((prev) => [...prev, { timestamp: new Date().toTimeString().slice(0, 8), message: msg.message }])
          }
          setRunning(false)
          setState(msg.type === 'cancelled' ? 'cancelled' : 'error')
          onTasksChange()
        }
      } catch {
        // ignore
      }
    }

    return () => {
      cancelled = true
      ws.close()
    }
  }, [activeTaskId, onDone, onTasksChange])

  useEffect(() => {
    endRef.current?.scrollIntoView({ behavior: 'auto' })
  }, [logs])

  if (!host) return null

  const toggle = (id: string) => {
    setSelected((prev) => (prev.includes(id) ? prev.filter((x) => x !== id) : [...prev, id]))
  }

  const runInit = async () => {
    if (selected.length === 0 && !customScript.trim()) return
    setLogs([])
    setRunning(true)
    setState('idle')
    try {
      const created = await api<InitTask[]>('/api/init-tasks', {
        method: 'POST',
        body: JSON.stringify({
          host_ids: [host.id],
          script_ids: selected,
          custom_script: customScript,
        }),
      })
      onTasksChange()
      if (created.length > 0) {
        setActiveTaskId(created[0].id)
      }
    } catch (e: any) {
      setLogs([{ timestamp: new Date().toTimeString().slice(0, 8), message: '[ERROR] ' + e.message }])
      setRunning(false)
      setState('error')
    }
  }

  const cancelCurrent = async () => {
    if (!activeTaskId) return
    await api(`/api/init-tasks/${activeTaskId}/cancel`, { method: 'POST' }).catch(() => {})
    onTasksChange()
  }

  return (
    <div className="fixed inset-0 z-50 flex items-center justify-center bg-black/75 p-4 backdrop-blur-sm">
      <div className="flex max-h-[88vh] w-full max-w-4xl flex-col overflow-hidden rounded-xl border border-slate-700/80 bg-slate-900 shadow-2xl">
        <div className="flex items-center justify-between border-b border-slate-800 px-5 py-3.5">
          <div className="flex items-center gap-2.5">
            <Wrench className="h-4 w-4 text-amber-400" />
            <span className="font-semibold text-slate-100">
              Ubuntu / Debian 新机一键环境初始化 · {host.name} ({host.host})
            </span>
          </div>
          <div className="flex items-center gap-2">
            {running && (
              <button
                onClick={onClose}
                className="flex items-center gap-1 rounded-lg border border-indigo-500/40 bg-indigo-500/15 px-2.5 py-1 text-xs font-medium text-indigo-200 hover:bg-indigo-500/25"
                title="关闭弹窗并在后台继续执行，不会中断"
              >
                <Minimize2 className="h-3.5 w-3.5" /> 转到后台继续执行
              </button>
            )}
            <button onClick={onClose} className="rounded-lg p-1 text-slate-400 hover:bg-slate-800 hover:text-white">
              <X className="h-4 w-4" />
            </button>
          </div>
        </div>

        <div className="grid min-h-0 flex-1 grid-cols-1 gap-4 overflow-hidden p-5 lg:grid-cols-12">
          <div className="flex min-h-0 flex-col gap-3 overflow-y-auto pr-1 lg:col-span-5">
            <div className="text-xs font-medium text-slate-400">
              勾选要安装的组件（后台独立运行，关闭弹窗或切页均不中断）：
            </div>
            <div className="space-y-2">
              {scripts.map((sc) => (
                <label
                  key={sc.id}
                  className={`flex cursor-pointer items-start gap-2.5 rounded-lg border p-3 transition ${
                    selected.includes(sc.id)
                      ? 'border-indigo-500 bg-indigo-500/10'
                      : 'border-slate-800 bg-slate-950/60 hover:border-slate-700'
                  }`}
                >
                  <input
                    type="checkbox"
                    disabled={running}
                    checked={selected.includes(sc.id)}
                    onChange={() => toggle(sc.id)}
                    className="mt-0.5 accent-indigo-500"
                  />
                  <div>
                    <div className="text-xs font-medium text-slate-100">{sc.name}</div>
                    <div className="mt-0.5 text-[11px] text-slate-400">{sc.description}</div>
                  </div>
                </label>
              ))}
            </div>

            <div>
              <label className="mb-1 block text-xs text-slate-400">附加临时 Shell 脚本（可选）</label>
              <textarea
                rows={4}
                disabled={running}
                value={customScript}
                onChange={(e) => setCustomScript(e.target.value)}
                placeholder="# 例如：ufw allow 80,443/tcp"
                className="w-full rounded-lg border border-slate-700 bg-slate-950 p-2.5 font-mono text-xs text-slate-200 focus:border-indigo-500 focus:outline-none"
              />
            </div>

            <div className="flex gap-2">
              <button
                disabled={running || (selected.length === 0 && !customScript.trim())}
                onClick={runInit}
                className="flex flex-1 items-center justify-center gap-2 rounded-lg bg-indigo-600 px-4 py-2.5 text-sm font-medium text-white hover:bg-indigo-500 disabled:opacity-50"
              >
                {running ? <Loader2 className="h-4 w-4 animate-spin" /> : <Play className="h-4 w-4" />}
                {running ? '后台执行中...' : `开始执行初始化 (${selected.length} 项)`}
              </button>
              {running && (
                <button
                  onClick={cancelCurrent}
                  className="flex items-center gap-1 rounded-lg border border-rose-500/40 bg-rose-500/15 px-3 py-2 text-xs text-rose-300 hover:bg-rose-500/25"
                >
                  <Square className="h-3.5 w-3.5" /> 中止
                </button>
              )}
            </div>
          </div>

          <div className="flex min-h-0 flex-col overflow-hidden rounded-xl border border-slate-800 bg-[#070a12] lg:col-span-7">
            <div className="flex shrink-0 items-center justify-between border-b border-slate-800 px-3.5 py-2 text-xs">
              <span className="text-slate-400">实时安装输出</span>
              {running && <span className="text-[11px] text-emerald-300">后台运行中 · 可安全关闭弹窗</span>}
              {state === 'success' && (
                <span className="flex items-center gap-1 text-emerald-400">
                  <CheckCircle2 className="h-3.5 w-3.5" /> 初始化完成
                </span>
              )}
              {(state === 'error' || state === 'cancelled') && (
                <span className="flex items-center gap-1 text-rose-400">
                  <XCircle className="h-3.5 w-3.5" /> {state === 'cancelled' ? '已中止' : '执行出错'}
                </span>
              )}
            </div>
            <div className="flex-1 overflow-y-auto p-3.5 font-mono text-xs leading-relaxed text-slate-200">
              {logs.length === 0 ? (
                <div className="py-12 text-center text-slate-600">勾选左侧组件后点击「开始执行初始化」...</div>
              ) : (
                logs.map((l, i) => (
                  <div
                    key={i}
                    className={`whitespace-pre-wrap break-all py-0.5 ${
                      l.message.startsWith('[ERROR]') || l.message.startsWith('[已中止]') ? 'text-rose-300' : ''
                    }`}
                  >
                    <span className="mr-2 text-slate-500">[{l.timestamp}]</span>
                    {l.message}
                  </div>
                ))
              )}
              <div ref={endRef} />
            </div>
          </div>
        </div>
      </div>
    </div>
  )
}
