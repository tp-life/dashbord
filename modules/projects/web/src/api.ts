/** 项目模块的 HTTP 协议及本地展示类型。写操作与只读预览分开，避免旧端忽略用户确认的目标。 */
import type { TaskPosition } from './taskPosition'
import type { batchTarget, BatchAction } from './batchTargets'
import { api } from './runtime'
import type { ArtifactMapping, DockerConfig, Project } from './runtime'

export interface GitSnapshot {
  is_repo: boolean
  branch: string
  detached?: boolean
  upstream?: string
  ahead: number
  behind: number
  changed: number
  untracked: number
  conflicted?: number
  head_sha?: string
  head_msg?: string
  head_author?: string
  head_at?: string
  dirty_since?: string
  error?: string
  checked_at: string
}

export interface ProjectLink {
  label: string
  url: string
}

export type HubProject = Project & {
  kind: 'deploy' | 'code'
  repo_remote: string
  github_repo: string
  default_branch: string
  git_account_id?: string
  tags: string[]
  note_id: string
  archived: boolean
  pinned?: boolean
  links?: ProjectLink[]
  git?: GitSnapshot
}

export interface FileChange {
  path: string
  orig_path?: string
  index: string
  worktree: string
  kind: 'modified' | 'added' | 'deleted' | 'renamed' | 'untracked' | 'conflict' | 'typechange'
  staged: boolean
}

export interface GitStatus extends GitSnapshot {
  files: FileChange[]
}

export interface Commit {
  sha: string
  parents: string[]
  author: string
  author_email: string
  at: string
  refs?: string[]
  subject: string
  body?: string
}

export interface FileDiff {
  path: string
  orig_path?: string
  status: string
  additions: number
  deletions: number
  binary?: boolean
  patch: string
  truncated?: boolean
}

export interface CommitDetail extends Commit {
  committer: string
  files: FileDiff[]
}

export interface GitRef {
  name: string
  kind: 'local' | 'remote' | 'tag'
  sha: string
  upstream?: string
  track?: string
  current?: boolean
  subject: string
  at: string
}

export interface Candidate {
  dir: string
  name: string
  project_id?: string
  is_git?: boolean
  kind_hint?: string
}

export interface ImportResult {
  dir: string
  project?: HubProject
  error?: string
  existed?: boolean
}

export interface ProjectMeta {
  kind?: 'deploy' | 'code'
  local_dir?: string
  repo_remote?: string
  github_repo?: string
  default_branch?: string
  git_account_id?: string
  tags?: string[]
  note_id?: string
  archived?: boolean
  pinned?: boolean
  links?: ProjectLink[]
  description?: string
  name?: string
}

export interface ProjectNoteNode {
  id: string
  parent_id?: string
  title: string
  icon?: string
  depth: number
  updated_at: string
}

export interface ProjectNoteTree {
  status: 'unlinked' | 'missing' | 'linked' | 'denied' | 'unavailable'
  note_id: string
  root: ProjectNoteNode | null
  children: ProjectNoteNode[]
}

/** 批量预览与执行共用的项目回执，数量仅包含本模块保留的子项。 */
export interface BatchItemResult {
  tasks: number
  milestones: number
  updated_at: string
  id: string
  name: string
  ok: boolean
  message?: string
  error?: string
}

export interface ProjectReadme {
  exists: boolean
  path?: string
  name?: string
  format?: 'markdown' | 'text'
  content?: string
  size?: number
  truncated?: boolean
  source?: 'local' | 'remote'
  updated_at?: string
  html_url?: string
  raw_base_url?: string
}

export type RemoteOp = 'fetch' | 'pull' | 'push'

const base = (id: string) => `/api/projects-hub/${encodeURIComponent(id)}`

export interface ImportLocalInput {
  path: string
  name?: string
  slug?: string
  service_type?: 'binary' | 'frontend' | 'script' | 'docker' | 'legacy'
  description?: string
  build_command?: string
  artifact_mappings?: ArtifactMapping[]
  ignore_patterns?: string[]
  default_remote_dir?: string
  default_exec_start?: string
  post_extract_cmd?: string
  default_docker_config?: DockerConfig
  kind?: 'deploy' | 'code'
}

export const projectsApi = {
  list: () => api<HubProject[]>('/api/projects-hub'),
  refreshAll: () => api<HubProject[]>('/api/projects-hub/refresh', { method: 'POST' }),
  scan: (root: string, depth = 3, includeNonGit = true) =>
    api<{ root: string; candidates: Candidate[]; truncated: boolean }>('/api/projects-hub/scan', {
      method: 'POST',
      body: JSON.stringify({ root, depth, include_non_git: includeNonGit }),
    }),
  import: (dirs: string[]) => api<ImportResult[]>('/api/projects-hub/import', { method: 'POST', body: JSON.stringify({ dirs }) }),
  importLocal: (input: ImportLocalInput) =>
    api<{ project: HubProject; existed?: boolean }>('/api/projects-hub/import-local', { method: 'POST', body: JSON.stringify(input) }),
  meta: (id: string, m: ProjectMeta) => api<HubProject>(`${base(id)}/meta`, { method: 'PUT', body: JSON.stringify(m) }),
  /** 将 action（BatchAction）、targets（目标快照数组）和 preview（boolean）提交给宿主，返回回执 Promise，网络或版本错误向上抛出。 */
  batch: (action: BatchAction, targets: ReturnType<typeof batchTarget>[], preview: boolean) =>
    api<{ results: BatchItemResult[] }>('/api/projects-hub/batch/v2', { method: 'POST', body: JSON.stringify({ action, targets, preview }) }),
  noteTree: (id: string) => api<ProjectNoteTree>(`${base(id)}/note-tree`),
  refresh: (id: string) => api<HubProject>(`${base(id)}/refresh`, { method: 'POST' }),
  status: (id: string) => api<GitStatus>(`${base(id)}/git/status`),
  log: (id: string, opts: { skip?: number; limit?: number; all?: boolean; ref?: string; q?: string; author?: string; path?: string } = {}) => {
    const q = new URLSearchParams()
    if (opts.skip) q.set('skip', String(opts.skip))
    if (opts.limit) q.set('limit', String(opts.limit))
    if (opts.all) q.set('all', '1')
    if (opts.ref) q.set('ref', opts.ref)
    if (opts.q) q.set('q', opts.q)
    if (opts.author) q.set('author', opts.author)
    if (opts.path) q.set('path', opts.path)
    return api<Commit[]>(`${base(id)}/git/log?${q}`)
  },
  commit: (id: string, sha: string) => api<CommitDetail>(`${base(id)}/git/commits/${sha}`),
  workDiff: (id: string, path: string, staged: boolean) =>
    api<FileDiff>(`${base(id)}/git/diff?${new URLSearchParams({ path, staged: staged ? '1' : '0' })}`),
  refs: (id: string) => api<GitRef[]>(`${base(id)}/git/refs`),
  remote: (id: string, op: RemoteOp) =>
    api<{ ok: boolean; output: string; error?: string; project: HubProject }>(`${base(id)}/git/${op}`, { method: 'POST' }),
  readme: (id: string, refresh = false) =>
    api<ProjectReadme>(`${base(id)}/readme${refresh ? '?refresh=1' : ''}`),
  readmeAssetUrl: (id: string, relPath: string) =>
    `${base(id)}/readme/asset?${new URLSearchParams({ path: relPath })}`,
}

export interface StashEntry {
  ref: string
  message: string
  at: string
}

export const gitOpsApi = {
  stage: (id: string, body: { paths?: string[]; all?: boolean }) =>
    api<{ status: GitStatus; project: HubProject }>(`${base(id)}/git/stage`, { method: 'POST', body: JSON.stringify(body) }),
  unstage: (id: string, body: { paths?: string[]; all?: boolean }) =>
    api<{ status: GitStatus; project: HubProject }>(`${base(id)}/git/unstage`, { method: 'POST', body: JSON.stringify(body) }),
  discard: (id: string, path: string, untracked = false) =>
    api<{ status: GitStatus; project: HubProject }>(`${base(id)}/git/discard`, { method: 'POST', body: JSON.stringify({ path, untracked }) }),
  commit: (id: string, message: string, amend = false) =>
    api<{ ok: boolean; output: string; status: GitStatus; project: HubProject }>(`${base(id)}/git/commit`, {
      method: 'POST',
      body: JSON.stringify({ message, amend }),
    }),
  stashes: (id: string) => api<{ stashes: StashEntry[] }>(`${base(id)}/git/stashes`).then((r) => r.stashes),
  stash: (id: string, body: { action: 'push' | 'pop' | 'apply' | 'drop'; ref?: string; message?: string; include_untracked?: boolean }) =>
    api<{ ok: boolean; output: string; status?: GitStatus; stashes: StashEntry[]; project: HubProject }>(`${base(id)}/git/stash`, {
      method: 'POST',
      body: JSON.stringify(body),
    }),
  branch: (id: string, body: { action: 'switch' | 'create' | 'delete'; name: string; base?: string; auto_stash?: boolean }) =>
    api<{ ok: boolean; output: string; stashed?: boolean; status?: GitStatus; refs: GitRef[]; project: HubProject }>(`${base(id)}/git/branch`, {
      method: 'POST',
      body: JSON.stringify(body),
    }),
}

export interface DecomposedTask {
  title: string
  description: string
  priority: 0 | 1 | 2 | 3
  suggested_due_days?: number
}

export const projectAiApi = {
  status: () => api<{ configured: boolean }>('/api/projects-hub/ai/status'),
  commitMessageUrl: (id: string) => `${base(id)}/ai/commit-message`,
  diagnoseUrl: (id: string) => `${base(id)}/ai/diagnose`,
  summaryUrl: (id: string) => `${base(id)}/ai/summary`,
  /** 接收项目 ID，返回拆解接口路径，编码标识后使用，无网络请求。 */
  decomposeUrl: (id: string) => `${base(id)}/ai/decompose-plan`,
  /** 接收项目、需求、里程碑和一次性授权（均为字符串），返回候选任务，授权失效或网络失败时拒绝。 */
  decomposePlan: (id: string, prompt: string, milestone_id: string, confirmation: string) =>
    api<{ tasks: DecomposedTask[] }>(`${base(id)}/ai/decompose-plan`, {
      method: 'POST',
      body: JSON.stringify({ prompt, milestone_id, confirmation }),
    }),
}

export function isDirty(g?: GitSnapshot): boolean {
  return !!g && g.changed + g.untracked + (g.conflicted || 0) > 0
}

export function shortSha(sha?: string): string {
  return (sha || '').slice(0, 7)
}

export function relTime(iso?: string): string {
  if (!iso) return ''
  const t = new Date(iso).getTime()
  if (!t || t < 0) return ''
  const s = Math.round((Date.now() - t) / 1000)
  if (s < 60) return '刚刚'
  if (s < 3600) return `${Math.floor(s / 60)} 分钟前`
  if (s < 86400) return `${Math.floor(s / 3600)} 小时前`
  if (s < 86400 * 30) return `${Math.floor(s / 86400)} 天前`
  const d = new Date(t)
  return `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, '0')}-${String(d.getDate()).padStart(2, '0')}`
}

// ---------------------------------------------------------------- plan

export type TaskStatus = 'todo' | 'doing' | 'done'

export interface Milestone {
  id: string
  project_id: string
  title: string
  description: string
  due_at?: string | null
  done: boolean
  remind_minutes: number
  sort_order: number
  created_at: string
  updated_at: string
}

export interface TaskCommit {
  sha: string
  subject: string
  author: string
  at: string
  closes: boolean
}

export interface Task {
  id: string
  project_id: string
  milestone_id: string
  number: number
  title: string
  description: string
  status: TaskStatus
  priority: number
  due_at?: string | null
  all_day: boolean
  remind_minutes: number
  sort_order: number
  closed_by_commit?: string
  commits?: TaskCommit[]
  created_at: string
  updated_at: string
  done_at?: string | null
}

export type TaskInput = Pick<Task, 'title' | 'description' | 'status' | 'priority' | 'milestone_id' | 'all_day' | 'remind_minutes'> & { due_at: string | null }
export type MilestoneInput = Pick<Milestone, 'title' | 'description' | 'done' | 'remind_minutes'> & { due_at: string | null }

export const STATUS_LABEL: Record<TaskStatus, string> = { todo: '待办', doing: '进行中', done: '完成' }
export const PRIORITY_LABEL = ['无', '低', '中', '高']

export interface AggregatedTask extends Task {
  project_name: string
  milestone_title?: string
}

export interface AggregatedMilestone extends Milestone {
  project_name: string
  total_tasks: number
  done_tasks: number
  overdue: boolean
}

/** 研发首页仅读取可导航的摘要，避免聚合完整看板、任务描述及提交历史。 */
export interface DevelopmentSummary {
  tasks: Pick<AggregatedTask, 'id' | 'project_id' | 'project_name' | 'title' | 'due_at' | 'status' | 'all_day'>[]
  milestones: Pick<AggregatedMilestone, 'id' | 'project_id' | 'project_name' | 'title' | 'due_at' | 'total_tasks' | 'done_tasks'>[]
}

/** 仅回收站可见的摘要。批次与版本原样传回，防止旧页面恢复了下一次回收。 */
export interface RecycledPlanItem {
  kind: 'task' | 'milestone'
  id: string
  title: string
  number?: number
  updated_at: string
  lifecycle: { batch: string; revision: number; recycled_at: string; expires_at: string }
}

export const planApi = {
  /** 按项目、取消信号和可选分页末项查询，返回一页摘要。无效游标或取消会拒绝 Promise。 */
  recycled: (project: string, signal: AbortSignal, after?: RecycledPlanItem) => {
    const cursor = after ? '?' + new URLSearchParams({ before: after.lifecycle.recycled_at, kind: after.kind, id: after.id }) : ''
    return api<{ items: RecycledPlanItem[]; more: boolean }>(`${base(project)}/recycle${cursor}`, { signal })
  },
  /** 用 project（项目标识）、item（回收摘要）及 confirmation（预检摘要）清理单条任务或里程碑。返回登记回执，条件变化时拒绝，禁止自动重试。 */
  cleanupPlan: (project: string, item: RecycledPlanItem, confirmation: string) =>
    api<{ ok: true; warning?: string }>(`${base(project)}/recycle/cleanup`, {
      method: 'POST',
      body: JSON.stringify({ kind: item.kind, id: item.id, batch: item.lifecycle.batch, confirmation }),
    }),
  /** 按项目标识和摘要恢复单项，返回登记回执。版本、批次或归属冲突时拒绝 Promise。 */
  restore: (project: string, item: RecycledPlanItem) =>
    api<{ ok: true; warning?: string }>(`${base(project)}/recycle/restore`, {
      method: 'POST',
      body: JSON.stringify({ kind: item.kind, id: item.id, batch: item.lifecycle.batch, expected_updated_at: item.updated_at }),
    }),
  /** 接收取消信号，返回本次计划摘要的 Promise，取消或请求失败时拒绝，调用方保留已有内容。 */
  development: (signal: AbortSignal) => api<DevelopmentSummary>('/api/projects-hub/development', { signal }),
  get: (id: string) => api<{ milestones: Milestone[]; tasks: Task[] }>(`${base(id)}/plan`),
  allTasks: (opts: { status?: 'open' | 'done' | 'all'; project_id?: string; priority?: number; overdue?: boolean; q?: string } = {}) => {
    const p = new URLSearchParams()
    if (opts.status) p.set('status', opts.status)
    if (opts.project_id) p.set('project_id', opts.project_id)
    if (opts.priority !== undefined && opts.priority >= 0) p.set('priority', String(opts.priority))
    if (opts.overdue) p.set('overdue', '1')
    if (opts.q) p.set('q', opts.q)
    return api<{ tasks: AggregatedTask[] }>(`/api/projects-hub/tasks?${p}`).then((r) => r.tasks)
  },
  allMilestones: (opts: { include_done?: boolean; project_id?: string } = {}) => {
    const p = new URLSearchParams()
    if (opts.include_done) p.set('include_done', '1')
    if (opts.project_id) p.set('project_id', opts.project_id)
    return api<{ milestones: AggregatedMilestone[] }>(`/api/projects-hub/milestones?${p}`).then((r) => r.milestones)
  },
  /** 根据 id（项目 ID）、t（TaskInput）和可选 operation（UUID）创建任务。返回任务 Promise，操作冲突向上传递。 */
  createTask: (id: string, t: TaskInput, operation?: string) =>
    api<Task>(`${base(id)}/tasks`, { method: 'POST', body: JSON.stringify({ ...t, operation_id: operation }) }),
  /** 按 tid（任务 ID）、t（TaskInput）及可选 original（Task）更新。返回任务 Promise，过期编辑返回冲突。 */
  updateTask: (tid: string, t: TaskInput, original?: Task) =>
    api<Task>(`/api/projects-hub/tasks/${tid}`, { method: 'PUT', body: JSON.stringify({ ...t, project_id: original?.project_id, expected_updated_at: original?.updated_at }) }),
  /** 接收用户看到的 task（任务），返回回收回执 Promise，缺版本或并发变更时抛出请求错误。 */
  recycleTask: (task: Task) => recyclePlanItem('tasks', task),
  /** 向 id（项目标识）提交 position（TaskPosition）。返回实际变更数的 Promise，版本或列冲突向上传递。 */
  positionTask: (id: string, position: TaskPosition) =>
    api<{ changed: number }>(`${base(id)}/tasks/position`, { method: 'POST', body: JSON.stringify(position) }),
  moveTasks: (id: string, status: TaskStatus, ids: string[]) => api(`${base(id)}/tasks/move`, { method: 'POST', body: JSON.stringify({ status, ids }) }),
  /** 接收项目标识、里程碑表单和可选新建操作号，返回已确认记录。重复提交的内容不一致时抛出冲突。 */
  createMilestone: (id: string, m: MilestoneInput, operation?: string) =>
    api<Milestone>(`${base(id)}/milestones`, { method: 'POST', body: JSON.stringify({ ...m, operation_id: operation }) }),
  /** 接收打开时的里程碑和编辑值，返回更新结果的 Promise。保留原时间精度，版本不匹配时拒绝。 */
  updateMilestone: (original: Milestone, input: MilestoneInput) =>
    api<Milestone>(`/api/projects-hub/milestones/${original.id}`, {
      method: 'PUT',
      body: JSON.stringify({ ...input, project_id: original.project_id, expected_updated_at: original.updated_at }),
    }),
  /** 接收 milestone（里程碑及原版本），返回回收回执 Promise，版本不符或事务失败时抛出请求错误。 */
  recycleMilestone: (milestone: Milestone) => recyclePlanItem('milestones', milestone),
}

/**
 * kind 指定任务或里程碑，item 是用户确认的原记录。返回带同步提示的回收回执，失败时透传接口错误。
 * 使用独立路径使旧服务端不能忽略版本执行删除，保留原始时间字符串以免毫秒转换丢失精度。
 */
function recyclePlanItem(kind: 'tasks' | 'milestones', item: Task | Milestone) {
  const params = new URLSearchParams({ project_id: item.project_id, expected_updated_at: item.updated_at })
  return api<{ ok: true; sync_pending?: boolean; warning?: string }>(
    `/api/projects-hub/${kind}/${encodeURIComponent(item.id)}/recycle?${params}`, { method: 'POST' },
  )
}

export function taskInput(t: Task): TaskInput {
  return {
    title: t.title,
    description: t.description,
    status: t.status,
    priority: t.priority,
    milestone_id: t.milestone_id,
    all_day: t.all_day,
    remind_minutes: t.remind_minutes,
    due_at: t.due_at || null,
  }
}

/** 接收任务的截止时间、全天标识、状态和可选的当前时刻，返回是否逾期。未设日期或已完成不逾期，无异常。 */
export function isOverdue(t: Pick<Task, 'due_at' | 'all_day' | 'status'>, now = new Date()): boolean {
  if (!t.due_at || t.status === 'done') return false
  const due = new Date(t.due_at)
  if (t.all_day) due.setDate(due.getDate() + 1)
  return due <= now
}

// ---------------------------------------------------------------- CI (GitHub Actions)

export interface GitHubStatus {
  source: 'gh' | 'token' | ''
  user?: string
  error?: string
  gh_installed: boolean
  has_token: boolean
  prefer_token: boolean
}

export interface Workflow {
  id: number
  name: string
  path: string
  state: string
  html_url: string
  local_file: boolean
  dispatchable: boolean
}

export interface DispatchInput {
  name: string
  description?: string
  required?: boolean
  default?: string
  type: 'string' | 'boolean' | 'choice' | 'number' | 'environment'
  options?: string[]
}

export interface LocalWorkflow {
  path: string
  file: string
  name: string
  triggers: string[]
  branches?: string[]
  schedules?: string[]
  jobs: string[]
  dispatchable: boolean
  inputs?: DispatchInput[]
  error?: string
}

export interface LocalCI {
  repo: { root: string; remote: string; remote_name: string; github_repo: string; default_branch: string }
  manual: boolean
  workflows: LocalWorkflow[]
  provider?: string
  provider_label?: string
  repo_path?: string
  web_url?: string
  authed?: boolean
  account_name?: string
}

export interface WorkflowRun {
  id: number
  name: string
  display_title: string
  workflow_id: number
  head_branch: string
  head_sha: string
  event: string
  status: string
  conclusion: string | null
  run_number: number
  run_attempt: number
  html_url: string
  created_at: string
  updated_at: string
  run_started_at: string
  actor: { login: string }
}

export interface JobStep {
  name: string
  status: string
  conclusion: string | null
  number: number
  started_at?: string | null
  completed_at?: string | null
}

export interface Job {
  id: number
  name: string
  status: string
  conclusion: string | null
  started_at?: string | null
  completed_at?: string | null
  html_url: string
  steps: JobStep[]
}

export interface CommitCI {
  state: 'running' | 'success' | 'failure' | 'cancelled'
  url: string
  runs: number
}

export interface WorkflowTemplate {
  id: string
  name: string
  description: string
  file: string
  content: string
  exists: boolean
  existing?: string
}

export const ciApi = {
  status: () => api<GitHubStatus>('/api/projects-hub/github/status'),
  saveSettings: (s: { token?: string; clear_token?: boolean; prefer_token: boolean }) =>
    api<GitHubStatus>('/api/projects-hub/github/settings', { method: 'PUT', body: JSON.stringify(s) }),
  local: (id: string) => api<LocalCI>(`${base(id)}/ci/local`),
  workflowFile: (id: string, file: string) => api<{ file: string; path: string; content: string }>(`${base(id)}/ci/local/${encodeURIComponent(file)}`),
  saveWorkflowFile: (id: string, file: string, content: string) =>
    api<{ ok: boolean; workflow: LocalWorkflow }>(`${base(id)}/ci/local/${encodeURIComponent(file)}`, { method: 'PUT', body: JSON.stringify({ content }) }),
  workflows: (id: string) => api<{ workflows: Workflow[]; unpushed: LocalWorkflow[] }>(`${base(id)}/ci/workflows`),
  runs: (id: string, opts: { branch?: string; workflow?: number; page?: number } = {}) => {
    const q = new URLSearchParams()
    if (opts.branch) q.set('branch', opts.branch)
    if (opts.workflow) q.set('workflow', String(opts.workflow))
    if (opts.page && opts.page > 1) q.set('page', String(opts.page))
    return api<{ runs: WorkflowRun[]; total: number; provider?: string; ci_unavailable?: boolean; ci_reason?: string }>(`${base(id)}/ci/runs?${q}`)
  },
  commits: (id: string) => api<Record<string, CommitCI>>(`${base(id)}/ci/commits`),
  jobs: (id: string, runId: number) => api<Job[]>(`${base(id)}/ci/runs/${runId}/jobs`),
  log: (id: string, jobId: number) => api<{ log: string; truncated: boolean }>(`${base(id)}/ci/jobs/${jobId}/log`),
  action: (id: string, runId: number, action: 'rerun' | 'rerun-failed' | 'cancel') => api(`${base(id)}/ci/runs/${runId}/${action}`, { method: 'POST' }),
  dispatch: (id: string, workflow: string, ref: string, inputs: Record<string, string>) =>
    api(`${base(id)}/ci/dispatch`, { method: 'POST', body: JSON.stringify({ workflow, ref, inputs }) }),
  templates: (id: string) => api<{ templates: WorkflowTemplate[]; local: LocalWorkflow[] }>(`${base(id)}/ci/templates`),
  writeTemplate: (id: string, tid: string, content: string, file: string, overwrite: boolean) =>
    api<{ ok: boolean; file: string }>(`${base(id)}/ci/templates/${tid}`, { method: 'POST', body: JSON.stringify({ content, file, overwrite }) }),
}

/** Display state of a run: running | success | failure | cancelled | skipped. */
export function runState(r: { status: string; conclusion: string | null }): 'running' | 'success' | 'failure' | 'cancelled' | 'skipped' {
  if (r.status !== 'completed') return 'running'
  switch (r.conclusion) {
    case 'success':
      return 'success'
    case 'cancelled':
      return 'cancelled'
    case 'skipped':
    case 'neutral':
      return 'skipped'
    default:
      return 'failure'
  }
}

export function fmtDuration(fromIso?: string | null, toIso?: string | null): string {
  if (!fromIso) return ''
  const a = new Date(fromIso).getTime()
  const b = toIso ? new Date(toIso).getTime() : Date.now()
  if (!a || !b || b < a) return ''
  const s = Math.round((b - a) / 1000)
  if (s < 60) return `${s}s`
  if (s < 3600) return `${Math.floor(s / 60)}m${String(s % 60).padStart(2, '0')}s`
  return `${Math.floor(s / 3600)}h${String(Math.floor((s % 3600) / 60)).padStart(2, '0')}m`
}

// ---------------------------------------------------------------- scripts, open with, release

export interface Script {
  id: string
  source: 'make' | 'npm' | 'pnpm' | 'yarn' | 'bun' | 'just' | 'go' | 'cargo' | 'custom'
  name: string
  dir: string
  command: string
  long: boolean
  pinned?: boolean
  has_env?: boolean
}

/** A way to run the project as a local service: build, then start (项目 › 本机运行). */
export interface RunTarget {
  label: string
  build: string
  command: string
  dir: string
  note?: string
}

export interface ScriptEnvVar {
  key: string
  value: string
}

/** 项目内保存的命令。只有尚未提交的新增行允许缺少标识。 */
export interface CustomScript {
  id?: string
  name: string
  command: string
  dir?: string
  pinned?: boolean
  env?: ScriptEnvVar[]
}

export interface ScriptRun {
  id: string
  project_id: string
  script_id: string
  name: string
  command: string
  dir: string
  status: 'running' | 'success' | 'error' | 'cancelled'
  exit_code: number
  started_at: string
  finished_at?: string
}

export const scriptsApi = {
  /** 按 id（项目标识）和 view（用途）异步读取快照，非编辑视图省略变量。网络或读取失败拒绝。 */
  list: (id: string, view: 'editor' | 'overview' | 'suggestions' = 'editor') =>
    api<{ scripts: Script[]; custom: CustomScript[]; custom_version?: string; custom_warning?: string; runs: ScriptRun[]; run_targets?: RunTarget[] }>(`${base(id)}/scripts?view=${view}`),
  /** 按 id（项目标识）、version（打开时版本）和 list（命令草稿）保存，返回已分配标识的列表，版本过期时拒绝。 */
  saveCustom: (id: string, version: string, list: CustomScript[]) =>
    api<CustomScript[]>(`${base(id)}/scripts/custom`, { method: 'PUT', body: JSON.stringify({ custom_version: version, scripts: list }) }),
  /** 按 id（项目标识）、script（列表命令）及 version（预览版本）启动，异步返回运行记录。拒绝旧端的无版本自定义命令。 */
  run: async (id: string, script: Script, version?: string) => {
    if (script.source === 'custom' && !version) throw new Error('请升级服务端并重新读取自定义命令')
    return api<ScriptRun>(`${base(id)}/scripts/run`, { method: 'POST', body: JSON.stringify({ script_id: script.id, custom_version: version }) })
  },
  output: (runId: string, since: number) =>
    api<{ run: ScriptRun; output: string; next: number; truncated: boolean }>(`/api/projects-hub/script-runs/${runId}?since=${since}`),
  stop: (runId: string) => api(`/api/projects-hub/script-runs/${runId}/stop`, { method: 'POST' }),
}

export interface Opener {
  id: string
  name: string
  kind: 'editor' | 'terminal' | 'files'
}

export const openApi = {
  openers: () => api<{ openers: Opener[]; display: boolean }>('/api/projects-hub/openers'),
  open: (id: string, opener: string, path?: string) => api(`${base(id)}/open`, { method: 'POST', body: JSON.stringify({ opener, path }) }),
}

/** 已确认的版本计划允许重新填入表单，不携带设备执行权限或完成标记。 */
export interface ReleaseIntent {
  version: string
  sha: string
  target: string
  notes: string
  push: boolean
  create_release: boolean
  draft: boolean
  prerelease: boolean
}

/** 新字段缺失表示旧服务端。列表仍可查看，无法固定目标时禁止发布。 */
export interface ReleasePlan {
  head_sha?: string
  source_key?: string
  target?: string
  destination?: string
  push_error?: string
  history?: ReleaseIntent[]
  last_tag: string
  commits: number
  groups: { key: string; title: string; commits: Commit[] }[]
  level: 'major' | 'minor' | 'patch'
  suggestions: Record<'patch' | 'minor' | 'major', string>
  suggested: string
  changelog: string
  tags: { name: string; sha: string; at: string; subject: string }[]
  branch: string
  default_branch: string
  dirty: boolean
  unpushed: number
  remote: string
  tag_workflows: string[]
  github: boolean
  provider?: string
  provider_label?: string
  can_release?: boolean
}

/** 发布接口的传输失败由对话框保留输入，任何请求都不得离线排队。 */
export const releaseApi = {
  /** 按 id（string，项目标识）返回预览 Promise，读取失败时拒绝。 */
  plan: (id: string) => api<ReleasePlan>(`${base(id)}/release`),
  /** 提交 id（string）与 body（版本计划和本机预览），返回分步结果 Promise。权限或网络错误时拒绝。 */
  create: (id: string, body: ReleaseIntent & { source_key: string; head_sha: string }) =>
    api<{ ok: boolean; error?: string; steps: string[]; tag: string; release_url?: string }>(`${base(id)}/release/v2`, { method: 'POST', body: JSON.stringify(body) }),
}

export interface PlatformCapabilities {
  provider: string
  provider_label: string
  repo_path: string
  web_url: string
  authed: boolean
  account_name?: string
  releases: boolean
  pull_requests: boolean
  issues: boolean
  ci: boolean
  ci_dispatch: boolean
  ci_workflow_gen: boolean
}

/** 预览时的完整提交和仓库标识必须原样交回服务端，旧服务端缺少这两个字段时只允许查看。 */
export interface RemotePR {
  head_sha?: string
  source_key?: string
  number: number
  title: string
  state: 'open' | 'closed' | 'merged'
  draft?: boolean
  source_branch: string
  target_branch: string
  author: string
  comments: number
  web_url: string
  updated_at: string
}

/** import_id 是当前来源对应的稳定任务键，candidate 只提示历史任务编号。 */
export interface RemoteIssue {
  import_id?: string
  candidate?: number
  number: number
  title: string
  body?: string
  state: 'open' | 'closed'
  labels: string[]
  author: string
  comments: number
  web_url: string
  updated_at: string
  imported?: boolean
}

export const collabApi = {
  capabilities: (id: string) => api<PlatformCapabilities>(`${base(id)}/remote/capabilities`),
  prs: (id: string, state: 'open' | 'closed' | 'all' = 'open') =>
    api<{ provider: string; provider_label: string; prs: RemotePR[] }>(`${base(id)}/collab/prs?state=${state}`),
  /** 按 id（string）、num（number）及预览来源、提交、新分支（均为 string）检出。返回异步状态，冲突时拒绝。 */
  checkoutPR: (id: string, num: number, source_key: string, head_sha: string, branch: string) =>
    api<{ ok: boolean; branch: string; status: GitStatus; project: HubProject }>(`${base(id)}/collab/prs/${num}/checkout/v2`, {
      method: 'POST',
      body: JSON.stringify({ source_key, head_sha, branch }),
    }),
  closePR: (id: string, num: number) => api<{ ok: boolean }>(`${base(id)}/collab/prs/${num}/close`, { method: 'POST' }),
  issues: (id: string, state: 'open' | 'closed' | 'all' = 'open') =>
    api<{ provider: string; provider_label: string; issues: RemoteIssue[] }>(`${base(id)}/collab/issues?state=${state}`),
  closeIssue: (id: string, num: number) => api<{ ok: boolean }>(`${base(id)}/collab/issues/${num}/close`, { method: 'POST' }),
  /** 按项目 id（string）、议题 num（number）和 import_id（string）请求导入。返回任务回执，来源过期时拒绝。 */
  importIssue: (id: string, num: number, import_id: string) =>
    api<{ task: Task; existed: boolean }>(`${base(id)}/collab/issues/${num}/import-task/v2`, { method: 'POST', body: JSON.stringify({ import_id }) }),
}

// eslint-disable-next-line no-control-regex
const ANSI = /\x1b\[[0-9;?]*[ -/]*[@-~]|\x1b\][^\x07]*(\x07|\x1b\\)/g
export const stripAnsi = (s: string) => s.replace(ANSI, '').replace(/\r(?!\n)/g, '\n')

// ---------------------------------------------------------------- remote import & git accounts

export type GitProvider = 'github' | 'gitlab' | 'gitea'

export const BUILTIN_GITHUB_ACCOUNT_ID = 'builtin-github'

export interface GitAccount {
  id: string
  name: string
  provider: GitProvider
  base_url: string
  username: string
  has_token: boolean
  default_protocol: 'https' | 'ssh'
  ssh_key_id: string
  via_proxy: boolean
  builtin?: boolean
  auth_source?: 'gh' | 'token' | ''
  status_error?: string
  created_at?: string
  updated_at?: string
}

export interface GitAccountInput {
  name: string
  provider: GitProvider
  base_url: string
  token?: string
  clear_token?: boolean
  default_protocol: 'https' | 'ssh'
  ssh_key_id: string
  via_proxy: boolean
}

export interface RemoteRepo {
  full_name: string
  name: string
  description: string
  language?: string
  owner?: string
  clone_http: string
  clone_ssh: string
  web_url: string
  default_branch: string
  private: boolean
  archived: boolean
  updated_at: string
  project_id?: string
}

export interface RepoListResult {
  repos: RemoteRepo[]
  page: number
  has_more: boolean
}

export interface CloneTask {
  id: string
  project_id?: string
  name: string
  repo_url: string
  target_dir: string
  branch?: string
  depth?: number
  git_account_id?: string
  via_proxy?: boolean
  status: 'running' | 'success' | 'error' | 'cancelled'
  error?: string
  started_at: string
  finished_at?: string
}

export interface RemoteImportItem {
  name?: string
  repo_url: string
  default_branch?: string
  github_repo?: string
  git_account_id?: string
  description?: string
}

export interface RemoteImportRequest {
  items: RemoteImportItem[]
  mode: 'clone' | 'reference'
  target_root?: string
  protocol?: 'https' | 'ssh'
  ssh_key_id?: string
  via_proxy?: boolean
  depth?: number
}

export interface RemoteImportRefResult {
  repo_url: string
  project?: HubProject
  existed?: boolean
  error?: string
}

export interface RemoteImportResponse {
  mode: 'clone' | 'reference'
  tasks?: CloneTask[]
  errors?: { name: string; repo_url: string; error: string }[]
  results?: RemoteImportRefResult[]
}

export interface ManagedSSHKey {
  id: string
  name: string
  fingerprint: string
  has_private_key: boolean
  has_passphrase: boolean
}

export const remoteApi = {
  accounts: () => api<GitAccount[]>('/api/projects-hub/git-accounts'),
  createAccount: (input: GitAccountInput) =>
    api<GitAccount>('/api/projects-hub/git-accounts', { method: 'POST', body: JSON.stringify(input) }),
  updateAccount: (id: string, input: GitAccountInput) =>
    api<GitAccount>(`/api/projects-hub/git-accounts/${encodeURIComponent(id)}`, { method: 'PUT', body: JSON.stringify(input) }),
  deleteAccount: (id: string) =>
    api(`/api/projects-hub/git-accounts/${encodeURIComponent(id)}`, { method: 'DELETE' }),
  listRepos: (accountId: string, opts: { q?: string; page?: number; per_page?: number; owner?: string; visibility?: string; via_proxy?: boolean } = {}) => {
    const q = new URLSearchParams()
    if (opts.q) q.set('q', opts.q)
    if (opts.page && opts.page > 1) q.set('page', String(opts.page))
    if (opts.per_page) q.set('per_page', String(opts.per_page))
    if (opts.owner) q.set('owner', opts.owner)
    if (opts.visibility) q.set('visibility', opts.visibility)
    if (opts.via_proxy !== undefined) q.set('via_proxy', opts.via_proxy ? '1' : '0')
    return api<RepoListResult>(`/api/projects-hub/git-accounts/${encodeURIComponent(accountId)}/repos?${q}`)
  },
  import: (req: RemoteImportRequest) =>
    api<RemoteImportResponse>('/api/projects-hub/remote/import', { method: 'POST', body: JSON.stringify(req) }),
  cloneTasks: () => api<CloneTask[]>('/api/projects-hub/clone-tasks'),
  cloneTask: (tid: string, since = 0) =>
    api<{ task: CloneTask; output: string; next: number; truncated: boolean }>(`/api/projects-hub/clone-tasks/${encodeURIComponent(tid)}?since=${since}`),
  cancelClone: (tid: string) =>
    api(`/api/projects-hub/clone-tasks/${encodeURIComponent(tid)}/cancel`, { method: 'POST' }),
  cloneProject: (
    id: string,
    body: { target_root: string; dir_name?: string; repo_url?: string; branch?: string; depth?: number; git_account_id?: string; ssh_key_id?: string; via_proxy?: boolean },
  ) => api<CloneTask>(`${base(id)}/clone`, { method: 'POST', body: JSON.stringify(body) }),
  bindLocal: (id: string, local_dir: string) =>
    api<HubProject>(`${base(id)}/bind-local`, { method: 'POST', body: JSON.stringify({ local_dir }) }),
  sshKeys: () => api<{ ssh_keys: ManagedSSHKey[] }>('/api/deploy/ssh-keys').then((r) => r.ssh_keys || []),
}

export function isRemoteRef(p: Pick<HubProject, 'local_dir' | 'repo_remote' | 'github_repo'>): boolean {
  return !p.local_dir && !!(p.repo_remote || p.github_repo)
}

export function isLocalNonGit(p: Pick<HubProject, 'local_dir' | 'repo_remote' | 'github_repo' | 'git'>): boolean {
  return !!p.local_dir && !isRemoteRef(p) && !!p.git && !p.git.is_repo && !p.git.error
}

export function remoteWebUrl(p: Pick<HubProject, 'github_repo' | 'repo_remote'>): string {
  if (p.github_repo) return `https://github.com/${p.github_repo}`
  const raw = (p.repo_remote || '').trim()
  if (!raw) return ''
  if (/^https?:\/\//i.test(raw)) return raw.replace(/\.git$/i, '')
  const ssh = raw.match(/^(?:ssh:\/\/)?(?:[^@]+@)?([^:/]+)(?::(\d+))?[:/](.+?)(?:\.git)?$/i)
  if (ssh) {
    const [, host, , path] = ssh
    return `https://${host}/${path.replace(/^\/+/, '')}`
  }
  return ''
}

export function parseGitUrlMeta(raw: string): { name: string; githubRepo: string; isSSH: boolean; isHTTP: boolean } {
  const u = raw.trim().replace(/\/+$/, '')
  if (!u) return { name: '', githubRepo: '', isSSH: false, isHTTP: false }
  const isHTTP = /^https?:\/\//i.test(u)
  const isSSH = /^ssh:\/\//i.test(u) || /^git\+ssh:\/\//i.test(u) || (!u.includes('://') && /^[^/\s]+:.+/.test(u))
  const clean = u.replace(/[?#].*$/, '')
  const lastSep = Math.max(clean.lastIndexOf('/'), clean.lastIndexOf(':'))
  const name = (lastSep >= 0 ? clean.slice(lastSep + 1) : clean).replace(/\.git$/i, '').trim()

  let githubRepo = ''
  const ghMatch = clean.match(/(?:https?:\/\/|ssh:\/\/[^@]+@|[^@\s]+@)(?:www\.|ssh\.)?github\.com[:/]([^/\s]+\/[^/\s]+?)(?:\.git)?$/i)
  if (ghMatch) githubRepo = ghMatch[1]
  return { name, githubRepo, isSSH, isHTTP }
}

/** remind_minutes of an item without a reminder (the value schedule's reminders use). */
export const NO_REMINDER = -1
