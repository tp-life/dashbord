/**
 * Offline outbox for the phone shell: writes (new notes and todos, note edits) are queued on the
 * device in IndexedDB and sent in order when the server is reachable. Every entry carries an
 * Idempotency-Key, so a request whose reply got lost is replayed by the server, never applied twice.
 *
 * Note edits are guarded with base_updated_at (the version the edits were made on): when the note
 * changed elsewhere meanwhile the server answers 409 note_conflict and the local text is kept as a
 * separate copy instead of overwriting the newer version.
 *
 * Multi-device sync policy (AGENTS.md 1.1-3 — explicitly excluded): the outbox is device-local
 * transient state (browser storage on the phone), the same as an unsent draft.
 */
import { useSyncExternalStore } from 'react'

export type OutboxKind = 'note.create' | 'note.update' | 'todo.create'

export interface OutboxEntry {
  /** Also the Idempotency-Key. */
  id: string
  kind: OutboxKind
  method: 'POST' | 'PUT'
  path: string
  body: Record<string, unknown>
  /** What the user sees in the pending list. */
  label: string
  /** Unsent entries with the same key are merged (a note's successive edits). */
  coalesce?: string
  /** note.update: the note being edited. */
  noteId?: string
  created_at: number
  attempts: number
  last_error?: string
}

export type OutboxResult =
  | { type: 'done'; entry: OutboxEntry; response: any }
  | { type: 'failed'; entry: OutboxEntry; error: string }
  | { type: 'conflict'; entry: OutboxEntry; copy: { id: string; title: string } }

export interface OutboxState {
  entries: OutboxEntry[]
  sending: boolean
  /** The session expired: queued writes wait for a new login. */
  authRequired: boolean
  ready: boolean
}

const DB_NAME = 'dashbord-mobile'
const STORE = 'outbox'
const BASE_PREFIX = 'dashbord_mobile_note_base:'
const LEGACY_BACKUP_PREFIX = 'dashbord_mobile_note_pending:'
const SEND_TIMEOUT_MS = 20000
const RETRY_MS = 30000

// ---------------------------------------------------------------- ids

export function newKey(): string {
  try {
    if (typeof crypto.randomUUID === 'function') return crypto.randomUUID()
  } catch {
    // randomUUID needs a secure context; getRandomValues does not
  }
  const b = new Uint8Array(16)
  crypto.getRandomValues(b)
  return Array.from(b, (x) => x.toString(16).padStart(2, '0')).join('')
}

// ---------------------------------------------------------------- note base versions

/** The server version (updated_at) the next edit of a note is based on. */
export function getNoteBase(id: string): string {
  try {
    return localStorage.getItem(BASE_PREFIX + id) || ''
  } catch {
    return ''
  }
}

export function setNoteBase(id: string, updatedAt: string) {
  try {
    if (updatedAt) localStorage.setItem(BASE_PREFIX + id, updatedAt)
    else localStorage.removeItem(BASE_PREFIX + id)
  } catch {
    // ignore
  }
}

// ---------------------------------------------------------------- persistence

let dbp: Promise<IDBDatabase | null> | null = null

function openDB(): Promise<IDBDatabase | null> {
  if (dbp) return dbp
  dbp = new Promise((resolve) => {
    try {
      const req = indexedDB.open(DB_NAME, 1)
      req.onupgradeneeded = () => {
        if (!req.result.objectStoreNames.contains(STORE)) req.result.createObjectStore(STORE, { keyPath: 'id' })
      }
      req.onsuccess = () => resolve(req.result)
      req.onerror = () => resolve(null)
      req.onblocked = () => resolve(null)
    } catch {
      resolve(null) // private mode / unsupported: fall back to memory for this session
    }
  })
  return dbp
}

async function tx(mode: IDBTransactionMode, fn: (s: IDBObjectStore) => void): Promise<void> {
  const db = await openDB()
  if (!db) return
  await new Promise<void>((resolve) => {
    try {
      const t = db.transaction(STORE, mode)
      fn(t.objectStore(STORE))
      t.oncomplete = () => resolve()
      t.onerror = () => resolve()
      t.onabort = () => resolve()
    } catch {
      resolve()
    }
  })
}

async function loadAll(): Promise<OutboxEntry[]> {
  const db = await openDB()
  if (!db) return []
  return new Promise((resolve) => {
    try {
      const req = db.transaction(STORE, 'readonly').objectStore(STORE).getAll()
      req.onsuccess = () => resolve((req.result as OutboxEntry[]) || [])
      req.onerror = () => resolve([])
    } catch {
      resolve([])
    }
  })
}

const persist = (e: OutboxEntry) => tx('readwrite', (s) => s.put(e))
const unpersist = (id: string) => tx('readwrite', (s) => s.delete(id))

// ---------------------------------------------------------------- state

let state: OutboxState = { entries: [], sending: false, authRequired: false, ready: false }
const listeners = new Set<() => void>()
const resultListeners = new Set<(r: OutboxResult) => void>()
/** Id of the entry being sent: never merged into or removed while in flight. */
let inFlight = ''
let retryTimer: ReturnType<typeof setTimeout> | undefined

function setState(patch: Partial<OutboxState>) {
  state = { ...state, ...patch }
  listeners.forEach((l) => l())
}

function emit(r: OutboxResult) {
  resultListeners.forEach((l) => l(r))
}

function sorted(list: OutboxEntry[]): OutboxEntry[] {
  return [...list].sort((a, b) => a.created_at - b.created_at)
}

export function subscribeOutbox(fn: () => void): () => void {
  listeners.add(fn)
  return () => listeners.delete(fn)
}

export function getOutboxState(): OutboxState {
  return state
}

export function useOutbox(): OutboxState {
  return useSyncExternalStore(subscribeOutbox, getOutboxState)
}

/** Results of sent entries (done / failed / conflict), for pages that track their own writes. */
export function onOutboxResult(fn: (r: OutboxResult) => void): () => void {
  resultListeners.add(fn)
  return () => resultListeners.delete(fn)
}

/** The queued (not yet confirmed) edit of a note, if any. */
export function pendingNoteEdit(noteId: string): OutboxEntry | undefined {
  return state.entries.find((e) => e.kind === 'note.update' && e.noteId === noteId)
}

// ---------------------------------------------------------------- queueing

export interface EnqueueInput {
  kind: OutboxKind
  method: 'POST' | 'PUT'
  path: string
  body: Record<string, unknown>
  label: string
  coalesce?: string
  noteId?: string
}

let deferTimer: ReturnType<typeof setTimeout> | undefined

/**
 * Queues a write (stored on the device at once) and sends it right away, or after `delayMs` of
 * quiet when edits arrive in bursts (typing). Returns the stored entry.
 */
export async function enqueue(input: EnqueueInput, opts: { delayMs?: number } = {}): Promise<OutboxEntry> {
  await init()
  let entry: OutboxEntry | undefined
  if (input.coalesce) {
    const prev = state.entries.find((e) => e.coalesce === input.coalesce && e.id !== inFlight)
    if (prev) {
      // Unsent edit of the same note: merge the patches, keep its place in the queue.
      entry = { ...prev, body: { ...prev.body, ...input.body }, label: input.label, last_error: undefined }
    }
  }
  if (!entry) entry = { ...input, id: newKey(), created_at: Date.now(), attempts: 0 }
  const e = entry
  setState({ entries: sorted([...state.entries.filter((x) => x.id !== e.id), e]) })
  await persist(e)
  clearTimeout(deferTimer)
  if (opts.delayMs && opts.delayMs > 0) deferTimer = setTimeout(() => void flush(), opts.delayMs)
  else void flush()
  return e
}

/** Drops a queued entry (the user gave up on it). */
export async function discard(id: string) {
  if (id === inFlight) return
  setState({ entries: state.entries.filter((e) => e.id !== id) })
  await unpersist(id)
}

async function remove(id: string) {
  setState({ entries: state.entries.filter((e) => e.id !== id) })
  await unpersist(id)
}

async function update(e: OutboxEntry) {
  setState({ entries: state.entries.map((x) => (x.id === e.id ? e : x)) })
  await persist(e)
}

// ---------------------------------------------------------------- sending

type SendResult =
  | { kind: 'ok'; status: number; json: any }
  | { kind: 'http'; status: number; json: any; message: string }
  | { kind: 'network'; message: string }

async function send(method: string, path: string, body: unknown, key: string): Promise<SendResult> {
  const ctl = new AbortController()
  const timer = setTimeout(() => ctl.abort(), SEND_TIMEOUT_MS)
  try {
    const res = await fetch(path, {
      method,
      signal: ctl.signal,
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
    if (res.ok) return { kind: 'ok', status: res.status, json }
    return { kind: 'http', status: res.status, json, message: (json && json.error) || text.trim() || `HTTP ${res.status}` }
  } catch (e: any) {
    return { kind: 'network', message: ctl.signal.aborted ? '请求超时' : e?.message || '网络错误' }
  } finally {
    clearTimeout(timer)
  }
}

/** Errors worth retrying later: the server or the network is unavailable for now. */
function transient(r: SendResult): boolean {
  return r.kind === 'network' || (r.kind === 'http' && (r.status === 401 || r.status === 408 || r.status === 429 || r.status >= 500))
}

function noteTitleOf(n: { title?: string; content?: string }): string {
  const t = (n.title || '').trim()
  if (t) return t
  const line = (n.content || '').split('\n').find((l) => l.trim())
  return (line || '无标题').replace(/^#+\s*/, '').slice(0, 40)
}

/** 409 on a note edit: keep the phone's text as its own note, then adopt the server version. */
async function resolveConflict(e: OutboxEntry, serverUpdatedAt: string): Promise<SendResult | { kind: 'copied'; copy: { id: string; title: string } }> {
  const cur = await send('GET', `/api/notes/${e.noteId}`, undefined, e.id)
  const server = cur.kind === 'ok' ? cur.json : null
  if (cur.kind !== 'ok' && transient(cur)) return cur
  const patch = e.body as { title?: string; content?: string }
  const title = `${noteTitleOf({ title: patch.title ?? server?.title, content: patch.content ?? server?.content })}（手机冲突副本）`
  const copy = await send(
    'POST',
    '/api/notes',
    { title, content: patch.content ?? server?.content ?? '', icon: server?.icon || '', parent_id: server?.parent_id || '' },
    `${e.id}:copy`,
  )
  if (copy.kind !== 'ok') return copy
  if (e.noteId) setNoteBase(e.noteId, server?.updated_at || serverUpdatedAt)
  return { kind: 'copied', copy: { id: copy.json.id, title } }
}

let flushing: Promise<void> | null = null

/** Sends queued entries in order until the queue is empty or the server is unreachable. */
export function flush(): Promise<void> {
  if (flushing) return flushing
  flushing = (async () => {
    await init()
    clearTimeout(retryTimer)
    clearTimeout(deferTimer)
    setState({ sending: true })
    let blocked = false
    try {
      for (;;) {
        const e = state.entries[0]
        if (!e) break
        inFlight = e.id
        let body = e.body
        if (e.kind === 'note.update' && e.noteId) {
          const base = getNoteBase(e.noteId)
          body = base ? { ...e.body, base_updated_at: base } : e.body
        }
        let r: SendResult | { kind: 'copied'; copy: { id: string; title: string } } = await send(e.method, e.path, body, e.id)
        if (r.kind === 'http' && r.status === 409 && r.json?.code === 'note_conflict') {
          r = await resolveConflict(e, r.json.updated_at || '')
        }
        if (r.kind === 'copied') {
          await remove(e.id)
          emit({ type: 'conflict', entry: e, copy: r.copy })
          continue
        }
        if (r.kind === 'ok') {
          if (e.kind === 'note.update' && e.noteId && r.json?.updated_at) setNoteBase(e.noteId, r.json.updated_at)
          await remove(e.id)
          setState({ authRequired: false })
          emit({ type: 'done', entry: e, response: r.json })
          continue
        }
        if (transient(r)) {
          await update({ ...e, attempts: e.attempts + 1, last_error: r.message })
          setState({ authRequired: r.kind === 'http' && r.status === 401 })
          blocked = true
          break
        }
        // Refused for good (validation, the note was deleted…): tell the user and move on.
        await remove(e.id)
        emit({ type: 'failed', entry: e, error: r.message })
      }
    } finally {
      inFlight = ''
      setState({ sending: false })
      flushing = null
      // Entries queued while the last request was in flight go out now; after an error, retry later.
      if (state.entries.length) retryTimer = setTimeout(() => void flush(), blocked ? RETRY_MS : 0)
    }
  })()
  return flushing
}

// ---------------------------------------------------------------- startup

let initp: Promise<void> | null = null

/** Phase-2 builds kept unsent note edits in localStorage; move them into the outbox once. */
function migrateLegacyBackups(): OutboxEntry[] {
  const out: OutboxEntry[] = []
  try {
    for (let i = localStorage.length - 1; i >= 0; i--) {
      const k = localStorage.key(i)
      if (!k || !k.startsWith(LEGACY_BACKUP_PREFIX)) continue
      const id = k.slice(LEGACY_BACKUP_PREFIX.length)
      try {
        const b = JSON.parse(localStorage.getItem(k) || 'null') as { base?: string; patch?: Record<string, unknown> } | null
        if (b?.patch && Object.keys(b.patch).length) {
          if (b.base && !getNoteBase(id)) setNoteBase(id, b.base)
          out.push({
            id: newKey(), kind: 'note.update', method: 'PUT', path: `/api/notes/${encodeURIComponent(id)}`, body: b.patch,
            label: `修改笔记：${noteTitleOf(b.patch as { title?: string; content?: string })}`, coalesce: `note:${id}`, noteId: id,
            created_at: Date.now() - (out.length + 1), attempts: 0,
          })
        }
      } catch {
        // ignore a corrupt backup
      }
      localStorage.removeItem(k)
    }
  } catch {
    // ignore
  }
  return out
}

export function init(): Promise<void> {
  if (initp) return initp
  initp = (async () => {
    const stored = await loadAll()
    const legacy = migrateLegacyBackups()
    for (const e of legacy) await persist(e)
    state = { ...state, entries: sorted([...stored, ...legacy]), ready: true }
    listeners.forEach((l) => l())
    window.addEventListener('online', () => void flush())
    document.addEventListener('visibilitychange', () => {
      if (document.visibilityState === 'visible' && state.entries.length) void flush()
    })
    if (state.entries.length) void flush()
  })()
  return initp
}
