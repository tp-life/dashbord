import { Bookmark, CalendarDays, CheckSquare, FileText, Images } from 'lucide-react'
import { api } from '../api'
import { fmtDay, fmtTime } from '@workbench/ui/datetime'
import { openLink } from '@workbench/shell'
import type { ShellCommandSearch } from '@workbench/shell'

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

interface AssetHit {
  id: string
  kind: string
  title?: string
  filename?: string
  source_name?: string
  note?: string
}

export const FALLBACK_SEARCHES: Partial<Record<string, ShellCommandSearch>> = {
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
  rss: (query, signal) => import('@workbench-modules/rss/search').then((m) => m.searchReading(query, signal)),
  schedule: async (query, signal) => {
    const { scheduleApi } = await import('@workbench-modules/schedule/api')
    const r = await scheduleApi.search(query, signal)
    const when = (iso: string, allDay: boolean) => fmtDay(new Date(iso)) + (allDay ? '' : ' ' + fmtTime(new Date(iso)))
    return [
      ...r.events.slice(0, 5).map((o) => ({
        id: 'schedule.event.' + o.id,
        category: '日程',
        title: o.title,
        sub: [when(o.start, o.all_day), o.location].filter(Boolean).join(' · '),
        icon: CalendarDays,
        module: 'schedule',
        run: () => openLink({ module: 'schedule', tab: 'agenda', ref: o.id }),
      })),
      ...r.todos.slice(0, 5).map((t) => ({
        id: 'schedule.todo.' + t.id,
        category: '待办',
        title: t.title,
        sub: [t.done ? '已完成' : '', t.due_at ? when(t.due_at, t.all_day) : '', ...t.tags.map((x) => '#' + x)].filter(Boolean).join(' · '),
        icon: CheckSquare,
        module: 'schedule',
        run: () => openLink({ module: 'schedule', tab: 'todos', ref: 'todo:' + t.id }),
      })),
    ]
  },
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
  assets: async (query, signal) => {
    const q = query.trim()
    if (!q) return []
    const r = await api<{ items: AssetHit[] }>(`/api/assets/items?q=${encodeURIComponent(q)}&limit=8`, { signal })
    const kindLabel: Record<string, string> = { image: '图片', video: '视频', audio: '音频', file: '文件' }
    return (r.items || []).map((it) => ({
      id: 'asset.' + it.id,
      category: '素材',
      title: it.title?.trim() || it.filename || '未命名素材',
      sub: [kindLabel[it.kind] || it.kind, it.source_name, it.note].filter(Boolean).join(' · '),
      icon: Images,
      module: 'assets',
      run: () => {
        window.location.hash = `#assets/item/${it.id}`
      },
    }))
  },
}
