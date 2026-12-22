/*
 * One-time cleanup after the standalone phone shell ("#m/...") was removed
 * (docs/plans/shell-convergence.md §6 C1). Delete this file at C8.
 *
 * The phone shell queued offline writes (new notes and todos, note edits) in IndexedDB
 * "dashbord-mobile". Unsent entries are replayed once, in order, with their original
 * Idempotency-Key: the server answers a request it already applied from its idempotency record,
 * so nothing is written twice. A note edit refused with 409 note_conflict is kept as a separate
 * copy, as the phone shell did. Afterwards the database and the dashbord_mobile_* keys are removed.
 *
 * When the server or the network is unavailable the drain stops and leaves everything in place for
 * the next start.
 */

interface OutboxEntry {
  id: string
  kind: 'note.create' | 'note.update' | 'todo.create'
  method: 'POST' | 'PUT'
  path: string
  body: Record<string, unknown>
  label: string
  noteId?: string
  created_at: number
}

const DB_NAME = 'dashbord-mobile'
const STORE = 'outbox'
const KEY_PREFIX = 'dashbord_mobile_'
const BASE_PREFIX = 'dashbord_mobile_note_base:'
const LEGACY_BACKUP_PREFIX = 'dashbord_mobile_note_pending:'
const SEND_TIMEOUT_MS = 20000

type SendResult = { kind: 'ok'; json: any } | { kind: 'http'; status: number; json: any; message: string } | { kind: 'network'; message: string }

async function send(method: string, path: string, body: unknown, key: string): Promise<SendResult> {
  const ctl = new AbortController()
  const timer = setTimeout(() => ctl.abort(), SEND_TIMEOUT_MS)
  try {
    const res = await fetch(path, {
      method,
      signal: ctl.signal,
      credentials: 'same-origin',
      headers: { 'Content-Type': 'application/json', 'Idempotency-Key': key },
      body: body === undefined ? undefined : JSON.stringify(body),
    })
    const text = await res.text()
    let json: any = null
    try {
      json = text ? JSON.parse(text) : null
    } catch {
      json = null
    }
    if (res.ok) return { kind: 'ok', json }
    return { kind: 'http', status: res.status, json, message: (json && json.error) || text.trim() || `HTTP ${res.status}` }
  } catch (e: any) {
    return { kind: 'network', message: ctl.signal.aborted ? '请求超时' : e?.message || '网络错误' }
  } finally {
    clearTimeout(timer)
  }
}

function transient(r: SendResult): boolean {
  return r.kind === 'network' || (r.kind === 'http' && (r.status === 401 || r.status === 408 || r.status === 429 || r.status >= 500))
}

function noteTitleOf(n: { title?: string; content?: string }): string {
  const t = (n.title || '').trim()
  if (t) return t
  const line = (n.content || '').split('\n').find((l) => l.trim())
  return (line || '无标题').replace(/^#+\s*/, '').slice(0, 40)
}

function readLocal(key: string): string {
  try {
    return localStorage.getItem(key) || ''
  } catch {
    return ''
  }
}

function localKeys(prefix: string): string[] {
  const out: string[] = []
  try {
    for (let i = 0; i < localStorage.length; i++) {
      const k = localStorage.key(i)
      if (k && k.startsWith(prefix)) out.push(k)
    }
  } catch {
    // ignore
  }
  return out
}

async function databaseExists(): Promise<boolean> {
  if (typeof indexedDB === 'undefined') return false
  if (typeof indexedDB.databases !== 'function') return true // cannot tell: open it (an empty one is deleted below)
  try {
    return (await indexedDB.databases()).some((d) => d.name === DB_NAME)
  } catch {
    return true
  }
}

function openDB(): Promise<IDBDatabase | null> {
  return new Promise((resolve) => {
    try {
      const req = indexedDB.open(DB_NAME)
      req.onupgradeneeded = () => {
        if (!req.result.objectStoreNames.contains(STORE)) req.result.createObjectStore(STORE, { keyPath: 'id' })
      }
      req.onsuccess = () => resolve(req.result)
      req.onerror = () => resolve(null)
      req.onblocked = () => resolve(null)
    } catch {
      resolve(null)
    }
  })
}

function loadAll(db: IDBDatabase): Promise<OutboxEntry[]> {
  return new Promise((resolve) => {
    try {
      if (!db.objectStoreNames.contains(STORE)) return resolve([])
      const req = db.transaction(STORE, 'readonly').objectStore(STORE).getAll()
      req.onsuccess = () => resolve((req.result as OutboxEntry[]) || [])
      req.onerror = () => resolve([])
    } catch {
      resolve([])
    }
  })
}

function removeEntry(db: IDBDatabase, id: string): Promise<void> {
  return new Promise((resolve) => {
    try {
      const t = db.transaction(STORE, 'readwrite')
      t.objectStore(STORE).delete(id)
      t.oncomplete = () => resolve()
      t.onerror = () => resolve()
      t.onabort = () => resolve()
    } catch {
      resolve()
    }
  })
}

function deleteDB(): Promise<void> {
  return new Promise((resolve) => {
    try {
      const req = indexedDB.deleteDatabase(DB_NAME)
      req.onsuccess = () => resolve()
      req.onerror = () => resolve()
      req.onblocked = () => resolve()
    } catch {
      resolve()
    }
  })
}

/** Unsent note edits that an early phone-shell build kept in localStorage, as outbox entries. */
function legacyBackups(): OutboxEntry[] {
  const out: OutboxEntry[] = []
  for (const k of localKeys(LEGACY_BACKUP_PREFIX)) {
    const id = k.slice(LEGACY_BACKUP_PREFIX.length)
    try {
      const b = JSON.parse(readLocal(k) || 'null') as { base?: string; patch?: Record<string, unknown> } | null
      if (!b?.patch || !Object.keys(b.patch).length) continue
      if (b.base && !readLocal(BASE_PREFIX + id)) localStorage.setItem(BASE_PREFIX + id, b.base)
      out.push({
        id: `legacy-${id}`,
        kind: 'note.update',
        method: 'PUT',
        path: `/api/notes/${encodeURIComponent(id)}`,
        body: b.patch,
        label: `修改笔记：${noteTitleOf(b.patch as { title?: string; content?: string })}`,
        noteId: id,
        created_at: 0,
      })
    } catch {
      // ignore a corrupt backup
    }
  }
  return out
}

/** 409 on a note edit: keep the phone's text as its own note (the server version stays). */
async function keepConflictCopy(e: OutboxEntry): Promise<SendResult | { kind: 'copied'; title: string }> {
  const cur = await send('GET', `/api/notes/${e.noteId}`, undefined, e.id)
  if (cur.kind !== 'ok' && transient(cur)) return cur
  const server = cur.kind === 'ok' ? cur.json : null
  const patch = e.body as { title?: string; content?: string }
  const title = `${noteTitleOf({ title: patch.title ?? server?.title, content: patch.content ?? server?.content })}（手机冲突副本）`
  const copy = await send('POST', '/api/notes', { title, content: patch.content ?? server?.content ?? '', icon: server?.icon || '', parent_id: server?.parent_id || '' }, `${e.id}:copy`)
  return copy.kind === 'ok' ? { kind: 'copied', title } : copy
}

export interface DrainReport {
  sent: number
  copies: string[]
  failed: string[]
  /** Stopped early (offline / locked); left in place for the next start. */
  deferred: boolean
}

let running: Promise<DrainReport | null> | null = null

/** Replays and removes the phone shell's leftovers; null when there was nothing to do. */
export function drainLegacyOutbox(): Promise<DrainReport | null> {
  if (!running) running = run().finally(() => (running = null))
  return running
}

async function run(): Promise<DrainReport | null> {
  const hasKeys = localKeys(KEY_PREFIX).length > 0
  const hasDB = await databaseExists()
  if (!hasKeys && !hasDB) return null
  const db = hasDB ? await openDB() : null
  const stored = db ? await loadAll(db) : []
  const entries = [...legacyBackups(), ...stored.sort((a, b) => a.created_at - b.created_at)]
  const report: DrainReport = { sent: 0, copies: [], failed: [], deferred: false }
  for (const e of entries) {
    let body = e.body
    if (e.kind === 'note.update' && e.noteId) {
      const base = readLocal(BASE_PREFIX + e.noteId)
      if (base) body = { ...e.body, base_updated_at: base }
    }
    let r: SendResult | { kind: 'copied'; title: string } = await send(e.method, e.path, body, e.id)
    if (r.kind === 'http' && r.status === 409 && r.json?.code === 'note_conflict') r = await keepConflictCopy(e)
    if (r.kind !== 'copied' && transient(r)) {
      report.deferred = true
      break
    }
    if (r.kind === 'copied') report.copies.push(r.title)
    else if (r.kind === 'ok') report.sent++
    else report.failed.push(`${e.label}（${r.message}）`)
    if (db && !e.id.startsWith('legacy-')) await removeEntry(db, e.id)
    if (e.id.startsWith('legacy-')) localStorage.removeItem(LEGACY_BACKUP_PREFIX + e.noteId)
  }
  db?.close()
  if (report.deferred) return report
  await deleteDB()
  for (const k of localKeys(KEY_PREFIX)) localStorage.removeItem(k)
  return entries.length ? report : null
}

/** The toast text for a finished drain. */
export function drainMessage(r: DrainReport): { text: string; isError: boolean } {
  const parts = [`已补发手机端离线记录 ${r.sent} 条`]
  if (r.copies.length) parts.push(`${r.copies.length} 条与其他设备的修改冲突，已另存为副本：${r.copies.join('、')}`)
  if (r.failed.length) parts.push(`${r.failed.length} 条被服务器拒绝：${r.failed.join('、')}`)
  return { text: parts.join('；'), isError: r.failed.length > 0 }
}
