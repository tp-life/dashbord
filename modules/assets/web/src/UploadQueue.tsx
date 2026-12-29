/** 素材上传队列只保存当前页面的实时进度，刷新后不恢复，不持久化或同步。 */
import { useCallback, useRef, useState } from 'react'
import { AlertCircle, CheckCircle2, Loader2, RotateCw, Upload, X } from 'lucide-react'
import { formatBytes } from './runtime'
import { assetsApi, type AssetSource, type UploadProgress } from './api'

/** 队列项保留原始存储源信息，避免切换目录后把重试请求发送到另一个桶。 */
export interface UploadQueueEntry {
  id: string
  file: File
  sourceId: string
  sourceKind: 's3' | 'local'
  provider: string
  prefix?: string
  collectionId?: string
  status: 'queued' | 'uploading' | 'done' | 'error' | 'cancelled'
  progress?: UploadProgress
  error?: string
}

/**
 * 依次处理用户选中的文件。参数 opts 为完成刷新及通知回调，返回队列快照和操作方法。
 * 上传失败或取消只更新当前文件，后续任务继续执行。
 */
export function useUploadQueue(opts: {
  onUploaded: () => void
  onNotify: (msg: string, isError?: boolean) => void
}) {
  const [entries, setEntries] = useState<UploadQueueEntry[]>([])
  const controllersRef = useRef<Map<string, AbortController>>(new Map())
  const runningRef = useRef(false)
  const queueRef = useRef<UploadQueueEntry[]>([])

  /** 按字符串 id 合并队列项的部分字段 patch，同步更新渲染快照；已移除项忽略，无返回值或异常。 */
  const updateEntry = useCallback((id: string, patch: Partial<UploadQueueEntry>) => {
    queueRef.current = queueRef.current.map((e) => (e.id === id ? { ...e, ...patch } : e))
    setEntries([...queueRef.current])
  }, [])

  /** 单消费者循环，防止并发添加文件时重复上传。无参数，返回 Promise<void>，传输异常写回对应行。 */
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
        updateEntry(next.id, { status: 'uploading', progress: { label: '正在提交到工作台' }, error: undefined })
        try {
          await assetsApi.uploadFile(next.file, {
            sourceId: next.sourceId,
            sourceKind: next.sourceKind,
            provider: next.provider,
            prefix: next.prefix,
            collectionId: next.collectionId,
            signal: ac.signal,
            onProgress: (progress) => updateEntry(next.id, { progress }),
          })
          updateEntry(next.id, { status: 'done', progress: undefined })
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

  /** 将文件数组 files、目标源 target 和可选目录参数 extra 入队。无返回值，空数组忽略，错误由消费循环处理。 */
  const enqueue = useCallback(
    (files: File[], target: AssetSource, extra?: { prefix?: string; collectionId?: string }) => {
      if (!files.length) return
      const added: UploadQueueEntry[] = files.map((file) => ({
        id: `${Date.now()}-${Math.random().toString(36).slice(2, 8)}`,
        file,
        sourceId: target.id,
        sourceKind: target.kind,
        provider: target.provider,
        prefix: extra?.prefix,
        collectionId: extra?.collectionId,
        status: 'queued',
      }))
      queueRef.current = [...queueRef.current, ...added]
      setEntries([...queueRef.current])
      void drain()
    },
    [drain],
  )

  /** 按字符串 id 中断当前传输或取消尚未开始的队列项，无返回值，取消异常由消费循环识别。 */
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

  /** 按字符串 id 重新排队，丢弃上一次进度。无返回值，异常由消费循环处理。 */
  const retry = useCallback(
    (id: string) => {
      updateEntry(id, { status: 'queued', progress: undefined, error: undefined })
      void drain()
    },
    [drain, updateEntry],
  )

  /** 按字符串 id 移除任务并终止在途请求，无返回值，已移除项忽略。 */
  const dismiss = useCallback((id: string) => {
    controllersRef.current.get(id)?.abort()
    queueRef.current = queueRef.current.filter((e) => e.id !== id)
    setEntries([...queueRef.current])
  }, [])

  /** 清除已结束的队列项，保留在途请求，无参数、返回值或异常。 */
  const clearFinished = useCallback(() => {
    queueRef.current = queueRef.current.filter((e) => e.status === 'queued' || e.status === 'uploading')
    setEntries([...queueRef.current])
  }, [])

  return { entries, enqueue, cancel, retry, dismiss, clearFinished }
}

/**
 * 渲染队列和每个文件当前阶段。参数为 UploadQueueEntry 数组和操作回调，返回界面或空值。
 * 字节数未知时仅显示阶段，零字节文件不做除法。请求异常由队列项提供。
 */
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
        {entries.map((e) => {
          // 即使请求体已写完，仍需等待桶确认及入库。此时隐藏百分比，避免提前宣布完成。
          const sent = e.progress?.bytes
          const percent = sent !== undefined && sent < e.file.size ? Math.floor(100 * sent / e.file.size) : undefined
          return (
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
                <div className="flex flex-wrap items-center justify-between gap-x-2">
                  <span className="truncate font-medium text-ink">{e.file.name}</span>
                  <span className="shrink-0 text-[11px] text-muted">
                    {e.status === 'uploading' && e.progress && `${e.progress.label} · `}
                    {e.status === 'uploading' && percent !== undefined && sent !== undefined && `${percent}% · ${formatBytes(sent)} / `}
                    {formatBytes(e.file.size)}
                    {e.status === 'queued' ? ' · 等待中' : ''}
                    {e.status === 'done' ? ' · 完成' : ''}
                    {e.status === 'cancelled' ? ' · 已取消' : ''}
                  </span>
                </div>
                {e.status === 'uploading' && percent !== undefined && (
                  <div role="progressbar" aria-label={e.file.name} aria-valuenow={percent} className="mt-1 h-1 w-full overflow-hidden rounded-full bg-surface-strong">
                    <div
                      className="h-full rounded-full bg-primary transition-all"
                      style={{ width: `${percent}%` }}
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
          )
        })}
      </div>
    </div>
  )
}
