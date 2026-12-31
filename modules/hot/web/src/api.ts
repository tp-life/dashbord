import { api } from './runtime'
import { streamSSE } from './runtime'

export interface HotItem {
  id: string
  source: string
  title: string
  url: string
  canonical_url: string
  desc?: string
  extra?: Record<string, any>
  first_seen: number
  last_seen: number
  last_rank: number
  last_heat: number
  cluster_id: string
}

/** An entry of one source's list. */
export interface HotListItem extends HotItem {
  matched_keywords?: string[]
  seen?: boolean
}

export interface SparkPoint {
  ts: number
  rank: number
  heat: number
}

export interface HotCluster {
  id: string
  title: string
  url: string
  desc?: string
  category: 'tech' | 'general'
  platforms: string[]
  items: HotItem[]
  score: number
  rank_delta: number
  rising: boolean
  is_new: boolean
  persistent: boolean
  cross_platform: boolean
  matched_keywords?: string[]
  first_seen: number
  last_seen: number
  sparkline?: SparkPoint[]
  seen?: boolean
  hn_item_id?: string
  /** No longer on any list (opened from search or history). */
  off_list?: boolean
}

/** One topic of a past day, or one search hit. */
export interface HotHistoryEntry {
  id: string
  title: string
  url: string
  category: 'tech' | 'general'
  platforms: string[]
  best_rank?: number
  first_ts: number
  last_ts: number
  matched_keywords?: string[]
  seen?: boolean
}

export interface HotAggregate {
  clusters: HotCluster[]
  /** Topics matching the filters; `clusters` holds at most 120 of them. */
  total: number
  /** Topics without any filter: 0 means there is no data at all. */
  unfiltered: number
  /** Unix seconds of the newest sample, 0 before the first one. */
  updated_at: number
  failing: string[] | null
  /** AI merges are in effect. */
  merged: boolean
}

export interface HotSourceMeta {
  id: string
  name: string
  group: string
  category: 'tech' | 'general'
  intl: boolean
  default_interval_s: number
  default_enabled: boolean
  /** Can be turned off but not deleted. */
  builtin: boolean
  chronological: boolean
}

export interface HotSourceConfig {
  id: string
  enabled: boolean
  sort: number
  interval_s?: number
  options?: string
  updated_at?: number
}

export interface BreakerStatus {
  fails: number
  open: boolean
  open_until?: string
  last_ok_at?: string
  last_error?: string
}

export interface HotSourceView {
  meta: HotSourceMeta
  config: HotSourceConfig
  health: BreakerStatus
  state: { last_attempt_at: number; last_ok_at: number; last_error?: string; item_count: number }
}

export interface HotKeyword {
  id: string
  word: string
  kind: 'watch' | 'block'
  created_at: number
}

export interface HotSettings {
  default_view: 'aggregate' | 'sources'
  default_category: 'all' | 'tech' | 'general'
  dailyhot_base_url: string
  retention_days: number
}

export interface HotAIEntry {
  target_id: string
  kind: string
  content: string
  model: string
  created_at: number
}

export const SOURCE_SHORT: Record<string, string> = {
  hackernews: 'HN',
  lobsters: 'Lobsters',
  github: 'GitHub',
  v2ex: 'V2EX',
  juejin: '掘金',
  sspai: '少数派',
  zhihu: '知乎',
  weibo: '微博',
  bilibili: 'B站',
  '36kr': '36氪',
  douyin: '抖音',
}

export function sourceLabel(id: string): string {
  if (SOURCE_SHORT[id]) return SOURCE_SHORT[id]
  if (id.startsWith('reddit:')) return 'r/' + id.slice(7)
  if (id.startsWith('dailyhot:')) return id.slice(9)
  return id
}

/** "3 分钟前" for a Unix time in seconds. */
export function agoUnix(ts: number): string {
  const s = Math.max(0, Date.now() / 1000 - ts)
  if (s < 60) return '刚刚'
  if (s < 3600) return `${Math.floor(s / 60)} 分钟前`
  if (s < 86400) return `${Math.floor(s / 3600)} 小时前`
  return `${Math.floor(s / 86400)} 天前`
}

/** Heat or play count in 万 / 亿. */
export function fmtHeat(n: number): string {
  if (n >= 1e8) return `${(n / 1e8).toFixed(1)} 亿`
  if (n >= 1e4) return `${(n / 1e4).toFixed(n >= 1e6 ? 0 : 1)} 万`
  return String(Math.round(n))
}

/** The discussion page of an item, when it is not the item's own link. */
export function discussionOf(it: HotItem): { url: string; comments?: number } | null {
  const url = it.extra?.hn_url || it.extra?.comments_url || it.extra?.permalink
  if (typeof url !== 'string' || !/^https?:/.test(url)) return null
  const n = it.extra?.comments
  return { url, comments: typeof n === 'number' ? n : undefined }
}

/** Only web links may be opened: the addresses come from other sites. */
export function webUrl(url?: string): string | undefined {
  return url && /^https?:\/\//i.test(url) ? url : undefined
}

export const hotApi = {
  aggregate: (params?: { category?: string; rising?: boolean; matched?: boolean; unseen?: boolean }, signal?: AbortSignal) => {
    const q = new URLSearchParams()
    if (params?.category && params.category !== 'all') q.set('category', params.category)
    if (params?.rising) q.set('rising', '1')
    if (params?.matched) q.set('matched', '1')
    if (params?.unseen) q.set('unseen', '1')
    const qs = q.toString()
    return api<HotAggregate>(`/api/hot/aggregate${qs ? '?' + qs : ''}`, { signal })
  },
  bySource: () => api<{ cards: { source: HotSourceView; items: HotListItem[] }[] }>('/api/hot/by-source'),
  cluster: (id: string) => api<{ cluster: HotCluster; why?: HotAIEntry; comments?: HotAIEntry }>(`/api/hot/cluster/${encodeURIComponent(id)}`),
  search: (q: string) => api<{ entries: HotHistoryEntry[]; more: boolean }>(`/api/hot/search?q=${encodeURIComponent(q)}`),
  history: (date: string, category: string) =>
    api<{ entries: HotHistoryEntry[]; total: number; oldest: string }>(`/api/hot/history?date=${date}&category=${category}`),
  refresh: (source?: string) =>
    api<{ ok: boolean; refreshed: number; total: number }>(`/api/hot/refresh${source ? '?source=' + encodeURIComponent(source) : ''}`, { method: 'POST' }),
  markSeen: (ids: string[]) => api('/api/hot/seen', { method: 'POST', body: JSON.stringify({ ids }) }),
  streamWhy: (cluster_id: string, force: boolean, onDelta: (t: string) => void, signal: AbortSignal) =>
    streamSSE('/api/hot/ai/why', { cluster_id, force }, onDelta, signal),
  streamComments: (hn_item_id: string, title: string, force: boolean, onDelta: (t: string) => void, signal: AbortSignal) =>
    streamSSE('/api/hot/ai/comments', { hn_item_id, title, force }, onDelta, signal),
  briefing: (category: string) => api<{ briefing: HotAIEntry | null }>(`/api/hot/ai/briefing?category=${category}`).then((r) => r.briefing),
  streamBriefing: (category: string, onDelta: (t: string) => void, signal: AbortSignal) => streamSSE('/api/hot/ai/briefing', { category }, onDelta, signal),
  merge: () => api<{ groups: number }>('/api/hot/ai/merge', { method: 'POST' }),
  clearMerge: () => api('/api/hot/ai/merge', { method: 'DELETE' }),
  toNote: (body: { title: string; url?: string; desc?: string; why?: string; comments?: string; platforms: string[] }) =>
    api<{ id: string; title: string }>('/api/hot/to-note', { method: 'POST', body: JSON.stringify(body) }),
  toTodo: (body: { title: string; url?: string }) => api('/api/hot/to-todo', { method: 'POST', body: JSON.stringify(body) }),
  sources: () => api<{ sources: HotSourceView[] }>('/api/hot/sources').then((r) => r.sources || []),
  saveSource: (id: string, cfg: HotSourceConfig) =>
    api<HotSourceConfig>(`/api/hot/sources/${encodeURIComponent(id)}`, { method: 'PUT', body: JSON.stringify(cfg) }),
  reorderSources: (ids: string[]) => api('/api/hot/sources/reorder', { method: 'PUT', body: JSON.stringify({ ids }) }),
  deleteSource: (id: string) => api(`/api/hot/sources/${encodeURIComponent(id)}`, { method: 'DELETE' }),
  keywords: () => api<{ keywords: HotKeyword[] }>('/api/hot/keywords').then((r) => r.keywords || []),
  addKeyword: (word: string, kind: 'watch' | 'block') =>
    api<HotKeyword>('/api/hot/keywords', { method: 'POST', body: JSON.stringify({ word, kind }) }),
  deleteKeyword: (id: string) => api(`/api/hot/keywords/${encodeURIComponent(id)}`, { method: 'DELETE' }),
  settings: () => api<HotSettings>('/api/hot/settings'),
  saveSettings: (cfg: HotSettings) => api<HotSettings>('/api/hot/settings', { method: 'PUT', body: JSON.stringify(cfg) }),
}
