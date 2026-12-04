import { useSyncExternalStore } from 'react'
import { api } from '../api'
import type { CleanupFn, DashbordPluginContext, DockBadge, MountProps, NoteRefHandler, PageNavItem, PluginCommand, PluginInfo } from './types'

/*
 * Frontend plugin registry (docs/plans/Dashbord 插件系统架构设计方案.md §6.1).
 *
 * Holds the installed plugin list (GET /api/plugins) and, per plugin, what its activate() registered:
 * page / widgets / right dock / settings panel / note references / ⌘K commands. React reads it with
 * usePlugins(); the runtime (runtime.ts) writes it. Every registration is replaced wholesale when the
 * plugin is deactivated, so a crashing or disabled plugin leaves nothing behind.
 */

export type MountFn<T = any> = (props: MountProps<T>) => CleanupFn | void

export interface PluginRuntime {
  status: 'idle' | 'loading' | 'active' | 'error'
  error?: string
  page?: MountFn
  pageNav?: { items: PageNavItem[]; active: string; onSelect: (id: string) => void }
  widgets: Record<string, MountFn>
  dock?: MountFn
  dockBadge?: DockBadge | null
  settings?: MountFn
  noteRefs: Record<string, NoteRefHandler>
  commands: PluginCommand[]
}

export interface PluginsState {
  plugins: PluginInfo[]
  loaded: boolean
  permLabels: Record<string, string>
  hostVersion: string
  runtime: Record<string, PluginRuntime>
}

let state: PluginsState = { plugins: [], loaded: false, permLabels: {}, hostVersion: '', runtime: {} }
const listeners = new Set<() => void>()

function emit() {
  listeners.forEach((l) => l())
}

function subscribe(l: () => void) {
  listeners.add(l)
  return () => listeners.delete(l)
}

export function getPluginsState(): PluginsState {
  return state
}

export function usePlugins(): PluginsState {
  return useSyncExternalStore(subscribe, getPluginsState)
}

export function subscribePlugins(l: () => void): () => void {
  return subscribe(l)
}

export const emptyRuntime = (): PluginRuntime => ({ status: 'idle', widgets: {}, noteRefs: {}, commands: [] })

export function updateRuntime(id: string, fn: (r: PluginRuntime) => PluginRuntime) {
  const cur = state.runtime[id] || emptyRuntime()
  state = { ...state, runtime: { ...state.runtime, [id]: fn(cur) } }
  emit()
}

export function clearRuntime(id: string, patch: Partial<PluginRuntime> = {}) {
  state = { ...state, runtime: { ...state.runtime, [id]: { ...emptyRuntime(), ...patch } } }
  emit()
}

let inflight: Promise<void> | null = null

/** Re-fetches the installed plugin list (coalesced). */
export function refreshPlugins(): Promise<void> {
  if (inflight) return inflight
  inflight = api<{ plugins: PluginInfo[]; perm_labels: Record<string, string>; host_version: string }>('/api/plugins')
    .then((r) => {
      state = { ...state, plugins: r.plugins || [], permLabels: r.perm_labels || {}, hostVersion: r.host_version || '', loaded: true }
      emit()
    })
    .catch(() => {
      // Locked or offline: keep what we have; mark loaded so the shell does not wait forever.
      if (!state.loaded) {
        state = { ...state, loaded: true }
        emit()
      }
    })
    .finally(() => {
      inflight = null
    })
  return inflight
}

/** Resolves once any in-flight plugin-list refresh has been applied (immediately when none is). */
export function pluginsSettled(): Promise<void> {
  return inflight ?? Promise.resolve()
}

/** Plugins whose page should appear in the rail (enabled, installed here, contributes a page). */
export function pagePlugins(s: PluginsState = state): PluginInfo[] {
  return s.plugins.filter((p) => p.enabled && p.manifest?.contributes?.page)
}

// The context a plugin received in activate() is handed to each of its mounts.
const contexts = new Map<string, DashbordPluginContext>()
export function setPluginContext(id: string, ctx: DashbordPluginContext | null) {
  if (ctx) contexts.set(id, ctx)
  else contexts.delete(id)
}
export function getPluginContext(id: string): DashbordPluginContext | undefined {
  return contexts.get(id)
}

export const SAFE_MODE = typeof window !== 'undefined' && new URLSearchParams(window.location.search).get('safe_mode') === '1'
