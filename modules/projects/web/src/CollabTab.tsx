/** 项目平台协作。列表来源、分支输入和导入预览仅存在当前页面，不参与同步。 */
import { LinkedTasks } from './LinkedTasks'
import { ProposalDialog } from './ProposalDialog'
import { ReviewActions } from './ReviewActions'
import { IssueExchange, type IssueTarget } from './IssueExchange'
import { useCallback, useEffect, useLayoutEffect, useRef, useState } from 'react'
import {
  CheckCircle2,
  CircleDot,
  Download,
  ExternalLink,
  FolderPlus,
  GitPullRequest,
  KeyRound,
  MessageSquare,
  RefreshCw,
  XCircle,
} from 'lucide-react'
import { useGitWriteAccess } from './useGitWriteAccess'
import { useResourceSuspension } from './useResourceVisibility'
import { CheckoutDialog } from './CheckoutDialog'
import { useLiveEvent, useSettingsChanged, useShell } from './runtime'
import { Card, EmptyState, Notice, Pill, Segmented, Tag } from './runtime'
import {
  collabApi,
  relTime,
  type GitStatus,
  type Task,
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
  // 同一账号可以原地更换凭据，仓库来源键仍然相同。每次授权刷新都产生新一轮确认，窗口本身继续保留手写草稿。
  const [generation, setGeneration] = useState(0)
  const binding = JSON.stringify([project.id, project.git_account_id, project.repo_remote, project.github_repo, project.archived, generation])
  const [sub, setSub] = useState<'prs' | 'issues'>('prs')
  const [stateFilter, setStateFilter] = useState<'open' | 'closed'>('open')
  const [prs, setPrs] = useState<RemotePR[] | null>(null)
  const [issues, setIssues] = useState<RemoteIssue[] | null>(null)
  const [err, setErr] = useState('')
  const [busyKey, setBusyKey] = useState('')
  const [expandedIssue, setExpandedIssue] = useState<number | null>(null)

  const capability = useGitWriteAccess(project)
  const [creating, setCreating] = useState<{ id: string; caps: PlatformCapabilities }>()
  const [reviewTarget, setReviewTarget] = useState<{ project: string; pr: RemotePR }>()
  const [review, setReview] = useState<RemotePR | null>(null)
  const request = useRef(0)
  const writing = useRef(false)
  // 关闭平台议题使用宿主确认框。切页或断网后即使列表未刷新，也不能沿用离开前的确认。
  // 只作废本窗口的关闭意图，不中断同一页面正在加载的列表或评审草稿。
  const closeEpoch = useRef(0)
  useResourceSuspension(() => { closeEpoch.current++ })
  // 目录或权限变化时卸载整个预览，切回原项目也必须重新核对。平台评审草稿独立保留。
  useLayoutEffect(() => { setReview(null) }, [project.local_dir, project.archived, capability.available])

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
  }, [project.id, project.repo_remote, project.github_repo, project.git_account_id, sub, stateFilter])

  // 改绑或切换筛选后先撤下旧平台行，不能沿用另一仓库同号请求的检出、反查或评审入口。
  useLayoutEffect(() => {
    setCaps(null)
    setPrs(null)
    setIssues(null)
    setReview(null)
    void load()
    return () => { request.current++ }
  }, [load])

  /** 无参数，无返回值。旧行和检出预览依赖账号授权，切换后立即撤下。保留独立的评审草稿供用户核对回执。 */
  function reloadBinding() {
    setGeneration(previous => previous + 1)
    setCaps(null)
    setPrs(null)
    setIssues(null)
    setReview(null)
    void load()
  }
  useSettingsChanged('git', reloadBinding)
  useLiveEvent(event => {
    if (event.type === 'reset' || event.type === 'features.changed') reloadBinding()
  })

  const hasLocal = !!project.local_dir

  /** 接收 iss（RemoteIssue，当前议题行），无返回值。列表变化后旧确认失效，平台回执未知时仅刷新列表。 */
  const closeIssue = (iss: RemoteIssue) => {
    if (!iss.import_id || !iss.close_version || writing.current || document.hidden) return
    const seq = request.current
    const epoch = closeEpoch.current
    confirm({
      title: `关闭 Issue #${iss.number}？`,
      description: `${caps?.repo_path || '当前仓库'} · ${iss.title}。仅关闭平台议题，关联任务仍需单独验收。`,
      danger: true,
      confirmLabel: '关闭 Issue',
      /** 无参数，返回 Promise<void>。同一窗口只允许一次写入，过期弹窗不会对重载后的仓库发起操作。 */
      onConfirm: async () => {
        if (seq !== request.current || writing.current) return
        if (epoch !== closeEpoch.current || document.hidden || !navigator.onLine) {
          notify('页面或网络状态已变化，请重新核对议题后再关闭。', true)
          return
        }
        writing.current = true
        setBusyKey(`close-iss:${iss.number}`)
        try {
          await collabApi.closeIssue(project.id, iss)
          if (seq === request.current) notify(`已关闭 Issue #${iss.number}`)
        } catch (reason) {
          if (seq === request.current) notify(reason instanceof Error ? reason.message : '关闭结果未知，请核对议题状态', true)
        } finally {
          writing.current = false
          setBusyKey('')
          if (seq === request.current) void load()
        }
      },
    })
  }

  const [matching, setMatching] = useState<IssueTarget>()
  // 改绑后旧议题编号可能指向另一个仓库，绘制新列表前撤下旧弹窗。本机已保存的方向仍按原稳定键保留。
  useLayoutEffect(() => { setMatching(undefined) }, [project.id, project.repo_remote, project.github_repo, project.git_account_id])
  useEffect(() => { setReviewTarget(undefined); setCreating(undefined) }, [project.id])

  /** 接收 task（Task，已确认字段的任务），更新匹配状态并提供看板入口，无返回值，列表失败由加载回调提示。 */
  function exchanged(task: Task) {
    setMatching(undefined)
    notify('已核对任务 #' + task.number, { actionLabel: '查看计划', onClick: onOpenPlan })
    onBumped()
    void load()
  }

  // 平台设置变更可能使能力暂时为空。保留当前窗口以便复制草稿或查询回执，不能套用其他项目的同号请求。
  const target = reviewTarget?.project === project.id ? reviewTarget.pr : undefined
  const form = creating?.id === project.id ? creating.caps : undefined
  if (!form && !target && caps && (!caps.provider || !caps.repo_path)) {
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
      {form && <ProposalDialog key={project.id} project={project} binding={binding} initial={form} caps={caps}
        branch={status?.detached ? '' : status?.branch || ''}
        dismiss={() => setCreating(undefined)}
        done={message => {
          setCreating(undefined)
          notify(message)
          if (stateFilter === 'open') void load()
          else setStateFilter('open')
        }} />}
      {target && <ReviewActions key={project.id} project={project.id} binding={binding} target={target}
        actions={!project.archived && caps?.review_source === target.source_key ? caps?.review_actions ?? [] : []}
        showPolicy={!!(caps?.review_checks || caps?.review_protection)}
        latest={prs?.find(item => item.source_key === target.source_key && item.object_id === target.object_id && item.number === target.number)}
        dismiss={() => setReviewTarget(undefined)}
        refresh={() => void load()}
        done={message => { setReviewTarget(undefined); notify(message); void load() }} />}
      {sub === 'issues' && <IssueExchange key={project.id} project={project.id} target={matching} select={setMatching} saved={exchanged} />}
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
          {sub === 'prs' && caps?.review_source && !project.archived && (
            <button type="button" className="ui-btn ui-btn-primary h-8 text-[12px]" onClick={() => setCreating({ id: project.id, caps })}>
              <GitPullRequest className="h-3.5 w-3.5" /> 新建 {caps.provider === 'gitlab' ? 'MR' : 'PR'}
            </button>
          )}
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

      {capability.available && review && !project.archived && (
        <CheckoutDialog project={project} pr={review} caps={caps} close={() => setReview(null)}
          saved={(next, updated) => {
            if (!capability.isCurrent()) return
            onStatusChanged(next, updated)
            onBumped()
            setReview(null)
            notify(`已检出分支 ${next.branch}`)
          }} />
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
              <div key={JSON.stringify([project.id, pr.source_key, pr.object_id, pr.number])} className="flex flex-wrap items-center gap-3 border-b border-hairline-soft px-4 py-3 last:border-b-0 sm:px-5">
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
                <div className="flex flex-wrap items-center gap-1.5">
                  {hasLocal && (
                    <button
                      type="button"
                      className="ui-btn h-7 px-2 text-[12px]"
                      disabled={!!busyKey || !pr.head_sha || !pr.source_key || !capability.available || project.archived}
                      onClick={() => { if (capability.isCurrent()) setReview(pr) }}
                      title={!capability.available ? capability.reason : !pr.head_sha || !pr.source_key ? '缺少来源或提交信息，请刷新或升级服务端' : '核对来源并创建新分支'}
                    >
                      <Download className="h-3 w-3" />
                      检出分支
                    </button>
                  )}
                  {pr.state === 'open' && !!caps?.review_actions?.length && (
                    <button type="button" className="ui-btn h-7 px-2 text-[12px]"
                      onClick={() => setReviewTarget({ project: project.id, pr })}>
                      <MessageSquare className="h-3.5 w-3.5" /> 评审
                    </button>
                  )}
                  <a href={pr.web_url} target="_blank" rel="noreferrer" className="ui-btn ui-btn-ghost h-7 px-2 text-[12px]" title="在远端打开">
                    <ExternalLink className="h-3.5 w-3.5" />
                  </a>
                </div>
                <div className="w-full min-w-0 sm:pl-7">
                  <LinkedTasks project={project.id} target={{ kind: 'review', source: pr.source_key, object: pr.object_id, page: pr.web_url }} />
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
                        {/* 列表中的空标签可能被编码为空值，不能让整页失去比较入口。提交前仍逐项检查完整的平台详情。 */}
                        {(iss.labels ?? []).map((lb) => (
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
                        disabled={!!busyKey || !iss.import_id}
                        onClick={() => setMatching({ number: iss.number, import_id: iss.import_id!, candidate: iss.candidate })}
                        title={iss.import_id ? '核对来源和字段差异' : '缺少仓库或议题标识，请检查平台访问权限并刷新'}
                      >
                        <FolderPlus className="h-3 w-3" />
                        {iss.imported ? '比较更新' : '转入计划'}
                      </button>
                      {iss.state === 'open' && caps?.authed && (
                        <button
                          type="button"
                          className="ui-btn ui-btn-ghost h-7 px-2 text-[12px] text-muted hover:text-tone-error"
                          disabled={!!busyKey || !iss.close_version}
                          title={iss.close_version ? '只关闭平台议题' : '无法核对议题身份，请刷新列表'}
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
