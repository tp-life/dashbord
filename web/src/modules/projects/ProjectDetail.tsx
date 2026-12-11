import { useCallback, useEffect, useMemo, useState, type ReactNode } from 'react'
import {
  ArrowDown,
  ArrowUp,
  ArrowUpDown,
  Archive,
  CheckCircle2,
  ChevronDown,
  ChevronRight,
  Circle,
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
  RefreshCw,
  Rocket,
  Tag as TagIcon,
  Trash2,
  Upload,
} from 'lucide-react'
import { api } from '../../api'
import type { Deployment } from '../../types'
import { useShell } from '../../shell/context'
import { openLink, useLiveEvent } from '../../shell/live'
import { Card, EmptyState, Notice, Page, PageHeader, Pill, RowMenu, Segmented, Tag, type Tone } from '../../ui/kit'
import { HostLink } from '../tailscale/frp/FrpPages'
import { DiffList, FileHeader, PatchBody } from './DiffView'
import { GRAPH_COLORS, layoutGraph } from './graph'
import { CITab, StateIcon } from './CITab'
import { ScriptsTab } from './ScriptsTab'
import { LocalRunCard, type ProjectLocal } from './LocalRunCard'
import { ReadmeCard } from './ReadmeCard'
import { ProjectAssetsCard } from '../assets/ProjectAssetsCard'
import { OpenButton, ReleaseDialog } from './ProjectTools'
import { ProjectAvatar, StatusBlock } from './visual'
import { FolderPickerModal } from '../deploy/components/FolderPickerModal'
import { CloneProjectDialog } from './CloneProjectDialog'
import { dueLabel, PlanTab, type PlanFocus } from './PlanTab'
import { openOccurrence, scheduleApi, todoApi, type Occurrence, type ScheduleTodo, type TodoList } from '../schedule/api'
import { SourceIcon } from '../schedule/views'
import { EventDialog } from '../schedule/EventDialog'
import { PromoteTodoDialog, TodoDialog } from '../schedule/TodoDialog'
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
  type FileChange,
  type FileDiff,
  type GitRef,
  type GitStatus,
  type HubProject,
  type RemoteOp,
  ciApi,
  type CommitCI,
} from './api'
import { copyText, COPY_FAILED } from '../../ui/clipboard'

export type DetailTab = 'overview' | 'plan' | 'commits' | 'changes' | 'branches' | 'scripts' | 'ci' | 'deploy'

export const TABS: { value: DetailTab; label: string }[] = [
  { value: 'overview', label: '概览' },
  { value: 'plan', label: '计划' },
  { value: 'commits', label: '提交' },
  { value: 'changes', label: '改动' },
  { value: 'branches', label: '分支' },
  { value: 'scripts', label: '命令' },
  { value: 'ci', label: 'CI' },
  { value: 'deploy', label: '部署' },
]
// A service without a local repository (Docker image, adopted service): only deploy and plan.
const REPOLESS_TABS: DetailTab[] = ['deploy', 'plan']
// A remote-reference project (not yet cloned locally): overview, plan, GitHub CI and deploy.
const REMOTE_REF_TABS: DetailTab[] = ['overview', 'plan', 'ci', 'deploy']
// A local non-Git project (e.g. compiled binary or dist/ directory): deploy first, plus overview, scripts and plan.
const LOCAL_NONGIT_TABS: DetailTab[] = ['deploy', 'overview', 'scripts', 'plan']

const OP_LABEL: Record<RemoteOp, string> = { fetch: 'Fetch', pull: 'Pull', push: 'Push' }

export function ProjectDetail({
  project,
  focus,
  onConsumeFocus,
  onChanged,
  onRemoved,
  renderDeploy,
  onTab,
  local,
}: {
  project: HubProject
  focus?: PlanFocus | null
  onConsumeFocus?: (seq: number) => void
  onChanged: (p: HubProject) => void
  onRemoved: (id: string) => void
  /** The 部署 tab (rendered by the deploy controller, which owns its dialogs). */
  renderDeploy: (focus?: PlanFocus | null) => ReactNode
  /** Reports the open tab (so "back" can return to it). */
  onTab?: (t: DetailTab) => void
  /** 本机运行 (projects with a local directory). */
  local?: ProjectLocal
}) {
  const { notify, confirm } = useShell()
  const remoteRef = isRemoteRef(project)
  const repoless = !project.local_dir && !remoteRef
  const hasLocal = !!project.local_dir
  const initialLocalNonGit = hasLocal && !remoteRef && !!project.git && !project.git.is_repo && !project.git.error
  const homeTab: DetailTab = repoless || (project.kind === 'deploy' && initialLocalNonGit) ? 'deploy' : 'overview'
  const [tab, setTab] = useState<DetailTab>(homeTab)
  const [status, setStatus] = useState<GitStatus | null>(null)
  const [statusErr, setStatusErr] = useState('')
  const [running, setRunning] = useState<RemoteOp | null>(null)
  const [opOutput, setOpOutput] = useState<{ op: RemoteOp; ok: boolean; text: string } | null>(null)
  const [seq, setSeq] = useState(0) // bumps after remote ops so tabs reload
  const [cloning, setCloning] = useState(false)
  const [bindingLocal, setBindingLocal] = useState(false)
  const [bindingBusy, setBindingBusy] = useState(false)

  const loadStatus = useCallback(async () => {
    if (!project.local_dir) return
    try {
      const st = await projectsApi.status(project.id)
      setStatus(st)
      setStatusErr('')
    } catch (e: any) {
      setStatus(null)
      setStatusErr(e.message)
    }
  }, [project.id, project.local_dir])

  useEffect(() => {
    setStatus(null)
    setStatusErr('')
    setOpOutput(null)
    const isPlainLocalDeploy =
      project.kind === 'deploy' && !!project.local_dir && !isRemoteRef(project) && !!project.git && !project.git.is_repo && !project.git.error
    setTab(isPlainLocalDeploy || (!project.local_dir && !isRemoteRef(project)) ? 'deploy' : 'overview')
    loadStatus()
  }, [project.id, loadStatus])
  // A task / milestone reference (calendar, reminder) opens the plan.
  useEffect(() => {
    if (!focus) return
    if (focus.ref.startsWith('tab:')) {
      setTab(focus.ref.slice(4) as DetailTab)
      onConsumeFocus?.(focus.seq)
    } else if (focus.ref === 'deploy' || focus.ref.startsWith('deploy:')) setTab('deploy')
    else if (focus.ref.startsWith('run:')) setTab('ci')
    else if (focus.ref.startsWith('script:')) setTab('scripts')
    else if (focus.ref === 'release') {
      setTab('branches')
      onConsumeFocus?.(focus.seq)
    } else setTab('plan')
  }, [focus, onConsumeFocus])
  const handleTabChange = useCallback(
    (next: DetailTab) => {
      if (focus) onConsumeFocus?.(focus.seq)
      setTab(next)
    },
    [focus, onConsumeFocus],
  )
  const focusRun = focus?.ref.startsWith('run:') ? Number(focus.ref.slice(4)) : null
  const focusScript = focus?.ref.startsWith('script:') ? focus.ref.slice(7) : null
  const planFocus = focus && /^(task|milestone):/.test(focus.ref) ? focus : null
  const [releasing, setReleasing] = useState(false)
  useEffect(() => onTab?.(tab), [tab, onTab])

  // Re-read when the window regains focus: the user probably committed in their editor.
  useEffect(() => {
    const on = () => document.visibilityState === 'visible' && loadStatus()
    document.addEventListener('visibilitychange', on)
    return () => document.removeEventListener('visibilitychange', on)
  }, [loadStatus])

  const runOp = async (op: RemoteOp) => {
    setRunning(op)
    setOpOutput(null)
    try {
      const res = await projectsApi.remote(project.id, op)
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

  const g = status || project.git
  const localNonGit = hasLocal && !remoteRef && !!g && !g.is_repo && !g.error
  const dirtyCount = g ? g.changed + g.untracked + (g.conflicted || 0) : 0
  const webUrl = remoteWebUrl(project)
  const canCloneRemote = !!(project.repo_remote || project.github_repo)
  const localMissing = hasLocal && canCloneRemote && (statusErr.includes('不存在') || statusErr.includes('no such file') || !!g?.error?.includes('本地目录不存在') || !!g?.error?.includes('本地路径不存在'))

  const bindDirectory = async (dir: string) => {
    setBindingLocal(false)
    setBindingBusy(true)
    try {
      const updated = await remoteApi.bindLocal(project.id, dir)
      onChanged(updated)
      notify(`已绑定本地路径：${updated.local_dir}`)
    } catch (e: any) {
      notify('绑定本地路径失败：' + e.message, true)
    } finally {
      setBindingBusy(false)
    }
  }

  const remove = () =>
    confirm({
      title: `移除项目「${project.name}」？`,
      description:
        project.kind === 'deploy'
          ? '这是一个部署项目：移除会同时删除它的部署实例记录与构建产物记录。本地目录和远程机器上的文件不会被删除。'
          : '只从面板中移除记录，本地目录和仓库不会被改动。',
      danger: true,
      confirmLabel: '移除',
      onConfirm: async () => {
        await projectsApi.remove(project.id)
        onRemoved(project.id)
      },
    })

  const setArchived = async (archived: boolean) => {
    try {
      onChanged(await projectsApi.meta(project.id, { archived }))
    } catch (e: any) {
      notify(e.message, true)
    }
  }

  return (
    <Page>
      <PageHeader
        title={
          <span className="flex items-center gap-3">
            <ProjectAvatar project={project} size={36} dim={project.archived} />
            {project.name}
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
                <span className="font-mono">{project.local_dir}</span>
              </>
            )}
            {hasLocal && g?.branch && (
              <span className="inline-flex items-center gap-1">
                <GitBranch className="h-3.5 w-3.5" />
                <span className="font-mono">{g.branch}</span>
                {g.upstream && <span className="text-muted-soft">→ {g.upstream}</span>}
              </span>
            )}
            {hasLocal && g && g.ahead > 0 && <Pill tone="warn">↑{g.ahead} 待推送</Pill>}
            {hasLocal && g && g.behind > 0 && <Pill tone="info">↓{g.behind} 落后</Pill>}
            {hasLocal && dirtyCount > 0 && <Pill tone="warn" dot>{dirtyCount} 个改动</Pill>}
            {hasLocal && g && !isDirty(g) && g.is_repo && g.ahead === 0 && g.behind === 0 && <Pill tone="ok" dot>干净</Pill>}
          </>
        }
        actions={
          <>
            {remoteRef && (
              <>
                <button type="button" className="ui-btn ui-btn-primary" onClick={() => setCloning(true)}>
                  <Download className="h-3.5 w-3.5" /> 一键克隆到本地
                </button>
                <button type="button" className="ui-btn" disabled={bindingBusy} onClick={() => setBindingLocal(true)}>
                  {bindingBusy ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <FolderOpen className="h-3.5 w-3.5" />}
                  绑定本地目录
                </button>
              </>
            )}
            {hasLocal && <OpenButton project={project} />}
            {hasLocal && g?.is_repo && (['fetch', 'pull', 'push'] as RemoteOp[]).map((op) => {
              const Icon = op === 'fetch' ? RefreshCw : op === 'pull' ? Download : Upload
              return (
                <button
                  key={op}
                  type="button"
                  className="ui-btn"
                  disabled={!!running || !g?.is_repo}
                  onClick={() => {
                    if (op === 'push') {
                      confirm({
                        title: `推送到远端 · ${project.name}`,
                        description: `将当前分支「${g?.branch || 'HEAD'}」推送至远端仓库？`,
                        confirmLabel: '确认推送',
                        danger: false,
                        scene: 'git_push',
                        onConfirm: () => runOp('push'),
                      })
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
            {hasLocal && g?.is_repo && <button type="button" className="ui-btn" disabled={!g?.is_repo || !!running} onClick={() => setReleasing(true)} title="打标签、生成更新日志、推送并可创建 GitHub Release">
              <TagIcon className="h-3.5 w-3.5" />
              发布
            </button>}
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
                  hidden: repoless && project.service_type === 'legacy',
                  onClick: () => setBindingLocal(true),
                },
                {
                  label: '重新读取状态',
                  icon: RefreshCw,
                  hidden: !hasLocal,
                  onClick: () =>
                    projectsApi.refresh(project.id).then(
                      (p) => {
                        onChanged(p)
                        loadStatus()
                        setSeq((s) => s + 1)
                      },
                      (e) => notify(e.message, true),
                    ),
                },
                { label: project.archived ? '取消归档' : '归档', icon: project.archived ? ArchiveRestore : Archive, onClick: () => setArchived(!project.archived) },
                { label: '移除项目', icon: Trash2, danger: true, separator: true, onClick: remove },
              ]}
            />
          </>
        }
      />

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
            localMissing ? (
              <div className="flex items-center gap-1.5">
                <button type="button" className="ui-btn ui-btn-primary h-7 px-2.5 text-[12px]" onClick={() => setCloning(true)}>
                  <Download className="h-3 w-3" /> 一键克隆到本地
                </button>
                <button type="button" className="ui-btn h-7 px-2.5 text-[12px]" onClick={() => setBindingLocal(true)}>
                  <FolderOpen className="h-3 w-3" /> 重新绑定目录
                </button>
              </div>
            ) : undefined
          }
        >
          无法读取仓库：{statusErr}
        </Notice>
      )}

      <Segmented
        options={(repoless
          ? TABS.filter((t) => REPOLESS_TABS.includes(t.value)).sort((a, b) => REPOLESS_TABS.indexOf(a.value) - REPOLESS_TABS.indexOf(b.value))
          : remoteRef
            ? TABS.filter((t) => REMOTE_REF_TABS.includes(t.value)).sort((a, b) => REMOTE_REF_TABS.indexOf(a.value) - REMOTE_REF_TABS.indexOf(b.value))
            : localNonGit
              ? TABS.filter((t) => LOCAL_NONGIT_TABS.includes(t.value)).sort((a, b) => LOCAL_NONGIT_TABS.indexOf(a.value) - LOCAL_NONGIT_TABS.indexOf(b.value))
              : TABS
        ).map((t) => ({
          ...t,
          count: t.value === 'changes' && dirtyCount > 0 ? dirtyCount : undefined,
        }))}
        value={tab}
        onChange={handleTabChange}
      />

      {tab === 'overview' && (
        <Overview
          project={project}
          status={status}
          onChanged={onChanged}
          onOpen={handleTabChange}
          local={local}
          seq={seq}
          onClone={() => setCloning(true)}
          onBindLocal={() => setBindingLocal(true)}
          bindingBusy={bindingBusy}
        />
      )}
      {tab === 'plan' && <PlanTab projectId={project.id} focus={planFocus} onConsumeFocus={onConsumeFocus} />}
      {tab === 'commits' && <CommitsTab projectId={project.id} githubRepo={project.github_repo} seq={seq} />}
      {tab === 'scripts' && <ScriptsTab project={project} focusRun={focusScript} onRunLocal={local?.openRun} />}
      {releasing && (
        <ReleaseDialog
          project={project}
          onClose={() => setReleasing(false)}
          onDone={() => {
            setSeq((n) => n + 1)
            loadStatus()
          }}
        />
      )}
      {tab === 'ci' && <CITab project={project} onChanged={onChanged} focusRun={focusRun} />}
      {tab === 'changes' && <ChangesTab projectId={project.id} status={status} onReload={loadStatus} />}
      {tab === 'branches' && <BranchesTab projectId={project.id} seq={seq} />}
      {tab === 'deploy' && renderDeploy(focus && focus.ref.startsWith('deploy') ? focus : null)}
      {cloning && (
        <CloneProjectDialog
          project={project}
          onClose={() => setCloning(false)}
          onCloned={(p) => {
            onChanged(p)
            notify(`已克隆到本地：${p.local_dir}`)
          }}
        />
      )}
      <FolderPickerModal
        open={bindingLocal}
        initialPath={project.local_dir || '~/'}
        allowFile={!canCloneRemote && !g?.is_repo}
        title={canCloneRemote ? `绑定本地仓库目录 · ${project.name}` : `绑定本地路径（目录或单文件）· ${project.name}`}
        onClose={() => setBindingLocal(false)}
        onSelect={bindDirectory}
      />
    </Page>
  )
}

function opHint(op: RemoteOp): string {
  if (op === 'fetch') return '获取所有远端的最新提交（不改动工作区）'
  if (op === 'pull') return '只做快进更新（--ff-only）；分叉时会拒绝，需在终端处理'
  return '把当前分支推送到上游分支（不会强制推送）'
}

// ---------------------------------------------------------------- overview

function Overview({
  project,
  status,
  onChanged,
  onOpen,
  local,
  seq,
  onClone,
  onBindLocal,
  bindingBusy,
}: {
  project: HubProject
  status: GitStatus | null
  onChanged: (p: HubProject) => void
  onOpen: (t: DetailTab) => void
  local?: ProjectLocal
  seq?: number
  onClone: () => void
  onBindLocal: () => void
  bindingBusy?: boolean
}) {
  const remoteRef = isRemoteRef(project)
  const webUrl = remoteWebUrl(project)
  const [recent, setRecent] = useState<Commit[] | null>(null)
  const [deps, setDeps] = useState<Deployment[] | null>(null)
  const g = status || project.git
  const localNonGit = !!project.local_dir && !remoteRef && !!g && !g.is_repo && !g.error
  useEffect(() => {
    if (!remoteRef && project.local_dir && g?.is_repo) {
      projectsApi.log(project.id, { limit: 6 }).then(setRecent, () => setRecent([]))
    } else {
      setRecent([])
    }
    if (project.kind === 'deploy') api<Deployment[]>(`/api/deployments?project_id=${encodeURIComponent(project.id)}`).then(setDeps, () => setDeps([]))
    else setDeps(null)
  }, [project.id, project.kind, project.local_dir, remoteRef, g?.is_repo])

  const conflicted = g?.conflicted || 0
  const dirty = g ? g.changed + g.untracked : 0
  const svcs = local?.services || []
  const svcRunning = svcs.filter((x) => x.status.state === 'running').length
  const svcBad = svcs.filter((x) => x.status.state === 'failed' || x.status.state === 'not-found').length
  const depRunning = deps?.filter((d) => d.runtime_status === 'running').length || 0
  const depBad = deps?.filter((d) => d.runtime_status === 'failed' || d.runtime_status === 'stopped').length || 0
  const workTone: Tone = remoteRef ? 'info' : !g?.is_repo ? 'neutral' : g.error || conflicted > 0 ? 'error' : dirty > 0 ? 'warn' : 'ok'
  const syncTone: Tone = !g?.is_repo || !g.upstream ? 'neutral' : g.ahead > 0 ? 'warn' : g.behind > 0 ? 'info' : 'ok'
  const localTone: Tone = svcBad > 0 ? 'error' : svcs.length > 0 && svcRunning === svcs.length ? 'ok' : svcRunning > 0 ? 'info' : 'neutral'
  const deployTone: Tone = project.kind !== 'deploy' || !deps?.length ? 'neutral' : depBad > 0 ? 'error' : depRunning === deps.length ? 'ok' : 'warn'

  if (localNonGit) {
    return (
      <div className="space-y-5">
        <div className={`grid gap-4 sm:grid-cols-2 ${local ? 'xl:grid-cols-3' : ''}`}>
          <StatusBlock
            tone="info"
            icon={FolderOpen}
            label="本地路径（非 Git）"
            value={project.local_dir.split('/').filter(Boolean).pop() || project.local_dir}
            hint={<span className="font-mono">{project.local_dir}</span>}
            onClick={onBindLocal}
          />
          {local && (
            <StatusBlock
              tone={localTone}
              icon={MonitorPlay}
              label="本机运行"
              value={!local.loaded ? '…' : svcs.length === 0 ? '未托管' : svcBad > 0 ? `${svcBad} 个异常` : `${svcRunning}/${svcs.length} 运行中`}
              hint={svcs.length ? svcs.map((x) => x.name).join(' · ') : '可作为本机服务常驻运行'}
              onClick={svcs.length === 0 ? () => local.openRun() : undefined}
            />
          )}
          <StatusBlock
            tone={deployTone}
            icon={Rocket}
            label="远程部署"
            value={project.kind !== 'deploy' ? '未配置' : deps === null ? '…' : deps.length === 0 ? '没有实例' : depBad > 0 ? `${depBad} 个实例异常` : `${depRunning}/${deps.length} 运行中`}
            hint={project.kind === 'deploy' && deps?.length ? `${new Set(deps.map((d) => d.host_name)).size} 台机器` : '直接上传文件或目录到目标服务器运行'}
            onClick={() => onOpen('deploy')}
          />
        </div>

        <div className="grid gap-5 lg:grid-cols-[minmax(0,1.2fr)_minmax(0,1fr)]">
          <Card
            title="本地部署来源"
            accent="info"
            actions={
              <div className="flex items-center gap-1.5">
                <button type="button" className="ui-btn ui-btn-ghost h-7 px-2 text-[12px]" disabled={bindingBusy} onClick={onBindLocal}>
                  <FolderOpen className="h-3.5 w-3.5" /> 更换本地路径
                </button>
                <button type="button" className="ui-btn ui-btn-primary h-7 px-2.5 text-[12px]" onClick={() => onOpen('deploy')}>
                  <Rocket className="h-3.5 w-3.5" /> 前往部署
                </button>
              </div>
            }
          >
            <dl className="grid grid-cols-[auto_minmax(0,1fr)] gap-x-4 gap-y-2 text-[13px]">
              <dt className="text-muted">路径</dt>
              <dd className="truncate font-mono text-[12px]" title={project.local_dir}>
                {project.local_dir}
              </dd>
              <dt className="text-muted">模式</dt>
              <dd>{project.build_command ? '本地构建后上传' : '免构建直接上传（无需 Git）'}</dd>
              <dt className="text-muted">启动命令</dt>
              <dd className="truncate font-mono text-[12px]">{project.default_exec_start || '—'}</dd>
              <dt className="text-muted">远端目录</dt>
              <dd className="truncate font-mono text-[12px]">{project.default_remote_dir || '—'}</dd>
            </dl>
          </Card>

          <div className="space-y-5">
            <UpcomingCard projectId={project.id} onPlan={() => onOpen('plan')} />
            {local && <LocalRunCard local={local} />}
            <Card
              title="部署实例"
              accent={deployTone}
              actions={
                project.kind === 'deploy' ? (
                  <button type="button" className="ui-btn ui-btn-ghost h-7 px-2 text-[12px]" onClick={() => onOpen('deploy')}>
                    管理部署
                  </button>
                ) : undefined
              }
            >
              {project.kind !== 'deploy' ? (
                <div className="space-y-3 text-[13px] text-muted">
                  <p>尚未启用部署配置，点击配置后可直接上传到服务器运行。</p>
                  <button type="button" className="ui-btn" onClick={() => onOpen('deploy')}>
                    <Rocket className="h-3.5 w-3.5" /> 配置部署
                  </button>
                </div>
              ) : deps === null ? (
                <div className="text-[13px] text-muted">加载中…</div>
              ) : deps.length === 0 ? (
                <div className="text-[13px] text-muted">还没有部署实例，点击「管理部署」绑定目标服务器</div>
              ) : (
                <div className="space-y-2">
                  {deps.map((d) => (
                    <div key={d.id} className="flex items-center gap-2 text-[13px]">
                      <span className={`h-2 w-2 shrink-0 rounded-full ${d.runtime_status === 'running' ? 'bg-tone-ok-bright' : d.runtime_status === 'stopped' || d.runtime_status === 'failed' ? 'bg-tone-error-bright' : 'bg-tone-muted'}`} />
                      <HostLink hostId={d.host_id} name={d.host_name} />
                      {d.instance_name && <Tag>{d.instance_name}</Tag>}
                      <button type="button" className="ml-auto truncate font-mono text-[11.5px] text-muted hover:text-ink" onClick={() => onOpen('deploy')}>
                        {d.current_release || '未部署'}
                      </button>
                    </div>
                  ))}
                </div>
              )}
            </Card>
          </div>
        </div>
        <ProjectAssetsCard projectId={project.id} projectName={project.name} />
        <ReadmeCard project={project} refreshKey={seq} />
      </div>
    )
  }

  if (remoteRef) {
    return (
      <div className="space-y-5">
        <div className="ui-card flex flex-wrap items-center justify-between gap-4 border-tone-info-bright/50 bg-tone-info-soft/40 px-5 py-4">
          <div className="flex min-w-0 items-start gap-3.5">
            <span className="flex h-10 w-10 shrink-0 items-center justify-center rounded-xl bg-tone-info-soft text-tone-info-bright">
              <Cloud className="h-5 w-5" />
            </span>
            <div className="min-w-0">
              <div className="text-[14px] font-semibold text-ink">项目尚未克隆到本地（仅远程引用）</div>
              <div className="mt-0.5 flex flex-wrap items-center gap-x-3 gap-y-1 text-[12.5px] text-muted">
                <span className="truncate font-mono">{project.repo_remote || project.github_repo}</span>
                {webUrl && (
                  <a href={webUrl} target="_blank" rel="noreferrer" className="inline-flex items-center gap-1 text-tone-info hover:underline">
                    <ExternalLink className="h-3 w-3" /> 在远端仓库打开
                  </a>
                )}
              </div>
              <div className="mt-1 text-[12px] text-muted">
                当前可正常使用项目计划、任务与 GitHub CI；克隆到本地或绑定已有目录后，即可解锁 Git 状态、提交历史、Diff、脚本与本地运行。
              </div>
            </div>
          </div>
          <div className="flex shrink-0 flex-wrap items-center gap-2">
            <button type="button" className="ui-btn ui-btn-primary" onClick={onClone}>
              <Download className="h-3.5 w-3.5" /> 一键克隆到本地
            </button>
            <button type="button" className="ui-btn" disabled={bindingBusy} onClick={onBindLocal}>
              {bindingBusy ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <FolderOpen className="h-3.5 w-3.5" />}
              绑定已有本地目录
            </button>
          </div>
        </div>

        <div className="grid gap-5 lg:grid-cols-[minmax(0,1.2fr)_minmax(0,1fr)]">
          <UpcomingCard projectId={project.id} onPlan={() => onOpen('plan')} />
          <div className="space-y-5">
            <Card title="远程仓库" accent="info">
              <dl className="grid grid-cols-[auto_minmax(0,1fr)] gap-x-4 gap-y-2 text-[13px]">
                <dt className="text-muted">状态</dt>
                <dd className="text-tone-info">仅远程引用（未克隆）</dd>
                <dt className="text-muted">远端地址</dt>
                <dd className="truncate font-mono text-[12px]" title={project.repo_remote}>
                  {project.repo_remote || <span className="text-muted-soft">未设置</span>}
                </dd>
                <dt className="text-muted">远端链接</dt>
                <dd>
                  {webUrl ? (
                    <a className="font-mono text-[12px] text-tone-info hover:underline" href={webUrl} target="_blank" rel="noreferrer">
                      {project.github_repo || webUrl}
                    </a>
                  ) : (
                    <span className="text-muted-soft">—</span>
                  )}
                </dd>
                <dt className="text-muted">默认分支</dt>
                <dd className="font-mono text-[12px]">{project.default_branch || '—'}</dd>
              </dl>
            </Card>
            <Card
              title="部署"
              accent={deployTone}
              actions={
                project.kind === 'deploy' ? (
                  <button type="button" className="ui-btn ui-btn-ghost h-7 px-2 text-[12px]" onClick={() => onOpen('deploy')}>
                    管理部署
                  </button>
                ) : undefined
              }
            >
              {project.kind !== 'deploy' ? (
                <div className="space-y-3 text-[13px] text-muted">
                  <p>克隆代码到本地后，可配置构建产物并发布到一台或多台远程机器。</p>
                  <button type="button" className="ui-btn" onClick={() => onOpen('deploy')}>
                    <Rocket className="h-3.5 w-3.5" /> 配置部署
                  </button>
                </div>
              ) : deps === null ? (
                <div className="text-[13px] text-muted">加载中…</div>
              ) : deps.length === 0 ? (
                <div className="text-[13px] text-muted">还没有部署实例</div>
              ) : (
                <div className="space-y-2">
                  {deps.map((d) => (
                    <div key={d.id} className="flex items-center gap-2 text-[13px]">
                      <span className={`h-2 w-2 shrink-0 rounded-full ${d.runtime_status === 'running' ? 'bg-tone-ok-bright' : d.runtime_status === 'stopped' || d.runtime_status === 'failed' ? 'bg-tone-error-bright' : 'bg-tone-muted'}`} />
                      <HostLink hostId={d.host_id} name={d.host_name} />
                      {d.instance_name && <Tag>{d.instance_name}</Tag>}
                      <button type="button" className="ml-auto truncate font-mono text-[11.5px] text-muted hover:text-ink" onClick={() => onOpen('deploy')}>
                        {d.current_release || '未部署'}
                      </button>
                    </div>
                  ))}
                </div>
              )}
            </Card>
          </div>
        </div>
        <ProjectAssetsCard projectId={project.id} projectName={project.name} />
        <ReadmeCard project={project} refreshKey={seq} />
      </div>
    )
  }

  return (
    <div className="space-y-5">
    <div className={`grid gap-4 sm:grid-cols-2 ${local ? 'xl:grid-cols-4' : 'xl:grid-cols-3'}`}>
      <StatusBlock
        tone={workTone}
        icon={FileDiffIcon}
        label="工作区"
        value={!g?.is_repo ? '不是 Git 仓库' : g.error ? '读取失败' : conflicted > 0 ? `${conflicted} 个冲突` : dirty > 0 ? `${dirty} 个改动` : '干净'}
        hint={g?.error ? g.error : dirty > 0 ? `${g!.changed} 已修改 · ${g!.untracked} 未跟踪` : g?.head_at ? `最近提交 ${relTime(g.head_at)}` : undefined}
        onClick={g?.is_repo ? () => onOpen('changes') : undefined}
      />
      <StatusBlock
        tone={syncTone}
        icon={ArrowUpDown}
        label="与远端同步"
        value={!g?.is_repo ? '—' : !g.upstream ? '没有上游分支' : g.ahead || g.behind ? [g.ahead ? `↑${g.ahead} 待推送` : '', g.behind ? `↓${g.behind} 落后` : ''].filter(Boolean).join(' · ') : '已同步'}
        hint={g?.upstream ? <span className="font-mono">{g.branch} → {g.upstream}</span> : undefined}
        onClick={g?.is_repo ? () => onOpen('branches') : undefined}
      />
      {local && (
        <StatusBlock
          tone={localTone}
          icon={MonitorPlay}
          label="本机运行"
          value={!local.loaded ? '…' : svcs.length === 0 ? '未托管' : svcBad > 0 ? `${svcBad} 个异常` : `${svcRunning}/${svcs.length} 运行中`}
          hint={svcs.length ? svcs.map((x) => x.name).join(' · ') : '可作为本机服务常驻运行'}
          onClick={svcs.length === 0 ? () => local.openRun() : undefined}
        />
      )}
      <StatusBlock
        tone={deployTone}
        icon={Rocket}
        label="部署"
        value={project.kind !== 'deploy' ? '未配置' : deps === null ? '…' : deps.length === 0 ? '没有实例' : depBad > 0 ? `${depBad} 个实例异常` : `${depRunning}/${deps.length} 运行中`}
        hint={project.kind === 'deploy' && deps?.length ? `${new Set(deps.map((d) => d.host_name)).size} 台机器` : project.kind !== 'deploy' ? '构建产物并发布到机器' : undefined}
        onClick={() => onOpen('deploy')}
      />
    </div>
    <div className="grid gap-5 lg:grid-cols-[minmax(0,1.4fr)_minmax(0,1fr)]">
      <Card
        title="最近提交"
        flush
        actions={
          <button type="button" className="ui-btn ui-btn-ghost h-7 px-2 text-[12px]" onClick={() => onOpen('commits')}>
            全部提交
          </button>
        }
      >
        {recent === null ? (
          <div className="p-5 text-[13px] text-muted">加载中…</div>
        ) : recent.length === 0 ? (
          <div className="p-5 text-[13px] text-muted">还没有提交</div>
        ) : (
          recent.map((c) => (
            <div key={c.sha} className="flex items-center gap-3 border-b border-hairline-soft px-5 py-2.5 last:border-b-0">
              <GitCommitHorizontal className="h-4 w-4 shrink-0 text-muted-soft" />
              <span className="min-w-0 flex-1 truncate text-[13px] text-ink">{c.subject}</span>
              <span className="shrink-0 text-[12px] text-muted">{c.author}</span>
              <span className="w-20 shrink-0 text-right text-[12px] text-muted">{relTime(c.at)}</span>
              <span className="shrink-0 font-mono text-[11.5px] text-muted-soft">{shortSha(c.sha)}</span>
            </div>
          ))
        )}
      </Card>

      <div className="space-y-5">
        <UpcomingCard projectId={project.id} onPlan={() => onOpen('plan')} />
        {local && <LocalRunCard local={local} />}
        <Card title="仓库" accent={workTone}>
          <dl className="grid grid-cols-[auto_minmax(0,1fr)] gap-x-4 gap-y-2 text-[13px]">
            <dt className="text-muted">远端</dt>
            <dd className="truncate font-mono text-[12px]" title={project.repo_remote}>
              {project.repo_remote || <span className="text-muted-soft">未设置</span>}
            </dd>
            <dt className="text-muted">GitHub</dt>
            <dd>
              {project.github_repo ? (
                <a className="font-mono text-[12px] text-tone-info hover:underline" href={`https://github.com/${project.github_repo}`} target="_blank" rel="noreferrer">
                  {project.github_repo}
                </a>
              ) : (
                <span className="text-muted-soft">—</span>
              )}
            </dd>
            <dt className="text-muted">默认分支</dt>
            <dd className="font-mono text-[12px]">{project.default_branch || '—'}</dd>
            <dt className="text-muted">工作区</dt>
            <dd>
              {status ? (
                isDirty(status) ? (
                  <button type="button" className="text-tone-warn hover:underline" onClick={() => onOpen('changes')}>
                    {status.changed} 个改动 · {status.untracked} 个未跟踪
                  </button>
                ) : (
                  '干净'
                )
              ) : (
                '—'
              )}
            </dd>
            <dt className="text-muted">检查于</dt>
            <dd className="text-muted">{relTime(status?.checked_at || project.git?.checked_at) || '—'}</dd>
          </dl>
        </Card>

        <Card
          title="部署"
          accent={deployTone}
          actions={
            project.kind === 'deploy' ? (
              <button type="button" className="ui-btn ui-btn-ghost h-7 px-2 text-[12px]" onClick={() => onOpen('deploy')}>
                管理部署
              </button>
            ) : undefined
          }
        >
          {project.kind !== 'deploy' ? (
            <div className="space-y-3 text-[13px] text-muted">
              <p>这个项目还没有部署配置。配置后可以在本机构建产物，并部署到一台或多台机器。</p>
              <button type="button" className="ui-btn" onClick={() => onOpen('deploy')}>
                <Rocket className="h-3.5 w-3.5" /> 配置部署
              </button>
            </div>
          ) : deps === null ? (
            <div className="text-[13px] text-muted">加载中…</div>
          ) : deps.length === 0 ? (
            <div className="text-[13px] text-muted">还没有部署实例</div>
          ) : (
            <div className="space-y-2">
              {deps.map((d) => (
                <div key={d.id} className="flex items-center gap-2 text-[13px]">
                  <span className={`h-2 w-2 shrink-0 rounded-full ${d.runtime_status === 'running' ? 'bg-tone-ok-bright' : d.runtime_status === 'stopped' || d.runtime_status === 'failed' ? 'bg-tone-error-bright' : 'bg-tone-muted'}`} />
                  <HostLink hostId={d.host_id} name={d.host_name} />
                  {d.instance_name && <Tag>{d.instance_name}</Tag>}
                  <button
                    type="button"
                    className="ml-auto truncate font-mono text-[11.5px] text-muted hover:text-ink"
                    title="在「部署」标签中查看"
                    onClick={() => onOpen('deploy')}
                  >
                    {d.current_release || '未部署'}
                  </button>
                </div>
              ))}
            </div>
          )}
        </Card>
      </div>
    </div>
    <ProjectAssetsCard projectId={project.id} projectName={project.name} />
    <ReadmeCard project={project} refreshKey={seq} />
    </div>
  )
}

/** Next two weeks of this project's tasks, milestones, attached events, and linked personal todos. */
function UpcomingCard({ projectId, onPlan }: { projectId: string; onPlan: () => void }) {
  const { notify } = useShell()
  const [items, setItems] = useState<Occurrence[] | null>(null)
  const [linkedTodos, setLinkedTodos] = useState<ScheduleTodo[]>([])
  const [todoLists, setTodoLists] = useState<TodoList[]>([])
  const [showUndated, setShowUndated] = useState(false)
  const [dialog, setDialog] = useState<Occurrence | null>(null)
  const [todoDlg, setTodoDlg] = useState<ScheduleTodo | null>(null)
  const [promoteTodo, setPromoteTodo] = useState<ScheduleTodo | null>(null)
  const [seq, setSeq] = useState(0)

  const reload = useCallback(() => setSeq((n) => n + 1), [])

  useEffect(() => {
    const from = new Date()
    from.setHours(0, 0, 0, 0)
    const to = new Date(from)
    to.setDate(to.getDate() + 14)
    scheduleApi.occurrences(from, to).then(
      (all) => setItems(all.filter((o) => o.project_id === projectId && !o.done)),
      () => setItems([]),
    )
    todoApi.list({ project_id: projectId }).then(setLinkedTodos, () => setLinkedTodos([]))
    todoApi.lists().then((r) => setTodoLists(r.lists), () => {})
  }, [projectId, seq])

  useLiveEvent((m) => {
    if (m.type === 'schedule.changed' || m.type === 'projects.changed') reload()
  })

  const overdueTodos = useMemo(() => linkedTodos.filter((t) => !!t.overdue && !t.done), [linkedTodos])
  const undatedTodos = useMemo(() => linkedTodos.filter((t) => !t.due_at && !t.done), [linkedTodos])
  // Avoid duplicating a dated overdue todo that already appears in today's occurrences window.
  const upcomingItems = useMemo(() => {
    if (!items) return null
    const overdueIds = new Set(overdueTodos.map((t) => t.id))
    return items.filter((o) => !(o.source === 'todo' && o.ref && overdueIds.has(o.ref)))
  }, [items, overdueTodos])

  const toggleTodo = async (id: string, title: string) => {
    try {
      const res = await todoApi.toggle(id, true)
      if (res.next) notify(`已完成「${title}」，已生成下次待办`)
      else notify(`已完成待办：${title}`)
      reload()
    } catch (e: any) {
      notify('更新待办失败：' + e.message, true)
    }
  }

  return (
    <Card
      title="近期安排"
      description="逾期待办、未来 14 天的任务、里程碑与关联日程"
      actions={
        <button type="button" className="ui-btn ui-btn-ghost h-7 px-2 text-[12px]" onClick={onPlan}>
          计划
        </button>
      }
    >
      {upcomingItems === null ? (
        <div className="text-[13px] text-muted">加载中…</div>
      ) : upcomingItems.length === 0 && overdueTodos.length === 0 && undatedTodos.length === 0 ? (
        <div className="text-[13px] text-muted">没有安排</div>
      ) : (
        <div className="space-y-2.5">
          {overdueTodos.length > 0 && (
            <div className="space-y-1.5">
              {overdueTodos.map((t) => (
                <div key={`ov:${t.id}`} className="flex w-full items-center gap-2 text-left text-[13px]">
                  <span className="w-24 shrink-0 text-[12px] font-medium text-tone-error">
                    {t.due_at ? dueLabel(t.due_at, t.all_day) : ''} · 逾期
                  </span>
                  <button
                    type="button"
                    onClick={() => void toggleTodo(t.id, t.title)}
                    className="shrink-0 text-tone-error hover:opacity-80"
                    title="勾选完成待办"
                    aria-label="勾选完成待办"
                  >
                    <Circle className="h-3.5 w-3.5" />
                  </button>
                  <button type="button" onClick={() => setTodoDlg(t)} className="min-w-0 flex-1 truncate text-left text-body hover:text-ink">
                    {t.title}
                  </button>
                </div>
              ))}
            </div>
          )}

          {upcomingItems.length > 0 && (
            <div className="space-y-1.5">
              {upcomingItems.slice(0, 8).map((o) => (
                <div key={o.id + o.start} className="flex w-full items-center gap-2 text-left text-[13px]">
                  <span className="w-24 shrink-0 text-[12px] text-muted">{dueLabel(o.start, o.all_day)}</span>
                  {o.source === 'todo' && o.ref ? (
                    <button
                      type="button"
                      onClick={() => void toggleTodo(o.ref!, o.title)}
                      className="shrink-0 text-[var(--cal-todo-solid)] hover:opacity-80"
                      title="勾选完成待办"
                      aria-label="勾选完成待办"
                    >
                      {o.done ? <CheckCircle2 className="h-3.5 w-3.5" /> : <Circle className="h-3.5 w-3.5" />}
                    </button>
                  ) : (
                    <SourceIcon o={o} />
                  )}
                  <button
                    type="button"
                    className="min-w-0 flex-1 truncate text-left text-body hover:text-ink"
                    onClick={() =>
                      openOccurrence(o, setDialog, (occ) => {
                        if (occ.ref) todoApi.get(occ.ref).then(setTodoDlg, () => {})
                      })
                    }
                  >
                    {o.title}
                  </button>
                </div>
              ))}
            </div>
          )}

          {undatedTodos.length > 0 && (
            <div className={upcomingItems.length > 0 || overdueTodos.length > 0 ? 'border-t border-hairline-soft pt-2' : ''}>
              <div className="flex items-center justify-between">
                <button
                  type="button"
                  onClick={() => setShowUndated((v) => !v)}
                  className="inline-flex items-center gap-1 text-[12px] font-medium text-muted hover:text-ink"
                >
                  {showUndated ? <ChevronDown className="h-3.5 w-3.5" /> : <ChevronRight className="h-3.5 w-3.5" />}
                  关联的个人待办（无日期）
                  <span className="font-mono text-[11px]">{undatedTodos.length}</span>
                </button>
                <button
                  type="button"
                  onClick={() => openLink({ module: 'schedule', tab: 'todos' })}
                  className="text-[11.5px] text-muted hover:text-primary"
                >
                  去待办
                </button>
              </div>
              {showUndated && (
                <div className="mt-1.5 space-y-1 pl-1">
                  {undatedTodos.map((t) => (
                    <div key={t.id} className="flex items-center gap-2 text-[12.5px]">
                      <button
                        type="button"
                        onClick={() => void toggleTodo(t.id, t.title)}
                        className="shrink-0 text-[var(--cal-todo-solid)] hover:opacity-80"
                        title="勾选完成"
                        aria-label="勾选完成"
                      >
                        <Circle className="h-3.5 w-3.5" />
                      </button>
                      <button type="button" onClick={() => setTodoDlg(t)} className="min-w-0 flex-1 truncate text-left text-body hover:text-ink">
                        {t.title}
                      </button>
                    </div>
                  ))}
                </div>
              )}
            </div>
          )}
        </div>
      )}
      {dialog && <EventDialog event={dialog} onClose={() => setDialog(null)} onSaved={reload} />}
      {todoDlg && (
        <TodoDialog
          todo={todoDlg}
          lists={todoLists}
          onClose={() => setTodoDlg(null)}
          onSaved={reload}
          onPromote={(td) => setPromoteTodo(td)}
        />
      )}
      {promoteTodo && <PromoteTodoDialog todo={promoteTodo} onClose={() => setPromoteTodo(null)} onPromoted={reload} />}
    </Card>
  )
}

// ---------------------------------------------------------------- commits

const PAGE = 100
const ROW_H = 34
const LANE_W = 12

function CommitsTab({ projectId, githubRepo, seq }: { projectId: string; githubRepo: string; seq: number }) {
  const [ci, setCi] = useState<Record<string, CommitCI>>({})
  useEffect(() => {
    if (githubRepo) ciApi.commits(projectId).then(setCi, () => setCi({}))
  }, [projectId, githubRepo, seq])
  const [all, setAll] = useState(false)
  const [commits, setCommits] = useState<Commit[]>([])
  const [more, setMore] = useState(true)
  const [loading, setLoading] = useState(false)
  const [error, setError] = useState('')
  const [selected, setSelected] = useState<string | null>(null)

  const load = useCallback(
    async (skip: number) => {
      setLoading(true)
      try {
        const page = await projectsApi.log(projectId, { skip, limit: PAGE, all })
        setCommits((c) => (skip === 0 ? page : [...c, ...page]))
        setMore(page.length === PAGE)
        setError('')
      } catch (e: any) {
        setError(e.message)
      } finally {
        setLoading(false)
      }
    },
    [projectId, all],
  )
  useEffect(() => {
    setSelected(null)
    load(0)
  }, [load, seq])

  const rows = useMemo(() => layoutGraph(commits), [commits])
  const width = Math.max(1, ...rows.map((r) => Math.max(r.above.length, r.below.length, r.lane + 1))) * LANE_W + 8

  if (error) return <Notice tone="error">{error}</Notice>
  return (
    <div className="grid items-start gap-5 xl:grid-cols-[minmax(0,1fr)_minmax(0,1.1fr)]">
      <Card
        flush
        title={`${commits.length}${more ? '+' : ''} 个提交`}
        actions={<Segmented options={[{ value: 'head', label: '当前分支' }, { value: 'all', label: '全部分支' }]} value={all ? 'all' : 'head'} onChange={(v) => setAll(v === 'all')} />}
      >
        <div className="max-h-[70vh] overflow-y-auto">
          {commits.map((c, i) => {
            const r = rows[i]
            return (
              <button
                key={c.sha}
                type="button"
                onClick={() => setSelected(c.sha)}
                className={`flex w-full items-center gap-2 pr-4 text-left ${selected === c.sha ? 'bg-surface-sunken' : 'hover:bg-surface'}`}
                style={{ height: ROW_H }}
              >
                <GraphCell row={r} width={width} />
                <span className="min-w-0 flex-1 truncate text-[13px] text-ink">
                  {c.refs?.map((ref) => (
                    <RefChip key={ref} name={ref} />
                  ))}
                  {c.subject}
                </span>
                {ci[c.sha] ? (
                  <span
                    role="link"
                    title={`GitHub Actions：${ci[c.sha].runs} 次运行，点击在 GitHub 打开`}
                    onClick={(e) => {
                      e.stopPropagation()
                      window.open(ci[c.sha].url, '_blank', 'noopener')
                    }}
                  >
                    <StateIcon state={ci[c.sha].state} className="h-3.5 w-3.5" />
                  </span>
                ) : (
                  <span className="w-3.5 shrink-0" />
                )}
                <span className="hidden w-24 shrink-0 truncate text-[12px] text-muted sm:block">{c.author}</span>
                <span className="w-20 shrink-0 text-right text-[12px] text-muted">{relTime(c.at)}</span>
              </button>
            )
          })}
          {more && (
            <div className="p-3 text-center">
              <button type="button" className="ui-btn ui-btn-ghost text-[12px]" disabled={loading} onClick={() => load(commits.length)}>
                {loading && <Loader2 className="h-3.5 w-3.5 animate-spin" />}加载更多
              </button>
            </div>
          )}
          {!loading && commits.length === 0 && <div className="p-5 text-[13px] text-muted">还没有提交</div>}
        </div>
      </Card>
      <div className="xl:sticky xl:top-4">
        {selected ? <CommitView projectId={projectId} sha={selected} /> : <EmptyState icon={GitCommitHorizontal} title="选择一个提交" description="查看提交说明和每个文件的改动" />}
      </div>
    </div>
  )
}

function RefChip({ name }: { name: string }) {
  const head = name.startsWith('HEAD -> ')
  const label = head ? name.slice(8) : name.replace(/^tag: /, '')
  const tag = name.startsWith('tag: ')
  const remote = !head && !tag && label.includes('/')
  return (
    <span
      className={`mr-1.5 inline-flex items-center gap-0.5 rounded px-1 align-[1px] font-mono text-[10.5px] leading-4 ${
        head ? 'bg-tone-info text-white' : tag ? 'bg-tone-warn-soft text-tone-warn' : remote ? 'bg-surface-sunken text-muted' : 'bg-tone-info-soft text-tone-info'
      }`}
    >
      {tag && <TagIcon className="h-2.5 w-2.5" />}
      {label}
    </span>
  )
}

function GraphCell({ row, width }: { row: ReturnType<typeof layoutGraph>[number]; width: number }) {
  const x = (l: number) => 8 + l * LANE_W
  const mid = ROW_H / 2
  const col = (l: number) => GRAPH_COLORS[l % GRAPH_COLORS.length]
  const sha = row.above[row.lane]
  return (
    <svg width={width} height={ROW_H} className="shrink-0">
      {row.above.map((s, i) => {
        if (!s) return null
        if (i === row.lane) return row.fresh ? null : <line key={'a' + i} x1={x(i)} y1={0} x2={x(i)} y2={mid} stroke={col(i)} strokeWidth={2} />
        if (s === sha) return <path key={'m' + i} d={`M${x(i)} 0 C${x(i)} ${mid / 2},${x(row.lane)} ${mid / 2},${x(row.lane)} ${mid}`} fill="none" stroke={col(i)} strokeWidth={2} />
        return <line key={'p' + i} x1={x(i)} y1={0} x2={x(i)} y2={ROW_H} stroke={col(i)} strokeWidth={2} />
      })}
      {row.parentLanes.map((pl, k) =>
        pl === row.lane ? (
          <line key={'d' + k} x1={x(pl)} y1={mid} x2={x(pl)} y2={ROW_H} stroke={col(pl)} strokeWidth={2} />
        ) : (
          <path key={'d' + k} d={`M${x(row.lane)} ${mid} C${x(row.lane)} ${mid + mid / 2},${x(pl)} ${mid + mid / 2},${x(pl)} ${ROW_H}`} fill="none" stroke={col(pl)} strokeWidth={2} />
        ),
      )}
      <circle cx={x(row.lane)} cy={mid} r={4} fill="var(--color-canvas, #fff)" stroke={col(row.lane)} strokeWidth={2} />
    </svg>
  )
}

function CommitView({ projectId, sha }: { projectId: string; sha: string }) {
  const { notify } = useShell()
  const [d, setD] = useState<CommitDetail | null>(null)
  const [error, setError] = useState('')
  useEffect(() => {
    setD(null)
    setError('')
    projectsApi.commit(projectId, sha).then(setD, (e) => setError(e.message))
  }, [projectId, sha])
  if (error) return <Notice tone="error">{error}</Notice>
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

// ---------------------------------------------------------------- changes

function ChangesTab({ projectId, status, onReload }: { projectId: string; status: GitStatus | null; onReload: () => void }) {
  const [sel, setSel] = useState<{ path: string; staged: boolean } | null>(null)
  const [diff, setDiff] = useState<FileDiff | null>(null)
  const [error, setError] = useState('')
  const files = status?.files || []
  const groups = useMemo(() => {
    const staged = files.filter((f) => f.staged && f.kind !== 'untracked' && f.kind !== 'conflict')
    const unstaged = files.filter((f) => f.worktree !== '.' && f.kind !== 'untracked' && f.kind !== 'conflict')
    return [
      { key: 'conflict', title: '冲突', items: files.filter((f) => f.kind === 'conflict'), staged: false },
      { key: 'staged', title: '已暂存', items: staged, staged: true },
      { key: 'unstaged', title: '未暂存', items: unstaged, staged: false },
      { key: 'untracked', title: '未跟踪', items: files.filter((f) => f.kind === 'untracked'), staged: false },
    ].filter((gp) => gp.items.length > 0)
  }, [files])

  useEffect(() => {
    if (!sel) {
      setDiff(null)
      return
    }
    setDiff(null)
    setError('')
    projectsApi.workDiff(projectId, sel.path, sel.staged).then(setDiff, (e) => setError(e.message))
  }, [projectId, sel, status])

  if (!status) return <div className="text-[13px] text-muted">加载中…</div>
  if (files.length === 0) return <EmptyState icon={GitCommitHorizontal} title="工作区是干净的" description="没有未提交的改动" />
  return (
    <div className="grid items-start gap-5 xl:grid-cols-[minmax(0,0.8fr)_minmax(0,1.4fr)]">
      <Card
        flush
        title={`${files.length} 个文件`}
        description="提交与暂存请在编辑器或终端中完成"
        actions={
          <button type="button" className="ui-btn ui-btn-ghost h-7 px-2 text-[12px]" onClick={onReload}>
            <RefreshCw className="h-3.5 w-3.5" /> 刷新
          </button>
        }
      >
        <div className="max-h-[70vh] overflow-y-auto">
          {groups.map((gp) => (
            <div key={gp.key}>
              <div className="ui-eyebrow bg-surface px-4 py-1.5">
                {gp.title} · {gp.items.length}
              </div>
              {gp.items.map((f) => (
                <ChangeRow key={gp.key + f.path} f={f} active={sel?.path === f.path && sel.staged === gp.staged} onClick={() => setSel({ path: f.path, staged: gp.staged })} />
              ))}
            </div>
          ))}
        </div>
      </Card>
      <div className="xl:sticky xl:top-4">
        {error ? (
          <Notice tone="error">{error}</Notice>
        ) : !sel ? (
          <EmptyState icon={GitCommitHorizontal} title="选择一个文件" description="查看它与上次提交的差异" />
        ) : !diff ? (
          <div className="text-[13px] text-muted">加载中…</div>
        ) : (
          <div className="overflow-hidden rounded-md border border-hairline">
            <div className="bg-surface px-3 py-2">
              <FileHeader diff={diff} />
            </div>
            <div className="max-h-[66vh] overflow-y-auto border-t border-hairline">
              <PatchBody diff={diff} />
            </div>
          </div>
        )}
      </div>
    </div>
  )
}

const KIND_MARK: Record<FileChange['kind'], { m: string; cls: string }> = {
  modified: { m: 'M', cls: 'text-tone-warn' },
  added: { m: 'A', cls: 'text-tone-ok' },
  deleted: { m: 'D', cls: 'text-tone-error' },
  renamed: { m: 'R', cls: 'text-tone-info' },
  typechange: { m: 'T', cls: 'text-tone-warn' },
  untracked: { m: 'U', cls: 'text-tone-ok' },
  conflict: { m: '!', cls: 'text-tone-error' },
}

function ChangeRow({ f, active, onClick }: { f: FileChange; active: boolean; onClick: () => void }) {
  const mark = KIND_MARK[f.kind]
  const slash = f.path.lastIndexOf('/')
  return (
    <button type="button" onClick={onClick} className={`flex w-full items-center gap-2.5 px-4 py-1.5 text-left ${active ? 'bg-surface-sunken' : 'hover:bg-surface'}`}>
      <span className={`w-3 shrink-0 font-mono text-[12px] font-semibold ${mark.cls}`}>{mark.m}</span>
      <span className="min-w-0 flex-1 truncate font-mono text-[12.5px]" title={f.orig_path ? `${f.orig_path} → ${f.path}` : f.path}>
        <span className="text-ink">{f.path.slice(slash + 1)}</span>
        {slash > 0 && <span className="ml-2 text-muted-soft">{f.path.slice(0, slash)}</span>}
      </span>
    </button>
  )
}

// ---------------------------------------------------------------- branches

function BranchesTab({ projectId, seq }: { projectId: string; seq: number }) {
  const [refs, setRefs] = useState<GitRef[] | null>(null)
  const [error, setError] = useState('')
  useEffect(() => {
    projectsApi.refs(projectId).then(setRefs, (e) => setError(e.message))
  }, [projectId, seq])
  if (error) return <Notice tone="error">{error}</Notice>
  if (!refs) return <div className="text-[13px] text-muted">加载中…</div>
  const sections: { kind: GitRef['kind']; title: string }[] = [
    { kind: 'local', title: '本地分支' },
    { kind: 'remote', title: '远程分支' },
    { kind: 'tag', title: '标签' },
  ]
  return (
    <div className="space-y-5">
      {sections.map((s) => {
        const items = refs.filter((r) => r.kind === s.kind)
        if (items.length === 0) return null
        return (
          <Card key={s.kind} title={`${s.title} · ${items.length}`} flush>
            {items.slice(0, 200).map((r) => (
              <div key={r.kind + r.name} className="flex flex-wrap items-center gap-x-3 gap-y-1 border-b border-hairline-soft px-3.5 py-2 last:border-b-0 sm:flex-nowrap sm:px-5">
                {s.kind === 'tag' ? <TagIcon className="h-3.5 w-3.5 shrink-0 text-muted-soft" /> : <GitBranch className="h-3.5 w-3.5 shrink-0 text-muted-soft" />}
                <span className={`min-w-0 flex-1 truncate font-mono text-[12.5px] sm:w-56 sm:flex-none sm:shrink-0 ${r.current ? 'font-semibold text-tone-info' : 'text-ink'}`}>
                  {r.name}
                  {r.current && ' ●'}
                </span>
                {r.track && (
                  <span className="shrink-0 font-mono text-[11px] text-muted">
                    {r.track.replace('[', '').replace(']', '').replace('ahead ', '↑').replace('behind ', '↓').replace('gone', '上游已删除')}
                  </span>
                )}
                <span className="hidden min-w-0 flex-1 truncate text-[12.5px] text-muted sm:inline">{r.subject}</span>
                <span className="shrink-0 text-right text-[12px] text-muted sm:w-20">{relTime(r.at)}</span>
              </div>
            ))}
          </Card>
        )
      })}
      <p className="text-[12px] text-muted">
        <ArrowUp className="inline h-3 w-3" /> 领先 / <ArrowDown className="inline h-3 w-3" /> 落后于上游分支。切换和新建分支请在编辑器或终端中完成。
      </p>
    </div>
  )
}
