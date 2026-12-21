import React, { useEffect, useRef, type ReactNode } from 'react'
import type { RouteTarget, ToastActionButton, WorkbenchLiveEvent, WorkbenchModuleContext } from '@workbench/sdk'
import { Card as WbCard, Dialog as WbDialog, EmptyState as WbEmptyState, Pill as WbPill, Switch as WbSwitch } from '@workbench/ui'
import { ModuleSidebarLayout, SidebarNav as WbSidebarNav, type SidebarNavItem } from '@workbench/shell'

export type Tone = 'ok' | 'warn' | 'error' | 'info' | 'neutral'
export type NavItem<T extends string = string> = SidebarNavItem<T> & {
  section?: string
  [key: string]: any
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

export interface NotifyOptions {
  link?: RouteTarget
  actionLabel?: string
  onClick?: () => void
  duration?: number
  buttons?: ToastActionButton[]
}

export type ApiRequestInit = RequestInit & { timeoutMs?: number }

export interface GitHubHostRuntime {
  api?: <T = any>(path: string, init?: ApiRequestInit) => Promise<T>
  useShell?: () => any
  useFeatures?: () => { enabled: (id: string) => boolean }
  useLiveEvent?: (cbOrTypes: any, maybeCb?: any) => void
  useModuleSummary?: (id: string) => { metrics: Array<{ key: string; value: string }> } | undefined
  useRegisterCommands?: (id: string, items: any[]) => void
  useSettingsChanged?: (keyOrCb: any, maybeCb?: any) => void
  emitSettingsChanged?: (key?: any) => void
  moduleSettingsTab?: (moduleId: string) => string
  useModuleSettingsTab?: (moduleId: string, tab: any, setTab: any, fallback: any, reload?: () => void) => void
  initialTab?: <T extends string>(module: string, valid: readonly T[], fallback: T) => T
  readHash?: () => { module: string | null; tab: string; ref?: string }
  writeHash?: (module: string, tab: string, replace?: boolean, ref?: string) => void
  ShellLayout?: React.ComponentType<any>
  SidebarNav?: React.ComponentType<any>
  PaneSaveBar?: React.ComponentType<any>
  Widget?: React.ComponentType<any>
  Dialog?: React.ComponentType<any>
  Drawer?: React.ComponentType<any>
  Field?: React.ComponentType<any>
  Switch?: React.ComponentType<any>
  SettingRow?: React.ComponentType<any>
  Card?: React.ComponentType<any>
  EmptyState?: React.ComponentType<any>
  Notice?: React.ComponentType<any>
  Page?: React.ComponentType<any>
  PageHeader?: React.ComponentType<any>
  Pill?: React.ComponentType<any>
  SearchField?: React.ComponentType<any>
  Segmented?: React.ComponentType<any>
  StatusDot?: React.ComponentType<any>
  Tag?: React.ComponentType<any>
  Toolbar?: React.ComponentType<any>
}

let hostRuntime: GitHubHostRuntime = {}
let activeCtxRef: WorkbenchModuleContext | null = null
const settingsListeners = new Set<() => void>()
const liveListeners = new Set<(ev: WorkbenchLiveEvent) => void>()

export function configureGitHubRuntime(rt: GitHubHostRuntime) {
  hostRuntime = { ...hostRuntime, ...rt }
}

export function bindGitHubContext(ctx: WorkbenchModuleContext) {
  activeCtxRef = ctx
}

export function dispatchGitHubLiveEvent(ev: WorkbenchLiveEvent) {
  liveListeners.forEach((cb) => {
    try {
      cb(ev)
    } catch {
      // isolate
    }
  })
}

export async function api<T = any>(path: string, init?: ApiRequestInit): Promise<T> {
  if (hostRuntime.api) return hostRuntime.api<T>(path, init)
  if (activeCtxRef) return activeCtxRef.apiFetch<T>(path, init)
  const headers = new Headers(init?.headers || {})
  if (init?.body && !(init.body instanceof FormData) && !headers.has('Content-Type')) {
    headers.set('Content-Type', 'application/json')
  }
  const resp = await fetch(path, { ...init, headers })
  const text = await resp.text()
  let data: any = {}
  try {
    data = text ? JSON.parse(text) : {}
  } catch {
    data = { raw: text }
  }
  if (!resp.ok) {
    throw new Error(data?.error || `HTTP ${resp.status}`)
  }
  return data as T
}

export function readHash(): { module: string | null; tab: string; ref?: string } {
  if (hostRuntime.readHash) return hostRuntime.readHash()
  if (typeof window === 'undefined') return { module: null, tab: '' }
  const parts = window.location.hash.replace(/^#/, '').split('/').filter(Boolean)
  return { module: parts[0] || null, tab: parts[1] || '', ref: parts[2] }
}

export function initialTab<T extends string>(module: string, valid: readonly T[], fallback: T): T {
  if (hostRuntime.initialTab) return hostRuntime.initialTab(module, valid, fallback)
  const h = readHash()
  if (h.module === module && valid.includes(h.tab as T)) return h.tab as T
  return fallback
}

export function writeHash(module: string, tab = '', replace?: boolean, ref?: string) {
  if (hostRuntime.writeHash) {
    hostRuntime.writeHash(module, tab, replace, ref)
    return
  }
  if (activeCtxRef) {
    activeCtxRef.navigate({ module, tab: tab || undefined, ref: ref || undefined })
    return
  }
  if (typeof window === 'undefined') return
  const parts = [module, tab, ref].filter(Boolean)
  const next = `#${parts.join('/')}`
  if (replace) window.history.replaceState(null, '', next)
  else window.location.hash = next
}

export function moduleSettingsTab(moduleId: string): string {
  if (hostRuntime.moduleSettingsTab) return hostRuntime.moduleSettingsTab(moduleId)
  return `settings/mod:${moduleId}`
}

export function emitSettingsChanged(key?: any) {
  if (hostRuntime.emitSettingsChanged) {
    hostRuntime.emitSettingsChanged(key)
    return
  }
  settingsListeners.forEach((fn) => fn())
}

export function useSettingsChanged(keyOrCb: any, maybeCb?: any) {
  if (hostRuntime.useSettingsChanged) {
    hostRuntime.useSettingsChanged(keyOrCb, maybeCb)
    return
  }
  const cb = typeof keyOrCb === 'function' ? keyOrCb : maybeCb
  const ref = useRef(cb)
  ref.current = cb
  useEffect(() => {
    const fn = () => ref.current?.()
    settingsListeners.add(fn)
    return () => {
      settingsListeners.delete(fn)
    }
  }, [])
}

export function useModuleSettingsTab(moduleId: string, tab: any, setTab: any, fallback: any, reload?: () => void) {
  if (hostRuntime.useModuleSettingsTab) {
    hostRuntime.useModuleSettingsTab(moduleId, tab, setTab, fallback, reload)
    return
  }
  useEffect(() => {
    if (tab === 'settings') {
      setTab(fallback)
    }
  }, [tab, setTab, fallback])
}

export function useFeatures(): { enabled: (id: string) => boolean } {
  if (hostRuntime.useFeatures) return hostRuntime.useFeatures()
  return { enabled: () => false }
}

export function useModuleSummary(id: string): { metrics: Array<{ key: string; value: string }> } | undefined {
  if (hostRuntime.useModuleSummary) return hostRuntime.useModuleSummary(id)
  return undefined
}

export function useShell(): any {
  if (hostRuntime.useShell) return hostRuntime.useShell()
  return {
    notify: (msg: string, errOrOpts?: boolean | NotifyOptions) => {
      if (!activeCtxRef) return
      const isErr = typeof errOrOpts === 'boolean' ? errOrOpts : false
      activeCtxRef.ui.toast({ message: msg, tone: isErr ? 'error' : 'info' })
    },
    confirm: async (opts: any) => {
      if (activeCtxRef) {
        return activeCtxRef.ui.confirm({
          title: opts.title,
          description: typeof opts.message === 'string' ? opts.message : opts.description || '',
          confirmLabel: opts.confirmText || opts.confirmLabel || '确定',
          tone: opts.danger ? 'danger' : 'primary',
        })
      }
      return typeof window !== 'undefined' ? window.confirm(opts.title || '确认操作？') : true
    },
    openPanelSettings: (_tab?: string) => writeHash('settings'),
    openModule: (id: string, tab?: string) => writeHash(id, tab || ''),
  }
}

export function useLiveEvent(cb: (ev: WorkbenchLiveEvent) => void): void
export function useLiveEvent(types: string | string[], cb: (ev: WorkbenchLiveEvent) => void): void
export function useLiveEvent(cbOrTypes: any, maybeCb?: any) {
  if (hostRuntime.useLiveEvent) {
    hostRuntime.useLiveEvent(cbOrTypes, maybeCb)
    return
  }
  const types: string[] | null = Array.isArray(cbOrTypes)
    ? cbOrTypes
    : typeof cbOrTypes === 'string'
      ? [cbOrTypes]
      : null
  const cb: ((ev: WorkbenchLiveEvent) => void) | undefined = typeof cbOrTypes === 'function' ? cbOrTypes : maybeCb
  const ref = useRef(cb)
  ref.current = cb
  useEffect(() => {
    const fn = (ev: WorkbenchLiveEvent) => {
      if (!types || types.includes(ev.type)) ref.current?.(ev)
    }
    liveListeners.add(fn)
    return () => {
      liveListeners.delete(fn)
    }
  }, [types ? types.join(',') : ''])
}

export function useRegisterCommands(id: string, items: CommandItem[]) {
  if (hostRuntime.useRegisterCommands) {
    hostRuntime.useRegisterCommands(id, items)
  }
}

// ---------------------------------------------------------------- UI Components with Standalone Fallbacks

export function ShellLayout(props: any) {
  if (hostRuntime.ShellLayout) {
    const Comp = hostRuntime.ShellLayout
    return <Comp {...props} />
  }
  return <ModuleSidebarLayout {...props} />
}

export function SidebarNav<T extends string = string>(props: { items: NavItem<T>[]; active: T; onSelect: (id: T) => void; footer?: ReactNode }) {
  if (hostRuntime.SidebarNav) {
    const Comp = hostRuntime.SidebarNav
    return <Comp {...props} />
  }
  return <WbSidebarNav {...props} />
}

export function PaneSaveBar({ saving, onSave, label = '保存' }: { saving?: boolean; onSave: () => void; label?: string }) {
  if (hostRuntime.PaneSaveBar) {
    const Comp = hostRuntime.PaneSaveBar
    return <Comp saving={saving} onSave={onSave} label={label} />
  }
  return (
    <div className="flex justify-end pt-2">
      <button type="button" disabled={saving} onClick={onSave} className="ui-btn ui-btn-primary">
        {saving ? '保存中…' : label}
      </button>
    </div>
  )
}

export function Widget(props: any) {
  if (hostRuntime.Widget) {
    const Comp = hostRuntime.Widget
    return <Comp {...props} />
  }
  return (
    <div className="ui-card flex h-full flex-col overflow-hidden">
      <div className="flex items-center justify-between border-b border-hairline px-4 py-2.5 text-[13px] font-semibold text-ink">
        <span>{props.title}</span>
        {props.meta}
      </div>
      {props.children}
    </div>
  )
}

export function Dialog(props: any) {
  if (hostRuntime.Dialog) {
    const Comp = hostRuntime.Dialog
    return <Comp {...props} />
  }
  return <WbDialog open={props.open ?? true} onClose={props.onClose} title={props.title} footer={props.footer} maxWidth={props.maxWidth}>{props.children}</WbDialog>
}

export function Drawer(props: any) {
  if (hostRuntime.Drawer) {
    const Comp = hostRuntime.Drawer
    return <Comp {...props} />
  }
  return <WbDialog open={true} onClose={props.onClose} title={props.title} footer={props.footer}>{props.children}</WbDialog>
}

export function Field({ label, hint, children, className = '' }: { label?: ReactNode; hint?: ReactNode; children: ReactNode; className?: string }) {
  if (hostRuntime.Field) {
    const Comp = hostRuntime.Field
    return <Comp label={label} hint={hint} className={className}>{children}</Comp>
  }
  return (
    <label className={`block space-y-1.5 ${className}`}>
      {label && <span className="block text-[12px] font-medium text-ink">{label}</span>}
      {children}
      {hint && <span className="block text-[11.5px] text-muted">{hint}</span>}
    </label>
  )
}

export function Switch(props: { checked: boolean; onChange: (v: boolean) => void; label?: string; disabled?: boolean }) {
  if (hostRuntime.Switch) {
    const Comp = hostRuntime.Switch
    return <Comp {...props} />
  }
  return <WbSwitch checked={!!props.checked} onChange={(v: boolean) => props.onChange?.(v)} disabled={props.disabled} />
}

export function SettingRow(props: { title?: ReactNode; description?: ReactNode; label?: ReactNode; hint?: ReactNode; children: ReactNode }) {
  if (hostRuntime.SettingRow) {
    const Comp = hostRuntime.SettingRow
    return <Comp {...props} />
  }
  const heading = props.title ?? props.label
  const desc = props.description ?? props.hint
  return (
    <div className="flex items-center justify-between gap-4 py-2">
      <div className="min-w-0">
        <div className="text-[13px] font-medium text-ink">{heading}</div>
        {desc && <div className="mt-0.5 text-[11.5px] text-muted">{desc}</div>}
      </div>
      <div className="shrink-0">{props.children}</div>
    </div>
  )
}

export function Card(props: any) {
  if (hostRuntime.Card) {
    const Comp = hostRuntime.Card
    return <Comp {...props} />
  }
  return <WbCard title={props.title} description={props.description} className={props.className}>{props.children}</WbCard>
}

export function EmptyState(props: any) {
  if (hostRuntime.EmptyState) {
    const Comp = hostRuntime.EmptyState
    return <Comp {...props} />
  }
  return <WbEmptyState title={props.title} description={props.description} action={props.action} />
}

export function Notice({ tone = 'info', title, children, action, className = '' }: any) {
  if (hostRuntime.Notice) {
    const Comp = hostRuntime.Notice
    return <Comp tone={tone} title={title} action={action} className={className}>{children}</Comp>
  }
  return (
    <div className={`rounded-lg border border-border bg-panel px-3 py-2 text-[12.5px] text-ink ${className}`}>
      {title && <div className="font-medium">{title}</div>}
      <div>{children}</div>
      {action && <div className="mt-1.5">{action}</div>}
    </div>
  )
}

export function Page({ children, className = '' }: { children: ReactNode; className?: string }) {
  if (hostRuntime.Page) {
    const Comp = hostRuntime.Page
    return <Comp className={className}>{children}</Comp>
  }
  return <div className={`mx-auto max-w-6xl space-y-5 p-6 ${className}`}>{children}</div>
}

export function PageHeader(props: any) {
  if (hostRuntime.PageHeader) {
    const Comp = hostRuntime.PageHeader
    return <Comp {...props} />
  }
  return (
    <div className="flex flex-wrap items-center justify-between gap-3">
      <div>
        <h1 className="text-[18px] font-semibold text-ink">{props.title}</h1>
        {props.description && <p className="mt-0.5 text-[12.5px] text-muted">{props.description}</p>}
      </div>
      {props.actions && <div className="flex items-center gap-2">{props.actions}</div>}
    </div>
  )
}

export function Pill(props: any) {
  if (hostRuntime.Pill) {
    const Comp = hostRuntime.Pill
    return <Comp {...props} />
  }
  return <WbPill tone={props.tone}>{props.children}</WbPill>
}

export function SearchField(props: { value: string; onChange: (v: string) => void; placeholder?: string; className?: string }) {
  if (hostRuntime.SearchField) {
    const Comp = hostRuntime.SearchField
    return <Comp {...props} />
  }
  return (
    <input
      type="search"
      value={props.value}
      onChange={(e) => props.onChange(e.target.value)}
      placeholder={props.placeholder}
      className={`ui-input ${props.className || ''}`}
    />
  )
}

export function Segmented<T extends string>({
  options,
  value,
  onChange,
  size,
  className = '',
}: {
  options: ReadonlyArray<{ value: T; label: ReactNode; count?: number } | T>
  value: T
  onChange: (value: T) => void
  size?: string
  className?: string
}) {
  if (hostRuntime.Segmented) {
    const Comp = hostRuntime.Segmented
    return <Comp options={options} value={value} onChange={onChange} size={size} className={className} />
  }
  return (
    <div className={`inline-flex items-center rounded-md border border-border bg-soft/60 p-0.5 ${className}`}>
      {(options || []).map((opt) => {
        const val = typeof opt === 'string' ? opt : opt.value
        const label = typeof opt === 'string' ? opt : opt.label
        const active = val === value
        return (
          <button
            key={val}
            type="button"
            onClick={() => onChange?.(val)}
            className={`rounded px-2 py-0.5 text-[12px] transition-colors ${active ? 'bg-panel font-medium text-ink shadow-xs' : 'text-muted hover:text-ink'}`}
          >
            {label}
          </button>
        )
      })}
    </div>
  )
}

export function StatusDot({ tone = 'neutral' }: { tone?: Tone }) {
  if (hostRuntime.StatusDot) {
    const Comp = hostRuntime.StatusDot
    return <Comp tone={tone} />
  }
  const cls = tone === 'ok' ? 'bg-emerald-500' : tone === 'warn' ? 'bg-amber-500' : tone === 'error' ? 'bg-red-500' : tone === 'info' ? 'bg-blue-500' : 'bg-zinc-400'
  return <span className={`inline-block h-2 w-2 shrink-0 rounded-full ${cls}`} />
}

export function Tag({ children, mono, className = '' }: { children: ReactNode; mono?: boolean; className?: string }) {
  if (hostRuntime.Tag) {
    const Comp = hostRuntime.Tag
    return <Comp mono={mono} className={className}>{children}</Comp>
  }
  return <span className={`inline-flex items-center rounded bg-soft px-1.5 py-0.5 text-[11px] text-muted ${mono ? 'font-mono' : ''} ${className}`}>{children}</span>
}

export function Toolbar({ children, end, className = '' }: { children: ReactNode; end?: ReactNode; className?: string }) {
  if (hostRuntime.Toolbar) {
    const Comp = hostRuntime.Toolbar
    return <Comp end={end} className={className}>{children}</Comp>
  }
  return (
    <div className={`flex flex-wrap items-center justify-between gap-2 ${className}`}>
      <div className="flex flex-wrap items-center gap-2">{children}</div>
      {end && <div className="flex items-center gap-2">{end}</div>}
    </div>
  )
}
