import { api } from './runtime'

export type FeedKind = 'rss' | 'qiaomu' | 'youtube' | 'bilibili' | 'video_inbox' | 'push'
export type FullTextMode = 'auto' | 'always' | 'never'

export interface Feed {
  id: string
  kind: FeedKind
  url: string
  title: string
  site_url: string
  folder: string
  full_text: FullTextMode
  last_fetched_at?: string
  last_error?: string
  error_count: number
  created_at: string
  unread: number
  total: number
}

export interface Article {
  id: string
  feed_id: string
  guid: string
  url: string
  title: string
  title_zh?: string
  author?: string
  published_at?: string
  sort_at: string
  image?: string
  audio?: string
  media_kind?: 'video' | 'audio' | ''
  video_id?: string
  duration_s?: number
  summary: string
  read: boolean
  starred: boolean
  later?: boolean
  later_at?: string
  created_at: string
  feed_title: string
  feed_kind: FeedKind
}

export interface ArticleDetail extends Article {
  body: string
  full_text: boolean
  full_error?: string
}

export type ReadingVersion = 'original' | 'translation' | 'rewrite'

export interface VersionResult {
  version: ReadingVersion
  title: string
  body?: string
  /** feed | qiaomu | ai */
  source: string
  model?: string
  missing?: boolean
}

export interface CatalogItem {
  name: string
  url: string
  site?: string
  tags: string[]
  kind: 'blog' | 'podcast' | 'youtube'
  language?: string
  subscribed: boolean
}

export interface QiaomuSource {
  id: string
  name: string
  category: string
  description: string
  site_url: string
  entries: number
  subscribed: boolean
}

export interface RSSSettings {
  refresh_minutes: number
  retention_days: number
  qiaomu_origin: string
  font_size: number
  width: 'normal' | 'wide'
  theme: string
  subtitle_langs?: string
  /** Video subtitles: '' original | translated | bilingual (synced with 阅读). */
  subtitle_view?: '' | 'translated' | 'bilingual'
  /** Translation language, '' = zh-CN. */
  subtitle_target?: string
  /** 听书 playback speed (absent = 1×), synced with 阅读. */
  listen_rate?: number
}

export const DEFAULT_RSS_SETTINGS: RSSSettings = {
  refresh_minutes: 30,
  retention_days: 30,
  qiaomu_origin: 'https://rss.qiaomu.ai',
  font_size: 16,
  width: 'normal',
  theme: 'default',
}

/** What the article list shows: a smart view, a folder or one feed. */
export type Selection = { kind: 'all' | 'unread' | 'starred' | 'later' | 'books' | 'highlights' } | { kind: 'folder'; folder: string } | { kind: 'feed'; id: string }

export function selectionKey(s: Selection): string {
  switch (s.kind) {
    case 'folder':
      return 'folder:' + encodeURIComponent(s.folder)
    case 'feed':
      return 'feed:' + s.id
    default:
      return s.kind
  }
}

export function parseSelection(v: string): Selection {
  if (v.startsWith('feed:')) return { kind: 'feed', id: v.slice(5) }
  if (v.startsWith('folder:')) return { kind: 'folder', folder: decodeURIComponent(v.slice(7)) }
  if (v === 'all' || v === 'starred' || v === 'later' || v === 'books' || v === 'highlights') return { kind: v }
  return { kind: 'unread' }
}

export interface ListQuery {
  selection: Selection
  /** Only unread articles (ignored for the unread / starred / later views). */
  unreadOnly: boolean
  q: string
}

function listParams(lq: ListQuery, before?: string): string {
  const p = new URLSearchParams()
  const s = lq.selection
  if (s.kind === 'feed') p.set('feed', s.id)
  if (s.kind === 'folder') p.set('folder', s.folder)
  if (s.kind === 'starred') p.set('view', 'starred')
  else if (s.kind === 'later') p.set('view', 'later')
  else if (s.kind === 'unread' || lq.unreadOnly) p.set('view', 'unread')
  if (lq.q.trim()) p.set('q', lq.q.trim())
  if (before) p.set('before', before)
  return p.toString()
}

export const rssApi = {
  feeds: (signal?: AbortSignal) => api<{ feeds: Feed[] }>('/api/rss/feeds', { signal }).then((r) => r.feeds),
  subscribe: (body: { url: string; kind?: FeedKind; folder?: string; title?: string }) => api<Feed>('/api/rss/feeds', { method: 'POST', body: JSON.stringify(body) }),
  updateFeed: (id: string, patch: { title?: string; folder?: string; full_text?: FullTextMode }) => api<Feed>(`/api/rss/feeds/${id}`, { method: 'PUT', body: JSON.stringify(patch) }),
  removeFeed: (id: string) => api<{ articles: number }>(`/api/rss/feeds/${id}`, { method: 'DELETE' }),
  renameFolder: (from: string, to: string) => api<{ feeds: number }>('/api/rss/folders', { method: 'PUT', body: JSON.stringify({ from, to }) }),
  /** Fetch one feed again, keeping its latest entries even when older than the retention. */
  backfill: (feedId: string) => api<{ added: number; failed: number }>('/api/rss/refresh', { method: 'POST', body: JSON.stringify({ feed_id: feedId, backfill: true }) }),
  refresh: (feedId?: string) => api<{ feeds: number; added: number; failed: number }>('/api/rss/refresh', { method: 'POST', body: JSON.stringify({ feed_id: feedId || '' }) }),
  articles: (lq: ListQuery, before?: string, limit = 50, signal?: AbortSignal) =>
    api<{ articles: Article[]; next: string }>(`/api/rss/articles?${listParams(lq, before)}&limit=${limit}`, { signal }),
  later: () => api<{ items: Article[]; total: number }>('/api/rss/later'),
  search: (q: string, limit = 20) => api<{ articles: Article[] }>(`/api/rss/articles?q=${encodeURIComponent(q)}&limit=${limit}`).then((r) => r.articles),
  article: (id: string) => api<ArticleDetail>(`/api/rss/articles/${id}`),
  /** The article (a reading version, falling back to the original) as Markdown for notes. */
  markdown: (id: string, version: ReadingVersion = 'original') => api<ArticleMarkdown>(`/api/rss/articles/${id}/markdown?version=${version}`),
  toNote: (id: string, version: ReadingVersion = 'original', parentId = '') =>
    api<{ id: string; title: string }>(`/api/rss/articles/${id}/to-note`, { method: 'POST', body: JSON.stringify({ version, parent_id: parentId }) }),
  /** Delete a pushed article (push feeds only). */
  removeArticle: (id: string) => api(`/api/rss/articles/${id}`, { method: 'DELETE' }),
  setState: (id: string, s: { read?: boolean; starred?: boolean; later?: boolean }) => api(`/api/rss/articles/${id}`, { method: 'PUT', body: JSON.stringify(s) }),
  fullText: (id: string) => api<{ body: string }>(`/api/rss/articles/${id}/fulltext`, { method: 'POST' }),
  version: (id: string, v: ReadingVersion) => api<VersionResult>(`/api/rss/articles/${id}/versions/${v}`),
  /** Marks what the list shows (selection + search) up to `before`; ids allow undoing it. */
  markRead: (s: Selection, before?: string, q = '') => {
    const body: Record<string, unknown> = {}
    if (s.kind === 'feed') body.feed_id = s.id
    if (s.kind === 'folder') body.folder = s.folder
    if (s.kind === 'starred') body.starred = true
    if (s.kind === 'later') body.later = true
    if (q.trim()) body.q = q.trim()
    if (before) body.before = before
    return api<{ marked: number; ids?: string[] }>('/api/rss/mark-read', { method: 'POST', body: JSON.stringify(body) })
  },
  markUnread: (ids: string[]) => api<{ restored: number }>('/api/rss/mark-unread', { method: 'POST', body: JSON.stringify({ ids }) }),
  discover: (q: string, tag: string) =>
    api<{ items: CatalogItem[]; total: number; tags: { tag: string; count: number }[] }>(`/api/rss/discover?q=${encodeURIComponent(q)}&tag=${encodeURIComponent(tag)}`),
  qiaomuSources: (force = false) => api<{ sources: QiaomuSource[] }>(`/api/rss/qiaomu/sources${force ? '?force=1' : ''}`).then((r) => r.sources),
  importOPML: (text: string) =>
    api<{ added: number; skipped: number; errors: string[] }>('/api/rss/opml', { method: 'POST', body: text, headers: { 'Content-Type': 'text/xml' } }),
  settings: () => api<RSSSettings>('/api/rss/settings'),
  saveSettings: (s: RSSSettings) => api<RSSSettings>('/api/rss/settings', { method: 'PUT', body: JSON.stringify(s) }),
}

export interface VideoSubtitleSeg {
  start: number
  end: number
  text: string
}

export interface VideoSummary {
  one_liner: string
  audience: string
  worth_watching: string
  chapters: { time_s: number; time_str: string; title: string; points: string[] }[]
  key_points: string[]
  glossary: { term: string; explain: string }[]
  model?: string
}

export interface VideoSearchItem {
  platform: 'youtube'
  type: 'video' | 'channel'
  id: string
  title: string
  url: string
  feed_url?: string
  thumbnail?: string
  author?: string
  channel_id?: string
  channel_url?: string
  channel_feed?: string
  description?: string
  duration_s?: number
  duration_text?: string
  stats?: string
  published?: string
  subscribed?: boolean
  added?: boolean
}

export interface VideoSearchResult {
  items: VideoSearchItem[]
  errors?: Record<string, string>
}

export interface PodcastSource {
  feed_id?: string
  name: string
  url: string
  language?: string
  episodes?: number
}

export interface PodcastEpisode {
  article_id?: string
  title: string
  url?: string
  audio: string
  image?: string
  duration_s?: number
  published_at?: string
  /** Existing study entry for this episode. */
  study_id?: string
}

export const videoApi = {
  search: (q: string, platform: 'youtube' = 'youtube', type: 'video' | 'channel' = 'video', limit = 14) => {
    const p = new URLSearchParams({ q, platform, type, limit: String(limit) })
    return api<VideoSearchResult>(`/api/rss/video/search?${p.toString()}`)
  },
  paste: (
    url: string,
    title = '',
    meta?: { author?: string; thumbnail?: string; duration_s?: number },
  ) =>
    api<{ article: ArticleDetail }>('/api/rss/video/paste', {
      method: 'POST',
      body: JSON.stringify({
        url,
        title,
        author: meta?.author || '',
        thumbnail: meta?.thumbnail || '',
        duration_s: meta?.duration_s || 0,
      }),
    }),
  subtitles: (articleId: string, force = false) =>
    api<{ status: 'ok' | 'none' | 'error'; lang?: string; error?: string; segments: VideoSubtitleSeg[] }>(
      `/api/rss/articles/${encodeURIComponent(articleId)}/video/subtitles${force ? '?force=1' : ''}`,
    ),
  /** Speech-to-text the media (needs the optional ASR endpoint in AI settings). */
  transcribe: (articleId: string) =>
    api<{ status: 'ok' | 'none' | 'error'; lang?: string; segments: VideoSubtitleSeg[] }>(
      `/api/rss/articles/${encodeURIComponent(articleId)}/video/transcribe`,
      { method: 'POST' },
    ),
  /** Unified 转写学习 entry: a video / audio link, a podcast episode or a 收藏 item. */
  study: (input: {
    url?: string
    title?: string
    author?: string
    image?: string
    duration_s?: number
    page?: string
    article_id?: string
    collect_item_id?: string
  }) => api<{ article: ArticleDetail }>('/api/rss/media/study', { method: 'POST', body: JSON.stringify(input) }),
  /** 转写学习 picker: subscribed podcasts and the built-in podcast catalogue. */
  podcasts: (q = '') =>
    api<{ subscribed: PodcastSource[]; catalog: PodcastSource[] }>(`/api/rss/media/podcasts?q=${encodeURIComponent(q)}`),
  /** Latest episodes with audio of a subscribed feed (feed_id) or a catalogue feed (url). */
  episodes: (src: { feed_id?: string; url?: string }) =>
    api<{ title: string; episodes: PodcastEpisode[] }>(
      `/api/rss/media/episodes?${src.feed_id ? `feed_id=${encodeURIComponent(src.feed_id)}` : `url=${encodeURIComponent(src.url || '')}`}`,
    ),
  /** Cached subtitle translation (segment index → text). */
  translation: (articleId: string, lang: string) =>
    api<{ lang: string; done: boolean; segments: { i: number; text: string }[] }>(
      `/api/rss/articles/${encodeURIComponent(articleId)}/video/translate?lang=${encodeURIComponent(lang)}`,
    ),
  summary: (articleId: string, force = false) =>
    api<VideoSummary>(`/api/rss/articles/${encodeURIComponent(articleId)}/video/summary${force ? '?force=1' : ''}`, { method: 'POST' }),
  ytdlpStatus: () =>
    api<{ local_path: string; resolved: string; version: string; error: string }>('/api/rss/video/ytdlp'),
  saveLocalSettings: (yt_dlp_path: string) =>
    api<{ local_path: string; resolved: string; version: string; error: string }>('/api/rss/video/local-settings', {
      method: 'PUT',
      body: JSON.stringify({ yt_dlp_path }),
    }),
  ytdlpUpdate: () => api<{ ok: boolean; output: string }>('/api/rss/video/ytdlp/update', { method: 'POST' }),
}

export const articleTitle = (a: Pick<Article, 'title' | 'title_zh'>) => a.title_zh || a.title || '(无标题)'
export const feedTitle = (f: Feed) => f.title || f.url

/** Opens an article in the reader (from other modules and the home widget). */
export interface ArticleMarkdown {
  id: string
  title: string
  url: string
  feed_title: string
  version: ReadingVersion
  markdown: string
}

const mdEscape = (s: string) => s.replace(/([[\]])/g, '\\$1')

/** A Markdown blockquote of a passage with a source line, for notes. */
export function quoteMarkdown(text: string, a: { title: string; url: string; feed_title?: string }): string {
  const body = text
    .trim()
    .split(/\n+/)
    .map((l) => '> ' + l.trim())
    .join('\n>\n')
  const src = a.url ? `[${mdEscape(a.title)}](${a.url})` : a.title
  return `${body}\n>\n> —— ${src}${a.feed_title ? ' · ' + a.feed_title : ''}`
}

export function openArticle(id: string, selection = 'all') {
  window.location.hash = `#rss/${selection}/${id}`
}

/** Push feeds (推送源): external programs write articles with a scoped API token. */
export const PUSH_URL_PREFIX = 'push://'
export const pushSlug = (f: Pick<Feed, 'kind' | 'url'>) => (f.kind === 'push' ? f.url.slice(PUSH_URL_PREFIX.length) : '')
export const pushEndpoint = (slug: string) => `${window.location.origin}/api/inbound/v1/feeds/${slug}/items`

export { tokenApi, type APIToken } from './runtime'
