import { api } from '../../api'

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
}

export interface HotSourceMeta {
  id: string
  name: string
  group: string
  category: 'tech' | 'general'
  intl: boolean
  default_interval_s: number
  default_enabled: boolean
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

export const hotApi = {
  aggregate: (params?: { category?: string; rising?: boolean; matched?: boolean }) => {
    const q = new URLSearchParams()
    if (params?.category && params.category !== 'all') q.set('category', params.category)
    if (params?.rising) q.set('rising', '1')
    if (params?.matched) q.set('matched', '1')
    const qs = q.toString()
    return api<{ clusters: HotCluster[]; updated_at: string }>(`/api/hot/aggregate${qs ? '?' + qs : ''}`)
  },
  bySource: () => api<{ cards: { source: HotSourceView; items: HotItem[] }[] }>('/api/hot/by-source'),
  cluster: (id: string) => api<{ cluster: HotCluster; why?: HotAIEntry; comments?: HotAIEntry }>(`/api/hot/cluster/${encodeURIComponent(id)}`),
  refresh: (source?: string) =>
    api<{ ok: boolean; refreshed: number; total: number }>(`/api/hot/refresh${source ? '?source=' + encodeURIComponent(source) : ''}`, { method: 'POST' }),
  markSeen: (id: string) => api(`/api/hot/seen/${encodeURIComponent(id)}`, { method: 'POST' }),
  aiWhy: (body: { cluster_id: string; title: string; desc?: string; url?: string; platforms: string[]; force?: boolean }) =>
    api<HotAIEntry>('/api/hot/ai/why', { method: 'POST', body: JSON.stringify(body) }),
  aiComments: (body: { hn_item_id: string; title: string; force?: boolean }) =>
    api<HotAIEntry>('/api/hot/ai/comments', { method: 'POST', body: JSON.stringify(body) }),
  toNote: (body: { title: string; url?: string; desc?: string; why?: string; comments?: string; platforms: string[] }) =>
    api<{ id: string; title: string }>('/api/hot/to-note', { method: 'POST', body: JSON.stringify(body) }),
  toTodo: (body: { title: string; url?: string }) => api('/api/hot/to-todo', { method: 'POST', body: JSON.stringify(body) }),
  sources: () => api<{ sources: HotSourceView[] }>('/api/hot/sources').then((r) => r.sources || []),
  saveSource: (id: string, cfg: HotSourceConfig) =>
    api<HotSourceConfig>(`/api/hot/sources/${encodeURIComponent(id)}`, { method: 'PUT', body: JSON.stringify(cfg) }),
  deleteSource: (id: string) => api(`/api/hot/sources/${encodeURIComponent(id)}`, { method: 'DELETE' }),
  keywords: () => api<{ keywords: HotKeyword[] }>('/api/hot/keywords').then((r) => r.keywords || []),
  addKeyword: (word: string, kind: 'watch' | 'block') =>
    api<HotKeyword>('/api/hot/keywords', { method: 'POST', body: JSON.stringify({ word, kind }) }),
  deleteKeyword: (id: string) => api(`/api/hot/keywords/${encodeURIComponent(id)}`, { method: 'DELETE' }),
  settings: () => api<HotSettings>('/api/hot/settings'),
  saveSettings: (cfg: HotSettings) => api<HotSettings>('/api/hot/settings', { method: 'PUT', body: JSON.stringify(cfg) }),
}
