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
  SettingRow as BaseSettingRow,
  Switch as BaseSwitch,
  Tag as BaseTag,
} from '@workbench/ui'

export type ApiRequestInit = RequestInit & { timeoutMs?: number }
export type TokenKind = string
export type TokenKinds = Record<string, any>

export interface CodelabShellApi {
  toast: (msg: string, tone?: 'info' | 'success' | 'warn' | 'error') => void
  confirm: (opts: any) => any
  openPanelSettings: (tab?: string) => void
  openModule?: (module: string, hash?: string) => void
  setModule?: (module: string) => void
  [key: string]: any
}

export interface CodelabHostRuntime {
  api?: <T = any>(path: string, init?: ApiRequestInit) => Promise<T>
  MOD_LABEL?: string
  moduleSettingsTab?: (module: string) => string
  emitSettingsChanged?: (domain?: any) => void
  useShell?: () => CodelabShellApi
  useFeatures?: () => { enabled: (id?: string) => boolean; [key: string]: any }
  useLiveEvent?: {
    (cb: (ev: any) => void): void
    (types: string | string[], cb: (ev: any) => void): void
  }
  highlightLines?: (code: string, lang?: string) => any[]
  languageOfPath?: (path: string) => string
  CodeEditor?: React.ComponentType<any>
  GenerateCardsModal?: React.ComponentType<any>
  Markdown?: React.ComponentType<any>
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
  Tag?: React.ComponentType<any>
  Widget?: React.ComponentType<any>
}

let activeCtxRef: WorkbenchModuleContext | null = null
const hostRuntime: CodelabHostRuntime = {}
const liveListeners = new Set<(ev: any) => void>()

export function configureCodelabRuntime(patch: CodelabHostRuntime) {
  Object.assign(hostRuntime, patch)
}

export function bindCodelabContext(ctx: WorkbenchModuleContext) {
  activeCtxRef = ctx
}

export function dispatchCodelabLiveEvent(ev: any) {
  liveListeners.forEach((fn) => fn(ev))
}

export const MOD_LABEL = typeof navigator !== 'undefined' && /mac/i.test(navigator.platform) ? '⌘' : 'Ctrl'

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

export function moduleSettingsTab(module: string): string {
  return hostRuntime.moduleSettingsTab ? hostRuntime.moduleSettingsTab(module) : `module:${module}`
}

export function emitSettingsChanged(domain?: any) {
  hostRuntime.emitSettingsChanged?.(domain)
}

export function useShell(): CodelabShellApi {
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
  return { enabled: (id?: string) => id === 'codelab' }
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

export function highlightLines(code: string, lang?: string): any[] {
  if (hostRuntime.highlightLines) return hostRuntime.highlightLines(code, lang)
  return code.split('\n').map((line) => [{ text: line, kind: 'plain' }])
}

export function languageOfPath(path: string): string {
  if (hostRuntime.languageOfPath) return hostRuntime.languageOfPath(path)
  const ext = (path.split('.').pop() || '').toLowerCase()
  if (ext === 'go') return 'go'
  if (ext === 'ts' || ext === 'tsx') return 'typescript'
  if (ext === 'js' || ext === 'jsx') return 'javascript'
  if (ext === 'py') return 'python'
  if (ext === 'rs') return 'rust'
  return 'text'
}

export function CodeEditor(props: {
  onSelectLines?: (from: number, to: number) => void
  onLineClick?: (ln: number) => void
  [key: string]: any
}) {
  if (hostRuntime.CodeEditor) return <hostRuntime.CodeEditor {...props} />
  return <pre style={{ overflow: 'auto', fontFamily: 'monospace' }}>{props.value ?? ''}</pre>
}

export function GenerateCardsModal(props: any) {
  if (hostRuntime.GenerateCardsModal) return <hostRuntime.GenerateCardsModal {...props} />
  return null
}

export function Markdown(props: any) {
  if (hostRuntime.Markdown) return <hostRuntime.Markdown {...props} />
  return <pre style={{ whiteSpace: 'pre-wrap' }}>{props.children || props.content || ''}</pre>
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
