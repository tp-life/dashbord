import { useEffect, useRef, useState } from 'react'
import { CheckCircle2, Layers, Loader2, Minimize2, MinusCircle, Rocket, Square, X, XCircle } from 'lucide-react'
import { api, wsUrl } from '../../../api'
import { useEscape } from '../../../hooks/useEscape'
import type { Artifact, DeployInstanceState, DeployLogEntry, Deployment, DeployTask, Project } from '../../../types'
import { ModalShell } from '../../../ui/modal'

interface Props {
  project: Project | null
  instances: Deployment[]
  deployTasks: DeployTask[]
  autoStart?: boolean
  onTasksChange: () => void
  onClose: () => void
  onFinished: () => void
}

export function BatchDeployModal({
  project,
  instances,
  deployTasks,
  autoStart = false,
  onTasksChange,
  onClose,
  onFinished,
}: Props) {
  const [selectedIds, setSelectedIds] = useState<string[]>([])
  const [strategy, setStrategy] = useState<'rolling' | 'parallel'>('rolling')
  const [stopOnError, setStopOnError] = useState(true)
  const [incremental, setIncremental] = useState(false)
  const [mode, setMode] = useState<'build' | 'skip_build' | 'artifact' | 'config_sync'>('build')
  const [artifacts, setArtifacts] = useState<Artifact[]>([])
  const [artifactId, setArtifactId] = useState('')
  const [notes, setNotes] = useState('')

  const [activeTaskId, setActiveTaskId] = useState('')
  const [running, setRunning] = useState(false)
  const [statusMap, setStatusMap] = useState<Record<string, DeployInstanceState>>({})
  const [logs, setLogs] = useState<DeployLogEntry[]>([])
  const [filterDepId, setFilterDepId] = useState<string>('all')
  const [summary, setSummary] = useState<{ text: string; hasFail: boolean } | null>(null)
  const wsRef = useRef<WebSocket | null>(null)
  const endRef = useRef<HTMLDivElement | null>(null)

  useEscape(Boolean(project), onClose)

  useEffect(() => {
    if (!project) return
    const ids = instances.map((d) => d.id)
    setSelectedIds(ids)
    setFilterDepId('all')
    setIncremental(false)
    setMode(project.service_type === 'legacy' ? 'config_sync' : project.build_command?.trim() ? 'build' : 'skip_build')
    api<Artifact[]>(`/api/projects/${project.id}/artifacts`)
      .then((list) => {
        setArtifacts(list)
        if (list.length > 0) setArtifactId(list[0].id)
      })
      .catch(() => setArtifacts([]))

    const existing = deployTasks.find((t) => t.status === 'running' && t.kind === 'batch' && t.project_id === project.id)
    if (existing) {
      setActiveTaskId(existing.id)
      setRunning(true)
      setSummary(null)
    } else {
      setActiveTaskId('')
      setStatusMap({})
      setLogs([])
      setSummary(null)
      setRunning(false)
      if (autoStart && ids.length > 0) {
        startBatch(ids, 'rolling', true, project.build_command?.trim() ? 'build' : 'skip_build', '')
      }
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [project?.id, autoStart])

  useEffect(() => {
    wsRef.current?.close()
    wsRef.current = null
    if (!activeTaskId) return

    let cancelled = false
    const ws = new WebSocket(wsUrl(`/api/deploy-tasks/${activeTaskId}/ws`))
    wsRef.current = ws

    ws.onmessage = (ev) => {
      if (cancelled) return
      try {
        const msg = JSON.parse(ev.data)
        if (msg.type === 'snapshot' && msg.task) {
          setLogs(msg.task.logs || [])
          setStatusMap(msg.task.instance_status || {})
          setRunning(msg.task.status === 'running')
          if (msg.task.status !== 'running' && msg.task.summary) {
            setSummary({ text: msg.task.summary, hasFail: msg.task.status !== 'success' })
          }
        } else if (msg.type === 'log' && msg.entry) {
          setLogs((prev) => [...prev, msg.entry])
        } else if (msg.type === 'instance_status' && msg.deployment_id && msg.state) {
          setStatusMap((prev) => ({ ...prev, [msg.deployment_id]: msg.state }))
        } else if (msg.type === 'done' || msg.type === 'error' || msg.type === 'cancelled') {
          setRunning(false)
          setSummary({
            text: msg.message || (msg.type === 'cancelled' ? '批量发布已中止' : '批量发布完成'),
            hasFail: msg.type !== 'done',
          })
          onTasksChange()
          onFinished()
        }
      } catch {
        // ignore
      }
    }
    return () => {
      cancelled = true
      ws.close()
    }
  }, [activeTaskId, onFinished, onTasksChange])

  useEffect(() => {
    endRef.current?.scrollIntoView({ behavior: 'smooth' })
  }, [logs])

  if (!project) return null

  const toggleSelect = (id: string) => {
    setSelectedIds((prev) => (prev.includes(id) ? prev.filter((x) => x !== id) : [...prev, id]))
  }

  const startBatch = async (
    ids = selectedIds,
    strat = strategy,
    stopErr = stopOnError,
    runMode = mode,
    chosenArtId = artifactId,
  ) => {
    if (ids.length === 0) return
    setRunning(true)
    setLogs([])
    setSummary(null)
    try {
      const created = await api<DeployTask>('/api/deploy-tasks', {
        method: 'POST',
        body: JSON.stringify({
          kind: 'batch',
          project_id: project.id,
          deployment_ids: ids,
          strategy: strat,
          stop_on_error: stopErr,
          action: runMode === 'config_sync' ? 'config_sync' : 'deploy',
          build_now: runMode === 'build' || runMode === 'skip_build',
          skip_build: runMode === 'skip_build',
          incremental,
          artifact_id: runMode === 'artifact' ? chosenArtId : '',
          notes: notes.trim(),
        }),
      })
      onTasksChange()
      setActiveTaskId(created.id)
    } catch (e: any) {
      setRunning(false)
      setSummary({ text: e.message, hasFail: true })
    }
  }

  const cancelBatch = async () => {
    if (!activeTaskId) return
    await api(`/api/deploy-tasks/${activeTaskId}/cancel`, { method: 'POST' }).catch(() => {})
    onTasksChange()
  }

  const visibleLogs = filterDepId === 'all' ? logs : logs.filter((l) => !l.deployment_id || l.deployment_id === filterDepId)

  return (
    <ModalShell>
      <div className="flex max-h-[90vh] w-full max-w-5xl flex-col overflow-hidden rounded-lg border border-hairline bg-canvas shadow-2xl">
        <div className="flex shrink-0 items-center justify-between gap-2 border-b border-hairline-soft px-5 py-3.5">
          <div className="flex min-w-0 items-center gap-2.5">
            <Layers className="h-4 w-4 shrink-0 text-tone-info" />
            <span className="truncate font-semibold text-ink">
              多实例批量发布 · {project.name}（共 {instances.length} 台实例）
            </span>
          </div>
          <div className="flex shrink-0 items-center gap-2">
            {running && (
              <>
                <button
                  type="button"
                  onClick={cancelBatch}
                  className="ui-btn h-7 px-2.5 text-[12px] !text-tone-error"
                >
                  <Square className="h-3 w-3" /> 中止发布
                </button>
                <button
                  type="button"
                  onClick={onClose}
                  className="ui-btn h-7 px-2.5 text-[12px]"
                  title="关闭弹窗并在后台继续执行，不会中断"
                >
                  <Minimize2 className="h-3 w-3" /> 后台继续运行
                </button>
              </>
            )}
            <button onClick={onClose} className="rounded-lg p-1 text-muted hover:bg-surface-strong hover:text-ink" aria-label="关闭">
              <X className="h-4 w-4" />
            </button>
          </div>
        </div>

        {/* Configuration Bar */}
        <div className="shrink-0 space-y-3 border-b border-hairline-soft bg-surface px-5 py-4 text-xs">
          <div>
            <div className="mb-1.5 flex items-center justify-between">
              <span className="font-medium text-body">选择发布实例（同一架构仅构建一次并复用产物 · 支持后台脱离运行）</span>
              <div className="flex gap-2 text-[12px]">
                <button
                  type="button"
                  disabled={running}
                  onClick={() => setSelectedIds(instances.map((d) => d.id))}
                  className="text-tone-info hover:underline disabled:opacity-40"
                >
                  全选
                </button>
                <button
                  type="button"
                  disabled={running}
                  onClick={() => setSelectedIds([])}
                  className="text-muted hover:underline disabled:opacity-40"
                >
                  清空
                </button>
              </div>
            </div>
            <div className="flex flex-wrap gap-2">
              {instances.map((d) => {
                const checked = selectedIds.includes(d.id)
                const st = statusMap[d.id]?.status
                return (
                  <button
                    key={d.id}
                    type="button"
                    disabled={running}
                    onClick={() => toggleSelect(d.id)}
                    className={`inline-flex items-center gap-2 rounded-lg border px-2.5 py-1.5 text-left transition ${
                      st === 'success'
                        ? 'border-hairline bg-tone-ok-soft text-tone-ok'
                        : st === 'failed'
                        ? 'border-hairline bg-tone-error-soft text-tone-error'
                        : st === 'skipped'
                        ? 'border-hairline bg-tone-warn-soft text-tone-warn'
                        : st === 'running'
                        ? 'border-hairline-strong bg-tone-info-soft text-tone-info'
                        : checked
                        ? 'border-hairline-strong/70 bg-tone-info-soft text-tone-info'
                        : 'border-hairline bg-canvas text-muted'
                    }`}
                  >
                    {st === 'running' ? (
                      <Loader2 className="h-3 w-3 animate-spin text-tone-info" />
                    ) : st === 'success' ? (
                      <CheckCircle2 className="h-3 w-3 text-tone-ok" />
                    ) : st === 'failed' ? (
                      <XCircle className="h-3 w-3 text-tone-error" />
                    ) : st === 'skipped' ? (
                      <MinusCircle className="h-3 w-3 text-tone-warn" />
                    ) : (
                      <input type="checkbox" readOnly checked={checked} className="pointer-events-none" />
                    )}
                    <span className="font-medium">{d.host_name}</span>
                    {d.instance_name && (
                      <span className="rounded bg-surface-strong px-1.5 py-0.5 font-mono text-[11px] text-tone-warn">
                        {d.instance_name}
                      </span>
                    )}
                    <span className="font-mono text-[11px] opacity-70">{d.process_mode}</span>
                  </button>
                )
              })}
            </div>
          </div>

          <div className="grid grid-cols-1 items-end gap-3 sm:grid-cols-12">
            <div className="sm:col-span-3">
              <label className="ui-label">发布模式</label>
              <select
                disabled={running}
                value={mode}
                onChange={(e) => setMode(e.target.value as any)}
                className="ui-select"
              >
                <option value="build">统一构建并分发全部实例</option>
                <option value="skip_build">免构建直接上传本地文件 / 目录</option>
                {artifacts.length > 0 && <option value="artifact">分发已有本地产物包</option>}
                <option value="config_sync">仅同步环境变量 / 配置并重启</option>
              </select>
            </div>
            <div className="sm:col-span-3">
              <label className="ui-label">发布策略</label>
              <select
                disabled={running}
                value={strategy}
                onChange={(e) => setStrategy(e.target.value as any)}
                className="ui-select"
              >
                <option value="rolling">滚动串行（逐台发布，更稳）</option>
                <option value="parallel">并行发布（同时推送，更快）</option>
              </select>
            </div>
            {mode === 'artifact' ? (
              <div className="sm:col-span-3">
                <label className="ui-label">选择产物版本</label>
                <select
                  disabled={running}
                  value={artifactId}
                  onChange={(e) => setArtifactId(e.target.value)}
                  className="ui-select font-mono"
                >
                  {artifacts.map((a) => (
                    <option key={a.id} value={a.id}>
                      {a.version} ({a.arch})
                    </option>
                  ))}
                </select>
              </div>
            ) : (
              <div className="sm:col-span-3">
                <label className="ui-label">发布备注（可选）</label>
                <input
                  disabled={running}
                  value={notes}
                  onChange={(e) => setNotes(e.target.value)}
                  placeholder="如：全量发版 v1.2"
                  className="ui-input"
                />
              </div>
            )}
            <div className="flex flex-wrap items-center justify-end gap-2 sm:col-span-3">
              {mode !== 'config_sync' && (
                <label
                  className="flex cursor-pointer items-center gap-1.5 whitespace-nowrap text-[12px] text-body"
                  title="默认全量重新上传；勾选后仅上传内容、修改时间或权限有变更的文件"
                >
                  <input
                    type="checkbox"
                    disabled={running}
                    checked={incremental}
                    onChange={(e) => setIncremental(e.target.checked)}
                    className=""
                  />
                  增量复用
                </label>
              )}
              {strategy === 'rolling' && (
                <label className="flex cursor-pointer items-center gap-1.5 whitespace-nowrap text-[12px] text-body">
                  <input
                    type="checkbox"
                    disabled={running}
                    checked={stopOnError}
                    onChange={(e) => setStopOnError(e.target.checked)}
                    className=""
                  />
                  遇错即停
                </label>
              )}
              <button
                type="button"
                disabled={running || selectedIds.length === 0}
                onClick={() => startBatch()}
                className="ui-btn ui-btn-primary"
              >
                {running ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Rocket className="h-3.5 w-3.5" />}
                开始批量发布 ({selectedIds.length})
              </button>
            </div>
          </div>
        </div>

        {/* Live Log Console */}
        <div className="flex min-h-0 flex-1 flex-col overflow-hidden ui-code">
          <div className="flex shrink-0 flex-wrap items-center justify-between gap-2 border-b border-hairline-soft px-4 py-2 text-xs">
            <div className="flex flex-wrap items-center gap-1.5">
              <button
                type="button"
                onClick={() => setFilterDepId('all')}
                className={`rounded px-2 py-0.5 text-[12px] ${
                  filterDepId === 'all' ? 'bg-primary text-white' : 'bg-surface-strong text-muted hover:text-ink'
                }`}
              >
                全部日志
              </button>
              {instances
                .filter((d) => selectedIds.includes(d.id))
                .map((d) => (
                  <button
                    key={d.id}
                    type="button"
                    onClick={() => setFilterDepId(d.id)}
                    className={`rounded px-2 py-0.5 text-[12px] ${
                      filterDepId === d.id ? 'bg-primary text-white' : 'bg-surface-strong text-muted hover:text-ink'
                    }`}
                  >
                    {d.host_name}
                    {d.instance_name ? `/${d.instance_name}` : ''}
                  </button>
                ))}
            </div>
            {summary && (
              <span className={`font-medium ${summary.hasFail ? 'text-tone-error' : 'text-tone-ok'}`}>{summary.text}</span>
            )}
          </div>
          <div className="min-h-[240px] flex-1 overflow-y-auto p-4 font-mono text-xs leading-relaxed">
            {visibleLogs.length === 0 ? (
              <div className="py-10 text-center text-muted-soft">点击「开始批量发布」，将按策略依次/并行推送到所选实例...</div>
            ) : (
              visibleLogs.map((l, idx) => (
                <div key={idx} className="mb-1 flex gap-2 whitespace-pre-wrap break-all">
                  <span className="shrink-0 text-muted-soft">{l.timestamp}</span>
                  {l.instance && (
                    <span className="shrink-0 rounded bg-surface-strong px-1.5 text-[11px] text-tone-warn">{l.instance}</span>
                  )}
                  <span
                    className={`shrink-0 rounded px-1.5 text-[11px] uppercase ${
                      l.stage === 'error'
                        ? 'bg-tone-error-soft text-tone-error'
                        : l.stage === 'done'
                        ? 'bg-tone-ok-soft text-tone-ok'
                        : 'bg-tone-info-soft text-tone-info'
                    }`}
                  >
                    {l.stage}
                  </span>
                  <span className={l.stage === 'error' ? 'text-tone-error' : l.stage === 'done' ? 'text-tone-ok' : 'text-ink'}>
                    {l.message}
                  </span>
                </div>
              ))
            )}
            <div ref={endRef} />
          </div>
        </div>
      </div>
    </ModalShell>
  )
}
