import { BookOpen, Highlighter, Newspaper } from 'lucide-react'
import { api } from '../../api'
import type { CommandSearch } from '../../shell/context'
import { openBookAt } from './books/api'
import { openArticleMark, readingApi } from './reading'

// ⌘K search of 阅读: articles (title, summary, body), shelf books and highlights. Used by the mounted module and,
// before its first visit, by shell/globalSearch.ts, so it must stay free of heavy imports.

interface ArticleHit {
  id: string
  title?: string
  title_zh?: string
  feed_title?: string
}

interface BookHit {
  id: string
  title: string
  author: string
}

export const searchReading: CommandSearch = async (query, signal) => {
  const q = encodeURIComponent(query.trim())
  if (!q) return []
  const [articles, books, highlights] = await Promise.all([
    api<{ articles: ArticleHit[] }>(`/api/rss/articles?q=${q}&limit=8`, { signal }).then((r) => r.articles || []),
    api<{ books: BookHit[] }>(`/api/books/?q=${q}`, { signal }).then(
      (r) => r.books || [],
      () => [],
    ),
    readingApi.highlights({ q: query.trim(), limit: 5 }, signal).catch(() => []),
  ])
  return [
    ...books.slice(0, 5).map((b) => ({
      id: 'book.' + b.id,
      category: '书架',
      title: b.title,
      sub: b.author,
      icon: BookOpen,
      module: 'rss' as const,
      run: () => {
        window.location.hash = `#rss/books/${b.id}`
      },
    })),
    ...articles.map((a) => ({
      id: 'rss.' + a.id,
      category: '阅读',
      title: a.title_zh?.trim() || a.title?.trim() || '无标题',
      sub: a.feed_title,
      icon: Newspaper,
      module: 'rss' as const,
      run: () => {
        window.location.hash = `#rss/all/${a.id}`
      },
    })),
    ...highlights.map((h) => ({
      id: 'highlight.' + h.id,
      category: '划线',
      title: h.exact.length > 80 ? h.exact.slice(0, 80) + '…' : h.exact,
      sub: h.note || h.title,
      icon: Highlighter,
      module: 'rss' as const,
      run: () => {
        if (h.kind === 'book') openBookAt(h.source_id, h.locator || '')
        else if (h.source_id) openArticleMark(h.source_id, h.id)
        else if (h.url) window.open(h.url, '_blank', 'noopener,noreferrer')
      },
    })),
  ]
}
