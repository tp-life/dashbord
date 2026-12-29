/** 项目平台协作。列表来源、分支输入和导入预览仅存在当前页面，不参与同步。 */
import { useCallback, useEffect, useRef, useState } from 'react'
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
import { CAP, Dialog, Field, useCapability, useSettingsChanged, useShell } from './runtime'
import { Card, EmptyState, Notice, Pill, Segmented, Tag } from './runtime'
import {
  collabApi,
  projectsApi,
  type GitRef,
  isDirty,
  relTime,
  type GitStatus,
  type HubProject,
  type PlatformCapabilities,
  type RemoteIssue,
  type RemotePR,
} from './api'

/**
 * 以 HubProject、当前 GitStatus 和导航、刷新回调渲染协作页，返回 React 元素。
 * 远端或本机读取失败时提示原因，执行失败保留用户指定的新名称供核对。
 */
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

  const capability = useCapability(CAP.projectScripts)
  const [review, setReview] = useState<RemotePR | null>(null)
  const [branch, setBranch] = useState('')
  const [refs, setRefs] = useState<GitRef[] | null>(null)
  const [checkoutError, setCheckoutError] = useState('')
  const request = useRef(0)
  const writing = useRef(false)
  const current = refs?.find((ref) => ref.kind === 'local' && ref.name === branch.trim())

  /** 无参数，返回 Promise<void>。筛选切换时忽略上一次加载的回执，出错后允许刷新。 */
  const load = useCallback(async () => {
    const seq = ++request.current
    setErr('')
    try {
      const c = await collabApi.capabilities(project.id)
      if (seq !== request.current) return
      setCaps(c)
      if (!c.provider || !c.repo_path) {
        setPrs([])
        setIssues([])
        return
      }
      if (sub === 'prs') {
        setPrs(null)
        const r = await collabApi.prs(project.id, stateFilter)
        if (seq === request.current) setPrs(r.prs || [])
      } else {
        setIssues(null)
        const r = await collabApi.issues(project.id, stateFilter)
        if (seq === request.current) setIssues(r.issues || [])
      }
    } catch (e: any) {
      if (seq !== request.current) return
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

  /** 根据 pr（RemotePR）读取本地引用并显示预览。返回 Promise<void>，读取失败时禁止继续。 */
  const previewPR = async (pr: RemotePR) => {
    setBusyKey(`preview:${pr.number}`)
    try {
      const local = await projectsApi.refs(project.id)
      setRefs(local)
      setBranch(`${caps?.provider === 'gitlab' ? 'mr' : 'pr'}-${pr.number}`)
      setCheckoutError('')
      setReview(pr)
    } catch (error) {
      notify(error instanceof Error ? error.message : '无法核对本地分支', true)
    } finally {
      setBusyKey('')
    }
  }

  /** 无参数，返回 Promise<void>。界面预检只用于提示，服务端会重新核对目标、工作区和提交。 */
  const checkoutPR = async () => {
    if (writing.current || !review?.source_key || !review.head_sha || current || !branch.trim()) return
    writing.current = true
    setBusyKey(`checkout:${review.number}`)
    setCheckoutError('')
    try {
      const r = await collabApi.checkoutPR(project.id, review.number, review.source_key, review.head_sha, branch.trim())
      onStatusChanged(r.status, r.project)
      onBumped()
      setReview(null)
      notify(`已检出分支 ${r.branch}`)
    } catch (error) {
      setCheckoutError(error instanceof Error ? error.message : '请核对本地分支与工作区')
    } finally {
      writing.current = false
      setBusyKey('')
    }
  }

  /** 取 pr（RemotePR）请求关闭确认，无返回值。平台错误保留列表并提示。 */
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

  /** 取 iss（RemoteIssue）请求关闭确认，无返回值。平台错误保留列表并提示。 */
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

  /** 提交 iss（RemoteIssue）的确定性任务标识，返回 Promise<void>。失败时保留原记录供刷新核对。 */
  const importIssue = async (iss: RemoteIssue) => {
    if (!iss.import_id || writing.current) return
    writing.current = true
    setBusyKey(`import:${iss.number}`)
    try {
      const r = await collabApi.importIssue(project.id, iss.number, iss.import_id)
      notify(r.existed ? `该 Issue 已关联本地任务 #${r.task.number}` : `已转入本地计划任务 #${r.task.number}`, {
        actionLabel: '查看计划',
        onClick: onOpenPlan,
      })
      setIssues((cur) => (cur ? cur.map((x) => (x.import_id === iss.import_id ? { ...x, imported: true, candidate: undefined } : x)) : cur))
    } catch (e: any) {
      notify('转入计划失败：' + e.message, true)
    } finally {
      writing.current = false
      setBusyKey('')
    }
  }

  /** iss（RemoteIssue）存在旧版来源行时提示人工核对，无返回值。取消不发请求。 */
  const confirmImport = (iss: RemoteIssue) => {
    if (!iss.candidate) return void importIssue(iss)
    confirm({
      title: `可能已导入到任务 #${iss.candidate}`,
      description: '旧任务描述中有相同来源链接。请先核对已有任务，继续会新建独立任务并保留原任务。',
      confirmLabel: '仍然新建',
      onConfirm: () => importIssue(iss),
    })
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

      {review && (
        <Dialog
          title={`检出 #${review.number} 到新分支`}
          description={review.title}
          onClose={() => { if (!writing.current) setReview(null) }}
          footer={
            <>
              <button type="button" className="ui-btn" disabled={!!busyKey} onClick={() => setReview(null)}>取消</button>
              <button type="button" className="ui-btn ui-btn-primary" disabled={!!busyKey || !!current || !branch.trim() || !capability.available} onClick={() => void checkoutPR()}>
                {busyKey && <Loader2 className="h-3.5 w-3.5 animate-spin" />} 创建并切换
              </button>
            </>
          }
        >
          <div className="space-y-3">
            <p className="break-all text-[13px] text-muted">{caps?.repo_path} · {review.source_branch} · <code>{review.head_sha?.slice(0, 12)}</code></p>
            <Field label="新分支名" hint="已有的分支和未提交改动都会保留">
              <input className="ui-input font-mono" value={branch} disabled={!!busyKey} autoFocus onChange={(e) => { setBranch(e.target.value); setCheckoutError('') }} />
            </Field>
            {current && <Notice tone="warn">本地 {current.name} 已指向 {current.sha.slice(0, 12)}，请使用其他分支名。</Notice>}
            {dirty && <Notice tone="warn">检测到未提交改动。请先在变更页提交或手动存入 Stash，检出时会重新检查工作区。</Notice>}
            {checkoutError && <Notice tone="error">{checkoutError}</Notice>}
          </div>
        </Dialog>
      )}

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
                      disabled={!!busyKey || !pr.head_sha || !pr.source_key || !capability.available}
                      onClick={() => void previewPR(pr)}
                      title={!capability.available ? capability.reason : !pr.head_sha || !pr.source_key ? '缺少来源或提交信息，请刷新或升级服务端' : '核对来源并创建新分支'}
                    >
                      {busyKey === `preview:${pr.number}` ? <Loader2 className="h-3 w-3 animate-spin" /> : <Download className="h-3 w-3" />}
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
                        {!iss.import_id && <Tag>来源待核实</Tag>}
                        {iss.candidate && <Tag>可能关联任务 #{iss.candidate}</Tag>}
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
                        disabled={!!busyKey || iss.imported || !iss.import_id}
                        onClick={() => confirmImport(iss)}
                        title={iss.import_id ? '将此 Issue 导入为本地项目看板任务' : '缺少仓库或议题标识，请检查平台访问权限并刷新'}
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
