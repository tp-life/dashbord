import { api } from './runtime'
import type { AnnColor, AnnStyle } from './books/api'
import type { Article, ReadingVersion } from './api'

// Article highlights, the review of article + book highlights, rules and the unread briefing.

export interface ArticleAnnotation {
  id: string
  version: ReadingVersion
  exact: string
  prefix: string
  suffix: string
  color: AnnColor
  style: AnnStyle
  note: string
  pos: number
  title: string
  url: string
  feed_title: string
  created_at: string
}

export interface Highlight {
  id: string
  kind: 'article' | 'book'
  /** Local article / book; "" when it is not on this device. */
  source_id: string
  title: string
  sub: string
  url?: string
  version?: ReadingVersion
  locator?: string
  exact: string
  note: string
  color: AnnColor
  created_at: string
}

export interface Rule {
  id: string
  enabled: boolean
  scope: 'all' | 'folder' | 'feed'
  folder: string
  feed_kind: string
  feed_url: string
  field: 'title' | 'author' | 'content' | 'any'
  match: 'contains' | 'regex'
  pattern: string
  action: 'read' | 'later' | 'notify'
}

export interface DigestRef {
  n: number
  id: string
  title: string
  url: string
  feed: string
}

export interface Digest {
  content: string
  refs: DigestRef[]
  total: number
  model: string
  created_at: string
}

const body = (v: unknown) => JSON.stringify(v)

export const digestQuery = (folder: string, days: number) => `folder=${encodeURIComponent(folder)}&days=${days}`

export const readingApi = {
  annotations: (articleId: string) => api<{ annotations: ArticleAnnotation[] }>(`/api/rss/articles/${articleId}/annotations`).then((r) => r.annotations),
  annotate: (articleId: string, a: Partial<ArticleAnnotation>) => api<ArticleAnnotation>(`/api/rss/articles/${articleId}/annotations`, { method: 'POST', body: body(a) }),
  updateAnnotation: (id: string, p: { color?: AnnColor; style?: AnnStyle; note?: string }) => api<ArticleAnnotation>(`/api/rss/annotations/${id}`, { method: 'PATCH', body: body(p) }),
  deleteAnnotation: (id: string) => api(`/api/rss/annotations/${id}`, { method: 'DELETE' }),
  highlights: (f: { kind?: string; color?: string; q?: string; limit?: number }, signal?: AbortSignal) => {
    const p = new URLSearchParams()
    for (const [k, v] of Object.entries(f)) if (v) p.set(k, String(v))
    return api<{ highlights: Highlight[] }>(`/api/rss/highlights?${p}`, { signal }).then((r) => r.highlights)
  },
  review: (date: string, signal?: AbortSignal) => api<{ highlights: Highlight[] }>(`/api/rss/highlights/review?date=${date}`, { signal }).then((r) => r.highlights),
  rules: () => api<{ rules: Rule[] }>('/api/rss/rules').then((r) => r.rules),
  saveRule: (r: Rule) => api<Rule>(r.id ? `/api/rss/rules/${r.id}` : '/api/rss/rules', { method: r.id ? 'PUT' : 'POST', body: body(r) }),
  deleteRule: (id: string) => api(`/api/rss/rules/${id}`, { method: 'DELETE' }),
  previewRule: (r: Rule) => api<{ scanned: number; matched: number; articles: Article[] }>('/api/rss/rules/preview', { method: 'POST', body: body(r) }),
  digest: (folder: string, days: number) => api<{ digest?: Digest; candidates: number; total: number; configured: boolean }>(`/api/rss/digest?${digestQuery(folder, days)}`),
}

// Opening an article at one of its highlights (highlight list, review, search), also when it is
// already open.
const JUMP_EVENT = 'dashbord:article-mark'
let pending: { articleId: string; markId: string } | null = null

export function openArticleMark(articleId: string, markId: string) {
  pending = { articleId, markId }
  window.location.hash = `#rss/all/${articleId}`
  window.dispatchEvent(new Event(JUMP_EVENT))
}

export const peekArticleMark = (articleId: string) => (pending?.articleId === articleId ? pending.markId : '')
export const clearArticleMark = () => void (pending = null)
export function onArticleMark(f: () => void): () => void {
  window.addEventListener(JUMP_EVENT, f)
  return () => window.removeEventListener(JUMP_EVENT, f)
}
