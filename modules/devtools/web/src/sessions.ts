import { useSyncExternalStore } from 'react'
import { getAuthLostEvent, wsUrl } from './runtime'
import type { DevtoolsRequest, DevtoolsWS, SendResponse, SSEEvent, StreamLine, WSEvent, WSFormat } from './api'

/*
 * Open request tabs, running requests and WebSocket connections of 接口调试. They live outside React
 * because the module renders nothing while another module is on screen: switching away must neither
 * drop a connection nor lose a draft.
 *
 * Multi-device sync (AGENTS.md 1.1-3): not synced. Tabs and drafts describe what is open in this
 * browser; saved requests sync with the `devtools` module. Auth secrets are never written to
 * localStorage, and responses and WebSocket messages stay in memory only.
 */

export const MAX_EVENTS = 1000
const STORE_KEY = 'dashbord.devtools.tabs'

export interface WSLogEntry extends WSEvent {
  seq: number
}

export interface WSSession {
  state: 'idle' | 'connecting' | 'open' | 'closing' | 'closed'
  log: WSLogEntry[]
  dropped: number
  subprotocol?: string
}

export interface Tab {
  key: string
  req: DevtoolsRequest
  /** The request as saved; null = never saved. */
  base: DevtoolsRequest | null
  /** The saved request changed elsewhere while this tab has unsaved edits. */
  stale?: boolean
  sending?: boolean
  resp?: SendResponse
  events?: SSEEvent[]
  eventsDropped?: number
  ws: WSSession
  /** Message being written; kept here so it survives switching modules. */
  draft: { format: WSFormat; data: string }
}

export interface SessionState {
  tabs: Tab[]
  activeKey: string
  envId: string
  /** Increases whenever the server recorded something in the request history. */
  sent: number
}

// ---------------------------------------------------------------- request helpers

export const emptyWS = (): DevtoolsWS => ({ subprotocols: [], ping_sec: 0, messages: [] })

export function emptyRequest(kind: 'ws' | '' = '', collection_id = '', folder_id = ''): DevtoolsRequest {
  return {
    id: '',
    kind,
    collection_id,
    folder_id,
    name: '',
    method: 'GET',
    url: '',
    params: [],
    headers: [],
    body: { mode: 'none', raw: '', form: [] },
    auth: { type: collection_id ? 'inherit' : 'none' },
    options: { timeout_sec: 30, follow_redirects: true, insecure_tls: false, use_proxy: false },
    ...(kind === 'ws' ? { ws: emptyWS() } : {}),
    sort: 0,
  }
}

/** Fills fields the server may leave out (null lists, imported or old records). */
export function normalize(r: Partial<DevtoolsRequest>): DevtoolsRequest {
  const e = emptyRequest(r.kind === 'ws' ? 'ws' : '')
  return {
    ...e,
    ...r,
    kind: e.kind,
    params: r.params || [],
    headers: r.headers || [],
    body: { ...e.body, ...r.body, mode: r.body?.mode || 'none', form: r.body?.form || [] },
    auth: { ...r.auth, type: r.auth?.type || 'none', secret: r.auth?.secret || '' },
    options: { ...e.options, ...r.options },
    ws: e.kind === 'ws' ? { ...emptyWS(), ...r.ws } : undefined,
  }
}

/** What counts as an edit; server-side bookkeeping (timestamps, order) does not. */
function fingerprint(r: DevtoolsRequest): string {
  const a = r.auth
  return JSON.stringify([
    r.name, r.collection_id, r.folder_id, r.method, r.url,
    r.params.map((x) => [x.key, x.value, x.enabled]),
    r.headers.map((x) => [x.key, x.value, x.enabled]),
    [r.body.mode, r.body.raw || '', (r.body.form || []).map((x) => [x.key, x.value, x.enabled])],
    [a.type, a.username || '', a.key_name || '', a.key_in || 'header', !!a.has_secret, a.secret || ''],
    [r.options.timeout_sec, r.options.follow_redirects, r.options.insecure_tls, r.options.use_proxy],
    r.ws ? [r.ws.subprotocols, r.ws.ping_sec, r.ws.messages.map((m) => [m.id, m.name, m.format, m.data])] : null,
  ])
}

const BLANK = { '': fingerprint(emptyRequest()), ws: fingerprint(emptyRequest('ws')) }

export function isDirty(t: Tab): boolean {
  const f = fingerprint(t.req)
  if (t.base) return f !== fingerprint(t.base)
  // A new tab nobody typed into can be closed without asking.
  return f !== BLANK[t.req.kind || ''] && !!(t.req.url || t.req.name || t.req.body.raw || t.req.params.length || t.req.headers.length)
}

export const isLive = (t: Tab) => !!t.sending || t.ws.state === 'open' || t.ws.state === 'connecting' || t.ws.state === 'closing'

export const tabTitle = (t: Tab) => t.req.name || t.req.url.replace(/^\w+:\/\//, '') || (t.req.kind === 'ws' ? '新 WebSocket' : '新请求')

// ---------------------------------------------------------------- store

const newKey = () => Math.random().toString(36).slice(2, 10)
const idleWS = (): WSSession => ({ state: 'idle', log: [], dropped: 0 })
const newTab = (req: DevtoolsRequest, base: DevtoolsRequest | null): Tab => ({ key: newKey(), req, base, ws: idleWS(), draft: { format: 'text', data: '' } })

const withoutSecret = (r: DevtoolsRequest | null, hasSecret: boolean): DevtoolsRequest | null => r && { ...r, auth: { ...r.auth, secret: '', has_secret: hasSecret } }

function restore(): SessionState {
  const state: SessionState = { tabs: [], activeKey: '', envId: '', sent: 0 }
  try {
    const raw = JSON.parse(localStorage.getItem(STORE_KEY) || '{}')
    for (const t of Array.isArray(raw.tabs) ? raw.tabs : []) {
      if (t?.req) state.tabs.push({ ...newTab(normalize(t.req), t.base ? normalize(t.base) : null), key: String(t.key || newKey()) })
    }
    state.activeKey = String(raw.activeKey || '')
    state.envId = String(raw.envId || '')
  } catch {
    /* start with a blank tab */
  }
  if (!state.tabs.length) state.tabs.push(newTab(emptyRequest(), null))
  if (!state.tabs.some((t) => t.key === state.activeKey)) state.activeKey = state.tabs[0].key
  return state
}

let state = restore()
const listeners = new Set<() => void>()
let saveTimer: ReturnType<typeof setTimeout> | undefined

function persist() {
  saveTimer = undefined
  try {
    localStorage.setItem(
      STORE_KEY,
      JSON.stringify({
        activeKey: state.activeKey,
        envId: state.envId,
        tabs: state.tabs.map((t) => {
          const stored = !!t.base?.auth.has_secret
          return { key: t.key, req: withoutSecret(t.req, stored && !!t.req.auth.has_secret), base: withoutSecret(t.base, stored) }
        }),
      }),
    )
  } catch {
    /* quota or private mode: tabs just do not survive a reload */
  }
}

function set(next: Partial<SessionState>) {
  state = { ...state, ...next }
  listeners.forEach((l) => l())
  if (saveTimer === undefined) saveTimer = setTimeout(persist, 400)
}
window.addEventListener('pagehide', () => saveTimer !== undefined && persist())

const find = (key: string) => state.tabs.find((t) => t.key === key)

function patch(key: string, p: Partial<Tab> | ((t: Tab) => Partial<Tab>)) {
  if (!find(key)) return
  set({ tabs: state.tabs.map((t) => (t.key === key ? { ...t, ...(typeof p === 'function' ? p(t) : p) } : t)) })
}

export function useSessions(): SessionState {
  return useSyncExternalStore(
    (l) => {
      listeners.add(l)
      return () => listeners.delete(l)
    },
    () => state,
  )
}

export const sessions = {
  activate: (key: string) => set({ activeKey: key }),
  setEnv: (envId: string) => set({ envId }),
  edit: (key: string, req: DevtoolsRequest) => patch(key, { req }),
  setDraft: (key: string, draft: Tab['draft']) => patch(key, { draft }),
  clearLog: (key: string) => patch(key, (t) => ({ ws: { ...t.ws, log: [], dropped: 0 } })),

  /** Opens a saved request; a request is open in one tab at most. */
  open(saved: DevtoolsRequest) {
    const cur = state.tabs.find((t) => t.req.id === saved.id)
    if (cur) return set({ activeKey: cur.key })
    const r = normalize(saved)
    sessions.add(r, r)
  },
  openNew: (req: Partial<DevtoolsRequest>) => sessions.add({ ...normalize(req), id: '' }, null),

  add(req: DevtoolsRequest, base: DevtoolsRequest | null) {
    const t = newTab(req, base)
    // An untouched blank tab is replaced instead of piling up.
    const active = find(state.activeKey)
    const reuse = active && !active.base && !isDirty(active) && !isLive(active) && !active.resp && !active.ws.log.length
    set({ tabs: reuse ? state.tabs.map((x) => (x === active ? t : x)) : [...state.tabs, t], activeKey: t.key })
  },

  close(key: string) {
    sessions.stop(key)
    const i = state.tabs.findIndex((t) => t.key === key)
    if (i < 0) return
    const tabs = state.tabs.filter((t) => t.key !== key)
    if (!tabs.length) tabs.push(newTab(emptyRequest(), null))
    set({ tabs, activeKey: state.activeKey === key ? tabs[Math.min(i, tabs.length - 1)].key : state.activeKey })
  },

  /** After saving: edits typed while the request was on its way stay as unsaved edits. */
  saved(key: string, sent: DevtoolsRequest, result: DevtoolsRequest) {
    const r = normalize(result)
    patch(key, (t) => {
      const untouched = fingerprint(t.req) === fingerprint(sent)
      return { base: r, stale: false, req: untouched ? r : { ...t.req, id: r.id, collection_id: r.collection_id, folder_id: r.folder_id, name: t.req.name || r.name } }
    })
  },

  revert: (key: string) => patch(key, (t) => (t.base ? { req: t.base, stale: false } : {})),

  /** Brings tabs in line with the server: clean tabs follow it, drafts are kept and marked. */
  reconcile(saved: DevtoolsRequest[]) {
    const byId = new Map(saved.map((r) => [r.id, r]))
    let changed = false
    const tabs = state.tabs.map((t) => {
      if (!t.base) return t
      const raw = byId.get(t.base.id)
      if (!raw) {
        // Deleted here or on another device: what is in the tab becomes a new, unsaved request.
        changed = true
        const auth = { ...t.req.auth, has_secret: !!t.req.auth.secret }
        return { ...t, base: null, stale: false, req: { ...t.req, id: '', auth } }
      }
      const r = normalize(raw)
      if (fingerprint(r) === fingerprint(t.base)) return t
      changed = true
      return isDirty(t) ? { ...t, base: r, stale: true } : { ...t, req: r, base: r }
    })
    if (changed) set({ tabs })
  },

  // -------------------------------------------------------------- HTTP

  async send(key: string) {
    const tab = find(key)
    if (!tab || tab.sending) return
    const ctl = new AbortController()
    running.set(key, ctl)
    patch(key, { sending: true, resp: undefined, events: undefined, eventsDropped: 0 })

    // Events can arrive faster than it makes sense to render them.
    let batch: SSEEvent[] = []
    let timer: ReturnType<typeof setTimeout> | undefined
    const flush = () => {
      clearTimeout(timer)
      timer = undefined
      if (!batch.length) return
      const add = batch
      batch = []
      patch(key, (t) => {
        const all = [...(t.events || []), ...add]
        return { events: all.slice(-MAX_EVENTS), eventsDropped: (t.eventsDropped || 0) + Math.max(0, all.length - MAX_EVENTS) }
      })
    }
    let head: SendResponse | undefined
    let finished = false
    const onLine = (raw: string) => {
      if (!raw.trim()) return
      const line = JSON.parse(raw) as StreamLine
      if (line.type === 'event') {
        batch.push(line.event)
        timer ??= setTimeout(flush, 60)
        return
      }
      flush()
      finished = line.type === 'done'
      head = line.response
      patch(key, { resp: line.response })
    }
    try {
      const res = await fetch('/api/devtools/http/stream', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ request: tab.req, env_id: state.envId }),
        signal: ctl.signal,
      })
      if (!res.ok || !res.body) {
        const data = await res.json().catch(() => null)
        if (res.status === 401 && data?.auth_required) window.dispatchEvent(new Event(getAuthLostEvent()))
        throw new Error(data?.error || `HTTP ${res.status}`)
      }
      const reader = res.body.getReader()
      const decoder = new TextDecoder()
      // Pieces are joined only at line ends: a 10 MB answer is one line in many chunks.
      let parts: string[] = []
      for (;;) {
        const { done, value } = await reader.read()
        const lines = (done ? decoder.decode() : decoder.decode(value, { stream: true })).split('\n')
        parts.push(lines[0])
        for (const next of lines.slice(1)) {
          onLine(parts.join(''))
          parts = [next]
        }
        if (done) break
      }
      onLine(parts.join(''))
      if (!finished) throw new Error('与面板的连接中断')
    } catch (e) {
      const error = ctl.signal.aborted ? (head ? '已停止' : '已取消') : e instanceof Error ? e.message : '发送失败'
      patch(key, { resp: { ...(head || EMPTY_RESPONSE), error } })
    } finally {
      flush()
      if (running.get(key) === ctl) running.delete(key)
      patch(key, { sending: false })
      set({ sent: state.sent + 1 })
    }
  },

  /** Cancels a running request or drops the WebSocket connection. */
  stop(key: string) {
    running.get(key)?.abort()
    const c = sockets.get(key)
    if (c) {
      sockets.delete(key)
      c.close()
    }
  },

  // -------------------------------------------------------------- WebSocket

  connect(key: string) {
    const tab = find(key)
    if (!tab || sockets.has(key)) return
    const c = new WebSocket(wsUrl('/api/devtools/ws/session'))
    sockets.set(key, c)
    patch(key, (t) => ({ ws: { ...t.ws, state: 'connecting', subprotocol: undefined } }))
    const request = tab.req
    const env_id = state.envId
    c.onopen = () => c.send(JSON.stringify({ type: 'connect', request, env_id }))

    let batch: WSEvent[] = []
    let timer: ReturnType<typeof setTimeout> | undefined
    let ended = false
    const flush = () => {
      clearTimeout(timer)
      timer = undefined
      const add = batch
      batch = []
      if (add.length) appendLog(key, add)
    }
    c.onmessage = (m) => {
      const ev = JSON.parse(m.data) as WSEvent
      batch.push(ev)
      if (ev.type === 'message' || ev.type === 'ping' || ev.type === 'pong') {
        timer ??= setTimeout(flush, 60)
        return
      }
      flush()
      if (ev.type === 'open') {
        patch(key, (t) => ({ ws: { ...t.ws, state: 'open', subprotocol: ev.subprotocol } }))
        set({ sent: state.sent + 1 })
      } else if (ev.type === 'closed') ended = true
      // An error before "open" is a failed handshake; the panel hangs up right after it.
      else if (find(key)?.ws.state === 'connecting') ended = true
    }
    c.onclose = () => {
      flush()
      const own = sockets.get(key) === c
      if (own) sockets.delete(key)
      if (!own && sockets.has(key)) return
      if (!ended) appendLog(key, [{ type: 'closed', at: Date.now(), error: own ? '与面板的连接中断' : '已断开' }])
      patch(key, (t) => ({ ws: { ...t.ws, state: 'closed' } }))
      set({ sent: state.sent + 1 })
    }
  },

  wsSend: (key: string, format: WSFormat, data: string) => command(key, { type: 'send', format, data }),
  wsPing: (key: string) => command(key, { type: 'ping' }),

  disconnect(key: string, code = 1000, reason = '') {
    if (find(key)?.ws.state !== 'open') return sessions.stop(key)
    // An unusable close code is reported as an error and leaves the connection open.
    command(key, { type: 'close', code, reason })
  },
}

const EMPTY_RESPONSE: SendResponse = {
  status_code: 0,
  status: '',
  headers: {},
  content_type: '',
  body: '',
  size_bytes: 0,
  timing: { dns_ms: 0, connect_ms: 0, tls_ms: 0, ttfb_ms: 0, total_ms: 0 },
}

const running = new Map<string, AbortController>()
const sockets = new Map<string, WebSocket>()
let seq = 0

function command(key: string, cmd: object) {
  const c = sockets.get(key)
  if (c?.readyState === WebSocket.OPEN) c.send(JSON.stringify(cmd))
}

function appendLog(key: string, add: WSEvent[]) {
  patch(key, (t) => {
    const all = [...t.ws.log, ...add.map((e) => ({ ...e, seq: ++seq }))]
    return { ws: { ...t.ws, log: all.slice(-MAX_EVENTS), dropped: t.ws.dropped + Math.max(0, all.length - MAX_EVENTS) } }
  })
}
