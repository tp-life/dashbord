import { createContext, useCallback, useContext, useEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import { api } from '../api'
import type { HostInput } from '../types'

/*
 * The workbench's live layer: one EventSource (/api/events/stream) for the whole shell, plus the
 * aggregated workspace summary and the task tray state derived from it.
 */

export type Tone = 'ok' | 'warn' | 'error' | 'info' | 'muted' | 'unknown'

export interface UiLink {
  module: string
  tab?: string
  ref?: string
}

export interface Metric {
  key: string
  label: string
  value: string
  unit?: string
  tone?: Tone
}

export interface Alert {
  id: string
  severity: Tone
  title: string
  detail?: string
  link?: UiLink
}

export interface ModuleSummary {
  module_id: string
  title: string
  kind: 'builtin' | 'connector'
  state: Tone
  headline?: string
  metrics: Metric[]
  alerts: Alert[]
  error?: string
  updated_at: string
}

export type RuntimeState = 'running' | 'stopped' | 'failed' | 'not_installed' | 'unknown'

export interface ServiceRuntime {
  kind: string
  scope: string
  ref: string
  name: string
  state: RuntimeState
  managed: boolean
  service_id?: string
  message?: string
}

export interface ConnectorState {
  id: string
  title: string
  enabled: boolean
  health: { state: 'ok' | 'error' | 'unknown' | 'disabled'; message?: string; version?: string }
  runtime: { state: RuntimeState; services: ServiceRuntime[] }
}

export interface WorkspaceLayout {
  order: string[]
  hidden: string[]
  spans?: Record<string, number>
  side?: string[]
}

export interface WorkspaceSummary {
  summaries: ModuleSummary[]
  layout: WorkspaceLayout
  connectors: ConnectorState[]
  generated_at: string
}

export interface LiveTask {
  id: string
  kind: 'deploy' | 'init' | 'build' | 'install' | string
  module: string
  title: string
  status: 'running' | 'success' | 'error' | 'cancelled'
  stage?: string
  message?: string
  link?: UiLink
  started_at: string
  finished_at?: string
}

export interface ActivityItem {
  seq: number
  at: string
  type: string
  module: string
  severity: 'info' | 'ok' | 'warn' | 'error'
  title: string
  detail?: string
  link?: UiLink
  read: boolean
}

export interface LiveMessage {
  seq?: number
  type: string
  activity?: ActivityItem
  task?: LiveTask
  connector?: { id: string; state: string; prev?: string; message?: string }
  unread?: number
}

type Listener = (m: LiveMessage) => void

interface LiveApi {
  /** Latest workspace summary (null until the first load). */
  summary: WorkspaceSummary | null
  /** Debounced re-fetch (for bursts of events). */
  refreshSummary: () => void
  /** Immediate re-fetch (after the user changed something, e.g. the layout). */
  reloadSummary: () => Promise<void>
  /** Running and recently finished background tasks, newest first. */
  tasks: LiveTask[]
  unread: number
  connected: boolean
  /** Subscribe to every stream message; returns the unsubscribe function. */
  subscribe: (fn: Listener) => () => void
  /** Notification center drawer (shared so any page can open it). */
  centerOpen: boolean
  setCenterOpen: (open: boolean) => void
}

const LiveContext = createContext<LiveApi | null>(null)

export function useLive(): LiveApi {
  const ctx = useContext(LiveContext)
  if (!ctx) throw new Error('useLive must be used inside <LiveProvider>')
  return ctx
}

/** Calls handler for every live message; the latest handler is used without resubscribing. */
export function useLiveEvent(handler: Listener) {
  const { subscribe } = useLive()
  const ref = useRef(handler)
  ref.current = handler
  useEffect(() => subscribe((m) => ref.current(m)), [subscribe])
}

/** Summary of one module, if loaded. */
export function useModuleSummary(id: string): ModuleSummary | undefined {
  const { summary } = useLive()
  return summary?.summaries.find((s) => s.module_id === id)
}

const FINISHED_TTL = 10 * 60 * 1000
const SUMMARY_DEBOUNCE = 500
const SUMMARY_FALLBACK_POLL = 60_000
const MAX_BACKOFF = 30_000

function pruneTasks(list: LiveTask[]): LiveTask[] {
  const now = Date.now()
  return list
    .filter((t) => !t.finished_at || now - new Date(t.finished_at).getTime() < FINISHED_TTL)
    .sort((a, b) => new Date(b.started_at).getTime() - new Date(a.started_at).getTime())
}

/**
 * Owns the event stream. Mount it only while the panel is unlocked; onAuthLost is called when the
 * stream is refused so the shell can re-check the session (and show the lock screen).
 */
export function LiveProvider({ children, onAuthLost }: { children: ReactNode; onAuthLost?: () => void }) {
  const [summary, setSummary] = useState<WorkspaceSummary | null>(null)
  const [tasks, setTasks] = useState<LiveTask[]>([])
  const [unread, setUnread] = useState(0)
  const [connected, setConnected] = useState(false)
  const [centerOpen, setCenterOpen] = useState(false)
  const listeners = useRef(new Set<Listener>())
  const authLost = useRef(onAuthLost)
  authLost.current = onAuthLost

  // ---- summary (debounced) ----
  const summaryTimer = useRef<number | null>(null)
  const loadSummary = useCallback(async () => {
    try {
      setSummary(await api<WorkspaceSummary>('/api/workspace/summary'))
    } catch {
      // keep the previous summary; the stream / fallback poll retries
    }
  }, [])
  const refreshSummary = useCallback(() => {
    if (summaryTimer.current !== null) window.clearTimeout(summaryTimer.current)
    summaryTimer.current = window.setTimeout(() => {
      summaryTimer.current = null
      loadSummary()
    }, SUMMARY_DEBOUNCE)
  }, [loadSummary])
  useEffect(() => {
    loadSummary()
    const t = window.setInterval(loadSummary, SUMMARY_FALLBACK_POLL)
    return () => {
      window.clearInterval(t)
      if (summaryTimer.current !== null) window.clearTimeout(summaryTimer.current)
    }
  }, [loadSummary])

  // ---- tasks ----
  const loadTasks = useCallback(async () => {
    try {
      const res = await api<{ tasks: LiveTask[] }>('/api/tasks')
      setTasks(pruneTasks(res.tasks || []))
    } catch {
      // ignore
    }
  }, [])
  useEffect(() => {
    const t = window.setInterval(() => setTasks((prev) => pruneTasks(prev)), 30_000)
    return () => window.clearInterval(t)
  }, [])

  // ---- stream ----
  useEffect(() => {
    let es: EventSource | null = null
    let lastId = ''
    let backoff = 1000
    let retry: number | null = null
    let stopped = false

    const handle = (m: LiveMessage) => {
      if (typeof m.unread === 'number') setUnread(m.unread)
      switch (m.type) {
        case 'hello':
        case 'reset':
          loadTasks()
          loadSummary()
          break
        case 'summary.invalidate':
          refreshSummary()
          break
        case 'task.started':
        case 'task.progress':
        case 'task.finished':
          if (m.task) {
            const t = m.task
            setTasks((prev) => pruneTasks([t, ...prev.filter((x) => x.id !== t.id)]))
          }
          break
      }
      listeners.current.forEach((fn) => {
        try {
          fn(m)
        } catch (err) {
          console.error('[live] listener failed', err)
        }
      })
    }

    const connect = () => {
      if (stopped) return
      // A new EventSource cannot send Last-Event-ID itself; pass the resume point explicitly.
      const url = '/api/events/stream' + (lastId ? `?last_id=${encodeURIComponent(lastId)}` : '')
      es = new EventSource(url)
      es.onopen = () => {
        backoff = 1000
        setConnected(true)
      }
      es.onmessage = (e) => {
        if (e.lastEventId) lastId = e.lastEventId
        try {
          handle(JSON.parse(e.data))
        } catch {
          // ignore malformed frames
        }
      }
      es.onerror = () => {
        setConnected(false)
        // While OPEN/CONNECTING the browser retries by itself; CLOSED means it gave up (e.g. 401).
        if (es && es.readyState === EventSource.CLOSED) {
          es.close()
          es = null
          authLost.current?.()
          retry = window.setTimeout(connect, backoff)
          backoff = Math.min(backoff * 2, MAX_BACKOFF)
        }
      }
    }
    connect()
    return () => {
      stopped = true
      if (retry !== null) window.clearTimeout(retry)
      es?.close()
    }
  }, [loadSummary, loadTasks, refreshSummary])

  const subscribe = useCallback((fn: Listener) => {
    listeners.current.add(fn)
    return () => {
      listeners.current.delete(fn)
    }
  }, [])

  const value = useMemo<LiveApi>(
    () => ({ summary, refreshSummary, reloadSummary: loadSummary, tasks, unread, connected, subscribe, centerOpen, setCenterOpen }),
    [summary, refreshSummary, loadSummary, tasks, unread, connected, subscribe, centerOpen],
  )
  return <LiveContext.Provider value={value}>{children}</LiveContext.Provider>
}

/** Hash of a UI link (#module/tab); the module reads the tab from the hash when it activates. */
export function linkHref(l: UiLink): string {
  return `#${l.module}${l.tab ? '/' + l.tab : ''}`
}

/** Navigates to a UI link (the shell and modules follow hash changes). */
export function openLink(l?: UiLink) {
  if (!l) return
  const href = linkHref(l)
  if (window.location.hash !== href) window.location.hash = href
  // Entity references (e.g. a project task) go to the target module once it is active.
  if (l.ref) {
    const detail = { module: l.module, tab: l.tab, ref: l.ref }
    window.setTimeout(() => window.dispatchEvent(new CustomEvent(OPEN_REF_EVENT, { detail })), 80)
  }
}

/** Event carrying the entity reference of an opened link: detail {module, tab, ref}. */
export const OPEN_REF_EVENT = 'dashbord:open-ref'

/** Request to the deploy module's hosts page from another module (e.g. Tailscale nodes). */
export type DeployHostRequest =
  | { kind: 'create'; input: Partial<HostInput> }
  /** Filters the host list by query, or (hostId) scrolls to and highlights that host. */
  | { kind: 'show'; query: string; hostId?: string }
  /** Opens the frps / frpc install dialog for a host (from 组网 · frp). */
  | { kind: 'frp'; mode: 'frps' | 'frpc'; hostId: string; from?: UiLink }

export const DEPLOY_HOST_EVENT = 'dashbord:deploy-host'

/** Switches to 部署 · 机器 and either opens the add-host form prefilled or filters to a host. */
export function openDeployHost(req: DeployHostRequest) {
  openLink({ module: 'deploy', tab: 'hosts' })
  window.setTimeout(() => window.dispatchEvent(new CustomEvent<DeployHostRequest>(DEPLOY_HOST_EVENT, { detail: req })), 80)
}

export const DEPLOY_PROJECT_EVENT = 'dashbord:deploy-project'

/** Opens 部署 · 项目 and focuses a project (or a deployment of it) from another module (e.g. 项目). */
export function openDeployProject(req: { projectId: string; tab?: 'projects' | 'deployments'; deploymentId?: string }) {
  openLink({ module: 'deploy', tab: req.tab || 'projects' })
  window.setTimeout(() => window.dispatchEvent(new CustomEvent(DEPLOY_PROJECT_EVENT, { detail: req })), 80)
}

/** Event a module listens to in order to reopen the view of one of its tasks (e.g. a log modal). */
export const OPEN_TASK_EVENT = 'dashbord:open-task'

/** Navigates to a task's module and asks it to reopen the task's own view. */
export function openTask(t: LiveTask) {
  openLink(t.link || { module: t.module })
  // Let the target module become active (and read the hash) before it handles the request.
  window.setTimeout(() => window.dispatchEvent(new CustomEvent<LiveTask>(OPEN_TASK_EVENT, { detail: t })), 80)
}
