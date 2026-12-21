/* eslint-disable @typescript-eslint/no-explicit-any */
// Host runtime for this module's UI: the flagship shell injects its api client, hooks and UI kit
// (web/src/shell/deployHost); other hosts can inject their own through configureDeployRuntime.
// Bindings are ES live bindings, so injected values are seen by every importer.
import React from 'react'

export * from './hostTypes'
import type { EnvVar } from './hostTypes'

function missing(name: string): any {
  throw new Error(`[deploy] host runtime does not provide ${name}`)
}

function missingComponent(name: string) {
  return function MissingHostComponent(props: any) {
    return React.createElement('div', { className: 'text-[12px] text-muted', 'data-missing-host-component': name }, props?.children ?? null)
  }
}

async function fallbackApi<T = any>(path: string, init?: any): Promise<T> {
  const headers = new Headers(init?.headers || {})
  if (init?.body && !(init.body instanceof FormData) && !headers.has('Content-Type')) headers.set('Content-Type', 'application/json')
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

function fallbackFormatBytes(n: number): string {
  if (!Number.isFinite(n)) return '-'
  const u = ['B', 'KB', 'MB', 'GB', 'TB']
  let i = 0
  while (n >= 1024 && i < u.length - 1) {
    n /= 1024
    i++
  }
  return `${n.toFixed(i ? 1 : 0)} ${u[i]}`
}

export interface HostConfirmState {
  title: string
  description: string
  impactItems?: string[]
  impactTitle?: string
  options?: { id: string; label: string; hint?: string; defaultChecked?: boolean; danger?: boolean }[]
  confirmLabel?: string
  danger?: boolean
  scene?: string
  onConfirm: (checked: Record<string, boolean>) => Promise<void> | void
  onCancel?: () => void
}

export interface HostShellApi {
  notify: (msg: string, opts?: any) => void
  confirm: (state: HostConfirmState) => void
  /** Registered external connectors (only id/enabled are read here). */
  connectors: { id: string; enabled: boolean; [key: string]: any }[]
  [key: string]: any
}

export interface HostLiveMessage {
  seq?: number
  type: string
  [key: string]: any
}

function fallbackUseShell(): HostShellApi {
  return {
    notify: (msg: string) => console.info(msg),
    confirm: (opts: HostConfirmState) => {
      if (window.confirm(opts.title || '确认操作？')) void opts.onConfirm({})
      else opts.onCancel?.()
    },
    openModule: () => {},
    connectors: [],
  }
}

export let AUTH_LOST_EVENT: string = 'dashbord:auth-lost'
export let AlertsBar: any = missingComponent("AlertsBar")
export let CAP: any = {}
export let Card: any = missingComponent("Card")
export let DEPLOY_HOST_EVENT: any = {}
export let DEPLOY_PROJECT_EVENT: any = {}
export let Dialog: any = missingComponent("Dialog")
export let EXIT_MS: any = {}
export let EmptyState: any = missingComponent("EmptyState")
export let EnvVarsEditor: (props: { title: string; subtitle?: string; value: EnvVar[]; onChange: (next: EnvVar[]) => void; inherited?: EnvVar[] }) => any = missingComponent("EnvVarsEditor") as any
export let LOCAL_HOST_ID: any = {}
export let LazyMount: any = missingComponent("LazyMount")
export let MeterStat: any = missingComponent("MeterStat")
export let ModalShell: any = missingComponent("ModalShell")
export let Notice: any = missingComponent("Notice")
export let OPEN_REF_EVENT: string = 'dashbord:open-ref'
export let OPEN_TASK_EVENT: any = {}
export let Page: any = missingComponent("Page")
export let PageHeader: any = missingComponent("PageHeader")
export let Pill: any = missingComponent("Pill")
export let RowMenu: any = missingComponent("RowMenu")
export let SearchField: any = missingComponent("SearchField")
export let Segmented: <T extends string>(props: { options: { value: T; label: string; count?: number }[]; value: T; onChange: (v: T) => void }) => any = missingComponent("Segmented") as any
export let StatGrid: any = missingComponent("StatGrid")
export let StatTile: any = missingComponent("StatTile")
export let StatusDot: any = missingComponent("StatusDot")
export let Switch: (props: { checked: boolean; onChange: (checked: boolean) => void; busy?: boolean; disabled?: boolean; label: string }) => any = missingComponent("Switch") as any
export let Tag: any = missingComponent("Tag")
export let Toolbar: any = missingComponent("Toolbar")
export let api: <T = any>(path: string, init?: any) => Promise<T> = fallbackApi
export let copyText: (text: string) => Promise<boolean> = async (text: string) => { try { await navigator.clipboard.writeText(text); return true } catch { return false } }
export let formatBytes: (n: number) => string = fallbackFormatBytes
export let formatTime: (iso?: string) => string = (iso?: string) => (iso ? new Date(iso).toLocaleString() : "")
export let getCaddyFileKey: (...args: any[]) => any = (..._args: any[]) => missing("getCaddyFileKey")
export let getCaddyLiveUrl: (...args: any[]) => any = (..._args: any[]) => missing("getCaddyLiveUrl")
export let isLocalHost: (...args: any[]) => any = (..._args: any[]) => missing("isLocalHost")
export let isPrivateIP: (...args: any[]) => any = (..._args: any[]) => missing("isPrivateIP")
export let openDeployHost: (...args: any[]) => any = (..._args: any[]) => missing("openDeployHost")
export let openLink: (...args: any[]) => any = (..._args: any[]) => missing("openLink")
export let startPolling: (fn: () => unknown, ms: number, opts?: any) => () => void = (fn: any, ms: number) => { const t = setInterval(fn, ms); return () => clearInterval(t) }
export let useCapability: (cap: any) => any = () => ({ available: true, reason: "" })
export let useEscape: (...args: any[]) => void = () => {}
export let useFocusTrap: (...args: any[]) => any = () => undefined
export let useFormGuard: (active: boolean, onClose: () => void, escEnabled?: boolean) => { requestClose: () => void; formProps: any } = (_a: boolean, onClose: () => void) => ({ requestClose: onClose, formProps: {} })
export let useHostInfo: (...args: any[]) => any = () => missing("useHostInfo")
export let useHostLabel: () => { label: string; isLocal: boolean } = () => ({ label: "本机", isLocal: true })
export let useLive: (...args: any[]) => any = () => missing("useLive")
export let useLiveEvent: (handler: (m: HostLiveMessage) => void) => void = () => {}
export let useModuleLabel: (...args: any[]) => any = () => missing("useModuleLabel")
export let usePresence: (...args: any[]) => any = () => missing("usePresence")
export let useRegisterCommands: (id: string, items: any[]) => void = () => {}
export let useSettingsChanged: (domains: any, handler: () => void) => void = () => {}
export let useShell: () => HostShellApi = fallbackUseShell
/** Marks a project as a deployable service in the host's project registry (项目 kind=deploy). */
export let markProjectDeployable: (projectId: string) => Promise<void> = async () => {}
export let wsUrl: (path: string) => string = (path: string) => (location.protocol === 'https:' ? 'wss://' : 'ws://') + location.host + path

export interface DeployHostRuntime {
  markProjectDeployable?: (projectId: string) => Promise<void>
  AUTH_LOST_EVENT?: any
  AlertsBar?: any
  CAP?: any
  Card?: any
  DEPLOY_HOST_EVENT?: any
  DEPLOY_PROJECT_EVENT?: any
  Dialog?: any
  EXIT_MS?: any
  EmptyState?: any
  EnvVarsEditor?: any
  LOCAL_HOST_ID?: any
  LazyMount?: any
  MeterStat?: any
  ModalShell?: any
  Notice?: any
  OPEN_REF_EVENT?: any
  OPEN_TASK_EVENT?: any
  Page?: any
  PageHeader?: any
  Pill?: any
  RowMenu?: any
  SearchField?: any
  Segmented?: any
  StatGrid?: any
  StatTile?: any
  StatusDot?: any
  Switch?: any
  Tag?: any
  Toolbar?: any
  api?: any
  copyText?: any
  formatBytes?: any
  formatTime?: any
  getCaddyFileKey?: any
  getCaddyLiveUrl?: any
  isLocalHost?: any
  isPrivateIP?: any
  openDeployHost?: any
  openLink?: any
  startPolling?: any
  useCapability?: any
  useEscape?: any
  useFocusTrap?: any
  useFormGuard?: any
  useHostInfo?: any
  useHostLabel?: any
  useLive?: any
  useLiveEvent?: any
  useModuleLabel?: any
  usePresence?: any
  useRegisterCommands?: any
  useSettingsChanged?: any
  useShell?: any
  wsUrl?: any
}

export function configureDeployRuntime(r: DeployHostRuntime) {
  if (r.AUTH_LOST_EVENT !== undefined) AUTH_LOST_EVENT = r.AUTH_LOST_EVENT
  if (r.AlertsBar !== undefined) AlertsBar = r.AlertsBar
  if (r.CAP !== undefined) CAP = r.CAP
  if (r.Card !== undefined) Card = r.Card
  if (r.DEPLOY_HOST_EVENT !== undefined) DEPLOY_HOST_EVENT = r.DEPLOY_HOST_EVENT
  if (r.DEPLOY_PROJECT_EVENT !== undefined) DEPLOY_PROJECT_EVENT = r.DEPLOY_PROJECT_EVENT
  if (r.Dialog !== undefined) Dialog = r.Dialog
  if (r.EXIT_MS !== undefined) EXIT_MS = r.EXIT_MS
  if (r.EmptyState !== undefined) EmptyState = r.EmptyState
  if (r.EnvVarsEditor !== undefined) EnvVarsEditor = r.EnvVarsEditor
  if (r.LOCAL_HOST_ID !== undefined) LOCAL_HOST_ID = r.LOCAL_HOST_ID
  if (r.LazyMount !== undefined) LazyMount = r.LazyMount
  if (r.MeterStat !== undefined) MeterStat = r.MeterStat
  if (r.ModalShell !== undefined) ModalShell = r.ModalShell
  if (r.Notice !== undefined) Notice = r.Notice
  if (r.OPEN_REF_EVENT !== undefined) OPEN_REF_EVENT = r.OPEN_REF_EVENT
  if (r.OPEN_TASK_EVENT !== undefined) OPEN_TASK_EVENT = r.OPEN_TASK_EVENT
  if (r.Page !== undefined) Page = r.Page
  if (r.PageHeader !== undefined) PageHeader = r.PageHeader
  if (r.Pill !== undefined) Pill = r.Pill
  if (r.RowMenu !== undefined) RowMenu = r.RowMenu
  if (r.SearchField !== undefined) SearchField = r.SearchField
  if (r.Segmented !== undefined) Segmented = r.Segmented
  if (r.StatGrid !== undefined) StatGrid = r.StatGrid
  if (r.StatTile !== undefined) StatTile = r.StatTile
  if (r.StatusDot !== undefined) StatusDot = r.StatusDot
  if (r.Switch !== undefined) Switch = r.Switch
  if (r.Tag !== undefined) Tag = r.Tag
  if (r.Toolbar !== undefined) Toolbar = r.Toolbar
  if (r.api !== undefined) api = r.api
  if (r.copyText !== undefined) copyText = r.copyText
  if (r.formatBytes !== undefined) formatBytes = r.formatBytes
  if (r.formatTime !== undefined) formatTime = r.formatTime
  if (r.getCaddyFileKey !== undefined) getCaddyFileKey = r.getCaddyFileKey
  if (r.getCaddyLiveUrl !== undefined) getCaddyLiveUrl = r.getCaddyLiveUrl
  if (r.isLocalHost !== undefined) isLocalHost = r.isLocalHost
  if (r.isPrivateIP !== undefined) isPrivateIP = r.isPrivateIP
  if (r.openDeployHost !== undefined) openDeployHost = r.openDeployHost
  if (r.openLink !== undefined) openLink = r.openLink
  if (r.startPolling !== undefined) startPolling = r.startPolling
  if (r.useCapability !== undefined) useCapability = r.useCapability
  if (r.useEscape !== undefined) useEscape = r.useEscape
  if (r.useFocusTrap !== undefined) useFocusTrap = r.useFocusTrap
  if (r.useFormGuard !== undefined) useFormGuard = r.useFormGuard
  if (r.useHostInfo !== undefined) useHostInfo = r.useHostInfo
  if (r.useHostLabel !== undefined) useHostLabel = r.useHostLabel
  if (r.useLive !== undefined) useLive = r.useLive
  if (r.useLiveEvent !== undefined) useLiveEvent = r.useLiveEvent
  if (r.useModuleLabel !== undefined) useModuleLabel = r.useModuleLabel
  if (r.markProjectDeployable !== undefined) markProjectDeployable = r.markProjectDeployable
  if (r.usePresence !== undefined) usePresence = r.usePresence
  if (r.useRegisterCommands !== undefined) useRegisterCommands = r.useRegisterCommands
  if (r.useSettingsChanged !== undefined) useSettingsChanged = r.useSettingsChanged
  if (r.useShell !== undefined) useShell = r.useShell
  if (r.wsUrl !== undefined) wsUrl = r.wsUrl
}

// Silence unused-helper diagnostics when a module needs none of the fallbacks.
void missing; void missingComponent; void fallbackApi; void fallbackFormatBytes; void fallbackUseShell
