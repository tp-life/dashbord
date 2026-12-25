import { useEffect, useMemo, useState } from 'react'
import { ChevronDown, ChevronRight, FileText, Folder } from 'lucide-react'

interface Dir {
  name: string
  path: string
  dirs: Map<string, Dir>
  files: { name: string; path: string }[]
}

function build(paths: string[]): Dir {
  const root: Dir = { name: '', path: '', dirs: new Map(), files: [] }
  for (const p of paths) {
    const parts = p.split('/')
    let cur = root
    for (const part of parts.slice(0, -1)) {
      let next = cur.dirs.get(part)
      if (!next) cur.dirs.set(part, (next = { name: part, path: cur.path ? `${cur.path}/${part}` : part, dirs: new Map(), files: [] }))
      cur = next
    }
    cur.files.push({ name: parts[parts.length - 1], path: p })
  }
  return root
}

const MAX_MATCHES = 200

/** Folder tree of a repository with a file-name filter. Folders around the open file are expanded. */
export function FileTree({
  files,
  current,
  subdir,
  loc,
  read,
  marked,
  onOpen,
}: {
  files: string[]
  current: string
  /** Focus directory, expanded at first. */
  subdir: string
  loc: Map<string, number>
  read: Set<string>
  marked: Set<string>
  onOpen: (path: string) => void
}) {
  const [filter, setFilter] = useState('')
  const [open, setOpen] = useState<Set<string>>(new Set())
  const root = useMemo(() => build(files), [files])

  const expand = (path: string) =>
    setOpen((prev) => {
      const next = new Set(prev)
      const parts = path.split('/')
      parts.forEach((_, i) => next.add(parts.slice(0, i + 1).join('/')))
      return next
    })
  useEffect(() => {
    if (subdir) expand(subdir)
  }, [subdir])
  useEffect(() => {
    if (current.includes('/')) expand(current.slice(0, current.lastIndexOf('/')))
  }, [current])

  const q = filter.trim().toLowerCase()
  const matches = useMemo(() => (q ? files.filter((f) => f.toLowerCase().includes(q)) : []), [files, q])

  const fileRow = (path: string, label: string, depth: number) => (
    <button
      key={path}
      type="button"
      onClick={() => onOpen(path)}
      title={path}
      style={{ paddingLeft: 8 + depth * 12 }}
      className={`flex w-full items-center gap-1.5 rounded-md py-1 pr-2 text-left transition-colors ${
        current === path ? 'bg-primary-soft font-medium text-primary-ink' : 'text-body hover:bg-surface-strong/70 hover:text-ink'
      }`}
    >
      <FileText className="h-3.5 w-3.5 shrink-0 text-muted-soft" />
      <span className="min-w-0 flex-1 truncate font-mono text-[12px]">{label}</span>
      {marked.has(path) && <span className="h-1.5 w-1.5 shrink-0 rounded-full bg-primary" title="有笔记" />}
      {read.has(path) && (
        <span className="shrink-0 text-[11px] text-tone-ok" title="已读">
          ✓
        </span>
      )}
      <span className="shrink-0 font-mono text-[11px] tabular-nums text-muted-soft">{loc.get(path) ?? ''}</span>
    </button>
  )

  const renderDir = (d: Dir, depth: number): React.ReactNode => (
    <>
      {[...d.dirs.values()]
        .sort((a, b) => a.name.localeCompare(b.name))
        .map((sub) => {
          const on = open.has(sub.path)
          const Chevron = on ? ChevronDown : ChevronRight
          return (
            <div key={sub.path}>
              <button
                type="button"
                aria-expanded={on}
                onClick={() =>
                  setOpen((prev) => {
                    const next = new Set(prev)
                    if (!next.delete(sub.path)) next.add(sub.path)
                    return next
                  })
                }
                style={{ paddingLeft: 8 + depth * 12 }}
                className="flex w-full items-center gap-1 rounded-md py-1 pr-2 text-left text-ink hover:bg-surface-strong/70"
              >
                <Chevron className="h-3.5 w-3.5 shrink-0 text-muted" />
                <Folder className="h-3.5 w-3.5 shrink-0 text-muted" />
                <span className="truncate font-mono text-[12px]">{sub.name}</span>
              </button>
              {on && renderDir(sub, depth + 1)}
            </div>
          )
        })}
      {d.files.map((f) => fileRow(f.path, f.name, depth))}
    </>
  )

  return (
    <div className="space-y-1">
      <input value={filter} onChange={(e) => setFilter(e.target.value)} placeholder="按文件名筛选…" aria-label="按文件名筛选" className="ui-input ui-input-sm mb-1 w-full" />
      {q ? (
        <>
          {matches.slice(0, MAX_MATCHES).map((p) => fileRow(p, p, 0))}
          {matches.length === 0 && <div className="px-3 py-6 text-center text-muted">没有匹配的文件</div>}
          {matches.length > MAX_MATCHES && <div className="px-3 py-2 text-muted">还有 {matches.length - MAX_MATCHES} 个，请输入更多字符</div>}
        </>
      ) : (
        renderDir(root, 0)
      )}
    </div>
  )
}
