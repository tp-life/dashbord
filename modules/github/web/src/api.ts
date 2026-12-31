import { api } from './runtime'

const post = <T = unknown>(p: string, body?: unknown) => api<T>(`/api/github${p}`, { method: 'POST', body: body === undefined ? undefined : JSON.stringify(body) })
const put = <T = unknown>(p: string, body: unknown) => api<T>(`/api/github${p}`, { method: 'PUT', body: JSON.stringify(body) })

export interface InboxItem {
  id: string
  group: 'notification' | 'review' | 'my_pr' | 'issue' | 'release'
  repo: string
  title: string
  subtitle?: string
  url: string
  unread: boolean
  /** Waits for the user (待 Review, own PR with failing CI or requested changes…). */
  action?: boolean
  ci_state?: 'success' | 'failure' | 'pending' | ''
  review?: 'approved' | 'changes_requested' | 'review_required' | ''
  draft?: boolean
  tag_name?: string
  body?: string
  updated_at: string
}

export interface InboxSnapshot {
  items: InboxItem[] | null
  unread_notifs: number
  review_count: number
  my_pr_count: number
  new_releases: number
  fetched_at: number
  error?: string
  /** Groups whose last fetch failed (their previous items are kept) → reason. */
  failed?: Record<string, string>
}

export interface WatchSettings {
  watched_repos: string[]
  watch_star_releases: boolean
  release_repos: string[]
}

export interface Star {
  repo_id: number
  full_name: string
  description: string
  language: string
  topics: string[] | null
  stars: number
  forks: number
  license?: string
  homepage?: string
  default_branch: string
  archived: boolean
  private: boolean
  /** Unix seconds. */
  pushed_at: number
  starred_at: number
}

export interface StarMeta {
  repo_id: number
  full_name: string
  tags: string[] | null
  note: string
  watch: boolean
}

export interface StarsResult {
  items: Star[] | null
  meta: StarMeta[] | null
  login: string
  full_at: number
  checked_at: number
  error?: string
}

export interface StarList {
  id: string
  name: string
  count: number
  /** Only the first few repositories. */
  repos: { repo_id: number; full_name: string }[]
}

export interface Release {
  tag_name: string
  name: string
  html_url: string
  body: string
  published_at: string
}

const repoPath = (full: string) => '/repos/' + full.split('/').map(encodeURIComponent).join('/')

export const githubApi = {
  inbox: (signal?: AbortSignal) => api<InboxSnapshot>('/api/github/inbox', { signal }),
  refresh: () => post<InboxSnapshot>('/refresh'),
  markRead: (id: string) => post(`/notifications/${encodeURIComponent(id)}/read`),
  readAll: () => post('/read-all'),
  releaseSummary: (repo: string, tag: string, body: string) => post<{ summary: string }>('/release-summary', { repo, tag, body }),
  settings: () => api<WatchSettings>('/api/github/settings'),
  saveSettings: (cfg: WatchSettings) => put<WatchSettings>('/settings', cfg),

  stars: () => api<StarsResult>('/api/github/stars', { timeoutMs: 180_000 }),
  refreshStars: () => post<StarsResult>('/stars/refresh'),
  star: (repo: string) => post<Star>('/stars', { repo }),
  unstar: (repo_ids: number[]) => post<{ done: number; failed: { repo_id: number; full_name: string; error: string }[] }>('/stars/unstar', { repo_ids }),
  tags: (repo_ids: number[], add: string[], remove: string[]) => post<{ changed: number }>('/stars/tags', { repo_ids, add, remove }),
  saveMeta: (id: number, meta: { tags: string[]; note: string; watch: boolean }) => put<StarMeta>(`/stars/${id}/meta`, meta),
  lists: () => api<{ items: StarList[] }>('/api/github/lists'),
  importLists: (ids: string[]) => post<{ changed: number }>('/lists/import', { ids }),
  readme: (full: string) => api<{ path: string; content: string }>(`/api/github${repoPath(full)}/readme`),
  release: (full: string) => api<Release | null>(`/api/github${repoPath(full)}/release`),
}

export const errText = (e: unknown, fallback: string) => (e instanceof Error && e.message ? e.message : fallback)

/** "3 天前" for a Unix time in seconds; months and years beyond 60 days. */
export function ago(ts: number): string {
  if (!ts) return '未知'
  const s = Math.max(0, Date.now() / 1000 - ts)
  if (s < 60) return '刚刚'
  if (s < 3600) return `${Math.floor(s / 60)} 分钟前`
  if (s < 86400) return `${Math.floor(s / 3600)} 小时前`
  const d = Math.floor(s / 86400)
  if (d < 60) return `${d} 天前`
  return d < 365 ? `${Math.floor(d / 30)} 个月前` : `${Math.floor(d / 365)} 年前`
}

export const compact = (n: number) => (n >= 10000 ? `${(n / 1000).toFixed(0)}k` : n >= 1000 ? `${(n / 1000).toFixed(1)}k` : String(n))
