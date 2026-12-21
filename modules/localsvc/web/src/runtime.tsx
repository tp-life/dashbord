/* eslint-disable @typescript-eslint/no-explicit-any */
// Host runtime for this module's UI: the flagship shell injects its api client, hooks and UI kit
// (web/src/shell/localsvcHost); other hosts can inject their own through configureLocalRuntime.
// Bindings are ES live bindings, so injected values are seen by every importer.
import React from 'react'

export * from './hostTypes'

function missing(name: string): any {
  throw new Error(`[localsvc] host runtime does not provide ${name}`)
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

function fallbackUseShell(): any {
  return {
    notify: (msg: string) => console.info(msg),
    confirm: async (opts: any) => window.confirm(opts?.title || '确认操作？'),
    openModule: () => {},
  }
}

export let CAP: any = {}
export let CapabilityUnavailable: any = missingComponent("CapabilityUnavailable")
export let Card: any = missingComponent("Card")
export let Dialog: any = missingComponent("Dialog")
export let EmptyState: any = missingComponent("EmptyState")
export let EnvVarsEditor: any = missingComponent("EnvVarsEditor")
export let Field: any = missingComponent("Field")
export let LazyMount: any = missingComponent("LazyMount")
export let Notice: any = missingComponent("Notice")
export let OPEN_REF_EVENT: string = 'dashbord:open-ref'
export let Page: any = missingComponent("Page")
export let PageHeader: any = missingComponent("PageHeader")
export let PathPickButton: any = missingComponent("PathPickButton")
export let Pill: any = missingComponent("Pill")
export let QuickExposeModal: any = missingComponent("QuickExposeModal")
export let RowMenu: any = missingComponent("RowMenu")
export let SearchField: any = missingComponent("SearchField")
export let Segmented: any = missingComponent("Segmented")
export let StatGrid: any = missingComponent("StatGrid")
export let StatTile: any = missingComponent("StatTile")
export let StatusDot: any = missingComponent("StatusDot")
export let Toolbar: any = missingComponent("Toolbar")
export let api: <T = any>(path: string, init?: any) => Promise<T> = fallbackApi
export let formatBytes: (n: number) => string = fallbackFormatBytes
export let formatTime: (iso?: string) => string = (iso?: string) => (iso ? new Date(iso).toLocaleString() : "")
export let modKey: string = 'Ctrl'
export let moduleSettingsTab: (moduleId: string) => string = (moduleId: string) => `settings/mod:${moduleId}`
export let startPolling: (fn: () => void | Promise<void>, ms: number, opts?: any) => () => void = (fn: any, ms: number) => { const t = setInterval(fn, ms); return () => clearInterval(t) }
export let useCapability: (cap: any) => any = () => ({ available: true, reason: "" })
export let useEscape: (...args: any[]) => void = () => {}
export let useFeatures: () => any = () => ({ enabled: () => true })
export let useFocusTrap: (...args: any[]) => any = () => undefined
export let useFormGuard: (active: boolean, onClose: () => void, escEnabled?: boolean) => { requestClose: () => void; formProps: any } = (_a: boolean, onClose: () => void) => ({ requestClose: onClose, formProps: {} })
export let useHostLabel: () => { label: string; isLocal: boolean } = () => ({ label: "本机", isLocal: true })
export let useRegisterCommands: (id: string, items: any[]) => void = () => {}
export let useRegisterSearch: (id: string, search: (q: string, signal: AbortSignal) => Promise<any>) => void = () => {}
export let useSamples: (value: number | undefined, stamp: unknown, size?: number) => number[] = () => []
export let useSettingsChanged: (domains: any, handler: () => void) => void = () => {}
export let useShell: () => any = fallbackUseShell
export let wsUrl: (path: string) => string = (path: string) => (location.protocol === 'https:' ? 'wss://' : 'ws://') + location.host + path

export interface LocalHostRuntime {
  CAP?: any
  CapabilityUnavailable?: any
  Card?: any
  Dialog?: any
  EmptyState?: any
  EnvVarsEditor?: any
  Field?: any
  LazyMount?: any
  Notice?: any
  OPEN_REF_EVENT?: any
  Page?: any
  PageHeader?: any
  PathPickButton?: any
  Pill?: any
  QuickExposeModal?: any
  RowMenu?: any
  SearchField?: any
  Segmented?: any
  StatGrid?: any
  StatTile?: any
  StatusDot?: any
  Toolbar?: any
  api?: any
  formatBytes?: any
  formatTime?: any
  modKey?: any
  moduleSettingsTab?: any
  startPolling?: any
  useCapability?: any
  useEscape?: any
  useFeatures?: any
  useFocusTrap?: any
  useFormGuard?: any
  useHostLabel?: any
  useRegisterCommands?: any
  useRegisterSearch?: any
  useSamples?: any
  useSettingsChanged?: any
  useShell?: any
  wsUrl?: any
}

export function configureLocalRuntime(r: LocalHostRuntime) {
  if (r.CAP !== undefined) CAP = r.CAP
  if (r.CapabilityUnavailable !== undefined) CapabilityUnavailable = r.CapabilityUnavailable
  if (r.Card !== undefined) Card = r.Card
  if (r.Dialog !== undefined) Dialog = r.Dialog
  if (r.EmptyState !== undefined) EmptyState = r.EmptyState
  if (r.EnvVarsEditor !== undefined) EnvVarsEditor = r.EnvVarsEditor
  if (r.Field !== undefined) Field = r.Field
  if (r.LazyMount !== undefined) LazyMount = r.LazyMount
  if (r.Notice !== undefined) Notice = r.Notice
  if (r.OPEN_REF_EVENT !== undefined) OPEN_REF_EVENT = r.OPEN_REF_EVENT
  if (r.Page !== undefined) Page = r.Page
  if (r.PageHeader !== undefined) PageHeader = r.PageHeader
  if (r.PathPickButton !== undefined) PathPickButton = r.PathPickButton
  if (r.Pill !== undefined) Pill = r.Pill
  if (r.QuickExposeModal !== undefined) QuickExposeModal = r.QuickExposeModal
  if (r.RowMenu !== undefined) RowMenu = r.RowMenu
  if (r.SearchField !== undefined) SearchField = r.SearchField
  if (r.Segmented !== undefined) Segmented = r.Segmented
  if (r.StatGrid !== undefined) StatGrid = r.StatGrid
  if (r.StatTile !== undefined) StatTile = r.StatTile
  if (r.StatusDot !== undefined) StatusDot = r.StatusDot
  if (r.Toolbar !== undefined) Toolbar = r.Toolbar
  if (r.api !== undefined) api = r.api
  if (r.formatBytes !== undefined) formatBytes = r.formatBytes
  if (r.formatTime !== undefined) formatTime = r.formatTime
  if (r.modKey !== undefined) modKey = r.modKey
  if (r.moduleSettingsTab !== undefined) moduleSettingsTab = r.moduleSettingsTab
  if (r.startPolling !== undefined) startPolling = r.startPolling
  if (r.useCapability !== undefined) useCapability = r.useCapability
  if (r.useEscape !== undefined) useEscape = r.useEscape
  if (r.useFeatures !== undefined) useFeatures = r.useFeatures
  if (r.useFocusTrap !== undefined) useFocusTrap = r.useFocusTrap
  if (r.useFormGuard !== undefined) useFormGuard = r.useFormGuard
  if (r.useHostLabel !== undefined) useHostLabel = r.useHostLabel
  if (r.useRegisterCommands !== undefined) useRegisterCommands = r.useRegisterCommands
  if (r.useRegisterSearch !== undefined) useRegisterSearch = r.useRegisterSearch
  if (r.useSamples !== undefined) useSamples = r.useSamples
  if (r.useSettingsChanged !== undefined) useSettingsChanged = r.useSettingsChanged
  if (r.useShell !== undefined) useShell = r.useShell
  if (r.wsUrl !== undefined) wsUrl = r.wsUrl
}

// Silence unused-helper diagnostics when a module needs none of the fallbacks.
void missing; void missingComponent; void fallbackApi; void fallbackFormatBytes; void fallbackUseShell
