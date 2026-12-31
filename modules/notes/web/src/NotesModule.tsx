/** 笔记工作区负责目录、页签以及主栏和对照栏的编辑会话。 */
import { lazy, Suspense, useCallback, useEffect, useMemo, useRef, useState, type DragEvent, type ReactNode } from 'react'
import { ArrowLeftRight, CalendarDays, ChevronLeft, ChevronRight, ChevronsDownUp, Clock, Columns2, Download, EyeOff, FilePlus2, FileText, HardDrive, Hash, Inbox, Keyboard, LayoutGrid, ListChecks, Loader2, Lock, NotebookPen, Palette, Paperclip, Pin, Plus, RotateCcw, Search, Sparkles, Trash2, Upload, Waypoints, X } from 'lucide-react'
import { readHash, writeHash, RowMenu } from './runtime'
import { ShellLayout } from './runtime'
import { moduleSettingsTab, useRegisterCommands, useRegisterSearch, useSettingsChanged, useShell, type CommandItem } from './runtime'
import { useLiveEvent } from './runtime'
import { Dialog, Field } from './runtime'
import { EmptyState } from './runtime'
import { fmtAgo } from './runtime'
import { DEFAULT_SETTINGS, downloadExport, formatFullDateTime, isLockedError, notesApi, noteTitle, openNote, queryApi, setUnlockToken, settingsApi, trashApi, unlockToken, type Note, type NotesSettings } from './api'
import { SearchReplacePanel, type SearchPanelScope } from './SearchReplacePanel'
import { openSearchHit } from './searchLocation'
import { mergeMetadata, useNoteDirectory, type NoteDirectory } from './useNoteDirectory'
import type { NoteQueryHit, NoteTreePage } from './api'
import { QuickAccessViewsDialog } from './QuickAccessViewsDialog'
import { InboxDialog } from './InboxDialog'
import { AttachmentManagerDialog } from './AttachmentManagerDialog'
import { actions, chordOf, formatChord, useNoteShortcuts } from './editorShortcuts'
import { ShortcutsHelpDialog } from './ShortcutsHelpDialog'
import { scheduleOfflineValidation } from './OfflineNotebook'
import { OfflinePackageDialog } from './OfflinePackageDialog'
import { NotesAIDialog, type AIEntry, type AIHistoryItem } from './NotesAIDialog'
import { compareNavStack, noteNavStack } from './readingClient'
import {
  closeTabInWorkspace,
  closeAdjacentTabs, reorderWorkspace,
  loadWorkspaceState,
  openTabInWorkspace,
  pinTabInWorkspace,
  reopenClosedTabInWorkspace,
  saveWorkspaceState,
  type WorkspaceState,
} from './workspaceStore'
import { NoteSettingsContext } from './theme'
import { QuickNote } from './QuickNote'
import { hasTag, TagFilter, useTagCounts } from './tags'
import { GraphDialog } from './GraphView'
import { ImportDialog } from './ImportDialog'
import { TrashDialog } from './TrashView'
import { NoteBatchDialog } from './NoteBatchDialog'

const NotePage = lazy(() => import('./NotePage'))

function currentId(): string {
  const h = readHash()
  return h.module === 'notes' ? h.tab : ''
}

function useExpanded() {
  const [open, setOpen] = useState<Record<string, boolean>>(() => {
    try {
      return JSON.parse(localStorage.getItem('dashbord_notes_open') || '{}')
    } catch {
      return {}
    }
  })
  const toggle = useCallback((id: string, v?: boolean) => {
    setOpen((o) => {
      const next = { ...o, [id]: v ?? !o[id] }
      try {
        localStorage.setItem('dashbord_notes_open', JSON.stringify(next))
      } catch {
        // ignore
      }
      return next
    })
  }, [])
  const collapseAll = useCallback(() => {
    setOpen({})
    try {
      localStorage.setItem('dashbord_notes_open', '{}')
    } catch {
      // ignore
    }
  }, [])
  return [open, toggle, collapseAll] as const
}

function NoteIcon({ n, active = false, className = '' }: { n: Note; active?: boolean; className?: string }) {
  return n.icon ? (
    <span className={`inline-flex h-4 w-4 shrink-0 items-center justify-center text-[13.5px] leading-none ${className}`}>{n.icon}</span>
  ) : (
    <FileText
      className={`h-3.5 w-3.5 shrink-0 transition-colors duration-[var(--duration-fast)] ${active ? 'text-primary' : 'text-muted group-hover:text-body'} ${className}`}
      strokeWidth={active ? 2.1 : 1.75}
    />
  )
}

/** Max visual indent depth so deeply nested trees stay readable inside the 232px sidebar. */
const MAX_INDENT_DEPTH = 6
const treePadLeft = (depth: number) => 6 + Math.min(depth, MAX_INDENT_DEPTH) * 14

const NAV_ROW_BASE =
  'group relative flex min-h-8 items-center rounded-lg border text-[13px] transition-[color,background-color,border-color,box-shadow,transform] duration-[var(--duration-fast)] active:scale-[0.99] sm:h-[30px] sm:min-h-0'
const NAV_ROW_ACTIVE = 'border-hairline-soft bg-canvas font-medium text-ink shadow-[var(--shadow-indicator)]'
const NAV_ROW_IDLE = 'border-transparent text-body hover:bg-surface-strong/60 hover:text-ink'

function ActiveBar() {
  return <span aria-hidden className="pointer-events-none absolute left-0 top-1/2 h-3.5 w-[2.5px] -translate-y-1/2 rounded-r-full bg-primary" />
}

/** Marks every occurrence of q in text. */
function Highlight({ text, q }: { text: string; q: string }) {
  const parts: ReactNode[] = []
  const hay = text.toLowerCase()
  const needle = q.trim().toLowerCase()
  if (!needle || hay.length !== text.length) return <>{text}</>
  let at = 0
  for (let i = hay.indexOf(needle); i >= 0; i = hay.indexOf(needle, at)) {
    if (i > at) parts.push(text.slice(at, i))
    parts.push(
      <mark key={i} className="rounded-[2px] bg-primary-soft text-primary-ink">
        {text.slice(i, i + needle.length)}
      </mark>,
    )
    at = i + needle.length
  }
  parts.push(text.slice(at))
  return <>{parts}</>
}

/** Where a dragged page lands relative to the row under the pointer. */
type DropZone = 'before' | 'after' | 'inside'

interface TreeDnd {
  dragging: string
  target: { id: string; zone: DropZone } | null
  start: (e: DragEvent, n: Note) => void
  over: (e: DragEvent, n: Note) => void
  drop: (e: DragEvent, n: Note) => void
  end: () => void
}

/** A page and everything below it. */
function subtreeIds(id: string, notes: Note[]): Set<string> {
  const out = new Set([id])
  let grew = true
  while (grew) {
    grew = false
    for (const n of notes) if (!out.has(n.id) && out.has(n.parent_id)) (out.add(n.id), (grew = true))
  }
  return out
}

/** 渲染单行目录。参数包含页面、深度、子项数、展开状态和拖放回调。返回可交互元素，移动错误由父组件处理。 */
function TreeRow({
  n,
  depth,
  childCount,
  activeId,
  open,
  toggle,
  onAddChild,
  onNavigate,
  dnd,
}: {
  n: Note
  depth: number
  childCount: number
  activeId: string
  open: Record<string, boolean>
  toggle: (id: string, v?: boolean) => void
  onAddChild: (id: string) => void
  onNavigate: () => void
  dnd: TreeDnd
}) {
  const isOpen = !!open[n.id]
  const active = n.id === activeId
  const zone = dnd.target?.id === n.id ? dnd.target.zone : ''
  const dropDepth = zone === 'after' && isOpen && childCount ? depth + 1 : depth
  return (
    <div>
      <div
        draggable
        onDragStart={(e) => dnd.start(e, n)}
        onDragOver={(e) => dnd.over(e, n)}
        onDrop={(e) => dnd.drop(e, n)}
        onDragEnd={dnd.end}
        data-drop={zone || undefined}
        className={`${NAV_ROW_BASE} gap-1 py-0.5 pr-1 sm:py-0 ${active ? NAV_ROW_ACTIVE : NAV_ROW_IDLE} ${zone === 'inside' ? '!border-primary/60 !bg-primary-soft/75 !text-primary-ink ring-1 ring-inset ring-primary/40' : ''} ${dnd.dragging === n.id ? 'scale-[0.98] opacity-40' : ''}`}
        style={{ paddingLeft: treePadLeft(depth) }}
      >
        {active && <ActiveBar />}
        {(zone === 'before' || zone === 'after') && (
          <span
            aria-hidden
            className={`pointer-events-none absolute right-1 z-20 h-[2px] rounded-full bg-primary ${zone === 'before' ? '-top-[2px]' : '-bottom-[2px]'}`}
            style={{ left: 10 + Math.min(dropDepth, MAX_INDENT_DEPTH) * 14 }}
          >
            <span className="absolute -left-1 -top-[2px] h-1.5 w-1.5 rounded-full bg-primary" />
          </span>
        )}
        {childCount ? (
          <button
            type="button"
            aria-label={isOpen ? '收起' : '展开'}
            aria-expanded={isOpen}
            onClick={() => toggle(n.id)}
            className="flex h-5 w-4 shrink-0 items-center justify-center rounded text-muted-soft transition-colors hover:bg-surface-strong hover:text-ink"
          >
            <ChevronRight className={`h-3 w-3 transition-transform duration-[var(--duration-base)] ease-[var(--ease-spring-snappy)] ${isOpen ? 'rotate-90 text-muted' : ''}`} />
          </button>
        ) : (
          <span aria-hidden className="flex h-4 w-4 shrink-0 items-center justify-center">
            <span className={`h-[3px] w-[3px] rounded-full transition-colors duration-[var(--duration-fast)] ${active ? 'bg-primary/50' : 'bg-muted-soft/35 group-hover:bg-muted-soft/80'}`} />
          </span>
        )}
        <a href={`#notes/${n.id}`} draggable={false} onClick={onNavigate} className="flex min-w-0 flex-1 items-center gap-1.5 py-0.5" aria-current={active ? 'page' : undefined}>
          <NoteIcon n={n} active={active} />
          <span className="truncate leading-snug">{noteTitle(n)}</span>
          {n.locked && <Lock className="h-3 w-3 shrink-0 text-muted-soft" aria-label="已加密" />}
          {n.ai_exclude && <EyeOff className="h-3 w-3 shrink-0 text-muted-soft" aria-label="对 AI 隐藏" />}
        </a>
        {childCount > 0 && !isOpen && (
          <span
            aria-hidden
            className={`shrink-0 rounded px-1 py-px font-mono text-[10px] leading-tight tabular-nums sm:group-hover:hidden sm:group-focus-within:hidden ${active ? 'bg-surface text-muted' : 'bg-surface-sunken/90 text-muted-soft'}`}
          >
            {childCount}
          </span>
        )}
        <button
          type="button"
          aria-label="新建子页面"
          title="新建子页面"
          onClick={() => onAddChild(n.id)}
          className="flex h-5 w-5 shrink-0 items-center justify-center rounded-md text-muted transition-colors hover:bg-surface-strong hover:text-ink sm:hidden sm:group-hover:flex sm:group-focus-within:flex"
        >
          <Plus className="h-3.5 w-3.5" />
        </button>
      </div>
    </div>
  )
}

function SidebarSectionHeader({
  icon: Icon,
  label,
  count,
  open,
  onToggle,
  right,
}: {
  icon?: typeof Pin
  label: string
  count?: number
  open?: boolean
  onToggle?: () => void
  right?: ReactNode
}) {
  const title = (
    <span className="flex min-w-0 items-center gap-1.5">
      {onToggle && (
        <ChevronRight className={`h-3 w-3 shrink-0 text-muted-soft transition-transform duration-[var(--duration-base)] ease-[var(--ease-spring-snappy)] ${open ? 'rotate-90' : ''}`} />
      )}
      {Icon && <Icon className="h-3 w-3 shrink-0 text-muted-soft" strokeWidth={1.9} />}
      <span className="ui-eyebrow truncate">{label}</span>
      {count !== undefined && <span className="font-mono text-[10.5px] font-medium tabular-nums text-muted-soft/80">{count}</span>}
    </span>
  )
  return (
    <div className="mb-1 flex items-center justify-between gap-1 px-1.5">
      {onToggle ? (
        <button type="button" onClick={onToggle} aria-expanded={open} className="group flex min-w-0 flex-1 items-center rounded py-0.5 text-left transition-colors hover:text-ink">
          {title}
        </button>
      ) : (
        <div className="flex min-w-0 flex-1 items-center py-0.5">{title}</div>
      )}
      {right && <div className="flex shrink-0 items-center gap-0.5">{right}</div>}
    </div>
  )
}

/** 展示目录和快搜。参数包括分页目录 directory、当前 ID、总数 total 和创建、移动回调。返回侧栏，失败时可逐层重试。 */
function NotesPanel({ directory, total, activeId, onCreate, onMoved }: { directory: NoteDirectory; total: number; activeId: string; onCreate: (parentId?: string) => void; onMoved: () => Promise<void> }) {
  const { notify, closeSidebar } = useShell()
  const { notes, counts, pages, fetchPage, errors, offline } = directory
  const localCounts = useTagCounts(notes)
  const tagCounts = directory.facets || localCounts
  const [open, toggle, collapseAll] = useExpanded()
  const [pinnedOpen, setPinnedOpen] = useState(true)
  const [tagsOpen, setTagsOpen] = useState(true)
  const [showAllTags, setShowAllTags] = useState(false)
  const [q, setQ] = useState('')
  const [hits, setHits] = useState<(Note & { hit: NoteQueryHit })[] | null>(null)
  useEffect(() => {
    const query = q.trim()
    if (!query) {
      setHits(null)
      return
    }
    const controller = new AbortController()
    const t = setTimeout(() => {
      queryApi
        .search({ query, limit: 60 }, controller.signal)
        .then((r) => {
          if (controller.signal.aborted) return
          setHits(
            r.hits.map(
              (h) =>
                ({
                  hit: h,
                  id: h.id,
                  parent_id: h.parent_id || '',
                  title: h.title,
                  icon: h.icon || '',
                  content: '',
                  pinned: h.pinned,
                  sort_order: 0,
                  ai_exclude: false,
                  tags: h.tags || [],
                  locked: h.locked,
                  excerpt: h.snippet,
                  created_at: h.updated_at,
                  updated_at: h.updated_at,
                }),
            ),
          )
        })
        .catch(() => !controller.signal.aborted && setHits([]))
    }, 110)
    return () => {
      controller.abort()
      clearTimeout(t)
    }
  }, [q, directory.version])

  const { roots, kids, byId } = useMemo(() => {
    const kids = new Map<string, Note[]>()
    const byId = new Map((notes || []).map((n) => [n.id, n]))
    const roots: Note[] = []
    const sorted = [...(notes || [])].sort((a, b) => a.sort_order - b.sort_order || a.created_at.localeCompare(b.created_at))
    for (const n of sorted) {
      if (n.parent_id && byId.has(n.parent_id)) {
        if (!kids.has(n.parent_id)) kids.set(n.parent_id, [])
        kids.get(n.parent_id)!.push(n)
      } else roots.push(n)
    }
    // Two devices can each move a page under the other: show such a ring at the top level, where it
    // can be dragged apart, instead of losing it.
    const seen = new Set<string>()
    const walk = (n: Note) => {
      if (seen.has(n.id)) return
      seen.add(n.id)
      kids.get(n.id)?.forEach(walk)
    }
    roots.forEach(walk)
    for (const n of sorted) {
      if (seen.has(n.id)) continue
      kids.set(n.parent_id, (kids.get(n.parent_id) || []).filter((c) => c !== n))
      roots.push(n)
      walk(n)
    }
    return { roots, kids, byId }
  }, [notes])

  // Reveal the active page in the tree.
  useEffect(() => {
    let cur = byId.get(byId.get(activeId)?.parent_id || '')
    for (let i = 0; cur && i < 20; i++) {
      if (!open[cur.id]) toggle(cur.id, true)
      cur = byId.get(cur.parent_id)
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [activeId, byId])

  // 使用显式栈展开可见分支，目录深度不影响 React 组件嵌套层数。每一层自己的游标行可以继续加载。
  const [scrollTop, setScrollTop] = useState(0)
  const treeRef = useRef<HTMLDivElement>(null)
  const visible = useMemo(() => {
    type Row = { depth: number; note?: Note; parent: string }
    const rows: Row[] = []
    const stack: Row[] = []
    /** 将 parent 当前页的孩子逆序压栈。depth 表示视觉深度。无返回值，缺少子页时先保留加载行。 */
    const push = (parent: string, children: Note[], depth: number) => {
      if (!offline && (pages[parent] !== '' || errors[parent])) stack.push({ depth, parent })
      for (let i = children.length - 1; i >= 0; i--) stack.push({ note: children[i], depth, parent })
    }
    push('', roots, 0)
    while (stack.length) {
      const row = stack.pop()!
      rows.push(row)
      if (row.note && open[row.note.id] && (counts[row.note.id] || kids.has(row.note.id))) push(row.note.id, kids.get(row.note.id) || [], row.depth + 1)
    }
    return rows
  }, [roots, kids, open, counts, pages, errors, offline])
  const first = Math.max(0, Math.floor(scrollTop / 34) - 6)
  const windowRows = visible.slice(first, first + Math.ceil(window.innerHeight / 34) + 12)
  useEffect(() => {
    // 只加载进入视口的展开目录，避免恢复几百个旧展开标记时同时发起大量请求。
    for (const row of windowRows) if (!row.note && row.parent && !errors[row.parent] && pages[row.parent] === undefined) void fetchPage(row.parent)
  }, [windowRows, fetchPage, errors, pages])
  useEffect(() => {
    const tree = treeRef.current
    const i = visible.findIndex((row) => row.note?.id === activeId)
    if (tree && i >= 0 && (i * 34 < tree.scrollTop || i * 34 >= tree.scrollTop + tree.clientHeight)) tree.scrollTop = i * 34
  }, [activeId, visible.length])

  const hasExpanded = useMemo(() => [...kids.keys()].some((id) => open[id]), [kids, open])

  const [dragging, setDragging] = useState('')
  const [target, setTarget] = useState<TreeDnd['target']>(null)
  const blocked = useRef<Set<string>>(new Set())
  const zoneAt = (e: DragEvent): DropZone => {
    const r = e.currentTarget.getBoundingClientRect()
    const y = (e.clientY - r.top) / r.height
    return y < 0.28 ? 'before' : y > 0.72 ? 'after' : 'inside'
  }
  const dnd: TreeDnd = {
    dragging,
    target,
    start: (e, n) => {
      blocked.current = subtreeIds(n.id, notes || [])
      e.dataTransfer.effectAllowed = 'move'
      e.dataTransfer.setData('text/plain', noteTitle(n))
      setDragging(n.id)
    },
    over: (e, n) => {
      if (!dragging || blocked.current.has(n.id)) return setTarget(null)
      e.preventDefault()
      e.dataTransfer.dropEffect = 'move'
      const zone = zoneAt(e)
      if (target?.id !== n.id || target.zone !== zone) setTarget({ id: n.id, zone })
    },
    drop: (e, n) => {
      if (!dragging || blocked.current.has(n.id)) return
      e.preventDefault()
      const zone = zoneAt(e)
      const below = (kids.get(n.id) || []).filter((c) => c.id !== dragging)
      let parent = n.parent_id && byId.has(n.parent_id) ? n.parent_id : ''
      let before = n.id
      if (zone === 'inside') [parent, before] = [n.id, '']
      else if (zone === 'after' && open[n.id] && below.length) [parent, before] = [n.id, below[0].id]
      else if (zone === 'after') {
        const same = (parent ? kids.get(parent) || [] : roots).filter((c) => c.id !== dragging)
        before = same[same.findIndex((c) => c.id === n.id) + 1]?.id || ''
      }
      const id = dragging
      setDragging('')
      setTarget(null)
      notesApi.move(id, parent, before, [...blocked.current]).then(
        async () => {
          if (zone === 'inside') toggle(n.id, true)
          await onMoved()
        },
        (err) => {
          notify('移动失败：' + err.message, true)
          void onMoved()
        },
      )
    },
    end: () => {
      setDragging('')
      setTarget(null)
    },
  }

  const pinned = (notes || []).filter((n) => n.pinned)
  const tagTokens = q
    .trim()
    .split(/\s+/)
    .filter((w) => /^tag:./i.test(w))
    .map((w) => w.slice(4))
  const words = q
    .split(/\s+/)
    .filter((w) => !/^tag:./i.test(w))
    .join(' ')
  const shownTags = showAllTags ? tagCounts : tagCounts.slice(0, 10)

  const pinnedRow = (n: Note) => {
    const active = n.id === activeId
    return (
      <a
        key={n.id}
        href={`#notes/${n.id}`}
        onClick={closeSidebar}
        aria-current={active ? 'page' : undefined}
        className={`${NAV_ROW_BASE} gap-1.5 px-2 ${active ? NAV_ROW_ACTIVE : NAV_ROW_IDLE}`}
      >
        {active && <ActiveBar />}
        <NoteIcon n={n} active={active} />
        <span className="truncate leading-snug">{noteTitle(n)}</span>
        {n.locked && <Lock className="h-3 w-3 shrink-0 text-muted-soft" aria-label="已加密" />}
        {n.ai_exclude && <EyeOff className="h-3 w-3 shrink-0 text-muted-soft" aria-label="对 AI 隐藏" />}
      </a>
    )
  }

  return (
    <div className="space-y-3">
      {/* Search box */}
      <label className="group relative block">
        <Search className="pointer-events-none absolute left-2.5 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-muted-soft transition-colors duration-[var(--duration-fast)] group-focus-within:text-primary" />
        <input
          value={q}
          onChange={(e) => setQ(e.target.value)}
          placeholder="搜索笔记，tag:标签"
          className="h-8 w-full rounded-lg border border-hairline bg-canvas/90 pl-8 pr-7 text-[12.5px] text-ink shadow-[var(--shadow-xs)] placeholder:text-muted-soft transition-[border-color,box-shadow,background-color] duration-[var(--duration-fast)] hover:border-hairline-strong hover:bg-canvas focus:border-primary focus:bg-canvas focus:shadow-[var(--focus-ring)] focus:outline-none"
          aria-label="搜索笔记"
        />
        {q && (
          <button
            type="button"
            aria-label="清除搜索"
            onClick={() => setQ('')}
            className="absolute right-1.5 top-1/2 flex h-5 w-5 -translate-y-1/2 items-center justify-center rounded-full text-muted-soft transition-colors hover:bg-surface-strong hover:text-ink"
          >
            <X className="h-3 w-3" />
          </button>
        )}
      </label>

      {hits ? (
        <div className="space-y-2">
          <div className="flex items-center justify-between gap-2 px-1.5">
            <span className="ui-eyebrow">搜索结果</span>
            <span className="rounded-full bg-surface-sunken px-1.5 py-px font-mono text-[10.5px] tabular-nums text-muted">{hits.length}</span>
          </div>
          {tagTokens.length > 0 && (
            <div className="flex flex-wrap items-center gap-1 px-1">
              {tagTokens.map((t) => (
                <button
                  key={t}
                  type="button"
                  onClick={() => setQ((prev) => prev.replace(new RegExp(`(^|\\s)tag:${t.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')}(?=\\s|$)`, 'gi'), ' ').trim())}
                  className="inline-flex items-center gap-1 rounded-md border border-primary/30 bg-primary-soft px-1.5 py-0.5 text-[11px] font-medium text-primary-ink hover:border-primary/50"
                  title="移除标签筛选"
                >
                  <span>#{t}</span>
                  <X className="h-2.5 w-2.5" />
                </button>
              ))}
            </div>
          )}
          {hits.length === 0 ? (
            <div className="rounded-lg border border-dashed border-hairline px-3 py-5 text-center">
              <Search className="mx-auto mb-1.5 h-4 w-4 text-muted-soft" strokeWidth={1.7} />
              <div className="text-[12px] text-muted">没有匹配的笔记</div>
              <button type="button" onClick={() => setQ('')} className="mt-2 text-[11.5px] font-medium text-primary hover:underline">
                清除搜索
              </button>
            </div>
          ) : (
            <div className="space-y-1">
              {hits.map((n) => {
                const active = n.id === activeId
                const parent = n.parent_id ? byId.get(n.parent_id) : undefined
                return (
                  <a
                    key={n.id}
                    href={`#notes/${n.id}`}
                    onClick={(event) => { if (!event.metaKey && !event.ctrlKey) { event.preventDefault(); openSearchHit(n.hit) }; closeSidebar() }}
                    aria-current={active ? 'page' : undefined}
                    className={`group relative block rounded-lg border px-2.5 py-1.5 text-[13px] transition-[color,background-color,border-color,box-shadow] duration-[var(--duration-fast)] ${active ? NAV_ROW_ACTIVE : NAV_ROW_IDLE}`}
                  >
                    {active && <ActiveBar />}
                    <span className="flex items-center gap-1.5">
                      <NoteIcon n={n} active={active} />
                      <span className="min-w-0 flex-1 truncate leading-snug">
                        <Highlight text={noteTitle(n)} q={words} />
                      </span>
                      {n.locked && <Lock className="h-3 w-3 shrink-0 text-muted-soft" aria-label="已加密" />}
                    </span>
                    {!n.locked && n.excerpt && (
                      <span className="mt-0.5 line-clamp-2 block pl-[22px] text-[11.5px] leading-snug text-muted">
                        <Highlight text={n.excerpt} q={words} />
                      </span>
                    )}
                    <span className="mt-1 flex items-center gap-1.5 pl-[22px] text-[10.5px] text-muted-soft">
                      {parent && <span className="truncate">{noteTitle(parent)}</span>}
                      {parent && <span aria-hidden>·</span>}
                      <span className="shrink-0">{fmtAgo(n.updated_at)}</span>
                    </span>
                  </a>
                )
              })}
            </div>
          )}
        </div>
      ) : notes === null ? (
        <div className="space-y-2 px-1.5 pt-1">
          <div className="flex items-center gap-2">
            <div className="ui-skeleton h-4 w-4 rounded" />
            <div className="ui-skeleton h-3.5 w-2/3" />
          </div>
          <div className="flex items-center gap-2 pl-4">
            <div className="ui-skeleton h-3.5 w-3.5 rounded" />
            <div className="ui-skeleton h-3.5 w-1/2" />
          </div>
          <div className="flex items-center gap-2">
            <div className="ui-skeleton h-4 w-4 rounded" />
            <div className="ui-skeleton h-3.5 w-3/4" />
          </div>
          <div className="flex items-center gap-2">
            <div className="ui-skeleton h-4 w-4 rounded" />
            <div className="ui-skeleton h-3.5 w-1/2" />
          </div>
        </div>
      ) : (
        <>
          {/* Overview entry */}
          <a
            href="#notes/"
            onClick={closeSidebar}
            aria-current={!activeId ? 'page' : undefined}
            className={`${NAV_ROW_BASE} gap-2 px-2 ${!activeId ? NAV_ROW_ACTIVE : NAV_ROW_IDLE}`}
          >
            {!activeId && <ActiveBar />}
            <LayoutGrid className={`h-3.5 w-3.5 shrink-0 ${!activeId ? 'text-primary' : 'text-muted group-hover:text-body'}`} strokeWidth={!activeId ? 2.1 : 1.8} />
            <span className="truncate">全部笔记</span>
            <span className={`ml-auto shrink-0 font-mono text-[11px] tabular-nums ${!activeId ? 'text-muted' : 'text-muted-soft'}`}>{total || notes.length}</span>
          </a>

          {/* Pinned notes */}
          {pinned.length > 0 && (
            <section className="border-t border-hairline-soft pt-3">
              <SidebarSectionHeader icon={Pin} label="置顶" count={pinned.length} open={pinnedOpen} onToggle={() => setPinnedOpen((v) => !v)} />
              {pinnedOpen && <div className="space-y-0.5">{pinned.map(pinnedRow)}</div>}
            </section>
          )}

          {/* Page hierarchy tree */}
          <section className="border-t border-hairline-soft pt-3">
            <SidebarSectionHeader
              label="页面"
              count={roots.length > 0 ? total || notes.length : undefined}
              right={
                <>
                  {hasExpanded && (
                    <button
                      type="button"
                      aria-label="全部折叠"
                      title="全部折叠"
                      onClick={collapseAll}
                      className="flex h-5 w-5 items-center justify-center rounded-md text-muted-soft transition-colors hover:bg-surface-strong hover:text-ink"
                    >
                      <ChevronsDownUp className="h-3.5 w-3.5" />
                    </button>
                  )}
                  <button
                    type="button"
                    aria-label="新建页面"
                    title="新建页面"
                    onClick={() => onCreate()}
                    className="flex h-5 w-5 items-center justify-center rounded-md text-muted transition-colors hover:bg-surface-strong hover:text-ink"
                  >
                    <Plus className="h-3.5 w-3.5" />
                  </button>
                </>
              }
            />
            {roots.length === 0 && !errors[''] ? (
              <div className="mt-1 rounded-lg border border-dashed border-hairline px-3 py-4 text-center">
                <NotebookPen className="mx-auto mb-1.5 h-4 w-4 text-muted-soft" strokeWidth={1.7} />
                <div className="text-[12px] text-muted-soft">还没有页面</div>
                <button type="button" onClick={() => onCreate()} className="mt-1.5 text-[11.5px] font-medium text-primary hover:underline">
                  新建第一个页面
                </button>
              </div>
            ) : (
              <div ref={treeRef} className="max-h-[54dvh] overflow-y-auto" onScroll={(event) => setScrollTop(event.currentTarget.scrollTop)}>
                <div className="relative" style={{ height: visible.length * 34 }}>
                  {windowRows.map(({ note: n, parent, depth }, index) => (
                    <div key={n?.id || 'more:' + parent} className="absolute inset-x-0" style={{ top: (first + index) * 34, height: 34 }}>
                      {n ? <TreeRow n={n} depth={depth} childCount={counts[n.id] || kids.get(n.id)?.length || 0} activeId={activeId} open={open} toggle={toggle} onAddChild={onCreate} onNavigate={closeSidebar} dnd={dnd} />
                        : <button type="button" className="ui-btn ui-btn-ghost ui-btn-sm" style={{ marginLeft: treePadLeft(depth) }} onClick={() => void fetchPage(parent, pages[parent] || '0')}>
                          {errors[parent] ? '加载失败，重试' : pages[parent] ? '加载更多页面' : '加载中…'}
                        </button>}
                    </div>
                  ))}
                </div>
              </div>
            )}
          </section>

          {/* Compact sidebar tags */}
          {tagCounts.length > 0 && (
            <section className="border-t border-hairline-soft pt-3">
              <SidebarSectionHeader icon={Hash} label="标签" count={tagCounts.length} open={tagsOpen} onToggle={() => setTagsOpen((v) => !v)} />
              {tagsOpen && (
                <div className="flex flex-wrap gap-1.5 px-1 pt-0.5" role="group" aria-label="按标签筛选">
                  {shownTags.map((c) => (
                    <button
                      key={c.tag}
                      type="button"
                      onClick={() => setQ(`tag:${c.tag}`)}
                      className="inline-flex max-w-full items-center gap-1 rounded-md border border-hairline/90 bg-canvas/75 px-1.5 py-0.5 text-[11.5px] text-body shadow-[0_1px_1px_rgb(15_23_42/0.02)] transition-[color,background-color,border-color,box-shadow,transform] duration-[var(--duration-fast)] hover:border-hairline-strong hover:bg-canvas hover:text-ink hover:shadow-[var(--shadow-xs)] active:scale-[0.97]"
                    >
                      <span className="text-muted-soft">#</span>
                      <span className="max-w-[116px] truncate">{c.tag}</span>
                      <span className="font-mono text-[10px] tabular-nums text-muted-soft">{c.count}</span>
                    </button>
                  ))}
                  {tagCounts.length > 10 && (
                    <button
                      type="button"
                      onClick={() => setShowAllTags((v) => !v)}
                      className="rounded-md px-1.5 py-0.5 text-[11px] font-medium text-muted transition-colors hover:bg-surface-strong/60 hover:text-ink"
                    >
                      {showAllTags ? '收起' : `+${tagCounts.length - 10} 更多`}
                    </button>
                  )}
                </div>
              )}
            </section>
          )}
        </>
      )}
    </div>
  )
}

export function NoteCard({ n }: { n: Note }) {
  const tip = `创建于 ${formatFullDateTime(n.created_at)}\n最后编辑 ${formatFullDateTime(n.updated_at)}`
  return (
    <a href={`#notes/${n.id}`} title={tip} className="ui-card ui-card-link group flex min-h-[112px] flex-col p-4">
      <div className="flex items-center gap-2">
        <NoteIcon n={n} />
        <span className="truncate text-[14px] font-semibold text-ink group-hover:text-primary">{noteTitle(n)}</span>
        {n.locked && <Lock className="h-3.5 w-3.5 shrink-0 text-muted" aria-label="已加密" />}
        {n.ai_exclude && <EyeOff className="h-3.5 w-3.5 shrink-0 text-muted" aria-label="对 AI 隐藏" />}
        {n.pinned && <Pin className="ml-auto h-3.5 w-3.5 shrink-0 text-muted-soft" />}
      </div>
      <p className="mt-1.5 line-clamp-2 flex-1 text-[12px] leading-relaxed text-muted">{n.locked ? '🔒 已加密' : n.excerpt || '（空白页面）'}</p>
      {!!n.tags?.length && <div className="mt-1.5 truncate text-[11px] text-muted">{n.tags.map((t) => '#' + t).join(' ')}</div>}
      <div className="mt-2 text-[11px] text-muted-soft">{fmtAgo(n.updated_at)}编辑</div>
    </a>
  )
}

/** Cards shown at first, and added by each 显示更多. */
const OVERVIEW_PAGE = 30

type NoteSortKey = 'updated_desc' | 'created_desc' | 'created_asc'

function readNoteSort(): NoteSortKey {
  try {
    const v = localStorage.getItem('dashbord_notes_sort')
    if (v === 'created_desc' || v === 'created_asc' || v === 'updated_desc') return v
  } catch {
    // ignore
  }
  return 'updated_desc'
}

/**
 * 展示笔记总览和批量管理入口。参数为笔记列表（Note[] | null）与新建、刷新、导入和图谱回调（函数）。
 * 返回总览元素，列表为空时显示引导，批量请求错误在弹窗中处理。
 */
function Overview({ notes, directory, onTotal, onCreate, onCreated, onImport, onGraph }: { directory: NoteDirectory; onTotal: (total: number) => void; onImport: () => void; onGraph: () => void; notes: Note[] | null; onCreate: () => void; onCreated: () => void }) {
  const { notify } = useShell()
  const [sortBy, setSortBy] = useState<NoteSortKey>(readNoteSort)
  const [limit, setLimit] = useState(OVERVIEW_PAGE)
  const localCounts = useTagCounts(notes)
  const tagCounts = directory.facets || localCounts
  const [picked, setPicked] = useState('')
  const [managing, setManaging] = useState<Note[] | null>(null)
  const [page, setPage] = useState<NoteTreePage | null>(null)
  const [moreBusy, setMoreBusy] = useState(false)
  // 批量移除最后一个同名标签后，自动回到全部笔记，避免停留在已不存在的筛选项。
  const tag = tagCounts.some((c) => c.tag.toLowerCase() === picked.toLowerCase()) ? picked : ''
  /** 按 next（NoteSortKey，排序规则）更新总览，无返回值。本机存储不可写时仅本次生效。 */
  const changeSort = (next: NoteSortKey) => {
    setSortBy(next)
    try {
      localStorage.setItem('dashbord_notes_sort', next)
    } catch {
      // 排序仍在当前总览生效。
    }
  }
  const prevFilterRef = useRef('')
  useEffect(() => {
    // Wait for initial directory load (version > 0) so mounting Overview does not fire a duplicate
    // tree-page request that gets aborted 4 ms later when directory.refresh() bumps version 0 -> 1.
    if (directory.offline || directory.version === 0) return
    const filterKey = `${sortBy}|${tag}`
    const filterChanged = prevFilterRef.current !== '' && prevFilterRef.current !== filterKey
    prevFilterRef.current = filterKey
    const controller = new AbortController()
    if (filterChanged) setPage(null)
    setLimit(OVERVIEW_PAGE)
    queryApi.treePage({ all: '1', limit: String(OVERVIEW_PAGE), sort: sortBy, tag }, controller.signal).then((result) => {
      if (controller.signal.aborted) return
      setPage(result)
      if (!tag) onTotal(result.total)
    }, (error) => { if (!controller.signal.aborted) notify('总览加载失败：' + error.message, true) })
    return () => controller.abort()
  }, [directory.version, directory.offline, sortBy, tag, notify, onTotal])
  /** 读取当前排序下的下一页。无参数或返回数据，切换排序、标签或同步刷新后抛弃旧响应。 */
  const more = async () => {
    if (!page?.next_cursor) { setLimit((n) => n + OVERVIEW_PAGE); return }
    setMoreBusy(true)
    try {
      const next = await queryApi.treePage({ all: '1', limit: String(OVERVIEW_PAGE), offset: page.next_cursor, sort: sortBy, tag })
      setPage((old) => old === page ? { ...next, items: mergeMetadata(old.items, next.items) } : old)
      setLimit((n) => n + OVERVIEW_PAGE)
    } catch (error: any) { notify('加载失败：' + error.message, true) }
    finally { setMoreBusy(false) }
  }
  const sorted = useMemo(() => {
    if (page && !directory.offline) return page.items
    return (notes || []).filter((n) => !tag || hasTag(n, tag)).sort((a, b) => {
      const pin = Number(b.pinned) - Number(a.pinned)
      if (pin !== 0) return pin
      if (sortBy === 'created_desc') return b.created_at.localeCompare(a.created_at)
      if (sortBy === 'created_asc') return a.created_at.localeCompare(b.created_at)
      return b.updated_at.localeCompare(a.updated_at)
    })
  }, [notes, sortBy, tag, page, directory.offline])
  return (
    <div className="space-y-5 sm:space-y-6">
      {/* 按内容区宽度换行。说明不足 16rem 时让操作组另起一行，避免按钮把文字挤成窄列。 */}
      <div className="flex flex-wrap items-end gap-3 sm:gap-4">
        <div className="min-w-0 grow basis-64">
          <h1 className="text-2xl">笔记</h1>
          <p className="mt-1 text-[13px] text-muted">支持 Markdown 的块编辑器：输入 / 插入标题、待办、表格、代码块；可一键发布到远程机器。</p>
        </div>
        <div className="flex max-w-full flex-wrap gap-1.5">
          <button type="button" className="ui-btn" onClick={onImport} title="从 Markdown 文件、文件夹或 zip 导入">
            <Upload className="h-3.5 w-3.5" /> 导入
          </button>
          {!!notes?.length && (
            <button type="button" className="ui-btn" onClick={onGraph} title="查看笔记之间的链接">
              <Waypoints className="h-3.5 w-3.5" /> 图谱
            </button>
          )}
          {!!notes?.length && (
            <button type="button" className="ui-btn" onClick={() => void downloadExport().catch((e) => notify('导出失败：' + e.message, true))} title="把所有页面打包为 Markdown zip（加密笔记除外）">
              <Download className="h-3.5 w-3.5" /> 导出
            </button>
          )}
          <button type="button" className="ui-btn ui-btn-primary" onClick={onCreate}>
            <Plus className="h-3.5 w-3.5" /> 新建页面
          </button>
        </div>
      </div>
      {managing && <NoteBatchDialog notes={managing} initialTag={tag} onClose={() => setManaging(null)} onChanged={onCreated} />}
      <div className="ui-card p-3 sm:p-4">
        <QuickNote onCreated={onCreated} />
      </div>
      {notes === null ? (
        <div className="grid gap-3 sm:grid-cols-2 xl:grid-cols-3">
          {Array.from({ length: 3 }, (_, i) => (
            <div key={i} className="ui-skeleton h-[112px] rounded-lg" />
          ))}
        </div>
      ) : sorted.length === 0 ? (
        <EmptyState
          icon={NotebookPen}
          title="还没有笔记"
          description="新建一个页面，或者在上面随手记一笔。"
          action={
            <button type="button" className="ui-btn ui-btn-primary" onClick={onCreate}>
              <Plus className="h-3.5 w-3.5" /> 新建页面
            </button>
          }
        />
      ) : (
        <div className="space-y-3">
          <div className="flex flex-wrap items-center gap-2">
            <span className="mr-auto text-[13px] font-medium text-muted">{tag ? `#${tag}` : '全部笔记'} · {page?.total ?? sorted.length}</span>
            <button type="button" className="ui-btn ui-btn-sm" onClick={() => void notesApi.list().then(setManaging, (error) => notify('批量管理加载失败：' + error.message, true))}>
              <ListChecks className="h-4 w-4" /> 批量管理
            </button>
            <select
              aria-label="排序方式"
              value={sortBy}
              onChange={(e) => changeSort(e.target.value as NoteSortKey)}
              className="ui-select h-9 w-auto shrink-0 text-[13px] sm:h-8 sm:text-[12px]"
            >
              <option value="updated_desc">最近编辑</option>
              <option value="created_desc">创建时间（新→旧）</option>
              <option value="created_asc">创建时间（旧→新）</option>
            </select>
          </div>
          <TagFilter counts={tagCounts} value={tag} onChange={setPicked} />
          <div className="ui-stagger grid gap-3 sm:grid-cols-2 xl:grid-cols-3">
            {sorted.slice(0, limit).map((n, i) => (
              <div key={n.id} style={{ ['--i' as any]: Math.min(i, 8) }}>
                <NoteCard n={n} />
              </div>
            ))}
          </div>
          {(page?.has_more || sorted.length > limit) && (
            <div className="flex justify-center pt-1">
              <button type="button" className="ui-btn" disabled={moreBusy} onClick={() => void more()}>
                显示更多（还有 {(page?.total ?? sorted.length) - limit} 篇）
              </button>
            </div>
          )}
        </div>
      )}
    </div>
  )
}

function MoveDialog({ note, notes, onClose, onMoved }: { note: Note; notes: Note[]; onClose: () => void; onMoved: () => void }) {
  const { notify } = useShell()
  const [parent, setParent] = useState(note.parent_id)
  const [busy, setBusy] = useState(false)
  // A page cannot move under itself or its descendants.
  const blocked = useMemo(() => subtreeIds(note.id, notes), [note.id, notes])
  const save = async () => {
    setBusy(true)
    try {
      await notesApi.move(note.id, parent, '', [...blocked])
      notify('已移动')
      onMoved()
      onClose()
    } catch (e: any) {
      notify('移动失败：' + e.message, true)
    } finally {
      setBusy(false)
    }
  }
  return (
    <Dialog
      title={`移动「${noteTitle(note)}」`}
      onClose={onClose}
      footer={
        <>
          <button type="button" className="ui-btn" onClick={onClose}>
            取消
          </button>
          <button type="button" className="ui-btn ui-btn-primary" onClick={save} disabled={busy || parent === note.parent_id}>
            {busy && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
            移动
          </button>
        </>
      }
    >
      <Field label="移动到" hint="子页面会一起移动；移动到已加密页面下时，未加密页面会自动加密">
        <select className="ui-select" value={parent} onChange={(e) => setParent(e.target.value)}>
          <option value="">顶层（没有上级页面）</option>
          {notes
            .filter((n) => !blocked.has(n.id))
            .map((n) => (
              <option key={n.id} value={n.id}>
                {n.locked ? '🔒 ' : ''}
                {n.icon ? n.icon + ' ' : ''}
                {noteTitle(n)}
              </option>
            ))}
        </select>
      </Field>
    </Dialog>
  )
}

/** 根据 active（boolean，模块是否激活）展示笔记工作区。返回页面或空节点，加载错误由各窗格处理。 */
export function NotesModule({ active }: { active: boolean }) {
  const { notify, confirm, openPanelSettings } = useShell()
  const [total, setTotal] = useState(0)
  const [scope, setScope] = useState<SearchPanelScope>({})
  const [activeId, setActiveId] = useState(currentId)
  const [searchPanelOpen, setSearchPanelOpen] = useState(false)
  const [quickViewsOpen, setQuickViewsOpen] = useState(false)
  const [inboxOpen, setInboxOpen] = useState(false)
  const [selectedCapture, setSelectedCapture] = useState('')
  // 选区和块菜单在笔记模块内发起整理，导航只传条目标识，不传播正文或受保护内容。
  useEffect(() => {
    const show = (event: Event) => {
      setSelectedCapture((event as CustomEvent<string>).detail)
      setInboxOpen(true)
    }
    window.addEventListener('notes:organize-selection', show)
    return () => window.removeEventListener('notes:organize-selection', show)
  }, [])
  const [attManagerOpen, setAttManagerOpen] = useState(false)
  const [shortcutsOpen, setShortcutsOpen] = useState(false)
  const [offlinePkgOpen, setOfflinePkgOpen] = useState(false)
  // 问答仅留在本机内存，不写浏览器存储、离线草稿或同步包。仅显式保存的回答进入普通笔记。
  const [aiEntry, setAIEntry] = useState<AIEntry | null>(null)
  const aiHistory = useRef<AIHistoryItem[]>([])
  useEffect(() => {
    if (!active) {
      setAIEntry(null)
      aiHistory.current = []
      return
    }
    /** e 为选区、检索面板或宿主副驾驶事件，只预填范围与问题，无返回值，不触发模型或发送。 */
    function openAI(e: Event) {
      const detail = (e as CustomEvent<AIEntry>).detail || {}
      setAIEntry(detail)
      if (e.type === 'notes:ask-search') setSearchPanelOpen(false)
    }
    const events = ['notes:ask-selection', 'notes:ask-search', 'notes:ask.v1']
    events.forEach(name => window.addEventListener(name, openAI))
    return () => events.forEach(name => window.removeEventListener(name, openAI))
  }, [active])
  /** 检查任一纸面是否仅有未落盘的输入，无参数，返回 boolean。站点存储失效时阻止工作区主动卸载编辑器。 */
  const canRelease = useCallback(() => {
    if (!document.querySelector('[data-note-pane][data-memory-only]')) return true
    notify('有修改仅保存在内存，请先重试保存再切换页面',true)
    return false
  },[notify])
  const [ws, setWsState] = useState<WorkspaceState>(() => loadWorkspaceState())
  const directory = useNoteDirectory(active, [...new Set([activeId, ws.secondaryId, ...ws.tabs.map((tab) => tab.noteId)].filter(Boolean))].join(','))
  const { notes, setNotes, refresh } = directory
  const updateWs = useCallback((updater: (prev: WorkspaceState) => WorkspaceState) => {
    setWsState((prev) => {
      const next = updater(prev)
      saveWorkspaceState(next)
      return next
    })
  }, [])
  const [, setNavTick] = useState(0)
  const activePane = useRef<'primary'|'secondary'>(ws.mobilePane)
  // 只有首次从布局挂载的对照栏需要等待实际操作再计访问，用户主动切换的页面照常计入。
  const restoredCompare = useRef(ws.splitOpen ? ws.secondaryId : '')
  useEffect(() => {
    if (!ws.splitOpen) {
      activePane.current = 'primary'
      restoredCompare.current = ''
      return
    }
    compareNavStack.push(ws.secondaryId || activeId)
    if (restoredCompare.current !== ws.secondaryId) restoredCompare.current = ''
    setNavTick(t=>t+1)
  }, [activeId, ws.splitOpen, ws.secondaryId])

  /** 按 forward（boolean，前进或后退）切换对照栏，保持主栏与标签不变。无返回值，无目标或无法释放时忽略。 */
  function navigateCompare(forward:boolean) {
    if (!canRelease()) return
    const next = forward ? compareNavStack.forward() : compareNavStack.back()
    if (next) updateWs(prev => ({...prev,secondaryId:next}))
  }

  useEffect(() => {
    if (activeId) {
      noteNavStack.push(activeId)
      updateWs((prev) => openTabInWorkspace(prev, activeId))
      setNavTick((t) => t + 1)
    }
  }, [activeId, updateWs])
  const [moving, setMoving] = useState<Note | null>(null)
  const [settings, setSettings] = useState<NotesSettings>(DEFAULT_SETTINGS)
  const [trashOpen, setTrashOpen] = useState(false)
  const [importing, setImporting] = useState(false)
  const [graphOpen, setGraphOpen] = useState(false)
  const [trashCount, setTrashCount] = useState(0)
  const loadSettings = useCallback(() => {
    settingsApi.get().then(setSettings, () => {})
  }, [])
  // Notes settings live in the settings center (设置 › 笔记).
  const openSettings = useCallback(() => openPanelSettings(moduleSettingsTab('notes')), [openPanelSettings])
  useSettingsChanged(moduleSettingsTab('notes'), loadSettings)
  const settingsCtx = useMemo(
    () => ({
      settings,
      reload: loadSettings,
      open: openSettings,
    }),
    [settings, loadSettings, openSettings],
  )

  const activeIdRef = useRef(activeId)
  activeIdRef.current = activeId
  /** 重新加载首层并使子页游标失效。无参数，返回首屏完成的 Promise，回收站加载失败时保留原计数。 */
  const load = useCallback(async () => {
    await refresh()
    trashApi.list().then((r) => setTrashCount(r.count || 0), () => {})
    // Overview already updates total via its limit=30 tree-page call when no note is open.
    if (activeIdRef.current) {
      queryApi.treePage({ all: '1', limit: '1', sort: 'updated_desc' }).then((r) => setTotal(r.total), () => {})
    }
  }, [refresh])
  useEffect(() => {
    if (!active) return
    /** 响应活动窗格的快捷键。输入为带作用域的事件，无返回值。只读范围只允许查找。 */
    const showSearch = (event: Event) => {
      setScope((event as CustomEvent<SearchPanelScope>).detail || {})
      setSearchPanelOpen(true)
    }
    /** 将字符串页面 ID 派发至对照栏，不覆盖主栏草稿，无返回值。 */
    const secondary = (event: Event) => canRelease() && updateWs((prev) => ({ ...prev, splitOpen: true, mobilePane: 'secondary', secondaryId: (event as CustomEvent<string>).detail }))
    window.addEventListener('notes:search-panel', showSearch)
    window.addEventListener('notes:open-secondary', secondary)
    return () => {
      window.removeEventListener('notes:search-panel', showSearch)
      window.removeEventListener('notes:open-secondary', secondary)
    }
  }, [active, updateWs, canRelease])
  useEffect(() => {
    // 只有明确打开需要完整目录的工具时才加载所有可选项，避免普通只读打开触发全库列表。
    if (!active || !(moving || importing || graphOpen || quickViewsOpen || ws.splitOpen)) return
    let stale = false
    notesApi.list().then((all) => { if (!stale) setNotes(all) }, (error) => { if (!stale) notify('完整目录加载失败：' + error.message, true) })
    return () => { stale = true }
  }, [active, moving, importing, graphOpen, quickViewsOpen, ws.splitOpen, directory.version, setNotes, notify])
  const notesLoadedRef = useRef(false)
  const notesDirtyRef = useRef(false)
  useEffect(() => {
    if (!active) return
    if (notesLoadedRef.current && !notesDirtyRef.current) return
    notesLoadedRef.current = true
    notesDirtyRef.current = false
    load()
    loadSettings()
  }, [active, load, loadSettings])
  useLiveEvent((m) => {
    if (m.type !== 'notes.changed' && m.type !== 'reset') return
    scheduleOfflineValidation()
    if (!active) {
      notesDirtyRef.current = true
      return
    }
    load()
    loadSettings()
  })

  useEffect(() => {
    const onHash = () => {
      const h = readHash()
      if (h.module === 'notes' && h.tab !== activeId) {
        if (!canRelease()) writeHash('notes',activeId)
        else if (h.tab && ws.splitOpen && activePane.current === 'secondary') {
          // 链接进入最后一次操作的窗格。主栏地址仍作为布局入口，避免重载时把主栏替换成镜像。
          const target = h.tab
          updateWs(prev => ({...prev,secondaryId:target,mobilePane:'secondary'}))
          writeHash('notes',activeId)
        } else setActiveId(h.tab)
      }
    }
    window.addEventListener('hashchange', onHash)
    return () => window.removeEventListener('hashchange', onHash)
  }, [activeId,canRelease,updateWs,ws.splitOpen])
  useEffect(() => {
    if (!active) return
    // Becoming active through a link: follow the page it names instead of overwriting it.
    const h = readHash()
    if (h.module === 'notes' && h.tab !== activeId) {
      setActiveId(h.tab)
      return
    }
    writeHash('notes', activeId)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [active])
  useEffect(() => {
    if (active) writeHash('notes', activeId)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [activeId])
  // 分页列表中缺少目标并不代表已删除。详情页单独处理 404，保留已关闭或不可访问标签的占位。

  const create = useCallback(
    async (parentId?: string): Promise<Note | null> => {
      try {
        const n = await notesApi.create({
          parent_id: parentId || '',
          title: '',
        })
        setNotes((list) => [n.hide_metadata ? { ...n, title: '已加密笔记', icon: '', content: '', unlocked: false } : n, ...(list || [])])
        openNote(n.id)
        return n
      } catch (e: any) {
        notify('新建失败：' + e.message, true)
        if (isLockedError(e) && parentId) openNote(parentId)
        return null
      }
    },
    [notify],
  )

  const openToday = useCallback(async () => {
    const d = new Date()
    const date = `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, '0')}-${String(d.getDate()).padStart(2, '0')}`
    try {
      const r = await notesApi.openDaily(date)
      await load()
      openNote(r.note_id)
    } catch (e: any) {
      notify('打开今日笔记失败：' + e.message, true)
    }
  }, [load, notify])

  const remove = useCallback(
    async (n: Note) => {
      // 删除前需要完整影响范围，不能使用仅加载了部分子页的侧栏数据。
      let all: Note[]
      try { all = await notesApi.list() } catch (error: any) { notify('无法核对删除范围：' + error.message, true); return }
      const descendants: string[] = []
      const seen = new Set([n.id])
      const walk = (id: string) => {
        for (const c of all) if (c.parent_id === id && !seen.has(c.id)) (seen.add(c.id), descendants.push(noteTitle(c)), walk(c.id))
      }
      walk(n.id)
      confirm({
        title: `移入回收站：「${noteTitle(n)}」？`,
        description: descendants.length
          ? `它的 ${descendants.length} 个子页面也会一起移入回收站，30 天内可随时恢复。已发布到远程机器的文件不会被自动撤下。`
          : '笔记将移入回收站，30 天内可随时恢复。已发布到远程机器的文件不会被自动撤下。',
        impactItems: descendants.slice(0, 8),
        impactTitle: '一起移入回收站的子页面',
        confirmLabel: '移入回收站',
        danger: true,
        onConfirm: async () => {
          try {
            const res = await notesApi.remove(n.id)
            const pubWarn = res.published_targets ? `（已发布到 ${res.published_targets} 个远端目标，未自动撤下）` : ''
            notify(`已移入回收站${pubWarn}`, {
              actionLabel: '撤销',
              onClick: async () => {
                if (!res.batch_id) return
                try {
                  await trashApi.restore(res.batch_id)
                  notify('已撤销删除')
                  load()
                  openNote(n.id)
                } catch (e: any) {
                  notify('撤销失败：' + e.message, true)
                }
              },
            })
            if (n.parent_id) openNote(n.parent_id)
            else window.location.hash = '#notes/'
            setActiveId(n.parent_id || '')
            load()
          } catch (e: any) {
            notify('删除失败：' + e.message, true)
          }
        },
      })
    },
    [confirm, notify, load],
  )

  const onSaved = useCallback((n: Note) => {
    setNotes((list) =>
      list
        ? list.map((x) =>
            x.id === n.id
              ? {
                  ...x,
                  // 解锁明文仅属于编辑窗格，不能流入目录、标签页或最近打开列表。
                  title: n.hide_metadata ? '已加密笔记' : n.title,
                  icon: n.hide_metadata ? '' : n.icon,
                  pinned: n.pinned,
                  tags: n.tags,
                  locked: n.locked,
                  parent_id: n.parent_id,
                  updated_at: n.updated_at,
                }
              : x,
          )
        : list,
    )
  }, [])

  const commands = useMemo<CommandItem[]>(
    () => [
      {
        id: 'notes.new',
        category: '笔记',
        title: '新建笔记',
        icon: FilePlus2,
        module: 'notes',
        run: () => void create(),
      },
      {
        id: 'notes.today',
        category: '笔记',
        title: '今日笔记',
        icon: CalendarDays,
        module: 'notes',
        run: () => void openToday(),
      },
      {
        id: 'notes.search_panel',
        category: '笔记',
        title: '全库检索与批量替换',
        icon: Search,
        module: 'notes',
        run: () => setSearchPanelOpen(true),
      },
      {
        id: 'notes.quick_views',
        category: '笔记',
        title: '快捷访问与智能视图',
        icon: Clock,
        module: 'notes',
        run: () => setQuickViewsOpen(true),
      },
      {
        id: 'notes.inbox',
        category: '笔记',
        title: '收件箱与闪记整理',
        icon: Inbox,
        module: 'notes',
        run: () => setInboxOpen(true),
      },
      {
        id: 'notes.attachments',
        category: '笔记',
        title: '附件管理与保护检查',
        icon: Paperclip,
        module: 'notes',
        run: () => setAttManagerOpen(true),
      },
      {
        id: 'notes.shortcuts',
        category: '笔记',
        title: '笔记快捷键速查',
        icon: Keyboard,
        module: 'notes',
        run: () => setShortcutsOpen(true),
      },
      {
        id: 'notes.offline_package',
        category: '笔记',
        title: '离线缓存与知识库迁移包',
        icon: Download,
        module: 'notes',
        run: () => setOfflinePkgOpen(true),
      },
      {
        id: 'notes.ai_kb',
        category: '笔记',
        title: '知识库 AI 问答（受控证据）',
        icon: Sparkles,
        module: 'notes',
        run: () => setAIEntry({}),
      },
      {
        id: 'notes.settings',
        category: '笔记',
        title: '笔记主题与图床设置',
        icon: Palette,
        module: 'notes',
        run: openSettings,
      },
    ],
    [create, openSettings, openToday],
  )
  useRegisterCommands('notes', commands)
  useRegisterSearch('notes', async (query, signal) => {
    const r = await queryApi.search({ query, limit: 8 }, signal)
    return r.hits.map((h) => ({
      id: 'note.' + h.id,
      category: '笔记',
      title: h.title || '无标题',
      sub: h.locked ? '🔒 已加密' : h.snippet,
      icon: FileText,
      module: 'notes',
      run: () => openSearchHit(h),
    }))
  })

  const shortcuts = useNoteShortcuts()
  useEffect(() => {
    if (!active) return
    /** 处理 e（KeyboardEvent，笔记工作区按键）。无返回值。输入法、弹窗和固定编辑命令按原有通道处理。 */
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.defaultPrevented || e.repeat || document.querySelector('[role="dialog"], [aria-modal="true"]')) return
      const chord = chordOf(e)
      const action = actions.find(name => shortcuts.keys[name] === chord)
      if (!action) return
      const page = (e.target as HTMLElement)?.closest?.<HTMLElement>('[data-note-pane]') ??
        document.querySelector<HTMLElement>('[data-note-pane].note-writing') ??
        Array.from(document.querySelectorAll<HTMLElement>('[data-note-pane]')).find(el => el.getClientRects().length > 0)
      if (['find','replace','save'].includes(action) && !page) return
      e.preventDefault()
      e.stopPropagation()
      if (action === 'save') page?.dispatchEvent(new Event('notes:save'))
      else if (action === 'find' || action === 'replace') {
        const readOnly = page?.dataset.readOnly === 'true'
        window.dispatchEvent(new CustomEvent('notes:search-panel', {detail:{
          tab: action === 'replace' && !readOnly ? 'replace' : 'search', noteId: page?.dataset.notePane, readOnly,
        }}))
      } else if (action === 'search') setSearchPanelOpen(true)
      else if (action === 'create') void create()
      else if (action === 'today') void openToday()
      else setShortcutsOpen(true)
    }
    window.addEventListener('keydown', onKeyDown, true)
    return () => window.removeEventListener('keydown', onKeyDown, true)
  }, [active, create, openToday, shortcuts.keys])

  if (!active) return null
  return (
    <NoteSettingsContext.Provider value={settingsCtx}>
      <ShellLayout
        actions={
          <div className="flex flex-col gap-2">
            <div className="flex items-center gap-1.5">
              <button
                type="button"
                onClick={() => void create()}
                className="ui-btn ui-btn-primary h-8 min-w-0 flex-1 gap-1.5 px-3 text-[13px] font-medium"
              >
                <Plus className="h-3.5 w-3.5 shrink-0" strokeWidth={2.2} />
                <span className="truncate">新建页面</span>
              </button>
              <button
                type="button"
                onClick={() => void openToday()}
                className="ui-btn h-8 shrink-0 gap-1.5 px-2.5 text-[13px]"
                title="打开今天的每日笔记（浏览器扩展的闪记也追加到这里）"
              >
                <CalendarDays className="h-3.5 w-3.5 shrink-0 text-muted" />
                <span>今日</span>
              </button>
            </div>
            <div className="grid grid-cols-2 gap-1.5">
              <button
                type="button"
                onClick={() => setQuickViewsOpen(true)}
                className="inline-flex h-7 min-w-0 items-center justify-center gap-1.5 rounded-md border border-hairline-soft bg-canvas/75 px-2 text-[12px] font-medium text-body transition-colors hover:border-hairline hover:bg-canvas hover:text-ink"
              >
                <Clock className="h-3.5 w-3.5 shrink-0 text-muted" />
                <span className="truncate">视图</span>
              </button>
              <button
                type="button"
                onClick={() => setInboxOpen(true)}
                className="inline-flex h-7 min-w-0 items-center justify-center gap-1.5 rounded-md border border-hairline-soft bg-canvas/75 px-2 text-[12px] font-medium text-body transition-colors hover:border-hairline hover:bg-canvas hover:text-ink"
              >
                <Inbox className="h-3.5 w-3.5 shrink-0 text-muted" />
                <span className="truncate">收件箱</span>
              </button>
            </div>
            <div className="flex items-center justify-between gap-1">
              <div className="inline-flex items-center gap-0.5">
                <button
                  type="button"
                  disabled={!noteNavStack.canBack()}
                  onClick={() => {
                    activePane.current='primary'
                    const prev = noteNavStack.back()
                    if (prev) openNote(prev)
                    setNavTick((t) => t + 1)
                  }}
                  className="ui-btn ui-btn-ghost ui-btn-sm h-7 w-7 px-0 text-muted hover:text-ink"
                  title="后退"
                  aria-label="后退"
                >
                  <ChevronLeft className="h-3.5 w-3.5" />
                </button>
                <button
                  type="button"
                  disabled={!noteNavStack.canForward()}
                  onClick={() => {
                    activePane.current='primary'
                    const next = noteNavStack.forward()
                    if (next) openNote(next)
                    setNavTick((t) => t + 1)
                  }}
                  className="ui-btn ui-btn-ghost ui-btn-sm h-7 w-7 px-0 text-muted hover:text-ink"
                  title="前进"
                  aria-label="前进"
                >
                  <ChevronRight className="h-3.5 w-3.5" />
                </button>
              </div>
              <div className="flex items-center gap-1">
                <button
                  type="button"
                  onClick={() => setAIEntry({})}
                  className="ui-btn ui-btn-ghost ui-btn-sm h-7 gap-1 px-2 text-[12px] text-body hover:text-ink"
                  title="知识库 AI 问答"
                  aria-label="知识库 AI 问答"
                >
                  <Sparkles className="h-3.5 w-3.5 shrink-0 text-primary" />
                  <span>AI</span>
                </button>
                <button
                  type="button"
                  onClick={() => setSearchPanelOpen(true)}
                  className="ui-btn ui-btn-ghost ui-btn-sm h-7 gap-1 px-2 text-[12px] text-muted hover:text-ink"
                  title={'全库检索与批量替换 (' + formatChord(shortcuts.keys.search) + ')'}
                  aria-label="全库检索与批量替换"
                >
                  <Search className="h-3.5 w-3.5 shrink-0" />
                  <span>检索</span>
                </button>
              </div>
            </div>
          </div>
        }
        nav={<NotesPanel directory={directory} total={total} activeId={activeId} onCreate={(p) => void create(p)} onMoved={load} />}
        footer={
          <div className="-mx-2 flex flex-col gap-1.5">
            <div className={`grid gap-1 ${notes?.length ? 'grid-cols-3' : 'grid-cols-2'}`}>
              {/* 附件管理也应能直接触达，触摸设备无需依赖键盘命令面板。 */}
              <button
                type="button"
                title="附件管理与保护检查"
                aria-label="附件管理"
                onClick={() => setAttManagerOpen(true)}
                className="inline-flex h-7 min-w-0 items-center justify-center gap-1 whitespace-nowrap rounded-md px-1.5 text-[11.5px] text-muted transition-colors hover:bg-surface-strong/80 hover:text-ink"
              >
                <Paperclip className="h-3.5 w-3.5 shrink-0" />
                <span>附件</span>
              </button>
              {!!notes?.length && (
                <button
                  type="button"
                  onClick={() => setGraphOpen(true)}
                  aria-label="关系图谱"
                  title="查看笔记之间的链接关系图谱"
                  className="inline-flex h-7 min-w-0 items-center justify-center gap-1 whitespace-nowrap rounded-md px-1.5 text-[11.5px] text-muted transition-colors hover:bg-surface-strong/80 hover:text-ink"
                >
                  <Waypoints className="h-3.5 w-3.5 shrink-0" />
                  <span>图谱</span>
                </button>
              )}
              <button
                type="button"
                title="离线缓存与知识库迁移"
                onClick={() => setOfflinePkgOpen(true)}
                className="inline-flex h-7 min-w-0 items-center justify-center gap-1 whitespace-nowrap rounded-md px-1.5 text-[11.5px] text-muted transition-colors hover:bg-surface-strong/80 hover:text-ink"
              >
                <HardDrive className="h-3.5 w-3.5 shrink-0" />
                <span>离线</span>
              </button>
            </div>
            <div className="flex items-center justify-between gap-2 border-t border-hairline-soft/80 pt-1.5">
              <button
                type="button"
                onClick={() => setTrashOpen(true)}
                className="inline-flex h-7 min-w-0 items-center gap-1.5 whitespace-nowrap rounded-md px-2 text-[12px] text-muted transition-colors hover:bg-surface-strong/80 hover:text-ink"
                title="笔记回收站（保留 30 天）"
              >
                <Trash2 className="h-3.5 w-3.5 shrink-0" />
                <span>回收站</span>
                {trashCount > 0 && (
                  <span className="rounded-full bg-surface-strong px-1.5 py-px font-mono text-[10.5px] leading-tight tabular-nums text-body">{trashCount}</span>
                )}
              </button>
              <div className="flex shrink-0 items-center gap-1">
                <button
                  type="button"
                  title="笔记快捷键"
                  aria-label="笔记快捷键"
                  onClick={() => setShortcutsOpen(true)}
                  className="inline-flex h-7 w-7 items-center justify-center rounded-md text-muted transition-colors hover:bg-surface-strong/80 hover:text-ink"
                >
                  <Keyboard className="h-3.5 w-3.5" />
                </button>
                <button
                  type="button"
                  onClick={openSettings}
                  className="inline-flex h-7 items-center gap-1 whitespace-nowrap rounded-md px-2 text-[12px] text-muted transition-colors hover:bg-surface-strong/80 hover:text-ink"
                  title="主题与图床设置"
                >
                  <Palette className="h-3.5 w-3.5 shrink-0" />
                  <span>设置</span>
                </button>
              </div>
            </div>
          </div>
        }
      >
        {activeId ? (
          <div className="flex min-h-0 flex-col">
            {/* 标签页栏 + 双栏对照工具条（仅留本机工作区状态） */}
            {ws.tabs.length > 0 && (
              <div onClickCapture={()=>{activePane.current='primary'}} className="mb-2 flex items-center gap-1 overflow-x-auto border-b border-hairline-soft pb-1.5 text-[12px]">
                {ws.tabs.map((tab) => {
                  const meta = (notes || []).find((n) => n.id === tab.noteId)
                  const isActive = tab.noteId === activeId
                  return (
                    <div
                      key={tab.noteId}
                      draggable
                      onDragStart={event => event.dataTransfer.setData('application/x-notes-tab', tab.noteId)}
                      onDragOver={event => { if (event.dataTransfer.types.includes('application/x-notes-tab')) event.preventDefault() }}
                      onDrop={event => {
                        const from = event.dataTransfer.getData('application/x-notes-tab')
                        if (from) updateWs(prev => reorderWorkspace(prev, from, tab.noteId))
                      }}
                      onDoubleClick={() => updateWs((prev) => openTabInWorkspace(prev, tab.noteId, { permanent: true }))}
                      className={`group flex shrink-0 items-center gap-1 rounded-md border px-2 py-1 ${
                        isActive ? 'border-primary/40 bg-primary-soft/50 text-ink' : 'border-transparent bg-surface/50 text-muted hover:bg-surface-strong hover:text-ink'
                      }`}
                    >
                      <button
                        type="button"
                        onClick={() => openNote(tab.noteId)}
                        className={`max-w-[140px] truncate text-left ${tab.preview ? 'italic' : 'font-medium'}`}
                        title={meta ? noteTitle(meta) : '已删除或不可访问'}
                      >
                        {tab.pinned && <Pin className="mr-1 inline h-3 w-3 text-primary" />}
                        {meta ? noteTitle(meta) : '占位页面'}
                      </button>
                      <button
                        type="button"
                        aria-label="固定标签"
                        onClick={() => updateWs((prev) => pinTabInWorkspace(prev, tab.noteId))}
                        className="opacity-0 transition-opacity hover:text-primary group-hover:opacity-100"
                        title={tab.pinned ? '取消固定' : '固定标签'}
                      >
                        <Pin className="h-3 w-3" />
                      </button>
                      <button
                        type="button"
                        aria-label="关闭标签"
                        onClick={() => {
                          if (isActive && !canRelease()) return
                          const { next, fallbackId } = closeTabInWorkspace(ws, tab.noteId)
                          setWsState(next)
                          saveWorkspaceState(next)
                          if (isActive) openNote(fallbackId)
                        }}
                        className="opacity-60 hover:text-tone-error hover:opacity-100"
                      >
                        <X className="h-3 w-3" />
                      </button>
                    </div>
                  )
                })}
                <div className="ml-auto flex shrink-0 items-center gap-1 pl-2">
                  <RowMenu label="标签页操作" items={[
                    { label:'关闭其他标签', onClick:()=>updateWs(prev=>closeAdjacentTabs(prev,activeId,false)) },
                    { label:'关闭右侧标签', onClick:()=>updateWs(prev=>closeAdjacentTabs(prev,activeId,true)) },
                    { label:'在对照栏打开', onClick:()=>{ if(canRelease()) updateWs(prev=>({...prev,secondaryId:activeId,splitOpen:true,mobilePane:'secondary'})) } },
                  ]} />
                  {ws.closedTabs.length > 0 && (
                    <button
                      type="button"
                      onClick={() => {
                        const { next, noteId } = reopenClosedTabInWorkspace(ws)
                        setWsState(next)
                        saveWorkspaceState(next)
                        if (noteId) openNote(noteId)
                      }}
                      className="ui-btn ui-btn-ghost ui-btn-sm px-1.5"
                      title="重开最近关闭的标签页"
                    >
                      <RotateCcw className="h-3.5 w-3.5" />
                    </button>
                  )}
                  <button
                    type="button"
                    onClick={() =>
                      (!ws.splitOpen || canRelease()) && updateWs((prev) => ({
                        ...prev,
                        mobilePane:'primary',
                        splitOpen: !prev.splitOpen,
                        secondaryId: prev.secondaryId || activeId,
                      }))
                    }
                    className={`ui-btn ui-btn-sm px-2 ${ws.splitOpen ? 'ui-btn-primary' : 'ui-btn-ghost'}`}
                    title={ws.splitOpen ? '关闭双栏对照' : '开启双栏对照'}
                  >
                    <Columns2 className="h-3.5 w-3.5" />
                    <span className="hidden sm:inline">双栏</span>
                  </button>
                  {ws.splitOpen && (
                    <button
                      type="button"
                      onClick={() => {
                        if (!canRelease()) return
                        const oldPrimary = activeId
                        const oldSecondary = ws.secondaryId || activeId
                        updateWs((prev) => ({ ...prev, secondaryId: oldPrimary }))
                        if (oldSecondary && oldSecondary !== oldPrimary) openNote(oldSecondary)
                      }}
                      className="ui-btn ui-btn-ghost ui-btn-sm px-1.5"
                      title="交换左右两栏"
                    >
                      <ArrowLeftRight className="h-3.5 w-3.5" />
                    </button>
                  )}
                </div>
              </div>
            )}

            {/* 窄屏双栏快速切换条 */}
            {ws.splitOpen && (
              <div className="mb-2 flex items-center gap-1.5 lg:hidden">
                <button
                  type="button"
                  onClick={() => {activePane.current='primary';updateWs(prev=>({...prev,mobilePane:'primary'}))}}
                  className={`ui-btn ui-btn-sm flex-1 ${ws.mobilePane === 'primary' ? 'ui-btn-primary' : ''}`}
                >
                  主栏：{noteTitle((notes || []).find((n) => n.id === activeId) || ({ title: '主笔记' } as Note))}
                </button>
                <button
                  type="button"
                  onClick={() => {activePane.current='secondary';updateWs(prev=>({...prev,mobilePane:'secondary'}))}}
                  className={`ui-btn ui-btn-sm flex-1 ${ws.mobilePane === 'secondary' ? 'ui-btn-primary' : ''}`}
                >
                  对照栏：{noteTitle((notes || []).find((n) => n.id === (ws.secondaryId || activeId)) || ({ title: '对照笔记' } as Note))}
                </button>
              </div>
            )}

            <div className={ws.splitOpen ? 'notes-split' : ''} style={{'--primary-width':ws.splitPercent+'%'} as React.CSSProperties}>
              <div onFocusCapture={()=>{activePane.current='primary'}} onPointerDownCapture={()=>{activePane.current='primary'}} data-split={ws.splitOpen ? '' : undefined} className={`notes-pane min-w-0 ${ws.splitOpen && ws.mobilePane === 'secondary' ? 'hidden lg:block' : ''}`}>
                <Suspense fallback={<div className="ui-skeleton mx-auto mt-6 h-9 max-w-[820px]" />}>
                  <NotePage
                    key={activeId}
                    id={activeId}
                    all={notes || []}
                    onSaved={onSaved}
                    onCreateChild={create}
                    onDelete={remove}
                    onMove={setMoving}
                    onDirtyEdit={() => updateWs((prev) => openTabInWorkspace(prev, activeId, { permanent: true }))}
                  />
                </Suspense>
              </div>
              {ws.splitOpen && (
                <div role="separator" aria-label="调整双栏宽度" aria-orientation="vertical" tabIndex={0} aria-valuenow={ws.splitPercent} aria-valuemin={28} aria-valuemax={72}
                  className="hidden cursor-col-resize touch-none border-r border-hairline-soft hover:border-primary lg:block"
                  onPointerDown={e=>e.currentTarget.setPointerCapture(e.pointerId)}
                  onPointerMove={e=>{
                    if(!e.currentTarget.hasPointerCapture(e.pointerId))return
                    const bounds=e.currentTarget.parentElement!.getBoundingClientRect()
                    const next=Math.max(28,Math.min(72,Math.round((e.clientX-bounds.left)/bounds.width*100)))
                    updateWs(prev=>({...prev,splitPercent:next}))
                  }}
                  onKeyDown={e=>{
                    if(e.key!=='ArrowLeft'&&e.key!=='ArrowRight')return
                    e.preventDefault()
                    updateWs(prev=>({...prev,splitPercent:Math.min(72,Math.max(28,prev.splitPercent+(e.key==='ArrowLeft'?-2:2)))}))
                  }}/>
              )}
              {ws.splitOpen && (
                <div onFocusCapture={()=>{activePane.current='secondary'}} onPointerDownCapture={()=>{activePane.current='secondary'}} data-split="" onDragOver={event=>{if(event.dataTransfer.types.includes('application/x-notes-tab'))event.preventDefault()}}
                  onDrop={event=>{
                    const target=event.dataTransfer.getData('application/x-notes-tab')
                    if(target && canRelease() && ws.tabs.some(tab=>tab.noteId===target))updateWs(prev=>({...prev,secondaryId:target}))
                  }}
                  className={`notes-pane min-w-0 border-hairline-soft lg:pl-3 ${ws.mobilePane === 'primary' ? 'hidden lg:block' : ''}`}>
                  <div className="mb-2 flex items-center justify-between gap-2 text-[12px]">
                    <button type="button" className="ui-icon-btn" aria-label="对照栏后退" disabled={!compareNavStack.canBack()} onClick={()=>navigateCompare(false)}><ChevronLeft className="h-4 w-4" /></button>
                    <button type="button" className="ui-icon-btn" aria-label="对照栏前进" disabled={!compareNavStack.canForward()} onClick={()=>navigateCompare(true)}><ChevronRight className="h-4 w-4" /></button>
                    <select
                      aria-label="选择对照栏笔记"
                      value={ws.secondaryId || activeId}
                      onChange={(e) => { const target=e.target.value; if (canRelease()) updateWs(prev=>({...prev,secondaryId:target})) }}
                      className="ui-input h-7 min-w-0 flex-1 max-w-[260px] py-0 text-[12px]"
                    >
                      {(notes || []).map((n) => (
                        <option key={n.id} value={n.id}>
                          {noteTitle(n)}
                        </option>
                      ))}
                    </select>
                    <button
                      type="button"
                      onClick={() => {if(canRelease())updateWs(prev=>({...prev,splitOpen:false}))}}
                      className="ui-btn ui-btn-ghost ui-btn-sm"
                    >
                      关闭右栏
                    </button>
                  </div>
                  <Suspense fallback={<div className="ui-skeleton mx-auto mt-6 h-9 max-w-[820px]" />}>
                    <NotePage
                      key={`secondary-${ws.secondaryId || activeId}-${(ws.secondaryId || activeId) === activeId ? 'ro' : 'rw'}`}
                      id={ws.secondaryId || activeId}
                      all={notes || []}
                      onSaved={onSaved}
                      onCreateChild={create}
                      onDelete={remove}
                      onMove={setMoving}
                      deferVisit={!!restoredCompare.current && restoredCompare.current===ws.secondaryId}
                      forceReadOnly={(ws.secondaryId || activeId) === activeId}
                    />
                  </Suspense>
                </div>
              )}
            </div>
          </div>
        ) : (
          <Overview notes={notes} directory={directory} onTotal={setTotal} onCreate={() => void create()} onCreated={load} onImport={() => setImporting(true)} onGraph={() => setGraphOpen(true)} />
        )}
        {graphOpen && <GraphDialog notes={notes || []} center="" onClose={() => setGraphOpen(false)} />}
        {importing && <ImportDialog notes={notes || []} onClose={() => setImporting(false)} onImported={load} />}
        {moving && notes && <MoveDialog note={moving} notes={notes} onClose={() => setMoving(null)} onMoved={load} />}
        {trashOpen && <TrashDialog onClose={() => setTrashOpen(false)} onChanged={load} />}
      </ShellLayout>
      <SearchReplacePanel
        open={searchPanelOpen}
        scope={scope}
        onClose={() => { setSearchPanelOpen(false); setScope({}) }}
        onOpenNote={(nid) => openNote(nid)}
        onMutated={() => void load()}
      />
      <QuickAccessViewsDialog
        notes={notes || []}
        open={quickViewsOpen}
        onClose={() => setQuickViewsOpen(false)}
        onOpenNote={(nid) => openNote(nid)}
      />
      <InboxDialog
        open={inboxOpen}
        notes={notes || []}
        activeId={activeId}
        selectedCapture={selectedCapture}
        onClose={() => { setInboxOpen(false); setSelectedCapture('') }}
        onOpenNote={(nid) => openNote(nid)}
        onMutated={() => void load()}
      />
      <AttachmentManagerDialog open={attManagerOpen} onClose={() => setAttManagerOpen(false)} />
      {shortcutsOpen && <ShortcutsHelpDialog {...shortcuts} onClose={() => setShortcutsOpen(false)} />}
      <OfflinePackageDialog open={offlinePkgOpen} notes={notes || []} onClose={() => setOfflinePkgOpen(false)} onMutated={() => void load()} />
      {aiEntry && <NotesAIDialog
        key={aiEntry.id || activeId}
        entry={aiEntry}
        history={aiHistory}
        notes={notes || []}
        activeNote={notes?.find(n => n.id === (aiEntry.id || activeId))}
        onClose={() => setAIEntry(null)}
        onMutated={() => void load()}
      />}
    </NoteSettingsContext.Provider>
  )
}
