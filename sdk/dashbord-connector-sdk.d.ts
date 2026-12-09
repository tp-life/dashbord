/*
 * Dashbord connector SDK — type declarations for the UI of dynamic external connectors.
 * Generated from web/src/plugins/types.ts by scripts/gen-plugin-sdk.sh; do not edit by hand.
 *
 * Usage (TypeScript or JSDoc):
 *   import type { DashbordConnectorContext } from './dashbord-connector-sdk'
 *   export function activate(ctx: DashbordConnectorContext) { ... }
 *
 * See docs/connectors.md for the manifest, the proxy (ctx.connector.fetch) and per-device trust.
 */


export type CleanupFn = () => void

export interface MountProps<T = Record<string, unknown>> {
  /** Defaults to a container inside an open ShadowRoot created by the host; a Light DOM element when manifest.shadow_dom === false. */
  container: HTMLElement
  ctx: DashbordPluginContext
  theme: 'light' | 'dark'
  data?: T
}

export interface PageNavItem {
  id: string
  label: string
  /** lucide icon name in kebab-case (e.g. "headphones"); unknown names fall back to a puzzle piece. */
  icon?: string
  badge?: number
  section?: string
}

export interface NoteSnapshotPayload {
  card?: {
    title: string
    subtitle?: string
    badge?: string
    cover?: string
    url?: string
    metrics?: { label: string; value: string; tone?: 'ok' | 'warn' | 'error' | 'muted' }[]
    summary?: string
    /** Numbers only: the host draws a theme-aware SVG (raw svg strings are never accepted). */
    sparkline?: { points: number[]; tone?: 'ok' | 'warn' | 'error' | 'info' }
    updatedAt?: string
  }
  /** Optional static HTML; sanitized with a strict allowlist when published. */
  html?: string
}

export interface NoteRefItem {
  id: string
  title: string
  subtitle?: string
  data?: unknown
}

export interface NoteRefHandler {
  search: (query: string) => Promise<NoteRefItem[]>
  toMarkdown?: (item: { id: string; title: string; data?: unknown }) => Promise<string> | string
  mount?: (props: MountProps<{ ref: string; snapshot?: NoteSnapshotPayload }>) => CleanupFn | void
  renderSnapshot?: (ref: string) => Promise<NoteSnapshotPayload>
  onChipClick?: (ref: string) => void
}

export interface PluginCommand {
  id: string
  title: string
  sub?: string
  run: () => void
}

export interface DockBadge {
  text?: string
  pulse?: boolean
  tone?: 'ok' | 'info' | 'warn' | 'error'
}

export interface FetchInit {
  method?: string
  headers?: Record<string, string>
  body?: string
  /** Set when body is base64 (binary uploads). */
  bodyBase64?: boolean
  responseType?: 'text' | 'json' | 'base64'
  timeoutMs?: number
}

export interface NetFetchInit extends RequestInit {
  /** Time to wait for response headers (ms, default 30 000, max 60 000). The body is not limited; abort with `signal`. */
  timeoutMs?: number
}

export interface FetchResult {
  status: number
  headers: Record<string, string>
  body: any
  url: string
}

export interface StorageChange {
  keys: string[]
  source: 'local' | 'sync'
}

/** Health of a dynamic external connector's upstream program. */
export interface ConnectorStatusInfo {
  state: 'ok' | 'error' | 'unknown' | 'disabled'
  message?: string
  version?: string
  checked_at?: string
}

export interface ConnectorRuntimeInfo {
  mode: 'external' | 'service'
  state: 'running' | 'stopped' | 'failed' | 'not_installed' | 'unknown'
  services?: { kind: string; scope: string; ref: string; name: string; state: string; message?: string }[]
}

/**
 * ctx.connector — only for dynamic external connectors (docs/plans/external-connector-ui.md §6.2):
 * the UI's channel to its own external program, proxied same-origin with credentials injected by
 * the host (the browser never sees them).
 */
export interface ConnectorChannel {
  /** fetch() to the program's API through /api/x/<id>/<path> (JSON, FormData, SSE, streamed responses). */
  fetch(path: string, init?: RequestInit): Promise<Response>
  /**
   * WebSocket URL for the program's API path, tunnelled through /api/x/<id>/<path> with the
   * credentials injected by the host: `new WebSocket(ctx.connector.wsUrl('events'))`.
   */
  wsUrl(path: string): string
  getStatus(): ConnectorStatusInfo
  onStatusChange(cb: (status: ConnectorStatusInfo) => void): CleanupFn
  /** Runtime of the service bound on this device (mode "external" when none is bound). */
  getRuntime(): Promise<ConnectorRuntimeInfo>
  /** Start / stop / restart the service bound on this device (rejects when none is bound). */
  controlService(action: 'start' | 'stop' | 'restart'): Promise<ConnectorRuntimeInfo>
  /** Opens the extension center on this connector. */
  openSettings(): void
}

export interface DashbordPluginContext {
  readonly pluginId: string
  /** Present only for dynamic external connectors. */
  connector?: ConnectorChannel
  readonly version: string
  /** Base URL of the plugin's package files ("/plugins/<id>/<version>/"). */
  readonly assetBaseUrl: string
  /** Resolves a package-relative path ("assets/rain.mp3") to a URL (cache-busted in dev mode). */
  asset(path: string): string

  // UI extension points
  registerPage(mount: (props: MountProps<{ tab?: string; ref?: string }>) => CleanupFn | void): void
  /** Optional: put the plugin page's views into the Dashbord secondary sidebar and breadcrumb. */
  setPageNav(items: PageNavItem[], activeId: string, onSelect: (id: string) => void): void
  registerWidget(widgetId: string, mount: (props: MountProps<{ span: number; inSide: boolean }>) => CleanupFn | void): void
  /**
   * The panel mounts once and stays mounted while collapsed (persistent). `data` is live: width
   * and collapsed are updated in place, and the container dispatches "db-data-change" (detail =
   * the new values) when either changes, without remounting.
   */
  registerRightDock(mount: (props: MountProps<{ width: number; collapsed: boolean }>) => CleanupFn | void): void
  registerSettings(mount: (props: MountProps) => CleanupFn | void): void
  registerNoteReference(kind: string, handler: NoteRefHandler): void
  registerCommands(items: PluginCommand[]): void
  setRightDockBadge(badge: DockBadge | null): void

  // Theme, routing and multi-tab cooperation
  getTheme(): 'light' | 'dark'
  onThemeChange(cb: (theme: 'light' | 'dark') => void): CleanupFn
  navigate(target: { module?: string; tab?: string; ref?: string }): void
  /** Exactly one open tab of this browser is the leader (Web Locks). */
  isLeaderTab(): boolean
  /** Runs fn in a single tab only; the signal aborts when the returned cleanup runs or the tab closes. */
  runAsLeader(taskKey: string, fn: (signal: AbortSignal) => void | Promise<void>): CleanupFn
  /** Host live events the plugin is allowed to see (schedule.changed, notes.changed, …). */
  /** Host events, filtered by granted permission: schedule.changed / schedule.reminder (schedule:read),
   *  todos.changed (todos:read), notes.changed / notes.published (notes:read). */
  onHostEvent(type: string, cb: (payload: unknown) => void): CleanupFn

  // Declarative settings (manifest settings_schema), secrets included
  getSettings<T = Record<string, unknown>>(): Promise<T>

  // Isolated KV storage
  storage: {
    get<T = unknown>(key: string): Promise<T | null>
    set(key: string, value: unknown, opts?: { secret?: boolean; localOnly?: boolean }): Promise<void>
    remove(key: string): Promise<void>
    keys(): Promise<string[]>
    /** Changes from other tabs of this browser or pulled by multi-device sync. */
    onChange(cb: (ev: StorageChange) => void): CleanupFn
  }

  // Host infrastructure
  /** Buffered cross-origin request through the host (JSON-wrapped result; response ≤ 10 MB). Prefer `net.fetch`. */
  fetch(url: string, init?: FetchInit): Promise<FetchResult>
  net: {
    /**
     * Cross-origin `fetch` through the host with the native signature: resolves to a standard
     * `Response` (any upstream status, streamed body: `.json()`, `.blob()`, `.body.getReader()`, SSE…).
     * Rejects (like native fetch) when the host refuses the request: address outside the granted
     * `host_permissions`, local/LAN address without the local network exception, timeout before
     * response headers (`timeoutMs`, default 30 s, max 60 s), or request body > 32 MB.
     * Cookie / Origin / Referer headers are never forwarded and `Set-Cookie` is never returned.
     */
    fetch(input: string | URL | Request, init?: NetFetchInit): Promise<Response>
  }
  notify(input: { severity?: 'info' | 'ok' | 'warn' | 'error'; title: string; detail?: string; tab?: string; ref?: string }): Promise<void>
  tasks: {
    start(input: { title: string; stage?: string; tab?: string; ref?: string }): Promise<string>
    update(taskId: string, patch: { status?: 'running' | 'success' | 'error' | 'cancelled'; stage?: string; message?: string }): Promise<void>
  }
  activity: {
    log(input: { summary: string; detail?: string; severity?: 'info' | 'ok' | 'warn' | 'error'; tab?: string; ref?: string }): Promise<void>
  }
  schedule: {
    listEvents(fromISO: string, toISO: string): Promise<any[]>
    createEvent(ev: Record<string, unknown>): Promise<any>
    upsertExternalItem(
      externalId: string,
      item: { title: string; startAt: string; endAt: string; allDay?: boolean; remindMin?: number; done?: boolean; tab?: string; ref?: string },
    ): Promise<void>
    deleteExternalItem(externalId: string): Promise<void>
  }
  todos: {
    list(params?: Record<string, string>): Promise<any[]>
    create(todo: Record<string, unknown>): Promise<any>
    update(id: string, patch: Record<string, unknown>): Promise<any>
    remove(id: string): Promise<void>
  }
  notes: {
    search(q: string): Promise<{ id: string; title: string; parent_id: string; locked: boolean }[]>
    create(input: { parentId?: string; title: string; markdown: string }): Promise<any>
    append(noteId: string, markdown: string): Promise<any>
  }
  /** Present when the plugin was granted ai:invoke. */
  ai?: {
    complete(input: { system?: string; prompt: string; maxTokens?: number }): Promise<{ text: string; model: string }>
  }
}

export interface DashbordPluginModule {
  activate(ctx: DashbordPluginContext): CleanupFn | void | Promise<CleanupFn | void>
  deactivate?(): void | Promise<void>
}

/**
 * The context a dynamic external connector's UI receives (docs/connectors.md): the plugin context
 * with ctx.connector always present. ctx.storage only keeps values in memory and getSettings()
 * returns {} — a connector keeps its data and configuration in its own program.
 */
export type DashbordConnectorContext = Omit<DashbordPluginContext, 'connector'> & { connector: ConnectorChannel }

export interface DashbordConnectorModule {
  activate(ctx: DashbordConnectorContext): CleanupFn | void | Promise<CleanupFn | void>
  deactivate?(): void | Promise<void>
}

