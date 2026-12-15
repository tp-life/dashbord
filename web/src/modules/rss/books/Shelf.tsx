import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { BookOpen, Cloud, CloudOff, Download, FileUp, Flame, FolderSync, Loader2, MoreHorizontal, Search, Trash2 } from 'lucide-react'
import { moduleSettingsTab, useShell } from '../../../shell/context'
import { useLiveEvent } from '../../../shell/live'
import { BookReader } from './BookReader'
import { booksApi, bookPercent, formatDuration, localDate, STATUS_LABEL, type Book, type BookStats, type BookStatus } from './api'

type Filter = 'all' | BookStatus | 'cloud'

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
  const bg = ['var(--color-surface-strong)', 'color-mix(in srgb, var(--color-primary) 25%, transparent)', 'color-mix(in srgb, var(--color-primary) 50%, transparent)', 'color-mix(in srgb, var(--color-primary) 75%, transparent)', 'var(--color-primary)']
  return (
    <div className="flex items-end gap-[3px]" aria-label="近 30 天阅读">
      {cells.map((c) => (
        <span key={c.date} title={`${c.date} · ${formatDuration(c.s)}`} className="h-3 w-2 rounded-[2px]" style={{ background: bg[level(c.s)] }} />
      ))}
    </div>
  )
}

function Cover({ b }: { b: Book }) {
  if (b.cover) return <img src={b.cover} alt="" loading="lazy" className="h-full w-full object-cover" />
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
  const { notify, confirm, openPanelSettings } = useShell()
  const [books, setBooks] = useState<Book[] | null>(null)
  const [deviceId, setDeviceId] = useState('')
  const [stats, setStats] = useState<BookStats | null>(null)
  const [filter, setFilter] = useState<Filter>('all')
  const [tag, setTag] = useState('')
  const [q, setQ] = useState('')
  const [busy, setBusy] = useState<string>('')
  const [drag, setDrag] = useState(false)
  const [menu, setMenu] = useState<string>('')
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
    setMenu('')
    try {
      const n = await booksApi.update(b.id, { status })
      setBooks((l) => l?.map((x) => (x.id === b.id ? { ...x, ...n } : x)) ?? null)
    } catch (e: any) {
      notify('保存失败：' + e.message, true)
    }
  }

  const remove = (b: Book) => {
    setMenu('')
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
    return (books || []).filter((b) => {
      if (filter === 'cloud' ? b.file_state === 'local' : filter !== 'all' && b.status !== filter) return false
      if (tag && !b.tags.includes(tag)) return false
      if (needle && !`${b.title} ${b.author} ${b.file_name}`.toLowerCase().includes(needle)) return false
      return true
    })
  }, [books, filter, tag, q])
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
      <div className="mx-auto max-w-6xl px-4 py-4 sm:px-6">
        <div className="flex flex-wrap items-center gap-3">
          <h1 className="text-[17px] font-semibold text-ink">书架</h1>
          {stats && (
            <div className="flex flex-wrap items-center gap-3 text-[12px] text-muted">
              <span>今日 {formatDuration(stats.today_seconds)}</span>
              <span>本周 {formatDuration(stats.week_seconds)}</span>
              {stats.streak > 0 && (
                <span className="inline-flex items-center gap-0.5 text-tone-warn">
                  <Flame className="h-3.5 w-3.5" /> 连续 {stats.streak} 天
                </span>
              )}
              <Heat stats={stats} />
            </div>
          )}
          <div className="ml-auto flex items-center gap-1.5">
            <button type="button" className="ui-btn" title="书库目录与文件同步设置" onClick={() => openPanelSettings(moduleSettingsTab('rss'))}>
              <FolderSync className="h-3.5 w-3.5" /> 书库设置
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

        <div className="mt-3 flex flex-wrap items-center gap-1.5">
          {(['all', 'reading', 'want', 'finished'] as const).map((f) => (
            <button key={f} type="button" onClick={() => setFilter(f)} className={`rounded-full px-2.5 py-1 text-[12px] ${filter === f ? 'bg-ink text-canvas' : 'bg-surface text-muted hover:text-ink'}`}>
              {f === 'all' ? `全部 ${books?.length ?? ''}` : STATUS_LABEL[f]}
            </button>
          ))}
          {cloudCount > 0 && (
            <button type="button" onClick={() => setFilter('cloud')} className={`rounded-full px-2.5 py-1 text-[12px] ${filter === 'cloud' ? 'bg-ink text-canvas' : 'bg-surface text-muted hover:text-ink'}`}>
              不在本机 {cloudCount}
            </button>
          )}
          {tags.length > 0 && (
            <select value={tag} onChange={(e) => setTag(e.target.value)} className="ui-input h-7 w-auto py-0 text-[12px]" aria-label="按标签筛选">
              <option value="">全部标签</option>
              {tags.map((t) => (
                <option key={t} value={t}>
                  {t}
                </option>
              ))}
            </select>
          )}
          <div className="relative ml-auto">
            <Search className="pointer-events-none absolute left-2 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-muted-soft" />
            <input value={q} onChange={(e) => setQ(e.target.value)} placeholder="搜索书名、作者" className="ui-input h-7 w-48 pl-7 text-[12px]" />
          </div>
        </div>

        {books === null ? (
          <div className="flex justify-center py-16 text-muted">
            <Loader2 className="h-5 w-5 animate-spin" />
          </div>
        ) : books.length === 0 ? (
          <div className="mt-10 flex flex-col items-center gap-3 rounded-xl border-2 border-dashed border-hairline px-6 py-16 text-center">
            <BookOpen className="h-8 w-8 text-muted-soft" />
            <p className="text-[14px] text-ink">书架还是空的</p>
            <p className="max-w-md text-[12px] leading-relaxed text-muted">把 EPUB 或 PDF 拖到这里，或者点「导入书籍」。也可以在「书库设置」里指定本机的书库目录，里面的书会自动出现在书架上。</p>
          </div>
        ) : shown.length === 0 ? (
          <p className="py-16 text-center text-[13px] text-muted">没有符合条件的书。</p>
        ) : (
          <div className="mt-4 grid grid-cols-[repeat(auto-fill,minmax(132px,1fr))] gap-x-4 gap-y-6">
            {shown.map((b) => {
              const pct = bookPercent(b, deviceId)
              const local = b.file_state === 'local'
              return (
                <div key={b.id} className="group relative min-w-0">
                  <button
                    type="button"
                    onClick={() => onOpen(b.id)}
                    className="relative block aspect-[2/3] w-full overflow-hidden rounded-md bg-surface shadow-sm ring-1 ring-black/5 transition-transform hover:-translate-y-0.5 hover:shadow-md"
                    title={b.title}
                  >
                    <Cover b={b} />
                    {!local && (
                      <span className="absolute left-1.5 top-1.5 inline-flex items-center gap-0.5 rounded bg-black/60 px-1 py-0.5 text-[10px] text-white" title={b.file_state === 'remote' ? '文件在同步存储里，未下载到本机' : '文件只在其他设备上'}>
                        {b.file_state === 'remote' ? <Cloud className="h-3 w-3" /> : <CloudOff className="h-3 w-3" />}
                        {b.file_state === 'remote' ? '云端' : '不在本机'}
                      </span>
                    )}
                    {pct > 0 && (
                      <span className="absolute inset-x-0 bottom-0 h-1 bg-black/20">
                        <span className="block h-full bg-primary" style={{ width: `${Math.max(2, pct * 100)}%` }} />
                      </span>
                    )}
                  </button>
                  <div className="mt-1.5 flex items-start gap-1">
                    <div className="min-w-0 flex-1">
                      <div className="line-clamp-2 text-[12px] font-medium leading-snug text-ink">{b.title}</div>
                      <div className="truncate text-[11px] text-muted">
                        {b.status === 'finished' ? '已读完' : pct > 0 ? `${Math.round(pct * 100)}%` : STATUS_LABEL[b.status]}
                        {b.counts && b.counts.highlights > 0 ? ` · ${b.counts.highlights} 条划线` : ''}
                      </div>
                    </div>
                    {b.file_state === 'remote' && (
                      <button type="button" className="ui-icon-btn h-6 w-6 shrink-0" title={`下载到本机（${(b.size / 1048576).toFixed(1)} MB）`} aria-label="下载到本机" disabled={busy === b.id} onClick={() => download(b)}>
                        {busy === b.id ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Download className="h-3.5 w-3.5" />}
                      </button>
                    )}
                    <div className="relative shrink-0">
                      <button type="button" className="ui-icon-btn h-6 w-6 opacity-60 group-hover:opacity-100" aria-label="更多" onClick={() => setMenu(menu === b.id ? '' : b.id)}>
                        <MoreHorizontal className="h-3.5 w-3.5" />
                      </button>
                      {menu === b.id && (
                        <>
                          <div className="fixed inset-0 z-30" onClick={() => setMenu('')} />
                          <div className="ui-pop absolute right-0 top-7 z-40 w-36 rounded-lg border border-hairline bg-canvas p-1 shadow-lg">
                            {(['want', 'reading', 'finished'] as const).map((s) => (
                              <button key={s} type="button" onClick={() => setStatus(b, s)} className={`block w-full rounded px-2 py-1.5 text-left text-[12px] hover:bg-surface ${b.status === s ? 'text-primary' : 'text-body'}`}>
                                标为{STATUS_LABEL[s]}
                              </button>
                            ))}
                            <a href={booksApi.exportMarkdownURL(b.id)} className="block w-full rounded px-2 py-1.5 text-left text-[12px] text-body hover:bg-surface" onClick={() => setMenu('')}>
                              导出标注 Markdown
                            </a>
                            <div className="my-1 border-t border-hairline-soft" />
                            <button type="button" onClick={() => remove(b)} className="flex w-full items-center gap-1 rounded px-2 py-1.5 text-left text-[12px] text-tone-error hover:bg-tone-error-soft">
                              <Trash2 className="h-3.5 w-3.5" /> 删除
                            </button>
                          </div>
                        </>
                      )}
                    </div>
                  </div>
                </div>
              )
            })}
          </div>
        )}
      </div>
      {drag && (
        <div className="pointer-events-none absolute inset-2 z-20 flex items-center justify-center rounded-xl border-2 border-dashed border-primary bg-primary-soft/70 text-[14px] font-medium text-primary">松开导入 EPUB / PDF</div>
      )}
    </div>
  )
}
