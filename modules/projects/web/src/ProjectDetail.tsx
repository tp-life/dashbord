/** 项目详情按当前设备和模块能力提供可用页签。外部定位只影响展示，不授予执行权限。 */
import { ProjectAssistant } from './ProjectAssistant'
import { PushReview } from './LocalCICheck'
import { ProjectBatchDialog } from './ProjectRecycle'
import { useResourceVisibility } from './useResourceVisibility'
import { gitRecoveryHints, type GitWriteKind } from './useGitReceipts'
import { useProjectBatch } from './useProjectBatch'
import { lazy, Suspense, useCallback, useContext, useEffect, useLayoutEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import { createPortal } from 'react-dom'
import {
  ArrowUpDown,
  Archive,
  Cloud,
  FileDiff as FileDiffIcon,
  FolderOpen,
  MonitorPlay,
  ArchiveRestore,
  Copy,
  Download,
  ExternalLink,
  GitBranch,
  GitCommitHorizontal,
  Loader2,
  Pencil,
  Pin,
  RefreshCw,
  Rocket,
  Sparkles,
  Trash2,
  Upload,
} from 'lucide-react'
import { SlotActionBar } from './runtime'
import { useShell } from './runtime'
import { CAP, useCapability } from './runtime'
import { Card, EmptyState, Notice, Page, PageHeader, Pill, RowMenu, Segmented, Tag } from './runtime'
import { FolderPickerModal } from './hostLinks'
import { DiffList } from './DiffView'
import { appendCommits, type CommitFeed } from './graph'
import { CommitWindow } from './CommitWindow'
import { CITab } from './CITab'
import { PinnedScriptsCard } from './PinnedScriptsCard'
import { PlanSubmission } from './TaskDrafts'
import { ProjectMetaDialog } from './ProjectMetaDialog'
import { ProjectSummaryDialog } from './ProjectSummaryDialog'
import { useHiddenFeatures } from './ProjectDisplaySettings'
import { useAIReady } from './AIDiagnoseBox'
import { ReleaseCenter } from './ReleaseCenter'
import { OpenButton, ReleaseDialog } from './ProjectTools'
import { ProjectAvatar, StatusBlock } from './visual'
import { CloneProjectDialog } from './CloneProjectDialog'
import { SlotPanels } from '@workbench/shell'
import type { ProjectRunStats, ProjectDeployTabArgs, ProjectLocalRuntime as ProjectLocal, ProjectPanelPayload } from './contract'
import {
  isDirty,
  isRemoteRef,
  projectsApi,
  relTime,
  remoteApi,
  remoteWebUrl,
  shortSha,
  type Commit,
  type CommitDetail,
  type GitStatus,
  type HubProject,
  type RemoteOp,
  type ReleaseIntent,
  ciApi,
  type CommitCI,
  type CISelection,
} from './api'
import { copyText, COPY_FAILED } from './runtime'

import { PlanTab, type PlanFocus } from './PlanTab'
import { DetailNavigation } from './DetailNavigation'
import { DeferredSection } from './DeferredSection'
import { DetailBoundary, DetailExtension, ProjectResources, ProjectSettings, ProjectServices } from './ProjectSections'
import { availableTabs, referenceTab, unavailableHint, type DetailTab } from './projectVisits'
export { TABS, type DetailTab } from './projectVisits'

// 延迟载入较大的工作树、协作和命令页面，空项目与计划深链无需等它们下载。
const CompareBrowser = lazy(() => import('./CompareBrowser').then(module => ({ default: module.CompareBrowser })))
const SourceBrowser = lazy(() => import('./SourceBrowser').then(module => ({ default: module.SourceBrowser })))
const ChangesTab = lazy(() => import('./ChangesTab').then(module => ({ default: module.ChangesTab })))
const BranchesTab = lazy(() => import('./BranchesTab').then(module => ({ default: module.BranchesTab })))
const CollabTab = lazy(() => import('./CollabTab').then(module => ({ default: module.CollabTab })))
// 控制台独立于页签的挂载边界，切换项目内其他视图时保留所选任务与跟随状态。
const ProjectConsole = lazy(() => import('./ProjectConsole').then(module => ({ default: module.ProjectConsole })))
// 本机检查点能够独立于脚本运行器读取。只在明确进入一条记录时加载详情。
const WorkflowEvidence = lazy(() => import('./WorkflowEvidence').then(module => ({ default: module.WorkflowEvidence })))
const ScriptsTab = lazy(() => import('./ScriptsTab').then(module => ({ default: module.ScriptsTab })))

const OP_LABEL: Record<RemoteOp, string> = { fetch: 'Fetch', pull: 'Pull', push: 'Push' }

/**
 * 接收项目详情参数对象，包括 project（HubProject）、可选定位、宿主插槽和更新回调，返回 JSX.Element。
 * 仓库状态与授权分别核对，读取失败时保留计划和资料。操作错误由宿主提示，恢复授权不重放之前的操作。
 */
export function ProjectDetail({
  project,
  consoleDock,
  suggestedTags = [],
  onDisplay,
  focus,
  onConsumeFocus,
  onChanged,
  reloadProjects,
  openExisting,
  onRecycled,
  renderDeploy,
  deploymentStats,
  onTab,
  local,
}: {
  project: HubProject
  /** 宿主提供底部独立停靠槽时，控制台挂载在正文滚动容器外侧；为 null 时等待槽位节点挂载。 */
  consoleDock?: HTMLElement | null
  suggestedTags?: string[]
  /** 由模块打开项目功能预设，不在详情持久化副本。 */
  onDisplay?: () => void
  focus?: PlanFocus | null
  onConsumeFocus?: (seq: number) => void
  onChanged: (p: HubProject) => void
  reloadProjects: () => Promise<void>
  openExisting: (id: string) => void
  onRecycled: () => void
  /** 可选部署页签。缺席时不产生操作入口，已有深链提供明确提示。 */
  renderDeploy?: (focus: PlanFocus | null, extras: Pick<ProjectDeployTabArgs, 'isRemoteRef' | 'canCloneRemote' | 'onCloneForDeploy' | 'autoSetupSeq'>) => ReactNode
  /** 部署插槽只交付汇总。没有计数时不推测是否已有实例。 */
  deploymentStats?: ProjectRunStats
  /** 只报告实际显示的页签与已核对的计划引用，不携带正文、命令或运行参数。 */
  onTab?: (t: DetailTab, ref?: string) => void
  /** 当前项目经授权的本机运行插槽。 */
  local?: ProjectLocal
}) {
  const { notify } = useShell()
  const hidden = useHiddenFeatures()
  const localCap = useCapability(CAP.localServices)
  // 目录访问和命令执行分别由宿主授权。它们是本机运行状态，不能从项目同步数据或用户显示偏好推断。
  const files = useCapability(CAP.fileBrowser)
  const scripts = useCapability(CAP.projectScripts)
  const remoteRef = isRemoteRef(project)
  const repoless = !project.local_dir && !remoteRef
  const hasLocal = !!project.local_dir
  const initialLocalNonGit = hasLocal && !remoteRef && !!project.git && !project.git.is_repo && !project.git.error
  const homeTab: DetailTab = !hidden.has('deploy') && renderDeploy && project.kind === 'deploy' && (repoless || initialLocalNonGit) ? 'deploy' : repoless ? 'plan' : 'overview'
  // 首帧先解析目标，避免打开任务时短暂挂载默认的部署面板，或者先记录一次从未看过的概览。
  const [requested, setTab] = useState<DetailTab>(() => focus ? referenceTab(focus.ref) : homeTab)
  // 目录重新绑定后，旧路径的成功快照不能短暂开放新路径的编辑器、发布或工作树操作。
  const [checked, setChecked] = useState<{ path: string; status: GitStatus } | null>(null)
  const status = checked && checked.path === project.local_dir ? checked.status : null
  /** 接收 value（当前路径的状态或空值），无返回值。记录读取时的路径，重新绑定后旧路径结果不可见。 */
  const setStatus = useCallback((value: GitStatus | null) => {
    setChecked(value ? { path: project.local_dir, status: value } : null)
  }, [project.local_dir])
  const [statusErr, setStatusErr] = useState('')
  // 页签离开时子面板会卸载，提示由详情持有。只按本机绑定展示，不能把旧工作树的恢复建议带到新目录。
  const worktree = JSON.stringify([project.id, project.local_dir])
  const [interrupted, setInterrupted] = useState<{ worktree: string; kinds: GitWriteKind[] }>()
  /** 接收 kind（GitWriteKind，需核对的写入类别），无返回值。合并同类提示，保留不同恢复途径。 */
  function reportInterruption(kind: GitWriteKind) {
    setInterrupted(last => {
      if (last?.worktree !== worktree) return { worktree, kinds: [kind] }
      return last.kinds.includes(kind) ? last : { worktree, kinds: [...last.kinds, kind] }
    })
  }
  const [pushReview, setPushReview] = useState(false)
  const [running, setRunning] = useState<RemoteOp | null>(null)
  const [opOutput, setOpOutput] = useState<{ op: RemoteOp; ok: boolean; text: string } | null>(null)
  const [seq, setSeq] = useState(0) // 远端操作结束后，刷新当前页签的仓库内容。
  const [cloneIntent, setCloneIntent] = useState<'clone' | 'deploy' | null>(null)
  const [autoDeploySetupSeq, setAutoDeploySetupSeq] = useState(0)
  // 弹窗存储打开时的原始版本，避免用户选取目录期间被新收到的项目快照替换。
  const [bindingVersion, setBindingVersion] = useState<string | null>(null)
  const [bindingBusy, setBindingBusy] = useState(false)
  const [editingMeta, setEditingMeta] = useState(false)
  const [ciSelection, setCISelection] = useState<CISelection>()
  const [releasing, setReleasing] = useState<false | true | ReleaseIntent>(false)
  const [summaryOpen, setSummaryOpen] = useState(false)
  const [consoleFocus, setConsoleFocus] = useState<{ project: string; id: string }>()
  /** 接收 id（用户主动选择的运行），无返回值。定位只更新当前项目的面板，不重新提交命令。 */
  const showRun = useCallback((id: string) => setConsoleFocus({ project: project.id, id }), [project.id])
  const aiReady = useAIReady()

  const currentProject = useRef<HubProject | null>(null)
  const statusRequest = useRef<AbortController | null>(null)
  const [reading, setReading] = useState(false)
  // 详情跳转后宿主确认框与子页写操作都可能晚到。仅允许对当前渲染的项目和绑定应用回执。
  useLayoutEffect(() => {
    currentProject.current = project
    return () => { currentProject.current = null }
  }, [project])

  /** 无参，返回当前闭包是否仍对应页面上的工作区，无异常。卸载后旧回调不得中断新目录的请求。 */
  const isCurrent = useCallback(() => currentProject.current?.id === project.id &&
    currentProject.current?.local_dir === project.local_dir, [project.id, project.local_dir])

  /** 无参，返回本轮控制器。先退订旧请求，取消不影响仍在等待同一工作区的其他标签页。 */
  const beginReading = useCallback(() => {
    statusRequest.current?.abort()
    const request = new AbortController()
    statusRequest.current = request
    setReading(true)
    return request
  }, [])

  /** request（AbortController）标识已完成的读取，无返回或异常。旧请求的 finally 不能关闭新请求的取消入口。 */
  const finishReading = useCallback((request: AbortController) => {
    if (statusRequest.current !== request) return
    statusRequest.current = null
    setReading(false)
  }, [])

  /** 无参数，无返回值。取消只停止本页等待，首次检查被取消时给出重试入口，已有状态仍可查看。 */
  function cancelReading() {
    const request = statusRequest.current
    if (!request) return
    request.abort()
    finishReading(request)
    if (!status && !statusErr) setStatusErr('检查已取消，可重新检查路径。')
  }

  /** share（boolean）仅在初次打开时启用。返回 Promise<void>，取消时静默退出，其余错误在详情中显示。 */
  const loadStatus = useCallback(async (share = false) => {
    if (!isCurrent() || !project.local_dir) return
    const request = beginReading()
    try {
      const st = await projectsApi.status(project.id, request.signal, share)
      if (request.signal.aborted || !isCurrent()) return
      setStatus(st)
      setStatusErr('')
    } catch (error) {
      if (request.signal.aborted || !isCurrent()) return
      setStatus(null)
      setStatusErr(error instanceof Error ? error.message : '本机路径暂时无法核对')
    } finally {
      finishReading(request)
    }
  }, [project.id, project.local_dir, setStatus, isCurrent, beginReading, finishReading])

  /** 无参数，返回手动检查的 Promise。旧服务端没有文件回执才额外读取，失败时保留已展示的文件。 */
  async function refreshRepository() {
    if (!isCurrent()) return
    const request = beginReading()
    try {
      const result = await projectsApi.refreshStatus(project.id, request.signal)
      if (request.signal.aborted || !isCurrent()) return
      const updated = 'project' in result ? result.project : result
      onChanged(updated)
      if (updated.local_dir !== project.local_dir) return
      if ('project' in result) {
        setStatus(result.status.error ? null : result.status)
        setStatusErr(result.status.error || '')
      } else {
        void loadStatus()
      }
      setSeq(s => s + 1)
    } catch (error) {
      if (!request.signal.aborted && isCurrent()) {
        const message = error instanceof Error ? error.message : '仓库检查失败'
        if (!status) setStatusErr(message)
        else notify(message, true)
      }
    } finally {
      finishReading(request)
    }
  }

  /** 接收 st（GitStatus）和 updated（HubProject），无返回值或异常。
   * 暂存、切分支或检出成功后，以写操作返回的工作区为准，丢弃之前发出的只读请求。
   */
  function acceptWrittenStatus(st: GitStatus, updated: HubProject) {
    if (!isCurrent() || updated.id !== project.id || updated.local_dir !== project.local_dir) return
    const request = statusRequest.current
    if (request) {
      request.abort()
      finishReading(request)
    }
    setStatus(st)
    setStatusErr(st.error || '')
    onChanged(updated)
  }

  useEffect(() => {
    setStatus(null)
    setStatusErr('')
    setOpOutput(null)
    setReading(false)
    // 仅首次绑定允许复用先前已开始的检查。重新聚焦和写后回调要求文件列表覆盖最新修改。
    void loadStatus(true)
    return () => {
      statusRequest.current?.abort()
      statusRequest.current = null
    }
  }, [loadStatus])

  // 计划、命令和运行详情由对应面板确认消费。单纯页签导航不向面板传递任何执行参数。
  useEffect(() => {
    if (!focus) return
    setReleasing(false)
    setCISelection(undefined)
    setTab(referenceTab(focus.ref))
    if (focus.ref.startsWith('script:')) {
      showRun(focus.ref.slice(7))
      onConsumeFocus?.(focus.seq)
    }
    if (focus.ref.startsWith('tab:') || focus.ref === 'release') onConsumeFocus?.(focus.seq)
  }, [focus, onConsumeFocus, showRun])
  /** 接收 next（目标页签），无返回值。主动切换会结束旧深链定位，避免后续刷新重开已离开的计划。 */
  const handleTabChange = useCallback(
    (next: DetailTab) => {
      if (focus) onConsumeFocus?.(focus.seq)
      setReleasing(false)
      setCISelection(undefined)
      setTab(next)
    },
    [focus, onConsumeFocus],
  )
  const focusRun = focus?.ref.startsWith('run:') ? Number(focus.ref.slice(4)) : null
  // 只有通过导航白名单的完整标识才可进入详情。保留定位直到手动返回，避免借用命令控制台的自动选中逻辑。
  const commit = focus?.ref.startsWith('commit:') && referenceTab(focus.ref) === 'commits' ? focus.ref.slice(7) : ''
  const checkpoint = focus?.ref.startsWith('workflow:') && referenceTab(focus.ref) === 'scripts' ? focus.ref.slice(9) : ''
  const selectedPlan = focus && /^release:[0-9a-f]{64}$/.test(focus.ref) ? focus.ref.slice(8) : undefined
  const planFocus = focus && /^(task|milestone|requirement):/.test(focus.ref) ? focus : null

  // 从编辑器切回页面时仓库可能已有新提交，重新读取状态，不改变当前页签。
  useEffect(() => {
    /** 无参无返回值，恢复可见时只在没有未完成请求时发起检查，失败由读取函数展示。 */
    const on = () => {
      if (document.visibilityState === 'visible' && !statusRequest.current) void loadStatus()
    }
    document.addEventListener('visibilitychange', on)
    return () => document.removeEventListener('visibilitychange', on)
  }, [loadStatus])

  /** 接收 op（已选择的远端操作）和 check（本次检查回执或未启用），返回 Promise<void>。失败保留命令输出，完成后重新核对工作树。 */
  const runOp = async (op: RemoteOp, check?: string) => {
    if (!scripts.available || !gitReady) return
    setRunning(op)
    setOpOutput(null)
    try {
      const res = await projectsApi.remote(project.id, op, check)
      onChanged(res.project)
      setOpOutput({ op, ok: res.ok, text: res.ok ? res.output || '已是最新' : res.error || res.output })
      if (res.ok) notify(`${project.name}：${OP_LABEL[op]} 完成`)
    } catch (e: any) {
      setOpOutput({ op, ok: false, text: e.message })
    } finally {
      setRunning(null)
      setSeq((s) => s + 1)
      loadStatus()
    }
  }

  const g = statusErr ? undefined : status || project.git
  const localNonGit = hasLocal && !remoteRef && !!g && !g.is_repo && !g.error
  const dirtyCount = g ? g.changed + g.untracked + (g.conflicted || 0) : 0
  const webUrl = remoteWebUrl(project)
  const hasRemote = !!(project.repo_remote || project.github_repo)
  // 只有当前绑定已重新核实才允许进入工作树、发布预览和编辑器。缓存仅供展示，不能为写入动作提供授权。
  const pathReady = hasLocal && !!status && !statusErr && !status.error
  const gitReady = pathReady && !!status?.is_repo
  // 隐藏部署入口只影响页头显示。已打开的部署面板和深链按实际授权处理，不能因显示预设变化而丢掉确认信息。
  const canCloneForDeploy = hasRemote && files.available && !!renderDeploy && localCap.available
  const canDeployLocal = !hidden.has('deploy') && canCloneForDeploy
  const servicePanel = pathReady && localCap.available ? local : undefined
  const visibleServices = hidden.has('services') ? undefined : servicePanel
  const supported = availableTabs({ git: gitReady, platform: hasRemote,
    services: !!servicePanel, deploy: !!renderDeploy })
  /** 无参数，记录本次选目录的项目版本，无返回值。缺少授权时不打开选择器，提交时由宿主再次核对版本及权限。 */
  function chooseLocal() {
    if (files.available) setBindingVersion(project.updated_at)
  }
  /** 无参数，打开仅远端项目的克隆对话框，无返回值。缺少文件权限或项目已绑定时忽略旧入口。 */
  function cloneRemote() {
    if (files.available && remoteRef) setCloneIntent('clone')
  }
  const bind = files.available ? chooseLocal : undefined
  const clone = files.available && remoteRef ? cloneRemote : undefined
  // 预设只过滤入口，不撤销已打开的编辑器。旧书签仍按真实权限判断，隐藏提示不能替代未授权提示。
  const navigation = supported.filter(item => !hidden.has(item))
  const tab = supported.includes(requested) ? requested : null
  // 在目标页签实际挂载后再消费计划定位，避免同项目跨页签切换时丢失选中项。
  useEffect(() => {
    if (tab === 'release' && selectedPlan && focus) onConsumeFocus?.(focus.seq)
  }, [tab, selectedPlan, focus, onConsumeFocus])
  useEffect(() => {
    // 渲染时立即卸载失效的弹窗，同时清除待确认的意图。恢复权限只恢复入口，不能沿用上次的目录或推送确认。
    if (!files.available) setBindingVersion(null)
    if (!files.available || (cloneIntent === 'deploy' && !canCloneForDeploy)) setCloneIntent(null)
    if (!gitReady || !scripts.available) {
      setPushReview(false)
      setReleasing(false)
    }
  }, [files.available, canCloneForDeploy, cloneIntent, gitReady, scripts.available])
  const reported = useRef<DetailTab | null>(null)
  useEffect(() => {
    // 深链命中尚未装配的模块时保留目标。只有真正挂载后才登记，后台重读状态不会挤掉其他项目。
    if (!tab || (tab === 'scripts' && hasLocal && !pathReady) || reported.current === tab) return
    reported.current = tab
    onTab?.(tab)
  }, [tab, onTab, hasLocal, pathReady])
  const checking = hasLocal && !status && !statusErr
  const localMissing = hasLocal && hasRemote && (statusErr.includes('不存在') || statusErr.includes('no such file') || !!g?.error?.includes('本地目录不存在') || !!g?.error?.includes('本地路径不存在'))

  /** 接收 dir（用户选中的本机路径），返回 Promise<void>。由服务端核对路径，失败时保留原项目。 */
  const bindDirectory = async (dir: string) => {
    if (!files.available || !bindingVersion) return
    setBindingVersion(null)
    setBindingBusy(true)
    try {
      const updated = await remoteApi.bindLocal(project.id, dir, bindingVersion)
      onChanged(updated)
      notify(`已绑定本地路径：${updated.local_dir}`)
    } catch (e: any) {
      notify('绑定本地路径失败：' + e.message, true)
    } finally {
      setBindingBusy(false)
    }
  }

  const [recycling, setRecycling] = useState(false)
  const { run: runBatch } = useProjectBatch()
  /** archived（boolean）指定归档方向。返回预览 Promise，只有确认后才按回执更新本地项目版本。 */
  const setArchived = (archived: boolean) =>
    runBatch(archived ? 'archive' : 'unarchive', [project], ([item]) => {
      // 同步登记滞后时本机写入已提交，详情必须采用新版本，不能引导用户重复执行归档。
      if (item?.ok || item?.outcome === 'pending_sync') onChanged({ ...project, archived, updated_at: item.updated_at })
    }, () => currentProject.current ? [currentProject.current] : [])

  const { profile } = useContext(PlanSubmission)
  /** 无参数，返回置顶切换的完成状态。只提交目标布尔值，重试不会再次取反或改动归档。 */
  const togglePinned = async () => {
    try {
      const next = !project.pinned
      onChanged(await profile(project, { pinned: next }))
      notify(next ? `已置顶项目「${project.name}」` : `已取消置顶「${project.name}」`)
    } catch (e: any) {
      notify(e.message, true)
    }
  }

  return (
    <Page>
      <PageHeader
        title={
          <span className="flex min-w-0 flex-wrap items-center gap-2">
            <ProjectAvatar project={project} size={36} dim={project.archived} />
            <span data-project-detail={project.id} className="min-w-0 break-all">{project.name}</span>
            {project.kind === 'deploy' && <Pill tone="info">部署</Pill>}
            {project.archived && <Pill>已归档</Pill>}
          </span>
        }
        description={project.description || undefined}
        meta={
          <>
            {remoteRef ? (
              <>
                <Pill tone="info">
                  <Cloud className="h-3 w-3" /> 仅远程引用
                </Pill>
                <span className="truncate font-mono">{project.repo_remote || project.github_repo}</span>
                {webUrl && (
                  <a href={webUrl} target="_blank" rel="noreferrer" className="inline-flex items-center gap-1 text-tone-info hover:underline">
                    <ExternalLink className="h-3 w-3" /> 打开远端
                  </a>
                )}
              </>
            ) : repoless ? (
              <span>没有本地路径</span>
            ) : (
              <>
                {localNonGit && (
                  <Pill tone="neutral" title="本地目录或单文件项目，无需 Git 仓库">
                    <FolderOpen className="h-3 w-3" /> 本地路径
                  </Pill>
                )}
                <span className="min-w-0 break-all font-mono">{project.local_dir}</span>
              </>
            )}
            {reading && hasLocal && <button type="button" className="ui-btn ui-btn-sm" onClick={cancelReading}>
              <Loader2 className="h-3.5 w-3.5 animate-spin" /> 取消仓库检查
            </button>}
            {hasLocal && g?.branch && (
              <span className="inline-flex items-center gap-1">
                <GitBranch className="h-3.5 w-3.5" />
                <span className="min-w-0 break-all font-mono">{g.branch}</span>
                {g.upstream && <span className="text-muted-soft">→ {g.upstream}</span>}
              </span>
            )}
            {hasLocal && g && g.ahead > 0 && <Pill tone="warn">↑{g.ahead} 待推送</Pill>}
            {hasLocal && g && g.behind > 0 && <Pill tone="info">↓{g.behind} 落后</Pill>}
            {hasLocal && dirtyCount > 0 && <Pill tone="warn" dot>{dirtyCount} 个改动</Pill>}
            {hasLocal && g && !isDirty(g) && g.is_repo && g.ahead === 0 && g.behind === 0 && <Pill tone="ok" dot>干净</Pill>}
            {project.tags?.map((t) => (
              <Tag key={t}>{t}</Tag>
            ))}
          </>
        }
        actions={
          <>
            {!hidden.has('extensions') && <div data-project-key-scope="external" className="contents">
              <DetailBoundary message="扩展操作暂不可用">
                <Suspense fallback={null}>
                  <SlotActionBar
                    slot="projects.detail.actions"
                    payload={{
                      projectId: project.id,
                      name: project.name,
                      kind: project.kind,
                      githubRepo: project.github_repo,
                    }}
                  />
                </Suspense>
              </DetailBoundary>
            </div>}
            <button
              type="button"
              className={`ui-btn ${project.pinned ? 'border-tone-warn-line bg-tone-warn-soft/50 text-tone-warn' : ''}`}
              onClick={() => void togglePinned()}
              title={project.pinned ? '取消置顶' : '置顶项目'}
            >
              <Pin className="h-3.5 w-3.5" />
            </button>
            <button type="button" className="ui-btn" onClick={() => setEditingMeta(true)} title="编辑项目名称、简介、标签、常用链接等">
              <Pencil className="h-3.5 w-3.5" /> 编辑
            </button>
            <ProjectAssistant key={project.id} project={project.id} />
            {!hidden.has('assist') && project.ai_policy !== 'disabled' && aiReady && gitReady && (
              <button type="button" className="ui-btn" onClick={() => setSummaryOpen(true)} title="AI 汇总近期提交、任务与里程碑进展，可一键写入关联笔记">
                <Sparkles className="h-3.5 w-3.5 text-primary" /> 进展摘要
              </button>
            )}
            {repoless && bind && (
              <button type="button" className="ui-btn" disabled={bindingBusy} onClick={bind}>
                <FolderOpen className="h-3.5 w-3.5" /> 绑定本机路径
              </button>
            )}
            {repoless && !project.archived && requested !== 'settings' && (
              <button type="button" className="ui-btn" onClick={() => handleTabChange('settings')}>关联远端仓库</button>
            )}
            {clone && (
              <>
                {canDeployLocal && (
                  <button
                    type="button"
                    className="ui-btn ui-btn-primary"
                    onClick={() => setCloneIntent('deploy')}
                    title="选择本机目录自动克隆，完成后直接进入本地部署配置"
                  >
                    <Rocket className="h-3.5 w-3.5" /> 克隆并本地部署
                  </button>
                )}
                <button
                  type="button"
                  className={canDeployLocal ? 'ui-btn' : 'ui-btn ui-btn-primary'}
                  onClick={clone}
                >
                  <Download className="h-3.5 w-3.5" /> 一键克隆到本地
                </button>
                <button type="button" className="ui-btn" disabled={bindingBusy} onClick={bind}>
                  {bindingBusy ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <FolderOpen className="h-3.5 w-3.5" />}
                  绑定本地目录
                </button>
              </>
            )}
            {pathReady && scripts.available && <OpenButton project={project} />}
            {gitReady && scripts.available && (['fetch', 'pull', 'push'] as RemoteOp[]).map((op) => {
              const Icon = op === 'fetch' ? RefreshCw : op === 'pull' ? Download : Upload
              return (
                <button
                  key={op}
                  type="button"
                  className="ui-btn"
                  disabled={!!running || !g?.is_repo}
                  onClick={() => {
                    if (op === 'push') {
                      setPushReview(true)
                    } else {
                      runOp(op)
                    }
                  }}
                  title={opHint(op)}
                >
                  {running === op ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Icon className="h-3.5 w-3.5" />}
                  {OP_LABEL[op]}
                  {op === 'push' && g && g.ahead > 0 && <span className="font-mono text-[11px] text-muted">{g.ahead}</span>}
                  {op === 'pull' && g && g.behind > 0 && <span className="font-mono text-[11px] text-muted">{g.behind}</span>}
                </button>
              )
            })}
            <RowMenu
              items={[
                {
                  label: '复制本地路径',
                  icon: Copy,
                  hidden: !hasLocal,
                  onClick: () => copyText(project.local_dir).then((ok) => notify(ok ? '已复制路径' : COPY_FAILED, !ok)),
                },
                {
                  label: '复制远端地址',
                  icon: Copy,
                  hidden: !project.repo_remote,
                  onClick: () => copyText(project.repo_remote).then((ok) => notify(ok ? '已复制远端地址' : COPY_FAILED, !ok)),
                },
                {
                  label: project.github_repo ? '在 GitHub 打开' : '在远端仓库打开',
                  icon: ExternalLink,
                  hidden: !webUrl,
                  onClick: () => window.open(webUrl, '_blank', 'noopener'),
                },
                {
                  label: '重新绑定本地路径',
                  icon: FolderOpen,
                  hidden: !hasLocal || !bind,
                  onClick: chooseLocal,
                },
                {
                  label: reading ? '取消仓库检查' : '重新读取状态',
                  icon: reading ? Loader2 : RefreshCw,
                  hidden: !hasLocal,
                  onClick: reading ? cancelReading : () => void refreshRepository(),
                },
                { label: project.archived ? '取消归档' : '归档', icon: project.archived ? ArchiveRestore : Archive, onClick: () => setArchived(!project.archived) },
                { label: '移入回收站…', icon: Trash2, onClick: () => setRecycling(true) },
              ]}
            />
          </>
        }
      />

      {pushReview && gitReady && scripts.available && <PushReview key={project.id} project={project} close={() => setPushReview(false)}
        push={check => void runOp('push', check)} />}
      {recycling && <ProjectBatchDialog key={project.id} id={project.id} onClose={() => setRecycling(false)} onDone={onRecycled} />}
      {interrupted?.worktree === worktree && <Notice tone="info" action={<>
        <button type="button" className="ui-btn" onClick={() => { void loadStatus(); setSeq(n => n + 1) }}>刷新仓库</button>
        <button type="button" className="ui-btn ui-btn-ghost" onClick={() => setInterrupted(undefined)}>已核对</button>
      </>}>
        <strong>{interrupted.kinds.includes('tree') ? '工作树操作' : 'Git 写入'}结果待核对，请勿重复执行。</strong>
        {interrupted.kinds.map(kind => <p key={kind}>{gitRecoveryHints[kind]}</p>)}
      </Notice>}
      {opOutput && (
        <Notice tone={opOutput.ok ? 'ok' : 'error'} action={<button type="button" className="ui-btn ui-btn-ghost h-7 px-2 text-[12px]" onClick={() => setOpOutput(null)}>关闭</button>}>
          <div className="font-medium">{OP_LABEL[opOutput.op]} {opOutput.ok ? '完成' : '失败'}</div>
          <pre className="mt-1 max-h-40 overflow-auto whitespace-pre-wrap font-mono text-[12px] leading-relaxed">{opOutput.text}</pre>
        </Notice>
      )}
      {statusErr && (
        <Notice
          tone="error"
          action={
            localMissing && bind ? (
              <div className="flex items-center gap-1.5">
                <button type="button" className="ui-btn ui-btn-primary h-7 px-2.5 text-[12px]" onClick={() => setCloneIntent('clone')}>
                  <Download className="h-3 w-3" /> 一键克隆到本地
                </button>
                <button type="button" className="ui-btn h-7 px-2.5 text-[12px]" onClick={bind}>
                  <FolderOpen className="h-3 w-3" /> 重新绑定目录
                </button>
              </div>
            ) : reading ? undefined : (
              <button type="button" className="ui-btn ui-btn-sm" onClick={() => void loadStatus()}>重新检查路径</button>
            )
          }
        >
          无法读取仓库：{statusErr}
        </Notice>
      )}

      <DetailNavigation tabs={navigation} current={requested} changes={dirtyCount} onSelect={handleTabChange} />
      {tab && hidden.has(tab) && (
        <div role="status" className="flex flex-wrap items-center gap-2 text-[13px] text-muted">
          当前入口已在功能预设中隐藏，仍可继续使用本页。
          {onDisplay && <button type="button" className="ui-btn ui-btn-sm" onClick={onDisplay}>调整功能预设</button>}
        </div>
      )}
      {!tab && (
        <div role="status" className="flex flex-wrap items-center gap-2 text-[13px] text-muted">
          {checking && requested !== 'deploy' ? '正在核对本机路径…' : unavailableHint(requested)}
          {hasLocal && !checking && !statusErr && requested !== 'deploy' && (
            <button type="button" className="ui-btn ui-btn-sm" onClick={() => void loadStatus()}>重新检查路径</button>
          )}
          <button type="button" className="ui-btn ui-btn-sm" onClick={() => handleTabChange('settings')}>项目设置</button>
          <button type="button" className="ui-btn ui-btn-sm" onClick={() => handleTabChange('plan')}>查看项目计划</button>
        </div>
      )}
      <DetailBoundary key={requested}>
        <Suspense fallback={<p role="status" className="text-[13px] text-muted">正在加载项目内容…</p>}>
          {tab === 'overview' && (
            <Overview
              project={project}
              status={pathReady ? status : null}
              checking={checking}
              onOpen={handleTabChange}
              onOpenScriptRun={(runId) => {
                if (runId) showRun(runId)
                else handleTabChange('scripts')
              }}
              local={visibleServices}
              canDeploy={!!renderDeploy && !hidden.has('deploy')}
              stats={deploymentStats}
              onClone={clone}
              onBindLocal={bind}
            />
          )}
          {tab === 'resources' && <ProjectResources stats={navigation.includes('deploy') ? deploymentStats : undefined} project={project} onChanged={onChanged} edit={() => setEditingMeta(true)} seq={seq} />}
          {tab === 'settings' && (
            <ProjectSettings project={project} reloadProjects={reloadProjects} openExisting={openExisting} binding={bindingBusy} bind={bind} clone={clone}
              edit={() => setEditingMeta(true)} pin={() => void togglePinned()}
              archive={() => void setArchived(!project.archived)} recycle={() => setRecycling(true)} />
          )}
          {tab === 'release' && (
            <ReleaseCenter selectedPlan={selectedPlan} key={project.id} projectId={project.id} status={gitReady ? status : null} seq={seq}
              preview={scripts.available ? intent => setReleasing(intent ?? true) : undefined}
              openCI={navigation.includes('ci') ? saved => {
                handleTabChange('ci')
                if (saved) setCISelection({ sha: saved.sha, target: saved.target })
              } : undefined}
              openDeploy={navigation.includes('deploy') ? () => handleTabChange('deploy') : undefined}
              stats={navigation.includes('deploy') ? deploymentStats : undefined} />
          )}
          {tab === 'services' && servicePanel && <ProjectServices runtime={servicePanel} />}
          {tab === 'plan' && <PlanTab key={project.id} projectId={project.id} panel={panelPayload(project, handleTabChange)} focus={planFocus} onConsumeFocus={onConsumeFocus} onVisit={onTab} />}
          {tab === 'collab' && (
            <CollabTab
              key={project.id}
              project={project}
              status={status}
              onStatusChanged={acceptWrittenStatus}
              onBumped={() => setSeq((n) => n + 1)}
              onOpenPlan={() => handleTabChange('plan')}
            />
          )}
          {tab === 'commits' && (commit ? <section className="space-y-3">
            <button type="button" className="ui-btn ui-btn-sm" onClick={() => handleTabChange('commits')}>查看提交列表</button>
            <CommitView key={project.id + commit} projectId={project.id} sha={commit} />
          </section> : <RepositoryHistory key={project.id} project={project} seq={seq} head={status?.head_sha} />)}
          {tab === 'scripts' && (
            checkpoint ? <section className="space-y-3">
              <button type="button" className="ui-btn ui-btn-sm" onClick={() => handleTabChange('scripts')}>查看命令列表</button>
              <WorkflowEvidence key={project.id + ':' + checkpoint} project={project.id} run={checkpoint} />
            </section> : hasLocal && !pathReady ? (
              <Notice tone="info" action={<button type="button" className="ui-btn" onClick={() => handleTabChange('settings')}>项目设置</button>}>
                {checking ? '正在核对命令的工作路径…' : '本机路径不可用，请重新绑定后查看命令。'}
              </Notice>
            ) : <ScriptsTab project={project} focusRun={consoleFocus?.id} onRun={showRun} onRunLocal={visibleServices?.openRun} />
          )}
          {releasing && tab === 'release' && gitReady && scripts.available && (
            <ReleaseDialog
              initial={releasing === true ? undefined : releasing}
              key={project.id}
              project={project}
              onClose={() => setReleasing(false)}
              onDone={() => {
                setSeq((n) => n + 1)
                loadStatus()
              }}
            />
          )}
          {tab === 'ci' && <CITab selection={ciSelection} clearSelection={() => setCISelection(undefined)} project={project} onChanged={onChanged} focusRun={focusRun} />}
          {tab === 'changes' && (
            <ChangesTab
              onInterrupted={reportInterruption}
              project={project}
              status={status}
              onReload={() => void loadStatus()}
              onStatusChanged={acceptWrittenStatus}
              onBumped={() => setSeq((n) => n + 1)}
            />
          )}
          {tab === 'branches' && (
            <BranchesTab
              onInterrupted={reportInterruption}
              onRun={showRun}
              project={project}
              status={status}
              seq={seq}
              onStatusChanged={acceptWrittenStatus}
              onBumped={() => setSeq((n) => n + 1)}
            />
          )}
          {tab === 'deploy' && renderDeploy && <DetailExtension renderPanel={() => renderDeploy(focus && focus.ref.startsWith('deploy') ? focus : null, {
            isRemoteRef: remoteRef,
            canCloneRemote: canCloneForDeploy,
            onCloneForDeploy: () => { if (canCloneForDeploy) setCloneIntent('deploy') },
            autoSetupSeq: autoDeploySetupSeq,
          })} />}
        </Suspense>
      </DetailBoundary>
      {!hidden.has('scripts') && (hasLocal || consoleFocus) && consoleDock !== null && (() => {
        const panel = (
          <Suspense fallback={null}>
            <ProjectConsole project={project} focus={consoleFocus} docked={!!consoleDock} />
          </Suspense>
        )
        return consoleDock ? createPortal(panel, consoleDock) : panel
      })()}
      {editingMeta && (
        <ProjectMetaDialog
          key={project.id}
          project={project}
          suggestedTags={suggestedTags}
          onClose={() => setEditingMeta(false)}
          onSaved={(updated) => {
            setEditingMeta(false)
            onChanged(updated)
          }}
        />
      )}
      {summaryOpen && <ProjectSummaryDialog project={project} onClose={() => setSummaryOpen(false)} />}
      {cloneIntent && files.available && (cloneIntent !== 'deploy' || canCloneForDeploy) && (
        <CloneProjectDialog
          project={project}
          intent={cloneIntent}
          onClose={() => setCloneIntent(null)}
          onCloned={(p) => {
            onChanged(p)
            notify(`已克隆到本地：${p.local_dir}`)
          }}
          onDeployAfterClone={() => {
            setTab('deploy')
            setAutoDeploySetupSeq((n) => n + 1)
          }}
        />
      )}
      <FolderPickerModal
        open={files.available && bindingVersion !== null}
        initialPath={project.local_dir || '~/'}
        allowFile={!hasRemote && !g?.is_repo}
        title={hasRemote ? `绑定本地仓库目录 · ${project.name}` : `绑定本地路径（目录或单文件）· ${project.name}`}
        onClose={() => setBindingVersion(null)}
        onSelect={bindDirectory}
      />
    </Page>
  )
}

/** 接收 op（Git 远端动作），返回对应风险提示，不执行操作且不抛异常。 */
function opHint(op: RemoteOp): string {
  if (op === 'fetch') return '获取所有远端的最新提交（不改动工作区）'
  if (op === 'pull') return '只做快进更新（--ff-only）；分叉时会拒绝，需在终端处理'
  return '把当前分支推送到上游分支（不会强制推送）'
}

/**
 * 接收当前项目、路径核对结果、已授权的本机与部署摘要及导航回调，返回项目概览。
 * 只在工作树确认后读取少量提交。其他模块的详情由对应插槽打开，缺少能力时不发请求、不猜测实例数量。
 */
function Overview({ project, status, checking, onOpen, onOpenScriptRun, local, canDeploy, stats, onClone, onBindLocal }: {
  project: HubProject
  status: GitStatus | null
  checking: boolean
  onOpen: (tab: DetailTab) => void
  onOpenScriptRun: (runId?: string) => void
  local?: ProjectLocal
  canDeploy: boolean
  stats?: ProjectRunStats
  onClone?: () => void
  onBindLocal?: () => void
}) {
  const hidden = useHiddenFeatures()
  const git = status?.is_repo ? status : null
  const dirty = git ? git.changed + git.untracked + (git.conflicted || 0) : 0
  const running = local?.services.filter(item => item.status.state === 'running').length ?? 0
  const bad = local?.services.some(item => ['failed', 'not-found'].includes(item.status.state))
  const location = project.local_dir || project.repo_remote || project.github_repo
  // 远端身份属于项目资料，缺少克隆权限时仍要准确展示仓库和地址。
  const remote = isRemoteRef(project)
  const binding = project.local_dir ? checking ? '正在检查…' : status ? '本机路径' : '路径需核对' : remote ? '仅远端' : '尚未绑定'
  return (
    <div className="space-y-4">
      <div className="grid gap-3 sm:grid-cols-2 xl:grid-cols-[repeat(auto-fit,minmax(210px,1fr))]">
        {git ? (
          <>
            {!hidden.has('changes') && <StatusBlock tone={git.conflicted ? 'error' : dirty ? 'warn' : 'ok'} icon={FileDiffIcon} label="工作区"
              value={dirty ? dirty + ' 项改动' : '干净'} hint={git.conflicted ? git.conflicted + ' 项冲突' : git.branch}
              onClick={() => onOpen('changes')} />}
            {!hidden.has('branches') && <StatusBlock tone={!git.upstream ? 'neutral' : git.ahead ? 'warn' : git.behind ? 'info' : 'ok'}
              icon={ArrowUpDown} label="与远端同步"
              value={!git.upstream ? '没有上游分支' : git.ahead || git.behind ? git.ahead + ' 待推送 · ' + git.behind + ' 落后' : '已同步'}
              hint={git.upstream} onClick={() => onOpen('branches')} />}
          </>
        ) : (
          <StatusBlock tone="info" icon={FolderOpen} label="项目来源" value={binding}
            hint={location || '可先做计划或整理资料'} onClick={() => onOpen('settings')} />
        )}
        {local && (
          <StatusBlock tone={!local.loaded ? 'neutral' : bad ? 'error' : 'info'} icon={MonitorPlay} label="本机运行"
            value={!local.loaded ? '正在核对…' : local.services.length ? running + '/' + local.services.length + ' 运行中' : '未托管'}
            hint={bad ? '有服务需要检查' : '查看本机服务'} onClick={() => onOpen('services')} />
        )}
        {canDeploy && (
          <StatusBlock tone={stats?.bad ? 'error' : 'neutral'} icon={Rocket} label="部署"
            value={stats ? stats.total ? stats.running + '/' + stats.total + ' 运行中' : '没有实例' : project.kind === 'deploy' ? '未取得统计' : '未配置'}
            hint={stats?.bad ? stats.bad + ' 个实例需要检查' : stats?.unknown ? stats.unknown + ' 个实例运行状态未知' : '查看实例与巡检'} onClick={() => onOpen('deploy')} />
        )}
      </div>
      <div className="grid gap-4 lg:grid-cols-2">
        {git ? (
          !hidden.has('commits') && <RecentCommits key={JSON.stringify([project.id, project.local_dir, git.head_sha, git.branch])} projectId={project.id} onOpen={onOpen} />
        ) : (
          <Card title={remote ? '远端仓库' : '项目工作区'}>
            <p className="break-all text-[13px] text-muted">{location || (onBindLocal
              ? '尚未关联代码。绑定目录后可以继续使用原有任务和里程碑。'
              : '尚未关联代码。可以直接使用任务和里程碑。')}</p>
            <div className="mt-3 flex flex-wrap gap-2">
              {onClone && <button type="button" className="ui-btn" onClick={onClone}>克隆到本机</button>}
              {onBindLocal && <button type="button" className="ui-btn" onClick={onBindLocal}>{project.local_dir ? '更换路径' : '绑定本机路径'}</button>}
              <button type="button" className="ui-btn" onClick={() => onOpen('plan')}>打开计划</button>
            </div>
          </Card>
        )}
        <div className="space-y-4">
          <Card title="项目资料" actions={<button type="button" className="ui-btn ui-btn-sm" onClick={() => onOpen('resources')}>查看资料</button>}>
            <p className="text-[13px] text-muted">
              {project.links?.length || 0} 个常用链接 · {project.note_id ? '已设置笔记关联' : '未关联笔记'}
              {location ? ' · 仓库文档' : ''}
            </p>
          </Card>
          {!hidden.has('extensions') && <OverviewSections project={project} onOpen={onOpen} />}
          {status && !hidden.has('scripts') && <PinnedScriptsCard project={project} onOpenRun={onOpenScriptRun} />}
        </div>
      </div>
      {!hidden.has('extensions') && <DetailPanels project={project} onOpen={onOpen} />}
    </div>
  )
}

/** 接收 projectId（稳定项目标识）和 onOpen（导航回调），返回最多六条提交。失败可单独重试，切换路径后丢弃迟到结果。 */
function RecentCommits({ projectId, onOpen }: { projectId: string; onOpen: (tab: DetailTab) => void }) {
  const [recent, setRecent] = useState<Commit[] | null>(null)
  const [failed, setFailed] = useState(false)
  const [attempt, setAttempt] = useState(0)
  useEffect(() => {
    const control = new AbortController()
    setFailed(false)
    projectsApi.log(projectId, { limit: 6 }, control.signal).then(
      rows => { if (!control.signal.aborted) setRecent(rows) },
      () => { if (!control.signal.aborted) setFailed(true) },
    )
    return () => control.abort()
  }, [projectId, attempt])
  return (
      <Card
        title="最近提交"
        flush
        actions={
          <button type="button" className="ui-btn ui-btn-ghost h-7 px-2 text-[12px]" onClick={() => onOpen('commits')}>
            全部提交
          </button>
        }
      >
        {failed ? (
          <div className="flex items-center gap-2 p-5 text-[13px] text-muted">
            提交读取失败
            <button type="button" className="ui-btn ui-btn-sm" onClick={() => setAttempt(n => n + 1)}>重试</button>
          </div>
        ) : recent === null ? (
          <div className="p-5 text-[13px] text-muted">加载中…</div>
        ) : recent.length === 0 ? (
          <div className="p-5 text-[13px] text-muted">还没有提交</div>
        ) : (
          recent.map((c) => (
            <div key={c.sha} className="flex items-center gap-3 border-b border-hairline-soft px-5 py-2.5 last:border-b-0">
              <GitCommitHorizontal className="h-4 w-4 shrink-0 text-muted-soft" />
              <span className="min-w-0 flex-1 truncate text-[13px] text-ink">{c.subject}</span>
              <span className="hidden max-w-[25%] truncate text-[12px] text-muted sm:block">{c.author}</span>
              <span className="shrink-0 text-right text-[12px] text-muted">{relTime(c.at)}</span>
              <span className="hidden shrink-0 font-mono text-[11.5px] text-muted-soft sm:block">{shortSha(c.sha)}</span>
            </div>
          ))
        )}
      </Card>
  )
}

/** 接收 project（当前项目）与 onOpen（导航回调），返回插槽协议载荷。未知页签回到计划，外部输入不能触发执行。 */
function panelPayload(project: HubProject, onOpen: (t: DetailTab) => void): ProjectPanelPayload {
  return { projectId: project.id, projectName: project.name, kind: project.kind || '', noteId: project.note_id || '', openTab: (t) => onOpen(referenceTab('tab:' + t)) }
}

/** 接收项目和导航回调，返回概览卡片插槽。没有贡献者时为空。 */
function OverviewSections({ project, onOpen }: { project: HubProject; onOpen: (t: DetailTab) => void }) {
  const payload = useMemo(() => panelPayload(project, onOpen), [project, onOpen])
  return <DeferredSection><div data-project-key-scope="external" className="contents"><SlotPanels slot="projects.detail.cards" payload={payload} /></div></DeferredSection>
}

/** 接收项目和导航回调，返回全宽详情插槽。没有贡献者时为空。 */
function DetailPanels({ project, onOpen }: { project: HubProject; onOpen: (t: DetailTab) => void }) {
  const payload = useMemo(() => panelPayload(project, onOpen), [project, onOpen])
  return <DeferredSection><div data-project-key-scope="external" className="contents"><SlotPanels slot="projects.detail.panels" payload={payload} /></div></DeferredSection>
}

// ---------------------------------------------------------------- commits

/** 接收 project（当前项目）、seq（手动刷新序号）和 head（本机提交）。返回历史、源码和多来源比较视图，未绑定目录时保留原提交界面。 */
function RepositoryHistory({ project, seq, head }: { project: HubProject; seq: number; head?: string }) {
  const [view, setView] = useState<'log' | 'source' | 'compare'>('log')
  const files = useCapability(CAP.fileBrowser)
  const enabled = !!project.local_dir && files.available
  const active = enabled ? view : 'log'
  const visibility = useResourceVisibility()
  // 文件读取权限恢复后由用户重新选择源码或比较，避免旧页面重新打开正文。切网或后台恢复只允许从新基线读取。
  useLayoutEffect(() => { if (!enabled) setView('log') }, [enabled])
  const key = JSON.stringify([project.id, project.local_dir, project.updated_at, seq, head, visibility])
  return <div data-project-history={project.id} className="space-y-3">
    {enabled && <div className="flex flex-wrap gap-2">
      <button type="button" className="ui-btn ui-btn-sm" aria-pressed={active === 'log'} onClick={() => setView('log')}>提交记录</button>
      <button type="button" className="ui-btn ui-btn-sm" aria-pressed={active === 'source'} onClick={() => setView('source')}>浏览源码</button>
      <button type="button" className="ui-btn ui-btn-sm" aria-pressed={active === 'compare'} onClick={() => setView('compare')}>比较</button>
    </div>}
    {active === 'log' ? <CommitsTab key={project.local_dir} projectId={project.id} githubRepo={project.github_repo} seq={seq} head={head} /> :
      !visibility ? null : <Suspense fallback={<p>正在载入…</p>}>
        {active === 'compare' ? <CompareBrowser key={key} project={project} /> :
          <SourceBrowser key={key} project={project} renderCommit={sha => <CommitView key={sha} projectId={project.id} sha={sha} />} />}
      </Suspense>}
  </div>
}

/** 接收 projectId（项目）、githubRepo（远端身份）、seq（刷新代数）和 head（当前提交），返回历史、过滤与提交详情。
 * 本机历史和平台状态分别取消。平台失败只移除状态标记，本机错误允许在原过滤条件下重试。 */
function CommitsTab({ projectId, githubRepo, seq, head }: { projectId: string; githubRepo: string; seq: number; head?: string }) {
  const [ci, setCi] = useState<Record<string, CommitCI>>({})
  useEffect(() => {
    setCi({})
    if (!githubRepo) return
    const request = new AbortController()
    ciApi.commits(projectId, request.signal).then(
      result => { if (!request.signal.aborted) setCi(result) },
      () => { if (!request.signal.aborted) setCi({}) },
    )
    return () => request.abort()
  }, [projectId, githubRepo, seq])
  const [all, setAll] = useState(false)
  const [q, setQ] = useState('')
  const [author, setAuthor] = useState('')
  const [pathFilter, setPathFilter] = useState('')
  const [debounced, setDebounced] = useState({ q: '', author: '', path: '' })
  useEffect(() => {
    // 空白变化和初次挂载不应再次请求第一页，否则会取消尚在读取的慢仓库。
    const t = setTimeout(() => {
      const next = { q: q.trim(), author: author.trim(), path: pathFilter.trim() }
      setDebounced(old => old.q === next.q && old.author === next.author && old.path === next.path ? old : next)
    }, 280)
    return () => clearTimeout(t)
  }, [q, author, pathFilter])

  const [feed, setFeed] = useState<CommitFeed | null>(null)
  const [loading, setLoading] = useState(false)
  const [error, setError] = useState('')
  const [stale, setStale] = useState(false)
  const [selected, setSelected] = useState<string | null>(null)
  const history = useRef<AbortController | null>(null)

  /** 接收 prior（当前列表，空时从首页开始），返回本页请求 Promise。
   * 请求失败保留已看到的列表与筛选栏。引用或边界变化时只允许重新从首页读取，不拼接不同时间的历史。
   */
  const load = useCallback(async (prior: CommitFeed | null) => {
    history.current?.abort()
    const request = new AbortController()
    history.current = request
    setLoading(true)
    setError('')
    setStale(false)
    if (!prior) {
      setFeed(null)
      setSelected(null)
    }
    try {
      const page = await projectsApi.commitPage(projectId, {
        skip: prior?.count ?? 0, cursor: prior?.next, all, ...debounced,
      }, request.signal)
      if (request.signal.aborted) return
      setFeed(appendCommits(prior, page, !!(debounced.q || debounced.author || debounced.path)))
    } catch (reason) {
      if (request.signal.aborted) return
      setStale((reason as { status?: number })?.status === 409)
      setError(reason instanceof Error ? reason.message : '提交读取失败')
    } finally {
      if (history.current === request) {
        history.current = null
        setLoading(false)
      }
    }
  }, [projectId, all, debounced])

  /** 无参数，无返回值。取消单次读取，仍可沿原游标继续或修改筛选条件。 */
  function cancelPage() {
    history.current?.abort()
    history.current = null
    setLoading(false)
    setError('已取消读取提交记录。')
  }

  useEffect(() => {
    void load(null)
    return () => {
      history.current?.abort()
      history.current = null
    }
  }, [load, seq, head])
  const count = feed?.count ?? 0
  return (
    <div className="space-y-3">
      <div className="flex flex-wrap items-center gap-2">
        <input
          className="ui-input h-8 min-w-[160px] flex-1 text-[12.5px]"
          placeholder="搜索提交说明（关键词 / #任务号）"
          value={q}
          onChange={(e) => setQ(e.target.value)}
        />
        <input
          className="ui-input h-8 w-36 text-[12.5px]"
          placeholder="按作者过滤"
          value={author}
          onChange={(e) => setAuthor(e.target.value)}
        />
        <input
          className="ui-input h-8 w-44 font-mono text-[12px]"
          placeholder="按路径过滤，如 web/src"
          value={pathFilter}
          onChange={(e) => setPathFilter(e.target.value)}
        />
        {(q || author || pathFilter) && (
          <button
            type="button"
            className="ui-btn ui-btn-ghost h-8 px-2 text-[12px]"
            onClick={() => {
              setQ('')
              setAuthor('')
              setPathFilter('')
            }}
          >
            清空
          </button>
        )}
      </div>
    <div className="grid items-start gap-5 xl:grid-cols-[minmax(0,1fr)_minmax(0,1.1fr)]">
      <Card
        flush
        title={`${count}${feed?.next ? '+' : ''} 个提交`}
        actions={<Segmented options={[{ value: 'head', label: '当前分支' }, { value: 'all', label: '全部分支' }]} value={all ? 'all' : 'head'} onChange={(v) => setAll(v === 'all')} />}
      >
        {feed && count > 0 && <CommitWindow feed={feed} ci={ci} selected={selected} select={setSelected} />}
        {error && <Notice tone={stale ? 'info' : 'error'} action={
          <button type="button" className="ui-btn ui-btn-sm" onClick={() => void load(stale ? null : feed)}>
            {stale ? '从头刷新' : '重试'}
          </button>
        }>{error}</Notice>}
        {loading ? <div role="status" className="flex items-center justify-center gap-2 p-3 text-xs text-muted">
          <Loader2 className="h-3.5 w-3.5 animate-spin" />读取提交中…
          <button type="button" className="ui-btn ui-btn-sm" onClick={cancelPage}>取消读取</button>
        </div> : !error && feed?.next ? (
          <div className="p-3 text-center">
            <button type="button" className="ui-btn ui-btn-ghost text-[12px]" onClick={() => void load(feed)}>加载更多</button>
          </div>
        ) : !error && !count && <div className="p-5 text-[13px] text-muted">没有匹配的提交</div>}
      </Card>
      <div className="xl:sticky xl:top-4">
        {selected ? <CommitView key={selected} projectId={projectId} sha={selected} /> : <EmptyState icon={GitCommitHorizontal} title="选择一个提交" description="查看提交说明和每个文件的改动" />}
      </div>
    </div>
    </div>
  )
}

/** 接收 projectId（项目）和 sha（当前提交），返回提交正文、文件变更或独立重试提示。选择变化后取消旧请求。 */
function CommitView({ projectId, sha }: { projectId: string; sha: string }) {
  const { notify } = useShell()
  const [d, setD] = useState<CommitDetail | null>(null)
  const [error, setError] = useState('')
  const [attempt, setAttempt] = useState(0)
  useEffect(() => {
    const request = new AbortController()
    setD(null)
    setError('')
    projectsApi.commit(projectId, sha, request.signal).then(
      detail => { if (!request.signal.aborted) setD(detail) },
      () => { if (!request.signal.aborted) setError('提交详情暂时无法读取') },
    )
    return () => request.abort()
  }, [projectId, sha, attempt])
  if (error) return <Notice tone="error" action={
    <button type="button" className="ui-btn ui-btn-sm" onClick={() => setAttempt(n => n + 1)}>重试</button>
  }>{error}</Notice>
  if (!d) return <div className="p-5 text-[13px] text-muted">加载中…</div>
  const adds = d.files.reduce((n, f) => n + f.additions, 0)
  const dels = d.files.reduce((n, f) => n + f.deletions, 0)
  return (
    <Card flush>
      <div className="space-y-2 border-b border-hairline-soft px-5 py-4">
        <div className="text-[14px] font-semibold text-ink">{d.subject}</div>
        {d.body && <pre className="whitespace-pre-wrap font-sans text-[13px] leading-relaxed text-body">{d.body}</pre>}
        <div className="flex flex-wrap items-center gap-x-3 gap-y-1 text-[12px] text-muted">
          <span>
            {d.author} &lt;{d.author_email}&gt;
          </span>
          <span>{new Date(d.at).toLocaleString()}</span>
          <button type="button" className="font-mono hover:text-ink" title="复制完整 SHA" onClick={() => copyText(d.sha).then((ok) => notify(ok ? '已复制 SHA' : COPY_FAILED, !ok))}>
            {shortSha(d.sha)}
          </button>
          {d.parents.length > 1 && <Tag>合并提交</Tag>}
          <span className="ml-auto font-mono">
            {d.files.length} 个文件 <span className="text-tone-ok">+{adds}</span> <span className="text-tone-error">−{dels}</span>
          </span>
        </div>
      </div>
      <div className="max-h-[62vh] overflow-y-auto p-4">
        <DiffList files={d.files} />
      </div>
    </Card>
  )
}
