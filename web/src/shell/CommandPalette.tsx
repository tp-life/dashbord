import { useEffect, useMemo, useRef, useState } from 'react'
import { Loader2, Search } from 'lucide-react'
import { useEscape } from '../hooks/useEscape'
import type { CommandItem, CommandSearch, ModuleId } from './context'

interface Props {
  open: boolean
  module: ModuleId
  commands: CommandItem[]
  searches: CommandSearch[]
  onClose: () => void
  onRun: (item: CommandItem) => void
}

const MODULE_TAG: Record<ModuleId, string> = { home: '工作台', deploy: '远程', local: '本机', proxyd: '代理', tailscale: 'Tailnet' }

export function CommandPalette({ open, module, commands, searches, onClose, onRun }: Props) {
  const [query, setQuery] = useState('')
  const [activeIdx, setActiveIdx] = useState(0)
  const [remote, setRemote] = useState<CommandItem[]>([])
  const [searching, setSearching] = useState(false)
  const inputRef = useRef<HTMLInputElement | null>(null)

  useEscape(open, onClose)

  useEffect(() => {
    if (!open) return
    setQuery('')
    setActiveIdx(0)
    setRemote([])
    setTimeout(() => inputRef.current?.focus(), 20)
  }, [open])

  // Debounced async search sources (e.g. "installed but not yet managed" local services).
  useEffect(() => {
    const q = query.trim()
    if (!open || q.length < 2 || searches.length === 0) {
      setRemote([])
      setSearching(false)
      return
    }
    const ctrl = new AbortController()
    setSearching(true)
    const timer = setTimeout(async () => {
      const results = await Promise.all(searches.map((fn) => fn(q, ctrl.signal).catch(() => [] as CommandItem[])))
      if (!ctrl.signal.aborted) {
        setRemote(results.flat().slice(0, 20))
        setSearching(false)
      }
    }, 250)
    return () => {
      ctrl.abort()
      clearTimeout(timer)
    }
  }, [query, open, searches])

  const filtered = useMemo(() => {
    const q = query.trim().toLowerCase()
    // Current module first, so its commands win when the query is empty or ambiguous.
    const sorted = [...commands].sort((a, b) => Number(b.module === module) - Number(a.module === module))
    if (!q) return sorted.filter((c) => c.module === module).slice(0, 18)
    const local = sorted
      .filter(
        (it) =>
          it.title.toLowerCase().includes(q) ||
          it.category.toLowerCase().includes(q) ||
          (it.sub && it.sub.toLowerCase().includes(q)),
      )
      .slice(0, 24)
    return [...local, ...remote]
  }, [commands, module, query, remote])

  useEffect(() => {
    setActiveIdx(0)
  }, [query])

  if (!open) return null

  const choose = (it: CommandItem) => {
    onClose()
    onRun(it)
  }

  const onKeyDown = (e: React.KeyboardEvent) => {
    if (e.key === 'ArrowDown') {
      e.preventDefault()
      setActiveIdx((i) => (filtered.length === 0 ? 0 : (i + 1) % filtered.length))
    } else if (e.key === 'ArrowUp') {
      e.preventDefault()
      setActiveIdx((i) => (filtered.length === 0 ? 0 : (i - 1 + filtered.length) % filtered.length))
    } else if (e.key === 'Enter' && filtered[activeIdx]) {
      e.preventDefault()
      choose(filtered[activeIdx])
    }
  }

  return (
    <div
      onClick={onClose}
      className="fixed inset-0 z-[65] flex items-start justify-center bg-slate-900/70 px-4 pt-[12vh] backdrop-blur-sm"
    >
      <div
        onClick={(e) => e.stopPropagation()}
        onKeyDown={onKeyDown}
        className="flex max-h-[68vh] w-full max-w-xl flex-col overflow-hidden rounded-2xl border border-slate-700 bg-slate-900 shadow-2xl"
      >
        <div className="flex items-center gap-2.5 border-b border-slate-800 px-4 py-3">
          <Search className="h-4 w-4 shrink-0 text-indigo-400" />
          <input
            ref={inputRef}
            value={query}
            onChange={(e) => setQuery(e.target.value)}
            placeholder="搜索终端、发版、日志、本机服务、已安装服务、页面跳转..."
            className="flex-1 bg-transparent text-sm text-slate-100 placeholder:text-slate-500 focus:outline-none"
          />
          {searching && <Loader2 className="h-3.5 w-3.5 shrink-0 animate-spin text-slate-500" />}
          <kbd className="rounded border border-slate-700 bg-slate-800 px-1.5 py-0.5 font-mono text-[11px] text-slate-400">
            ESC
          </kbd>
        </div>

        <div className="min-h-0 flex-1 overflow-y-auto p-2">
          {filtered.length === 0 ? (
            <div className="py-10 text-center text-xs text-slate-500">
              {searching ? '正在搜索本机已安装的服务...' : '没有匹配的快捷指令'}
            </div>
          ) : (
            filtered.map((it, idx) => {
              const Icon = it.icon
              const active = idx === activeIdx
              return (
                <button
                  key={it.id}
                  type="button"
                  onMouseEnter={() => setActiveIdx(idx)}
                  onClick={() => choose(it)}
                  className={`flex w-full items-center justify-between gap-3 rounded-lg px-3 py-2 text-left text-xs transition ${
                    active ? 'bg-indigo-600/25 text-indigo-100' : 'text-slate-300 hover:bg-slate-800/70'
                  }`}
                >
                  <div className="flex min-w-0 items-center gap-2.5">
                    <Icon className={`h-4 w-4 shrink-0 ${active ? 'text-indigo-300' : 'text-slate-400'}`} />
                    <div className="min-w-0">
                      <div className="truncate font-medium">{it.title}</div>
                      {it.sub && <div className="truncate font-mono text-[11px] text-slate-500">{it.sub}</div>}
                    </div>
                  </div>
                  <span className="flex shrink-0 items-center gap-1">
                    {it.module !== module && (
                      <span className="rounded bg-teal-500/15 px-1 py-0.5 text-[10px] text-teal-300">{MODULE_TAG[it.module]}</span>
                    )}
                    <span className="rounded bg-slate-800 px-1.5 py-0.5 text-[11px] text-slate-400">{it.category}</span>
                  </span>
                </button>
              )
            })
          )}
        </div>
      </div>
    </div>
  )
}
