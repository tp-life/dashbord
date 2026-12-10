import { useEffect, useRef } from 'react'
import { isPageHidden, subscribePageVisibility } from '../shell/visibility'

/*
 * Shared polling for data refreshes (not for UI clocks/tickers).
 *
 * Differences from a bare setInterval:
 *  - Pauses while the browser tab is hidden; when it becomes visible again an overdue poll runs at
 *    once and the cadence resumes.
 *  - Chains timeouts: the next poll is scheduled only after the previous one settles, so a slow
 *    backend (SSH, remote APIs) never piles up overlapping requests.
 *  - Errors thrown by the poll function are swallowed here; callers keep their own error state.
 */

export interface PollingOptions {
  /** Run once right away (default true). Set false when the caller already loaded. */
  immediate?: boolean
}

/** Starts polling `fn` every `intervalMs`; returns a stop function. Usable inside an effect. */
export function startPolling(fn: () => unknown, intervalMs: number, opts: PollingOptions = {}): () => void {
  if (!(intervalMs > 0)) {
    // No cadence: behave like a one-shot load.
    if (opts.immediate !== false) void Promise.resolve().then(fn).catch(() => {})
    return () => {}
  }
  let stopped = false
  let timer: number | undefined
  let running = false
  let lastRun = Date.now()

  const clear = () => {
    if (timer !== undefined) window.clearTimeout(timer)
    timer = undefined
  }
  const schedule = (delay: number) => {
    clear()
    if (stopped || isPageHidden()) return
    timer = window.setTimeout(run, Math.max(0, delay))
  }
  const run = async () => {
    timer = undefined
    if (stopped || running) return
    running = true
    lastRun = Date.now()
    try {
      await fn()
    } catch {
      // the caller owns error reporting
    } finally {
      running = false
    }
    schedule(intervalMs)
  }
  const onVisibility = () => {
    if (stopped) return
    if (isPageHidden()) {
      clear()
      return
    }
    if (running) return
    schedule(intervalMs - (Date.now() - lastRun))
  }

  const unsubVisibility = subscribePageVisibility(onVisibility)
  if (opts.immediate === false) schedule(intervalMs)
  else if (!isPageHidden()) void run()

  return () => {
    stopped = true
    clear()
    unsubVisibility()
  }
}

/**
 * Polls `fn` every `intervalMs` while `enabled`. Like the effects it replaces, a change of
 * `fn` (memoize it with useCallback), `intervalMs` or `enabled` restarts polling — with an immediate
 * run unless `immediate: false`.
 */
export function usePolling(fn: () => unknown, intervalMs: number, enabled = true, opts: PollingOptions = {}): void {
  const immediate = opts.immediate !== false
  const fnRef = useRef(fn)
  fnRef.current = fn
  useEffect(() => {
    if (!enabled || !(intervalMs > 0)) return
    return startPolling(() => fnRef.current(), intervalMs, { immediate })
    // `fn` is a dependency on purpose: a new callback (new filters, new id) means reload now.
  }, [enabled, intervalMs, immediate, fn])
}
