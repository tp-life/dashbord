import { useEffect, useSyncExternalStore } from 'react'
import { api } from '../api'
import { useLiveEvent } from './live'
import { isPluginModule } from './hash'
import { getPluginsState } from '../plugins/store'

/*
 * Plugin pages are saved as "plugin:<id>" (the backend workspace keeps such IDs even when the plugin is
 * disabled or not installed on this device); in the UI their module ID is the plain plugin ID.
 */
const PLUGIN_PREFIX = 'plugin:'
// Dynamic external connector pages are saved as "connector:<id>" (same module-ID namespace as plugins).
const CONNECTOR_PREFIX = 'connector:'
const fromSaved = (id: string) => (id.startsWith(PLUGIN_PREFIX) ? id.slice(PLUGIN_PREFIX.length) : id.startsWith(CONNECTOR_PREFIX) ? id.slice(CONNECTOR_PREFIX.length) : id)
const toSaved = (id: string) =>
  isPluginModule(id) ? (getPluginsState().connectors.some((c) => c.id === id) ? CONNECTOR_PREFIX : PLUGIN_PREFIX) + id : id

/**
 * The user's module rail order (home excluded), saved server-side under app_settings
 * "sidebar_order". null until loaded or when never customised (then the default order applies).
 */
let order: string[] | null = null
let loading = false
const listeners = new Set<() => void>()

function emit() {
  listeners.forEach((l) => l())
}

function subscribe(l: () => void) {
  listeners.add(l)
  return () => listeners.delete(l)
}

function fetchOrder(force = false) {
  if ((!force && order) || loading) return
  loading = true
  api<{ order: string[] }>('/api/workspace/sidebar')
    .then((r) => {
      order = r.order?.length ? r.order.map(fromSaved) : null
      emit()
    })
    .catch(() => {
      // Locked panel or offline: keep the default order and retry on the next mount.
    })
    .finally(() => {
      loading = false
    })
}

export function reloadSidebarOrder() {
  fetchOrder(true)
}

export function useSidebarOrder(): string[] | null {
  useEffect(() => {
    fetchOrder(false)
  }, [])
  useLiveEvent((m) => {
    if (m.type === 'preferences.changed' || m.type === 'reset' || m.type === 'plugins.changed' || m.type === 'connectors.changed') {
      fetchOrder(true)
    }
  })
  return useSyncExternalStore(subscribe, () => order)
}

/** Sorts items by the saved order; items it does not mention keep their default place at the end. */
export function applyOrder<T extends { id: string }>(items: T[], saved: string[] | null): T[] {
  if (!saved?.length) return items
  const rank = new Map(saved.map((id, i) => [id, i]))
  return items
    .map((it, i) => ({ it, r: rank.get(it.id) ?? saved.length + i }))
    .sort((a, b) => a.r - b.r)
    .map((x) => x.it)
}

/** Saves a new order (optimistically); an empty list restores the default. */
export async function saveSidebarOrder(next: string[]): Promise<void> {
  const prev = order
  order = next.length ? next : null
  emit()
  try {
    const r = await api<{ order: string[] }>('/api/workspace/sidebar', { method: 'PUT', body: JSON.stringify({ order: next.map(toSaved) }) })
    order = next.length ? r.order.map(fromSaved) : null
    emit()
  } catch (e) {
    order = prev
    emit()
    throw e
  }
}

/** Moves id to position `to` (an index into list after removal). */
export function moveTo(list: string[], id: string, to: number): string[] {
  const rest = list.filter((x) => x !== id)
  const i = Math.max(0, Math.min(rest.length, to))
  return [...rest.slice(0, i), id, ...rest.slice(i)]
}
