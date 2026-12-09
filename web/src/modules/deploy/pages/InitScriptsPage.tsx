import { useCallback, useEffect, useRef, useState } from 'react'
import { EXIT_MS } from '../../../shell/motion'
import {
  CheckCircle2,
  Edit2,
  Loader2,
  Pin,
  Play,
  Plus,
  Server,
  Square,
  TerminalSquare,
  Trash2,
  X,
  XCircle,
} from 'lucide-react'
import { api, formatTime, wsUrl } from '../../../api'
import type { ConfirmState } from '../../../components/ConfirmModal'
import { useFormGuard } from '../../../hooks/useFormGuard'
import { useLiveEvent } from '../../../shell/live'
import type { Host, InitLogEntry, InitScript, InitTask } from '../../../types'
import { Card, PageHeader, Pill, Segmented, Tag } from '../../../ui/kit'
import { Switch } from '../../../ui/forms'
import { OS_FAMILY_LABEL, platformsLabel, SCRIPT_PLATFORM_OPTIONS, scriptGroup, scriptMatchesHost, SCRIPT_GROUPS, splitPlatforms, type ScriptGroup } from '../platform'
import { ModalShell } from '../../../ui/modal'

interface Props {
  hosts: Host[]
  tasks: InitTask[]
  onTasksChange: () => void
  onHostsUpdated: () => void
  onRequestConfirm: (state: ConfirmState) => void
  onNotify: (msg: string, isError?: boolean) => void
}

export function InitScriptsPage({ hosts, tasks, onTasksChange, onHostsUpdated, onRequestConfirm, onNotify }: Props) {
  const [scripts, setScripts] = useState<InitScript[]>([])
  const [selectedHostIds, setSelectedHostIds] = useState<string[]>([])
  const [groupFilter, setGroupFilter] = useState<'all' | ScriptGroup>('all')
  const [selectedScriptIds, setSelectedScriptIds] = useState<string[]>([])
  const [starting, setStarting] = useState(false)

  // Active background task viewer (switching pages NEVER cancels backend tasks)
  const [activeTaskId, setActiveTaskId] = useState<string>('')
  const [activeLogs, setActiveLogs] = useState<InitLogEntry[]>([])
  const [activeTaskMeta, setActiveTaskMeta] = useState<InitTask | null>(null)
  const wsRef = useRef<WebSocket | null>(null)
  const logEndRef = useRef<HTMLDivElement | null>(null)

  // Script editor modal
  const [modalOpen, setModalOpen] = useState(false)
  const [editing, setEditing] = useState<InitScript | null>(null)
  const [name, setName] = useState('')
  const [description, setDescription] = useState('')
  const [script, setScript] = useState('')
  const [platforms, setPlatforms] = useState<string[]>([])
  const [pinnedToHostMenu, setPinnedToHostMenu] = useState(false)
  const [execMode, setExecMode] = useState<'task' | 'terminal'>('task')

  const scriptForm = useFormGuard(modalOpen, () => setModalOpen(false))

  const loadScripts = useCallback(() => {
    api<InitScript[]>('/api/init-scripts').then(setScripts).catch(() => {})
  }, [])

  useEffect(() => {
    loadScripts()
    onTasksChange()
  }, [loadScripts, onTasksChange])

  useLiveEvent((m) => {
    if (m.type === 'hosts.changed' || m.type === 'reset') {
      loadScripts()
    }
  })

  // Auto-select the first running task or newest task when tasks update
  useEffect(() => {
    if (tasks.length === 0) {
      setActiveTaskId('')
      setActiveLogs([])
      setActiveTaskMeta(null)
      return
    }
    if (!activeTaskId || !tasks.some((t) => t.id === activeTaskId)) {
      const firstRunning = tasks.find((t) => t.status === 'running')
      setActiveTaskId((firstRunning || tasks[0]).id)
    }
  }, [tasks, activeTaskId])

  // Subscribe to the active task's WebSocket stream (replays full history + live lines)
  // Closing WS on unmount only unsubscribes — backend keeps running!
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
          setActiveTaskMeta(msg.task)
          setActiveLogs(msg.task.logs || [])
        } else if (msg.type === 'log' && msg.entry) {
          setActiveLogs((prev) => [...prev, msg.entry])
        } else if (msg.type === 'done' || msg.type === 'error' || msg.type === 'cancelled') {
          if (msg.task) {
            setActiveTaskMeta(msg.task)
          }
          if (msg.message) {
            setActiveLogs((prev) => [
              ...prev,
              { timestamp: new Date().toTimeString().slice(0, 8), message: msg.message },
            ])
          }
          onTasksChange()
          if (msg.type === 'done') {
            onHostsUpdated()
          }
        }
      } catch {
        // ignore
      }
    }

    return () => {
      cancelled = true
      ws.close()
    }
  }, [activeTaskId, onTasksChange, onHostsUpdated])

  useEffect(() => {
    logEndRef.current?.scrollIntoView({ behavior: 'auto' })
  }, [activeLogs, activeTaskId])

  // Selected hosts must share one OS (Linux or macOS); the script list below then shows only the
  // scripts that fit every selected host ("通用" scripts fit all).
  const selectedHosts = hosts.filter((h) => selectedHostIds.includes(h.id))
  const hostOS = (h: Host) => OS_FAMILY_LABEL[h.os_family || ''] || '未探测系统'
  const osGroup = (h: Host) => (h.os_family === 'darwin' ? 'darwin' : 'linux')
  const selectedGroup = selectedHosts.length > 0 ? osGroup(selectedHosts[0]) : null
  const scriptMisfit = (sc: InitScript) => selectedHosts.filter((h) => !scriptMatchesHost(sc.platforms || '', h.os_family))

  // The families the list is filtered by. It switches after a short fade-out of the old list, then
  // the new list enters (staggered), so changing the machine selection reads as one transition.
  const familiesKey = Array.from(new Set(selectedHosts.map((h) => h.os_family || '?'))).sort().join(',')
  const [shownKey, setShownKey] = useState(familiesKey)
  const [leaving, setLeaving] = useState(false)
  useEffect(() => {
    if (familiesKey === shownKey) {
      // Switched back before the fade-out finished: cancel it, or the list stays invisible.
      setLeaving(false)
      return
    }
    setLeaving(true)
    const t = window.setTimeout(() => {
      setShownKey(familiesKey)
      setLeaving(false)
    }, EXIT_MS.fast)
    return () => window.clearTimeout(t)
  }, [familiesKey, shownKey])
  const shownFamilies = shownKey ? shownKey.split(',').map((f) => (f === '?' ? '' : f)) : []
  const fitsShown = (sc: InitScript) => shownFamilies.every((f) => scriptMatchesHost(sc.platforms || '', f))
  const visibleScripts = scripts.filter(fitsShown)
  const hiddenCount = scripts.length - visibleScripts.length

  // Drop ticked scripts that no longer fit the selected hosts.
  useEffect(() => {
    setSelectedScriptIds((prev) => {
      const next = prev.filter((id) => {
        const sc = scripts.find((x) => x.id === id)
        return !sc || selectedHosts.every((h) => scriptMatchesHost(sc.platforms || '', h.os_family))
      })
      return next.length === prev.length ? prev : next
    })
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [familiesKey, scripts])

  useEffect(() => {
    if (groupFilter !== 'all' && !visibleScripts.some((sc) => scriptGroup(sc.platforms || '') === groupFilter)) setGroupFilter('all')
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [shownKey, groupFilter, scripts])

  const toggleHost = (id: string) => {
    setSelectedHostIds((prev) => (prev.includes(id) ? prev.filter((x) => x !== id) : [...prev, id]))
  }

  const toggleScript = (id: string) => {
    setSelectedScriptIds((prev) => (prev.includes(id) ? prev.filter((x) => x !== id) : [...prev, id]))
  }

  const runOnSelectedHosts = async (scriptIdsToRun: string[]) => {
    if (selectedHostIds.length === 0) {
      onNotify('请先在上方选择至少一台目标机器', true)
      return
    }
    if (scriptIdsToRun.length === 0) {
      onNotify('请先勾选要执行的初始化脚本', true)
      return
    }
    const bad = scripts.filter((sc) => scriptIdsToRun.includes(sc.id) && scriptMisfit(sc).length > 0)
    if (bad.length > 0) {
      onNotify(`「${bad[0].name}」不适用于所选机器 ${scriptMisfit(bad[0]).map((h) => `${h.name}（${hostOS(h)}）`).join('、')}`, true)
      return
    }
    setStarting(true)
    try {
      const created = await api<InitTask[]>('/api/init-tasks', {
        method: 'POST',
        body: JSON.stringify({
          host_ids: selectedHostIds,
          script_ids: scriptIdsToRun,
          custom_script: '',
        }),
      })
      onNotify(`已在后台启动 ${created.length} 台机器的初始化任务（可放心切换其他页面）`)
      onTasksChange()
      if (created.length > 0) {
        setActiveTaskId(created[0].id)
      }
    } catch (err: any) {
      onNotify(err.message, true)
    } finally {
      setStarting(false)
    }
  }

  const cancelTask = (task: InitTask) => {
    onRequestConfirm({
      title: `中止初始化任务 · ${task.host_name}`,
      description: `确定手动中止「${task.host_name}」正在后台运行的初始化脚本吗？`,
      confirmLabel: '立即中止',
      danger: true,
      onConfirm: async () => {
        try {
          await api(`/api/init-tasks/${task.id}/cancel`, { method: 'POST' })
          onNotify(`已发送中止指令给 ${task.host_name}`)
          onTasksChange()
        } catch (err: any) {
          onNotify(err.message, true)
        }
      },
    })
  }

  const clearFinished = async () => {
    try {
      await api('/api/init-tasks/clear', { method: 'POST' })
      onTasksChange()
    } catch (err: any) {
      onNotify(err.message, true)
    }
  }

  const openCreate = () => {
    setEditing(null)
    setName('')
    setDescription('')
    setScript('set -e\n# 在目标机器以 sudo root 权限执行（macOS 上调用 brew 需切回登录用户: sudo -u "$SUDO_USER" brew ...）\n')
    setPlatforms([])
    setPinnedToHostMenu(false)
    setExecMode('task')
    setModalOpen(true)
  }

  const openEdit = (sc: InitScript) => {
    setEditing(sc)
    setName(sc.name)
    setDescription(sc.description)
    setScript(sc.script)
    setPlatforms(splitPlatforms(sc.platforms || ''))
    setPinnedToHostMenu(Boolean(sc.pinned_to_host_menu))
    setExecMode(sc.exec_mode === 'terminal' ? 'terminal' : 'task')
    setModalOpen(true)
  }

  const togglePin = async (sc: InitScript) => {
    try {
      const next = !sc.pinned_to_host_menu
      await api(`/api/init-scripts/${sc.id}/quick`, {
        method: 'PATCH',
        body: JSON.stringify({
          pinned_to_host_menu: next,
          exec_mode: sc.exec_mode || 'task',
        }),
      })
      onNotify(next ? `已将「${sc.name}」钉选到机器快捷菜单` : `已取消「${sc.name}」的快捷菜单钉选`)
      loadScripts()
    } catch (err: any) {
      onNotify(err.message, true)
    }
  }

  const save = async (e: React.FormEvent) => {
    e.preventDefault()
    try {
      const payload = {
        name,
        description,
        script,
        platforms: platforms.join(','),
        pinned_to_host_menu: pinnedToHostMenu,
        exec_mode: execMode,
        sort_order: editing?.sort_order ?? 0,
      }
      if (editing) {
        await api(`/api/init-scripts/${editing.id}`, {
          method: 'PUT',
          body: JSON.stringify(payload),
        })
        onNotify('初始化脚本已更新')
      } else {
        await api('/api/init-scripts', {
          method: 'POST',
          body: JSON.stringify(payload),
        })
        onNotify('已添加自定义初始化脚本')
      }
      setModalOpen(false)
      loadScripts()
    } catch (err: any) {
      onNotify(err.message, true)
    }
  }

  const remove = (sc: InitScript) => {
    onRequestConfirm({
      title: `删除脚本 · ${sc.name}`,
      description: `确定删除自定义初始化脚本「${sc.name}」吗？`,
      confirmLabel: '确认删除',
      danger: true,
      onConfirm: async () => {
        await api(`/api/init-scripts/${sc.id}`, { method: 'DELETE' })
        onNotify('已删除脚本')
        loadScripts()
      },
    })
  }

  const activeTask = tasks.find((t) => t.id === activeTaskId) || activeTaskMeta
  const runningCount = tasks.filter((t) => t.status === 'running').length
  const hasFinished = tasks.some((t) => t.status !== 'running')

  const renderScriptCard = (sc: InitScript) => {
    const checked = selectedScriptIds.includes(sc.id)
    const misfit = scriptMisfit(sc)
    const blocked = misfit.length > 0
    const blockedTip = blocked ? `不适用于已选机器：${misfit.map((h) => `${h.name}（${hostOS(h)}）`).join('、')}` : undefined
    return (
      <div
        key={sc.id}
        title={blockedTip}
        className={`ui-card flex w-full flex-col overflow-hidden transition ${
          checked ? '!border-primary ring-1 ring-primary/30' : ''
        } ${blocked && !checked ? 'opacity-50' : ''}`}
      >
        <div className="flex flex-1 items-start justify-between gap-3 border-b border-hairline-soft p-4">
          <label className={`flex min-w-0 flex-1 items-start gap-2.5 ${blocked && !checked ? 'cursor-not-allowed' : 'cursor-pointer'}`}>
            <input
              type="checkbox"
              checked={checked}
              disabled={blocked && !checked}
              onChange={() => toggleScript(sc.id)}
              className="mt-1 shrink-0 disabled:cursor-not-allowed"
            />
            <div className="min-w-0 flex-1">
              <div className="flex items-center gap-1.5">
                <TerminalSquare className="h-4 w-4 shrink-0 text-muted" />
                <span className="truncate font-medium text-ink" title={sc.name}>
                  {sc.name}
                </span>
                <Tag>{sc.category === 'builtin' ? '内置模板' : '自定义'}</Tag>
                <Tag>{platformsLabel(sc.platforms || '')}</Tag>
                {sc.pinned_to_host_menu && (
                  <Pill tone="info" title={`已钉选到机器快捷菜单（${sc.exec_mode === 'terminal' ? '发送至终端' : '后台任务'}）`}>
                    <Pin className="h-3 w-3" /> 快捷 · {sc.exec_mode === 'terminal' ? '终端' : '后台'}
                  </Pill>
                )}
              </div>
              <p className="mt-1.5 line-clamp-2 min-h-[2.5rem] text-[13px] leading-relaxed text-muted" title={sc.description}>
                {sc.description}
              </p>
            </div>
          </label>
          <div className="flex shrink-0 items-center gap-1">
            <button
              disabled={starting || selectedHostIds.length === 0 || blocked}
              onClick={() => runOnSelectedHosts([sc.id])}
              className="ui-btn h-8"
              title={blockedTip || '直接在上方所选机器后台执行此脚本'}
            >
              <Play className="h-3 w-3" /> 执行
            </button>
            <button
              onClick={() => togglePin(sc)}
              title={sc.pinned_to_host_menu ? '取消钉选到机器快捷菜单' : '钉选到机器快捷菜单'}
              aria-label={sc.pinned_to_host_menu ? '取消钉选' : '钉选到机器快捷菜单'}
              className={`ui-icon-btn ${sc.pinned_to_host_menu ? '!text-primary' : ''}`}
            >
              <Pin className="h-3.5 w-3.5" />
            </button>
            <button
              onClick={() => openEdit(sc)}
              title="编辑脚本"
              aria-label="编辑脚本"
              className="ui-icon-btn"
            >
              <Edit2 className="h-3.5 w-3.5" />
            </button>
            {sc.category === 'custom' && (
              <button
                onClick={() => remove(sc)}
                title="删除脚本"
                aria-label="删除脚本"
                className="ui-icon-btn hover:!text-tone-error"
              >
                <Trash2 className="h-3.5 w-3.5" />
              </button>
            )}
          </div>
        </div>
        <pre className="h-44 shrink-0 overflow-auto bg-surface p-4 font-mono text-[12px] leading-relaxed text-body">
          {sc.script}
        </pre>
      </div>
    )
  }

  return (
    <div className="space-y-6">
      <PageHeader
        title="初始化脚本"
        description="面向 Linux 与 macOS 的初始化脚本库，每个脚本标注适用系统，执行前会校验与目标机器是否匹配。脚本在后台执行，切换页面或刷新浏览器都不会中断，随时回来查看完整日志。"
        actions={
          <button onClick={openCreate} className="ui-btn ui-btn-lg">
            <Plus className="h-4 w-4" /> 新增脚本
          </button>
        }
      />

      {/* Direct Host Selector & Batch Execute Bar */}
      <Card
        title="目标机器"
        description="可多选同一系统的机器（Linux 与 macOS 不能混选）；下方只显示适用于所选机器的脚本。脚本在每台机器上并发、后台运行。"
        actions={
          <button
            disabled={starting || selectedHostIds.length === 0 || selectedScriptIds.length === 0}
            onClick={() => runOnSelectedHosts(selectedScriptIds)}
            className="ui-btn ui-btn-primary"
          >
            {starting ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Play className="h-3.5 w-3.5" />}
            执行已勾选脚本（{selectedScriptIds.length} 个脚本 × {selectedHostIds.length} 台机器）
          </button>
        }
      >

        {hosts.length === 0 ? (
          <div className="text-[13px] text-muted">暂无机器，请先在「项目 · 机器」中添加目标服务器。</div>
        ) : (
          <div className="flex flex-wrap gap-2">
            {hosts.map((h) => {
              const checked = selectedHostIds.includes(h.id)
              const hostRunning = tasks.some((t) => t.host_id === h.id && t.status === 'running')
              const blocked = !checked && selectedGroup !== null && osGroup(h) !== selectedGroup
              return (
                <button
                  type="button"
                  key={h.id}
                  onClick={() => toggleHost(h.id)}
                  disabled={blocked}
                  aria-pressed={checked}
                  title={blocked ? `已选择 ${selectedGroup === 'darwin' ? 'macOS' : 'Linux'} 机器，不能同时选择 ${hostOS(h)} 机器` : undefined}
                  className={`flex h-9 items-center gap-2 rounded-md border px-3 text-[13px] transition-[color,background-color,border-color,opacity] duration-[var(--duration-base)] ease-[var(--ease-standard)] disabled:cursor-not-allowed disabled:opacity-40 ${
                    checked ? 'border-primary bg-primary-soft text-primary-ink' : 'border-hairline bg-canvas text-body hover:border-hairline-strong'
                  }`}
                >
                  {hostRunning ? (
                    <Loader2 className="h-3 w-3 animate-spin text-tone-info" />
                  ) : (
                    <span
                      className={`h-2 w-2 rounded-full ${
                        h.status === 'online' ? 'bg-tone-ok' : h.status === 'offline' ? 'bg-tone-error' : 'bg-tone-muted'
                      }`}
                    />
                  )}
                  <span className="font-medium">{h.name}</span>
                  <span className="font-mono text-[12px] text-muted">{h.host}</span>
                  <span className="rounded bg-surface-strong px-1.5 text-[11px] text-muted">{hostOS(h)}</span>
                </button>
              )
            })}
          </div>
        )}
      </Card>

      {/* Persistent Background Task Console */}
      {tasks.length > 0 && (
        <div className="ui-card overflow-hidden">
          <div className="flex flex-wrap items-center justify-between gap-2 border-b border-hairline-soft bg-canvas px-4 py-2.5">
            <div className="flex flex-wrap items-center gap-2">
              <span className="text-sm font-semibold text-ink">
                后台任务 {runningCount > 0 ? `(${runningCount} 运行中)` : ''}
              </span>
              {tasks.map((t) => (
                <button
                  key={t.id}
                  onClick={() => setActiveTaskId(t.id)}
                  className={`flex items-center gap-1.5 rounded-md px-2.5 py-1 text-xs font-medium transition ${
                    activeTaskId === t.id ? 'bg-surface-strong text-ink' : 'text-muted hover:bg-surface hover:text-ink'
                  }`}
                >
                  {t.status === 'running' && <Loader2 className="h-3 w-3 animate-spin text-tone-info" />}
                  {t.status === 'success' && <CheckCircle2 className="h-3 w-3 text-tone-ok" />}
                  {(t.status === 'error' || t.status === 'cancelled') && <XCircle className="h-3 w-3 text-tone-error" />}
                  <span>{t.host_name}</span>
                  <span className="font-mono text-[11px] opacity-60">
                    {new Date(t.started_at).toTimeString().slice(0, 5)}
                  </span>
                </button>
              ))}
            </div>
            <div className="flex items-center gap-2">
              {activeTask && activeTask.status === 'running' && (
                <button
                  onClick={() => cancelTask(activeTask)}
                  className="ui-btn h-7 px-2.5 text-[12px] !text-tone-error"
                >
                  <Square className="h-3 w-3" /> 中止此任务
                </button>
              )}
              {hasFinished && (
                <button
                  onClick={clearFinished}
                  className="ui-btn ui-btn-ghost h-7 px-2 text-[12px]"
                >
                  清理已结束
                </button>
              )}
            </div>
          </div>

          {activeTask && (
            <div className="flex flex-wrap items-center justify-between gap-2 border-b border-hairline-soft bg-surface px-4 py-1.5 text-[12px] text-muted">
              <div className="flex flex-wrap items-center gap-2">
                <span className="font-mono text-body">
                  {activeTask.host_name} ({activeTask.host_addr})
                </span>
                <span>·</span>
                <span>脚本：{activeTask.script_names?.join(' / ')}</span>
              </div>
              <div className="flex items-center gap-3">
                <span>开始：{formatTime(activeTask.started_at)}</span>
                {activeTask.status === 'running' && (
                  <Pill tone="ok" dot>
                    后台运行中 · 切页不中断
                  </Pill>
                )}
              </div>
            </div>
          )}

          <div className="max-h-72 overflow-y-auto bg-surface p-4 font-mono text-[12px] leading-relaxed text-body">
            {activeLogs.map((entry, i) => (
              <div
                key={i}
                className={`whitespace-pre-wrap break-all py-0.5 ${
                  entry.message.startsWith('[ERROR]') || entry.message.startsWith('[已中止]')
                    ? 'text-tone-error'
                    : entry.message.startsWith('>>>')
                    ? 'text-tone-ok'
                    : ''
                }`}
              >
                <span className="mr-2 text-muted">[{entry.timestamp}]</span>
                {entry.message}
              </div>
            ))}
            <div ref={logEndRef} />
          </div>
        </div>
      )}

      {/* Scripts that fit the selected machines, grouped by target system */}
      <div className="space-y-6">
        <div className="flex flex-wrap items-center gap-3">
          <Segmented<'all' | ScriptGroup>
            value={groupFilter}
            onChange={setGroupFilter}
            options={[
              { value: 'all', label: '全部', count: visibleScripts.length },
              ...SCRIPT_GROUPS.filter((g) => visibleScripts.some((sc) => scriptGroup(sc.platforms || '') === g.id)).map((g) => ({
                value: g.id,
                label: g.label,
                count: visibleScripts.filter((sc) => scriptGroup(sc.platforms || '') === g.id).length,
              })),
            ]}
          />
          {selectedHosts.length > 0 && (
            <span key={familiesKey} className="ui-enter-x text-[12px] text-muted">
              适用于所选 {Array.from(new Set(selectedHosts.map(hostOS))).join(' / ')} 机器
              {hiddenCount > 0 && <span className="text-muted-soft"> · 已隐藏 {hiddenCount} 个其他系统的脚本</span>}
            </span>
          )}
        </div>
        <div key={shownKey} className={`space-y-6 ${leaving ? 'ui-leave' : ''}`}>
          {SCRIPT_GROUPS.filter((g) => groupFilter === 'all' || groupFilter === g.id).map((g, gi) => {
            const list = visibleScripts.filter((sc) => scriptGroup(sc.platforms || '') === g.id)
            if (list.length === 0) return null
            return (
              <section key={g.id} className="space-y-3">
                <div className="ui-enter-x flex items-baseline gap-2" style={{ animationDelay: `${gi * 40}ms` }}>
                  <h3 className="text-[13px] font-semibold text-ink">{g.label}</h3>
                  <span className="font-mono text-[11px] text-muted">{list.length}</span>
                  <span className="text-[12px] text-muted">{g.hint}</span>
                </div>
                <div className="ui-stagger grid grid-cols-1 items-stretch gap-4 lg:grid-cols-2">
                  {list.map((sc, i) => (
                    <div key={sc.id} className="flex" style={{ ['--i' as any]: Math.min(i, 8) }}>
                      {renderScriptCard(sc)}
                    </div>
                  ))}
                </div>
              </section>
            )
          })}
          {visibleScripts.length === 0 && <div className="ui-enter py-10 text-center text-[13px] text-muted">没有适用于所选机器系统的脚本</div>}
        </div>
      </div>

      {modalOpen && (
        <ModalShell overlayProps={scriptForm.formProps}>
          <form onSubmit={save} className="w-full max-w-2xl overflow-hidden rounded-lg border border-hairline bg-canvas shadow-2xl">
            <div className="flex items-center justify-between border-b border-hairline-soft px-5 py-3.5">
              <span className="font-semibold text-ink">{editing ? '编辑初始化脚本' : '新增自定义初始化脚本'}</span>
              <button type="button" onClick={() => setModalOpen(false)} className="text-muted hover:text-ink" aria-label="关闭">
                <X className="h-4 w-4" />
              </button>
            </div>
            <div className="space-y-3.5 p-5 text-xs">
              <div>
                <label className="ui-label">脚本名称 *</label>
                <input
                  required
                  value={name}
                  onChange={(e) => setName(e.target.value)}
                  className="ui-input"
                />
              </div>
              <div>
                <label className="ui-label">说明</label>
                <input
                  value={description}
                  onChange={(e) => setDescription(e.target.value)}
                  className="ui-input"
                />
              </div>
              <div>
                <label className="ui-label">适用系统（都不勾选 = 通用，任何机器都可执行）</label>
                <div className="flex flex-wrap gap-3 pt-1">
                  {SCRIPT_PLATFORM_OPTIONS.map((opt) => (
                    <label key={opt.value} className="flex cursor-pointer items-center gap-1.5 text-body">
                      <input
                        type="checkbox"
                        checked={platforms.includes(opt.value)}
                        onChange={() =>
                          setPlatforms((prev) => (prev.includes(opt.value) ? prev.filter((p) => p !== opt.value) : [...prev, opt.value]))
                        }
                      />
                      {opt.label}
                    </label>
                  ))}
                </div>
              </div>
              <div className="grid grid-cols-1 gap-3 rounded-lg border border-hairline-soft bg-surface p-3 sm:grid-cols-2">
                <div className="flex items-center justify-between gap-3">
                  <div>
                    <div className="text-[12.5px] font-medium text-ink">钉选到机器快捷菜单</div>
                    <div className="mt-0.5 text-[11.5px] text-muted">开启后可在机器列表行菜单一键触发</div>
                  </div>
                  <Switch checked={pinnedToHostMenu} onChange={setPinnedToHostMenu} label="钉选到机器快捷菜单" />
                </div>
                <div className="flex items-center justify-between gap-3">
                  <div>
                    <div className="text-[12.5px] font-medium text-ink">执行方式</div>
                    <div className="mt-0.5 text-[11.5px] text-muted">从机器快捷菜单 / 工作台触发时的运行模式</div>
                  </div>
                  <Segmented<'task' | 'terminal'>
                    value={execMode}
                    onChange={setExecMode}
                    options={[
                      { value: 'task', label: '后台任务' },
                      { value: 'terminal', label: '发送至终端' },
                    ]}
                  />
                </div>
              </div>
              <div>
                <label className="ui-label">
                  {execMode === 'terminal' ? '脚本 / 命令内容（发送至交互终端执行）*' : 'Bash 脚本内容（将以 sudo 权限在后台执行）*'}
                </label>
                <textarea
                  required
                  rows={12}
                  value={script}
                  onChange={(e) => setScript(e.target.value)}
                  className="ui-textarea font-mono text-xs text-tone-ok"
                />
              </div>
            </div>
            <div className="flex justify-end gap-2 border-t border-hairline-soft bg-surface px-5 py-3">
              <button type="button" onClick={() => setModalOpen(false)} className="rounded-lg px-3.5 py-2 text-xs text-muted hover:bg-surface-strong">
                取消
              </button>
              <button type="submit" className="ui-btn ui-btn-primary">
                保存脚本
              </button>
            </div>
          </form>
        </ModalShell>
      )}
    </div>
  )
}
