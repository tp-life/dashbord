import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import { BookOpen, Check, Headphones, Cloud, CloudOff, Download, FileUp, Flame, FolderSync, Loader2, ListChecks, MoreHorizontal, Pencil, Search, Star, Trash2 } from 'lucide-react'
import { requestListen } from '../listen/narrator'
import { moduleSettingsTab, useShell } from '../../../shell/context'
import { useLiveEvent } from '../../../shell/live'
import { BookReader } from './BookReader'
import { EditBookDialog, TagField } from './EditBookDialog'
import { booksApi, bookPercent, formatDuration, localDate, STATUS_LABEL, type Book, type BookStats, type BookStatus } from './api'

type Filter = 'all' | BookStatus | 'cloud'

// How the shelf is ordered: a view habit of this browser, not synced.
const SORT_KEY = 'dashbord_books_sort'
const SORTS = [
  ['recent', '最近阅读'],
  ['added', '加入时间'],
  ['title', '书名'],
  ['author', '作者'],
  ['rating', '评分'],
  ['progress', '进度'],
] as const
type Sort = (typeof SORTS)[number][0]
const loadSort = (): Sort => {
  const v = localStorage.getItem(SORT_KEY)
  return SORTS.find(([id]) => id === v)?.[0] ?? 'recent'
}

function compareBooks(sort: Sort, deviceId: string): ((a: Book, b: Book) => number) | null {
  const zh = (x: string, y: string) => Number(!x) - Number(!y) || x.localeCompare(y, 'zh')
  switch (sort) {
    case 'added':
      return (a, b) => b.added_at.localeCompare(a.added_at)
    case 'title':
      return (a, b) => zh(a.title, b.title)
    case 'author':
      return (a, b) => zh(a.author, b.author) || zh(a.title, b.title)
    case 'rating':
      return (a, b) => b.rating - a.rating
    case 'progress':
      return (a, b) => bookPercent(b, deviceId) - bookPercent(a, deviceId)
    default:
      return null // the server's order
  }
}

/** 阅读 › 书架: the shelf, or the reader when a book is open (#rss/books/<id>). */
export function BooksView({ activeId, onOpen }: { activeId: string; onOpen: (id: string) => void }) {
  if (activeId) return <BookReader key={activeId} bookId={activeId} onBack={() => onOpen('')} />
  return <Shelf onOpen={onOpen} />
}

function Heat({ stats }: { stats: BookStats }) {
  const byDate = new Map(stats.days.map((d) => [d.date, d.seconds]))
  const cells: { date: string; s: number }[] = []
  const today = new Date()
  for (let i = 29; i >= 0; i--) {
    const d = new Date(today)
    d.setDate(today.getDate() - i)
    const k = localDate(d)
    cells.push({ date: k, s: byDate.get(k) || 0 })
  }
  const level = (s: number) => (s <= 0 ? 0 : s < 600 ? 1 : s < 1800 ? 2 : s < 3600 ? 3 : 4)
  const bg = ['var(--color-surface-strong)', 'color-mix(in srgb, var(--color-primary) 28%, transparent)', 'color-mix(in srgb, var(--color-primary) 52%, transparent)', 'color-mix(in srgb, var(--color-primary) 76%, transparent)', 'var(--color-primary)']
  return (
    <div className="grid w-full grid-cols-[repeat(30,minmax(0,1fr))] gap-[2.5px] sm:flex sm:w-auto sm:items-end sm:gap-[3px]" aria-label="近 30 天阅读">
      {cells.map((c) => (
        <span key={c.date} title={`${c.date} · ${formatDuration(c.s)}`} className="h-3 w-full rounded-[2px] sm:w-2" style={{ background: bg[level(c.s)] }} />
      ))}
    </div>
  )
}

function BookCardMenu({
  anchor,
  book,
  onClose,
  onSetStatus,
  onEdit,
  onListen,
  onRemove,
}: {
  anchor: DOMRect
  book: Book
  onClose: () => void
  onSetStatus: (s: BookStatus) => void
  onEdit: () => void
  onListen: () => void
  onRemove: () => void
}) {
  const ref = useRef<HTMLDivElement | null>(null)
  const [pos, setPos] = useState<{ left: number; top: number } | null>(null)
  useLayoutEffect(() => {
    const el = ref.current
    if (!el) return
    const place = () => {
      const m = 8
      const bottomSafe = window.innerWidth < 768 ? 68 : m
      const w = el.offsetWidth
      const h = el.offsetHeight
      const vw = window.innerWidth
      const vh = window.innerHeight
      const left = Math.max(m, Math.min(vw - w - m, anchor.right - w))
      const below = anchor.bottom + 6
      const above = anchor.top - h - 6
      const maxTop = Math.max(m, vh - h - bottomSafe)
      const top = below <= maxTop ? below : Math.max(m, Math.min(above, maxTop))
      setPos({ left, top })
    }
    place()
    window.addEventListener('resize', place)
    return () => window.removeEventListener('resize', place)
  }, [anchor])
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => e.key === 'Escape' && onClose()
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [onClose])
  return createPortal(
    <>
      <div className="fixed inset-0 z-40" onClick={onClose} />
      <div
        ref={ref}
        role="menu"
        className="ui-pop fixed z-50 w-40 rounded-xl border border-hairline bg-canvas p-1.5 shadow-xl"
        style={{ left: pos?.left ?? 0, top: pos?.top ?? 0, visibility: pos ? undefined : 'hidden' }}
      >
        <button
          type="button"
          role="menuitem"
          disabled={book.file_state !== 'local'}
          title={book.file_state === 'local' ? '打开并从上次读到的地方开始朗读' : '这本书的文件不在本机，先下载再听'}
          onClick={onListen}
          className="flex w-full items-center gap-1.5 rounded-lg px-2.5 py-2 text-left text-[12.5px] text-body hover:bg-surface disabled:opacity-40 disabled:hover:bg-transparent sm:py-1.5"
        >
          <Headphones className="h-3.5 w-3.5" /> 听书
        </button>
        <button type="button" role="menuitem" onClick={onEdit} className="flex w-full items-center gap-1.5 rounded-lg px-2.5 py-2 text-left text-[12.5px] text-body hover:bg-surface sm:py-1.5">
          <Pencil className="h-3.5 w-3.5" /> 编辑信息
        </button>
        <div className="my-1 border-t border-hairline-soft" />
        {(['want', 'reading', 'finished'] as const).map((s) => (
          <button
            key={s}
            type="button"
            role="menuitem"
            onClick={() => onSetStatus(s)}
            className={`block w-full rounded-lg px-2.5 py-2 text-left text-[12.5px] hover:bg-surface sm:py-1.5 ${book.status === s ? 'font-medium text-primary' : 'text-body'}`}
          >
            标为{STATUS_LABEL[s]}
          </button>
        ))}
        <a
          href={booksApi.exportMarkdownURL(book.id)}
          role="menuitem"
          className="block w-full rounded-lg px-2.5 py-2 text-left text-[12.5px] text-body hover:bg-surface sm:py-1.5"
          onClick={onClose}
        >
          导出标注 Markdown
        </a>
        <div className="my-1 border-t border-hairline-soft" />
        <button
          type="button"
          role="menuitem"
          onClick={onRemove}
          className="flex w-full items-center gap-1.5 rounded-lg px-2.5 py-2 text-left text-[12.5px] text-tone-error hover:bg-tone-error-soft sm:py-1.5"
        >
          <Trash2 className="h-3.5 w-3.5" /> 删除
        </button>
      </div>
    </>,
    document.body,
  )
}

function Cover({ b }: { b: Book }) {
  if (b.cover_url) return <img src={b.cover_url} alt="" loading="lazy" className="h-full w-full object-cover" />
  const hue = parseInt(b.file_sha256.slice(0, 4), 16) % 360
  return (
    <div className="flex h-full w-full flex-col justify-between p-3 text-left" style={{ background: `linear-gradient(160deg, hsl(${hue} 35% 42%), hsl(${(hue + 40) % 360} 35% 28%))` }}>
      <div className="line-clamp-4 text-[13px] font-semibold leading-snug text-white">{b.title}</div>
      <div className="flex items-center justify-between text-[10px] uppercase tracking-wide text-white/70">
        <span className="truncate">{b.author}</span>
        <span>{b.format}</span>
      </div>
    </div>
  )
}

function Shelf({ onOpen }: { onOpen: (id: string) => void }) {
  const listen = (id: string) => {
    requestListen(`book:${id}`)
    onOpen(id)
  }
  const { notify, confirm, openPanelSettings } = useShell()
  const [books, setBooks] = useState<Book[] | null>(null)
  const [deviceId, setDeviceId] = useState('')
  const [stats, setStats] = useState<BookStats | null>(null)
  const [filter, setFilter] = useState<Filter>('all')
  const [tag, setTag] = useState('')
  const [q, setQ] = useState('')
  const [busy, setBusy] = useState<string>('')
  const [drag, setDrag] = useState(false)
  const [menu, setMenu] = useState<{ book: Book; rect: DOMRect } | null>(null)
  const [sort, setSort] = useState<Sort>(loadSort)
  const [editing, setEditing] = useState<Book | null>(null)
  /** Selected book IDs while picking several; null = not picking. */
  const [picked, setPicked] = useState<Set<string> | null>(null)
  const [bulkTags, setBulkTags] = useState<string[]>([])
  const fileRef = useRef<HTMLInputElement | null>(null)

  const load = useCallback(async () => {
    try {
      const [r, s] = await Promise.all([booksApi.list(), booksApi.stats(30).catch(() => null)])
      setBooks(r.books)
      setDeviceId(r.device_id)
      if (s) setStats(s)
    } catch (e: any) {
      notify('加载书架失败：' + e.message, true)
      setBooks((b) => b ?? [])
    }
  }, [notify])

  useEffect(() => {
    void load()
  }, [load])
  const timer = useRef<ReturnType<typeof setTimeout> | null>(null)
  useLiveEvent((m) => {
    if (m.type !== 'books.changed' && m.type !== 'reset') return
    if (timer.current) clearTimeout(timer.current)
    timer.current = setTimeout(() => void load(), 400)
  })

  const upload = async (files: File[]) => {
    const ok = files.filter((f) => /\.(epub|pdf)$/i.test(f.name))
    if (!ok.length) return notify('只支持 EPUB 和 PDF 文件', true)
    setBusy('import')
    try {
      const r = await booksApi.importFiles(ok)
      const created = r.results.filter((x) => x.book && x.created).length
      const dup = r.results.filter((x) => x.book && !x.created).length
      const failed = r.results.filter((x) => x.error)
      notify(
        [created && `已加入 ${created} 本`, dup && `${dup} 本已在书架上`, failed.length && `${failed.length} 个失败：${failed.map((f) => `${f.name}（${f.error}）`).join('；')}`].filter(Boolean).join('，') || '没有导入任何书',
        failed.length > 0,
      )
      await load()
      if (r.results.length === 1 && r.results[0].book) onOpen(r.results[0].book.id)
    } catch (e: any) {
      notify('导入失败：' + e.message, true)
    } finally {
      setBusy('')
    }
  }

  const download = async (b: Book) => {
    setBusy(b.id)
    try {
      await booksApi.download(b.id)
      notify(`《${b.title}》已下载到本机`)
      await load()
    } catch (e: any) {
      notify('下载失败：' + e.message, true)
    } finally {
      setBusy('')
    }
  }

  const setStatus = async (b: Book, status: BookStatus) => {
    setMenu(null)
    try {
      const n = await booksApi.update(b.id, { status })
      setBooks((l) => l?.map((x) => (x.id === b.id ? { ...x, ...n } : x)) ?? null)
    } catch (e: any) {
      notify('保存失败：' + e.message, true)
    }
  }

  const remove = (b: Book) => {
    setMenu(null)
    const n = (b.counts?.highlights || 0) + (b.counts?.bookmarks || 0)
    confirm({
      title: `从书架删除《${b.title}》？`,
      description: '会在所有同步的设备上删除这本书、它的划线、笔记、书签和阅读进度（阅读时长统计会保留）。本机书库目录里的原文件不会被删除。',
      impactItems: n ? [`${b.counts?.highlights || 0} 条划线 / 笔记，${b.counts?.bookmarks || 0} 个书签`] : undefined,
      danger: true,
      confirmLabel: '删除',
      onConfirm: async () => {
        await booksApi.remove(b.id)
        setBooks((l) => l?.filter((x) => x.id !== b.id) ?? null)
      },
    })
  }

  const tags = useMemo(() => [...new Set((books || []).flatMap((b) => b.tags))].sort(), [books])
  const shown = useMemo(() => {
    const needle = q.trim().toLowerCase()
    const list = (books || []).filter((b) => {
      if (filter === 'cloud' ? b.file_state === 'local' : filter !== 'all' && b.status !== filter) return false
      if (tag && !b.tags.includes(tag)) return false
      if (needle && !`${b.title} ${b.author} ${b.file_name}`.toLowerCase().includes(needle)) return false
      return true
    })
    const cmp = compareBooks(sort, deviceId)
    return cmp ? list.sort(cmp) : list
  }, [books, filter, tag, q, sort, deviceId])
  const togglePick = (id: string) =>
    setPicked((p) => {
      const n = new Set(p)
      if (!n.delete(id)) n.add(id)
      return n
    })
  const bulk = async (patch: (b: Book) => { status?: BookStatus; tags?: string[] }) => {
    // Only what is on screen: a filter changed after picking must not touch hidden books.
    const targets = shown.filter((b) => picked?.has(b.id))
    if (!targets.length) return
    setBusy('bulk')
    const failed: string[] = []
    for (const b of targets) await booksApi.update(b.id, patch(b)).catch(() => failed.push(b.title))
    setBusy('')
    notify(failed.length ? `${failed.length} 本保存失败：${failed.join('、')}` : `已更新 ${targets.length} 本`, failed.length > 0)
    if (!failed.length) {
      setPicked(null)
      setBulkTags([])
    }
    await load()
  }
  const pickedCount = picked ? shown.filter((b) => picked.has(b.id)).length : 0
  const cloudCount = (books || []).filter((b) => b.file_state !== 'local').length

  return (
    <div
      className="relative h-full overflow-y-auto bg-canvas"
      onDragOver={(e) => {
        if (e.dataTransfer.types.includes('Files')) {
          e.preventDefault()
          setDrag(true)
        }
      }}
      onDragLeave={(e) => {
        if (e.currentTarget === e.target) setDrag(false)
      }}
      onDrop={(e) => {
        e.preventDefault()
        setDrag(false)
        void upload(Array.from(e.dataTransfer.files))
      }}
    >
      <div className="mx-auto max-w-6xl px-4 pb-8 pt-4 sm:px-6 sm:pb-10 sm:pt-5">
        <div className="flex items-center justify-between gap-2">
          <h1 className="text-[18px] font-semibold tracking-[-0.015em] text-ink">书架</h1>
          <div className="flex shrink-0 items-center gap-1.5">
            <button
              type="button"
              className="ui-btn px-2.5 sm:px-3"
              title="书库目录与文件同步设置"
              aria-label="书库设置"
              onClick={() => openPanelSettings(moduleSettingsTab('rss'))}
            >
              <FolderSync className="h-3.5 w-3.5" />
              <span className="hidden sm:inline">书库设置</span>
            </button>
            <button type="button" className="ui-btn ui-btn-primary" disabled={busy === 'import'} onClick={() => fileRef.current?.click()}>
              {busy === 'import' ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <FileUp className="h-3.5 w-3.5" />} 导入书籍
            </button>
            <input
              ref={fileRef}
              type="file"
              multiple
              accept=".epub,.pdf,application/epub+zip,application/pdf"
              className="hidden"
              onChange={(e) => {
                const fs = Array.from(e.target.files || [])
                e.target.value = ''
                if (fs.length) void upload(fs)
              }}
            />
          </div>
        </div>

        {stats && (
          <div className="mt-3 flex flex-col gap-2 rounded-xl border border-hairline-soft bg-surface/70 px-3.5 py-2.5 sm:flex-row sm:items-center sm:justify-between sm:gap-4">
            <div className="flex flex-wrap items-center gap-x-3.5 gap-y-1 text-[12px] tabular-nums text-muted">
              <span>
                今日 <strong className="font-medium text-ink">{formatDuration(stats.today_seconds)}</strong>
              </span>
              <span>
                本周 <strong className="font-medium text-ink">{formatDuration(stats.week_seconds)}</strong>
              </span>
              {stats.streak > 0 && (
                <span className="inline-flex items-center gap-0.5 font-medium text-tone-warn">
                  <Flame className="h-3.5 w-3.5" /> 连续 {stats.streak} 天
                </span>
              )}
            </div>
            <Heat stats={stats} />
          </div>
        )}

        <div className="mt-3 flex flex-col gap-2.5 sm:flex-row sm:items-center sm:justify-between">
          <div className="no-scrollbar flex items-center gap-1.5 overflow-x-auto pb-0.5 sm:flex-wrap sm:overflow-visible sm:pb-0">
            {(['all', 'reading', 'want', 'finished'] as const).map((f) => (
              <button
                key={f}
                type="button"
                onClick={() => setFilter(f)}
                className={`shrink-0 whitespace-nowrap rounded-full px-3 py-1.5 text-[12px] transition-colors sm:px-2.5 sm:py-1 ${filter === f ? 'bg-ink font-medium text-canvas' : 'bg-surface text-muted hover:text-ink'}`}
              >
                {f === 'all' ? `全部 ${books?.length ?? ''}` : STATUS_LABEL[f]}
              </button>
            ))}
            {cloudCount > 0 && (
              <button
                type="button"
                onClick={() => setFilter('cloud')}
                className={`shrink-0 whitespace-nowrap rounded-full px-3 py-1.5 text-[12px] transition-colors sm:px-2.5 sm:py-1 ${filter === 'cloud' ? 'bg-ink font-medium text-canvas' : 'bg-surface text-muted hover:text-ink'}`}
              >
                不在本机 {cloudCount}
              </button>
            )}
            {tags.length > 0 && (
              <select value={tag} onChange={(e) => setTag(e.target.value)} className="ui-select-sm h-8 w-auto shrink-0 py-0 text-[12px] sm:h-7" aria-label="按标签筛选">
                <option value="">全部标签</option>
                {tags.map((t) => (
                  <option key={t} value={t}>
                    {t}
                  </option>
                ))}
              </select>
            )}
          </div>
          <div className="flex shrink-0 items-center gap-1.5">
          <select
            value={sort}
            onChange={(e) => {
              setSort(e.target.value as Sort)
              localStorage.setItem(SORT_KEY, e.target.value)
            }}
            className="ui-select-sm h-9 w-auto shrink-0 py-0 text-[12px] sm:h-8"
            aria-label="排序方式"
          >
            {SORTS.map(([id, label]) => (
              <option key={id} value={id}>
                {label}
              </option>
            ))}
          </select>
          <button type="button" className={`ui-icon-btn h-9 w-9 shrink-0 sm:h-8 sm:w-8 ${picked ? 'bg-surface-strong text-ink' : ''}`} title="批量整理" aria-label="批量整理" aria-pressed={!!picked} onClick={() => setPicked(picked ? null : new Set())}>
            <ListChecks className="h-4 w-4" />
          </button>
          <div className="relative min-w-0 flex-1 sm:w-52">
            <Search className="pointer-events-none absolute left-2.5 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-muted-soft" />
            <input value={q} onChange={(e) => setQ(e.target.value)} placeholder="搜索书名、作者" className="ui-input h-9 w-full pl-8 text-[12.5px] sm:h-8" />
          </div>
          </div>
        </div>

        {picked && (
          <div className="sticky top-2 z-10 mt-3 space-y-2.5 rounded-xl border border-hairline bg-canvas p-3 shadow-md">
            <div className="flex flex-wrap items-center gap-2 text-[12px]">
              <span className="text-muted">
                已选 <strong className="font-medium text-ink">{pickedCount}</strong> 本
              </span>
              <button type="button" className="text-primary hover:underline" onClick={() => setPicked(new Set(pickedCount === shown.length ? [] : shown.map((b) => b.id)))}>
                {pickedCount === shown.length && shown.length > 0 ? '取消全选' : '全选'}
              </button>
              <span className="mx-1 h-4 border-l border-hairline" />
              {(['want', 'reading', 'finished'] as const).map((s) => (
                <button key={s} type="button" className="ui-btn ui-btn-sm" disabled={!pickedCount || busy === 'bulk'} onClick={() => void bulk(() => ({ status: s }))}>
                  标为{STATUS_LABEL[s]}
                </button>
              ))}
              <button type="button" className="ml-auto text-muted hover:text-ink" onClick={() => setPicked(null)}>
                完成
              </button>
            </div>
            <div className="flex items-start gap-2">
              <div className="min-w-0 flex-1">
                <TagField value={bulkTags} onChange={setBulkTags} known={tags} />
              </div>
              <button type="button" className="ui-btn shrink-0" disabled={!pickedCount || !bulkTags.length || busy === 'bulk'} onClick={() => void bulk((b) => ({ tags: [...new Set([...b.tags, ...bulkTags])] }))}>
                {busy === 'bulk' && <Loader2 className="h-3.5 w-3.5 animate-spin" />} 添加标签
              </button>
            </div>
          </div>
        )}

        {books === null ? (
          <div className="flex justify-center py-16 text-muted">
            <Loader2 className="h-5 w-5 animate-spin" />
          </div>
        ) : books.length === 0 ? (
          <div className="mt-8 flex flex-col items-center gap-3 rounded-xl border-2 border-dashed border-hairline px-6 py-14 text-center sm:mt-10 sm:py-16">
            <BookOpen className="h-8 w-8 text-muted-soft" />
            <p className="text-[14px] font-medium text-ink">书架还是空的</p>
            <p className="max-w-md text-[12.5px] leading-relaxed text-muted">把 EPUB 或 PDF 拖到这里，或者点「导入书籍」。也可以在「书库设置」里指定本机的书库目录，里面的书会自动出现在书架上。</p>
          </div>
        ) : shown.length === 0 ? (
          <p className="py-16 text-center text-[13px] text-muted">没有符合条件的书。</p>
        ) : (
          <div className="mt-4 grid grid-cols-2 gap-x-3.5 gap-y-5 sm:mt-5 sm:grid-cols-[repeat(auto-fill,minmax(144px,1fr))] sm:gap-x-5 sm:gap-y-7">
            {shown.map((b) => {
              const pct = bookPercent(b, deviceId)
              const local = b.file_state === 'local'
              return (
                <div key={b.id} className="group relative min-w-0">
                  <div className="relative">
                    <button
                      type="button"
                      onClick={() => (picked ? togglePick(b.id) : onOpen(b.id))}
                      aria-pressed={picked ? picked.has(b.id) : undefined}
                      className="relative block aspect-[2/3] w-full overflow-hidden rounded-lg bg-surface shadow-sm ring-1 ring-hairline transition-[transform,box-shadow] duration-[var(--duration-base)] ease-[var(--ease-spring)] after:pointer-events-none after:absolute after:inset-y-0 after:left-0 after:w-2.5 after:bg-gradient-to-r after:from-black/15 after:to-transparent hover:-translate-y-1 hover:shadow-md active:scale-[0.985]"
                      title={b.title}
                    >
                      <Cover b={b} />
                      {picked && (
                        <span className={`absolute inset-0 ${picked.has(b.id) ? 'bg-primary/25 ring-2 ring-inset ring-primary' : 'bg-black/10'}`}>
                          <span className={`absolute right-1.5 top-1.5 flex h-5 w-5 items-center justify-center rounded-full border-2 border-white ${picked.has(b.id) ? 'bg-primary text-white' : 'bg-black/40'}`}>
                            {picked.has(b.id) && <Check className="h-3 w-3" strokeWidth={3} />}
                          </span>
                        </span>
                      )}
                      {!local && (
                        <span className="absolute left-1.5 top-1.5 inline-flex items-center gap-0.5 rounded-md bg-black/65 px-1.5 py-0.5 text-[10px] font-medium text-white backdrop-blur-xs" title={b.file_state === 'remote' ? '文件在同步存储里，未下载到本机' : '文件只在其他设备上'}>
                          {b.file_state === 'remote' ? <Cloud className="h-3 w-3" /> : <CloudOff className="h-3 w-3" />}
                          {b.file_state === 'remote' ? '云端' : '不在本机'}
                        </span>
                      )}
                      {pct > 0 && (
                        <span className="absolute inset-x-0 bottom-0 h-1.5 bg-black/25">
                          <span className="block h-full bg-primary" style={{ width: `${Math.max(3, pct * 100)}%` }} />
                        </span>
                      )}
                    </button>
                    {local && !picked && (
                      <button
                        type="button"
                        onClick={() => listen(b.id)}
                        title={pct > 0 ? '听书：从上次读到的地方开始朗读' : '听书：从头开始朗读'}
                        aria-label={`听《${b.title}》`}
                        className="absolute bottom-3 right-2 inline-flex h-8 w-8 items-center justify-center rounded-full bg-black/60 text-white shadow-md backdrop-blur-xs transition-[opacity,transform,background-color] duration-[var(--duration-fast)] hover:scale-105 hover:bg-primary focus-visible:opacity-100 active:scale-95 sm:opacity-0 sm:group-hover:opacity-100"
                      >
                        <Headphones className="h-4 w-4" />
                      </button>
                    )}
                  </div>
                  <div className="mt-2 flex items-start gap-1">
                    <div className="min-w-0 flex-1">
                      <div className="line-clamp-2 text-[13px] font-medium leading-snug text-ink sm:text-[12.5px]">{b.title}</div>
                      <div className="mt-0.5 truncate text-[11.5px] tabular-nums text-muted sm:text-[11px]">
                        {b.status === 'finished' ? '已读完' : pct > 0 ? `${Math.round(pct * 100)}%` : STATUS_LABEL[b.status]}
                        {b.counts && b.counts.highlights > 0 ? ` · ${b.counts.highlights} 条划线` : ''}
                        {b.rating > 0 && (
                          <span className="ml-1 inline-flex items-center gap-0.5 align-[-1px]" title={`${b.rating} 星`}>
                            · <Star className="h-3 w-3 fill-current text-tone-warn" /> {b.rating}
                          </span>
                        )}
                      </div>
                      {b.tags.length > 0 && <div className="mt-0.5 truncate text-[11px] text-muted-soft">{b.tags.join(' · ')}</div>}
                    </div>
                    {b.file_state === 'remote' && (
                      <button
                        type="button"
                        className="ui-icon-btn h-7 w-7 shrink-0 sm:h-6 sm:w-6"
                        title={`下载到本机（${(b.size / 1048576).toFixed(1)} MB）`}
                        aria-label="下载到本机"
                        disabled={busy === b.id}
                        onClick={() => download(b)}
                      >
                        {busy === b.id ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Download className="h-3.5 w-3.5" />}
                      </button>
                    )}
                    <button
                      type="button"
                      className="ui-icon-btn h-7 w-7 shrink-0 opacity-80 sm:h-6 sm:w-6 sm:opacity-55 sm:group-hover:opacity-100"
                      aria-label="更多"
                      onClick={(e) => {
                        const rect = e.currentTarget.getBoundingClientRect()
                        setMenu((cur) => (cur?.book.id === b.id ? null : { book: b, rect }))
                      }}
                    >
                      <MoreHorizontal className="h-4 w-4 sm:h-3.5 sm:w-3.5" />
                    </button>
                  </div>
                </div>
              )
            })}
          </div>
        )}
      </div>
      {menu && (
        <BookCardMenu
          anchor={menu.rect}
          book={menu.book}
          onClose={() => setMenu(null)}
          onSetStatus={(s) => void setStatus(menu.book, s)}
          onEdit={() => {
            setEditing(menu.book)
            setMenu(null)
          }}
          onListen={() => {
            const id = menu.book.id
            setMenu(null)
            listen(id)
          }}
          onRemove={() => remove(menu.book)}
        />
      )}
      {editing && <EditBookDialog book={editing} known={tags} onClose={() => setEditing(null)} onSaved={(n) => setBooks((l) => l?.map((x) => (x.id === n.id ? { ...x, ...n } : x)) ?? null)} />}
      {drag && (
        <div className="pointer-events-none absolute inset-2 z-20 flex items-center justify-center rounded-xl border-2 border-dashed border-primary bg-primary-soft/70 text-[14px] font-medium text-primary">松开导入 EPUB / PDF</div>
      )}
    </div>
  )
}
