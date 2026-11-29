import type { ReactNode } from 'react'
import { ChevronDown, HardDrive, Loader2, PanelLeftClose, PanelLeftOpen, Plug, Rocket, Search, ShieldCheck } from 'lucide-react'
import { useEffect, useRef, useState } from 'react'
import { useShell, type ModuleId } from './context'
import { CONNECTOR_MODULES, FALLBACK_CONNECTOR } from '../modules/registry'

export interface NavItem<T extends string = string> {
  id: T
  label: string
  icon: any
  badge?: number
  /** Show the badge in an alert colour when > 0. */
  alert?: boolean
  pulse?: boolean
  dot?: boolean
  /** Optional group heading; shown above the first item of each section. */
  section?: string
}

interface SwitcherMeta {
  id: ModuleId
  label: string
  sub: string
  icon: any
  color: string
  state?: string
}

const BUILTIN_META: SwitcherMeta[] = [
  { id: 'deploy', label: '远程部署', sub: '无 Agent 部署运维', icon: Rocket, color: 'bg-indigo-600 shadow-indigo-600/30' },
  { id: 'local', label: '本机服务', sub: '本机服务与进程管理', icon: HardDrive, color: 'bg-teal-600 shadow-teal-600/30' },
]

const STATE_DOT: Record<string, string> = {
  ok: 'bg-emerald-400',
  error: 'bg-rose-500',
  unknown: 'bg-amber-400',
}

/** Builtin modules plus enabled connector modules, in switcher order. */
export function useSwitcherModules(): SwitcherMeta[] {
  const { connectors } = useShell()
  const extra = connectors
    .filter((c) => c.enabled)
    .map((c) => {
      const def = CONNECTOR_MODULES[c.id] || FALLBACK_CONNECTOR
      return { id: c.id, label: c.title, sub: def.sub, icon: def.icon, color: def.color, state: c.state }
    })
  return [...BUILTIN_META, ...extra]
}

function ModuleSwitcher() {
  const { module, setModule, sidebarCollapsed, openConnectors } = useShell()
  const [open, setOpen] = useState(false)
  const ref = useRef<HTMLDivElement | null>(null)
  const list = useSwitcherModules()
  const meta = list.find((m) => m.id === module) || BUILTIN_META[0]
  const Icon = meta.icon

  useEffect(() => {
    if (!open) return
    const onDoc = (e: MouseEvent) => {
      if (ref.current && !ref.current.contains(e.target as Node)) setOpen(false)
    }
    document.addEventListener('mousedown', onDoc)
    return () => document.removeEventListener('mousedown', onDoc)
  }, [open])

  return (
    <div ref={ref} className="relative min-w-0 flex-1">
      <button
        type="button"
        onClick={() => setOpen((v) => !v)}
        title="切换模块"
        className="flex w-full min-w-0 items-center gap-2.5 rounded-lg p-0.5 text-left transition hover:bg-slate-800/60"
      >
        <div className={`flex h-8 w-8 shrink-0 items-center justify-center rounded-lg shadow-md ${meta.color}`}>
          <Icon className="h-4 w-4 text-white" />
        </div>
        {!sidebarCollapsed && (
          <>
            <div className="min-w-0 flex-1">
              <div className="truncate text-sm font-bold tracking-tight text-white">{meta.label}</div>
              <div className="truncate text-[10px] text-slate-400">Dashbord · {meta.sub}</div>
            </div>
            <ChevronDown className={`h-3.5 w-3.5 shrink-0 text-slate-500 transition ${open ? 'rotate-180' : ''}`} />
          </>
        )}
      </button>
      {open && (
        <div className="absolute left-0 top-full z-50 mt-1.5 w-60 overflow-hidden rounded-xl border border-slate-700 bg-slate-900 p-1 shadow-2xl">
          {list.map((m) => {
            const MIcon = m.icon
            return (
              <button
                key={m.id}
                type="button"
                onClick={() => {
                  setModule(m.id)
                  setOpen(false)
                }}
                className={`flex w-full items-center gap-2.5 rounded-lg px-2.5 py-2 text-left text-xs transition ${
                  m.id === module ? 'bg-slate-800 text-white' : 'text-slate-300 hover:bg-slate-800/70'
                }`}
              >
                <div className={`flex h-7 w-7 items-center justify-center rounded-md ${m.color}`}>
                  <MIcon className="h-3.5 w-3.5 text-white" />
                </div>
                <div className="min-w-0 flex-1">
                  <div className="truncate font-semibold">{m.label}</div>
                  <div className="truncate text-[10px] text-slate-500">{m.sub}</div>
                </div>
                {m.state && <span className={`h-2 w-2 shrink-0 rounded-full ${STATE_DOT[m.state] || 'bg-slate-500'}`} title={m.state} />}
              </button>
            )
          })}
          <div className="my-1 border-t border-slate-800" />
          <button
            type="button"
            onClick={() => {
              openConnectors()
              setOpen(false)
            }}
            className="flex w-full items-center gap-2.5 rounded-lg px-2.5 py-2 text-left text-xs text-slate-400 transition hover:bg-slate-800/70 hover:text-slate-200"
          >
            <div className="flex h-7 w-7 items-center justify-center rounded-md border border-dashed border-slate-600">
              <Plug className="h-3.5 w-3.5" />
            </div>
            <div>
              <div className="font-semibold">外部工具…</div>
              <div className="text-[10px] text-slate-500">接入 proxyd、Tailscale 等</div>
            </div>
          </button>
        </div>
      )}
    </div>
  )
}

export function SidebarNav<T extends string>({ items, active, onSelect }: { items: NavItem<T>[]; active: T; onSelect: (id: T) => void }) {
  const { sidebarCollapsed } = useShell()
  return (
    <nav className="min-h-0 flex-1 space-y-1 overflow-y-auto p-2.5">
      {items.map((item, i) => {
        const Icon = item.icon
        const isActive = active === item.id
        const heading = item.section && item.section !== items[i - 1]?.section
        return (
          <div key={item.id}>
            {heading &&
              (sidebarCollapsed ? (
                <div className="mx-2 my-2 border-t border-slate-800" />
              ) : (
                <div className="px-3 pb-1 pt-3 text-[10px] font-semibold tracking-wider text-slate-600">{item.section}</div>
              ))}
          <button
            onClick={() => onSelect(item.id)}
            title={sidebarCollapsed ? item.label : undefined}
            className={`flex h-9 w-full items-center ${
              sidebarCollapsed ? 'justify-center px-0' : 'justify-between px-3'
            } gap-2 rounded-lg text-xs font-medium transition ${
              isActive
                ? 'bg-indigo-600/20 text-indigo-300 ring-1 ring-inset ring-indigo-500/30'
                : 'text-slate-400 hover:bg-slate-800/70 hover:text-slate-200'
            }`}
          >
            <span className="flex min-w-0 items-center gap-2.5">
              <Icon className="h-4 w-4 shrink-0" />
              {!sidebarCollapsed && <span className="truncate">{item.label}</span>}
            </span>
            {!sidebarCollapsed &&
              (item.pulse && item.badge ? (
                <span className="inline-flex shrink-0 items-center gap-1 rounded-full bg-indigo-500/25 px-1.5 py-0.5 font-mono text-[10px] text-indigo-200">
                  <Loader2 className="h-2.5 w-2.5 animate-spin" />
                  {item.badge}
                </span>
              ) : item.badge !== undefined && item.badge > 0 ? (
                <span
                  className={`shrink-0 rounded-full px-1.5 py-0.5 font-mono text-[10px] tabular-nums ${
                    item.alert ? 'bg-rose-500/25 text-rose-300' : 'bg-slate-800 text-slate-400'
                  }`}
                >
                  {item.badge}
                </span>
              ) : item.dot ? (
                <span className="h-2 w-2 shrink-0 rounded-full bg-emerald-400" title="已配置" />
              ) : null)}
          </button>
          </div>
        )
      })}
    </nav>
  )
}

interface LayoutProps {
  /** Primary call-to-action button(s) under the module header. */
  actions?: ReactNode
  nav: ReactNode
  /** Extra sidebar content above the footer (e.g. background task indicators). */
  sidebarExtra?: ReactNode
  footer?: ReactNode
  children: ReactNode
}

export function ShellLayout({ actions, nav, sidebarExtra, footer, children }: LayoutProps) {
  const { sidebarCollapsed, toggleSidebar, openPalette } = useShell()
  return (
    <div className="flex h-screen w-screen overflow-hidden bg-slate-950 text-slate-100">
      <aside
        className={`flex h-full shrink-0 flex-col border-r border-slate-800/80 bg-slate-900/70 transition-all duration-200 ${
          sidebarCollapsed ? 'w-16' : 'w-60'
        }`}
      >
        <div className="flex shrink-0 items-center justify-between gap-2 border-b border-slate-800/80 px-3.5 py-4">
          <ModuleSwitcher />
          <button
            type="button"
            onClick={toggleSidebar}
            title={sidebarCollapsed ? '展开侧边栏' : '收起侧边栏（适合分屏小窗口）'}
            className="inline-flex h-7 w-7 shrink-0 items-center justify-center rounded-lg text-slate-400 hover:bg-slate-800 hover:text-slate-200"
          >
            {sidebarCollapsed ? <PanelLeftOpen className="h-4 w-4" /> : <PanelLeftClose className="h-4 w-4" />}
          </button>
        </div>

        <div className="shrink-0 space-y-2 px-2.5 pt-3">
          {actions}
          <button
            type="button"
            onClick={openPalette}
            title="全局快捷命令面板 (⌘K)"
            className="flex h-8 w-full items-center justify-between gap-2 rounded-lg border border-slate-800 bg-slate-950/70 px-2.5 text-[11px] text-slate-400 transition hover:border-slate-700 hover:text-slate-200"
          >
            <span className="flex items-center gap-2 truncate">
              <Search className="h-3.5 w-3.5 shrink-0 text-slate-500" />
              {!sidebarCollapsed && <span>快捷搜索 / 跳转...</span>}
            </span>
            {!sidebarCollapsed && (
              <kbd className="rounded border border-slate-800 bg-slate-900 px-1 font-mono text-[10px] text-slate-500">⌘K</kbd>
            )}
          </button>
        </div>

        {nav}
        {sidebarExtra}
        {footer && <div className="shrink-0 border-t border-slate-800/80 px-3 py-2.5 text-[11px] text-slate-500">{footer}</div>}
      </aside>

      <main className="min-w-0 flex-1 overflow-y-auto px-6 py-6 lg:px-8">
        <div className="mx-auto w-full max-w-7xl pb-10">{children}</div>
      </main>
    </div>
  )
}

/** Sidebar footer button opening the panel lock / auto-inspection settings. */
export function PanelSettingsFooter({ label, extra }: { label: string; extra?: ReactNode }) {
  const { sidebarCollapsed, openPanelSettings, authStatus } = useShell()
  return (
    <button
      type="button"
      onClick={openPanelSettings}
      title="面板访问口令锁与后台定时巡检设置"
      className={`flex w-full items-center ${
        sidebarCollapsed ? 'justify-center' : 'justify-between'
      } rounded-lg px-1.5 py-1 text-left transition hover:bg-slate-800/70 hover:text-slate-300`}
    >
      <span className="flex min-w-0 items-center gap-1.5">
        <ShieldCheck className={`h-3.5 w-3.5 shrink-0 ${authStatus?.auth_required ? 'text-emerald-400' : 'text-slate-400'}`} />
        {!sidebarCollapsed && <span className="truncate">{label}</span>}
      </span>
      {!sidebarCollapsed && extra}
    </button>
  )
}
