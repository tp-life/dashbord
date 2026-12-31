// 书架阅读接口与本次窗口待处理的定位操作。跳转请求留在内存，不同步。
import { api } from '../runtime'

// 阅读 · 书架 client. Server routes: internal/modules/books.

export type BookFormat = 'epub' | 'pdf'
export type BookStatus = 'want' | 'reading' | 'finished'
export type FileState = 'local' | 'remote' | 'missing'
export type AnnColor = 'yellow' | 'green' | 'blue' | 'purple' | 'red'
export type AnnStyle = 'highlight' | 'underline' | 'squiggly'

export const ANN_COLORS: { id: AnnColor; label: string; fill: string; solid: string }[] = [
  { id: 'yellow', label: '黄', fill: 'rgba(250,204,21,.42)', solid: '#eab308' },
  { id: 'green', label: '绿', fill: 'rgba(74,222,128,.38)', solid: '#22c55e' },
  { id: 'blue', label: '蓝', fill: 'rgba(96,165,250,.38)', solid: '#3b82f6' },
  { id: 'purple', label: '紫', fill: 'rgba(192,132,252,.38)', solid: '#a855f7' },
  { id: 'red', label: '红', fill: 'rgba(248,113,113,.38)', solid: '#ef4444' },
]
export const annColor = (c: string) => ANN_COLORS.find((x) => x.id === c) || ANN_COLORS[0]

export const ANN_STYLES: { id: AnnStyle; label: string }[] = [
  { id: 'highlight', label: '高亮' },
  { id: 'underline', label: '下划线' },
  { id: 'squiggly', label: '波浪线' },
]

export const STATUS_LABEL: Record<BookStatus, string> = { want: '想读', reading: '在读', finished: '读完' }

export interface BookProgress {
  id: string
  book_id: string
  device_id: string
  device_name: string
  locator: string
  percent: number
  chapter: string
  updated_at: string
}

export interface Book {
  id: string
  file_sha256: string
  format: BookFormat
  file_name: string
  size: number
  title: string
  author: string
  language: string
  publisher: string
  pages: number
  /** Versioned URL of the small cover (absent when there is none). */
  cover_url?: string
  status: BookStatus
  tags: string[]
  rating: number
  origin_device: string
  added_at: string
  finished_at?: string
  updated_at: string
  file?: { sha256: string; local: boolean; remote: boolean; source: string }
  progress?: BookProgress[]
  counts?: { highlights: number; notes: number; bookmarks: number }
  file_state: FileState
  read_seconds: number
}

export interface BookAnnotation {
  id: string
  book_id: string
  kind: 'highlight' | 'bookmark'
  style: AnnStyle
  color: AnnColor
  locator: string
  pos: number
  exact: string
  prefix: string
  suffix: string
  note: string
  chapter: string
  page_label: string
  created_at: string
  updated_at: string
}

export type NewAnnotation = Omit<BookAnnotation, 'id' | 'book_id' | 'created_at' | 'updated_at'>

export interface BookDayTotal {
  date: string
  seconds: number
  pages: number
  books: string[]
}

export interface BookStats {
  days: BookDayTotal[]
  today_seconds: number
  week_seconds: number
  streak: number
}

export interface BookFilesOverview {
  files: { id: string; title: string; format: BookFormat; size: number; state: FileState; uploaded: boolean; quota_skipped?: boolean; origin_device: string }[]
  local: number
  local_bytes: number
  remote_only: number
  missing: number
  uploaded: number
  remote_bytes: number
  upload_enabled: boolean
  channel_error: string
}

export interface BooksLocalSettings {
  upload_files: boolean
  watch_dir: string
  max_upload_mb: number
  /** False in server mode: a watched folder would read the server's filesystem. */
  watch_allowed?: boolean
}

export interface ImportResult {
  name: string
  book?: Book
  created: boolean
  error?: string
}

export const localDate = (d = new Date()) => {
  const p = (n: number) => String(n).padStart(2, '0')
  return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())}`
}

const json = (body: unknown) => ({ method: 'POST', body: JSON.stringify(body) })

export const booksApi = {
  list: (q: { status?: string; q?: string; tag?: string } = {}, signal?: AbortSignal) => {
    const p = new URLSearchParams()
    if (q.status) p.set('status', q.status)
    if (q.q) p.set('q', q.q)
    if (q.tag) p.set('tag', q.tag)
    return api<{ books: Book[]; device_id: string }>('/api/books/?' + p.toString(), { signal })
  },
  get: (id: string) => api<{ book: Book; device_id: string }>('/api/books/' + id),
  update: (id: string, patch: Partial<Pick<Book, 'title' | 'author' | 'language' | 'publisher' | 'pages' | 'status' | 'tags' | 'rating'>> & { cover?: string }) =>
    api<Book>('/api/books/' + id, { method: 'PATCH', body: JSON.stringify(patch) }),
  remove: (id: string) => api('/api/books/' + id, { method: 'DELETE' }),
  importFiles: (files: File[]) => {
    const fd = new FormData()
    for (const f of files) fd.append('file', f, f.name)
    return api<{ results: ImportResult[] }>('/api/books/import', { method: 'POST', body: fd, timeoutMs: 30 * 60_000 })
  },
  fromCollect: (itemId: string) => api<{ book: Book; created: boolean }>('/api/books/from-collect/' + encodeURIComponent(itemId), { method: 'POST' }),
  download: (id: string) => api<Book>('/api/books/' + id + '/download', { method: 'POST', timeoutMs: 30 * 60_000 }),
  fileURL: (id: string) => '/api/books/' + id + '/file',
  progress: (id: string, p: { locator: string; percent: number; chapter: string }) =>
    api<BookProgress>('/api/books/' + id + '/progress', { method: 'PUT', body: JSON.stringify(p) }),
  reading: (id: string, seconds: number, pages: number) => api('/api/books/' + id + '/reading', json({ date: localDate(), seconds, pages })),
  annotations: (id: string) => api<{ annotations: BookAnnotation[] }>('/api/books/' + id + '/annotations'),
  createAnnotation: (id: string, a: Partial<NewAnnotation>) => api<BookAnnotation>('/api/books/' + id + '/annotations', json(a)),
  updateAnnotation: (aid: string, p: { color?: AnnColor; style?: AnnStyle; note?: string }) =>
    api<BookAnnotation>('/api/books/annotations/' + aid, { method: 'PATCH', body: JSON.stringify(p) }),
  deleteAnnotation: (aid: string) => api('/api/books/annotations/' + aid, { method: 'DELETE' }),
  exportNote: (id: string, colors: string[] = []) =>
    api<{ note_id: string; title: string }>('/api/books/' + id + '/export-note?colors=' + encodeURIComponent(colors.join(',')), { method: 'POST' }),
  exportMarkdownURL: (id: string, colors: string[] = []) => '/api/books/' + id + '/export.md?colors=' + encodeURIComponent(colors.join(',')),
  stats: (days = 30, signal?: AbortSignal) => api<BookStats>(`/api/books/stats?days=${days}&today=${localDate()}`, { signal }),
  files: () => api<BookFilesOverview>('/api/books/files'),
  settings: () => api<BooksLocalSettings>('/api/books/settings'),
  saveSettings: (s: BooksLocalSettings) => api<BooksLocalSettings>('/api/books/settings', { method: 'PUT', body: JSON.stringify(s) }),
  scan: () => api<{ added: number }>('/api/books/scan', { method: 'POST', timeoutMs: 10 * 60_000 }),
}

/** The most advanced position among the other devices (for "在 X 上读到…" prompts). */
export function otherDeviceAhead(b: Book, deviceId: string): BookProgress | null {
  const mine = b.progress?.find((p) => p.device_id === deviceId)
  let best: BookProgress | null = null
  for (const p of b.progress || []) {
    if (p.device_id === deviceId) continue
    if (!best || new Date(p.updated_at) > new Date(best.updated_at)) best = p
  }
  if (!best) return null
  if (!mine) return best
  // Only when the other device is newer and somewhere else.
  if (new Date(best.updated_at) <= new Date(mine.updated_at) || Math.abs(best.percent - mine.percent) < 0.005) return null
  return best
}

// A jump asked for before (or while) the book is open: global search, highlight review.
const JUMP_EVENT = 'dashbord:book-jump'
let pendingJump: { bookId: string; locator: string; mark?: string } | null = null

/** queueBookMark 接收本机书号和标记号，安排一次定位，无返回值。只投递标识，查不到时由阅读器提示。 */
export function queueBookMark(bookId: string, mark: string) {
  pendingJump = { bookId, mark, locator: '' }
  window.dispatchEvent(new Event(JUMP_EVENT))
}

/** Opens a book at a locator. */
export function openBookAt(bookId: string, locator: string) {
  pendingJump = { bookId, locator }
  window.location.hash = `#rss/books/${bookId}`
  window.dispatchEvent(new Event(JUMP_EVENT))
}

/** takeBookJump 接收当前书号，返回一次性定位或空值。其他书的标记不能误用于本书，无异常。 */
export function takeBookJump(bookId: string) {
  if (pendingJump?.bookId !== bookId) return null
  const l = pendingJump
  pendingJump = null
  return l
}

export function onBookJump(f: () => void): () => void {
  window.addEventListener(JUMP_EVENT, f)
  return () => window.removeEventListener(JUMP_EVENT, f)
}

export function bookPercent(b: Book, deviceId: string): number {
  const mine = b.progress?.find((p) => p.device_id === deviceId)
  if (mine) return mine.percent
  return Math.max(0, ...(b.progress || []).map((p) => p.percent))
}

export function formatDuration(sec: number): string {
  if (sec < 60) return sec > 0 ? '不到 1 分钟' : '0 分钟'
  const m = Math.round(sec / 60)
  if (m < 60) return `${m} 分钟`
  const h = Math.floor(m / 60)
  return `${h} 小时${m % 60 ? ` ${m % 60} 分` : ''}`
}
