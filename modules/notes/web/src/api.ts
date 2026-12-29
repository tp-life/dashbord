import { api } from './runtime'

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
  /** Optional multi-device real-time sync for note revisions (off by default). */
  sync_revisions?: boolean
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

export interface NoteMatchLocation {
  paragraph_index: number
  snippet: string
  offset: number
  length: number
}

export interface NoteQueryHit {
  id: string
  parent_id?: string
  path?: string[]
  title: string
  icon?: string
  tags?: string[]
  locked: boolean
  pinned: boolean
  snippet: string
  match_count: number
  matches?: NoteMatchLocation[]
  score: number
  updated_at: string
}

export interface NoteQueryRes {
  hits: NoteQueryHit[]
  total_notes: number
  total_matches: number
  has_more: boolean
  next_offset?: number
  fts_available: boolean
  parse_errors?: string[]
}

export interface BatchReplacePreviewItem {
  note_id: string
  title: string
  base_updated_at: string
  match_count: number
  before_snippet: string
  after_snippet: string
}

export interface BatchReplaceSkip {
  note_id: string
  title?: string
  reason: string
}

export interface BatchReplacePreviewRes {
  items: BatchReplacePreviewItem[]
  skipped?: BatchReplaceSkip[]
  total_matches: number
}

export interface BatchReplaceApplyRes {
  batch_id: string
  applied_count: number
  total_replaced: number
  applied_ids: string[]
  failed?: BatchReplaceSkip[]
}

export interface BatchReplaceUndoRes {
  batch_id: string
  restored_ids: string[]
  skipped?: BatchReplaceSkip[]
}

export const queryApi = {
  search: (req: { query: string; tags?: string[]; folder_id?: string; after?: string; before?: string; has?: string[]; limit?: number; offset?: number }) =>
    api<NoteQueryRes>('/api/notes/query', { method: 'POST', body: JSON.stringify(req) }),
}

export const replaceApi = {
  preview: (req: { find: string; replace: string; query?: string; folder_id?: string; note_ids?: string[]; case_sensitive?: boolean; whole_word?: boolean; use_regex?: boolean }) =>
    api<BatchReplacePreviewRes>('/api/notes/replace/preview', { method: 'POST', body: JSON.stringify(req) }),
  apply: (req: {
    find: string
    replace: string
    case_sensitive?: boolean
    whole_word?: boolean
    use_regex?: boolean
    targets: { note_id: string; base_updated_at: string }[]
  }) => api<BatchReplaceApplyRes>('/api/notes/replace/apply', { method: 'POST', body: JSON.stringify(req) }),
  undo: (batchId: string) => api<BatchReplaceUndoRes>('/api/notes/replace/undo', { method: 'POST', body: JSON.stringify({ batch_id: batchId }) }),
}

export interface ReadingProgress {
  entity_id: string
  note_id: string
  client_id: string
  client_label?: string
  paragraph_index: number
  scroll_ratio: number
  anchor_id?: string
  visit_count: number
  last_visited_at: string
  clear_epoch: number
  updated_at: string
}

export interface NoteProgressView {
  self?: ReadingProgress
  latest?: ReadingProgress
  others?: ReadingProgress[]
}

export interface QuickAccessItem {
  note_id: string
  title: string
  icon?: string
  locked: boolean
  paragraph_index: number
  scroll_ratio: number
  client_label?: string
  visit_count: number
  last_visited_at: string
}

export interface QuickAccessResponse {
  tracking_enabled: boolean
  clear_epoch: number
  continue_reading: QuickAccessItem[]
  recent: QuickAccessItem[]
  frequent: QuickAccessItem[]
}

export interface SavedView {
  id: string
  name: string
  icon: string
  query: string
  folder_id?: string
  tags?: string[]
  sort_by: string
  sort_order: number
  builtin?: boolean
  created_at?: string
  updated_at?: string
}

export const readingApi = {
  recordVisit: (
    noteId: string,
    body: {
      client_id: string
      client_label?: string
      paragraph_index?: number
      scroll_ratio?: number
      anchor_id?: string
      count_visit?: boolean
    },
  ) => api<{ progress: ReadingProgress | null }>(`/api/notes/${noteId}/visit`, { method: 'POST', body: JSON.stringify(body) }),
  getProgress: (noteId: string, clientId: string) =>
    api<NoteProgressView>(`/api/notes/${noteId}/progress?client_id=${encodeURIComponent(clientId)}`),
  quickAccess: () => api<QuickAccessResponse>('/api/notes/quick-access'),
  clearHistory: () => api<{ ok: boolean; clear_epoch: number }>('/api/notes/quick-access/history', { method: 'DELETE' }),
  removeHistoryItem: (noteId: string) => api<{ ok: boolean }>(`/api/notes/quick-access/history/${noteId}`, { method: 'DELETE' }),
  setTracking: (enabled: boolean) => api<{ enabled: boolean }>('/api/notes/quick-access/tracking', { method: 'PUT', body: JSON.stringify({ enabled }) }),
}

export const viewsApi = {
  list: () => api<{ builtin: SavedView[]; custom: SavedView[] }>('/api/notes/views'),
  save: (view: Partial<SavedView> & { name: string }) =>
    api<SavedView>(view.id ? `/api/notes/views/${view.id}` : '/api/notes/views', {
      method: view.id ? 'PUT' : 'POST',
      body: JSON.stringify(view),
    }),
  remove: (id: string) => api<{ ok: boolean }>(`/api/notes/views/${id}`, { method: 'DELETE' }),
  evalNotes: (id: string) => api<{ notes: Note[] }>(`/api/notes/views/${encodeURIComponent(id)}/notes`).then((r) => r.notes || []),
}

export interface CaptureAction {
  id: string
  capture_id: string
  reopen_epoch: number
  action_kind: string
  target_note_id?: string
  target_anchor_id?: string
  result_summary?: string
  undone: boolean
  created_at: string
}

export interface CaptureItem {
  id: string
  note_id: string
  anchor_id?: string
  captured_date?: string
  source: string
  source_url?: string
  source_title?: string
  status: 'pending' | 'done' | 'archived'
  reopen_epoch: number
  created_at: string
  updated_at: string
  note_title?: string
  snippet?: string
  locked?: boolean
  actions?: CaptureAction[]
}

export interface ResolvedReference {
  status: 'ok' | 'locked' | 'deleted' | 'missing' | 'cycle' | 'pending_sync'
  note_id?: string
  note_title?: string
  anchor_id?: string
  paragraph_index?: number
  content?: string
}

export const capturesApi = {
  list: (status = 'pending', source = 'all') =>
    api<{ items: CaptureItem[] }>(`/api/notes/captures?status=${encodeURIComponent(status)}&source=${encodeURIComponent(source)}`).then((r) => r.items || []),
  create: (req: {
    capture_id?: string
    mode?: 'flash' | 'quick_note' | 'manual'
    captured_date?: string
    source?: string
    title?: string
    content?: string
    note_id?: string
    anchor_id?: string
  }) => api<CaptureItem>('/api/notes/captures', { method: 'POST', body: JSON.stringify(req) }),
  organize: (
    id: string,
    req: { action_kind: 'extract' | 'move' | 'append' | 'done' | 'archive' | 'reopen'; target_note_id?: string; target_title?: string; parent_id?: string; complete?: boolean },
  ) => api<{ capture: CaptureItem; action: CaptureAction; target_note_id?: string }>(`/api/notes/captures/${id}/organize`, { method: 'POST', body: JSON.stringify(req) }),
  resolveReference: (anchorId: string, noteId?: string) =>
    api<ResolvedReference>(
      `/api/notes/references/resolve?anchor_id=${encodeURIComponent(anchorId)}${noteId ? `&note_id=${encodeURIComponent(noteId)}` : ''}`,
    ),
}

export interface NoteAttachment {
  id: string
  note_id?: string
  filename?: string
  original_name?: string
  kind: 'image' | 'audio' | 'video' | 'file'
  mime_type?: string
  size_bytes: number
  sha256?: string
  protection_scope: string
  external_url?: string
  offline_pinned?: boolean
  blob_synced?: boolean
  local_present?: boolean
  note_title?: string
  created_at: string
  updated_at: string
}

export interface AttachmentAuditReport {
  items: NoteAttachment[]
  total_count: number
  total_local_bytes: number
  pending_sync_count: number
  pending_sync_bytes: number
  plaintext_legacy_alerts?: string[]
  missing_local_files?: string[]
  external_links?: string[]
  sync_attachments: boolean
}

export const attachmentsManageApi = {
  audit: (kind = 'all') => api<AttachmentAuditReport>(`/api/notes/attachments/manage?kind=${encodeURIComponent(kind)}`),
  pin: (id: string, pinned: boolean) =>
    api<{ ok: boolean; pinned: boolean }>(`/api/notes/attachments/${id}/pin`, { method: 'POST', body: JSON.stringify({ pinned }) }),
  isolate: (noteId: string, filename: string) =>
    api<NoteAttachment>('/api/notes/attachments/isolate', { method: 'POST', body: JSON.stringify({ note_id: noteId, filename }) }),
}

export interface KBPackagePreview {
  valid: boolean
  format_version: number
  exported_at?: string
  note_count: number
  revision_count: number
  capture_count: number
  view_count: number
  reading_count: number
  attachment_count: number
  asset_blob_count: number
  external_asset_links?: string[]
  warnings?: string[]
  errors?: string[]
}

export const packageApi = {
  downloadKBPackage: (includeCredentials = false) => {
    window.location.href = `/api/notes/export/kb-package${includeCredentials ? '?include_credentials=1' : ''}`
  },
  downloadStandardMarkdown: (stripMarkers = true) => {
    window.location.href = `/api/notes/export/standard-md?strip_markers=${stripMarkers ? '1' : '0'}`
  },
  previewKBPackage: (bundle: unknown) =>
    api<KBPackagePreview>('/api/notes/import/kb-package/preview', { method: 'POST', body: JSON.stringify(bundle) }),
  importKBPackage: (bundle: unknown, includeCredentials = false) =>
    api<{ restored: number; skipped: number }>('/api/notes/import/kb-package/apply', {
      method: 'POST',
      body: JSON.stringify({ bundle, include_credentials: includeCredentials }),
    }),
}

export type AIScopeKind = 'selection' | 'note' | 'notes' | 'folder' | 'search' | 'kb' | 'workbench'

export interface AIEvidenceItem {
  evidence_id: string
  note_id: string
  note_title: string
  note_updated_at: string
  paragraph_index: number
  anchor_id?: string
  snippet: string
}

export interface AIEvidenceRes {
  scope: AIScopeKind
  evidence: AIEvidenceItem[]
  total_chars: number
  excluded_count: number
  insufficient_evidence: boolean
}

export interface AIAskRes {
  answer: string
  model?: string
  citations: AIEvidenceItem[]
  insufficient_evidence: boolean
}

export const aiKbApi = {
  evidence: (req: { scope: AIScopeKind; question: string; note_id?: string; folder_id?: string; search_query?: string; selection_text?: string }) =>
    api<AIEvidenceRes>('/api/notes/ai/evidence', { method: 'POST', body: JSON.stringify(req) }),
  ask: (req: {
    scope: AIScopeKind
    question: string
    note_id?: string
    folder_id?: string
    search_query?: string
    selection_text?: string
    authorized: boolean
  }) => api<AIAskRes>('/api/notes/ai/ask', { method: 'POST', body: JSON.stringify(req) }),
  apply: (req: {
    mode: 'new_note' | 'append' | 'replace_body'
    target_note_id?: string
    title?: string
    content: string
    base_updated_at?: string
    source_note_ids?: string[]
  }) => api<{ note: Note; revision_id?: string }>('/api/notes/ai/apply', { method: 'POST', body: JSON.stringify(req) }),
}

export const revisionsApi = {
  list: (noteId: string) => api<{ revisions: NoteRevision[] }>(`/api/notes/${noteId}/revisions`).then((r) => r.revisions),
  get: (noteId: string, rid: string) => api<NoteRevisionDetail>(`/api/notes/${noteId}/revisions/${rid}`, { headers: unlockHeaders(noteId) }),
  create: (noteId: string, label: string) =>
    api<NoteRevision>(`/api/notes/${noteId}/revisions`, { method: 'POST', headers: unlockHeaders(noteId), body: JSON.stringify({ label }) }),
  restore: (noteId: string, rid: string) =>
    api<Note>(`/api/notes/${noteId}/revisions/${rid}/restore`, { method: 'POST', headers: unlockHeaders(noteId) }),
  restoreAsNew: (noteId: string, rid: string) =>
    api<Note>(`/api/notes/${noteId}/revisions/${rid}/restore-new`, { method: 'POST', headers: unlockHeaders(noteId) }),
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
