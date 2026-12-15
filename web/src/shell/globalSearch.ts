import { Bookmark, FileText } from 'lucide-react'
import { api } from '../api'
import { searchReading } from '../modules/rss/search'
import type { CommandSearch, ModuleId } from './context'

/**
 * Lightweight ⌘K search providers used before a builtin module has been visited and mounted.
 * Keeping these decoupled from the module chunks avoids loading all 10 feature bundles at startup
 * just to populate global search. Once a module mounts, its own `useRegisterSearch` takes over.
 */

interface NoteHit {
  id: string
  title?: string
  excerpt?: string
  locked?: boolean
}

interface CollectHit {
  id: string
  kind: string
  title?: string
  url?: string
  content?: string
  note?: string
  source_label?: string
}

export const FALLBACK_SEARCHES: Partial<Record<ModuleId, CommandSearch>> = {
  notes: async (query, signal) => {
    const r = await api<{ notes: NoteHit[] }>(`/api/notes?q=${encodeURIComponent(query)}`, { signal })
    return (r.notes || []).slice(0, 8).map((n) => ({
      id: 'note.' + n.id,
      category: '笔记',
      title: n.title?.trim() || '无标题',
      sub: n.locked ? '🔒 已加密' : n.excerpt,
      icon: FileText,
      module: 'notes',
      run: () => {
        window.location.hash = `#notes/${n.id}`
      },
    }))
  },
  rss: searchReading,
  collect: async (query, signal) => {
    const q = query.trim()
    if (!q) return []
    const r = await api<{ items: CollectHit[] }>(`/api/collect/items?q=${encodeURIComponent(q)}&limit=8`, { signal })
    return (r.items || []).map((it) => ({
      id: 'collect.' + it.id,
      category: '收藏',
      title: it.kind === 'text' ? (it.content || '').slice(0, 80) : it.title?.trim() || it.url || '未命名收藏',
      sub: [it.source_label, it.note].filter(Boolean).join(' · '),
      icon: Bookmark,
      module: 'collect',
      run: () => {
        window.dispatchEvent(new CustomEvent<string>('dashbord:collect-edit', { detail: it.id }))
      },
    }))
  },
}
