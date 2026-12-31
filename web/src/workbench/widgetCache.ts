import { authLostEvent } from '@workbench/shell'

interface CacheEntry<T> {
  value: T
  at: number
}

const store = new Map<string, CacheEntry<unknown>>()
let authBound = false

function ensureAuthReset() {
  if (authBound || typeof window === 'undefined') return
  authBound = true
  window.addEventListener(authLostEvent(), () => {
    store.clear()
  })
}

/** Reads an in-memory cached widget payload (never persisted to disk/localStorage). */
export function readWidgetCache<T>(key: string): T | undefined {
  ensureAuthReset()
  return store.get(key)?.value as T | undefined
}

/** Returns true if a cached entry exists and is younger than maxAgeMs. */
export function isWidgetCacheFresh(key: string, maxAgeMs: number): boolean {
  ensureAuthReset()
  const ent = store.get(key)
  return !!ent && Date.now() - ent.at < maxAgeMs
}

/** Stores a fresh widget payload in memory for instant stale-while-revalidate remounts. */
export function writeWidgetCache<T>(key: string, value: T): void {
  ensureAuthReset()
  store.set(key, { value, at: Date.now() })
}

/** Drops cached entries whose key equals or starts with prefix (used on live change events). */
export function invalidateWidgetCache(prefix: string): void {
  for (const k of store.keys()) {
    if (k === prefix || k.startsWith(prefix + ':')) {
      store.delete(k)
    }
  }
}
