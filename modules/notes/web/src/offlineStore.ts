import { capturesApi, notesApi, type Note } from './api'

/**
 * 笔记专用本机离线缓存与可重放操作队列（Phase 7）：
 * - 按站点 origin 隔离存储；
 * - 严格禁止明文缓存受保护/加锁笔记；
 * - 清理可重建缓存时绝不驱逐未提交操作或本机草稿。
 */

export type OfflinePolicyMode = 'on_demand' | 'folders' | 'full'

export interface OfflinePolicy {
  mode: OfflinePolicyMode
  folderIds: string[]
  lastSyncedAt: number
  cachedCount: number
  cachedBytes: number
}

export interface OfflineOp {
  opId: string
  kind: 'create_note' | 'capture_flash' | 'organize_capture'
  payload: Record<string, unknown>
  createdAt: number
  retries: number
  status: 'queued' | 'failed'
  lastError?: string
}

const scopeKey = () => (typeof location !== 'undefined' ? location.origin : 'local')
const POLICY_KEY = () => `dashbord_notes_v2_offline_policy:${scopeKey()}`
const CACHE_KEY = () => `dashbord_notes_v2_offline_cache:${scopeKey()}`
const QUEUE_KEY = () => `dashbord_notes_v2_offline_queue:${scopeKey()}`

const DEFAULT_POLICY: OfflinePolicy = {
  mode: 'on_demand',
  folderIds: [],
  lastSyncedAt: 0,
  cachedCount: 0,
  cachedBytes: 0,
}

export function loadOfflinePolicy(): OfflinePolicy {
  try {
    const raw = localStorage.getItem(POLICY_KEY())
    if (!raw) return DEFAULT_POLICY
    return { ...DEFAULT_POLICY, ...(JSON.parse(raw) as Partial<OfflinePolicy>) }
  } catch {
    return DEFAULT_POLICY
  }
}

export function saveOfflinePolicy(p: OfflinePolicy): void {
  try {
    localStorage.setItem(POLICY_KEY(), JSON.stringify(p))
  } catch {
    // ignore quota errors
  }
}

/** 仅缓存非加锁笔记的正文副本到本机离线缓存，返回覆盖篇数与字节数。 */
export async function warmOfflineCache(notes: Note[], policy: OfflinePolicy): Promise<OfflinePolicy> {
  const folderSet = new Set(policy.folderIds)
  const byId = new Map(notes.map((n) => [n.id, n]))
  const inSelectedFolder = (n: Note): boolean => {
    let cur: Note | undefined = n
    for (let i = 0; cur && i < 32; i++) {
      if (folderSet.has(cur.id)) return true
      cur = cur.parent_id ? byId.get(cur.parent_id) : undefined
    }
    return false
  }

  let targets = notes.filter((n) => !n.locked && !n.deleted_at)
  if (policy.mode === 'on_demand') {
    targets = targets.slice(0, 30)
  } else if (policy.mode === 'folders') {
    targets = targets.filter(inSelectedFolder)
  }

  const cache: Record<string, { id: string; title: string; content: string; tags: string[]; updated_at: string }> = {}
  let bytes = 0
  for (const t of targets.slice(0, 200)) {
    try {
      const full = await notesApi.get(t.id)
      if (full.locked) continue // 双重核验：加密笔记绝不明文缓存
      const entry = { id: full.id, title: full.title, content: full.content, tags: full.tags || [], updated_at: full.updated_at }
      const size = JSON.stringify(entry).length
      if (bytes + size > 3 * 1024 * 1024) break // 控制 localStorage 峰值在 3 MiB 以内
      cache[full.id] = entry
      bytes += size
    } catch {
      // ignore single fetch failures while warming
    }
  }

  try {
    localStorage.setItem(CACHE_KEY(), JSON.stringify(cache))
  } catch {
    // ignore quota errors
  }
  const next: OfflinePolicy = {
    ...policy,
    lastSyncedAt: Date.now(),
    cachedCount: Object.keys(cache).length,
    cachedBytes: bytes,
  }
  saveOfflinePolicy(next)
  return next
}

/** 仅清理可重建的离线只读缓存，绝不删除待提交操作队列或未保存草稿。 */
export function clearRebuildableOfflineCache(): OfflinePolicy {
  try {
    localStorage.removeItem(CACHE_KEY())
  } catch {
    // ignore
  }
  const next = { ...loadOfflinePolicy(), cachedCount: 0, cachedBytes: 0 }
  saveOfflinePolicy(next)
  return next
}

export function listOfflineOps(): OfflineOp[] {
  try {
    const raw = localStorage.getItem(QUEUE_KEY())
    if (!raw) return []
    const arr = JSON.parse(raw)
    return Array.isArray(arr) ? arr : []
  } catch {
    return []
  }
}

function saveOfflineOps(ops: OfflineOp[]): void {
  try {
    localStorage.setItem(QUEUE_KEY(), JSON.stringify(ops))
  } catch {
    // ignore
  }
}

export function enqueueOfflineOp(kind: OfflineOp['kind'], payload: Record<string, unknown>, opId?: string): OfflineOp {
  const id =
    opId ||
    (typeof crypto !== 'undefined' && typeof crypto.randomUUID === 'function'
      ? crypto.randomUUID()
      : 'op-' + Date.now().toString(36) + '-' + Math.random().toString(36).slice(2))
  const ops = listOfflineOps()
  if (ops.some((o) => o.opId === id)) {
    return ops.find((o) => o.opId === id)!
  }
  const op: OfflineOp = { opId: id, kind, payload, createdAt: Date.now(), retries: 0, status: 'queued' }
  saveOfflineOps([...ops, op])
  return op
}

/** 按入队顺序重放离线操作，使用幂等 capture_id / opId 防止重复生成。 */
export async function flushOfflineOps(): Promise<{ succeeded: number; remaining: number }> {
  const ops = listOfflineOps()
  if (!ops.length) return { succeeded: 0, remaining: 0 }
  const remaining: OfflineOp[] = []
  let succeeded = 0

  for (const op of ops) {
    try {
      if (op.kind === 'capture_flash') {
        await capturesApi.create({
          capture_id: op.opId,
          mode: 'flash',
          captured_date: String(op.payload.captured_date || ''),
          content: String(op.payload.content || ''),
          source: 'offline_queue',
        })
      } else if (op.kind === 'create_note') {
        await notesApi.create({
          title: String(op.payload.title || '离线笔记'),
          content: String(op.payload.content || ''),
        })
      } else if (op.kind === 'organize_capture') {
        await capturesApi.organize(String(op.payload.capture_id || ''), {
          action_kind: op.payload.action_kind as 'extract' | 'move' | 'append' | 'done' | 'archive' | 'reopen',
          target_title: op.payload.target_title ? String(op.payload.target_title) : undefined,
        })
      }
      succeeded++
    } catch (e: any) {
      remaining.push({
        ...op,
        retries: op.retries + 1,
        status: op.retries >= 4 ? 'failed' : 'queued',
        lastError: e?.message || '重放失败',
      })
    }
  }
  saveOfflineOps(remaining)
  return { succeeded, remaining: remaining.length }
}
