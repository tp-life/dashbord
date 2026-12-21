import React, { useEffect } from 'react'
import type { WorkbenchModuleContext } from '@workbench/sdk'
import {
  Card as BaseCard,
  Dialog as BaseDialog,
  EmptyState as BaseEmptyState,
  Field as BaseField,
  Notice as BaseNotice,
  Page as BasePage,
  PageHeader as BasePageHeader,
  SearchField as BaseSearchField,
  Segmented as BaseSegmented,
  SettingRow as BaseSettingRow,
  Switch as BaseSwitch,
  Tag as BaseTag,
  Toolbar as BaseToolbar,
} from '@workbench/ui'

export type ApiRequestInit = RequestInit & { timeoutMs?: number }
export type Tone = 'neutral' | 'info' | 'ok' | 'success' | 'warn' | 'err' | 'error' | 'danger' | 'accent' | 'primary'

export interface NavItem<T extends string = string> {
  id: T
  label: string
  icon?: any
  count?: number
  badge?: string | number
  group?: string
  sep?: boolean
  dot?: string
  [key: string]: any
}

export interface CommandItem {
  id: string
  label?: string
  title?: string
  category?: string
  group?: string
  sub?: string
  keywords?: string | string[]
  hint?: string
  icon?: any
  module?: string
  run: () => void
  [key: string]: any
}

export interface CodelabRepo {
  id: string
  name: string
  lang?: string
  description?: string
  updated_at?: number | string
  progress?: { done?: number; total?: number }
  [key: string]: any
}

export interface PracticeShellApi {
  toast: (msg: string, tone?: 'info' | 'success' | 'warn' | 'error') => void
  confirm: (opts: any) => any
  openPanelSettings: (tab?: string) => void
  openModule?: (module: string, hash?: string) => void
  setModule?: (module: string) => void
  [key: string]: any
}

export interface PracticeHostRuntime {
  api?: <T = any>(path: string, init?: ApiRequestInit) => Promise<T>
  readHash?: () => { module: string; tab: string; sub?: string; rest?: string[] }
  writeHash?: (module: string, tab?: string, ...rest: any[]) => void
  OPEN_REF_EVENT?: string
  CAP?: Record<string, string>
  moduleSettingsTab?: (module: string) => string
  emitSettingsChanged?: (domain?: any) => void
  useShell?: () => PracticeShellApi
  useFeatures?: () => { enabled: (id?: string) => boolean; [key: string]: any }
  useCapability?: (cap: string) => { available: boolean; reason?: string; [key: string]: any }
  useLiveEvent?: {
    (cb: (ev: any) => void): void
    (types: string | string[], cb: (ev: any) => void): void
  }
  useRegisterCommands?: (key: string, items: CommandItem[] | (() => CommandItem[])) => void
  useModuleSettingsTab?: (...args: any[]) => void
  codelabApi?: { listRepos: () => Promise<{ items: CodelabRepo[] }>; [key: string]: any }
  ReposOverview?: React.ComponentType<any>
  RecommendedView?: React.ComponentType<any>
  RepoReader?: React.ComponentType<any>

  // UI kit & shared components
  ShellLayout?: React.ComponentType<any>
  SidebarNav?: React.ComponentType<any>
  CodeEditor?: React.ComponentType<any>
  Markdown?: React.ComponentType<any>
  ModuleDisabled?: React.ComponentType<any>
  AIStatusCard?: React.ComponentType<any>
  PaneSaveBar?: React.ComponentType<any>
  Dialog?: React.ComponentType<any>
  Field?: React.ComponentType<any>
  SettingRow?: React.ComponentType<any>
  Switch?: React.ComponentType<any>
  Card?: React.ComponentType<any>
  EmptyState?: React.ComponentType<any>
  MeterBar?: React.ComponentType<any>
  Notice?: React.ComponentType<any>
  Page?: React.ComponentType<any>
  PageHeader?: React.ComponentType<any>
  Pill?: React.ComponentType<any>
  RowMenu?: React.ComponentType<any>
  SearchField?: React.ComponentType<any>
  Segmented?: React.ComponentType<any>
  StatGrid?: React.ComponentType<any>
  StatTile?: React.ComponentType<any>
  Tag?: React.ComponentType<any>
  Toolbar?: React.ComponentType<any>
  Widget?: React.ComponentType<any>
}

let activeCtxRef: WorkbenchModuleContext | null = null
const hostRuntime: PracticeHostRuntime = {}
const liveListeners = new Set<(ev: any) => void>()

export function configurePracticeRuntime(patch: PracticeHostRuntime) {
  Object.assign(hostRuntime, patch)
}

export function bindPracticeContext(ctx: WorkbenchModuleContext) {
  activeCtxRef = ctx
}

export function dispatchPracticeLiveEvent(ev: any) {
  liveListeners.forEach((fn) => fn(ev))
}

export const OPEN_REF_EVENT = 'dashbord:open-ref'
export const CAP: Record<string, string> = new Proxy(
  {
    CodeRunner: 'code_runner',
    LocalServices: 'local_services',
    FileBrowser: 'file_browser',
    PrivateNet: 'private_net',
  },
  {
    get(target, prop: string) {
      return hostRuntime.CAP?.[prop] ?? (target as any)[prop] ?? prop.toLowerCase()
    },
  },
)

export async function api<T = any>(path: string, init?: ApiRequestInit): Promise<T> {
  if (hostRuntime.api) return hostRuntime.api<T>(path, init)
  const resp = await fetch(path, {
    ...init,
    headers: { 'Content-Type': 'application/json', ...(init?.headers || {}) },
  })
  if (!resp.ok) {
    const err: any = new Error((await resp.text().catch(() => '')) || resp.statusText)
    err.status = resp.status
    throw err
  }
  if (resp.status === 204) return undefined as T
  return resp.json()
}

export function readHash() {
  if (hostRuntime.readHash) return hostRuntime.readHash()
  const raw = (typeof window !== 'undefined' ? window.location.hash : '').replace(/^#/, '')
  const parts = raw.split('/').filter(Boolean)
  return { module: parts[0] || '', tab: parts[1] || '', sub: parts[2] || '', rest: parts.slice(2) }
}

export function writeHash(module: string, tab = '', ...rest: any[]) {
  if (hostRuntime.writeHash) return hostRuntime.writeHash(module, tab, ...rest)
  if (activeCtxRef) {
    activeCtxRef.navigate({ module, tab })
    return
  }
  const h = tab ? `#${module}/${tab}` : `#${module}`
  if (typeof window !== 'undefined' && window.location.hash !== h) {
    window.history.pushState(null, '', h)
  }
}

export function moduleSettingsTab(module: string): string {
  return hostRuntime.moduleSettingsTab ? hostRuntime.moduleSettingsTab(module) : `module:${module}`
}

export function emitSettingsChanged(domain?: any) {
  hostRuntime.emitSettingsChanged?.(domain)
}

export function useShell(): PracticeShellApi {
  if (hostRuntime.useShell) return hostRuntime.useShell()
  return {
    toast: (message: string, tone: any = 'info') => activeCtxRef?.ui.toast({ message, tone }),
    confirm: async (opts: any) => {
      const desc = opts.description || opts.body || ''
      const ok = !activeCtxRef
        ? window.confirm(desc ? `${opts.title}\n\n${desc}` : opts.title)
        : await activeCtxRef.ui.confirm({
            title: opts.title,
            description: desc,
            confirmLabel: opts.confirmText || opts.confirmLabel || '确认',
            tone: opts.danger ? 'danger' : 'primary',
          })
      const confirmed = typeof ok === 'boolean' ? ok : Boolean((ok as any)?.confirmed)
      if (confirmed && opts.onConfirm) await opts.onConfirm()
      return confirmed
    },
    openPanelSettings: () => {},
    openModule: (module: string, hash?: string) => activeCtxRef?.navigate({ module, tab: hash }),
    setModule: (module: string) => activeCtxRef?.navigate({ module }),
  }
}

export function useFeatures() {
  if (hostRuntime.useFeatures) return hostRuntime.useFeatures()
  return { enabled: (id?: string) => id === 'practice' }
}

export function useCapability(cap: string) {
  if (hostRuntime.useCapability) return hostRuntime.useCapability(cap)
  return { available: true, reason: '' }
}

export function useLiveEvent(cb: (ev: any) => void): void
export function useLiveEvent(types: string | string[], cb: (ev: any) => void): void
export function useLiveEvent(a: any, b?: any): void {
  if (hostRuntime.useLiveEvent) {
    if (b === undefined) hostRuntime.useLiveEvent(a)
    else hostRuntime.useLiveEvent(a, b)
    return
  }
  const types = b === undefined ? null : Array.isArray(a) ? a : [a]
  const cb: (ev: any) => void = b === undefined ? a : b
  useEffect(() => {
    const fn = (ev: any) => {
      if (!types || types.includes(ev?.type)) cb(ev)
    }
    liveListeners.add(fn)
    return () => {
      liveListeners.delete(fn)
    }
  }, [cb, types ? types.join(',') : ''])
}

export function useRegisterCommands(key: string, items: CommandItem[] | (() => CommandItem[])) {
  hostRuntime.useRegisterCommands?.(key, items)
}

export function useModuleSettingsTab(...args: any[]) {
  hostRuntime.useModuleSettingsTab?.(...args)
}

export const codelabApi = {
  listRepos: (): Promise<{ items: CodelabRepo[] }> =>
    hostRuntime.codelabApi ? hostRuntime.codelabApi.listRepos() : Promise.resolve({ items: [] }),
}

export function ReposOverview(props: any) {
  if (hostRuntime.ReposOverview) return <hostRuntime.ReposOverview {...props} />
  return <BaseEmptyState title="源码阅读模块未启用" description="" />
}

export function RecommendedView(props: { onAdded: (repo: CodelabRepo) => void; [key: string]: any }) {
  if (hostRuntime.RecommendedView) return <hostRuntime.RecommendedView {...props} />
  return <BaseEmptyState title="源码阅读模块未启用" description="" />
}

export function RepoReader(props: any) {
  if (hostRuntime.RepoReader) return <hostRuntime.RepoReader {...props} />
  return <BaseEmptyState title="源码阅读模块未启用" description="" />
}

export function ShellLayout(props: any) {
  if (hostRuntime.ShellLayout) return <hostRuntime.ShellLayout {...props} />
  return (
    <div style={{ display: 'flex', minHeight: '100%' }}>
      {props.sidebar && <aside style={{ width: 220, flexShrink: 0, borderRight: '1px solid var(--border, #e5e7eb)', padding: 12 }}>{props.sidebar}</aside>}
      <div style={{ flex: 1, minWidth: 0 }}>{props.children}</div>
    </div>
  )
}

export function SidebarNav(props: any) {
  if (hostRuntime.SidebarNav) return <hostRuntime.SidebarNav {...props} />
  return (
    <nav style={{ display: 'flex', flexDirection: 'column', gap: 4 }}>
      {(props.items || []).map((it: NavItem) => (
        <button key={it.id} type="button" onClick={() => props.onSelect?.(it.id)} style={{ padding: '6px 10px', textAlign: 'left', border: 'none', background: 'transparent', cursor: 'pointer' }}>
          {it.label}
        </button>
      ))}
    </nav>
  )
}

export function CodeEditor(props: any) {
  if (hostRuntime.CodeEditor) return <hostRuntime.CodeEditor {...props} />
  return (
    <textarea
      value={props.value ?? ''}
      onChange={(e) => props.onChange?.(e.target.value)}
      readOnly={props.readOnly}
      style={{ width: '100%', minHeight: 240, fontFamily: 'monospace', padding: 12 }}
    />
  )
}

export function Markdown(props: any) {
  if (hostRuntime.Markdown) return <hostRuntime.Markdown {...props} />
  return <pre style={{ whiteSpace: 'pre-wrap' }}>{props.children || props.content || ''}</pre>
}

export function ModuleDisabled(props: any) {
  if (hostRuntime.ModuleDisabled) return <hostRuntime.ModuleDisabled {...props} />
  return <BaseEmptyState title="模块未启用" description={props.message || ''} />
}

export function AIStatusCard(props: any) {
  if (hostRuntime.AIStatusCard) return <hostRuntime.AIStatusCard {...props} />
  return null
}

export function PaneSaveBar(props: any) {
  if (hostRuntime.PaneSaveBar) return <hostRuntime.PaneSaveBar {...props} />
  return null
}

export function Dialog(props: any) {
  const Impl = hostRuntime.Dialog || BaseDialog
  return <Impl {...props} />
}

export function Field(props: any) {
  const Impl = hostRuntime.Field || BaseField
  return <Impl {...props} />
}

export function SettingRow(props: any) {
  const Impl = hostRuntime.SettingRow || BaseSettingRow
  return <Impl {...props} />
}

export function Switch(props: { checked: boolean; onChange: (v: boolean) => void; label?: React.ReactNode; disabled?: boolean; [key: string]: any }) {
  const Impl = (hostRuntime.Switch || BaseSwitch) as React.ComponentType<any>
  return <Impl {...props} />
}

export function Card(props: any) {
  const Impl = hostRuntime.Card || BaseCard
  return <Impl {...props} />
}

export function EmptyState(props: any) {
  const Impl = hostRuntime.EmptyState || BaseEmptyState
  return <Impl {...props} />
}

export function MeterBar(props: any) {
  if (hostRuntime.MeterBar) return <hostRuntime.MeterBar {...props} />
  const pct = Math.max(0, Math.min(100, Number(props.value ?? 0)))
  return (
    <div style={{ height: 6, borderRadius: 3, background: 'var(--border, #e5e7eb)', overflow: 'hidden' }}>
      <div style={{ width: `${pct}%`, height: '100%', background: 'var(--accent, #3b82f6)' }} />
    </div>
  )
}

export function Notice(props: any) {
  const Impl = hostRuntime.Notice || BaseNotice
  return <Impl {...props} />
}

export function Page(props: any) {
  const Impl = hostRuntime.Page || BasePage
  return <Impl {...props} />
}

export function PageHeader(props: any) {
  const Impl = hostRuntime.PageHeader || BasePageHeader
  return <Impl {...props} />
}

export function Pill(props: any) {
  if (hostRuntime.Pill) return <hostRuntime.Pill {...props} />
  return <BaseTag>{props.children}</BaseTag>
}

export function RowMenu(props: any) {
  if (hostRuntime.RowMenu) return <hostRuntime.RowMenu {...props} />
  return null
}

export function SearchField(props: any) {
  const Impl = hostRuntime.SearchField || BaseSearchField
  return <Impl {...props} />
}

export function Segmented<T extends string = string>(props: {
  value: T
  onChange: (v: T) => void
  options: { value: T; label: React.ReactNode; count?: number }[]
  size?: 'sm' | 'md'
  [key: string]: any
}) {
  const Impl = (hostRuntime.Segmented || BaseSegmented) as React.ComponentType<any>
  return <Impl {...props} />
}

export function StatGrid(props: any) {
  if (hostRuntime.StatGrid) return <hostRuntime.StatGrid {...props} />
  return <div style={{ display: 'grid', gridTemplateColumns: 'repeat(auto-fit, minmax(140px, 1fr))', gap: 12 }}>{props.children}</div>
}

export function StatTile(props: any) {
  if (hostRuntime.StatTile) return <hostRuntime.StatTile {...props} />
  return (
    <BaseCard title={props.label}>
      <div style={{ fontSize: 22, fontWeight: 600 }}>{props.value}</div>
    </BaseCard>
  )
}

export function Tag(props: any) {
  const Impl = hostRuntime.Tag || BaseTag
  return <Impl {...props} />
}

export function Toolbar(props: any) {
  const Impl = hostRuntime.Toolbar || BaseToolbar
  return <Impl {...props} />
}

export function Widget(props: any) {
  if (hostRuntime.Widget) return <hostRuntime.Widget {...props} />
  return (
    <BaseCard title={props.title} action={props.action}>
      {props.children}
    </BaseCard>
  )
}
