import { createContext, useContext, useEffect, useState, type ReactNode } from 'react'
import {
  HardDrive,
  LayoutGrid,
  Loader2,
  Lock,
  PanelLeftClose,
  PanelLeftOpen,
  Plus,
  Rocket,
  Search,
  Settings,
  ShieldCheck,
} from 'lucide-react'
import { api } from '../api'
import { useShell, type ModuleId } from './context'
import { useLive, type Tone } from './live'
import { CONNECTOR_MODULES, FALLBACK_CONNECTOR } from '../modules/registry'
import { NotificationBell, TaskTray } from '../workbench/TaskTray'

/*
 * Workbench shell chrome: a flat sidebar listing every module (the active one expanded with its
 * own pages), a top bar (breadcrumb, search, panel settings, lock) and the content area.
 * Modules render <ShellLayout> while active and pass their page nav; the chrome is shared.
 * New markup here uses the semantic tokens (canvas / surface / ink / muted / hairline / tone-*).
 */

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

export interface SwitcherMeta {
  id: ModuleId
  label: string
  sub: string
  icon: any
  /** Connector health (ok | error | unknown). */
  state?: string
}

export const HOME_MODULE: SwitcherMeta = { id: 'home', label: '工作台', sub: '总览', icon: LayoutGrid }

const BUILTIN_META: SwitcherMeta[] = [
  { id: 'deploy', label: '远程部署', sub: '无 Agent 部署运维', icon: Rocket },
  { id: 'local', label: '本机服务', sub: '本机服务与进程管理', icon: HardDrive },
]

/** Builtin modules plus enabled connector modules, in sidebar order (home excluded). */
export function useSwitcherModules(): SwitcherMeta[] {
  const { connectors } = useShell()
  const extra = connectors
    .filter((c) => c.enabled)
    .map((c) => {
      const def = CONNECTOR_MODULES[c.id] || FALLBACK_CONNECTOR
      return { id: c.id, label: c.title, sub: def.sub, icon: def.icon, state: c.state }
    })
  return [...BUILTIN_META, ...extra]
}

/** Label of the module's current page, published by <SidebarNav> for the breadcrumb. */
const CrumbContext = createContext<((label: string) => void) | null>(null)

const HEALTH_DOT: Record<string, string> = {
  ok: 'bg-tone-ok',
  error: 'bg-tone-error',
  unknown: 'bg-tone-warn',
}

const ALERT_BADGE: Partial<Record<Tone, string>> = {
  error: 'bg-tone-error-soft text-tone-error',
  warn: 'bg-tone-warn-soft text-tone-warn',
}

/** Sidebar row of one module (the active one also renders its pages below). */
function ModuleRow({ meta, active, children }: { meta: SwitcherMeta; active: boolean; children?: ReactNode }) {
  const { setModule, sidebarCollapsed } = useShell()
  const { summary } = useLive()
  const sum = summary?.summaries.find((s) => s.module_id === meta.id)
  const alerts = sum?.alerts.length || 0
  const badgeTone = sum?.state === 'error' ? 'error' : 'warn'
  const Icon = meta.icon
  return (
    <div className={active && !sidebarCollapsed ? 'rounded-lg bg-surface-strong/60 pb-1' : ''}>
      <button
        type="button"
        onClick={() => setModule(meta.id)}
        title={sidebarCollapsed ? meta.label : meta.sub}
        aria-current={active ? 'page' : undefined}
        className={`relative flex h-9 w-full items-center gap-2.5 rounded-lg text-sm transition ${
          sidebarCollapsed ? 'justify-center px-0' : 'px-2.5'
        } ${active ? 'font-semibold text-ink' : 'font-medium text-body hover:bg-surface-strong hover:text-ink'} ${
          active && sidebarCollapsed ? 'bg-surface-strong' : ''
        }`}
      >
        <Icon className={`h-4 w-4 shrink-0 ${active ? 'text-ink' : 'text-muted'}`} />
        {!sidebarCollapsed && <span className="min-w-0 flex-1 truncate text-left">{meta.label}</span>}
        {!sidebarCollapsed && alerts > 0 && (
          <span className={`shrink-0 rounded-full px-1.5 font-mono text-[11px] tabular-nums ${ALERT_BADGE[badgeTone]}`} title={`${alerts} 项需要关注`}>
            {alerts}
          </span>
        )}
        {meta.state && (
          <span
            className={`h-2 w-2 shrink-0 rounded-full ${HEALTH_DOT[meta.state] || 'bg-tone-muted'} ${sidebarCollapsed ? 'absolute right-2 top-1.5' : ''}`}
            title={meta.state === 'ok' ? '已连接' : meta.state === 'error' ? '连接失败' : '检测中'}
          />
        )}
        {sidebarCollapsed && !meta.state && alerts > 0 && (
          <span className={`absolute right-2 top-1.5 h-2 w-2 rounded-full ${badgeTone === 'error' ? 'bg-tone-error' : 'bg-tone-warn'}`} />
        )}
      </button>
      {active && children}
    </div>
  )
}

/** Page navigation of the active module (rendered inside its sidebar row). */
export function SidebarNav<T extends string>({ items, active, onSelect }: { items: NavItem<T>[]; active: T; onSelect: (id: T) => void }) {
  const { sidebarCollapsed } = useShell()
  const setCrumb = useContext(CrumbContext)
  const activeLabel = items.find((i) => i.id === active)?.label || ''
  useEffect(() => {
    setCrumb?.(activeLabel)
  }, [activeLabel, setCrumb])

  return (
    <nav className={`space-y-0.5 ${sidebarCollapsed ? 'mt-1 border-t border-hairline pt-1' : 'px-1.5'}`}>
      {items.map((item, i) => {
        const Icon = item.icon
        const isActive = active === item.id
        const heading = item.section && item.section !== items[i - 1]?.section
        return (
          <div key={item.id}>
            {heading &&
              (sidebarCollapsed ? (
                <div className="mx-3 my-1.5 border-t border-hairline" />
              ) : (
                <div className="px-2.5 pb-1 pt-2.5 text-[11px] font-medium uppercase tracking-wide text-muted-soft">{item.section}</div>
              ))}
            <button
              type="button"
              onClick={() => onSelect(item.id)}
              title={sidebarCollapsed ? item.label : undefined}
              className={`flex h-8 w-full items-center ${
                sidebarCollapsed ? 'justify-center px-0' : 'justify-between pl-[34px] pr-2.5'
              } gap-2 rounded-md text-[13px] transition ${
                isActive ? 'bg-canvas font-semibold text-ink shadow-sm' : 'text-body hover:bg-canvas/70 hover:text-ink'
              }`}
            >
              <span className="flex min-w-0 items-center gap-2">
                {sidebarCollapsed ? <Icon className="h-4 w-4 shrink-0" /> : <Icon className={`h-3.5 w-3.5 shrink-0 ${isActive ? 'text-ink' : 'text-muted'}`} />}
                {!sidebarCollapsed && <span className="truncate">{item.label}</span>}
              </span>
              {!sidebarCollapsed &&
                (item.pulse && item.badge ? (
                  <span className="inline-flex shrink-0 items-center gap-1 rounded-full bg-tone-info-soft px-1.5 font-mono text-[11px] text-tone-info">
                    <Loader2 className="h-2.5 w-2.5 animate-spin" />
                    {item.badge}
                  </span>
                ) : item.badge !== undefined && item.badge > 0 ? (
                  <span
                    className={`shrink-0 rounded-full px-1.5 font-mono text-[11px] tabular-nums ${
                      item.alert ? 'bg-tone-error-soft text-tone-error' : 'text-muted'
                    }`}
                  >
                    {item.badge}
                  </span>
                ) : item.dot ? (
                  <span className="h-1.5 w-1.5 shrink-0 rounded-full bg-tone-ok" title="已配置" />
                ) : null)}
            </button>
          </div>
        )
      })}
    </nav>
  )
}

function TopBar({ crumb, extra }: { crumb: string; extra?: ReactNode }) {
  const { module, openPalette, openPanelSettings, authStatus, refreshAuth, notify } = useShell()
  const all = [HOME_MODULE, ...useSwitcherModules()]
  const meta = all.find((m) => m.id === module) || HOME_MODULE
  const lock = async () => {
    try {
      await api('/api/auth/logout', { method: 'POST' })
    } catch (e: any) {
      notify(`锁定失败：${e.message}`, true)
    }
    refreshAuth()
  }
  const iconBtn = 'inline-flex h-8 w-8 items-center justify-center rounded-lg text-muted transition hover:bg-surface-strong hover:text-ink'
  return (
    <header className="flex h-14 shrink-0 items-center justify-between gap-4 border-b border-hairline bg-canvas px-6 lg:px-10">
      <nav aria-label="位置" className="flex min-w-0 items-center gap-1.5 text-sm">
        <span className={`truncate ${crumb ? 'text-muted' : 'font-semibold text-ink'}`}>{meta.label}</span>
        {crumb && (
          <>
            <span className="text-muted-soft">/</span>
            <span className="truncate font-semibold text-ink">{crumb}</span>
          </>
        )}
      </nav>
      <div className="flex shrink-0 items-center gap-1.5">
        <button
          type="button"
          onClick={openPalette}
          title="快捷搜索与跳转 (⌘K)"
          className="flex h-8 w-56 items-center justify-between gap-2 rounded-lg border border-hairline bg-surface px-2.5 text-[13px] text-muted transition hover:border-muted-soft hover:text-body max-md:w-8 max-md:justify-center max-md:px-0"
        >
          <span className="flex items-center gap-2 truncate">
            <Search className="h-3.5 w-3.5 shrink-0" />
            <span className="max-md:hidden">搜索 / 跳转…</span>
          </span>
          <kbd className="rounded border border-hairline bg-canvas px-1.5 font-mono text-[11px] max-md:hidden">⌘K</kbd>
        </button>
        {extra}
        <TaskTray />
        <NotificationBell />
        <button type="button" onClick={openPanelSettings} title="面板设置：访问口令与后台巡检" className={iconBtn}>
          <Settings className="h-4 w-4" />
        </button>
        {authStatus?.password_enabled && (
          <button type="button" onClick={lock} title="锁定面板（退出登录）" className={iconBtn}>
            <Lock className="h-4 w-4" />
          </button>
        )}
      </div>
    </header>
  )
}

interface LayoutProps {
  /** Primary call-to-action button(s) of the module, shown under its sidebar row. */
  actions?: ReactNode
  /** The module's page navigation (<SidebarNav>). */
  nav?: ReactNode
  /** Extra sidebar content above the footer (e.g. background task indicators). */
  sidebarExtra?: ReactNode
  footer?: ReactNode
  /** Extra top bar controls (left of the panel settings button). */
  topbarExtra?: ReactNode
  children: ReactNode
}

export function ShellLayout({ actions, nav, sidebarExtra, footer, topbarExtra, children }: LayoutProps) {
  const { module, sidebarCollapsed, toggleSidebar, openConnectors } = useShell()
  const modules = useSwitcherModules()
  const [crumb, setCrumb] = useState('')

  return (
    <CrumbContext.Provider value={setCrumb}>
      <div className="flex h-screen w-screen overflow-hidden bg-canvas text-ink">
        <aside
          className={`flex h-full shrink-0 flex-col border-r border-hairline bg-surface transition-[width] duration-200 ${
            sidebarCollapsed ? 'w-16' : 'w-60'
          }`}
        >
          <div className={`flex h-14 shrink-0 items-center border-b border-hairline ${sidebarCollapsed ? 'justify-center' : 'justify-between px-4'}`}>
            {!sidebarCollapsed && (
              <div className="flex min-w-0 items-center gap-2">
                <div className="flex h-6 w-6 items-center justify-center rounded-md bg-primary text-[12px] font-bold text-on-primary">D</div>
                <span className="truncate font-display text-[15px] font-semibold tracking-tight">Dashbord</span>
              </div>
            )}
            <button
              type="button"
              onClick={toggleSidebar}
              title={sidebarCollapsed ? '展开侧边栏' : '收起侧边栏（适合分屏小窗口）'}
              className="inline-flex h-7 w-7 shrink-0 items-center justify-center rounded-lg text-muted hover:bg-surface-strong hover:text-ink"
            >
              {sidebarCollapsed ? <PanelLeftOpen className="h-4 w-4" /> : <PanelLeftClose className="h-4 w-4" />}
            </button>
          </div>

          <div className="min-h-0 flex-1 space-y-0.5 overflow-y-auto p-2">
            <ModuleRow meta={HOME_MODULE} active={module === 'home'} />
            <div className="my-1.5 border-t border-hairline" />
            {modules.map((m) => (
              <ModuleRow key={m.id} meta={m} active={module === m.id}>
                {actions && <div className={sidebarCollapsed ? 'mt-1' : 'px-1.5 pb-1.5 pt-0.5'}>{actions}</div>}
                {nav}
              </ModuleRow>
            ))}
            <button
              type="button"
              onClick={() => openConnectors()}
              title="接入外部工具（proxyd、Tailscale 等）"
              className={`mt-1 flex h-9 w-full items-center gap-2.5 rounded-lg text-[13px] text-muted transition hover:bg-surface-strong hover:text-ink ${
                sidebarCollapsed ? 'justify-center' : 'px-2.5'
              }`}
            >
              <Plus className="h-4 w-4 shrink-0" />
              {!sidebarCollapsed && <span>接入外部工具</span>}
            </button>
          </div>

          {sidebarExtra}
          {footer && <div className="shrink-0 border-t border-hairline px-3 py-2.5 text-[12px] text-muted">{footer}</div>}
        </aside>

        <div className="flex min-w-0 flex-1 flex-col">
          <TopBar crumb={module === 'home' ? '' : crumb} extra={topbarExtra} />
          <main className="min-h-0 flex-1 overflow-y-auto bg-canvas px-6 py-8 lg:px-10">
            <div className="mx-auto w-full max-w-7xl pb-10">{children}</div>
          </main>
        </div>
      </div>
    </CrumbContext.Provider>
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
      } rounded-lg px-1.5 py-1 text-left transition hover:bg-surface-strong hover:text-body`}
    >
      <span className="flex min-w-0 items-center gap-1.5">
        <ShieldCheck className={`h-3.5 w-3.5 shrink-0 ${authStatus?.auth_required ? 'text-tone-ok' : 'text-muted'}`} />
        {!sidebarCollapsed && <span className="truncate">{label}</span>}
      </span>
      {!sidebarCollapsed && extra}
    </button>
  )
}
