import React, { useEffect, useRef, useState, type ReactNode } from 'react'
import type { RouteTarget, ToastActionButton, WorkbenchLiveEvent, WorkbenchModuleContext } from '@workbench/sdk'
import { Dialog as WbDialog, Pill as WbPill, Switch as WbSwitch } from '@workbench/ui'
import { ModuleSidebarLayout } from '@workbench/shell'

export type Tone = 'ok' | 'warn' | 'error' | 'info' | 'neutral'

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

export const COPY_FAILED = '复制失败，请手动复制'
export const DEFAULT_AUTH_LOST_EVENT = 'dashbord:auth-lost'

export interface DevtoolsHostRuntime {
  api?: <T = any>(path: string, init?: RequestInit) => Promise<T>
  formatBytes?: (n: number) => string
  wsUrl?: (path: string) => string
  authLostEvent?: string
  useShell?: () => any
  useLiveEvent?: (cbOrTypes: any, maybeCb?: any) => void
  useRegisterCommands?: (id: string, items: any[]) => void
  writeHash?: (module: string, tab: string, replace?: boolean, ref?: string) => void
  copyText?: (text: string) => Promise<boolean>
  ShellLayout?: React.ComponentType<any>
  Dialog?: React.ComponentType<any>
  Field?: React.ComponentType<any>
  Switch?: React.ComponentType<any>
  SettingRow?: React.ComponentType<any>
  Notice?: React.ComponentType<any>
  Pill?: React.ComponentType<any>
  RowMenu?: React.ComponentType<any>
  Segmented?: React.ComponentType<any>
  Tag?: React.ComponentType<any>
}

let hostRuntime: DevtoolsHostRuntime = {}
let activeCtxRef: WorkbenchModuleContext | null = null
const liveListeners = new Set<(ev: WorkbenchLiveEvent) => void>()

export function configureDevtoolsRuntime(rt: DevtoolsHostRuntime) {
  hostRuntime = { ...hostRuntime, ...rt }
}

export function bindDevtoolsContext(ctx: WorkbenchModuleContext) {
  activeCtxRef = ctx
}

export function dispatchDevtoolsLiveEvent(ev: WorkbenchLiveEvent) {
  liveListeners.forEach((cb) => {
    try {
      cb(ev)
    } catch {
      // isolate listener errors
    }
  })
}

export function getAuthLostEvent(): string {
  return hostRuntime.authLostEvent || DEFAULT_AUTH_LOST_EVENT
}

export function wsUrl(path: string): string {
  if (hostRuntime.wsUrl) return hostRuntime.wsUrl(path)
  const proto = typeof window !== 'undefined' && window.location.protocol === 'https:' ? 'wss:' : 'ws:'
  const host = typeof window !== 'undefined' ? window.location.host : '127.0.0.1'
  return `${proto}//${host}${path.startsWith('/') ? path : '/' + path}`
}

export async function api<T = any>(path: string, init?: RequestInit): Promise<T> {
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

export function formatBytes(n: number): string {
  if (hostRuntime.formatBytes) return hostRuntime.formatBytes(n)
  if (!Number.isFinite(n) || n <= 0) return '0 B'
  const units = ['B', 'KB', 'MB', 'GB', 'TB']
  let i = 0
  let v = n
  while (v >= 1024 && i < units.length - 1) {
    v /= 1024
    i++
  }
  return `${v >= 10 || i === 0 ? v.toFixed(0) : v.toFixed(1)} ${units[i]}`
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

export async function copyText(text: string): Promise<boolean> {
  if (hostRuntime.copyText) return hostRuntime.copyText(text)
  try {
    await navigator.clipboard.writeText(text)
    return true
  } catch {
    return false
  }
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

export function Dialog(props: any) {
  if (hostRuntime.Dialog) {
    const Comp = hostRuntime.Dialog
    return <Comp {...props} />
  }
  return <WbDialog open={props.open ?? true} onClose={props.onClose} title={props.title} footer={props.footer} maxWidth={props.maxWidth}>{props.children}</WbDialog>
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

export function Pill(props: any) {
  if (hostRuntime.Pill) {
    const Comp = hostRuntime.Pill
    return <Comp {...props} />
  }
  return <WbPill tone={props.tone}>{props.children}</WbPill>
}

export function Tag({ children, mono, className = '' }: { children: ReactNode; mono?: boolean; className?: string }) {
  if (hostRuntime.Tag) {
    const Comp = hostRuntime.Tag
    return <Comp mono={mono} className={className}>{children}</Comp>
  }
  return <span className={`inline-flex items-center rounded bg-soft px-1.5 py-0.5 text-[11px] text-muted ${mono ? 'font-mono' : ''} ${className}`}>{children}</span>
}

export function Segmented<T extends string>({
  options,
  value,
  onChange,
  size,
  className = '',
}: {
  options: ReadonlyArray<{ value: T; label: ReactNode } | T>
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

export function RowMenu({ items = [], trigger, className = '', align }: any) {
  if (hostRuntime.RowMenu) {
    const Comp = hostRuntime.RowMenu
    return <Comp items={items} trigger={trigger} className={className} align={align} />
  }
  const [open, setOpen] = useState(false)
  return (
    <div className={`relative inline-block ${className}`}>
      <span onClick={(e) => { e.stopPropagation(); setOpen((o) => !o) }}>
        {trigger || <button type="button" className="btn-ghost px-1.5 py-0.5 text-[12px]">⋯</button>}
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
