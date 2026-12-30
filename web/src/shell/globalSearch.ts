/** 宿主组合全域检索与可选远程命令，业务数据只经授权投影访问。 */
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
import type { ShellCommand, ShellCommandSearch } from '@workbench/shell'

/** 聚合端仅依赖内核命令和稳定标识，不接收远程设备档案、连接配置或私有类型。 */
type RemoteCommandsV1 = (query: string, signal: AbortSignal) => Promise<{ commands: ShellCommand[], covered: string[] }>

/** 全域检索的最小导航消息，由宿主按来源重建链接。 */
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
  failed_modules?: string[]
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

/** 接收 hit（GlobalSearchHit），返回对应的图标，未知来源使用默认图标，无异常。 */
function iconForHit(hit: GlobalSearchHit): LucideIcon {
  if (hit.entity.module === 'schedule' && hit.entity.type === 'todo') return CheckSquare
  return MODULE_ICONS[hit.entity.module] || FileText
}

/**
 * 接收 remote（可选 RemoteCommandsV1 插槽），返回宿主的命令检索表，无装配错误。
 * 缺少来源时保留普通检索与网络节点，不能绕过模块直接读取远程设备接口。
 */
export function createFallbackSearches(remote?: RemoteCommandsV1): Partial<Record<string, ShellCommandSearch>> {
  /** 接收 query（string）和 signal（AbortSignal），返回异步命令列表。聚合接口失败交由命令面板处理。 */
  const global: ShellCommandSearch = async (query, signal) => {
    const q = query.trim()
    if (!q) return []
    const [r, extra] = await Promise.all([
      api<GlobalSearchResponse>(`/api/search?q=${encodeURIComponent(q)}&limit=36`, { signal }),
      remote?.(q, signal).catch(() => undefined),
    ])
    if (signal.aborted) return []
    // hit（GlobalSearchHit）只包含已授权的显示字段与导航目标，返回标准命令，不预取业务详情。
    const items: ShellCommand[] = (r.hits || []).map((hit) => {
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

    // 只有插槽已经贡献动作的设备才需要隐藏重复的通用网络命令。
    const coveredTargets = new Set(extra?.covered || [])
    const dedupedItems = items.filter((it) => {
      if (!it.id.startsWith('global.network.peer.')) return true
      const rawId = it.id.slice('global.network.peer.'.length)
      return !coveredTargets.has(rawId)
    })

    if (extra) dedupedItems.unshift(...extra.commands)
    // 命令面板只有可执行项，将部分结果提示附在已有操作下，避免制造无动作的占位命令。
    const incomplete = [...(r.timed_out_modules || []), ...(r.failed_modules || [])]
    dedupedItems.push({
      id: `global.copilot.ask`,
      category: '副驾驶',
      title: `问全域知识副驾驶：「${q}」`,
      sub: incomplete.length ? `部分来源暂不可用（${incomplete.join('、')}）` : '跨模块只读检索并综合分析 (⌘J)',
      icon: Sparkles,
      module: 'copilot',
      run: () => {
        window.dispatchEvent(new CustomEvent<string>('dashbord:copilot-ask', { detail: q }))
      },
    })
    return dedupedItems
  }
  return { global }
}
