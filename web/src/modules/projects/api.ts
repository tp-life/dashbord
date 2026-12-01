import { api } from '../../api'
import type { Project } from '../../types'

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

export type HubProject = Project & {
  kind: 'deploy' | 'code'
  repo_remote: string
  github_repo: string
  default_branch: string
  tags: string[]
  note_id: string
  archived: boolean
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
}

export interface ImportResult {
  dir: string
  project?: HubProject
  error?: string
  existed?: boolean
}

export interface ProjectMeta {
  kind?: 'deploy' | 'code'
  github_repo?: string
  default_branch?: string
  tags?: string[]
  note_id?: string
  archived?: boolean
  description?: string
  name?: string
}

export type RemoteOp = 'fetch' | 'pull' | 'push'

const base = (id: string) => `/api/projects-hub/${encodeURIComponent(id)}`

export const projectsApi = {
  list: () => api<HubProject[]>('/api/projects-hub'),
  refreshAll: () => api<HubProject[]>('/api/projects-hub/refresh', { method: 'POST' }),
  scan: (root: string, depth = 3) =>
    api<{ root: string; candidates: Candidate[]; truncated: boolean }>('/api/projects-hub/scan', { method: 'POST', body: JSON.stringify({ root, depth }) }),
  import: (dirs: string[]) => api<ImportResult[]>('/api/projects-hub/import', { method: 'POST', body: JSON.stringify({ dirs }) }),
  meta: (id: string, m: ProjectMeta) => api<HubProject>(`${base(id)}/meta`, { method: 'PUT', body: JSON.stringify(m) }),
  refresh: (id: string) => api<HubProject>(`${base(id)}/refresh`, { method: 'POST' }),
  remove: (id: string) => api(`/api/projects/${encodeURIComponent(id)}`, { method: 'DELETE' }),
  status: (id: string) => api<GitStatus>(`${base(id)}/git/status`),
  log: (id: string, opts: { skip?: number; limit?: number; all?: boolean; ref?: string } = {}) => {
    const q = new URLSearchParams()
    if (opts.skip) q.set('skip', String(opts.skip))
    if (opts.limit) q.set('limit', String(opts.limit))
    if (opts.all) q.set('all', '1')
    if (opts.ref) q.set('ref', opts.ref)
    return api<Commit[]>(`${base(id)}/git/log?${q}`)
  },
  commit: (id: string, sha: string) => api<CommitDetail>(`${base(id)}/git/commits/${sha}`),
  workDiff: (id: string, path: string, staged: boolean) =>
    api<FileDiff>(`${base(id)}/git/diff?${new URLSearchParams({ path, staged: staged ? '1' : '0' })}`),
  refs: (id: string) => api<GitRef[]>(`${base(id)}/git/refs`),
  remote: (id: string, op: RemoteOp) =>
    api<{ ok: boolean; output: string; error?: string; project: HubProject }>(`${base(id)}/git/${op}`, { method: 'POST' }),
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

export const planApi = {
  get: (id: string) => api<{ milestones: Milestone[]; tasks: Task[] }>(`${base(id)}/plan`),
  createTask: (id: string, t: TaskInput) => api<Task>(`${base(id)}/tasks`, { method: 'POST', body: JSON.stringify(t) }),
  updateTask: (tid: string, t: TaskInput) => api<Task>(`/api/projects-hub/tasks/${tid}`, { method: 'PUT', body: JSON.stringify(t) }),
  deleteTask: (tid: string) => api(`/api/projects-hub/tasks/${tid}`, { method: 'DELETE' }),
  moveTasks: (id: string, status: TaskStatus, ids: string[]) => api(`${base(id)}/tasks/move`, { method: 'POST', body: JSON.stringify({ status, ids }) }),
  createMilestone: (id: string, m: MilestoneInput) => api<Milestone>(`${base(id)}/milestones`, { method: 'POST', body: JSON.stringify(m) }),
  updateMilestone: (mid: string, m: MilestoneInput) => api<Milestone>(`/api/projects-hub/milestones/${mid}`, { method: 'PUT', body: JSON.stringify(m) }),
  deleteMilestone: (mid: string) => api(`/api/projects-hub/milestones/${mid}`, { method: 'DELETE' }),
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

/** True when an open task is past due (all-day tasks: after their day). */
export function isOverdue(t: Task, now = new Date()): boolean {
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
    return api<{ runs: WorkflowRun[]; total: number }>(`${base(id)}/ci/runs?${q}`)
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
}

/** A way to run the project as a local service: build, then start (项目 › 本机运行). */
export interface RunTarget {
  label: string
  build: string
  command: string
  dir: string
  note?: string
}

export interface CustomScript {
  name: string
  command: string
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
  list: (id: string) => api<{ scripts: Script[]; custom: CustomScript[]; runs: ScriptRun[]; run_targets?: RunTarget[] }>(`${base(id)}/scripts`),
  saveCustom: (id: string, list: CustomScript[]) => api<CustomScript[]>(`${base(id)}/scripts/custom`, { method: 'PUT', body: JSON.stringify(list) }),
  run: (id: string, scriptId: string) => api<ScriptRun>(`${base(id)}/scripts/run`, { method: 'POST', body: JSON.stringify({ script_id: scriptId }) }),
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

export interface ReleasePlan {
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
}

export const releaseApi = {
  plan: (id: string) => api<ReleasePlan>(`${base(id)}/release`),
  create: (id: string, body: { version: string; notes: string; push: boolean; github_release: boolean; draft: boolean; prerelease: boolean }) =>
    api<{ ok?: boolean; error?: string; steps: string[]; tag: string; release_url?: string }>(`${base(id)}/release`, { method: 'POST', body: JSON.stringify(body) }),
}

// eslint-disable-next-line no-control-regex
const ANSI = /\x1b\[[0-9;?]*[ -/]*[@-~]|\x1b\][^\x07]*(\x07|\x1b\\)/g
export const stripAnsi = (s: string) => s.replace(ANSI, '').replace(/\r(?!\n)/g, '\n')
