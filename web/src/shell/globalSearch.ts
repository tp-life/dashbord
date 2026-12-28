import {
  AlertTriangle,
  Bookmark,
  BookOpen,
  CalendarDays,
  CheckSquare,
  Code2,
  FileText,
  Flame,
  FolderKanban,
  GitBranch,
  Globe,
  GraduationCap,
  Images,
  Network,
  Rss,
  Server,
  Sparkles,
  Terminal,
  TrendingUp,
  Wrench,
} from 'lucide-react'
import type { LucideIcon } from 'lucide-react'
import { api } from '../api'
import { openLink, type UiLink } from '@workbench/shell'
import type { ShellCommandSearch } from '@workbench/shell'

/**
 * Unified ⌘K backend search provider (GET /api/search).
 * Fans out concurrently in Go across all 18 enabled modules (with per-module timeout isolation),
 * supporting @module aliases (e.g. @proj, @book, @gh, @warn) and #tag filters in one HTTP request.
 */

interface GlobalSearchHit {
  entity: {
    module: string
    type: string
    id: string
  }
  category: string
  title: string
  subtitle?: string
  tags?: string[]
  score: number
  updated_at?: string
  locked?: boolean
  link: UiLink
}

interface GlobalSearchResponse {
  query: string
  term: string
  hits: GlobalSearchHit[]
  timed_out_modules?: string[]
}

const MODULE_ICONS: Record<string, LucideIcon> = {
  notes: FileText,
  schedule: CalendarDays,
  projects: FolderKanban,
  rss: Rss,
  books: BookOpen,
  collect: Bookmark,
  assets: Images,
  codelab: Code2,
  practice: GraduationCap,
  github: GitBranch,
  market: TrendingUp,
  hot: Flame,
  warnings: AlertTriangle,
  deploy: Server,
  frp: Globe,
  devtools: Wrench,
  local: Terminal,
  network: Network,
}

function iconForHit(hit: GlobalSearchHit): LucideIcon {
  if (hit.entity.module === 'schedule' && hit.entity.type === 'todo') return CheckSquare
  return MODULE_ICONS[hit.entity.module] || FileText
}

export const FALLBACK_SEARCHES: Partial<Record<string, ShellCommandSearch>> = {
  global: async (query, signal) => {
    const q = query.trim()
    if (!q) return []
    const r = await api<GlobalSearchResponse>(`/api/search?q=${encodeURIComponent(q)}&limit=36`, { signal })
    const items = (r.hits || []).map((hit) => {
      const tagStr = (hit.tags || []).slice(0, 3).map((t) => `#${t}`).join(' ')
      const sub = [hit.subtitle, tagStr].filter(Boolean).join(' · ')
      return {
        id: `global.${hit.entity.module}.${hit.entity.type}.${hit.entity.id}`,
        category: hit.category || hit.entity.module,
        title: hit.title?.trim() || '未命名',
        sub: hit.locked ? '🔒 已加密' : sub || undefined,
        icon: iconForHit(hit),
        module: hit.entity.module,
        run: () => {
          if (hit.entity.module === 'collect' && hit.entity.type === 'item') {
            window.dispatchEvent(new CustomEvent<string>('dashbord:collect-edit', { detail: hit.entity.id }))
            return
          }
          openLink(hit.link)
        },
      }
    })
    items.push({
      id: `global.copilot.ask`,
      category: '副驾驶',
      title: `问全域知识副驾驶：「${q}」`,
      sub: '跨 18 个模块只读检索并综合分析 (⌘J)',
      icon: Sparkles,
      module: 'copilot',
      run: () => {
        window.dispatchEvent(new CustomEvent<string>('dashbord:copilot-ask', { detail: q }))
      },
    })
    return items
  },
}
