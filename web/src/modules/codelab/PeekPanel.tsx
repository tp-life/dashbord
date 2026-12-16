import { useEffect, useMemo, useRef, useState } from 'react'
import { ChevronDown, ChevronRight, Loader2, X } from 'lucide-react'
import { highlightLines, languageOfPath } from '../../components/highlightLines'
import type { CodePos } from './CodeNav'
import { codelabApi, type NavLoc, type NavRefs } from './api'

const AROUND = 8

const TABS = [
  { id: 'all', label: '引用' },
  { id: 'def', label: '定义' },
  { id: 'impl', label: '实现' },
  { id: 'call', label: '调用' },
] as const
type TabId = (typeof TABS)[number]['id']

const keyOf = (l: NavLoc) => `${l.file}:${l.line}:${l.col}`

/** Source line with the identifier marked, without its indentation; a long start is cut so the match stays visible. */
function LineText({ loc }: { loc: NavLoc }) {
  const text = loc.text || ''
  const cut = text.length - text.trimStart().length
  return (
    <>
      {loc.col - cut > 32 ? `…${text.slice(loc.col - 22, loc.col)}` : text.slice(cut, loc.col)}
      <mark className="rounded-sm bg-tone-warn-soft px-0.5 text-ink">{text.slice(loc.col, loc.end)}</mark>
      {text.slice(loc.end)}
    </>
  )
}

/**
 * Every use of a symbol in one place, like "peek references" in an editor: the list shows the code
 * of each line, the selected one is previewed with its surroundings, and only Enter or a double
 * click leaves the file being read.
 */
export function PeekPanel({ repoId, pos, onOpen, onClose }: { repoId: string; pos: CodePos; onOpen: (loc: NavLoc) => void; onClose: () => void }) {
  const [res, setRes] = useState<NavRefs | null>(null)
  const [error, setError] = useState('')
  const [tab, setTab] = useState<TabId>('all')
  const [sel, setSel] = useState('')
  const [folded, setFolded] = useState<Set<string>>(new Set())
  const [files, setFiles] = useState<Record<string, string>>({})
  const loading = useRef(new Set<string>())
  const listRef = useRef<HTMLDivElement | null>(null)

  useEffect(() => {
    let stale = false
    setRes(null)
    setError('')
    setTab('all')
    setFolded(new Set())
    codelabApi
      .navReferences(repoId, pos)
      .then((r) => {
        if (stale) return
        setRes(r)
        // Start next to the place the question came from.
        const here = r.refs.findIndex((l) => l.file === pos.file && l.line === pos.line && l.col === pos.col)
        const first = r.refs[here + 1] || r.refs[0] || r.impls[0]
        setSel(first ? keyOf(first) : '')
      })
      .catch((e: unknown) => {
        if (!stale) setError(e instanceof Error ? e.message : '查询引用失败')
      })
    return () => {
      stale = true
    }
  }, [repoId, pos])

  useEffect(() => {
    if (res) listRef.current?.focus({ preventScroll: true })
  }, [res])

  const byTab = useMemo<Record<TabId, NavLoc[]>>(
    () => ({
      all: res?.refs || [],
      def: (res?.refs || []).filter((l) => l.kind === 'def'),
      impl: res?.impls || [],
      call: (res?.refs || []).filter((l) => l.kind === 'call'),
    }),
    [res],
  )
  const items = byTab[tab]
  const groups = useMemo(() => {
    const m = new Map<string, NavLoc[]>()
    for (const l of items) m.set(l.file, [...(m.get(l.file) || []), l])
    return [...m]
  }, [items])
  const visible = useMemo(() => groups.flatMap(([f, ls]) => (folded.has(f) ? [] : ls)), [groups, folded])
  const current = items.find((l) => keyOf(l) === sel) || items[0] || null

  const curFile = current?.file || ''
  useEffect(() => {
    if (!curFile || files[curFile] !== undefined || loading.current.has(curFile)) return
    loading.current.add(curFile)
    codelabApi
      .readFile(repoId, curFile)
      .then((r) => setFiles((f) => ({ ...f, [curFile]: r.content })))
      .catch(() => setFiles((f) => ({ ...f, [curFile]: '' })))
      .finally(() => loading.current.delete(curFile))
  }, [repoId, curFile, files])
  const preview = useMemo(() => (files[curFile] ? highlightLines(files[curFile], languageOfPath(curFile)) : null), [files, curFile])

  useEffect(() => {
    listRef.current?.querySelector('[aria-selected="true"]')?.scrollIntoView({ block: 'nearest' })
  }, [sel, tab])

  const onKeyDown = (e: React.KeyboardEvent) => {
    if (e.key === 'Escape') onClose()
    else if (e.key === 'Enter' && current) onOpen(current)
    else if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
      const i = current ? visible.findIndex((l) => keyOf(l) === keyOf(current)) : -1
      const next = visible[Math.max(0, Math.min(visible.length - 1, i + (e.key === 'ArrowDown' ? 1 : -1)))]
      if (next) setSel(keyOf(next))
    } else return
    e.preventDefault()
    e.stopPropagation()
  }

  const from = current ? Math.max(1, current.line - AROUND) : 1
  return (
    <section aria-label={`${pos.name} 的引用`} onKeyDown={onKeyDown} className="flex h-[46%] min-h-56 shrink-0 flex-col border-t-2 border-primary bg-canvas text-[12px]">
      <div className="flex h-9 shrink-0 items-center gap-2 border-b border-hairline bg-surface/60 px-3">
        <span className="truncate font-mono font-semibold text-ink">{pos.name}</span>
        {TABS.map((t) =>
          t.id === 'all' || byTab[t.id].length > 0 ? (
            <button
              key={t.id}
              type="button"
              aria-pressed={tab === t.id}
              onClick={() => setTab(t.id)}
              className={`shrink-0 rounded px-1.5 py-0.5 ${tab === t.id ? 'bg-primary-soft font-medium text-primary-ink' : 'text-muted hover:text-ink'}`}
            >
              {t.label} {byTab[t.id].length}
            </button>
          ) : null,
        )}
        <span className="ml-auto hidden shrink-0 text-[11px] text-muted xl:inline">↑↓ 预览 · 回车或双击打开</span>
        <button type="button" aria-label="关闭引用面板" title="关闭（Esc）" onClick={onClose} className="ui-icon-btn ml-auto h-6 w-6 shrink-0 xl:ml-0">
          <X className="h-3.5 w-3.5" />
        </button>
      </div>

      {error ? (
        <div className="p-3 text-tone-error">{error}</div>
      ) : !res ? (
        <div className="flex items-center gap-2 p-3 text-muted">
          <Loader2 className="h-3.5 w-3.5 animate-spin" />
          正在查找引用…
        </div>
      ) : (
        <div className="grid min-h-0 flex-1 grid-rows-2 sm:grid-cols-[minmax(0,2fr)_minmax(0,3fr)] sm:grid-rows-1">
          <div ref={listRef} role="listbox" tabIndex={0} aria-label="引用列表" className="min-h-0 overflow-y-auto border-b border-hairline py-1 outline-none sm:border-b-0 sm:border-r">
            {items.length === 0 && <div className="px-3 py-2 text-muted">没有找到</div>}
            {groups.map(([file, locs]) => {
              const shut = folded.has(file)
              const slash = file.lastIndexOf('/')
              return (
                <div key={file}>
                  <button
                    type="button"
                    title={file}
                    aria-expanded={!shut}
                    onClick={() =>
                      setFolded((s) => {
                        const n = new Set(s)
                        if (!n.delete(file)) n.add(file)
                        return n
                      })
                    }
                    className="flex w-full items-center gap-1 px-2 py-1 text-left hover:bg-surface-strong/70"
                  >
                    {shut ? <ChevronRight className="h-3 w-3 shrink-0 text-muted" /> : <ChevronDown className="h-3 w-3 shrink-0 text-muted" />}
                    <span className="shrink-0 font-medium text-ink">{file.slice(slash + 1)}</span>
                    <span className="truncate text-[11px] text-muted">{file.slice(0, Math.max(0, slash))}</span>
                    <span className="ml-auto shrink-0 rounded-full bg-surface-strong px-1.5 text-[11px] tabular-nums text-muted">{locs.length}</span>
                  </button>
                  {!shut &&
                    locs.map((l) => {
                      const on = current !== null && keyOf(l) === keyOf(current)
                      return (
                        <div
                          key={keyOf(l)}
                          role="option"
                          aria-selected={on}
                          onClick={() => setSel(keyOf(l))}
                          onDoubleClick={() => onOpen(l)}
                          title={l.in ? `在 ${l.in} 中` : undefined}
                          className={`flex cursor-pointer gap-2 py-0.5 pl-5 pr-2 font-mono ${on ? 'bg-primary-soft' : 'hover:bg-surface-strong/60'}`}
                        >
                          <span className="w-9 shrink-0 text-right text-[11px] leading-[18px] tabular-nums text-muted-soft">{l.line}</span>
                          <span className="truncate text-body">
                            <LineText loc={l} />
                          </span>
                          {l.kind === 'def' && <span className="ml-auto shrink-0 font-sans text-[11px] text-primary-ink">定义</span>}
                        </div>
                      )
                    })}
                </div>
              )
            })}
            {res.truncated && <div className="px-3 py-1 text-muted">引用太多，只列出前一部分</div>}
          </div>

          <div className="flex min-h-0 min-w-0 flex-col">
            {current && (
              <>
                <div className="flex shrink-0 items-center gap-2 border-b border-hairline-soft px-3 py-1 text-[11px] text-muted">
                  <span className="truncate font-mono">
                    {current.file}:{current.line}
                    {current.in ? ` · ${current.in}` : ''}
                  </span>
                  <button type="button" onClick={() => onOpen(current)} className="ml-auto shrink-0 text-primary hover:underline">
                    打开
                  </button>
                </div>
                <div className="ui-code-editor min-h-0 flex-1 overflow-auto py-1 font-mono leading-[1.6]" onDoubleClick={() => onOpen(current)}>
                  {preview ? (
                    <div className="w-max min-w-full">
                      {preview.slice(from - 1, current.line + AROUND).map((html, i) => (
                        <div key={from + i} className={`flex gap-3 px-2 ${from + i === current.line ? 'bg-tone-warn-soft/75' : ''}`}>
                          <span className="w-9 shrink-0 select-none text-right text-[11px] leading-[1.75] tabular-nums text-muted-soft">{from + i}</span>
                          <span className="whitespace-pre text-ink" dangerouslySetInnerHTML={{ __html: html || '&nbsp;' }} />
                        </div>
                      ))}
                    </div>
                  ) : (
                    <div className="px-3 py-2 font-sans text-muted">{files[curFile] === '' ? '无法读取这个文件' : '加载中…'}</div>
                  )}
                </div>
              </>
            )}
          </div>
        </div>
      )}
    </section>
  )
}
