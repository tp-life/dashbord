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
