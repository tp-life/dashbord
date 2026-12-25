import { useCallback, useRef, useState } from 'react'
import { AlertCircle, CheckCircle2, Loader2, RotateCw, Upload, X } from 'lucide-react'
import { formatBytes } from './runtime'
import { assetsApi, type AssetSource } from './api'

export interface UploadQueueEntry {
  id: string
  file: File
  sourceId: string
  sourceKind: 's3' | 'local'
  prefix?: string
  collectionId?: string
  status: 'queued' | 'uploading' | 'done' | 'error' | 'cancelled'
  progress: number
  error?: string
}

export function useUploadQueue(opts: {
  onUploaded: () => void
  onNotify: (msg: string, isError?: boolean) => void
}) {
  const [entries, setEntries] = useState<UploadQueueEntry[]>([])
  const controllersRef = useRef<Map<string, AbortController>>(new Map())
  const runningRef = useRef(false)
  const queueRef = useRef<UploadQueueEntry[]>([])

  const updateEntry = useCallback((id: string, patch: Partial<UploadQueueEntry>) => {
    queueRef.current = queueRef.current.map((e) => (e.id === id ? { ...e, ...patch } : e))
    setEntries([...queueRef.current])
  }, [])

  const drain = useCallback(async () => {
    if (runningRef.current) return
    runningRef.current = true
    let uploadedAny = false
    try {
      while (true) {
        const next = queueRef.current.find((e) => e.status === 'queued')
        if (!next) break
        const ac = new AbortController()
        controllersRef.current.set(next.id, ac)
        updateEntry(next.id, { status: 'uploading', progress: 1, error: undefined })
        try {
          await assetsApi.uploadFile(next.file, {
            sourceId: next.sourceId,
            sourceKind: next.sourceKind,
            prefix: next.prefix,
            collectionId: next.collectionId,
            signal: ac.signal,
            onProgress: (pct) => updateEntry(next.id, { progress: pct }),
          })
          updateEntry(next.id, { status: 'done', progress: 100 })
          uploadedAny = true
        } catch (err) {
          if (err instanceof DOMException && err.name === 'AbortError') {
            updateEntry(next.id, { status: 'cancelled', error: '已取消' })
          } else {
            const msg = err instanceof Error ? err.message : String(err)
            updateEntry(next.id, { status: 'error', error: msg })
          }
        } finally {
          controllersRef.current.delete(next.id)
        }
      }
    } finally {
      runningRef.current = false
      if (uploadedAny) {
        opts.onUploaded()
      }
    }
  }, [opts, updateEntry])

  const enqueue = useCallback(
    (files: File[], target: AssetSource, extra?: { prefix?: string; collectionId?: string }) => {
      if (!files.length) return
      const added: UploadQueueEntry[] = files.map((file) => ({
        id: `${Date.now()}-${Math.random().toString(36).slice(2, 8)}`,
        file,
        sourceId: target.id,
        sourceKind: target.kind,
        prefix: extra?.prefix,
        collectionId: extra?.collectionId,
        status: 'queued',
        progress: 0,
      }))
      queueRef.current = [...queueRef.current, ...added]
      setEntries([...queueRef.current])
      void drain()
    },
    [drain],
  )

  const cancel = useCallback(
    (id: string) => {
      const ac = controllersRef.current.get(id)
      if (ac) {
        ac.abort()
      } else {
        updateEntry(id, { status: 'cancelled', error: '已取消' })
      }
    },
    [updateEntry],
  )

  const retry = useCallback(
    (id: string) => {
      updateEntry(id, { status: 'queued', progress: 0, error: undefined })
      void drain()
    },
    [drain, updateEntry],
  )

  const dismiss = useCallback((id: string) => {
    controllersRef.current.get(id)?.abort()
    queueRef.current = queueRef.current.filter((e) => e.id !== id)
    setEntries([...queueRef.current])
  }, [])

  const clearFinished = useCallback(() => {
    queueRef.current = queueRef.current.filter((e) => e.status === 'queued' || e.status === 'uploading')
    setEntries([...queueRef.current])
  }, [])

  return { entries, enqueue, cancel, retry, dismiss, clearFinished }
}

export function UploadQueue({
  entries,
  onCancel,
  onRetry,
  onDismiss,
  onClearFinished,
}: {
  entries: UploadQueueEntry[]
  onCancel: (id: string) => void
  onRetry: (id: string) => void
  onDismiss: (id: string) => void
  onClearFinished: () => void
}) {
  if (entries.length === 0) return null
  const activeCount = entries.filter((e) => e.status === 'queued' || e.status === 'uploading').length
  const finishedCount = entries.length - activeCount

  return (
    <div className="border-b border-hairline-soft bg-surface-soft/80 px-4 py-2 text-xs">
      <div className="mb-1.5 flex items-center justify-between gap-2">
        <div className="flex items-center gap-1.5 font-medium text-ink">
          <Upload className="h-3.5 w-3.5 text-primary" />
          <span>
            上传队列（{activeCount > 0 ? `进行中 ${activeCount}` : '全部已处理'} · 共 {entries.length} 个文件）
          </span>
        </div>
        {finishedCount > 0 && (
          <button
            type="button"
            className="text-[11px] text-muted hover:text-ink"
            onClick={onClearFinished}
          >
            清除已完成
          </button>
        )}
      </div>
      <div className="max-h-36 space-y-1.5 overflow-y-auto">
        {entries.map((e) => (
          <div key={e.id} className="flex items-center gap-2.5 rounded border border-hairline-soft bg-surface px-2.5 py-1.5">
            {e.status === 'uploading' ? (
              <Loader2 className="h-3.5 w-3.5 shrink-0 animate-spin text-primary" />
            ) : e.status === 'done' ? (
              <CheckCircle2 className="h-3.5 w-3.5 shrink-0 text-emerald-500" />
            ) : e.status === 'error' ? (
              <AlertCircle className="h-3.5 w-3.5 shrink-0 text-rose-500" />
            ) : (
              <Upload className="h-3.5 w-3.5 shrink-0 text-muted" />
            )}
            <div className="min-w-0 flex-1">
              <div className="flex items-center justify-between gap-2">
                <span className="truncate font-medium text-ink">{e.file.name}</span>
                <span className="shrink-0 text-[11px] text-muted">
                  {formatBytes(e.file.size)}
                  {e.status === 'uploading' ? ` · ${e.progress}%` : ''}
                  {e.status === 'queued' ? ' · 等待中' : ''}
                  {e.status === 'done' ? ' · 完成' : ''}
                  {e.status === 'cancelled' ? ' · 已取消' : ''}
                </span>
              </div>
              {(e.status === 'uploading' || e.status === 'queued') && (
                <div className="mt-1 h-1 w-full overflow-hidden rounded-full bg-surface-strong">
                  <div
                    className="h-full rounded-full bg-primary transition-all"
                    style={{ width: `${e.progress}%` }}
                  />
                </div>
              )}
              {e.status === 'error' && e.error && (
                <div className="mt-0.5 truncate text-[11px] text-rose-500" title={e.error}>
                  {e.error}
                </div>
              )}
            </div>
            <div className="flex shrink-0 items-center gap-1">
              {(e.status === 'error' || e.status === 'cancelled') && (
                <button
                  type="button"
                  className="rounded px-1.5 py-0.5 text-[11px] text-primary hover:bg-primary-soft"
                  title="重新上传"
                  onClick={() => onRetry(e.id)}
                >
                  <RotateCw className="inline h-3 w-3" /> 重试
                </button>
              )}
              {e.status === 'uploading' || e.status === 'queued' ? (
                <button
                  type="button"
                  className="rounded px-1.5 py-0.5 text-[11px] text-muted hover:bg-surface-strong hover:text-rose-500"
                  title="取消上传"
                  onClick={() => onCancel(e.id)}
                >
                  取消
                </button>
              ) : (
                <button
                  type="button"
                  className="rounded p-0.5 text-muted hover:bg-surface-strong hover:text-ink"
                  title="移除"
                  onClick={() => onDismiss(e.id)}
                >
                  <X className="h-3 w-3" />
                </button>
              )}
            </div>
          </div>
        ))}
      </div>
    </div>
  )
}
