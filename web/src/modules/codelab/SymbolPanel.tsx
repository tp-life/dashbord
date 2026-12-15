import { useEffect, useState } from 'react'
import { Loader2, X } from 'lucide-react'
import { codelabApi, type AnalysisResult, type CallEdge, type SymbolLookup } from './api'

/** Definitions, callers and callees of a symbol, plus the call chain over several levels. */
export function SymbolPanel({
  repoId,
  info,
  analysis,
  onOpen,
  onLookup,
  onClose,
}: {
  repoId: string
  info: SymbolLookup
  analysis: AnalysisResult | null
  onOpen: (path: string, line: number) => void
  onLookup: (name: string) => void
  onClose: () => void
}) {
  const [dir, setDir] = useState<'up' | 'down'>('down')
  const [graph, setGraph] = useState<CallEdge[] | null>(null)
  const [busy, setBusy] = useState(false)
  useEffect(() => setGraph(null), [info.name])

  const loadGraph = async (d: 'up' | 'down') => {
    setDir(d)
    setBusy(true)
    try {
      setGraph((await codelabApi.callGraph(repoId, info.name, d)).edges || [])
    } catch {
      setGraph([])
    } finally {
      setBusy(false)
    }
  }

  const callees = [...new Map((info.callees || []).map((c) => [c.callee, c])).values()]
  const callers = info.callers || []
  const defOf = (full: string) => analysis?.symbols.find((s) => s.full === full)
  const chip = 'rounded border border-hairline bg-canvas px-1.5 py-0.5 font-mono text-[11px] text-ink hover:border-primary'

  return (
    <div className="max-h-64 shrink-0 space-y-1.5 overflow-y-auto border-b border-hairline bg-primary-soft/40 px-3.5 py-2.5 text-[12px]">
      <div className="flex items-center justify-between">
        <span className="font-mono font-semibold text-primary-ink">符号：{info.name}</span>
        <button type="button" aria-label="关闭符号面板" onClick={onClose} className="ui-icon-btn h-6 w-6">
          <X className="h-3.5 w-3.5" />
        </button>
      </div>
      {(info.defs || []).length > 0 ? (
        <div className="flex flex-wrap items-center gap-1.5">
          <span className="text-muted">定义：</span>
          {info.defs.map((d, i) => (
            <button key={i} type="button" onClick={() => onOpen(d.file, d.line)} className="font-mono text-primary hover:underline">
              {d.file}:{d.line}
            </button>
          ))}
        </div>
      ) : (
        <div className="text-muted">仓库里没有这个名字的函数或类型定义</div>
      )}
      {callers.length > 0 && (
        <div className="flex flex-wrap items-center gap-1.5">
          <span className="text-muted">被谁调用：</span>
          {callers.slice(0, 8).map((c, i) => (
            <button key={i} type="button" onClick={() => onOpen(c.caller_file, c.caller_line)} className={chip}>
              {c.caller}
              {c.via_interface ? '（经接口）' : ''}
            </button>
          ))}
          {callers.length > 8 && <span className="text-muted">等 {callers.length} 处</span>}
        </div>
      )}
      {callees.length > 0 && (
        <div className="flex flex-wrap items-center gap-1.5">
          <span className="text-muted">调用了：</span>
          {callees.slice(0, 12).map((c, i) => {
            const def = defOf(c.callee)
            return (
              <button key={i} type="button" onClick={() => (def ? onOpen(def.file, def.line) : onOpen(c.caller_file, c.caller_line))} className={chip}>
                {c.callee}
                {c.via_interface ? '（经接口）' : ''}
              </button>
            )
          })}
          {callees.length > 12 && <span className="text-muted">等 {callees.length} 个</span>}
        </div>
      )}
      {(callers.length > 0 || callees.length > 0) && (
        <div className="flex items-center gap-2">
          <span className="text-muted">多层调用链：</span>
          <button type="button" disabled={busy} onClick={() => void loadGraph('up')} className="text-primary hover:underline">
            向上追溯
          </button>
          <button type="button" disabled={busy} onClick={() => void loadGraph('down')} className="text-primary hover:underline">
            向下展开
          </button>
          {busy && <Loader2 className="h-3.5 w-3.5 animate-spin text-muted" />}
        </div>
      )}
      {graph && (
        <div className="space-y-0.5 rounded-lg border border-hairline bg-canvas p-2">
          {graph.length === 0 && <div className="text-muted">没有更多调用</div>}
          {graph.slice(0, 200).map((e, i) => (
            <div key={i}>
              {(i === 0 || graph[i - 1].level !== e.level) && (
                <div className="pt-1 text-[11px] text-muted">
                  {dir === 'up' ? '上' : '下'}游第 {e.level} 层
                </div>
              )}
              <div className="flex min-w-0 items-center gap-1 pl-2 font-mono text-[11px]">
                <button type="button" onClick={() => onOpen(e.caller_file, e.caller_line)} title="打开调用位置" className="truncate text-ink hover:underline">
                  {e.caller}
                </button>
                <span className="shrink-0 text-muted">→</span>
                <button type="button" onClick={() => onLookup(e.callee)} title="查看这个符号" className="truncate text-primary-ink hover:underline">
                  {e.callee}
                </button>
              </div>
            </div>
          ))}
          {graph.length > 200 && <div className="text-muted">还有 {graph.length - 200} 条，可在源码设置里调小展开深度</div>}
        </div>
      )}
    </div>
  )
}
