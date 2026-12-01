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
