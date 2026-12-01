import { useEffect, useMemo, useRef, useState } from 'react'
import { CornerDownLeft, Loader2, Search } from 'lucide-react'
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

const MODULE_TAG: Record<ModuleId, string> = { home: '工作台', projects: '项目', deploy: '部署', local: '本机', proxyd: '代理', tailscale: 'Tailnet' }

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

  const choose = (it: CommandItem) => {
    if (!open) return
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

  // Group consecutive items by category for section headings.
  let lastCat = ''
  return (
    <div
      onClick={onClose}
      data-state={open ? 'open' : 'closed'}
      className="ui-overlay fixed inset-0 z-[65] flex items-start justify-center px-4 pt-[14vh]"
    >
      <div
        onClick={(e) => e.stopPropagation()}
        onKeyDown={onKeyDown}
        role="dialog"
        aria-label="快捷搜索与跳转"
        className="flex max-h-[64vh] w-full max-w-[600px] flex-col overflow-hidden rounded-xl border border-hairline bg-canvas shadow-2xl"
      >
        <div className="flex h-12 items-center gap-3 border-b border-hairline px-4">
          {searching ? <Loader2 className="h-4 w-4 shrink-0 animate-spin text-muted" /> : <Search className="h-4 w-4 shrink-0 text-muted" />}
          <input
            ref={inputRef}
            value={query}
            onChange={(e) => setQuery(e.target.value)}
            placeholder="搜索页面、服务、终端、日志、操作…"
            role="combobox"
            aria-expanded
            aria-controls="cmd-list"
            className="h-full flex-1 bg-transparent text-[14px] text-ink placeholder:text-muted-soft focus:outline-none"
          />
          <kbd className="ui-kbd">Esc</kbd>
        </div>

        <div id="cmd-list" role="listbox" className="min-h-0 flex-1 overflow-y-auto p-1.5">
          {filtered.length === 0 ? (
            <div className="py-12 text-center text-[13px] text-muted">{searching ? '正在搜索本机已安装的服务…' : '没有匹配的结果'}</div>
          ) : (
            filtered.map((it, idx) => {
              const Icon = it.icon
              const active = idx === activeIdx
              const heading = it.category !== lastCat
              lastCat = it.category
              return (
                <div key={it.id}>
                  {heading && <div className="ui-eyebrow px-2.5 pb-1 pt-2.5">{it.category}</div>}
                  <button
                    type="button"
                    role="option"
                    aria-selected={active}
                    ref={active ? (el) => el?.scrollIntoView({ block: 'nearest' }) : undefined}
                    onMouseMove={() => idx !== activeIdx && setActiveIdx(idx)}
                    onClick={() => choose(it)}
                    className={`flex h-10 w-full items-center justify-between gap-3 rounded-md px-2.5 text-left text-[13px] transition-none ${
                      active ? 'bg-surface-strong text-ink' : 'text-body'
                    }`}
                  >
                    <span className="flex min-w-0 items-center gap-2.5">
                      <Icon className={`h-4 w-4 shrink-0 ${active ? 'text-primary' : 'text-muted'}`} />
                      <span className="truncate font-medium">{it.title}</span>
                      {it.sub && <span className="truncate font-mono text-[11px] text-muted-soft">{it.sub}</span>}
                    </span>
                    <span className="flex shrink-0 items-center gap-1.5">
                      {it.module !== module && <span className="rounded-sm bg-surface-sunken px-1.5 py-px text-[11px] text-muted">{MODULE_TAG[it.module] || it.module}</span>}
                      {active && <CornerDownLeft className="h-3.5 w-3.5 text-muted" />}
                    </span>
                  </button>
                </div>
              )
            })
          )}
        </div>
        <div className="flex h-9 shrink-0 items-center gap-4 border-t border-hairline bg-surface px-4 text-[11px] text-muted">
          <span className="flex items-center gap-1">
            <kbd className="ui-kbd">↑</kbd>
            <kbd className="ui-kbd">↓</kbd> 选择
          </span>
          <span className="flex items-center gap-1">
            <kbd className="ui-kbd">↵</kbd> 打开
          </span>
          <span className="ml-auto">输入两个字以上会同时搜索本机已安装的服务</span>
        </div>
      </div>
    </div>
  )
}
