import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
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
import { useSettingsChanged, useShell } from '../../shell/context'
import { useLiveEvent } from '../../shell/live'
import { Dialog, Field } from '../../ui/forms'
import { Card, EmptyState, Notice, RowMenu, Segmented, Tag } from '../../ui/kit'
import {
  ciApi,
  fmtDuration,
  projectsApi,
  relTime,
  runState,
  shortSha,
  type GitHubStatus,
  type HubProject,
  type Job,
  type LocalCI,
  type LocalWorkflow,
  type Workflow,
  type WorkflowRun,
  type WorkflowTemplate,
} from './api'
import { startPolling } from '../../hooks/usePolling'
import { copyText, COPY_FAILED } from '../../ui/clipboard'
import { AIDiagnosePanel, AIDiagnoseTrigger, useAIDiagnose } from './AIDiagnoseBox'

// ---------------------------------------------------------------- shared bits

const STATE_ICON = {
  running: { icon: Loader2, cls: 'animate-spin text-tone-info', label: '运行中' },
  success: { icon: CheckCircle2, cls: 'text-tone-ok', label: '通过' },
  failure: { icon: XCircle, cls: 'text-tone-error', label: '失败' },
  cancelled: { icon: Ban, cls: 'text-muted', label: '已取消' },
  skipped: { icon: MinusCircle, cls: 'text-muted-soft', label: '已跳过' },
  queued: { icon: CircleDashed, cls: 'text-muted', label: '排队中' },
} as const

export function StateIcon({ state, className = 'h-4 w-4' }: { state: keyof typeof STATE_ICON; className?: string }) {
  const s = STATE_ICON[state]
  const Icon = s.icon
  return <Icon className={`${className} shrink-0 ${s.cls}`} aria-label={s.label} />
}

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

/**
 * GitHub Actions of the project. Workflows and the remote come from the working tree and git
 * config (no login needed); run history, logs and manual runs use the GitHub API.
 */
export function CITab({ project, focusRun }: { project: HubProject; onChanged: (p: HubProject) => void; focusRun?: number | null }) {
  const { notify, openPanelSettings } = useShell()
  const [status, setStatus] = useState<GitHubStatus | null>(null)
  const [local, setLocal] = useState<LocalCI | null>(null)
  const [localErr, setLocalErr] = useState('')
  const [remote, setRemote] = useState<Workflow[] | null>(null)
  const [gen, setGen] = useState(false)
  const [dispatch, setDispatch] = useState<LocalWorkflow | null>(null)
  const [viewing, setViewing] = useState<LocalWorkflow | null>(null)

  const loadLocal = useCallback(
    () =>
      ciApi.local(project.id).then(
        (l) => {
          setLocal(l)
          setLocalErr('')
        },
        (e) => setLocalErr(e.message),
      ),
    [project.id],
  )
  const loadStatus = useCallback(() => {
    ciApi.status().then(setStatus, () => setStatus(null))
  }, [])
  useEffect(() => {
    loadLocal()
    loadStatus()
  }, [loadLocal, loadStatus])
  useSettingsChanged('git', loadStatus)
  const repo = local?.repo.github_repo || ''
  const provider = local?.provider || (repo ? 'github' : '')
  const providerLabel = local?.provider_label || (provider === 'github' ? 'GitHub' : '')
  const isGitHub = !provider || provider === 'github'
  const remoteRepoPath = local?.repo_path || repo
  const authed = isGitHub ? !!status?.source : !!local?.authed
  useEffect(() => {
    if (!isGitHub || !repo || !authed) return setRemote(null)
    ciApi.workflows(project.id).then(
      (r) => setRemote(r.workflows),
      () => setRemote(null),
    )
  }, [project.id, isGitHub, repo, authed, local])
  const timer = useRef<ReturnType<typeof setTimeout> | null>(null)
  useLiveEvent((m) => {
    if (m.type !== 'projects.changed') return
    if (timer.current) clearTimeout(timer.current)
    timer.current = setTimeout(loadLocal, 800) // workflow files may have changed
  })

  const canRun = !!remoteRepoPath && authed
  const remoteByPath = new Map((remote || []).map((w) => [w.path, w]))
  const triggerGitLab = async () => {
    try {
      const ref = project.git?.branch || project.default_branch || 'main'
      await ciApi.dispatch(project.id, '.gitlab-ci.yml', ref, {})
      notify(`已触发 GitLab Pipeline（${ref}）`)
    } catch (e: any) {
      notify('触发失败：' + e.message, true)
    }
  }

  return (
    <div className="space-y-5">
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
          project.local_dir ? (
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
              description="根据项目类型生成一个 GitHub Actions workflow（Go、前端、Docker 或通用模板），写入后提交并推送即可运行"
              action={
                <button type="button" className="ui-btn ui-btn-primary" onClick={() => setGen(true)}>
                  <Plus className="h-3.5 w-3.5" /> 添加 CI 脚本
                </button>
              }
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
                    !w.dispatchable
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
            authed ? (
              <button type="button" className="ui-btn h-8" onClick={() => void triggerGitLab()}>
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

      {remoteRepoPath &&
        (!authed ? (
          <Notice tone="warn" action={<button type="button" className="ui-btn h-7 px-2 text-[12px]" onClick={() => openPanelSettings('git')}>前往面板设置 →</button>}>
            {isGitHub
              ? <>查看运行记录需要 GitHub 凭据：在终端执行 <code className="font-mono">gh auth login</code>（推荐），或在全局「面板设置 → GitHub 与 Git 账号」中填写 Personal Access Token。</>
              : `查看 ${providerLabel} CI 运行记录需要配置对应平台账号的 Access Token。`}
          </Notice>
        ) : (
          <Runs project={project} focusRun={focusRun} />
        ))}

      {gen && (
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
          project={project}
          workflow={viewing}
          repo={repo}
          branch={local?.repo.default_branch || ''}
          onClose={() => setViewing(null)}
          onSaved={loadLocal}
        />
      )}
      {dispatch && <DispatchDialog project={project} workflow={dispatch} onClose={() => setDispatch(null)} onDone={() => notify(`已触发 ${dispatch.name}，稍后出现在运行记录中`)} />}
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


// ---------------------------------------------------------------- runs

function Runs({ project, focusRun }: { project: HubProject; focusRun?: number | null }) {
  const { notify, confirm } = useShell()
  const [scope, setScope] = useState<'all' | 'branch'>('all')
  const [runs, setRuns] = useState<WorkflowRun[] | null>(null)
  const [unavailable, setUnavailable] = useState('')
  const [error, setError] = useState('')
  const [open, setOpen] = useState<number | null>(focusRun ?? null)
  const [log, setLog] = useState<Job | null>(null)
  const branch = project.git?.branch || ''

  const load = useCallback(async () => {
    try {
      const res = await ciApi.runs(project.id, scope === 'branch' && branch ? { branch } : {})
      setRuns(res.runs)
      setUnavailable(res.ci_unavailable ? res.ci_reason || '该平台实例未启用 CI Actions' : '')
      setError('')
    } catch (e: any) {
      setError(e.message)
    }
  }, [project.id, scope, branch])
  useEffect(() => {
    load()
  }, [load])
  useEffect(() => {
    if (focusRun) setOpen(focusRun)
  }, [focusRun])

  // Poll while something is running; the server-side watcher also pushes projects.changed.
  const active = runs?.some((r) => r.status !== 'completed')
  useEffect(() => {
    if (!active) return
    return startPolling(load, 15000, { immediate: false })
  }, [active, load])
  const timer = useRef<ReturnType<typeof setTimeout> | null>(null)
  useLiveEvent((m) => {
    if (m.type !== 'projects.changed' && m.type !== 'projects.ci') return
    if (timer.current) clearTimeout(timer.current)
    timer.current = setTimeout(load, 500)
  })

  const act = async (r: WorkflowRun, action: 'rerun' | 'rerun-failed' | 'cancel') => {
    try {
      await ciApi.action(project.id, r.id, action)
      notify(action === 'cancel' ? '已请求取消' : '已重新运行')
      setTimeout(load, 1500)
    } catch (e: any) {
      notify(e.message, true)
    }
  }

  return (
    <Card
      flush
      title="运行记录"
      actions={
        <>
          {branch && (
            <Segmented
              options={[
                { value: 'all', label: '全部' },
                { value: 'branch', label: branch },
              ]}
              value={scope}
              onChange={setScope}
            />
          )}
          <button type="button" className="ui-btn ui-btn-ghost h-8 px-2" onClick={load} title="刷新">
            <RefreshCw className="h-3.5 w-3.5" />
          </button>
        </>
      }
    >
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
        <div className="p-5 text-[13px] text-muted">还没有运行记录</div>
      ) : (
        runs.map((r) => {
          const st = runState(r)
          const expanded = open === r.id
          return (
            <div key={r.id} className="border-b border-hairline-soft last:border-b-0">
              <div className={`flex items-center gap-2 px-3.5 py-2.5 sm:gap-3 sm:px-5 ${expanded ? 'bg-surface' : 'hover:bg-surface'}`}>
                <button type="button" className="flex min-w-0 flex-1 items-center gap-2 text-left sm:gap-3" onClick={() => setOpen(expanded ? null : r.id)}>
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
                    { label: '在 GitHub 打开', icon: ExternalLink, onClick: () => window.open(r.html_url, '_blank', 'noopener') },
                    { label: '重新运行失败的作业', icon: RotateCcw, hidden: st !== 'failure', onClick: () => act(r, 'rerun-failed') },
                    { label: '全部重新运行', icon: RotateCcw, hidden: st === 'running', onClick: () => act(r, 'rerun') },
                    {
                      label: '取消运行',
                      icon: Ban,
                      danger: true,
                      hidden: st !== 'running',
                      onClick: () => confirm({ title: `取消 ${r.name} #${r.run_number}？`, description: r.display_title, danger: true, confirmLabel: '取消运行', onConfirm: () => act(r, 'cancel') }),
                    },
                  ]}
                />
              </div>
              {expanded && <RunJobs projectId={project.id} run={r} onLog={setLog} />}
            </div>
          )
        })
      )}
      {log && <LogDialog projectId={project.id} job={log} onClose={() => setLog(null)} />}
    </Card>
  )
}

function RunJobs({ projectId, run, onLog }: { projectId: string; run: WorkflowRun; onLog: (j: Job) => void }) {
  const [jobs, setJobs] = useState<Job[] | null>(null)
  const [error, setError] = useState('')
  const active = run.status !== 'completed'
  useEffect(() => {
    let alive = true
    const load = () =>
      ciApi.jobs(projectId, run.id).then(
        (j) => alive && setJobs(j),
        (e) => alive && setError(e.message),
      )
    if (!active) {
      load()
      return () => void (alive = false)
    }
    const stop = startPolling(load, 10000)
    return () => {
      alive = false
      stop()
    }
  }, [projectId, run.id, run.updated_at, active])
  if (error) return <div className="px-12 pb-3 text-[12px] text-tone-error">{error}</div>
  if (!jobs) return <div className="px-12 pb-3 text-[12px] text-muted">加载作业…</div>
  return (
    <div className="space-y-2 bg-surface px-12 pb-3">
      {jobs.map((j) => (
        <div key={j.id} className="rounded-md border border-hairline bg-canvas">
          <div className="flex items-center gap-2 px-3 py-2">
            <StateIcon state={stepState(j)} className="h-3.5 w-3.5" />
            <span className="min-w-0 flex-1 truncate text-[12.5px] font-medium text-ink">{j.name}</span>
            <span className="font-mono text-[11px] text-muted">{fmtDuration(j.started_at, j.completed_at)}</span>
            <button type="button" className="ui-btn ui-btn-ghost h-6 px-1.5 text-[11.5px]" onClick={() => onLog(j)} disabled={!j.started_at}>
              <ScrollText className="h-3 w-3" /> 日志
            </button>
          </div>
          <div className="border-t border-hairline-soft px-3 py-1.5">
            {j.steps.map((s) => (
              <div key={s.number} className="flex items-center gap-2 py-0.5 text-[12px]">
                <StateIcon state={stepState(s)} className="h-3 w-3" />
                <span className={`min-w-0 flex-1 truncate ${s.conclusion === 'failure' ? 'text-tone-error' : 'text-body'}`}>{s.name}</span>
                <span className="font-mono text-[11px] text-muted-soft">{fmtDuration(s.started_at, s.completed_at)}</span>
              </div>
            ))}
          </div>
        </div>
      ))}
    </div>
  )
}

// GitHub log lines start with an ISO timestamp; ##[group] / ##[error] are workflow commands.
const TS = /^\d{4}-\d\d-\d\dT[\d:.]+Z /

function LogDialog({ projectId, job, onClose }: { projectId: string; job: Job; onClose: () => void }) {
  const [data, setData] = useState<{ log: string; truncated: boolean } | null>(null)
  const diag = useAIDiagnose()
  const [error, setError] = useState('')
  const [onlyErrors, setOnlyErrors] = useState(false)
  const end = useRef<HTMLDivElement | null>(null)
  useEffect(() => {
    ciApi.log(projectId, job.id).then(setData, (e) => setError(e.message))
  }, [projectId, job.id])
  useEffect(() => {
    end.current?.scrollIntoView()
  }, [data])
  const lines = useMemo(() => {
    const all = (data?.log || '').split('\n').map((l) => l.replace(TS, ''))
    return onlyErrors ? all.filter((l) => /##\[error\]|error|fail/i.test(l)) : all
  }, [data, onlyErrors])
  return (
    <Dialog
      title={`日志 · ${job.name}`}
      description={data?.truncated ? '日志较长，只显示最后 2 MB' : undefined}
      onClose={onClose}
      wide="xl"
      footer={
        <>
          <label className="mr-auto flex items-center gap-2 text-[12.5px] text-muted">
            <input type="checkbox" checked={onlyErrors} onChange={(e) => setOnlyErrors(e.target.checked)} /> 只看包含 error / fail 的行
          </label>
          {data && (
            <AIDiagnoseTrigger
              projectId={projectId}
              payload={{ source: 'ci', job_id: job.id, title: job.name, log_tail: data.log }}
              onStart={(u, b) => void diag.start(u, b)}
              busy={diag.busy}
            />
          )}
          <a className="ui-btn" href={job.html_url} target="_blank" rel="noreferrer">
            <ExternalLink className="h-3.5 w-3.5" /> 在 GitHub 打开
          </a>
        </>
      }
    >
      {diag.open && (
        <div className="mb-3">
          <AIDiagnosePanel open={diag.open} busy={diag.busy} text={diag.text} err={diag.err} onClose={diag.close} />
        </div>
      )}
      {error ? (
        <Notice tone="error">{error}</Notice>
      ) : !data ? (
        <div className="text-[13px] text-muted">下载日志…</div>
      ) : (
        <div className="max-h-[62vh] overflow-auto rounded-md bg-[#0d1117] p-3 font-mono text-[11.5px] leading-[1.6] text-[#c9d1d9]">
          {lines.map((l, i) => (
            <div
              key={i}
              className={`whitespace-pre-wrap break-all ${
                l.startsWith('##[error]') ? 'text-[#f85149]' : l.startsWith('##[warning]') ? 'text-[#d29922]' : l.startsWith('##[group]') ? 'font-semibold text-[#58a6ff]' : ''
              }`}
            >
              {l.replace(/^##\[(group|endgroup|error|warning|notice|debug)\]/, '') || ' '}
            </div>
          ))}
          <div ref={end} />
        </div>
      )}
    </Dialog>
  )
}

// ---------------------------------------------------------------- view / edit a workflow file

function WorkflowDialog({
  project,
  workflow,
  repo,
  branch,
  onClose,
  onSaved,
}: {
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
  const save = async () => {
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
            <button
              type="button"
              className="ui-btn ui-btn-primary"
              disabled={content === null}
              onClick={() => {
                setDraft(content || '')
                setEditing(true)
              }}
            >
              <Pencil className="h-3.5 w-3.5" /> 编辑
            </button>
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
              e.preventDefault() // YAML: two spaces instead of leaving the field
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

// ---------------------------------------------------------------- manual run & templates

function DispatchDialog({ project, workflow, onClose, onDone }: { project: HubProject; workflow: LocalWorkflow; onClose: () => void; onDone: () => void }) {
  const [ref, setRef] = useState(project.git?.branch || project.default_branch || 'main')
  const inputs = workflow.inputs || []
  const [values, setValues] = useState<Record<string, string>>(() => Object.fromEntries(inputs.map((i) => [i.name, i.default ?? (i.type === 'boolean' ? 'false' : '')])))
  const [busy, setBusy] = useState(false)
  const [err, setErr] = useState('')
  const missing = inputs.find((i) => i.required && !values[i.name]?.trim())
  const run = async () => {
    setBusy(true)
    setErr('')
    try {
      await ciApi.dispatch(project.id, workflow.file, ref.trim(), values)
      onDone()
      onClose()
    } catch (e: any) {
      setErr(e.message)
    } finally {
      setBusy(false)
    }
  }
  return (
    <Dialog
      title={`运行 ${workflow.name}`}
      description={workflow.path}
      onClose={onClose}
      footer={
        <>
          <button type="button" className="ui-btn" onClick={onClose}>
            取消
          </button>
          <button type="button" className="ui-btn ui-btn-primary" disabled={busy || !ref.trim() || !!missing} onClick={run}>
            {busy ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Play className="h-3.5 w-3.5" />}运行
          </button>
        </>
      }
    >
      <Field label="分支或标签" hint="GitHub 上必须已经有这个引用（本地的提交需要先推送）">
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
      {err && <div className="text-[12px] text-tone-error">{err}</div>}
    </Dialog>
  )
}

function TemplateDialog({ project, existing, onClose, onWritten }: { project: HubProject; existing: Set<string>; onClose: () => void; onWritten: () => void }) {
  const { notify } = useShell()
  const [tpls, setTpls] = useState<WorkflowTemplate[] | null>(null)
  const [sel, setSel] = useState('')
  const [content, setContent] = useState('')
  const [file, setFile] = useState('')
  const [busy, setBusy] = useState(false)
  const [err, setErr] = useState('')
  const pick = (t: WorkflowTemplate) => {
    setSel(t.id)
    setContent(t.content)
    setFile(t.file.split('/').pop() || 'ci.yml')
  }
  useEffect(() => {
    ciApi.templates(project.id).then(
      (r) => {
        setTpls(r.templates)
        // Prefer a template whose file does not exist yet.
        const first = r.templates.find((t) => !t.exists) || r.templates[0]
        if (first) pick(first)
      },
      (e) => setErr(e.message),
    )
  }, [project.id])
  const cur = tpls?.find((t) => t.id === sel)
  const fileOk = /^[\w.-]+\.ya?ml$/.test(file) && !file.startsWith('.')
  const overwrite = existing.has(file)
  const write = async () => {
    if (!cur) return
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
