import { useCallback, useEffect, useState } from 'react'
import { ChevronRight, Loader2, RotateCcw } from 'lucide-react'
import { assetsApi, type AssetIgnoredKey } from './api'

interface Props {
  sourceId: string
  onNotify: (msg: string, isError?: boolean) => void
}

/** Paths that scans of a source skip because the user removed them from the index but kept the file. */
export function IgnoredKeysBox({ sourceId, onNotify }: Props) {
  const [list, setList] = useState<AssetIgnoredKey[] | null>(null)
  const [error, setError] = useState('')
  const [open, setOpen] = useState(false)
  const [busy, setBusy] = useState(false)

  const load = useCallback(async () => {
    try {
      setList(await assetsApi.listIgnored(sourceId))
      setError('')
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e))
    }
  }, [sourceId])

  useEffect(() => {
    setList(null)
    setOpen(false)
    void load()
  }, [load])

  const restore = async (ids: string[]) => {
    setBusy(true)
    try {
      const res = await assetsApi.restoreIgnored(sourceId, ids)
      onNotify(`已恢复 ${res.restored} 项，下次扫描时重新入库`)
      await load()
    } catch (e) {
      onNotify(e instanceof Error ? e.message : String(e), true)
    } finally {
      setBusy(false)
    }
  }

  return (
    <div className="rounded-lg border border-hairline-soft bg-surface">
      <div className="flex items-center justify-between gap-2 p-3">
        <button
          type="button"
          className="flex min-w-0 flex-1 items-center gap-1.5 text-left disabled:cursor-default"
          aria-expanded={open}
          disabled={!list?.length}
          onClick={() => setOpen((v) => !v)}
        >
          <ChevronRight className={`h-3.5 w-3.5 shrink-0 text-muted transition ${open ? 'rotate-90' : ''} ${list?.length ? '' : 'opacity-0'}`} />
          <span className="min-w-0">
            <span className="block text-xs font-medium text-ink">忽略名单{list ? `（${list.length}）` : ''}</span>
            <span className="block text-[11px] text-muted">
              {error ? `读取失败：${error}` : '移出素材库但保留原文件的素材，扫描时会跳过；随素材模块多端同步'}
            </span>
          </span>
        </button>
        {list === null && !error && <Loader2 className="h-3.5 w-3.5 animate-spin text-muted" />}
        {open && list && list.length > 1 && (
          <button type="button" className="ui-btn shrink-0 text-xs" disabled={busy} onClick={() => void restore(list.map((k) => k.id))}>
            全部恢复
          </button>
        )}
      </div>
      {open && list && list.length > 0 && (
        <ul className="max-h-56 divide-y divide-hairline-soft overflow-y-auto border-t border-hairline-soft">
          {list.map((k) => (
            <li key={k.id} className="flex items-center gap-2 px-3 py-1.5">
              <span className="min-w-0 flex-1 truncate font-mono text-[11px] text-ink" title={k.object_key}>
                {k.object_key}
              </span>
              <button type="button" className="ui-btn shrink-0 text-xs" disabled={busy} onClick={() => void restore([k.id])}>
                <RotateCcw className="h-3 w-3" /> 恢复
              </button>
            </li>
          ))}
        </ul>
      )}
    </div>
  )
}
