import React, { useEffect } from 'react'
import type { WorkbenchModuleContext } from '@workbench/sdk'
import {
  Card as BaseCard,
  Dialog as BaseDialog,
  EmptyState as BaseEmptyState,
  Field as BaseField,
  Notice as BaseNotice,
  Segmented as BaseSegmented,
  SettingRow as BaseSettingRow,
  Switch as BaseSwitch,
} from '@workbench/ui'

export type ApiRequestInit = RequestInit & { timeoutMs?: number }

export interface ConfirmState {
  title: string
  description?: string
  confirmLabel?: string
  confirmText?: string
  danger?: boolean
  onConfirm: (checked: Record<string, boolean>) => void | Promise<void>
  [key: string]: any
}

export interface AssetsShellApi {
  toast: (msg: string, tone?: 'info' | 'success' | 'warn' | 'error') => void
  confirm: (opts: any) => any
  openPanelSettings: (tab?: string) => void
  openModule?: (module: string, hash?: string) => void
  setModule?: (module: string) => void
  [key: string]: any
}

export interface AssetsHostRuntime {
  api?: <T = any>(path: string, init?: ApiRequestInit) => Promise<T>
  formatBytes?: (n: number) => string
  copyText?: (text: string) => Promise<boolean>
  COPY_FAILED?: string
  LOCATION_EVENT?: string
  openLink?: (target?: any) => void
  useShell?: () => AssetsShellApi
  useFeatures?: () => { enabled: (id?: string) => boolean; [key: string]: any }
  useLiveEvent?: {
    (cb: (ev: any) => void): void
    (types: string | string[], cb: (ev: any) => void): void
  }
  useAudioPlayer?: () => any
  ShellLayout?: React.ComponentType<any>
  Card?: React.ComponentType<any>
  EmptyState?: React.ComponentType<any>
  Notice?: React.ComponentType<any>
  Segmented?: React.ComponentType<any>
  Dialog?: React.ComponentType<any>
  Field?: React.ComponentType<any>
  SettingRow?: React.ComponentType<any>
  Switch?: React.ComponentType<any>
  PathPickButton?: React.ComponentType<any>
  ConfirmModal?: React.ComponentType<any>
  Widget?: React.ComponentType<any>
}

let activeCtxRef: WorkbenchModuleContext | null = null
const hostRuntime: AssetsHostRuntime = {}
const liveListeners = new Set<(ev: any) => void>()

export function configureAssetsRuntime(patch: AssetsHostRuntime) {
  Object.assign(hostRuntime, patch)
}

export function bindAssetsContext(ctx: WorkbenchModuleContext) {
  activeCtxRef = ctx
}

export function dispatchAssetsLiveEvent(ev: any) {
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

export async function copyText(text: string): Promise<boolean> {
  if (hostRuntime.copyText) return hostRuntime.copyText(text)
  try {
    await navigator.clipboard.writeText(text)
    return true
  } catch {
    return false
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

export function useShell(): AssetsShellApi {
  if (hostRuntime.useShell) return hostRuntime.useShell()
  return {
    toast: (message: string, tone: any = 'info') => {
      activeCtxRef?.ui.toast({ message, tone })
    },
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
  return { enabled: (id?: string) => id === 'assets' }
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

export function useAudioPlayer() {
  if (hostRuntime.useAudioPlayer) return hostRuntime.useAudioPlayer()
  return { play: () => {}, current: null, playing: false, pause: () => {}, toggle: () => {} }
}

export function ShellLayout(props: any) {
  if (hostRuntime.ShellLayout) return <hostRuntime.ShellLayout {...props} />
  return (
    <div style={{ display: 'flex', minHeight: '100%' }}>
      {props.sidebar && <aside style={{ width: 230, flexShrink: 0, borderRight: '1px solid var(--border, #e5e7eb)', padding: 12 }}>{props.sidebar}</aside>}
      <div style={{ flex: 1, minWidth: 0 }}>{props.children}</div>
    </div>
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

export function PathPickButton(props: { onPick: (path: string) => void; [key: string]: any }) {
  if (hostRuntime.PathPickButton) return <hostRuntime.PathPickButton {...props} />
  return null
}

export function ConfirmModal(props: { state: ConfirmState | null; onClose: () => void; [key: string]: any }) {
  if (hostRuntime.ConfirmModal) return <hostRuntime.ConfirmModal {...props} />
  const st = props.state
  if (!st) return null
  return (
    <BaseDialog
      open
      onClose={props.onClose}
      title={st.title}
      footer={
        <div style={{ display: 'flex', justifyContent: 'flex-end', gap: 8 }}>
          <button type="button" className="ui-btn" onClick={props.onClose}>取消</button>
          <button
            type="button"
            className="ui-btn"
            onClick={async () => {
              await st.onConfirm?.({})
              props.onClose()
            }}
          >
            {st.confirmLabel || st.confirmText || '确认'}
          </button>
        </div>
      }
    >
      {st.description && <p>{st.description}</p>}
    </BaseDialog>
  )
}

export function Widget(props: any) {
  if (hostRuntime.Widget) return <hostRuntime.Widget {...props} />
  return (
    <BaseCard title={props.title} action={props.action}>
      {props.children}
    </BaseCard>
  )
}
