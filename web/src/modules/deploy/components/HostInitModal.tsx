import { useEffect, useState } from 'react'
import { Loader2, Minimize2, Play, Square, Wrench, X } from 'lucide-react'
import { api } from '../../../api'
import { useEscape } from '../../../hooks/useEscape'
import type { Host, InitScript, InitTask } from '../../../types'
import { InitLogPane, useInitTaskStream } from './InitTaskStream'
import { isDarwin, OS_FAMILY_LABEL, platformsLabel, scriptMatchesHost } from '../platform'
import { ModalShell } from '../../../ui/modal'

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
      // Only offer scripts written for this host's system (apt scripts never show up for a Mac).
      const usable = list.filter((sc) => scriptMatchesHost(sc.platforms || '', host.os_family))
      setScripts(usable)
      const defaults = isDarwin(host) ? ['builtin-darwin-homebrew', 'builtin-darwin-base-tools'] : ['builtin-base-tools']
      setSelected(defaults.filter((id) => usable.some((sc) => sc.id === id)))
    })

    // Re-attach if this host already has a running background task
    const existing = tasks.find((t) => t.host_id === host.id && t.status === 'running')
    setActiveTaskId(existing?.id || '')
    stream.reset(Boolean(existing))
  }, [host?.id])

  if (!host) return null

  const osTitle = host.os_family ? OS_FAMILY_LABEL[host.os_family] || host.os_family : '未识别系统'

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
    <ModalShell>
      <div className="flex max-h-[92dvh] w-full max-w-4xl flex-col overflow-hidden rounded-lg border border-hairline bg-canvas shadow-2xl sm:max-h-[88dvh]">
        <div className="flex items-center justify-between gap-2 border-b border-hairline-soft px-4 py-3 sm:px-5 sm:py-3.5">
          <div className="flex min-w-0 items-center gap-2.5">
            <Wrench className="h-4 w-4 shrink-0 text-tone-warn" />
            <span className="truncate font-semibold text-ink">
              {osTitle} 新机一键环境初始化 · {host.name} ({host.host})
            </span>
          </div>
          <div className="flex items-center gap-2">
            {running && (
              <button
                onClick={onClose}
                className="flex items-center gap-1 rounded-lg border border-hairline bg-tone-info-soft px-2.5 py-1 text-xs font-medium text-tone-info hover:bg-primary-hover/25"
                title="关闭弹窗并在后台继续执行，不会中断"
              >
                <Minimize2 className="h-3.5 w-3.5" /> 转到后台继续执行
              </button>
            )}
            <button onClick={onClose} className="rounded-lg p-1 text-muted hover:bg-surface-strong hover:text-ink" aria-label="关闭">
              <X className="h-4 w-4" />
            </button>
          </div>
        </div>

        <div className="grid min-h-0 flex-1 grid-cols-1 gap-4 overflow-y-auto p-4 sm:p-5 lg:grid-cols-12 lg:overflow-hidden">
          <div className="flex min-h-0 flex-col gap-3 pr-1 lg:col-span-5 lg:overflow-y-auto">
            <div className="text-xs font-medium text-muted">
              勾选要安装的组件（后台独立运行，关闭弹窗或切页均不中断）：
            </div>
            {!host.os_family && (
              <div className="rounded-lg border border-hairline bg-tone-warn-soft p-2.5 text-[12px] text-tone-warn">
                尚未识别这台机器的系统，仅列出 Debian / Ubuntu 与通用脚本。先在机器列表点「测试连接」即可显示对应系统（如 macOS）的脚本。
              </div>
            )}
            {scripts.length === 0 && (
              <div className="text-[12px] text-muted">没有适用于该系统的初始化脚本，可在「初始化脚本」页面新增。</div>
            )}
            <div className="space-y-2">
              {scripts.map((sc) => (
                <label
                  key={sc.id}
                  className={`flex cursor-pointer items-start gap-2.5 rounded-lg border p-3 transition ${
                    selected.includes(sc.id)
                      ? 'border-hairline-strong bg-tone-info-soft'
                      : 'border-hairline-soft bg-surface hover:border-hairline'
                  }`}
                >
                  <input
                    type="checkbox"
                    disabled={running}
                    checked={selected.includes(sc.id)}
                    onChange={() => toggle(sc.id)}
                    className="mt-0.5"
                  />
                  <div>
                    <div className="text-xs font-medium text-ink">
                      {sc.name}
                      <span className="ml-1.5 font-normal text-muted-soft">· {platformsLabel(sc.platforms || '')}</span>
                    </div>
                    <div className="mt-0.5 text-[12px] text-muted">{sc.description}</div>
                  </div>
                </label>
              ))}
            </div>

            <div>
              <label className="mb-1 block text-xs text-muted">附加临时 Shell 脚本（可选）</label>
              <textarea
                rows={4}
                disabled={running}
                value={customScript}
                onChange={(e) => setCustomScript(e.target.value)}
                placeholder={isDarwin(host) ? '# 例如：pmset -a sleep 0  （禁止休眠）' : '# 例如：ufw allow 80,443/tcp'}
                className="w-full rounded-lg border border-hairline bg-surface p-2.5 font-mono text-xs text-ink focus:border-hairline-strong focus:outline-none"
              />
            </div>

            <div className="flex gap-2">
              <button
                disabled={running || (selected.length === 0 && !customScript.trim())}
                onClick={runInit}
                className="ui-btn ui-btn-primary"
              >
                {running ? <Loader2 className="h-4 w-4 animate-spin" /> : <Play className="h-4 w-4" />}
                {running ? '后台执行中...' : `开始执行初始化 (${selected.length} 项)`}
              </button>
              {running && (
                <button
                  onClick={cancelCurrent}
                  className="flex items-center gap-1 rounded-lg border border-hairline bg-tone-error-soft px-3 py-2 text-xs text-tone-error hover:opacity-90/25"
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
    </ModalShell>
  )
}
