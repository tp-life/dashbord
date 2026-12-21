import React, { useEffect, useState } from 'react'
import type { WorkbenchModuleContext } from '@workbench/sdk'
import {
  Card as BaseCard,
  Dialog as BaseDialog,
  EmptyState as BaseEmptyState,
  Field as BaseField,
  Notice as BaseNotice,
  SearchField as BaseSearchField,
  Segmented as BaseSegmented,
  Switch as BaseSwitch,
  Tag as BaseTag,
} from '@workbench/ui'

export type ApiRequestInit = RequestInit & { timeoutMs?: number }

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

export type CommandSearch = (query: string, signal?: AbortSignal) => Promise<any[]>

export interface AIMessage {
  role: 'user' | 'assistant'
  content: string
  images?: any[]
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

export type VideoPlatform = string
export interface VideoTrack {
  [key: string]: any
}

export interface CollectItem {
  id: string
  title: string
  url: string
  kind?: string
  content?: string
  note?: string
  source: string
  source_label: string
  meta?: Record<string, any>
  tag_ids: string[]
  created_at?: string
  [key: string]: any
}

export interface CollectLookupApi {
  subscribe: (l: () => void) => () => boolean
  source: (src: string) => string | null | undefined
  rss: (articleId: string) => string | null | undefined
  setSource: (src: string, id: string | null) => void
  setRSS: (articleId: string, id: string | null) => void
  invalidate: () => void
}

export interface RSSShellApi {
  toast: (msg: string, tone?: 'info' | 'success' | 'warn' | 'error') => void
  confirm: (opts: any) => any
  openPanelSettings: (tab?: string) => void
  openModule?: (module: string, hash?: string) => void
  setModule?: (module: string) => void
  [key: string]: any
}

export interface RSSHostRuntime {
  api?: <T = any>(path: string, init?: ApiRequestInit) => Promise<T>
  formatTime?: (iso?: string) => string
  fmtAgo?: (iso?: string) => string
  copyText?: (text: string) => Promise<boolean>
  COPY_FAILED?: string
  moduleSettingsTab?: (module: string) => string
  emitSettingsChanged?: (domain?: any) => void
  useSettingsChanged?: (domains: any, cb: () => void) => void
  useShell?: () => RSSShellApi
  useFeatures?: () => { enabled: (id?: string) => boolean; [key: string]: any }
  useLiveEvent?: {
    (cb: (ev: any) => void): void
    (types: string | string[], cb: (ev: any) => void): void
  }
  useRegisterCommands?: (key: string, items: CommandItem[] | (() => CommandItem[])) => void
  useRegisterSearch?: (key: string, fn: any) => void
  useMediaQuery?: (query: string) => boolean
  useAudioPlayer?: () => any
  useVideoPlayer?: () => any
  useViewLater?: () => any
  claimMediaPlayback?: (source: string, stop?: () => void) => void
  onOtherMediaPlay?: (source: string, cb: () => void) => () => void
  reportVoiceActive?: (source: string, active: boolean) => void
  streamSSE?: (url: string, body: any, onDelta: (text: string) => void, signal?: AbortSignal) => Promise<any>
  streamEvents?: (url: string, onEvent: (ev: any) => void, signal?: AbortSignal) => Promise<any>
  aiApi?: { [key: string]: any }
  tokenApi?: {
    list: () => Promise<APIToken[]>
    create: (name: string, scopes: string[]) => Promise<any>
    remove: (id: string) => Promise<any>
    [key: string]: any
  }
  collectApi?: Record<string, (...args: any[]) => Promise<any>>
  collectLookup?: CollectLookupApi
  openCollectItem?: (id: string) => void
  resolveRSSArticle?: (it: Pick<CollectItem, 'id' | 'source'>) => Promise<string | null>
  hostOf?: (url: string) => string
  itemTitle?: (item: any) => string
  excerptPlain?: (item: any) => string
  useCollectTags?: () => any[]
  loadFoliate?: () => Promise<{ makeBook: any; Overlayer: any }>

  // UI kit & shared host components
  ShellLayout?: React.ComponentType<any>
  Card?: React.ComponentType<any>
  Dialog?: React.ComponentType<any>
  EmptyState?: React.ComponentType<any>
  Field?: React.ComponentType<any>
  Notice?: React.ComponentType<any>
  Pill?: React.ComponentType<any>
  SearchField?: React.ComponentType<any>
  Segmented?: React.ComponentType<any>
  Switch?: React.ComponentType<any>
  Tag?: React.ComponentType<any>
  Widget?: React.ComponentType<any>
  SlotActionBar?: React.ComponentType<any>
  SlotCardHost?: React.ComponentType<any>
  GenerateCardsModal?: React.ComponentType<any>
  EpisodePlayerCard?: React.ComponentType<any>
  AIStatusCard?: React.ComponentType<any>
  PaneSaveBar?: React.ComponentType<any>
  CollectButton?: React.ComponentType<any>
  CollectedMark?: React.ComponentType<any>
  TagChip?: React.ComponentType<any>
}

let activeCtxRef: WorkbenchModuleContext | null = null
const hostRuntime: RSSHostRuntime = {}
const liveListeners = new Set<(ev: any) => void>()

export function configureRSSRuntime(patch: RSSHostRuntime) {
  Object.assign(hostRuntime, patch)
}

export function bindRSSContext(ctx: WorkbenchModuleContext) {
  activeCtxRef = ctx
}

export function dispatchRSSLiveEvent(ev: any) {
  liveListeners.forEach((fn) => fn(ev))
}

export const COPY_FAILED = '复制失败，请手动复制'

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

export function formatTime(iso?: string): string {
  if (hostRuntime.formatTime) return hostRuntime.formatTime(iso)
  if (!iso) return ''
  const d = new Date(iso)
  return Number.isNaN(d.getTime()) ? String(iso) : d.toLocaleString()
}

export function fmtAgo(iso?: string): string {
  if (hostRuntime.fmtAgo) return hostRuntime.fmtAgo(iso)
  if (!iso) return ''
  const ts = new Date(iso).getTime()
  if (Number.isNaN(ts)) return String(iso)
  const diff = Math.max(0, Math.floor((Date.now() - ts) / 1000))
  if (diff < 60) return `${diff}秒前`
  if (diff < 3600) return `${Math.floor(diff / 60)}分钟前`
  if (diff < 86400) return `${Math.floor(diff / 3600)}小时前`
  return `${Math.floor(diff / 86400)}天前`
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

export function moduleSettingsTab(module: string): string {
  return hostRuntime.moduleSettingsTab ? hostRuntime.moduleSettingsTab(module) : `module:${module}`
}

export function emitSettingsChanged(domain?: any) {
  hostRuntime.emitSettingsChanged?.(domain)
}

export function useSettingsChanged(domains: any, cb: () => void) {
  hostRuntime.useSettingsChanged?.(domains, cb)
}

export function useShell(): RSSShellApi {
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
  return { enabled: (id?: string) => id === 'rss' || id === 'books' }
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

export function useRegisterSearch(key: string, fn: any) {
  hostRuntime.useRegisterSearch?.(key, fn)
}

export function useMediaQuery(query: string): boolean {
  if (hostRuntime.useMediaQuery) return hostRuntime.useMediaQuery(query)
  const [match, setMatch] = useState(() => (typeof window !== 'undefined' ? window.matchMedia(query).matches : false))
  useEffect(() => {
    if (typeof window === 'undefined') return
    const mq = window.matchMedia(query)
    const on = () => setMatch(mq.matches)
    on()
    mq.addEventListener?.('change', on)
    return () => mq.removeEventListener?.('change', on)
  }, [query])
  return match
}

export function useAudioPlayer() {
  if (hostRuntime.useAudioPlayer) return hostRuntime.useAudioPlayer()
  return { play: () => {}, current: null, playing: false, pause: () => {}, toggle: () => {} }
}

export function useVideoPlayer() {
  if (hostRuntime.useVideoPlayer) return hostRuntime.useVideoPlayer()
  return { play: () => {}, current: null, open: () => {} }
}

export function useViewLater() {
  if (hostRuntime.useViewLater) return hostRuntime.useViewLater()
  return { items: [], count: 0, toggle: () => Promise.resolve(), has: () => false, open: () => {} }
}

export function claimMediaPlayback(source: string, stop?: () => void) {
  hostRuntime.claimMediaPlayback?.(source, stop)
}

export function onOtherMediaPlay(source: string, cb: () => void): () => void {
  return hostRuntime.onOtherMediaPlay ? hostRuntime.onOtherMediaPlay(source, cb) : () => {}
}

export function reportVoiceActive(source: string, active: boolean) {
  hostRuntime.reportVoiceActive?.(source, active)
}

export async function streamSSE(url: string, body: any, onDelta: (text: string) => void, signal?: AbortSignal): Promise<any> {
  if (hostRuntime.streamSSE) return hostRuntime.streamSSE(url, body, onDelta, signal)
  throw new Error('AI streaming not configured')
}

export async function streamEvents(url: string, onEvent: (ev: any) => void, signal?: AbortSignal): Promise<any> {
  if (hostRuntime.streamEvents) return hostRuntime.streamEvents(url, onEvent, signal)
  throw new Error('AI streaming not configured')
}

export const aiApi: Record<string, any> = new Proxy(
  {},
  {
    get(_target, prop: string) {
      return hostRuntime.aiApi?.[prop] ?? (() => Promise.reject(new Error('AI API not configured')))
    },
  },
)

export const tokenApi = {
  list: () => (hostRuntime.tokenApi ? hostRuntime.tokenApi.list() : Promise.resolve([])),
  create: (name: string, scopes: string[]) =>
    hostRuntime.tokenApi ? hostRuntime.tokenApi.create(name, scopes) : Promise.reject(new Error('API Token 未启用')),
  remove: (id: string) =>
    hostRuntime.tokenApi ? hostRuntime.tokenApi.remove(id) : Promise.reject(new Error('API Token 未启用')),
}

export const collectApi: Record<string, (...args: any[]) => Promise<any>> = new Proxy(
  {} as Record<string, (...args: any[]) => Promise<any>>,
  {
    get(_target, prop: string) {
      return hostRuntime.collectApi?.[prop] ?? (() => Promise.resolve(null))
    },
  },
)

export const collectLookup: CollectLookupApi = {
  subscribe: (l) => (hostRuntime.collectLookup ? hostRuntime.collectLookup.subscribe(l) : () => false),
  source: (src) => hostRuntime.collectLookup?.source(src),
  rss: (articleId) => hostRuntime.collectLookup?.rss(articleId),
  setSource: (src, id) => hostRuntime.collectLookup?.setSource(src, id),
  setRSS: (articleId, id) => hostRuntime.collectLookup?.setRSS(articleId, id),
  invalidate: () => hostRuntime.collectLookup?.invalidate(),
}

export function openCollectItem(id: string) {
  hostRuntime.openCollectItem?.(id)
}

export function resolveRSSArticle(it: Pick<CollectItem, 'id' | 'source'>): Promise<string | null> {
  return hostRuntime.resolveRSSArticle ? hostRuntime.resolveRSSArticle(it) : Promise.resolve(null)
}

export function hostOf(url: string): string {
  if (hostRuntime.hostOf) return hostRuntime.hostOf(url)
  try {
    return url ? new URL(url).hostname : ''
  } catch {
    return ''
  }
}

export function itemTitle(item: any): string {
  if (hostRuntime.itemTitle) return hostRuntime.itemTitle(item)
  return item?.title || item?.url || ''
}

export function excerptPlain(item: any): string {
  if (hostRuntime.excerptPlain) return hostRuntime.excerptPlain(item)
  return String(item?.content || '').slice(0, 240)
}

export function useCollectTags(): any[] {
  if (hostRuntime.useCollectTags) return hostRuntime.useCollectTags()
  return []
}

export async function loadFoliate(): Promise<{ makeBook: any; Overlayer: any }> {
  if (hostRuntime.loadFoliate) return hostRuntime.loadFoliate()
  throw new Error('EPUB 渲染引擎未配置')
}

// UI primitives & host components
export function ShellLayout(props: any) {
  if (hostRuntime.ShellLayout) return <hostRuntime.ShellLayout {...props} />
  return (
    <div style={{ display: 'flex', minHeight: '100%' }}>
      {props.sidebar && <aside style={{ width: 240, flexShrink: 0, borderRight: '1px solid var(--border, #e5e7eb)', padding: 12 }}>{props.sidebar}</aside>}
      <div style={{ flex: 1, minWidth: 0 }}>{props.children}</div>
    </div>
  )
}

export function Card(props: any) {
  const Impl = hostRuntime.Card || BaseCard
  return <Impl {...props} />
}

export function Dialog(props: any) {
  const Impl = hostRuntime.Dialog || BaseDialog
  return <Impl {...props} />
}

export function EmptyState(props: any) {
  const Impl = hostRuntime.EmptyState || BaseEmptyState
  return <Impl {...props} />
}

export function Field(props: any) {
  const Impl = hostRuntime.Field || BaseField
  return <Impl {...props} />
}

export function Notice(props: any) {
  const Impl = hostRuntime.Notice || BaseNotice
  return <Impl {...props} />
}

export function Pill(props: any) {
  if (hostRuntime.Pill) return <hostRuntime.Pill {...props} />
  return <BaseTag>{props.children}</BaseTag>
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

export function Switch(props: { checked: boolean; onChange: (v: boolean) => void; label?: React.ReactNode; disabled?: boolean; [key: string]: any }) {
  const Impl = (hostRuntime.Switch || BaseSwitch) as React.ComponentType<any>
  return <Impl {...props} />
}

export function Tag(props: any) {
  const Impl = hostRuntime.Tag || BaseTag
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

export function SlotCardHost(props: any) {
  if (hostRuntime.SlotCardHost) return <hostRuntime.SlotCardHost {...props} />
  return null
}

export function GenerateCardsModal(props: any) {
  if (hostRuntime.GenerateCardsModal) return <hostRuntime.GenerateCardsModal {...props} />
  return null
}

export function EpisodePlayerCard(props: any) {
  if (hostRuntime.EpisodePlayerCard) return <hostRuntime.EpisodePlayerCard {...props} />
  return null
}

export function AIStatusCard(props: any) {
  if (hostRuntime.AIStatusCard) return <hostRuntime.AIStatusCard {...props} />
  return null
}

export function PaneSaveBar(props: any) {
  if (hostRuntime.PaneSaveBar) return <hostRuntime.PaneSaveBar {...props} />
  return null
}

export function CollectButton(props: any) {
  if (hostRuntime.CollectButton) return <hostRuntime.CollectButton {...props} />
  return null
}

export function CollectedMark(props: any) {
  if (hostRuntime.CollectedMark) return <hostRuntime.CollectedMark {...props} />
  return null
}

export function TagChip(props: any) {
  if (hostRuntime.TagChip) return <hostRuntime.TagChip {...props} />
  return <BaseTag>{props.tag?.name || props.name || ''}</BaseTag>
}
