import { api } from '../../api'

export interface Note {
  id: string
  parent_id: string
  title: string
  icon: string
  /** Markdown; empty in list responses. */
  content: string
  pinned: boolean
  sort_order: number
  ai_exclude?: boolean
  /** Plain text even when the note is locked. */
  tags?: string[]
  /** Password-protected: content is sealed and only returned after unlocking. */
  locked: boolean
  /** The content in this response was decrypted for this tab's unlock session. */
  unlocked?: boolean
  excerpt?: string
  deleted_at?: string
  trash_batch?: string
  trash_device?: string
  revision_count?: number
  large_change?: LargeChangeAlert
  created_at: string
  updated_at: string
}

export interface LargeChangeAlert {
  revision_id: string
  kind: string
  label: string
  prev_size: number
  cur_size: number
  at: string
}

export interface TrashBatch {
  batch_id: string
  root_note_id: string
  title: string
  icon: string
  count: number
  deleted_at: string
  device: string
  days_left: number
  modified_after_delete: boolean
  notes: Note[]
}

export interface NoteRevision {
  id: string
  note_id: string
  title: string
  icon: string
  hash: string
  kind: 'session' | 'external' | 'sync' | 'restore' | 'manual' | string
  label: string
  size: number
  locked: boolean
  created_at: string
}

export interface NoteRevisionDetail extends NoteRevision {
  content?: string
  sealed_b64?: string
}

export interface NotePatch {
  title?: string
  icon?: string
  content?: string
  pinned?: boolean
  parent_id?: string
  ai_exclude?: boolean
  tags?: string[]
}

/** A patch naming the version it was made on (see save.ts). */
export interface GuardedPatch extends NotePatch {
  base_updated_at?: string
  /** "snapshot": overwrite a newer version after keeping it in the history. */
  on_conflict?: 'snapshot'
}

/** A note linking to another one. */
export interface NoteBacklink {
  id: string
  title: string
  icon: string
  context: string
  updated_at: string
}

export interface NoteLink {
  source: string
  target: string
}

export type PublishFormat = 'md' | 'html'

export interface PublishTarget {
  id: string
  note_id: string
  host_id: string
  host_name: string
  remote_path: string
  format: PublishFormat
  last_published_at?: string
  last_error?: string
  created_at: string
}

export interface PublishResult {
  target_id: string
  host_name: string
  path: string
  ok: boolean
  error?: string
}

// ---------------------------------------------------------------- unlock sessions

/** Unlock tokens live in sessionStorage: per browser tab, gone when the tab closes. */
const TOKEN_KEY = (id: string) => `dashbord_note_unlock:${id}`

export function unlockToken(id: string): string {
  try {
    return sessionStorage.getItem(TOKEN_KEY(id)) || ''
  } catch {
    return ''
  }
}

export function setUnlockToken(id: string, token: string) {
  try {
    if (token) sessionStorage.setItem(TOKEN_KEY(id), token)
    else sessionStorage.removeItem(TOKEN_KEY(id))
  } catch {
    // private mode: the note simply asks again
  }
}

export function clearUnlockTokenValue(token: string) {
  if (!token) return
  try {
    for (let i = sessionStorage.length - 1; i >= 0; i--) {
      const k = sessionStorage.key(i)
      if (k?.startsWith('dashbord_note_unlock:') && sessionStorage.getItem(k) === token) {
        sessionStorage.removeItem(k)
      }
    }
  } catch {
    // ignore
  }
}

/** Headers carrying this tab's unlock session for a note (empty when there is none). */
export function unlockHeaders(id: string): Record<string, string> {
  const t = unlockToken(id)
  return t ? { 'X-Note-Unlock': t } : {}
}

/** True when an API error means the note must be unlocked (again). */
export const isLockedError = (e: unknown) => (e as { status?: number })?.status === 423

interface Unlocked {
  token: string
  note: Note
  note_ids?: string[]
}

const post = <T,>(id: string, path: string, body?: unknown) =>
  api<T>(`/api/notes/${id}/${path}`, { method: 'POST', headers: unlockHeaders(id), body: body === undefined ? undefined : JSON.stringify(body) })

const keep = (id: string) => (r: Unlocked) => {
  const ids = r.note_ids?.length ? r.note_ids : [id]
  for (const nid of ids) setUnlockToken(nid, r.token)
  return r.note
}

export const lockApi = {
  /** Sets a password (and cascades to unlocked descendants); they stay unlocked in this tab. */
  lock: (id: string, password: string) => post<Unlocked>(id, 'lock', { password }).then(keep(id)),
  unlock: (id: string, password: string) => post<Unlocked>(id, 'unlock', { password }).then(keep(id)),
  change: (id: string, password: string, newPassword: string) => post<Unlocked>(id, 'password', { password, new_password: newPassword }).then(keep(id)),
  remove: (id: string, password: string) => {
    const prev = unlockToken(id)
    return post<Note>(id, 'lock/remove', { password }).then((n) => {
      setUnlockToken(id, '')
      clearUnlockTokenValue(prev)
      return n
    })
  },
  relock: (id: string) => {
    const prev = unlockToken(id)
    return post(id, 'relock').finally(() => {
      setUnlockToken(id, '')
      clearUnlockTokenValue(prev)
    })
  },
  touch: (id: string) => post(id, 'touch'),
}

export const notesApi = {
  /** Opens (creating when missing) the daily note for date, YYYY-MM-DD in local time. */
  openDaily: (date: string) => api<{ note_id: string; date: string }>('/api/notes/daily/open', { method: 'POST', body: JSON.stringify({ date }) }),
  list: (q = '') => api<{ notes: Note[] }>(`/api/notes${q ? `?q=${encodeURIComponent(q)}` : ''}`).then((r) => r.notes),
  get: (id: string) => api<Note>(`/api/notes/${id}`, { headers: unlockHeaders(id) }),
  setAIExclude: (id: string, exclude: boolean) =>
    api<{ note: Note; purged_digests: number }>(`/api/notes/${id}/ai-exclude`, {
      method: 'PATCH',
      body: JSON.stringify({ exclude }),
    }),
  create: (n: Partial<Note>) => {
    const parentTok = n.parent_id ? unlockToken(n.parent_id) : ''
    const headers: Record<string, string> = parentTok ? { 'X-Note-Unlock': parentTok } : {}
    return api<Note>('/api/notes', { method: 'POST', headers, body: JSON.stringify(n) }).then((created) => {
      if (created.locked && created.unlocked && parentTok) setUnlockToken(created.id, parentTok)
      return created
    })
  },
  update: (id: string, p: GuardedPatch) => {
    const headers: Record<string, string> = { ...unlockHeaders(id) }
    const parentTok = p.parent_id ? unlockToken(p.parent_id) : ''
    if (parentTok) headers['X-Note-Parent-Unlock'] = parentTok
    return api<Note & { conflict_revision_id?: string }>(`/api/notes/${id}`, { method: 'PUT', headers, body: JSON.stringify(p) }).then((updated) => {
      if (updated.locked && updated.unlocked && parentTok && !unlockToken(id)) setUnlockToken(id, parentTok)
      return updated
    })
  },
  /** Puts a page under parentId, right before the sibling beforeId ('' = last). `subtree` lists the page and its descendants. */
  move: (id: string, parentId: string, beforeId: string, subtree: string[]) => {
    const headers: Record<string, string> = { ...unlockHeaders(id) }
    const parentTok = parentId ? unlockToken(parentId) : ''
    if (parentTok) headers['X-Note-Parent-Unlock'] = parentTok
    return api<Note>(`/api/notes/${id}/move`, { method: 'POST', headers, body: JSON.stringify({ parent_id: parentId, before_id: beforeId }) }).then((n) => {
      // Pages moved under a locked page were sealed with its password: this tab can keep reading them.
      if (parentTok) for (const nid of subtree) if (!unlockToken(nid)) setUnlockToken(nid, parentTok)
      return n
    })
  },
  remove: (id: string) => api<{ ok: boolean; deleted: number; batch_id: string; published_targets?: number }>(`/api/notes/${id}`, { method: 'DELETE' }),
  /** Adds Markdown to the end of a note (locked notes need this tab's unlock session). */
  append: (id: string, markdown: string) => api<Note>(`/api/notes/${id}/append`, { method: 'POST', headers: unlockHeaders(id), body: JSON.stringify({ markdown }) }),
  graph: () => api<{ links: NoteLink[] }>('/api/notes/graph').then((r) => r.links),
  backlinks: (id: string) => api<{ backlinks: NoteBacklink[] }>(`/api/notes/${id}/backlinks`).then((r) => r.backlinks),
  targets: (id: string) => api<{ targets: PublishTarget[] }>(`/api/notes/${id}/targets`).then((r) => r.targets),
  addTarget: (id: string, t: { host_id: string; remote_path: string; format: PublishFormat }) =>
    api<PublishTarget>(`/api/notes/${id}/targets`, {
      method: 'POST',
      body: JSON.stringify(t),
    }),
  removeTarget: (id: string, tid: string) => api(`/api/notes/${id}/targets/${tid}`, { method: 'DELETE' }),
  publish: (id: string, targetIds?: string[], mermaidSvgs?: Record<string, string>) =>
    api<{ results: PublishResult[] }>(`/api/notes/${id}/publish`, {
      method: 'POST',
      headers: unlockHeaders(id),
      body: JSON.stringify({
        target_ids: targetIds || [],
        ...(mermaidSvgs && Object.keys(mermaidSvgs).length ? { mermaid_svgs: mermaidSvgs } : {}),
      }),
    }).then((r) => r.results),
  /** Opens the rendered page in a new tab (fetched with the unlock session for locked notes). */
  openRendered: async (id: string) => {
    const win = window.open('', '_blank')
    const res = await fetch(`/api/notes/${id}/render`, { headers: unlockHeaders(id) })
    if (!res.ok) {
      win?.close()
      throw new Error(res.status === 423 ? '笔记已锁定，请先解锁' : `HTTP ${res.status}`)
    }
    const url = URL.createObjectURL(new Blob([await res.text()], { type: 'text/html' }))
    if (win) win.location.href = url
    setTimeout(() => URL.revokeObjectURL(url), 60_000)
  },
}

export function noteTitle(n: Pick<Note, 'title'> | null | undefined): string {
  return n?.title?.trim() || '无标题'
}

/** Opens a note in the notes module. */
export function openNote(id: string) {
  window.location.hash = `#notes/${id}`
}

// ---------------------------------------------------------------- settings & images

export type ImageStoreType = 'local' | 's3' | 'asset_source'

export interface ImageStore {
  type: ImageStoreType
  /** Weak cross-module reference to asset_sources.id when type === 'asset_source'. */
  asset_source_id?: string
  provider: string
  endpoint: string
  region: string
  bucket: string
  access_key: string
  /** Write-only: empty keeps the saved secret. */
  secret_key?: string
  prefix: string
  public_base: string
  path_style: boolean
  public_acl: boolean
}

export interface NotesSettings {
  theme: string
  code_theme: string
  width: 'normal' | 'wide'
  /** Daily notes parent page title ('' = 每日笔记). */
  daily_folder_title?: string
  /** Flash-note template appended to the daily note ('' = built-in). */
  clip_template?: string
  image_store: ImageStore
  has_secret?: boolean
}

export const DEFAULT_SETTINGS: NotesSettings = {
  theme: 'default',
  code_theme: 'github',
  width: 'normal',
  image_store: {
    type: 'local',
    provider: '',
    endpoint: '',
    region: '',
    bucket: '',
    access_key: '',
    prefix: 'notes/{yyyy}/{mm}/',
    public_base: '',
    path_style: false,
    public_acl: false,
  },
}

export const settingsApi = {
  get: () => api<NotesSettings>('/api/notes/settings'),
  save: (s: NotesSettings) =>
    api<NotesSettings>('/api/notes/settings', {
      method: 'PUT',
      body: JSON.stringify(s),
    }),
  testStore: (s: ImageStore) => api<{ ok: boolean; url: string; warning?: string }>('/api/notes/settings/test-store', { method: 'POST', body: JSON.stringify(s) }),
}

/** Uploads an image with the configured image store and returns the URL to embed. */
export async function uploadImage(file: Blob): Promise<string> {
  const fd = new FormData()
  fd.append('file', file)
  const r = await api<{ url: string }>('/api/notes/assets', {
    method: 'POST',
    body: fd,
  })
  return r.url
}

export interface UploadedAttachment {
  url: string
  name: string
  size: number
  mime: string
  kind: 'image' | 'audio' | 'file'
}

/** Uploads a file or voice/audio recording (up to 100 MB) to the configured note storage backend. */
export async function uploadAttachment(file: Blob, opts?: { filename?: string; kind?: 'audio' | 'file' }): Promise<UploadedAttachment> {
  const fd = new FormData()
  const fallbackName = opts?.filename || (file instanceof File ? file.name : '') || (opts?.kind === 'audio' ? 'voice.webm' : 'attachment')
  fd.append('file', file, fallbackName)
  if (opts?.filename) fd.append('filename', opts.filename)
  if (opts?.kind) fd.append('kind', opts.kind)
  return api<UploadedAttachment>('/api/notes/files', {
    method: 'POST',
    body: fd,
  })
}

export function formatFileSize(bytes?: number): string {
  if (!bytes || !Number.isFinite(bytes) || bytes <= 0) return ''
  if (bytes < 1024) return `${Math.round(bytes)} B`
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`
  if (bytes < 1024 * 1024 * 1024) return `${(bytes / 1024 / 1024).toFixed(2)} MB`
  return `${(bytes / 1024 / 1024 / 1024).toFixed(2)} GB`
}

export function formatDuration(seconds?: number): string {
  if (!seconds || !Number.isFinite(seconds) || seconds <= 0) return ''
  const total = Math.max(0, Math.round(seconds))
  const m = Math.floor(total / 60)
  const s = total % 60
  return `${String(m).padStart(2, '0')}:${String(s).padStart(2, '0')}`
}

/** Returns a download URL (forces attachment Content-Disposition for panel-hosted local assets). */
export function attachmentDownloadUrl(url: string, name?: string): string {
  if (url.startsWith('/api/notes/assets/')) {
    const params = new URLSearchParams({ download: '1' })
    if (name) params.set('filename', name)
    return `${url}?${params.toString()}`
  }
  return url
}

/** Returns an inline preview URL with a friendly filename hint for panel-hosted local assets. */
export function attachmentInlineUrl(url: string, name?: string): string {
  if (url.startsWith('/api/notes/assets/') && name) {
    const params = new URLSearchParams({ filename: name })
    return `${url}?${params.toString()}`
  }
  return url
}

export const trashApi = {
  list: () => api<{ batches: TrashBatch[]; count: number }>('/api/notes/trash'),
  restore: (batch: string) => api<{ ok: boolean; restored: number }>(`/api/notes/trash/${encodeURIComponent(batch)}/restore`, { method: 'POST' }),
  purge: (batch: string) => api<{ ok: boolean; purged: number }>(`/api/notes/trash/${encodeURIComponent(batch)}`, { method: 'DELETE' }),
  empty: () => api<{ ok: boolean; purged: number }>('/api/notes/trash', { method: 'DELETE' }),
}

export const revisionsApi = {
  list: (noteId: string) => api<{ revisions: NoteRevision[] }>(`/api/notes/${noteId}/revisions`).then((r) => r.revisions),
  get: (noteId: string, rid: string) => api<NoteRevisionDetail>(`/api/notes/${noteId}/revisions/${rid}`, { headers: unlockHeaders(noteId) }),
  create: (noteId: string, label: string) =>
    api<NoteRevision>(`/api/notes/${noteId}/revisions`, { method: 'POST', headers: unlockHeaders(noteId), body: JSON.stringify({ label }) }),
  restore: (noteId: string, rid: string) =>
    api<Note>(`/api/notes/${noteId}/revisions/${rid}/restore`, { method: 'POST', headers: unlockHeaders(noteId) }),
  stats: () => api<{ count: number; bytes: number }>('/api/notes/revisions/stats'),
  clear: (all = false) => api<{ ok: boolean; deleted: number }>(`/api/notes/revisions${all ? '?all=1' : ''}`, { method: 'DELETE' }),
}

export interface ImportResult {
  created: number
  attachments: number
  root_ids: string[]
  skipped: { path: string; reason: string }[]
  skipped_total: number
}

export const transferApi = {
  exportUrl: (root = '') => `/api/notes/export${root ? `?root=${encodeURIComponent(root)}` : ''}`,
  import: (files: File[], parentId: string) => {
    const fd = new FormData()
    fd.append('parent_id', parentId)
    for (const f of files) {
      fd.append('files', f, f.name)
      fd.append('paths', f.webkitRelativePath || f.name)
    }
    return api<ImportResult>('/api/notes/import', { method: 'POST', body: fd })
  },
}

/** Downloads a zip of all pages, or of one with its sub-pages; problems are reported instead of saved as a file. */
export async function downloadExport(root = ''): Promise<void> {
  const res = await fetch(transferApi.exportUrl(root))
  if (!res.ok) throw new Error((await res.json().catch(() => null))?.error || `HTTP ${res.status}`)
  const name = /filename\*=utf-8''([^;]+)/i.exec(res.headers.get('Content-Disposition') || '')?.[1]
  const url = URL.createObjectURL(await res.blob())
  const a = document.createElement('a')
  a.href = url
  a.download = name ? decodeURIComponent(name) : '笔记.zip'
  a.click()
  setTimeout(() => URL.revokeObjectURL(url), 10_000)
}

export interface AssetFile {
  name: string
  size: number
  mod_time: string
}

export interface CleanupReport {
  unused: AssetFile[]
  unused_bytes: number
  total: number
  total_bytes: number
  quarantined: AssetFile[]
  blocked: { id: string; title: string; revisions_only: boolean }[]
  keep_days: number
}

export const cleanupApi = {
  scan: () => api<CleanupReport>('/api/notes/assets-cleanup'),
  clean: () => api<{ moved: number; bytes: number }>('/api/notes/assets-cleanup', { method: 'POST' }),
  restore: () => api<{ restored: number }>('/api/notes/assets-cleanup/restore', { method: 'POST' }),
}

export function formatLocalDateTime(iso?: string): string {
  if (!iso) return ''
  const d = new Date(iso)
  if (Number.isNaN(d.getTime())) return iso
  const pad = (n: number) => String(n).padStart(2, '0')
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())}`
}

export function formatFullDateTime(iso?: string): string {
  if (!iso) return ''
  const d = new Date(iso)
  if (Number.isNaN(d.getTime())) return iso
  return d.toLocaleString('zh-CN', { hour12: false })
}
