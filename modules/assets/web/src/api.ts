import { api } from './runtime'

export type AssetKind = 'image' | 'video' | 'audio' | 'file'
export type AssetLicense = 'owned' | 'cc0' | 'commercial' | 'attribution' | 'personal' | 'unknown'

export interface AssetCDNPreset {
  id: string
  name: string
  suffix: string
  kind_filter?: string
  is_thumb?: boolean
}

export interface AssetSource {
  id: string
  name: string
  kind: 's3' | 'local'
  provider: string
  endpoint: string
  region: string
  bucket: string
  access_key: string
  secret_key?: string
  has_secret: boolean
  path_style: boolean
  public_acl: boolean
  public_base: string
  allowed_prefixes: string[]
  upload_prefix: string
  read_only: boolean
  cdn_presets: AssetCDNPreset[]
  is_default: boolean
  sort_order: number
  created_at: string
  updated_at: string
  local_root_path?: string
  default_export_dir?: string
  last_scan_at?: string
  last_scan_error?: string
  auto_scan_minutes?: number
  asset_count?: number
  total_bytes?: number
}

export interface AssetJob {
  id: string
  kind: 'scan' | 'ai_tag' | 'probe' | 'backfill_sha256'
  title: string
  source_id?: string
  status: 'running' | 'success' | 'error' | 'cancelled'
  done: number
  total: number
  succeeded: number
  failed: number
  skipped: number
  message?: string
  error?: string
  result?: Record<string, unknown>
  started_at: string
  finished_at?: string
}

export interface AssetUsages {
  asset_id: string
  notes: { id: string; title: string }[]
  encrypted_notes_count: number
  collections: { id: string; name: string; project_id?: string; is_cover?: boolean }[]
  projects: { id: string; name: string }[]
}

export interface SimilarImageMatch {
  item: AssetView
  distance: number
  similarity: number
}

export interface SimilarImageGroup {
  id: string
  max_distance: number
  similarity: number
  items: AssetView[]
}

export interface SimilarAnalytics {
  threshold: number
  groups: SimilarImageGroup[]
  hashed_count: number
  total_images: number
  unhashed_count: number
}

/** An object scans skip: removed from the index while its file stays in storage. */
export interface AssetIgnoredKey {
  id: string
  source_id: string
  object_key: string
  created_at: string
}

export interface AssetView {
  id: string
  source_id: string
  object_key: string
  kind: AssetKind
  title: string
  filename: string
  mime_type: string
  size_bytes: number
  sha256: string
  etag: string
  remote_modified_at?: string
  width: number
  height: number
  aspect_ratio: string
  duration_ms: number
  fps: number
  video_codec: string
  audio_codec: string
  bitrate: number
  dominant_color: string
  meta_status: 'pending' | 'ready' | 'failed'
  meta: Record<string, unknown>
  ai_summary: string
  ai_ocr: string
  license_type: AssetLicense
  license_source_url: string
  license_source_name: string
  attribution_text: string
  note: string
  rating: number
  favorite: boolean
  origin: string
  trashed_at?: string
  created_at: string
  updated_at: string
  tag_ids: string[]
  collection_ids?: string[]
  marker_count?: number
  remote_missing?: boolean
  has_thumb?: boolean
  has_sprite?: boolean
  has_waveform?: boolean
  source_name?: string
  source_kind?: 's3' | 'local'
  read_only?: boolean
  public_url?: string
  thumb_url?: string
  preview_url?: string
  sprite_url?: string
  preset_urls?: Record<string, string>
}

export interface AssetTagGroup {
  id: string
  name: string
  color: string
  sort_order: number
}

export interface AssetTag {
  id: string
  group_id: string
  name: string
  color: string
  sort_order: number
  count?: number
}

export interface AssetCollection {
  id: string
  name: string
  description: string
  cover_asset_id: string
  project_id: string
  pinned: boolean
  archived: boolean
  sort_order: number
  item_count?: number
  created_at: string
  updated_at: string
}

export interface AssetMarker {
  id: string
  asset_id: string
  start_ms: number
  end_ms: number
  label: string
  color: string
  note: string
  created_at: string
  updated_at: string
}

export interface AssetSavedFilter {
  id: string
  name: string
  icon: string
  query: Record<string, unknown>
  sort_order: number
}

export interface AssetCounts {
  all: number
  favorite: number
  untagged: number
  trashed: number
  /** Files the last scan on this device did not find. */
  missing: number
  by_kind: Record<AssetKind, number>
}

export interface AssetCapabilities {
  ffmpeg: boolean
  ffprobe: boolean
  local_allowed: boolean
  ai_configured?: boolean
  cache_items: number
  cache_bytes: number
  cache_max_bytes: number
}

export interface AITagSuggestion {
  asset_id: string
  existing_tags: string[]
  existing_tag_ids: string[]
  new_tags: string[]
  summary: string
  ocr_text: string
  mood: string
  scene: string
  model?: string
  applied: boolean
  used_vision_image: boolean
}

export interface AssetSourceStorageStat {
  source_id: string
  source_name: string
  source_kind: 's3' | 'local'
  provider: string
  bucket: string
  read_only: boolean
  asset_count: number
  total_bytes: number
  untagged_count: number
  missing_sha256: number
  remote_missing: number
  by_kind_count: Record<string, number>
  by_kind_bytes: Record<string, number>
}

export interface AssetStorageAnalytics {
  total_assets: number
  total_bytes: number
  total_untagged: number
  total_missing_sha256: number
  total_remote_missing: number
  duplicate_groups: number
  reclaimable_bytes: number
  by_kind_count: Record<string, number>
  by_kind_bytes: Record<string, number>
  sources: AssetSourceStorageStat[]
}

export interface AssetDuplicateGroup {
  sha256: string
  count: number
  size_bytes: number
  reclaimable_bytes: number
  cross_source: boolean
  items: AssetView[]
}

export interface BrowseResult {
  prefix: string
  folders: { prefix: string; name: string; count: number }[]
}

export interface AssetFilterParams {
  q?: string
  kind?: string
  source_id?: string
  prefix?: string
  /** Only files directly in prefix, not in its subfolders. */
  direct?: boolean
  tag_ids?: string[]
  collection_id?: string
  aspect?: string
  color?: string
  license?: string
  rating?: number
  min_rating?: number
  dur_min?: number
  dur_max?: number
  untagged?: boolean
  favorite?: boolean
  trashed?: boolean
  missing?: boolean
  sort?: string
  limit?: number
  offset?: number
}

export const KIND_LABEL: Record<AssetKind, string> = {
  image: '图片',
  video: '视频',
  audio: '音频',
  file: '文件',
}

export const LICENSE_META: Record<AssetLicense, { label: string; badge: string }> = {
  owned: { label: '原创自有', badge: 'text-emerald-600 bg-emerald-500/10 border-emerald-500/20' },
  cc0: { label: 'CC0 免署名', badge: 'text-sky-600 bg-sky-500/10 border-sky-500/20' },
  commercial: { label: '已购可商用', badge: 'text-indigo-600 bg-indigo-500/10 border-indigo-500/20' },
  attribution: { label: '需署名', badge: 'text-amber-600 bg-amber-500/10 border-amber-500/20' },
  personal: { label: '仅非商用', badge: 'text-rose-600 bg-rose-500/10 border-rose-500/20' },
  unknown: { label: '待核实', badge: 'text-muted bg-surface-strong border-hairline-soft' },
}

export const ASPECT_OPTIONS = [
  { id: '', label: '全部画幅' },
  { id: '16:9', label: '16:9 横屏' },
  { id: '9:16', label: '9:16 竖屏' },
  { id: '1:1', label: '1:1 方形' },
  { id: '4:3', label: '4:3' },
  { id: '3:4', label: '3:4 竖版' },
  { id: '21:9', label: '21:9 电影' },
]

export const RATING_FILTER_OPTIONS = [
  { id: '', label: '全部星级' },
  { id: 'eq:5', label: '★★★★★ 5 星' },
  { id: 'min:4', label: '★★★★☆ 4 星及以上' },
  { id: 'min:3', label: '★★★☆☆ 3 星及以上' },
  { id: 'eq:4', label: '★★★★☆ 仅 4 星' },
  { id: 'eq:3', label: '★★★☆☆ 仅 3 星' },
  { id: 'eq:2', label: '★★☆☆☆ 仅 2 星' },
  { id: 'eq:1', label: '★☆☆☆☆ 仅 1 星' },
  { id: 'min:1', label: '已评分 (1-5 星)' },
  { id: 'eq:0', label: '未评分 (0 星)' },
]

export const COLOR_SWATCHES = [
  { hex: '#ef4444', name: '红' },
  { hex: '#f97316', name: '橙' },
  { hex: '#eab308', name: '黄' },
  { hex: '#22c55e', name: '绿' },
  { hex: '#06b6d4', name: '青' },
  { hex: '#3b82f6', name: '蓝' },
  { hex: '#8b5cf6', name: '紫' },
  { hex: '#1f2937', name: '暗调' },
  { hex: '#e5e7eb', name: '浅调' },
]

export const S3_PROVIDERS = [
  { id: 'oss', label: '阿里云 OSS', region: 'cn-hangzhou', pathStyle: false, hint: 'https://oss-cn-hangzhou.aliyuncs.com' },
  { id: 'cos', label: '腾讯云 COS', region: 'ap-shanghai', pathStyle: false, hint: 'https://cos.ap-shanghai.myqcloud.com' },
  { id: 'r2', label: 'Cloudflare R2', region: 'auto', pathStyle: true, hint: 'https://<account_id>.r2.cloudflarestorage.com' },
  { id: 'kodo', label: '七牛云 Kodo', region: 'cn-east-1', pathStyle: false, hint: 'https://s3.cn-east-1.qiniucs.com' },
  { id: 's3', label: 'AWS S3', region: 'us-east-1', pathStyle: false, hint: 'https://s3.us-east-1.amazonaws.com' },
  { id: 'minio', label: '自建 MinIO', region: 'us-east-1', pathStyle: true, hint: 'https://minio.example.com' },
  { id: 'custom', label: '自定义 S3 兼容', region: 'auto', pathStyle: true, hint: '任何支持 S3 Signature V4 的对象存储' },
]

export function formatDuration(ms: number): string {
  if (!ms || ms <= 0) return ''
  const totalSec = Math.floor(ms / 1000)
  const h = Math.floor(totalSec / 3600)
  const m = Math.floor((totalSec % 3600) / 60)
  const s = totalSec % 60
  if (h > 0) return `${h}:${String(m).padStart(2, '0')}:${String(s).padStart(2, '0')}`
  return `${String(m).padStart(2, '0')}:${String(s).padStart(2, '0')}`
}

export function formatTimecode(ms: number): string {
  const totalSec = Math.floor(Math.max(0, ms) / 1000)
  const m = Math.floor(totalSec / 60)
  const s = totalSec % 60
  const frac = Math.floor((Math.max(0, ms) % 1000) / 100)
  return `${String(m).padStart(2, '0')}:${String(s).padStart(2, '0')}.${frac}`
}

function buildQuery(params: AssetFilterParams): string {
  const q = new URLSearchParams()
  if (params.q) q.set('q', params.q)
  if (params.kind) q.set('kind', params.kind)
  if (params.source_id) q.set('source_id', params.source_id)
  if (params.prefix) q.set('prefix', params.prefix)
  if (params.direct) q.set('direct', '1')
  if (params.tag_ids?.length) q.set('tag_ids', params.tag_ids.join(','))
  if (params.collection_id) q.set('collection_id', params.collection_id)
  if (params.aspect) q.set('aspect', params.aspect)
  if (params.color) q.set('color', params.color)
  if (params.license) q.set('license', params.license)
  if (params.rating !== undefined && params.rating >= 0 && params.rating <= 5) q.set('rating', String(params.rating))
  if (params.min_rating !== undefined && params.min_rating > 0 && params.min_rating <= 5) q.set('min_rating', String(params.min_rating))
  if (params.dur_min) q.set('dur_min', String(params.dur_min))
  if (params.dur_max) q.set('dur_max', String(params.dur_max))
  if (params.untagged) q.set('untagged', '1')
  if (params.favorite) q.set('favorite', '1')
  if (params.trashed) q.set('trashed', '1')
  if (params.missing) q.set('missing', '1')
  if (params.sort) q.set('sort', params.sort)
  if (params.limit) q.set('limit', String(params.limit))
  if (params.offset) q.set('offset', String(params.offset))
  const s = q.toString()
  return s ? `?${s}` : ''
}

const SINGLE_UPLOAD_MAX = 64 * 1024 * 1024

/** One asset a batch operation could not handle. */
export interface AssetItemFailure {
  id: string
  title: string
  error: string
}

/**
 * Address for embedding an asset in a note. Only public buckets have a lasting address of their own;
 * everything else goes through Dashbord, which never expires but needs access to it. Formats browsers
 * cannot show (TIFF, HEIC) use the converted preview.
 */
export function assetEmbedURL(it: AssetView): string {
  if (it.kind === 'image' && it.preview_url) return it.preview_url
  return it.public_url || `/api/assets/items/${encodeURIComponent(it.id)}/stream`
}

/** Full address for the clipboard. */
export function assetLink(it: AssetView): string {
  return it.public_url || new URL(`/api/assets/items/${encodeURIComponent(it.id)}/stream`, window.location.origin).href
}

/** True if an address only opens for people who can open this Dashbord. */
export const isPrivateAssetURL = (url: string) => url.startsWith('/') || url.startsWith(`${window.location.origin}/`)

/** Clipboard message that says when the copied address is not public. */
export const copiedLabel = (label: string, url: string) =>
  isPrivateAssetURL(url) ? `${label}（仅能访问本 Dashbord 的人可见）` : label

export const assetsApi = {
  capabilities: () => api<AssetCapabilities>('/api/assets/capabilities'),
  counts: () => api<AssetCounts>('/api/assets/counts'),

  listSources: () => api<AssetSource[]>('/api/assets/sources'),
  createSource: (body: Partial<AssetSource>) =>
    api<AssetSource>('/api/assets/sources', { method: 'POST', body: JSON.stringify(body) }),
  updateSource: (id: string, body: Partial<AssetSource>) =>
    api<AssetSource>(`/api/assets/sources/${encodeURIComponent(id)}`, { method: 'PATCH', body: JSON.stringify(body) }),
  deleteSource: (id: string, purgeIndex = false) =>
    api<{ ok: boolean }>(`/api/assets/sources/${encodeURIComponent(id)}?purge_index=${purgeIndex ? '1' : '0'}`, { method: 'DELETE' }),
  testSource: (id: string, checkWrite = false) =>
    api<{ ok: boolean; message: string }>(`/api/assets/sources/${encodeURIComponent(id)}/test?check_write=${checkWrite ? '1' : '0'}`, { method: 'POST' }),
  setLocalBinding: (id: string, body: { local_root_path: string; default_export_dir?: string; auto_scan_minutes?: number }) =>
    api<AssetSource>(`/api/assets/sources/${encodeURIComponent(id)}/local-binding`, { method: 'PUT', body: JSON.stringify(body) }),
  scanSource: (id: string, prefix = '') =>
    api<{ added: number; updated: number; skipped: number; missing: number; ignored: number }>(`/api/assets/sources/${encodeURIComponent(id)}/scan`, {
      method: 'POST',
      body: JSON.stringify({ prefix }),
    }),
  listIgnored: (id: string) => api<AssetIgnoredKey[]>(`/api/assets/sources/${encodeURIComponent(id)}/ignored`),
  restoreIgnored: (id: string, ids: string[]) =>
    api<{ restored: number }>(`/api/assets/sources/${encodeURIComponent(id)}/ignored/restore`, {
      method: 'POST',
      body: JSON.stringify({ ids }),
    }),
  browseSource: (id: string, prefix = '') =>
    api<BrowseResult>(`/api/assets/sources/${encodeURIComponent(id)}/browse?prefix=${encodeURIComponent(prefix)}`),

  listItems: (params: AssetFilterParams) =>
    api<{ items: AssetView[]; total: number }>(`/api/assets/items${buildQuery(params)}`),
  getItem: (id: string) =>
    api<{ item: AssetView; markers: AssetMarker[] }>(`/api/assets/items/${encodeURIComponent(id)}`),
  updateItem: (id: string, patch: Record<string, unknown>) =>
    api<AssetView>(`/api/assets/items/${encodeURIComponent(id)}`, { method: 'PATCH', body: JSON.stringify(patch) }),
  deleteItem: (id: string, opts?: { permanent?: boolean; deleteRemote?: boolean }) => {
    const q = new URLSearchParams()
    if (opts?.permanent) q.set('permanent', '1')
    if (opts?.deleteRemote) q.set('delete_remote', '1')
    const qs = q.toString()
    return api<{ ok: boolean }>(`/api/assets/items/${encodeURIComponent(id)}${qs ? '?' + qs : ''}`, { method: 'DELETE' })
  },
  restoreItem: (id: string) =>
    api<{ ok: boolean }>(`/api/assets/items/${encodeURIComponent(id)}/restore`, { method: 'POST' }),
  batchItems: (body: {
    ids: string[]
    action: string
    tag_ids?: string[]
    collection_id?: string
    license_type?: string
    target_source_id?: string
    target_prefix?: string
    delete_remote?: boolean
    /** delete: skip anything that is not (or no longer) in the trash / missing. */
    only?: 'trashed' | 'missing'
  }) => api<{ affected: number; failed?: AssetItemFailure[]; remote_deleted?: number; kept_files?: number }>('/api/assets/items/batch', { method: 'POST', body: JSON.stringify(body) }),
  playURL: (id: string, opts?: { expires_seconds?: number; download?: boolean }) =>
    api<{ url: string; public_url?: string; expires_in?: number; kind: string }>(`/api/assets/items/${encodeURIComponent(id)}/play-url`, {
      method: 'POST',
      body: JSON.stringify(opts || {}),
    }),
  probeItem: (id: string) =>
    api<AssetView>(`/api/assets/items/${encodeURIComponent(id)}/probe`, { method: 'POST' }),
  waveform: (id: string) =>
    api<{ peaks: number[] }>(`/api/assets/items/${encodeURIComponent(id)}/waveform`),

  // Smart upload: <= 64 MB uses single-shot XHR with real progress; > 64 MB uses chunked multipart
  // for BOTH S3 and local volumes with per-part retries (up to 3x) and AbortSignal cancellation.
  async uploadFile(
    file: File,
    opts: {
      sourceId: string
      sourceKind: 's3' | 'local'
      prefix?: string
      tagIds?: string[]
      collectionId?: string
      licenseType?: string
      signal?: AbortSignal
      onProgress?: (pct: number) => void
    },
  ): Promise<AssetView> {
    if (opts.signal?.aborted) {
      throw new DOMException('上传已取消', 'AbortError')
    }
    if (file.size <= SINGLE_UPLOAD_MAX) {
      const fd = new FormData()
      fd.append('file', file)
      fd.append('source_id', opts.sourceId)
      if (opts.prefix) fd.append('prefix', opts.prefix)
      if (opts.tagIds?.length) fd.append('tag_ids', JSON.stringify(opts.tagIds))
      if (opts.collectionId) fd.append('collection_id', opts.collectionId)
      if (opts.licenseType) fd.append('license_type', opts.licenseType)

      return await new Promise<AssetView>((resolve, reject) => {
        const xhr = new XMLHttpRequest()
        xhr.open('POST', '/api/assets/items/upload')
        xhr.withCredentials = true
        const onAbort = () => xhr.abort()
        opts.signal?.addEventListener('abort', onAbort, { once: true })
        xhr.upload.onprogress = (ev) => {
          if (ev.lengthComputable && ev.total > 0) {
            opts.onProgress?.(Math.min(98, Math.round((ev.loaded / ev.total) * 98)))
          }
        }
        xhr.onload = () => {
          opts.signal?.removeEventListener('abort', onAbort)
          if (xhr.status >= 200 && xhr.status < 300) {
            opts.onProgress?.(100)
            try {
              resolve(JSON.parse(xhr.responseText) as AssetView)
            } catch {
              reject(new Error('解析上传响应失败'))
            }
          } else {
            let msg = xhr.responseText
            try {
              msg = JSON.parse(xhr.responseText).error || msg
            } catch {
              // ignore
            }
            reject(new Error(msg || `上传失败 (${xhr.status})`))
          }
        }
        xhr.onerror = () => {
          opts.signal?.removeEventListener('abort', onAbort)
          reject(new Error('网络错误，上传失败'))
        }
        xhr.onabort = () => {
          opts.signal?.removeEventListener('abort', onAbort)
          reject(new DOMException('上传已取消', 'AbortError'))
        }
        xhr.send(fd)
      })
    }

    // Multipart chunked upload (supported for both S3 and local sources)
    const init = await api<{ upload_id: string; object_key: string; part_size: number }>('/api/assets/uploads/multipart/init', {
      method: 'POST',
      signal: opts.signal,
      body: JSON.stringify({
        source_id: opts.sourceId,
        filename: file.name,
        content_type: file.type,
        size_bytes: file.size,
        prefix: opts.prefix || '',
        tag_ids: opts.tagIds || [],
        collection_id: opts.collectionId || '',
        license_type: opts.licenseType || 'owned',
      }),
    })
    const partSize = init.part_size || 8 * 1024 * 1024
    const totalParts = Math.max(1, Math.ceil(file.size / partSize))
    let uploadedBytes = 0

    const uploadPartWithRetry = async (partNum: number, slice: Blob): Promise<void> => {
      const maxAttempts = 3
      let lastErr: unknown = null
      for (let attempt = 1; attempt <= maxAttempts; attempt++) {
        if (opts.signal?.aborted) {
          throw new DOMException('上传已取消', 'AbortError')
        }
        try {
          await new Promise<void>((resolve, reject) => {
            const xhr = new XMLHttpRequest()
            xhr.open('PUT', `/api/assets/uploads/multipart/${encodeURIComponent(init.upload_id)}/part/${partNum}`)
            xhr.withCredentials = true
            const onAbort = () => xhr.abort()
            opts.signal?.addEventListener('abort', onAbort, { once: true })
            xhr.upload.onprogress = (ev) => {
              if (ev.lengthComputable && file.size > 0) {
                const loaded = uploadedBytes + ev.loaded
                opts.onProgress?.(Math.min(96, Math.round((loaded / file.size) * 96)))
              }
            }
            xhr.onload = () => {
              opts.signal?.removeEventListener('abort', onAbort)
              if (xhr.status >= 200 && xhr.status < 300) {
                resolve()
              } else {
                reject(new Error(`分片 ${partNum}/${totalParts} 上传失败 (${xhr.status})`))
              }
            }
            xhr.onerror = () => {
              opts.signal?.removeEventListener('abort', onAbort)
              reject(new Error(`分片 ${partNum}/${totalParts} 网络错误`))
            }
            xhr.onabort = () => {
              opts.signal?.removeEventListener('abort', onAbort)
              reject(new DOMException('上传已取消', 'AbortError'))
            }
            xhr.send(slice)
          })
          return
        } catch (err) {
          if (err instanceof DOMException && err.name === 'AbortError') throw err
          lastErr = err
          if (attempt < maxAttempts) {
            await new Promise((r) => setTimeout(r, 600 * attempt))
          }
        }
      }
      throw lastErr instanceof Error ? lastErr : new Error(`分片 ${partNum}/${totalParts} 上传失败`)
    }

    try {
      for (let i = 0; i < totalParts; i++) {
        const start = i * partSize
        const end = Math.min(file.size, start + partSize)
        const slice = file.slice(start, end)
        await uploadPartWithRetry(i + 1, slice)
        uploadedBytes += end - start
        opts.onProgress?.(Math.min(97, Math.round((uploadedBytes / Math.max(1, file.size)) * 97)))
      }
      const done = await api<AssetView>(`/api/assets/uploads/multipart/${encodeURIComponent(init.upload_id)}/complete`, {
        method: 'POST',
        signal: opts.signal,
      })
      opts.onProgress?.(100)
      return done
    } catch (e) {
      void api(`/api/assets/uploads/multipart/${encodeURIComponent(init.upload_id)}`, { method: 'DELETE' }).catch(() => {})
      throw e
    }
  },

  listTagGroups: () => api<AssetTagGroup[]>('/api/assets/tag-groups'),
  createTagGroup: (body: { name: string; color?: string; sort_order?: number }) =>
    api<AssetTagGroup>('/api/assets/tag-groups', { method: 'POST', body: JSON.stringify(body) }),
  updateTagGroup: (id: string, body: { name?: string; color?: string; sort_order?: number }) =>
    api<AssetTagGroup>(`/api/assets/tag-groups/${encodeURIComponent(id)}`, { method: 'PATCH', body: JSON.stringify(body) }),
  deleteTagGroup: (id: string) =>
    api<{ ok: boolean }>(`/api/assets/tag-groups/${encodeURIComponent(id)}`, { method: 'DELETE' }),

  listTags: () => api<AssetTag[]>('/api/assets/tags'),
  createTag: (body: { name: string; group_id?: string; color?: string }) =>
    api<AssetTag>('/api/assets/tags', { method: 'POST', body: JSON.stringify(body) }),
  /** A new name gives the tag a new id; an existing name merges the two. */
  updateTag: (id: string, body: { name?: string; group_id?: string; color?: string; sort_order?: number }) =>
    api<AssetTag>(`/api/assets/tags/${encodeURIComponent(id)}`, { method: 'PATCH', body: JSON.stringify(body) }),
  deleteTag: (id: string) =>
    api<{ ok: boolean }>(`/api/assets/tags/${encodeURIComponent(id)}`, { method: 'DELETE' }),

  listCollections: (projectId?: string) =>
    api<AssetCollection[]>(`/api/assets/collections${projectId ? '?project_id=' + encodeURIComponent(projectId) : ''}`),
  createCollection: (body: { name: string; description?: string; pinned?: boolean; project_id?: string }) =>
    api<AssetCollection>('/api/assets/collections', { method: 'POST', body: JSON.stringify(body) }),
  updateCollection: (id: string, body: Partial<AssetCollection>) =>
    api<AssetCollection>(`/api/assets/collections/${encodeURIComponent(id)}`, { method: 'PATCH', body: JSON.stringify(body) }),
  deleteCollection: (id: string) =>
    api<{ ok: boolean }>(`/api/assets/collections/${encodeURIComponent(id)}`, { method: 'DELETE' }),
  /** before: the collection to put it in front of; empty for the end. */
  moveCollection: (id: string, before: string) =>
    api<{ ok: boolean }>(`/api/assets/collections/${encodeURIComponent(id)}/move`, { method: 'POST', body: JSON.stringify({ before }) }),
  /** before: an asset id, 'first', or empty for the end. */
  moveCollectionItems: (id: string, assetIds: string[], before: string) =>
    api<{ ok: boolean }>(`/api/assets/collections/${encodeURIComponent(id)}/items/move`, {
      method: 'POST',
      body: JSON.stringify({ asset_ids: assetIds, before }),
    }),
  addCollectionItems: (id: string, assetIds: string[]) =>
    api<{ ok: boolean }>(`/api/assets/collections/${encodeURIComponent(id)}/items`, {
      method: 'POST',
      body: JSON.stringify({ asset_ids: assetIds }),
    }),
  removeCollectionItems: (id: string, assetIds: string[]) =>
    api<{ ok: boolean }>(`/api/assets/collections/${encodeURIComponent(id)}/items`, {
      method: 'DELETE',
      body: JSON.stringify({ asset_ids: assetIds }),
    }),
  collectionCredits: (id: string) =>
    api<{ text: string; count: number; warnings: string[] }>(`/api/assets/collections/${encodeURIComponent(id)}/credits`),
  collectionManifest: (id: string, layout: 'by_kind' | 'flat_numbered' = 'by_kind') =>
    api<{ collection: string; markdown: string; count: number }>(
      `/api/assets/collections/${encodeURIComponent(id)}/manifest?layout=${encodeURIComponent(layout)}`,
    ),
  exportCollectionLocal: (
    id: string,
    body: { target_dir: string; layout: 'by_kind' | 'flat_numbered'; local_mode: 'symlink' | 'copy'; include_manifest?: boolean },
  ) =>
    api<{
      target_dir: string
      exported: number
      linked: number
      skipped: number
      failed: number
      manifest_path?: string
      items: { asset_id: string; title: string; rel_path: string; status: string; error?: string }[]
    }>(`/api/assets/collections/${encodeURIComponent(id)}/export-local`, {
      method: 'POST',
      body: JSON.stringify(body),
    }),
  importFromCollect: (
    collectItemId: string,
    body: { source_id: string; prefix?: string; tag_ids?: string[]; collection_id?: string; license_type?: string },
  ) =>
    api<AssetView>(`/api/assets/from-collect/${encodeURIComponent(collectItemId)}`, {
      method: 'POST',
      body: JSON.stringify(body),
    }),

  listMarkers: (assetId: string) => api<AssetMarker[]>(`/api/assets/items/${encodeURIComponent(assetId)}/markers`),
  createMarker: (assetId: string, body: { start_ms: number; end_ms?: number; label: string; color?: string; note?: string }) =>
    api<AssetMarker>(`/api/assets/items/${encodeURIComponent(assetId)}/markers`, { method: 'POST', body: JSON.stringify(body) }),
  deleteMarker: (markerId: string) =>
    api<{ ok: boolean }>(`/api/assets/markers/${encodeURIComponent(markerId)}`, { method: 'DELETE' }),

  listSavedFilters: () => api<AssetSavedFilter[]>('/api/assets/saved-filters'),
  createSavedFilter: (body: { name: string; query: Record<string, unknown> }) =>
    api<AssetSavedFilter>('/api/assets/saved-filters', { method: 'POST', body: JSON.stringify(body) }),
  updateSavedFilter: (id: string, body: { name?: string; query?: Record<string, unknown> }) =>
    api<AssetSavedFilter>(`/api/assets/saved-filters/${encodeURIComponent(id)}`, { method: 'PATCH', body: JSON.stringify(body) }),
  deleteSavedFilter: (id: string) =>
    api<{ ok: boolean }>(`/api/assets/saved-filters/${encodeURIComponent(id)}`, { method: 'DELETE' }),

  clearCache: () => api<{ ok: boolean }>('/api/assets/cache', { method: 'DELETE' }),

  // Phase 3: AI Vision Tagging (user-triggered only)
  aiTagItem: (id: string, apply = false) =>
    api<{ suggestion: AITagSuggestion; item?: AssetView }>(`/api/assets/items/${encodeURIComponent(id)}/ai-tag`, {
      method: 'POST',
      body: JSON.stringify({ apply }),
    }),
  batchAITag: (ids: string[], apply = true) =>
    api<{
      succeeded: number
      total: number
      results: { asset_id: string; ok: boolean; error?: string; suggestion?: AITagSuggestion }[]
    }>('/api/assets/items/batch-ai-tag', {
      method: 'POST',
      body: JSON.stringify({ ids, apply }),
    }),

  // Phase 3: Storage Analytics & SHA-256 Deduplication
  storageAnalytics: () => api<AssetStorageAnalytics>('/api/assets/analytics/storage'),
  duplicateGroups: () => api<{ groups: AssetDuplicateGroup[]; total_groups: number; reclaimable_bytes: number }>('/api/assets/analytics/duplicates'),
  mergeDuplicates: (body: { keep_id: string; remove_ids: string[]; delete_remote?: boolean }) =>
    api<{ item: AssetView; merged: number; remote_deleted: number; failed: AssetItemFailure[] }>('/api/assets/analytics/duplicates/merge', {
      method: 'POST',
      body: JSON.stringify(body),
    }),
  backfillSHA256: (body?: { source_id?: string; limit?: number }) =>
    api<{ updated: number; skipped: number; failed: number }>('/api/assets/analytics/backfill-sha256', {
      method: 'POST',
      body: JSON.stringify(body || {}),
    }),

  // Phase 3B: Background jobs
  listJobs: () => api<AssetJob[]>('/api/assets/jobs'),
  getJob: (jobId: string) => api<AssetJob>(`/api/assets/jobs/${encodeURIComponent(jobId)}`),
  cancelJob: (jobId: string) => api<AssetJob>(`/api/assets/jobs/${encodeURIComponent(jobId)}/cancel`, { method: 'POST' }),
  startScanJob: (sourceId: string, prefix = '') =>
    api<AssetJob>('/api/assets/jobs/scan', { method: 'POST', body: JSON.stringify({ source_id: sourceId, prefix }) }),
  startAITagJob: (ids: string[], apply = true) =>
    api<AssetJob>('/api/assets/jobs/ai-tag', { method: 'POST', body: JSON.stringify({ ids, apply }) }),
  startProbeJob: (body: { ids?: string[]; source_id?: string }) =>
    api<AssetJob>('/api/assets/jobs/probe', { method: 'POST', body: JSON.stringify(body) }),
  startBackfillSHA256Job: (body?: { source_id?: string; limit?: number }) =>
    api<AssetJob>('/api/assets/jobs/backfill-sha256', { method: 'POST', body: JSON.stringify(body || {}) }),

  // Phase 4A: Usages reverse lookup
  itemUsages: (id: string) => api<AssetUsages>(`/api/assets/items/${encodeURIComponent(id)}/usages`),

  // Phase 4B: Perceptual similar image search
  findSimilarItem: (id: string, threshold = 8, limit = 24) =>
    api<{ asset_id: string; threshold: number; matches: SimilarImageMatch[] }>(
      `/api/assets/items/${encodeURIComponent(id)}/similar?threshold=${threshold}&limit=${limit}`,
    ),
  analyticsSimilar: (threshold = 8, limit = 50) =>
    api<SimilarAnalytics>(`/api/assets/analytics/similar?threshold=${threshold}&limit=${limit}`),
  backfillSimilarHashes: () =>
    api<{ computed: number; failed: number; total: number }>('/api/assets/analytics/similar/backfill', { method: 'POST' }),
}
