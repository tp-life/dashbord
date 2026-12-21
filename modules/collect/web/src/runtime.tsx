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
  Toolbar as BaseToolbar,
} from '@workbench/ui'

export type ApiRequestInit = RequestInit & { timeoutMs?: number }

export interface NavItem<T extends string = string> {
  id: T
  label: string
  icon?: React.ComponentType<{ size?: number; className?: string }>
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

export interface SearchHit {
  id: string
  title: string
  sub?: string
  meta?: string
  group?: string
  run: () => void
  [key: string]: any
}

export interface APIToken {
  id: string
  name: string
  prefix?: string
  scopes: string[]
  created_at?: string
  last_used_at?: string | null
  [key: string]: any
}

export interface ExtensionScopeDef {
  scope: string
  label: string
  desc?: string
  feature?: string
  later?: boolean
  [key: string]: any
}

export interface SelectionAction {
  label: string
  icon?: React.ComponentType<{ size?: number; className?: string }>
  run: (text: string, range?: Range) => void
}

export interface CollectShellApi {
  toast: (msg: string, tone?: 'info' | 'success' | 'warn' | 'error') => void
  confirm: (opts: {
    title: string
    description?: string
    body?: string
    confirmText?: string
    confirmLabel?: string
    danger?: boolean
    onConfirm?: () => any
    [key: string]: any
  }) => any
  openSettings?: (tab?: string) => void
  openPanelSettings: (tab?: string) => void
  openModule?: (module: string, hash?: string) => void
  setModule?: (module: string) => void
  navigate?: (module: string, hash?: string) => void
  [key: string]: any
}

export interface CollectHostRuntime {
  api?: <T = any>(path: string, init?: ApiRequestInit) => Promise<T>
  formatBytes?: (n: number) => string
  formatTime?: (iso?: string) => string
  copyText?: (text: string) => Promise<boolean>
  COPY_FAILED?: string
  LOCATION_EVENT?: string
  writeHash?: (module: string, tab?: string, ...rest: any[]) => void
  openLink?: (target?: any) => void
  moduleSettingsTab?: (module: string) => string
  emitSettingsChanged?: (domain?: any) => void
  useSettingsChanged?: (domains: any, cb: () => void) => void
  useShell?: () => CollectShellApi
  useFeatures?: () => { enabled: (id?: string) => boolean; [key: string]: any }
  useLiveEvent?: {
    (cb: (ev: any) => void): void
    (types: string | string[], cb: (ev: any) => void): void
  }
  useRegisterCommands?: (key: string, items: CommandItem[] | (() => CommandItem[])) => void
  useRegisterSearch?: (key: string, fn: (q: string) => Promise<SearchHit[]> | SearchHit[]) => void
  useAudioPlayer?: () => any
  useVideoPlayer?: () => any
  streamSSE?: (
    url: string,
    body: any,
    onDelta: (text: string) => void,
    signal?: AbortSignal,
  ) => Promise<any>

  // UI kit & layout
  ShellLayout?: React.ComponentType<any>
  SidebarNav?: React.ComponentType<any>
  Card?: React.ComponentType<any>
  EmptyState?: React.ComponentType<any>
  Notice?: React.ComponentType<any>
  Page?: React.ComponentType<any>
  PageHeader?: React.ComponentType<any>
  RowMenu?: React.ComponentType<any>
  SearchField?: React.ComponentType<any>
  Segmented?: React.ComponentType<any>
  Toolbar?: React.ComponentType<any>
  Dialog?: React.ComponentType<any>
  Drawer?: React.ComponentType<any>
  Field?: React.ComponentType<any>
  SettingRow?: React.ComponentType<any>
  Switch?: React.ComponentType<any>
  Widget?: React.ComponentType<any>
  SlotActionBar?: React.ComponentType<any>

  // Optional cross-module integrations (assets / practice / rss / books / api tokens)
  SaveFromCollectModal?: React.ComponentType<{
    collectItemId: string
    title: string
    onClose: () => void
    onSaved?: (saved: any) => void
    onNotify?: any
    [key: string]: any
  }>
  GenerateCardsModal?: React.ComponentType<any>
  CompanionPanel?: React.ComponentType<any>
  SELECTION_PROMPTS?: { translate: string; explain: string; [key: string]: string }
  useSelectionToolbar?: (actions: SelectionAction[] | ((text: string) => SelectionAction[])) => { attach: (el: HTMLElement | null) => void; toolbar: React.ReactNode }
  openArticle?: (id: string) => void
  booksFromCollect?: (itemId: string) => Promise<{ book: { id: string } }>
  videoApi?: { study: (body: any) => Promise<any>; [key: string]: any }
  rssApi?: { settings: () => Promise<any>; [key: string]: any }
  tokenApi?: {
    list: () => Promise<APIToken[]>
    create: (name: string, scopes: string[]) => Promise<any>
    remove: (id: string) => Promise<any>
  }
  EXTENSION_SCOPES?: ExtensionScopeDef[]
  extensionScopeLabel?: (scope: string) => string | undefined
}

let activeCtxRef: WorkbenchModuleContext | null = null
const hostRuntime: CollectHostRuntime = {}
const liveListeners = new Set<(ev: any) => void>()

export function configureCollectRuntime(patch: CollectHostRuntime) {
  Object.assign(hostRuntime, patch)
}

export function bindCollectContext(ctx: WorkbenchModuleContext) {
  activeCtxRef = ctx
}

export function dispatchCollectLiveEvent(ev: any) {
  liveListeners.forEach((fn) => fn(ev))
}

export const COPY_FAILED = '复制失败，请手动复制'
export const LOCATION_EVENT = 'workbench:location'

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

export function formatBytes(n: number): string {
  if (hostRuntime.formatBytes) return hostRuntime.formatBytes(n)
  if (!Number.isFinite(n) || n <= 0) return '0 B'
  const units = ['B', 'KB', 'MB', 'GB', 'TB']
  let v = n
  let i = 0
  while (v >= 1024 && i < units.length - 1) {
    v /= 1024
    i++
  }
  return `${v >= 10 || i === 0 ? v.toFixed(0) : v.toFixed(1)} ${units[i]}`
}

export function formatTime(iso?: string): string {
  if (hostRuntime.formatTime) return hostRuntime.formatTime(iso)
  if (!iso) return ''
  const d = new Date(iso)
  return Number.isNaN(d.getTime()) ? String(iso) : d.toLocaleString()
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

export function writeHash(module: string, tab = '', ...rest: any[]) {
  if (hostRuntime.writeHash) return hostRuntime.writeHash(module, tab, ...rest)
  if (activeCtxRef) {
    activeCtxRef.navigate({ module, tab })
    return
  }
  const h = tab ? `#${module}/${tab}` : `#${module}`
  if (typeof window !== 'undefined' && window.location.hash !== h) {
    window.history.pushState(null, '', h)
    window.dispatchEvent(new Event(LOCATION_EVENT))
  }
}

export function openLink(target?: any) {
  if (hostRuntime.openLink) return hostRuntime.openLink(target)
  if (typeof target === 'string' && typeof window !== 'undefined') {
    window.open(target, '_blank', 'noopener,noreferrer')
  } else if (target && typeof target === 'object' && target.module) {
    activeCtxRef?.navigate({ module: target.module, tab: target.tab })
  }
}

export function moduleSettingsTab(module: string): string {
  return hostRuntime.moduleSettingsTab ? hostRuntime.moduleSettingsTab(module) : `module:${module}`
}

export function emitSettingsChanged(domain?: any) {
  hostRuntime.emitSettingsChanged?.(domain)
}

export function useSettingsChanged(domains: any, cb: () => void) {
  if (hostRuntime.useSettingsChanged) {
    hostRuntime.useSettingsChanged(domains, cb)
  }
}

export function useShell(): CollectShellApi {
  if (hostRuntime.useShell) return hostRuntime.useShell()
  return {
    toast: (message: string, tone: any = 'info') => {
      activeCtxRef?.ui.toast({ message, tone })
    },
    confirm: async (opts) => {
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
    openSettings: () => {},
    openPanelSettings: () => {},
    openModule: (module: string, hash?: string) => {
      activeCtxRef?.navigate({ module, tab: hash })
    },
    setModule: (module: string) => {
      activeCtxRef?.navigate({ module })
    },
  }
}

export function useFeatures() {
  if (hostRuntime.useFeatures) return hostRuntime.useFeatures()
  return { enabled: (id?: string) => id === 'collect' }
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

export function useRegisterSearch(key: string, fn: (q: string) => Promise<SearchHit[]> | SearchHit[]) {
  hostRuntime.useRegisterSearch?.(key, fn)
}

export function useAudioPlayer() {
  if (hostRuntime.useAudioPlayer) return hostRuntime.useAudioPlayer()
  return { play: () => {}, current: null, playing: false, pause: () => {}, toggle: () => {} }
}

export function useVideoPlayer() {
  if (hostRuntime.useVideoPlayer) return hostRuntime.useVideoPlayer()
  return { play: () => {}, current: null, open: () => {} }
}

export async function streamSSE(
  url: string,
  body: any,
  onDelta: (text: string) => void,
  signal?: AbortSignal,
): Promise<any> {
  if (hostRuntime.streamSSE) return hostRuntime.streamSSE(url, body, onDelta, signal)
  const resp = await fetch(url, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: body === undefined ? undefined : JSON.stringify(body),
    signal,
  })
  if (!resp.ok || !resp.body) {
    const err: any = new Error((await resp.text().catch(() => '')) || resp.statusText)
    err.status = resp.status
    throw err
  }
  const reader = resp.body.getReader()
  const dec = new TextDecoder()
  let buf = ''
  let eventName = 'message'
  let donePayload: any = null
  while (true) {
    const { done, value } = await reader.read()
    if (done) break
    buf += dec.decode(value, { stream: true })
    const lines = buf.split('\n')
    buf = lines.pop() || ''
    for (const line of lines) {
      if (line.startsWith('event:')) eventName = line.slice(6).trim()
      else if (line.startsWith('data:')) {
        try {
          const data = JSON.parse(line.slice(5).trim())
          if (eventName === 'delta') onDelta(data.text || '')
          else if (eventName === 'done') donePayload = data
          else if (eventName === 'error') throw new Error(data.error || 'AI error')
        } catch (e) {
          if (eventName === 'error') throw e
        }
      }
    }
  }
  return donePayload
}

// UI primitives (flagship host override -> @workbench/ui fallback)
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
        <button
          key={it.id}
          type="button"
          onClick={() => props.onSelect?.(it.id)}
          style={{
            display: 'flex',
            justifyContent: 'space-between',
            padding: '6px 10px',
            borderRadius: 6,
            border: 'none',
            background: props.active === it.id ? 'var(--accent-soft, rgba(59,130,246,.12))' : 'transparent',
            cursor: 'pointer',
            textAlign: 'left',
          }}
        >
          <span>{it.label}</span>
          {it.count != null && <span style={{ opacity: 0.65 }}>{it.count}</span>}
        </button>
      ))}
    </nav>
  )
}

export function Card(props: any) {
  const Impl = hostRuntime.Card || BaseCard
  return <Impl {...props} />
}

export function EmptyState(props: any) {
  const Impl = hostRuntime.EmptyState || BaseEmptyState
  return <Impl {...props} />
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

export function RowMenu(props: any) {
  if (hostRuntime.RowMenu) return <hostRuntime.RowMenu {...props} />
  return (
    <div style={{ display: 'inline-flex', gap: 4 }}>
      {(props.items || []).map((it: any, idx: number) =>
        it?.sep ? null : (
          <button key={idx} type="button" className="btn btn-sm" onClick={() => it.onClick?.()}>
            {it.label}
          </button>
        ),
      )}
    </div>
  )
}

export function SearchField(props: any) {
  const Impl = hostRuntime.SearchField || BaseSearchField
  return <Impl {...props} />
}

export function Segmented<T extends string = string>(props: {
  value: T
  onChange: (v: T) => void
  options: { value: T; label: React.ReactNode }[]
  size?: 'sm' | 'md'
  [key: string]: any
}) {
  const Impl = (hostRuntime.Segmented || BaseSegmented) as React.ComponentType<any>
  return <Impl {...props} />
}

export function Toolbar(props: any) {
  const Impl = hostRuntime.Toolbar || BaseToolbar
  return <Impl {...props} />
}

export function Dialog(props: any) {
  const Impl = hostRuntime.Dialog || BaseDialog
  return <Impl {...props} />
}

export function Drawer(props: any) {
  if (hostRuntime.Drawer) return <hostRuntime.Drawer {...props} />
  if (!props.open) return null
  return <BaseDialog open={props.open} onClose={props.onClose} title={props.title} footer={props.footer}>{props.children}</BaseDialog>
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

export function Widget(props: any) {
  if (hostRuntime.Widget) return <hostRuntime.Widget {...props} />
  return (
    <BaseCard title={props.title} action={props.action}>
      {props.children}
    </BaseCard>
  )
}

export function SlotActionBar(props: any) {
  if (hostRuntime.SlotActionBar) return <hostRuntime.SlotActionBar {...props} />
  return null
}

// Optional cross-module bridges
export function SaveFromCollectModal(props: { collectItemId: string; title: string; onClose: () => void; onSaved?: (saved: any) => void; onNotify?: any; [key: string]: any }) {
  if (hostRuntime.SaveFromCollectModal) return <hostRuntime.SaveFromCollectModal {...props} />
  return null
}

export function GenerateCardsModal(props: any) {
  if (hostRuntime.GenerateCardsModal) return <hostRuntime.GenerateCardsModal {...props} />
  return null
}

export function CompanionPanel(props: any) {
  if (hostRuntime.CompanionPanel) return <hostRuntime.CompanionPanel {...props} />
  return null
}

export const SELECTION_PROMPTS = {
  get translate() {
    return hostRuntime.SELECTION_PROMPTS?.translate || '请将这段内容翻译成简体中文。'
  },
  get explain() {
    return hostRuntime.SELECTION_PROMPTS?.explain || '请简明解释这段内容的核心含义。'
  },
}

export function useSelectionToolbar(actions: SelectionAction[] | ((text: string) => SelectionAction[])) {
  if (hostRuntime.useSelectionToolbar) return hostRuntime.useSelectionToolbar(actions)
  return { attach: () => {}, toolbar: null as React.ReactNode }
}

export function openArticle(id: string) {
  hostRuntime.openArticle?.(id)
}

export async function booksFromCollect(itemId: string): Promise<{ book: { id: string } }> {
  if (hostRuntime.booksFromCollect) return hostRuntime.booksFromCollect(itemId)
  throw new Error('书架模块未启用')
}

export const videoApi = {
  study: (body: any) => (hostRuntime.videoApi ? hostRuntime.videoApi.study(body) : Promise.reject(new Error('阅读模块未启用'))),
}

export const rssApi = {
  settings: () => (hostRuntime.rssApi ? hostRuntime.rssApi.settings() : Promise.resolve({})),
}

export const tokenApi = {
  list: () => (hostRuntime.tokenApi ? hostRuntime.tokenApi.list() : Promise.resolve([])),
  create: (name: string, scopes: string[]) =>
    hostRuntime.tokenApi ? hostRuntime.tokenApi.create(name, scopes) : Promise.reject(new Error('API Token 未启用')),
  remove: (id: string) =>
    hostRuntime.tokenApi ? hostRuntime.tokenApi.remove(id) : Promise.reject(new Error('API Token 未启用')),
}

export function getExtensionScopes(): ExtensionScopeDef[] {
  return hostRuntime.EXTENSION_SCOPES || []
}

export function extensionScopeLabel(scope: string): string | undefined {
  return hostRuntime.extensionScopeLabel?.(scope)
}
