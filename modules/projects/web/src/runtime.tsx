import React, { useEffect, useRef, useState, type ReactNode } from 'react'
import type { RouteTarget, ToastActionButton, WorkbenchLiveEvent, WorkbenchModuleContext } from '@workbench/sdk'
import { Card as WbCard, Dialog as WbDialog, EmptyState as WbEmptyState, Pill as WbPill, Switch as WbSwitch } from '@workbench/ui'
import { ModuleSidebarLayout, SidebarNav as WbSidebarNav, type SidebarNavItem } from '@workbench/shell'

export type Tone = 'ok' | 'warn' | 'error' | 'info' | 'neutral'
export type NavItem<T extends string = string> = SidebarNavItem<T> & {
  section?: string
  [key: string]: any
}

export interface ArtifactMapping {
  source: string
  target: string
  executable: boolean
}

export interface DockerConfig {
  deploy_mode: string
  image: string
  dockerfile: string
  compose_file: string
  container_name: string
  ports: string[]
  volumes: string[]
  network: string
  restart_policy: string
  command: string
  extra_args: string
  pull_always: boolean
  build_args: Array<{ key: string; value: string }>
}

export interface Project {
  id: string
  name: string
  slug: string
  service_type: string
  description: string
  local_dir: string
  build_command: string
  artifact_mappings: ArtifactMapping[]
  ignore_patterns: string[]
  shared_paths?: Array<{ path: string; mode: string }>
  default_remote_dir: string
  default_exec_start: string
  post_extract_cmd: string
  keep_releases: number
  default_env_vars: Array<{ key: string; value: string }>
  default_docker_config: DockerConfig
  created_at: string
  updated_at: string
  kind?: string
  repo_remote?: string
  github_repo?: string
  default_branch?: string
  git_account_id?: string
  tags?: string[]
  note_id?: string
  archived?: boolean
  pinned?: boolean
  links?: Array<{ label: string; url: string }>
  git?: any
}

export interface Deployment {
  id: string
  project_id: string
  host_id: string
  instance_name: string
  remote_dir: string
  process_mode: string
  service_name: string
  exec_start: string
  run_user: string
  auto_start: boolean
  runtime_status?: string
  last_status_msg?: string
  current_release?: string
  last_deployed_at?: string
  caddy_enabled?: boolean
  caddy_config?: any
  [key: string]: any
}

export interface LiveTask {
  id: string
  kind: string
  module: string
  title: string
  status: string
  stage?: string
  message?: string
  link?: RouteTarget
  started_at: string
  finished_at?: string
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

export const OPEN_REF_EVENT = 'workbench:projects:open-ref'
export const OPEN_TASK_EVENT = 'workbench:projects:open-task'
export const COPY_FAILED = '复制失败，请手动复制'

export const CAP = {
  projectScripts: 'projects.scripts',
  localServices: 'local.services',
  localBuild: 'local.build',
  fileBrowser: 'local.file_browser',
} as const

export interface ProjectsHostRuntime {
  api?: <T = any>(path: string, init?: RequestInit) => Promise<T>
  formatBytes?: (n: number) => string
  streamSSE?: (path: string, body: any, onEvent: (ev: any) => void, signal?: AbortSignal) => Promise<void>
  startPolling?: (fn: () => any, intervalMs: number, opts?: any) => () => void
  useShell?: () => any
  useFeatures?: () => any
  useCapability?: (cap: string) => { available: boolean; reason?: string }
  useLiveEvent?: (cbOrTypes: any, maybeCb?: any) => void
  useRegisterCommands?: (id: string, items: any[]) => void
  useSettingsChanged?: (keyOrCb: any, maybeCb?: any) => void
  emitSettingsChanged?: (key?: any) => void
  moduleSettingsTab?: (moduleId: string) => string
  useModuleLabel?: () => (id: string) => string
  openLink?: (link: any) => void
  readHash?: () => { module: string | null; tab: string; ref?: string }
  writeHash?: (module: string, tab: string, replace?: boolean, ref?: string) => void
  deployTabKey?: (tab: string) => string
  localTabKey?: (tab: string) => string
  chooseDirectory?: (opts: { current?: string; title?: string; onPick: (path: string) => void; fallback: () => void }) => void
  copyText?: (text: string) => Promise<boolean>
  // UI components
  ShellLayout?: React.ComponentType<any>
  SidebarNav?: React.ComponentType<any>
  ModuleFooterSettings?: React.ComponentType<any>
  SlotActionBar?: React.ComponentType<any>
  Dialog?: React.ComponentType<any>
  Field?: React.ComponentType<any>
  Switch?: React.ComponentType<any>
  SettingRow?: React.ComponentType<any>
  Card?: React.ComponentType<any>
  EmptyState?: React.ComponentType<any>
  Notice?: React.ComponentType<any>
  Page?: React.ComponentType<any>
  PageHeader?: React.ComponentType<any>
  Pill?: React.ComponentType<any>
  RowMenu?: React.ComponentType<any>
  SearchField?: React.ComponentType<any>
  Segmented?: React.ComponentType<any>
  Tag?: React.ComponentType<any>
  Toolbar?: React.ComponentType<any>
}

let hostRuntime: ProjectsHostRuntime = {}
let activeCtxRef: WorkbenchModuleContext | null = null
const settingsListeners = new Set<() => void>()
const liveListeners = new Set<(ev: WorkbenchLiveEvent) => void>()

export function configureProjectsRuntime(rt: ProjectsHostRuntime) {
  hostRuntime = { ...hostRuntime, ...rt }
}

export function bindProjectsContext(ctx: WorkbenchModuleContext) {
  activeCtxRef = ctx
}

export function dispatchProjectsLiveEvent(ev: WorkbenchLiveEvent) {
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

export async function streamSSE(path: string, body: any, onEvent: (ev: any) => void, signal?: AbortSignal): Promise<void> {
  if (hostRuntime.streamSSE) return hostRuntime.streamSSE(path, body, onEvent, signal)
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
  while (true) {
    const { done, value } = await reader.read()
    if (done) break
    buf += dec.decode(value, { stream: true })
    const parts = buf.split('\n\n')
    buf = parts.pop() || ''
    for (const part of parts) {
      const line = part.split('\n').find((l) => l.startsWith('data: '))
      if (!line) continue
      try {
        onEvent(JSON.parse(line.slice(6)))
      } catch {
        // ignore
      }
    }
  }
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
    confirm: async (opts: any) => {
      if (activeCtxRef) {
        const res = await activeCtxRef.ui.confirm({
          title: opts.title,
          description: opts.description || '',
          confirmLabel: opts.confirmLabel,
          tone: opts.danger ? 'danger' : 'primary',
        })
        return res.confirmed
      }
      return typeof window !== 'undefined' ? window.confirm(opts.title) : true
    },
    navigate: (mod: string, tab?: string, ref?: string) => {
      if (activeCtxRef) activeCtxRef.navigate({ module: mod, tab, ref })
      else writeHash(mod, tab || '', false, ref)
    },
    theme: activeCtxRef?.theme || 'light',
    activeModule: 'projects',
    activeTab: '',
  }
}

export function useFeatures(): any {
  if (hostRuntime.useFeatures) return hostRuntime.useFeatures()
  return {
    enabled: (id: string) => id === 'projects',
    has: (id: string) => id === 'projects',
    loading: false,
    features: { projects: true },
  }
}

export function useCapability(cap: string): { available: boolean; reason?: string } {
  if (hostRuntime.useCapability) return hostRuntime.useCapability(cap)
  return { available: true }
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

export function useRegisterCommands(id: string, items: any[]) {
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

export function useModuleLabel(): (id: string) => string {
  if (hostRuntime.useModuleLabel) return hostRuntime.useModuleLabel()
  return (id: string) => id
}

export function openLink(link: any) {
  if (hostRuntime.openLink) {
    hostRuntime.openLink(link)
    return
  }
  if (activeCtxRef) {
    activeCtxRef.navigate(link)
    return
  }
  if (link?.module) writeHash(link.module, link.tab || '', false, link.ref)
}

export function readHash(): { module: string | null; tab: string; ref?: string } {
  if (hostRuntime.readHash) return hostRuntime.readHash()
  if (typeof window === 'undefined') return { module: 'projects', tab: '' }
  const raw = window.location.hash.replace(/^#/, '')
  const [pathPart, query] = raw.split('?')
  const segs = (pathPart || '').split('/').filter(Boolean).map(decodeURIComponent)
  const params = new URLSearchParams(query || '')
  return {
    module: segs[0] || 'projects',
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

export function deployTabKey(tab: string): string {
  if (hostRuntime.deployTabKey) return hostRuntime.deployTabKey(tab)
  return `deploy:${tab}`
}

export function localTabKey(tab: string): string {
  if (hostRuntime.localTabKey) return hostRuntime.localTabKey(tab)
  return `local:${tab}`
}

export function chooseDirectory(opts: { current?: string; title?: string; onPick: (path: string) => void; fallback: () => void }): void {
  if (hostRuntime.chooseDirectory) {
    hostRuntime.chooseDirectory(opts)
    return
  }
  opts.fallback()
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

// ---------- UI Bridges ----------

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

export function SidebarNav(props: any) {
  if (hostRuntime.SidebarNav) {
    const C = hostRuntime.SidebarNav
    return <C {...props} />
  }
  return <WbSidebarNav {...props} />
}

export function ModuleFooterSettings(props: { children?: ((close: () => void) => ReactNode) | ReactNode; [key: string]: any }) {
  if (hostRuntime.ModuleFooterSettings) {
    const C = hostRuntime.ModuleFooterSettings
    return <C {...props} />
  }
  return null
}

export function SlotActionBar(props: any) {
  if (hostRuntime.SlotActionBar) {
    const C = hostRuntime.SlotActionBar
    return <C {...props} />
  }
  return null
}

export function Dialog(props: any) {
  if (hostRuntime.Dialog) {
    const C = hostRuntime.Dialog
    return <C {...props} />
  }
  return <WbDialog {...props} />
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

export function Switch(props: any) {
  if (hostRuntime.Switch) {
    const C = hostRuntime.Switch
    return <C {...props} />
  }
  return <WbSwitch {...props} />
}

export function SettingRow(props: any) {
  if (hostRuntime.SettingRow) {
    const C = hostRuntime.SettingRow
    return <C {...props} />
  }
  return (
    <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', gap: 12, padding: '8px 0' }}>
      <div>
        <div style={{ fontSize: 13, fontWeight: 500 }}>{props.label}</div>
        {props.hint && <div style={{ fontSize: 12, color: 'var(--color-muted)' }}>{props.hint}</div>}
      </div>
      <div>{props.children}</div>
    </div>
  )
}

export function Card(props: any) {
  if (hostRuntime.Card) {
    const C = hostRuntime.Card
    return <C {...props} />
  }
  return <WbCard {...props} />
}

export function EmptyState(props: any) {
  if (hostRuntime.EmptyState) {
    const C = hostRuntime.EmptyState
    return <C {...props} />
  }
  return <WbEmptyState {...props} />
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

export function Page(props: any) {
  if (hostRuntime.Page) {
    const C = hostRuntime.Page
    return <C {...props} />
  }
  return <div className={props.className} style={{ padding: 20 }}>{props.children}</div>
}

export function PageHeader(props: any) {
  if (hostRuntime.PageHeader) {
    const C = hostRuntime.PageHeader
    return <C {...props} />
  }
  return (
    <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', marginBottom: 16 }}>
      <div>
        <h2 style={{ fontSize: 18, fontWeight: 600 }}>{props.title}</h2>
        {props.sub && <div style={{ fontSize: 12.5, color: 'var(--color-muted)' }}>{props.sub}</div>}
      </div>
      <div>{props.actions}</div>
    </div>
  )
}

export function Pill(props: any) {
  if (hostRuntime.Pill) {
    const C = hostRuntime.Pill
    return <C {...props} />
  }
  return <WbPill {...props} />
}

export function RowMenu(props: any) {
  if (hostRuntime.RowMenu) {
    const C = hostRuntime.RowMenu
    return <C {...props} />
  }
  const [open, setOpen] = useState(false)
  return (
    <div style={{ position: 'relative', display: 'inline-block' }}>
      <button type="button" className="ui-btn ui-btn-ghost" onClick={() => setOpen((v) => !v)}>⋯</button>
      {open && (
        <div className="ui-card" style={{ position: 'absolute', right: 0, top: '100%', zIndex: 40, minWidth: 140, padding: 4 }}>
          {(props.items || []).map((it: any, i: number) => (
            <button key={i} type="button" className="ui-btn ui-btn-ghost" style={{ width: '100%', justifyContent: 'flex-start' }} onClick={() => { setOpen(false); it.onClick?.() }}>
              {it.label}
            </button>
          ))}
        </div>
      )}
    </div>
  )
}

export function SearchField(props: any) {
  if (hostRuntime.SearchField) {
    const C = hostRuntime.SearchField
    return <C {...props} />
  }
  return (
    <input
      type="search"
      className="ui-input"
      value={props.value || ''}
      placeholder={props.placeholder || '搜索…'}
      onChange={(e) => props.onChange?.(e.target.value)}
    />
  )
}

export function Segmented<T extends string = string>(props: {
  value: T
  options: Array<{ value: T; label: ReactNode; [key: string]: any }>
  onChange: (value: T) => void
  className?: string
  size?: string
  [key: string]: any
}) {
  if (hostRuntime.Segmented) {
    const C = hostRuntime.Segmented
    return <C {...props} />
  }
  return (
    <div style={{ display: 'inline-flex', gap: 4 }}>
      {(props.options || []).map((opt) => (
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

export function Tag(props: any) {
  if (hostRuntime.Tag) {
    const C = hostRuntime.Tag
    return <C {...props} />
  }
  return <span className="ui-pill" style={{ fontSize: 11.5, padding: '2px 7px' }}>{props.children}</span>
}

export function Toolbar(props: any) {
  if (hostRuntime.Toolbar) {
    const C = hostRuntime.Toolbar
    return <C {...props} />
  }
  return <div style={{ display: 'flex', alignItems: 'center', gap: 8, flexWrap: 'wrap', marginBottom: 12 }}>{props.children}</div>
}
