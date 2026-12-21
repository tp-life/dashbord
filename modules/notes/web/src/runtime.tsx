import React, { useEffect, useRef, useState, type ReactNode } from 'react'
import type { RouteTarget, ToastActionButton, WorkbenchLiveEvent, WorkbenchModuleContext } from '@workbench/sdk'
import { Dialog as WbDialog, Drawer as WbDrawer, EmptyState as WbEmptyState, Pill as WbPill } from '@workbench/ui'
import { ModuleSidebarLayout } from '@workbench/shell'

export type Tone = 'ok' | 'warn' | 'error' | 'info' | 'muted' | 'unknown' | 'neutral'

export interface Host {
  id: string
  name: string
  host?: string
  addr?: string
  port?: number
  user?: string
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

export interface SearchEntry {
  id: string
  title: string
  sub?: string
  icon?: any
  run: () => void
}

export interface SearchProvider {
  id: string
  label: string
  search: (q: string) => Promise<SearchEntry[]> | SearchEntry[]
}

export interface NotifyOptions {
  link?: RouteTarget
  actionLabel?: string
  onClick?: () => void
  duration?: number
  buttons?: ToastActionButton[]
}

export interface ConfirmOptions {
  title: string
  description?: string
  body?: ReactNode
  confirmLabel?: string
  danger?: boolean
}

export class ApiError extends Error {
  status: number
  code?: string
  data?: any
  constructor(message: string, status = 500, data?: any) {
    super(message)
    this.name = 'ApiError'
    this.status = status
    this.data = data
    this.code = data?.code
  }
}

export interface NotesHostRuntime {
  api?: <T = any>(path: string, init?: RequestInit) => Promise<T>
  ApiError?: typeof ApiError
  useShell?: () => any
  useFeatures?: () => any
  useLiveEvent?: (cbOrTypes: any, maybeCb?: any) => void
  useRegisterCommands?: (id: string, items: any[]) => void
  useRegisterSearch?: (key: string, fn: (query: string) => Promise<any[]>) => void
  useSettingsChanged?: (keyOrCb: any, maybeCb?: any) => void
  emitSettingsChanged?: (key?: any) => void
  moduleSettingsTab?: (moduleId: string) => string
  readHash?: () => { module: string | null; tab: string; ref?: string }
  writeHash?: (module: string, tab: string, replace?: boolean, ref?: string) => void
  isMobileHash?: () => boolean
  mobileHref?: (route: any) => string
  copyText?: (text: string) => Promise<boolean>
  computeLineDiff?: (a: string, b: string) => Array<{ kind: 'same' | 'add' | 'del'; text: string }>
  fmtAgo?: (iso?: any) => string
  // UI components (host can inject flagship Tailwind primitives; standalone falls back to @workbench/ui)
  ShellLayout?: React.ComponentType<any>
  Dialog?: React.ComponentType<any>
  Drawer?: React.ComponentType<any>
  Field?: React.ComponentType<any>
  EmptyState?: React.ComponentType<any>
  Pill?: React.ComponentType<any>
  Tag?: React.ComponentType<any>
  Notice?: React.ComponentType<any>
  RowMenu?: React.ComponentType<any>
  Segmented?: React.ComponentType<any>
  FullscreenComposer?: React.ComponentType<any>
  SlotActionBar?: React.ComponentType<any>
  AIStatusCard?: React.ComponentType<any>
  PaneSaveBar?: React.ComponentType<any>
}

let hostRuntime: NotesHostRuntime = {}
let activeCtxRef: WorkbenchModuleContext | null = null
const settingsListeners = new Set<() => void>()
const liveListeners = new Set<(ev: WorkbenchLiveEvent) => void>()

export function configureNotesRuntime(rt: NotesHostRuntime) {
  hostRuntime = { ...hostRuntime, ...rt }
}

export function bindNotesContext(ctx: WorkbenchModuleContext) {
  activeCtxRef = ctx
}

export function dispatchNotesLiveEvent(ev: WorkbenchLiveEvent) {
  liveListeners.forEach((cb) => {
    try {
      cb(ev)
    } catch {
      // isolate
    }
  })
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
    const ErrCtor = hostRuntime.ApiError || ApiError
    throw new ErrCtor(data?.error || `HTTP ${resp.status}`, resp.status, data)
  }
  return data as T
}

export const IS_MAC = typeof navigator !== 'undefined' && /Mac|iPhone|iPad|iPod/i.test(navigator.platform || navigator.userAgent)
export const MOD_LABEL = IS_MAC ? '⌘' : 'Ctrl'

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

export function useShell(): any {
  if (hostRuntime.useShell) return hostRuntime.useShell()
  return {
    notify: (msg: string, errOrOpts?: boolean | NotifyOptions) => {
      if (activeCtxRef) {
        if (typeof errOrOpts === 'boolean') {
          activeCtxRef.ui.toast({ message: msg, tone: errOrOpts ? 'error' : 'ok' })
        } else {
          activeCtxRef.ui.toast({
            message: msg,
            tone: 'ok',
            link: errOrOpts?.link,
            actionLabel: errOrOpts?.actionLabel,
            durationMs: errOrOpts?.duration,
            buttons: errOrOpts?.buttons,
          })
        }
      }
    },
    confirm: async (opts: ConfirmOptions) => {
      if (activeCtxRef) {
        return activeCtxRef.ui.confirm({
          title: opts.title,
          description: opts.description || '',
          confirmLabel: opts.confirmLabel,
          tone: opts.danger ? 'danger' : 'primary',
        })
      }
      return typeof window !== 'undefined' ? window.confirm(opts.title) : true
    },
    navigate: (mod: string, tab?: string, ref?: string) => {
      if (activeCtxRef) {
        activeCtxRef.navigate({ module: mod, tab, ref })
      } else if (typeof window !== 'undefined') {
        writeHash(mod, tab, false, ref)
      }
    },
    theme: activeCtxRef?.theme || 'light',
    activeModule: 'notes',
    activeTab: '',
  }
}

export function useFeatures(): any {
  if (hostRuntime.useFeatures) return hostRuntime.useFeatures()
  return {
    enabled: (id: string) => id === 'notes',
    has: (id: string) => id === 'notes',
    loading: false,
    features: { notes: true },
  }
}

export function useLiveEvent(cb: (ev: any) => void): void
export function useLiveEvent(types: string | string[], cb: (ev: any) => void): void
export function useLiveEvent(cbOrTypes: any, maybeCb?: any) {
  if (hostRuntime.useLiveEvent) {
    hostRuntime.useLiveEvent(cbOrTypes, maybeCb)
    return
  }
  const types = typeof cbOrTypes === 'function' ? [] : cbOrTypes
  const cb = typeof cbOrTypes === 'function' ? cbOrTypes : maybeCb
  const cbRef = useRef(cb)
  cbRef.current = cb
  const key = Array.isArray(types) ? types.join(',') : String(types || '')
  useEffect(() => {
    const want = new Set(key.split(',').filter(Boolean))
    const handler = (ev: WorkbenchLiveEvent) => {
      if (want.size === 0 || want.has(ev.type)) cbRef.current?.(ev)
    }
    liveListeners.add(handler)
    const unsub = activeCtxRef?.events.subscribe(handler)
    return () => {
      liveListeners.delete(handler)
      unsub?.()
    }
  }, [key])
}

export function useRegisterCommands(id: string, items: CommandItem[]) {
  if (hostRuntime.useRegisterCommands) {
    hostRuntime.useRegisterCommands(id, items)
    return
  }
  useEffect(() => {
    if (!activeCtxRef?.commands) return
    return activeCtxRef.commands.register(
      items.map((c) => ({
        id: `${id}:${c.id}`,
        title: c.title,
        sub: c.sub,
        run: c.run,
      })),
    )
  }, [id, items])
}

export function useRegisterSearch(key: string, fn: (query: string) => Promise<any[]>) {
  if (hostRuntime.useRegisterSearch) {
    hostRuntime.useRegisterSearch(key, fn)
  }
}

export function readHash(): { module: string | null; tab: string; ref?: string } {
  if (hostRuntime.readHash) return hostRuntime.readHash()
  if (typeof window === 'undefined') return { module: 'notes', tab: '' }
  const raw = window.location.hash.replace(/^#/, '')
  const [pathPart, query] = raw.split('?')
  const segs = (pathPart || '').split('/').filter(Boolean).map(decodeURIComponent)
  const params = new URLSearchParams(query || '')
  return {
    module: segs[0] || 'notes',
    tab: segs.slice(1).join('/') || '',
    ref: params.get('ref') || undefined,
  }
}

export function writeHash(mod: string, tab = '', replace = false, ref?: string) {
  if (hostRuntime.writeHash) {
    hostRuntime.writeHash(mod, tab || '', replace, ref)
    return
  }
  if (typeof window === 'undefined') return
  let h = `#${encodeURIComponent(mod)}`
  if (tab) h += `/${tab.split('/').map(encodeURIComponent).join('/')}`
  if (ref) h += `?ref=${encodeURIComponent(ref)}`
  if (replace) window.history.replaceState(null, '', h)
  else window.location.hash = h
}

export function isMobileHash(): boolean {
  if (hostRuntime.isMobileHash) return hostRuntime.isMobileHash()
  return typeof window !== 'undefined' && window.location.hash.startsWith('#m/')
}

export function mobileHref(route: any): string {
  if (hostRuntime.mobileHref) return hostRuntime.mobileHref(route)
  if (typeof route === 'string') return `#m/${route.replace(/^\/+/, '')}`
  if (route?.page) return `#m/${route.page}${route.id ? '/' + encodeURIComponent(route.id) : ''}`
  return '#m'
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

export function computeLineDiff(a: string, b: string): Array<{ kind: 'same' | 'add' | 'del'; text: string }> {
  if (hostRuntime.computeLineDiff) return hostRuntime.computeLineDiff(a, b)
  const al = a.split('\n')
  const bl = b.split('\n')
  const out: Array<{ kind: 'same' | 'add' | 'del'; text: string }> = []
  let i = 0
  let j = 0
  while (i < al.length || j < bl.length) {
    if (i < al.length && j < bl.length && al[i] === bl[j]) {
      out.push({ kind: 'same', text: al[i] })
      i++
      j++
    } else if (j < bl.length && (i >= al.length || al[i] !== bl[j])) {
      out.push({ kind: 'add', text: bl[j++] })
    } else {
      out.push({ kind: 'del', text: al[i++] })
    }
  }
  return out
}

export function fmtAgo(iso?: any): string {
  if (hostRuntime.fmtAgo) return hostRuntime.fmtAgo(iso)
  if (!iso) return ''
  const diff = Math.max(0, Math.floor((Date.now() - new Date(iso).getTime()) / 1000))
  if (diff < 60) return '刚刚'
  if (diff < 3600) return `${Math.floor(diff / 60)} 分钟前`
  if (diff < 86400) return `${Math.floor(diff / 3600)} 小时前`
  return `${Math.floor(diff / 86400)} 天前`
}

// ---------- UI Component Bridges (host-injected or @workbench/ui fallback) ----------

export function ShellLayout(props: any) {
  if (hostRuntime.ShellLayout) {
    const C = hostRuntime.ShellLayout
    return <C {...props} />
  }
  return (
    <ModuleSidebarLayout nav={props.sidebar} actions={props.actions} footer={props.footer}>
      {props.children}
    </ModuleSidebarLayout>
  )
}

export function Dialog(props: any) {
  if (hostRuntime.Dialog) {
    const C = hostRuntime.Dialog
    return <C {...props} />
  }
  return <WbDialog {...props} />
}

export function Drawer(props: any) {
  if (hostRuntime.Drawer) {
    const C = hostRuntime.Drawer
    return <C {...props} />
  }
  return <WbDrawer {...props} />
}

export function Field({ label, hint, className, children }: { label?: ReactNode; hint?: ReactNode; className?: string; children: ReactNode }) {
  if (hostRuntime.Field) {
    const C = hostRuntime.Field
    return <C label={label} hint={hint} className={className}>{children}</C>
  }
  return (
    <label className={className} style={{ display: 'flex', flexDirection: 'column', gap: 6 }}>
      {label && <span style={{ fontSize: 12.5, fontWeight: 500 }}>{label}</span>}
      {children}
      {hint && <span style={{ fontSize: 11.5, color: 'var(--color-muted)' }}>{hint}</span>}
    </label>
  )
}

export function EmptyState(props: any) {
  if (hostRuntime.EmptyState) {
    const C = hostRuntime.EmptyState
    return <C {...props} />
  }
  return <WbEmptyState {...props} />
}

export function Pill(props: any) {
  if (hostRuntime.Pill) {
    const C = hostRuntime.Pill
    return <C {...props} />
  }
  return <WbPill {...props} />
}

export function Tag(props: any) {
  if (hostRuntime.Tag) {
    const C = hostRuntime.Tag
    return <C {...props} />
  }
  return (
    <span className="ui-pill" style={{ fontSize: 11.5, padding: '2px 7px' }}>
      {props.children}
    </span>
  )
}

export function Notice(props: any) {
  if (hostRuntime.Notice) {
    const C = hostRuntime.Notice
    return <C {...props} />
  }
  return (
    <div className="ui-card" style={{ padding: '10px 14px', fontSize: 13 }}>
      {props.title && <div style={{ fontWeight: 600, marginBottom: 4 }}>{props.title}</div>}
      <div>{props.children}</div>
    </div>
  )
}

export function RowMenu(props: any) {
  if (hostRuntime.RowMenu) {
    const C = hostRuntime.RowMenu
    return <C {...props} />
  }
  const [open, setOpen] = useState(false)
  return (
    <div style={{ position: 'relative', display: 'inline-block' }}>
      <button type="button" className="ui-btn ui-btn-ghost" onClick={() => setOpen((v) => !v)}>
        ⋯
      </button>
      {open && (
        <div
          className="ui-card"
          style={{ position: 'absolute', right: 0, top: '100%', zIndex: 40, minWidth: 140, padding: 4 }}
        >
          {(props.items || []).map((it: any, i: number) => (
            <button
              key={i}
              type="button"
              className="ui-btn ui-btn-ghost"
              style={{ width: '100%', justifyContent: 'flex-start' }}
              onClick={() => {
                setOpen(false)
                it.onClick?.()
              }}
            >
              {it.label}
            </button>
          ))}
        </div>
      )}
    </div>
  )
}

export function Segmented(props: any) {
  if (hostRuntime.Segmented) {
    const C = hostRuntime.Segmented
    return <C {...props} />
  }
  return (
    <div style={{ display: 'inline-flex', gap: 4 }}>
      {(props.options || []).map((opt: any) => (
        <button
          key={opt.value}
          type="button"
          className={`ui-btn ${props.value === opt.value ? 'ui-btn-primary' : 'ui-btn-ghost'}`}
          onClick={() => props.onChange?.(opt.value)}
        >
          {opt.label}
        </button>
      ))}
    </div>
  )
}

export function FullscreenComposer(props: any) {
  if (hostRuntime.FullscreenComposer) {
    const C = hostRuntime.FullscreenComposer
    return <C {...props} />
  }
  if (!props.open) return null
  return (
    <WbDialog open={props.open} onClose={props.onClose} title={props.title || '快速记录'}>
      {props.children}
    </WbDialog>
  )
}

export function SlotActionBar(props: any) {
  if (hostRuntime.SlotActionBar) {
    const C = hostRuntime.SlotActionBar
    return <C {...props} />
  }
  return null
}

export function AIStatusCard(props: any) {
  if (hostRuntime.AIStatusCard) {
    const C = hostRuntime.AIStatusCard
    return <C {...props} />
  }
  return null
}

export function PaneSaveBar(props: any) {
  if (hostRuntime.PaneSaveBar) {
    const C = hostRuntime.PaneSaveBar
    return <C {...props} />
  }
  if (!props.dirty) return null
  return (
    <div style={{ display: 'flex', justifyContent: 'flex-end', gap: 8, marginTop: 12 }}>
      {props.onReset && (
        <button type="button" className="ui-btn ui-btn-ghost" onClick={props.onReset} disabled={props.saving}>
          重置
        </button>
      )}
      <button type="button" className="ui-btn ui-btn-primary" onClick={props.onSave} disabled={props.saving}>
        {props.saving ? '保存中…' : '保存更改'}
      </button>
    </div>
  )
}
