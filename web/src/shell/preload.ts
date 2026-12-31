import { useEffect } from 'react'
import { canonicalModule, useFeatures } from '@workbench/shell'
import { BUILTIN_MODULES, modulePageEnabled } from './builtinModules'

type Loader = () => Promise<unknown>

const loaders = new Map<string, Loader>()
const extras = new Map<string, Loader[]>()
const started = new Set<string>()
const labelToId = new Map<string, string>(BUILTIN_MODULES.map((m) => [m.label, m.id]))

/** Registers a memoized page loader (and optional companion chunks) for hover/idle preloading. */
export function registerModulePreload(id: string, load: Loader, companionLoads?: Loader[]): void {
  loaders.set(id, load)
  if (companionLoads?.length) extras.set(id, companionLoads)
}

/** Triggers loading a module's JS chunk(s) at most once; safe to call repeatedly on hover/focus. */
export function preloadModule(rawId: string): void {
  const id = canonicalModule(rawId)
  if (!id || started.has(id)) return
  const load = loaders.get(id)
  if (!load) return
  started.add(id)
  void load().catch(() => {
    started.delete(id)
  })
  for (const extra of extras.get(id) || []) {
    void extra().catch(() => {})
  }
}

function moduleIdFromTarget(target: EventTarget | null): string | null {
  if (!(target instanceof Element)) return null
  const railBtn = target.closest('nav[aria-label="模块"] button[data-tip]')
  if (railBtn) {
    const label = railBtn.getAttribute('aria-label')?.split(' · ')[0] || ''
    return labelToId.get(label) || null
  }
  const link = target.closest('a[href^="#"]')
  if (link) {
    const raw = (link.getAttribute('href') || '').replace(/^#\/?/, '').split('/')[0]
    if (raw) return canonicalModule(raw)
  }
  return null
}

function saveDataEnabled(): boolean {
  const conn = (navigator as Navigator & { connection?: { saveData?: boolean } }).connection
  return Boolean(conn?.saveData)
}

/**
 * Eliminates first-visit module chunk wait and React 19's 300ms Suspense fallback throttle:
 * - Preloads a module chunk on pointer hover / keyboard focus over the rail or hash links.
 * - After initial boot settles, progressively preloads enabled module chunks during browser idle time.
 */
export function ModulePreloader() {
  const { enabled, loaded } = useFeatures()

  // Delegated hover / focus preloading (passive, zero per-button overhead).
  useEffect(() => {
    const onHint = (e: Event) => {
      const id = moduleIdFromTarget(e.target)
      if (id && modulePageEnabled(id, enabled)) preloadModule(id)
    }
    document.addEventListener('pointerover', onHint, { passive: true })
    document.addEventListener('focusin', onHint, { passive: true })
    return () => {
      document.removeEventListener('pointerover', onHint)
      document.removeEventListener('focusin', onHint)
    }
  }, [enabled])

  // Gentle idle preloading after initial boot requests settle.
  useEffect(() => {
    if (!loaded || saveDataEnabled()) return
    const queue = BUILTIN_MODULES.filter((m) => !m.mergedInto && loaders.has(m.id) && modulePageEnabled(m.id, enabled)).map((m) => m.id)
    if (!queue.length) return
    let cancelled = false
    let idx = 0
    let idleHandle: number | null = null
    let stepTimer: ReturnType<typeof setTimeout> | null = null
    const ric = (window as Window & { requestIdleCallback?: (cb: () => void, opts?: { timeout: number }) => number }).requestIdleCallback
    const cic = (window as Window & { cancelIdleCallback?: (id: number) => void }).cancelIdleCallback

    const scheduleNext = () => {
      if (cancelled || idx >= queue.length) return
      const run = () => {
        idleHandle = null
        if (cancelled) return
        if (document.hidden) {
          stepTimer = setTimeout(scheduleNext, 2000)
          return
        }
        while (idx < queue.length && started.has(queue[idx])) idx++
        if (idx < queue.length) {
          preloadModule(queue[idx++])
          stepTimer = setTimeout(scheduleNext, 600)
        }
      }
      if (ric) idleHandle = ric(run, { timeout: 3000 })
      else stepTimer = setTimeout(run, 600)
    }

    // Wait until initial Home/page API fetches settle so megabyte module bundles never compete
    // with above-the-fold requests for HTTP/1.1 connection slots or main-thread parse CPU.
    const startTimer = setTimeout(scheduleNext, 6000)
    return () => {
      cancelled = true
      clearTimeout(startTimer)
      if (stepTimer) clearTimeout(stepTimer)
      if (idleHandle !== null && cic) cic(idleHandle)
    }
  }, [loaded, enabled])

  return null
}
