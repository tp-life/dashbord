/** 项目 CI 展示平台能力、选中提交与独立运行证据。任何重试和取消必须重新确认。 */
import { useExecutionScope } from './useExecutionScope'
import { useResourceWindow, useResourceSuspension } from './useResourceVisibility'
import { LinkedTasks } from './LinkedTasks'
import { LocalCICheck } from './LocalCICheck'
import { Artifacts, JobComparison } from './CIRunEvidence'
import { checkRunPage, exactRun, matchesApproval, matchesDispatch, previousRun, runCommands, sameAttempt } from './ciComparison'
import { CAP, useCapability } from './runtime'
import { useCallback, useEffect, useLayoutEffect, useRef, useState } from 'react'
import {
  Ban,
  CheckCircle2,
  ChevronDown,
  ChevronRight,
  CircleDashed,
  ExternalLink,
  FileCode2,
  KeyRound,
  Loader2,
  MinusCircle,
  Eye,
  Pencil,
  Play,
  Plus,
  RefreshCw,
  RotateCcw,
  ScrollText,
  XCircle,
} from 'lucide-react'
import { useSettingsChanged, useShell } from './runtime'
import { useLiveEvent } from './runtime'
import { Dialog, Field } from './runtime'
import { Card, EmptyState, Notice, RowMenu, Segmented, Tag } from './runtime'
import {
  ciApi,
  fmtDuration,
  projectsApi,
  relTime,
  runState,
  shortSha,
  type CIDispatchPreview,
  type CISelection,
  type CIAction,
  type CIRunPage,
  type GitHubStatus,
  type HubProject,
  type Job,
  type LocalCI,
  type LocalWorkflow,
  type Workflow,
  type WorkflowRun,
  type WorkflowTemplate,
} from './api'
import { startPolling } from './runtime'
import { copyText, COPY_FAILED } from './runtime'
import { LogDialog } from './CILogDialog'

// ---------------------------------------------------------------- shared bits

const STATE_ICON = {
  unknown: { icon: CircleDashed, cls: 'text-muted', label: '结果未知' },
  running: { icon: Loader2, cls: 'animate-spin text-tone-info', label: '运行中' },
  success: { icon: CheckCircle2, cls: 'text-tone-ok', label: '通过' },
  failure: { icon: XCircle, cls: 'text-tone-error', label: '失败' },
  cancelled: { icon: Ban, cls: 'text-muted', label: '已取消' },
  skipped: { icon: MinusCircle, cls: 'text-muted-soft', label: '已跳过' },
  queued: { icon: CircleDashed, cls: 'text-muted', label: '排队中' },
} as const

/** 接收已归一的运行状态及可选样式，返回带文字标签的图标，未知结果有独立标记，无异常。 */
export function StateIcon({ state, className = 'h-4 w-4' }: { state: keyof typeof STATE_ICON; className?: string }) {
  const s = STATE_ICON[state]
  const Icon = s.icon
  return <Icon className={`${className} shrink-0 ${s.cls}`} aria-label={s.label} />
}

/** 接收作业或步骤的阶段和结论，返回图标状态。等待中的步骤与正在执行的步骤分开显示，无异常。 */
function stepState(s: { status: string; conclusion: string | null }): keyof typeof STATE_ICON {
  if (s.status === 'queued' || s.status === 'pending' || s.status === 'waiting') return 'queued'
  return runState(s)
}

const EVENT_LABEL: Record<string, string> = {
  push: '推送',
  pull_request: 'PR',
  workflow_dispatch: '手动',
  schedule: '定时',
  release: '发布',
}

// ---------------------------------------------------------------- tab

const TRIGGER_LABEL: Record<string, string> = {
  push: '推送',
  pull_request: 'PR',
  workflow_dispatch: '手动',
  schedule: '定时',
  release: '发布',
  workflow_call: '被调用',
}

/** CI 页签接收项目、可选的运行深链或版本目标与清除回调。 */
interface CIProps {
  project: HubProject; onChanged: (p: HubProject) => void; focusRun?: number | null
  selection?: CISelection; clearSelection: () => void
}

/** 接收 props（CIProps），返回当前绑定的工作流及运行面板。项目、目录或账号改变即卸载旧窗口，无异常。 */
export function CITab(props: CIProps) {
  const { id, local_dir, github_repo, repo_remote, git_account_id } = props.project
  return <CIWorkspace key={JSON.stringify([id, local_dir, github_repo, repo_remote, git_account_id])} {...props} />
}

/** 接收 CIProps 中的项目和定位信息，返回配置与记录。授权失败时仍保留可读信息和设置入口。 */
function CIWorkspace({ project, focusRun, selection, clearSelection }: CIProps) {
  const permission = useCapability(CAP.projectScripts)
  const { notify, openPanelSettings } = useShell()
  const [status, setStatus] = useState<GitHubStatus | null>(null)
  const [local, setLocal] = useState<LocalCI | null>(null)
  const [localErr, setLocalErr] = useState('')
  const [remote, setRemote] = useState<Workflow[] | null>(null)
  const [gen, setGen] = useState(false)
  const [dispatch, setDispatch] = useState<LocalWorkflow | 'gitlab' | null>(null)
  // 手动触发参数和票据仅属于当前可见窗口，隐藏或丢失连接后不可恢复。保留独立工作流编辑器的草稿。
  useResourceSuspension(() => setDispatch(null))
  const [viewing, setViewing] = useState<LocalWorkflow | null>(null)

  const localRequest = useRef(0)
  const statusRequest = useRef(0)

  /** 无参数，返回读取来源的 Promise。仅采纳最新响应，旧账号的请求不能恢复已撤销的授权。 */
  const loadLocal = useCallback(async () => {
    const ticket = ++localRequest.current
    try {
      const next = await ciApi.local(project.id)
      if (ticket !== localRequest.current) return
      setLocal(next)
      setLocalErr('')
    } catch (error: any) {
      if (ticket !== localRequest.current) return
      setLocal(null)
      setLocalErr(error.message)
    }
  }, [project.id])

  /** 无参数，返回异步刷新结果。只在登录配置改变或首次进入时重置账号，避免文件通知打断编辑。 */
  const refreshAccount = useCallback(async () => {
    const ticket = ++statusRequest.current
    setStatus(null)
    setLocal(null)
    setRemote(null)
    setDispatch(null)
    void loadLocal()
    const next = await ciApi.status().catch(() => null)
    if (ticket === statusRequest.current) setStatus(next)
  }, [loadLocal])
  useEffect(() => { void refreshAccount() }, [refreshAccount])
  useSettingsChanged('git', refreshAccount)
  const repo = local?.repo.github_repo || ''
  const provider = local?.provider || (repo ? 'github' : '')
  const providerLabel = local?.provider_label || (provider === 'github' ? 'GitHub' : '')
  const isGitHub = !provider || provider === 'github'
  const remoteRepoPath = local?.repo_path || repo
  const authed = !!local?.authed
  useEffect(() => {
    let active = true
    setRemote(null)
    if (!isGitHub || !repo || !authed) return
    // 平台查询可能比更换绑定慢。卸载或重读来源后忽略此前的响应，不能沿用其它仓库的运行条件。
    ciApi.workflows(project.id).then(
      (r) => { if (active) setRemote(r.workflows) },
      () => { if (active) setRemote(null) },
    )
    return () => { active = false }
  }, [project.id, isGitHub, repo, authed, local])
  const timer = useRef<ReturnType<typeof setTimeout> | null>(null)
  useLiveEvent((m) => {
    if (m.type !== 'projects.changed' && m.type !== 'reset' && m.type !== 'features.changed') return
    if (timer.current) clearTimeout(timer.current)
    // 重置或撤权立即清理确认。普通文件通知合并读取，保留未变化来源下的编辑内容。
    if (m.type === 'projects.changed') timer.current = setTimeout(loadLocal, 800)
    else void refreshAccount()
  })
  useEffect(() => () => { if (timer.current) clearTimeout(timer.current) }, [])

  // 本机文件编辑依赖目录，远端运行只要求已授权的来源。读取配置与历史不受写权限限制。
  const source = local?.source || ''
  const canEdit = permission.available && !!project.local_dir && !!local
  const canRun = permission.available && !project.archived && !!source && !!remoteRepoPath && authed
  useEffect(() => { if (!canEdit) setGen(false) }, [canEdit])
  useLayoutEffect(() => { setDispatch(null) }, [source, canRun])
  const remoteByPath = new Map((remote || []).map((w) => [w.path, w]))

  return (
    <div className="space-y-5">
      {!permission.available && <Notice tone="info">当前环境只允许查看 CI 配置和运行记录，无法修改脚本或触发流水线。</Notice>}
      <LocalCICheck key={project.id} project={project} purpose="manual" />
      <Card title="来源">
        {localErr ? (
          <Notice tone="error">{localErr}</Notice>
        ) : !local ? (
          <div className="text-[13px] text-muted">读取 git 配置…</div>
        ) : (
          <div className="grid gap-x-6 gap-y-2 text-[13px] sm:grid-cols-[auto_1fr]">
            <span className="text-muted">远端</span>
            <span className="min-w-0 truncate font-mono text-[12.5px]">
              {local.repo.remote ? (
                <>
                  {local.repo.remote_name && <span className="text-muted">{local.repo.remote_name} · </span>}
                  {local.repo.remote}
                </>
              ) : (
                <span className="text-muted">没有配置远端</span>
              )}
            </span>
            <span className="text-muted">{providerLabel || 'GitHub'} 仓库</span>
            <span className="flex min-w-0 flex-wrap items-center gap-2">
              {remoteRepoPath ? (
                <>
                  <a
                    className="font-mono text-tone-info hover:underline"
                    href={local.web_url ? (provider === 'gitlab' ? `${local.web_url}/-/pipelines` : `${local.web_url}/actions`) : `https://github.com/${remoteRepoPath}/actions`}
                    target="_blank"
                    rel="noreferrer"
                  >
                    {remoteRepoPath}
                  </a>
                  <span className="text-[12px] text-muted">{isGitHub ? (local.manual ? '手动填写' : '从 git 远端识别') : `${providerLabel} 平台`}</span>
                </>
              ) : (
                <ManualRepo projectId={project.id} onSaved={loadLocal} />
              )}
            </span>
            <span className="text-muted">{providerLabel || 'GitHub'} 账号</span>
            <span className="flex flex-wrap items-center gap-2">
              {isGitHub ? (
                status === null ? (
                  <span className="text-muted">检查中…</span>
                ) : authed ? (
                  <span>
                    {status.user ? `@${status.user}` : '已配置'}
                    <span className="text-muted">（{status.source === 'gh' ? 'gh CLI' : 'Token'}）</span>
                  </span>
                ) : (
                  <span className="text-tone-warn">未登录（查看运行记录与手动运行需要）</span>
                )
              ) : authed ? (
                <span>{local.account_name || '已配置 Token'}</span>
              ) : (
                <span className="text-tone-warn">未配置 Token（请在面板设置 › Git 账号配置）</span>
              )}
              <button type="button" className="ui-btn ui-btn-ghost h-7 px-2 text-[12px]" onClick={() => openPanelSettings('git')}>
                <KeyRound className="h-3.5 w-3.5" /> 前往面板设置
              </button>
            </span>
          </div>
        )}
      </Card>

      {isGitHub ? (
      <Card
        flush
        title="Workflows"
        description={project.local_dir ? `读取本地 ${'.github/workflows'}` : '项目尚未克隆到本地，显示远端 GitHub Workflows'}
        actions={
          canEdit ? (
            <button type="button" className="ui-btn h-8" onClick={() => setGen(true)}>
              <Plus className="h-3.5 w-3.5" /> 添加 CI 脚本
            </button>
          ) : undefined
        }
      >
        {!local ? (
          <div className="p-5 text-[13px] text-muted">加载中…</div>
        ) : !project.local_dir ? (
          remote === null ? (
            <div className="p-5 text-[13px] text-muted">{authed && repo ? '正在读取远端 Workflows…' : '配置 GitHub 凭据后可查看远端 Workflows 与运行记录'}</div>
          ) : remote.length === 0 ? (
            <div className="p-5 text-[13px] text-muted">远端仓库尚未配置 GitHub Actions Workflows</div>
          ) : (
            remote.map((rw) => (
              <div key={rw.id} className="flex items-center gap-3 border-b border-hairline-soft px-5 py-3 last:border-b-0">
                <FileCode2 className="h-4 w-4 shrink-0 text-muted-soft" />
                <span className="min-w-0 flex-1">
                  <span className="flex flex-wrap items-center gap-2">
                    <a
                      href={rw.html_url}
                      target="_blank"
                      rel="noreferrer"
                      className="text-[13px] font-medium text-ink hover:text-tone-info hover:underline"
                    >
                      {rw.name}
                    </a>
                    <span className="font-mono text-[11.5px] text-muted">{rw.path}</span>
                    {rw.state !== 'active' && <Tag>{rw.state}</Tag>}
                  </span>
                </span>
                <a href={rw.html_url} target="_blank" rel="noreferrer" className="ui-btn ui-btn-ghost h-7 shrink-0 px-2 text-[12px]">
                  <ExternalLink className="h-3.5 w-3.5" /> 查看
                </a>
              </div>
            ))
          )
        ) : local.workflows.length === 0 ? (
          <div className="p-5">
            <EmptyState
              icon={FileCode2}
              title="这个项目还没有 CI 脚本"
              description={canEdit ? '根据项目类型生成 GitHub Actions 工作流，写入后提交并推送即可运行' : '本地目录中没有可查看的工作流'}
              action={canEdit && (
                <button type="button" className="ui-btn ui-btn-primary" onClick={() => setGen(true)}>
                  <Plus className="h-3.5 w-3.5" /> 添加 CI 脚本
                </button>
              )}
            />
          </div>
        ) : (
          local.workflows.map((w) => {
            const rw = remoteByPath.get(w.path)
            const notPushed = remote !== null && !rw
            const disabled = rw && rw.state !== 'active'
            return (
              <div key={w.path} className="flex items-start gap-3 border-b border-hairline-soft px-5 py-3 last:border-b-0">
                <FileCode2 className="mt-0.5 h-4 w-4 shrink-0 text-muted-soft" />
                <span className="min-w-0 flex-1">
                  <span className="flex flex-wrap items-center gap-2">
                    <button type="button" className="text-[13px] font-medium text-ink hover:text-tone-info hover:underline" onClick={() => setViewing(w)} title="查看内容">
                      {w.name}
                    </button>
                    <span className="font-mono text-[11.5px] text-muted">{w.file}</span>
                    {notPushed && <Tag title="GitHub 上还没有这个文件，提交并推送后生效">未推送</Tag>}
                    {disabled && <Tag>{rw!.state === 'disabled_manually' ? '已在 GitHub 停用' : rw!.state}</Tag>}
                  </span>
                  {w.error ? (
                    <span className="mt-1 block text-[12px] text-tone-error">{w.error}</span>
                  ) : (
                    <span className="mt-1 flex flex-wrap items-center gap-x-3 gap-y-1 text-[12px] text-muted">
                      <span>触发：{w.triggers.map((t) => TRIGGER_LABEL[t] || t).join('、') || '无'}</span>
                      {w.branches && w.branches.length > 0 && <span>分支：{w.branches.join('、')}</span>}
                      {w.schedules && w.schedules.length > 0 && <span className="font-mono">cron {w.schedules.join(' / ')}</span>}
                      <span>作业：{w.jobs.join('、')}</span>
                    </span>
                  )}
                </span>
                <button type="button" className="ui-btn ui-btn-ghost h-7 shrink-0 px-2 text-[12px]" onClick={() => setViewing(w)}>
                  <Eye className="h-3.5 w-3.5" /> 查看
                </button>
                <button
                  type="button"
                  className="ui-btn h-7 shrink-0 px-2 text-[12px]"
                  disabled={!w.dispatchable || !canRun || notPushed || !!disabled}
                  title={
                    !permission.available ? '当前无权触发流水线' : !source ? '请升级宿主后重新加载' : !w.dispatchable
                      ? '没有 workflow_dispatch 触发器，不能手动运行'
                      : !repo
                        ? '没有 GitHub 仓库'
                        : !authed
                          ? '需要登录 GitHub'
                          : notPushed
                            ? '先提交并推送这个文件'
                            : '手动运行'
                  }
                  onClick={() => setDispatch(w)}
                >
                  <Play className="h-3.5 w-3.5" /> 运行
                </button>
              </div>
            )
          })
        )}
      </Card>
      ) : provider === 'gitlab' ? (
        <Card
          title="GitLab CI"
          description="读取本地 .gitlab-ci.yml 并对接 GitLab Pipelines"
          actions={
            canRun ? (
              <button type="button" className="ui-btn h-8" onClick={() => setDispatch('gitlab')}>
                <Play className="h-3.5 w-3.5" /> 触发 Pipeline
              </button>
            ) : undefined
          }
        >
          <div className="text-[13px] text-muted">
            {local?.workflows.length ? '已检测到本地 .gitlab-ci.yml，下方可直接查看 Pipelines、Jobs、日志与重试/取消。' : '本地目录未检测到 .gitlab-ci.yml（仍可查看远端 Pipelines 运行记录）。'}
          </div>
        </Card>
      ) : null}

      {remoteRepoPath && authed && !source && permission.available && (
        <Notice tone="info">当前宿主未提供 CI 来源，请升级后再手动运行。</Notice>
      )}
      {remoteRepoPath &&
        (!authed ? (
          <Notice tone="warn" action={<button type="button" className="ui-btn h-7 px-2 text-[12px]" onClick={() => openPanelSettings('git')}>前往面板设置 →</button>}>
            {isGitHub
              ? <>查看运行记录需要 GitHub 凭据：在终端执行 <code className="font-mono">gh auth login</code>（推荐），或在全局「面板设置 → GitHub 与 Git 账号」中填写 Personal Access Token。</>
              : `查看 ${providerLabel} CI 运行记录需要配置对应平台账号的 Access Token。`}
          </Notice>
        ) : (
          <Runs key={JSON.stringify([project.id, provider, source, remoteRepoPath, project.git_account_id, project.repo_remote, project.github_repo, selection?.target, selection?.sha])}
            expectedSource={source} expectedProvider={provider}
            project={project} focusRun={focusRun} selection={selection} clearSelection={clearSelection} webURL={local?.web_url} />
        ))}

      {gen && canEdit && (
        <TemplateDialog
          project={project}
          existing={new Set((local?.workflows || []).map((w) => w.file))}
          onClose={() => setGen(false)}
          onWritten={() => {
            setGen(false)
            loadLocal()
          }}
        />
      )}
      {viewing && (
        <WorkflowDialog
          key={JSON.stringify([viewing.file, canEdit])}
          writable={canEdit}
          project={project}
          workflow={viewing}
          repo={repo}
          branch={local?.repo.default_branch || ''}
          onClose={() => setViewing(null)}
          onSaved={loadLocal}
        />
      )}
      {dispatch && canRun && <DispatchDialog key={source} project={project} source={source} repository={remoteRepoPath} workflow={dispatch}
        onClose={() => setDispatch(null)} onDone={() => notify('平台已受理，请稍后查看运行记录')} />}
    </div>
  )
}

function ManualRepo({ projectId, onSaved }: { projectId: string; onSaved: () => void }) {
  const { notify } = useShell()
  const [repo, setRepo] = useState('')
  const ok = /^[\w.-]+\/[\w.-]+$/.test(repo.trim())
  const save = async () => {
    if (!ok) return
    try {
      await projectsApi.meta(projectId, { github_repo: repo.trim() })
      onSaved()
    } catch (e: any) {
      notify(e.message, true)
    }
  }
  return (
    <>
      <span className="text-[12px] text-muted">git 远端不是 GitHub。可手动指定：</span>
      <input className="ui-input h-7 w-48 font-mono text-[12px]" value={repo} onChange={(e) => setRepo(e.target.value)} placeholder="owner/name" onKeyDown={(e) => e.key === 'Enter' && save()} />
      <button type="button" className="ui-btn h-7 px-2 text-[12px]" disabled={!ok} onClick={save}>
        关联
      </button>
    </>
  )
}


/** 接收当前项目、来源与平台标识（string）、选定提交或运行、平台链接及清除回调，返回可分页运行列表。请求失败时保留上次核实时间，撤权后不展示旧内容。 */
function Runs({ project, expectedSource, expectedProvider, focusRun, selection, clearSelection, webURL }: {
  expectedSource: string; expectedProvider: string
  project: HubProject; focusRun?: number | null; selection?: CISelection; clearSelection: () => void; webURL?: string
}) {
  const { notify, confirm } = useShell()
  const permission = useCapability(CAP.projectScripts)
  const [scope, setScope] = useState<'all' | 'branch'>('all')
  const [page, setPage] = useState(1)
  const [data, setData] = useState<CIRunPage>()
  const [error, setError] = useState('')
  // 平台对象编号可能超过安全整数。使用十进制原文区分相邻运行，旧的数字导航只接受可精确表示的值。
  const [open, setOpen] = useState(Number.isSafeInteger(focusRun) ? String(focusRun) : '')
  const [busy, setBusy] = useState(false)
  const branch = project.git?.branch || ''
  const request = useRef<AbortController | null>(null)
  const source = data?.source || ''
  const provider = data?.provider || ''
  const supported = !data?.ci_unavailable && !!source && (provider === 'github' || provider === 'gitlab')
  const unavailable = data?.ci_unavailable ? data.ci_reason || '当前平台未开放运行接口' : ''
  const runs = data?.runs ?? null
  const windowScope = useResourceWindow()
  const { visibility } = windowScope
  // 同一行可先后发起多个操作。每次预览都分配独立对象，后一次选择会使之前的确认回调失效。
  const selectedRun = useRef<{ run: WorkflowRun } | null>(null)
  // 相同来源内也可能发生重试。只在选中运行变化时撤销确认，其他流水线的刷新不会打断本次操作。
  useLayoutEffect(() => {
    if (selectedRun.current && (!supported || error || !sameAttempt(runs, selectedRun.current.run))) selectedRun.current = null
  }, [runs, supported, error])
  // 宿主确认框可在列表卸载后继续存在。分页、来源、权限或失败状态变化都必须让旧确认失效。
  const isCurrent = useExecutionScope(JSON.stringify([project.id, source, webURL, scope, branch, page, visibility]),
    permission.available && !project.archived && supported && !!webURL && !error && !unavailable && !!visibility)
  const timer = useRef<ReturnType<typeof setTimeout> | null>(null)

  /** 无参数，返回 Promise<void>。分页、轮询与同步刷新仅允许最后一次响应写入界面，失败时旧运行不能继续操作。 */
  const load = useCallback(async () => {
    request.current?.abort()
    if (!visibility || document.hidden) return
    const next = new AbortController()
    request.current = next
    try {
      const res = await ciApi.runs(project.id, { branch: scope === 'branch' ? branch : undefined, page, selection }, next.signal)
      if (next.signal.aborted) return
      setData(checkRunPage(res, expectedSource, expectedProvider, selection))
      setError('')
    } catch (failure: any) {
      if (next.signal.aborted) return
      selectedRun.current = null
      setError(failure.message || '远端状态未知')
    }
  }, [project.id, expectedSource, expectedProvider, scope, branch, page, selection, visibility])
  useLayoutEffect(() => {
    selectedRun.current = null
    setData(undefined)
    setError('')
    void load()
    return () => {
      request.current?.abort()
      if (timer.current) clearTimeout(timer.current)
    }
  }, [load])
  useEffect(() => {
    if (Number.isSafeInteger(focusRun)) setOpen(String(focusRun))
  }, [focusRun])
  const active = !error && runs?.some(row => runState(row) === 'running')
  useEffect(() => {
    if (active) return startPolling(load, 15000, { immediate: false })
  }, [active, load])
  // 账号、项目或权限变化时先撤销在途请求并卸载日志。普通运行通知只刷新列表，
  // 由运行版本决定是否保留当前阅读位置，避免其它流水线的事件打断阅读。
  useSettingsChanged('git', () => {
    if (timer.current) clearTimeout(timer.current)
    selectedRun.current = null
    setData(undefined)
    void load()
  })
  useLiveEvent(event => {
    if (!['projects.changed', 'projects.ci', 'features.changed', 'reset'].includes(event.type)) return
    if (event.type !== 'projects.ci') {
      request.current?.abort()
      selectedRun.current = null
      setData(undefined)
    }
    if (timer.current) clearTimeout(timer.current)
    timer.current = setTimeout(load, 500)
  })

  /** 接收选定运行与操作类型，返回 Promise<void>。预览本身不会执行，显式确认后只提交一次，失败也重新读取平台。 */
  const act = async (run: WorkflowRun, action: CIAction) => {
    if (busy || !windowScope.isCurrent() || !isCurrent() || !sameAttempt(runs, run) || !runCommands(provider, run).includes(action)) return
    const choice = { run }
    selectedRun.current = choice
    const label = action === 'cancel' ? '取消运行' : action === 'rerun-failed' ? '重试失败作业' : '重新运行全部作业'
    setBusy(true)
    try {
      const plan = await ciApi.preview(project.id, run, source, action)
      if (!windowScope.isCurrent() || !isCurrent() || selectedRun.current !== choice) return
      if (!matchesApproval(plan, source, run, action, webURL)) throw new Error('仓库、运行目标或操作不匹配，请刷新并核对宿主版本')
      confirm({
        title: label + ' · ' + run.name + ' #' + run.run_number,
        description: [plan.repository, plan.account, plan.branch, plan.sha, plan.attempt ? '第 ' + plan.attempt + ' 次' : '',
          action === 'cancel' ? '会中止当前运行。' : '可能再次触发构建或发布。'].filter(Boolean).join(' · '),
        danger: true, confirmLabel: label,
        // 无参数，返回异步受理结果。确认票据已绑定原始快照，网络中断后不自动补发。
        onConfirm: async () => {
          if (!windowScope.isCurrent() || !isCurrent() || selectedRun.current !== choice) {
            notify('执行权限或运行列表已变化，请重新确认', true)
            return
          }
          selectedRun.current = null
          setBusy(true)
          try {
            const result = await ciApi.action(project.id, run, source, action, plan.approval)
            if (!windowScope.isCurrent() || !isCurrent()) return
            if (result?.accepted !== true) throw new Error('平台受理结果未知，请先核对运行记录')
            notify('平台已受理，请核对后续运行状态')
          } catch (failure: any) {
            if (windowScope.isCurrent() && isCurrent()) notify(failure.message || '操作结果未知，请在平台核对', true)
          } finally {
            setBusy(false)
            if (isCurrent()) void load()
          }
        },
      })
    } catch (failure: any) {
      if (selectedRun.current === choice) {
        selectedRun.current = null
        if (windowScope.isCurrent() && isCurrent()) notify(failure.message || '预览失败', true)
      }
    } finally {
      setBusy(false)
    }
  }

  return (
    <Card
      flush
      title="运行记录"
      actions={
        <>
          {branch && !selection && provider !== 'gitea' && (
            <Segmented
              options={[
                { value: 'all', label: '全部' },
                { value: 'branch', label: branch },
              ]}
              value={scope}
              onChange={(value: 'all' | 'branch') => { setScope(value); setPage(1) }}
            />
          )}
          <button type="button" className="ui-btn ui-btn-ghost h-8 px-2" onClick={load} title="刷新">
            <RefreshCw className="h-3.5 w-3.5" />
          </button>
        </>
      }
    >
      <div className="flex flex-wrap items-center gap-2 px-4 py-2 text-xs text-muted">
        {selection && <><code className="break-all">计划提交 {selection.sha}</code>
          <button type="button" className="ui-btn ui-btn-sm" onClick={clearSelection}>查看全部提交</button></>}
        {data?.checked_at && !unavailable && <span>上次取得记录 · {new Date(data.checked_at).toLocaleString()}</span>}
        {webURL && <a className="text-tone-info" href={webURL} target="_blank" rel="noreferrer">前往平台仓库</a>}
        {data && !supported && <span>当前来源只提供运行摘要，作业、产物、重试与取消请前往平台查看。</span>}
        {supported && provider === 'gitlab' && <span>此处仅支持重试失败作业，重新运行整条流水线请前往平台。</span>}
        {supported && !permission.available && <span>{permission.reason || '当前无权重试或取消运行'}</span>}
        {supported && !error && <div className="ml-auto flex items-center gap-2">
          <button type="button" className="ui-btn ui-btn-sm" disabled={page === 1} onClick={() => setPage(page - 1)}>上一页</button>
          <span>第 {page} 页</span>
          <button type="button" className="ui-btn ui-btn-sm" disabled={(runs?.length || 0) < (provider === 'github' ? 30 : 20)} onClick={() => setPage(page + 1)}>下一页</button>
        </div>}
      </div>
      {error ? (
        <div className="p-4">
          <Notice tone="error">{error}</Notice>
        </div>
      ) : unavailable ? (
        <div className="p-4">
          <Notice tone="info">{unavailable}</Notice>
        </div>
      ) : runs === null ? (
        <div className="p-5 text-[13px] text-muted">加载中…</div>
      ) : runs.length === 0 ? (
        <div className="p-5 text-[13px] text-muted">{selection ? '当前平台返回范围内没有匹配的提交，CI 结果未知。' : '本页没有运行记录'}</div>
      ) : (
        runs.map((r) => {
          const st = runState(r)
          const safeID = exactRun(r)
          const rowID = r.task_object_id || (safeID ? String(r.id) : '')
          const expanded = !!rowID && open === rowID
          const commands = safeID && !!webURL && !error && !busy && permission.available && !project.archived && supported ? runCommands(provider, r) : []
          return (
            <div key={source + '|' + (rowID || r.revision || r.html_url)} className="border-b border-hairline-soft last:border-b-0">
              <div className={`flex items-center gap-2 px-3.5 py-2.5 sm:gap-3 sm:px-5 ${expanded ? 'bg-surface' : 'hover:bg-surface'}`}>
                <button type="button" className="flex min-w-0 flex-1 items-center gap-2 text-left sm:gap-3" disabled={!rowID} onClick={() => setOpen(expanded ? '' : rowID)}>
                  {expanded ? <ChevronDown className="h-3.5 w-3.5 shrink-0 text-muted" /> : <ChevronRight className="h-3.5 w-3.5 shrink-0 text-muted" />}
                  <StateIcon state={st} />
                  <span className="min-w-0 flex-1">
                    <span className="block truncate text-[13px] text-ink">{r.display_title}</span>
                    <span className="mt-0.5 flex flex-wrap items-center gap-x-2 gap-y-0.5 text-[11.5px] text-muted">
                      <span>
                        {r.name} #{r.run_number}
                        {r.run_attempt > 1 && ` · 第 ${r.run_attempt} 次`}
                      </span>
                      <Tag mono>{r.head_branch}</Tag>
                      <span className="hidden sm:inline">{EVENT_LABEL[r.event] || r.event}</span>
                      <span className="font-mono">{shortSha(r.head_sha)}</span>
                      <span className="hidden sm:inline">@{r.actor?.login}</span>
                    </span>
                  </span>
                  <span className="hidden w-16 shrink-0 text-right font-mono text-[11.5px] text-muted sm:inline">{fmtDuration(r.run_started_at, r.status === 'completed' ? r.updated_at : null)}</span>
                  <span className="shrink-0 text-right text-[12px] text-muted sm:w-20">{relTime(r.created_at)}</span>
                </button>
                <RowMenu
                  size="sm"
                  items={[
                    { label: '在平台打开', icon: ExternalLink, hidden: !r.html_url, onClick: () => window.open(r.html_url, '_blank', 'noopener') },
                    { label: '重新运行失败的作业', icon: RotateCcw, hidden: !commands.includes('rerun-failed'), onClick: () => act(r, 'rerun-failed') },
                    { label: '全部重新运行', icon: RotateCcw, hidden: !commands.includes('rerun'), onClick: () => act(r, 'rerun') },
                    {
                      label: '取消运行',
                      icon: Ban,
                      danger: true,
                      hidden: !commands.includes('cancel'),
                      onClick: () => act(r, 'cancel'),
                    },
                  ]}
                />
              </div>
              {expanded && <div className="space-y-2 bg-surface px-4 pb-3 text-xs">
                <code className="break-all">提交 {r.head_sha || '未知'}</code>
                {r.html_url && <a className="ml-2 text-tone-info" href={r.html_url} target="_blank" rel="noreferrer">打开平台运行</a>}
                {source && (supported || provider === 'gitea') && !error && <LinkedTasks project={project.id}
                  target={{ kind: 'ci', source, object: r.task_object_id, page: r.html_url }} />}
                {!safeID && <p className="text-tone-warn">运行编号超出本机操作范围，请在平台查看作业。</p>}
                {safeID && supported && !error && <RunJobs key={[source, r.id, r.revision, r.run_attempt, r.head_sha].join('|')} projectId={project.id} source={source} provider={provider}
                  run={r} previous={previousRun(runs, r, provider)} />}
              </div>}
            </div>
          )
        })
      )}
    </Card>
  )
}

/** 接收项目、来源、平台、本次与前一次运行，返回作业、失败阶段、产物和比较。失败时只隐藏不可核实的作业。 */
function RunJobs({ projectId, source, provider, run, previous }: {
  projectId: string; source: string; provider: string; run: WorkflowRun; previous?: WorkflowRun
}) {
  const [jobs, setJobs] = useState<Job[] | null>(null)
  const [retry, setRetry] = useState(0)
  const [logID, setLogID] = useState<number>()
  const log = jobs?.find(job => job.id === logID && job.started_at)
  const [error, setError] = useState('')
  const active = runState(run) === 'running'
  useEffect(() => {
    let request: AbortController | undefined
    /** 无参数，返回读取 Promise。轮询重叠时取消上一轮，防止旧作业覆盖同号新尝试。 */
    const load = async () => {
      request?.abort()
      const next = new AbortController()
      request = next
      try {
        const rows = await ciApi.jobs(projectId, run.id, source, next.signal) ?? []
        if (next.signal.aborted) return
        setJobs(rows)
        // 作业消失后即使同号记录重新出现，也需要用户主动打开，不能恢复上一份选段。
        setLogID(id => rows.some(job => job.id === id && job.started_at) ? id : undefined)
        setError('')
      } catch (failure: any) {
        if (next.signal.aborted) return
        setJobs(null)
        setLogID(undefined)
        setError(failure.message || '作业不可用')
      }
    }
    void load()
    const stop = active ? startPolling(load, 10000, { immediate: false }) : undefined
    return () => { request?.abort(); stop?.() }
  }, [projectId, source, run.id, active, retry])
  const failed = jobs?.filter(job => runState(job) === 'failure') ?? []
  return (
    <div className="space-y-3">
      {error && <div className="flex flex-wrap items-center gap-2 text-tone-error" role="alert">{error}
        <button type="button" className="ui-btn min-h-11" onClick={() => { setError(''); setRetry(retry + 1) }}>重新加载作业</button>
      </div>}
      {!jobs && !error && <p>加载作业…</p>}
      {jobs?.length === 0 && <p>平台未列出作业，请在原始运行中核对。</p>}
      {!!jobs && jobs.length >= 100 && <p>最多展示前 100 项作业及相关产物。</p>}
      {failed.map(job => <p key={job.id} className="break-words text-tone-error">
        失败阶段 · {job.name} {job.steps?.filter(step => runState(step) === 'failure').map(step => step.name).join(' · ')}
      </p>)}
      <Artifacts projectId={projectId} source={source} run={run} jobs={jobs} provider={provider} />
      {jobs && (previous ? <JobComparison key={previous.revision} projectId={projectId} source={source} run={run} previous={previous} jobs={jobs} />
        : <p className="text-muted">本页没有同分支、同工作流的更早运行可比较。</p>)}
      {jobs?.map((j) => (
        <div key={j.id} className="rounded-md border border-hairline bg-canvas">
          <div className="flex flex-wrap items-center gap-2 px-3 py-2">
            <StateIcon state={stepState(j)} className="h-3.5 w-3.5" />
            <span className="min-w-0 flex-1 basis-28 break-all text-[12.5px] font-medium text-ink">{j.name}</span>
            <span className="font-mono text-[11px] text-muted">{fmtDuration(j.started_at, j.completed_at)}</span>
            <button type="button" className="ui-btn ui-btn-ghost min-h-11 px-2 text-xs" onClick={() => setLogID(j.id)} disabled={!j.started_at}>
              <ScrollText className="h-3 w-3" /> 日志
            </button>
          </div>
          <div className="border-t border-hairline-soft px-3 py-1.5">
            {j.artifacts?.length ? <a className="text-xs text-tone-info" href={j.html_url} target="_blank" rel="noreferrer">打开作业并查看归档</a> : null}
            {j.steps?.map((s) => (
              <div key={s.number} className="flex items-center gap-2 py-0.5 text-[12px]">
                <StateIcon state={stepState(s)} className="h-3 w-3" />
                <span className={`min-w-0 flex-1 break-all ${s.conclusion === 'failure' ? 'text-tone-error' : 'text-body'}`}>{s.name}</span>
                <span className="font-mono text-[11px] text-muted-soft">{fmtDuration(s.started_at, s.completed_at)}</span>
              </div>
            ))}
          </div>
        </div>
      ))}
      {log && <LogDialog key={[log.id, log.started_at].join('|')} projectId={projectId} source={source} job={log} onClose={() => setLogID(undefined)} />}
    </div>
  )
}

/** 接收项目、工作流、仓库、分支、writable（布尔写权限）和关闭保存回调，返回文件预览或编辑器，读写失败保留错误信息。 */
function WorkflowDialog({
  writable,
  project,
  workflow,
  repo,
  branch,
  onClose,
  onSaved,
}: {
  writable: boolean
  project: HubProject
  workflow: LocalWorkflow
  repo: string
  branch: string
  onClose: () => void
  onSaved: () => void
}) {
  const { notify } = useShell()
  const [content, setContent] = useState<string | null>(null)
  const [draft, setDraft] = useState('')
  const [editing, setEditing] = useState(false)
  const [busy, setBusy] = useState(false)
  const [err, setErr] = useState('')
  useEffect(() => {
    ciApi.workflowFile(project.id, workflow.file).then(
      (f) => setContent(f.content),
      (e) => setErr(e.message),
    )
  }, [project.id, workflow.file])
  /** 无参数，异步保存本机 YAML。权限撤回后拒绝提交，保存失败保留草稿。 */
  const save = async () => {
    if (!writable || busy) return
    setBusy(true)
    setErr('')
    try {
      await ciApi.saveWorkflowFile(project.id, workflow.file, draft)
      setContent(draft)
      setEditing(false)
      notify(`已保存 ${workflow.path}，提交并推送后生效`)
      onSaved()
    } catch (e: any) {
      setErr(e.message)
    } finally {
      setBusy(false)
    }
  }
  const lines = (content ?? '').replace(/\n$/, '').split('\n')
  return (
    <Dialog
      title={workflow.name}
      description={workflow.path}
      onClose={onClose}
      wide="xl"
      footer={
        editing ? (
          <>
            <span className="mr-auto text-[12px] text-muted">只写入本地文件，不会提交</span>
            <button type="button" className="ui-btn" onClick={() => setEditing(false)} disabled={busy}>
              放弃修改
            </button>
            <button type="button" className="ui-btn ui-btn-primary" onClick={save} disabled={busy || draft === content}>
              {busy && <Loader2 className="h-3.5 w-3.5 animate-spin" />}保存
            </button>
          </>
        ) : (
          <>
            {repo && (
              <a className="ui-btn mr-auto" href={`https://github.com/${repo}/blob/${encodeURIComponent(branch || 'HEAD')}/${workflow.path}`} target="_blank" rel="noreferrer">
                <ExternalLink className="h-3.5 w-3.5" /> 在 GitHub 查看
              </a>
            )}
            <button
              type="button"
              className="ui-btn"
              disabled={content === null}
              onClick={() => {
                copyText(content || '').then((ok) => notify(ok ? '已复制' : COPY_FAILED, !ok))
              }}
            >
              复制
            </button>
            {writable && <button
              type="button"
              className="ui-btn ui-btn-primary"
              disabled={content === null}
              onClick={() => {
                setDraft(content || '')
                setEditing(true)
              }}
            >
              <Pencil className="h-3.5 w-3.5" /> 编辑
            </button>}
          </>
        )
      }
    >
      {workflow.error && !editing && <Notice tone="error">{workflow.error}</Notice>}
      {content === null && !err ? (
        <div className="text-[13px] text-muted">读取文件…</div>
      ) : editing ? (
        <textarea
          className="ui-textarea h-[60vh] font-mono text-[12px] leading-relaxed"
          spellCheck={false}
          value={draft}
          onChange={(e) => setDraft(e.target.value)}
          onKeyDown={(e) => {
            if (e.key === 'Tab') {
              e.preventDefault() // 以两个空格缩进，避免焦点离开编辑器
              const t = e.currentTarget
              const { selectionStart: a, selectionEnd: b } = t
              setDraft(draft.slice(0, a) + '  ' + draft.slice(b))
              requestAnimationFrame(() => t.setSelectionRange(a + 2, a + 2))
            } else if ((e.metaKey || e.ctrlKey) && e.key === 's') {
              e.preventDefault()
              save()
            }
          }}
        />
      ) : (
        content !== null && (
          <div className="max-h-[62vh] overflow-auto rounded-md border border-hairline bg-surface py-2 font-mono text-[12px] leading-[1.6]">
            {lines.map((l, i) => (
              <div key={i} className="flex">
                <span className="w-10 shrink-0 select-none pr-3 text-right text-muted-soft">{i + 1}</span>
                <span className="whitespace-pre text-body">{yamlLine(l)}</span>
              </div>
            ))}
          </div>
        )
      )}
      {err && <div className="text-[12px] text-tone-error">{err}</div>}
    </Dialog>
  )
}

/** Light YAML colouring: comments, keys and list dashes. */
function yamlLine(l: string) {
  const hash = l.search(/(^|\s)#/)
  const code = hash >= 0 ? l.slice(0, hash) : l
  const comment = hash >= 0 ? l.slice(hash) : ''
  const m = code.match(/^(\s*)(- )?([\w.\-/${}]+|"[^"]*"|'[^']*')(:)(\s|$)(.*)$/)
  return (
    <>
      {m ? (
        <>
          {m[1]}
          {m[2] && <span className="text-muted">{m[2]}</span>}
          <span className="text-tone-info">{m[3]}</span>
          <span className="text-muted">{m[4]}</span>
          {m[5]}
          {m[6]}
        </>
      ) : (
        code || '\u00a0'
      )}
      {comment && <span className="text-muted-soft">{comment}</span>}
    </>
  )
}

/** 接收项目、来源摘要和仓库路径（string）、工作流及关闭和受理回调，返回两步触发窗口。GitLab 仅支持引用，不传 GitHub 输入。 */
function DispatchDialog({ project, source, repository, workflow, onClose, onDone }: {
  project: HubProject; source: string; repository: string; workflow: LocalWorkflow | 'gitlab'; onClose: () => void; onDone: () => void
}) {
  const [ref, setRef] = useState(project.git?.branch || project.default_branch || 'main')
  const file = workflow === 'gitlab' ? '.gitlab-ci.yml' : workflow.file
  const inputs = workflow === 'gitlab' ? [] : workflow.inputs || []
  const [plan, setPlan] = useState<CIDispatchPreview>()
  const [values, setValues] = useState<Record<string, string>>(() => Object.fromEntries(inputs.map((i) => [i.name, i.default ?? (i.type === 'boolean' ? 'false' : '')])))
  const [busy, setBusy] = useState(false)
  const [err, setErr] = useState('')
  const missing = inputs.find((i) => i.required && !values[i.name]?.trim())
  const windowScope = useResourceWindow()
  const sending = useRef(false)
  /** 无参数，异步核对或确认当前冻结的输入。确认失败即撤下票据，结果不明时由用户先查询平台。 */
  const run = async () => {
    if (busy || sending.current || missing || !ref.trim() || !windowScope.isCurrent()) return
    sending.current = true
    const input = { source, workflow: file, ref: ref.trim(), inputs: values }
    setBusy(true)
    setErr('')
    try {
      if (!plan) {
        const preview = await ciApi.previewDispatch(project.id, input)
        if (!windowScope.isCurrent()) return
        if (!matchesDispatch(preview, input, workflow === 'gitlab' ? 'gitlab' : 'github', repository)) {
          throw new Error('运行目标不匹配，请刷新并核对宿主版本')
        }
        setPlan(preview)
        return
      }
      const result = await ciApi.dispatch(project.id, input, plan.approval)
      if (!windowScope.isCurrent()) return
      if (result?.accepted !== true) throw new Error('平台未确认受理')
      onDone()
      onClose()
    } catch (e: any) {
      if (!windowScope.isCurrent()) return
      setPlan(undefined)
      setErr(plan ? e.message + '。再次触发前请先核对平台运行记录。' : e.message)
    } finally {
      sending.current = false
      setBusy(false)
    }
  }
  return (
    <Dialog
      title={workflow === 'gitlab' ? '触发 GitLab Pipeline' : `运行 ${workflow.name}`}
      description={file}
      onClose={() => { if (!busy) onClose() }}
      footer={
        <>
          <button type="button" className="ui-btn" disabled={busy} onClick={() => plan ? setPlan(undefined) : onClose()}>
            {plan ? '返回修改' : '取消'}
          </button>
          <button type="button" className="ui-btn ui-btn-primary" disabled={busy || !ref.trim() || !!missing} onClick={run}>
            {busy ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Play className="h-3.5 w-3.5" />}{plan ? '确认运行一次' : '核对运行目标'}
          </button>
        </>
      }
    >
      {plan && <Notice tone="warn">
        {plan.provider} · {plan.repository} · {plan.account || '当前授权账号'} · {plan.ref}。将按平台处理时的引用运行，可能触发构建或发布。
      </Notice>}
      <fieldset className="grid gap-3" disabled={busy || !!plan}>
        <Field label="分支或标签" hint="远端必须已经有这个引用">
          <input className="ui-input font-mono" value={ref} onChange={(e) => setRef(e.target.value)} />
        </Field>
        {inputs.map((i) => (
          <Field key={i.name} label={`${i.name}${i.required ? ' *' : ''}`} hint={i.description}>
            {i.type === 'choice' && i.options?.length ? (
              <select className="ui-select" value={values[i.name]} onChange={(e) => setValues({ ...values, [i.name]: e.target.value })}>
                {!i.required && <option value="">（默认）</option>}
                {i.options.map((o) => (
                  <option key={o} value={o}>
                    {o}
                  </option>
                ))}
              </select>
            ) : i.type === 'boolean' ? (
              <label className="flex items-center gap-2 text-[13px]">
                <input type="checkbox" checked={values[i.name] === 'true'} onChange={(e) => setValues({ ...values, [i.name]: String(e.target.checked) })} /> 启用
              </label>
            ) : (
              <input className="ui-input font-mono" value={values[i.name] || ''} onChange={(e) => setValues({ ...values, [i.name]: e.target.value })} />
            )}
          </Field>
        ))}
      </fieldset>
      {err && <div className="text-[12px] text-tone-error">{err}</div>}
    </Dialog>
  )
}

/** 接收本机项目、已有文件集合和关闭、写入回调，返回模板窗口。写失败只提示错误。 */
function TemplateDialog({ project, existing, onClose, onWritten }: { project: HubProject; existing: Set<string>; onClose: () => void; onWritten: () => void }) {
  const { notify } = useShell()
  const [tpls, setTpls] = useState<WorkflowTemplate[] | null>(null)
  const [sel, setSel] = useState('')
  const [content, setContent] = useState('')
  const [file, setFile] = useState('')
  const [busy, setBusy] = useState(false)
  const [err, setErr] = useState('')
  /** 接收 t（工作流模板），填入本机草稿，无返回值或外部写入。 */
  const pick = (t: WorkflowTemplate) => {
    setSel(t.id)
    setContent(t.content)
    setFile(t.file.split('/').pop() || 'ci.yml')
  }
  useEffect(() => {
    ciApi.templates(project.id).then(
      (r) => {
        setTpls(r.templates)
        // 优先选择尚未写入的模板，降低误覆盖概率。
        const first = r.templates.find((t) => !t.exists) || r.templates[0]
        if (first) pick(first)
      },
      (e) => setErr(e.message),
    )
  }, [project.id])
  const cur = tpls?.find((t) => t.id === sel)
  const fileOk = /^[\w.-]+\.ya?ml$/.test(file) && !file.startsWith('.')
  const overwrite = existing.has(file)
  /** 无参数，异步写入当前模板。文件名无效或仍在写入时不重复提交。 */
  const write = async () => {
    if (!cur || busy || !fileOk || !content.trim()) return
    setBusy(true)
    setErr('')
    try {
      const r = await ciApi.writeTemplate(project.id, cur.id, content, file, overwrite)
      notify(`已写入 ${r.file}，提交并推送后生效`)
      onWritten()
    } catch (e: any) {
      setErr(e.message)
    } finally {
      setBusy(false)
    }
  }
  return (
    <Dialog
      title="添加 CI 脚本"
      description="写入本地仓库的 .github/workflows/，不会自动提交。可以先在下面修改内容。"
      onClose={onClose}
      wide="xl"
      footer={
        <>
          <button type="button" className="ui-btn" onClick={onClose}>
            取消
          </button>
          <button type="button" className={`ui-btn ${overwrite ? 'ui-btn-danger' : 'ui-btn-primary'}`} disabled={!cur || busy || !fileOk || !content.trim()} onClick={write}>
            {busy && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
            {overwrite ? `覆盖 ${file}` : '写入文件'}
          </button>
        </>
      }
    >
      {tpls === null && !err && <div className="text-[13px] text-muted">检测项目类型…</div>}
      {tpls && tpls.length > 0 && (
        <>
          <div className="grid gap-2 sm:grid-cols-2 lg:grid-cols-4">
            {tpls.map((t) => (
              <button
                key={t.id}
                type="button"
                onClick={() => pick(t)}
                className={`rounded-md border p-3 text-left ${sel === t.id ? 'border-tone-info bg-tone-info-soft/40' : 'border-hairline hover:bg-surface'}`}
              >
                <div className="text-[13px] font-medium text-ink">{t.name}</div>
                <div className="mt-1 text-[11.5px] leading-relaxed text-muted">{t.description}</div>
              </button>
            ))}
          </div>
          <Field label="文件名" hint=".github/workflows/ 下的文件名">
            <div className="flex items-center gap-1">
              <span className="font-mono text-[12.5px] text-muted">.github/workflows/</span>
              <input className="ui-input max-w-xs font-mono" value={file} onChange={(e) => setFile(e.target.value.trim())} />
            </div>
          </Field>
          {!fileOk && <div className="text-[12px] text-tone-error">文件名需以 .yml 或 .yaml 结尾，不含目录</div>}
          {overwrite && <Notice tone="warn">{file} 已存在，写入会覆盖它（在 git 里仍可还原）。也可以换一个文件名。</Notice>}
          <textarea className="ui-textarea h-[36vh] font-mono text-[12px] leading-relaxed" spellCheck={false} value={content} onChange={(e) => setContent(e.target.value)} />
        </>
      )}
      {err && <div className="text-[12px] text-tone-error">{err}</div>}
    </Dialog>
  )
}
