/** 项目模块的 HTTP 协议及本地展示类型。写操作与只读预览分开，避免旧端忽略用户确认的目标。 */
import type { CheckoutTarget, CheckoutPreview, CheckoutReceipt } from './checkoutReceipt'
import { COMMIT_PAGE } from './graph'
import { workMatches } from './taskDraftVault'
import { checkReleaseCenter, checkReleasePreview } from './releaseIntent'
import { loadProjectPages, projectSummary, type ProjectPage } from './projectPages'
import type { TaskType } from './taskTypes'
import type { BoardColumn, ColumnCommand, ColumnReceipt, Semantic } from './boardColumns'
import type { TaskPosition } from './taskPosition'
import type { batchTarget, BatchAction, BatchOutcome } from './batchTargets'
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
  /** 当前项目、工作区和分支的本机摘要，旧宿主可能未提供。 */
  risk_binding?: string
  error?: string
  checked_at: string
}

export interface ProjectLink {
  label: string
  url: string
}

export type HubProject = Project & {
  ai_policy?: 'review' | 'disabled'
  kind: 'deploy' | 'code'
  repo_remote: string
  github_repo: string
  default_branch: string
  git_account_id?: string
  tags: string[]
  note_id: string
  /** 空值为历史未设置，暂停用 paused: 加原阶段表示。归档标记独立保存。 */
  stage?: string
  archived: boolean
  pinned?: boolean
  links?: ProjectLink[]
  git?: GitSnapshot
}

/** 目录展示与批量预览的公开字段。完整配置仅由详情接口和项目写入回执提供。 */
export type ProjectSummary = Pick<HubProject,
  'id' | 'name' | 'slug' | 'description' | 'service_type' | 'local_dir' | 'updated_at' | 'kind' |
  'repo_remote' | 'github_repo' | 'tags' | 'stage' | 'archived' | 'pinned'> & { git?: GitSnapshot }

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
  project_id: string
  scope: string
  status: 'unlinked' | 'missing' | 'linked' | 'denied' | 'unavailable'
  note_id: string
  root: ProjectNoteNode | null
  children: ProjectNoteNode[]
}

/** 批量预览与执行共用的项目回执，数量仅包含本模块保留的子项。 */
export interface BatchItemResult {
  /** 写入回执核对本轮批准，不能使用另一项目或前一次快进的响应。 */
  pull_proof?: string
  /** 仅快进预览可见，执行时只回传确认摘要。 */
  pull?: { root: string; to: string; group: string; proof: string }
  outcome?: BatchOutcome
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

/** 接收 signal（目录取消信号）和 preview（首批只读入口），返回完整摘要数组。分页错误交给页面重试。 */
function pagedProjects(signal: AbortSignal, preview?: (items: ProjectSummary[]) => void) {
  /** 接收 after、revision（上页末键和目录代数），返回单页或 HTTP 错误。旧宿主可能忽略投影参数，立即丢弃额外配置。 */
  async function read(after: string, revision: string) {
    const query = new URLSearchParams({ view: 'summary' })
    if (after) {
      query.set('after', after)
      query.set('revision', revision)
    }
    const page = await api<ProjectPage>('/api/projects-hub/list-page?' + query, { signal, cache: 'no-store', timeoutMs: 8000 })
    return { ...page, items: page.items.map(projectSummary) }
  }
  return loadProjectPages(read, signal, preview)
}

export const projectsApi = {
  pagedProjects,
  /** 接收 id（项目标识）和 signal（可选取消信号），返回独立完整详情，超时、缺失、无权或身份不符时拒绝。 */
  detail: async (id: string, signal?: AbortSignal) => {
    const item = await api<HubProject>(`${base(id)}/detail`, { signal, cache: 'no-store', timeoutMs: 8000 })
    if (!id || item.id !== id) throw new Error('项目标识不一致，请重新打开')
    return item
  },
  /** 接收 name（项目名称）及 operation（表单 UUID），返回新建项目或原回执。冲突、无权和超时将拒绝请求。 */
  createEmpty: (name: string, operation: string) => api<HubProject>('/api/projects-hub/empty', {
    method: 'POST', body: JSON.stringify({ name, operation_id: operation }), timeoutMs: 10000,
  }),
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
  /** 将 action（BatchAction）、targets（目标快照数组）和 preview（boolean）提交给宿主。signal（AbortSignal，可选）只取消预览。返回回执 Promise，网络或版本错误向上抛出。 */
  batch: (action: BatchAction, targets: (ReturnType<typeof batchTarget> & { expected_tasks?: number; expected_milestones?: number; pull_proof?: string })[], preview: boolean, signal?: AbortSignal) =>
    api<{ results: BatchItemResult[] }>(action === 'pull_behind' ? '/api/projects-hub/batch/pull' : '/api/projects-hub/batch/v2', { method: 'POST', signal: preview ? signal : undefined, body: JSON.stringify({ action, targets, preview }), timeoutMs: action === 'pull_behind' ? (preview ? 60000 : 240000) : undefined }),
  /** 接收 id（项目标识）和 signal（可选取消信号），返回本次授权的目录。权限变化、取消及读取错误由界面处理。 */
  noteTree: (id: string, signal?: AbortSignal) => api<ProjectNoteTree>(`${base(id)}/note-tree`, { cache: 'no-store', signal }),
  refresh: (id: string) => api<HubProject>(`${base(id)}/refresh`, { method: 'POST' }),
  /** 接收 id（项目标识）与 signal（单仓取消信号），返回同一次检查的项目和文件，旧端只返回项目，失败抛出请求错误。 */
  refreshStatus: (id: string, signal: AbortSignal) =>
    api<{ project: HubProject; status: GitStatus } | HubProject>(`${base(id)}/refresh?include_status=1`, { method: 'POST', signal }),
  /** 接收 id（string）、signal（可选取消信号）及 share（boolean，首次打开可共享扫描）。
   * 返回工作区状态 Promise，路径失效或取消时拒绝。旧调用和写后重读默认要求新的扫描。
   */
  status: (id: string, signal?: AbortSignal, share = false) =>
    api<GitStatus>(`${base(id)}/git/status${share ? '?share=1' : ''}`, { signal }),
  /** 接收 id（项目）、opts（偏移、上一页令牌和筛选条件）与 signal（取消信号）。
   * 返回按页摘要。旧端只返回数组时继续沿用原分页方式，版本漂移或取消向页面报告。
   */
  commitPage: async (id: string, opts: { skip: number; cursor?: string; all: boolean; q: string; author: string; path: string }, signal: AbortSignal) => {
    const params = new URLSearchParams({ page: '1', skip: String(opts.skip), limit: String(COMMIT_PAGE) })
    if (opts.all) params.set('all', '1')
    if (opts.q) params.set('q', opts.q)
    if (opts.author) params.set('author', opts.author)
    if (opts.path) params.set('path', opts.path)
    if (opts.cursor && opts.cursor !== 'legacy') params.set('cursor', opts.cursor)
    const result = await api<Commit[] | { items: Commit[]; next?: string }>(`${base(id)}/git/log?${params}`, {
      signal, cache: 'no-store', timeoutMs: 22000,
    })
    if (Array.isArray(result)) {
      if (opts.cursor && opts.cursor !== 'legacy') throw Object.assign(new Error('历史接口已变化，请从头刷新'), { status: 409 })
      return { items: result, next: result.length === COMMIT_PAGE ? 'legacy' : undefined }
    }
    return result
  },
  /** 接收 id（项目标识）、opts（分页及过滤）和可选 signal，返回提交页，取消、超时和查询错误由当前视图处理。 */
  log: (id: string, opts: { skip?: number; limit?: number; all?: boolean; ref?: string; q?: string; author?: string; path?: string } = {}, signal?: AbortSignal) => {
    const q = new URLSearchParams()
    if (opts.skip) q.set('skip', String(opts.skip))
    if (opts.limit) q.set('limit', String(opts.limit))
    if (opts.all) q.set('all', '1')
    if (opts.ref) q.set('ref', opts.ref)
    if (opts.q) q.set('q', opts.q)
    if (opts.author) q.set('author', opts.author)
    if (opts.path) q.set('path', opts.path)
    return api<Commit[]>(`${base(id)}/git/log?${q}`, { signal, timeoutMs: 20000 })
  },
  /** 接收 id（项目）、sha（提交）和可选取消信号，返回单个提交详情，无法读取或超时则拒绝。 */
  commit: (id: string, sha: string, signal?: AbortSignal) =>
    api<CommitDetail>(`${base(id)}/git/commits/${encodeURIComponent(sha)}`, { signal, timeoutMs: 20000 }),
  workDiff: (id: string, path: string, staged: boolean) =>
    api<FileDiff>(`${base(id)}/git/diff?${new URLSearchParams({ path, staged: staged ? '1' : '0' })}`),
  /** 接收 id（项目标识）与 signal（可选取消信号），返回本机引用，卸载或查询失败时拒绝。 */
  refs: (id: string, signal?: AbortSignal) => api<GitRef[]>(`${base(id)}/git/refs`, { signal }),
  /** 按项目 id 和远端操作 op 异步返回回执。localCI 为本次推送的运行号，检查失败不降级到普通推送。 */
  remote: (id: string, op: RemoteOp, localCI?: string) =>
    api<{ ok: boolean; output: string; error?: string; project: HubProject }>(`${base(id)}/git/${op}`, { method: 'POST', body: localCI === undefined ? undefined : JSON.stringify({ local_ci: localCI }) }),
  readme: (id: string, refresh = false) =>
    api<ProjectReadme>(`${base(id)}/readme${refresh ? '?refresh=1' : ''}`),
  readmeAssetUrl: (id: string, relPath: string) =>
    `${base(id)}/readme/asset?${new URLSearchParams({ path: relPath })}`,
}

/** 仅在当前机器查看，序号可能重排，恢复时须同时提交完整对象号。 */
export interface StashEntry {
  oid: string
  base: string
  ref: string
  message: string
  at: string
}

/** 储藏操作请求中，恢复目标、是否恢复索引和动作均受同一次预览约束。 */
export type StashSelection = {
  action: 'apply' | 'pop' | 'branch' | 'drop'
  ref: string; oid: string; restore_index: boolean; branch: string
}
export type StashPreview = { entry: StashEntry; branch: string; head: string; summary: string; token: string }

/** 普通分支操作只携带本地候选，服务端预览固定实际目标及储藏范围，不提交工作树文件正文。 */
export type BranchChoice = { action: 'switch' | 'create' | 'delete'; name: string; base?: string; auto_stash?: boolean }
export type BranchPlan = {
  project_id: string; choice: BranchChoice; from_branch: string; from_head: string; target: string; changes: number; token: string
}

/** 本机恢复原件包含工作树私有路径，禁止随项目元数据、任务草稿或备份发送。 */
export type GitRecovery = { path: string; original: string; at: string; source?: 'index' | 'worktree' }
export const gitOpsApi = {
  stage: (id: string, body: { paths?: string[]; all?: boolean }) =>
    api<{ status: GitStatus; project: HubProject }>(`${base(id)}/git/stage`, { method: 'POST', body: JSON.stringify(body) }),
  unstage: (id: string, body: { paths?: string[]; all?: boolean }) =>
    api<{ status: GitStatus; project: HubProject }>(`${base(id)}/git/unstage`, { method: 'POST', body: JSON.stringify(body) }),
  /** 以项目、相对路径和预期分类读取丢弃范围，返回本次确认依据。状态漂移时拒绝。 */
  discardPreview: (id: string, path: string, untracked: boolean) =>
    api<{ token: string; size: number; missing: boolean; untracked: boolean }>(`${base(id)}/git/discard/preview`,
      { method: 'POST', body: JSON.stringify({ path, untracked }) }),
  /** 以项目、路径、分类和预览摘要执行丢弃，返回刷新结果与本机恢复位置，目录或文件变化时拒绝。 */
  discard: (id: string, path: string, untracked: boolean, token: string) =>
    api<{ status?: GitStatus | null; project: HubProject; recovery?: GitRecovery | null }>(`${base(id)}/git/discard`,
      { method: 'POST', body: JSON.stringify({ path, untracked, token }) }),
  /** 以项目键读取本工作树的恢复指引，返回原件路径列表。权限或目录异常由调用方显示。 */
  recoveries: (id: string) => api<{ files: GitRecovery[] }>(`${base(id)}/git/recoveries`, { cache: 'no-store' }),
  /** 接收项目键，返回最新本机储藏列表，Git 读取失败时拒绝。 */
  stashes: (id: string) => api<{ stashes: StashEntry[] }>(`${base(id)}/git/stashes`, { cache: 'no-store' }).then((r) => r.stashes),
  /** 接收项目键与操作选择，返回本次来源、目标、统计和版本，目标或对象不可用时拒绝。 */
  stashPreview: (id: string, body: StashSelection) =>
    api<StashPreview>(`${base(id)}/git/stash/preview`, { method: 'POST', body: JSON.stringify(body) }),
  /** 接收项目键和保存参数或已批准选择，返回执行后的仓库状态。失败时需重新核对实际结果。 */
  stash: (id: string, body: { action: 'push'; message: string; include_untracked: boolean } | (StashSelection & { token: string })) =>
    api<{ ok: boolean; output: string; status?: GitStatus | null; stashes: StashEntry[] | null; project: HubProject }>(`${base(id)}/git/stash`, {
      method: 'POST',
      body: JSON.stringify(body),
    }),
  /** 接收 id（string，项目）和 choice（BranchChoice），返回只读预览。旧服务端不识别嵌套选择，不能触发写入。 */
  branchPreview: (id: string, choice: BranchChoice) =>
    api<BranchPlan>(`${base(id)}/git/branch`, { method: 'POST', body: JSON.stringify({ choice }), timeoutMs: 25000 }),
  /** 接收 id（string）、choice（BranchChoice）及 token（string，批准版本），返回仓库与储藏回执，漂移时抛错。 */
  branch: (id: string, choice: BranchChoice, token: string) =>
    api<{ ok: boolean; token: string; stashed: boolean; saved?: StashEntry | null; status: GitStatus; refs: GitRef[]; project: HubProject }>(
      `${base(id)}/git/branch`, { method: 'POST', body: JSON.stringify({ choice, token }), timeoutMs: 35000 }),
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
  /** 接收项目、需求、里程碑和一次性授权（均为字符串）以及可选停止信号，返回候选任务，取消、授权失效或网络失败时拒绝。 */
  decomposePlan: (id: string, prompt: string, milestone_id: string, confirmation: string, signal?: AbortSignal) =>
    api<{ tasks: DecomposedTask[] }>(`${base(id)}/ai/decompose-plan`, {
      method: 'POST',
      signal,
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
  weight?: number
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

/** 检查项按稳定标识保存，版本由服务端维护。移除历史不作为普通表单内容发送。 */
export type TaskCheck = { text?: string; position?: number; done?: boolean; revision?: number; deleted?: boolean }
/** 编辑时提交当前可见选择，不允许客户端自行写入关系版本或越过历史。 */
export type DependencyEdit = { task_ids: string[]; blocked: boolean; waiting: boolean; override_reason?: string }
/** 只读候选只包含展示字段。不可判定的直接目标仍可解除，提交时只携带 ID。 */
export type Prerequisite = Pick<Task, 'id' | 'number' | 'title' | 'status' | 'end_reason'> & {
  project_name: string; unavailable?: boolean
}
export type PrerequisitePage = { items: Prerequisite[]; next?: string }
/** 父级候选按编号翻页。直接子项携带服务端原始版本，完整清单用于一次性授权。 */
export type FamilyTask = Pick<Task, 'id' | 'number' | 'title'>
export type ParentPage = { items: FamilyTask[]; next?: number }
export type TaskFamily = {
  parent?: FamilyTask
  can_attach: boolean
  children: (FamilyTask & Pick<Task, 'status' | 'end_reason' | 'updated_at'>)[]
}
export type DependencyGate = { unknown?: boolean; pending?: string[]; blocked?: boolean; waiting?: boolean }
export type TaskWork = Pick<DependencyGate, 'blocked' | 'waiting'> & {
  /** 平台来源由服务端核实，普通表单只能编辑本地标签集合。 */
  issue?: { key: string; number: number; url: string }
  issue_labels?: string[]
  plan_span?: { start: string; end: string }
  previous_numbers?: number[]
  deliveries?: Record<string, { intent: 'fixes' | 'closes'; branch: string }>
  development?: Record<string, { version: number; value?: string }>
  source_todo?: string
  timing?: { minutes?: number; earliest?: string }
  iteration_id?: string
  dependencies?: Record<string, number>
  dependency_overrides?: Record<string, DependencyGate & { at: string; from?: Semantic; to: Semantic; reason: string }>
  parent_task_id?: string; estimate?: number; acceptance?: string; checklist?: Record<string, TaskCheck> }
export type Unfinished = { kind: 'task' | 'check'; id: string; text: string; version?: string }

export interface Task {
  end_reason?: 'cancelled'
  iteration_label?: string
  gate?: DependencyGate
  schedulable?: boolean
  column_id?: string
  return_column_id?: string
  return_semantic?: Semantic
  /** 仅在完整项目看板中解析父任务标题，供过滤后的卡片展示，表单不回传此字段。 */
  parent_label?: string
  parent_unavailable?: boolean
  work?: TaskWork
  task_type?: TaskType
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

/** 需求只向服务端提交勾选集合，关联版本由项目仓储维护。 */
/** 日期按项目日历传输，结束决议只保存任务与后继标识。 */
export type IterationInput = { title: string; cadence: 'week' | 'fortnight' | 'month' | 'custom'; start: string; end: string }
export type IterationResult = { next_id?: string; decisions: Record<string, 'next' | 'backlog' | 'keep'> }
export type Iteration = IterationInput & { id: string; project_id: string; updated_at: string; ending?: IterationResult }
export type ClosePreview = {
  open: Pick<Task, 'id' | 'title' | 'number' | 'updated_at'>[]
  targets: Iteration[]
  generated?: Iteration
  token: string
  closed: boolean
}
export type RequirementText = { title: string; background: string; proposal: string; criteria: string; conclusion: string }
export type RequirementInput = RequirementText & { task_ids: string[] }
export type Requirement = RequirementText & { id: string; project_id: string; updated_at: string; task_links: Record<string, number> }

export type TaskInput = Pick<Task, 'end_reason' | 'work' | 'task_type' | 'title' | 'description' | 'status' | 'priority' | 'milestone_id' | 'all_day' | 'remind_minutes'> & { due_at: string | null; iteration_id?: string; development_edit?: string[]; dependency_edit?: DependencyEdit; confirm_unfinished?: Unfinished[] }
export type MilestoneInput = Pick<Milestone, 'weight' | 'title' | 'description' | 'done' | 'remind_minutes'> & { due_at: string | null }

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
  kind: 'task' | 'milestone' | 'requirement' | 'iteration'
  id: string
  title: string
  number?: number
  updated_at: string
  lifecycle: { batch: string; revision: number; recycled_at: string; expires_at: string }
}

/** 仅供概览定位的标题与当前设备计数。引用消失时保留项目，服务不可用时不能显示零运行。 */
export interface ResumeSummary {
  project_id: string
  ref?: string
  title?: string
  number?: number
  done: boolean
  services: { total: number; running: number; unknown: number; building: number } | null
}

/** 接收 saved（宿主返回的任务）和 input（用户提交的值），返回可确认的任务。
 * 旧服务可能忽略新字段。分类未保存时提示先核对，保留表单与原操作号，避免创建入口误报成功后再重复创建。 */
function acceptedTask(saved: Task, input: TaskInput): Task {
  if (input.iteration_id !== undefined && input.iteration_id !== (saved.work?.iteration_id ?? '')) throw new Error('宿主未确认迭代归属，请核对已保存的任务')
  if (!workMatches(input.work, saved.work, input.dependency_edit, input.development_edit)) throw new Error('宿主未确认任务明细，请核对已保存版本')
  if (input.task_type && (saved.task_type ?? 'general') !== input.task_type) {
    throw new Error('宿主未确认任务类型，请先核对已保存的任务和宿主版本')
  }
  return saved
}

export const planApi = {
  /** 接收项目 ID 和列命令，返回预览或确认结果，版本不一致时由调用者保留表单并提示。 */
  columns: (project: string, input: ColumnCommand) =>
    api<ColumnReceipt>(base(project) + '/plan/columns', { method: 'POST', body: JSON.stringify(input) }),
  /** 接收项目 ID 与取消信号，返回可见迭代。网络错误交由表单保留原归属。 */
  iterations: (project: string, signal: AbortSignal) => api<Iteration[]>(base(project) + '/iterations', { signal }),
  /** 接收项目、输入、稳定操作号与可选原记录，返回规范日期，拒绝过期版本。 */
  saveIteration: (project: string, input: IterationInput, operation: string, original?: Iteration) =>
    api<Iteration>(base(project) + '/iterations', { method: 'POST', body: JSON.stringify({
      ...input, id: original?.id, expected_updated_at: original?.updated_at, operation_id: operation,
    }) }),
  /** 接收 item（原迭代）、confirm（可选确认摘要）、result（逐项决定）与 signal（取消信号），返回预览或关闭结果。
   * 预览只读，确认还要写入归属、活动和同步登记，留出更长等待时间。超时只表明回执不明，不能自动重发。 */
  closeIteration: (item: Iteration, confirm?: string, result?: IterationResult, signal?: AbortSignal) =>
    api<ClosePreview>(base(item.project_id) + '/iterations/' + encodeURIComponent(item.id) + '/close', {
      method: 'POST', signal, timeoutMs: confirm ? 120000 : 20000, body: JSON.stringify({ expected_updated_at: item.updated_at, confirm, result }),
    }),
  /** 接收原迭代，返回回收回执，项目或版本不符时拒绝。 */
  recycleIteration: (item: Iteration) => recyclePlanItem('iterations', item),
  /** 接收项目、表单、操作号和可选原需求，返回已保存的需求。版本冲突保留在编辑器中处理。 */
  saveRequirement: (project: string, input: RequirementInput, operation: string, original?: Requirement) =>
    api<Requirement>(base(project) + '/requirements', { method: 'POST', body: JSON.stringify({
      ...input, operation_id: operation, id: original?.id, expected_updated_at: original?.updated_at,
    }) }),
  /** 接收原需求，返回回收回执。拒绝以最新版本代替用户看到的版本。 */
  recycleRequirement: (original: Requirement) => recyclePlanItem('requirements', original),
  /** 接收 project（稳定标识）、ref（可选计划项）及 signal（取消信号），返回已核对位置。过期或无权拒绝请求。 */
  resume: (project: string, ref: string | undefined, signal: AbortSignal) =>
    api<ResumeSummary>('/api/projects-hub/development/resume', {
      method: 'POST', body: JSON.stringify({ project_id: project, ref }), cache: 'no-store', signal, timeoutMs: 5000,
    }),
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
  /** 接收项目 ID 和可选取消信号，返回项目计划，网络、撤权和取消错误交由当前视图处理。 */
  get: (id: string, signal?: AbortSignal) => api<{ milestones: Milestone[]; tasks: Task[]; iterations?: Iteration[]; requirements?: Requirement[]; columns?: BoardColumn[] }>(`${base(id)}/plan`, { signal }),
  /** 接收 project（来源项目标识）、body（已序列化的查询或已选页）及 signal（取消信号），返回摘要页。取消或范围失效时拒绝。 */
  prerequisites: (project: string, body: string, signal: AbortSignal) =>
    api<PrerequisitePage>(base(project) + '/plan/prerequisites', { method: 'POST', cache: 'no-store', body, signal }),
  /** 接收 project、task、parent（所属项目、原任务和当前父级标识）及 signal（取消信号），返回直接关系。撤权或取消时拒绝。 */
  family: (project: string, task: string, parent: string, signal: AbortSignal) =>
    api<TaskFamily>(base(project) + '/plan/family?' + new URLSearchParams({ task, parent }), { cache: 'no-store', signal }),
  /** 接收 project、self（所属项目和原任务标识）、query（检索词）、after（上页末号）及 signal（取消信号）。
   * 返回同项目的一级候选页。检索词只经请求体发送，范围失效或取消时拒绝。 */
  parents: (project: string, self: string, query: string, after: number, signal: AbortSignal) =>
    api<ParentPage>(base(project) + '/plan/parents', {
      method: 'POST', cache: 'no-store', body: JSON.stringify({ self, query, after }), signal,
    }),
  /** 接收任务筛选和可选取消信号，返回跨项目任务，旧筛选取消时拒绝该读取。 */
  allTasks: (opts: { include_archived?: boolean; schedulable_only?: boolean; task_type?: TaskType; status?: 'open' | 'done' | 'all'; project_id?: string; priority?: number; overdue?: boolean; q?: string } = {}, signal?: AbortSignal) => {
    const p = new URLSearchParams()
    if (opts.include_archived) p.set('include_archived', '1')
    if (opts.schedulable_only) p.set('schedulable_only', '1')
    if (opts.task_type) p.set('task_type', opts.task_type)
    if (opts.status) p.set('status', opts.status)
    if (opts.project_id) p.set('project_id', opts.project_id)
    if (opts.priority !== undefined && opts.priority >= 0) p.set('priority', String(opts.priority))
    if (opts.overdue) p.set('overdue', '1')
    if (opts.q) p.set('q', opts.q)
    return api<{ tasks: AggregatedTask[] }>(`/api/projects-hub/tasks?${p}`, { signal }).then((r) => r.tasks)
  },
  /** 接收里程碑范围和可选取消信号，返回跨项目里程碑，与同批任务一起刷新或取消。 */
  allMilestones: (opts: { include_done?: boolean; project_id?: string } = {}, signal?: AbortSignal) => {
    const p = new URLSearchParams()
    if (opts.include_done) p.set('include_done', '1')
    if (opts.project_id) p.set('project_id', opts.project_id)
    return api<{ milestones: AggregatedMilestone[] }>(`/api/projects-hub/milestones?${p}`, { signal }).then((r) => r.milestones)
  },
  /** 根据 id（项目 ID）、t（TaskInput）和可选 operation（UUID）、requirement（来源需求标识）创建任务。返回任务 Promise，操作冲突向上传递。 */
  createTask: (id: string, t: TaskInput, operation?: string, requirement?: string) =>
    api<Task>(base(id) + (requirement ? '/requirements/' + encodeURIComponent(requirement) : '') + '/tasks', { method: 'POST', body: JSON.stringify({ ...t, operation_id: operation }) }).then(saved => acceptedTask(saved, t)),
  /** 按 tid（任务 ID）、t（TaskInput）及可选 original（Task）更新。返回任务 Promise，过期编辑返回冲突。 */
  updateTask: (tid: string, t: TaskInput, original?: Task) =>
    api<Task>(`/api/projects-hub/tasks/${tid}`, { method: 'PUT', body: JSON.stringify({ ...t, project_id: original?.project_id, expected_updated_at: original?.updated_at }) }).then(saved => acceptedTask(saved, t)),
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
function recyclePlanItem(kind: 'tasks' | 'milestones' | 'requirements' | 'iterations', item: Task | Milestone | Requirement | Iteration) {
  const params = new URLSearchParams({ project_id: item.project_id, expected_updated_at: item.updated_at })
  return api<{ ok: true; sync_pending?: boolean; warning?: string }>(
    `/api/projects-hub/${kind}/${encodeURIComponent(item.id)}/recycle?${params}`, { method: 'POST' },
  )
}

/** 接收 t（当前版本的任务），返回可提交的字段副本。旧版本未提供分类时保留缺省，无异常。 */
export function taskInput(t: Task): TaskInput {
  return {
    task_type: t.task_type,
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

/** 项目 CI 来源摘要不含凭据。旧版宿主没有摘要时仍可阅读配置。 */
export interface LocalCI {
  source?: string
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

/** 运行版本绑定账号、仓库、完整提交、尝试和更新时间。旧端无版本时只允许浏览。 */
export interface WorkflowRun {
  /** 任务反查使用服务端十进制对象编号。旧服务端缺少该字段时只按可核对的手工页面查找。 */
  task_object_id?: string
  revision?: string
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

/** 平台保管的构建产物摘要，不包含签名下载地址。 */
export type CIArtifact = { name: string; size_in_bytes: number; expired: boolean; expires_at?: string; digest?: string; job?: string }
export type CIAction = 'rerun' | 'rerun-failed' | 'cancel'
export type CISelection = { sha: string; target: string }
export type CIRunPage = {
  runs: WorkflowRun[]; total: number; task_keys?: Record<string, string>; provider?: string
  ci_unavailable?: boolean; ci_reason?: string; source?: string; checked_at?: string
}
/** 一次性批准必须对应用户刚选中的来源、运行版本和操作。没有回显这些字段的旧宿主只能浏览运行。 */
export type CIApproval = {
  approval: string; repository: string; account: string; sha: string; branch: string; attempt: number; run_id: number
  source: string; revision: string; action: CIAction
}

export interface Job {
  artifacts?: CIArtifact[]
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
  state: 'unknown' | 'running' | 'success' | 'failure' | 'cancelled'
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

/** 手动触发只传来源、文件名、引用与本次输入，平台地址和凭据由宿主解析。 */
export type CIDispatch = { source: string; workflow: string; ref: string; inputs: Record<string, string> }
/** 平台目标及一次性确认标识仅用于当前对话框，不包含用户输入值。 */
export type CIDispatchPreview = { approval: string; source: string; provider: string; repository: string; account: string; workflow: string; ref: string }

export const ciApi = {
  status: () => api<GitHubStatus>('/api/projects-hub/github/status'),
  saveSettings: (s: { token?: string; clear_token?: boolean; prefer_token: boolean }) =>
    api<GitHubStatus>('/api/projects-hub/github/settings', { method: 'PUT', body: JSON.stringify(s) }),
  local: (id: string) => api<LocalCI>(`${base(id)}/ci/local`),
  workflowFile: (id: string, file: string) => api<{ file: string; path: string; content: string }>(`${base(id)}/ci/local/${encodeURIComponent(file)}`),
  saveWorkflowFile: (id: string, file: string, content: string) =>
    api<{ ok: boolean; workflow: LocalWorkflow }>(`${base(id)}/ci/local/${encodeURIComponent(file)}`, { method: 'PUT', body: JSON.stringify({ content }) }),
  workflows: (id: string) => api<{ workflows: Workflow[]; unpushed: LocalWorkflow[] }>(`${base(id)}/ci/workflows`),
  /** 按 id（项目）、opts（分支、工作流、页码和任务身份请求）和可选中止信号读取运行记录，返回结果页或平台、权限和取消错误。 */
  runs: (id: string, opts: { branch?: string; workflow?: number; page?: number; task_refs?: boolean; selection?: CISelection } = {}, signal?: AbortSignal) => {
    const q = new URLSearchParams()
    if (opts.task_refs) q.set('task_refs', '1')
    if (opts.selection) {
      q.set('sha', opts.selection.sha)
      q.set('target', opts.selection.target)
    }
    if (opts.branch) q.set('branch', opts.branch)
    if (opts.workflow) q.set('workflow', String(opts.workflow))
    if (opts.page && opts.page > 1) q.set('page', String(opts.page))
    return api<CIRunPage>(`${base(id)}/ci/runs?${q}`, { signal })
  },
  /** 接收 id（项目）和可选取消信号，返回按提交索引的运行状态，平台超时不阻塞本机历史。 */
  commits: (id: string, signal?: AbortSignal) => api<Record<string, CommitCI>>(`${base(id)}/ci/commits`, { signal, timeoutMs: 8000 }),
  /** 接收项目标识、运行编号、来源及可选中止信号，返回作业列表 Promise。绑定失效或平台不可用时拒绝。 */
  jobs: (id: string, runId: number, source: string, signal?: AbortSignal) =>
    api<Job[]>(`${base(id)}/ci/runs/${runId}/jobs?source=${encodeURIComponent(source)}`, { signal }),
  /** 接收项目标识、运行编号、来源和中止信号，返回 GitHub 产物摘要 Promise。无权限或不支持时拒绝。 */
  artifacts: (id: string, runId: number, source: string, signal: AbortSignal) =>
    api<{ total_count: number; artifacts: CIArtifact[] }>(`${base(id)}/ci/runs/${runId}/artifacts?source=${encodeURIComponent(source)}`, { signal }),
  /** 接收项目标识、作业编号、列表来源和中止信号，返回脱敏日志 Promise。失败不回显上游正文。 */
  log: (id: string, jobId: number, source: string, signal: AbortSignal) =>
    api<{ log: string; truncated: boolean; revision?: string }>(`${base(id)}/ci/jobs/${jobId}/log?source=${encodeURIComponent(source)}`, { signal, cache: 'no-store', timeoutMs: 30000 }),
  /** 接收项目、选定快照、来源和操作，返回短期确认 Promise。运行已更新时拒绝。 */
  preview: (id: string, run: WorkflowRun, source: string, action: CIAction) =>
    api<CIApproval>(`${base(id)}/ci/runs/${run.id}/actions/preview`, { method: 'POST', body: JSON.stringify({ action, source, revision: run.revision }) }),
  /** 接收与预览相同的项目、快照、来源、操作及一次性批准，返回受理结果 Promise。结果不明时不重发。 */
  action: (id: string, run: WorkflowRun, source: string, action: CIAction, approval: string) =>
    api<{ accepted: boolean }>(`${base(id)}/ci/runs/${run.id}/actions/confirm`, { method: 'POST', body: JSON.stringify({ action, source, revision: run.revision, approval }) }),
  /** 接收项目标识和本次触发参数，异步返回只读预览，来源变化时拒绝签发确认。 */
  previewDispatch: (id: string, input: CIDispatch) =>
    api<CIDispatchPreview>(`${base(id)}/ci/dispatch/preview`, { method: 'POST', body: JSON.stringify(input), timeoutMs: 30000 }),
  /** 接收项目标识、原始参数及一次性批准，异步返回受理状态，网络错误时不重发。 */
  dispatch: (id: string, input: CIDispatch, approval: string) =>
    api<{ accepted: boolean }>(`${base(id)}/ci/dispatch/confirm`, { method: 'POST', body: JSON.stringify({ ...input, approval }), timeoutMs: 30000 }),
  templates: (id: string) => api<{ templates: WorkflowTemplate[]; local: LocalWorkflow[] }>(`${base(id)}/ci/templates`),
  writeTemplate: (id: string, tid: string, content: string, file: string, overwrite: boolean) =>
    api<{ ok: boolean; file: string }>(`${base(id)}/ci/templates/${tid}`, { method: 'POST', body: JSON.stringify({ content, file, overwrite }) }),
}

/** Display state of a run: running | success | failure | cancelled | skipped. */
/** 接收平台阶段与结论，返回界面状态。缺失或不认识的结论保持未知，无异常。 */
export function runState(r: { status: string; conclusion: string | null }): 'running' | 'success' | 'failure' | 'cancelled' | 'skipped' | 'unknown' {
  if (r.status !== 'completed') return ['queued', 'pending', 'in_progress', 'waiting', 'requested'].includes(r.status) ? 'running' : 'unknown'
  switch (r.conclusion) {
    case 'success': return 'success'
    case 'cancelled': return 'cancelled'
    case 'skipped':
    case 'neutral': return 'skipped'
    case 'failure':
    case 'timed_out':
    case 'startup_failure': return 'failure'
    default: return 'unknown'
  }
}

/** 接收可选的起止时间，返回耗时，结束为空时计算至今。缺少真实开始时间或时间倒置时返回空串。 */
export function fmtDuration(fromIso?: string | null, toIso?: string | null): string {
  if (!fromIso || fromIso.startsWith('0001-')) return ''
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

/** 本机运行记录。只有从工作树面板确认的命令带有实际根目录和可选端口。 */
export interface ScriptRun {
  local_ci?: 'manual' | 'commit' | 'amend' | 'push'
  workflow?: boolean
  workflow_owner?: string
  timed_out?: boolean
  matches?: number
  match_truncated?: boolean
  worktree?: string
  port?: number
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

/** 便携运行配置只引用变量名。实际路径、变量内容和执行票据均不进入定义。 */
export interface RunProfile {
  name: string
  kind: 'task' | 'service'
  program: string
  args?: string[]
  dir: string
  env?: string[]
  refs?: Record<string, string>
  port?: number
  files?: string[]
  timeout?: number
  success?: number[]
  pattern?: string
}

/** 同一业务身份的所有历史。当前分支多于一个时，先合并或移除，再申请运行。 */
export interface ProfileGroup {
  id: string
  heads: string[]
  versions: { id: string; definition: RunProfile | null }[]
}

/** 审核界面只使用执行设备回读的实际定义，用户提交的草稿没有执行权限。 */
export interface ProfilePreview {
  token: string
  version: string
  root: string
  dir: string
  executable: string
  sources: Record<string, string>
  variables?: ProfileVariable[]
  branch?: string
  head?: string
  port?: number
  differences?: string[]
  definition: RunProfile
}

/** 遮蔽的单个变量。空字符串是已设置的值，未设置时须补齐才能发起执行。 */
export interface ProfileVariable {
  fixed?: boolean
  key: string
  source: string
  present: boolean
  empty: boolean
  device: boolean
  tree: boolean
  overridden?: string[]
}

/** 本机目录只能选择服务端列出的工作树。比较基线使过期编辑窗口不能覆盖另一窗口的输入。 */
export interface ProfileTree { path: string; branch: string; head: string }
export interface ProfileInputsView {
  location: { tree: ProfileTree; choices: ProfileTree[]; port: number }
  variables: ProfileVariable[]
  base: string
  unused: Partial<Record<'device' | 'tree', string[]>>
}

/** 本次执行的临时值只保存在弹窗内存中，预览和确认原样传递，不加入持久缓存。 */
export interface ProfileRuntime { root: string; base: string; temporary: Record<string, string> }

/** 修改项用 null 删除本机覆盖并恢复继承。未传递的键保持原状。 */
export type ProfileInputPatch = Partial<Record<'device' | 'tree', Record<string, string | null>>>

export const scriptsApi = {
  /** 按项目、配置、版本与目标根目录读取本机来源，传入基线及补丁才保存。返回最新遮蔽状态，冲突或取消时拒绝。
   * signal 是可选的读取取消信号。同步事件连续到达时可中止旧查询，保存操作仍需核对最终回执。 */
  profileInputs: (project: string, id: string, version: string, root: string, stamp?: string, patch?: ProfileInputPatch, signal?: AbortSignal) =>
    api<ProfileInputsView>(`${base(project)}/run-profiles/inputs`, {
      method: 'POST', signal, body: JSON.stringify({ id, version, root, base: stamp, ...patch }),
    }),
  /** 接收项目、配置身份、完整父版本和定义。空定义明确请求移除，版本变动或校验失败时拒绝。 */
  saveProfile: (project: string, id: string, parents: string[], definition: RunProfile | null) =>
    api<{ version: string }>(`${base(project)}/run-profiles`, { method: 'PUT', body: JSON.stringify({ id, parents, definition, remove: definition === null }) }),
  /** 以项目、配置、版本与可选票据发起预检或一次运行，返回预览、运行回执或服务编辑器输入。禁止自动重试。 */
  launchProfile: (project: string, id: string, version: string, token?: string, runtime?: ProfileRuntime) =>
    api<{ preview?: ProfilePreview; run?: ScriptRun; service?: { name: string; command: string; dir: string } }>(
      `${base(project)}/run-profiles/launch`, { method: 'POST', body: JSON.stringify({ id, version, token, ...runtime }) }),

  /** 按 id（项目标识）和 view（用途）异步读取快照，非编辑视图省略变量。网络或读取失败拒绝。 */
  list: (id: string, view: 'editor' | 'overview' | 'suggestions' = 'editor') =>
    api<{ profiles?: ProfileGroup[]; scripts: Script[]; custom: CustomScript[]; custom_version?: string; custom_warning?: string; runs: ScriptRun[]; run_targets?: RunTarget[] }>(`${base(id)}/scripts?view=${view}`),
  /** 按 id（项目标识）、version（打开时版本）和 list（命令草稿）保存，返回已分配标识的列表，版本过期时拒绝。 */
  saveCustom: (id: string, version: string, list: CustomScript[]) =>
    api<CustomScript[]>(`${base(id)}/scripts/custom`, { method: 'PUT', body: JSON.stringify({ custom_version: version, scripts: list }) }),
  /** 按 id（项目标识）、script（列表命令）及 version（预览版本）启动，异步返回运行记录。拒绝旧端的无版本自定义命令。 */
  run: async (id: string, script: Script, version?: string) => {
    if (script.source === 'custom' && !version) throw new Error('请升级服务端并重新读取自定义命令')
    return api<ScriptRun>(`${base(id)}/scripts/run`, { method: 'POST', body: JSON.stringify({ script_id: script.id, custom_version: version }) })
  },
  /** 按历史标识重新查找当前定义，普通任务以新批准运行。配置和工作流返回各自的审核入口，绝不直接复用旧批准。 */
  replay: (project: string, replay: string, approval?: string) =>
    api<{ run?: ScriptRun; profile?: string; version?: string; token?: string; command?: string; directory?: string; has_env?: boolean }>(
      `${base(project)}/scripts/run`, { method: 'POST', body: JSON.stringify({ replay, approval }) }),
  /** 按 project（项目标识）和 signal（取消信号）读取内存运行索引，返回任务列表。离线或取消时拒绝，不影响执行。 */
  runs: (project: string, signal: AbortSignal) => api<{ runs: ScriptRun[] }>(`${base(project)}/console`, { cache: 'no-store', signal }),
  /** 按运行、脱敏字节位置和所属项目读取完整行。切换任务只取消读取，不影响后台进程。 */
  output: (runId: string, since: number, project: string, signal: AbortSignal) =>
    api<{ run: ScriptRun; output: string; next: number; truncated: boolean }>(
      `/api/projects-hub/script-runs/${encodeURIComponent(runId)}?since=${since}&project=${encodeURIComponent(project)}`, { signal, cache: 'no-store' }),
  /** 用指定编辑器定位仍在本任务日志中的相对文件与行号，返回启动回执。路径变化或应用不支持时拒绝。 */
  locate: (project: string, run: string, editor: string, path: string, line: number) =>
    api(`${base(project)}/console/file`, { method: 'POST', body: JSON.stringify({ run, editor, path, line }) }),
  /** 接收 project（当前项目）与 runId（本机运行标识），返回本次停止请求的回执。归属不明时拒绝，不自动重发。 */
  stop: (project: string, runId: string) => api<{ ok: boolean }>(`/api/projects-hub/script-runs/${encodeURIComponent(runId)}/stop?project=${encodeURIComponent(project)}`, { method: 'POST' }),
}

export interface Opener {
  id: string
  name: string
  kind: 'editor' | 'terminal' | 'files'
}

export const openApi = {
  /** 按项目、可选绑定和相对目标预览终端，signal（窗口取消信号）只控制预览。返回是否已打开，失败不重发。 */
  terminal: async (id: string, expected_local_dir?: string, path?: string, signal?: AbortSignal) => {
    if (signal?.aborted || document.hidden) return false
    const target = { opener: 'terminal', expected_local_dir, path }
    const url = `${base(id)}/open`
    const review = await api<{ dir: string; project: string; token: string }>(url, {
      method: 'POST', signal, body: JSON.stringify({ ...target, terminal_preview: true }),
    })
    if (signal?.aborted || document.hidden || !review.token || !review.dir) return false
    if (!window.confirm('单独授权打开本机终端？\n项目 ' + review.project + '\n目录 ' + review.dir + '\n仅打开终端，不会填入或执行命令。')) return false
    if (signal?.aborted || document.hidden) return false
    await api(url, { method: 'POST', body: JSON.stringify({ ...target, terminal_token: review.token }) })
    return true
  },
  /** 接收 signal（可选取消信号），返回宿主当前可用的图形程序列表，取消、断线或鉴权失效时拒绝请求。 */
  openers: (signal?: AbortSignal) => api<{ openers: Opener[]; display: boolean }>('/api/projects-hub/openers', { cache: 'no-store', signal }),
  /** 接收 id、opener、path、expected_local_dir（项目、应用、相对路径及绑定字符串）、line（数值行号）、
   * head、digest、workspace（提交、内容或工作树摘要字符串）和 signal（可选取消信号）。返回启动回执。
   * 路径、授权或程序失效时拒绝。请求取消无法撤销已经交给系统的启动操作，不能自动重试。 */
  open: (id: string, opener: string, path?: string, expected_local_dir?: string, line?: number, head?: string, digest?: string, workspace?: string, signal?: AbortSignal) =>
    api(`${base(id)}/open`, { method: 'POST', signal, body: JSON.stringify({ opener, path, expected_local_dir, line, head, digest, workspace }) }),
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

/** 列表只带版本和目标等摘要，只有 selected 指向的条目携带完整说明。核实时间仅适用于本机回执。 */
export interface ReleaseEntry {
  id: string
  plan: ReleaseIntent & { project_id: string }
  state: import('./projectList').ReleaseState
  local: boolean
  remote: boolean
  platform?: 'pending' | 'done'
  verified_at?: string
  conflict?: boolean
}
export type ReleaseCenterData = { project_id: string; entries: ReleaseEntry[]; unreadable: number; selected?: string }
/** 每次显式提交使用独立请求号。同一计划重新确认后不能接收上一次请求的回执。 */
export type ReleaseInput = ReleaseIntent & { source_key: string; head_sha: string; request_id: string }

/** 保存和执行均回显项目、目标、标签和完整提交，计划编号来自服务端规范化后的内容。 */
export type ReleaseReceipt = { request_id: string; project_id: string; target: string; sha: string; tag: string }

/** 执行时允许返回部分已核实的步骤，错误响应仍保留本次请求的归属。 */
export type ReleaseExecution = ReleaseReceipt & { plan_id: string; ok: boolean; error?: string; steps: string[]; release_url?: string }

/** 变更范围是当前仓库的只读快照。候选任务标题仅供本机选择，不能自动写入发布说明。 */
export interface ReleaseChanges {
  from: string; to: string; count: number; notes: string; level: 'major' | 'minor' | 'patch'
  tasks: { id: string; number: number; title: string }[]
}

/** 预览必须能证明项目、目标和提交归属。旧服务端仍可以查看发布中心，需更新后才能提交。 */
export interface ReleasePlan {
  project_id: string
  base_sha?: string
  range_warning?: string
  head_sha?: string
  source_key?: string
  target?: string
  destination?: string
  push_error?: string
  history: Array<ReleaseIntent & { project_id: string }>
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
  /** 接收项目 id、固定仓库与提交范围 input 以及取消信号 signal，返回只读预览。来源或范围无效时拒绝。 */
  changes: (id: string, input: { source_key: string; target: string; from: string; to: string }, signal: AbortSignal) =>
    api<ReleaseChanges>(`${base(id)}/release/changes?${new URLSearchParams(input)}`, { signal, cache: 'no-store', timeoutMs: 25000 }),
  /** 接收 id（项目标识）、selected（计划标识）与 signal（取消信号），返回只读列表 Promise。请求中止或项目已回收时拒绝。 */
  center: async (id: string, selected: string, signal: AbortSignal) =>
    checkReleaseCenter(id, selected, await api<ReleaseCenterData>(`${base(id)}/release/center?plan=${encodeURIComponent(selected)}`, { signal, cache: 'no-store' })),
  /** 接收 id（项目）、plan（待核实计划标识）、signal（取消信号），返回本机更新结果。旧接口、超时或不匹配均拒绝，不调用执行接口。 */
  reconcile: (id: string, plan: string, signal: AbortSignal) =>
    api<{ id: string; platform: 'done' }>(`${base(id)}/release/reconcile`, {
      method: 'POST', cache: 'no-store', timeoutMs: 35000, signal, body: JSON.stringify({ id: plan }),
    }),
  /** 接收 id（项目标识）和 body（固定预览），返回保存的标识 Promise。权限、仓库或同步登记异常时拒绝，绝不改发执行请求。 */
  save: (id: string, body: ReleaseInput) =>
    api<ReleaseReceipt & { id: string }>(`${base(id)}/release/plans`, { method: 'POST', body: JSON.stringify(body) }),
  /** 按 id（项目标识）与 signal（可选取消信号）读取本机预览，返回完整快照。换页和网络失败时拒绝。 */
  plan: async (id: string, signal?: AbortSignal) =>
    checkReleasePreview(id, await api<ReleasePlan>(`${base(id)}/release`, { signal, cache: 'no-store' })),
  /** 提交 id（string）与 body（版本计划和本机预览），返回分步结果 Promise。权限或网络错误时拒绝。 */
  create: (id: string, body: ReleaseInput) =>
    api<ReleaseExecution>(`${base(id)}/release/v2`, { method: 'POST', body: JSON.stringify(body) }),
}

/** 可用入口仅表示服务端已接入对应平台。写权限由当前用户和目标请求共同决定。 */
export interface PlatformCapabilities {
  review_actions?: ReviewAction[]
  review_checks?: boolean
  review_protection?: boolean
  review_create?: boolean
  review_draft?: boolean
  review_source?: string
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
  object_id?: string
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
  /** 仅当前列表能使用的关闭依据，账号、来源或议题内容变化后须刷新。 */
  close_version?: string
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

/** 评审写入针对稳定平台对象与完整源提交，浏览器不得向服务端指定外发地址。 */
export type Proposal = { source_branch: string; target_branch: string; title: string; draft: boolean }
export type ProposalInput = { action: 'create'; source_key: string; proposal: Proposal; body: string }
export type ReviewAnchor = {
  head: string; base: string; version: string; page: number
  path: string; old_path: string; side: 'LEFT' | 'RIGHT'; line: number; context: string
}
export type ReviewLine = { old?: number; new?: number; kind: string; text: string; no_lf?: boolean; anchor?: ReviewAnchor }
export type ReviewDiff = {
  files: { path: string; old_path: string; lines?: ReviewLine[] }[]
  base: string; head: string; more: boolean
}
export type ReviewPolicy = {
  head: string; base: string; target: string; merge_state: string; protected?: boolean
  approvals?: number; remaining?: number; required?: string[]
  checks: { name: string; state: string }[]; partial: boolean
}
export type ReviewAction = 'comment' | 'inline' | 'approve' | 'merge' | 'close'
export type ReviewIntent = {
  anchor?: ReviewAnchor
  object_id: string; source_key: string; head_sha: string; action: ReviewAction; body: string
}
export type ReviewPreview = {
  /** 新建时编号为零、对象标识为空。已有请求还要逐项匹配平台稳定身份，不能只核对标题和提交。 */
  project_id: string; number: number; source_key: string; object_id: string; action: ReviewAction | 'create'
  line?: ReviewLine; policy?: ReviewPolicy
  account: string; login: string; provider: string; instance: string; repo: string; ticket: string
  title: string; source_branch: string; target_branch: string; head_sha: string; base_sha: string
  draft: boolean; can_merge: boolean
}
export type ReviewReceipt = { ticket?: string; outcome: 'ready' | 'running' | 'done' | 'unknown' | 'rejected'; message: string }

/** 协作接口按项目隔离，任何平台写入都由用户显式触发。 */
export const collabApi = {
  /** 根据项目 id、请求 subject、页码和中断信号读取行坐标，返回服务端核验的差异或过期错误。 */
  reviewLines: (id: string, subject: RemotePR, page: number, signal: AbortSignal) =>
    api<ReviewDiff>(`${base(id)}/collab/prs/${subject.number}/review/lines`, {
      method: 'POST', signal, timeoutMs: 30000,
      body: JSON.stringify({ page, object_id: subject.object_id, source_key: subject.source_key, head_sha: subject.head_sha }),
    }),
  /** 传入项目 id、请求 subject 和取消信号，返回当前平台可见的检查及保护规则，来源变化时拒绝。 */
  reviewPolicy: (id: string, subject: RemotePR, signal: AbortSignal) =>
    api<ReviewPolicy>(`${base(id)}/collab/prs/${subject.number}/review/policy`, {
      method: 'POST', signal, timeoutMs: 30000,
      body: JSON.stringify({ object_id: subject.object_id, source_key: subject.source_key, head_sha: subject.head_sha }),
    }),
  /** 传入项目 id、来源摘要、页码和取消信号，返回当前页分支。平台失败时仍可手动填写名称。 */
  reviewBranches: (id: string, source: string, page: number, signal: AbortSignal) =>
    api<{ branches: string[]; more: boolean }>(`${base(id)}/collab/branches?source_key=${encodeURIComponent(source)}&page=${page}`, { signal }),
  /** 以 id（项目）和 input（建单原文）获取实际账号与双侧提交，分支无效或权限不足时抛错。 */
  previewProposal: (id: string, input: ProposalInput) =>
    api<ReviewPreview>(`${base(id)}/collab/proposals/preview`, { method: 'POST', body: JSON.stringify(input), timeoutMs: 35000 }),
  /** 根据项目、原文与一次性票据发起建单，返回回执。无明确回执时只查询，禁止自动重发。 */
  confirmProposal: (id: string, input: ProposalInput, ticket: string) =>
    api<ReviewReceipt>(`${base(id)}/collab/proposals/confirm`, { method: 'POST', body: JSON.stringify({ ...input, ticket }), timeoutMs: 35000 }),
  /** 传入项目 id 和 ticket（票据）只读查询建单状态，返回回执，已过期时抛错。 */
  proposalReceipt: (id: string, ticket: string) =>
    api<ReviewReceipt>(`${base(id)}/collab/proposals/receipt`, { method: 'POST', body: JSON.stringify({ ticket }) }),
  capabilities: (id: string) => api<PlatformCapabilities>(`${base(id)}/remote/capabilities`),
  /** 按 id（项目）、state（评审状态）、signal（取消信号）及 taskRefs（是否请求任务身份）读取平台评审候选，返回列表或请求错误。 */
  prs: (id: string, state: 'open' | 'closed' | 'all' = 'open', signal?: AbortSignal, taskRefs = false) =>
    api<{ provider: string; provider_label: string; prs: RemotePR[]; task_keys?: Record<string, string> }>(`${base(id)}/collab/prs?state=${state}${taskRefs ? '&task_refs=1' : ''}`, { signal }),
  /** 接收 id（string，项目）、num（number，评审号）、target（CheckoutTarget）及 signal（AbortSignal）。
   * 返回只读检出预览，账号、目录或索引冲突时拒绝。逐项取值，禁止把旧 token 混入预览。 */
  previewCheckout: (id: string, num: number, { source_key, head_sha, new_branch }: CheckoutTarget, signal: AbortSignal) =>
    api<CheckoutPreview>(`${base(id)}/collab/prs/${num}/checkout/v2`, {
      method: 'POST', signal, timeoutMs: 25000, body: JSON.stringify({ source_key, head_sha, new_branch }),
    }),
  /** 接收 view（CheckoutPreview，本次完整确认），返回检出后的实际状态。超时或失败后禁止自动重试。 */
  checkoutPR: ({ project_id, number, source_key, head_sha, new_branch, token }: CheckoutPreview) =>
    api<CheckoutReceipt>(`${base(project_id)}/collab/prs/${number}/checkout/v2`, {
      method: 'POST', timeoutMs: 95000, body: JSON.stringify({ source_key, head_sha, new_branch, token }),
    }),
  /** 传入 id（项目）、num（编号）和 intent（选择），返回平台核验预览，身份或版本异常时拒绝。 */
  previewReview: (id: string, num: number, intent: ReviewIntent) =>
    api<ReviewPreview>(`${base(id)}/collab/prs/${num}/review/preview`, { method: 'POST', timeoutMs: 35000, body: JSON.stringify(intent) }),
  /** 传入 id（项目）、num（编号）、intent（原选择）与 ticket（批准），返回单次回执，断线后只查询。 */
  confirmReview: (id: string, num: number, intent: ReviewIntent, ticket: string) =>
    api<ReviewReceipt>(`${base(id)}/collab/prs/${num}/review/confirm`, { method: 'POST', timeoutMs: 35000, body: JSON.stringify({ ...intent, ticket }) }),
  /** 按 id（项目）、num（编号）与 ticket（批准）只读查询，返回回执，票据过期时抛错。 */
  reviewReceipt: (id: string, num: number, ticket: string) =>
    api<ReviewReceipt>(`${base(id)}/collab/prs/${num}/review/receipt`, { method: 'POST', body: JSON.stringify({ ticket }) }),
  issues: (id: string, state: 'open' | 'closed' | 'all' = 'open') =>
    api<{ provider: string; provider_label: string; issues: RemoteIssue[] }>(`${base(id)}/collab/issues?state=${state}`),
  /** 接收 id（string，项目）和 item（RemoteIssue，已确认列表行），返回 Promise<void>。
   * 仅传稳定键及关闭版本。回读身份或状态不符时抛错，调用方须刷新列表，不能直接重试。 */
  closeIssue: async (id: string, item: RemoteIssue) => {
    if (!item.import_id || !item.close_version || item.state !== 'open') throw new Error('请刷新议题列表后重新确认')
    const saved = await api<{ ok: boolean; import_id: string; number: number; state: string }>(
      `${base(id)}/collab/issues/${item.number}/close`, { method: 'POST', timeoutMs: 45000,
        body: JSON.stringify({ import_id: item.import_id, close_version: item.close_version }) })
    if (saved?.ok !== true || saved.import_id !== item.import_id || saved.number !== item.number || saved.state !== 'closed') {
      throw new Error('未收到相符的议题关闭回执，请刷新后核对')
    }
  },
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

/** 本机克隆密钥候选仅传递显示名称与稳定标识。执行时交由宿主解析，不保存凭据或口令状态。 */
export interface SSHKeyChoiceV1 {
  id: string
  name: string
}

/** 查重只返回已有项目的导航信息。绝不将另一个项目的路径或运行配置带到当前表单。 */
export type ExistingRepository = Pick<HubProject, 'id' | 'name' | 'archived'>

export const remoteApi = {
  /** 接收项目标识、仓库地址和原始版本（均为 string）。返回关联结果或重复项目，版本冲突拒绝请求。 */
  bindRemote: (id: string, repo_url: string, expected_updated_at: string) =>
    api<{ bound: true } | { bound: false; existing: ExistingRepository }>(`${base(id)}/bind-remote`, {
      method: 'POST', body: JSON.stringify({ repo_url, expected_updated_at }),
    }),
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
  /** 接收 tid（克隆任务标识）、since（已读偏移量）和 signal（可选取消信号），返回任务与增量日志，失效或取消时拒绝。 */
  cloneTask: (tid: string, since = 0, signal?: AbortSignal) =>
    api<{ task: CloneTask; output: string; next: number; truncated: boolean }>(`/api/projects-hub/clone-tasks/${encodeURIComponent(tid)}?since=${since}`, { signal, cache: 'no-store' }),
  cancelClone: (tid: string) =>
    api(`/api/projects-hub/clone-tasks/${encodeURIComponent(tid)}/cancel`, { method: 'POST' }),
  /** 接收项目标识及带原版本的克隆参数，返回排队任务。原弹窗已过期或地址不匹配时请求失败。 */
  cloneProject: (
    id: string,
    body: { target_root: string; expected_updated_at: string; dir_name?: string; repo_url?: string; branch?: string; depth?: number; git_account_id?: string; ssh_key_id?: string; via_proxy?: boolean },
  ) => api<CloneTask>(`${base(id)}/clone`, { method: 'POST', body: JSON.stringify(body) }),
  /** 接收项目、路径与选取开始时的版本（均为 string），返回已绑定项目。版本或仓库已变更时拒绝。 */
  bindLocal: (id: string, local_dir: string, expected_updated_at: string) =>
    api<HubProject>(`${base(id)}/bind-local`, { method: 'POST', body: JSON.stringify({ local_dir, expected_updated_at }) }),
  /** 接收 signal（AbortSignal，当前读取的取消信号），返回候选数组。权限、端口或响应错误交由选择器区分。 */
  sshKeyChoices: (signal: AbortSignal) => api<SSHKeyChoiceV1[]>('/api/projects-hub/ssh-key-choices/v1', { signal }),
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
