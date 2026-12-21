import React, { useEffect, useRef, type ReactNode } from 'react'
import type { WorkbenchLiveEvent } from '@workbench/sdk'
import { Dialog as WbDialog, EmptyState as WbEmptyState, Pill as WbPill } from '@workbench/ui'

// Host runtime for the self-warnings UI. The flagship injects its own api client, shell hooks and
// UI kit (web/src/shell/warningsHost); other hosts fall back to the plain implementations below.

export type Tone = 'ok' | 'warn' | 'error' | 'info' | 'neutral'

export interface WarningsHostRuntime {
  api?: <T = any>(path: string, init?: RequestInit) => Promise<T>
  useShell?: () => any
  useFeatures?: () => { enabled: (id: string) => boolean }
  useLiveEvent?: (cbOrTypes: any, maybeCb?: any) => void
  Widget?: React.ComponentType<any>
  Dialog?: React.ComponentType<any>
  Field?: React.ComponentType<any>
  EmptyState?: React.ComponentType<any>
  Notice?: React.ComponentType<any>
  Pill?: React.ComponentType<any>
  Segmented?: React.ComponentType<any>
  Tag?: React.ComponentType<any>
}

let hostRuntime: WarningsHostRuntime = {}
const liveListeners = new Set<(ev: WorkbenchLiveEvent) => void>()

export function configureWarningsRuntime(rt: WarningsHostRuntime) {
  hostRuntime = { ...hostRuntime, ...rt }
}

export function dispatchWarningsLiveEvent(ev: WorkbenchLiveEvent) {
  liveListeners.forEach((cb) => {
    try {
      cb(ev)
    } catch {
      // isolate listener errors
    }
  })
}

export async function api<T = any>(path: string, init?: RequestInit): Promise<T> {
  if (hostRuntime.api) return hostRuntime.api<T>(path, init)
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
  if (!resp.ok) throw new Error(data?.error || `HTTP ${resp.status}`)
  return data as T
}

export function useShell(): any {
  if (hostRuntime.useShell) return hostRuntime.useShell()
  return {
    notify: (msg: string) => console.info(msg),
    confirm: async (opts: any) => (typeof window !== 'undefined' ? window.confirm(opts?.title || '确认操作？') : true),
    openModule: () => {},
  }
}

export function useFeatures(): { enabled: (id: string) => boolean } {
  if (hostRuntime.useFeatures) return hostRuntime.useFeatures()
  return { enabled: () => false }
}

export function useLiveEvent(cb: (ev: WorkbenchLiveEvent) => void): void
export function useLiveEvent(types: string | string[], cb: (ev: WorkbenchLiveEvent) => void): void
export function useLiveEvent(cbOrTypes: any, maybeCb?: any) {
  if (hostRuntime.useLiveEvent) {
    hostRuntime.useLiveEvent(cbOrTypes, maybeCb)
    return
  }
  const types: string[] | null = Array.isArray(cbOrTypes) ? cbOrTypes : typeof cbOrTypes === 'string' ? [cbOrTypes] : null
  const ref = useRef<((ev: WorkbenchLiveEvent) => void) | undefined>(undefined)
  ref.current = typeof cbOrTypes === 'function' ? cbOrTypes : maybeCb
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

// hostComponent renders the host's injected component when present, else the fallback.
function hostComponent<P>(name: keyof WarningsHostRuntime, Fallback: React.ComponentType<P>) {
  return function HostComponent(props: P) {
    const Comp = (hostRuntime[name] as React.ComponentType<P> | undefined) || Fallback
    return <Comp {...(props as any)} />
  }
}

export const Widget = hostComponent<any>('Widget', (props: any) => (
  <div className="ui-card flex h-full flex-col overflow-hidden">
    <div className="flex items-center justify-between border-b border-hairline px-4 py-2.5 text-[13px] font-semibold text-ink">
      <span>{props.title}</span>
      {props.meta}
    </div>
    {props.children}
  </div>
))

export const Dialog = hostComponent<any>('Dialog', (props: any) => (
  <WbDialog open={props.open ?? true} onClose={props.onClose} title={props.title} footer={props.footer}>
    {props.children}
  </WbDialog>
))

export const Field = hostComponent<{ label?: ReactNode; hint?: ReactNode; children: ReactNode; className?: string }>(
  'Field',
  ({ label, hint, children, className = '' }) => (
    <label className={`block space-y-1.5 ${className}`}>
      {label && <span className="block text-[12px] font-medium text-ink">{label}</span>}
      {children}
      {hint && <span className="block text-[11.5px] text-muted">{hint}</span>}
    </label>
  ),
)

export const EmptyState = hostComponent<any>('EmptyState', (props: any) => (
  <WbEmptyState title={props.title} description={props.description} action={props.action} />
))

export const Notice = hostComponent<any>('Notice', ({ title, children, action, className = '' }: any) => (
  <div className={`rounded-lg border border-border bg-panel px-3 py-2 text-[12.5px] text-ink ${className}`}>
    {title && <div className="font-medium">{title}</div>}
    <div>{children}</div>
    {action && <div className="mt-1.5">{action}</div>}
  </div>
))

export const Pill = hostComponent<any>('Pill', (props: any) => <WbPill tone={props.tone}>{props.children}</WbPill>)

export function Segmented<T extends string>(props: {
  options: ReadonlyArray<{ value: T; label: ReactNode; count?: number } | T>
  value: T
  onChange: (value: T) => void
  size?: string
  className?: string
}) {
  if (hostRuntime.Segmented) {
    const Comp = hostRuntime.Segmented
    return <Comp {...props} />
  }
  const { options, value, onChange, className = '' } = props
  return (
    <div className={`inline-flex gap-1 ${className}`}>
      {options.map((o) => {
        const v = (typeof o === 'string' ? o : o.value) as T
        const label = typeof o === 'string' ? o : o.label
        return (
          <button key={v} type="button" className={v === value ? 'btn btn-sm btn-primary' : 'btn btn-sm'} onClick={() => onChange(v)}>
            {label}
          </button>
        )
      })}
    </div>
  )
}

export const Tag = hostComponent<{ children: ReactNode; mono?: boolean; className?: string }>('Tag', ({ children, mono, className = '' }) => (
  <span className={`inline-flex items-center rounded bg-soft px-1.5 py-0.5 text-[11px] text-muted ${mono ? 'font-mono' : ''} ${className}`}>{children}</span>
))
