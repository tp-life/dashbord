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
  excerpt?: string
  created_at: string
  updated_at: string
}

export interface NotePatch {
  title?: string
  icon?: string
  content?: string
  pinned?: boolean
  parent_id?: string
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

export const notesApi = {
  list: (q = '') => api<{ notes: Note[] }>(`/api/notes${q ? `?q=${encodeURIComponent(q)}` : ''}`).then((r) => r.notes),
  get: (id: string) => api<Note>(`/api/notes/${id}`),
  create: (n: Partial<Note>) => api<Note>('/api/notes', { method: 'POST', body: JSON.stringify(n) }),
  update: (id: string, p: NotePatch) => api<Note>(`/api/notes/${id}`, { method: 'PUT', body: JSON.stringify(p) }),
  remove: (id: string) => api<{ deleted: number }>(`/api/notes/${id}`, { method: 'DELETE' }),
  targets: (id: string) => api<{ targets: PublishTarget[] }>(`/api/notes/${id}/targets`).then((r) => r.targets),
  addTarget: (id: string, t: { host_id: string; remote_path: string; format: PublishFormat }) =>
    api<PublishTarget>(`/api/notes/${id}/targets`, {
      method: 'POST',
      body: JSON.stringify(t),
    }),
  removeTarget: (id: string, tid: string) => api(`/api/notes/${id}/targets/${tid}`, { method: 'DELETE' }),
  publish: (id: string, targetIds?: string[]) =>
    api<{ results: PublishResult[] }>(`/api/notes/${id}/publish`, {
      method: 'POST',
      body: JSON.stringify({ target_ids: targetIds || [] }),
    }).then((r) => r.results),
}

export function noteTitle(n: Pick<Note, 'title'> | null | undefined): string {
  return n?.title?.trim() || '无标题'
}

/** Opens a note in the notes module. */
export function openNote(id: string) {
  window.location.hash = `#notes/${id}`
}

// ---------------------------------------------------------------- settings & images

export type ImageStoreType = 'local' | 's3'

export interface ImageStore {
  type: ImageStoreType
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
