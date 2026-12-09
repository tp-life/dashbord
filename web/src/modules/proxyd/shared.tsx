import { useCallback, useEffect, useState } from 'react'
import { AlertTriangle, Inbox, Loader2, type LucideIcon } from 'lucide-react'
import { api } from '../../api'
import { useShell } from '../../shell/context'
import { Dialog, Switch } from '../../ui/forms'
import { Card as KitCard, Notice, PageHeader, Segmented as KitSegmented, StatTile } from '../../ui/kit'
import { startPolling } from '../../hooks/usePolling'

export const BASE = '/api/x/proxyd'

// ---------------------------------------------------------------- types (mirror proxyd's API)

export interface GroupEntry {
  name: string
  port: number
  type?: 'url-test' | 'fallback' | 'load-balance' | 'select' | string
  subscription?: string
  nodes?: string[]
  selected?: string
  builtin?: boolean
}

export interface ImportedGroup {
  subscription: string
  name: string
  authored_name?: string
  type: string
  members: number
  proxy_members: number
  selected?: string
  selection_active?: boolean
  fallback_applied?: boolean
  select_enabled: boolean
}

export interface NodeEntry {
  name: string
  key?: string
  type: string
  subscription: string
  delay: number
  alive: boolean
  fail_reason?: string
  port: number
  tunnel?: boolean
  testing?: boolean
}

export interface PortEntry {
  port: number
  node: string
  subscription: string
  delay: number
  alive: boolean
  testing?: boolean
}

export interface SubEntry {
  name: string
  url: string
  type: string
  enabled: boolean
  port_mapping: boolean
  import_rules: boolean
  import?: { enabled: boolean; groups: number; rules: number; providers: number; skipped_rules?: number; skip_notes?: string[]; error?: string }
  state: 'disabled' | 'empty' | 'error' | 'degraded' | 'healthy'
  total: number
  alive: number
  userinfo?: { upload?: number; download?: number; total?: number; expire?: number }
}

export interface ManualNode {
  index: number
  url?: string
  type?: string
  name: string
  proxy?: Record<string, any>
}

export interface TailscaleCompat {
  enabled: boolean
  detect_enabled: boolean
  control_hosts: string[] | null
  detected_control_hosts: string[] | null
  detected_magicdns_suffixes: string[] | null
}

export interface Overview {
  mode: string
  listen: string
  mixed_port: number
  auto_port: number
  port_mapping_enabled: boolean
  adblock_enabled?: boolean
  system_proxy: boolean
  tun: { enabled: boolean; active: boolean; allowed: boolean; platform?: string; permission?: string }
  dns_preset: string
  dns_custom: boolean
  version_check?: { enabled?: boolean; current?: string; latest?: string; state?: string; url?: string; message?: string }
  autostart?: boolean
  server_time?: string
  port_range: [number, number]
  testing: boolean
  subscriptions: SubEntry[]
  imported_groups: ImportedGroup[]
  group_fallback: string
  manual_nodes: ManualNode[]
  ports: PortEntry[]
  port_assignments: PortEntry[]
  nodes: NodeEntry[]
  custom_rules: string[]
  groups: GroupEntry[]
  tailscale_compat?: TailscaleCompat
}

/** proxyd may serialize empty lists as null; normalize once so every view can rely on arrays. */
export function normalizeOverview(o: Overview): Overview {
  return {
    ...o,
    subscriptions: o.subscriptions || [],
    imported_groups: o.imported_groups || [],
    manual_nodes: o.manual_nodes || [],
    ports: o.ports || [],
    port_assignments: o.port_assignments || [],
    nodes: o.nodes || [],
    custom_rules: o.custom_rules || [],
    groups: o.groups || [],
    port_range: o.port_range || [0, 0],
  }
}

// ---------------------------------------------------------------- actions

/** Calls a dashbord → proxyd relay route; returns the response (or null on error, already reported). */
export type ActFn = <T = any>(key: string, method: string, path: string, body?: any, okMsg?: string) => Promise<T | null>

export function useAct(refresh: () => Promise<void> | void) {
  const { notify } = useShell()
  const [busy, setBusy] = useState('')
  const act = useCallback(
    async (key: string, method: string, path: string, body?: any, okMsg?: string) => {
      setBusy(key)
      try {
        const r = await api<any>(`${BASE}${path}`, { method, body: body === undefined ? undefined : JSON.stringify(body) })
        if (okMsg) notify(okMsg)
        await refresh()
        return r ?? {}
      } catch (e: any) {
        notify(e.message, true)
        return null
      } finally {
        setBusy('')
      }
    },
    [notify, refresh],
  ) as ActFn
  return { busy, act }
}

/** Loads one relay GET route, optionally polling while active. */
export function useProxydGet<T>(path: string, active: boolean, interval = 0) {
  const [data, setData] = useState<T | null>(null)
  const [err, setErr] = useState('')
  const load = useCallback(async () => {
    try {
      setData(await api<T>(`${BASE}${path}`))
      setErr('')
    } catch (e: any) {
      setErr(e.message)
    }
  }, [path])
  useEffect(() => {
    if (!active) return
    if (!interval) {
      load()
      return
    }
    return startPolling(load, interval)
  }, [active, load, interval])
  return { data, err, load, setData }
}

/** Fetches a raw (non-JSON) relay route and saves it as a file. */
export async function downloadRaw(path: string, fallbackName: string) {
  const res = await fetch(`${BASE}${path}`)
  if (!res.ok) {
    let msg = `HTTP ${res.status}`
    try {
      msg = (await res.json()).error || msg
    } catch {
      // keep status
    }
    throw new Error(msg)
  }
  const cd = res.headers.get('Content-Disposition') || ''
  const name = /filename="?([^"]+)"?/.exec(cd)?.[1] || fallbackName
  const url = URL.createObjectURL(await res.blob())
  const a = document.createElement('a')
  a.href = url
  a.download = name
  a.click()
  setTimeout(() => URL.revokeObjectURL(url), 1000)
}

// ---------------------------------------------------------------- small UI pieces

export function PageTitle({ title, sub, children }: { title: string; sub?: string; children?: React.ReactNode }) {
  return (
    <PageHeader title={title} description={sub} actions={children} />
  )
}

export function Card({ title, sub, actions, children, className = '' }: { title?: string; icon?: any; sub?: string; actions?: React.ReactNode; children: React.ReactNode; className?: string }) {
  return (
    <KitCard title={title} description={sub} actions={actions} flush className={className}>
      {children}
    </KitCard>
  )
}

export function Btn({
  busy,
  icon: Icon,
  children,
  onClick,
  danger,
  primary,
  disabled,
  title,
}: {
  busy?: boolean
  icon?: any
  children?: React.ReactNode
  onClick: () => void
  danger?: boolean
  primary?: boolean
  disabled?: boolean
  title?: string
}) {
  const iconOnly = !children
  const cls = primary
    ? 'ui-btn ui-btn-primary'
    : iconOnly
      ? `ui-icon-btn h-7 w-7 ${danger ? 'hover:!text-tone-error' : ''}`
      : `ui-btn ui-btn-ghost h-7 px-2 text-[12px] ${danger ? '!text-tone-error hover:!bg-tone-error-soft' : ''}`
  return (
    <button type="button" title={title} aria-label={iconOnly ? title : undefined} disabled={busy || disabled} onClick={onClick} className={`${cls} shrink-0 disabled:opacity-50`}>
      {busy ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : Icon ? <Icon className="h-3.5 w-3.5" /> : null}
      {children}
    </button>
  )
}

export function OutlineBtn({ busy, icon: Icon, children, onClick, disabled }: { busy?: boolean; icon?: any; children: React.ReactNode; onClick: () => void; disabled?: boolean }) {
  return (
    <button type="button" disabled={busy || disabled} onClick={onClick} className="ui-btn">
      {busy ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : Icon ? <Icon className="h-3.5 w-3.5" /> : null}
      {children}
    </button>
  )
}

export function Segmented({ value, options, busy, onChange }: { value: string; options: { id: string; label: string }[]; busy: boolean; onChange: (id: string) => void }) {
  return (
    <div className={busy ? 'pointer-events-none opacity-60' : ''}>
      <KitSegmented value={value} options={options.map((o) => ({ value: o.id, label: o.label }))} onChange={(v) => v !== value && onChange(v)} />
    </div>
  )
}

export function Toggle({ checked, busy, disabled, onChange }: { checked: boolean; busy?: boolean; disabled?: boolean; onChange: (v: boolean) => void }) {
  return <Switch label="开关" checked={checked} busy={busy} disabled={disabled} onChange={onChange} />
}

export function Row({ title, sub, children }: { icon?: any; title: string; sub?: React.ReactNode; children?: React.ReactNode }) {
  return (
    <div className="flex flex-col gap-2.5 px-3.5 py-3 sm:flex-row sm:items-center sm:justify-between sm:gap-6 sm:px-5 sm:py-3.5">
      <div className="min-w-0">
        <div className="text-[13px] font-medium text-ink">{title}</div>
        {sub && <div className="mt-0.5 text-[12px] leading-relaxed text-muted">{sub}</div>}
      </div>
      {children && <div className="flex max-w-full shrink-0 flex-wrap items-center gap-2">{children}</div>}
    </div>
  )
}

export function Stat({ label, value, alert, sub, icon, onClick }: { label: string; value: string; alert?: boolean; sub?: string; icon?: LucideIcon; onClick?: () => void }) {
  return <StatTile label={label} icon={icon} value={<span className="text-[22px]">{value}</span>} tone={alert ? 'warn' : 'neutral'} hint={sub} onClick={onClick} />
}

export function KV({ k, v }: { k: string; v: string[] }) {
  return (
    <div className="flex gap-3 text-[13px]">
      <span className="w-24 shrink-0 text-muted">{k}</span>
      <span className="min-w-0 break-all font-mono text-[12px] text-body">{v.length ? v.join('、') : '—'}</span>
    </div>
  )
}

export function ErrorBox({ msg }: { msg: string }) {
  if (!msg) return null
  return (
    <Notice tone="error" icon={AlertTriangle}>
      {msg}
    </Notice>
  )
}

export function Empty({ children, icon: Icon = Inbox }: { children: React.ReactNode; icon?: LucideIcon }) {
  return (
    <div className="flex flex-col items-center justify-center gap-3 px-5 py-12 text-center">
      <div className="flex h-10 w-10 items-center justify-center rounded-full bg-surface-sunken text-muted">
        <Icon className="h-5 w-5" strokeWidth={1.8} />
      </div>
      <div className="max-w-md text-[13px] leading-relaxed text-muted">{children}</div>
    </div>
  )
}

export function delayCls(n: { alive: boolean; delay: number }) {
  return !n.alive ? 'text-tone-error' : n.delay < 300 ? 'text-tone-ok' : 'text-tone-warn'
}

export function Delay({ n }: { n: { alive: boolean; delay: number; testing?: boolean } }) {
  return <span className={`font-mono text-[12px] tabular-nums ${n.testing ? 'text-muted' : delayCls(n)}`}>{n.testing ? '测速中' : n.alive ? `${n.delay} ms` : '超时'}</span>
}

/** Form dialog used by the proxyd pages (kit dialog; actions are rendered inside the body). */
export function Modal({ title, onClose, children, wide }: { title: string; onClose: () => void; children: React.ReactNode; wide?: boolean | 'xl' }) {
  return (
    <Dialog title={title} onClose={onClose} wide={wide}>
      <div className="space-y-4 text-[13px]">{children}</div>
    </Dialog>
  )
}

export function Field({ label, hint, children }: { label: string; hint?: React.ReactNode; children: React.ReactNode }) {
  return (
    <div>
      <label className="ui-label">{label}</label>
      {children}
      {hint && <div className="mt-1.5 text-[12px] leading-relaxed text-muted">{hint}</div>}
    </div>
  )
}

export function Check({ checked, onChange, children }: { checked: boolean; onChange: (v: boolean) => void; children: React.ReactNode }) {
  return (
    <label className="flex items-center gap-2 text-[13px] text-body">
      <input type="checkbox" checked={checked} onChange={(e) => onChange(e.target.checked)} />
      {children}
    </label>
  )
}

export function ModalActions({ busy, onCancel, onOk, okLabel = '保存', disabled, danger }: { busy?: boolean; onCancel: () => void; onOk: () => void; okLabel?: string; disabled?: boolean; danger?: boolean }) {
  return (
    <div className="-mx-6 -mb-4 mt-2 flex justify-end gap-2 border-t border-hairline-soft bg-surface px-6 py-3">
      <button type="button" onClick={onCancel} className="ui-btn ui-btn-ghost">
        取消
      </button>
      <button type="button" disabled={busy || disabled} onClick={onOk} className={`ui-btn ${danger ? 'ui-btn-danger' : 'ui-btn-primary'}`}>
        {busy && <Loader2 className="h-3.5 w-3.5 animate-spin" />} {okLabel}
      </button>
    </div>
  )
}

export function versionCheckMessage(s?: { enabled?: boolean; state?: string; latest?: string; message?: string }) {
  if (!s) return ''
  if (!s.enabled) return '已关闭'
  switch (s.state) {
    case 'pending':
      return '等待启动检查'
    case 'checking':
      return '正在检查'
    case 'current':
      return s.latest ? `当前已是最新版本 ${s.latest}` : '当前已是最新版本'
    case 'available':
      return `发现新版本 ${s.latest}`
    case 'unsupported':
      return '当前构建版本不可比较'
    case 'failed':
      return '本次检查失败，不影响代理功能'
  }
  return s.message || ''
}

/** proxyd reports manual nodes with subscription "manual" (or empty). */
export const srcLabel = (s?: string) => (!s || s === 'manual' ? '手动' : s)
