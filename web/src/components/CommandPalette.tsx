import { useEffect, useMemo, useRef, useState } from 'react'
import { Globe, KeyRound, LayoutDashboard, RefreshCw, ScrollText, Search, Server, Terminal, Zap } from 'lucide-react'
import { useEscape } from '../hooks/useEscape'
import type { Deployment, Host, Project } from '../types'

interface CommandItem {
  id: string
  category: string
  title: string
  sub?: string
  icon: any
  run: () => void
}

interface Props {
  open: boolean
  hosts: Host[]
  projects: Project[]
  deployments: Deployment[]
  onClose: () => void
  onNavigate: (tab: 'overview' | 'hosts' | 'projects' | 'deployments' | 'init' | 'cloudflare') => void
  onQuickDeploy: () => void
  onInspectAll: () => void
  onOpenTerminal: (h: Host) => void
  onOpenDeploy: (d: Deployment, autoStart?: boolean) => void
  onOpenLogs: (d: Deployment) => void
  onOpenCaddy: (d: Deployment) => void
  onOpenEnv: (d: Deployment, p?: Project) => void
}

export function CommandPalette({
  open,
  hosts,
  projects,
  deployments,
  onClose,
  onNavigate,
  onQuickDeploy,
  onInspectAll,
  onOpenTerminal,
  onOpenDeploy,
  onOpenLogs,
  onOpenCaddy,
  onOpenEnv,
}: Props) {
  const [query, setQuery] = useState('')
  const [activeIdx, setActiveIdx] = useState(0)
  const inputRef = useRef<HTMLInputElement | null>(null)

  useEscape(open, onClose)

  useEffect(() => {
    if (!open) return
    setQuery('')
    setActiveIdx(0)
    setTimeout(() => inputRef.current?.focus(), 20)
  }, [open])

  const projMap = useMemo(() => {
    const m = new Map<string, Project>()
    for (const p of projects) m.set(p.id, p)
    return m
  }, [projects])

  const items = useMemo<CommandItem[]>(() => {
    const all: CommandItem[] = [
      {
        id: 'act-quick-deploy',
        category: '快捷操作',
        title: '一键快速部署新服务',
        sub: '自动识别目录 / Docker 并绑定机器发布',
        icon: Zap,
        run: onQuickDeploy,
      },
      {
        id: 'act-inspect',
        category: '快捷操作',
        title: '全量巡检全部机器与服务状态',
        sub: '立即探测 SSH、资源占用与容器/systemd 存活',
        icon: RefreshCw,
        run: onInspectAll,
      },
      { id: 'nav-overview', category: '页面跳转', title: '前往：巡检与恢复大盘', icon: LayoutDashboard, run: () => onNavigate('overview') },
      { id: 'nav-hosts', category: '页面跳转', title: '前往：机器管理', icon: Server, run: () => onNavigate('hosts') },
      { id: 'nav-projects', category: '页面跳转', title: '前往：服务与产物库', icon: LayoutDashboard, run: () => onNavigate('projects') },
      { id: 'nav-deployments', category: '页面跳转', title: '前往：部署实例矩阵', icon: LayoutDashboard, run: () => onNavigate('deployments') },
      { id: 'nav-init', category: '页面跳转', title: '前往：新机初始化脚本', icon: LayoutDashboard, run: () => onNavigate('init') },
      { id: 'nav-cf', category: '页面跳转', title: '前往：Cloudflare DNS', icon: Globe, run: () => onNavigate('cloudflare') },
    ]

    for (const h of hosts) {
      all.push({
        id: `ssh-${h.id}`,
        category: 'Web SSH 终端',
        title: `打开终端 · ${h.name}`,
        sub: `${h.username}@${h.host}:${h.port}${h.jump_host_name ? ` (跳板: ${h.jump_host_name})` : ''}`,
        icon: Terminal,
        run: () => onOpenTerminal(h),
      })
    }

    for (const d of deployments) {
      const instLabel = `${d.project_name} @ ${d.host_name}${d.instance_name ? ` (${d.instance_name})` : ''}`
      all.push(
        {
          id: `dep-run-${d.id}`,
          category: '实例发版',
          title: `一键发版 · ${instLabel}`,
          sub: `${d.process_mode} · ${d.remote_dir}`,
          icon: Zap,
          run: () => onOpenDeploy(d, true),
        },
        {
          id: `dep-log-${d.id}`,
          category: '实例日志',
          title: `查看实时日志 · ${instLabel}`,
          sub: d.service_name,
          icon: ScrollText,
          run: () => onOpenLogs(d),
        },
        {
          id: `dep-env-${d.id}`,
          category: '环境变量',
          title: `编辑环境变量 · ${instLabel}`,
          sub: '支持一键保存并同步重启',
          icon: KeyRound,
          run: () => onOpenEnv(d, projMap.get(d.project_id)),
        },
        {
          id: `dep-caddy-${d.id}`,
          category: 'Caddy 站点',
          title: `Caddy 反代编排 · ${instLabel}`,
          sub: d.caddy_config?.listen_addr || '未启用',
          icon: Globe,
          run: () => onOpenCaddy(d),
        },
      )
    }
    return all
  }, [deployments, hosts, onInspectAll, onNavigate, onOpenCaddy, onOpenDeploy, onOpenEnv, onOpenLogs, onOpenTerminal, onQuickDeploy, projMap])

  const filtered = useMemo(() => {
    const q = query.trim().toLowerCase()
    if (!q) return items.slice(0, 18)
    return items
      .filter(
        (it) =>
          it.title.toLowerCase().includes(q) ||
          it.category.toLowerCase().includes(q) ||
          (it.sub && it.sub.toLowerCase().includes(q)),
      )
      .slice(0, 24)
  }, [items, query])

  useEffect(() => {
    setActiveIdx(0)
  }, [query])

  if (!open) return null

  const onKeyDown = (e: React.KeyboardEvent) => {
    if (e.key === 'ArrowDown') {
      e.preventDefault()
      setActiveIdx((i) => (filtered.length === 0 ? 0 : (i + 1) % filtered.length))
    } else if (e.key === 'ArrowUp') {
      e.preventDefault()
      setActiveIdx((i) => (filtered.length === 0 ? 0 : (i - 1 + filtered.length) % filtered.length))
    } else if (e.key === 'Enter' && filtered[activeIdx]) {
      e.preventDefault()
      const chosen = filtered[activeIdx]
      onClose()
      chosen.run()
    }
  }

  return (
    <div
      onClick={onClose}
      className="fixed inset-0 z-[65] flex items-start justify-center bg-black/70 px-4 pt-[12vh] backdrop-blur-sm"
    >
      <div
        onClick={(e) => e.stopPropagation()}
        onKeyDown={onKeyDown}
        className="flex max-h-[68vh] w-full max-w-xl flex-col overflow-hidden rounded-2xl border border-slate-700 bg-slate-900 shadow-2xl"
      >
        <div className="flex items-center gap-2.5 border-b border-slate-800 px-4 py-3">
          <Search className="h-4 w-4 shrink-0 text-indigo-400" />
          <input
            ref={inputRef}
            value={query}
            onChange={(e) => setQuery(e.target.value)}
            placeholder="搜索机器终端、服务发版、实时日志、环境变量、页面跳转..."
            className="flex-1 bg-transparent text-sm text-slate-100 placeholder:text-slate-500 focus:outline-none"
          />
          <kbd className="rounded border border-slate-700 bg-slate-800 px-1.5 py-0.5 font-mono text-[10px] text-slate-400">
            ESC
          </kbd>
        </div>

        <div className="min-h-0 flex-1 overflow-y-auto p-2">
          {filtered.length === 0 ? (
            <div className="py-10 text-center text-xs text-slate-500">没有匹配的快捷指令</div>
          ) : (
            filtered.map((it, idx) => {
              const Icon = it.icon
              const active = idx === activeIdx
              return (
                <button
                  key={it.id}
                  type="button"
                  onMouseEnter={() => setActiveIdx(idx)}
                  onClick={() => {
                    onClose()
                    it.run()
                  }}
                  className={`flex w-full items-center justify-between gap-3 rounded-lg px-3 py-2 text-left text-xs transition ${
                    active ? 'bg-indigo-600/25 text-indigo-100' : 'text-slate-300 hover:bg-slate-800/70'
                  }`}
                >
                  <div className="flex min-w-0 items-center gap-2.5">
                    <Icon className={`h-4 w-4 shrink-0 ${active ? 'text-indigo-300' : 'text-slate-400'}`} />
                    <div className="min-w-0">
                      <div className="truncate font-medium">{it.title}</div>
                      {it.sub && <div className="truncate font-mono text-[10px] text-slate-500">{it.sub}</div>}
                    </div>
                  </div>
                  <span className="shrink-0 rounded bg-slate-800 px-1.5 py-0.5 text-[10px] text-slate-400">{it.category}</span>
                </button>
              )
            })
          )}
        </div>
      </div>
    </div>
  )
}
