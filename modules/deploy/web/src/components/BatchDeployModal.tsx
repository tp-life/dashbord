/** 发布控制台只负责选择参数与显示当前任务，提交和断线核对由部署模块统一处理。 */
import { environmentLabel, needsEnvironmentReview } from '../environments'
import { ArchiveRunField } from './ArchiveRunField'
import { useDeploySubmission } from '../deploySubmission'
import { checkedArtifacts } from '../deliveryImpact'
import { useEffect, useRef, useState } from 'react'
import { CheckCircle2, Layers, Loader2, Minimize2, MinusCircle, Rocket, Square, X, XCircle } from 'lucide-react'
import { api } from '../runtime'
import { useEscape } from '../runtime'
import type { Artifact, Deployment, DeployTask, Project } from '../runtime'
import { ModalShell } from '../runtime'

interface Props {
  project: Project | null
  instances: Deployment[]
  deployTasks: DeployTask[]
  autoStart?: boolean
  onTasksChange: () => void
  onClose: () => void
  onFinished: () => void
}

/** 接收 Props（目标、可用任务和刷新回调），返回发布弹窗或空节点。提交失败、失联由弹窗内提示。 */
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
  const [strategy, setStrategy] = useState<'serial' | 'rolling' | 'parallel' | 'canary'>('rolling')
  const [limit, setLimit] = useState(1)
  const [observe, setObserve] = useState('0')
  const [canary, setCanary] = useState('')
  const canaryRequired = strategy === 'canary'
  const seconds = Number(observe)
  const invalidWindow = !observe.trim() || !Number.isInteger(seconds) || seconds < (canaryRequired ? 5 : 0) || seconds > 600
  const missingCanary = canaryRequired && (selectedIds.length < 2 || !selectedIds.includes(canary))
  const [incremental, setIncremental] = useState(true)
  const [mode, setMode] = useState<'build' | 'skip_build' | 'artifact' | 'config_sync'>('build')
  const [artifacts, setArtifacts] = useState<Artifact[]>([])
  const [archiveError, setArchiveError] = useState('')
  const [ciRun, setCIRun] = useState('')
  const [artifactId, setArtifactId] = useState('')
  const [notes, setNotes] = useState('')

  const [filterDepId, setFilterDepId] = useState<string>('all')
  const { submit, follow, activeTaskId, running, blocked, notice, logs, statusMap, summary } = useDeploySubmission(project?.id, {
    accepted: onTasksChange,
    /** 无参数，无返回值和错误。批量终态需要刷新实例与后台任务，便于检查部分完成的目标。 */
    finished() {
      onTasksChange()
      onFinished()
    },
  })
  const endRef = useRef<HTMLDivElement | null>(null)

  useEscape(Boolean(project), onClose)

  useEffect(() => {
    if (!project) return
    const ids = instances.map((d) => d.id)
    setSelectedIds(ids)
    setStrategy('rolling')
    setLimit(1)
    setObserve('0')
    setCanary('')
    setFilterDepId('all')
    setIncremental(true)
    setMode(project.service_type === 'legacy' ? 'config_sync' : project.build_command?.trim() ? 'build' : 'skip_build')
    // 切换实例或项目时丢弃旧归档及运行号。迟到的列表不能为另一处发布自动选包。
    const request = new AbortController()
    setCIRun('')
    setArtifacts([])
    setArchiveError('')
    setArtifactId('')
    api<Artifact[]>(`/api/projects/${project.id}/artifacts`, { signal: request.signal })
      .then((list) => {
        if (request.signal.aborted) return
        setArtifacts(checkedArtifacts(project.id, list))
        if (list.length > 0) setArtifactId(list[0].id)
      })
      .catch(() => {
        if (!request.signal.aborted) setArchiveError('无法核对本项目的归档列表，如需分发已有包，请重新打开发布窗口。')
      })

    const existing = deployTasks.find((t) => t.status === 'running' && t.kind === 'batch' && t.project_id === project.id)
    if (existing) {
      follow(existing.id)
    } else {
      // 整批核对后再开始，不能悄悄删去需确认的目标，导致滚动发布只执行一部分。
      if (autoStart && ids.length > 0 && instances.every(d => !needsEnvironmentReview(d))) {
        startBatch(ids, 'rolling', project.service_type === 'legacy' ? 'config_sync' : project.build_command?.trim() ? 'build' : 'skip_build', '', 1, 0)
      }
    }
    return () => request.abort()
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [project?.id, autoStart])

  useEffect(() => {
    endRef.current?.scrollIntoView({ behavior: 'smooth' })
  }, [logs])

  if (!project) return null

  const toggleSelect = (id: string) => {
    setSelectedIds((prev) => (prev.includes(id) ? prev.filter((x) => x !== id) : [...prev, id]))
  }

  /**
   * 接收 ids（string[]，实例选择）、strat（分批策略）、
   * runMode（发布模式）、chosenArtId（string，产物标识）、max（number，切换上限）和 windowSeconds（number，观察秒数）。返回 Promise<void>，目标缺失或请求失败时保留选择。
   */
  const startBatch = async (
    ids = selectedIds,
    strat = strategy,
    runMode = mode,
    chosenArtId = artifactId,
    max = limit,
    windowSeconds = seconds,
  ) => {
    // 空编号代表从头构建。已有包模式缺少选择时不能隐式改成执行构建命令。
    if (ids.length === 0 || (runMode === 'artifact' && !chosenArtId)) return
    // 仅提交选中实例的版本。清单缺项由服务端拒绝，不能让部分选择静默回退到当前版本。
    const versions: Record<string, string> = Object.create(null)
    const selection = new Set(ids)
    const targets = instances.filter(instance => selection.has(instance.id))
    for (const instance of targets) versions[instance.id] = instance.updated_at
    const archive = runMode === 'artifact' ? artifacts.find(item => item.id === chosenArtId) : undefined
    await submit({
      kind: 'batch',
      project_id: project.id,
      deployment_ids: ids,
      expected_versions: versions,
      strategy: strat,
      stop_on_error: true,
      rollout: {
        max_unavailable: strat === 'serial' ? 1 : max,
        observe_seconds: windowSeconds,
        canary_id: strat === 'canary' ? canary : undefined,
      },
      action: runMode === 'config_sync' ? 'config_sync' : 'deploy',
      build_now: runMode === 'build' || runMode === 'skip_build',
      skip_build: runMode === 'skip_build',
      incremental,
      artifact_id: runMode === 'artifact' ? chosenArtId : '',
      artifact_sha256: archive?.sha256,
      ci_run: runMode === 'artifact' && ciRun ? ciRun : undefined,
      notes: notes.trim(),
    }, targets, archive)
  }

  /** 无参数，返回 Promise<void>。只中止已知正在运行的任务，请求失败时仍以后台状态为准。 */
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
            {running && activeTaskId && (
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

        {notice}
        {/* 批次设置独立滚动，避免小窗口里确认按钮或日志被挤出视口。 */}
        <div className="max-h-[45vh] shrink space-y-3 overflow-y-auto border-b border-hairline-soft bg-surface px-5 py-4 text-xs">
          <div>
            <div className="mb-1.5 flex items-center justify-between">
              <span className="font-medium text-body">选择发布实例（同一架构仅构建一次并复用产物 · 支持后台脱离运行）</span>
              <div className="flex gap-2 text-[12px]">
                <button
                  type="button"
                  disabled={blocked}
                  onClick={() => setSelectedIds(instances.map((d) => d.id))}
                  className="text-tone-info hover:underline disabled:opacity-40"
                >
                  全选
                </button>
                <button
                  type="button"
                  disabled={blocked}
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
                    disabled={blocked}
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
                    {(st === 'running' || st === 'observing') ? (
                      <Loader2 className="h-3 w-3 animate-spin text-tone-info" />
                    ) : st === 'success' ? (
                      <CheckCircle2 className="h-3 w-3 text-tone-ok" />
                    ) : st === 'failed' ? (
                      <XCircle className="h-3 w-3 text-tone-error" />
                    ) : (st === 'skipped' || st === 'unverified') ? (
                      <MinusCircle className="h-3 w-3 text-tone-warn" />
                    ) : (
                      <input type="checkbox" readOnly checked={checked} className="pointer-events-none" />
                    )}
                    <span className="font-medium">{d.host_name}</span>
                    {st && <span title={statusMap[d.id]?.message}>
                      {({ queued: '排队中', running: '执行中', observing: '观察中', success: '成功', failed: '失败', unverified: '待核实', skipped: '未开始' } as Record<string, string>)[st] || st}
                    </span>}
                    {d.instance_name && (
                      <span className="rounded bg-surface-strong px-1.5 py-0.5 font-mono text-[11px] text-tone-warn">
                        {d.instance_name}
                      </span>
                    )}
                    <span className="break-all text-xs">{environmentLabel(d)}</span>
                    <span className="font-mono text-[11px] opacity-70">{d.process_mode}</span>
                  </button>
                )
              })}
            </div>
          </div>

          <div className="flex flex-wrap items-end gap-3">
            {strategy !== 'serial' && (
              <label>每批最多切换
                <select className="ui-select ml-1 w-auto" disabled={blocked} value={limit} onChange={event => setLimit(Number(event.target.value))}>
                  {[1, 2, 3, 4].map(n => <option key={n} value={n}>{n} 台</option>)}
                </select>
              </label>
            )}
            {canaryRequired && (
              <label>首发实例
                <select className="ui-select ml-1 w-auto" disabled={blocked} value={selectedIds.includes(canary) ? canary : ''} onChange={event => setCanary(event.target.value)}>
                  <option value="">请选择</option>
                  {instances.filter(d => selectedIds.includes(d.id)).map(d => (
                    <option key={d.id} value={d.id}>{d.host_name} · {d.instance_name || d.id}</option>
                  ))}
                </select>
              </label>
            )}
            <label>每批观察（秒）
              <input className="ui-input ml-1 w-20" type="number" min={canaryRequired ? 5 : 0} max={600}
                disabled={blocked} value={observe} onChange={event => setObserve(event.target.value)} />
            </label>
            <span className="text-muted">任一失败或待核实即停止后续批次。{seconds > 0 && '所有目标须配置 HTTP 或 TCP 健康检查。'}</span>
            {missingCanary && <span className="text-tone-warn">请选至少两台实例并指定首发实例。</span>}
            {invalidWindow && <span className="text-tone-warn">观察时长须为 {canaryRequired ? 5 : 0} 至 600 的整数。</span>}
          </div>

          <div className="grid grid-cols-1 items-end gap-3 sm:grid-cols-12">
            <div className="sm:col-span-3">
              <label className="ui-label">发布模式</label>
              <select
                disabled={blocked}
                value={mode}
                onChange={(e) => setMode(e.target.value as any)}
                className="ui-select"
              >
                <option value="build">统一构建并分发全部实例</option>
                <option value="skip_build">免构建直接上传本地文件 / 目录</option>
                {artifacts.length > 0 && <option value="artifact">分发已有本地产物包</option>}
                <option value="config_sync">仅同步环境变量 / 配置并重启</option>
              </select>
              {archiveError && <p role="alert" className="text-xs text-tone-warn">{archiveError}</p>}
            </div>
            <div className="sm:col-span-3">
              <label className="ui-label">发布策略</label>
              <select
                disabled={blocked}
                value={strategy}
                onChange={event => {
                  // 切换策略时清空首发实例，避免沿用上一次选择。调整后的上限和观察时长仍须在预览核对。
                  const next = event.target.value as typeof strategy
                  setStrategy(next)
                  setLimit(next === 'parallel' ? 4 : 1)
                  setCanary('')
                  setObserve(next === 'canary' ? '15' : '0')
                }}
                className="ui-select"
              >
                <option value="serial">串行 · 逐台发布</option>
                <option value="rolling">滚动 · 按批替换</option>
                <option value="parallel">有限并行 · 最多四台</option>
                <option value="canary">金丝雀 · 指定首发实例</option>
              </select>
            </div>
            {mode === 'artifact' ? (
              <div className="sm:col-span-3">
                <label className="ui-label">选择产物版本</label>
                <select
                  disabled={blocked}
                  value={artifactId}
                  onChange={(e) => { setArtifactId(e.target.value); setCIRun('') }}
                  className="ui-select font-mono"
                >
                  {artifacts.map((a) => (
                    <option key={a.id} value={a.id}>
                      {a.version} ({a.arch}) · {a.sha256?.slice(0, 12) || "缺少摘要"}
                    </option>
                  ))}
                </select>
                <ArchiveRunField value={ciRun} change={setCIRun} disabled={blocked}
                  commit={artifacts.find(item => item.id === artifactId)?.git_commit} />
              </div>
            ) : (
              <div className="sm:col-span-3">
                <label className="ui-label">发布备注（可选）</label>
                <input
                  disabled={blocked}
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
                    disabled={blocked}
                    checked={incremental}
                    onChange={(e) => setIncremental(e.target.checked)}
                    className=""
                  />
                  增量复用
                </label>
              )}
              <button
                type="button"
                disabled={blocked || selectedIds.length === 0 || invalidWindow || missingCanary || (mode === 'artifact' && !artifactId)}
                onClick={() => startBatch()}
                className="ui-btn ui-btn-primary"
              >
                {running ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Rocket className="h-3.5 w-3.5" />}
                预览批量发布 ({selectedIds.length})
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
