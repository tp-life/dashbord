import { useRef, useState } from 'react'
import { Loader2, Search } from 'lucide-react'
import { codelabApi, type CodeSearchHit } from './api'

/** Full-text search in the repository; case only matters once the query has a capital letter. */
export function SearchPanel({ repoId, onOpen }: { repoId: string; onOpen: (path: string, line: number) => void }) {
  const [q, setQ] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [res, setRes] = useState<{ items: CodeSearchHit[]; truncated: boolean } | null>(null)
  const seq = useRef(0)

  const run = async () => {
    const mine = ++seq.current
    setBusy(true)
    setError('')
    try {
      const r = await codelabApi.search(repoId, q.trim())
      if (mine === seq.current) setRes(r)
    } catch (e: unknown) {
      if (mine === seq.current) setError(e instanceof Error ? e.message : '搜索失败')
    } finally {
      if (mine === seq.current) setBusy(false)
    }
  }

  const groups: [string, CodeSearchHit[]][] = []
  for (const h of res?.items || []) {
    const last = groups[groups.length - 1]
    if (last && last[0] === h.file) last[1].push(h)
    else groups.push([h.file, [h]])
  }

  return (
    <div className="space-y-2">
      <form
        onSubmit={(e) => {
          e.preventDefault()
          if (q.trim().length >= 2) void run()
        }}
        className="flex gap-1.5"
      >
        <input value={q} onChange={(e) => setQ(e.target.value)} placeholder="搜索代码，回车开始" aria-label="搜索代码" className="ui-input ui-input-sm min-w-0 flex-1" />
        <button type="submit" disabled={busy || q.trim().length < 2} aria-label="搜索" className="ui-btn ui-btn-sm">
          {busy ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Search className="h-3.5 w-3.5" />}
        </button>
      </form>
      {error && <div className="px-1 text-tone-error">{error}</div>}
      {res && !error && (
        <div className="px-1 text-muted">
          {res.items.length === 0 ? '没有找到' : `${res.items.length} 处匹配${res.truncated ? '（结果较多，只显示一部分）' : ''}`}
        </div>
      )}
      {groups.map(([file, hits]) => (
        <div key={file}>
          <div className="truncate px-1 py-0.5 font-mono text-[12px] font-medium text-ink" title={file}>
            {file}
          </div>
          {hits.map((h) => (
            <button key={h.line} type="button" onClick={() => onOpen(h.file, h.line)} className="flex w-full gap-2 rounded-md px-2 py-0.5 text-left hover:bg-surface-strong/70">
              <span className="w-9 shrink-0 text-right font-mono text-[11px] tabular-nums text-muted-soft">{h.line}</span>
              <span className="truncate font-mono text-[12px] text-body">{h.text}</span>
            </button>
          ))}
        </div>
      ))}
    </div>
  )
}
