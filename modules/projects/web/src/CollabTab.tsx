import { useCallback, useEffect, useState } from 'react'
import {
  CheckCircle2,
  CircleDot,
  Download,
  ExternalLink,
  FolderPlus,
  GitPullRequest,
  KeyRound,
  Loader2,
  MessageSquare,
  RefreshCw,
  XCircle,
} from 'lucide-react'
import { useSettingsChanged, useShell } from './runtime'
import { Card, EmptyState, Notice, Pill, Segmented, Tag } from './runtime'
import {
  collabApi,
  isDirty,
  relTime,
  type GitStatus,
  type HubProject,
  type PlatformCapabilities,
  type RemoteIssue,
  type RemotePR,
} from './api'

export function CollabTab({
  project,
  status,
  onStatusChanged,
  onBumped,
  onOpenPlan,
}: {
  project: HubProject
  status: GitStatus | null
  onStatusChanged: (st: GitStatus, proj: HubProject) => void
  onBumped: () => void
  onOpenPlan: () => void
}) {
  const { notify, confirm, openPanelSettings } = useShell()
  const [caps, setCaps] = useState<PlatformCapabilities | null>(null)
  const [sub, setSub] = useState<'prs' | 'issues'>('prs')
  const [stateFilter, setStateFilter] = useState<'open' | 'closed'>('open')
  const [prs, setPrs] = useState<RemotePR[] | null>(null)
  const [issues, setIssues] = useState<RemoteIssue[] | null>(null)
  const [err, setErr] = useState('')
  const [busyKey, setBusyKey] = useState('')
  const [expandedIssue, setExpandedIssue] = useState<number | null>(null)

  const load = useCallback(async () => {
    setErr('')
    try {
      const c = await collabApi.capabilities(project.id)
      setCaps(c)
      if (!c.provider || !c.repo_path) {
        setPrs([])
        setIssues([])
        return
      }
      if (sub === 'prs') {
        setPrs(null)
        const r = await collabApi.prs(project.id, stateFilter)
        setPrs(r.prs || [])
      } else {
        setIssues(null)
        const r = await collabApi.issues(project.id, stateFilter)
        setIssues(r.issues || [])
      }
    } catch (e: any) {
      setErr(e.message)
      if (sub === 'prs') setPrs([])
      else setIssues([])
    }
  }, [project.id, sub, stateFilter])

  useEffect(() => {
    void load()
  }, [load])
  useSettingsChanged('git', () => void load())

  const dirty = isDirty(status || project.git)
  const hasLocal = !!project.local_dir

  const checkoutPR = (pr: RemotePR) => {
    const exec = async (autoStash: boolean) => {
      setBusyKey(`checkout:${pr.number}`)
      try {
        const r = await collabApi.checkoutPR(project.id, pr.number, autoStash)
        if (r.status) onStatusChanged(r.status, r.project)
        onBumped()
        notify(r.stashed ? `已自动 Stash 并检出分支 ${r.branch}` : `已检出分支 ${r.branch}`)
      } catch (e: any) {
        notify('检出分支失败：' + e.message, true)
      } finally {
        setBusyKey('')
      }
    }
    if (dirty) {
      confirm({
        title: `检出 #${pr.number} 到本地分支？`,
        description: '当前工作区有未提交改动，确认将先自动 Stash 暂存改动再检出 PR/MR 分支。',
        confirmLabel: '先 Stash 并检出',
        onConfirm: () => exec(true),
      })
      return
    }
    void exec(false)
  }

  const closePR = (pr: RemotePR) => {
    confirm({
      title: `关闭 ${caps?.provider === 'gitlab' ? 'MR' : 'PR'} #${pr.number}？`,
      description: pr.title,
      danger: true,
      confirmLabel: '关闭',
      onConfirm: async () => {
        setBusyKey(`close-pr:${pr.number}`)
        try {
          await collabApi.closePR(project.id, pr.number)
          notify(`已关闭 #${pr.number}`)
          void load()
        } catch (e: any) {
          notify('关闭失败：' + e.message, true)
        } finally {
          setBusyKey('')
        }
      },
    })
  }

  const closeIssue = (iss: RemoteIssue) => {
    confirm({
      title: `关闭 Issue #${iss.number}？`,
      description: iss.title,
      danger: true,
      confirmLabel: '关闭 Issue',
      onConfirm: async () => {
        setBusyKey(`close-iss:${iss.number}`)
        try {
          await collabApi.closeIssue(project.id, iss.number)
          notify(`已关闭 Issue #${iss.number}`)
          void load()
        } catch (e: any) {
          notify('关闭失败：' + e.message, true)
        } finally {
          setBusyKey('')
        }
      },
    })
  }

  const importIssue = async (iss: RemoteIssue) => {
    setBusyKey(`import:${iss.number}`)
    try {
      const r = await collabApi.importIssue(project.id, iss.number, {
        title: iss.title,
        body: iss.body || '',
        web_url: iss.web_url,
      })
      notify(r.existed ? `该 Issue 已关联本地任务 #${r.task.number}` : `已转入本地计划任务 #${r.task.number}`, {
        actionLabel: '查看计划',
        onClick: onOpenPlan,
      })
      setIssues((cur) => (cur ? cur.map((x) => (x.number === iss.number ? { ...x, imported: true } : x)) : cur))
    } catch (e: any) {
      notify('转入计划失败：' + e.message, true)
    } finally {
      setBusyKey('')
    }
  }

  if (caps && (!caps.provider || !caps.repo_path)) {
    return (
      <EmptyState
        icon={GitPullRequest}
        title="未识别到支持的远程平台"
        description="支持 GitHub、GitLab 与 Gitea / Forgejo。请在项目「编辑」中关联 Git 账号，或确保仓库配置了远端地址。"
      />
    )
  }

  const prLabel = caps?.provider === 'gitlab' ? 'Merge Requests' : 'Pull Requests'

  return (
    <div className="space-y-4">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex flex-wrap items-center gap-2">
          <Segmented
            value={sub}
            onChange={setSub}
            options={[
              { value: 'prs', label: prLabel },
              { value: 'issues', label: 'Issues' },
            ]}
          />
          <Segmented
            value={stateFilter}
            onChange={setStateFilter}
            options={[
              { value: 'open', label: '开放中' },
              { value: 'closed', label: '已关闭' },
            ]}
          />
        </div>
        <div className="flex items-center gap-2">
          {caps?.provider_label && (
            <span className="text-[12px] text-muted">
              {caps.provider_label}
              {caps.repo_path ? ` · ${caps.repo_path}` : ''}
            </span>
          )}
          {caps && !caps.authed && (
            <button type="button" className="ui-btn h-8 text-[12px]" onClick={() => openPanelSettings('git')}>
              <KeyRound className="h-3.5 w-3.5" /> 配置凭据
            </button>
          )}
          <button type="button" className="ui-btn ui-btn-ghost h-8 px-2" onClick={() => void load()} title="刷新">
            <RefreshCw className="h-3.5 w-3.5" />
          </button>
        </div>
      </div>

      {err && (
        <Notice
          tone="error"
          action={
            caps?.provider ? (
              <button type="button" className="ui-btn h-7 px-2 text-[12px]" onClick={() => openPanelSettings('git')}>
                <KeyRound className="h-3 w-3" /> 配置凭据
              </button>
            ) : undefined
          }
        >
          {err}
        </Notice>
      )}

      {sub === 'prs' ? (
        <Card title={prLabel} flush>
          {prs === null ? (
            <div className="p-5 text-[13px] text-muted">加载中…</div>
          ) : prs.length === 0 ? (
            <div className="p-5 text-[13px] text-muted">当前筛选下没有 {prLabel}</div>
          ) : (
            prs.map((pr) => (
              <div key={pr.number} className="flex flex-wrap items-center gap-3 border-b border-hairline-soft px-4 py-3 last:border-b-0 sm:px-5">
                <GitPullRequest className={`h-4 w-4 shrink-0 ${pr.state === 'merged' ? 'text-primary' : pr.state === 'closed' ? 'text-muted' : 'text-tone-ok'}`} />
                <div className="min-w-0 flex-1">
                  <div className="flex flex-wrap items-center gap-1.5">
                    <span className="font-mono text-[12px] text-muted">#{pr.number}</span>
                    <a href={pr.web_url} target="_blank" rel="noreferrer" className="text-[13.5px] font-medium text-ink hover:text-primary hover:underline">
                      {pr.title}
                    </a>
                    {pr.draft && <Tag>草稿</Tag>}
                    {pr.state === 'merged' && <Pill tone="info">已合并</Pill>}
                  </div>
                  <div className="mt-1 flex flex-wrap items-center gap-x-3 gap-y-1 text-[12px] text-muted">
                    <span className="font-mono text-[11.5px]">
                      {pr.source_branch} → {pr.target_branch}
                    </span>
                    {pr.author && <span>@{pr.author}</span>}
                    {pr.comments > 0 && (
                      <span className="inline-flex items-center gap-1">
                        <MessageSquare className="h-3 w-3" /> {pr.comments}
                      </span>
                    )}
                    <span>{relTime(pr.updated_at)}</span>
                  </div>
                </div>
                <div className="flex shrink-0 items-center gap-1.5">
                  {hasLocal && (
                    <button
                      type="button"
                      className="ui-btn h-7 px-2 text-[12px]"
                      disabled={busyKey === `checkout:${pr.number}`}
                      onClick={() => checkoutPR(pr)}
                      title="拉取该 PR/MR 分支并切换到本地"
                    >
                      {busyKey === `checkout:${pr.number}` ? <Loader2 className="h-3 w-3 animate-spin" /> : <Download className="h-3 w-3" />}
                      检出分支
                    </button>
                  )}
                  {pr.state === 'open' && caps?.authed && (
                    <button
                      type="button"
                      className="ui-btn ui-btn-ghost h-7 px-2 text-[12px] text-muted hover:text-tone-error"
                      disabled={busyKey === `close-pr:${pr.number}`}
                      onClick={() => closePR(pr)}
                    >
                      <XCircle className="h-3.5 w-3.5" /> 关闭
                    </button>
                  )}
                  <a href={pr.web_url} target="_blank" rel="noreferrer" className="ui-btn ui-btn-ghost h-7 px-2 text-[12px]" title="在远端打开">
                    <ExternalLink className="h-3.5 w-3.5" />
                  </a>
                </div>
              </div>
            ))
          )}
        </Card>
      ) : (
        <Card title="Issues" flush>
          {issues === null ? (
            <div className="p-5 text-[13px] text-muted">加载中…</div>
          ) : issues.length === 0 ? (
            <div className="p-5 text-[13px] text-muted">当前筛选下没有 Issue</div>
          ) : (
            issues.map((iss) => {
              const expanded = expandedIssue === iss.number
              return (
                <div key={iss.number} className="border-b border-hairline-soft px-4 py-3 last:border-b-0 sm:px-5">
                  <div className="flex flex-wrap items-start gap-3">
                    {iss.state === 'closed' ? (
                      <CheckCircle2 className="mt-0.5 h-4 w-4 shrink-0 text-muted" />
                    ) : (
                      <CircleDot className="mt-0.5 h-4 w-4 shrink-0 text-tone-ok" />
                    )}
                    <div className="min-w-0 flex-1">
                      <div className="flex flex-wrap items-center gap-1.5">
                        <span className="font-mono text-[12px] text-muted">#{iss.number}</span>
                        <button
                          type="button"
                          onClick={() => setExpandedIssue(expanded ? null : iss.number)}
                          className="text-left text-[13.5px] font-medium text-ink hover:text-primary"
                        >
                          {iss.title}
                        </button>
                        {iss.labels.map((lb) => (
                          <Tag key={lb}>{lb}</Tag>
                        ))}
                        {iss.imported && <Pill tone="ok">已在计划中</Pill>}
                      </div>
                      <div className="mt-1 flex flex-wrap items-center gap-x-3 gap-y-1 text-[12px] text-muted">
                        {iss.author && <span>@{iss.author}</span>}
                        {iss.comments > 0 && (
                          <span className="inline-flex items-center gap-1">
                            <MessageSquare className="h-3 w-3" /> {iss.comments}
                          </span>
                        )}
                        <span>{relTime(iss.updated_at)}</span>
                      </div>
                    </div>
                    <div className="flex shrink-0 items-center gap-1.5">
                      <button
                        type="button"
                        className="ui-btn h-7 px-2 text-[12px]"
                        disabled={busyKey === `import:${iss.number}` || iss.imported}
                        onClick={() => void importIssue(iss)}
                        title="将此 Issue 导入为本地项目看板任务"
                      >
                        {busyKey === `import:${iss.number}` ? <Loader2 className="h-3 w-3 animate-spin" /> : <FolderPlus className="h-3 w-3" />}
                        {iss.imported ? '已转入' : '转入计划'}
                      </button>
                      {iss.state === 'open' && caps?.authed && (
                        <button
                          type="button"
                          className="ui-btn ui-btn-ghost h-7 px-2 text-[12px] text-muted hover:text-tone-error"
                          disabled={busyKey === `close-iss:${iss.number}`}
                          onClick={() => closeIssue(iss)}
                        >
                          <XCircle className="h-3.5 w-3.5" /> 关闭
                        </button>
                      )}
                      <a href={iss.web_url} target="_blank" rel="noreferrer" className="ui-btn ui-btn-ghost h-7 px-2 text-[12px]" title="在远端打开">
                        <ExternalLink className="h-3.5 w-3.5" />
                      </a>
                    </div>
                  </div>
                  {expanded && iss.body && (
                    <pre className="mt-2.5 max-h-56 overflow-y-auto whitespace-pre-wrap rounded-md border border-hairline-soft bg-surface p-3 font-sans text-[12.5px] leading-relaxed text-body">
                      {iss.body}
                    </pre>
                  )}
                </div>
              )
            })
          )}
        </Card>
      )}
    </div>
  )
}
