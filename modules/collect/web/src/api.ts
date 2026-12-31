import { api } from './runtime'
import { File as FileIcon, FileText, Film, Link2, Music, Quote, type LucideIcon } from 'lucide-react'

export type CollectKind = 'link' | 'text' | 'video' | 'audio' | 'file'

export interface CollectBlob {
  sha256: string
  name: string
  mime: string
  size: number
  local: boolean
  remote: boolean
  created_at: string
}

export interface CollectNoteLink {
  item_id: string
  note_id: string
  kind: 'derived' | 'embed'
  note_title?: string
  created_at: string
}

export interface CollectItem {
  id: string
  kind: CollectKind
  title: string
  url: string
  url_norm: string
  content: string
  note: string
  source: string
  source_label: string
  meta: Record<string, any>
  file_sha256?: string
  pinned: boolean
  archived: boolean
  tag_ids: string[]
  has_snapshot: boolean
  /** Result of this device's last link check; absent when reachable or never checked. */
  link_status?: 'dead' | 'unknown'
  file?: CollectBlob
  note_links?: CollectNoteLink[]
  created_at: string
  updated_at: string
  /** Set while the item is in the recycle bin. */
  deleted_at?: string
}

export interface CollectTag {
  id: string
  name: string
  color: string
  sort_order: number
  count: number
}

export interface CollectCounts {
  all: number
  pinned: number
  archived: number
  trash: number
  kinds: Record<string, number>
  sources: Record<string, number>
}

export interface CollectLinkCheck {
  state: { running: boolean; total: number; done: number; cancelled: boolean }
  summary: { dead: number; unknown: number; ok: number; checked_at?: string }
}

export interface CollectImportResult {
  total: number
  imported: number
  duplicates: number
  trashed: number
  invalid: number
}

export interface CollectInput {
  kind: CollectKind
  title?: string
  url?: string
  content?: string
  note?: string
  source?: string
  source_label?: string
  meta?: Record<string, any>
  file_sha256?: string
  pinned?: boolean
  tags?: string[]
  tag_ids?: string[]
}

export interface CollectPatch {
  kind?: CollectKind
  title?: string
  url?: string
  content?: string
  note?: string
  source_label?: string
  meta_merge?: Record<string, any>
  pinned?: boolean
  archived?: boolean
  tags?: string[]
  tag_ids?: string[]
  add_tags?: string[]
  remove_tags?: string[]
  file_sha256?: string
}

export interface CollectLocalSettings {
  sync_files: boolean
  sync_file_max_mb: number
  auto_download_max_mb: number
  upload_max_mb: number
  view: 'cards' | 'compact'
  hotkey: string
  daily_review: boolean
  snapshot_images: boolean
}

export interface CollectFilter {
  kind?: string
  tag?: string
  source?: string
  q?: string
  archived?: '' | 'only' | 'all'
  link?: 'dead' | 'unknown'
  no_snapshot?: boolean
  pinned?: boolean
  sort?: 'created' | 'updated' | 'title'
  cursor?: string
  limit?: number
}

export const NOTE_MAX = 500

export const KIND_META: Record<CollectKind, { label: string; icon: LucideIcon }> = {
  link: { label: '链接', icon: Link2 },
  text: { label: '文字', icon: Quote },
  video: { label: '视频', icon: Film },
  audio: { label: '音频', icon: Music },
  file: { label: '文件', icon: FileIcon },
}

export const KINDS: CollectKind[] = ['link', 'text', 'video', 'audio', 'file']

export const SOURCE_LABEL: Record<string, string> = {
  manual: '手动添加',
  rss: '阅读',
  note: '笔记摘抄',
  video: '视频播放器',
  audio: '播客播放条',
  bookmarklet: '书签小工具',
  extension: '浏览器扩展',
  share: '系统分享',
  hot: '热点',
}

export function sourceKey(src: string): string {
  const i = src.indexOf(':')
  return i > 0 ? src.slice(0, i) : src || 'manual'
}

export const fileIcon = (mime?: string): LucideIcon => (mime?.startsWith('text/') || mime === 'application/pdf' ? FileText : FileIcon)

export function blobURL(sha: string, download = false): string {
  return `/api/collect/blobs/${sha}${download ? '?download=1' : ''}`
}

export function hostOf(url: string): string {
  try {
    return new URL(url).hostname.replace(/^www\./, '')
  } catch {
    return ''
  }
}

/** Video platform reference of a URL ("youtube:<id>" / "bilibili:<BV>"), mirrors the backend. */
export function videoRef(raw: string): { platform: 'youtube' | 'bilibili'; id: string } | null {
  let u: URL
  try {
    u = new URL(raw.trim())
  } catch {
    return null
  }
  const host = u.hostname.replace(/^www\./, '').replace(/^m\./, '')
  if (host === 'youtu.be') {
    const id = u.pathname.split('/')[1] || ''
    return /^[A-Za-z0-9_-]{11}$/.test(id) ? { platform: 'youtube', id } : null
  }
  if (host === 'youtube.com' || host === 'music.youtube.com' || host === 'youtube-nocookie.com') {
    const v = u.searchParams.get('v') || ''
    if (/^[A-Za-z0-9_-]{11}$/.test(v)) return { platform: 'youtube', id: v }
    const parts = u.pathname.split('/').filter(Boolean)
    if (parts.length >= 2 && ['shorts', 'embed', 'live'].includes(parts[0]) && /^[A-Za-z0-9_-]{11}$/.test(parts[1])) return { platform: 'youtube', id: parts[1] }
    return null
  }
  if (host === 'bilibili.com' || host.endsWith('.bilibili.com') || host === 'b23.tv') {
    const m = /(BV[0-9A-Za-z]{10})/.exec(u.pathname)
    return m ? { platform: 'bilibili', id: m[1] } : null
  }
  return null
}

export function isURL(s: string): boolean {
  return /^https?:\/\/\S+$/i.test(s.trim())
}

/** Default kind for pasted content: platform video / audio file / link / text. */
export function detectKind(text: string): CollectKind {
  const t = text.trim()
  if (!isURL(t)) return 'text'
  if (videoRef(t)) return 'video'
  try {
    const p = new URL(t).pathname
    if (/\.(mp3|m4a|aac|ogg|opus|wav|flac)$/i.test(p)) return 'audio'
    if (/\.(mp4|webm|mov|m4v|mkv)$/i.test(p)) return 'video'
  } catch {
    /* ignore */
  }
  return 'link'
}

export function kindForFile(f: { type: string }): CollectKind {
  if (f.type.startsWith('audio/')) return 'audio'
  if (f.type.startsWith('video/')) return 'video'
  return 'file'
}

export function itemTitle(it: Pick<CollectItem, 'title' | 'url' | 'content' | 'file'>): string {
  return it.title || it.file?.name || it.url || it.content.slice(0, 60) || '未命名收藏'
}

export function fmtDate(iso: string): string {
  const d = new Date(iso)
  if (Number.isNaN(d.getTime())) return ''
  const now = new Date()
  const sameYear = d.getFullYear() === now.getFullYear()
  return d.toLocaleDateString('zh-CN', sameYear ? { month: 'numeric', day: 'numeric' } : { year: 'numeric', month: 'numeric', day: 'numeric' })
}

function qs(f: CollectFilter): string {
  const p = new URLSearchParams()
  if (f.kind) p.set('kind', f.kind)
  if (f.tag) p.set('tag', f.tag)
  if (f.source) p.set('source', f.source)
  if (f.q) p.set('q', f.q)
  if (f.archived) p.set('archived', f.archived)
  if (f.pinned) p.set('pinned', '1')
  if (f.link) p.set('link', f.link)
  if (f.no_snapshot) p.set('no_snapshot', '1')
  if (f.sort) p.set('sort', f.sort)
  if (f.cursor) p.set('cursor', f.cursor)
  if (f.limit) p.set('limit', String(f.limit))
  const s = p.toString()
  return s ? '?' + s : ''
}

const J = (body: unknown) => ({ body: JSON.stringify(body) })

export const collectApi = {
  list: (f: CollectFilter, signal?: AbortSignal) => api<{ items: CollectItem[]; next: string }>(`/api/collect/items${qs(f)}`, { signal }),
  get: (id: string) => api<CollectItem>(`/api/collect/items/${encodeURIComponent(id)}`),
  create: (input: CollectInput & { snapshot?: boolean; fetch_meta?: boolean; allow_dup?: boolean; remove_later?: boolean }) =>
    /** snapshot_error: the item was saved but its page body was not. */
    api<{ item: CollectItem; existed: boolean; snapshot_error?: string }>('/api/collect/items', { method: 'POST', timeoutMs: 45_000, ...J(input) }),
  update: (id: string, p: CollectPatch) => api<CollectItem>(`/api/collect/items/${encodeURIComponent(id)}`, { method: 'PATCH', ...J(p) }),
  /** Moves the item to the recycle bin. */
  remove: (id: string) => api(`/api/collect/items/${encodeURIComponent(id)}`, { method: 'DELETE' }),
  restore: (id: string) => api<CollectItem>(`/api/collect/items/${encodeURIComponent(id)}/restore`, { method: 'POST' }),
  trash: (f: { q?: string; cursor?: string }) => api<{ items: CollectItem[]; next: string; retention_days: number }>(`/api/collect/trash${qs(f)}`),
  purge: (id: string) => api(`/api/collect/trash/${encodeURIComponent(id)}`, { method: 'DELETE' }),
  linkCheck: () => api<CollectLinkCheck>('/api/collect/link-check'),
  startLinkCheck: () => api<CollectLinkCheck>('/api/collect/link-check', { method: 'POST' }),
  cancelLinkCheck: () => api<CollectLinkCheck>('/api/collect/link-check', { method: 'DELETE' }),
  /** Reads a browser bookmark file; preview only counts. */
  importBookmarks: (file: File, o: { preview?: boolean; folders?: boolean }) =>
    api<{ result: CollectImportResult; folders: { name: string; count: number }[] }>(`/api/collect/import?preview=${o.preview ? 1 : 0}&folders=${o.folders ? 1 : 0}`, {
      method: 'POST',
      body: file,
      headers: { 'Content-Type': 'text/html' },
    }),
  emptyTrash: () => api<{ purged: number }>('/api/collect/trash', { method: 'DELETE' }),
  batch: (b: { ids: string[]; op: string; tags?: string[]; tag_ids?: string[] }) => api<{ changed: number }>('/api/collect/items/batch', { method: 'POST', ...J(b) }),
  /** Local RSS article an rss:* item was collected from (404 when this device does not have it). */
  rssArticle: (id: string) => api<{ article_id: string }>(`/api/collect/items/${encodeURIComponent(id)}/rss-article`),
  mergeInto: (id: string, target: string) => api<CollectItem>(`/api/collect/items/${encodeURIComponent(id)}/merge`, { method: 'POST', ...J({ target }) }),
  refreshMeta: (id: string) => api<CollectItem>(`/api/collect/items/${encodeURIComponent(id)}/refresh-meta`, { method: 'POST' }),
  snapshot: (id: string) => api<{ html: string }>(`/api/collect/items/${encodeURIComponent(id)}/snapshot`),
  saveSnapshot: (id: string) => api<CollectItem>(`/api/collect/items/${encodeURIComponent(id)}/snapshot`, { method: 'POST', timeoutMs: 40_000 }),
  deleteSnapshot: (id: string) => api(`/api/collect/items/${encodeURIComponent(id)}/snapshot`, { method: 'DELETE' }),
  toNote: (id: string, parentId = '') =>
    api<{ note: { id: string; title: string } }>(`/api/collect/items/${encodeURIComponent(id)}/to-note`, { method: 'POST', ...J({ parent_id: parentId }) }),
  /** Gathers every highlight / excerpt saved for one page into a reading note. */
  synthesizeNote: (url: string, parentId = '') =>
    api<{ note: { id: string; title: string }; count: number }>('/api/collect/synthesize-note', { method: 'POST', ...J({ url, parent_id: parentId }) }),
  counts: () => api<CollectCounts>('/api/collect/counts'),
  review: (shuffle = false, exclude = '', signal?: AbortSignal) =>
    api<{ item: CollectItem | null }>(`/api/collect/review${shuffle ? `?shuffle=1&exclude=${encodeURIComponent(exclude)}` : ''}`, { signal }),
  lookupURL: (url: string) => api<{ items: CollectItem[] }>(`/api/collect/lookup?url=${encodeURIComponent(url)}`),
  lookupSources: (sources: string[]) => api<{ found: Record<string, string> }>('/api/collect/lookup', { method: 'POST', ...J({ sources }) }),
  lookupRSS: (ids: string[]) => api<{ found: Record<string, string> }>('/api/collect/lookup/rss', { method: 'POST', ...J({ article_ids: ids }) }),
  fromRSS: (articleId: string, body: { note?: string; tags?: string[]; remove_later?: boolean } = {}) =>
    api<{ item: CollectItem; existed: boolean }>(`/api/collect/from-rss/${encodeURIComponent(articleId)}`, { method: 'POST', ...J(body) }),
  fromRSSExcerpt: (articleId: string, body: { content: string; note?: string; tags?: string[] }) =>
    api<{ item: CollectItem; existed: boolean }>(`/api/collect/from-rss/${encodeURIComponent(articleId)}/excerpt`, { method: 'POST', ...J(body) }),
  tags: () => api<CollectTag[]>('/api/collect/tags'),
  createTag: (name: string, color = '') => api<CollectTag>('/api/collect/tags', { method: 'POST', ...J({ name, color }) }),
  updateTag: (id: string, p: { name?: string; color?: string }) => api<CollectTag>(`/api/collect/tags/${encodeURIComponent(id)}`, { method: 'PATCH', ...J(p) }),
  deleteTag: (id: string) => api(`/api/collect/tags/${encodeURIComponent(id)}`, { method: 'DELETE' }),
  mergeTag: (id: string, into: string) => api<CollectTag>(`/api/collect/tags/${encodeURIComponent(id)}/merge`, { method: 'POST', ...J({ into }) }),
  reorderTags: (ids: string[]) => api('/api/collect/tags/order', { method: 'PUT', ...J({ ids }) }),
  fetchMeta: (url: string) =>
    api<{ kind: CollectKind; title?: string; meta?: Record<string, any>; duplicates: CollectItem[]; error?: string }>('/api/collect/fetch-meta', {
      method: 'POST',
      ...J({ url }),
      timeoutMs: 20_000,
    }),
  settings: (signal?: AbortSignal) =>
    api<{ settings: CollectLocalSettings; sync_available: boolean; sync_unavailable_reason: string }>('/api/collect/settings', { signal }),
  saveSettings: (s: CollectLocalSettings) =>
    api<{ settings: CollectLocalSettings; sync_available: boolean; sync_unavailable_reason: string }>('/api/collect/settings', { method: 'PUT', ...J(s) }),
  filesStatus: () => api<{ local: number; local_bytes: number; remote: number; metadata_only: number }>('/api/collect/files/status'),
  pullBlob: (sha: string) => api<CollectBlob>(`/api/collect/blobs/${sha}/pull`, { method: 'POST', timeoutMs: 0 }),
  upload: (file: File) => {
    const fd = new FormData()
    fd.append('file', file, file.name)
    return api<{ blob: CollectBlob; kind: CollectKind }>('/api/collect/blobs', { method: 'POST', body: fd })
  },
}

// ---------------------------------------------------------------- global events

/** Quick collect request (hotkey, bookmarklet, share target, other modules). */
export interface QuickCollectRequest {
  url?: string
  title?: string
  text?: string
  kind?: CollectKind
  source?: string
  source_label?: string
  meta?: Record<string, any>
  files?: File[]
  /** Close the window after saving (bookmarklet popup). */
  popup?: boolean
  /** Files parked by the service worker's share target (cache key stamp). */
  shareStamp?: string
}

export const QUICK_COLLECT_EVENT = 'dashbord:collect-quick'
export const EDIT_COLLECT_EVENT = 'dashbord:collect-edit'

export function openQuickCollect(req: QuickCollectRequest = {}) {
  window.dispatchEvent(new CustomEvent<QuickCollectRequest>(QUICK_COLLECT_EVENT, { detail: req }))
}

export function openCollectItem(id: string) {
  window.dispatchEvent(new CustomEvent<string>(EDIT_COLLECT_EVENT, { detail: id }))
}

/** Whether an item was collected from the 阅读 module (it can be opened in the reader). */
export const isRSSItem = (it: Pick<CollectItem, 'source'>) => sourceKey(it.source) === 'rss' && it.source.length > 4

const rssArticleCache = new Map<string, string | null>()

/** Resolves the local article of an rss:* item (null when this device does not have it). */
export async function resolveRSSArticle(it: Pick<CollectItem, 'id' | 'source'>): Promise<string | null> {
  if (!isRSSItem(it)) return null
  const hit = rssArticleCache.get(it.id)
  if (hit) return hit
  try {
    const r = await collectApi.rssArticle(it.id)
    rssArticleCache.set(it.id, r.article_id)
    return r.article_id
  } catch {
    // Not cached: the article may arrive later (feed refresh / sync).
    return null
  }
}

/** Opens a local RSS article in the 阅读 module, under its 收藏 view. */
export function openRSSArticle(articleId: string) {
  window.location.hash = `#rss/starred/${articleId}`
}

/** Parses "mod+shift+s" style hotkeys. */
export function matchHotkey(e: KeyboardEvent, spec: string): boolean {
  const parts = spec.toLowerCase().split('+').map((s) => s.trim()).filter(Boolean)
  if (!parts.length) return false
  const key = parts[parts.length - 1]
  const mods = new Set(parts.slice(0, -1))
  const isMac = /mac|iphone|ipad/i.test(navigator.platform || navigator.userAgent)
  const wantMeta = mods.has('meta') || mods.has('cmd') || (mods.has('mod') && isMac)
  const wantCtrl = mods.has('ctrl') || (mods.has('mod') && !isMac)
  if (e.metaKey !== wantMeta || e.ctrlKey !== wantCtrl) return false
  if (e.shiftKey !== mods.has('shift') || e.altKey !== mods.has('alt')) return false
  const code = e.code.toLowerCase()
  return e.key.toLowerCase() === key || code === 'key' + key || code === 'digit' + key
}

export function hotkeyLabel(spec: string): string {
  const isMac = /mac|iphone|ipad/i.test(navigator.platform || navigator.userAgent)
  return spec
    .split('+')
    .map((p) => {
      const s = p.trim().toLowerCase()
      if (s === 'mod') return isMac ? '⌘' : 'Ctrl'
      if (s === 'shift') return isMac ? '⇧' : 'Shift'
      if (s === 'alt') return isMac ? '⌥' : 'Alt'
      if (s === 'ctrl') return 'Ctrl'
      if (s === 'meta' || s === 'cmd') return '⌘'
      return s.toUpperCase()
    })
    .join(isMac ? '' : '+')
}

/** Parses "#collect/new?url=…&title=…&text=…" (bookmarklet / share target) into a request. */
export function parseNewHash(hash: string): QuickCollectRequest | null {
  const m = /^#\/?collect\/new(?:\?(.*))?$/.exec(hash)
  if (!m) return null
  const p = new URLSearchParams(m[1] || '')
  const req: QuickCollectRequest = {}
  const url = p.get('url') || ''
  const title = p.get('title') || ''
  const text = p.get('text') || ''
  if (url) req.url = url
  if (title) req.title = title
  if (text) req.text = text
  if (p.get('popup') === '1') req.popup = true
  if (p.get('source')) req.source = p.get('source') || undefined
  if (p.get('files')) req.shareStamp = p.get('files') || undefined
  // Share sheets often put the URL inside "text".
  if (!req.url && text && /https?:\/\/\S+/.test(text)) {
    const u = /https?:\/\/\S+/.exec(text)![0]
    req.url = u
    const rest = text.replace(u, '').trim()
    req.text = rest || undefined
  }
  return req
}

/** Takes the files the share target parked in the service worker cache (removing them). */
export async function takeSharedFiles(stamp: string): Promise<File[]> {
  if (!('caches' in window)) return []
  const cache = await caches.open('dashbord-share-v1')
  const out: File[] = []
  for (const req of await cache.keys()) {
    const path = new URL(req.url).pathname
    if (!path.startsWith('/__share/')) continue
    if (path.startsWith(`/__share/${stamp}/`)) {
      const res = await cache.match(req)
      if (res) {
        const name = decodeURIComponent(res.headers.get('X-File-Name') || 'file')
        out.push(new File([await res.blob()], name, { type: res.headers.get('Content-Type') || '' }))
      }
    }
    await cache.delete(req) // also drops stale shares that were never opened
  }
  return out
}

/** Bookmarklet source: opens the quick collect form in a small window. */
export function bookmarkletCode(origin: string): string {
  const js = `(function(){var d=document,s=String(window.getSelection?window.getSelection():'').trim().slice(0,4000),u='${origin}/#collect/new?popup=1&source=bookmarklet&url='+encodeURIComponent(location.href)+'&title='+encodeURIComponent(d.title)+(s?'&text='+encodeURIComponent(s):'');window.open(u,'dashbord-collect','width=560,height=680')})()`
  return 'javascript:' + encodeURIComponent(js)
}

// ---------------------------------------------------------------- lookup cache (buttons elsewhere)

type Listener = () => void
const sourceCache = new Map<string, string | null>()
const rssCache = new Map<string, string | null>()
const listeners = new Set<Listener>()
let pendingSources = new Set<string>()
let pendingRSS = new Set<string>()
let flushTimer: ReturnType<typeof setTimeout> | null = null

function notifyAll() {
  for (const l of listeners) l()
}

function flush() {
  flushTimer = null
  const srcs = Array.from(pendingSources)
  const arts = Array.from(pendingRSS)
  pendingSources = new Set()
  pendingRSS = new Set()
  if (srcs.length)
    collectApi.lookupSources(srcs).then(
      (r) => {
        for (const s of srcs) sourceCache.set(s, r.found[s] || null)
        notifyAll()
      },
      () => {},
    )
  if (arts.length)
    collectApi.lookupRSS(arts).then(
      (r) => {
        for (const a of arts) rssCache.set(a, r.found[a] || null)
        notifyAll()
      },
      () => {},
    )
}

function schedule() {
  if (!flushTimer) flushTimer = setTimeout(flush, 30)
}

export const collectLookup = {
  subscribe(l: Listener) {
    listeners.add(l)
    return () => listeners.delete(l)
  },
  source(src: string): string | null | undefined {
    if (!sourceCache.has(src)) {
      pendingSources.add(src)
      schedule()
      return undefined
    }
    return sourceCache.get(src)
  },
  rss(articleId: string): string | null | undefined {
    if (!rssCache.has(articleId)) {
      pendingRSS.add(articleId)
      schedule()
      return undefined
    }
    return rssCache.get(articleId)
  },
  setSource(src: string, id: string | null) {
    sourceCache.set(src, id)
    notifyAll()
  },
  setRSS(articleId: string, id: string | null) {
    rssCache.set(articleId, id)
    notifyAll()
  },
  /** Drop everything (collect.changed): buttons re-query lazily. */
  invalidate() {
    sourceCache.clear()
    rssCache.clear()
    notifyAll()
  },
}
