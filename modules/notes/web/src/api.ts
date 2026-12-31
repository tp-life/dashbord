import { api } from './runtime'
import { offlineScope } from './offlineIdentity'
import { cachePage, discardCachedNotes, fallbackList, offlineAwareRead } from './offlineStore'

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
  /** 仅解锁回执携带此标记。目录缓存应始终保留占位符。 */
  hide_metadata?: boolean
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
  /** 用户在合并面板实际核对的版本，提交期间对端再次修改则返回冲突。 */
  seen_updated_at?: string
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

/** 列出当前标签页可能已解锁的页面编号。无参数，仅返回编号，存储受限时返回空列表。
 * 会话可随时过期。隔离预览和提交均由服务端重新核权，不凭客户端列表判断是否已授权。
 */
export function unlockCandidates(): string[] {
  try {
    const prefix = TOKEN_KEY('')
    return Object.keys(sessionStorage).filter(key => key.startsWith(prefix)).map(key => key.slice(prefix.length)).filter(Boolean)
  } catch {
    return []
  }
}

/** 保存 id（页面编号）对应的 token（临时解锁令牌）。无返回值，存储不可用时保持关闭。 */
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

/** 处理 id 页面及其后代的解锁回执 r，返回当前页。清除旧明文副本失败时上报，不能宣称本地清理成功。 */
const keep = (id: string) => async (r: Unlocked) => {
  const ids = r.note_ids?.length ? r.note_ids : [id]
  await discardCachedNotes(ids)
  for (const nid of ids) setUnlockToken(nid, r.token)
  return r.note
}

export const lockApi = {
  /** 按 id（string，已解锁笔记）取得草稿子密钥，返回一次性导入的编码值，失锁时以 423 拒绝。 */
  draftKey: (id: string) => post<{key: string}>(id, 'draft-key'),
  /** 使用 id、password（string）和 hideMetadata（bool）设置密码。返回当前已解锁页面，失败向弹窗传递错误。 */
  lock: (id: string, password: string, hideMetadata = false) => post<Unlocked>(id, 'lock', { password, hide_metadata: hideMetadata }).then(keep(id)),
  unlock: (id: string, password: string) => post<Unlocked>(id, 'unlock', { password }).then(keep(id)),
  /** 按 id、password、newPassword（string）轮换密钥。可选布尔值 hideMetadata 只在用户主动切换时发送，返回已解锁笔记或请求错误。 */
  change: (id: string, password: string, newPassword: string, hideMetadata?: boolean) => post<Unlocked>(id, 'password', { password, new_password: newPassword, hide_metadata: hideMetadata }).then(keep(id)),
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
  /** q 为可选搜索词。返回在线目录或断网时的普通副本，认证和权限错误直接向上传递。 */
  list: (q = '', signal?: AbortSignal) => {
    const scope = offlineScope()
    return api<{ notes: Note[] }>(`/api/notes${q ? `?q=${encodeURIComponent(q)}` : ''}`, { signal })
      .then(r => r.notes, err => (signal?.aborted ? Promise.reject(err) : fallbackList(scope, q, err)))
  },
  /** id 为页面编号，读取失败时仅在网络错误且身份未变时使用本机普通副本。 */
  get: (id: string) => offlineAwareRead(offlineScope(), id, api<Note>(`/api/notes/${id}`, { headers: unlockHeaders(id) })),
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
    const scope = offlineScope()
    const started = Date.now()
    const headers: Record<string, string> = { ...unlockHeaders(id) }
    const parentTok = p.parent_id ? unlockToken(p.parent_id) : ''
    if (parentTok) headers['X-Note-Parent-Unlock'] = parentTok
    return api<Note & { conflict_revision_id?: string }>(`/api/notes/${id}`, { method: 'PUT', headers, body: JSON.stringify(p) }).then((updated) => {
      if (updated.locked && updated.unlocked && parentTok && !unlockToken(id)) setUnlockToken(id, parentTok)
      if (scope) void cachePage(scope,updated,false,started).catch(() => {})
      return updated
    })
  },
  /** Puts a page under parentId, right before the sibling beforeId ('' = last). `subtree` lists the page and its descendants. */
  move: (id: string, parentId: string, beforeId: string, subtree: string[]) => {
    const headers: Record<string, string> = { ...unlockHeaders(id) }
    const parentTok = parentId ? unlockToken(parentId) : ''
    if (parentTok) headers['X-Note-Parent-Unlock'] = parentTok
    return api<Note>(`/api/notes/${id}/move`, { method: 'POST', headers, body: JSON.stringify({ parent_id: parentId, before_id: beforeId }) }).then(async (n) => {
      // 移入受保护目录时，先清理整棵子树的普通副本，再向界面确认移动。
      if (n.locked || parentTok) await discardCachedNotes([id,...subtree])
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

/** 传入 file（Blob，图片）与 noteId（string，可选所属页），返回正文地址。权限、格式及上传失败时拒绝 Promise。 */
export async function uploadImage(file: Blob, noteId?: string): Promise<string> {
  const fd = new FormData()
  fd.append('file', file)
  const r = await api<{ url: string }>('/api/notes/assets', {
    headers: noteId ? { 'X-Note-ID': noteId, ...unlockHeaders(noteId) } : {},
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

/** 上传 file（Blob，附件或录音）；opts 包含可选所属页、文件名和类型。返回文件元信息，认证或传输失败时拒绝 Promise。 */
export async function uploadAttachment(file: Blob, opts?: { noteId?: string; filename?: string; kind?: 'audio' | 'file' }): Promise<UploadedAttachment> {
  const fd = new FormData()
  const fallbackName = opts?.filename || (file instanceof File ? file.name : '') || (opts?.kind === 'audio' ? 'voice.webm' : 'attachment')
  fd.append('file', file, fallbackName)
  if (opts?.filename) fd.append('filename', opts.filename)
  if (opts?.kind) fd.append('kind', opts.kind)
  return api<UploadedAttachment>('/api/notes/files', {
    headers: opts?.noteId ? { 'X-Note-ID': opts.noteId, ...unlockHeaders(opts.noteId) } : {},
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
  needle?: string
  anchor_id?: string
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

/** 目录和总览共用分页协议。child_counts 只统计当前页节点的直接子项。 */
export interface NoteTreePage {
  items: Note[]
  total: number
  next_cursor?: string
  has_more: boolean
  child_counts?: Record<string, number>
}

export const queryApi = {
  /** 按筛选参数 params 获取目录元数据页，signal 取消过期请求。失败以 Promise 拒绝返回。 */
  treePage: (params: Record<string, string>, signal?: AbortSignal) =>
    api<NoteTreePage>('/api/notes/tree-page?' + new URLSearchParams(params), { signal }),
  /** 查询可见标签总数，signal 控制取消，失败由侧栏回退到已加载标签。 */
  facets: (signal?: AbortSignal) => api<{ tag: string; count: number }[]>('/api/notes/tree-page?facets=1', { signal }),
  /** 用户手动重建本地派生索引。无参数，失败返回拒绝并保留原文检索。 */
  rebuild: () => api<{ ready: boolean }>('/api/notes/query/rebuild', { method: 'POST', timeoutMs: 300000 }),
  /** 根据 req 检索笔记，signal 将页面取消传递至数据库。返回结果页或请求错误。 */
  search: (req: { query: string; title_filter?: string; note_id?: string; tags?: string[]; folder_id?: string; after?: string; before?: string; has?: string[]; limit?: number; offset?: number }, signal?: AbortSignal) =>
    api<NoteQueryRes>('/api/notes/query', { method: 'POST', body: JSON.stringify(req), signal, timeoutMs: 120000 }),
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
  tracking_enabled: boolean
  clear_epoch: number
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
      clear_epoch?: number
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
  source_updated_at?: string
  ai_excluded?: boolean
  reference_status?: ResolvedReference['status']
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
  updated_at?: string
  ai_excluded?: boolean
  status: 'ok' | 'locked' | 'deleted' | 'missing' | 'cycle' | 'pending_sync'
  note_id?: string
  note_title?: string
  anchor_id?: string
  paragraph_index?: number
  content?: string
}

/** 收件箱请求由客户端预先分配可重放 ID，日期按采集时本地日历确定。 */
export type CaptureInput = {
  capture_id?: string
  mode?: 'flash' | 'quick_note' | 'manual'
  captured_date?: string
  source?: string
  title?: string
  content?: string
  note_id?: string
  anchor_id?: string
  selection?: string
  source_updated_at?: string
}

/** 代次防止旧请求误处理重新入箱的记录，预览版本用于移动与追加前复核。 */
export type OrganizeInput = {
  action_kind: 'extract' | 'move' | 'append' | 'quote_ref' | 'freeze_ref' | 'tag' | 'done' | 'archive' | 'reopen'
  target_note_id?: string
  target_title?: string
  parent_id?: string
  complete?: boolean
  reopen_epoch?: number
  tags?: string[]
  source_updated_at?: string
  target_updated_at?: string
}

export const capturesApi = {
  /** 按状态、来源、采集日字符串和整数偏移读取分页结果，网络或权限失败时拒绝。 */
  list: (status = 'pending', source = 'all', date = '', offset = 0) =>
    api<{ items: CaptureItem[] }>('/api/notes/captures?' + new URLSearchParams({ status, source, date, offset: String(offset) })).then((r) => r.items || []),
  /** 接收统一捕获参数并返回条目。服务端拒绝同一标识的不同内容。 */
  create: (req: CaptureInput) => api<CaptureItem>('/api/notes/captures', { method: 'POST', body: JSON.stringify(req) }),
  /** 接收条目 ID 和整理意图并返回动作与条目；冲突交由调用方逐条呈现。 */
  organize: (id: string, req: OrganizeInput) =>
    api<{ capture: CaptureItem; action: CaptureAction; target_note_id?: string; versions?: Record<string,string> }>(`/api/notes/captures/${encodeURIComponent(id)}/organize`, { method: 'POST', body: JSON.stringify(req) }),
  /** 按锚点、提示页与已访问 ID 列表解析一跳，返回受限状态或授权片段，离线时拒绝。 */
  resolveReference: (anchorId: string, noteId = '', visited: string[] = []) =>
    api<ResolvedReference>('/api/notes/references/resolve?' + new URLSearchParams({ anchor_id: anchorId, note_id: noteId, visited: visited.join(',') })),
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

/** 只列出将被替换的本机文件和外部链接数量，不在普通附件列表中暴露锁定正文。 */
export interface AttachmentIsolationPreview {
  files: string[]
  external_count: number
  updated_at: string
}

export const attachmentsManageApi = {
  audit: (kind = 'all') => api<AttachmentAuditReport>(`/api/notes/attachments/manage?kind=${encodeURIComponent(kind)}`),
  pin: (id: string, pinned: boolean) =>
    api<{ ok: boolean; pinned: boolean }>(`/api/notes/attachments/${id}/pin`, { method: 'POST', body: JSON.stringify({ pinned }) }),
  /** noteId 为已解锁页编号。返回当前和历史版本的待处理附件清单，会话失效时拒绝。 */
  previewIsolation: (noteId: string) =>
    api<AttachmentIsolationPreview>('/api/notes/attachments/isolate', { method: 'POST', headers: unlockHeaders(noteId), body: JSON.stringify({ note_id: noteId, preview: true }) }),
  /** noteId 为已确认的笔记编号，updatedAt 来自刚才的预览。返回迁移数目，版本不符或会话失效时拒绝。 */
  isolate: (noteId: string, updatedAt: string) =>
    api<{ migrated: number }>('/api/notes/attachments/isolate', { method: 'POST', headers: unlockHeaders(noteId), body: JSON.stringify({ note_id: noteId, updated_at: updatedAt }) }),
}

export interface KBPackagePreview {
  review_token?: string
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
  importKBPackage: (bundle: unknown, reviewToken: string, includeCredentials = false) =>
    api<{ restored: number; skipped: number; warnings?: string[] }>('/api/notes/import/kb-package/apply', {
      method: 'POST',
      body: JSON.stringify({ bundle, review_token: reviewToken, include_credentials: includeCredentials }),
    }),
}

export type AIScopeKind = 'selection' | 'note' | 'notes' | 'folder' | 'search' | 'kb' | 'workbench'

/** 七种提问范围的共同输入。每次只提交当前范围实际需要的字段，避免携带上一范围的正文。 */
export interface AIEvidenceReq {
  scope: AIScopeKind
  question: string
  note_id?: string
  note_ids?: string[]
  folder_id?: string
  search_query?: string
  selection_text?: string
  semantic?: boolean
}

export interface AIEvidenceItem {
  evidence_id: string
  note_id: string
  note_title: string
  note_updated_at: string
  paragraph_index: number
  anchor_id?: string
  snippet: string
  link?: { module: string; tab?: string; ref?: string }
}

export interface AIEvidenceRes {
  scope: AIScopeKind
  provider: string
  configured: boolean
  semantic_model?: string
  preview_id?: string
  evidence: AIEvidenceItem[]
  total_chars: number
  excluded_count: number
  insufficient_evidence: boolean
}

export interface AIAskRes {
  receipt?: string
  answer: string
  model?: string
  citations: AIEvidenceItem[]
  insufficient_evidence: boolean
}

export interface AIProof {
  request: AIEvidenceReq
  answer: string
  receipt: string
}

export interface AIWriteRequest {
  write_id?: string
  mode: 'new_note' | 'append' | 'insert_after' | 'replace_selection' | 'replace_body'
  proof: AIProof
  content: string
  target_note_id?: string
  base_updated_at?: string
  title?: string
}

export interface AIUndo { note_id: string; revision_id?: string; undo_id: string }
export interface AIWritePreview { write_id: string; title: string; before: string; after: string }

/** action 为笔记内动作名，data 是 JSON 参数，signal 可中止请求。返回类型 T 的响应，网络及核权异常交给调用者。 */
function postAI<T>(action: string, data: unknown, signal?: AbortSignal) {
  return api<T>('/api/notes/ai/' + action, { method: 'POST', body: JSON.stringify(data), signal })
}

export const aiKbApi = {
  /** 检索请求和取消信号换取待确认资料，失败不产生模型调用。 */
  evidence: (req: AIEvidenceReq, signal: AbortSignal) => postAI<AIEvidenceRes>('evidence', req, signal),
  /** 明确传入预览凭据和原请求，返回带引用回答。过期、撤权和模型失败会拒绝。 */
  ask: (req: AIEvidenceReq, preview_id: string, signal: AbortSignal) => postAI<AIAskRes>('ask', { ...req, preview_id, authorized: true }, signal),
  /** proof 为原始问答凭据，返回仍可显示的来源。权限或内容变化返回错误。 */
  verify: (proof: AIProof, signal: AbortSignal) => postAI<AIEvidenceItem[]>('verify', proof, signal),
  /** req 包含拟写入内容与基线，返回局部差异。版本失配时拒绝。 */
  preview: (req: AIWriteRequest, signal: AbortSignal) => postAI<AIWritePreview>('write-preview', req, signal),
  /** 接受已核验的 req，返回已保存笔记与撤销凭据。冲突报错。 */
  apply: (req: AIWriteRequest) => postAI<{ note: Note; undo_id: string; revision_id?: string }>('apply', req),
  /** req 指向本次写入，返回是否已撤销。目标改变时拒绝覆盖。 */
  undo: (req: AIUndo) => postAI<boolean>('undo', req),
  /** id 是当前会话的一次性凭据。返回撤销结果，断网时由服务端过期时间兜底。 */
  revoke: (id: string) => postAI<boolean>('revoke', { id }),
}

export const revisionsApi = {
  list: (noteId: string) => api<{ revisions: NoteRevision[] }>(`/api/notes/${noteId}/revisions`).then((r) => r.revisions),
  get: (noteId: string, rid: string) => api<NoteRevisionDetail>(`/api/notes/${noteId}/revisions/${rid}`, { headers: unlockHeaders(noteId) }),
  create: (noteId: string, label: string) =>
    api<NoteRevision>(`/api/notes/${noteId}/revisions`, { method: 'POST', headers: unlockHeaders(noteId), body: JSON.stringify({ label }) }),
  /** 以 noteId、rid 标识原页与修订，指定所见版本和可选逐段预览正文。返回更新后页面，版本变化或失锁时拒绝。 */
  restore: (noteId: string, rid: string, base_updated_at: string, content?: string) =>
    api<Note>(`/api/notes/${noteId}/revisions/${rid}/restore`, { method: 'POST', headers: unlockHeaders(noteId), body: JSON.stringify({base_updated_at,content}) }),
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
