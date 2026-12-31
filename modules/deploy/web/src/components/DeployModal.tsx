/** 发布控制台只负责选择参数与显示当前任务，提交和断线核对由部署模块统一处理。 */
import { environmentLabel, needsEnvironmentReview } from '../environments'
import { ArchiveRunField } from './ArchiveRunField'
import { useDeploySubmission } from '../deploySubmission'
import { checkedArtifacts, checkedRollbackVersions } from '../deliveryImpact'
import { updateProjectConfig } from '../projectConfig'
import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import {
  AlertTriangle,
  Archive,
  CheckCircle2,
  FileCode2,
  FolderLock,
  FolderOpen,
  FolderX,
  History,
  Loader2,
  Minimize2,
  Pin,
  Play,
  Rocket,
  RotateCcw,
  Settings2,
  Square,
  X,
  XCircle,
} from 'lucide-react'
import { api, formatBytes, formatTime, isLocalHost } from '../runtime'
import { useEscape } from '../runtime'
import { ConfigurationHistory } from './ConfigurationHistory'
import { FolderPickerModal } from './FolderPickerModal'
import { IgnorePatternsEditor } from './IgnorePatternsEditor'
import { normalizeSharedPaths, SharedDiffModal, SharedPathsEditor } from './SharedDirsEditor'
import type { Artifact, Deployment, DeployTask, Project, SharedPathRule, SharedPathStatusItem } from '../runtime'
import { ModalShell } from '../runtime'

interface Props {
  deployment: Deployment | null
  project?: Project
  deployTasks: DeployTask[]
  autoStart?: boolean
  onTasksChange: () => void
  onProjectUpdated?: () => void
  onClose: () => void
  onFinished: () => void
}

/** 接收 Props（目标、可用任务和刷新回调），返回发布弹窗或空节点。提交失败、失联由弹窗内提示。 */
export function DeployModal({
  deployment,
  project,
  deployTasks,
  autoStart = false,
  onTasksChange,
  onProjectUpdated,
  onClose,
  onFinished,
}: Props) {
  const [tab, setTab] = useState<'build' | 'artifact' | 'config' | 'rollback'>('build')
  const [artifacts, setArtifacts] = useState<Artifact[]>([])
  const [archiveError, setArchiveError] = useState('')
  const [ciRun, setCIRun] = useState('')
  const [selectedArtifactId, setSelectedArtifactId] = useState('')
  const [notes, setNotes] = useState('')
  const [skipBuild, setSkipBuild] = useState(false)
  const [incremental, setIncremental] = useState(true)
  const [overridePath, setOverridePath] = useState('')
  const [pickerOpen, setPickerOpen] = useState(false)
  const [ignoreOpen, setIgnoreOpen] = useState(false)
  const [ignorePickerOpen, setIgnorePickerOpen] = useState(false)
  const [ignorePatterns, setIgnorePatterns] = useState<string[]>([])
  const [savingIgnores, setSavingIgnores] = useState(false)
  const [ignoreHint, setIgnoreHint] = useState('')

  const [sharedOpen, setSharedOpen] = useState(false)
  const [sharedSubModalOpen, setSharedSubModalOpen] = useState(false)
  const [sharedPaths, setSharedPaths] = useState<SharedPathRule[]>([])
  const [savingShared, setSavingShared] = useState(false)
  const [sharedHint, setSharedHint] = useState('')
  const [sharedStatusItems, setSharedStatusItems] = useState<SharedPathStatusItem[]>([])
  const [overrideConfigs, setOverrideConfigs] = useState<string[]>([])
  const [bannerDiffPath, setBannerDiffPath] = useState<string | null>(null)

  // 仅使用本次复制的写入回执推进表单版本，不能自动接受其他设备修改的草稿。
  const [copied, setCopied] = useState<{ id: string; base: string; version: string }>()
  const [copying, setCopying] = useState(false)
  const { submit, follow, activeTaskId, running, blocked: submissionBlocked, notice, logs, resultState } = useDeploySubmission(deployment?.id, {
    accepted: onTasksChange,
    /** 接收 task（DeployTask，终态），无返回值和错误。确认成功后清空一次性的覆盖选择，重新查询共享路径。 */
    finished(task) {
      if (task.status === 'success' && deployment) {
        setOverrideConfigs([])
        void fetchSharedStatus(deployment.id)
      }
      onTasksChange()
      onFinished()
    },
  }, Boolean(deployment && tab === 'artifact' && !isLocalHost(deployment.host_id) && !needsEnvironmentReview(deployment) && selectedArtifactId && ciRun && !overrideConfigs.length))
  const blocked = submissionBlocked || copying
  const endRef = useRef<HTMLDivElement | null>(null)

  useEscape(
    Boolean(deployment) && !pickerOpen && !ignorePickerOpen && !sharedSubModalOpen && !bannerDiffPath,
    onClose,
  )

  useEffect(() => {
    setIgnorePatterns(project?.ignore_patterns || [])
  }, [project?.id, project?.ignore_patterns])

  useEffect(() => {
    setSharedPaths(normalizeSharedPaths(deployment?.shared_paths || [], deployment?.shared_dirs))
  }, [deployment?.id, deployment?.shared_paths, deployment?.shared_dirs])

  const hasBuildCmd = Boolean(project?.build_command?.trim())

  const fetchSharedStatus = useCallback(async (depId: string) => {
    try {
      const res = await api<{ items: SharedPathStatusItem[] }>(`/api/deployments/${depId}/shared-status`)
      setSharedStatusItems(res.items || [])
    } catch {
      setSharedStatusItems([])
    }
  }, [])

  useEffect(() => {
    if (!deployment) return
    setSkipBuild(!hasBuildCmd)
    setIncremental(true)
    setOverridePath('')
    setOverrideConfigs([])
    setBannerDiffPath(null)
    setIgnoreOpen(false)
    setIgnoreHint('')
    setSharedOpen(false)
    setSharedHint('')
    setTab(deployment.process_mode === 'legacy' ? 'config' : 'build')
    // 切换实例或项目时丢弃旧归档及运行号。迟到的列表不能为另一处发布自动选包。
    const request = new AbortController()
    setCIRun('')
    setArtifacts([])
    setArchiveError('')
    setSelectedArtifactId('')
    api<Artifact[]>(`/api/projects/${deployment.project_id}/artifacts`, { signal: request.signal })
      .then((list) => {
        if (request.signal.aborted) return
        setArtifacts(checkedArtifacts(deployment.project_id, list))
        if (list.length > 0) setSelectedArtifactId(list[0].id)
      })
      .catch(() => {
        if (!request.signal.aborted) setArchiveError('无法核对本项目的归档列表，请重新打开发布窗口。')
      })

    if (deployment.process_mode !== 'legacy') {
      fetchSharedStatus(deployment.id)
    }

    const existing = deployTasks.find(
      (t) => t.status === 'running' && (t.deployment_id === deployment.id || t.deployment_ids?.includes(deployment.id)),
    )
    if (existing) {
      follow(existing.id)
    } else {
      // 快捷发布与创建后发布共用入口。未分配或高风险实例仅打开控制台，等待用户明确提交。
      if (autoStart && !needsEnvironmentReview(deployment) && deployment.process_mode !== 'legacy') {
        startTask({ mode: 'deploy', build_now: true, skip_build: !hasBuildCmd, incremental: true, action: 'deploy' })
      }
    }
    return () => request.abort()
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [deployment?.id, autoStart])

  useEffect(() => {
    endRef.current?.scrollIntoView({ behavior: 'smooth' })
  }, [logs])

  const effectiveRuleCount = useMemo(() => {
    return normalizeSharedPaths([...(project?.shared_paths || []), ...sharedPaths]).length
  }, [project?.shared_paths, sharedPaths])

  const modifiedProtectedConfigs = useMemo(() => {
    return sharedStatusItems.filter((it) => it.mode === 'protected_config' && it.status === 'modified')
  }, [sharedStatusItems])

  if (!deployment) return null

  const draftVersion = copied && copied.id === deployment.id && copied.base === deployment.updated_at
    ? copied.version : deployment.updated_at

  /** 接收 version（string，草稿写入回执），无返回值。清除旧覆盖选项并刷新列表，不启动发布。 */
  function savedDraft(version: string) {
    if (!deployment) return
    setCopied({ id: deployment.id, base: deployment.updated_at, version })
    setOverrideConfigs([])
    onFinished()
  }

  const toggleOverrideConfig = (relPath: string) => {
    setOverrideConfigs((prev) => (prev.includes(relPath) ? prev.filter((p) => p !== relPath) : [...prev, relPath]))
  }

  /** 接收 payload（Record，发布、同步或回滚参数），返回 Promise<void>。版本冲突时只显示错误，不重新提交。 */
  const startTask = async (payload: Record<string, any>) => {
    await submit({
      kind: 'single',
      ...payload,
      project_id: deployment.project_id,
      deployment_id: deployment.id,
      expected_versions: { [deployment.id]: draftVersion },
    }, [deployment], payload.artifact_id ? artifacts.find(item => item.id === payload.artifact_id) : undefined)
  }

  /** 接收 ver（string，未修剪的目标版本），返回预览完成的 Promise，预览失败由统一提交区提示。 */
  function previewRollback(ver: string) {
    return startTask({ mode: 'rollback', target_version: ver })
  }

  /** 无参数，返回 Promise<void>。只中止已知正在运行的任务，请求失败时仍以后台状态为准。 */
  const cancelRunning = async () => {
    if (!activeTaskId) return
    await api(`/api/deploy-tasks/${activeTaskId}/cancel`, { method: 'POST' }).catch(() => {})
    onTasksChange()
  }

  const updateProjectIgnores = async (next: string[]) => {
    setIgnorePatterns(next)
    if (!project) return
    setSavingIgnores(true)
    setIgnoreHint('')
    try {
      await updateProjectConfig({ ...project, ignore_patterns: next })
      setIgnoreHint('已保存，下次发版生效')
      onProjectUpdated?.()
    } catch (e: any) {
      setIgnoreHint('保存失败：' + e.message)
    } finally {
      setSavingIgnores(false)
    }
  }

  const updateDeploymentSharedPaths = async (next: SharedPathRule[]) => {
    const cleaned = normalizeSharedPaths(next)
    setSharedPaths(cleaned)
    setSavingShared(true)
    setSharedHint('')
    try {
      const legacyDirs = cleaned.filter((r) => r.mode === 'seed_once').map((r) => r.path)
      await api<Deployment>(`/api/deployments/${deployment.id}`, {
        method: 'PUT',
        body: JSON.stringify({
          ...deployment,
          shared_paths: cleaned,
          shared_dirs: legacyDirs,
        }),
      })
      setSharedHint('已保存，本次及后续发版生效')
      fetchSharedStatus(deployment.id)
      onProjectUpdated?.()
    } catch (e: any) {
      setSharedHint('保存失败：' + e.message)
    } finally {
      setSavingShared(false)
    }
  }

  return (
    <ModalShell>
      <div className="flex max-h-[88vh] w-full max-w-4xl flex-col overflow-hidden rounded-lg border border-hairline bg-canvas shadow-2xl">
        <div className="flex items-center justify-between gap-2 border-b border-hairline-soft px-5 py-3.5">
          <div className="flex min-w-0 items-center gap-2.5">
            <Rocket className="h-4 w-4 shrink-0 text-tone-info" />
            <span className="truncate font-semibold text-ink">
              部署控制台 · {deployment.project_name} → {deployment.host_name}
              {deployment.instance_name ? ` (${deployment.instance_name})` : ''}
            </span>
            <span className="max-w-[40%] break-all text-xs text-tone-warn">{environmentLabel(deployment)}</span>
            <span className="hidden shrink-0 rounded bg-surface-strong px-2 py-0.5 font-mono text-xs text-muted sm:inline-block">
              {deployment.remote_dir}
            </span>
          </div>
          <div className="flex shrink-0 items-center gap-2">
            {running && activeTaskId && (
              <>
                <button
                  type="button"
                  onClick={cancelRunning}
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
            <button
              onClick={onClose}
              className="rounded-lg p-1 text-muted hover:bg-surface-strong hover:text-ink"
              aria-label="关闭"
            >
              <X className="h-4 w-4" />
            </button>
          </div>
        </div>

        {notice}
        {/* Mode Tabs */}
        <div className="flex shrink-0 gap-1 overflow-x-auto border-b border-hairline-soft bg-surface px-5 pt-2.5">
          {[
            { id: 'build', label: '本地直接部署（免压缩）', icon: Play, hidden: deployment.process_mode === 'legacy' },
            { id: 'artifact', label: `从本地产物库部署 (${artifacts.length})`, icon: Archive, hidden: deployment.process_mode === 'legacy' },
            { id: 'config', label: '配置与历史', icon: Settings2, hidden: false },
            { id: 'rollback', label: '秒级回滚', icon: History, hidden: deployment.process_mode === 'legacy' },
          ]
            .filter((t) => !t.hidden)
            .map((t) => {
              const Icon = t.icon
              const active = tab === t.id
              return (
                <button
                  key={t.id}
                  disabled={blocked}
                  onClick={() => setTab(t.id as any)}
                  className={`flex shrink-0 items-center gap-1.5 whitespace-nowrap border-b-2 px-3.5 py-2 text-xs font-medium transition ${
                    active
                      ? 'border-hairline-strong text-tone-info'
                      : 'border-transparent text-muted hover:text-ink'
                  }`}
                >
                  <Icon className="h-3.5 w-3.5" />
                  {t.label}
                </button>
              )
            })}
        </div>

        {/* Action Panel */}
        <div className="shrink-0 max-h-[52vh] overflow-y-auto border-b border-hairline-soft bg-canvas px-5 py-4">
          {tab === 'config' && (
            <ConfigurationHistory key={deployment.id} id={deployment.id} expected={draftVersion}
              blocked={blocked} busy={setCopying} saved={savedDraft} />
          )}
          {tab !== 'rollback' && <ConfigPreview key={draftVersion + deployment.id} id={deployment.id} />}
          {tab === 'build' && (
            <div className="space-y-3">
              <div className="flex flex-wrap items-center justify-between gap-2 text-xs">
                <div className="flex flex-wrap items-center gap-4">
                  {hasBuildCmd ? (
                    <label className="flex cursor-pointer items-center gap-2 text-ink">
                      <input
                        type="checkbox"
                        checked={skipBuild || Boolean(overridePath.trim())}
                        disabled={Boolean(overridePath.trim()) || blocked}
                        onChange={(e) => setSkipBuild(e.target.checked)}
                      />
                      跳过本地构建命令（直接上传本地文件）
                    </label>
                  ) : (
                    <span className="inline-flex items-center rounded-md bg-tone-info-soft px-2 py-0.5 text-[12px] font-medium text-tone-info">
                      免构建直接上传模式（直接上传本地文件 / 目录）
                    </span>
                  )}
                  <label
                    className="flex cursor-pointer items-center gap-2 text-body"
                    title="默认开启：仅上传变更文件并复用未变更历史文件，已初始化目录在本地打包阶段自动跳过"
                  >
                    <input
                      type="checkbox"
                      checked={incremental}
                      disabled={blocked}
                      onChange={(e) => setIncremental(e.target.checked)}
                    />
                    增量极速同步（仅传输变更文件）
                  </label>
                </div>
                <div className="flex flex-wrap items-center gap-1.5">
                  <button
                    type="button"
                    disabled={blocked}
                    onClick={() => setSharedOpen((v) => !v)}
                    title="管理首次初始化文件/目录与受保护配置文件（如 uploads、data、config.yaml）"
                    className={`inline-flex items-center gap-1 rounded-md border px-2 py-1 text-[12px] transition disabled:opacity-40 ${
                      modifiedProtectedConfigs.length > 0
                        ? 'border-hairline-strong bg-tone-warn-soft text-tone-warn'
                        : 'border-hairline bg-surface text-body hover:border-hairline-strong hover:text-ink'
                    }`}
                  >
                    <FolderLock className="h-3.5 w-3.5 text-tone-ok" />
                    初始化与配置保护 ({effectiveRuleCount})
                    {modifiedProtectedConfigs.length > 0 && (
                      <span className="rounded bg-canvas px-1 text-[10.5px] font-semibold text-tone-warn">
                        {modifiedProtectedConfigs.length} 项有变更
                      </span>
                    )}
                  </button>
                  {project && (
                    <button
                      type="button"
                      disabled={blocked}
                      onClick={() => setIgnoreOpen((v) => !v)}
                      className="inline-flex items-center gap-1 rounded-md border border-hairline bg-surface px-2 py-1 text-[12px] text-body hover:border-hairline-strong hover:text-ink disabled:opacity-40"
                    >
                      <FolderX className="h-3.5 w-3.5 text-tone-warn" />
                      忽略不上传 ({ignorePatterns.length})
                    </button>
                  )}
                </div>
              </div>

              {/* Pre-deploy Protected Config Change Confirmation Banner */}
              {modifiedProtectedConfigs.length > 0 && (
                <div className="space-y-2 rounded-lg border border-hairline bg-tone-warn-soft/60 p-3 text-xs">
                  <div className="flex items-center justify-between gap-2">
                    <div className="flex items-center gap-1.5 font-medium text-tone-warn">
                      <AlertTriangle className="h-3.5 w-3.5 shrink-0" />
                      <span>检测到本地受保护配置文件与远端现网配置不一致（默认保留远端配置不覆盖）</span>
                    </div>
                  </div>
                  <div className="space-y-1.5">
                    {modifiedProtectedConfigs.map((cfg) => {
                      const checked = overrideConfigs.includes(cfg.path)
                      return (
                        <div
                          key={cfg.path}
                          className="flex flex-wrap items-center justify-between gap-2 rounded-md border border-hairline bg-canvas px-2.5 py-1.5"
                        >
                          <label className="flex cursor-pointer items-center gap-2 text-ink">
                            <input
                              type="checkbox"
                              disabled={blocked}
                              checked={checked}
                              onChange={() => toggleOverrideConfig(cfg.path)}
                            />
                            <FileCode2 className="h-3.5 w-3.5 text-tone-info" />
                            <span className="font-mono font-medium">{cfg.path}</span>
                            <span className="text-[11.5px] text-muted">
                              {checked
                                ? '→ 本次发版将用本地覆盖远端 shared/' + cfg.path + '（自动备份 .bak）'
                                : '→ 本次保留远端现网配置不更新'}
                            </span>
                          </label>
                          <button
                            type="button"
                            onClick={() => setBannerDiffPath(cfg.path)}
                            className="rounded border border-hairline bg-surface px-2 py-0.5 text-[11px] text-body hover:border-hairline-strong hover:text-tone-info"
                          >
                            查看差异 / 在线改远端
                          </button>
                        </div>
                      )
                    })}
                  </div>
                </div>
              )}

              {sharedOpen && (
                <div className="space-y-1.5">
                  <SharedPathsEditor
                    value={sharedPaths}
                    inherited={project?.shared_paths || []}
                    localDir={project?.local_dir || ''}
                    deploymentId={deployment.id}
                    onChange={updateDeploymentSharedPaths}
                    disabled={blocked || savingShared}
                    compact
                    onPickerOpenChange={setSharedSubModalOpen}
                    onNotify={(msg) => setSharedHint(msg)}
                    onStatusChange={setSharedStatusItems}
                  />
                  {(savingShared || sharedHint) && (
                    <div className="text-right text-[11px] text-muted">
                      {savingShared ? '正在保存规则...' : sharedHint}
                    </div>
                  )}
                </div>
              )}

              {project && ignoreOpen && (
                <div className="space-y-1.5">
                  <IgnorePatternsEditor
                    value={ignorePatterns}
                    onChange={updateProjectIgnores}
                    localDir={project.local_dir || ''}
                    disabled={blocked || savingIgnores}
                    compact
                    onPickerOpenChange={setIgnorePickerOpen}
                    onNotify={(msg) => setIgnoreHint(msg)}
                  />
                  {(savingIgnores || ignoreHint) && (
                    <div className="text-right text-[11px] text-muted">
                      {savingIgnores ? '正在保存忽略规则...' : ignoreHint}
                    </div>
                  )}
                </div>
              )}

              <div className="flex flex-wrap items-end gap-2.5">
                <div className="min-w-[240px] flex-1">
                  <label className="ui-label">临时指定本机文件或文件夹（可选，留空按模板配置）</label>
                  <div className="flex gap-1.5">
                    <input
                      value={overridePath}
                      onChange={(e) => setOverridePath(e.target.value)}
                      placeholder="留空默认使用服务模板目录，或点右侧选择..."
                      className="ui-input flex-1 font-mono"
                    />
                    <button
                      type="button"
                      onClick={() => setPickerOpen(true)}
                      className="ui-btn ui-btn-lg shrink-0 whitespace-nowrap"
                    >
                      <FolderOpen className="h-3.5 w-3.5 text-tone-info" /> 选目录/文件
                    </button>
                  </div>
                </div>
                <div className="w-44">
                  <label className="ui-label">发布备注</label>
                  <input
                    value={notes}
                    onChange={(e) => setNotes(e.target.value)}
                    placeholder="如：热修复 / 首次交付"
                    className="ui-input"
                  />
                </div>
                <button
                  disabled={blocked}
                  onClick={() =>
                    startTask({
                      mode: 'deploy',
                      build_now: true,
                      skip_build: !hasBuildCmd || skipBuild || Boolean(overridePath.trim()),
                      incremental,
                      override_path: overridePath.trim(),
                      override_configs: overrideConfigs,
                      notes,
                      action: 'deploy',
                    })
                  }
                  className="ui-btn ui-btn-primary"
                >
                  {running ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Rocket className="h-3.5 w-3.5" />}
                  {!hasBuildCmd || skipBuild || overridePath.trim()
                    ? incremental
                      ? '预览增量部署'
                      : '预览全量部署'
                    : incremental
                    ? '预览构建与增量部署'
                    : '预览构建与全量部署'}
                </button>
              </div>
            </div>
          )}

          {tab === 'artifact' && (
            <div className="space-y-3">
              {archiveError ? <p role="alert" className="text-xs text-tone-warn">{archiveError}</p> : artifacts.length === 0 ? (
                <div className="rounded-lg border border-dashed border-hairline p-4 text-center text-xs text-muted">
                  当前服务的本地产物库暂无归档包。请先使用「本地目录部署」，或在项目的「部署」标签里构建、上传产物。
                </div>
              ) : (
                <>
                  <div className="max-h-36 space-y-1.5 overflow-y-auto pr-1">
                    {artifacts.map((a) => (
                      <label
                        key={a.id}
                        className={`flex cursor-pointer items-center justify-between rounded-lg border px-3 py-2 text-xs transition ${
                          selectedArtifactId === a.id
                            ? 'border-hairline-strong bg-tone-info-soft'
                            : 'border-hairline-soft bg-surface hover:border-hairline'
                        }`}
                      >
                        <div className="flex items-center gap-2.5">
                          <input
                            type="radio"
                            checked={selectedArtifactId === a.id}
                            onChange={() => { setSelectedArtifactId(a.id); setCIRun('') }}
                          />
                          <div>
                            <div className="flex items-center gap-2 font-mono font-medium text-ink">
                              <span>{a.version} · {a.sha256?.slice(0, 12) || "缺少摘要"}</span>
                              {a.pinned && (
                                <span className="inline-flex items-center gap-0.5 rounded bg-tone-warn-soft px-1.5 py-0.5 text-[11px] text-tone-warn">
                                  <Pin className="h-2.5 w-2.5" /> 稳定版
                                </span>
                              )}
                              <span className="rounded bg-surface-strong px-1.5 py-0.5 text-[11px] text-muted">{a.arch}</span>
                            </div>
                            <div className="text-[12px] text-muted">
                              {a.notes || a.git_commit || '无备注'} · {formatTime(a.created_at)}
                            </div>
                          </div>
                        </div>
                        <span className="font-mono text-muted">{formatBytes(a.size_bytes)}</span>
                      </label>
                    ))}
                  </div>
                  <ArchiveRunField value={ciRun} change={setCIRun} disabled={blocked}
                    commit={artifacts.find(item => item.id === selectedArtifactId)?.git_commit} />
                  <div className="flex justify-end">
                    <button
                      disabled={blocked || !selectedArtifactId}
                      onClick={() =>
                        startTask({
                          mode: 'deploy',
                          build_now: false,
                          artifact_id: selectedArtifactId,
                          artifact_sha256: artifacts.find(item => item.id === selectedArtifactId)?.sha256,
                          ci_run: ciRun || undefined,
                          incremental,
                          override_configs: overrideConfigs,
                          action: 'deploy',
                        })
                      }
                      className="ui-btn ui-btn-primary"
                    >
                      {running ? <Loader2 className="h-4 w-4 animate-spin" /> : <Archive className="h-4 w-4" />}
                      预览归档发布
                    </button>
                  </div>
                </>
              )}
            </div>
          )}

          {tab === 'config' && (
            <div className="flex items-center justify-between gap-4">
              <p className="text-xs text-muted">
                不重新构建也不重新上传代码，仅将本实例的环境变量（<code className="text-body">shared/.env</code>）、独立配置文件、托管进程 / systemd / Docker 及 Caddy 配置同步生效并重启服务。
              </p>
              <button
                disabled={blocked}
                onClick={() => startTask({ mode: 'deploy', action: 'config_sync' })}
                className="ui-btn ui-btn-primary"
              >
                {running ? <Loader2 className="h-4 w-4 animate-spin" /> : <Settings2 className="h-4 w-4" />}
                预览配置发布
              </button>
            </div>
          )}

          {tab === 'rollback' && deployment.process_mode !== 'legacy' && (
            <RollbackVersions
              key={JSON.stringify([deployment.id, draftVersion])}
              id={deployment.id}
              version={draftVersion}
              current={deployment.current_release}
              blocked={blocked}
              preview={previewRollback}
            />
          )}
        </div>

        {/* Live Output Console */}
        <div className="flex min-h-0 flex-1 flex-col overflow-hidden ui-code">
          <div className="flex shrink-0 items-center justify-between border-b border-hairline-soft px-4 py-2 text-xs">
            <span className="font-medium text-muted">
              实时执行输出 {running ? '· 后台运行中（关闭窗口不中断）' : ''}
            </span>
            {resultState === 'success' && (
              <span className="flex items-center gap-1 text-tone-ok">
                <CheckCircle2 className="h-3.5 w-3.5" /> 执行成功
              </span>
            )}
            {(resultState === 'error' || resultState === 'cancelled') && (
              <span className="flex items-center gap-1 text-tone-error">
                <XCircle className="h-3.5 w-3.5" /> {resultState === 'cancelled' ? '已中止' : '执行失败'}
              </span>
            )}
          </div>
          <div className="min-h-[220px] flex-1 overflow-y-auto p-4 font-mono text-xs leading-relaxed">
            {logs.length === 0 ? (
              <div className="py-10 text-center text-muted-soft">点击上方按钮开始执行，日志将在此处实时流式输出...</div>
            ) : (
              logs.map((l, idx) => (
                <div key={idx} className="mb-1 flex gap-2 whitespace-pre-wrap break-all">
                  <span className="shrink-0 text-muted-soft">{l.timestamp}</span>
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

      <FolderPickerModal
        open={pickerOpen}
        allowFile
        title="选择要直接部署的本机文件夹或文件（无需手动压缩）"
        onClose={() => setPickerOpen(false)}
        onSelect={(chosen) => setOverridePath(chosen)}
      />

      {bannerDiffPath && (
        <SharedDiffModal
          open={Boolean(bannerDiffPath)}
          deploymentId={deployment.id}
          relPath={bannerDiffPath}
          onClose={() => setBannerDiffPath(null)}
          onSaved={() => fetchSharedStatus(deployment.id)}
          onNotify={(msg) => setSharedHint(msg)}
        />
      )}
    </ModalShell>
  )
}


/** 只在用户请求时预演，参数 id 为部署实例编号。返回脱敏变更面板，连接失败时保留重试入口。 */
function ConfigPreview({ id }: { id: string }) {
  const [lines, setLines] = useState<string[]>([])
  const [loading, setLoading] = useState(false)
  /** 并发读取两类只读快照，无参数，返回异步完成信号。探测失败时明确提示未知状态。 */
  async function preview() {
    setLoading(true)
    setLines([])
    try {
      const [config, shared] = await Promise.all([
        api<{ env: string[] | null; site: string }>('/api/deployments/' + id + '/config-preview'),
        api<{ items: SharedPathStatusItem[]; probe_error?: string }>('/api/deployments/' + id + '/shared-status'),
      ])
      const labels: Record<string, string> = { uninitialized: '待初始化', modified: '内容不同', synced: '一致', initialized_dir: '已初始化目录', remote_only: '仅目标存在' }
      setLines(['.env · ' + (config.env?.join('  ') || '变量无变化'), 'Caddyfile · ' + config.site,
        ...(shared.probe_error ? ['共享配置读取失败'] : shared.items.map(item => item.path + ' · ' + (labels[item.status] || '待核对')))])
    } catch (err) { setLines([err instanceof Error ? err.message : '预演失败，请检查目标连接']) }
    finally { setLoading(false) }
  }
  return <div className="mb-3 space-y-2 text-xs">
    <button type="button" className="ui-btn ui-btn-sm" disabled={loading} onClick={preview}>{loading ? '正在读取目标…' : '预演配置变更'}</button>
    {lines.length > 0 && <div className="space-y-1 rounded-lg border border-hairline bg-surface p-3">
      <div className="text-muted">按已保存配置对比 · 不执行部署 · 敏感值已隐藏</div>
      {lines.map(line => <div key={line} className="break-all font-mono">{line}</div>)}
    </div>}
  </div>
}

/** 接收实例编号、配置版本、当前目录、提交禁用状态及预览回调，返回当前实例的候选目录。
 * 父级按实例和配置版本重新挂载，切换标签时卸载。旧请求即使迟到，也无法给下一次回滚提供选项。
 * 失败只允许重读清单，不自动预览或重新执行任务。列表是目标机运行现场，不同步、不备份。
 */
function RollbackVersions({ id, version, current, blocked, preview }: {
  id: string
  version: string
  current?: string
  blocked: boolean
  preview: (version: string) => Promise<void>
}) {
  const [versions, setVersions] = useState<string[] | null>(null)
  const [failed, setFailed] = useState(false)
  const [attempt, setAttempt] = useState(0)

  /** 无参数，返回终止本次读取的清理函数。网络失败和实例版本变化都需要人工重新核对。 */
  useEffect(() => {
    const request = new AbortController()
    api<unknown>(`/api/deployments/${encodeURIComponent(id)}/remote-releases?expected_version=${encodeURIComponent(version)}`, { signal: request.signal })
      .then(data => {
        if (!request.signal.aborted) setVersions(checkedRollbackVersions(id, version, data))
      })
      .catch(() => {
        if (!request.signal.aborted) setFailed(true)
      })
    return () => request.abort()
  }, [id, version, attempt])

  /** 无参数、无返回值。仅从失败页面显式重读，读取期间不保留可点击的旧版本。 */
  function retry() {
    setFailed(false)
    setAttempt(attempt + 1)
  }

  if (failed) return (
    <div role="alert" className="space-y-2 py-4 text-center text-xs text-tone-warn">
      <p>无法核对目标版本，请检查连接和权限。实例配置有变时请重新打开发版窗口。</p>
      <button type="button" onClick={retry} className="underline">重新读取版本</button>
    </div>
  )
  if (!versions) return <div role="status" className="py-4 text-center text-xs text-muted">正在读取目标历史版本…</div>
  if (!versions.length) return <div className="py-4 text-center text-xs text-muted">目标部署目录暂无可回滚的历史版本</div>
  return (
    <div className="max-h-36 space-y-1.5 overflow-y-auto">
      {/* 每项按原目录名构造预览按钮，当前版本不允许重复切换。 */}
      {versions.map((ver) => {
        const isCurrent = ver === current
        return (
          <div
            key={ver}
            className="flex items-center justify-between rounded-lg border border-hairline-soft bg-surface px-3 py-2 text-xs"
          >
            <div className="flex items-center gap-2 font-mono">
              <span className="text-ink">{ver}</span>
              {isCurrent && (
                <span className="rounded bg-tone-ok-soft px-1.5 py-0.5 text-[11px] text-tone-ok">
                  当前版本
                </span>
              )}
            </div>
            <button
              disabled={blocked || isCurrent}
              onClick={() => preview(ver)}
              className="flex items-center gap-1 rounded-md border border-hairline bg-tone-warn-soft px-2.5 py-1 text-xs text-tone-warn hover:opacity-90/25 disabled:opacity-40"
            >
              <RotateCcw className="h-3 w-3" />
              预览回滚到此版
            </button>
          </div>
        )
      })}
    </div>
  )
}
