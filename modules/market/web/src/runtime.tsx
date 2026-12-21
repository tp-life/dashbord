import React, { useEffect, useRef, useState, type ReactNode } from 'react'
import type { RouteTarget, ToastActionButton, WorkbenchLiveEvent, WorkbenchModuleContext } from '@workbench/sdk'
import { Card as WbCard, Switch as WbSwitch } from '@workbench/ui'
import { ModuleSidebarLayout, SidebarNav as WbSidebarNav, type SidebarNavItem } from '@workbench/shell'

export type MarketSort = 'custom' | 'up' | 'down' | 'amount'

export type NavItem<T extends string = string> = SidebarNavItem<T> & {
  section?: string
  [key: string]: any
}

export interface MenuEntry {
  label?: string
  icon?: any
  checked?: boolean
  danger?: boolean
  disabled?: boolean
  separator?: boolean
  divider?: boolean
  onClick?: () => void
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

export const DEFAULT_OPEN_REF_EVENT = 'dashbord:open-ref'

export type ApiRequestInit = RequestInit & { timeoutMs?: number }

export interface MarketShellApi {
  connectors: Array<{ id: string; status?: string; enabled?: boolean; [key: string]: any }>
  notify: (msg: string, errOrOpts?: boolean | NotifyOptions) => void
  confirm: (opts: any) => any
  setModule: (id: string) => void
  openPanelSettings: (tab?: string) => void
  openModule?: (id: string, tab?: string) => void
  [key: string]: any
}

export interface MarketHostRuntime {
  api?: <T = any>(path: string, init?: ApiRequestInit) => Promise<T>
  streamSSE?: (path: string, body: unknown, onDelta: (t: string) => void, signal?: AbortSignal) => Promise<any>
  startPolling?: (fn: () => any, intervalMs: number, opts?: any) => () => void
  openRefEvent?: string
  pageNotificationsEnabled?: () => boolean
  isPageHidden?: () => boolean
  subscribePageVisibility?: (cb: () => void) => () => void
  usePageVisible?: () => boolean
  useEscape?: (active: boolean, onEscape: () => void) => void
  useFocusTrap?: (ref: React.RefObject<HTMLElement | null>, active?: boolean, initialFocus?: any) => void
  useShell?: () => MarketShellApi
  useLiveEvent?: (cbOrTypes: any, maybeCb?: any) => void
  useRegisterCommands?: (id: string, items: any[]) => void
  moduleSettingsTab?: (moduleId: string) => string
  initialTab?: <T extends string>(module: string, valid: readonly T[], fallback: T) => T
  readHash?: () => { module: string | null; tab: string; ref?: string }
  writeHash?: (module: string, tab: string, replace?: boolean, ref?: string) => void
  listActiveWarnings?: (scene: string) => Promise<Array<{ id: string; text?: string; detail?: string; level?: string; [key: string]: any }>>
  ShellLayout?: React.ComponentType<any>
  SidebarNav?: React.ComponentType<any>
  ModuleFooterSettings?: React.ComponentType<any>
  Switch?: React.ComponentType<any>
  Card?: React.ComponentType<any>
  Notice?: React.ComponentType<any>
  Page?: React.ComponentType<any>
  PageHeader?: React.ComponentType<any>
  RowMenu?: React.ComponentType<any>
  Segmented?: React.ComponentType<any>
}

let hostRuntime: MarketHostRuntime = {}
let activeCtxRef: WorkbenchModuleContext | null = null
const liveListeners = new Set<(ev: WorkbenchLiveEvent) => void>()

export function configureMarketRuntime(rt: MarketHostRuntime) {
  hostRuntime = { ...hostRuntime, ...rt }
}

export function bindMarketContext(ctx: WorkbenchModuleContext) {
  activeCtxRef = ctx
}

export function dispatchMarketLiveEvent(ev: WorkbenchLiveEvent) {
  liveListeners.forEach((cb) => {
    try {
      cb(ev)
    } catch {
      // isolate
    }
  })
}

export function getOpenRefEvent(): string {
  return hostRuntime.openRefEvent || DEFAULT_OPEN_REF_EVENT
}

export function pageNotificationsEnabled(): boolean {
  if (hostRuntime.pageNotificationsEnabled) return hostRuntime.pageNotificationsEnabled()
  return true
}

export function listActiveWarnings(scene: string): Promise<Array<{ id: string; text?: string; detail?: string; level?: string; [key: string]: any }>> {
  if (hostRuntime.listActiveWarnings) return hostRuntime.listActiveWarnings(scene)
  return Promise.resolve([])
}

export function sortQuotes<T extends { price: number; change_pct: number; amount: number }>(items: T[], sort: MarketSort): T[] {
  if (sort === 'custom') return items
  const out = [...items]
  const has = (q: T) => (q.price ? 0 : 1)
  if (sort === 'up') out.sort((a, b) => has(a) - has(b) || b.change_pct - a.change_pct)
  if (sort === 'down') out.sort((a, b) => has(a) - has(b) || a.change_pct - b.change_pct)
  if (sort === 'amount') out.sort((a, b) => b.amount - a.amount)
  return out
}

export async function api<T = any>(path: string, init?: ApiRequestInit): Promise<T> {
  if (hostRuntime.api) return hostRuntime.api<T>(path, init)
  if (activeCtxRef) return activeCtxRef.apiFetch<T>(path, init)
  const { timeoutMs, ...rest } = init || {}
  const headers = new Headers(rest.headers || {})
  if (rest.body && !(rest.body instanceof FormData) && !headers.has('Content-Type')) {
    headers.set('Content-Type', 'application/json')
  }
  const ac = timeoutMs ? new AbortController() : null
  const timer = ac && timeoutMs ? setTimeout(() => ac.abort(), timeoutMs) : null
  try {
    const resp = await fetch(path, { ...rest, headers, signal: rest.signal ?? ac?.signal })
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
  } finally {
    if (timer) clearTimeout(timer)
  }
}

export async function streamSSE(path: string, body: unknown, onDelta: (t: string) => void, signal?: AbortSignal): Promise<any> {
  if (hostRuntime.streamSSE) return hostRuntime.streamSSE(path, body, onDelta, signal)
  const resp = await fetch(path, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(body ?? {}),
    signal,
  })
  if (!resp.ok || !resp.body) {
    const errBody = await resp.json().catch(() => ({}))
    throw new Error(errBody?.error || `HTTP ${resp.status}`)
  }
  const reader = resp.body.getReader()
  const dec = new TextDecoder()
  let buf = ''
  let model = ''
  while (true) {
    const { done, value } = await reader.read()
    if (done) break
    buf += dec.decode(value, { stream: true })
    const parts = buf.split('\n\n')
    buf = parts.pop() || ''
    for (const part of parts) {
      const line = part.split('\n').find((l) => l.startsWith('data: '))
      if (!line) continue
      const ev = JSON.parse(line.slice(6))
      if (ev.error) throw new Error(ev.error)
      if (ev.delta) onDelta(ev.delta)
      if (ev.model) model = ev.model
    }
  }
  return { model }
}

export function startPolling(fn: () => any, intervalMs: number, opts?: any): () => void {
  if (hostRuntime.startPolling) return hostRuntime.startPolling(fn, intervalMs, opts)
  let stopped = false
  let timer: ReturnType<typeof setTimeout> | null = null
  const loop = async () => {
    if (stopped) return
    try {
      const res = await fn()
      if (res === false) {
        stopped = true
        return
      }
    } catch {
      // ignore
    }
    if (!stopped) timer = setTimeout(loop, intervalMs)
  }
  if (opts?.immediate !== false) void loop()
  else timer = setTimeout(loop, intervalMs)
  return () => {
    stopped = true
    if (timer) clearTimeout(timer)
  }
}

export function isPageHidden(): boolean {
  if (hostRuntime.isPageHidden) return hostRuntime.isPageHidden()
  return typeof document !== 'undefined' && document.visibilityState === 'hidden'
}

export function subscribePageVisibility(cb: () => void): () => void {
  if (hostRuntime.subscribePageVisibility) return hostRuntime.subscribePageVisibility(cb)
  if (typeof document === 'undefined') return () => {}
  document.addEventListener('visibilitychange', cb)
  return () => document.removeEventListener('visibilitychange', cb)
}

export function usePageVisible(): boolean {
  if (hostRuntime.usePageVisible) return hostRuntime.usePageVisible()
  const [vis, setVis] = useState(() => !isPageHidden())
  useEffect(() => subscribePageVisibility(() => setVis(!isPageHidden())), [])
  return vis
}

export function useEscape(active: boolean, onEscape: () => void) {
  if (hostRuntime.useEscape) {
    hostRuntime.useEscape(active, onEscape)
    return
  }
  const ref = useRef(onEscape)
  ref.current = onEscape
  useEffect(() => {
    if (!active) return
    const on = (e: KeyboardEvent) => {
      if (e.key === 'Escape') ref.current()
    }
    window.addEventListener('keydown', on)
    return () => window.removeEventListener('keydown', on)
  }, [active])
}

export function useFocusTrap(ref: React.RefObject<HTMLElement | null>, active = true, initialFocus?: any) {
  if (hostRuntime.useFocusTrap) {
    hostRuntime.useFocusTrap(ref, active, initialFocus)
  }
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

export function useShell(): MarketShellApi {
  if (hostRuntime.useShell) return hostRuntime.useShell()
  return {
    connectors: [],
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
    setModule: (id: string) => writeHash(id, ''),
    openPanelSettings: (_tab?: string) => writeHash('settings'),
    openModule: (id: string, tab?: string) => writeHash(id, tab || ''),
  }
}

export function useLiveEvent(cb: (ev: any) => void): void
export function useLiveEvent(types: string | string[], cb: (ev: any) => void): void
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
  const cb: ((ev: any) => void) | undefined = typeof cbOrTypes === 'function' ? cbOrTypes : maybeCb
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

// ---------------------------------------------------------------- UI Components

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

export function ModuleFooterSettings(props: { label: string; title?: string; children: (close: () => void) => ReactNode }) {
  if (hostRuntime.ModuleFooterSettings) {
    const Comp = hostRuntime.ModuleFooterSettings
    return <Comp {...props} />
  }
  return <div className="px-3 py-2 text-[11px] text-muted">{props.label}</div>
}

export function Switch(props: { checked: boolean; onChange: (v: boolean) => void; label?: string; disabled?: boolean }) {
  if (hostRuntime.Switch) {
    const Comp = hostRuntime.Switch
    return <Comp {...props} />
  }
  return <WbSwitch checked={!!props.checked} onChange={(v: boolean) => props.onChange?.(v)} disabled={props.disabled} />
}

export function Card(props: any) {
  if (hostRuntime.Card) {
    const Comp = hostRuntime.Card
    return <Comp {...props} />
  }
  return <WbCard title={props.title} description={props.description} className={props.className}>{props.children}</WbCard>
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

export function RowMenu({ items = [], trigger, className = '', align, label, title }: any) {
  if (hostRuntime.RowMenu) {
    const Comp = hostRuntime.RowMenu
    return <Comp items={items} trigger={trigger} className={className} align={align} label={label} title={title} />
  }
  const [open, setOpen] = useState(false)
  return (
    <div className={`relative inline-block ${className}`}>
      <span onClick={(e) => { e.stopPropagation(); setOpen((o) => !o) }}>
        {trigger || <button type="button" className="btn-ghost px-1.5 py-0.5 text-[12px]">{label || '⋯'}</button>}
      </span>
      {open && (
        <div className="absolute right-0 top-full z-50 mt-1 min-w-[140px] rounded-md border border-border bg-panel p-1 shadow-lg">
          {items.map((it: any, i: number) =>
            it.divider ? (
              <div key={i} className="my-1 border-t border-border" />
            ) : (
              <button
                key={it.label || i}
                type="button"
                disabled={it.disabled}
                onClick={(e) => {
                  e.stopPropagation()
                  setOpen(false)
                  it.onClick?.()
                }}
                className={`flex w-full items-center gap-2 rounded px-2 py-1.5 text-left text-[12px] hover:bg-soft ${it.danger ? 'text-danger' : 'text-ink'}`}
              >
                {it.label}
              </button>
            ),
          )}
        </div>
      )}
    </div>
  )
}
