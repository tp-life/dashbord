import { useCallback, useEffect, useMemo, useRef, type ReactNode } from 'react'
import { CalendarDays } from 'lucide-react'
import type { RouteTarget, ToastActionButton, WorkbenchLiveEvent, WorkbenchModuleContext } from '@workbench/sdk'
import {
  emitSettingsChanged as shellEmitSettingsChanged,
  openLink as shellOpenLink,
  shellApi,
  useLiveEvent as useShellLiveEvent,
  useRegisterShellCommands,
  useShellChrome,
  type LiveMessage,
  type ShellApiInit,
} from '@workbench/shell'

/*
 * The schedule module's view of the shell (module contract v2, docs/plans/shell-convergence.md C4):
 * shell services come from @workbench/shell under the names the module's code uses; ctx (bound by
 * setup / the page) is only for the capability broker. Web Push stays an integration seam
 * (setSchedulePushAdapter, set by the distribution).
 */

export {
  ModuleFooterSettings,
  openRefEvent,
  ShellLayout,
  ShellSidebarNav as SidebarNav,
  initialTab,
  moduleSettingsTab,
  readHash,
  useLive,
  writeHash,
  type SidebarNavItem as NavItem,
} from '@workbench/shell'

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

/** The module's own "open this entity" event (the page and shell refs both arrive here). */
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

// ---------------------------------------------------------------- ctx (capability broker)

let activeCtxRef: WorkbenchModuleContext | null = null

export function bindScheduleContext(ctx: WorkbenchModuleContext) {
  activeCtxRef = ctx
}

export function getActiveScheduleContext(): WorkbenchModuleContext | null {
  return activeCtxRef
}

// ---------------------------------------------------------------- shell services

export function api<T = any>(path: string, init?: ShellApiInit): Promise<T> {
  return shellApi<T>(path, init)
}

export function openLink(link: UiLink) {
  shellOpenLink(link)
}

export function isDesktop(): boolean {
  return typeof window !== 'undefined' && Boolean((window as any).__TAURI_INTERNALS__ || (window as any).__TAURI__)
}

export function pageNotificationsEnabled(): boolean {
  return !isDesktop()
}

// Saving schedule settings refreshes the module's views like a preferences change does.
const localListeners = new Set<(ev: LiveStreamMessage) => void>()

export function emitSettingsChanged(tab?: string) {
  if (tab) shellEmitSettingsChanged(tab)
  localListeners.forEach((cb) => cb({ type: 'preferences.changed' }))
}

/** Live events; a reminder carries its activity record (title, detail, link) as `activity`. */
export function useLiveEvent(cb: (ev: LiveStreamMessage) => void) {
  const ref = useRef(cb)
  ref.current = cb
  useShellLiveEvent((m: LiveMessage & Partial<WorkbenchLiveEvent>) => {
    const a = m.activity
    ref.current({
      ...(m as any),
      summary: m.summary ?? a?.title,
      detail: m.detail ?? a?.detail,
      link: m.link ?? a?.link,
      seq: m.seq ?? a?.seq,
      activity: a ? { seq: a.seq, type: a.type, title: a.title, detail: a.detail, link: a.link } : undefined,
    })
  })
  useEffect(() => {
    const fn = (ev: LiveStreamMessage) => ref.current(ev)
    localListeners.add(fn)
    return () => {
      localListeners.delete(fn)
    }
  }, [])
}

/** notify / confirm / settings / layout of the shell; confirm defaults to a non-destructive dialog. */
export function useShell() {
  const chrome = useShellChrome()
  const confirm = useCallback(
    (opts: ConfirmDialogInput) =>
      chrome.confirm({ title: opts.title, description: opts.description, confirmLabel: opts.confirmLabel, danger: Boolean(opts.danger), onConfirm: () => opts.onConfirm?.() }),
    [chrome],
  )
  return useMemo(
    () => ({
      notify: chrome.notify as NotifyFn,
      confirm,
      closeSidebar: chrome.closeSidebar,
      openPanelSettings: chrome.openPanelSettings,
      mobileLayout: chrome.mobileLayout,
    }),
    [chrome, confirm],
  )
}

/** Palette commands of the module: all under 日程 with the calendar icon (the category reads as subtitle). */
export function useRegisterCommands(moduleId: string, commands: CommandItem[]) {
  const items = useMemo(
    () => commands.map((c) => ({ id: c.id, category: '日程', title: c.title, sub: c.sub || c.category, icon: CalendarDays, module: 'schedule', run: () => c.run() })),
    [commands],
  )
  useRegisterShellCommands(moduleId, items)
}

/** Toast through a ctx (home widget, setup) with the module's notify options. */
export function formatToastCall(ctx: WorkbenchModuleContext, msg: string, errOrOpts?: boolean | NotifyOptions) {
  if (typeof errOrOpts === 'boolean') {
    ctx.ui.toast({ tone: errOrOpts ? 'error' : 'ok', message: msg })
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

/** Binds a page / pane ctx (capability broker) for the module's helpers. */
export function ScheduleEnvProvider({ ctx, children }: { ctx: WorkbenchModuleContext; children: ReactNode }) {
  bindScheduleContext(ctx)
  return <>{children}</>
}

// ---------------------------------------------------------------- Web Push (integration seam)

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
