import { useCallback, useRef, useState } from 'react'
import type { AssetItemFailure } from './api'

export interface BatchOutcome {
  affected: number
  failed?: AssetItemFailure[]
  remote_deleted?: number
  kept_files?: number
}

export interface BatchReport {
  affected: number
  remoteDeleted: number
  keptFiles: number
  failed: AssetItemFailure[]
  /** Items never reached because the user stopped or a request failed. */
  skipped: number
  error: string
}

export interface BatchRunner {
  progress: { label: string; done: number; total: number; stopping: boolean } | null
  failures: { title: string; items: AssetItemFailure[] } | null
  dismissFailures: () => void
  stop: () => void
  /** Sends ids in chunks, one after another. Null if another batch is still running. */
  run: (label: string, ids: string[], size: number, send: (chunk: string[]) => Promise<BatchOutcome>) => Promise<BatchReport | null>
}

/** Runs slow batch operations in small requests, so they show progress and can be stopped in between. */
export function useBatchRunner(): BatchRunner {
  const [progress, setProgress] = useState<BatchRunner['progress']>(null)
  const [failures, setFailures] = useState<BatchRunner['failures']>(null)
  const running = useRef(false)
  const stopped = useRef(false)

  const run = useCallback<BatchRunner['run']>(async (label, ids, size, send) => {
    if (running.current) return null
    running.current = true
    stopped.current = false
    const report: BatchReport = { affected: 0, remoteDeleted: 0, keptFiles: 0, failed: [], skipped: 0, error: '' }
    let done = 0
    try {
      while (done < ids.length && !stopped.current) {
        setProgress({ label, done, total: ids.length, stopping: false })
        const chunk = ids.slice(done, done + size)
        const res = await send(chunk)
        done += chunk.length
        report.affected += res.affected
        report.remoteDeleted += res.remote_deleted ?? 0
        report.keptFiles += res.kept_files ?? 0
        report.failed.push(...(res.failed ?? []))
      }
    } catch (e) {
      report.error = e instanceof Error ? e.message : String(e)
    } finally {
      running.current = false
      setProgress(null)
    }
    report.skipped = ids.length - done
    if (report.failed.length > 0) setFailures({ title: label, items: report.failed })
    return report
  }, [])

  return {
    progress,
    failures,
    dismissFailures: useCallback(() => setFailures(null), []),
    stop: useCallback(() => {
      stopped.current = true
      setProgress((p) => p && { ...p, stopping: true })
    }, []),
    run,
  }
}

/** Closing part of a result message: what did not go through. Empty if everything did. */
export function batchProblems(r: BatchReport): string {
  const parts = []
  if (r.failed.length) parts.push(`失败 ${r.failed.length} 项`)
  if (r.skipped) parts.push(`未处理 ${r.skipped} 项`)
  if (r.error) parts.push(r.error)
  return parts.length ? `，${parts.join('，')}` : ''
}
