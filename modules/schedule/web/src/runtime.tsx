import React, { createContext, useCallback, useContext, useEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import { ChevronUp } from 'lucide-react'
import type { RouteTarget, ToastActionButton, WorkbenchLiveEvent, WorkbenchModuleContext } from '@workbench/sdk'
import { ModuleSidebarLayout, SidebarNav as WbSidebarNav, type SidebarNavItem } from '@workbench/shell'

export type NavItem<T extends string = string> = SidebarNavItem<T>

/**
 * Host-provided layout chrome. A host with its own shell (flagship Dashbord portals module nav, footer
 * and page content into fixed shell slots) must register its components here, otherwise the generic
 * `ModuleSidebarLayout` renders outside that host's visible stage and the page looks empty.
 */
export interface ScheduleLayoutOverrides {
  ShellLayout?: React.ComponentType<any>
  SidebarNav?: React.ComponentType<any>
  ModuleFooterSettings?: React.ComponentType<any>
}

let layoutOverrides: ScheduleLayoutOverrides = {}

export function configureScheduleLayout(o: ScheduleLayoutOverrides) {
  layoutOverrides = { ...layoutOverrides, ...o }
}

export function SidebarNav<T extends string = string>(props: { items: NavItem<T>[]; active: T; onSelect: (id: T) => void }) {
  const Host = layoutOverrides.SidebarNav
  if (Host) return <Host {...props} />
  return <WbSidebarNav {...props} />
}

export type UiLink = RouteTarget

export interface ActivityItem {
  seq?: number
  type: string
  title: string
  detail?: string
  link?: UiLink
}

export interface LiveStreamMessage extends WorkbenchLiveEvent {
  activity?: ActivityItem
}

export const OPEN_REF_EVENT = 'workbench:schedule:open-ref'

export interface NotifyOptions {
  link?: UiLink
  actionLabel?: string
  onClick?: () => void
  duration?: number
  buttons?: ToastActionButton[]
}

export type NotifyFn = (msg: string, errOrOpts?: boolean | NotifyOptions) => void

export interface ConfirmDialogInput {
  title: string
  description: string
  confirmLabel?: string
  danger?: boolean
  onConfirm?: () => void | Promise<void>
}

export interface CommandItem {
  id: string
  category?: string
  title: string
  sub?: string
  keywords?: string[]
  icon?: any
  module?: string
  run: () => void
}

// Module-scoped singleton fallback reference to active WorkbenchModuleContext so pure TS helpers
// (`api()`, `openLink()`, `useScheduleSettings()`, `useHolidays()`) work identically inside and outside components.
let activeCtxRef: WorkbenchModuleContext | null = null
const globalLiveListeners = new Set<(ev: LiveStreamMessage) => void>()

export function bindScheduleContext(ctx: WorkbenchModuleContext) {
  activeCtxRef = ctx
}

export function dispatchScheduleLiveEvent(ev: LiveStreamMessage) {
  globalLiveListeners.forEach((cb) => {
    try {
      cb(ev)
    } catch {
      // isolate subscriber errors
    }
  })
}

export function getActiveScheduleContext(): WorkbenchModuleContext | null {
  return activeCtxRef
}

export async function api<T = any>(path: string, init?: RequestInit): Promise<T> {
  if (activeCtxRef) {
    return activeCtxRef.apiFetch<T>(path, init)
  }
  const headers = new Headers(init?.headers || {})
  if (init?.body && !headers.has('Content-Type')) {
    headers.set('Content-Type', 'application/json')
  }
  const resp = await fetch(path, { ...init, headers })
  const data = await resp.json().catch(() => ({}))
  if (!resp.ok) {
    throw new Error(data.error || `HTTP ${resp.status}`)
  }
  return data as T
}

export function openLink(link: UiLink) {
  if (link.module === 'schedule' && link.ref) {
    if (activeCtxRef) {
      activeCtxRef.navigate(link)
    } else if (typeof window !== 'undefined') {
      const tabPart = link.tab ? `/${encodeURIComponent(link.tab)}` : ''
      window.location.hash = `#schedule${tabPart}?ref=${encodeURIComponent(link.ref)}`
    }
    if (typeof window !== 'undefined') {
      setTimeout(() => {
        window.dispatchEvent(new CustomEvent(OPEN_REF_EVENT, { detail: link }))
      }, 20)
    }
    return
  }
  if (activeCtxRef) {
    activeCtxRef.navigate(link)
    return
  }
  if (typeof window !== 'undefined') {
    let h = `#${encodeURIComponent(link.module)}`
    if (link.tab) h += `/${encodeURIComponent(link.tab)}`
    if (link.ref) h += `?ref=${encodeURIComponent(link.ref)}`
    window.location.hash = h
  }
}

export function readHash(): { module: string; tab: string; ref?: string } {
  if (typeof window === 'undefined') return { module: 'schedule', tab: '' }
  const raw = window.location.hash.replace(/^#\/?/, '').trim()
  if (!raw) return { module: 'workspace', tab: '' }
  const [pathPart, queryPart] = raw.split('?')
  const segs = pathPart.split('/').filter(Boolean)
  const mod = decodeURIComponent(segs[0] || 'workspace')
  const tab = segs[1] ? decodeURIComponent(segs[1]) : ''
  let ref = segs[2] ? decodeURIComponent(segs.slice(2).join('/')) : undefined
  if (queryPart) {
    const qs = new URLSearchParams(queryPart)
    if (qs.get('ref')) ref = qs.get('ref') || undefined
  }
  return { module: mod, tab, ref }
}

export function initialTab<T extends string>(mod: string, valid: readonly T[], fallback: T): T {
  const h = readHash()
  if (h.module === mod && valid.includes(h.tab as T)) {
    return h.tab as T
  }
  return fallback
}

export function writeHash(mod: string, tab: string) {
  if (activeCtxRef) {
    const cur = readHash()
    if (cur.module === mod && cur.tab === tab && !cur.ref) return
    activeCtxRef.navigate({ module: mod, tab })
    return
  }
  if (typeof window !== 'undefined') {
    const next = `#${encodeURIComponent(mod)}/${encodeURIComponent(tab)}`
    if (window.location.hash !== next) {
      window.history.replaceState(null, '', next)
    }
  }
}

export function isDesktop(): boolean {
  return typeof window !== 'undefined' && Boolean((window as any).__TAURI_INTERNALS__ || (window as any).__TAURI__)
}

export function pageNotificationsEnabled(): boolean {
  return !isDesktop()
}

export function moduleSettingsTab(modId: string): string {
  return `module:${modId}`
}

export function emitSettingsChanged(_tab?: string) {
  dispatchScheduleLiveEvent({ type: 'preferences.changed' })
}

// ---------------- Web Push Graceful Adapter ----------------

export interface PushStatus {
  enabled: boolean
  permission: NotificationPermission | 'unsupported'
  lastError?: string
}

export interface SchedulePushAdapter {
  pushSupport: () => { ok: boolean; reason?: string }
  pushStatus: () => Promise<PushStatus>
  enablePush: () => Promise<void>
  disablePush: () => Promise<void>
  testPush: () => Promise<void>
}

let customPushAdapter: SchedulePushAdapter | null = null

export function setSchedulePushAdapter(adapter: SchedulePushAdapter | null) {
  customPushAdapter = adapter
}

export function pushSupport(): { ok: boolean; reason?: string } {
  if (customPushAdapter) return customPushAdapter.pushSupport()
  if (typeof window === 'undefined') return { ok: false, reason: '非浏览器环境' }
  if (!('serviceWorker' in navigator) || !('PushManager' in window)) {
    return { ok: false, reason: '当前运行环境使用页面实时提醒与通知中心' }
  }
  return { ok: false, reason: '当前独立宿主使用实时事件流（SSE）与系统通知投递提醒' }
}

export async function pushStatus(): Promise<PushStatus> {
  if (customPushAdapter) return customPushAdapter.pushStatus()
  const perm = typeof window !== 'undefined' && 'Notification' in window ? Notification.permission : 'unsupported'
  return { enabled: false, permission: perm }
}

export async function enablePush(): Promise<void> {
  if (customPushAdapter) return customPushAdapter.enablePush()
}
export async function disablePush(): Promise<void> {
  if (customPushAdapter) return customPushAdapter.disablePush()
}
export async function testPush(): Promise<void> {
  if (customPushAdapter) return customPushAdapter.testPush()
}

// ---------------- React Context & Hooks ----------------

interface ScheduleEnvValue {
  ctx: WorkbenchModuleContext
  notify: NotifyFn
  confirm: (opts: ConfirmDialogInput) => void
  closeSidebar: () => void
  openPanelSettings: (section?: string) => void
  setCenterOpen: (open: boolean) => void
  mobileLayout: boolean
}

const ScheduleEnvContext = createContext<ScheduleEnvValue | null>(null)

export function formatToastCall(ctx: WorkbenchModuleContext, msg: string, errOrOpts?: boolean | NotifyOptions) {
  if (typeof errOrOpts === 'boolean') {
    ctx.ui.toast({
      tone: errOrOpts ? 'error' : 'ok',
      message: msg,
    })
    return
  }
  if (errOrOpts && typeof errOrOpts === 'object') {
    ctx.ui.toast({
      tone: 'info',
      message: msg,
      durationMs: errOrOpts.duration,
      link: errOrOpts.link,
      actionLabel: errOrOpts.actionLabel,
      onAction: errOrOpts.onClick,
      buttons: errOrOpts.buttons,
    })
    return
  }
  ctx.ui.toast({ tone: 'ok', message: msg })
}

export interface ScheduleEnvOverrides {
  closeSidebar?: () => void
  openPanelSettings?: (section?: string) => void
  setCenterOpen?: (open: boolean) => void
  mobileLayout?: boolean
  /** When true, skip binding a second ctx.events subscriber because the host dispatches events via dispatchScheduleLiveEvent. */
  skipEventForwarding?: boolean
}

export function ScheduleEnvProvider({
  ctx,
  overrides,
  children,
}: {
  ctx: WorkbenchModuleContext
  overrides?: ScheduleEnvOverrides
  children: ReactNode
}) {
  bindScheduleContext(ctx)
  const [detectedMobile, setDetectedMobile] = useState(() =>
    typeof window !== 'undefined' ? window.innerWidth < 768 : false,
  )
  const mobileLayout = overrides?.mobileLayout !== undefined ? overrides.mobileLayout : detectedMobile

  useEffect(() => {
    bindScheduleContext(ctx)
  }, [ctx])

  useEffect(() => {
    if (typeof window === 'undefined' || overrides?.mobileLayout !== undefined) return
    const mq = window.matchMedia('(max-width: 767px)')
    const onChange = () => setDetectedMobile(mq.matches)
    onChange()
    mq.addEventListener('change', onChange)
    return () => mq.removeEventListener('change', onChange)
  }, [overrides?.mobileLayout])

  // Forward ctx.events to global module listeners when provider is mounted without setup()
  useEffect(() => {
    if (overrides?.skipEventForwarding) return
    return ctx.events.subscribe((ev) => {
      const msg: LiveStreamMessage = {
        ...ev,
        activity:
          ev.type === 'schedule.reminder'
            ? {
                seq: ev.seq,
                type: ev.type,
                title: ev.summary || '提醒',
                detail: ev.detail,
                link: ev.link,
              }
            : undefined,
      }
      dispatchScheduleLiveEvent(msg)
    })
  }, [ctx.events, overrides?.skipEventForwarding])

  const notify = useCallback<NotifyFn>(
    (msg, errOrOpts) => {
      formatToastCall(ctx, msg, errOrOpts)
    },
    [ctx],
  )

  const confirm = useCallback(
    (opts: ConfirmDialogInput) => {
      void ctx.ui
        .confirm({
          title: opts.title,
          description: opts.description,
          confirmLabel: opts.confirmLabel,
          tone: opts.danger ? 'danger' : 'primary',
        })
        .then((res) => {
          if (res.confirmed) {
            return opts.onConfirm?.()
          }
        })
    },
    [ctx],
  )

  const closeSidebar = useCallback(() => {
    overrides?.closeSidebar?.()
  }, [overrides])

  const openPanelSettings = useCallback(
    (section?: string) => {
      if (overrides?.openPanelSettings) {
        overrides.openPanelSettings(section)
        return
      }
      if (typeof window !== 'undefined') {
        window.dispatchEvent(new CustomEvent('workbench:open-settings', { detail: { section } }))
      }
    },
    [overrides],
  )

  const setCenterOpen = useCallback(
    (open: boolean) => {
      if (overrides?.setCenterOpen) {
        overrides.setCenterOpen(open)
        return
      }
      if (open && typeof window !== 'undefined') {
        window.dispatchEvent(new CustomEvent('workbench:open-activity'))
      }
    },
    [overrides],
  )

  const value = useMemo<ScheduleEnvValue>(
    () => ({
      ctx,
      notify,
      confirm,
      closeSidebar,
      openPanelSettings,
      setCenterOpen,
      mobileLayout,
    }),
    [closeSidebar, confirm, ctx, mobileLayout, notify, openPanelSettings, setCenterOpen],
  )

  return <ScheduleEnvContext.Provider value={value}>{children}</ScheduleEnvContext.Provider>
}

export function useShell(): Omit<ScheduleEnvValue, 'ctx' | 'setCenterOpen'> {
  const env = useContext(ScheduleEnvContext)
  if (env) return env
  return {
    notify: (msg, errOrOpts) => {
      if (activeCtxRef) formatToastCall(activeCtxRef, msg, errOrOpts)
    },
    confirm: (opts) => {
      if (activeCtxRef) {
        void activeCtxRef.ui
          .confirm({
            title: opts.title,
            description: opts.description,
            confirmLabel: opts.confirmLabel,
            tone: opts.danger ? 'danger' : 'primary',
          })
          .then((r) => r.confirmed && opts.onConfirm?.())
      }
    },
    closeSidebar: () => {},
    openPanelSettings: () => {
      if (typeof window !== 'undefined') window.dispatchEvent(new CustomEvent('workbench:open-settings'))
    },
    mobileLayout: false,
  }
}

export function useLive() {
  const env = useContext(ScheduleEnvContext)
  return {
    setCenterOpen: (open: boolean) => {
      if (env) env.setCenterOpen(open)
      else if (open && typeof window !== 'undefined') window.dispatchEvent(new CustomEvent('workbench:open-activity'))
    },
  }
}

export function useLiveEvent(cb: (ev: LiveStreamMessage) => void) {
  const ref = useRef(cb)
  ref.current = cb
  useEffect(() => {
    const handler = (ev: LiveStreamMessage) => ref.current(ev)
    globalLiveListeners.add(handler)
    return () => {
      globalLiveListeners.delete(handler)
    }
  }, [])
}

export function useRegisterCommands(_moduleId: string, commands: CommandItem[]) {
  const env = useContext(ScheduleEnvContext)
  const cmdsRef = useRef(commands)
  cmdsRef.current = commands
  const sig = commands.map((c) => `${c.id}:${c.title}:${c.sub || ''}`).join('|')

  useEffect(() => {
    const ctx = env?.ctx || activeCtxRef
    if (!ctx?.commands) return
    return ctx.commands.register(
      cmdsRef.current.map((c) => ({
        id: c.id,
        title: c.title,
        sub: c.sub || c.category,
        run: () => c.run(),
      })),
    )
  }, [env?.ctx, sig])
}

// ---------------- Layout Wrappers (`ShellLayout` & `ModuleFooterSettings`) ----------------

export function ShellLayout({
  actions,
  nav,
  footer,
  children,
}: {
  actions?: ReactNode
  nav: ReactNode
  footer?: ReactNode
  children: ReactNode
}) {
  const Host = layoutOverrides.ShellLayout
  if (Host) {
    return (
      <Host actions={actions} nav={nav} footer={footer}>
        {children}
      </Host>
    )
  }
  return (
    <ModuleSidebarLayout actions={actions} nav={nav} footer={footer}>
      {children}
    </ModuleSidebarLayout>
  )
}

export function ModuleFooterSettings({
  label,
  title,
  children,
}: {
  label: string
  title: string
  children: (close: () => void) => ReactNode
}) {
  const Host = layoutOverrides.ModuleFooterSettings
  if (Host) {
    return (
      <Host label={label} title={title}>
        {children}
      </Host>
    )
  }
  return <DefaultModuleFooterSettings label={label} title={title}>{children}</DefaultModuleFooterSettings>
}

function DefaultModuleFooterSettings({
  label,
  title,
  children,
}: {
  label: string
  title: string
  children: (close: () => void) => ReactNode
}) {
  const [open, setOpen] = useState(false)
  return (
    <div className="relative">
      {open && (
        <div className="mb-2 rounded-lg border border-hairline bg-elevated p-3 shadow-lg">
          <div className="mb-1.5 flex items-center justify-between">
            <span className="text-[12.5px] font-semibold text-ink">{title}</span>
            <button type="button" className="text-[11.5px] text-muted hover:text-ink" onClick={() => setOpen(false)}>
              收起
            </button>
          </div>
          {children(() => setOpen(false))}
        </div>
      )}
      <button
        type="button"
        onClick={() => setOpen((v) => !v)}
        className="flex w-full items-center justify-between gap-2 rounded-md px-2 py-1.5 text-left text-[12px] text-muted transition-colors hover:bg-surface-strong/70 hover:text-ink"
      >
        <span className="truncate">{label}</span>
        <ChevronUp className={`h-3.5 w-3.5 shrink-0 transition-transform ${open ? 'rotate-180' : ''}`} />
      </button>
    </div>
  )
}
