/* eslint-disable @typescript-eslint/no-explicit-any */
// Host runtime for this module's UI: the flagship shell injects its api client, hooks and UI kit
// (web/src/shell/frpHost); other hosts can inject their own through configureFrpRuntime.
// Bindings are ES live bindings, so injected values are seen by every importer.
import React from 'react'

export * from './hostTypes'

function missing(name: string): any {
  throw new Error(`[frp] host runtime does not provide ${name}`)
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
  }
}

export let Card: any = missingComponent("Card")
export let EmptyState: any = missingComponent("EmptyState")
export let ModalShell: any = missingComponent("ModalShell")
export let Notice: any = missingComponent("Notice")
export let Page: any = missingComponent("Page")
export let PageHeader: any = missingComponent("PageHeader")
export let PathPickButton: any = missingComponent("PathPickButton")
export let Pill: any = missingComponent("Pill")
export let RowMenu: any = missingComponent("RowMenu")
export let Segmented: <T extends string>(props: { options: { value: T; label: string; count?: number }[]; value: T; onChange: (v: T) => void }) => any = missingComponent("Segmented") as any
export let StatGrid: any = missingComponent("StatGrid")
export let StatTile: any = missingComponent("StatTile")
export let Switch: (props: { checked: boolean; onChange: (v: boolean) => void; busy?: boolean; disabled?: boolean; label: string }) => any = missingComponent("Switch") as any
export let Tag: any = missingComponent("Tag")
export let api: <T = any>(path: string, init?: any) => Promise<T> = fallbackApi
export let copyText: (text: string) => Promise<boolean> = async (text: string) => { try { await navigator.clipboard.writeText(text); return true } catch { return false } }
export let formatBytes: (n: number) => string = fallbackFormatBytes
export let isLocalHost: (...args: any[]) => any = (..._args: any[]) => missing("isLocalHost")
export let openDeployHost: (...args: any[]) => any = (..._args: any[]) => missing("openDeployHost")
export let openLink: (...args: any[]) => any = (..._args: any[]) => missing("openLink")
export let startPolling: (fn: () => void | Promise<void>, ms: number, opts?: any) => () => void = (fn: any, ms: number) => { const t = setInterval(fn, ms); return () => clearInterval(t) }
export let useEscape: (...args: any[]) => void = () => {}
export let useLiveEvent: (handler: (m: HostLiveMessage) => void) => void = () => {}
export let useShell: () => HostShellApi = fallbackUseShell

export interface FrpHostRuntime {
  Card?: any
  EmptyState?: any
  ModalShell?: any
  Notice?: any
  Page?: any
  PageHeader?: any
  PathPickButton?: any
  Pill?: any
  RowMenu?: any
  Segmented?: any
  StatGrid?: any
  StatTile?: any
  Switch?: any
  Tag?: any
  api?: any
  copyText?: any
  formatBytes?: any
  isLocalHost?: any
  openDeployHost?: any
  openLink?: any
  startPolling?: any
  useEscape?: any
  useLiveEvent?: any
  useShell?: any
}

export function configureFrpRuntime(r: FrpHostRuntime) {
  if (r.Card !== undefined) Card = r.Card
  if (r.EmptyState !== undefined) EmptyState = r.EmptyState
  if (r.ModalShell !== undefined) ModalShell = r.ModalShell
  if (r.Notice !== undefined) Notice = r.Notice
  if (r.Page !== undefined) Page = r.Page
  if (r.PageHeader !== undefined) PageHeader = r.PageHeader
  if (r.PathPickButton !== undefined) PathPickButton = r.PathPickButton
  if (r.Pill !== undefined) Pill = r.Pill
  if (r.RowMenu !== undefined) RowMenu = r.RowMenu
  if (r.Segmented !== undefined) Segmented = r.Segmented
  if (r.StatGrid !== undefined) StatGrid = r.StatGrid
  if (r.StatTile !== undefined) StatTile = r.StatTile
  if (r.Switch !== undefined) Switch = r.Switch
  if (r.Tag !== undefined) Tag = r.Tag
  if (r.api !== undefined) api = r.api
  if (r.copyText !== undefined) copyText = r.copyText
  if (r.formatBytes !== undefined) formatBytes = r.formatBytes
  if (r.isLocalHost !== undefined) isLocalHost = r.isLocalHost
  if (r.openDeployHost !== undefined) openDeployHost = r.openDeployHost
  if (r.openLink !== undefined) openLink = r.openLink
  if (r.startPolling !== undefined) startPolling = r.startPolling
  if (r.useEscape !== undefined) useEscape = r.useEscape
  if (r.useLiveEvent !== undefined) useLiveEvent = r.useLiveEvent
  if (r.useShell !== undefined) useShell = r.useShell
}

// Silence unused-helper diagnostics when a module needs none of the fallbacks.
void missing; void missingComponent; void fallbackApi; void fallbackFormatBytes; void fallbackUseShell
