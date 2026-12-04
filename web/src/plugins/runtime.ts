import { api } from '../api'
import { openLink } from '../shell/live'
import { clearRuntime, getPluginsState, pluginsSettled, SAFE_MODE, setPluginContext, subscribePlugins, updateRuntime, type MountFn } from './store'
import type { CleanupFn, DashbordPluginContext, DashbordPluginModule, FetchInit, FetchResult, NetFetchInit, PluginInfo, StorageChange } from './types'

/*
 * Plugin runtime (docs/plans/Dashbord 插件系统架构设计方案.md §6.1–6.4).
 *
 * Every enabled, installed plugin is imported as a native ES module from /plugins/<id>/<version>/<entry>
 * (with ?v=<reload nonce> for dev reloads) and activated in parallel (Promise.allSettled): one failing
 * or hanging plugin never blocks the others or the shell. A plugin is re-activated when its version,
 * reload nonce, enabled flag or grants change. ?safe_mode=1 loads no plugin at all.
 */

/** Identifies this browser tab: the host echoes it on KV change events so a tab ignores its own writes. */
export const TAB_ID = typeof crypto !== 'undefined' && 'randomUUID' in crypto ? crypto.randomUUID() : String(Math.random()).slice(2)

const ACTIVATE_TIMEOUT = 10_000

interface Active {
  sig: string
  cleanup?: CleanupFn | void
  mod?: DashbordPluginModule
  disposers: Set<CleanupFn>
}

const active = new Map<string, Active>()
const storageListeners = new Map<string, Set<(ev: StorageChange) => void>>()
const hostListeners = new Map<string, Set<{ type: string; cb: (p: unknown) => void }>>()
const themeListeners = new Set<(t: 'light' | 'dark') => void>()

// ---------------------------------------------------------------- theme

export function currentTheme(): 'light' | 'dark' {
  return document.documentElement.dataset.theme === 'dark' ? 'dark' : 'light'
}

let themeObserver: MutationObserver | null = null
function watchTheme() {
  if (themeObserver) return
  let last = currentTheme()
  themeObserver = new MutationObserver(() => {
    const t = currentTheme()
    if (t === last) return
    last = t
    themeListeners.forEach((cb) => {
      try {
        cb(t)
      } catch (e) {
        console.error('[plugin] onThemeChange', e)
      }
    })
  })
  themeObserver.observe(document.documentElement, { attributes: true, attributeFilter: ['data-theme'] })
}

// ---------------------------------------------------------------- leader tab (Web Locks)

let leader = false
let leaderRequested = false
const locksSupported = typeof navigator !== 'undefined' && 'locks' in navigator

function requestLeadership() {
  if (leaderRequested) return
  leaderRequested = true
  if (!locksSupported) {
    leader = true
    return
  }
  // Held for the tab's lifetime; the next tab in line takes over when this one closes.
  navigator.locks.request('dashbord-plugins-leader', () => {
    leader = true
    return new Promise<void>(() => {})
  })
}

function runAsLeader(pid: string, taskKey: string, fn: (signal: AbortSignal) => void | Promise<void>): CleanupFn {
  const ctl = new AbortController()
  if (!locksSupported) {
    Promise.resolve()
      .then(() => fn(ctl.signal))
      .catch((e) => console.error(`[plugin ${pid}] runAsLeader`, e))
    return () => ctl.abort()
  }
  navigator.locks
    .request(`dashbord-plugin:${pid}:${taskKey}`, { signal: ctl.signal }, async () => {
      try {
        await fn(ctl.signal)
      } catch (e) {
        if (!ctl.signal.aborted) console.error(`[plugin ${pid}] runAsLeader`, e)
      }
      // Keep the lock until cancelled so another tab does not start the same job.
      if (!ctl.signal.aborted) await new Promise<void>((res) => ctl.signal.addEventListener('abort', () => res(), { once: true }))
    })
    .catch(() => {
      // aborted while waiting
    })
  return () => ctl.abort()
}

// ---------------------------------------------------------------- live events (called by <PluginRuntimeBridge>)

export interface PluginLiveMessage {
  type: string
  plugin?: { id?: string; keys?: string[]; source?: string; origin?: string; reload_nonce?: number }
  [k: string]: unknown
}

/** Host event types a plugin may observe, by required permission. */
const HOST_EVENTS: Record<string, string> = {
  'schedule.changed': 'schedule:read',
  'schedule.reminder': 'schedule:read',
  'todos.changed': 'todos:read',
  'notes.changed': 'notes:read',
  'notes.published': 'notes:read',
}

export function dispatchLive(m: PluginLiveMessage) {
  if (m.type === 'plugins.kv_changed') {
    const pc = m.plugin || {}
    if (pc.origin && pc.origin === TAB_ID) return
    const ev: StorageChange = { keys: pc.keys || [], source: pc.source === 'sync' ? 'sync' : 'local' }
    // A sync pull can disable or revoke storage for a plugin in the same batch that changed its
    // data: wait for the refreshed plugin list (and the reconcile it triggers), then only notify
    // plugins that are still enabled, active and allowed to read storage.
    void pluginsSettled().then(() => {
      const { plugins, runtime } = getPluginsState()
      const targets = pc.id ? [pc.id] : [...storageListeners.keys()]
      for (const id of targets) {
        const p = plugins.find((x) => x.id === id)
        if (!p?.enabled || runtime[id]?.status !== 'active' || !p.granted_perms.includes('storage')) continue
        storageListeners.get(id)?.forEach((cb) => {
          try {
            cb(ev)
          } catch (e) {
            console.error(`[plugin ${id}] storage.onChange`, e)
          }
        })
      }
    })
    return
  }
  const perm = HOST_EVENTS[m.type]
  if (!perm) return
  for (const [id, set] of hostListeners) {
    const { plugins, runtime } = getPluginsState()
    const p = plugins.find((x) => x.id === id)
    if (!p?.enabled || runtime[id]?.status !== 'active' || !p.granted_perms.includes(perm)) continue
    set.forEach((l) => {
      if (l.type !== m.type && l.type !== '*') return
      try {
        l.cb(m)
      } catch (e) {
        console.error(`[plugin ${id}] onHostEvent`, e)
      }
    })
  }
}

// ---------------------------------------------------------------- host API

async function host<T>(pid: string, path: string, init?: RequestInit): Promise<T> {
  return api<T>(`/api/plugin-host/v1/${encodeURIComponent(pid)}${path}`, {
    ...init,
    headers: { 'X-Dashbord-Tab': TAB_ID, ...(init?.headers || {}) },
  })
}

/** Statuses whose Response must not carry a body. */
const NULL_BODY_STATUS = new Set([101, 103, 204, 205, 304])

/**
 * ctx.net.fetch: sends the request through /fetch/stream and rebuilds the upstream response from
 * the X-Plugin-Fetch-* headers, streaming the body through unchanged.
 */
async function netFetch(pid: string, input: string | URL | Request, init?: NetFetchInit): Promise<Response> {
  const { timeoutMs, ...rest } = init || {}
  const req = new Request(input, rest)
  const headers: Record<string, string> = {}
  req.headers.forEach((v, k) => {
    headers[k] = v
  })
  const body = req.method === 'GET' || req.method === 'HEAD' ? undefined : await req.arrayBuffer()
  const meta = JSON.stringify({ url: req.url, method: req.method, headers, timeout_ms: timeoutMs })
  const res = await fetch(`/api/plugin-host/v1/${encodeURIComponent(pid)}/fetch/stream`, {
    method: 'POST',
    headers: { 'X-Dashbord-Tab': TAB_ID, 'X-Plugin-Fetch': encodeURIComponent(meta), 'Content-Type': 'application/octet-stream' },
    body: body && body.byteLength ? body : undefined,
    signal: req.signal,
  })
  const status = Number(res.headers.get('X-Plugin-Fetch-Status'))
  if (!status) {
    let msg = `HTTP ${res.status}`
    try {
      msg = (await res.json())?.error || msg
    } catch {
      // not JSON
    }
    throw new TypeError(`插件网络请求失败：${msg}`)
  }
  const upstream = new Headers()
  try {
    const pairs = JSON.parse(new TextDecoder().decode(Uint8Array.from(atob(res.headers.get('X-Plugin-Fetch-Headers') || ''), (c) => c.charCodeAt(0)))) as [string, string][]
    for (const [k, v] of pairs) {
      try {
        upstream.append(k, v)
      } catch {
        // header name/value the Headers API refuses
      }
    }
  } catch {
    // malformed header block: keep an empty set
  }
  const out = new Response(NULL_BODY_STATUS.has(status) || req.method === 'HEAD' ? null : res.body, {
    status: status >= 200 && status <= 599 ? status : 502,
    headers: upstream,
  })
  const finalURL = res.headers.get('X-Plugin-Fetch-Url') || req.url
  Object.defineProperty(out, 'url', { value: finalURL })
  Object.defineProperty(out, 'redirected', { value: finalURL !== req.url })
  return out
}

const json = (method: string, body?: unknown): RequestInit => ({ method, body: body === undefined ? undefined : JSON.stringify(body) })

function addTo<T>(map: Map<string, Set<T>>, id: string, v: T): CleanupFn {
  let set = map.get(id)
  if (!set) map.set(id, (set = new Set()))
  set.add(v)
  return () => set!.delete(v)
}

export function assetURL(p: PluginInfo, path: string): string {
  const clean = path.replace(/^\.?\/+/, '')
  const base = p.asset_base || `/plugins/${p.id}/${p.version}/`
  return p.source === 'dev' ? `${base}${clean}?v=${p.reload_nonce || 0}` : `${base}${clean}`
}

function makeContext(p: PluginInfo, a: Active): DashbordPluginContext {
  const pid = p.id
  const track = (fn: CleanupFn): CleanupFn => {
    a.disposers.add(fn)
    return () => {
      a.disposers.delete(fn)
      fn()
    }
  }
  const declaredWidgets = new Set((p.manifest.contributes?.widgets || []).map((w) => w.id))
  const declaredRefs = new Set((p.manifest.contributes?.note_references || []).map((r) => r.kind))
  const ctx: DashbordPluginContext = {
    pluginId: pid,
    version: p.version,
    assetBaseUrl: p.asset_base,
    asset: (path) => assetURL(p, path),

    registerPage: (mount) => {
      if (!p.manifest.contributes?.page) return console.warn(`[plugin ${pid}] registerPage: manifest 未声明 contributes.page`)
      updateRuntime(pid, (r) => ({ ...r, page: mount as MountFn }))
    },
    setPageNav: (items, activeId, onSelect) => updateRuntime(pid, (r) => ({ ...r, pageNav: { items: items.slice(0, 40), active: activeId, onSelect } })),
    registerWidget: (widgetId, mount) => {
      if (!declaredWidgets.has(widgetId)) return console.warn(`[plugin ${pid}] registerWidget: 未声明的组件 ${widgetId}`)
      updateRuntime(pid, (r) => ({ ...r, widgets: { ...r.widgets, [widgetId]: mount as MountFn } }))
    },
    registerRightDock: (mount) => {
      if (!p.manifest.contributes?.right_dock) return console.warn(`[plugin ${pid}] registerRightDock: manifest 未声明 contributes.right_dock`)
      updateRuntime(pid, (r) => ({ ...r, dock: mount as MountFn }))
    },
    registerSettings: (mount) => updateRuntime(pid, (r) => ({ ...r, settings: mount as MountFn })),
    registerNoteReference: (kind, handler) => {
      if (!declaredRefs.has(kind)) return console.warn(`[plugin ${pid}] registerNoteReference: 未声明的引用类型 ${kind}`)
      updateRuntime(pid, (r) => ({ ...r, noteRefs: { ...r.noteRefs, [kind]: handler } }))
    },
    registerCommands: (items) => updateRuntime(pid, (r) => ({ ...r, commands: items.slice(0, 50) })),
    setRightDockBadge: (badge) => updateRuntime(pid, (r) => ({ ...r, dockBadge: badge })),

    getTheme: currentTheme,
    onThemeChange: (cb) => {
      watchTheme()
      themeListeners.add(cb)
      return track(() => themeListeners.delete(cb))
    },
    navigate: (t) => openLink({ module: t.module || pid, tab: t.tab, ref: t.ref }),
    isLeaderTab: () => leader,
    runAsLeader: (key, fn) => track(runAsLeader(pid, key, fn)),
    onHostEvent: (type, cb) => track(addTo(hostListeners, pid, { type, cb })),

    getSettings: async <T,>() => (await host<{ values: T }>(pid, '/settings')).values,

    storage: {
      get: async <T,>(key: string) => {
        const r = await host<{ value: T | null; exists: boolean }>(pid, `/kv/${encodeURIComponent(key)}`)
        return r.exists ? r.value : null
      },
      set: async (key, value, opts) => {
        await host(pid, `/kv/${encodeURIComponent(key)}`, json('PUT', { value, secret: !!opts?.secret, local_only: !!opts?.localOnly }))
      },
      remove: async (key) => {
        await host(pid, `/kv/${encodeURIComponent(key)}`, json('DELETE'))
      },
      keys: async () => (await host<{ items: { key: string }[] }>(pid, '/kv')).items.map((i) => i.key),
      onChange: (cb) => track(addTo(storageListeners, pid, cb)),
    },

    net: {
      fetch: (input, init) => netFetch(pid, input, init),
    },
    fetch: (url: string, init?: FetchInit) =>
      host<FetchResult>(
        pid,
        '/fetch',
        json('POST', {
          url,
          method: init?.method,
          headers: init?.headers,
          body: init?.bodyBase64 ? undefined : init?.body,
          body_base64: init?.bodyBase64 ? init.body : undefined,
          response_type: init?.responseType,
          timeout_ms: init?.timeoutMs,
        }),
      ),
    notify: async (input) => {
      await host(pid, '/notify', json('POST', input))
    },
    tasks: {
      start: async (input) => (await host<{ id: string }>(pid, '/tasks', json('POST', input))).id,
      update: async (taskId, patch) => {
        await host(pid, `/tasks/${encodeURIComponent(taskId)}`, json('PATCH', patch))
      },
    },
    activity: {
      log: async (input) => {
        await host(pid, '/activity', json('POST', { ...input, title: input.summary }))
      },
    },
    schedule: {
      listEvents: async (from, to) => (await host<{ occurrences: any[] }>(pid, `/schedule/events?from=${encodeURIComponent(from)}&to=${encodeURIComponent(to)}`)).occurrences || [],
      createEvent: (ev) => host(pid, '/schedule/events', json('POST', ev)),
      upsertExternalItem: async (externalId, it) => {
        await host(
          pid,
          `/schedule/external/${encodeURIComponent(externalId)}`,
          json('PUT', { title: it.title, start_at: it.startAt, end_at: it.endAt, all_day: it.allDay, remind_min: it.remindMin, done: it.done, tab: it.tab, ref: it.ref }),
        )
      },
      deleteExternalItem: async (externalId) => {
        await host(pid, `/schedule/external/${encodeURIComponent(externalId)}`, json('DELETE'))
      },
    },
    todos: {
      list: async (params) => (await host<{ todos: any[] }>(pid, `/todos${params ? '?' + new URLSearchParams(params).toString() : ''}`)).todos || [],
      create: (todo) => host(pid, '/todos', json('POST', todo)),
      update: (id, patch) => host(pid, `/todos/${encodeURIComponent(id)}`, json('PUT', patch)),
      remove: async (id) => {
        await host(pid, `/todos/${encodeURIComponent(id)}`, json('DELETE'))
      },
    },
    notes: {
      search: async (q) => (await host<{ notes: any[] }>(pid, `/notes?q=${encodeURIComponent(q)}`)).notes,
      create: (input) => host(pid, '/notes', json('POST', { parent_id: input.parentId, title: input.title, markdown: input.markdown })),
      append: (noteId, markdown) => host(pid, `/notes/${encodeURIComponent(noteId)}/append`, json('POST', { markdown })),
    },
  }
  if (p.granted_perms.includes('ai:invoke')) {
    ctx.ai = {
      complete: (input) => host(pid, '/ai/complete', json('POST', { system: input.system, prompt: input.prompt, max_tokens: input.maxTokens })),
    }
  }
  return Object.freeze(ctx)
}

// ---------------------------------------------------------------- lifecycle

/** What, when changed, requires re-activating the plugin. */
function signature(p: PluginInfo): string {
  return [p.version, p.reload_nonce || 0, p.install_state, [...p.granted_perms].sort().join(','), [...p.granted_hosts].sort().join(',')].join('|')
}

function shouldRun(p: PluginInfo): boolean {
  return p.enabled && p.install_state === 'ready' && !!p.manifest?.entry
}

async function deactivate(id: string) {
  const a = active.get(id)
  if (!a) return
  active.delete(id)
  a.disposers.forEach((d) => {
    try {
      d()
    } catch {
      // ignore
    }
  })
  a.disposers.clear()
  storageListeners.delete(id)
  hostListeners.delete(id)
  setPluginContext(id, null)
  document.head.querySelectorAll<HTMLLinkElement>('link[data-plugin-id]').forEach((l) => l.dataset.pluginId === id && l.remove())
  try {
    if (typeof a.cleanup === 'function') a.cleanup()
    await a.mod?.deactivate?.()
  } catch (e) {
    console.error(`[plugin ${id}] deactivate`, e)
  }
  clearRuntime(id)
}

function withTimeout<T>(p: Promise<T>, ms: number, msg: string): Promise<T> {
  return new Promise((resolve, reject) => {
    const t = setTimeout(() => reject(new Error(msg)), ms)
    p.then(
      (v) => (clearTimeout(t), resolve(v)),
      (e) => (clearTimeout(t), reject(e)),
    )
  })
}

async function activate(p: PluginInfo) {
  const a: Active = { sig: signature(p), disposers: new Set() }
  active.set(p.id, a)
  clearRuntime(p.id, { status: 'loading' })
  try {
    const url = assetURL(p, p.manifest.entry) + (p.source === 'dev' ? '' : `?v=${p.reload_nonce || 0}`)
    const mod = (await withTimeout(import(/* @vite-ignore */ url), ACTIVATE_TIMEOUT, '加载超时（10 秒）')) as DashbordPluginModule
    if (active.get(p.id) !== a) return // superseded while loading
    if (typeof mod?.activate !== 'function') throw new Error('入口模块没有导出 activate(ctx)')
    a.mod = mod
    const ctx = makeContext(p, a)
    setPluginContext(p.id, ctx)
    a.cleanup = await withTimeout(Promise.resolve(mod.activate(ctx)), ACTIVATE_TIMEOUT, 'activate() 超时（10 秒）')
    if (active.get(p.id) !== a) {
      if (typeof a.cleanup === 'function') a.cleanup()
      return
    }
    updateRuntime(p.id, (r) => ({ ...r, status: 'active', error: undefined }))
  } catch (e: any) {
    console.error(`[plugin ${p.id}] activate`, e)
    if (active.get(p.id) === a) updateRuntime(p.id, (r) => ({ ...r, status: 'error', error: e?.message || String(e) }))
  }
}

let syncing = false
let again = false

/** Brings the running set in line with the plugin list (parallel, isolated). */
async function reconcile() {
  if (syncing) {
    again = true
    return
  }
  syncing = true
  try {
    do {
      again = false
      const { plugins, loaded } = getPluginsState()
      if (!loaded || SAFE_MODE) break
      const want = new Map(plugins.filter(shouldRun).map((p) => [p.id, p]))
      const stops = [...active.keys()].filter((id) => !want.has(id) || active.get(id)!.sig !== signature(want.get(id)!))
      await Promise.allSettled(stops.map(deactivate))
      await Promise.allSettled([...want.values()].filter((p) => !active.has(p.id)).map(activate))
    } while (again)
  } finally {
    syncing = false
  }
}

let started = false

/** Starts the runtime once (App calls it after unlocking). */
export function startPluginRuntime() {
  if (started) return
  started = true
  requestLeadership()
  watchTheme()
  let last = getPluginsState().plugins
  subscribePlugins(() => {
    const now = getPluginsState().plugins
    if (now === last) return // runtime registrations changed, not the plugin list
    last = now
    void reconcile()
  })
  void reconcile()
}

/** Restarts one plugin (after an error) without changing its install. */
export async function restartPlugin(id: string) {
  await deactivate(id)
  void reconcile()
}
