import { useCallback, useEffect, useState } from 'react'
import { BookOpen, Flame } from 'lucide-react'
import { useLiveEvent } from '../../../shell/live'
import { Widget } from '../../../workbench/HomeWidgets'
import { booksApi, bookPercent, formatDuration, type Book, type BookStats } from './api'

const openBook = (id: string) => {
  window.location.hash = id ? `#rss/books/${id}` : '#rss/books'
}

/** 首页 · 在读: books being read (most recently opened first) with progress and today's reading time. */
export function BooksReadingWidget({ active }: { active: boolean }) {
  const [books, setBooks] = useState<Book[] | null>(null)
  const [device, setDevice] = useState('')
  const [stats, setStats] = useState<BookStats | null>(null)
  const load = useCallback(() => {
    booksApi.list({ status: 'reading' }).then(
      (r) => {
        const last = (b: Book) => Math.max(0, ...(b.progress || []).map((p) => new Date(p.updated_at).getTime()))
        setBooks([...r.books].sort((a, b) => last(b) - last(a)).slice(0, 4))
        setDevice(r.device_id)
      },
      () => setBooks([]),
    )
    booksApi.stats(7).then(setStats, () => {})
  }, [])
  useEffect(() => {
    if (active) load()
  }, [active, load])
  useLiveEvent((m) => {
    if (active && (m.type === 'books.changed' || m.type === 'reset')) load()
  })
  return (
    <Widget
      title="在读"
      icon={BookOpen}
      iconTone="text-tone-info bg-tone-info-soft border-tone-info-line"
      href="#rss/books"
      linkLabel="书架"
      actions={
        stats && stats.today_seconds + stats.streak > 0 ? (
          <span className="inline-flex items-center gap-1 text-[11.5px] text-muted">
            今日 {formatDuration(stats.today_seconds)}
            {stats.streak > 1 && (
              <span className="inline-flex items-center text-tone-warn">
                <Flame className="h-3 w-3" />
                {stats.streak}
              </span>
            )}
          </span>
        ) : null
      }
    >
      {!books ? (
        <div className="ui-skeleton m-3 h-24 rounded-lg" />
      ) : !books.length ? (
        <div className="px-4 py-6 text-center text-[12.5px] text-muted">
          没有在读的书。
          <button type="button" className="text-primary hover:underline" onClick={() => openBook('')}>
            去书架
          </button>
          导入 EPUB / PDF。
        </div>
      ) : (
        <ul className="divide-y divide-hairline-soft">
          {books.map((b) => {
            const pct = bookPercent(b, device)
            const mine = b.progress?.find((p) => p.device_id === device) || b.progress?.[0]
            return (
              <li key={b.id}>
                <button type="button" onClick={() => openBook(b.id)} className="flex w-full min-w-0 items-center gap-3 px-4 py-2 text-left hover:bg-surface" title="继续阅读">
                  <span className="h-12 w-8 shrink-0 overflow-hidden rounded-sm bg-surface-strong shadow-sm ring-1 ring-black/5">
                    {b.cover_url ? <img src={b.cover_url} alt="" className="h-full w-full object-cover" /> : <BookOpen className="m-2 h-4 w-4 text-muted-soft" />}
                  </span>
                  <span className="min-w-0 flex-1">
                    <span className="block truncate text-[13px] text-ink">{b.title}</span>
                    <span className="block truncate text-[11.5px] text-muted-soft">{mine?.chapter || b.author || b.format.toUpperCase()}</span>
                    <span className="mt-1 block h-1 overflow-hidden rounded-full bg-surface-strong">
                      <span className="block h-full rounded-full bg-primary" style={{ width: `${Math.max(1, pct * 100)}%` }} />
                    </span>
                  </span>
                  <span className="shrink-0 text-[11.5px] tabular-nums text-muted-soft">{Math.round(pct * 100)}%</span>
                </button>
              </li>
            )
          })}
        </ul>
      )}
    </Widget>
  )
}
