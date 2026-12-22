import { useEffect } from 'react'
import { useShell } from './context'

/*
 * Mounted once inside the authenticated shell. A cheap check for what the removed phone shell left
 * on this device; only then is the drain (legacyOutboxDrain.ts) loaded, so the main bundle does not
 * carry it. Delete both files at C8 (docs/plans/shell-convergence.md §6 C1).
 */

async function hasLeftovers(): Promise<boolean> {
  try {
    for (let i = 0; i < localStorage.length; i++) if (localStorage.key(i)?.startsWith('dashbord_mobile_')) return true
  } catch {
    // ignore
  }
  if (typeof indexedDB === 'undefined') return false
  if (typeof indexedDB.databases !== 'function') return true
  try {
    return (await indexedDB.databases()).some((d) => d.name === 'dashbord-mobile')
  } catch {
    return false
  }
}

export function LegacyOutboxDrain() {
  const { notify } = useShell()
  useEffect(() => {
    let live = true
    void (async () => {
      if (!(await hasLeftovers())) return
      const m = await import('./legacyOutboxDrain')
      const r = await m.drainLegacyOutbox()
      if (!live || !r || r.deferred) return
      const { text, isError } = m.drainMessage(r)
      notify(text, { isError, duration: 12000 })
    })().catch(() => {})
    return () => {
      live = false
    }
  }, [notify])
  return null
}
