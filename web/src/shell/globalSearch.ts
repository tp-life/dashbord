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
  FolderOpen,
  GitBranch,
  Globe,
  GraduationCap,
  Images,
  Monitor,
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
import { openWorkspace } from '@workbench-modules/remoteaccess/api'
import type { DeviceView } from '@workbench-modules/remoteaccess/types'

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

/** 按当前访问权限读取设备，不跨账号或功能停用缓存授权结果。signal 为可选取消信号，失败返回空列表。 */
async function fetchRemoteAccessDevices(signal?: AbortSignal): Promise<DeviceView[]> {
  try {
    const res = await api<{ devices?: DeviceView[] }>('/api/remote-access/devices', { signal })
    return Array.isArray(res?.devices) ? res.devices : []
  } catch {
    return []
  }
}

function jumpRemoteAccess(deviceId: string, purpose: 'terminal' | 'desktop' | 'files') {
  openWorkspace({ deviceId, purpose })
}

export const FALLBACK_SEARCHES: Partial<Record<string, ShellCommandSearch>> = {
  global: async (query, signal) => {
    const q = query.trim()
    if (!q) return []
    const [r, raDevices] = await Promise.all([
      api<GlobalSearchResponse>(`/api/search?q=${encodeURIComponent(q)}&limit=36`, { signal }),
      fetchRemoteAccessDevices(signal),
    ])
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

    // 远程访问直达命令：无需先访问「组网」页即可从 ⌘K 按名称/别名/IP 直接发起终端、桌面或文件管理（严格遵循中转授权过滤）
    const ql = q.toLowerCase()
    const matchedDevices = raDevices
      .filter((d) => {
        if (!d.relay_authorized) return false
        const hay = `${d.display_name} ${d.host_name} ${d.alias || ''} ${d.dns_name || ''} ${d.primary_ip || ''} ${(d.ips || []).join(' ')} ${(d.tags || []).join(' ')}`.toLowerCase()
        return hay.includes(ql)
      })
      .slice(0, 6)

    // 避免与后端 /api/search 返回的同一节点 network/peer 条目重复展示。
    const coveredTargets = new Set<string>()
    for (const dev of matchedDevices) {
      if (dev.identity?.target_key) coveredTargets.add(dev.identity.target_key)
      if (dev.primary_ip) coveredTargets.add(dev.primary_ip)
    }
    const dedupedItems = items.filter((it) => {
      if (!it.id.startsWith('global.network.peer.')) return true
      const rawId = it.id.slice('global.network.peer.'.length)
      return !coveredTargets.has(rawId)
    })

    for (const dev of matchedDevices) {
      const sub = `${dev.primary_ip || dev.host_name} · ${dev.online ? '在线' : '离线'} · ${dev.os || 'unknown'}`
      dedupedItems.unshift(
        {
          id: `ra.files.${dev.id}`,
          category: '远程访问',
          title: `文件 · ${dev.display_name}`,
          sub,
          icon: FolderOpen,
          module: 'network',
          run: () => jumpRemoteAccess(dev.id, 'files'),
        },
        {
          id: `ra.desktop.${dev.id}`,
          category: '远程访问',
          title: `远程桌面 · ${dev.display_name}`,
          sub,
          icon: Monitor,
          module: 'network',
          run: () => jumpRemoteAccess(dev.id, 'desktop'),
        },
        {
          id: `ra.terminal.${dev.id}`,
          category: '远程访问',
          title: `快速终端 · ${dev.display_name}`,
          sub,
          icon: Terminal,
          module: 'network',
          run: () => jumpRemoteAccess(dev.id, 'terminal'),
        },
      )
    }

    dedupedItems.push({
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
    return dedupedItems
  },
}
