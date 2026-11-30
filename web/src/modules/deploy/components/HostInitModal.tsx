import { useEffect, useState } from 'react'
import { Loader2, Minimize2, Play, Square, Wrench, X } from 'lucide-react'
import { api } from '../../../api'
import { useEscape } from '../../../hooks/useEscape'
import type { Host, InitScript, InitTask } from '../../../types'
import { InitLogPane, useInitTaskStream } from './InitTaskStream'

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
  const stream = useInitTaskStream(activeTaskId, { onDone, onTasksChange })
  const { logs, running, state } = stream

  useEscape(Boolean(host), onClose)

  useEffect(() => {
    if (!host) return
    api<InitScript[]>('/api/init-scripts').then((list) => {
      setScripts(list)
      setSelected(['builtin-base-tools'])
    })

    // Re-attach if this host already has a running background task
    const existing = tasks.find((t) => t.host_id === host.id && t.status === 'running')
    setActiveTaskId(existing?.id || '')
    stream.reset(Boolean(existing))
  }, [host?.id])

  if (!host) return null

  const toggle = (id: string) => {
    setSelected((prev) => (prev.includes(id) ? prev.filter((x) => x !== id) : [...prev, id]))
  }

  const runInit = async () => {
    if (selected.length === 0 && !customScript.trim()) return
    stream.begin()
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
      stream.fail(e.message)
    }
  }

  const cancelCurrent = async () => {
    if (!activeTaskId) return
    await api(`/api/init-tasks/${activeTaskId}/cancel`, { method: 'POST' }).catch(() => {})
    onTasksChange()
  }

  return (
    <div className="fixed inset-0 z-50 flex items-center justify-center bg-slate-900/70 p-4 backdrop-blur-sm">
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
            <button onClick={onClose} className="rounded-lg p-1 text-slate-400 hover:bg-slate-800 hover:text-slate-100">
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
                    <div className="mt-0.5 text-[12px] text-slate-400">{sc.description}</div>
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

          <div className="flex min-h-0 flex-col lg:col-span-7">
            <InitLogPane logs={logs} running={running} state={state} empty="勾选左侧组件后点击「开始执行初始化」..." />
          </div>
        </div>
      </div>
    </div>
  )
}
